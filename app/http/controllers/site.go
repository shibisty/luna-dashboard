package controllers

import (
	"fmt"
	"html/template"
	"net/http"
	"regexp"
	"strings"

	"fullstack"
	"fullstack/web"

	"luna-dashboard/app/locale"
	"luna-dashboard/app/site"
	"luna-dashboard/resources"
)

// Site is the public site: the landing page, the guides, the terms and the
// privacy policy, and the files for crawlers and language models.
type Site struct{ App *fullstack.App }

// ConsentCookie keeps the visitor's answer about analytics cookies
// ("granted" or "denied"); written by the banner's script.
const ConsentCookie = "luna_consent"

func (h Site) cfg() site.Config { return site.FromEnv(h.App.Config.URL) }

func (h Site) content() site.Content {
	fsys := resources.Content
	if h.App.IsLocal() && resources.OnDisk() {
		fsys = resources.Disk() // edits show without a restart
	}
	return site.Content{FS: fsys, Cfg: h.cfg()}
}

// In serves a public page in a language: the address says it ("/…" is
// English, "/ru/…" Russian, "/ua/…" Ukrainian), whatever the cookie says.
func In(l *locale.Lang, h web.Handler) web.Handler {
	return func(c *web.Ctx) error {
		c.R = locale.WithLang(c.R, l)
		return h(c)
	}
}

// LangPath is a public site's path in a language (the templates' lp):
// lp .Lang "/docs" → "/ru/docs".
func LangPath(l *locale.Lang, path string) string {
	if l == nil {
		return path
	}
	return l.Path(path)
}

// Alternate is the same page in another language (hreflang).
type Alternate struct{ Lang, Href string }

// sitePage is page() for the public site: its layout, the address search
// engines should use (in the page's language) and the same page in the
// other languages, the description. path is the English path ("/docs");
// Path keeps it for the menus.
func (h Site) sitePage(c *web.Ctx, path, description string, extra map[string]any) map[string]any {
	data := page(h.App, c, extra)
	l := locale.Detect(c.R)
	base := h.cfg().URL
	data["Site"] = true
	data["Canonical"] = base + l.Path(path)
	data["Description"] = description
	data["Path"] = path
	alts := make([]Alternate, 0, len(locale.All))
	back := map[string]string{}
	for _, x := range locale.All {
		alts = append(alts, Alternate{x.Code(), base + x.Path(path)})
		back[x.Code()] = x.Path(path)
	}
	data["Alternates"] = alts
	data["XDefault"] = base + path
	data["LangBack"] = back
	return data
}

// localLinks points a page's own links (/docs/…, /terms, /privacy) at the
// language's copies: in rendered HTML and in Markdown.
func localLinks(l *locale.Lang, s string) string {
	if l.Prefix() == "" {
		return s
	}
	p := l.Prefix()
	return strings.NewReplacer(
		`href="/docs`, `href="`+p+`/docs`, `href="/terms"`, `href="`+p+`/terms"`, `href="/privacy"`, `href="`+p+`/privacy"`,
		"](/docs", "]("+p+"/docs", "](/terms)", "]("+p+"/terms)", "](/privacy)", "]("+p+"/privacy)",
	).Replace(s)
}

// Landing is / : what Luna is, for everyone (a signed-in developer gets
// the way into the dashboard instead of the sign-up buttons).
func (h Site) Landing(c *web.Ctx) error {
	l := locale.Detect(c.R)
	return c.HTML(http.StatusOK, "pages/site/landing", h.sitePage(c, "/",
		l.T("Luna is a backend for websites and apps: end users and sign-in, a visual site editor with structured data, files, forms and API keys, in one dashboard."),
		map[string]any{"Docs": h.content().Docs(l.Code()), "PagesURL": h.cfg().Services["pages"]}))
}

// Docs is /docs: the guides.
func (h Site) Docs(c *web.Ctx) error {
	l := locale.Detect(c.R)
	return c.HTML(http.StatusOK, "pages/site/docs", h.sitePage(c, "/docs",
		l.T("Guides to Luna: projects and API keys, the site editor, page data, forms, files, end users and Luna Studio."),
		map[string]any{"Docs": h.content().Docs(l.Code())}))
}

var h2Line = regexp.MustCompile(`(?m)^##\s+(.+?)\s*$`)

