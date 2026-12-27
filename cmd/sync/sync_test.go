package main

import (
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/codepuke/codepuke/internal/content"
)

// initRepo builds a throwaway git repository with the given files committed.
func initRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %v: %s", args, out)
	}
	git("init", "-q")
	git("config", "user.email", "test@example.com")
	git("config", "user.name", "test")
	writeRepoFiles(t, dir, files)
	git("add", "-A")
	git("commit", "-q", "-m", "init")
	return dir
}

func writeRepoFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, data := range files {
		full := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(data), 0o644))
	}
}

func writeSources(t *testing.T, dir string, sources sourcesFile) string {
	t.Helper()
	data, err := json.Marshal(sources)
	require.NoError(t, err)
	path := filepath.Join(dir, "sources.json")
	require.NoError(t, os.WriteFile(path, data, 0o644))
	return path
}

const goFixture = `package demo

func Demo() {
	// snippet:start encode-struct
	enc := gob.NewEncoder(&buf)
	enc.Encode(Point{X: 3, Y: 4})
	// snippet:end
}
`

const pyFixture = `# module
# snippet:start encode-struct
enc = Encoder(buf)
enc.encode(Point(x=3, y=4))
# snippet:end
`

func TestSync(t *testing.T) {
	t.Parallel()

	goRepo := initRepo(t, map[string]string{
		"demo.go":             goFixture,
		"docs/00-overview.md": "---\ntitle: Overview\n---\nThe overview body.\n",
		"docs/01-usage.md":    "# Using The Library\n\nUsage body, the first\nparagraph.\n\nMore.\n",
		"docs/02-quoted.md":   "---\ntitle: \"gq: a jq for gob streams\"\ndescription: Set by hand.\n---\n# gq\n\nBody.\n",
		"README.md":           "# not docs\n",
	})
	pyRepo := initRepo(t, map[string]string{
		"demo.py": pyFixture,
	})

	base := t.TempDir()
	sourcesPath := writeSources(t, base, sourcesFile{Sources: []sourceSpec{
		{Name: "gorepo", Repo: "codepuke/gorepo", Path: goRepo, Ref: "HEAD", Lang: "go",
			Projects: []projectSpec{{Slug: "gorepo", Docs: "docs"}}},
		{Name: "pyrepo", Path: pyRepo, Ref: "HEAD", Lang: "python"},
	}})

	out := filepath.Join(base, "content")
	require.NoError(t, run(sourcesPath, out, io.Discard, io.Discard))

	t.Run("snippets extracted and dedented", func(t *testing.T) {
		goCode, err := os.ReadFile(filepath.Join(out, "examples", "encode-struct", "go.txt"))
		require.NoError(t, err)
		assert.Equal(t, "enc := gob.NewEncoder(&buf)\nenc.Encode(Point{X: 3, Y: 4})\n", string(goCode))

		pyCode, err := os.ReadFile(filepath.Join(out, "examples", "encode-struct", "python.py"))
		require.NoError(t, err)
		assert.Equal(t, "enc = Encoder(buf)\nenc.encode(Point(x=3, y=4))\n", string(pyCode))
	})

	t.Run("docs collected with front matter stripped", func(t *testing.T) {
		overview, err := os.ReadFile(filepath.Join(out, "docs", "gorepo", "overview.md"))
		require.NoError(t, err)
		assert.Equal(t, "The overview body.\n", string(overview))

		usage, err := os.ReadFile(filepath.Join(out, "docs", "gorepo", "usage.md"))
		require.NoError(t, err)
		assert.Equal(t, "Usage body, the first\nparagraph.\n\nMore.\n", string(usage), "leading h1 dropped")

		quoted, err := os.ReadFile(filepath.Join(out, "docs", "gorepo", "quoted.md"))
		require.NoError(t, err)
		assert.Equal(t, "Body.\n", string(quoted), "leading h1 dropped even with a front matter title")
	})

	t.Run("manifest records order, titles, and commits", func(t *testing.T) {
		m, err := content.LoadManifest(os.DirFS(out))
		require.NoError(t, err)
		require.Len(t, m.Sources, 2)

		gorepo := m.Sources[0]
		assert.Equal(t, "gorepo", gorepo.Name)
		assert.Equal(t, "HEAD", gorepo.Ref)
		assert.Len(t, gorepo.Commit, 40)
		assert.Equal(t, []string{"encode-struct"}, gorepo.Topics)
		assert.Equal(t, "codepuke/gorepo", gorepo.Repo)
		require.Len(t, gorepo.Projects, 1)
		assert.Empty(t, gorepo.Projects[0].Version, "an untagged repo has no version")
		docs := gorepo.Projects[0].Docs
		require.Len(t, docs, 3)
		assert.Equal(t, "overview", docs[0].Slug)
		assert.Equal(t, "Overview", docs[0].Title, "front matter title wins")
		assert.Equal(t, "The overview body.", docs[0].Description)
		assert.Equal(t, "usage", docs[1].Slug)
		assert.Equal(t, "Using The Library", docs[1].Title, "leading heading fallback")
		assert.Equal(t, "Usage body, the first paragraph.", docs[1].Description, "first paragraph as plain text")
		assert.Equal(t, "gq: a jq for gob streams", docs[2].Title, "quotes stripped")
		assert.Equal(t, "Set by hand.", docs[2].Description, "front matter description wins")
		assert.Equal(t, "docs/00-overview.md", docs[0].Source)
		assert.Empty(t, docs[0].TitleID, "a front matter title was never a heading on GitHub")
		assert.Equal(t, "using-the-library", docs[1].TitleID, "the dropped # Title's GitHub id")
		assert.Equal(t, "gq", docs[2].TitleID, "a dropped # Title counts beside a front matter title")
	})

	t.Run("output feeds the render pipeline", func(t *testing.T) {
		p := content.New(content.Options{Examples: content.NewFSSource(os.DirFS(out))})
		html, err := p.Render(t.Context(), []byte(":::examples encode-struct\n"))
		require.NoError(t, err)
		assert.Contains(t, string(html), `<code-tabs data-topic="encode-struct">`)
		assert.Contains(t, string(html), `data-lang="go"`)
		assert.Contains(t, string(html), `data-lang="python"`)
		assert.NotContains(t, string(html), `data-lang="typescript"`)
	})

	t.Run("rerun is deterministic", func(t *testing.T) {
		out2 := filepath.Join(base, "content2")
		require.NoError(t, run(sourcesPath, out2, io.Discard, io.Discard))
		m1, err := os.ReadFile(filepath.Join(out, "manifest.json"))
		require.NoError(t, err)
		m2, err := os.ReadFile(filepath.Join(out2, "manifest.json"))
		require.NoError(t, err)
		assert.Equal(t, string(m1), string(m2))
	})
}

