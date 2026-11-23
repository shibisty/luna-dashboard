package controllers

import (
	"cmp"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"fullstack"
	"fullstack/web"

	"luna-dashboard/app/formsapi"
	"luna-dashboard/app/models"
)

// Forms serves the forms the page editor makes with grapesjs-forms, kept
// by luna-forms: api/ for the editor's REST store, and the submissions of a
// form (a table, CSV, deleting). The sidebar's list is Lists.Submissions.
type Forms struct{ App *fullstack.App }

const submissionsPerPage = 50

func (h Forms) current(c *web.Ctx) (*formsapi.Client, *models.Application, error) {
	_, a, err := Apps(h).current(c)
	if err != nil {
		return nil, nil, err
	}
	cl, err := fullstack.Make[*formsapi.Client](h.App)
	return cl, a, err
}

func formsURL(a *models.Application) string { return "/apps/" + a.PublicID + "/forms" }

// formURL is a form's submissions.
func formURL(a *models.Application, id string) string {
	return "/apps/" + a.PublicID + "/submissions/" + url.PathEscape(id)
}

// API forwards a request of the page editor (grapesjs-forms' REST store)
// to luna-forms' internal API for the application (see formsapi.Allowed).
// The developer's session and CSRF header (or a studio's token) are
// checked here; luna-forms gets the service token.
func (h Forms) API(c *web.Ctx) error {
	cl, a, err := h.current(c)
	if err != nil {
		return err
	}
	path := c.Param("path")
	if !formsapi.Allowed(c.R.Method, path) {
		return web.ErrNotFound
	}
	if err := cl.Forward(c.W, c.R, a.PublicID, path); err != nil {
		var tooBig *http.MaxBytesError
		switch {
		case errors.As(err, &tooBig):
			return web.Error(http.StatusRequestEntityTooLarge, "Too large.")
		case c.Written():
			h.App.Log.Error("forms: forwarding", "error", err)
			return nil
		case errors.Is(err, formsapi.ErrNotConfigured):
			return web.Error(http.StatusBadGateway, "luna-forms is not connected to this dashboard.")
		default:
			h.App.Log.Error("forms: forwarding", "error", err)
			return web.Error(http.StatusBadGateway, "luna-forms cannot be reached right now.")
		}
	}
	return nil
}

func (h Forms) unavailable(c *web.Ctx, a *models.Application, err error) error {
	msg := "luna-forms cannot be reached right now. Try again in a moment."
	if errors.Is(err, formsapi.ErrNotConfigured) {
		msg = "luna-forms is not connected to this dashboard (LUNA_FORMS_URL and LUNA_FORMS_TOKEN)."
	}
	h.App.Log.Error("forms: luna-forms", "error", err)
	return c.HTML(http.StatusBadGateway, "pages/apps/forms/unavailable", page(h.App, c, map[string]any{"Application": a, "Message": msg}))
}

// SubmissionRow is a submission as the table shows it: a cell per field.
type SubmissionRow struct {
	formsapi.Submission
	Cells []Cell
}

// Cell is a value of a submission: text, or files with links.
type Cell struct {
	Text  string
	Files []FileLink
}

// FileLink is a file a visitor sent (kept in luna-files).
type FileLink struct{ Name, URL string }

// cells are a submission's values in the order of the form's fields.
func cells(a *models.Application, fields []formsapi.Field, data map[string]any) []Cell {
	out := make([]Cell, len(fields))
	for i, f := range fields {
		out[i] = cell(a, data[f.Name])
	}
	return out
}

func cell(a *models.Application, v any) Cell {
	switch x := v.(type) {
	case nil:
		return Cell{}
	case string:
		return Cell{Text: x}
	case bool:
		if x {
			return Cell{Text: "✓"}
		}
		return Cell{Text: "—"}
	case float64:
		return Cell{Text: strconv.FormatFloat(x, 'f', -1, 64)}
	case []any:
		var files []FileLink
		var texts []string
		for _, e := range x {
			if m, ok := e.(map[string]any); ok {
				id, _ := m["id"].(string)
				name, _ := m["name"].(string)
				if id != "" {
					files = append(files, FileLink{Name: name, URL: fileURL(a, id)})
					continue
				}
			}
			texts = append(texts, fmt.Sprint(e))
		}
		return Cell{Text: strings.Join(texts, ", "), Files: files}
	}
	return Cell{Text: fmt.Sprint(v)}
}

