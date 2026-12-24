package tests

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"fullstack"
	apptest "fullstack-testing"

	"luna-dashboard/app/admin"
	"luna-dashboard/app/locale"
)

const adminRedirect = "http://127.0.0.1:53124/callback"

func adminQuery(challenge, redirect string) url.Values {
	return url.Values{
		"response_type": {"code"}, "client_id": {"luna-admin"}, "redirect_uri": {redirect}, "state": {"st-9"},
		"code_challenge": {challenge}, "code_challenge_method": {"S256"}, "name": {"Luna Admin (desk)"},
	}
}

// makeAdmin gives the account the administrator right, as admin:grant does.
func makeAdmin(t *testing.T, app *fullstack.App, email string) {
	t.Helper()
	svc, err := fullstack.Make[*admin.Service](app)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetAdminByEmail(context.Background(), email, true); err != nil {
		t.Fatal(err)
	}
}

// signInAdmin runs the whole flow for a signed-in administrator and
// returns a client that calls /admin/v1 with the token.
func signInAdmin(t *testing.T, app *fullstack.App, c *apptest.Client) (*apptest.Client, string) {
	t.Helper()
	verifier, challenge := pkce("k")
	q := adminQuery(challenge, adminRedirect)
	q.Set("decision", "allow")
	loc := c.Post("/admin/authorize", q).AssertRedirect().Header().Get("Location")
	u, err := url.Parse(loc)
	if err != nil || u.Scheme+"://"+u.Host+u.Path != adminRedirect || u.Query().Get("state") != "st-9" || u.Query().Get("code") == "" {
		t.Fatalf("back to the app: %q", loc)
	}
	r := apptest.New(t, app).PostJSON("/admin/token", map[string]string{
		"grant_type": "authorization_code", "code": u.Query().Get("code"), "code_verifier": verifier, "redirect_uri": adminRedirect, "client_id": "luna-admin",
	}).AssertOK().AssertHeader("Cache-Control", "no-store").AssertJSONPath("token_type", "Bearer")
	tok, _ := r.JSONPath("access_token")
	s, _ := tok.(string)
	if !strings.HasPrefix(s, "lat_") || len(s) != 47 {
		t.Fatalf("token %q", s)
	}
	return apptest.New(t, app).WithToken(s), s
}

func jsonID(t *testing.T, r *apptest.Response, path string) int64 {
	t.Helper()
	v, ok := r.JSONPath(path)
	f, isNum := v.(float64)
	if !ok || !isNum {
		t.Fatalf("%s: %v in %s", path, v, r.Text())
	}
	return int64(f)
}

