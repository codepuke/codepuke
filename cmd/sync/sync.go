package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/codepuke/codepuke/internal/content"
)

// sourcesFile is the sync manifest the operator edits: which repos to pull
// from, at which refs. Paths are relative to the sources file's directory.
type sourcesFile struct {
	Sources []sourceSpec `json:"sources"`
}

type sourceSpec struct {
	Name string `json:"name"`
	// Repo is the GitHub owner/name, for links to files that are not
	// synced docs.
	Repo     string        `json:"repo"`
	Path     string        `json:"path"`
	Ref      string        `json:"ref"`
	Lang     string        `json:"lang"`
	Projects []projectSpec `json:"projects"`
}

type projectSpec struct {
	Slug string `json:"slug"`
	// Docs is the repo-relative docs directory; empty or missing means the
	// project ships no docs (yet).
	Docs string `json:"docs"`
}

// langInfo maps a source language to its line-comment token, the extension
// scanned in the source repo, and the extension written into content/.
// Go fragments are written as .txt: with a .go extension every topic
// directory would look like a broken package to go test ./... and gofmt,
// since snippets carry no package clause. The site derives the language
// from the filename stem, never the extension.
var langInfo = map[string]struct {
	CommentPrefix string
	ScanExt       string
	OutExt        string
}{
	"go":         {"//", ".go", ".txt"},
	"typescript": {"//", ".ts", ".ts"},
	"python":     {"#", ".py", ".py"},
	"csharp":     {"//", ".cs", ".cs"},
}

var (
	docPrefixRe = regexp.MustCompile(`^\d+[-_]`)
	repoRe      = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
)

// descriptionMax bounds a doc description, the length search results and
// link previews show.
const descriptionMax = 160

