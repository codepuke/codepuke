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

// LinkResolver maps one link destination, as written in the markdown, to
// the destination the page links to. Returning dest leaves the link alone.
type LinkResolver func(dest string) string

// WithLinkResolver rewrites the destination of every inline link in this
// render through r. Synced docs are written so their links work on GitHub;
// the resolver turns the ones that land on synced docs into site URLs.
func WithLinkResolver(r LinkResolver) RenderOption {
	return func(o *renderOpts) { o.linkResolver = r }
}

// linkResolverKey carries the render call's LinkResolver through goldmark's
// parser context into the link transformer.
var linkResolverKey = parser.NewContextKey()

// linkRewriter applies the render call's LinkResolver to every ast.Link.
type linkRewriter struct{}

func (linkRewriter) Transform(doc *ast.Document, reader text.Reader, pc parser.Context) {
	resolve, _ := pc.Get(linkResolverKey).(LinkResolver)
	if resolve == nil {
		return
	}
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if l, ok := n.(*ast.Link); ok && entering {
			l.Destination = []byte(resolve(string(l.Destination)))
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
	return func(dest string) string { return d.Resolve(src, docSource, dest).URL }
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

	if u.Scheme != "" || u.Host != "" || u.Opaque != "" || strings.HasPrefix(u.Path, "/") || path.Ext(u.Path) == "" {
		return t
	}
	file := path.Join(path.Dir(docSource), u.Path)
	if file == ".." || strings.HasPrefix(file, "../") {
		return t // outside the repository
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
