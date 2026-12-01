package markdown

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestLinks(t *testing.T) {
	cases := []struct{ name, body, want string }{
		{"plain", "See [[companies/acme]].", "companies/acme"},
		{"with a label", "See [[companies/acme|Acme Corp]].", "companies/acme|Acme Corp"},
		{"with a heading", "See [[companies/acme#Assets]] and [[a#B|c]].", "companies/acme#Assets a#B|c"},
		{"spaces are trimmed", "[[  companies/acme  |  Acme ]]", "companies/acme|Acme"},
		{"twice, in order", "[[b]] then [[a]] then [[b]]", "b a b"},
		{"side by side", "[[a]][[b]]", "a b"},
		{"in a heading", "## About [[companies/acme]]\n", "companies/acme"},
		{"in a list and a table", "- [[a]]\n\n| x | [[b]] |\n", "a b"},
		{"in a quote", "> as [[a]] said", "a"},
		{"inside an ordinary link's text", "[see [[a]]](https://example.com)", "a"},
		{"an ordinary link is not one", "[Acme](https://example.com) and [ref][1]", ""},
		{"empty", "[[]] and [[ ]] and [[|label]]", ""},
		{"only a heading on this page", "[[#Assets]]", ""},
		{"unclosed", "[[companies/acme and then nothing", ""},
		{"across a line break", "[[companies/\nacme]]", ""},
		{"a bracket inside", "[[a[b]]", ""},
		{"escaped", `\[[companies/acme]]`, ""},
		{"in a code span", "Write `[[slug]]` to link.", ""},
		{"in a long code span", "Write ``a ` [[slug]]`` to link, then [[real]].", "real"},
		{"after an unclosed backtick", "A stray ` and then [[real]].", "real"},
		{"a code span cannot reach the next paragraph", "A stray ` here.\n\nThen [[real]] and ` again.", "real"},
		{"in a fenced block", "```\n[[slug]]\n```\n[[real]]", "real"},
		{"in a tilde block with a language", "~~~markdown\n[[slug]]\n~~~\n[[real]]", "real"},
		{"in a longer fence", "````\n```\n[[slug]]\n```\n````\n[[real]]", "real"},
		{"in an indented fence, as inside a list", "- item\n\n    ```\n    [[slug]]\n    ```\n- [[real]]", "real"},
		{"in an unclosed fence", "[[real]]\n```\n[[slug]]\n", "real"},
		{"three backticks inline are not a fence", "```[[slug]]``` then [[real]]\n[[also]]", "real also"},
		{"windows line endings", "See [[a]].\r\n\r\n```\r\n[[slug]]\r\n```\r\n[[b]]\r\n", "a b"},
	}
	for _, test := range cases {
		var got []string
		for _, link := range Parse(test.body).Links() {
			text := link.Target
			if link.Fragment != "" {
				text += "#" + link.Fragment
			}
			if link.Label != "" {
				text += "|" + link.Label
			}
			got = append(got, text)
		}
		if strings.Join(got, " ") != test.want {
			t.Errorf("%s: got %q, want %q", test.name, strings.Join(got, " "), test.want)
		}
	}
}

func TestCitations(t *testing.T) {
	cases := []struct{ name, body, want string }{
		{"plain", "Output rose [@acme-10k-2025].", "acme-10k-2025"},
		{"with a locator", "Output rose [@acme-10k-2025, p. 34].", "acme-10k-2025|p. 34"},
		{"a locator after a space", "[@acme-10k pp. 3-5]", "acme-10k|pp. 3-5"},
		{"a locator with commas", "[@acme-10k, p. 34, note 2]", "acme-10k|p. 34, note 2"},
		{"several in one bracket", "[@a, p. 3; @b; @c, ch. 2]", "a|p. 3 b c|ch. 2"},
		{"two brackets, in order", "First [@b]. Then [@a, p. 1].", "b a|p. 1"},
		{"keys with punctuation inside", "[@doi:10.1000/182] and [@sec/acme_10-k.2025]", "doi:10.1000/182 sec/acme_10-k.2025"},
		{"right after a link", "[[companies/acme]] [@acme-10k, p. 34]", "acme-10k|p. 34"},
		{"no key", "[@] and [@, p. 3]", ""},
		{"a key that ends in punctuation", "[@acme-10k.]", ""},
		{"a key followed by junk", "[@acme!]", ""},
		{"one bad part spoils the bracket", "[@a; see b]", ""},
		{"text before the key", "[see @a, p. 3]", ""},
		{"unclosed", "[@acme-10k and then nothing", ""},
		{"across a line break", "[@acme-10k,\np. 3]", ""},
		{"an email address", "Write to marc@example.com.", ""},
		{"escaped", `\[@acme-10k]`, ""},
		{"in a code span", "Cite with `[@key, locator]`.", ""},
		{"in a fenced block", "```\n[@key]\n```\n[@real]", "real"},
	}
	for _, test := range cases {
		var got []string
		for _, citation := range Parse(test.body).Citations() {
			text := citation.Key
			if citation.Locator != "" {
				text += "|" + citation.Locator
			}
			got = append(got, text)
		}
		if strings.Join(got, " ") != test.want {
			t.Errorf("%s: got %q, want %q", test.name, strings.Join(got, " "), test.want)
		}
	}
}

