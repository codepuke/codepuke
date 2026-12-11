package web

import (
	"cmp"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"slices"

	"github.com/a-h/templ"

	"github.com/codepuke/codepuke/internal/auth"
	"github.com/codepuke/codepuke/internal/content"
	"github.com/codepuke/codepuke/internal/store"
	"github.com/codepuke/codepuke/ui"
)

func staticFS() fs.FS { return ui.StaticFS }

type handlers struct {
	store    *store.Store
	baseURL  string
	manifest *content.Manifest
	docs     map[string]content.ManifestProject // project slug -> docs
	auth     *auth.Authenticator                // nil: no admin surface
	renderer *content.Pipeline
}

func (h *handlers) render(w http.ResponseWriter, r *http.Request, status int, c templ.Component) {
	var page ui.Page
	if status == http.StatusOK {
		page.CanonicalURL = h.baseURL + r.URL.EscapedPath()
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := c.Render(ui.WithPage(r.Context(), page), w); err != nil {
		slog.Error("render", "path", r.URL.Path, "err", err)
	}
}

func (h *handlers) fail(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, store.ErrNotFound) {
		h.render(w, r, http.StatusNotFound, ui.NotFoundPage())
		return
	}
	slog.Error("handler", "path", r.URL.Path, "err", err)
	http.Error(w, "internal error", http.StatusInternalServerError)
}

func (h *handlers) notFound(w http.ResponseWriter, r *http.Request) {
	h.render(w, r, http.StatusNotFound, ui.NotFoundPage())
}

// familyGroups assembles the data-driven project chrome: families and their
// projects, both query-ordered, with each card's open link resolved to the
// project's first docs page or its repository.
func (h *handlers) familyGroups(r *http.Request) ([]ui.FamilyGroup, error) {
	families, err := h.store.ListFamilies(r.Context())
	if err != nil {
		return nil, err
	}
	var groups []ui.FamilyGroup
	for _, f := range families {
		projects, err := h.store.ListProjectsByFamily(r.Context(), f.ID)
		if err != nil {
			return nil, err
		}
		group := ui.FamilyGroup{Family: f}
		for _, p := range projects {
			card := ui.ProjectCard{Project: p, OpenURL: "/projects"}
			if docs, ok := h.docs[p.Slug]; ok {
				card.OpenURL = "/docs/" + p.Slug + "/" + docs.Docs[0].Slug
				card.HasDocs = true
			} else if p.RepoURL != nil {
				card.OpenURL = *p.RepoURL
			}
			group.Cards = append(group.Cards, card)
		}
		groups = append(groups, group)
	}
	return groups, nil
}

func (h *handlers) home(w http.ResponseWriter, r *http.Request) {
	articles, err := h.store.ListPublishedArticles(r.Context())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	groups, err := h.familyGroups(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.render(w, r, http.StatusOK, ui.Home(articles, groups))
}

func (h *handlers) article(w http.ResponseWriter, r *http.Request) {
	article, err := h.store.GetArticle(r.Context(), r.PathValue("slug"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.render(w, r, http.StatusOK, ui.ArticlePage(article))
}

func (h *handlers) tag(w http.ResponseWriter, r *http.Request) {
	category, err := h.store.GetCategory(r.Context(), r.PathValue("slug"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	articles, err := h.store.ListArticlesByTag(r.Context(), category.Slug)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.render(w, r, http.StatusOK, ui.TagPage(category, articles))
}

func (h *handlers) archive(w http.ResponseWriter, r *http.Request) {
	articles, err := h.store.ListPublishedArticles(r.Context())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	var years []ui.ArchiveYear
	for _, a := range articles {
		year := a.PublishedAt.Year()
		if len(years) == 0 || years[len(years)-1].Year != year {
			years = append(years, ui.ArchiveYear{Year: year})
		}
		last := &years[len(years)-1]
		last.Articles = append(last.Articles, a)
	}
	h.render(w, r, http.StatusOK, ui.ArchivePage(years))
}

func (h *handlers) projects(w http.ResponseWriter, r *http.Request) {
	groups, err := h.familyGroups(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.render(w, r, http.StatusOK, ui.ProjectsPage(groups))
}

// docsIndex sends /docs to the projects page, whose cards open each
// project's docs; there is no separate docs index.
func (h *handlers) docsIndex(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/projects", http.StatusFound)
}

func (h *handlers) docsProject(w http.ResponseWriter, r *http.Request) {
	project := r.PathValue("project")
	docs, ok := h.docs[project]
	if !ok {
		h.notFound(w, r)
		return
	}
	http.Redirect(w, r, "/docs/"+project+"/"+docs.Docs[0].Slug, http.StatusFound)
}

func (h *handlers) docPage(w http.ResponseWriter, r *http.Request) {
	projectSlug := r.PathValue("project")
	docSlug := r.PathValue("slug")

	manifestDocs, ok := h.docs[projectSlug]
	if !ok {
		h.notFound(w, r)
		return
	}
	nav, project, err := h.docsNav(r, projectSlug, manifestDocs)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	doc, err := h.store.GetDoc(r.Context(), projectSlug, docSlug)
	if errors.Is(err, store.ErrNotFound) {
		h.render(w, r, http.StatusNotFound, ui.DocNotFoundPage(nav))
		return
	}
	if err != nil {
		h.fail(w, r, err)
		return
	}

	nav.Version = cmp.Or(deref(doc.Version), nav.Version)
	for i := range nav.Items {
		if nav.Items[i].URL == "/docs/"+projectSlug+"/"+docSlug {
			nav.Items[i].Active = true
			nav.Items[i].Sections = extractSections(doc.BodyHTML)
		}
	}
	h.render(w, r, http.StatusOK, ui.DocPage(doc, nav, cmp.Or(doc.Description, project.Description)))
}

// docsNav builds a project's docs navigation with no page active: the
// manifest's page order, and the project switcher from the project's
// family. It also returns the project's row, zero when the database does
// not know the project.
func (h *handlers) docsNav(r *http.Request, projectSlug string, docs content.ManifestProject) (ui.DocsNavModel, store.Project, error) {
	nav := ui.DocsNavModel{ProjectName: projectSlug}
	for _, d := range docs.Docs {
		nav.Items = append(nav.Items, ui.DocsNavItem{
			Title: d.Title,
			URL:   "/docs/" + projectSlug + "/" + d.Slug,
		})
	}

	groups, err := h.familyGroups(r)
	if err != nil {
		return nav, store.Project{}, err
	}
	for _, g := range groups {
		i := slices.IndexFunc(g.Cards, func(c ui.ProjectCard) bool { return c.Project.Slug == projectSlug })
		if i < 0 {
			continue
		}
		project := g.Cards[i].Project
		nav.ProjectName = project.Name
		nav.Version = deref(project.Version)
		nav.RepoURL = deref(project.RepoURL)
		nav.Family = g.Family.Name
		for _, c := range g.Cards {
			nav.Projects = append(nav.Projects, ui.DocsProject{
				Name:    c.Project.Name,
				URL:     c.OpenURL,
				Current: c.Project.Slug == projectSlug,
			})
		}
		return nav, project, nil
	}
	return nav, store.Project{}, nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