func TestSyncRefPinning(t *testing.T) {
	t.Parallel()

	repo := initRepo(t, map[string]string{"demo.go": goFixture})
	git := func(args ...string) {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput()
		require.NoError(t, err, "git %v: %s", args, out)
	}
	git("-c", "tag.gpgSign=false", "tag", "-m", "v1", "v1")

	writeRepoFiles(t, repo, map[string]string{"demo.go": "package demo\n\n// snippet:start other\n// changed := true\n// snippet:end\n"})
	git("add", "-A")
	git("commit", "-q", "-m", "change")

	base := t.TempDir()
	sourcesPath := writeSources(t, base, sourcesFile{Sources: []sourceSpec{
		{Name: "repo", Path: repo, Ref: "v1", Lang: "go"},
	}})
	out := filepath.Join(base, "content")
	require.NoError(t, run(sourcesPath, out, io.Discard, io.Discard))

	_, err := os.Stat(filepath.Join(out, "examples", "encode-struct", "go.txt"))
	assert.NoError(t, err, "content at the pinned tag is synced")
	_, err = os.Stat(filepath.Join(out, "examples", "other"))
	assert.True(t, os.IsNotExist(err), "content newer than the pinned tag is not")
}

func TestSyncVersion(t *testing.T) {
	t.Parallel()

	repo := initRepo(t, map[string]string{"docs/00-overview.md": "Overview.\n"})
	git := func(args ...string) {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput()
		require.NoError(t, err, "git %v: %s", args, out)
	}
	git("-c", "tag.gpgSign=false", "tag", "-m", "v0.2.0", "v0.2.0")
	writeRepoFiles(t, repo, map[string]string{"docs/01-more.md": "More.\n"})
	git("add", "-A")
	git("commit", "-q", "-m", "after the tag")

	base := t.TempDir()
	sourcesPath := writeSources(t, base, sourcesFile{Sources: []sourceSpec{
		{Name: "repo", Path: repo, Ref: "HEAD", Lang: "go",
			Projects: []projectSpec{{Slug: "a", Docs: "docs"}, {Slug: "b"}}},
	}})
	out := filepath.Join(base, "content")
	require.NoError(t, run(sourcesPath, out, io.Discard, io.Discard))

	m, err := content.LoadManifest(os.DirFS(out))
	require.NoError(t, err)
	require.Len(t, m.Sources[0].Projects, 2)
	assert.Equal(t, "v0.2.0", m.Sources[0].Projects[0].Version, "newest tag reachable from the synced commit")
	assert.Equal(t, "v0.2.0", m.Sources[0].Projects[1].Version, "projects sharing a repo share its version")
}

