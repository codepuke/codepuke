package web_test

import (
	"context"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/codepuke/codepuke/internal/store"
	"github.com/codepuke/codepuke/internal/web"
	"github.com/codepuke/codepuke/ui"
)

var (
	testStore *store.Store
	testPool  *pgxpool.Pool
	site      http.Handler
)

const testManifest = `{
  "sources": [
    {
      "name": "gobspect", "ref": "main", "commit": "abc", "lang": "go",
      "topics": [],
      "projects": [
        {"slug": "gobspect", "docs": [
          {"slug": "overview", "title": "Overview", "file": "docs/gobspect/overview.md", "source": "docs/00-overview.md"},
          {"slug": "streams", "title": "Reading Streams", "file": "docs/gobspect/streams.md", "source": "docs/01-streams.md"}
        ]}
      ]
    }
  ]
}`

func TestMain(m *testing.M) {
	os.Exit(run(m))
}

func run(m *testing.M) int {
	ctx := context.Background()

	ctr, err := tcpostgres.Run(ctx, "postgres:18-alpine",
		tcpostgres.WithDatabase("codepuke"),
		tcpostgres.WithUsername("codepuke"),
		tcpostgres.WithPassword("codepuke"),
		tcpostgres.BasicWaitStrategies(),
	)
	if err != nil {
		log.Printf("start postgres container: %v", err)
		return 1
	}
	defer func() {
		if err := testcontainers.TerminateContainer(ctr); err != nil {
			log.Printf("terminate container: %v", err)
		}
	}()

	databaseURL, err := ctr.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		log.Printf("connection string: %v", err)
		return 1
	}
	if err := store.RunMigrations(ctx, databaseURL); err != nil {
		log.Printf("migrate: %v", err)
		return 1
	}
	if testStore, err = store.New(ctx, databaseURL); err != nil {
		log.Printf("connect store: %v", err)
		return 1
	}
	defer testStore.Close()
	if testPool, err = pgxpool.New(ctx, databaseURL); err != nil {
		log.Printf("connect fixture pool: %v", err)
		return 1
	}
	defer testPool.Close()

	if err := seedFixtures(ctx); err != nil {
		log.Printf("seed fixtures: %v", err)
		return 1
	}

	site, err = web.New(web.Deps{
		Store:   testStore,
		Content: fstest.MapFS{"manifest.json": {Data: []byte(testManifest)}},
		BaseURL: "https://codepuke.example",
	})
	if err != nil {
		log.Printf("build handler: %v", err)
		return 1
	}

	return m.Run()
}

// seedFixtures inserts two published articles (2025 and 2026, one tagged),
// one draft that must stay invisible, and two docs for gobspect.
func seedFixtures(ctx context.Context) error {
	sql := `
	insert into categories (slug, name) values ('wire-format', 'wire format'), ('unused', 'unused');

	insert into documents (kind, slug, title, author, body_md, body_html, render_version, published_at)
	values
	  ('article', 'first-record', 'The First Record', 'dan wolf', '# md',
	   '<h2 id="alpha"><a class="offset-anchor" href="#alpha">0x01</a> Alpha</h2><p>body one</p>',
	   1, '2025-03-01T12:00:00Z'),
	  ('article', 'second-record', 'The Second Record', 'dan wolf', '# md',
	   '<p>body two</p><scroll-box><pre class="chroma"><span class="kd">func</span></pre></scroll-box>',
	   1, '2026-01-15T12:00:00Z'),
	  ('article', 'a-draft', 'A Draft', 'dan wolf', '# md', '<p>draft</p>', 1, null);

	insert into document_categories (document_id, category_id)
	select d.id, c.id from documents d, categories c
	where d.slug = 'second-record' and c.slug = 'wire-format';

	insert into documents (kind, project_id, slug, title, description, author, body_md, body_html, render_version, published_at)
	select 'doc', p.id, v.slug, v.title, v.description, 'dan wolf', '# md', v.body, 1, now()
	from projects p,
	     (values ('overview', 'Overview', '', '<p>the overview doc</p>'),
	             ('streams', 'Reading Streams', 'how streams are read',
	              '<h2 id="frames"><a class="offset-anchor" href="#frames">0x01</a> Reading Frames</h2><p>the streams doc</p>')) as v(slug, title, description, body)
	where p.slug = 'gobspect';
	`
	_, err := testPool.Exec(ctx, sql)
	return err
}