func TestAdminSignIn(t *testing.T) {
	app := newApp(t)
	_, challenge := pkce("k")
	q := adminQuery(challenge, adminRedirect)

	// Not signed in to the dashboard: the login comes first, then back here.
	apptest.New(t, app).Get("/admin/authorize?" + q.Encode()).AssertRedirect("/login?redirect=" + url.QueryEscape("/admin/authorize?"+q.Encode()))

	// A developer who is not an administrator: a refusal page, no code.
	dev := developer(t, apptest.New(t, app), "dev@example.com")
	dev.Get("/admin/authorize?" + q.Encode()).AssertForbidden().AssertSee("dev@example.com is not an administrator").AssertDontSee(`value="allow"`)
	aq := adminQuery(challenge, adminRedirect)
	aq.Set("decision", "allow")
	dev.Post("/admin/authorize", aq).AssertForbidden()

	c := developer(t, apptest.New(t, app), "root@example.com")
	makeAdmin(t, app, "root@example.com")
	c.Get("/admin/authorize?"+q.Encode()).AssertOK().AssertHeader("X-Frame-Options", "DENY").
		AssertSee("Luna Admin (desk)", "http://127.0.0.1:53124", "root@example.com", `value="allow"`)

	// Only loopback http redirects: no other hosts and no custom schemes.
	for _, bad := range []string{"https://evil.example/cb", "http://evil.example:5174/cb", "luna-admin://cb", "luna-studio://cb", "http://localhost.evil.example/cb", "https://127.0.0.1/cb"} {
		bq := adminQuery(challenge, bad)
		c.Get("/admin/authorize?" + bq.Encode()).AssertBadRequest().AssertSee("redirect_uri")
		bq.Set("decision", "allow")
		c.Post("/admin/authorize", bq).AssertBadRequest()
	}
	// The studio's client id is not this client; the studio does not take this one.
	bq := adminQuery(challenge, adminRedirect)
	bq.Set("client_id", "luna-studio")
	c.Get("/admin/authorize?" + bq.Encode()).AssertBadRequest()
	sq := authorizeQuery(challenge, studioRedirect)
	sq.Set("client_id", "luna-admin")
	c.Get("/studio/authorize?" + sq.Encode()).AssertBadRequest()

	// The answer needs the dashboard's CSRF token; a denial is told to the app.
	c.WithoutCSRF().Post("/admin/authorize", aq).AssertForbidden()
	dq := adminQuery(challenge, adminRedirect)
	dq.Set("decision", "deny")
	if loc := c.Post("/admin/authorize", dq).AssertRedirect().Header().Get("Location"); !strings.Contains(loc, "error=access_denied") || !strings.Contains(loc, "state=st-9") {
		t.Fatalf("denied: %q", loc)
	}

	// A code works once, with the verifier and the same redirect.
	verifier, _ := pkce("k")
	anon := apptest.New(t, app)
	exchange := func(code, verifier, redirect string) *apptest.Response {
		return anon.PostJSON("/admin/token", map[string]string{"grant_type": "authorization_code", "code": code, "code_verifier": verifier, "redirect_uri": redirect})
	}
	wrong, _ := pkce("z")
	code := mustCode(t, c.Post("/admin/authorize", aq).AssertRedirect().Header().Get("Location"))
	exchange(code, wrong, adminRedirect).AssertBadRequest().AssertJSONPath("error", "invalid_grant")
	exchange(code, verifier, adminRedirect).AssertBadRequest()
	code = mustCode(t, c.Post("/admin/authorize", aq).AssertRedirect().Header().Get("Location"))
	exchange(code, verifier, "http://127.0.0.1:1/other").AssertBadRequest().AssertJSONPath("error", "invalid_grant")
	// A code of the admin flow is not a studio code, and the other way round.
	code = mustCode(t, c.Post("/admin/authorize", aq).AssertRedirect().Header().Get("Location"))
	anon.PostJSON("/studio/token", map[string]string{"grant_type": "authorization_code", "code": code, "code_verifier": verifier, "redirect_uri": adminRedirect}).AssertBadRequest()
	anon.PostJSON("/admin/token", map[string]string{"grant_type": "password"}).AssertBadRequest().AssertJSONPath("error", "unsupported_grant_type")

	api, token := signInAdmin(t, app, c)
	api.GetJSON("/admin/v1/me").AssertOK().AssertHeader("Cache-Control", "no-store").
		AssertJSONPath("email", "root@example.com").AssertJSONPath("dashboard.services.auth", false)

	// No token, a wrong one, a studio token, a session cookie: no way in.
	apptest.New(t, app).GetJSON("/admin/v1/me").AssertUnauthorized()
	apptest.New(t, app).WithToken("lat_" + strings.Repeat("x", 43)).GetJSON("/admin/v1/me").AssertUnauthorized()
	studioToken := signInStudioAs(t, app, c)
	apptest.New(t, app).WithToken(studioToken).GetJSON("/admin/v1/developers").AssertUnauthorized()
	c.GetJSON("/admin/v1/developers").AssertUnauthorized()
	// And the admin token is not a studio token.
	apptest.New(t, app).WithToken(token).GetJSON("/studio/v1/me").AssertUnauthorized()

	// The right is checked on every call: taken away, the token stops working at once.
	svc, _ := fullstack.Make[*admin.Service](app)
	if _, err := svc.SetAdminByEmail(context.Background(), "root@example.com", false); err != nil {
		t.Fatal(err)
	}
	api.GetJSON("/admin/v1/me").AssertUnauthorized() // its tokens were ended with the right
	makeAdmin(t, app, "root@example.com")
	api.GetJSON("/admin/v1/me").AssertUnauthorized()

	// Signing out ends the token.
	api, _ = signInAdmin(t, app, c)
	api.GetJSON("/admin/v1/me").AssertOK()
	api.PostJSON("/admin/revoke", nil).AssertNoContent()
	api.GetJSON("/admin/v1/me").AssertUnauthorized()
}

