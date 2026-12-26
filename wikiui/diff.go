package wikiui

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/mhpenta/wikidb/wiki"
	g "maragu.dev/gomponents"
	h "maragu.dev/gomponents/html"
)

// RevisionDiff renders a revision comparison as a fragment, including changes
// to structured fields and any truncated body diff.
func RevisionDiff(diff wiki.RevisionDiff) g.Node {
	from := fmt.Sprintf("Revision %d", diff.From)
	if diff.From == 0 {
		from = "New page"
	}
	return h.Section(h.Class("kb-diff"),
		h.H2(h.Class("kb-diff-title"), g.Textf("%s → Revision %d", from, diff.To)),
		g.If(len(diff.Changed) == 0, h.P(h.Class("kb-muted"), g.Text("These revisions have identical content."))),
		g.Map(diff.Fields, func(change wiki.FieldChange) g.Node {
			return h.Section(h.Class("kb-field"), h.H3(g.Text(change.Field)),
				h.Div(h.Class("kb-field-values"),
					fieldValue(change.Field, "Before", change.From),
					fieldValue(change.Field, "After", change.To),
				),
			)
		}),
		g.If(diff.BodyDiff != "", h.Pre(h.Class("kb-diff-body"), h.Code(diffLines(diff.BodyDiff)))),
		g.If(diff.BodyDiffTruncated, h.P(h.Class("kb-muted"), g.Text("Some diff text is omitted."))),
	)
}

func fieldValue(field, label string, value any) g.Node {
	text := fieldText(value)
	content := h.Pre(g.Text(text))
	if field == "properties" {
		content = CodeBlock("json", text)
	}
	return h.Div(h.H4(g.Text(label)), content)
}

func fieldText(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	encoded, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return fmt.Sprint(value)
	}
	return string(encoded)
}

func diffLines(body string) g.Group {
	var lines g.Group
	for line := range strings.SplitAfterSeq(body, "\n") {
		class := "kb-diff-context"
		switch {
		case strings.HasPrefix(line, "+"):
			class = "kb-diff-add"
		case strings.HasPrefix(line, "-"):
			class = "kb-diff-remove"
		case strings.HasPrefix(line, "@@"):
			class = "kb-diff-hunk"
		}
		lines = append(lines, h.Span(h.Class(class), g.Text(line)))
	}
	return lines
}
