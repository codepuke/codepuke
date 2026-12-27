package store_test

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

	"github.com/codepuke/codepuke/internal/store"
)

var (
	databaseURL string
	testStore   *store.Store
	testPool    *pgxpool.Pool // raw SQL access for fixtures and assertions
)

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

	databaseURL, err = ctr.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		log.Printf("connection string: %v", err)
		return 1
	}

	if err := store.RunMigrations(ctx, databaseURL); err != nil {
		log.Printf("migrate: %v", err)
		return 1
	}

	testStore, err = store.New(ctx, databaseURL)
	if err != nil {
		log.Printf("connect store: %v", err)
		return 1
	}
	defer testStore.Close()

	testPool, err = pgxpool.New(ctx, databaseURL)
	if err != nil {
		log.Printf("connect fixture pool: %v", err)
		return 1
	}
	defer testPool.Close()

	return m.Run()
}

// TestMain already ran the migrations once; a second Up must be a no-op
// because the server migrates on every boot.
func TestMigrationsIdempotent(t *testing.T) {
	t.Parallel()

	require.NoError(t, store.RunMigrations(t.Context(), databaseURL))
}

func TestSeed(t *testing.T) {
	t.Parallel()

	families, err := testStore.ListFamilies(t.Context())
	require.NoError(t, err)
	require.Len(t, families, 1)

	gob := families[0]
	assert.Equal(t, "gob", gob.Name)
	assert.NotEmpty(t, gob.Descriptor)

	projects, err := testStore.ListProjectsByFamily(t.Context(), gob.ID)
	require.NoError(t, err)

	var slugs, roles []string
	for _, p := range projects {
		slugs = append(slugs, p.Slug)
		roles = append(roles, p.Role)
		assert.NotEmpty(t, p.Name, "project %s has no name", p.Slug)
		assert.NotEmpty(t, p.Description, "project %s has no description", p.Slug)
	}
	assert.Equal(t,
		[]string{"gobspect", "gq", "gobspect-mcp", "gobts", "pygob", "gobdotnet"},
		slugs, "seeded projects, in display order: the library, what is built on it, the ports")
	assert.Equal(t,
		[]string{"library // go", "cli // go", "mcp server // go", "port // typescript", "port // python", "port // c#"},
		roles)

	all, err := testStore.ListProjects(t.Context())
	require.NoError(t, err)
	require.Len(t, all, len(projects))
	assert.Equal(t, "gobspect", all[0].Slug, "ListProjects uses the same order")
}

func TestSyncWrites(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	t.Run("doc description round trips", func(t *testing.T) {
		t.Parallel()
		doc := store.SyncedDoc{
			ProjectSlug: "pygob", Slug: "store-test-doc", Title: "Store Test",
			Description: "a page for the store test", BodyMD: "md", BodyHTML: "<p>html</p>", RenderVersion: 2,
		}
		require.NoError(t, testStore.UpsertDoc(ctx, doc))
		t.Cleanup(func() {
			_, _ = testPool.Exec(context.Background(), `delete from documents where slug = 'store-test-doc'`)
		})

		got, err := testStore.GetDoc(ctx, "pygob", "store-test-doc")
		require.NoError(t, err)
		assert.Equal(t, "a page for the store test", got.Description)

		doc.Description = "changed"
		require.NoError(t, testStore.UpsertDoc(ctx, doc))
		got, err = testStore.GetDoc(ctx, "pygob", "store-test-doc")
		require.NoError(t, err)
		assert.Equal(t, "changed", got.Description, "an upsert updates the description")
	})

	t.Run("unknown project", func(t *testing.T) {
		t.Parallel()
		err := testStore.UpsertDoc(ctx, store.SyncedDoc{ProjectSlug: "nope", Slug: "x"})
		require.ErrorContains(t, err, "unknown project")
		require.ErrorContains(t, testStore.SetProjectVersion(ctx, "nope", "v1"), "unknown project")
	})
}

