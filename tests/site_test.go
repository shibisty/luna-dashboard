package tests

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	apptest "fullstack-testing"
)

func TestPublicSite(t *testing.T) {
	t.Setenv("GOOGLE_ANALYTICS_ID", "G-TEST12345")
	t.Setenv("LEGAL_OPERATOR", "Ann Lee")
	t.Setenv("LEGAL_EMAIL", "hello@example.com")
	app := newApp(t)
	c := apptest.New(t, app)

	// The landing page: for guests the sign-up, the guides, the frame of the site.
	c.Get("/").AssertOK().AssertSee(`<body class="site">`, `href="/register"`, `href="/docs/getting-started"`, `<link rel="canonical"`,
		`<meta name="description"`, `id="consent"`, `data-ga="G-TEST12345"`, `href="/terms"`, `href="/privacy"`).
		AssertDontSee(`<script async src="https://www.googletagmanager`)
	// Analytics only after the visitor agreed.
	c.WithHeader("Cookie", "luna_consent=granted").Get("/").AssertOK().AssertSee(`googletagmanager.com/gtag/js?id=G-TEST12345`)
	c.WithHeader("Cookie", "luna_consent=denied").Get("/").AssertOK().AssertSee(`id="consent" role="region"`).AssertDontSee(`<script async src="https://www.googletagmanager`)

	// Guides: the list, one, its Markdown, Russian, a missing one.
	c.Get("/docs").AssertOK().AssertSee("Getting started", "Projects and API keys", "Luna Studio")
	r := c.Get("/docs/page-data").AssertOK().AssertSee("<h1>Page data</h1>", `<h2 id="read-the-data">`, `href="#read-the-data"`, `aria-current="page"`,
		`<pre><code class="language-bash">`, "http://localhost:8082/v1/render?slug=", "/docs/page-data.md")
	if strings.Contains(r.Text(), "{{pages}}") {
		t.Fatal("a placeholder was left")
	}
	c.Get("/docs/page-data.md").AssertOK().AssertHeader("Content-Type", "text/markdown; charset=utf-8").AssertSee("# Page data", "```bash")
	apptest.New(t, app).Get("/ru/docs/forms").AssertOK().AssertSee("Формы", "Скачать CSV")
	c.Get("/docs/nope").AssertNotFound()

	// The terms and the policy, with the operator.
	c.Get("/terms").AssertOK().AssertSee("Terms of service", "Ann Lee", "hello@example.com")
	c.Get("/privacy").AssertOK().AssertSee("Privacy policy", "luna_consent", "_ga")
	c.Get("/policy").AssertRedirect("/privacy")

	// For crawlers and language models.
	c.Get("/robots.txt").AssertOK().AssertSee("Disallow: /apps", "Sitemap: http://localhost")
	c.Get("/sitemap.xml").AssertOK().AssertHeader("Content-Type", "application/xml; charset=utf-8").AssertSee("<loc>http://localhost:8080/docs/files</loc>")
	c.Get("/llms.txt").AssertOK().AssertSee("# Luna", "/docs/getting-started.md", "/llms-full.txt")
	full := c.Get("/llms-full.txt").AssertOK().AssertSee("# Getting started", "# End users", "### 1. Create an account").Text()
	if strings.Contains(full, "## # ") || !strings.Contains(full, "# One page, rendered") {
		t.Fatal("llms-full.txt changed a code block's comments")
	}
	c.Get("/llm.txt").AssertRedirect("/llms.txt")

	// A signed-in developer gets the way into the dashboard.
	d := developer(t, apptest.New(t, app), "ann@example.com")
	d.Get("/").AssertOK().AssertSee(`<body class="site">`, `href="/pages"`).AssertDontSee(`href="/register"`)
	d.Get("/pages").AssertOK().AssertSee(`id="consent"`)
}

// TestTagManager: a GTM container after consent, like GA; never on the
// vault's pages.
func TestTagManager(t *testing.T) {
	t.Setenv("GOOGLE_ANALYTICS_ID", "")
	t.Setenv("GOOGLE_TAG_MANAGER_ID", "GTM-TEST123")
	app := newApp(t)
	c := apptest.New(t, app)
	c.Get("/").AssertOK().AssertSee(`id="consent"`, `data-gtm="GTM-TEST123"`, "Google Tag Manager").AssertDontSee(`<script async src="https://www.googletagmanager`)
	c.WithHeader("Cookie", "luna_consent=granted").Get("/").AssertOK().
		AssertSee(`<script async src="https://www.googletagmanager.com/gtm.js?id=GTM-TEST123"></script>`, `'gtm.start'`).
		AssertDontSee(`<script async src="https://www.googletagmanager.com/gtag/js`)

	d := developer(t, apptest.New(t, app), "ann@example.com").WithHeader("Cookie", "luna_consent=granted")
	d.Get("/pages").AssertOK().AssertSee("gtm.js?id=GTM-TEST123")
	d.Get("/vault/unlock").AssertOK().AssertDontSee("googletagmanager", `id="consent"`, "data-consent-open")
	d.Get("/vault/recover").AssertOK().AssertDontSee("googletagmanager")

	t.Setenv("GOOGLE_TAG_MANAGER_ID", "GTM-<script>")
	apptest.New(t, newApp(t)).Get("/").AssertOK().AssertDontSee(`id="consent"`, "googletagmanager")
}

func TestNoAnalyticsWithoutID(t *testing.T) {
	t.Setenv("GOOGLE_ANALYTICS_ID", "")
	t.Setenv("GOOGLE_TAG_MANAGER_ID", "")
	apptest.New(t, newApp(t)).Get("/").AssertOK().AssertDontSee(`id="consent"`, "googletagmanager")
}

