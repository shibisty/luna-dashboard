package tests

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	apptest "fullstack-testing"

	"luna-dashboard/app/http/controllers"
)

const vaultToken = "vault-token-for-tests"

// fakeVault is luna-vault's internal API, enough for the dashboard: one
// developer's passphrase, an unlock token, vaults and secrets in memory.
type fakeVault struct {
	mu      sync.Mutex
	pass    map[string]string // user → passphrase
	unlocks map[string]string // token → user
	vaults  map[string]map[string]any
	secrets map[string]map[string]any // id → {vault, name, kind, fields: []map}
	calls   []fakeCall
	locked  []string // tokens locked
	n       int
}

func newFakeVault(t *testing.T) *fakeVault {
	t.Helper()
	f := &fakeVault{pass: map[string]string{}, unlocks: map[string]string{}, vaults: map[string]map[string]any{}, secrets: map[string]map[string]any{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	t.Setenv("LUNA_VAULT_URL", srv.URL)
	t.Setenv("LUNA_VAULT_TOKEN", vaultToken)
	return f
}

func (f *fakeVault) id() string {
	f.n++
	return "aaaaaaaa-0000-4000-8000-" + strings.Repeat("0", 12-len(itoa(f.n))) + itoa(f.n)
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func (f *fakeVault) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, fakeCall{Method: r.Method, Path: r.URL.Path, Cookie: r.Header.Get("Cookie"), CSRF: r.Header.Get("X-Vault-Unlock")})
	w.Header().Set("Content-Type", "application/json")
	send := func(code int, v any) { w.WriteHeader(code); _ = json.NewEncoder(w).Encode(v) }
	if r.Header.Get("Authorization") != "Bearer "+vaultToken {
		send(401, map[string]string{"error": "no"})
		return
	}
	user := r.Header.Get("X-Luna-User")
	unlocked := f.unlocks[r.Header.Get("X-Vault-Unlock")] == user && user != ""
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	str := func(k string) string { s, _ := body[k].(string); return s }
	needUnlock := func() bool {
		if !unlocked {
			send(403, map[string]string{"error": "Unlock first.", "code": "unlock_required"})
			return false
		}
		return true
	}
	p := r.URL.Path
	switch {
	case p == "/internal/v1/me":
		_, set := f.pass[user]
		out := map[string]any{"set_up": set, "unlocked": unlocked}
		if set {
			out["created_at"] = "2026-12-01T10:00:00Z"
		}
		if unlocked {
			out["unlocked_until"] = "2099-01-01T10:15:00Z"
		}
		send(200, out)
	case p == "/internal/v1/me/setup":
		if _, set := f.pass[user]; set {
			send(409, map[string]string{"code": "already_set_up", "error": "set"})
			return
		}
		f.pass[user] = str("passphrase")
		send(201, map[string]string{"recovery_code": "ABCDE-FGHIJ-KLMNO-PQRST-UVWXY"})
	case p == "/internal/v1/me/unlock":
		if f.pass[user] == "" || f.pass[user] != str("passphrase") {
			send(403, map[string]string{"code": "wrong_passphrase", "error": "Wrong passphrase."})
			return
		}
		tok := "token-" + f.id()
		f.unlocks[tok] = user
		send(200, map[string]string{"token": tok, "expires_at": "2099-01-01T10:15:00Z"})
	case p == "/internal/v1/me/lock":
		f.locked = append(f.locked, r.Header.Get("X-Vault-Unlock"))
		delete(f.unlocks, r.Header.Get("X-Vault-Unlock"))
		w.WriteHeader(204)
	case strings.HasSuffix(p, "/vaults") && r.Method == "POST":
		app := strings.Split(p, "/")[4]
		v := map[string]any{"id": f.id(), "app_id": app, "name": str("name"), "kind": str("kind"), "role": "owner", "secrets": 0, "created_at": "2026-12-04T10:00:00Z", "updated_at": "2026-12-04T10:00:00Z"}
		f.vaults[v["id"].(string)] = v
		send(201, v)
	case strings.HasSuffix(p, "/vaults"):
		app := strings.Split(p, "/")[4]
		items := []any{}
		for _, v := range f.vaults {
			if v["app_id"] == app {
				items = append(items, v)
			}
		}
		send(200, map[string]any{"items": items})
	default:
		seg := strings.Split(strings.TrimPrefix(p, "/internal/v1/apps/"), "/")
		if len(seg) < 3 || seg[1] != "vaults" || f.vaults[seg[2]] == nil {
			send(404, map[string]string{"code": "not_found", "error": "Not found."})
			return
		}
		v := f.vaults[seg[2]]
		rest := seg[3:]
		switch {
		case len(rest) == 0:
			send(200, v)
		case len(rest) == 1 && rest[0] == "secrets" && r.Method == "POST":
			if !needUnlock() {
				return
			}
			s := map[string]any{"id": f.id(), "vault_id": v["id"], "name": str("name"), "kind": str("kind"), "url": str("url"), "tags": []any{}, "version": 1,
				"fields": body["fields"], "created_at": "2026-12-04T10:00:00Z", "updated_at": "2026-12-04T10:00:00Z"}
			f.secrets[s["id"].(string)] = s
			send(201, s)
		case len(rest) == 1 && rest[0] == "secrets":
			items := []any{}
			for _, s := range f.secrets {
				if s["vault_id"] == v["id"] {
					items = append(items, map[string]any{"id": s["id"], "name": s["name"], "kind": s["kind"], "url": s["url"], "version": s["version"], "updated_at": s["updated_at"]})
				}
			}
			send(200, map[string]any{"items": items})
		case len(rest) >= 2 && rest[0] == "secrets" && f.secrets[rest[1]] != nil:
			s := f.secrets[rest[1]]
			switch {
			case len(rest) == 2 && r.Method == "GET":
				if !needUnlock() {
					return
				}
				masked := []any{}
				for _, x := range s["fields"].([]any) {
					m := map[string]any{}
					for k, v := range x.(map[string]any) {
						m[k] = v
					}
					if m["secret"] == true {
						m["value"] = nil
					}
					masked = append(masked, m)
				}
				out := map[string]any{}
				for k, v := range s {
					out[k] = v
				}
				out["fields"] = masked
				send(200, out)
			case len(rest) == 3 && rest[2] == "reveal":
				if !needUnlock() {
					return
				}
				values := map[string]string{}
				for _, x := range s["fields"].([]any) {
					m := x.(map[string]any)
					values[m["key"].(string)], _ = m["value"].(string)
				}
				send(200, map[string]any{"values": values})
			case len(rest) == 3 && rest[2] == "versions":
				send(200, map[string]any{"items": []any{}})
			default:
				send(404, map[string]string{"code": "not_found"})
			}
		default:
			send(404, map[string]string{"code": "not_found"})
		}
	}
}

func (f *fakeVault) callsTo(path string) []fakeCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []fakeCall
	for _, c := range f.calls {
		if c.Path == path {
			out = append(out, c)
		}
	}
	return out
}

