// Package admin is the dashboard's side of Luna Admin, the desktop app of
// the platform's administrators: every developer account and every
// project of the dashboard, which a developer's own login never shows.
//
// An administrator is a developer account with users.is_admin (set by
// `admin:grant <email>`, by the Platform seeder for the owner, or by
// another administrator in the app).
//
// The app signs in as luna-studio does (OAuth 2.0 authorization code with
// PKCE, RFC 7636), with its own client and its own tokens:
//
//  1. the app opens the system browser at GET /admin/authorize with a code
//     challenge and a redirect to itself on a loopback address
//     (http://127.0.0.1:<port>/…); the administrator signs in to the
//     dashboard as usual and allows it. An account that is not an
//     administrator gets a refusal page and no code;
//  2. the dashboard sends the browser back to the app with a code (one
//     use, a minute);
//  3. the app exchanges the code and its verifier at POST /admin/token for
//     a token (`lat_` + 43 characters), kept here as a SHA-256 only;
//  4. the app calls /admin/v1/… with `Authorization: Bearer`. Every call
//     checks again that the account is still an administrator and is not
//     blocked.
//
// Tokens live DASHBOARD_ADMIN_TTL (7 days) after their last use. What an
// administrator changes is written to admin_audit.
package admin

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"fullstack"
	database "fullstack-orm"
	"fullstack/env"
	"orm"

	"luna-dashboard/app/models"
	"luna-dashboard/app/studio"
)

// ClientID is the one client: Luna Admin.
const ClientID = "luna-admin"

// TokenPrefix starts every admin token (so a leaked one is recognised).
const TokenPrefix = "lat_"

// Errors of the sign-in, as OAuth names them, and of the directory.
var (
	ErrInvalidRequest = errors.New("invalid_request")
	ErrInvalidClient  = errors.New("invalid_client")
	ErrInvalidGrant   = errors.New("invalid_grant")
	// ErrNotAdmin: the account is not an administrator, or is blocked.
	ErrNotAdmin = errors.New("not an administrator")
	ErrNotFound = errors.New("not found")
)

// Refused is an action the administrator may not take, with the reason
// to show (blocking yourself, deleting an administrator…).
type Refused struct{ Reason string }

func (e *Refused) Error() string { return e.Reason }

// Config sets the lifetimes.
type Config struct {
	// A token works this long after its last use.
	TTL time.Duration `env:"DASHBOARD_ADMIN_TTL" default:"168h"`
	// A code must be exchanged within this.
	CodeTTL time.Duration `env:"DASHBOARD_ADMIN_CODE_TTL" default:"1m"`
}

// Service is in the container (Provider).
type Service struct {
	app *fullstack.App
	cfg Config
	now func() time.Time

	mu    sync.Mutex
	codes map[string]grant // by the hash of the code; one process (one dashboard replica)
}

type grant struct {
	userID    int64
	redirect  string
	challenge string
	name      string
	at        time.Time
}

// Provider registers *admin.Service.
type Provider struct{}

// Register implements fullstack.Provider.
func (Provider) Register(app *fullstack.App) error {
	fullstack.Provide(app, func(app *fullstack.App) (*Service, error) {
		var cfg Config
		if err := env.Decode(&cfg); err != nil {
			return nil, fmt.Errorf("admin: %w", err)
		}
		return New(app, cfg), nil
	})
	return nil
}

// New makes the service (tests set cfg directly).
func New(app *fullstack.App, cfg Config) *Service {
	if cfg.TTL <= 0 {
		cfg.TTL = 168 * time.Hour
	}
	if cfg.CodeTTL <= 0 {
		cfg.CodeTTL = time.Minute
	}
	return &Service{app: app, cfg: cfg, now: time.Now, codes: map[string]grant{}}
}

// TTL is how long a token lives after its last use.
func (s *Service) TTL() time.Duration { return s.cfg.TTL }

func (s *Service) tokens() (*orm.Repository[models.AdminToken], error) {
	return database.Repo[models.AdminToken](s.app)
}

