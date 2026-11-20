// Package formsapi is the dashboard's client of luna-forms' internal API
// (/internal/v1/apps/{app}/…): the forms the page editor makes with
// grapesjs-forms (its REST store goes through the dashboard), and what
// visitors sent through them. luna-forms trusts the path's application, so
// callers check that the signed-in developer owns it first.
package formsapi

import (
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

// Config is how the dashboard reaches luna-forms.
type Config struct {
	// URL is luna-forms' internal address, e.g. http://luna-forms:8080.
	// Empty: the editor keeps forms in the browser and the submissions
	// pages say luna-forms is not connected.
	URL string `env:"LUNA_FORMS_URL"`
	// Token is luna-forms' LUNA_DASHBOARD_TOKEN (one of LUNA_SERVICE_TOKENS).
	Token   string        `env:"LUNA_FORMS_TOKEN"`
	Timeout time.Duration `env:"LUNA_FORMS_TIMEOUT" default:"1m"`
}

// ErrNotConfigured: LUNA_FORMS_URL or LUNA_FORMS_TOKEN is not set.
var ErrNotConfigured = errors.New("luna-forms is not connected (LUNA_FORMS_URL, LUNA_FORMS_TOKEN)")

// ErrNotFound: no such form or submission.
var ErrNotFound = errors.New("not found")

// Error is an answer of luna-forms other than success and 404.
type Error struct {
	Status  int
	Message string
}

func (e *Error) Error() string { return fmt.Sprintf("luna-forms: %d %s", e.Status, e.Message) }

// Field is a field of a form (grapesjs-forms' JSON; what the dashboard shows).
type Field struct {
	ID    string `json:"id"`
	Type  string `json:"type"`
	Name  string `json:"name"`
	Label string `json:"label,omitempty"`
	Text  string `json:"text,omitempty"`
}

// Title is the field's label, or its name.
func (f Field) Title() string {
	if f.Label != "" {
		return f.Label
	}
	return f.Name
}

// Input reports whether the field sends something.
func (f Field) Input() bool { return f.Type != "heading" && f.Type != "paragraph" }

// Form is a form.
type Form struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Fields    []Field   `json:"fields"`
	Version   int       `json:"version"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Inputs are the fields that send something.
func (f Form) Inputs() []Field {
	var out []Field
	for _, x := range f.Fields {
		if x.Input() {
			out = append(out, x)
		}
	}
	return out
}

// Submission is what a visitor sent.
type Submission struct {
	ID        string         `json:"id"`
	FormID    string         `json:"form_id"`
	Data      map[string]any `json:"data"`
	Meta      map[string]any `json:"meta"`
	CreatedAt time.Time      `json:"created_at"`
}

// Page is a page of submissions.
type Page struct {
	Items []Submission `json:"items"`
	Total int          `json:"total"`
}

// Info is where an application's sites post.
type Info struct {
	SubmitURL  string `json:"submit_url"`
	RuntimeURL string `json:"runtime_url"`
	Files      bool   `json:"files"`
}

// Client calls luna-forms.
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
		return fmt.Errorf("formsapi: %w", err)
	}
	fullstack.Set(app, New(cfg))
	return nil
}

// Configured reports whether luna-forms can be called.
func (c *Client) Configured() bool { return c.cfg.URL != "" && c.cfg.Token != "" }

func base(app string) string { return "/internal/v1/apps/" + url.PathEscape(app) }

/* ---------------- the editor's requests ---------------- */

// Allowed reports whether the editor (grapesjs-forms' RestFormStore, the
// developer's own forms) may reach a path of luna-forms through the
// dashboard: its whole admin API, and info.
func Allowed(method, path string) bool {
	seg := strings.Split(path, "/")
	for _, s := range seg {
		if s == "" || s == "." || s == ".." {
			return false
		}
	}
	get, post, put, del := method == http.MethodGet, method == http.MethodPost, method == http.MethodPut, method == http.MethodDelete
	switch {
	case len(seg) == 1 && seg[0] == "info":
		return get
	case len(seg) == 1 && seg[0] == "forms":
		return get
	case len(seg) == 2 && seg[0] == "forms":
		return get || put || del
	case len(seg) == 3 && seg[0] == "forms" && seg[2] == "submissions":
		return get || post
	case len(seg) == 4 && seg[0] == "forms" && seg[2] == "submissions":
		return del
	}
	return false
}

var (
	forwardIn  = []string{"Accept", "Content-Type", "Content-Length", "If-Match"}
	forwardOut = []string{"Content-Type", "ETag"}
)

// MaxBody is the largest request the editor sends (a form; the preview's
// submission with files).
const MaxBody = 26 << 20

// Forward sends one editor request to luna-forms' internal API for the
// application and copies the answer back.
func (c *Client) Forward(w http.ResponseWriter, r *http.Request, app, path string) error {
	if !c.Configured() {
		return ErrNotConfigured
	}
	target := c.cfg.URL + base(app) + "/" + path
	if r.URL.RawQuery != "" {
		target += "?" + r.URL.RawQuery
	}
	var body io.Reader
	if r.Body != nil && r.Method != http.MethodGet && r.Method != http.MethodHead {
		body = http.MaxBytesReader(w, r.Body, MaxBody)
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, target, body)
	if err != nil {
		return err
	}
	for _, h := range forwardIn {
		if v := r.Header.Get(h); v != "" {
			req.Header.Set(h, v)
		}
	}
	if req.Body != nil && r.ContentLength > 0 {
		req.ContentLength = r.ContentLength
	}
	req.Header.Set("Authorization", "Bearer "+c.cfg.Token)
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	for _, h := range forwardOut {
		if v := res.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(res.StatusCode)
	_, err = io.Copy(w, res.Body)
	return err
}

/* ---------------- the dashboard's pages ---------------- */

// Info is where the application's sites post.
func (c *Client) Info(ctx context.Context, app string) (Info, error) {
	var i Info
	err := c.do(ctx, http.MethodGet, base(app)+"/info", &i)
	return i, err
}

// Forms lists the application's forms.
func (c *Client) Forms(ctx context.Context, app string) ([]Form, error) {
	var out struct {
		Items []Form `json:"items"`
	}
	err := c.do(ctx, http.MethodGet, base(app)+"/forms", &out)
	return out.Items, err
}

// Form is one form.
func (c *Client) Form(ctx context.Context, app, id string) (Form, error) {
	var f Form
	err := c.do(ctx, http.MethodGet, base(app)+"/forms/"+url.PathEscape(id), &f)
	return f, err
}

// Submissions of a form, newest first.
func (c *Client) Submissions(ctx context.Context, app, form string, limit, offset int) (Page, error) {
	q := url.Values{"limit": {strconv.Itoa(limit)}, "offset": {strconv.Itoa(offset)}}
	var p Page
	err := c.do(ctx, http.MethodGet, base(app)+"/forms/"+url.PathEscape(form)+"/submissions?"+q.Encode(), &p)
	return p, err
}

// DeleteSubmission removes a submission and its files.
func (c *Client) DeleteSubmission(ctx context.Context, app, form, id string) error {
	return c.do(ctx, http.MethodDelete, base(app)+"/forms/"+url.PathEscape(form)+"/submissions/"+url.PathEscape(id), nil)
}

// DeleteForm removes a form with its submissions.
func (c *Client) DeleteForm(ctx context.Context, app, id string) error {
	return c.do(ctx, http.MethodDelete, base(app)+"/forms/"+url.PathEscape(id), nil)
}

func (c *Client) do(ctx context.Context, method, path string, out any) error {
	if !c.Configured() {
		return ErrNotConfigured
	}
	req, err := http.NewRequestWithContext(ctx, method, c.cfg.URL+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.cfg.Token)
	req.Header.Set("Accept", "application/json")
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 32<<20))
	if err != nil {
		return err
	}
	switch {
	case res.StatusCode == http.StatusNotFound:
		return ErrNotFound
	case res.StatusCode >= 300:
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(data, &e)
		if e.Error == "" {
			e.Error = http.StatusText(res.StatusCode)
		}
		return &Error{Status: res.StatusCode, Message: e.Error}
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("luna-forms: %w", err)
		}
	}
	return nil
}