// signInStudioAs is signInStudio for any account (that one checks ann's email).
func signInStudioAs(t *testing.T, app *fullstack.App, c *apptest.Client) string {
	t.Helper()
	verifier, challenge := pkce("s")
	q := authorizeQuery(challenge, studioRedirect)
	q.Set("decision", "allow")
	code := mustCode(t, c.Post("/studio/authorize", q).AssertRedirect().Header().Get("Location"))
	r := apptest.New(t, app).PostJSON("/studio/token", map[string]string{
		"grant_type": "authorization_code", "code": code, "code_verifier": verifier, "redirect_uri": studioRedirect,
	}).AssertOK()
	tok, _ := r.JSONPath("access_token")
	s, _ := tok.(string)
	return s
}

func TestAdminDirectory(t *testing.T) {
	fa := newFakeAuth(t)
	app := newApp(t)
	root := developer(t, apptest.New(t, app), "root@example.com")
	makeAdmin(t, app, "root@example.com")
	ann := developer(t, apptest.New(t, app), "ann@example.com")
	bob := developer(t, apptest.New(t, app), "bob@example.com")
	shop := createApp(t, ann, "Shop")
	blog := createApp(t, ann, "Blog")
	createApp(t, bob, "Bob's site")
	key := createKey(t, ann, shop, url.Values{"name": {"Backend"}, "kind": {"server"}, "scopes": {"auth:login"}})
	createKey(t, ann, shop, url.Values{"name": {"Second"}, "kind": {"server"}, "scopes": {"pages:read"}})
	api, _ := signInAdmin(t, app, root)

	// Every developer, with counts; a developer's own login never shows the others.
	r := api.GetJSON("/admin/v1/developers").AssertOK().AssertJSONPath("total", 3.0).AssertJSONCount("items", 3)
	r.AssertJSONPath("items.0.email", "bob@example.com").AssertJSONPath("items.2.email", "root@example.com").AssertJSONPath("items.2.is_admin", true)
	if strings.Contains(r.Text(), "password") {
		t.Fatalf("a password in the list: %s", r.Text())
	}
	r = api.GetJSON("/admin/v1/developers?q=ANN").AssertOK().AssertJSONCount("items", 1).
		AssertJSONPath("items.0.projects", 2.0).AssertJSONPath("items.0.active_keys", 2.0).AssertJSONPath("items.0.blocked", false)
	annID := jsonID(t, r, "items.0.id")
	bobID := jsonID(t, api.GetJSON("/admin/v1/developers?q=bob@").AssertOK(), "items.0.id")
	rootID := jsonID(t, api.GetJSON("/admin/v1/me").AssertOK(), "id")
	api.GetJSON("/admin/v1/developers?q=%25").AssertOK().AssertJSONCount("items", 0) // % is a character, not a wildcard
	api.GetJSON("/admin/v1/developers?status=admins").AssertOK().AssertJSONCount("items", 1)
	api.GetJSON("/admin/v1/developers?sort=projects&dir=desc").AssertOK().AssertJSONPath("items.0.email", "ann@example.com")
	api.GetJSON("/admin/v1/developers?sort=email&per_page=2&page=2").AssertOK().AssertJSONCount("items", 1).
		AssertJSONPath("items.0.email", "root@example.com").AssertJSONPath("last_page", 2.0)
	api.GetJSON("/admin/v1/developers?sort=id%3Bdrop+table+users").AssertOK().AssertJSONCount("items", 3)

	api.GetJSON(fmt.Sprintf("/admin/v1/developers/%d", annID)).AssertOK().AssertJSONPath("developer.email", "ann@example.com").
		AssertJSONCount("projects", 2).AssertJSONPath("projects.0.name", "Blog").AssertJSONPath("access.sessions", 1.0)
	api.GetJSON("/admin/v1/developers/999999").AssertNotFound()
	api.GetJSON("/admin/v1/developers/abc").AssertNotFound()

	// Every project, with its owner.
	api.GetJSON("/admin/v1/projects").AssertOK().AssertJSONPath("total", 3.0).AssertJSONPath("items.0.name", "Bob's site").AssertJSONPath("items.0.owner_email", "bob@example.com")
	api.GetJSON("/admin/v1/projects?q=shop").AssertOK().AssertJSONCount("items", 1).AssertJSONPath("items.0.id", shop).AssertJSONPath("items.0.active_keys", 2.0)
	api.GetJSON("/admin/v1/projects?q="+shop[:13]).AssertOK().AssertJSONCount("items", 1)
	api.GetJSON(fmt.Sprintf("/admin/v1/projects?owner=%d", annID)).AssertOK().AssertJSONCount("items", 2)
	r = api.GetJSON("/admin/v1/projects/"+shop).AssertOK().AssertJSONPath("project.name", "Shop").AssertJSONPath("project.owner_email", "ann@example.com").
		AssertJSONCount("keys", 2).AssertJSONPath("keys.1.name", "Backend").AssertJSONPath("keys.1.active", true)
	if strings.Contains(r.Text(), key) || strings.Contains(r.Text(), "hash") {
		t.Fatalf("a key or its hash in the answer: %s", r.Text())
	}
	keyID, _ := r.JSONPath("keys.1.id")
	api.GetJSON("/admin/v1/projects/not-a-uuid").AssertNotFound()
	api.GetJSON("/admin/v1/projects/00000000-0000-4000-8000-000000000000").AssertNotFound()

	// The numbers.
	r = api.GetJSON("/admin/v1/overview").AssertOK().AssertJSONPath("overview.developers", 3.0).AssertJSONPath("overview.projects", 3.0).
		AssertJSONPath("overview.admins", 1.0).AssertJSONPath("overview.active_keys", 2.0).AssertJSONPath("overview.empty_accounts", 1.0).
		AssertJSONPath("overview.signups_7d", 3.0).AssertJSONCount("overview.signups_by_day", 30).AssertJSONPath("overview.signups_by_day.29.count", 3.0).
		AssertJSONCount("overview.recent_projects", 3).AssertJSONPath("services.auth", true).AssertJSONPath("services.pages", false)

	// Usage: luna-auth answers, the others are not connected.
	fa.users[shop] = []*fakeUser{
		{ID: "00000000-0000-4000-8000-000000000001", Email: "u1@shop.example", CreatedAt: "2026-11-11T10:00:00Z", UpdatedAt: "2026-11-11T10:00:00Z", data: map[string]string{"plan": "pro"}},
		{ID: "00000000-0000-4000-8000-000000000002", Email: "u2@shop.example", CreatedAt: "2026-11-11T10:00:00Z", UpdatedAt: "2026-11-11T10:00:00Z", data: map[string]string{}},
	}
	api.GetJSON("/admin/v1/projects/"+shop+"/usage").AssertOK().AssertJSONPath("usage.auth.connected", true).AssertJSONPath("usage.auth.data.users", 2.0).
		AssertJSONPath("usage.files.connected", false).AssertJSONMissing("usage.files.data")

	// The end users of a project.
	api.GetJSON("/admin/v1/projects/"+shop+"/users").AssertOK().AssertJSONPath("total", 2.0).AssertJSONPath("items.0.email", "u1@shop.example")
	api.GetJSON("/admin/v1/projects/"+blog+"/users").AssertOK().AssertJSONCount("items", 0)
	api.GetJSON("/admin/v1/projects/"+shop+"/users/00000000-0000-4000-8000-000000000001").AssertOK().AssertJSONPath("user.email", "u1@shop.example").AssertJSONPath("data.plan", "pro")
	api.GetJSON("/admin/v1/projects/" + blog + "/users/00000000-0000-4000-8000-000000000001").AssertNotFound()
	api.PostJSON("/admin/v1/projects/"+shop+"/users/00000000-0000-4000-8000-000000000002/delete", map[string]string{"confirm": "wrong"}).AssertStatus(409)
	api.PostJSON("/admin/v1/projects/"+shop+"/users/00000000-0000-4000-8000-000000000002/delete", map[string]string{"confirm": "u2@shop.example"}).AssertNoContent()
	api.GetJSON("/admin/v1/projects/"+shop+"/users").AssertOK().AssertJSONPath("total", 1.0)

	// Revoking a key: introspection stops answering for it.
	introspect(apptest.New(t, app), key).AssertOK().AssertJSONPath("active", true)
	api.PostJSON(fmt.Sprintf("/admin/v1/projects/%s/keys/%v/revoke", blog, keyID), nil).AssertNotFound() // another project's key
	api.PostJSON(fmt.Sprintf("/admin/v1/projects/%s/keys/%v/revoke", shop, keyID), nil).AssertNoContent()
	introspect(apptest.New(t, app), key).AssertOK().AssertJSONPath("active", false)
	api.GetJSON("/admin/v1/projects/"+shop).AssertOK().AssertJSONPath("project.active_keys", 1.0).AssertJSONPath("keys.1.active", false)

	// What the administrator may not do to themselves or to other administrators.
	api.PostJSON(fmt.Sprintf("/admin/v1/developers/%d/block", rootID), nil).AssertStatus(409)
	api.PostJSON(fmt.Sprintf("/admin/v1/developers/%d/admin", rootID), map[string]bool{"admin": false}).AssertStatus(409)
	api.PostJSON(fmt.Sprintf("/admin/v1/developers/%d/delete", rootID), map[string]string{"confirm": "root@example.com"}).AssertStatus(409)
	api.PostJSON(fmt.Sprintf("/admin/v1/developers/%d/admin", bobID), map[string]bool{"admin": true}).AssertOK().AssertJSONPath("developer.is_admin", true)
	api.PostJSON(fmt.Sprintf("/admin/v1/developers/%d/block", bobID), nil).AssertStatus(409)
	api.PostJSON(fmt.Sprintf("/admin/v1/developers/%d/delete", bobID), map[string]string{"confirm": "bob@example.com"}).AssertStatus(409)
	bobAPI, _ := signInAdmin(t, app, bob)
	bobAPI.GetJSON("/admin/v1/overview").AssertOK()
	api.PostJSON(fmt.Sprintf("/admin/v1/developers/%d/admin", bobID), map[string]bool{"admin": false}).AssertOK().AssertJSONPath("developer.is_admin", false)
	bobAPI.GetJSON("/admin/v1/overview").AssertUnauthorized()
	api.PostJSON(fmt.Sprintf("/admin/v1/developers/%d/admin", bobID), map[string]string{}).AssertUnprocessable()

	// Deleting needs the name or the email typed.
	api.PostJSON("/admin/v1/projects/"+blog+"/delete", map[string]string{"confirm": "blog?"}).AssertStatus(409)
	api.PostJSON("/admin/v1/projects/"+blog+"/delete", map[string]string{"confirm": "Blog"}).AssertNoContent()
	api.GetJSON("/admin/v1/projects/" + blog).AssertNotFound()
	ann.Get("/apps/" + blog).AssertNotFound()
	api.PostJSON(fmt.Sprintf("/admin/v1/developers/%d/delete", bobID), nil).AssertStatus(409)
	api.PostJSON(fmt.Sprintf("/admin/v1/developers/%d/delete", bobID), map[string]string{"confirm": "Bob@Example.com"}).AssertNoContent()
	api.GetJSON(fmt.Sprintf("/admin/v1/developers/%d", bobID)).AssertNotFound()
	api.GetJSON("/admin/v1/projects").AssertOK().AssertJSONPath("total", 1.0) // Bob's site went with him
	bob.Get("/apps").AssertRedirect()                                         // and so did his session

	// The log has every change, newest first, and nothing from reading.
	r = api.GetJSON("/admin/v1/audit").AssertOK().AssertJSONPath("total", 6.0).AssertJSONPath("items.0.action", "developer.delete").
		AssertJSONPath("items.0.target", "bob@example.com").AssertJSONPath("items.0.admin_email", "root@example.com").AssertJSONPath("items.0.detail.projects", 1.0).
		AssertJSONPath("items.1.action", "project.delete").AssertJSONPath("items.5.action", "user.delete")
	api.GetJSON("/admin/v1/audit?q=key.revoke").AssertOK().AssertJSONCount("items", 1).AssertJSONPath("items.0.detail.project", "Shop")
	_ = r
}