func (s *Service) users() (*orm.Repository[models.User], error) {
	return database.Repo[models.User](s.app)
}

// Request is an authorization request as the app sends it.
type Request struct {
	ResponseType, ClientID, RedirectURI, State, Challenge, Method, Name string
}

// CheckRedirect accepts the app's callback: http on a loopback host with
// any port and path (RFC 8252 §7.3). A custom scheme is not accepted:
// another program on the computer could claim it.
func CheckRedirect(raw string) (string, bool) {
	if !strings.HasPrefix(raw, "http://") {
		return "", false
	}
	return studio.CheckRedirect(raw)
}

// Check validates a request; the error says which parameter is wrong.
// The redirect is checked first: a request with a bad one must not send
// the browser anywhere.
func (r Request) Check() (client string, err error) {
	client, ok := CheckRedirect(r.RedirectURI)
	if !ok {
		return "", fmt.Errorf("%w: redirect_uri must be http://127.0.0.1:<port>/… or http://localhost:<port>/…", ErrInvalidRequest)
	}
	switch {
	case r.ClientID != ClientID:
		return client, fmt.Errorf("%w: unknown client_id", ErrInvalidClient)
	case r.ResponseType != "code":
		return client, fmt.Errorf("%w: response_type must be code", ErrInvalidRequest)
	case r.Method != "S256":
		return client, fmt.Errorf("%w: code_challenge_method must be S256", ErrInvalidRequest)
	case len(r.Challenge) != 43 || strings.Trim(r.Challenge, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_") != "":
		return client, fmt.Errorf("%w: code_challenge must be a base64url SHA-256", ErrInvalidRequest)
	case len(r.State) > 500:
		return client, fmt.Errorf("%w: state is too long", ErrInvalidRequest)
	}
	return client, nil
}

// DisplayName is what the app called itself, cleaned for showing.
func (r Request) DisplayName() string {
	n := strings.Join(strings.Fields(r.Name), " ")
	if n == "" {
		n = "Luna Admin"
	}
	if len([]rune(n)) > 100 {
		n = string([]rune(n)[:100])
	}
	return n
}

func hashOf(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func random(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// Administrator returns the account when it may use /admin/v1: an
// administrator that is not blocked. Otherwise ErrNotAdmin.
func (s *Service) Administrator(ctx context.Context, userID int64) (*models.User, error) {
	repo, err := s.users()
	if err != nil {
		return nil, err
	}
	u, err := repo.Find(ctx, userID)
	if errors.Is(err, orm.ErrNotFound) {
		return nil, ErrNotAdmin
	}
	if err != nil {
		return nil, err
	}
	if !u.IsAdmin || u.Blocked() {
		return nil, ErrNotAdmin
	}
	return u, nil
}

// Grant makes a one-use code for an allowed request of an administrator.
func (s *Service) Grant(ctx context.Context, userID int64, r Request) (string, error) {
	if _, err := r.Check(); err != nil {
		return "", err
	}
	if _, err := s.Administrator(ctx, userID); err != nil {
		return "", err
	}
	code := random(32)
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for k, g := range s.codes {
		if now.Sub(g.at) > s.cfg.CodeTTL {
			delete(s.codes, k)
		}
	}
	s.codes[hashOf(code)] = grant{userID: userID, redirect: r.RedirectURI, challenge: r.Challenge, name: r.DisplayName(), at: now}
	return code, nil
}

// Exchange turns a code into a token. The code works once, within
// CodeTTL, with the same redirect and the verifier of its challenge.
func (s *Service) Exchange(ctx context.Context, code, verifier, redirect string) (string, *models.AdminToken, *models.User, error) {
	s.mu.Lock()
	g, ok := s.codes[hashOf(code)]
	delete(s.codes, hashOf(code))
	s.mu.Unlock()
	if !ok || s.now().Sub(g.at) > s.cfg.CodeTTL {
		return "", nil, nil, fmt.Errorf("%w: the code is unknown, used or expired", ErrInvalidGrant)
	}
	if g.redirect != redirect {
		return "", nil, nil, fmt.Errorf("%w: redirect_uri differs from the authorization request", ErrInvalidGrant)
	}
	sum := sha256.Sum256([]byte(verifier))
	if len(verifier) < 43 || len(verifier) > 128 || subtle.ConstantTimeCompare([]byte(base64.RawURLEncoding.EncodeToString(sum[:])), []byte(g.challenge)) != 1 {
		return "", nil, nil, fmt.Errorf("%w: code_verifier does not match the challenge", ErrInvalidGrant)
	}
	u, err := s.Administrator(ctx, g.userID)
	if errors.Is(err, ErrNotAdmin) {
		return "", nil, nil, fmt.Errorf("%w: the account is not an administrator any more", ErrInvalidGrant)
	}
	if err != nil {
		return "", nil, nil, err
	}
	client, _ := CheckRedirect(redirect)
	repo, err := s.tokens()
	if err != nil {
		return "", nil, nil, err
	}
	plain := TokenPrefix + random(32)
	now := s.now().UTC()
	t := &models.AdminToken{PublicID: newUUID(), UserID: g.userID, Name: g.name, Client: client, Hash: hashOf(plain), ExpiresAt: now.Add(s.cfg.TTL), LastUsedAt: &now}
	if err := repo.Create(ctx, t); err != nil {
		return "", nil, nil, err
	}
	return plain, t, u, nil
}

// Verify finds the active token and its administrator; the token's life
// is extended (at most every few minutes). A token of an account that
// stopped being an administrator, or was blocked, is ErrNotAdmin.
func (s *Service) Verify(ctx context.Context, plain string) (*models.AdminToken, *models.User, error) {
	if !strings.HasPrefix(plain, TokenPrefix) || len(plain) != len(TokenPrefix)+43 {
		return nil, nil, ErrNotFound
	}
	repo, err := s.tokens()
	if err != nil {
		return nil, nil, err
	}
	t, err := repo.Where("hash", "=", hashOf(plain)).First(ctx)
	if errors.Is(err, orm.ErrNotFound) {
		return nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, err
	}
	now := s.now().UTC()
	if !t.Active(now) {
		return nil, nil, ErrNotFound
	}
	u, err := s.Administrator(ctx, t.UserID)
	if err != nil {
		return nil, nil, err
	}
	if t.LastUsedAt == nil || now.Sub(*t.LastUsedAt) > 5*time.Minute {
		t.LastUsedAt = &now
		t.ExpiresAt = now.Add(s.cfg.TTL)
		if err := repo.Update(ctx, t); err != nil {
			return nil, nil, err
		}
	}
	return t, u, nil
}

// RevokeToken ends the token itself (the app signing out).
func (s *Service) RevokeToken(ctx context.Context, t *models.AdminToken) error {
	if t.RevokedAt != nil {
		return nil
	}
	repo, err := s.tokens()
	if err != nil {
		return err
	}
	now := s.now().UTC()
	t.RevokedAt = &now
	return repo.Update(ctx, t)
}

// SetAdminByEmail makes the account with the email an administrator, or
// stops it being one (the admin:grant and admin:revoke commands, the
// seeder). Taking the right away ends the account's admin tokens.
func (s *Service) SetAdminByEmail(ctx context.Context, email string, on bool) (*models.User, error) {
	repo, err := s.users()
	if err != nil {
		return nil, err
	}
	u, err := repo.Where("email", "=", strings.ToLower(strings.TrimSpace(email))).First(ctx)
	if errors.Is(err, orm.ErrNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if u.IsAdmin == on {
		return u, nil
	}
	u.IsAdmin = on
	if err := repo.Update(ctx, u); err != nil {
		return nil, err
	}
	if !on {
		if err := s.endAdminTokens(ctx, u.ID); err != nil {
			return nil, err
		}
	}
	return u, nil
}

func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