// TestLanguagePrefixes: the address says a public page's language: "/…"
// English whatever the browser or the cookie says, "/ru/…", "/ua/…".
func TestLanguagePrefixes(t *testing.T) {
	app := newApp(t)
	c := apptest.New(t, app)
	ru := c.WithHeader("Accept-Language", "ru").WithHeader("Cookie", "luna_lang=ru")

	// "/" stays English; the same page in the other languages is linked.
	ru.Get("/").AssertOK().AssertSee(`<html lang="en"`, `<link rel="canonical" href="http://localhost:8080/">`,
		`<link rel="alternate" hreflang="ru" href="http://localhost:8080/ru/">`,
		`<link rel="alternate" hreflang="uk" href="http://localhost:8080/ua/">`,
		`<link rel="alternate" hreflang="x-default" href="http://localhost:8080/">`)
	ru.Get("/docs/forms").AssertOK().AssertSee(`<html lang="en"`, "Download CSV")

	// /ru/ and /ua/: the language, its own links, the switch keeps the page.
	c.Get("/ru").AssertRedirect("/ru/")
	c.Get("/ua").AssertRedirect("/ua/")
	c.Get("/ru/").AssertOK().AssertSee(`<html lang="ru"`, `<link rel="canonical" href="http://localhost:8080/ru/">`,
		`href="/ru/docs/getting-started"`, `href="/ru/#features"`, `href="/ru/privacy"`)
	c.Get("/ua/docs").AssertOK().AssertSee(`<html lang="uk"`, `href="/ua/docs/forms"`,
		`href="/prefs?lang=ru&amp;back=%2fru%2fdocs"`, `href="/prefs?lang=en&amp;back=%2fdocs"`)
	r := c.Get("/ru/docs/forms").AssertOK().AssertSee(`<html lang="ru"`, "Скачать CSV", `href="/ru/docs/files"`, `href="/ru/docs/forms.md"`)
	if strings.Contains(r.Text(), `href="/docs/files"`) {
		t.Fatal("a guide's link was left in English")
	}
	c.Get("/ru/docs/forms.md").AssertOK().AssertSee("](http://localhost:8080/ru/docs/files)")
	c.Get("/ua/terms").AssertOK().AssertSee(`<html lang="uk"`)
	c.Get("/ua/privacy").AssertOK().AssertSee(`<html lang="uk"`, "luna_consent")
	c.Get("/ua/policy").AssertRedirect("/ua/privacy")
	c.Get("/de/docs").AssertNotFound()

	// The dashboard's own pages still follow the cookie.
	d := developer(t, apptest.New(t, app), "ann@example.com")
	d.WithHeader("Cookie", "luna_lang=uk").Get("/pages").AssertOK().AssertSee(`<html lang="uk"`)
	d.Get("/prefs?lang=uk&back=/ua/docs").AssertRedirect("/ua/docs")

	// For crawlers: every language in the sitemap, with alternates.
	c.Get("/sitemap.xml").AssertOK().AssertSee("<loc>http://localhost:8080/ua/docs/forms</loc>", "<loc>http://localhost:8080/ru/</loc>",
		`xmlns:xhtml="http://www.w3.org/1999/xhtml"`, `<xhtml:link rel="alternate" hreflang="uk" href="http://localhost:8080/ua/docs/forms"/>`)
	c.Get("/robots.txt").AssertOK().AssertSee("Allow: /ru/", "Allow: /ua/")
}

// The Ukrainian guides and legal pages exist for every Russian one, with the
// same sections and placeholders, and /ua/ serves them.
func TestUkrainianContent(t *testing.T) {
	for _, dir := range []string{"docs", "legal"} {
		ru, _ := filepath.Glob(filepath.Join("..", "resources", "content", "ru", dir, "*.md"))
		if len(ru) == 0 {
			t.Fatal("no Russian content in", dir)
		}
		for _, p := range ru {
			uk := strings.Replace(p, string(filepath.Separator)+"ru"+string(filepath.Separator), string(filepath.Separator)+"uk"+string(filepath.Separator), 1)
			a, err1 := os.ReadFile(p)
			b, err2 := os.ReadFile(uk)
			if err1 != nil || err2 != nil {
				t.Fatalf("%s: %v %v", uk, err1, err2)
			}
			shape := func(s string) string {
				var out []string
				for _, line := range strings.Split(s, "\n") {
					if strings.HasPrefix(line, "#") && !strings.HasPrefix(line, "# ") || strings.HasPrefix(line, "## ") || strings.HasPrefix(line, "```") {
						out = append(out, strings.Fields(line)[0])
					}
				}
				// Code blocks keep their placeholders; prose keeps links and inline code.
				fenced := regexp.MustCompile("(?s)```.*?```")
				for _, block := range fenced.FindAllString(s, -1) {
					out = append(out, regexp.MustCompile(`\{\{[a-z.]+\}\}`).FindAllString(block, -1)...)
				}
				out = append(out, regexp.MustCompile(`\{\{[a-z.]+\}\}|\]\([^)]+\)|`+"`[^`\n]+`").FindAllString(fenced.ReplaceAllString(s, ""), -1)...)
				return strings.Join(out, "\n")
			}
			if shape(string(a)) != shape(string(b)) {
				t.Errorf("%s does not match %s (headings, code, links or placeholders)", uk, p)
			}
		}
	}
	app := newApp(t)
	c := apptest.New(t, app)
	c.Get("/ua/docs/forms").AssertOK().AssertSee(`<html lang="uk"`, "Завантажити CSV", `href="/ua/docs/files"`)
	c.Get("/ua/privacy").AssertOK().AssertSee("Політика конфіденційності", "Google Tag Manager")
	c.Get("/ua/terms").AssertOK().AssertSee("Умови використання", `href="/ua/privacy"`)
}