// text is a cell for CSV (files by name).
func (c Cell) text() string {
	if len(c.Files) == 0 {
		return c.Text
	}
	names := make([]string, len(c.Files))
	for i, f := range c.Files {
		names[i] = f.Name
	}
	if c.Text != "" {
		return c.Text + ", " + strings.Join(names, ", ")
	}
	return strings.Join(names, ", ")
}

// Show is a form's submissions, newest first, 50 a page.
func (h Forms) Show(c *web.Ctx) error {
	cl, a, err := h.current(c)
	if err != nil {
		return err
	}
	ctx := c.Context()
	f, err := cl.Form(ctx, a.PublicID, c.Param("form"))
	if errors.Is(err, formsapi.ErrNotFound) {
		return web.ErrNotFound
	}
	if err != nil {
		return h.unavailable(c, a, err)
	}
	n, _ := strconv.Atoi(c.Query("page"))
	if n < 1 {
		n = 1
	}
	p, err := cl.Submissions(ctx, a.PublicID, f.ID, submissionsPerPage, (n-1)*submissionsPerPage)
	if err != nil {
		return h.unavailable(c, a, err)
	}
	fields := f.Inputs()
	rows := make([]SubmissionRow, len(p.Items))
	for i, s := range p.Items {
		rows[i] = SubmissionRow{s, cells(a, fields, s.Data)}
	}
	self := formURL(a, f.ID)
	pager := Pager{Total: p.Total}
	if len(rows) > 0 {
		pager.From, pager.To = (n-1)*submissionsPerPage+1, (n-1)*submissionsPerPage+len(rows)
	}
	if n > 1 {
		pager.PrevURL = self + "?page=" + strconv.Itoa(n-1)
	}
	if n*submissionsPerPage < p.Total {
		pager.NextURL = self + "?page=" + strconv.Itoa(n+1)
	}
	c.W.Header().Set("Cache-Control", "no-store")
	return c.HTML(http.StatusOK, "pages/apps/forms/show", page(h.App, c, map[string]any{
		"Application": a, "Form": f, "Fields": fields, "Span": len(fields) + 3, "Rows": rows, "Pager": pager, "Self": self,
		"Done": submissionsNotice(c.Query("done")), "Editor": pagesURL(a),
	}))
}

func submissionsNotice(done string) string {
	switch done {
	case "deleted":
		return "The submission was deleted."
	}
	return ""
}

// DeleteSubmission removes a submission (and its files).
func (h Forms) DeleteSubmission(c *web.Ctx) error {
	cl, a, err := h.current(c)
	if err != nil {
		return err
	}
	form := c.Param("form")
	err = cl.DeleteSubmission(c.Context(), a.PublicID, form, c.Param("sub"))
	if errors.Is(err, formsapi.ErrNotFound) {
		return web.ErrNotFound
	}
	if err != nil {
		return h.unavailable(c, a, err)
	}
	return c.Redirect(http.StatusSeeOther, formURL(a, form)+"?done=deleted")
}

// Export is every submission of a form as CSV (UTF-8 with a BOM, so
// spreadsheets read it), newest first.
func (h Forms) Export(c *web.Ctx) error {
	cl, a, err := h.current(c)
	if err != nil {
		return err
	}
	ctx := c.Context()
	f, err := cl.Form(ctx, a.PublicID, c.Param("form"))
	if errors.Is(err, formsapi.ErrNotFound) {
		return web.ErrNotFound
	}
	if err != nil {
		return h.unavailable(c, a, err)
	}
	fields := f.Inputs()
	name := strings.Map(func(r rune) rune {
		if r < 0x20 || strings.ContainsRune(`"\/:*?<>|`, r) {
			return '_'
		}
		return r
	}, f.Name)
	hd := c.W.Header()
	hd.Set("Content-Type", "text/csv; charset=utf-8")
	hd.Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.csv"; filename*=UTF-8''%s.csv`, "submissions", url.PathEscape(name)))
	hd.Set("Cache-Control", "no-store")
	_, _ = c.W.Write([]byte{0xef, 0xbb, 0xbf})
	w := csv.NewWriter(c.W)
	head := []string{"id", "created_at"}
	for _, fl := range fields {
		head = append(head, fl.Name)
	}
	head = append(head, "page", "url")
	_ = w.Write(head)
	for off := 0; ; off += 200 {
		p, err := cl.Submissions(ctx, a.PublicID, f.ID, 200, off)
		if err != nil {
			h.App.Log.Error("forms: export", "error", err)
			break
		}
		for _, s := range p.Items {
			rec := []string{s.ID, s.CreatedAt.UTC().Format(time.RFC3339)}
			for _, cl := range cells(a, fields, s.Data) {
				rec = append(rec, csvSafe(cl.text()))
			}
			pageID, _ := s.Meta["page_id"].(string)
			u, _ := s.Meta["url"].(string)
			rec = append(rec, csvSafe(pageID), csvSafe(u))
			_ = w.Write(rec)
		}
		if len(p.Items) < 200 || off+200 >= p.Total {
			break
		}
	}
	w.Flush()
	return w.Error()
}

