package wikiui_test

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/mhpenta/wikidb/wiki"
	"github.com/mhpenta/wikidb/wikiui"
	g "maragu.dev/gomponents"
	h "maragu.dev/gomponents/html"
)

func TestPageComposesWithHostAndRendersWikiReferences(t *testing.T) {
	page := wiki.PageView{
		Title: "Data centers", Kind: "topic", Revision: 1,
		Body: "| Location | Status |\n| --- | --- |\n| [[data-centers/field#Capacity|Field & <East>]] | Live [@filing, p. 2; @note] |\n\n" +
			"`[[data-centers/field|Literal]]`\n\n" +
			"```markdown\n[[data-centers/field|Fenced]]\n```\n\n" +
			"[Bad](javascript:alert%281%29)\n\n<script>alert(1)</script>\n",
	}
	links := wikiui.Links{
		Page: func(slug, section string) string { return "/host/" + slug + "?section=" + section },
		Source: func(key, locator string) string {
			if key == "note" {
				return "javascript:alert(1)"
			}
			return "/host/source/" + key
		},
	}
	var rendered bytes.Buffer
	host := h.Main(h.Class("host-layout"), wikiui.Page(page, links))
	if err := host.Render(&rendered); err != nil {
		t.Fatal(err)
	}
	output := rendered.String()
	for _, want := range []string{
		`<main class="host-layout"><article class="kb-page">`,
		`<td><a href="/host/data-centers/field?section=Capacity">Field &amp; &lt;East&gt;</a></td>`,
		`<td>Live <span class="kb-citation">[<a href="/host/source/filing">filing, p. 2</a>; note]</span></td>`,
		`<code>[[data-centers/field|Literal]]</code>`, `[[data-centers/field|Fenced]]`,
	} {
		if !strings.Contains(output, want) {
			t.Errorf("missing %q from %s", want, output)
		}
	}
	for _, unwanted := range []string{"<script", "javascript:", "Field & <East>"} {
		if strings.Contains(output, unwanted) {
			t.Errorf("unexpected %q in %s", unwanted, output)
		}
	}
}

func TestPageHeadingOptions(t *testing.T) {
	page := wiki.PageView{
		Title: "Acme & Co.", Summary: "Company overview.", Kind: "company", Revision: 2,
		Body: "## Business\n\nSee the filing [@report].", Tags: []string{"nutrition"},
		Sources: []wiki.Source{{Key: "report", Title: "Annual report"}},
	}
	links := wikiui.Links{}
	render := func(t *testing.T, node g.Node) string {
		t.Helper()
		var buf bytes.Buffer
		if err := node.Render(&buf); err != nil {
			t.Fatal(err)
		}
		return buf.String()
	}

	const h1 = "<h1>Acme &amp; Co.</h1>"
	before, after, found := strings.Cut(render(t, wikiui.Page(page, links)), h1)
	if !found {
		t.Fatal("standalone page is missing its h1 title")
	}
	for _, tc := range []struct {
		name    string
		options wikiui.PageOptions
		title   string
	}{
		{"default", wikiui.PageOptions{}, h1},
		{"section", wikiui.PageOptions{Heading: wikiui.HeadingH2}, "<h2>Acme &amp; Co.</h2>"},
		{"host supplies title", wikiui.PageOptions{Heading: wikiui.HeadingNone}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := render(t, wikiui.PageWithOptions(page, links, tc.options))
			if got != before+tc.title+after {
				t.Errorf("unexpected page fragment: %s", got)
			}
		})
	}
}

