package content_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/codepuke/codepuke/internal/content"
)

var linksManifest = &content.Manifest{Sources: []content.ManifestSource{
	{
		Name: "gobspect", Repo: "codepuke/gobspect", Ref: "main",
		Projects: []content.ManifestProject{
			{Slug: "gobspect", Docs: []content.ManifestDoc{
				{Slug: "overview", Source: "docs/00-overview.md"},
				{Slug: "api", Source: "docs/01-api.md"},
				{Slug: "opaque-types", Source: "docs/02-opaque-types.md"},
			}},
			{Slug: "gq", Docs: []content.ManifestDoc{
				{Slug: "overview", Source: "cmd/gq/docs/00-overview.md"},
				{Slug: "reference", Source: "cmd/gq/docs/05-reference.md"},
			}},
		},
	},
	{
		Name: "gobspect-mcp", Repo: "codepuke/gobspect-mcp", Ref: "main",
		Projects: []content.ManifestProject{
			{Slug: "gobspect-mcp", Docs: []content.ManifestDoc{
				{Slug: "overview", Source: "docs/00-overview.md"},
			}},
		},
	},
	{
		// written before manifests carried the repo
		Name: "legacy", Ref: "main",
		Projects: []content.ManifestProject{
			{Slug: "legacy", Docs: []content.ManifestDoc{{Slug: "intro", Source: "docs/00-intro.md"}}},
		},
	},
}}

func TestDocLinksResolve(t *testing.T) {
	t.Parallel()

	links := content.NewDocLinks(linksManifest)
	gobspect, mcp, legacy := linksManifest.Sources[0], linksManifest.Sources[1], linksManifest.Sources[2]

	tests := []struct {
		name      string
		src       content.ManifestSource
		docSource string
		dest      string
		want      string
	}{
		// relative links to synced docs
		{"sibling doc", gobspect, "docs/01-api.md", "02-opaque-types.md", "/docs/gobspect/opaque-types"},
		{"sibling doc with anchor", gobspect, "docs/01-api.md", "02-opaque-types.md#built-in-decoders", "/docs/gobspect/opaque-types#built-in-decoders"},
		{"dot slash", gobspect, "docs/01-api.md", "./02-opaque-types.md", "/docs/gobspect/opaque-types"},
		{"into the other project of the repo", gobspect, "docs/00-overview.md", "../cmd/gq/docs/00-overview.md", "/docs/gq/overview"},
		{"from gq up to the library", gobspect, "cmd/gq/docs/00-overview.md", "../../../docs/01-api.md#json-output", "/docs/gobspect/api#json-output"},
		{"within gq", gobspect, "cmd/gq/docs/00-overview.md", "05-reference.md#flag-compatibility", "/docs/gq/reference#flag-compatibility"},
		{"anchor kept verbatim", gobspect, "docs/01-api.md", "02-opaque-types.md#über", "/docs/gobspect/opaque-types#über"},
		{"no repo still finds docs", legacy, "docs/01-more.md", "00-intro.md", "/docs/legacy/intro"},

		// relative links to other files
		{"readme", gobspect, "docs/01-api.md", "../README.md", "https://github.com/codepuke/gobspect/blob/main/README.md"},
		{"data file", gobspect, "cmd/gq/docs/00-overview.md", "../../../testdata/demo_data.gob", "https://github.com/codepuke/gobspect/blob/main/testdata/demo_data.gob"},
		{"unsynced doc keeps its anchor", gobspect, "docs/01-api.md", "99-gone.md#x", "https://github.com/codepuke/gobspect/blob/main/docs/99-gone.md#x"},
		{"no repo leaves other files alone", legacy, "docs/00-intro.md", "../README.md", "../README.md"},

		// GitHub blob links
		{"github link to a synced doc", gobspect, "docs/00-overview.md", "https://github.com/codepuke/gobspect-mcp/blob/main/docs/00-overview.md", "/docs/gobspect-mcp/overview"},
		{"github link, any ref, any case", mcp, "docs/00-overview.md", "https://github.com/CodePuke/GobSpect/blob/v0.4.0/cmd/gq/docs/05-reference.md#flags", "/docs/gq/reference#flags"},
		{"github link to an unsynced file", gobspect, "docs/00-overview.md", "https://github.com/codepuke/gobspect-mcp/blob/main/skill/SKILL.md", "https://github.com/codepuke/gobspect-mcp/blob/main/skill/SKILL.md"},
		{"github tree link", gobspect, "docs/00-overview.md", "https://github.com/codepuke/gobspect/tree/main/cmd/gq", "https://github.com/codepuke/gobspect/tree/main/cmd/gq"},
		{"github link to another repo", gobspect, "docs/00-overview.md", "https://github.com/golang/go/blob/master/docs/x.md", "https://github.com/golang/go/blob/master/docs/x.md"},

		// left alone
		{"bare slug", gobspect, "docs/00-overview.md", "installation", "installation"},
		{"bare slug with anchor", gobspect, "docs/00-overview.md", "installation#pip", "installation#pip"},
		{"site path", gobspect, "docs/00-overview.md", "/docs/gq/reference", "/docs/gq/reference"},
		{"fragment", gobspect, "docs/00-overview.md", "#errors", "#errors"},
		{"other site", gobspect, "docs/00-overview.md", "https://pkg.go.dev/encoding/gob", "https://pkg.go.dev/encoding/gob"},
		{"mailto", gobspect, "docs/00-overview.md", "mailto:dan@example.com", "mailto:dan@example.com"},
		{"directory", gobspect, "docs/00-overview.md", "../cmd/gq/", "../cmd/gq/"},
		{"outside the repository", gobspect, "docs/00-overview.md", "../../elsewhere.md", "../../elsewhere.md"},
		{"empty", gobspect, "docs/00-overview.md", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, links.Resolve(tt.src, tt.docSource, tt.dest).URL)
		})
	}
}

