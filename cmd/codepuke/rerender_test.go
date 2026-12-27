package main

import (
	"context"
	"log"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/codepuke/codepuke/internal/content"
	"github.com/codepuke/codepuke/internal/store"
)

var (
	testStore *store.Store
	testPool  *pgxpool.Pool // raw SQL access for fixtures and assertions
)

func TestMain(m *testing.M) {
	os.Exit(runTests(m))
}

func runTests(m *testing.M) int {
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

	return m.Run()
}

// storedArticle is one row as the re-render pass leaves it.
type storedArticle struct {
	html    string
	version int
	updated time.Time
}

// insertArticle stores an article rendered by an older pipeline, removed
// again when the test ends.
func insertArticle(t *testing.T, slug, md, html string, version int) int64 {
	t.Helper()
	var id int64
	require.NoError(t, testPool.QueryRow(t.Context(), `
		insert into documents (kind, slug, title, author, body_md, body_html, render_version, published_at, updated_at)
		values ('article', $1, $1, 'dan wolf', $2, $3, $4, '2026-01-01T12:00:00Z', '2026-02-01T12:00:00Z')
		returning id`, slug, md, html, version).Scan(&id))
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `delete from documents where id = $1`, id)
	})
	return id
}

func readArticle(t *testing.T, id int64) storedArticle {
	t.Helper()
	var a storedArticle
	require.NoError(t, testPool.QueryRow(t.Context(),
		`select body_html, render_version, updated_at from documents where id = $1`, id).
		Scan(&a.html, &a.version, &a.updated))
	return a
}

// fakeMermaid renders every diagram as the same SVG.
type fakeMermaid struct{}

func (fakeMermaid) RenderSVG(context.Context, []byte) ([]byte, error) {
	return []byte(`<svg id="mermaid-new"></svg>`), nil
}

// stalledMermaid answers only when the request's context ends, like a
// sidecar that stopped responding.
type stalledMermaid struct{}

func (stalledMermaid) RenderSVG(ctx context.Context, _ []byte) ([]byte, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

const (
	tableMD   = "| a | b |\n| --- | --- |\n| 1 | 2 |\n"
	tableV2   = "<table><tr><td>1</td></tr></table>"
	mermaidMD = "```mermaid\nflowchart LR; A-->B\n```\n"
	svgV2     = `<scroll-box><figure class="fig"><svg id="mermaid-old"></svg></figure></scroll-box>`
)

// The subtests run in sequence: each pass re-renders every stale article
// in the database.
func TestRerenderArticles(t *testing.T) {
	pipeline := content.New(content.Options{Mermaid: fakeMermaid{}, Examples: content.NewFSSource(os.DirFS("testdata/none"))})

	t.Run("valid stale articles re-render in place", func(t *testing.T) {
		stale := insertArticle(t, "rerender-table", tableMD, tableV2, content.RenderVersion-1)
		draft := insertArticle(t, "rerender-draft", "## TL;DR\n", `<h2 id="tl-dr">TL;DR</h2>`, 0)
		current := insertArticle(t, "rerender-current", tableMD, "<p>current</p>", content.RenderVersion)
		before := readArticle(t, stale)

		got := rerenderArticles(t.Context(), testStore, pipeline)
		assert.Equal(t, rerenderResult{Rendered: 2}, got)

		after := readArticle(t, stale)
		assert.Contains(t, after.html, "<scroll-box><table>", "the v2 table now scrolls in the column")
		assert.Equal(t, content.RenderVersion, after.version)
		assert.True(t, before.updated.Equal(after.updated), "a re-render is not an edit")
		assert.Contains(t, readArticle(t, draft).html, `id="tldr"`, "drafts re-render too, with GitHub slugs")
		assert.Equal(t, "<p>current</p>", readArticle(t, current).html, "a current render is left alone")

		assert.Equal(t, rerenderResult{}, rerenderArticles(t.Context(), testStore, pipeline), "the next boot has nothing to do")
	})

	t.Run("invalid article is skipped and kept, the rest render", func(t *testing.T) {
		broken := insertArticle(t, "rerender-broken", ":::examples no-such-topic\n", "<p>stored</p>", content.RenderVersion-1)
		fine := insertArticle(t, "rerender-fine", tableMD, tableV2, content.RenderVersion-1)

		got := rerenderArticles(t.Context(), testStore, pipeline)
		assert.Equal(t, rerenderResult{Rendered: 1, Failed: 1}, got)
		kept := readArticle(t, broken)
		assert.Equal(t, "<p>stored</p>", kept.html)
		assert.Equal(t, content.RenderVersion-1, kept.version, "retried on the next boot")
		assert.Equal(t, content.RenderVersion, readArticle(t, fine).version)
	})

	// Without MERMAID_URL the pipeline would quietly turn every diagram
	// into its source; the pass must keep the stored SVG for a later boot.
	t.Run("invalid diagram without a renderer keeps the stored svg", func(t *testing.T) {
		id := insertArticle(t, "rerender-mermaid", mermaidMD, svgV2, content.RenderVersion-1)

		got := rerenderArticles(t.Context(), testStore, content.New(content.Options{}))
		assert.Equal(t, rerenderResult{Failed: 1}, got)
		a := readArticle(t, id)
		assert.Equal(t, svgV2, a.html)
		assert.Equal(t, content.RenderVersion-1, a.version)

		got = rerenderArticles(t.Context(), testStore, pipeline)
		assert.Equal(t, rerenderResult{Rendered: 1}, got, "a boot with the renderer picks it up")
		assert.Contains(t, readArticle(t, id).html, "mermaid-new")
	})

	t.Run("invalid stalled renderer ends the pass at its deadline", func(t *testing.T) {
		first := insertArticle(t, "rerender-stalled-1", mermaidMD, svgV2, content.RenderVersion-1)
		second := insertArticle(t, "rerender-stalled-2", mermaidMD, svgV2, content.RenderVersion-1)

		ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		defer cancel()
		start := time.Now()
		got := rerenderArticles(ctx, testStore, content.New(content.Options{Mermaid: stalledMermaid{}}))
		assert.Less(t, time.Since(start), 5*time.Second)
		assert.Equal(t, rerenderResult{Failed: 1, Left: 1}, got)
		assert.Equal(t, svgV2, readArticle(t, first).html)
		assert.Equal(t, svgV2, readArticle(t, second).html)
	})
}
