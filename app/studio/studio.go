// Package studio signs editors outside the dashboard in: luna-studio on a
// developer's computer (and later its desktop and mobile apps) gets a token
// with which it edits the developer's applications' sites and their files
// through the dashboard, as the dashboard's own editor does.
//
// The flow is OAuth 2.0's authorization code with PKCE (RFC 7636), with
// one fixed client (luna-studio) and redirects only to the developer's own
// machine (http://localhost:<port>, http://127.0.0.1:<port>, [::1]) or to
// the desktop app's scheme (luna-studio:):
//
//  1. the studio sends the browser to GET /studio/authorize with a code
//     challenge; the developer signs in here (as usual) and allows it;
//  2. the dashboard sends the browser back to the studio with a code
//     (one use, a minute);
//  3. the studio exchanges the code and its verifier at POST /studio/token
//     for a token (`lst_` + 43 characters), kept here as a SHA-256 only;
//  4. the studio calls /studio/v1/… with `Authorization: Bearer`.
//
// Tokens live DASHBOARD_STUDIO_TTL (30 days) after their last use and are
// listed at /studio/tokens, where the developer revokes them.
package studio

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"fullstack"
	database "fullstack-orm"
	"fullstack/env"
	"orm"

	"luna-dashboard/app/models"
)

// ClientID is the one client: luna-studio, in any of its forms.
const ClientID = "luna-studio"

// TokenPrefix starts every studio token (so a leaked one is recognised).
const TokenPrefix = "lst_"

// Errors of the flow, as OAuth names them (the token endpoint sends them).
var (
	ErrInvalidRequest = errors.New("invalid_request")
	ErrInvalidClient  = errors.New("invalid_client")
	ErrInvalidGrant   = errors.New("invalid_grant")
	ErrNotFound       = errors.New("not found")
)

