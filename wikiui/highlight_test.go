//go:build !wikidb_nohighlight

package wikiui_test

import (
	"strings"
	"testing"

	"github.com/mhpenta/wikidb/wiki"
	"github.com/mhpenta/wikidb/wikiui"
)

func TestHighlightFences(t *testing.T) {
	for _, test := range []struct{ names, code string }{
		{"rust rs", "fn main() { println!(\"🦀\"); }"},
		{"go Go", "var café = \"世界\""},
		{"python py", "def example(): return 3"},
		{"javascript js", "const x = 1;"},
		{"typescript ts", "const x: number = 3;"},
		{"sql", "SELECT * FROM notes WHERE id = 5;"},
		{"bash sh", "echo \"$HOME\""},
		{"json", `{"key":42}`},
		{"yaml yml", "port: 8080"},
		{"toml", "port = 8080"},
		{"html", `<a title="A & B">Hello</a>`},
		{"css", "body { color: red; }"},
	} {
		for _, name := range strings.Fields(test.names) {
			t.Run(name, func(t *testing.T) {
				code := test.code + "\n"
				out := renderHTML(t, wikiui.Page(wiki.PageView{Body: "~~~" + name + "\n" + code + "~~~"}, wikiui.Links{}))
				checkCodeText(t, out, code)
				if !strings.Contains(out, `class="kb-tok-`) {
					t.Errorf("missing syntax tokens: %s", out)
				}
			})
		}
	}
}

func TestLargeBlockRemainsPlain(t *testing.T) {
	code := strings.Repeat("const n = 20\n", 6000)
	out := renderHTML(t, wikiui.CodeBlock("go", code))
	if strings.Contains(out, "kb-tok-") {
		t.Fatal("large snippet unexpectedly highlighted")
	}
	checkCodeText(t, out, code)
}