func get(t *testing.T, path string) (int, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	site.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec.Code, rec.Body.String()
}

func TestHome(t *testing.T) {
	t.Parallel()

	code, body := get(t, "/")
	require.Equal(t, http.StatusOK, code)

	assert.Contains(t, body, `<h1 class="wordmark">codepuke</h1>`)
	assert.Contains(t, body, `<nav class="jump-links" aria-label="sections">`)
	assert.Contains(t, body, `class="record-row"`)
	assert.Contains(t, body, "The Second Record", "newest first")
	assert.Contains(t, body, `<span class="offset">0x0000</span>`, "offsets restart at 0x0000")
	assert.Contains(t, body, `<span class="offset">0x0040</span>`, "position times 0x40")
	assert.NotContains(t, body, "A Draft", "drafts are invisible")
	assert.Contains(t, body, `href="/tags/wire-format"`)
	assert.Contains(t, body, "gob", "family aside renders")
	assert.Contains(t, body, "2 records")
	assert.Contains(t, body, `<div class="role">library // go</div>`, "the aside labels roles")
	assert.Less(t, strings.Index(body, ">gobspect</a>"), strings.Index(body, ">gobdotnet</a>"), "projects in display order")
}

func TestLayout(t *testing.T) {
	t.Parallel()

	_, body := get(t, "/projects")
	assert.Contains(t, body, `<a class="skip-link" href="#main.content">`)
	assert.Contains(t, body, `<main class="site-main" id="main.content"><!--email_off-->`)
	assert.Contains(t, body, `<!--/email_off--></main>`)
	assert.Contains(t, body, `<nav aria-label="site">`)
	assert.Contains(t, body, `<meta name="color-scheme" content="light dark">`)
	assert.Contains(t, body, `<meta name="description" content="`+ui.SiteDescription+`">`)
	assert.Contains(t, body, `<meta property="og:title" content="projects // codepuke">`)
	assert.Contains(t, body, `<meta property="og:url" content="https://codepuke.example/projects">`)
	assert.Contains(t, body, `<link rel="canonical" href="https://codepuke.example/projects">`)
	assert.Regexp(t, `<link rel="stylesheet" href="/static/site.css\?v=[0-9a-f]{12}">`, body)
	assert.Regexp(t, `<script src="/static/site.js\?v=[0-9a-f]{12}" defer>`, body)

	code, missing := get(t, "/nope")
	require.Equal(t, http.StatusNotFound, code)
	assert.NotContains(t, missing, "canonical", "an error page has no canonical URL")
	assert.NotContains(t, missing, "og:url")

	rec := httptest.NewRecorder()
	site.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/projects", nil))
	assert.Empty(t, rec.Header().Get("X-Robots-Tag"), "production is indexable")
}

// On docs pages the skip link passes the docs nav (and the phone contents
// bar) as well as the header: it targets the article, or the not-found
// block of a docs 404.
func TestSkipLinkTargets(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name, path, href, target string
	}{
		{"docs page", "/docs/gobspect/overview", "#docs.content", `<article class="prose docs-prose" id="docs.content">`},
		{"docs 404", "/docs/gobspect/nope", "#docs.content", `<div class="notfound" id="docs.content">`},
		{"article", "/articles/second-record", "#main.content", `<main class="site-main" id="main.content">`},
		{"site 404", "/nope", "#main.content", `<main class="site-main" id="main.content">`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, body := get(t, tt.path)
			assert.Contains(t, body, `<a class="skip-link" href="`+tt.href+`">`)
			assert.Contains(t, body, tt.target)
			assert.Equal(t, 1, strings.Count(body, ` id="`+strings.TrimPrefix(tt.href, "#")+`"`), "one target")
		})
	}
}

