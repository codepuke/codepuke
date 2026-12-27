# Syncing content from sibling repos

`cmd/sync` pulls two things out of the repos listed in `sources.json`: code
snippets by region marker, and docs pages from a `docs/` directory. This file
is the contract a sibling repo follows. It is safe to hand to a Claude Code
session running inside any sibling repo.

Nothing here runs in the sibling repo. Authors only add markers and docs
files; the codepuke repo runs `go run ./cmd/sync` and commits the output.

## Snippet markers

Wrap a region of a real, compiling source file:

```go
// snippet:start encode-struct
enc := gob.NewEncoder(&buf)
enc.Encode(Point{X: 3, Y: 4})
// snippet:end
```

```python
# snippet:start encode-struct
enc = Encoder(buf)
enc.encode(Point(x=3, y=4))
# snippet:end
```

Rules:

- Comment token is the language's line comment: `//` for Go, TypeScript, and
  C#; `#` for Python. The marker must be the only thing on its line.
- Topic ids are `[a-z0-9][a-z0-9-]*`. A topic appears at most once per file
  and at most once per language across all repos.
- `snippet:end` may optionally repeat the topic. Regions may nest; a bare
  end closes the most recently opened region.
- Marker lines never appear in the extracted snippet. The region is dedented
  by its common leading whitespace and trimmed of surrounding blank lines,
  so marking a region inside a function body extracts clean top-level code.
- Anything malformed (typo verbs, unclosed regions, bad topic ids) fails the
  sync loudly. There is no silent skipping.

The point of markers is that snippets come from code that compiles and runs
in that repo's test suite, never from markdown. Prefer marking regions in
example or test files that CI executes.

### Topic coordination

A topic is one concept shown in up to four languages. The site renders every
variant of a topic in one tabbed block, so the variants should do the same
thing with the same data. Before adding a new topic, check
`content/manifest.json` here for the topic list, and use the same id in each
repo:

| repo | lang | file extension scanned |
| --- | --- | --- |
| gobspect, gobspect-mcp | go | .go |
| gobts | typescript | .ts |
| pygob | python | .py |
| gobdotnet | csharp | .cs |

The Go variant of a wire-format topic is standard library `encoding/gob`
usage, not gobspect API calls; gobspect is a decoder. Those stdlib snippets
live in the gobspect repo, in compiled example or test files, because it
already exercises the stdlib encoder to produce streams to introspect.
gobspect's own API topics are additional, gobspect-only topics and render as
single-tab blocks. Shell usage (gq) is never a snippet topic; it goes in
ordinary fenced code inside docs pages.

## Docs pages

Markdown files in the repo's `docs/` directory (`cmd/gq/docs/` for gq).

- Nav order is filename order. Number the files to control it:
  `00-overview.md`, `01-installation.md`. The numeric prefix is stripped
  from the slug, so `00-overview.md` becomes `/docs/<project>/overview`.
- The page title comes from front matter when present, else a leading
  `# ` heading, else the first `# ` heading outside fenced code, else the
  slug:

  ```markdown
  ---
  title: Reading Streams
  description: How to read a gob stream value by value.
  ---
  ```

  Front matter is flat `key: value` pairs only, and it is stripped from the
  published body. A value may be wrapped in one pair of `"` or `'` quotes,
  as YAML requires when it contains `: ` (`title: "gq: a jq for gob
  streams"`); the quotes are stripped, and `\"` inside double quotes is a
  quote.
- Keep the `# Title` line at the top of the file: GitHub readers need it.
  Sync drops a leading `# ` heading from the published body, because the
  site renders the title as the page's h1 itself. Heading ids still count
  it, as GitHub does: under `# Overview`, a later `## Overview` keeps the
  id `overview-1`, so a fragment written against GitHub still lands.
- The page description (the `<meta name="description">` and link-preview
  text) is front matter's `description`, else the first paragraph as plain
  text, cut to 160 characters. Set `description` when the page does not
  open with a paragraph that summarizes it.
- The project version the site shows is the newest tag reachable from the
  synced commit (`git describe --tags --abbrev=0`); untagged repos show
  none.
- Docs may use GFM, footnotes, fenced code, and `:::examples <topic>` blocks
  (which expand to the tabbed snippet viewer for that topic). On GitHub an
  `:::examples` line shows as a bare line of text; that is accepted.

### Links

Write links so they work on GitHub; the site rewrites them when it renders
the page. Each source in `sources.json` names its GitHub `repo`
(`codepuke/gobspect`), which these rules use:

- A relative link whose last segment has an extension resolves from the
  linking file's own path. If it lands on a synced doc it becomes that
  page, fragment kept: `02-opaque-types.md#built-in-decoders` from
  gobspect's `docs/01-api.md` becomes
  `/docs/gobspect/opaque-types#built-in-decoders`, and
  `../cmd/gq/docs/00-overview.md` becomes `/docs/gq/overview`. Any other
  file becomes `https://github.com/<repo>/blob/<ref>/<path>`, so
  `../README.md` and `../testdata/demo_data.gob` still work.
- A link to another repo's doc is a GitHub blob URL,
  `https://github.com/codepuke/<repo>/blob/main/docs/00-overview.md`. When
  that file is a synced doc the site links its page instead; any ref works.
- An image whose relative path has an extension loads the file from the
  repository at the synced ref,
  `https://raw.githubusercontent.com/<repo>/<ref>/<path>`, so
  `![wire](../assets/wire.svg)` shows on the site as it does on GitHub.
- Everything else is left alone: bare slugs (`installation`, which resolve
  against the current page), `/docs/...` paths, `#fragment` links, and
  other URLs. A relative path without an extension is a bare slug to the
  site, so link a repository file or directory without one (`LICENSE`,
  `../cmd/gq`) as a GitHub URL.
- Fragments are GitHub's heading anchors: lowercase; letters, marks,
  numbers, `_` and `-` kept; each space a `-`; everything else dropped;
  repeats get `-1`, `-2`. The site gives headings the same ids, so an
  anchor that works on GitHub works here.

`cmd/sync` checks every link and image and prints a warning for a target
missing from its repository, a `.md` target that is not a synced doc (it
stays a GitHub link), a site page that does not exist, a fragment the
target page has no heading for, a relative link that leaves `/docs/`, and a
relative link without an extension that names a repository file or
directory. Warnings do not fail the sync; fix them in the repo that owns
the doc.

## Running a sync

From the codepuke repo:

```sh
go1.27rc2 run ./cmd/sync    # reads sources.json, rebuilds content/
go1.27rc2 test ./...        # content feeds the render pipeline tests
```

Go variants land as `content/examples/<topic>/go.txt`: a `.go` extension
would make every topic directory look like a broken package to the Go
toolchain, and the site derives the language from the filename stem, never
the extension.

The tests render every synced doc and fail on a link into `/docs` that does
not land (a missing page or heading), the same findings sync printed as
warnings. Then commit the regenerated `content/` tree here. Sync reads each
repo at the ref pinned in `sources.json` (currently `main` for all), via
git, so uncommitted changes in a sibling repo are invisible to it.
