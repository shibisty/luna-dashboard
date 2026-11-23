package controllers

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"fullstack"
	"fullstack-validation"
	"fullstack/web"

	"luna-dashboard/app/apps"
	"luna-dashboard/app/authapi"
	"luna-dashboard/app/filesapi"
	"luna-dashboard/app/formsapi"
	"luna-dashboard/app/locale"
	"luna-dashboard/app/models"
	"luna-dashboard/app/pagesapi"
	"luna-dashboard/app/sessions"
	"luna-dashboard/app/users"
)

// Lists are the sidebar's sections: one table each over the project the
// sidebar picked, or over every project of the developer. Each table sorts
// by its headers (?sort=&dir=), searches (?q=, the top bar), filters and
// pages (?page=, 25 rows).
type Lists struct {
	App    *fullstack.App
	Keeper *sessions.Keeper
}

const rowsPerPage = 25

// perProject caps what one project adds to a table (the services page
// their lists; the tables say when a project had more).
const perProject = 200

/* ---------------- what every list shares ---------------- */

// Col is a column header; sortable ones link to their sort.
type Col struct {
	Title    string
	URL      string // "" not sortable
	On, Desc bool
	Class    string
}

// Pager is the table's footer.
type Pager struct {
	From, To, Total  int
	PrevURL, NextURL string
}

// Problem is a project the list could not ask.
type Problem struct {
	Project string
	Message string
}

// Option is an option of a filter.
type Option struct {
	Value, Title string
	Selected     bool
}

// list is one request's view of a section.
type list struct {
	c        *web.Ctx
	l        *locale.Lang
	all      []models.Application // the developer's projects
	scope    []models.Application // the ones the table shows
	project  *models.Application
	q        string
	sort     string
	desc     bool
	page     int
	mu       sync.Mutex
	problems []Problem
	more     []string // projects with more rows than perProject
}

func (h Lists) open(c *web.Ctx, defSort string, defDesc bool) (*list, error) {
	svc, err := fullstack.Make[*apps.Service](h.App)
	if err != nil {
		return nil, err
	}
	uid, err := userID(c)
	if err != nil {
		return nil, err
	}
	all, err := svc.AppsOf(c.Context(), uid)
	if err != nil {
		return nil, err
	}
	ls := &list{c: c, l: locale.Detect(c.R), all: all, q: strings.TrimSpace(c.Query("q")), sort: c.Query("sort"), page: 1}
	ls.project = currentProject(c.R, all)
	if ls.project != nil {
		ls.scope = []models.Application{*ls.project}
	} else {
		ls.scope = all
	}
	if ls.sort == "" {
		ls.sort, ls.desc = defSort, defDesc
	} else {
		ls.desc = c.Query("dir") == "desc"
	}
	if n, err := strconv.Atoi(c.Query("page")); err == nil && n > 1 {
		ls.page = n
	}
	return ls, nil
}

// each runs fn for every project of the table, a few at a time; a failing
// project becomes a Problem and the others still show.
func (ls *list) each(fn func(ctx context.Context, a models.Application) error) {
	var wg sync.WaitGroup
	sem := make(chan struct{}, 6)
	for _, a := range ls.scope {
		wg.Add(1)
		sem <- struct{}{}
		go func(a models.Application) {
			defer wg.Done()
			defer func() { <-sem }()
			if err := fn(ls.c.Context(), a); err != nil {
				ls.mu.Lock()
				ls.problems = append(ls.problems, Problem{a.Name, serviceMessage(ls.l, err)})
				ls.mu.Unlock()
			}
		}(a)
	}
	wg.Wait()
	slices.SortFunc(ls.problems, func(a, b Problem) int { return cmp.Compare(a.Project, b.Project) })
}

func (ls *list) truncated(a models.Application) {
	ls.mu.Lock()
	ls.more = append(ls.more, a.Name)
	ls.mu.Unlock()
}