// Config sets the lifetimes.
type Config struct {
	// A token works this long after its last use.
	TTL time.Duration `env:"DASHBOARD_STUDIO_TTL" default:"720h"`
	// A code must be exchanged within this.
	CodeTTL time.Duration `env:"DASHBOARD_STUDIO_CODE_TTL" default:"1m"`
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

// Provider registers *studio.Service.
type Provider struct{}

// Register implements fullstack.Provider.
func (Provider) Register(app *fullstack.App) error {
	fullstack.Provide(app, func(app *fullstack.App) (*Service, error) {
		var cfg Config
		if err := env.Decode(&cfg); err != nil {
			return nil, fmt.Errorf("studio: %w", err)
		}
		return New(app, cfg), nil
	})
	return nil
}

// New makes the service (tests set cfg directly).
func New(app *fullstack.App, cfg Config) *Service {
	if cfg.TTL <= 0 {
		cfg.TTL = 720 * time.Hour
	}
	if cfg.CodeTTL <= 0 {
		cfg.CodeTTL = time.Minute
	}
	return &Service{app: app, cfg: cfg, now: time.Now, codes: map[string]grant{}}
}

// TTL is how long a token lives after its last use.
func (s *Service) TTL() time.Duration { return s.cfg.TTL }

func (s *Service) repo() (*orm.Repository[models.StudioToken], error) {
	return database.Repo[models.StudioToken](s.app)
}

// Request is an authorization request as the studio sends it.
type Request struct {
	ResponseType, ClientID, RedirectURI, State, Challenge, Method, Name string
}

var appScheme = regexp.MustCompile(`^luna-studio(-[a-z0-9]+)?:`)

// CheckRedirect accepts the studio's callback on the developer's machine:
// http on a loopback host with any port and path, or the desktop app's
// own scheme. It returns what the token list shows as the client.
func CheckRedirect(raw string) (string, bool) {
	if len(raw) > 1000 {
		return "", false
	}
	if appScheme.MatchString(raw) {
		return raw[:strings.IndexByte(raw, ':')+1], true
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Fragment != "" || u.Opaque != "" {
		return "", false
	}
	host := u.Hostname()
	if host != "localhost" {
		ip := net.ParseIP(host)
		if ip == nil || !ip.IsLoopback() {
			return "", false
		}
	}
	return "http://" + u.Host, true
}

// Check validates a request; the error says which parameter is wrong.
// The redirect is checked first: a request with a bad one must not send
// the browser anywhere.
func (r Request) Check() (client string, err error) {
	client, ok := CheckRedirect(r.RedirectURI)
	if !ok {
		return "", fmt.Errorf("%w: redirect_uri must be http://localhost:<port>/… or luna-studio:…", ErrInvalidRequest)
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

// DisplayName is what the studio called itself, cleaned for showing.
func (r Request) DisplayName() string {
	n := strings.Join(strings.Fields(r.Name), " ")
	if n == "" {
		n = "Luna Studio"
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

// Grant makes a one-use code for an allowed request.
func (s *Service) Grant(userID int64, r Request) (string, error) {
	if _, err := r.Check(); err != nil {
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
func (s *Service) Exchange(ctx context.Context, code, verifier, redirect string) (string, *models.StudioToken, error) {
	s.mu.Lock()
	g, ok := s.codes[hashOf(code)]
	delete(s.codes, hashOf(code))
	s.mu.Unlock()
	if !ok || s.now().Sub(g.at) > s.cfg.CodeTTL {
		return "", nil, fmt.Errorf("%w: the code is unknown, used or expired", ErrInvalidGrant)
	}
	if g.redirect != redirect {
		return "", nil, fmt.Errorf("%w: redirect_uri differs from the authorization request", ErrInvalidGrant)
	}
	sum := sha256.Sum256([]byte(verifier))
	if len(verifier) < 43 || len(verifier) > 128 || subtle.ConstantTimeCompare([]byte(base64.RawURLEncoding.EncodeToString(sum[:])), []byte(g.challenge)) != 1 {
		return "", nil, fmt.Errorf("%w: code_verifier does not match the challenge", ErrInvalidGrant)
	}
	client, _ := CheckRedirect(redirect)
	repo, err := s.repo()
	if err != nil {
		return "", nil, err
	}
	plain := TokenPrefix + random(32)
	now := s.now().UTC()
	t := &models.StudioToken{PublicID: newUUID(), UserID: g.userID, Name: g.name, Client: client, Hash: hashOf(plain), ExpiresAt: now.Add(s.cfg.TTL), LastUsedAt: &now}
	if err := repo.Create(ctx, t); err != nil {
		return "", nil, err
	}
	return plain, t, nil
}

// Verify finds the active token; its life is extended (at most every few
// minutes, to spare the database a write per request).
func (s *Service) Verify(ctx context.Context, plain string) (*models.StudioToken, error) {
	if !strings.HasPrefix(plain, TokenPrefix) || len(plain) != len(TokenPrefix)+43 {
		return nil, ErrNotFound
	}
	repo, err := s.repo()
	if err != nil {
		return nil, err
	}
	t, err := repo.Where("hash", "=", hashOf(plain)).First(ctx)
	if errors.Is(err, orm.ErrNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()
	if !t.Active(now) {
		return nil, ErrNotFound
	}
	if t.LastUsedAt == nil || now.Sub(*t.LastUsedAt) > 5*time.Minute {
		t.LastUsedAt = &now
		t.ExpiresAt = now.Add(s.cfg.TTL)
		if err := repo.Update(ctx, t); err != nil {
			return nil, err
		}
	}
	return t, nil
}

// TokensOf lists a developer's active tokens, newest first.
func (s *Service) TokensOf(ctx context.Context, userID int64) ([]models.StudioToken, error) {
	repo, err := s.repo()
	if err != nil {
		return nil, err
	}
	all, err := repo.Where("user_id", "=", userID).OrderByDesc("id").Get(ctx)
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()
	out := make([]models.StudioToken, 0, len(all))
	for _, t := range all {
		if t.Active(now) {
			out = append(out, t)
		}
	}
	return out, nil
}

// Revoke ends a developer's token by its public id.
func (s *Service) Revoke(ctx context.Context, userID int64, publicID string) error {
	repo, err := s.repo()
	if err != nil {
		return err
	}
	t, err := repo.Where("public_id", "=", publicID).Where("user_id", "=", userID).First(ctx)
	if errors.Is(err, orm.ErrNotFound) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	return s.revoke(ctx, repo, t)
}

// RevokeToken ends the token itself (the studio signing out).
func (s *Service) RevokeToken(ctx context.Context, t *models.StudioToken) error {
	repo, err := s.repo()
	if err != nil {
		return err
	}
	return s.revoke(ctx, repo, t)
}

func (s *Service) revoke(ctx context.Context, repo *orm.Repository[models.StudioToken], t *models.StudioToken) error {
	if t.RevokedAt != nil {
		return nil
	}
	now := s.now().UTC()
	t.RevokedAt = &now
	return repo.Update(ctx, t)
}

func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
