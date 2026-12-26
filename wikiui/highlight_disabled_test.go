//go:build wikidb_nohighlight

package wikiui_test

import (
	"strings"
	"testing"

	"github.com/mhpenta/wikidb/wikiui"
)

func TestDisabledHighlighting(t *testing.T) {
	const code = "const x = \"a & b\"\n"
	out := renderHTML(t, wikiui.CodeBlock("go", code))
	checkCodeText(t, out, code)
	if strings.Contains(out, "kb-tok-") || !strings.Contains(out, "kb-copy") {
		t.Errorf("want plain code with a copy button: %s", out)
	}
}