// TocItem is a link to a section of a guide.
type TocItem struct{ ID, Title string }

// Doc is /docs/{slug}: one guide; /docs/{slug}.md is its Markdown.
func (h Site) Doc(c *web.Ctx) error {
	l := locale.Detect(c.R)
	slug := c.Param("slug")
	raw := strings.HasSuffix(slug, ".md")
	slug = strings.TrimSuffix(slug, ".md")
	ct := h.content()
	d, ok := ct.Doc(l.Code(), slug)
	if !ok {
		return web.Error(http.StatusNotFound, "No such guide.")
	}
	if raw {
		return markdownReply(c, "# "+d.Title+"\n\n> "+d.Description+"\n\n"+absolute(h.cfg().URL, localLinks(l, d.Source)))
	}
	var toc []TocItem
	for _, m := range h2Line.FindAllStringSubmatch(d.Source, -1) {
		toc = append(toc, TocItem{site.Anchor(m[1]), strings.ReplaceAll(m[1], "`", "")})
	}
	all := ct.Docs(l.Code())
	var prev, next *site.Doc
	for i := range all {
		if all[i].Slug == slug {
			if i > 0 {
				prev = &all[i-1]
			}
			if i+1 < len(all) {
				next = &all[i+1]
			}
		}
	}
	return c.HTML(http.StatusOK, "pages/site/doc", h.sitePage(c, "/docs/"+slug, d.Description, map[string]any{
		"Doc": d, "Body": template.HTML(localLinks(l, string(site.Markdown(d.Source)))), "Toc": toc, "Docs": all, "Prev": prev, "Next": next,
	}))
}

// Legal is /terms and /privacy.
func (h Site) Legal(name string) web.Handler {
	return func(c *web.Ctx) error {
		l := locale.Detect(c.R)
		d, ok := h.content().Legal(l.Code(), name)
		if !ok {
			return web.Error(http.StatusNotFound, "Not found.")
		}
		return c.HTML(http.StatusOK, "pages/site/legal", h.sitePage(c, "/"+name, d.Description, map[string]any{
			"Doc": d, "Body": template.HTML(localLinks(l, string(site.Markdown(d.Source)))),
		}))
	}
}

// Redirect answers 301 to a fixed path (old or alternative addresses).
func Redirect(to string) web.Handler {
	return func(c *web.Ctx) error { return c.Redirect(http.StatusMovedPermanently, to) }
}

/* ---------------- for crawlers and language models ---------------- */

// The dashboard's own pages: nothing for search engines there.
var privatePaths = []string{"/apps", "/pages", "/templates", "/forms", "/submissions", "/files", "/users", "/settings",
	"/studio/", "/project", "/prefs", "/dashboard", "/login", "/register", "/logout", "/password", "/editor/", "/assets/editor/"}

// Robots is /robots.txt.
func (h Site) Robots(c *web.Ctx) error {
	var b strings.Builder
	b.WriteString("User-agent: *\nAllow: /$\nAllow: /docs\nAllow: /terms\nAllow: /privacy\nAllow: /llms.txt\nAllow: /llms-full.txt\n")
	for _, l := range locale.All {
		if l.Prefix() != "" {
			b.WriteString("Allow: " + l.Prefix() + "/\n")
		}
	}
	for _, p := range privatePaths {
		b.WriteString("Disallow: " + p + "\n")
	}
	b.WriteString("\nSitemap: " + h.cfg().URL + "/sitemap.xml\n")
	return textReply(c, "text/plain; charset=utf-8", b.String())
}

