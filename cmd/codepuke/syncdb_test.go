package main

import (
	stdhtml "html"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	contentfs "github.com/codepuke/codepuke/content"
	"github.com/codepuke/codepuke/internal/content"
)

var (
	idRe   = regexp.MustCompile(`\sid="([^"]*)"`)
	hrefRe = regexp.MustCompile(`\shref="([^"]*)"`)
)

// TestEmbeddedDocLinks renders every embedded doc the way syncDB does and
// checks every link that stays on the site's /docs tree: the page must
// exist, and a fragment must name an id on it. A failure here is usually a
// broken link in a sibling repo's docs; cmd/sync prints the same findings
// as warnings when it runs.
func TestEmbeddedDocLinks(t *testing.T) {
	t.Parallel()

	manifest, err := content.LoadManifest(contentfs.FS)
	require.NoError(t, err)
	pipeline := content.New(content.Options{Examples: content.NewFSSource(contentfs.FS)})
	links := content.NewDocLinks(manifest)

	type page struct{ path, html string }
	var pages []page
	ids := map[string]map[string]bool{} // site path -> ids on that page
	projects := map[string]bool{}
	for _, src := range manifest.Sources {
		for _, proj := range src.Projects {
			projects["/docs/"+proj.Slug] = true
			for _, doc := range proj.Docs {
				_, html, err := renderDoc(t.Context(), pipeline, links, src, doc)
				require.NoError(t, err)
				p := page{path: "/docs/" + proj.Slug + "/" + doc.Slug, html: string(html)}
				set := map[string]bool{}
				for _, m := range idRe.FindAllStringSubmatch(p.html, -1) {
					set[stdhtml.UnescapeString(m[1])] = true
				}
				ids[p.path] = set
				pages = append(pages, p)
			}
		}
	}
	require.NotEmpty(t, pages, "the embedded content has docs")

	site := &url.URL{Scheme: "https", Host: "codepuke.test"}
	checked := 0
	for _, p := range pages {
		base := site.ResolveReference(&url.URL{Path: p.path})
		for _, m := range hrefRe.FindAllStringSubmatch(p.html, -1) {
			href := stdhtml.UnescapeString(m[1])
			ref, err := url.Parse(href)
			if !assert.NoError(t, err, "%s: href %q", p.path, href) {
				continue
			}
			target := base.ResolveReference(ref)
			if target.Host != site.Host || !strings.HasPrefix(target.Path, "/docs/") {
				continue
			}
			checked++
			pageIDs, ok := ids[target.Path]
			if !ok {
				assert.True(t, projects[target.Path] && target.Fragment == "",
					"%s: href %q: %s is not a docs page", p.path, href, target.Path)
				continue
			}
			if target.Fragment != "" {
				assert.True(t, pageIDs[target.Fragment],
					"%s: href %q: %s has no id %q", p.path, href, target.Path, target.Fragment)
			}
		}
	}
	assert.Positive(t, checked, "the docs link to each other")
}