func TestEmbeddedPageRevision(t *testing.T) {
	page := wiki.PageView{
		Title: "Issuer", Summary: "Overview tagline", Kind: "company", Body: "Article body.",
		Revision: 2, CurrentRevision: 2, Tags: []string{"semiconductors"},
		RevisionCreatedAt: time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC),
	}
	render := func() string {
		t.Helper()
		var buf bytes.Buffer
		err := wikiui.PageWithOptions(page, wikiui.Links{}, wikiui.PageOptions{Heading: wikiui.HeadingNone, Embedded: true}).Render(&buf)
		if err != nil {
			t.Fatal(err)
		}
		return buf.String()
	}
	body, footer, found := strings.Cut(render(), "<footer")
	if !found || strings.Contains(body, "<header") || strings.Contains(body, page.Summary) || !strings.Contains(body, page.Body) {
		t.Fatalf("unexpected embedded body: %s", body)
	}
	beforeProse, _, _ := strings.Cut(body, `<div class="kb-prose">`)
	if !strings.Contains(beforeProse, `<div class="kb-page-main"><p class="kb-page-updated">Last updated <time`) ||
		!strings.Contains(beforeProse, "Nov 11, 2026</time>") || strings.Contains(footer, "<time") {
		t.Fatal("expected the wiki date once at the top of the article card")
	}
	for _, want := range []string{"Revision 2", "semiconductors"} {
		if !strings.Contains(footer, want) {
			t.Errorf("footer is missing %q: %s", want, footer)
		}
	}
	page.CurrentRevision = 3
	page.Archived = true
	before, _, _ := strings.Cut(render(), page.Body)
	if !strings.Contains(before, "Viewing revision 2 · Latest revision 3") || !strings.Contains(before, "Archived page") || !strings.Contains(before, "Revision dated <time") {
		t.Errorf("missing revision status above the body: %s", before)
	}
	page.RevisionCreatedAt = time.Time{}
	if strings.Contains(render(), "kb-page-updated") {
		t.Error("unexpected dateline for a missing timestamp")
	}
}

func TestDiffEscapesContentAndShowsOmission(t *testing.T) {
	diff := wiki.RevisionDiff{
		From: 1, To: 2, Changed: []string{"title", "body"},
		Fields:   []wiki.FieldChange{{Field: "title", From: "Old", To: "<tag>"}},
		BodyDiff: "@@ -1 +1 @@\n-Old\n+<script>\n", BodyDiffTruncated: true,
	}
	var rendered bytes.Buffer
	var component g.Node = wikiui.RevisionDiff(diff)
	if err := component.Render(&rendered); err != nil {
		t.Fatal(err)
	}
	output := rendered.String()
	if strings.Contains(output, "<script>") ||
		!strings.Contains(output, "kb-diff-add\">+&lt;script&gt;") ||
		!strings.Contains(output, "&lt;tag&gt;") ||
		!strings.Contains(output, "Some diff text is omitted.") {
		t.Errorf("diff output: %s", output)
	}
}

// The sidebar has one entry for each document, with the passages cited from it
// beneath. Citations for sources and passages on the page open a native popover
// that links to the passage or document directly, and offers a Details link when
// the host supplies a Source route.
// Clipboard templates contain the raw keys but never display them.
var clipboardTemplates = regexp.MustCompile("(?s)<template>.*?</template>")