func TestSyncLinkWarnings(t *testing.T) {
	t.Parallel()

	overview := "Links: [good](01-api.md#good-heading), [bad anchor](01-api.md#nope), " +
		"[gone](05-gone.md), [readme](../README.md), [changelog](../CHANGELOG.md), " +
		"[data](../demo.gob), [slug](api#good-heading), [bad slug](missing), " +
		"[self](#intro), [self bad](#zzz), [site](/docs/gorepo/api), [root](/docs/gorepo), " +
		"[ext](https://example.com/x.md), " +
		"[gh](https://github.com/codepuke/gorepo/blob/main/docs/01-api.md#nope2), " +
		"![logo](../assets/logo.svg), ![gone](../assets/gone.png), [license](../LICENSE), " +
		"[tool](../cmd/tool), [up](../../../x), [article](/articles/x).\n\n## Intro\n"
	repo := initRepo(t, map[string]string{
		"docs/00-overview.md": overview,
		"docs/01-api.md":      "# API\n\n## Good heading\n",
		"README.md":           "# readme\n",
		"LICENSE":             "MIT\n",
		"demo.gob":            "\x00",
		"assets/logo.svg":     "<svg/>",
		"cmd/tool/main.go":    "package main\n",
	})
	base := t.TempDir()
	sourcesPath := writeSources(t, base, sourcesFile{Sources: []sourceSpec{
		{Name: "gorepo", Repo: "codepuke/gorepo", Path: repo, Ref: "HEAD", Lang: "go",
			Projects: []projectSpec{{Slug: "gorepo", Docs: "docs"}}},
	}})

	var stderr strings.Builder
	require.NoError(t, run(sourcesPath, filepath.Join(base, "content"), io.Discard, &stderr))

	const prefix = "sync: warning: gorepo: docs/00-overview.md: link "
	assert.Equal(t, []string{
		prefix + `"01-api.md#nope" resolves to /docs/gorepo/api#nope, and that page has no such heading`,
		prefix + `"05-gone.md" points at docs/05-gone.md, which is not in gorepo`,
		prefix + `"../README.md" points at README.md in gorepo, which is not a synced doc, so it stays a GitHub link`,
		prefix + `"../CHANGELOG.md" points at CHANGELOG.md, which is not in gorepo`,
		prefix + `"missing" resolves to /docs/gorepo/missing, which is not a docs page`,
		prefix + `"#zzz" resolves to /docs/gorepo/overview#zzz, and that page has no such heading`,
		prefix + `"https://github.com/codepuke/gorepo/blob/main/docs/01-api.md#nope2" resolves to /docs/gorepo/api#nope2, and that page has no such heading`,
		"sync: warning: gorepo: docs/00-overview.md: image " + `"../assets/gone.png" points at assets/gone.png, which is not in gorepo`,
		prefix + `"../LICENSE" names LICENSE in gorepo, but only a relative path with an extension resolves to GitHub: write a GitHub URL`,
		prefix + `"../cmd/tool" names cmd/tool in gorepo, but only a relative path with an extension resolves to GitHub: write a GitHub URL`,
		prefix + `"../../../x" resolves to /x, which is outside /docs/`,
	}, strings.Split(strings.TrimSpace(stderr.String()), "\n"))
}

