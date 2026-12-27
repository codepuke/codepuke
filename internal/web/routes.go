// Package web wires HTTP routing, handlers, and middleware. Handlers only
// read stored HTML; nothing here renders markdown.
package web

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"time"

	"github.com/codepuke/codepuke/internal/auth"
	"github.com/codepuke/codepuke/internal/content"
	"github.com/codepuke/codepuke/internal/store"
	"github.com/codepuke/codepuke/ui"
)

// Deps is everything the handlers need.
type Deps struct {
	Store *store.Store
	// Content is the synced content tree; its manifest drives docs
	// navigation.
	Content fs.FS
	// BaseURL is the public origin for absolute links (RSS, canonical
	// URLs).
	BaseURL string
	// NoIndex sends X-Robots-Tag: noindex on every response (staging).
	NoIndex bool
	// Auth gates /admin; nil disables the admin surface entirely (its
	// routes are simply not registered, so everything under it is a 404).
	Auth *auth.Authenticator
	// Renderer is the markdown pipeline behind the editor's save and
	// preview round trips. Required when Auth is set; public request
	// handlers never touch it.
	Renderer *content.Pipeline
}

// Pinger reports whether the backing database is reachable.
type Pinger interface {
	Ping(context.Context) error
}

// Probes registers the probe split from deploy/PLAN.md: healthz has no
// dependencies, readyz touches the database.
func Probes(mux *http.ServeMux, db Pinger) {
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "ok\n")
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := db.Ping(ctx); err != nil {
			http.Error(w, "database unreachable", http.StatusServiceUnavailable)
			return
		}
		io.WriteString(w, "ok\n")
	})
}

// New builds the site handler.
func New(deps Deps) (http.Handler, error) {
	manifest, err := content.LoadManifest(deps.Content)
	if err != nil {
		return nil, fmt.Errorf("load content manifest: %w", err)
	}

	if deps.Auth != nil && deps.Renderer == nil {
		return nil, fmt.Errorf("web.New: Auth requires Renderer")
	}

	h := &handlers{
		store:    deps.Store,
		baseURL:  deps.BaseURL,
		manifest: manifest,
		docs:     map[string]content.ManifestProject{},
		auth:     deps.Auth,
		renderer: deps.Renderer,
	}
	for _, src := range manifest.Sources {
		for _, proj := range src.Projects {
			if len(proj.Docs) > 0 {
				h.docs[proj.Slug] = proj
			}
		}
	}

	mux := http.NewServeMux()
	Probes(mux, deps.Store)

	mux.HandleFunc("/", h.notFound) // anything no other pattern claims
	mux.HandleFunc("GET /{$}", h.home)
	mux.HandleFunc("GET /articles/{slug}", h.article)
	mux.HandleFunc("GET /tags/{slug}", h.tag)
	mux.HandleFunc("GET /archive", h.archive)
	mux.HandleFunc("GET /projects", h.projects)
	mux.HandleFunc("GET /docs", h.docsIndex)
	mux.HandleFunc("GET /docs/{project}", h.docsProject)
	mux.HandleFunc("GET /docs/{project}/{slug}", h.docPage)
	// A trailing slash redirects to the form without it. Each target is
	// built from the matched path values, never from the raw path, so no
	// request can steer a redirect off the site (a generic slash-stripper
	// would turn //evil.com/ into a redirect to //evil.com).
	mux.HandleFunc("GET /docs/{$}", func(w http.ResponseWriter, r *http.Request) {
		slashRedirect(w, r, "/docs")
	})
	mux.HandleFunc("GET /docs/{project}/{$}", func(w http.ResponseWriter, r *http.Request) {
		slashRedirect(w, r, "/docs/"+url.PathEscape(r.PathValue("project")))
	})
	mux.HandleFunc("GET /docs/{project}/{slug}/{$}", func(w http.ResponseWriter, r *http.Request) {
		slashRedirect(w, r, "/docs/"+url.PathEscape(r.PathValue("project"))+"/"+url.PathEscape(r.PathValue("slug")))
	})
	mux.HandleFunc("GET /rss.xml", h.rss)

	if h.auth != nil {
		mux.HandleFunc("GET /auth/login", h.authLogin)
		mux.HandleFunc("GET /auth/callback", h.authCallback)
		mux.HandleFunc("GET /auth/logout", h.authLogout)
		mux.Handle("GET /admin", h.requireAuthor(h.adminIndex))
		mux.Handle("POST /admin/articles", h.requireAuthor(h.adminCreate))
		mux.Handle("GET /admin/articles/{id}", h.requireAuthor(h.adminEditor))
		mux.Handle("POST /admin/articles/{id}", h.requireAuthor(h.adminSave))
		mux.Handle("POST /admin/preview", h.requireAuthor(h.adminPreview))
	}

	static := http.FileServerFS(staticFS())
	mux.Handle("GET /static/", http.StripPrefix("/static/", cacheStatic(static)))

	if deps.NoIndex {
		return noIndex(mux), nil
	}
	return mux, nil
}

// slashRedirect permanently redirects to target, an on-site path, keeping
// the query.
func slashRedirect(w http.ResponseWriter, r *http.Request, target string) {
	if r.URL.RawQuery != "" {
		target += "?" + r.URL.RawQuery
	}
	http.Redirect(w, r, target, http.StatusMovedPermanently)
}

// noIndex asks search engines to skip every response: staging serves the
// same content as production and must not compete with it.
func noIndex(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Robots-Tag", "noindex")
		next.ServeHTTP(w, r)
	})
}

// cacheStatic sets the cache policy for /static/<name> (the prefix already
// stripped). A ?v= equal to the file's content hash, the URL ui.Asset
// builds, names exactly these bytes, so it is cached for good. Any other v
// is a URL some other build wrote: during a rollout an old pod can answer
// for the new stylesheet's URL, and caching old bytes under it would pair
// new pages with old CSS until the cache expired, so it is never stored.
// A bare URL keeps a short TTL.
func cacheStatic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v, versioned := r.URL.Query()["v"]
		switch {
		case !versioned:
			w.Header().Set("Cache-Control", "public, max-age=300")
		case len(v) == 1 && v[0] != "" && v[0] == ui.AssetVersion(r.URL.Path):
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		default:
			w.Header().Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}