func serviceMessage(l *locale.Lang, err error) string {
	switch {
	case errors.Is(err, pagesapi.ErrNotConfigured):
		return l.T("luna-pages is not connected to this dashboard (LUNA_PAGES_URL and LUNA_PAGES_TOKEN).")
	case errors.Is(err, filesapi.ErrNotConfigured):
		return l.T("luna-files is not connected to this dashboard (LUNA_FILES_URL and LUNA_FILES_TOKEN).")
	case errors.Is(err, formsapi.ErrNotConfigured):
		return l.T("luna-forms is not connected to this dashboard (LUNA_FORMS_URL and LUNA_FORMS_TOKEN).")
	case errors.Is(err, authapi.ErrNotConfigured):
		return l.T("luna-auth is not connected to this dashboard (LUNA_AUTH_URL and LUNA_AUTH_TOKEN).")
	}
	return l.T("The service cannot be reached right now. Try again in a moment.")
}

// url is the list's address with some parameters changed ("" drops one).
func (ls *list) url(set map[string]string) string {
	v := url.Values{}
	for k, vals := range ls.c.R.URL.Query() {
		v[k] = vals
	}
	for k, val := range set {
		if val == "" {
			v.Del(k)
		} else {
			v.Set(k, val)
		}
	}
	if s := v.Encode(); s != "" {
		return ls.c.R.URL.Path + "?" + s
	}
	return ls.c.R.URL.Path
}

// cols makes the headers: key "" is not sortable.
func (ls *list) cols(defs ...[3]string) []Col {
	out := make([]Col, len(defs))
	for i, d := range defs {
		key, title, class := d[0], d[1], d[2]
		col := Col{Title: ls.l.T(title), Class: class}
		if key != "" {
			col.On = ls.sort == key
			col.Desc = col.On && ls.desc
			dir := ""
			if col.On && !ls.desc {
				dir = "desc"
			}
			col.URL = ls.url(map[string]string{"sort": key, "dir": dir, "page": ""})
		}
		out[i] = col
	}
	return out
}

// sortBy sorts rows by the list's column (keys of by); unknown keys fall
// back to def.
func sortBy[T any](ls *list, rows []T, by map[string]func(a, b T) int, def string) {
	f, ok := by[ls.sort]
	if !ok {
		ls.sort = def
		f = by[def]
	}
	slices.SortStableFunc(rows, func(a, b T) int {
		if ls.desc {
			return f(b, a)
		}
		return f(a, b)
	})
}

// paged is the page of rows to show and the footer.
func paged[T any](ls *list, rows []T) ([]T, Pager) {
	total := len(rows)
	last := max(1, (total+rowsPerPage-1)/rowsPerPage)
	if ls.page > last {
		ls.page = last
	}
	from := (ls.page - 1) * rowsPerPage
	to := min(total, from+rowsPerPage)
	p := Pager{From: from + 1, To: to, Total: total}
	if total == 0 {
		p.From = 0
	}
	if ls.page > 1 {
		prev := ""
		if ls.page > 2 {
			prev = strconv.Itoa(ls.page - 1)
		}
		p.PrevURL = ls.url(map[string]string{"page": prev})
	}
	if ls.page < last {
		p.NextURL = ls.url(map[string]string{"page": strconv.Itoa(ls.page + 1)})
	}
	return rows[from:to], p
}

// matches is the search: every word somewhere in the fields.
func (ls *list) matches(fields ...string) bool {
	if ls.q == "" {
		return true
	}
	hay := strings.ToLower(strings.Join(fields, " "))
	for _, w := range strings.Fields(strings.ToLower(ls.q)) {
		if !strings.Contains(hay, w) {
			return false
		}
	}
	return true
}

// projectOptions is the project filter.
func (ls *list) projectOptions() []Option {
	out := []Option{{Value: "", Title: ls.l.T("All projects"), Selected: ls.project == nil}}
	for _, a := range ls.all {
		out = append(out, Option{Value: a.PublicID, Title: a.Name, Selected: ls.project != nil && ls.project.PublicID == a.PublicID})
	}
	return out
}

