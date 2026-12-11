package content

import (
	"fmt"
	"strings"
	"unicode"
)

// Slugify lowercases s and reduces it to hyphen-separated ASCII alphanumeric
// runs: every other character collapses into a single hyphen, with no leading
// or trailing hyphen. Non-ASCII letters are dropped rather than transliterated,
// so a slug is always URL-safe without escaping. The result can be empty.
// Slugify names URLs (doc and article slugs); heading ids use HeadingSlug.
func Slugify(s string) string {
	var b strings.Builder
	pendingHyphen := false
	for _, r := range strings.ToLower(s) {
		isAlnum := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
		if !isAlnum {
			pendingHyphen = b.Len() > 0
			continue
		}
		if pendingHyphen {
			b.WriteByte('-')
			pendingHyphen = false
		}
		b.WriteRune(r)
	}
	return b.String()
}

// HeadingSlug reduces heading text to its anchor the way GitHub does, so a
// fragment written against a doc on GitHub lands on the same heading here:
// lowercase; Unicode letters, marks and numbers, '_' and '-' kept; each
// space becomes '-'; everything else dropped. The result can be empty.
func HeadingSlug(text string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(text) {
		switch {
		case r == ' ':
			b.WriteByte('-')
		case headingIDRune(r):
			b.WriteRune(r)
		}
	}
	return b.String()
}

// headingIDRune reports whether r survives HeadingSlug unchanged.
func headingIDRune(r rune) bool {
	return r == '-' || r == '_' || unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsNumber(r)
}

// headingIDs issues the ids of one document's headings, deduplicating the
// way GitHub does: the second "intro" is "intro-1", the third "intro-2".
// An empty slug becomes "section" so every heading gets a non-empty id.
type headingIDs struct {
	occurrences map[string]int
}

func newHeadingIDs() *headingIDs {
	return &headingIDs{occurrences: map[string]int{}}
}

// issue returns the id for a heading whose text slugs to base.
func (h *headingIDs) issue(base string) string {
	if base == "" {
		base = "section"
	}
	id := base
	for {
		if _, taken := h.occurrences[id]; !taken {
			break
		}
		h.occurrences[base]++
		id = fmt.Sprintf("%s-%d", base, h.occurrences[base])
	}
	h.occurrences[id] = 0
	return id
}

// reserve records an id the author set explicitly ({#id}), so later
// headings never take it.
func (h *headingIDs) reserve(id string) {
	if _, taken := h.occurrences[id]; !taken {
		h.occurrences[id] = 0
	}
}