func TestPageGroupsPassagesUnderTheirDocument(t *testing.T) {
	page := wiki.PageView{
		Title: "Acme", Kind: "company", Revision: 1,
		Body: "One customer [@filing/customers]. Debt [@filing/debt]. Leases [@filing/leases; @other, p. 2].",
		Sources: []wiki.Source{
			{Key: "filing", Title: "Annual <report>", URI: "https://example.com/filing"},
			{Key: "other", Title: "Other filing", URI: "https://example.com/other", Metadata: json.RawMessage(`{"short_title":"Q2 10-Q"}`)},
		},
		Passages: []wiki.PassageRecord{
			{Key: "filing/customers", Source: "filing", Locator: "Note 10", Prefix: "In 2025, ", Quote: "One customer was 14%.", Suffix: " End.", URI: "https://example.com/h/1"},
			{Key: "filing/debt", Source: "filing", Locator: "Note <7>"},
			{Key: "filing/leases", Source: "filing", Locator: "Table 3", URI: "javascript:alert(1)"},
		},
	}
	render := func(links wikiui.Links) string {
		var rendered bytes.Buffer
		if err := wikiui.Page(page, links).Render(&rendered); err != nil {
			t.Fatal(err)
		}
		return rendered.String()
	}

	hosted := render(wikiui.Links{Source: func(key, locator string) string { return "/source/" + key }})
	for _, want := range []string{
		`<ol class="kb-sources"><li><span class="kb-source-entry"><span class="kb-source-num" aria-hidden="true">1</span><span class="kb-source-body"><button type="button" class="kb-cite-trigger" popovertarget=`,
		`>Annual &lt;report&gt;</button><ul class="kb-passages">`,
		`<span class="kb-passage-tag kb-cite-highlight" aria-hidden="true">a</span><button type="button" class="kb-cite-trigger" popovertarget=`,
		`>Note 10</button></span></li><li><span class="kb-passage-entry"><span class="kb-passage-tag" aria-hidden="true">b</span><button type="button" class="kb-cite-trigger" popovertarget=`,
		`>Note &lt;7&gt;</button></span></li><li><span class="kb-passage-entry"><span class="kb-passage-tag" aria-hidden="true">c</span><button type="button" class="kb-cite-trigger" popovertarget=`,
		`>Table 3</button></span></li></ul></span></span></li><li><span class="kb-source-entry"><span class="kb-source-num" aria-hidden="true">2</span><span class="kb-source-body"><button type="button" class="kb-cite-trigger" popovertarget=`,
		`>Other filing</button></span></span></li></ol>`,
		`class="kb-cite-trigger kb-cite-badge kb-cite-highlight"`,
		`title="Annual &lt;report&gt;, Note 10 · Highlighted passage" aria-label="Citation 1a (highlighted passage): Annual &lt;report&gt;, Note 10">1a</button>`,
		`title="Annual &lt;report&gt;, Note &lt;7&gt;" aria-label="Citation 1b: Annual &lt;report&gt;, Note &lt;7&gt;">1b</button>`,
		`title="Annual &lt;report&gt;, Table 3" aria-label="Citation 1c: Annual &lt;report&gt;, Table 3">1c</button>`,
		`title="Q2 10-Q, p. 2" aria-label="Citation 2: Q2 10-Q, p. 2">2</button>`,
		`<span class="kb-source-num kb-cite-highlight" aria-hidden="true">1a</span>`,
		`<span class="kb-source-num" aria-hidden="true">1b</span>`,
		`popover="auto" class="kb-popover"`,
		`<span class="kb-muted">In 2025, </span><mark>One customer was 14%.</mark><span class="kb-muted"> End.</span>`,
		`<a class="kb-popover-button kb-popover-button-primary" href="https://example.com/h/1" target="_blank" rel="noopener noreferrer">Open passage</a>`,
		`<a class="kb-popover-button" href="https://example.com/filing" target="_blank" rel="noopener noreferrer">Open document</a>`,
		`<a class="kb-popover-details" href="/source/filing/customers">Details</a>`,
		`<p class="kb-popover-locator">p. 2</p>`,
	} {
		if !strings.Contains(hosted, want) {
			t.Errorf("missing %q from %s", want, hosted)
		}
	}
	if strings.Count(hosted, `>Annual &lt;report&gt;</button>`) != 1 {
		t.Errorf("the document should be listed once in the sidebar: %s", hosted)
	}
	// Inline and sidebar triggers for the same passage share one popover card.
	if strings.Count(hosted, `<a class="kb-popover-details" href="/source/filing/customers">Details</a>`) != 1 {
		t.Errorf("passage popover should be deduplicated: %s", hosted)
	}
	visible := clipboardTemplates.ReplaceAllString(hosted, "")
	if strings.Contains(visible, `>filing/customers<`) || strings.Contains(visible, `>filing<`) {
		t.Errorf("popover header should not display raw internal source slugs: %s", hosted)
	}

	alone := render(wikiui.Links{})
	for _, want := range []string{
		`<a class="kb-popover-button kb-popover-button-primary" href="https://example.com/h/1" target="_blank" rel="noopener noreferrer">Open passage</a>`,
		`<a class="kb-popover-button kb-popover-button-primary" href="https://example.com/filing" target="_blank" rel="noopener noreferrer">Open document</a>`,
	} {
		if !strings.Contains(alone, want) {
			t.Errorf("without a host route, missing %q from %s", want, alone)
		}
	}
	if strings.Contains(alone, "javascript:") || strings.Contains(alone, "kb-popover-details") {
		t.Errorf("without a host route: %s", alone)
	}
}