func TestAdminBlocksAnAccount(t *testing.T) {
	app := newApp(t)
	root := developer(t, apptest.New(t, app), "root@example.com")
	makeAdmin(t, app, "root@example.com")
	ann := developer(t, apptest.New(t, app), "ann@example.com")
	shop := createApp(t, ann, "Shop")
	key := createKey(t, ann, shop, url.Values{"name": {"Backend"}, "kind": {"server"}, "scopes": {"auth:login"}})
	studioToken := signInStudio(t, app, ann)
	api, _ := signInAdmin(t, app, root)
	annID := jsonID(t, api.GetJSON("/admin/v1/developers?q=ann").AssertOK(), "items.0.id")
	path := fmt.Sprintf("/admin/v1/developers/%d", annID)

	api.GetJSON(path).AssertOK().AssertJSONPath("access.sessions", 1.0).AssertJSONCount("access.signins", 1).AssertJSONPath("access.signins.0.kind", "studio")
	ann.Get("/apps").AssertOK()
	apptest.New(t, app).WithToken(studioToken).GetJSON("/studio/v1/me").AssertOK()
	introspect(apptest.New(t, app), key).AssertOK().AssertJSONPath("active", true)

	// Signing out everywhere: the account can log in again.
	api.PostJSON(path+"/signout", nil).AssertOK()
	ann.Get("/apps").AssertRedirect()
	apptest.New(t, app).WithToken(studioToken).GetJSON("/studio/v1/me").AssertUnauthorized()
	login(t, ann, "ann@example.com", true)
	ann.Get("/apps").AssertOK()
	studioToken = signInStudio(t, app, ann)

	// Blocked: signed out, no login, no studio, the keys are refused.
	api.PostJSON(path+"/block", map[string]string{"reason": "  spam \n pages "}).AssertOK().
		AssertJSONPath("developer.blocked", true).AssertJSONPath("developer.blocked_reason", "spam pages")
	ann.Get("/apps").AssertRedirect()
	apptest.New(t, app).WithToken(studioToken).GetJSON("/studio/v1/me").AssertUnauthorized()
	introspect(apptest.New(t, app), key).AssertOK().AssertJSONPath("active", false)
	fresh := apptest.New(t, app)
	fresh.Get("/login")
	fresh.Post("/login", url.Values{"email": {"ann@example.com"}, "password": {"secret-password"}}).AssertUnprocessable().AssertSee("This account is blocked")
	fresh.Get("/apps").AssertRedirect()
	api.GetJSON("/admin/v1/developers?status=blocked").AssertOK().AssertJSONCount("items", 1)
	api.GetJSON("/admin/v1/developers?status=active").AssertOK().AssertJSONCount("items", 1)
	api.GetJSON("/admin/v1/overview").AssertOK().AssertJSONPath("overview.blocked", 1.0)
	// A blocked account cannot be made an administrator.
	api.PostJSON(path+"/admin", map[string]bool{"admin": true}).AssertStatus(409)

	// Unblocked: the login and the keys work again (the key was not revoked).
	api.PostJSON(path+"/unblock", nil).AssertOK().AssertJSONPath("developer.blocked", false).AssertJSONPath("developer.blocked_reason", "")
	login(t, fresh, "ann@example.com", false)
	fresh.Get("/apps").AssertOK().AssertSee("Shop")
	introspect(apptest.New(t, app), key).AssertOK().AssertJSONPath("active", true)
	api.GetJSON(path).AssertOK().AssertJSONPath("developer.projects", 1.0)
	api.GetJSON("/admin/v1/audit").AssertOK().AssertJSONPath("items.0.action", "developer.unblock").AssertJSONPath("items.1.detail.reason", "spam pages")
}

func TestAdminPageInRussian(t *testing.T) {
	app := newApp(t)
	c := developer(t, apptest.New(t, app), "dev@example.com")
	c.SetCookie(locale.LangCookie, "ru")
	_, challenge := pkce("k")
	q := adminQuery(challenge, adminRedirect)
	c.Get("/admin/authorize?"+q.Encode()).AssertForbidden().AssertSee("Вход в Luna Admin", "не является администратором")
	makeAdmin(t, app, "dev@example.com")
	c.Get("/admin/authorize?"+q.Encode()).AssertOK().AssertSee("просит доступ к управлению этим дашбордом", "Разрешить")
}