// run rebuilds outDir from the sources file, printing a line per source to
// stdout and link warnings to stderr.
func run(sourcesPath, outDir string, stdout, stderr io.Writer) error {
	raw, err := os.ReadFile(sourcesPath)
	if err != nil {
		return err
	}
	var sources sourcesFile
	if err := json.Unmarshal(raw, &sources); err != nil {
		return fmt.Errorf("parse %s: %w", sourcesPath, err)
	}
	if len(sources.Sources) == 0 {
		return fmt.Errorf("%s lists no sources", sourcesPath)
	}
	baseDir := filepath.Dir(sourcesPath)

	var (
		manifest     content.Manifest
		snippetFiles = map[string]string{}          // content-relative path -> code
		docFiles     = map[string]string{}          // content-relative path -> body
		seenVariant  = map[string]string{}          // topic/lang -> source name
		seenProject  = map[string]string{}          // project slug -> source name
		repoFiles    = map[string]map[string]bool{} // source name -> tracked paths
	)

	for _, src := range sources.Sources {
		info, ok := langInfo[src.Lang]
		if !ok {
			return fmt.Errorf("source %s: unknown lang %q", src.Name, src.Lang)
		}
		if src.Repo != "" && !repoRe.MatchString(src.Repo) {
			return fmt.Errorf("source %s: repo %q is not owner/name", src.Name, src.Repo)
		}
		repoPath := src.Path
		if !filepath.IsAbs(repoPath) {
			repoPath = filepath.Join(baseDir, repoPath)
		}
		commit, err := resolveCommit(repoPath, src.Ref)
		if err != nil {
			return err
		}

		version := describeTag(repoPath, commit)

		ms := content.ManifestSource{
			Name:   src.Name,
			Repo:   src.Repo,
			Ref:    src.Ref,
			Commit: commit,
			Lang:   src.Lang,
			Topics: []string{},
		}

		type docPage struct {
			project     string
			source      string
			slug        string
			title       string
			titleID     string
			description string
			body        string
		}
		var pages []docPage

		files := map[string]bool{}
		repoFiles[src.Name] = files
		err = forEachFile(repoPath, commit, func(name string, data []byte) error {
			files[name] = true
			if strings.HasSuffix(name, info.ScanExt) {
				snippets, err := extractSnippets(data, info.CommentPrefix)
				if err != nil {
					return fmt.Errorf("%s: %s: %w", src.Name, name, err)
				}
				for _, sn := range snippets {
					key := sn.Topic + "/" + src.Lang
					if from, dup := seenVariant[key]; dup {
						return fmt.Errorf("%s: %s: topic %q already provided in %s for %s", src.Name, name, sn.Topic, from, src.Lang)
					}
					seenVariant[key] = src.Name
					ms.Topics = append(ms.Topics, sn.Topic)
					snippetFiles[path.Join("examples", sn.Topic, src.Lang+info.OutExt)] = sn.Code
				}
			}

			for _, proj := range src.Projects {
				if proj.Docs == "" || !strings.HasPrefix(name, proj.Docs+"/") || !strings.HasSuffix(name, ".md") {
					continue
				}
				meta, body, err := parseFrontMatter(data)
				if err != nil {
					return fmt.Errorf("%s: %s: %w", src.Name, name, err)
				}
				slug := content.Slugify(docPrefixRe.ReplaceAllString(strings.TrimSuffix(path.Base(name), ".md"), ""))
				if slug == "" {
					return fmt.Errorf("%s: %s: filename yields an empty slug", src.Name, name)
				}
				// The page template renders the title as the h1, so a
				// leading "# Title" (which GitHub readers need) would
				// show twice.
				heading, body := dropLeadingTitle(body)
				title := cmp.Or(meta["title"], heading, firstHeading(body), slug)
				// GitHub counted the dropped title among the file's
				// heading ids, so the render reserves its id and the
				// headings after it keep their GitHub numbering.
				titleID := content.HeadingSlug(heading)
				description := cmp.Or(meta["description"], content.FirstParagraph(body))
				pages = append(pages, docPage{
					project:     proj.Slug,
					source:      name,
					slug:        slug,
					title:       title,
					titleID:     titleID,
					description: truncateDescription(description, descriptionMax),
					body:        string(body),
				})
			}
			return nil
		})
		if err != nil {
			return err
		}

		slices.Sort(ms.Topics)
		ms.Topics = slices.Compact(ms.Topics)

		// Nav order is the docs-directory filename order; number filenames
		// (00-overview.md) in the source repo to control it.
		slices.SortFunc(pages, func(a, b docPage) int {
			if c := strings.Compare(a.project, b.project); c != 0 {
				return c
			}
			return strings.Compare(a.source, b.source)
		})

		for _, proj := range src.Projects {
			if from, dup := seenProject[proj.Slug]; dup {
				return fmt.Errorf("project %q declared by both %s and %s", proj.Slug, from, src.Name)
			}
			seenProject[proj.Slug] = src.Name

			mp := content.ManifestProject{Slug: proj.Slug, Version: version, Docs: []content.ManifestDoc{}}
			seenSlug := map[string]bool{}
			for _, page := range pages {
				if page.project != proj.Slug {
					continue
				}
				if seenSlug[page.slug] {
					return fmt.Errorf("%s: project %s has two docs with slug %q", src.Name, proj.Slug, page.slug)
				}
				seenSlug[page.slug] = true
				file := path.Join("docs", proj.Slug, page.slug+".md")
				docFiles[file] = page.body
				mp.Docs = append(mp.Docs, content.ManifestDoc{
					Slug:        page.slug,
					Title:       page.title,
					Description: page.description,
					File:        file,
					Source:      page.source,
					TitleID:     page.titleID,
				})
			}
			ms.Projects = append(ms.Projects, mp)
		}

		manifest.Sources = append(manifest.Sources, ms)
		fmt.Fprintf(stdout, "%s @ %s: %d topics, %d docs\n", src.Name, commit[:12], len(ms.Topics), len(pages))
	}

	for _, w := range checkLinks(&manifest, docFiles, repoFiles) {
		fmt.Fprintln(stderr, "sync: warning:", w)
	}
	return writeOutput(outDir, &manifest, snippetFiles, docFiles)
}