func TestLinksHooksCustomizePageAndSourceRendering(t *testing.T) {
	page := wiki.PageView{
		Slug: "companies/acme", Title: "Acme", Kind: "company", Revision: 1,
		Body:    "See [[assets/field|North Field]] [@filing/customers].",
		Sources: []wiki.Source{{Key: "filing", Title: "Annual report", URI: "https://example.com/filing"}},
		Passages: []wiki.PassageRecord{
			{Key: "filing/customers", Source: "filing", Locator: "Note 10", Quote: "14%"},
		},
	}
	links := wikiui.Links{
		Page: func(slug, section string) string { return "/wiki/" + slug },
		PageAttrs: func(slug, section string) []g.Node {
			return []g.Node{g.Attr("hx-boost", "true"), g.Attr("hx-target", "#content")}
		},
		SourceNode: func(key, locator, label string) g.Node {
			return h.Button(h.Type("button"), g.Attr("hx-get", "/cite/"+key), g.Text(label))
		},
	}
	var rendered bytes.Buffer
	if err := wikiui.Page(page, links).Render(&rendered); err != nil {
		t.Fatal(err)
	}
	output := rendered.String()
	for _, want := range []string{
		`<a href="/wiki/assets/field" hx-boost="true" hx-target="#content">North Field</a>`,
		`<button type="button" hx-get="/cite/filing/customers">Annual report, Note 10</button>`,
		`<button type="button" hx-get="/cite/filing/customers">Note 10</button>`,
	} {
		if !strings.Contains(output, want) {
			t.Errorf("missing %q from %s", want, output)
		}
	}
	if strings.Contains(output, `class="kb-popovers"`) {
		t.Errorf("custom SourceNode should not render built-in popovers: %s", output)
	}
}

func TestThemeEmitsSafeCSSAndInlineStyle(t *testing.T) {
	theme := wikiui.DarkTheme()
	theme.Link = "#3b82f6"
	theme.Tint = "red; } body { display:none" // rejected

	rule := theme.CSS(".dark .kb-page")
	for _, want := range []string{
		".dark .kb-page {",
		"--kb-ink: #f4f4f5",
		"--kb-popover-bg: #222226",
		"--kb-backdrop: rgb(0 0 0 / .72)",
		"--kb-highlight: #f59e0b",
		"--kb-link: #3b82f6",
		"--kb-on-link: #09090b",
	} {
		if !strings.Contains(rule, want) {
			t.Errorf("CSS missing %q: %s", want, rule)
		}
	}
	if strings.Contains(rule, "display:none") {
		t.Errorf("unsafe CSS value leaked: %s", rule)
	}
	if bad := theme.CSS(".dark { color: red }"); bad != "" {
		t.Errorf("unsafe selector should produce empty rule, got %q", bad)
	}

	var rendered bytes.Buffer
	if err := h.Div(theme.Style()).Render(&rendered); err != nil {
		t.Fatal(err)
	}
	if got := rendered.String(); !strings.Contains(got, `style="--kb-ink: #f4f4f5;`) || !strings.Contains(got, `--kb-link: #3b82f6`) {
		t.Errorf("unexpected Style output: %s", got)
	}
}

