// Package controllers holds the HTTP handlers.
package controllers

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"fullstack"
	auth "fullstack-passport"
	"fullstack-validation"
	"fullstack/web"

	"luna-dashboard/app/apps"
	"luna-dashboard/app/locale"
	"luna-dashboard/app/site"
)

// page is the data every page gets: the app name, the developer (User, and
// Me, which a page's own User cannot hide), the CSRF field, the language
// (L.T translates) and the theme. Errors, DataErrors, Message and Notice
// come from the code in English and are translated here.
func page(app *fullstack.App, c *web.Ctx, extra map[string]any) map[string]any {
	l := locale.Detect(c.R)
	data := map[string]any{
		"App": app.Config.Name, "CSRFField": auth.CSRFField(c),
		"L": l, "Lang": l, "Langs": locale.All, "Theme": locale.Theme(c.R),
		"Back": backURL(c.R), "InApps": strings.HasPrefix(c.R.URL.Path, "/apps"),
		"Year": time.Now().Year(), "LangBack": map[string]string{},
	}
	// Google Analytics (GOOGLE_ANALYTICS_ID) and Google Tag Manager
	// (GOOGLE_TAG_MANAGER_ID), loaded only once the visitor accepted the
	// cookie banner (luna_consent). Never on the vault's pages: a tag
	// manager can load any script, and a script there could read revealed
	// secrets.
	if cfg := site.FromEnv(app.Config.URL); (cfg.AnalyticsID != "" || cfg.TagManagerID != "") && !vaultPath(c.R.URL.Path) {
		data["Tracking"] = true
		data["Analytics"] = cfg.AnalyticsID
		data["TagManager"] = cfg.TagManagerID
		data["Consent"] = ""
		if ck, err := c.R.Cookie(ConsentCookie); err == nil && (ck.Value == "granted" || ck.Value == "denied") {
			data["Consent"] = ck.Value
		}
	}
	if u, ok := auth.User(c); ok {
		data["User"] = u
		data["Me"] = u
		data["Initials"] = initials(u.Name, u.Email)
		shell(app, c, l, data)
	}
	for k, v := range extra {
		switch v := v.(type) {
		case validation.Errors:
			data[k] = l.Errors(v)
		case string:
			if k == "Message" || k == "Notice" {
				data[k] = l.Msg(v)
			} else {
				data[k] = v
			}
		default:
			data[k] = v
		}
	}
	return data
}

// shell adds the frame's data for a signed-in developer: the projects,
// the current one, the sidebar's sections, the top bar's search.
func shell(app *fullstack.App, c *web.Ctx, l *locale.Lang, data map[string]any) {
	path := c.R.URL.Path
	section := sectionOf(path)
	data["Section"] = section
	if ck, err := c.R.Cookie(SidebarCookie); err == nil && ck.Value == "mini" {
		data["Mini"] = true
	}
	if svc, err := fullstack.Make[*apps.Service](app); err == nil {
		if uid, err := userID(c); err == nil {
			if list, err := svc.AppsOf(c.Context(), uid); err == nil {
				data["Projects"] = list
				if p := currentProject(c.R, list); p != nil {
					data["Project"] = p
				}
			}
		}
	}
	links := make([]SectionLink, len(sections))
	for i, s := range sections {
		links[i] = SectionLink{Key: s.Key, Path: s.Path, Title: l.T(s.Title), Icon: s.Icon, Active: s.Key == section}
	}
	data["Sections"] = links
	s, ok := searchOf[section]
	if !ok {
		s = searchOf["pages"]
	}
	s.Placeholder = l.T(s.Placeholder)
	s.Query = c.Query("q")
	s.Keep = map[string]string{}
	// On a project's own pages the search stays in that project.
	if id := appInPath(path); id != "" {
		switch section {
		case "users":
			s.Action = "/apps/" + id + "/users"
		case "pages":
			s.Action = "/apps/" + id + "/pages/entries"
		case "templates":
			// The list, not the editor a picked project opens.
			s.Keep["project"] = id
			s.Keep["list"] = "1"
		case "forms", "files":
			s.Keep["project"] = id
		}
	}
	data["Search"] = s
}

// backURL is where /prefs returns to: this page, or for a form that was
// posted, the page the form was on.
func backURL(r *http.Request) string {
	if r.Method == http.MethodGet {
		return r.URL.RequestURI()
	}
	if ref, err := url.Parse(r.Referer()); err == nil && ref.Host == r.Host && localPath(ref.RequestURI()) {
		return ref.RequestURI()
	}
	return "/"
}

// localPath reports whether p is a path on this site ("/apps"), not
// another one ("//evil.example", "/\\evil.example", "https://…").
func localPath(p string) bool {
	return strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "//") && !strings.HasPrefix(p, "/\\") && !strings.ContainsAny(p, "\r\n")
}

// Prefs keeps the dashboard's language (?lang=en|ru|uk) and theme
// (?theme=light|dark|system) in cookies for a year and goes back to the
// page (?back=, a local path).
func Prefs(c *web.Ctx) error {
	set := func(name, value string) {
		http.SetCookie(c.W, &http.Cookie{Name: name, Value: value, Path: "/", MaxAge: int(locale.CookieAge.Seconds()),
			HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
	}
	if v := c.Query("lang"); locale.Supported(v) {
		set(locale.LangCookie, v)
	}
	if v := c.Query("theme"); locale.ValidTheme(v) {
		set(locale.ThemeCookie, v)
	}
	back := c.Query("back")
	if !localPath(back) {
		back = "/"
	}
	return c.Redirect(http.StatusSeeOther, back)
}

// Home serves the public pages.
type Home struct{ App *fullstack.App }

// Index is the home page: the public site's landing page.
func (h Home) Index(c *web.Ctx) error { return Site{h.App}.Landing(c) }

// Dashboard is where logged-in developers land: the pages of their sites.
func (h Home) Dashboard(c *web.Ctx) error { return c.Redirect(0, "/pages") }

// Errors answers a browser's page request that failed with an error page
// in the dashboard's look and language; JSON clients (the editor's API
// calls) and the rest get web.DefaultErrorHandler.
func Errors(app *fullstack.App) web.ErrorHandler {
	return func(c *web.Ctx, err error) {
		if c.Written() || c.WantsJSON() || !strings.Contains(c.R.Header.Get("Accept"), "text/html") {
			web.DefaultErrorHandler(c, err)
			return
		}
		status := web.StatusOf(err)
		msg := http.StatusText(status)
		var he *web.HTTPError
		if errors.As(err, &he) && he.Message != "" && status < 500 {
			msg = he.Message
		}
		if status >= 500 {
			app.Log.Error("request failed", "status", status, "path", c.R.URL.Path, "error", err)
		}
		if c.HTML(status, "pages/error", page(app, c, map[string]any{"Status": status, "Message": msg})) != nil {
			web.DefaultErrorHandler(c, err)
		}
	}
}

// vaultPath reports whether path is one of the vault's pages (/vault…,
// /apps/{app}/vault…), where no third-party script loads.
func vaultPath(path string) bool {
	if path == "/vault" || strings.HasPrefix(path, "/vault/") {
		return true
	}
	parts := strings.SplitN(strings.TrimPrefix(path, "/"), "/", 4)
	return len(parts) >= 3 && parts[0] == "apps" && parts[2] == "vault"
}