func TestNoIndex(t *testing.T) {
	t.Parallel()

	staging, err := web.New(web.Deps{
		Store:   testStore,
		Content: fstest.MapFS{"manifest.json": {Data: []byte(testManifest)}},
		BaseURL: "https://dev.codepuke.example",
		NoIndex: true,
	})
	require.NoError(t, err)
	for _, path := range []string{"/", "/docs/gobspect/overview", "/static/site.css", "/nope"} {
		rec := httptest.NewRecorder()
		staging.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		assert.Equal(t, "noindex", rec.Header().Get("X-Robots-Tag"), path)
	}
}

func TestArticlePage(t *testing.T) {
	t.Parallel()

	code, body := get(t, "/articles/second-record")
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, `class="kicker article-kicker"`)
	assert.Contains(t, body, "article // 2026-01-15 // dan wolf")
	assert.Contains(t, body, "The Second Record")
	assert.Contains(t, body, `<scroll-box><pre class="chroma">`, "stored HTML passes through unescaped")
	assert.Contains(t, body, `<span class="kd">func</span>`)
	assert.NotContains(t, body, "copy-code", "copy buttons come from JS only, so a no-JS page has none")

	code, _ = get(t, "/articles/nope")
	assert.Equal(t, http.StatusNotFound, code)

	code, _ = get(t, "/articles/a-draft")
	assert.Equal(t, http.StatusNotFound, code, "drafts are not addressable")
}

func TestTagPage(t *testing.T) {
	t.Parallel()

	code, body := get(t, "/tags/wire-format")
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, "wire format")
	assert.Contains(t, body, "The Second Record")
	assert.NotContains(t, body, "The First Record", "untagged article filtered out")

	code, _ = get(t, "/tags/nope")
	assert.Equal(t, http.StatusNotFound, code)
}

func TestArchivePage(t *testing.T) {
	t.Parallel()

	code, body := get(t, "/archive")
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, `id="y2026"`)
	assert.Contains(t, body, `id="y2025"`)
	assert.Contains(t, body, `href="#y2026"`, "seek row targets year heads")
	assert.Contains(t, body, `class="archive-row"`)
	assert.Contains(t, body, "1 records")
}

func TestProjectsPage(t *testing.T) {
	t.Parallel()

	code, body := get(t, "/projects")
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, `class="family-head"`)
	assert.Contains(t, body, "6 projects")
	assert.Contains(t, body, `class="card"`)
	assert.Contains(t, body, "gobdotnet")
	assert.Contains(t, body, `<a class="card-name" href="/docs/gobspect/overview">gobspect</a>`, "the name links the docs")
	assert.Contains(t, body, `<a class="card-open" href="/docs/gobspect/overview">docs</a>`, "documented project opens to docs")
	assert.Contains(t, body, `<a class="card-open" href="https://github.com/codepuke/gobts">repo</a>`, "undocumented project opens to repo")
	assert.Contains(t, body, `<div class="role">port // python</div>`)
	assert.Less(t, strings.Index(body, ">gq</a>"), strings.Index(body, ">pygob</a>"), "projects in display order")
}