func TestPageHeadingIDsAndTableOfContents(t *testing.T) {
	page := wiki.PageView{
		Slug: "companies/acme", Title: "Acme Foods", Kind: "company", Revision: 1,
		Body: "## Business and current position\n\nOverview.\n\n### Packaged Foods\n\nProducts.\n\n## Financials\n\nNumbers.\n\n## Notes\n\nFirst.\n\n## Notes\n\nSecond.\n",
	}
	render := func(options wikiui.PageOptions) string {
		t.Helper()
		var buf bytes.Buffer
		if err := wikiui.PageWithOptions(page, wikiui.Links{}, options).Render(&buf); err != nil {
			t.Fatal(err)
		}
		return buf.String()
	}

	if got, want := wikiui.HeadingID("## Business and current position"), "business-and-current-position"; got != want {
		t.Errorf("HeadingID = %q, want %q", got, want)
	}

	out := render(wikiui.PageOptions{})
	for _, want := range []string{
		`class="kb-page kb-page-with-sidebar"`,
		`<h2 id="business-and-current-position">Business and current position</h2>`,
		`<h3 id="packaged-foods">Packaged Foods</h3>`,
		`<h2 id="financials">Financials</h2>`,
		`<h2 id="notes">Notes</h2>`,
		`<h2 id="notes-1">Notes</h2>`,
		`<nav class="kb-panel kb-toc" aria-label="On this page">`,
		`<li><a href="#business-and-current-position">Business and current position</a></li>`,
		`<li class="kb-toc-sub"><a href="#packaged-foods">Packaged Foods</a></li>`,
		`<li><a href="#financials">Financials</a></li>`,
		`<li><a href="#notes-1">Notes</a></li>`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q from %s", want, out)
		}
	}

	hidden := render(wikiui.PageOptions{HideTOC: true})
	if strings.Contains(hidden, "kb-toc") || strings.Contains(hidden, "kb-page-with-sidebar") {
		t.Errorf("HideTOC should omit TOC sidebar: %s", hidden)
	}

	singleHeading := page
	singleHeading.Body = "## Only section\n\nBody."
	var singleBuf bytes.Buffer
	if err := wikiui.Page(singleHeading, wikiui.Links{}).Render(&singleBuf); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(singleBuf.String(), "kb-toc") {
		t.Errorf("single-heading page should not render TOC: %s", singleBuf.String())
	}
}

func TestPageBreadcrumbs(t *testing.T) {
	page := wiki.PageView{
		Slug: "topics/alex-example", Title: "Alex Example", Kind: "person", Revision: 1,
		Body: "CEO biography.",
	}
	var buf bytes.Buffer
	err := wikiui.PageWithOptions(page, wikiui.Links{}, wikiui.PageOptions{
		Heading:  wikiui.HeadingH2,
		Embedded: true,
		Breadcrumbs: []wikiui.Breadcrumb{
			{
				Label: "Acme Foods, Inc.",
				Href:  "/host/acme/wiki",
				Attrs: []g.Node{g.Attr("hx-boost", "true")},
			},
			{Label: "Unsafe", Href: "javascript:alert(1)"},
			{Label: "Alex Example"},
		},
	}).Render(&buf)
	if err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{
		`<nav class="kb-breadcrumbs" aria-label="Breadcrumb"><ol>`,
		`<li><a href="/host/acme/wiki" hx-boost="true">Acme Foods, Inc.</a></li>`,
		`<li><span>Unsafe</span></li>`,
		`<li><span aria-current="page">Alex Example</span></li>`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q from %s", want, out)
		}
	}
	if strings.Contains(out, "javascript:") {
		t.Errorf("unsafe breadcrumb href leaked: %s", out)
	}
}

func TestMissingPageRendersSuggestionsAndBackLink(t *testing.T) {
	errNotFound := &wiki.Error{
		Code:    wiki.CodeNotFound,
		Message: `no page has the slug "topics/missing"`,
		Details: map[string]any{"suggestions": []string{"topics/alex-example", "companies/acme-foods"}},
	}
	links := wikiui.Links{
		Page: func(slug, _ string) string { return "/host/acme/wiki?page=" + slug },
	}
	var buf bytes.Buffer
	err := wikiui.MissingPage("<bad>", links, wikiui.MissingPageOptions{
		Heading:   wikiui.HeadingH2,
		Err:       errNotFound,
		BackLabel: "Back to Acme Foods",
		BackHref:  "/host/acme/wiki",
		BackAttrs: []g.Node{g.Attr("hx-boost", "true")},
		Breadcrumbs: []wikiui.Breadcrumb{
			{Label: "Acme Foods, Inc.", Href: "/host/acme/wiki"},
			{Label: "Not found"},
		},
	}).Render(&buf)
	if err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{
		`<article class="kb-page kb-missing">`,
		`<nav class="kb-breadcrumbs"`,
		`<h2>Page not found</h2>`,
		`No wiki page exists at &#34;&lt;bad&gt;&#34;.`,
		`<a href="/host/acme/wiki?page=topics/alex-example">topics/alex-example</a>`,
		`<a href="/host/acme/wiki" hx-boost="true">Back to Acme Foods</a>`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q from %s", want, out)
		}
	}
}