func TestValidKey(t *testing.T) {
	for _, key := range []string{"a", "acme-10k-2025", "doi:10.1000/182", "_private", "2025.q1"} {
		if !ValidKey(key) {
			t.Errorf("%q should be a valid key", key)
		}
	}
	for _, key := range []string{"", "-acme", "acme-", "acme 10k", "acme,10k", "acme;", "@acme", "acmé", "a]b"} {
		if ValidKey(key) {
			t.Errorf("%q should not be a valid key", key)
		}
	}
}

const page = `Acme is an energy company.

## Assets

- North Field
- South Field

### Notes

Operated since 2019.

## History ##

Founded in 1990.

` + "```" + `
## Not a heading
` + "```" + `

# Appendix
`

func TestOutline(t *testing.T) {
	var got []string
	for _, heading := range Parse(page).Outline() {
		got = append(got, fmt.Sprintf("%d %s @%d", heading.Level, heading.Text, heading.Line))
	}
	want := "2 Assets @3 | 3 Notes @8 | 2 History @12 | 1 Appendix @20"
	if strings.Join(got, " | ") != want {
		t.Errorf("got  %s\nwant %s", strings.Join(got, " | "), want)
	}

	// Sections nest by level, and their sizes add up to the text they cover.
	d := Parse(page)
	if lead := d.Lead(); lead != "Acme is an energy company.\n\n" {
		t.Errorf("lead: %q", lead)
	}
	assets, _ := d.Section("Assets")
	notes, _ := d.Section("Notes")
	history, _ := d.Section("History")
	appendix, _ := d.Section("Appendix")
	if !strings.HasPrefix(assets, "## Assets\n") || !strings.HasSuffix(assets, notes) || strings.Contains(assets, "History") {
		t.Errorf("a section should hold its subsections and stop at its sibling: %q", assets)
	}
	if !strings.Contains(history, "## Not a heading") || appendix != "# Appendix\n" {
		t.Errorf("history %q, appendix %q", history, appendix)
	}
	if d.Lead()+assets+history+appendix != page {
		t.Error("the lead and the top sections should cover the page exactly")
	}
	outline := d.Outline()
	if outline[0].Size != len(assets) || outline[1].Size != len(notes) {
		t.Errorf("sizes: %d and %d, want %d and %d", outline[0].Size, outline[1].Size, len(assets), len(notes))
	}
	if whole := Parse("No headings here."); len(whole.Outline()) != 0 || whole.Lead() != "No headings here." {
		t.Errorf("a body with no headings is all lead")
	}
}

func TestHeadingForms(t *testing.T) {
	headings := map[string]string{
		"# One":           "1 One",
		"###### Six":      "6 Six",
		"   ## Indented":  "2 Indented",
		"## Closed ##":    "2 Closed",
		"## C#":           "2 C#",
		"## A # B":        "2 A # B",
		"#":               "1 ",
		"## ":             "2 ",
		"##\tTabbed":      "2 Tabbed",
		"## Spaced   out": "2 Spaced   out",
	}
	for line, want := range headings {
		outline := Parse(line + "\n").Outline()
		if len(outline) != 1 || fmt.Sprintf("%d %s", outline[0].Level, outline[0].Text) != want {
			t.Errorf("%q: got %+v, want %q", line, outline, want)
		}
	}
	for _, line := range []string{"#NoSpace", "####### Seven", "    # Indented four", "Text # not at the start", "> # Quoted", "- # In a list", "Underlined\n===", `\# Escaped`} {
		if outline := Parse(line + "\n").Outline(); len(outline) != 0 {
			t.Errorf("%q should not be a heading: %+v", line, outline)
		}
	}
}

