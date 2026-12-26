package wikiui_test

import (
	"encoding/json"
	"html"
	"regexp"
	"strings"
	"testing"

	"github.com/mhpenta/wikidb/wiki"
	"github.com/mhpenta/wikidb/wikiui"
	g "maragu.dev/gomponents"
)

func renderHTML(t *testing.T, fragment g.Node) string {
	t.Helper()
	var out strings.Builder
	if err := fragment.Render(&out); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

var tokenSpans = regexp.MustCompile(`<span class="kb-tok-[a-z]+">|</span>`)

// The copy handler reads textContent. Remove only the markup emitted for
// syntax tokens, leaving any accidentally rendered reference or HTML intact.
func checkCodeText(t *testing.T, markup, want string) {
	t.Helper()
	_, body, ok := strings.Cut(markup, "<code>")
	code, _, end := strings.Cut(body, "</code>")
	if !ok || !end {
		t.Fatal("missing code element")
	}
	got := html.UnescapeString(tokenSpans.ReplaceAllString(code, ""))
	if got != want {
		t.Errorf("copied code = %q, want %q", got, want)
	}
}

func TestMarkdownCode(t *testing.T) {
	const sample = "\tπ := \"<>& [[page|title]] [@source]\"  \n\n\t// 東京 🐝\n"
	for _, test := range []struct {
		name, markdown, code string
		plain                bool
	}{
		{"fenced", "```go extra\n" + sample + "```", sample, false},
		{"no language", "~~~\n" + sample + "~~~", sample, true},
		{"prompt", "~~~text\n" + sample + "~~~", sample, true},
		{"unknown", "~~~no-such-language\n" + sample + "~~~", sample, true},
		{"indented", "    test\n    \tfoo  \n\n      bar", "test\n\tfoo  \n\n  bar", true},
		{"unclosed", "~~~python\nprint('π')  ", "print('π')  ", false},
		{"line endings", "~~~go\r\n\tvar n = 3\r\n~~~", "\tvar n = 3\r\n", false},
		{"empty", "~~~\n~~~", "", true},
		{"escape", "~~~<img>\n</code><script>bad()</script>\n~~~", "</code><script>bad()</script>\n", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			out := renderHTML(t, wikiui.Page(wiki.PageView{Body: test.markdown}, wikiui.Links{}))
			checkCodeText(t, out, test.code)
			for _, want := range []string{`class="kb-code-bar"`, `class="kb-copy" hidden`, `aria-label="Copy code"`, `<pre tabindex="0"`} {
				if !strings.Contains(out, want) {
					t.Errorf("missing %s in %s", want, out)
				}
			}
			if strings.Contains(out, "<script") || strings.Contains(out, "<img>") || (test.plain && strings.Contains(out, "kb-tok-")) {
				t.Errorf("unexpected markup in %s", out)
			}
		})
	}

	inline := renderHTML(t, wikiui.Page(wiki.PageView{Body: "Use `[[page]] [@source] <foo>` here."}, wikiui.Links{}))
	if !strings.Contains(inline, "<code>[[page]] [@source] &lt;foo&gt;</code>") || strings.Contains(inline, "kb-copy") {
		t.Errorf("inline code changed: %s", inline)
	}
}

func TestCopyButtonAndPageValues(t *testing.T) {
	const path = "  /日本語/</template><script>&\"'\r\n\t"
	button := renderHTML(t, wikiui.CopyButton("Copy <path>", path))
	if strings.Contains(button, "<script>") || strings.Contains(button, "<path>") || !strings.Contains(button, "&#13;") {
		t.Fatal(button)
	}
	_, rest, _ := strings.Cut(button, "<template>")
	value, _, ok := strings.Cut(rest, "</template>")
	if !ok || html.UnescapeString(value) != path {
		t.Errorf("clipboard value lost: %s", button)
	}

	const properties = `{"file":"a&b", "n":12345678901234567890}`
	page := wiki.PageView{
		Body: "See [@doc/quote].", Properties: json.RawMessage(properties),
		ExternalIDs: []wiki.ExternalID{{Scheme: "file", Value: "index"}},
		Sources:     []wiki.Source{{Key: "doc", Title: "Document"}},
		Passages:    []wiki.PassageRecord{{Key: "doc/quote", Source: "doc", Locator: "p. 1", Prefix: "Before ", Quote: "α & β", Suffix: " after"}},
	}
	out := renderHTML(t, wikiui.Page(page, wikiui.Links{}))
	for _, want := range []string{properties, "file:index", "doc", "doc/quote", "α & β"} {
		if !strings.Contains(out, "<template>"+html.EscapeString(want)+"</template>") {
			t.Errorf("missing clipboard value %q", want)
		}
	}
	diff := renderHTML(t, wikiui.RevisionDiff(wiki.RevisionDiff{Fields: []wiki.FieldChange{
		{Field: "properties", From: json.RawMessage("{}"), To: page.Properties},
	}}))
	if strings.Count(diff, `aria-label="Copy code"`) != 2 {
		t.Errorf("property diff should have two copy buttons: %s", diff)
	}
}
