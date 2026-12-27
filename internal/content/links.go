package content

import (
	"cmp"
	"net/url"
	"path"
	"strings"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
)

// LinkResolver maps one link or image destination, as written in the
// markdown, to the destination the page uses; image reports an image
// source. Returning dest leaves it alone.
type LinkResolver func(dest string, image bool) string

// WithLinkResolver rewrites the destination of every inline link and image
// in this render through r. Synced docs are written so their links work on
// GitHub; the resolver turns the ones that land on synced docs into site
// URLs, and images in the repository into raw file URLs.
func WithLinkResolver(r LinkResolver) RenderOption {
	return func(o *renderOpts) { o.linkResolver = r }
}

// linkResolverKey carries the render call's LinkResolver through goldmark's
// parser context into the link transformer.
var linkResolverKey = parser.NewContextKey()

// linkRewriter applies the render call's LinkResolver to every ast.Link and
// ast.Image.
type linkRewriter struct{}

func (linkRewriter) Transform(doc *ast.Document, reader text.Reader, pc parser.Context) {
	resolve, _ := pc.Get(linkResolverKey).(LinkResolver)
	if resolve == nil {
		return
	}
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch l := n.(type) {
		case *ast.Link:
			l.Destination = []byte(resolve(string(l.Destination), false))
		case *ast.Image:
			l.Destination = []byte(resolve(string(l.Destination), true))
		}
		return ast.WalkContinue, nil
	})
}

// LinkTarget is where a link written in a synced doc leads.
type LinkTarget struct {
	// URL is the destination the site renders.
	URL string
	// Project and Slug name the synced doc the link lands on, if any.
	Project, Slug string
	// Fragment is the link's fragment as written, without the '#'.
	Fragment string
	// Source and Path name the file in a synced repository the link points
	// at, for relative links and GitHub blob links; both are empty for
	// every other link.
	Source, Path string
}

// DocLinks resolves the links in synced docs. Docs are written so their
// links work on GitHub (see SYNCING.md); DocLinks knows which repository
// file became which site page.
type DocLinks struct {
	docs   map[string]docRef // source name + "\x00" + repo path -> page
	byRepo map[string]string // lowercased GitHub owner/name -> source name
}

type docRef struct{ project, slug string }

// NewDocLinks indexes every synced doc in m.
func NewDocLinks(m *Manifest) *DocLinks {
	d := &DocLinks{docs: map[string]docRef{}, byRepo: map[string]string{}}
	for _, src := range m.Sources {
		if src.Repo != "" {
			d.byRepo[strings.ToLower(src.Repo)] = src.Name
		}
		for _, proj := range src.Projects {
			for _, doc := range proj.Docs {
				d.docs[src.Name+"\x00"+doc.Source] = docRef{proj.Slug, doc.Slug}
			}
		}
	}
	return d
}

// Resolver returns the LinkResolver for one doc: src is its source and
// docSource its path inside that repository.
func (d *DocLinks) Resolver(src ManifestSource, docSource string) LinkResolver {
	return func(dest string, image bool) string {
		if image {
			return d.ResolveImage(src, docSource, dest).URL
		}
		return d.Resolve(src, docSource, dest).URL
	}
}

// ResolveImage applies the image rule to dest, an image in the doc at
// docSource in src: a relative path whose last segment has an extension
// resolves from the doc's own path to the file in the repository,
// https://raw.githubusercontent.com/<repo>/<ref>/<path>, which serves the
// file itself rather than GitHub's page about it. Everything else is left
// alone. Target carries Source and Path for a file in a synced repository
// (a GitHub blob URL included) and never names a page.
func (d *DocLinks) ResolveImage(src ManifestSource, docSource, dest string) LinkTarget {
	t := LinkTarget{URL: dest}
	u, err := url.Parse(dest)
	if err != nil || dest == "" {
		return t
	}
	if source, file, ok := d.githubBlob(u); ok {
		t.Source, t.Path = source, file
		return t
	}
	file, ok := repoPath(u, docSource)
	if !ok {
		return t
	}
	t.Source, t.Path = src.Name, file
	if src.Repo != "" {
		raw := url.URL{
			Scheme:   "https",
			Host:     "raw.githubusercontent.com",
			Path:     "/" + src.Repo + "/" + cmp.Or(src.Ref, "HEAD") + "/" + file,
			RawQuery: u.RawQuery,
		}
		t.URL = raw.String()
		if u.Fragment != "" {
			t.URL += "#" + u.EscapedFragment()
		}
	}
	return t
}

