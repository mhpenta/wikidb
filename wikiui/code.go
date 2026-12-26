package wikiui

import (
	"html"
	"strings"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/util"
	g "maragu.dev/gomponents"
	h "maragu.dev/gomponents/html"
)

// CopyButton copies an explicit value such as a file path. The viewer script
// enables the button. Render the readable content alongside it for other hosts.
func CopyButton(label, value string) g.Node {
	return copyButton(label, label, g.El("template", exactText(value)))
}

// The HTML parser normalizes literal CR and CRLF before creating text nodes.
// Escape the text first, then encode CR as a character reference.
func escapeText(value string) string {
	return strings.ReplaceAll(html.EscapeString(value), "\r", "&#13;")
}

func exactText(value string) g.Node {
	return g.Raw(escapeText(value))
}

func copyButton(label, description string, value g.Node) g.Node {
	return h.Button(h.Type("button"), h.Class("kb-copy"), g.Attr("hidden"),
		h.Aria("label", description), h.Span(h.Aria("live", "polite"), g.Text(label)), value)
}

// CodeBlock renders a code sample or command. An empty language or "text"
// keeps the contents plain. The code node itself is the clipboard source.
func CodeBlock(language, code string) g.Node {
	language = strings.TrimSpace(language)
	if len(language) > 64 {
		language = ""
	}
	var highlighted string
	switch strings.ToLower(language) {
	case "", "text", "txt", "plain", "plaintext":
		language = "Text"
	default:
		language, highlighted = highlight(language, code)
	}
	var content g.Node
	if highlighted == "" {
		content = exactText(code)
	} else {
		content = g.Raw(highlighted)
	}
	return h.Div(h.Class("kb-code"),
		h.Div(h.Class("kb-code-bar"),
			h.Span(h.Class("kb-code-language"), g.Text(language)),
			copyButton("Copy", "Copy code", nil)),
		h.Pre(h.TabIndex("0"), h.Aria("label", language+" code"), h.Code(content)),
	)
}

func renderCode(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	var language string
	if fence, ok := node.(*ast.FencedCodeBlock); ok {
		language, _, _ = strings.Cut(string(fence.Language(source)), "\t")
	}
	var code strings.Builder
	lines := node.Lines()
	for i := 0; i < lines.Len(); i++ {
		line := lines.At(i)
		// Preserve Goldmark's Markdown indentation handling but don't invent a
		// newline when the last code line ends at EOF.
		line.ForceNewline = false
		code.Write(line.Value(source))
	}
	return ast.WalkSkipChildren, CodeBlock(language, code.String()).Render(w)
}