// dropLeadingTitle removes a leading ATX level-1 heading ("# Title"), and
// the blank lines after it, from body. It returns the heading's text and
// the rest; a body that does not open with one comes back unchanged with
// an empty title.
func dropLeadingTitle(body []byte) (string, []byte) {
	rest := skipBlankLines(body)
	line, after, _ := bytes.Cut(rest, []byte("\n"))
	title, ok := atxH1(string(line))
	if !ok {
		return "", body
	}
	return title, skipBlankLines(after)
}

func skipBlankLines(b []byte) []byte {
	for len(b) > 0 {
		line, after, _ := bytes.Cut(b, []byte("\n"))
		if len(bytes.TrimSpace(line)) > 0 {
			break
		}
		b = after
	}
	return b
}

// atxH1 reports whether line is an ATX level-1 heading and returns its
// text, without the optional closing run of '#'.
func atxH1(line string) (string, bool) {
	line = strings.TrimRight(line, "\r")
	trimmed := strings.TrimLeft(line, " ")
	if len(line)-len(trimmed) > 3 {
		return "", false // indented code
	}
	if trimmed != "#" && !strings.HasPrefix(trimmed, "# ") && !strings.HasPrefix(trimmed, "#\t") {
		return "", false
	}
	text := strings.TrimSpace(trimmed[1:])
	if closed := strings.TrimRight(text, "#"); closed == "" || strings.HasSuffix(closed, " ") || strings.HasSuffix(closed, "\t") {
		text = strings.TrimSpace(closed)
	}
	return text, true
}

// firstHeading returns the text of the first "# " heading outside fenced
// code, the last title fallback before the slug.
func firstHeading(body []byte) string {
	var fence string // the open fence's marker run, "" outside code
	for line := range strings.SplitSeq(string(body), "\n") {
		line = strings.TrimRight(line, "\r")
		trimmed := strings.TrimLeft(line, " ")
		if len(line)-len(trimmed) > 3 {
			continue
		}
		if fence != "" {
			if strings.HasPrefix(trimmed, fence) && strings.TrimSpace(strings.TrimLeft(trimmed, fence[:1])) == "" {
				fence = ""
			}
			continue
		}
		if run := fenceRun(trimmed); run != "" {
			fence = run
			continue
		}
		if title, ok := atxH1(line); ok {
			return title
		}
	}
	return ""
}

// fenceRun returns the opening marker of a code fence (three or more '`'
// or '~'), or "" when line does not open one.
func fenceRun(line string) string {
	for _, marker := range []string{"`", "~"} {
		run := line[:len(line)-len(strings.TrimLeft(line, marker))]
		if len(run) >= 3 {
			return run
		}
	}
	return ""
}

// truncateDescription shortens s to at most limit runes, cutting at a word
// boundary and marking the cut with an ellipsis.
func truncateDescription(s string, limit int) string {
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	cut := string([]rune(s)[:limit-1])
	if before, _, found := strings.CutLast(cut, " "); found && before != "" {
		cut = before
	}
	return strings.TrimRight(cut, " ,;:.") + "…"
}

// writeOutput fully rebuilds the generated portions of the content tree:
// examples/, docs/, and manifest.json. Everything else in outDir is left
// alone. The .gitkeep files keep the go:embed patterns valid when a
// directory would otherwise be empty.
func writeOutput(outDir string, manifest *content.Manifest, snippets, docs map[string]string) error {
	for _, dir := range []string{"examples", "docs"} {
		full := filepath.Join(outDir, dir)
		if err := os.RemoveAll(full); err != nil {
			return err
		}
		if err := os.MkdirAll(full, 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(full, ".gitkeep"), nil, 0o644); err != nil {
			return err
		}
	}

	for _, files := range []map[string]string{snippets, docs} {
		for file, data := range files {
			full := filepath.Join(outDir, filepath.FromSlash(file))
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(full, []byte(data), 0o644); err != nil {
				return err
			}
		}
	}

	out, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(outDir, "manifest.json"), append(out, '\n'), 0o644)
}