// repoPath resolves u, a destination in the doc at docSource, to a path in
// the doc's repository. Only a relative path whose last segment has an
// extension resolves; one that climbs out of the repository does not.
func repoPath(u *url.URL, docSource string) (string, bool) {
	if u.Scheme != "" || u.Host != "" || u.Opaque != "" || strings.HasPrefix(u.Path, "/") || path.Ext(u.Path) == "" {
		return "", false
	}
	file := path.Join(path.Dir(docSource), u.Path)
	if file == ".." || strings.HasPrefix(file, "../") {
		return "", false
	}
	return file, true
}

// Resolve applies the link rules to dest, a link in the doc at docSource
// in src:
//
//   - A relative link whose last segment has an extension resolves from
//     the doc's own path: a synced doc becomes /docs/<project>/<slug>#frag,
//     any other file https://github.com/<repo>/blob/<ref>/<path>.
//   - https://github.com/<repo>/blob/<any ref>/<path>.md becomes the site
//     URL when that file is a synced doc.
//   - Everything else (bare slugs, /docs/... paths, #fragments, other
//     URLs) is left alone.
func (d *DocLinks) Resolve(src ManifestSource, docSource, dest string) LinkTarget {
	t := LinkTarget{URL: dest}
	target, frag, hasFrag := strings.Cut(dest, "#")
	t.Fragment = frag
	if target == "" {
		return t
	}
	fragPart := ""
	if hasFrag {
		fragPart = "#" + frag
	}
	u, err := url.Parse(target)
	if err != nil {
		return t
	}

	if source, file, ok := d.githubBlob(u); ok {
		t.Source, t.Path = source, file
		if ref, ok := d.docs[source+"\x00"+file]; ok {
			t.Project, t.Slug = ref.project, ref.slug
			t.URL = "/docs/" + ref.project + "/" + ref.slug + fragPart
		}
		return t
	}

	file, ok := repoPath(u, docSource)
	if !ok {
		return t
	}
	t.Source, t.Path = src.Name, file
	if ref, ok := d.docs[src.Name+"\x00"+file]; ok {
		t.Project, t.Slug = ref.project, ref.slug
		t.URL = "/docs/" + ref.project + "/" + ref.slug + fragPart
		return t
	}
	if src.Repo != "" {
		blob := url.URL{
			Scheme:   "https",
			Host:     "github.com",
			Path:     "/" + src.Repo + "/blob/" + cmp.Or(src.Ref, "HEAD") + "/" + file,
			RawQuery: u.RawQuery,
		}
		t.URL = blob.String() + fragPart
	}
	return t
}

// githubBlob reports whether u is a GitHub blob link into a synced
// repository, returning that source's name and the file's path in it.
func (d *DocLinks) githubBlob(u *url.URL) (source, file string, ok bool) {
	if u.Scheme != "https" && u.Scheme != "http" {
		return "", "", false
	}
	if host := strings.ToLower(u.Host); host != "github.com" && host != "www.github.com" {
		return "", "", false
	}
	parts := strings.SplitN(strings.TrimPrefix(u.Path, "/"), "/", 5)
	if len(parts) != 5 || parts[2] != "blob" || parts[4] == "" {
		return "", "", false
	}
	source, ok = d.byRepo[strings.ToLower(parts[0]+"/"+parts[1])]
	if !ok {
		return "", "", false
	}
	return source, path.Clean(parts[4]), true
}