func TestDocLinksResolveImage(t *testing.T) {
	t.Parallel()

	links := content.NewDocLinks(linksManifest)
	gobspect, legacy := linksManifest.Sources[0], linksManifest.Sources[2]

	tests := []struct {
		name      string
		src       content.ManifestSource
		docSource string
		dest      string
		want      string
	}{
		// relative images load from the repository, raw
		{"sibling image", gobspect, "docs/01-api.md", "diagram.svg", "https://raw.githubusercontent.com/codepuke/gobspect/main/docs/diagram.svg"},
		{"image up a level", gobspect, "cmd/gq/docs/00-overview.md", "../../../assets/logo.png", "https://raw.githubusercontent.com/codepuke/gobspect/main/assets/logo.png"},
		{"dot slash keeps the query", gobspect, "docs/01-api.md", "./img/x.png?v=2", "https://raw.githubusercontent.com/codepuke/gobspect/main/docs/img/x.png?v=2"},
		{"an image named like a synced doc is still a file", gobspect, "docs/01-api.md", "02-opaque-types.md", "https://raw.githubusercontent.com/codepuke/gobspect/main/docs/02-opaque-types.md"},

		// left alone
		{"no repo", legacy, "docs/00-intro.md", "pic.png", "pic.png"},
		{"absolute url", gobspect, "docs/01-api.md", "https://example.com/pic.png", "https://example.com/pic.png"},
		{"github blob url", gobspect, "docs/01-api.md", "https://github.com/codepuke/gobspect/blob/main/docs/x.png", "https://github.com/codepuke/gobspect/blob/main/docs/x.png"},
		{"site path", gobspect, "docs/01-api.md", "/static/favicon.svg", "/static/favicon.svg"},
		{"no extension", gobspect, "docs/01-api.md", "pic", "pic"},
		{"outside the repository", gobspect, "docs/01-api.md", "../../pic.png", "../../pic.png"},
		{"data url", gobspect, "docs/01-api.md", "data:image/png;base64,AAAA", "data:image/png;base64,AAAA"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, links.ResolveImage(tt.src, tt.docSource, tt.dest).URL)
		})
	}

	target := links.ResolveImage(gobspect, "docs/01-api.md", "../assets/logo.png")
	assert.Equal(t, "gobspect", target.Source)
	assert.Equal(t, "assets/logo.png", target.Path, "the path is checked against the repository")
	assert.Empty(t, target.Project, "an image never lands on a page")
}

func TestDocLinksTarget(t *testing.T) {
	t.Parallel()

	links := content.NewDocLinks(linksManifest)
	gobspect := linksManifest.Sources[0]

	doc := links.Resolve(gobspect, "docs/01-api.md", "02-opaque-types.md#x")
	assert.Equal(t, content.LinkTarget{
		URL: "/docs/gobspect/opaque-types#x", Project: "gobspect", Slug: "opaque-types",
		Fragment: "x", Source: "gobspect", Path: "docs/02-opaque-types.md",
	}, doc)

	file := links.Resolve(gobspect, "docs/01-api.md", "../README.md")
	assert.Equal(t, "README.md", file.Path, "the path is cleaned")
	assert.Empty(t, file.Project)

	other := links.Resolve(gobspect, "docs/01-api.md", "https://example.com/a.md")
	assert.Empty(t, other.Source)
	assert.Empty(t, other.Path)
}

func TestRenderLinks(t *testing.T) {
	t.Parallel()

	p := content.New(content.Options{})
	links := content.NewDocLinks(linksManifest)
	md := []byte("See [the opaque types](02-opaque-types.md#built-ins) and [install](installation).\n\n![the wire](../assets/wire.svg)\n")

	out, err := p.Render(t.Context(), md, content.WithLinkResolver(links.Resolver(linksManifest.Sources[0], "docs/01-api.md")))
	require.NoError(t, err)
	assert.Contains(t, string(out), `<a href="/docs/gobspect/opaque-types#built-ins">the opaque types</a>`)
	assert.Contains(t, string(out), `<a href="installation">install</a>`)
	assert.Contains(t, string(out), `<img src="https://raw.githubusercontent.com/codepuke/gobspect/main/assets/wire.svg" alt="the wire"`)

	plain := render(t, p, string(md))
	assert.Contains(t, plain, `<a href="02-opaque-types.md#built-ins">`, "no resolver, no rewriting")
}

func TestRenderTables(t *testing.T) {
	t.Parallel()

	p := content.New(content.Options{})
	out := render(t, p, "text\n\n| a | b |\n| --- | --- |\n| 1 | 2 |\n\n> | q |\n> | - |\n> | 3 |\n")
	assert.Contains(t, out, "<scroll-box><table>")
	assert.Contains(t, out, "</table>\n</scroll-box>")
	assert.Equal(t, 2, strings.Count(out, "<scroll-box><table>"), "nested tables are wrapped too")
}
