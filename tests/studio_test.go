package tests

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"fullstack"
	apptest "fullstack-testing"
)

func regexpFind(pattern, s string) string {
	m := regexp.MustCompile(pattern).FindStringSubmatch(s)
	if len(m) < 2 {
		return ""
	}
	return m[1]
}

const studioRedirect = "http://localhost:5174/studio/auth/callback"

// pkce is a verifier and its S256 challenge.
func pkce(seed string) (verifier, challenge string) {
	verifier = base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat(seed, 60)))[:64]
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:])
}

func authorizeQuery(challenge, redirect string) url.Values {
	return url.Values{
		"response_type": {"code"}, "client_id": {"luna-studio"}, "redirect_uri": {redirect}, "state": {"st-1"},
		"code_challenge": {challenge}, "code_challenge_method": {"S256"}, "name": {"Luna Studio (laptop)"},
	}
}

// signInStudio runs the whole flow for a signed-in developer and returns the token.
func signInStudio(t *testing.T, app *fullstack.App, c *apptest.Client) string {
	t.Helper()
	verifier, challenge := pkce("a")
	q := authorizeQuery(challenge, studioRedirect)
	q.Set("decision", "allow")
	loc := c.Post("/studio/authorize", q).AssertRedirect().Header().Get("Location")
	u, err := url.Parse(loc)
	if err != nil || u.Scheme+"://"+u.Host+u.Path != studioRedirect || u.Query().Get("state") != "st-1" || u.Query().Get("code") == "" {
		t.Fatalf("back to the studio: %q", loc)
	}
	r := apptest.New(t, app).PostJSON("/studio/token", map[string]string{
		"grant_type": "authorization_code", "code": u.Query().Get("code"), "code_verifier": verifier, "redirect_uri": studioRedirect, "client_id": "luna-studio",
	}).AssertOK().AssertHeader("Cache-Control", "no-store").AssertJSONPath("token_type", "Bearer").AssertJSONPath("developer.email", "ann@example.com")
	tok, _ := r.JSONPath("access_token")
	s, _ := tok.(string)
	if !strings.HasPrefix(s, "lst_") || len(s) != 47 {
		t.Fatalf("token %q", s)
	}
	return s
}

func TestStudioSignIn(t *testing.T) {
	app := newApp(t)
	_, challenge := pkce("a")
	q := authorizeQuery(challenge, studioRedirect)

	// Not signed in to the dashboard: the login comes first, then back here.
	apptest.New(t, app).Get("/studio/authorize?" + q.Encode()).AssertRedirect("/login?redirect=" + url.QueryEscape("/studio/authorize?"+q.Encode()))

	c := developer(t, apptest.New(t, app), "ann@example.com")
	c.Get("/studio/authorize?"+q.Encode()).AssertOK().AssertHeader("X-Frame-Options", "DENY").
		AssertSee("Luna Studio (laptop)", "http://localhost:5174", "ann@example.com", `value="allow"`)

	// Redirects anywhere but the developer's own machine are refused here, without a redirect.
	for _, bad := range []string{"https://evil.example/cb", "http://evil.example:5174/cb", "javascript:alert(1)", "http://localhost.evil.example/cb", "//localhost/cb"} {
		bq := authorizeQuery(challenge, bad)
		c.Get("/studio/authorize?" + bq.Encode()).AssertBadRequest().AssertSee("redirect_uri")
		bq.Set("decision", "allow")
		c.Post("/studio/authorize", bq).AssertBadRequest()
	}
	for _, ok := range []string{"http://127.0.0.1:9000/cb", "http://[::1]:5174/x", "luna-studio://auth/callback", "luna-studio-dev:cb"} {
		c.Get("/studio/authorize?" + authorizeQuery(challenge, ok).Encode()).AssertOK()
	}
	// Other parameters: shown as a problem.
	bq := authorizeQuery(challenge, studioRedirect)
	bq.Set("code_challenge_method", "plain")
	c.Get("/studio/authorize?" + bq.Encode()).AssertBadRequest().AssertSee("S256")
	bq = authorizeQuery("short", studioRedirect)
	c.Get("/studio/authorize?" + bq.Encode()).AssertBadRequest()

	// The answer needs the dashboard's CSRF token (a form of this page).
	dq := authorizeQuery(challenge, studioRedirect)
	dq.Set("decision", "allow")
	c.WithoutCSRF().Post("/studio/authorize", dq).AssertForbidden()
	// Denied: the studio hears it.
	dq.Set("decision", "deny")
	loc := c.Post("/studio/authorize", dq).AssertRedirect().Header().Get("Location")
	if !strings.HasPrefix(loc, studioRedirect+"?") || !strings.Contains(loc, "error=access_denied") || !strings.Contains(loc, "state=st-1") {
		t.Fatalf("denied: %q", loc)
	}

	// Allowed: a code, good once, only with the verifier and the same redirect.
	verifier, _ := pkce("a")
	dq.Set("decision", "allow")
	code := mustCode(t, c.Post("/studio/authorize", dq).AssertRedirect().Header().Get("Location"))
	anon := apptest.New(t, app)
	exchange := func(code, verifier, redirect string) *apptest.Response {
		return anon.PostJSON("/studio/token", map[string]string{"grant_type": "authorization_code", "code": code, "code_verifier": verifier, "redirect_uri": redirect})
	}
	wrong, _ := pkce("b")
	exchange(code, wrong, studioRedirect).AssertBadRequest().AssertJSONPath("error", "invalid_grant")
	// The failed try used the code up.
	exchange(code, verifier, studioRedirect).AssertBadRequest().AssertJSONPath("error", "invalid_grant")
	code = mustCode(t, c.Post("/studio/authorize", dq).AssertRedirect().Header().Get("Location"))
	exchange(code, verifier, "http://localhost:9999/cb").AssertBadRequest().AssertJSONPath("error", "invalid_grant")
	code = mustCode(t, c.Post("/studio/authorize", dq).AssertRedirect().Header().Get("Location"))
	exchange(code, verifier, studioRedirect).AssertOK()
	exchange(code, verifier, studioRedirect).AssertBadRequest()
	// A form works too; other grants are refused.
	code = mustCode(t, c.Post("/studio/authorize", dq).AssertRedirect().Header().Get("Location"))
	anon.Post("/studio/token", url.Values{"grant_type": {"authorization_code"}, "code": {code}, "code_verifier": {verifier}, "redirect_uri": {studioRedirect}}).AssertOK()
	anon.PostJSON("/studio/token", map[string]string{"grant_type": "password"}).AssertBadRequest().AssertJSONPath("error", "unsupported_grant_type")
	anon.PostJSON("/studio/token", map[string]string{"grant_type": "authorization_code", "client_id": "other"}).AssertUnauthorized().AssertJSONPath("error", "invalid_client")
}

