// Package vaultapi is the dashboard's client of luna-vault's internal API
// (/internal/v1/…): the developer's vault passphrase and unlocks, the
// vaults of their applications, secrets and the audit log. luna-vault
// trusts the path's application and the X-Luna-User header, so callers
// check that the signed-in developer owns the application first.
package vaultapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"fullstack"
	"fullstack/env"
)

// Config is how the dashboard reaches luna-vault.
type Config struct {
	// URL is luna-vault's internal address, e.g. http://luna-vault:8080.
	// Empty: the Vault section says luna-vault is not connected.
	URL string `env:"LUNA_VAULT_URL"`
	// Token is luna-vault's VAULT_DASHBOARD_TOKEN.
	Token   string        `env:"LUNA_VAULT_TOKEN"`
	Timeout time.Duration `env:"LUNA_VAULT_TIMEOUT" default:"30s"`
}

// ErrNotConfigured: LUNA_VAULT_URL or LUNA_VAULT_TOKEN is not set.
var ErrNotConfigured = errors.New("luna-vault is not connected (LUNA_VAULT_URL, LUNA_VAULT_TOKEN)")

// Error is an answer of luna-vault other than success; Code is its stable
// code (not_found, unlock_required, wrong_passphrase, locked, …).
type Error struct {
	Status      int
	Code        string
	Message     string
	Fields      map[string][]string
	LockedUntil time.Time
}

func (e *Error) Error() string {
	return fmt.Sprintf("luna-vault: %d %s %s", e.Status, e.Code, e.Message)
}

// Is lets errors.Is(err, ErrNotFound) and friends match by code.
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	return ok && t.Code != "" && t.Code == e.Code
}

// Codes worth telling apart.
var (
	ErrNotFound       = &Error{Code: "not_found"}
	ErrNotSetUp       = &Error{Code: "not_set_up"}
	ErrAlreadySetUp   = &Error{Code: "already_set_up"}
	ErrUnlockRequired = &Error{Code: "unlock_required"}
	ErrWrongPassword  = &Error{Code: "wrong_passphrase"}
	ErrLocked         = &Error{Code: "locked"}
	ErrForbidden      = &Error{Code: "forbidden"}
	ErrConflict       = &Error{Code: "conflict"}
	ErrRate           = &Error{Code: "rate"}
	ErrTooMany        = &Error{Code: "too_many"}
)

// Actor is the developer a call is for.
type Actor struct {
	User   string // their id
	IP     string // where they are, for the log
	Unlock string // their unlock token (the cookie), if any
}

// Status is the developer's passphrase and unlock.
type Status struct {
	SetUp              bool       `json:"set_up"`
	Unlocked           bool       `json:"unlocked"`
	UnlockedUntil      *time.Time `json:"unlocked_until"`
	LockedUntil        *time.Time `json:"locked_until"`
	CreatedAt          *time.Time `json:"created_at"`
	PassphraseChanged  *time.Time `json:"passphrase_changed_at"`
	RecoveryCodeIssued *time.Time `json:"recovery_code_issued_at"`
}

// Vault is a vault.
type Vault struct {
	ID        string    `json:"id"`
	AppID     string    `json:"app_id"`
	Name      string    `json:"name"`
	Kind      string    `json:"kind"` // server | sealed
	Role      string    `json:"role"`
	Secrets   int       `json:"secrets"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Field is a field of a secret; a secret field's Value is nil until revealed.
type Field struct {
	Key    string  `json:"key"`
	Value  *string `json:"value"`
	Secret bool    `json:"secret"`
}

// Secret is a secret (Fields only on one secret).
type Secret struct {
	ID          string     `json:"id"`
	VaultID     string     `json:"vault_id"`
	Name        string     `json:"name"`
	Kind        string     `json:"kind"`
	URL         string     `json:"url"`
	Tags        []string   `json:"tags"`
	Version     int        `json:"version"`
	RotateAfter *time.Time `json:"rotate_after"`
	CreatedBy   string     `json:"created_by"`
	UpdatedBy   string     `json:"updated_by"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	Fields      []Field    `json:"fields"`
}