func TestVault(t *testing.T) {
	fv := newFakeVault(t)
	app := newApp(t)
	c := developer(t, apptest.New(t, app), "ann@example.com")
	id := createApp(t, c, "Shop")

	// The section asks for a passphrase first.
	c.Get("/vault").AssertOK().AssertSee("Set a vault passphrase first", `href="/vault/setup"`)
	c.Post("/vault/setup", url.Values{"passphrase": {"short"}, "passphrase_confirmation": {"short"}}).AssertUnprocessable().AssertSee("at least 12 characters")
	c.Post("/vault/setup", url.Values{"passphrase": {"long enough phrase"}, "passphrase_confirmation": {"other phrase here"}}).AssertUnprocessable().AssertSee("do not match")
	c.Post("/vault/setup", url.Values{"passphrase": {"secret-password"}, "passphrase_confirmation": {"secret-password"}}).AssertUnprocessable().AssertSee("other than your login password")
	r := c.Post("/vault/setup", url.Values{"passphrase": {"correct horse battery"}, "passphrase_confirmation": {"correct horse battery"}}).AssertOK().
		AssertSee("ABCDE-FGHIJ-KLMNO-PQRST-UVWXY").AssertHeader("Cache-Control", "no-store")
	ck := cookieOf(r, controllers.VaultUnlockCookie)
	if ck == nil || !ck.HttpOnly || !ck.Secure || ck.SameSite != http.SameSiteStrictMode || ck.Path != "/" || ck.MaxAge <= 0 {
		t.Fatalf("unlock cookie: %+v", ck)
	}
	var sent []string
	for _, p := range fv.pass {
		sent = append(sent, p)
	}
	if len(sent) != 1 || sent[0] != "correct horse battery" {
		t.Fatalf("passphrase sent for %v", fv.pass)
	}

	// A vault in the project; another developer's project is refused.
	c.Post("/vault", url.Values{"project": {"nope"}, "name": {"X"}, "kind": {"sealed"}}).AssertUnprocessable().AssertSee("Choose a project.")
	r = c.Post("/vault", url.Values{"project": {id}, "name": {"Admin logins"}, "kind": {"sealed"}}).AssertStatus(http.StatusSeeOther)
	vaultURL := r.Header().Get("Location")
	if !strings.HasPrefix(vaultURL, "/apps/"+id+"/vault/") {
		t.Fatalf("redirect %q", vaultURL)
	}
	vaultURL = strings.TrimSuffix(vaultURL, "?done=created")
	c.Get("/vault").AssertOK().AssertSee("Admin logins", "Unlocked until")
	c.Get(vaultURL).AssertOK().AssertSee("Admin logins", "No secrets yet.")
	developer(t, apptest.New(t, app), "bob@example.com").Get(vaultURL).AssertNotFound()

	// A secret: values go to luna-vault, never back into the page.
	r = c.Post(vaultURL+"/secrets", url.Values{"name": {"Panel"}, "kind": {"login"}, "url": {"https://admin.test"},
		"fk.0": {"username"}, "fv.0": {"root"}, "fk.1": {"password"}, "fv.1": {"hunter2-secret"}, "fs.1": {"1"}, "fk.2": {""}, "fv.2": {""}}).AssertStatus(http.StatusSeeOther)
	secretURL := strings.TrimSuffix(r.Header().Get("Location"), "?done=saved")
	page := c.Get(secretURL).AssertOK().AssertSee("Panel", "root", "••••••••", `data-reveal="`+secretURL+`/reveal"`).AssertDontSee("hunter2-secret")
	page.AssertHeader("Cache-Control", "no-store")

	// Reveal: JSON with the CSRF header only; the unlock token goes along.
	c.WithoutCSRF().PostJSON(secretURL+"/reveal", map[string]any{"fields": []string{"password"}}).AssertForbidden()
	c.PostJSON(secretURL+"/reveal", map[string]any{"fields": []string{"password"}}).AssertOK().AssertJSONPath("values.password", "hunter2-secret")
	calls := fv.callsTo(strings.Replace(secretURL, "/apps/"+id+"/vault/", "/internal/v1/apps/"+id+"/vaults/", 1) + "/reveal")
	if len(calls) != 1 || !strings.HasPrefix(calls[0].CSRF, "token-") || calls[0].Cookie != "" {
		t.Fatalf("reveal forwarded: %+v", calls)
	}

	// Logging out locks the vault.
	c.Post("/logout", nil).AssertRedirect("/")
	if len(fv.locked) != 1 || !strings.HasPrefix(fv.locked[0], "token-") {
		t.Fatalf("locked on logout: %v", fv.locked)
	}

	// Without an unlock, pages send to the unlock form and come back.
	c = apptest.New(t, app)
	login(t, c, "ann@example.com", false)
	c.Get(secretURL).AssertRedirect(unlockPath(secretURL))
	r = c.PostJSON(secretURL+"/reveal", map[string]any{"fields": []string{"password"}}).AssertForbidden().AssertJSONPath("code", "unlock_required")
	c.Get(unlockPath(secretURL)).AssertOK().AssertSee("Unlock the vault", `value="`+secretURL+`"`)
	c.Post("/vault/unlock", url.Values{"passphrase": {"wrong one"}, "back": {secretURL}}).AssertUnprocessable().AssertSee("Wrong passphrase.")
	c.Post("/vault/unlock", url.Values{"passphrase": {"correct horse battery"}, "back": {"https://evil.test/"}}).AssertRedirect("/vault")
	c.Post("/vault/unlock", url.Values{"passphrase": {"correct horse battery"}, "back": {secretURL}}).AssertRedirect(secretURL)
	c.Get(secretURL).AssertOK()

	// Russian.
	c.WithHeader("Accept-Language", "ru").Get("/vault").AssertOK().AssertSee("Хранилище", "Открыто до")
}

func unlockPath(back string) string { return "/vault/unlock?" + url.Values{"back": {back}}.Encode() }

func TestVaultWithoutLunaVault(t *testing.T) {
	t.Setenv("LUNA_VAULT_URL", "")
	app := newApp(t)
	c := developer(t, apptest.New(t, app), "ann@example.com")
	c.Get("/vault").AssertStatus(http.StatusBadGateway).AssertSee("luna-vault is not connected")
}