// options is a filter of fixed values; value "" is "any".
func (ls *list) options(current string, pairs ...string) []Option {
	var out []Option
	for i := 0; i+1 < len(pairs); i += 2 {
		out = append(out, Option{Value: pairs[i], Title: ls.l.T(pairs[i+1]), Selected: current == pairs[i]})
	}
	return out
}

// filtering reports whether a search or a filter hides rows.
func (ls *list) filtering() bool {
	for k, v := range ls.c.R.URL.Query() {
		switch k {
		case "sort", "dir", "page", "project", "saved":
		default:
			if len(v) > 0 && v[0] != "" {
				return true
			}
		}
	}
	return false
}

// data is what every list template gets.
func (ls *list) data(extra map[string]any) map[string]any {
	d := map[string]any{
		"Q": ls.q, "Problems": ls.problems, "More": ls.more, "Filtered": ls.project,
		"ProjectOptions": ls.projectOptions(), "Sort": ls.sort, "Desc": ls.desc,
		"ResetURL": ls.c.R.URL.Path, "Single": len(ls.all) == 1, "Filtering": ls.filtering(),
	}
	for k, v := range extra {
		d[k] = v
	}
	return d
}

func byString(a, b string) int  { return cmp.Compare(strings.ToLower(a), strings.ToLower(b)) }
func byTime(a, b time.Time) int { return a.Compare(b) }

/* ---------------- pages ---------------- */

// PageRow is a page of a project's site.
type PageRow struct {
	pagesapi.Page
	Project models.Application
}

// Entry reports whether the page is an entry of a template.
func (r PageRow) Entry() bool { return r.PageKind == "entry" }

// Published reports whether the page is live.
func (r PageRow) Published() bool { return r.Status == "published" }

// Templates is /templates: the designs of the sites. A picked project opens
// its page editor (luna-studio) right away; all projects list their pages
// (not the data records: they are in Pages) to open one's editor.
func (h Lists) Templates(c *web.Ctx) error {
	ls, err := h.open(c, "updated", true)
	if err != nil {
		return err
	}
	if ls.project != nil && c.Query("list") == "" {
		return c.Redirect(http.StatusSeeOther, "/apps/"+ls.project.PublicID+"/pages")
	}
	cl, err := fullstack.Make[*pagesapi.Client](h.App)
	if err != nil {
		return err
	}
	status := c.Query("status")
	var rows []PageRow
	ls.each(func(ctx context.Context, a models.Application) error {
		if !cl.Configured() {
			return pagesapi.ErrNotConfigured
		}
		items, err := cl.Pages(ctx, a.PublicID)
		if err != nil {
			return err
		}
		if len(items) > perProject {
			items = items[:perProject]
			ls.truncated(a)
		}
		ls.mu.Lock()
		defer ls.mu.Unlock()
		for _, p := range items {
			if status != "" && (p.Status == "published") != (status == "published") {
				continue
			}
			if p.DataOf != nil {
				continue // a data record: Pages
			}
			if !ls.matches(p.Name, p.Slug, a.Name) {
				continue
			}
			rows = append(rows, PageRow{p, a})
		}
		return nil
	})
	sortBy(ls, rows, map[string]func(a, b PageRow) int{
		"name":    func(a, b PageRow) int { return byString(a.Name, b.Name) },
		"slug":    func(a, b PageRow) int { return byString(a.Slug, b.Slug) },
		"status":  func(a, b PageRow) int { return byString(a.Status, b.Status) },
		"project": func(a, b PageRow) int { return byString(a.Project.Name, b.Project.Name) },
		"updated": func(a, b PageRow) int { return byTime(a.UpdatedAt, b.UpdatedAt) },
	}, "updated")
	shown, pager := paged(ls, rows)
	cols := ls.cols([3]string{"name", "Name", "name"}, [3]string{"slug", "Address", ""},
		[3]string{"status", "Status", ""}, [3]string{"project", "Project", ""}, [3]string{"updated", "Updated", ""}, [3]string{"", "", "actions"})
	return c.HTML(http.StatusOK, "pages/lists/templates", page(h.App, c, ls.data(map[string]any{
		"Rows": shown, "Cols": cols, "Pager": pager,
		"StatusOptions": ls.options(status, "", "Any status", "published", "Published", "draft", "Draft"),
	})))
}