func TestFindSection(t *testing.T) {
	body := "# Guide\n\n## Notes\n\na\n\n## Assets\n\n### Notes\n\nb\n\n## Other   Things\n"
	d := Parse(body)
	found := map[string]string{
		"assets":            "## Assets\n\n### Notes\n\nb\n\n",
		"  ASSETS ":         "## Assets\n\n### Notes\n\nb\n\n",
		"## Assets":         "## Assets\n\n### Notes\n\nb\n\n",
		"### Notes":         "### Notes\n\nb\n\n",
		"## Notes":          "## Notes\n\na\n\n",
		"other things":      "## Other   Things\n",
		"## Other Things #": "## Other   Things\n",
	}
	for heading, want := range found {
		if got, err := d.Section(heading); err != nil || got != want {
			t.Errorf("Section(%q) = %q, %v; want %q", heading, got, err, want)
		}
	}

	_, err := d.Section("Notes")
	var ambiguous *AmbiguousSectionError
	if !errors.As(err, &ambiguous) || len(ambiguous.Matches) != 2 || ambiguous.Matches[0].Line != 3 || ambiguous.Matches[1].Level != 3 {
		t.Errorf("a heading that appears twice: %v %+v", err, ambiguous)
	}
	for _, heading := range []string{"Liabilities", "### Assets", ""} {
		_, err := d.Section(heading)
		var missing *SectionNotFoundError
		if !errors.As(err, &missing) || strings.Join(missing.Available, ",") != "Guide,Notes,Assets,Notes,Other   Things" {
			t.Errorf("Section(%q): %v %+v", heading, err, missing)
		}
	}
}

func TestReplaceText(t *testing.T) {
	body := "Acme owns 40% of North Field.\nBorealis owns 60% of North Field.\n"
	got, err := ReplaceText(body, "Acme owns 40%", "Acme owns 50%")
	if err != nil || got != "Acme owns 50% of North Field.\nBorealis owns 60% of North Field.\n" {
		t.Errorf("got %q, %v", got, err)
	}
	if got, err := ReplaceText(body, "Borealis owns 60% of North Field.\n", ""); err != nil || got != "Acme owns 40% of North Field.\n" {
		t.Errorf("deleting a line: %q, %v", got, err)
	}
	if got, err := ReplaceText("a $1 b", "$1", `\0 %s`); err != nil || got != `a \0 %s b` {
		t.Errorf("the replacement is plain text: %q, %v", got, err)
	}

	_, err = ReplaceText(body, "of North Field", "of the field")
	var ambiguous *AmbiguousTextError
	if !errors.As(err, &ambiguous) || ambiguous.Count != 2 || len(ambiguous.Matches) != 2 ||
		ambiguous.Matches[0] != (Match{Line: 1, Context: "Acme owns 40% of North Field."}) || ambiguous.Matches[1].Line != 2 {
		t.Errorf("text that appears twice: %v %+v", err, ambiguous)
	}
	_, err = ReplaceText("aaaa", "aa", "b")
	if !errors.As(err, &ambiguous) || ambiguous.Count != 3 {
		t.Errorf("overlapping matches all count: %v %+v", err, ambiguous)
	}
	_, err = ReplaceText(strings.Repeat("x\n", 40), "x", "y")
	if !errors.As(err, &ambiguous) || ambiguous.Count != 40 || len(ambiguous.Matches) != maxMatches {
		t.Errorf("many matches are counted and a few are shown: %+v", ambiguous)
	}
	_, err = ReplaceText(strings.Repeat("é", 300)+" x\nx", "x", "y")
	if !errors.As(err, &ambiguous) || len([]rune(ambiguous.Matches[0].Context)) != maxContext+3 || !strings.HasSuffix(ambiguous.Matches[0].Context, "é...") {
		t.Errorf("a long line is shortened on a character boundary: %q", ambiguous.Matches[0].Context)
	}

	var missing *TextNotFoundError
	if _, err = ReplaceText(body, "Acme owns 45%", "x"); !errors.As(err, &missing) || missing.WhitespaceDiffers {
		t.Errorf("text that is not there: %v %+v", err, missing)
	}
	if _, err = ReplaceText(body, "North Field. Borealis  owns", "x"); !errors.As(err, &missing) || !missing.WhitespaceDiffers {
		t.Errorf("text that differs only in spacing: %v %+v", err, missing)
	}
	if _, err = ReplaceText(body, "", "x"); !errors.As(err, &missing) {
		t.Errorf("no old text: %v", err)
	}
}

