package content

import (
	"fmt"
	stdhtml "html"
	"strings"
	"sync"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// headingAnchors implements the 0x-style anchor contract from
// design-system.md section 4f: every heading gets a text-derived id
// (HeadingSlug, deduplicated as GitHub does), and h2 additionally gets a
// leading offset-anchor chip labeled with its 1-based ordinal as 0x%02x.
// Ids are text-derived so deep links survive reordering, and GitHub-shaped
// so a fragment that works on GitHub works here; labels are positional and
// renumber on the next render.
type headingAnchors struct{}

func (headingAnchors) Transform(doc *ast.Document, reader text.Reader, pc parser.Context) {
	ordinal := 0
	eachHeadingID(doc, reader.Source(), func(h *ast.Heading, id string, explicit bool) {
		if !explicit {
			h.SetAttributeString("id", []byte(id))
		}
		if h.Level != 2 {
			return
		}
		ordinal++
		chip := &anchorChip{id: id, label: fmt.Sprintf("0x%02x", ordinal)}
		if first := h.FirstChild(); first != nil {
			h.InsertBefore(h, first, chip)
		} else {
			h.AppendChild(h, chip)
		}
	})
}

// eachHeadingID walks doc's headings in document order and calls fn with
// each one's id: the author's explicit {#id} when set, otherwise the
// deduplicated HeadingSlug of its text.
func eachHeadingID(doc ast.Node, source []byte, fn func(h *ast.Heading, id string, explicit bool)) {
	ids := newHeadingIDs()
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		h, ok := n.(*ast.Heading)
		if !ok {
			return ast.WalkContinue, nil
		}
		if id := explicitID(h); id != "" {
			ids.reserve(id)
			fn(h, id, true)
		} else {
			fn(h, ids.issue(HeadingSlug(textOf(h, source))), false)
		}
		return ast.WalkSkipChildren, nil
	})
}

// outlineParser parses markdown the way the render pipeline does, for
// callers that need its structure (heading ids, links, the first
// paragraph) without rendering it.
var outlineParser = sync.OnceValue(func() parser.Parser {
	return goldmark.New(
		goldmark.WithExtensions(extension.GFM, extension.Footnote),
		goldmark.WithParserOptions(
			parser.WithAttribute(),
			parser.WithBlockParsers(util.Prioritized(directiveParser{}, 500)),
		),
	).Parser()
})

// HeadingIDs returns the id each heading of md gets when the pipeline
// renders it, in document order. cmd/sync uses it to check link fragments
// without rendering.
func HeadingIDs(md []byte) []string {
	doc := outlineParser().Parse(text.NewReader(md))
	var ids []string
	eachHeadingID(doc, md, func(_ *ast.Heading, id string, _ bool) {
		ids = append(ids, id)
	})
	return ids
}

// LinkDestination is one link or image destination in a markdown source.
type LinkDestination struct {
	Dest  string
	Image bool
}

// LinkDestinations returns the destination of every inline link and image
// in md, in document order, as the pipeline sees them before any
// rewriting.
func LinkDestinations(md []byte) []LinkDestination {
	doc := outlineParser().Parse(text.NewReader(md))
	var dests []LinkDestination
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch l := n.(type) {
		case *ast.Link:
			dests = append(dests, LinkDestination{Dest: string(l.Destination)})
		case *ast.Image:
			dests = append(dests, LinkDestination{Dest: string(l.Destination), Image: true})
		}
		return ast.WalkContinue, nil
	})
	return dests
}

// FirstParagraph returns the plain text of md's first top-level paragraph,
// whitespace collapsed, or "" when there is none.
func FirstParagraph(md []byte) string {
	doc := outlineParser().Parse(text.NewReader(md))
	for n := doc.FirstChild(); n != nil; n = n.NextSibling() {
		if p, ok := n.(*ast.Paragraph); ok {
			return strings.Join(strings.Fields(textOf(p, md)), " ")
		}
	}
	return ""
}

// explicitID returns an id the author set via the attributes extension
// (## Heading {#custom}), or "".
func explicitID(h *ast.Heading) string {
	v, ok := h.AttributeString("id")
	if !ok {
		return ""
	}
	switch id := v.(type) {
	case []byte:
		return string(id)
	case string:
		return id
	}
	return ""
}

// textOf concatenates the plain text of a node's subtree as a reader sees
// it: escapes and entities resolved, soft line breaks as spaces, images
// (whose alt text is not visible text) skipped.
func textOf(n ast.Node, source []byte) string {
	var sb strings.Builder
	_ = ast.Walk(n, func(c ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch t := c.(type) {
		case *ast.Image:
			return ast.WalkSkipChildren, nil
		case *ast.Text:
			v := t.Segment.Value(source)
			if !t.IsRaw() {
				v = util.ResolveEntityNames(util.ResolveNumericReferences(util.UnescapePunctuations(v)))
			}
			sb.Write(v)
			if t.SoftLineBreak() || t.HardLineBreak() {
				sb.WriteByte(' ')
			}
		case *ast.String:
			sb.Write(t.Value)
		}
		return ast.WalkContinue, nil
	})
	return sb.String()
}

// anchorChip is the visible h2 anchor: <a class="offset-anchor">0x01</a>.
type anchorChip struct {
	ast.BaseInline
	id    string
	label string
}

var kindAnchorChip = ast.NewNodeKind("AnchorChip")

func (*anchorChip) Kind() ast.NodeKind { return kindAnchorChip }

func (n *anchorChip) Dump(source []byte, level int) {
	ast.DumpHelper(n, source, level, map[string]string{"id": n.id, "label": n.label}, nil)
}

func renderAnchorChip(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	c := node.(*anchorChip)
	fmt.Fprintf(w, `<a class="offset-anchor" href="#%s">%s</a> `, stdhtml.EscapeString(c.id), c.label)
	return ast.WalkContinue, nil
}