// TestSetProjectVersion is not parallel: it changes a seeded row the seed
// test reads.
func TestSetProjectVersion(t *testing.T) {
	ctx := t.Context()
	version := func() *string {
		t.Helper()
		var v *string
		require.NoError(t, testPool.QueryRow(ctx, `select version from projects where slug = 'gobts'`).Scan(&v))
		return v
	}

	require.NoError(t, testStore.SetProjectVersion(ctx, "gobts", "v1.2.0"))
	assert.Equal(t, new("v1.2.0"), version())

	require.NoError(t, testStore.SetProjectVersion(ctx, "gobts", ""))
	assert.Nil(t, version(), "an empty version clears it")
}

func insertDocument(t *testing.T, kind, slug string, version *string) (int64, error) {
	t.Helper()

	var id int64
	err := testPool.QueryRow(t.Context(), `
		insert into documents (kind, slug, title, author, body_md, body_html, render_version, version)
		values ($1, $2, 'title', 'dan wolf', '# md', '<h1>md</h1>', 1, $3)
		returning id`,
		kind, slug, version).Scan(&id)
	if err == nil {
		t.Cleanup(func() {
			_, _ = testPool.Exec(context.Background(), `delete from documents where id = $1`, id)
		})
	}
	return id, err
}

func TestDocumentConstraints(t *testing.T) {
	t.Parallel()

	t.Run("valid article insert defaults latest true", func(t *testing.T) {
		t.Parallel()

		id, err := insertDocument(t, "article", "doc-valid", nil)
		require.NoError(t, err)

		var latest bool
		var publishedAt *string
		err = testPool.QueryRow(t.Context(),
			`select latest, published_at::text from documents where id = $1`, id).
			Scan(&latest, &publishedAt)
		require.NoError(t, err)
		assert.True(t, latest)
		assert.Nil(t, publishedAt, "unpublished insert stays a draft")
	})

	t.Run("invalid kind rejected", func(t *testing.T) {
		t.Parallel()

		_, err := insertDocument(t, "podcast", "doc-badkind", nil)
		require.ErrorContains(t, err, "documents_kind_check")
	})

	t.Run("duplicate slug with null version rejected", func(t *testing.T) {
		t.Parallel()

		_, err := insertDocument(t, "article", "doc-dup", nil)
		require.NoError(t, err)

		_, err = insertDocument(t, "article", "doc-dup", nil)
		require.ErrorContains(t, err, "duplicate key")
	})

	t.Run("same slug with distinct versions accepted", func(t *testing.T) {
		t.Parallel()

		_, err := insertDocument(t, "doc", "doc-versioned", new("v1.0"))
		require.NoError(t, err)

		_, err = insertDocument(t, "doc", "doc-versioned", new("v1.1"))
		require.NoError(t, err)
	})

	t.Run("same kind and slug across kinds accepted", func(t *testing.T) {
		t.Parallel()

		_, err := insertDocument(t, "article", "doc-crosskind", nil)
		require.NoError(t, err)

		_, err = insertDocument(t, "doc", "doc-crosskind", nil)
		require.NoError(t, err)
	})
}

func TestCategoryCascade(t *testing.T) {
	t.Parallel()

	ctx := t.Context()

	docID, err := insertDocument(t, "article", "doc-cascade", nil)
	require.NoError(t, err)

	var catID int64
	require.NoError(t, testPool.QueryRow(ctx, `
		insert into categories (slug, name)
		values ('cascade-cat', 'cascade cat')
		returning id`).Scan(&catID))
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `delete from categories where id = $1`, catID)
	})

	_, err = testPool.Exec(ctx, `
		insert into document_categories (document_id, category_id)
		values ($1, $2)`, docID, catID)
	require.NoError(t, err)

	_, err = testPool.Exec(ctx, `delete from documents where id = $1`, docID)
	require.NoError(t, err)

	var joinRows, catRows int
	require.NoError(t, testPool.QueryRow(ctx,
		`select count(*) from document_categories where document_id = $1`, docID).Scan(&joinRows))
	require.NoError(t, testPool.QueryRow(ctx,
		`select count(*) from categories where id = $1`, catID).Scan(&catRows))

	assert.Zero(t, joinRows, "join rows cascade with the document")
	assert.Equal(t, 1, catRows, "the category itself survives")
}

