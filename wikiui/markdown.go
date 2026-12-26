package wikiui

import (
	"io"
	"strings"

	"github.com/mhpenta/wikidb/markdown"
	"github.com/mhpenta/wikidb/wiki"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
	g "maragu.dev/gomponents"
)

var (
	referenceKind    = ast.NewNodeKind("WikiReference")
	referenceContext = parser.NewContextKey()
	markdownRenderer = goldmark.New(
		goldmark.WithExtensions(extension.GFM),
		goldmark.WithParserOptions(
			parser.WithAutoHeadingID(),
			parser.WithInlineParsers(util.Prioritized(referenceParser{}, 150)),
		),
		goldmark.WithRendererOptions(renderer.WithNodeRenderers(util.Prioritized(wikiRenderer{}, 100))),
	)
)

type references struct {
	source   []byte
	links    Links
	popovers *citationPopovers
}

type tocItem struct {
	level int
	id    string
	text  string
}

// HeadingID returns the anchor ID generated for a Markdown heading so a host
// can build in-page section fragments (such as "#"+wikiui.HeadingID(section))
// that match rendered headings.
func HeadingID(heading string) string {
	heading = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(heading), "#"))
	if heading == "" {
		return ""
	}
	return string(parser.NewContext().IDs().Generate([]byte(heading), ast.KindHeading))
}

func parseMarkdown(body string, links Links, popovers *citationPopovers) (g.Node, []tocItem) {
	original := []byte(body)
	context := parser.NewContext()
	context.Set(referenceContext, references{source: original, links: links, popovers: popovers})
	document := markdownRenderer.Parser().Parse(text.NewReader(tableSource(body)), parser.WithContext(context))
	toc := extractTOC(document, original)
	node := g.NodeFunc(func(w io.Writer) error {
		return markdownRenderer.Renderer().Render(w, original, document)
	})
	return node, toc
}

func extractTOC(document ast.Node, source []byte) []tocItem {
	var items []tocItem
	_ = ast.Walk(document, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		heading, ok := n.(*ast.Heading)
		if !ok {
			return ast.WalkContinue, nil
		}
		if heading.Level < 2 || heading.Level > 3 {
			return ast.WalkSkipChildren, nil
		}
		rawID, ok := heading.AttributeString("id")
		if !ok {
			return ast.WalkSkipChildren, nil
		}
		idBytes, ok := rawID.([]byte)
		if !ok || len(idBytes) == 0 {
			return ast.WalkSkipChildren, nil
		}
		label := headingText(heading, source)
		if label != "" {
			items = append(items, tocItem{level: heading.Level, id: string(idBytes), text: label})
		}
		return ast.WalkSkipChildren, nil
	})
	return items
}

func headingText(heading *ast.Heading, source []byte) string {
	var b strings.Builder
	_ = ast.Walk(heading, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering || n == heading {
			return ast.WalkContinue, nil
		}
		switch v := n.(type) {
		case *ast.Text:
			b.Write(v.Segment.Value(source))
			if v.SoftLineBreak() {
				b.WriteByte(' ')
			}
		case *ast.String:
			b.Write(v.Value)
		case *referenceNode:
			if v.label != "" {
				b.WriteString(v.label)
			}
			return ast.WalkSkipChildren, nil
		}
		return ast.WalkContinue, nil
	})
	return strings.TrimSpace(b.String())
}

// Goldmark splits table cells before parsing inline references. Mask their
// pipes for that pass, keeping byte offsets so rendering can use the original
// text, including code spans and fenced examples.
func tableSource(body string) []byte {
	source := []byte(body)
	offset := 0
	for line := range strings.SplitAfterSeq(body, "\n") {
		if strings.ContainsRune(line, '|') {
			for start := strings.IndexByte(line, '['); start >= 0; {
				remaining := line[start:]
				size := 0
				switch {
				case strings.HasPrefix(remaining, "[["):
					_, size, _ = markdown.ParseLink(remaining)
				case strings.HasPrefix(remaining, "[@"):
					_, size, _ = markdown.ParseCitations(remaining)
				}
				for i := start; i < start+size; i++ {
					if line[i] == '|' {
						source[offset+i] = 0x1f
					}
				}
				next := start + max(1, size)
				match := strings.IndexByte(line[next:], '[')
				if match < 0 {
					break
				}
				start = next + match
			}
		}
		offset += len(line)
	}
	return source
}

type referenceNode struct {
	ast.BaseInline
	content g.Node
	label   string
}

func (*referenceNode) Kind() ast.NodeKind { return referenceKind }

func (n *referenceNode) Dump(source []byte, level int) {
	ast.DumpHelper(n, source, level, nil, nil)
}

type referenceParser struct{}

func (referenceParser) Trigger() []byte { return []byte{'['} }

func (referenceParser) Parse(_ ast.Node, block text.Reader, context parser.Context) ast.Node {
	line, segment := block.PeekLine()
	if len(line) < 2 || line[1] != '[' && line[1] != '@' {
		return nil
	}
	refs := context.Get(referenceContext).(references)
	original := string(segment.Value(refs.source))
	if link, size, ok := markdown.ParseLink(original); ok && wiki.ValidSlug(link.Target) {
		block.Advance(size)
		label := link.Label
		if label == "" {
			label = link.Target
			if link.Fragment != "" {
				label += "#" + link.Fragment
			}
		}
		return &referenceNode{content: refs.links.page(link.Target, link.Fragment, label), label: label}
	}
	if cited, size, ok := markdown.ParseCitations(original); ok {
		block.Advance(size)
		return &referenceNode{content: refs.popovers.citations(cited)}
	}
	return nil
}

type wikiRenderer struct{}

func (wikiRenderer) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	reg.Register(ast.KindFencedCodeBlock, renderCode)
	reg.Register(ast.KindCodeBlock, renderCode)
	reg.Register(referenceKind, func(w util.BufWriter, _ []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering {
			return ast.WalkSkipChildren, node.(*referenceNode).content.Render(w)
		}
		return ast.WalkContinue, nil
	})
}
