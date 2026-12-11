package main

import (
	"fmt"
	"net/url"
	"path"
	"strings"

	"github.com/codepuke/codepuke/internal/content"
)

// checkLinks reports the links in synced docs that will not land: targets
// missing from their repository, .md files that are not synced docs (they
// stay GitHub links), site pages that do not exist, and fragments no
// heading of the target page carries. docs maps each manifest File to its
// synced body; files maps each source name to its tracked paths. The
// warnings are advisory: the sibling repos own their docs.
func checkLinks(m *content.Manifest, docs map[string]string, files map[string]map[string]bool) []string {
	projects := map[string]bool{}
	ids := map[string]map[string]bool{} // site path -> heading ids
	for _, src := range m.Sources {
		for _, proj := range src.Projects {
			projects["/docs/"+proj.Slug] = true
			for _, doc := range proj.Docs {
				set := map[string]bool{}
				for _, id := range content.HeadingIDs([]byte(docs[doc.File])) {
					set[id] = true
				}
				ids["/docs/"+proj.Slug+"/"+doc.Slug] = set
			}
		}
	}

	links := content.NewDocLinks(m)
	var warnings []string
	for _, src := range m.Sources {
		for _, proj := range src.Projects {
			for _, doc := range proj.Docs {
				page := &url.URL{Path: "/docs/" + proj.Slug + "/" + doc.Slug}
				for _, dest := range content.LinkDestinations([]byte(docs[doc.File])) {
					problem := linkProblem(links.Resolve(src, doc.Source, dest), page, files, projects, ids)
					if problem != "" {
						warnings = append(warnings, fmt.Sprintf("%s: %s: link %q %s", src.Name, doc.Source, dest, problem))
					}
				}
			}
		}
	}
	return warnings
}

// linkProblem describes what is wrong with one resolved link on page, or
// returns "" when it lands.
func linkProblem(t content.LinkTarget, page *url.URL, files map[string]map[string]bool, projects map[string]bool, ids map[string]map[string]bool) string {
	if t.Path != "" && t.Project == "" {
		if !files[t.Source][t.Path] {
			return fmt.Sprintf("points at %s, which is not in %s", t.Path, t.Source)
		}
		if path.Ext(t.Path) == ".md" {
			return fmt.Sprintf("points at %s in %s, which is not a synced doc, so it stays a GitHub link", t.Path, t.Source)
		}
		return ""
	}

	ref, err := url.Parse(t.URL)
	if err != nil || ref.Scheme != "" || ref.Host != "" {
		return "" // not a site link
	}
	target := page.ResolveReference(ref)
	if !strings.HasPrefix(target.Path, "/docs/") {
		return ""
	}
	pageIDs, ok := ids[target.Path]
	if !ok {
		if projects[target.Path] && target.Fragment == "" {
			return "" // a project root redirects to its first page
		}
		return fmt.Sprintf("resolves to %s, which is not a docs page", target.Path)
	}
	if target.Fragment != "" && !pageIDs[target.Fragment] {
		return fmt.Sprintf("resolves to %s#%s, and that page has no such heading", target.Path, target.Fragment)
	}
	return ""
}