func TestReplaceSection(t *testing.T) {
	body := "Lead.\n\n## Assets\n\n- old\n\n### Notes\n\nold notes\n\n## History\n\nFounded in 1990.\n"
	cases := []struct{ name, heading, content, want string }{
		{"a section and its subsections", "Assets", "- new",
			"Lead.\n\n## Assets\n\n- new\n\n## History\n\nFounded in 1990.\n"},
		{"a subsection only", "Notes", "new notes",
			"Lead.\n\n## Assets\n\n- old\n\n### Notes\n\nnew notes\n\n## History\n\nFounded in 1990.\n"},
		{"the last section", "History", "Founded in 1989.\n\nRenamed in 2001.",
			"Lead.\n\n## Assets\n\n- old\n\n### Notes\n\nold notes\n\n## History\n\nFounded in 1989.\n\nRenamed in 2001.\n"},
		{"extra blank lines around the content", "History", "\n\n\nFounded in 1989.\n\n\n",
			"Lead.\n\n## Assets\n\n- old\n\n### Notes\n\nold notes\n\n## History\n\nFounded in 1989.\n"},
		{"content that repeats the heading", "history", "## History\n\nFounded in 1989.",
			"Lead.\n\n## Assets\n\n- old\n\n### Notes\n\nold notes\n\n## History\n\nFounded in 1989.\n"},
		{"content that starts with a different heading", "History", "### Early years\n\n1990.",
			"Lead.\n\n## Assets\n\n- old\n\n### Notes\n\nold notes\n\n## History\n\n### Early years\n\n1990.\n"},
		{"emptied", "Assets", "",
			"Lead.\n\n## Assets\n\n## History\n\nFounded in 1990.\n"},
		{"the last section emptied", "History", "  \n",
			"Lead.\n\n## Assets\n\n- old\n\n### Notes\n\nold notes\n\n## History\n"},
	}
	for _, test := range cases {
		got, err := ReplaceSection(body, test.heading, test.content)
		if err != nil || got != test.want {
			t.Errorf("%s:\ngot  %q, %v\nwant %q", test.name, got, err, test.want)
		}
	}
	if got, _ := ReplaceSection("## Only", "Only", "text"); got != "## Only\n\ntext\n" {
		t.Errorf("a heading with no newline after it: %q", got)
	}
	if got, _ := ReplaceSection("## A\r\n\r\nold\r\n\r\n## B\r\n", "A", "new"); got != "## A\n\nnew\n\n## B\r\n" {
		t.Errorf("windows line endings: %q", got)
	}
	var missing *SectionNotFoundError
	if _, err := ReplaceSection(body, "Liabilities", "x"); !errors.As(err, &missing) {
		t.Errorf("a missing section: %v", err)
	}
}