// Sitemap is /sitemap.xml: the landing page, the guides, the legal pages,
// each in every language, with the others as alternates (hreflang).
func (h Site) Sitemap(c *web.Ctx) error {
	cfg := h.cfg()
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n" +
		`<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9" xmlns:xhtml="http://www.w3.org/1999/xhtml">` + "\n")
	add := func(path, freq, prio string) {
		var alts strings.Builder
		for _, x := range locale.All {
			fmt.Fprintf(&alts, `<xhtml:link rel="alternate" hreflang="%s" href="%s"/>`, x.Code(), template.HTMLEscapeString(cfg.URL+x.Path(path)))
		}
		fmt.Fprintf(&alts, `<xhtml:link rel="alternate" hreflang="x-default" href="%s"/>`, template.HTMLEscapeString(cfg.URL+path))
		for _, l := range locale.All {
			fmt.Fprintf(&b, "  <url><loc>%s</loc>%s<changefreq>%s</changefreq><priority>%s</priority></url>\n",
				template.HTMLEscapeString(cfg.URL+l.Path(path)), alts.String(), freq, prio)
		}
	}
	add("/", "weekly", "1.0")
	add("/docs", "weekly", "0.8")
	for _, d := range h.content().Docs("en") {
		add("/docs/"+d.Slug, "monthly", "0.7")
	}
	add("/terms", "yearly", "0.2")
	add("/privacy", "yearly", "0.2")
	b.WriteString("</urlset>\n")
	return textReply(c, "application/xml; charset=utf-8", b.String())
}

// LLMs is /llms.txt (llmstxt.org): what Luna is and links to the guides
// as Markdown.
func (h Site) LLMs(c *web.Ctx) error {
	cfg := h.cfg()
	var b strings.Builder
	b.WriteString("# Luna\n\n> Luna is a backend for websites and apps. One dashboard holds your projects; each project gets " +
		"end users with sign-in (luna-auth), a visual site editor with templates and structured page data served over an API " +
		"(luna-pages), file storage (luna-files), forms with submissions (luna-forms), and API keys with scopes.\n\n")
	b.WriteString("Every service is called over HTTPS with an API key in the `X-API-Key` header. Server keys (`sk_live_…`) stay on a " +
		"server; browser keys (`pk_live_…`) work only from the origins you allow and only for `auth:login`, `pages:read` and `files:read`.\n\n")
	fmt.Fprintf(&b, "- Dashboard: %s\n", cfg.URL)
	for _, s := range []string{"auth", "pages", "files", "forms"} {
		fmt.Fprintf(&b, "- luna-%s: %s\n", s, cfg.Services[s])
	}
	b.WriteString("\n## Guides\n\n")
	for _, d := range h.content().Docs("en") {
		fmt.Fprintf(&b, "- [%s](%s/docs/%s.md): %s\n", d.Title, cfg.URL, d.Slug, d.Description)
	}
	fmt.Fprintf(&b, "\n## Optional\n\n- [Everything in one file](%s/llms-full.txt): all the guides above\n", cfg.URL)
	fmt.Fprintf(&b, "- [Terms of service](%s/terms)\n- [Privacy policy](%s/privacy)\n", cfg.URL, cfg.URL)
	return textReply(c, "text/plain; charset=utf-8", b.String())
}

// LLMsFull is /llms-full.txt: every guide in one Markdown file.
func (h Site) LLMsFull(c *web.Ctx) error {
	cfg := h.cfg()
	var b strings.Builder
	fmt.Fprintf(&b, "# Luna: the complete guides\n\n> Source: %s/docs. Each guide is also at %s/docs/<slug>.md.\n\n", cfg.URL, cfg.URL)
	for _, d := range h.content().Docs("en") {
		fmt.Fprintf(&b, "---\n\n# %s\n\nURL: %s/docs/%s\n\n%s\n\n", d.Title, cfg.URL, d.Slug, strings.TrimSpace(absolute(cfg.URL, demote(d.Source))))
	}
	return textReply(c, "text/plain; charset=utf-8", b.String())
}

// demote puts a guide's headings one level down (under its title in
// llms-full.txt), leaving code blocks alone.
func demote(md string) string {
	lines := strings.Split(md, "\n")
	fence := false
	for i, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "```") {
			fence = !fence
		} else if !fence && strings.HasPrefix(l, "#") {
			lines[i] = "#" + l
		}
	}
	return strings.Join(lines, "\n")
}

// absolute makes the guides' site links (](/docs/…)) full addresses, for
// readers outside the site.
func absolute(base, md string) string { return strings.ReplaceAll(md, "](/", "]("+base+"/") }

func markdownReply(c *web.Ctx, s string) error {
	return textReply(c, "text/markdown; charset=utf-8", s)
}

func textReply(c *web.Ctx, ctype, s string) error {
	c.W.Header().Set("Content-Type", ctype)
	c.W.Header().Set("Cache-Control", "public, max-age=3600")
	c.W.WriteHeader(http.StatusOK)
	_, err := c.W.Write([]byte(s))
	return err
}