func TestLinksResolveURLRewritesPopoverLinksSafely(t *testing.T) {
	page := wiki.PageView{
		Slug: "companies/acme", Title: "Acme", Kind: "company", Revision: 1,
		Body: "Fact [@filing/p1] and [@sec].",
		Sources: []wiki.Source{
			{Key: "filing", Title: "Form 10-K", URI: "https://viewer.example.com/documents/123"},
			{Key: "sec", Title: "SEC Filing", URI: "https://www.sec.gov/Archives/123.htm"},
		},
		Passages: []wiki.PassageRecord{
			{Key: "filing/p1", Source: "filing", Locator: "Item 1", Quote: "Text.", URI: "https://viewer.example.com/h/abc"},
		},
	}
	links := wikiui.Links{
		ResolveURL: func(raw string) string {
			if rest, ok := strings.CutPrefix(raw, "https://viewer.example.com"); ok {
				return rest
			}
			return raw
		},
	}
	var buf bytes.Buffer
	if err := wikiui.Page(page, links).Render(&buf); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{
		`href="/h/abc"`,
		`href="/documents/123"`,
		`href="https://www.sec.gov/Archives/123.htm"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q from %s", want, out)
		}
	}
	if strings.Contains(out, "https://viewer.example.com") {
		t.Errorf("expected viewer origin to be rewritten: %s", out)
	}

	// Unsafe rewritten URLs are still blocked.
	unsafeLinks := wikiui.Links{
		ResolveURL: func(string) string { return "javascript:alert(1)" },
	}
	buf.Reset()
	if err := wikiui.Page(page, unsafeLinks).Render(&buf); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), "javascript:") || strings.Contains(buf.String(), "kb-popover-button") {
		t.Errorf("unsafe ResolveURL output should be rejected: %s", buf.String())
	}
}

func TestPopoverDisplaysBadgeDateExcerptWithoutRawSlug(t *testing.T) {
	page := wiki.PageView{
		Slug: "companies/acme", Title: "Acme", Kind: "company", Revision: 1,
		Body: "Products [@acme-fy25, Item 1]. Call [@acme-q4-call].",
		Sources: []wiki.Source{
			{
				Key:      "acme-fy25",
				Title:    "Acme Foods FY2025 Form 10-K",
				URI:      "https://viewer.example.com/documents/123",
				Metadata: json.RawMessage(`{"type":"filing","form":"10-K","published_on":"2025-11-18","excerpt":"Acme sells packaged foods."}`),
			},
			{
				Key:      "acme-q4-call",
				Title:    "Acme Foods Q4 FY2026 earnings call",
				URI:      "https://viewer.example.com/transcripts/456",
				Metadata: json.RawMessage(`{"type":"issuer_transcript","published_on":"2026-11-18","summary":"Prepared remarks and Q&A on FY2027 margin outlook."}`),
			},
		},
	}
	var buf bytes.Buffer
	if err := wikiui.Page(page, wikiui.Links{}).Render(&buf); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{
		`<span class="kb-popover-badge">10-K</span>`,
		`<time class="kb-popover-date" datetime="2025-11-18">Nov 18, 2025</time>`,
		`<blockquote class="kb-popover-quote">Acme sells packaged foods.</blockquote>`,
		`<span class="kb-popover-badge">Issuer transcript</span>`,
		`<time class="kb-popover-date" datetime="2026-11-18">Nov 18, 2026</time>`,
		`<p class="kb-popover-summary">Prepared remarks and Q&amp;A on FY2027 margin outlook.</p>`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q from %s", want, out)
		}
	}
	visible := clipboardTemplates.ReplaceAllString(out, "")
	for _, unwanted := range []string{`>acme-fy25<`, `>acme-q4-call<`} {
		if strings.Contains(visible, unwanted) {
			t.Errorf("raw source slug %q should not appear in popover: %s", unwanted, out)
		}
	}
}

func TestSafeURLRejectsWhitespaceAndProtocolRelative(t *testing.T) {
	for _, bad := range []string{
		" javascript:alert(1)",
		"\tjavascript:alert(1)",
		" //evil.com/path",
		"//evil.com/path",
		"/\\evil.com/path",
		"https://example.com/path ",
	} {
		page := wiki.PageView{
			Slug: "companies/acme", Title: "Acme", Kind: "company", Revision: 1,
			Body:    "Fact [@src].",
			Sources: []wiki.Source{{Key: "src", Title: "Source", URI: bad}},
		}
		var buf bytes.Buffer
		err := wikiui.PageWithOptions(page, wikiui.Links{}, wikiui.PageOptions{
			Breadcrumbs: []wikiui.Breadcrumb{{Label: "Home", Href: bad}},
		}).Render(&buf)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(buf.String(), `href=`) {
			t.Errorf("unsafe URL %q was rendered as href: %s", bad, buf.String())
		}
	}
}

func TestPopoverDeterministicExcerptAndUTF8Badge(t *testing.T) {
	page := wiki.PageView{
		Slug: "companies/acme", Title: "Acme", Kind: "company", Revision: 1,
		Body: "Fact [@src, p. 34].",
		Sources: []wiki.Source{{
			Key:      "src",
			Title:    "Report",
			Metadata: json.RawMessage(`{"type":"étude_marché"}`),
		}},
		Passages: []wiki.PassageRecord{
			{Key: "src/first", Source: "src", Locator: "p. 34", Quote: "First quote."},
			{Key: "src/second", Source: "src", Locator: "p. 34", Quote: "Second quote."},
			{Key: "src/third", Source: "src", Locator: "p. 34", Quote: "Third quote."},
		},
	}
	for range 20 {
		var buf bytes.Buffer
		if err := wikiui.Page(page, wikiui.Links{}).Render(&buf); err != nil {
			t.Fatal(err)
		}
		out := buf.String()
		if !strings.Contains(out, `<span class="kb-popover-badge">Étude marché</span>`) {
			t.Fatalf("expected UTF-8 capitalized badge, got: %s", out)
		}
		if !strings.Contains(out, `<mark>First quote.</mark>`) {
			t.Fatalf("expected deterministic first passage quote, got: %s", out)
		}
	}
}

func TestPageDateUsesUTCByDefaultAndHonorsLocation(t *testing.T) {
	page := wiki.PageView{
		Slug: "companies/acme", Title: "Acme", Kind: "company", Revision: 1, CurrentRevision: 1,
		Body:              "Body.",
		RevisionCreatedAt: time.Date(2026, 11, 12, 2, 0, 0, 0, time.UTC),
	}
	var utcBuf bytes.Buffer
	if err := wikiui.Page(page, wikiui.Links{}).Render(&utcBuf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(utcBuf.String(), `datetime="2026-11-12T02:00:00Z">Nov 12, 2026</time>`) {
		t.Errorf("default UTC date: %s", utcBuf.String())
	}

	pst := time.FixedZone("PST", -8*3600)
	var pstBuf bytes.Buffer
	if err := wikiui.PageWithOptions(page, wikiui.Links{}, wikiui.PageOptions{Location: pst}).Render(&pstBuf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(pstBuf.String(), `datetime="2026-11-11T18:00:00-08:00">Nov 11, 2026</time>`) {
		t.Errorf("custom location date: %s", pstBuf.String())
	}
}