func TestArticleRerender(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	read := func(t *testing.T, id int64) (html string, version int, updated time.Time) {
		t.Helper()
		require.NoError(t, testPool.QueryRow(ctx,
			`select body_html, render_version, updated_at from documents where id = $1`, id).
			Scan(&html, &version, &updated))
		return html, version, updated
	}
	stale := func(t *testing.T, version int, id int64) (store.StaleArticle, bool) {
		t.Helper()
		rows, err := testStore.ListStaleArticles(ctx, version)
		require.NoError(t, err)
		for _, a := range rows {
			if a.ID == id {
				return a, true
			}
		}
		return store.StaleArticle{}, false
	}

	t.Run("valid write keeps updated_at and leaves the stale list", func(t *testing.T) {
		t.Parallel()
		id, err := insertDocument(t, "article", "rerender-valid", nil)
		require.NoError(t, err)
		a, ok := stale(t, 3, id)
		require.True(t, ok, "a version 1 article is stale at 3")
		assert.Equal(t, "rerender-valid", a.Slug)
		assert.Equal(t, "# md", a.BodyMD)
		_, _, before := read(t, id)

		wrote, err := testStore.SetArticleRender(ctx, id, "<p>v3</p>", 3, a.UpdatedAt)
		require.NoError(t, err)
		assert.True(t, wrote)
		html, version, after := read(t, id)
		assert.Equal(t, "<p>v3</p>", html)
		assert.Equal(t, 3, version)
		assert.True(t, before.Equal(after), "updated_at drives the admin list; a re-render is not an edit")
		_, ok = stale(t, 3, id)
		assert.False(t, ok)

		wrote, err = testStore.SetArticleRender(ctx, id, "<p>again</p>", 3, a.UpdatedAt)
		require.NoError(t, err)
		assert.False(t, wrote, "a second replica finds nothing left to do")
	})

	t.Run("invalid write after a concurrent save", func(t *testing.T) {
		t.Parallel()
		id, err := insertDocument(t, "article", "rerender-edited", nil)
		require.NoError(t, err)
		a, ok := stale(t, 3, id)
		require.True(t, ok)
		_, err = testPool.Exec(ctx, `update documents set body_md = 'edited', updated_at = now() + interval '1 second' where id = $1`, id)
		require.NoError(t, err)

		wrote, err := testStore.SetArticleRender(ctx, id, "<p>stale markdown</p>", 3, a.UpdatedAt)
		require.NoError(t, err)
		assert.False(t, wrote)
		html, version, _ := read(t, id)
		assert.Equal(t, "<h1>md</h1>", html)
		assert.Equal(t, 1, version)
	})

	t.Run("invalid write never lowers the version", func(t *testing.T) {
		t.Parallel()
		id, err := insertDocument(t, "article", "rerender-newer", nil)
		require.NoError(t, err)
		_, err = testPool.Exec(ctx, `update documents set render_version = 4 where id = $1`, id)
		require.NoError(t, err)
		_, ok := stale(t, 3, id)
		assert.False(t, ok, "a newer render is not stale to an older build")
		_, _, updated := read(t, id)

		wrote, err := testStore.SetArticleRender(ctx, id, "<p>older build</p>", 3, updated)
		require.NoError(t, err)
		assert.False(t, wrote)
	})

	t.Run("invalid docs are not articles", func(t *testing.T) {
		t.Parallel()
		id, err := insertDocument(t, "doc", "rerender-doc", nil)
		require.NoError(t, err)
		_, ok := stale(t, 3, id)
		assert.False(t, ok)
		_, _, updated := read(t, id)
		wrote, err := testStore.SetArticleRender(ctx, id, "<p>x</p>", 3, updated)
		require.NoError(t, err)
		assert.False(t, wrote)
	})
}