func TestDocsPages(t *testing.T) {
	t.Parallel()

	t.Run("doc page renders nav twice", func(t *testing.T) {
		t.Parallel()
		code, body := get(t, "/docs/gobspect/streams")
		require.Equal(t, http.StatusOK, code)
		assert.Contains(t, body, "the streams doc")
		assert.Equal(t, 2, countOccurrences(body, `class="docs-nav"`), "sidebar copy plus contents-bar copy")
		assert.Contains(t, body, `<details class="docs-toc">`)
		assert.Contains(t, body, `aria-current="page"`)
		assert.Contains(t, body, `<span>00</span>Overview`)
		assert.Contains(t, body, `<span>01</span>Reading Streams`)
	})

	t.Run("active item lists its h2 sections", func(t *testing.T) {
		t.Parallel()
		_, body := get(t, "/docs/gobspect/streams")
		assert.Equal(t, 2, countOccurrences(body, `class="nav-sub"`), "both nav copies carry the outline")
		assert.Contains(t, body, `data-title="Reading Frames"`)
		assert.Contains(t, body, `href="#frames"`)
		assert.Contains(t, body, `<span>0x01</span>`)

		_, overview := get(t, "/docs/gobspect/overview")
		assert.NotContains(t, overview, "nav-sub", "pages without h2s get no outline")
	})

	t.Run("project switcher and repo link", func(t *testing.T) {
		t.Parallel()
		_, body := get(t, "/docs/gobspect/streams")
		assert.Contains(t, body, `<div class="nav-group">// gob</div>`)
		assert.Equal(t, 2, countOccurrences(body, `<ul class="docs-family">`), "both nav copies carry the switcher")
		assert.Contains(t, body, `<a href="/docs/gobspect/overview" class="on" aria-current="true">gobspect</a>`)
		assert.Contains(t, body, `<a href="https://github.com/codepuke/pygob">pygob</a>`, "an undocumented project links its repo")
		assert.Less(t, strings.Index(body, ">gobspect</a></li>"), strings.Index(body, ">gobdotnet</a></li>"), "switcher in display order")
		assert.Contains(t, body, `href="https://github.com/codepuke/gobspect" aria-label="gobspect on GitHub"`)
	})

	t.Run("pager links neighbours in nav order", func(t *testing.T) {
		t.Parallel()
		_, streams := get(t, "/docs/gobspect/streams")
		assert.Contains(t, streams, `<a class="pager-prev" href="/docs/gobspect/overview" rel="prev">`)
		assert.Contains(t, streams, `<span class="pager-title">Overview</span>`)
		assert.NotContains(t, streams, "pager-next", "the last page has no next")

		_, overview := get(t, "/docs/gobspect/overview")
		assert.Contains(t, overview, `<a class="pager-next" href="/docs/gobspect/streams" rel="next">`)
		assert.Contains(t, overview, `<span class="pager-dir">next // 01 →</span>`)
		assert.NotContains(t, overview, "pager-prev", "the first page has no prev")
	})

	t.Run("doc meta", func(t *testing.T) {
		t.Parallel()
		_, body := get(t, "/docs/gobspect/streams")
		assert.Contains(t, body, `<meta name="description" content="how streams are read">`)
		assert.Contains(t, body, `<link rel="canonical" href="https://codepuke.example/docs/gobspect/streams">`)

		_, overview := get(t, "/docs/gobspect/overview")
		assert.Contains(t, overview, `<meta name="description" content="decode-only introspection`, "falls back to the project description")
	})

	t.Run("project root redirects to first doc", func(t *testing.T) {
		t.Parallel()
		rec := httptest.NewRecorder()
		site.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/docs/gobspect", nil))
		assert.Equal(t, http.StatusFound, rec.Code)
		assert.Equal(t, "/docs/gobspect/overview", rec.Header().Get("Location"))
	})

	t.Run("docs index redirects to projects", func(t *testing.T) {
		t.Parallel()
		rec := httptest.NewRecorder()
		site.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/docs", nil))
		assert.Equal(t, http.StatusFound, rec.Code)
		assert.Equal(t, "/projects", rec.Header().Get("Location"))
	})

	t.Run("unknown project and doc 404", func(t *testing.T) {
		t.Parallel()
		code, body := get(t, "/docs/nope/overview")
		assert.Equal(t, http.StatusNotFound, code)
		assert.NotContains(t, body, "docs-nav")

		code, body = get(t, "/docs/gobspect/nope")
		assert.Equal(t, http.StatusNotFound, code)
		assert.Contains(t, body, "NOT FOUND")
		assert.Contains(t, body, "no such page in the gobspect docs")
		assert.Equal(t, 2, countOccurrences(body, `class="docs-nav"`), "a known project keeps its nav")
		assert.Contains(t, body, `<span>00</span>Overview`)
		assert.NotContains(t, body, `aria-current="page"`, "no page is active")
	})
}