// GitHub numbers repeated heading ids across the whole file, the # Title
// included, so a link written against GitHub to the second "Overview"
// says #overview-1 even though the site drops the title.
func TestSyncTitleKeepsGitHubIDs(t *testing.T) {
	t.Parallel()

	repo := initRepo(t, map[string]string{
		"docs/00-overview.md": "# Overview\n\nSee [the details](#overview-1).\n\n## Overview\n",
		"docs/01-api.md":      "---\ntitle: Overview\n---\nSee [there](00-overview.md#overview-1) and [here](#overview).\n\n## Overview\n",
	})
	base := t.TempDir()
	sourcesPath := writeSources(t, base, sourcesFile{Sources: []sourceSpec{
		{Name: "gorepo", Repo: "codepuke/gorepo", Path: repo, Ref: "HEAD", Lang: "go",
			Projects: []projectSpec{{Slug: "gorepo", Docs: "docs"}}},
	}})

	var stderr strings.Builder
	out := filepath.Join(base, "content")
	require.NoError(t, run(sourcesPath, out, io.Discard, &stderr))
	assert.Empty(t, stderr.String(), "every fragment lands")

	m, err := content.LoadManifest(os.DirFS(out))
	require.NoError(t, err)
	docs := m.Sources[0].Projects[0].Docs
	assert.Equal(t, "overview", docs[0].TitleID)
	assert.Empty(t, docs[1].TitleID)
}

func TestDropLeadingTitle(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name, in, wantTitle, wantBody string
	}{
		// valid
		{"plain", "# Title\n\nbody\n", "Title", "body\n"},
		{"blank lines first", "\n\n# Title\nbody\n", "Title", "body\n"},
		{"closing hashes", "# Title ##\n\nbody\n", "Title", "body\n"},
		{"hash in text kept", "# Port to C#\n\nbody\n", "Port to C#", "body\n"},
		{"indented up to three", "   # Title\nbody\n", "Title", "body\n"},
		{"crlf", "# Title\r\n\r\nbody\r\n", "Title", "body\r\n"},
		{"only a heading", "# Title\n", "Title", ""},

		// not a leading h1
		{"h2 first", "## Section\n\nbody\n", "", "## Section\n\nbody\n"},
		{"text first", "intro\n\n# Title\n", "", "intro\n\n# Title\n"},
		{"no space", "#hashtag\n", "", "#hashtag\n"},
		{"indented code", "    # code\n", "", "    # code\n"},
		{"empty", "", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			title, body := dropLeadingTitle([]byte(tt.in))
			assert.Equal(t, tt.wantTitle, title)
			assert.Equal(t, tt.wantBody, string(body))
		})
	}
}

