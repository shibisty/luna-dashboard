package tests

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	apptest "fullstack-testing"
)

const formsToken = "forms-token"

// fakeForms is luna-forms' internal API, enough for the dashboard.
type fakeForms struct {
	mu    sync.Mutex
	forms map[string]map[string]any // id → form
	subs  map[string][]map[string]any
	calls []fakeCall
}

func newFakeForms(t *testing.T) *fakeForms {
	t.Helper()
	f := &fakeForms{forms: map[string]map[string]any{}, subs: map[string][]map[string]any{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	t.Setenv("LUNA_FORMS_URL", srv.URL)
	t.Setenv("LUNA_FORMS_TOKEN", formsToken)
	return f
}

func (f *fakeForms) last() fakeCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[len(f.calls)-1]
}

func (f *fakeForms) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, fakeCall{Method: r.Method, Path: r.URL.Path, Cookie: r.Header.Get("Cookie"), CSRF: r.Header.Get("X-CSRF-Token")})
	w.Header().Set("Content-Type", "application/json")
	if r.Header.Get("Authorization") != "Bearer "+formsToken {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	rest, ok := strings.CutPrefix(r.URL.Path, "/internal/v1/apps/")
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	seg := strings.Split(rest, "/")[1:]
	send := func(code int, v any) { w.WriteHeader(code); _ = json.NewEncoder(w).Encode(v) }
	switch {
	case len(seg) == 1 && seg[0] == "info":
		send(200, map[string]any{"submit_url": "https://forms.test/submit/" + strings.Split(rest, "/")[0], "runtime_url": "https://forms.test/runtime.js", "files": true})
	case len(seg) == 1 && seg[0] == "forms":
		items := []any{}
		for _, x := range f.forms {
			items = append(items, x)
		}
		send(200, map[string]any{"items": items})
	case len(seg) == 2 && seg[0] == "forms":
		id := seg[1]
		switch r.Method {
		case http.MethodPut:
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			old, had := f.forms[id]
			if m := r.Header.Get("If-Match"); m != "" && (!had || m != `"`+jsonNum(old["version"])+`"`) {
				send(412, map[string]any{"error": "changed"})
				return
			}
			v := 1.0
			if had {
				v = old["version"].(float64) + 1
			}
			body["id"], body["version"] = id, v
			body["created_at"], body["updated_at"] = "2026-11-20T10:00:00Z", "2026-11-20T10:00:00Z"
			f.forms[id] = body
			w.Header().Set("ETag", `"`+jsonNum(v)+`"`)
			send(map[bool]int{true: 200, false: 201}[had], body)
		case http.MethodDelete:
			delete(f.forms, id)
			w.WriteHeader(204)
		default:
			x, ok := f.forms[id]
			if !ok {
				send(404, map[string]any{"error": "not found"})
				return
			}
			send(200, x)
		}
	case len(seg) == 3 && seg[2] == "submissions":
		items := f.subs[seg[1]]
		if items == nil {
			items = []map[string]any{}
		}
		lim := len(items)
		if r.URL.Query().Get("limit") == "1" && lim > 1 {
			lim = 1
		}
		send(200, map[string]any{"items": items[:lim], "total": len(items)})
	case len(seg) == 4 && seg[2] == "submissions" && r.Method == http.MethodDelete:
		list := f.subs[seg[1]]
		for i, s := range list {
			if s["id"] == seg[3] {
				f.subs[seg[1]] = append(list[:i], list[i+1:]...)
				w.WriteHeader(204)
				return
			}
		}
		send(404, map[string]any{"error": "not found"})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func jsonNum(v any) string { b, _ := json.Marshal(v); return string(b) }

func TestFormsEditorAPI(t *testing.T) {
	fm := newFakeForms(t)
	newFakePages(t)
	app := newApp(t)
	c := developer(t, apptest.New(t, app), "ann@example.com")
	id := createApp(t, c, "Shop")
	api := "/apps/" + id + "/forms/api"

	// grapesjs-forms' REST store, through the dashboard with the service
	// token and without the developer's cookies; ETag and If-Match pass.
	form := map[string]any{"name": "Contact", "fields": []any{map[string]any{"id": "f1", "type": "email", "name": "email", "label": "Email"}}}
	c.PutJSON(api+"/forms/contact", form).AssertCreated().AssertHeader("ETag", `"1"`).AssertHeader("Cache-Control", "no-store")
	if last := fm.last(); last.Cookie != "" || last.CSRF != "" || last.Path != "/internal/v1/apps/"+id+"/forms/contact" {
		t.Fatalf("forwarded: %+v", last)
	}
	c.WithHeader("If-Match", `"7"`).PutJSON(api+"/forms/contact", form).AssertStatus(http.StatusPreconditionFailed)
	c.WithHeader("If-Match", `"1"`).PutJSON(api+"/forms/contact", form).AssertOK().AssertHeader("ETag", `"2"`)
	c.GetJSON(api+"/forms").AssertOK().AssertJSONCount("items", 1)

	// Only the store's paths; nothing without the CSRF header or for
	// another developer.
	c.GetJSON(api + "/forms/contact/x").AssertNotFound()
	c.WithoutCSRF().PutJSON(api+"/forms/contact", form).AssertForbidden()
	developer(t, apptest.New(t, app), "bob@example.com").GetJSON(api + "/forms").AssertNotFound()

	// The editor is told where its forms live and where sites post.
	c.Get("/apps/"+id+"/pages").AssertOK().AssertSee(`"forms":{"api":"`+api+`"`, `"submitUrl":"https://forms.test/submit/`+id+`"`)
}

func TestSubmissions(t *testing.T) {
	fm := newFakeForms(t)
	app := newApp(t)
	c := developer(t, apptest.New(t, app), "ann@example.com")
	id := createApp(t, c, "Shop")
	fm.forms["contact"] = map[string]any{"id": "contact", "name": "Contact us", "version": 1.0, "fields": []any{
		map[string]any{"id": "h", "type": "heading", "name": "h", "text": "Hi"},
		map[string]any{"id": "a", "type": "email", "name": "email", "label": "Email"},
		map[string]any{"id": "b", "type": "file", "name": "cv", "label": "CV"},
		map[string]any{"id": "c", "type": "checkbox", "name": "agree"},
	}}
	fm.forms["empty"] = map[string]any{"id": "empty", "name": "Newsletter", "version": 1.0, "fields": []any{}}
	fm.subs["contact"] = []map[string]any{
		{"id": "s2", "form_id": "contact", "created_at": "2026-11-20T12:00:00Z", "data": map[string]any{"email": "=cmd()", "agree": true, "cv": []any{map[string]any{"id": "file-1", "name": "cv.pdf"}}}, "meta": map[string]any{"url": "https://shop.test/contact"}},
		{"id": "s1", "form_id": "contact", "created_at": "2026-11-19T12:00:00Z", "data": map[string]any{"email": "ann@x.test"}, "meta": map[string]any{"preview": true}},
	}

	// The sidebar's list: forms with counts, the newest first.
	r := c.Get("/forms").AssertOK().AssertSee("Contact us", "Newsletter", "Email, CV, agree", "2026-11-20 12:00", "/apps/"+id+"/submissions/contact")
	before(t, r, "Contact us", "Newsletter")
	c.Get("/forms?q=news").AssertOK().AssertSee("Newsletter").AssertDontSee("Contact us")
	c.Get("/submissions?q=news").AssertRedirect("/forms?q=news") // the old address

	// A form's submissions: a column per field, files linked to luna-files.
	page := "/apps/" + id + "/submissions/contact"
	c.Get(page).AssertOK().AssertSee("Contact us", "=cmd()", "ann@x.test", `href="/apps/`+id+`/files/file/file-1"`, "cv.pdf", "✓", "Preview", "https://shop.test/contact").AssertDontSee(">Hi<")
	c.Get("/apps/" + id + "/submissions/nope").AssertNotFound()

	// CSV: formulas defused, files by name.
	csv := c.Get(page + "/export").AssertOK().AssertHeader("Content-Type", "text/csv; charset=utf-8")
	body, _ := io.ReadAll(csv.Body)
	if s := string(body); !strings.HasPrefix(s, "\ufeffid,created_at,email,cv,agree,page,url\n") || !strings.Contains(s, "s2,2026-11-20T12:00:00Z,'=cmd(),cv.pdf,✓,,https://shop.test/contact") {
		t.Fatalf("csv: %q", s)
	}

	// Deleting a submission.
	c.Post(page+"/s1/delete", nil).AssertRedirect(page + "?done=deleted")
	if len(fm.subs["contact"]) != 1 {
		t.Fatalf("left: %v", fm.subs["contact"])
	}
	c.Get(page+"?done=deleted").AssertOK().AssertSee("The submission was deleted.").AssertDontSee("ann@x.test")

	// Another developer sees none of it.
	other := developer(t, apptest.New(t, app), "bob@example.com")
	other.Get(page).AssertNotFound()
	other.Get("/forms").AssertOK().AssertDontSee("Contact us")
}

func TestSubmissionsWithoutLunaForms(t *testing.T) {
	t.Setenv("LUNA_FORMS_URL", "")
	newFakePages(t)
	app := newApp(t)
	c := developer(t, apptest.New(t, app), "ann@example.com")
	id := createApp(t, c, "Shop")
	c.Get("/apps/" + id + "/submissions/contact").AssertStatus(http.StatusBadGateway).AssertSee("LUNA_FORMS_URL")
	c.GetJSON("/apps/" + id + "/forms/api/forms").AssertStatus(http.StatusBadGateway)
	c.Get("/apps/"+id+"/pages").AssertOK().AssertSee(`"forms":null`)
	c.Get("/forms").AssertOK().AssertSee("luna-forms is not connected")
}