/* ---------------- pages (the data: entries of templates) ---------------- */

// EntryRow is an entry: a page filled in through its template's form.
type EntryRow struct {
	pagesapi.Entry
	Template string
	Project  models.Application
}

// TemplateChoice is a template a new entry can use.
type TemplateChoice struct {
	Project models.Application
	ID      string
	Name    string
}

// Pages is /pages: the data of the pages, the entries of every template
// (data records and the pages' own), edited in their forms.
func (h Lists) Pages(c *web.Ctx) error {
	ls, err := h.open(c, "updated", true)
	if err != nil {
		return err
	}
	cl, err := fullstack.Make[*pagesapi.Client](h.App)
	if err != nil {
		return err
	}
	status, tpl := c.Query("status"), c.Query("template")
	var rows []EntryRow
	var choices []TemplateChoice
	ls.each(func(ctx context.Context, a models.Application) error {
		if !cl.Configured() {
			return pagesapi.ErrNotConfigured
		}
		templates, err := cl.Templates(ctx, a.PublicID)
		if err != nil {
			return err
		}
		entries, err := cl.Entries(ctx, a.PublicID, "")
		if err != nil {
			return err
		}
		// A data record's address and state are its page's.
		pages, err := cl.Pages(ctx, a.PublicID)
		if err != nil {
			return err
		}
		byID := map[string]pagesapi.Page{}
		for _, p := range pages {
			byID[p.ID] = p
		}
		for i := range entries {
			if p, ok := byID[entries[i].ID]; ok {
				if entries[i].Slug == "" {
					entries[i].Slug = p.Slug
				}
				if p.DataOf != nil {
					entries[i].Status = p.Status
				}
			}
		}
		if len(entries) > perProject {
			entries = entries[:perProject]
			ls.truncated(a)
		}
		names := map[string]string{}
		ls.mu.Lock()
		defer ls.mu.Unlock()
		for _, t := range templates {
			names[t.ID] = t.Name
			choices = append(choices, TemplateChoice{a, t.ID, t.Name})
		}
		for _, e := range entries {
			name := names[e.TemplateID]
			if name == "" {
				name = e.TemplateID
			}
			if status != "" && (e.Status == "published") != (status == "published") {
				continue
			}
			if tpl != "" && name != tpl {
				continue
			}
			if !ls.matches(e.Name, e.Slug, name, a.Name) {
				continue
			}
			rows = append(rows, EntryRow{e, name, a})
		}
		return nil
	})
	slices.SortFunc(choices, func(a, b TemplateChoice) int {
		return cmp.Or(byString(a.Project.Name, b.Project.Name), byString(a.Name, b.Name))
	})
	sortBy(ls, rows, map[string]func(a, b EntryRow) int{
		"name":     func(a, b EntryRow) int { return byString(a.Name, b.Name) },
		"template": func(a, b EntryRow) int { return byString(a.Template, b.Template) },
		"status":   func(a, b EntryRow) int { return byString(a.Status, b.Status) },
		"project":  func(a, b EntryRow) int { return byString(a.Project.Name, b.Project.Name) },
		"updated":  func(a, b EntryRow) int { return byTime(a.UpdatedAt, b.UpdatedAt) },
	}, "updated")
	shown, pager := paged(ls, rows)
	cols := ls.cols([3]string{"name", "Name", "name"}, [3]string{"template", "Template", ""}, [3]string{"", "Address", ""},
		[3]string{"status", "Status", ""}, [3]string{"project", "Project", ""}, [3]string{"updated", "Updated", ""}, [3]string{"", "", "actions"})
	// The template filter: the names, once each.
	tplOpts := []Option{{Value: "", Title: ls.l.T("Any template"), Selected: tpl == ""}}
	seen := map[string]bool{}
	for _, ch := range choices {
		if !seen[ch.Name] {
			seen[ch.Name] = true
			tplOpts = append(tplOpts, Option{Value: ch.Name, Title: ch.Name, Selected: tpl == ch.Name})
		}
	}
	return c.HTML(http.StatusOK, "pages/lists/pages", page(h.App, c, ls.data(map[string]any{
		"Rows": shown, "Cols": cols, "Pager": pager, "Templates": choices,
		"StatusOptions":   ls.options(status, "", "Any status", "published", "Published", "draft", "Draft"),
		"TemplateOptions": tplOpts,
	})))
}

