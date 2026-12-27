package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/codepuke/codepuke/internal/content"
	"github.com/codepuke/codepuke/internal/store"
)

// rerenderBudget bounds the article pass at boot. The startup probe allows
// 120 seconds and waiting for the mermaid sidecar may take 90 of them;
// articles not reached are picked up by the next boot.
const rerenderBudget = 25 * time.Second

// rerenderResult counts one pass: articles written, articles that failed to
// render (kept as stored, retried next time), articles another writer
// changed first, and articles the deadline left for the next pass.
type rerenderResult struct {
	Rendered, Failed, Skipped, Left int
}

// rerenderArticles brings every article rendered below content.RenderVersion
// up to date from its stored markdown, at boot and in sync-db, the way
// syncDB re-renders every doc. Articles are authored in the database and
// never pass CI, so nothing here is fatal: an article that fails to render
// is logged and keeps its stored HTML and version. Mermaid is strict, so a
// server without a renderer never replaces a stored diagram with its
// source. Each row is written on its own, only if still stale and unedited
// since it was read, and the pass stops at rerenderBudget.
func rerenderArticles(ctx context.Context, st *store.Store, pipeline *content.Pipeline) rerenderResult {
	ctx, cancel := context.WithTimeout(ctx, rerenderBudget)
	defer cancel()

	var res rerenderResult
	stale, err := st.ListStaleArticles(ctx, content.RenderVersion)
	if err != nil {
		slog.Error("re-render articles", "err", err)
		return res
	}
	for i, a := range stale {
		if ctx.Err() != nil {
			res.Left = len(stale) - i
			slog.Warn("re-render articles: out of time, the rest wait for the next boot", "left", res.Left)
			break
		}
		// No options, exactly as the editor's save renders an article.
		html, err := pipeline.Render(ctx, []byte(a.BodyMD), content.WithStrictMermaid())
		if err != nil {
			res.Failed++
			slog.Error("re-render article", "slug", a.Slug, "err", err)
			continue
		}
		wrote, err := st.SetArticleRender(ctx, a.ID, string(html), content.RenderVersion, a.UpdatedAt)
		switch {
		case err != nil:
			res.Failed++
			slog.Error("re-render article", "slug", a.Slug, "err", err)
		case wrote:
			res.Rendered++
		default:
			res.Skipped++ // edited or re-rendered since it was read
		}
	}
	slog.Info("articles re-rendered", "version", content.RenderVersion,
		"rendered", res.Rendered, "failed", res.Failed, "skipped", res.Skipped, "left", res.Left)
	return res
}
