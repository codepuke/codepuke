package content

import (
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

var slugRe = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

func TestSlugify(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name, in, want string
	}{
		// valid
		{"simple words", "The Type Descriptor Comes First", "the-type-descriptor-comes-first"},
		{"already a slug", "already-a-slug", "already-a-slug"},
		{"digits kept", "Go 1.27 rc2", "go-1-27-rc2"},

		// invalid characters collapse
		{"punctuation runs", "what?? really!!", "what-really"},
		{"leading and trailing junk", "  --hello--  ", "hello"},
		{"symbols only", "!!! ???", ""},
		{"empty", "", ""},

		// edge
		{"unicode letters dropped", "übertype schnell", "bertype-schnell"},
		{"emoji dropped", "ship it 🚀 now", "ship-it-now"},
		{"uppercase ascii", "ENCODE/DECODE", "encode-decode"},
		{"code span text", "the gob.Encoder type", "the-gob-encoder-type"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, Slugify(tt.in))
		})
	}
}

func TestHeadingSlug(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name, in, want string
	}{
		// valid: the anchors GitHub gives these headings
		{"simple words", "The Type Descriptor Comes First", "the-type-descriptor-comes-first"},
		{"underscore kept", "gob_schema", "gob_schema"},
		{"hyphen kept", "-f FILE and stdin", "-f-file-and-stdin"},
		{"dots dropped", "the gob.Encoder type", "the-gobencoder-type"},
		{"version digits", "Go 1.27 rc2", "go-127-rc2"},
		{"apostrophe dropped", "What's new?", "whats-new"},
		{"each space is a hyphen", "A & B", "a--b"},
		{"unicode letters kept", "Über Types", "über-types"},
		{"combining mark kept", "cafe\u0301 menu", "cafe\u0301-menu"},
		{"emoji dropped", "ship it 🚀 now", "ship-it--now"},
		{"csharp", "C# port", "c-port"},

		// edge
		{"symbols only", "!!! ???", "-"},
		{"empty", "", ""},
		{"leading and trailing spaces", " x ", "-x-"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, HeadingSlug(tt.in))
		})
	}
}

func TestHeadingIDsDedupe(t *testing.T) {
	t.Parallel()

	ids := newHeadingIDs()
	assert.Equal(t, "dup", ids.issue("dup"))
	assert.Equal(t, "dup-1", ids.issue("dup"))
	assert.Equal(t, "dup-2", ids.issue("dup"))
	assert.Equal(t, "section", ids.issue(""))
	assert.Equal(t, "section-1", ids.issue(""))
	// a heading that already looks like a suffix takes it, and the next
	// duplicate skips past it, as on GitHub
	assert.Equal(t, "dup-3", ids.issue("dup-3"))
	assert.Equal(t, "dup-4", ids.issue("dup"), "dup-3 is taken")
	ids.reserve("custom")
	assert.Equal(t, "custom-1", ids.issue("custom"), "explicit ids are never reissued")
}

func TestHeadingIDs(t *testing.T) {
	t.Parallel()

	md := "# Title\n\n## Intro\n\ntext\n\n## Intro\n\n### `gob_schema` &amp; more\n\n## Named {#named}\n\n```\n# not a heading\n```\n"
	assert.Equal(t,
		[]string{"title", "intro", "intro-1", "gob_schema--more", "named"},
		HeadingIDs([]byte(md)))
}

func TestHeadingIDsReserved(t *testing.T) {
	t.Parallel()

	md := "## Overview\n\n## Overview\n\n## Usage\n"
	assert.Equal(t, []string{"overview-1", "overview-2", "usage"}, HeadingIDs([]byte(md), "overview"))
	assert.Equal(t, []string{"overview", "overview-1", "usage"}, HeadingIDs([]byte(md), ""), "an empty id reserves nothing")
}

func TestLinkDestinations(t *testing.T) {
	t.Parallel()

	md := "See [api](01-api.md#json-output), [site](/docs/gq/reference) and <https://example.com>.\n\n![img](pic.png)\n"
	assert.Equal(t, []LinkDestination{
		{Dest: "01-api.md#json-output"},
		{Dest: "/docs/gq/reference"},
		{Dest: "pic.png", Image: true},
	}, LinkDestinations([]byte(md)))
}

func TestFirstParagraph(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name, md, want string
	}{
		{"plain", "First *para* with `code`\nand a [link](x.md).\n\nSecond.\n", "First para with code and a link."},
		{"skips headings and code", "## Heading\n\n```go\nx\n```\n\nThe text.\n", "The text."},
		{"entities resolved", "A &amp; B\n", "A & B"},
		{"none", "## Only a heading\n", ""},
		{"nested paragraphs ignored", "> quoted\n", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, FirstParagraph([]byte(tt.md)))
		})
	}
}

func FuzzSlugify(f *testing.F) {
	for _, seed := range []string{"", "Hello World", "a--b", "über 🚀", "0x01 style", strings.Repeat("-", 64)} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, s string) {
		got := Slugify(s)
		if got != "" && !slugRe.MatchString(got) {
			t.Fatalf("Slugify(%q) = %q, not slug-shaped", s, got)
		}
		if again := Slugify(got); again != got {
			t.Fatalf("Slugify not idempotent: %q -> %q -> %q", s, got, again)
		}
	})
}

// FuzzHeadingIDs fuzzes the anchor id derivation: any sequence of heading
// texts must produce unique, non-empty ids made only of the runes
// HeadingSlug keeps.
func FuzzHeadingIDs(f *testing.F) {
	f.Add("Alpha\nAlpha\n!!!\nAlpha-1")
	f.Add("\n\n\n")
	f.Add("same\nsame\nsame\nsame-1\nsame-1")
	f.Add("Über Types\nC# port\n🚀")
	f.Fuzz(func(t *testing.T, input string) {
		ids := newHeadingIDs()
		issued := map[string]bool{}
		for line := range strings.SplitSeq(input, "\n") {
			id := ids.issue(HeadingSlug(line))
			if id == "" {
				t.Fatalf("empty id for heading %q", line)
			}
			if issued[id] {
				t.Fatalf("duplicate id %q for heading %q", id, line)
			}
			issued[id] = true
			for _, r := range id {
				if !headingIDRune(r) {
					t.Fatalf("id %q for heading %q contains %q", id, line, r)
				}
			}
		}
	})
}