func TestFirstHeading(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name, in, want string
	}{
		{"after text", "intro\n\n# Title\n", "Title"},
		{"skips backtick fence", "```sh\n# a comment\n```\n\n# Real\n", "Real"},
		{"skips tilde fence", "~~~\n# a comment\n~~~\n# Real\n", "Real"},
		{"longer closing fence", "````\n```\n# inside\n````\n# Real\n", "Real"},
		{"unclosed fence", "```\n# inside\n", ""},
		{"h2 is not a title", "## Section\n", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, firstHeading([]byte(tt.in)))
		})
	}
}

func TestTruncateDescription(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "short", truncateDescription("short", 10))
	assert.Equal(t, "exactly 10", truncateDescription("exactly 10", 10))
	assert.Equal(t, "cut at a…", truncateDescription("cut at a word, boundary", 12))
	assert.Equal(t, "unbrokenl…", truncateDescription("unbrokenlongword", 10))
	got := truncateDescription(strings.Repeat("ü ", 200), 160)
	assert.LessOrEqual(t, utf8.RuneCountInString(got), 160)
}

func TestSyncErrors(t *testing.T) {
	t.Parallel()

	t.Run("duplicate topic and lang across sources", func(t *testing.T) {
		t.Parallel()
		a := initRepo(t, map[string]string{"a.go": goFixture})
		b := initRepo(t, map[string]string{"b.go": goFixture})
		base := t.TempDir()
		sourcesPath := writeSources(t, base, sourcesFile{Sources: []sourceSpec{
			{Name: "a", Path: a, Ref: "HEAD", Lang: "go"},
			{Name: "b", Path: b, Ref: "HEAD", Lang: "go"},
		}})
		err := run(sourcesPath, filepath.Join(base, "content"), io.Discard, io.Discard)
		require.ErrorContains(t, err, `topic "encode-struct" already provided in a`)
	})

	t.Run("unknown lang", func(t *testing.T) {
		t.Parallel()
		repo := initRepo(t, map[string]string{"a.rb": "puts 1\n"})
		base := t.TempDir()
		sourcesPath := writeSources(t, base, sourcesFile{Sources: []sourceSpec{
			{Name: "a", Path: repo, Ref: "HEAD", Lang: "ruby"},
		}})
		err := run(sourcesPath, filepath.Join(base, "content"), io.Discard, io.Discard)
		require.ErrorContains(t, err, `unknown lang "ruby"`)
	})

	t.Run("bad repo", func(t *testing.T) {
		t.Parallel()
		repo := initRepo(t, map[string]string{"a.go": "package a\n"})
		base := t.TempDir()
		sourcesPath := writeSources(t, base, sourcesFile{Sources: []sourceSpec{
			{Name: "a", Repo: "https://github.com/codepuke/a", Path: repo, Ref: "HEAD", Lang: "go"},
		}})
		err := run(sourcesPath, filepath.Join(base, "content"), io.Discard, io.Discard)
		require.ErrorContains(t, err, "is not owner/name")
	})

	t.Run("bad ref", func(t *testing.T) {
		t.Parallel()
		repo := initRepo(t, map[string]string{"a.go": "package a\n"})
		base := t.TempDir()
		sourcesPath := writeSources(t, base, sourcesFile{Sources: []sourceSpec{
			{Name: "a", Path: repo, Ref: "does-not-exist", Lang: "go"},
		}})
		err := run(sourcesPath, filepath.Join(base, "content"), io.Discard, io.Discard)
		require.ErrorContains(t, err, "resolve")
	})

	t.Run("marker error names the file", func(t *testing.T) {
		t.Parallel()
		repo := initRepo(t, map[string]string{"bad.go": "// snippet:start t\nnever closed\n"})
		base := t.TempDir()
		sourcesPath := writeSources(t, base, sourcesFile{Sources: []sourceSpec{
			{Name: "a", Path: repo, Ref: "HEAD", Lang: "go"},
		}})
		err := run(sourcesPath, filepath.Join(base, "content"), io.Discard, io.Discard)
		require.ErrorContains(t, err, "bad.go")
		require.ErrorContains(t, err, "never closed")
	})
}