// csvSafe keeps a spreadsheet from running a visitor's text as a formula.
func csvSafe(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

/* ---------------- the sidebar's list ---------------- */

// FormRow is a form of a project with its submissions.
type FormRow struct {
	formsapi.Form
	Project     models.Application
	Submissions int
	Last        *time.Time
}

// OldSubmissions is the old address of Forms (/submissions).
func OldSubmissions(c *web.Ctx) error {
	to := "/forms"
	if q := c.R.URL.RawQuery; q != "" {
		to += "?" + q
	}
	return c.Redirect(http.StatusMovedPermanently, to)
}

// Forms is /forms: the forms of every project with how many submissions
// they have and the newest.
func (h Lists) Forms(c *web.Ctx) error {
	ls, err := h.open(c, "last", true)
	if err != nil {
		return err
	}
	cl, err := fullstack.Make[*formsapi.Client](h.App)
	if err != nil {
		return err
	}
	var rows []FormRow
	ls.each(func(ctx context.Context, a models.Application) error {
		if !cl.Configured() {
			return formsapi.ErrNotConfigured
		}
		list, err := cl.Forms(ctx, a.PublicID)
		if err != nil {
			return err
		}
		if len(list) > perProject {
			list = list[:perProject]
			ls.truncated(a)
		}
		for _, f := range list {
			if !ls.matches(f.Name, a.Name) {
				continue
			}
			p, err := cl.Submissions(ctx, a.PublicID, f.ID, 1, 0)
			if err != nil {
				return err
			}
			row := FormRow{Form: f, Project: a, Submissions: p.Total}
			if len(p.Items) > 0 {
				t := p.Items[0].CreatedAt
				row.Last = &t
			}
			ls.mu.Lock()
			rows = append(rows, row)
			ls.mu.Unlock()
		}
		return nil
	})
	last := func(r FormRow) time.Time {
		if r.Last == nil {
			return time.Time{}
		}
		return *r.Last
	}
	sortBy(ls, rows, map[string]func(a, b FormRow) int{
		"name":        func(a, b FormRow) int { return byString(a.Name, b.Name) },
		"submissions": func(a, b FormRow) int { return cmp.Compare(a.Submissions, b.Submissions) },
		"project":     func(a, b FormRow) int { return byString(a.Project.Name, b.Project.Name) },
		"last":        func(a, b FormRow) int { return byTime(last(a), last(b)) },
	}, "last")
	shown, pager := paged(ls, rows)
	cols := ls.cols([3]string{"name", "Form", "name"}, [3]string{"", "Fields", ""}, [3]string{"submissions", "Submissions", ""},
		[3]string{"last", "Last submission", ""}, [3]string{"project", "Project", ""}, [3]string{"", "", "actions"})
	return c.HTML(http.StatusOK, "pages/lists/forms", page(h.App, c, ls.data(map[string]any{
		"Rows": shown, "Cols": cols, "Pager": pager,
	})))
}

// fieldNames is a form's fields for the list (the first few).
func fieldNames(f formsapi.Form) string {
	var names []string
	for _, x := range f.Inputs() {
		names = append(names, x.Title())
	}
	if len(names) > 4 {
		return strings.Join(names[:4], ", ") + ", …"
	}
	return strings.Join(names, ", ")
}

// FieldNames is fieldNames for the templates.
func (r FormRow) FieldNames() string { return fieldNames(r.Form) }