/* ---------------- files ---------------- */

// FileRow is a file of a project's storage.
type FileRow struct {
	filesapi.File
	Project models.Application
}

// Files is /files: the files of every folder.
func (h Lists) Files(c *web.Ctx) error {
	ls, err := h.open(c, "updated", true)
	if err != nil {
		return err
	}
	cl, err := fullstack.Make[*filesapi.Client](h.App)
	if err != nil {
		return err
	}
	kind, vis := c.Query("type"), c.Query("visibility")
	var rows []FileRow
	ls.each(func(ctx context.Context, a models.Application) error {
		if !cl.Configured() {
			return filesapi.ErrNotConfigured
		}
		p, err := cl.Files(ctx, a.PublicID, filesapi.Query{All: true, Search: ls.q, Images: kind == "image", Limit: perProject})
		if err != nil {
			return err
		}
		if p.Total > len(p.Data) {
			ls.truncated(a)
		}
		ls.mu.Lock()
		defer ls.mu.Unlock()
		for _, f := range p.Data {
			if vis != "" && f.Visibility != vis {
				continue
			}
			if kind == "other" && f.IsImage() {
				continue
			}
			if !ls.matches(f.Name, f.Mime, a.Name) {
				continue
			}
			rows = append(rows, FileRow{f, a})
		}
		return nil
	})
	sortBy(ls, rows, map[string]func(a, b FileRow) int{
		"name":    func(a, b FileRow) int { return byString(a.Name, b.Name) },
		"type":    func(a, b FileRow) int { return byString(a.Mime, b.Mime) },
		"size":    func(a, b FileRow) int { return cmp.Compare(a.Size, b.Size) },
		"project": func(a, b FileRow) int { return byString(a.Project.Name, b.Project.Name) },
		"updated": func(a, b FileRow) int { return byTime(a.UpdatedAt, b.UpdatedAt) },
	}, "updated")
	shown, pager := paged(ls, rows)
	cols := ls.cols([3]string{"", "", "thumb"}, [3]string{"name", "Name", "name"}, [3]string{"type", "Type", ""}, [3]string{"size", "Size", ""},
		[3]string{"", "Access", ""}, [3]string{"project", "Project", ""}, [3]string{"updated", "Updated", ""}, [3]string{"", "", "actions"})
	return c.HTML(http.StatusOK, "pages/lists/files", page(h.App, c, ls.data(map[string]any{
		"Rows": shown, "Cols": cols, "Pager": pager,
		"TypeOptions":       ls.options(kind, "", "Any type", "image", "Images", "other", "Other files"),
		"VisibilityOptions": ls.options(vis, "", "Any access", "public", "Public", "private", "Private"),
	})))
}

/* ---------------- users ---------------- */

// UserRow is an end user of a project.
type UserRow struct {
	authapi.User
	Project models.Application
}