// Due reports whether the secret is past its rotation date.
func (s Secret) Due() bool { return s.RotateAfter != nil && s.RotateAfter.Before(time.Now()) }

// SecretInput is a secret to create or replace.
type SecretInput struct {
	Name        string     `json:"name"`
	Kind        string     `json:"kind"`
	URL         string     `json:"url"`
	Tags        []string   `json:"tags"`
	RotateAfter *time.Time `json:"rotate_after"`
	Fields      []Field    `json:"fields"`
}

// Version is a previous version of a secret.
type Version struct {
	Version   int       `json:"version"`
	UpdatedBy string    `json:"updated_by"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Entry is a line of the audit log.
type Entry struct {
	ID       int64          `json:"id"`
	At       time.Time      `json:"at"`
	Actor    string         `json:"actor"`
	IP       string         `json:"ip"`
	Action   string         `json:"action"`
	AppID    string         `json:"app_id"`
	VaultID  string         `json:"vault_id"`
	SecretID string         `json:"secret_id"`
	Subject  string         `json:"subject"`
	Fields   []string       `json:"fields"`
	OK       bool           `json:"ok"`
	Detail   map[string]any `json:"detail"`
}

// AuditPage is a page of the log, newest first.
type AuditPage struct {
	Items []Entry `json:"items"`
	Next  int64   `json:"next"`
}

// Client calls luna-vault.
type Client struct {
	cfg  Config
	http *http.Client
}

// New makes a client.
func New(cfg Config) *Client {
	cfg.URL = strings.TrimRight(cfg.URL, "/")
	return &Client{cfg: cfg, http: &http.Client{Timeout: cfg.Timeout}}
}

// Provider puts a *Client into the container.
type Provider struct{}

// Register implements fullstack.Provider.
func (Provider) Register(app *fullstack.App) error {
	var cfg Config
	if err := env.Decode(&cfg); err != nil {
		return fmt.Errorf("vaultapi: %w", err)
	}
	fullstack.Set(app, New(cfg))
	return nil
}

// Configured reports whether luna-vault can be called.
func (c *Client) Configured() bool { return c.cfg.URL != "" && c.cfg.Token != "" }

func appPath(app string) string { return "/internal/v1/apps/" + url.PathEscape(app) }

func vaultPath(app, vault string) string { return appPath(app) + "/vaults/" + url.PathEscape(vault) }

func secretPath(app, vault, secret string) string {
	return vaultPath(app, vault) + "/secrets/" + url.PathEscape(secret)
}

func (c *Client) do(ctx context.Context, a Actor, method, path string, in, out any, header ...string) (http.Header, error) {
	if !c.Configured() {
		return nil, ErrNotConfigured
	}
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.cfg.URL+path, body)
	if err != nil {
		return nil, err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bearer "+c.cfg.Token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Luna-User", a.User)
	if a.IP != "" {
		req.Header.Set("X-Luna-Client-IP", a.IP)
	}
	if a.Unlock != "" {
		req.Header.Set("X-Vault-Unlock", a.Unlock)
	}
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if res.StatusCode >= 300 {
		var e struct {
			Error       string              `json:"error"`
			Code        string              `json:"code"`
			Errors      map[string][]string `json:"errors"`
			LockedUntil time.Time           `json:"locked_until"`
		}
		_ = json.Unmarshal(data, &e)
		if e.Error == "" {
			e.Error = http.StatusText(res.StatusCode)
		}
		if e.Code == "" && res.StatusCode == http.StatusNotFound {
			e.Code = "not_found"
		}
		return res.Header, &Error{Status: res.StatusCode, Code: e.Code, Message: e.Error, Fields: e.Errors, LockedUntil: e.LockedUntil}
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return res.Header, fmt.Errorf("luna-vault: %w", err)
		}
	}
	return res.Header, nil
}

/* ---------------- the developer ---------------- */

// Status is the developer's passphrase and unlock.
func (c *Client) Status(ctx context.Context, a Actor) (Status, error) {
	var s Status
	_, err := c.do(ctx, a, "GET", "/internal/v1/me", nil, &s)
	return s, err
}

// Setup sets the passphrase and returns the recovery code.
func (c *Client) Setup(ctx context.Context, a Actor, passphrase string) (string, error) {
	var out struct {
		Code string `json:"recovery_code"`
	}
	_, err := c.do(ctx, a, "POST", "/internal/v1/me/setup", map[string]string{"passphrase": passphrase}, &out)
	return out.Code, err
}

// Unlock checks the passphrase: the unlock token and its end.
func (c *Client) Unlock(ctx context.Context, a Actor, passphrase string) (string, time.Time, error) {
	var out struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	_, err := c.do(ctx, a, "POST", "/internal/v1/me/unlock", map[string]string{"passphrase": passphrase}, &out)
	return out.Token, out.ExpiresAt, err
}

// Lock ends the actor's unlock.
func (c *Client) Lock(ctx context.Context, a Actor) error {
	_, err := c.do(ctx, a, "POST", "/internal/v1/me/lock", nil, nil)
	return err
}

// ChangePassphrase changes the passphrase.
func (c *Client) ChangePassphrase(ctx context.Context, a Actor, current, next string) error {
	_, err := c.do(ctx, a, "POST", "/internal/v1/me/passphrase", map[string]string{"passphrase": current, "new_passphrase": next}, nil)
	return err
}

// Recover sets a new passphrase with the recovery code: the new code.
func (c *Client) Recover(ctx context.Context, a Actor, code, next string) (string, error) {
	var out struct {
		Code string `json:"recovery_code"`
	}
	_, err := c.do(ctx, a, "POST", "/internal/v1/me/recover", map[string]string{"recovery_code": code, "new_passphrase": next}, &out)
	return out.Code, err
}

// NewRecoveryCode replaces the recovery code (unlocked).
func (c *Client) NewRecoveryCode(ctx context.Context, a Actor) (string, error) {
	var out struct {
		Code string `json:"recovery_code"`
	}
	_, err := c.do(ctx, a, "POST", "/internal/v1/me/recovery-code", nil, &out)
	return out.Code, err
}

func auditQuery(before int64, limit int) string {
	q := url.Values{}
	if before > 0 {
		q.Set("before", strconv.FormatInt(before, 10))
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if len(q) == 0 {
		return ""
	}
	return "?" + q.Encode()
}

// MyAudit is what the developer did.
func (c *Client) MyAudit(ctx context.Context, a Actor, before int64, limit int) (AuditPage, error) {
	var p AuditPage
	_, err := c.do(ctx, a, "GET", "/internal/v1/me/audit"+auditQuery(before, limit), nil, &p)
	return p, err
}

/* ---------------- vaults ---------------- */

// Vaults lists an application's vaults the developer is a member of.
func (c *Client) Vaults(ctx context.Context, a Actor, app string) ([]Vault, error) {
	var out struct {
		Items []Vault `json:"items"`
	}
	_, err := c.do(ctx, a, "GET", appPath(app)+"/vaults", nil, &out)
	return out.Items, err
}

// CreateVault makes a vault.
func (c *Client) CreateVault(ctx context.Context, a Actor, app, name, kind string) (Vault, error) {
	var v Vault
	_, err := c.do(ctx, a, "POST", appPath(app)+"/vaults", map[string]string{"name": name, "kind": kind}, &v)
	return v, err
}

// Vault is one vault.
func (c *Client) Vault(ctx context.Context, a Actor, app, id string) (Vault, error) {
	var v Vault
	_, err := c.do(ctx, a, "GET", vaultPath(app, id), nil, &v)
	return v, err
}

// RenameVault renames a vault.
func (c *Client) RenameVault(ctx context.Context, a Actor, app, id, name string) (Vault, error) {
	var v Vault
	_, err := c.do(ctx, a, "PATCH", vaultPath(app, id), map[string]string{"name": name}, &v)
	return v, err
}

// DeleteVault deletes a vault and its secrets.
func (c *Client) DeleteVault(ctx context.Context, a Actor, app, id string) error {
	_, err := c.do(ctx, a, "DELETE", vaultPath(app, id), nil, nil)
	return err
}

// DeleteApp deletes every vault of a deleted application.
func (c *Client) DeleteApp(ctx context.Context, a Actor, app string) error {
	_, err := c.do(ctx, a, "DELETE", appPath(app), nil, nil)
	return err
}

// VaultAudit is a vault's log.
func (c *Client) VaultAudit(ctx context.Context, a Actor, app, id string, before int64, limit int) (AuditPage, error) {
	var p AuditPage
	_, err := c.do(ctx, a, "GET", vaultPath(app, id)+"/audit"+auditQuery(before, limit), nil, &p)
	return p, err
}

/* ---------------- secrets ---------------- */

// Secrets lists a vault's secrets (q searches).
func (c *Client) Secrets(ctx context.Context, a Actor, app, vault, q string) ([]Secret, error) {
	path := vaultPath(app, vault) + "/secrets"
	if q != "" {
		path += "?" + url.Values{"q": {q}}.Encode()
	}
	var out struct {
		Items []Secret `json:"items"`
	}
	_, err := c.do(ctx, a, "GET", path, nil, &out)
	return out.Items, err
}

// Secret is a secret with its fields, secret values hidden.
func (c *Client) Secret(ctx context.Context, a Actor, app, vault, id string) (Secret, error) {
	var s Secret
	_, err := c.do(ctx, a, "GET", secretPath(app, vault, id), nil, &s)
	return s, err
}

// CreateSecret adds a secret.
func (c *Client) CreateSecret(ctx context.Context, a Actor, app, vault string, in SecretInput) (Secret, error) {
	var s Secret
	_, err := c.do(ctx, a, "POST", vaultPath(app, vault)+"/secrets", in, &s)
	return s, err
}

// UpdateSecret replaces a secret; version > 0 is sent as If-Match.
func (c *Client) UpdateSecret(ctx context.Context, a Actor, app, vault, id string, in SecretInput, version int) (Secret, error) {
	var s Secret
	var hdr []string
	if version > 0 {
		hdr = []string{"If-Match", `"` + strconv.Itoa(version) + `"`}
	}
	_, err := c.do(ctx, a, "PUT", secretPath(app, vault, id), in, &s, hdr...)
	return s, err
}

// DeleteSecret deletes a secret.
func (c *Client) DeleteSecret(ctx context.Context, a Actor, app, vault, id string) error {
	_, err := c.do(ctx, a, "DELETE", secretPath(app, vault, id), nil, nil)
	return err
}

// Reveal gives field values (none: every secret field).
func (c *Client) Reveal(ctx context.Context, a Actor, app, vault, id string, fields []string) (map[string]string, error) {
	var out struct {
		Values map[string]string `json:"values"`
	}
	_, err := c.do(ctx, a, "POST", secretPath(app, vault, id)+"/reveal", map[string]any{"fields": fields}, &out)
	return out.Values, err
}

// Versions lists a secret's previous versions.
func (c *Client) Versions(ctx context.Context, a Actor, app, vault, id string) ([]Version, error) {
	var out struct {
		Items []Version `json:"items"`
	}
	_, err := c.do(ctx, a, "GET", secretPath(app, vault, id)+"/versions", nil, &out)
	return out.Items, err
}

// Restore makes a previous version current.
func (c *Client) Restore(ctx context.Context, a Actor, app, vault, id string, version int) (Secret, error) {
	var s Secret
	_, err := c.do(ctx, a, "POST", secretPath(app, vault, id)+"/versions/"+strconv.Itoa(version)+"/restore", nil, &s)
	return s, err
}