func mustCode(t *testing.T, loc string) string {
	t.Helper()
	u, err := url.Parse(loc)
	if err != nil || u.Query().Get("code") == "" {
		t.Fatalf("no code in %q", loc)
	}
	return u.Query().Get("code")
}

func TestStudioAPI(t *testing.T) {
	pages := newFakePages(t)
	forms := newFakeForms(t)
	app := newApp(t)
	c := developer(t, apptest.New(t, app), "ann@example.com")
	id := createApp(t, c, "Shop")
	tok := signInStudio(t, app, c)
	studio := apptest.New(t, app).WithToken(tok)

	studio.GetJSON("/studio/v1/me").AssertOK().AssertJSONPath("email", "ann@example.com")
	studio.GetJSON("/studio/v1/apps").AssertOK().AssertJSONCount("items", 1).AssertJSONPath("items.0.id", id).AssertJSONPath("items.0.name", "Shop")

	// The site editor's API, as the dashboard's editor has it, without a CSRF token (no cookies here).
	pid := "0b0f7a52-9a64-4c55-8a51-6c7a1f1e2d3c"
	studio.WithHeader("If-Match", `"2"`).PutJSON("/studio/v1/apps/"+id+"/pages/api/editor/pages/"+pid, map[string]any{"name": "Home"}).
		AssertOK().AssertHeader("ETag", `"3"`).AssertJSONPath("forwarded", "editor/pages/"+pid)
	got := pages.last()
	if got.Method != "PUT" || got.Path != "/internal/v1/apps/"+id+"/editor/pages/"+pid || got.IfMatch != `"2"` || got.Cookie != "" {
		t.Fatalf("forwarded %+v", got)
	}
	n := pages.count()
	studio.GetJSON("/studio/v1/apps/" + id + "/pages/api/healthz").AssertNotFound()

	// The forms' store too.
	studio.PutJSON("/studio/v1/apps/"+id+"/forms/api/forms/contact", map[string]any{"name": "Contact"}).AssertCreated().AssertHeader("ETag", `"1"`)
	if got := forms.last(); got.Path != "/internal/v1/apps/"+id+"/forms/contact" || got.Cookie != "" {
		t.Fatalf("forwarded %+v", got)
	}

	// Someone else's application; no token; a bad one; a session cookie alone.
	other := developer(t, apptest.New(t, app), "eve@example.com")
	otherApp := createApp(t, other, "Eve's")
	studio.GetJSON("/studio/v1/apps/" + otherApp + "/pages/api/editor/pages").AssertNotFound()
	apptest.New(t, app).GetJSON("/studio/v1/apps").AssertUnauthorized().AssertHeader("WWW-Authenticate", `Bearer realm="luna-studio"`)
	apptest.New(t, app).WithToken("lst_" + strings.Repeat("x", 43)).GetJSON("/studio/v1/apps").AssertUnauthorized()
	c.GetJSON("/studio/v1/apps").AssertUnauthorized()
	if pages.count() != n {
		t.Fatal("luna-pages was asked for refused requests")
	}

	// The list of signed-in studios, and signing one out there.
	r := c.Get("/studio/tokens").AssertOK().AssertSee("Luna Studio (laptop)", "http://localhost:5174")
	m := regexpFind(`/studio/tokens/([0-9a-f-]{36})/revoke`, r.Text())
	if m == "" {
		t.Fatal("no revoke form")
	}
	other.Post("/studio/tokens/"+m+"/revoke", nil).AssertNotFound()
	c.Post("/studio/tokens/"+m+"/revoke", nil).AssertRedirect("/studio/tokens?revoked=1")
	studio.GetJSON("/studio/v1/apps").AssertUnauthorized()
	c.Get("/studio/tokens").AssertOK().AssertSee("No studio is signed in.")

	// The studio signing itself out.
	tok2 := signInStudio(t, app, c)
	s2 := apptest.New(t, app).WithToken(tok2)
	s2.GetJSON("/studio/v1/me").AssertOK()
	s2.PostJSON("/studio/revoke", nil).AssertStatus(http.StatusNoContent)
	s2.GetJSON("/studio/v1/me").AssertUnauthorized()
}