func TestAppend(t *testing.T) {
	body := "Lead.\n\n## Assets\n\n- North Field\n\n### Notes\n\nOperated since 2019.\n\n## History\n"
	cases := []struct{ name, body, heading, text, want string }{
		{"a list item joins the list, before the subsection", body, "Assets", "- South Field",
			"Lead.\n\n## Assets\n\n- North Field\n- South Field\n\n### Notes\n\nOperated since 2019.\n\n## History\n"},
		{"a paragraph after a list gets a blank line", body, "Assets", "Both are offshore.",
			"Lead.\n\n## Assets\n\n- North Field\n\nBoth are offshore.\n\n### Notes\n\nOperated since 2019.\n\n## History\n"},
		{"a paragraph after a paragraph", body, "Notes", "Sold in 2024.",
			"Lead.\n\n## Assets\n\n- North Field\n\n### Notes\n\nOperated since 2019.\n\nSold in 2024.\n\n## History\n"},
		{"into an empty last section", body, "History", "Founded in 1990.",
			"Lead.\n\n## Assets\n\n- North Field\n\n### Notes\n\nOperated since 2019.\n\n## History\n\nFounded in 1990.\n"},
		{"a list item into an empty section does not join the heading", "## Assets\n\n## History\n", "Assets", "- North Field",
			"## Assets\n\n- North Field\n\n## History\n"},
		{"at the end of the body", body, "", "## See also\n\n- [[companies/borealis]]",
			body[:len(body)-1] + "\n\n## See also\n\n- [[companies/borealis]]\n"},
		{"a list item at the end of a body that ends in a list", "- a\n- b\n", "", "- c", "- a\n- b\n- c\n"},
		{"numbered items", "1. a\n2. b", "", "3. c", "1. a\n2. b\n3. c\n"},
		{"a table row joins the table", "| a | b |\n|---|---|\n| 1 | 2 |\n", "", "| 3 | 4 |", "| a | b |\n|---|---|\n| 1 | 2 |\n| 3 | 4 |\n"},
		{"a list item after a table does not join", "| a |\n", "", "- x", "| a |\n\n- x\n"},
		{"into an empty body", "", "", "First words.", "First words.\n"},
		{"into a body of blank lines", "\n\n", "", "First words.", "First words.\n"},
		{"extra blank lines around the text", "a\n", "", "\n\nb\n\n", "a\n\nb\n"},
		{"nothing to add", "a\n", "", " \n ", "a\n"},
	}
	for _, test := range cases {
		got, err := Append(test.body, test.heading, test.text)
		if err != nil || got != test.want {
			t.Errorf("%s:\ngot  %q, %v\nwant %q", test.name, got, err, test.want)
		}
	}
	var ambiguous *AmbiguousSectionError
	if _, err := Append("## A\n\n## A\n", "A", "x"); !errors.As(err, &ambiguous) {
		t.Errorf("an ambiguous section: %v", err)
	}
}

// An edit must leave the rest of the page byte for byte as it was.
func TestEditsLeaveTheRestAlone(t *testing.T) {
	before := "Lead with [[a]] [@k, p. 1].\n\n## One\n\ntext\twith\ttabs  \n\n```go\n## fenced\n```\n\n## Two\n\nlast line, no newline"
	replaced, err := ReplaceSection(before, "One", "new")
	if err != nil || !strings.HasPrefix(replaced, "Lead with [[a]] [@k, p. 1].\n\n## One\n") || !strings.HasSuffix(replaced, "\n## Two\n\nlast line, no newline") {
		t.Errorf("replace: %q, %v", replaced, err)
	}
	appended, err := Append(before, "One", "more")
	if err != nil || !strings.HasPrefix(appended, before[:strings.Index(before, "## Two")-1]) || !strings.HasSuffix(appended, "more\n\n## Two\n\nlast line, no newline") {
		t.Errorf("append: %q, %v", appended, err)
	}
	// Links and citations are the same before and after an edit elsewhere.
	if d := Parse(appended); len(d.Links()) != 1 || len(d.Citations()) != 1 || len(d.Outline()) != 2 {
		t.Errorf("after the edit: %d links, %d citations, %d headings", len(d.Links()), len(d.Citations()), len(d.Outline()))
	}
}

// A document and a passage of it are cited in the same syntax, side by side.
func TestDocumentAndPassageCitationsCoexist(t *testing.T) {
	body := "Revenue [@acme-fy26-10k]. Leases [@acme-fy26-10k, Note 10]. Customers [@acme-fy26-10k/customer-concentration].\n" +
		"Debt [@acme-fy26-10k/debt-maturities, table 2; @acme-fy26-10k/customer-concentration].\n"
	want := []Citation{
		{Key: "acme-fy26-10k"},
		{Key: "acme-fy26-10k", Locator: "Note 10"},
		{Key: "acme-fy26-10k/customer-concentration"},
		{Key: "acme-fy26-10k/debt-maturities", Locator: "table 2"},
		{Key: "acme-fy26-10k/customer-concentration"},
	}
	if got := Parse(body).Citations(); !slices.Equal(got, want) {
		t.Errorf("got %+v", got)
	}
	// A slash cannot begin or end a key, so a stray one is not swallowed.
	for _, text := range []string{"[@/acme]", "[@acme/, p. 2]"} {
		if got := Parse(text).Citations(); len(got) != 0 {
			t.Errorf("%s: %+v", text, got)
		}
	}
}
