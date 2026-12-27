package content

import (
	"encoding/json"
	"fmt"
	"io/fs"
)

// Manifest is content/manifest.json, written by cmd/sync and read by the
// server. It records what was synced from where, and it is the source of
// truth for docs navigation order (design-system.md 4d).
type Manifest struct {
	Sources []ManifestSource `json:"sources"`
}

// ManifestSource is one synced repository at one resolved commit. Repo is
// its GitHub owner/name (codepuke/gobspect), which relative links to files
// that are not synced docs resolve against; it is empty in manifests
// written before it existed.
type ManifestSource struct {
	Name     string            `json:"name"`
	Repo     string            `json:"repo"`
	Ref      string            `json:"ref"`
	Commit   string            `json:"commit"`
	Lang     string            `json:"lang"`
	Topics   []string          `json:"topics"`
	Projects []ManifestProject `json:"projects"`
}

// ManifestProject is one project's ordered docs list. Version is the
// newest tag reachable from the synced commit, empty when there is none.
type ManifestProject struct {
	Slug    string        `json:"slug"`
	Version string        `json:"version"`
	Docs    []ManifestDoc `json:"docs"`
}

// ManifestDoc is one synced docs page. File is relative to the content root;
// Source is the path inside the origin repository. Description is the
// page's summary for search and link previews: front matter's description,
// else its first paragraph as plain text. TitleID is the heading id GitHub
// gives the "# Title" line sync dropped from the body, empty when it
// dropped none; rendering reserves it (WithReservedHeadingID) so the
// headings after it keep GitHub's numbering.
type ManifestDoc struct {
	Slug        string `json:"slug"`
	Title       string `json:"title"`
	Description string `json:"description"`
	File        string `json:"file"`
	Source      string `json:"source"`
	TitleID     string `json:"titleId,omitempty"`
}

// LoadManifest reads manifest.json from the root of a content tree.
func LoadManifest(fsys fs.FS) (*Manifest, error) {
	data, err := fs.ReadFile(fsys, "manifest.json")
	if err != nil {
		return nil, fmt.Errorf("read manifest: %w", err)
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("parse manifest: %w", err)
	}
	return &m, nil
}