func TestTrailingSlashRedirects(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name, path string
		wantCode   int
		wantLoc    string
	}{
		// valid
		{"docs root", "/docs/", http.StatusMovedPermanently, "/docs"},
		{"project", "/docs/gobspect/", http.StatusMovedPermanently, "/docs/gobspect"},
		{"page", "/docs/gobspect/streams/", http.StatusMovedPermanently, "/docs/gobspect/streams"},
		{"query kept", "/docs/gobspect/streams/?x=1", http.StatusMovedPermanently, "/docs/gobspect/streams?x=1"},

		// edge: nothing steers a redirect off the site
		{"escaped slashes stay a path", "/docs/%2F%2Fevil.com/", http.StatusMovedPermanently, "/docs/%2F%2Fevil.com"},
		// ServeMux cleans the path itself; the target stays on the site
		{"protocol-relative path stays on the site", "//evil.com/", http.StatusTemporaryRedirect, "/evil.com/"},
		{"other trailing slashes 404", "/projects/", http.StatusNotFound, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			rec := httptest.NewRecorder()
			site.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tt.path, nil))
			assert.Equal(t, tt.wantCode, rec.Code)
			assert.Equal(t, tt.wantLoc, rec.Header().Get("Location"))
		})
	}
}

func TestNotFound(t *testing.T) {
	t.Parallel()

	code, body := get(t, "/definitely/not/a/page")
	assert.Equal(t, http.StatusNotFound, code)
	assert.Contains(t, body, "NOT FOUND")
	assert.Contains(t, body, "0x194")
	assert.Contains(t, body, `<a href="/">seek to 0x0000</a>`)
	assert.Contains(t, body, `<a href="/projects">projects</a>`)
}

func TestStatic(t *testing.T) {
	t.Parallel()

	code, body := get(t, "/static/site.css")
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, "--color-accent")

	code, body = get(t, "/static/site.js")
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, `customElements.define("code-tabs"`)
	assert.Contains(t, body, `customElements.define("scroll-box"`)
	// Copy buttons (design-system.md 4g) exist only in JS: the server
	// renders no markup for them.
	assert.Contains(t, body, `button.setAttribute("aria-label", "Copy code")`)
	assert.Contains(t, body, `navigator.clipboard.writeText`)
	assert.Contains(t, body, `setAttribute("role", "status")`)

	code, body = get(t, "/static/site.css")
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, ".copy-code {")
	assert.Contains(t, body, ".visually-hidden {")

	code, _ = get(t, ui.Asset("site.css"))
	assert.Equal(t, http.StatusOK, code, "versioned asset URLs resolve")
}

// A ?v= naming the file's current hash can be cached for good; any other
// v (an old pod serving a new page's URL during a rollout, or a stale
// link) must not be cached under that URL at all.
func TestStaticCaching(t *testing.T) {
	t.Parallel()

	current := ui.Asset("site.css")
	require.Contains(t, current, "?v=")
	tests := []struct {
		name, path, want string
	}{
		{"valid current hash", current, "public, max-age=31536000, immutable"},
		{"valid current hash, another file", ui.Asset("favicon.svg"), "public, max-age=31536000, immutable"},
		{"valid no version", "/static/site.css", "public, max-age=300"},
		{"invalid other hash", "/static/site.css?v=000000000000", "no-store"},
		{"invalid another file's hash", "/static/site.js" + current[strings.Index(current, "?"):], "no-store"},
		{"invalid empty version", "/static/site.css?v=", "no-store"},
		{"invalid repeated version", current + "&v=000000000000", "no-store"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			rec := httptest.NewRecorder()
			site.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tt.path, nil))
			assert.Equal(t, http.StatusOK, rec.Code, "every version still serves the file")
			assert.Equal(t, tt.want, rec.Header().Get("Cache-Control"))
		})
	}
}

func TestRSS(t *testing.T) {
	t.Parallel()

	code, body := get(t, "/rss.xml")
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, `<rss version="2.0">`)
	assert.Contains(t, body, "https://codepuke.example/articles/second-record")
	assert.NotContains(t, body, "a-draft")

	pub, err := time.Parse(time.RFC1123Z, "Thu, 15 Jan 2026 12:00:00 +0000")
	require.NoError(t, err)
	assert.Contains(t, body, pub.Format(time.RFC1123Z))
}

func countOccurrences(s, sub string) int {
	return strings.Count(s, sub)
}