// Users is /users: the end users of every project.
func (h Lists) Users(c *web.Ctx) error {
	ls, err := h.open(c, "created", true)
	if err != nil {
		return err
	}
	cl, err := fullstack.Make[*authapi.Client](h.App)
	if err != nil {
		return err
	}
	verified := c.Query("verified")
	var rows []UserRow
	ls.each(func(ctx context.Context, a models.Application) error {
		if !cl.Configured() {
			return authapi.ErrNotConfigured
		}
		p, err := cl.Users(ctx, a.PublicID, ls.q, 1, 100) // luna-auth's largest page
		if err != nil {
			return err
		}
		if p.Total > len(p.Data) {
			ls.truncated(a)
		}
		ls.mu.Lock()
		defer ls.mu.Unlock()
		for _, u := range p.Data {
			if verified != "" && u.EmailVerified != (verified == "yes") {
				continue
			}
			rows = append(rows, UserRow{u, a})
		}
		return nil
	})
	sortBy(ls, rows, map[string]func(a, b UserRow) int{
		"email":    func(a, b UserRow) int { return byString(a.Email, b.Email) },
		"username": func(a, b UserRow) int { return byString(a.Name(), b.Name()) },
		"verified": func(a, b UserRow) int { return cmp.Compare(boolInt(a.EmailVerified), boolInt(b.EmailVerified)) },
		"project":  func(a, b UserRow) int { return byString(a.Project.Name, b.Project.Name) },
		"created":  func(a, b UserRow) int { return byTime(a.CreatedAt, b.CreatedAt) },
	}, "created")
	shown, pager := paged(ls, rows)
	cols := ls.cols([3]string{"email", "Email", "name"}, [3]string{"username", "Username", ""}, [3]string{"verified", "Email confirmed", ""},
		[3]string{"project", "Project", ""}, [3]string{"created", "Registered", ""}, [3]string{"", "", "actions"})
	return c.HTML(http.StatusOK, "pages/lists/users", page(h.App, c, ls.data(map[string]any{
		"Rows": shown, "Cols": cols, "Pager": pager,
		"VerifiedOptions": ls.options(verified, "", "Confirmed or not", "yes", "Confirmed", "no", "Not confirmed"),
	})))
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

/* ---------------- settings ---------------- */

// ProjectRow is a project with its keys.
type ProjectRow struct {
	models.Application
	Keys int
}

// KeyRow is an API key of a project.
type KeyRow struct {
	models.APIKey
	Project models.Application
}

// Settings is /settings: the profile, the projects and their API keys.
func (h Lists) Settings(c *web.Ctx) error {
	return h.settings(c, http.StatusOK, nil, nil)
}

func (h Lists) settings(c *web.Ctx, status int, errs validation.Errors, form *profileForm) error {
	ls, err := h.open(c, "project", false)
	if err != nil {
		return err
	}
	svc, err := fullstack.Make[*apps.Service](h.App)
	if err != nil {
		return err
	}
	var projects []ProjectRow
	var rows []KeyRow
	for _, a := range ls.all {
		ks, err := svc.KeysOf(c.Context(), &a)
		if err != nil {
			return err
		}
		active := 0
		for _, k := range ks {
			if !k.Active() {
				continue
			}
			active++
			if ls.project != nil && ls.project.PublicID != a.PublicID {
				continue
			}
			if !ls.matches(k.Name, k.Hint, string(k.Kind), strings.Join(k.Scopes, " "), a.Name) {
				continue
			}
			rows = append(rows, KeyRow{k, a})
		}
		if ls.matches(a.Name, a.PublicID) || ls.q == "" {
			projects = append(projects, ProjectRow{a, active})
		}
	}
	sortBy(ls, rows, map[string]func(a, b KeyRow) int{
		"name": func(a, b KeyRow) int { return byString(a.Name, b.Name) },
		"kind": func(a, b KeyRow) int { return byString(a.Kind, b.Kind) },
		"project": func(a, b KeyRow) int {
			return cmp.Or(byString(a.Project.Name, b.Project.Name), byString(a.Name, b.Name))
		},
		"used": func(a, b KeyRow) int {
			var x, y time.Time
			if a.LastUsedAt != nil {
				x = *a.LastUsedAt
			}
			if b.LastUsedAt != nil {
				y = *b.LastUsedAt
			}
			return byTime(x, y)
		},
		"created": func(a, b KeyRow) int { return byTime(a.CreatedAt, b.CreatedAt) },
	}, "project")
	cols := ls.cols([3]string{"name", "Key", "name"}, [3]string{"project", "Project", ""}, [3]string{"kind", "Kind", ""}, [3]string{"", "Scopes", ""},
		[3]string{"used", "Last used", ""}, [3]string{"created", "Created", ""}, [3]string{"", "", "actions"})
	u, _ := currentUser(h.App, c)
	if form == nil {
		form = &profileForm{}
		if u != nil {
			form.Name, form.Email = u.Name, u.Email
		}
	}
	// The key dialog's project: the sidebar's, else the first.
	keyProject := ""
	if ls.project != nil {
		keyProject = ls.project.PublicID
	}
	return c.HTML(status, "pages/lists/settings", page(h.App, c, ls.data(map[string]any{
		"Keys": rows, "Cols": cols, "ProjectRows": projects, "Profile": form, "Errors": errs,
		"Scopes": scopeOptions([]string{"auth:login"}), "KeyProject": keyProject,
		"Notice": map[bool]string{true: "Profile saved."}[c.Query("saved") == "profile"],
	})))
}

/* ---------------- the profile ---------------- */

type profileForm struct {
	Name     string `form:"name" validate:"required,max=100"`
	Email    string `form:"email" validate:"required,email,max=254"`
	Current  string `form:"current_password" validate:"max=200"`
	Password string `form:"password" validate:"omitempty,min=8,max=200"`
	Confirm  string `form:"password_confirmation" validate:"same=Password"`
}

// currentUser is the signed-in developer's row.
func currentUser(app *fullstack.App, c *web.Ctx) (*models.User, error) {
	id, err := userID(c)
	if err != nil {
		return nil, err
	}
	svc, err := fullstack.Make[*users.Service](app)
	if err != nil {
		return nil, err
	}
	return svc.ByID(c.Context(), id)
}

// UpdateProfile is POST /settings/profile: the name, the email and, with
// the current password, a new one. The session starts again with the new
// name and email (the login stays remembered if it was).
func (h Lists) UpdateProfile(c *web.Ctx) error {
	var in profileForm
	if err := validation.Bind(c, &in); err != nil {
		if errs, ok := validation.ErrorsOf(err); ok {
			return h.settings(c, http.StatusUnprocessableEntity, errs, &in)
		}
		return err
	}
	if in.Password != "" && in.Current == "" {
		return h.settings(c, http.StatusUnprocessableEntity, validation.Errors{"current_password": {"Enter your current password to set a new one."}}, &in)
	}
	id, err := userID(c)
	if err != nil {
		return err
	}
	svc, err := fullstack.Make[*users.Service](h.App)
	if err != nil {
		return err
	}
	u, err := svc.UpdateProfile(c.Context(), id, users.Profile{Name: in.Name, Email: in.Email, Current: in.Current, Password: in.Password})
	switch {
	case errors.Is(err, users.ErrEmailTaken):
		return h.settings(c, http.StatusUnprocessableEntity, validation.Errors{"email": {"The email has already been taken."}}, &in)
	case errors.Is(err, users.ErrWrongPassword):
		return h.settings(c, http.StatusUnprocessableEntity, validation.Errors{"current_password": {"The current password is wrong."}}, &in)
	case err != nil:
		return err
	}
	_, remember := c.R.Cookie(sessions.RememberCookie)
	if err := h.Keeper.Login(c, users.Identity(u), remember == nil); err != nil {
		return err
	}
	return c.Redirect(http.StatusSeeOther, "/settings?saved=profile")
}
