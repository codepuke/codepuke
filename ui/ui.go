// Package ui holds the templ components, the hand-written stylesheet, and
// the two custom elements. ui/design-system.md is the source of truth for
// everything in here.
package ui

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"io/fs"
	"time"

	"github.com/codepuke/codepuke/internal/store"
)

//go:embed static
var staticFiles embed.FS

// StaticFS serves /static/*: the stylesheet and the JS inventory.
var StaticFS, _ = fs.Sub(staticFiles, "static")

// assetVersions maps each static file to a short hash of its content,
// computed once at startup. Asset puts it in the URL, so a deploy that
// changes the stylesheet changes its URL and no cache pairs new HTML with
// old CSS.
var assetVersions = hashStatic(StaticFS)

func hashStatic(fsys fs.FS) map[string]string {
	versions := map[string]string{}
	_ = fs.WalkDir(fsys, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(fsys, name)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		versions[name] = hex.EncodeToString(sum[:6])
		return nil
	})
	return versions
}

// Asset returns the URL of a static file, versioned by its content hash:
// /static/site.css?v=<hash>.
func Asset(name string) string {
	if v, ok := assetVersions[name]; ok {
		return "/static/" + name + "?v=" + v
	}
	return "/static/" + name
}

// AssetVersion returns the content hash Asset puts in a static file's URL,
// or "" for a file that does not exist.
func AssetVersion(name string) string {
	return assetVersions[name]
}

// Skip link targets (design-system.md 3.1). Both contain a dot, which no
// heading id can, so a heading never collides with them.
const (
	// MainContentID is the main element's id, the default target.
	MainContentID = "main.content"
	// DocsContentID marks a docs page's article (or its not-found block),
	// past the docs nav and the phone contents bar.
	DocsContentID = "docs.content"
)

// SiteDescription describes pages that have no description of their own.
const SiteDescription = "dated records on the gob wire format, and docs for gobspect, gq, gobspect-mcp and the gob ports"

// Page is what the layout needs to know about the request it renders:
// the page's canonical URL, empty for pages that have none (errors).
type Page struct {
	CanonicalURL string
}

type pageKey struct{}

// WithPage attaches the request's Page to ctx for the layout.
func WithPage(ctx context.Context, p Page) context.Context {
	return context.WithValue(ctx, pageKey{}, p)
}

func pageFrom(ctx context.Context) Page {
	p, _ := ctx.Value(pageKey{}).(Page)
	return p
}

// Offset renders a record row's positional offset (design-system.md 3.5):
// position times 0x40, page-local, pure presentation.
func Offset(index int) string {
	return fmt.Sprintf("0x%04x", index*0x40)
}

// NavNum renders a docs nav item number (design-system.md 4d): the
// zero-padded position of the page in the project's nav order.
func NavNum(index int) string {
	return fmt.Sprintf("%02d", index)
}

// Date renders every visible date; ISO keeps the columns aligned in mono.
func Date(t time.Time) string {
	return t.Format("2006-01-02")
}

// ProjectCard pairs a project row with its resolved open link: the first
// docs page when the project has docs (HasDocs), else the repository.
type ProjectCard struct {
	Project store.Project
	OpenURL string
	HasDocs bool
}

// FamilyGroup is one family with its projects, query-ordered.
type FamilyGroup struct {
	Family store.Family
	Cards  []ProjectCard
}

// ArchiveYear is one year head plus its articles, newest first.
type ArchiveYear struct {
	Year     int
	Articles []store.ArticleSummary
}

// DocSection is one h2 of the active docs page, shown as a subdued anchor
// link under its nav item.
type DocSection struct {
	ID    string
	Label string // the 0x01-style chip text
	Title string
}

// DocsNavItem is one entry of a project's docs navigation. Sections is
// populated only on the active item.
type DocsNavItem struct {
	Title    string
	URL      string
	Active   bool
	Sections []DocSection
}

// DocsProject is one entry of the docs project switcher: a project of the
// current project's family, linking its docs.
type DocsProject struct {
	Name    string
	URL     string
	Current bool
}

// DocsNavModel feeds the docs nav partial, which renders twice per page
// (design-system.md 4d). Family and Projects feed the project switcher;
// RepoURL, when set, puts the GitHub mark on the project row.
type DocsNavModel struct {
	ProjectName string
	Version     string
	RepoURL     string
	Family      string
	Projects    []DocsProject
	Items       []DocsNavItem
}

// PagerLink is one side of the docs pager.
type PagerLink struct {
	Num   string // the nav number, NavNum
	Title string
	URL   string
}

// Prev returns the page before the active one in nav order, or nil.
func (n DocsNavModel) Prev() *PagerLink { return n.pagerLink(-1) }

// Next returns the page after the active one in nav order, or nil.
func (n DocsNavModel) Next() *PagerLink { return n.pagerLink(1) }

func (n DocsNavModel) pagerLink(step int) *PagerLink {
	for i, item := range n.Items {
		if !item.Active {
			continue
		}
		j := i + step
		if j < 0 || j >= len(n.Items) {
			return nil
		}
		return &PagerLink{Num: NavNum(j), Title: n.Items[j].Title, URL: n.Items[j].URL}
	}
	return nil
}

// AdminEditor feeds the article editor. The three states the admin board
// defines map onto it: Unsaved false is "saved SavedAt" with the save button
// disabled, Unsaved true is "unsaved changes" (the no-JS preview round trip
// lands here), and the in-flight state exists only in admin.js.
type AdminEditor struct {
	ID          int64
	Slug        string
	Title       string
	Author      string
	Date        string // publish date field, yyyy-mm-dd
	Tags        string // comma-separated category slugs
	BodyMD      string
	PreviewHTML string
	Published   bool
	Unsaved     bool
	SavedAt     string // updated_at clock time, UTC
	User        string
}
