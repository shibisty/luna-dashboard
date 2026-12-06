package tests

import (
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
	apptest.New(t, app).WithHeader("Accept-Language", "ru").Get("/docs/forms").AssertOK().AssertSee("Формы", "Скачать CSV")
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
