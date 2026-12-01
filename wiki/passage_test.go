package wiki_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/mhpenta/wikidb/wiki"
)

const (
	filing        = "acme-10k-2025"
	concentration = "acme-10k-2025/customer-concentration"
	maturities    = "acme-10k-2025/debt-maturities"
	leases        = "acme-10k-2025/leases"
)

// One document, three passages in it, and a page and a relation that cite
// them, as one change. Two passages have links of their own and one has none.
// The page also cites the document directly, with and without a locator.
const citedPassages = `{
	"reason": "Cite the passages behind three claims in Acme's 2025 10-K",
	"operations": [
		{"put_source": {"key": "acme-10k-2025", "title": "Acme 2025 Form 10-K", "uri": "https://example.com/acme-10k"}},
		{"put_passage": {"key": "acme-10k-2025/customer-concentration", "source": "acme-10k-2025", "locator": "Note 10, Concentrations",
			"quote": "One customer accounted for 14% of revenue.", "prefix": "In 2025, ", "suffix": " No other customer exceeded 10%.",
			"external_ref": "highlight:4821", "version": "sha256:9f2c", "uri": "https://example.com/h/3px"}},
		{"put_passage": {"key": "acme-10k-2025/debt-maturities", "source": "acme-10k-2025", "locator": "Note 7, Debt",
			"quote": "The term loan matures in March 2029.", "uri": "https://example.com/h/3py"}},
		{"put_passage": {"key": "acme-10k-2025/leases", "source": "acme-10k-2025", "locator": "Note 8, p. 91", "external_ref": "highlight:4830"}},
		{"edit_page": {"page": "companies/acme", "expected_revision": 1, "edits": [{"append": {"text":
			"One customer is 14% of revenue [@acme-10k-2025/customer-concentration]. The term loan matures in 2029 [@acme-10k-2025/debt-maturities]. Leases run to 2031 [@acme-10k-2025/leases; @acme-10k-2025, Note 2]. See also [@acme-10k-2025]."}}]}},
		{"add_relation": {"type": "mentions", "from": "companies/acme", "to": "companies/borealis",
			"citations": [{"source": "acme-10k-2025/debt-maturities"}, {"source": "acme-10k-2025", "locator": "Note 10"}]}}
	]
}`

func (f *fixture) cited(key, locator string) wiki.CitedSource {
	f.t.Helper()
	cited, err := f.service.Source(f.ctx, research, key, locator)
	if err != nil {
		f.t.Fatalf("source %s: %v", key, err)
	}
	return cited
}

func (f *fixture) passage(key string) wiki.PassageRecord {
	f.t.Helper()
	cited := f.cited(key, "")
	if cited.Registered == nil {
		f.t.Fatalf("%s is not a passage: %+v", key, cited)
	}
	return *cited.Registered
}

func passageKeys(passages []wiki.PassageRecord) []string {
	keys := []string{}
	for _, passage := range passages {
		keys = append(keys, passage.Key)
	}
	return keys
}

func TestPassagesAreRegisteredAndCitedInOneChange(t *testing.T) {
	f := setup(t, wiki.Options{})
	result := f.apply(citedPassages)
	if !slices.Equal(result.Sources, []string{filing}) || !slices.Equal(result.Passages, []string{concentration, maturities, leases}) || len(result.Warnings) != 0 {
		t.Errorf("result: %+v", result)
	}
	written := []wiki.Citation{{Source: concentration}, {Source: maturities}, {Source: leases}, {Source: filing, Locator: "Note 2"}, {Source: filing}}
	if got := pageResult(t, result, "companies/acme").Citations; !slices.Equal(got, written) {
		t.Errorf("citations in the result: %+v", got)
	}
	if stored, err := f.store.Citations(f.ctx, f.page("companies/acme").ID, 2); err != nil || !slices.Equal(stored, written) {
		t.Errorf("citations as stored: %+v, %v", stored, err)
	}

	// The page lists the document once, however many of its passages it cites,
	// and each passage with the link that opens it.
	view := f.read(wiki.ReadRequest{Page: "companies/acme"})
	if len(view.Sources) != 1 || view.Sources[0].Key != filing || view.Sources[0].URI != "https://example.com/acme-10k" || view.SourcesTruncated {
		t.Errorf("sources of the page: %+v", view.Sources)
	}
	if !slices.Equal(passageKeys(view.Passages), []string{concentration, maturities, leases}) {
		t.Fatalf("passages of the page: %+v", view.Passages)
	}
	if first, second, third := view.Passages[0], view.Passages[1], view.Passages[2]; first.URI != "https://example.com/h/3px" || second.URI != "https://example.com/h/3py" || third.URI != "" ||
		first.Source != filing || first.Locator != "Note 10, Concentrations" {
		t.Errorf("passages of the page: %+v", view.Passages)
	}
	if len(view.Relations) != 1 || !slices.Equal(view.Relations[0].Citations, []wiki.Citation{{Source: maturities}, {Source: filing, Locator: "Note 10"}}) {
		t.Errorf("relations of the page: %+v", view.Relations)
	}

	// A passage read by its key comes with the document it is part of, so
	// there are two places to send a reader.
	cited := f.cited(concentration, "")
	want := wiki.PassageRecord{
		Key: concentration, Source: filing, Locator: "Note 10, Concentrations",
		Quote: "One customer accounted for 14% of revenue.", Prefix: "In 2025, ", Suffix: " No other customer exceeded 10%.",
		ExternalRef: "highlight:4821", Version: "sha256:9f2c", URI: "https://example.com/h/3px",
	}
	if cited.Key != filing || cited.Title != "Acme 2025 Form 10-K" || cited.URI != "https://example.com/acme-10k" || cited.Registered == nil || *cited.Registered != want || cited.Passage != nil {
		t.Errorf("a passage by key: %+v, registered %+v", cited, cited.Registered)
	}
	// The relation's citation leads to the other passage, and to another link.
	if other := f.passage(view.Relations[0].Citations[0].Source); other.URI != "https://example.com/h/3py" || other.Quote != "The term loan matures in March 2029." {
		t.Errorf("the passage a relation cites: %+v", other)
	}
	// A passage with no link still names its document, which has one.
	if bare := f.cited(leases, ""); bare.Registered.URI != "" || bare.URI != "https://example.com/acme-10k" || bare.Registered.Locator != "Note 8, p. 91" {
		t.Errorf("a passage with no link: %+v, registered %+v", bare, bare.Registered)
	}

	// Reading the document by key returns its source record.
	encoded, err := json.Marshal(f.cited(filing, "Note 2"))
	if err != nil || !sameJSON(encoded, `{"key": "acme-10k-2025", "title": "Acme 2025 Form 10-K", "uri": "https://example.com/acme-10k"}`) {
		t.Errorf("a document by key: %s, %v", encoded, err)
	}

	// Documents and passages are listed apart.
	sources, err := f.service.Sources(f.ctx, research, wiki.ListRequest{})
	if err != nil || len(sources.Items) != 1 || sources.Items[0].Key != filing {
		t.Errorf("sources: %+v, %v", sources, err)
	}
	if overview, err := f.service.Overview(f.ctx, research); err != nil || overview.Stats.Sources != 1 {
		t.Errorf("a passage is not counted as a source: %+v, %v", overview.Stats, err)
	}
	first, err := f.service.Passages(f.ctx, research, " "+filing+" ", wiki.ListRequest{Limit: 2})
	if err != nil || !slices.Equal(passageKeys(first.Items), []string{concentration, maturities}) || first.NextCursor == "" {
		t.Fatalf("passages of the document: %+v, %v", first, err)
	}
	rest, err := f.service.Passages(f.ctx, research, filing, wiki.ListRequest{Limit: 2, Cursor: first.NextCursor})
	if err != nil || !slices.Equal(passageKeys(rest.Items), []string{leases}) || rest.NextCursor != "" {
		t.Errorf("the rest of the passages: %+v, %v", rest, err)
	}
	_, err = f.service.Passages(f.ctx, research, concentration, wiki.ListRequest{})
	if refused := wantCode(t, err, wiki.CodeValidationFailed); !strings.Contains(refused.Message, `give "acme-10k-2025"`) {
		t.Errorf("passages of a passage: %v", refused)
	}
	_, err = f.service.Passages(f.ctx, research, "acme-10k-2024", wiki.ListRequest{})
	wantCode(t, err, wiki.CodeNotFound)

	// A source with no passages lists none, plainly.
	f.apply(`{"reason": "Register", "operations": [{"put_source": {"key": "borealis-ar-2025", "title": "Borealis 2025 annual report"}}]}`)
	if none, err := f.service.Passages(f.ctx, research, "borealis-ar-2025", wiki.ListRequest{}); err != nil || none.Items == nil || len(none.Items) != 0 {
		t.Errorf("a source with no passages: %+v, %v", none, err)
	}
}

func TestAPassageKeepsItsEvidence(t *testing.T) {
	f := setup(t, wiki.Options{})
	f.apply(citedPassages)
	before := f.passage(concentration)

	// Registering the same passage again is safe.
	same := f.apply(`{"reason": "Again", "operations": [
		{"put_passage": {"key": "acme-10k-2025/customer-concentration", "source": "acme-10k-2025", "locator": "Note 10, Concentrations",
			"quote": "One customer accounted for 14% of revenue.", "prefix": "In 2025, ", "suffix": " No other customer exceeded 10%.",
			"external_ref": "highlight:4821", "version": "sha256:9f2c", "uri": "https://example.com/h/3px"}}]}`)
	if !slices.Equal(same.Passages, []string{concentration}) || len(same.Warnings) != 0 || f.passage(concentration) != before {
		t.Errorf("the same passage again: %+v, now %+v", same, f.passage(concentration))
	}
	// So is giving less: what is left out is kept.
	f.apply(`{"reason": "Again, briefly", "operations": [
		{"put_passage": {"key": "acme-10k-2025/customer-concentration", "source": "acme-10k-2025", "locator": "Note 10, Concentrations", "external_ref": "highlight:4821"}}]}`)
	if f.passage(concentration) != before {
		t.Errorf("a put with less changed the passage: %+v", f.passage(concentration))
	}

	// What was left empty can be filled in, once.
	filled := f.apply(`{"reason": "Add what was missing", "operations": [
		{"put_passage": {"key": "acme-10k-2025/leases", "source": "acme-10k-2025", "locator": "Note 8, p. 91",
			"quote": "The leases expire in 2031.", "prefix": "Our ", "suffix": " Renewal", "version": "sha256:77aa", "uri": "https://example.com/h/3pz"}}]}`)
	want := wiki.PassageRecord{
		Key: leases, Source: filing, Locator: "Note 8, p. 91", Quote: "The leases expire in 2031.", Prefix: "Our ", Suffix: " Renewal",
		ExternalRef: "highlight:4830", Version: "sha256:77aa", URI: "https://example.com/h/3pz",
	}
	if got := f.passage(leases); got != want || len(filled.Warnings) != 0 {
		t.Errorf("a passage filled in: %+v, warnings %+v", got, filled.Warnings)
	}

	// A key cannot come to name other evidence. Each refusal says which part
	// differs and shows what is stored, and takes its whole change with it.
	f.apply(`{"reason": "Another filing", "operations": [{"put_source": {"key": "acme-10k-2024", "title": "Acme 2024 Form 10-K"}}]}`)
	for field, passage := range map[string]string{
		"quote":        `"source": "acme-10k-2025", "quote": "One customer accounted for 41% of revenue."`,
		"prefix":       `"source": "acme-10k-2025", "quote": "One customer accounted for 14% of revenue.", "prefix": "In 2024, "`,
		"suffix":       `"source": "acme-10k-2025", "quote": "One customer accounted for 14% of revenue.", "suffix": " Two others"`,
		"external_ref": `"source": "acme-10k-2025", "external_ref": "highlight:9999"`,
		"version":      `"source": "acme-10k-2025", "external_ref": "highlight:4821", "version": "sha256:0000"`,
		"source":       `"source": "acme-10k-2024", "external_ref": "highlight:4821"`,
	} {
		refused := f.refuse(wiki.CodeSourceMismatch, fmt.Sprintf(`{"reason": "Rebind", "operations": [
			{"put_source": {"key": "left-behind", "title": "Must not be written"}},
			{"put_passage": {"key": "acme-10k-2025/customer-concentration", "locator": "Note 10, Concentrations", %s}}]}`, passage))
		stored, _ := refused.Details["stored"].(wiki.PassageRecord)
		if fields, _ := refused.Details["fields"].([]string); !slices.Equal(fields, []string{field}) || stored != before ||
			refused.Details["passage"] != concentration || !strings.Contains(refused.Message, "new key") {
			t.Errorf("%s: %+v", field, refused)
		}
	}
	if _, err := f.service.Source(f.ctx, research, "left-behind", ""); !wiki.HasCode(err, wiki.CodeNotFound) {
		t.Errorf("a refused change left a source behind: %v", err)
	}
	if f.passage(concentration) != before {
		t.Errorf("a refused put changed the passage: %+v", f.passage(concentration))
	}

	// A key names a source or a passage, never both, in the wiki or in one change.
	for name, operations := range map[string]string{
		"a passage with a source's key": `{"put_passage": {"key": "acme-10k-2024", "source": "acme-10k-2025", "locator": "p. 1", "quote": "x"}}`,
		"a source with a passage's key": `{"put_source": {"key": "acme-10k-2025/leases", "title": "Leases"}}`,
		"a source then a passage": `{"put_source": {"key": "new-key", "title": "New"}},
			{"put_passage": {"key": "new-key", "source": "acme-10k-2025", "locator": "p. 1", "quote": "x"}}`,
		"a passage then a source": `{"put_passage": {"key": "new-key", "source": "acme-10k-2025", "locator": "p. 1", "quote": "x"}},
			{"put_source": {"key": "new-key", "title": "New"}}`,
	} {
		refused := f.refuse(wiki.CodeSourceMismatch, `{"reason": "Reuse a key", "operations": [`+operations+`]}`)
		if !strings.Contains(refused.Message, "key of its own") || refused.Details["stored"] == nil {
			t.Errorf("%s: %+v", name, refused)
		}
	}
	if _, err := f.service.Source(f.ctx, research, "new-key", ""); !wiki.HasCode(err, wiki.CodeNotFound) {
		t.Errorf("a refused change registered a key: %v", err)
	}

	// The locator only helps a reader, so it can be corrected. A link is not
	// changed by putting the passage again, however: that takes a repair.
	corrected := f.apply(`{"reason": "Fix the locator", "operations": [
		{"put_passage": {"key": "acme-10k-2025/customer-concentration", "source": "acme-10k-2025", "locator": "  Note 10,\n p. 87 ",
			"external_ref": "highlight:4821", "uri": "https://example.com/h/other"}}]}`)
	after := before
	after.Locator = "Note 10, p. 87"
	if got := f.passage(concentration); got != after || !slices.Equal(codes(corrected.Warnings), []string{"passage_updated", "passage_uri_kept"}) {
		t.Errorf("a corrected locator: %+v, warnings %+v", got, corrected.Warnings)
	}
	if !strings.Contains(corrected.Warnings[1].Message, "set_passage_uri") || !strings.Contains(corrected.Warnings[1].Message, "https://example.com/h/3px") {
		t.Errorf("the warning should say how to repair a link: %+v", corrected.Warnings[1])
	}

	// None of this touched the page that cites the passages.
	if page := f.page("companies/acme"); page.Revision != 2 {
		t.Errorf("the page is at revision %d", page.Revision)
	}
}

func TestALinkIsRepairedOnceForEveryCitation(t *testing.T) {
	f := setup(t, wiki.Options{})
	f.apply(citedPassages)
	f.apply(`{"reason": "Cite it elsewhere too", "operations": [
		{"edit_page": {"page": "companies/borealis", "expected_revision": 1, "edits": [{"append": {"text": "Acme depends on one customer [@acme-10k-2025/customer-concentration]."}}]}}]}`)
	evidence := f.passage(concentration)
	seq := f.seq()

	repaired := f.apply(`{"reason": "The viewer moved its highlight links", "idempotency_key": "repair-1", "operations": [
		{"set_passage_uri": {"passage": " acme-10k-2025/customer-concentration ", "uri": " https://viewer.example.com/highlights/4821 "}}]}`)
	link := wiki.PassageURIChange{Passage: concentration, From: "https://example.com/h/3px", To: "https://viewer.example.com/highlights/4821"}
	if !slices.Equal(repaired.PassageURIs, []wiki.PassageURIChange{link}) || len(repaired.Pages) != 0 || len(repaired.Passages) != 0 || len(repaired.Warnings) != 0 {
		t.Errorf("result: %+v", repaired)
	}

	// Every citation follows, in the current revisions and in the old ones,
	// through pages, relations and the source itself. No page was revised.
	evidence.URI = link.To
	for _, read := range []wiki.ReadRequest{{Page: "companies/acme"}, {Page: "companies/acme", Revision: 2}, {Page: "companies/borealis"}} {
		view := f.read(read)
		if len(view.Passages) == 0 || view.Passages[0] != evidence {
			t.Errorf("%+v: passages %+v", read, view.Passages)
		}
	}
	if got := f.passage(concentration); got != evidence {
		t.Errorf("the passage after a repair: %+v", got)
	}
	if other := f.passage(maturities); other.URI != "https://example.com/h/3py" {
		t.Errorf("another passage's link moved: %+v", other)
	}
	for slug, revision := range map[string]int{"companies/acme": 2, "companies/borealis": 2} {
		history, err := f.service.History(f.ctx, research, slug, wiki.ListRequest{})
		if err != nil || f.page(slug).Revision != revision || len(history.Items) != revision {
			t.Errorf("%s was revised by a link repair: %+v, %v", slug, history.Items, err)
		}
	}

	// The repair is in the change feed, with who made it, why, and both links.
	feed, err := f.service.Changes(f.ctx, research, seq, 10)
	if err != nil || len(feed.Changes) != 1 {
		t.Fatalf("feed: %+v, %v", feed, err)
	}
	if record := feed.Changes[0]; record.Actor != "marc" || record.Reason != "The viewer moved its highlight links" || !slices.Equal(record.PassageURIs, []wiki.PassageURIChange{link}) {
		t.Errorf("the repair as recorded: %+v", record)
	}
	// A retry writes nothing more.
	again := f.apply(`{"reason": "The viewer moved its highlight links", "idempotency_key": "repair-1", "operations": [
		{"set_passage_uri": {"passage": " acme-10k-2025/customer-concentration ", "uri": " https://viewer.example.com/highlights/4821 "}}]}`)
	if !again.Replayed || f.seq() != seq+1 {
		t.Errorf("a retried repair: %+v, seq %d", again, f.seq())
	}

	// A dry run shows the repair and makes none.
	rehearsed := f.apply(`{"reason": "Try", "dry_run": true, "operations": [
		{"set_passage_uri": {"passage": "acme-10k-2025/debt-maturities", "uri": "https://viewer.example.com/highlights/4822"}}]}`)
	if !rehearsed.DryRun || len(rehearsed.PassageURIs) != 1 || rehearsed.PassageURIs[0].From != "https://example.com/h/3py" || f.passage(maturities).URI != "https://example.com/h/3py" || f.seq() != seq+1 {
		t.Errorf("a dry run of a repair: %+v", rehearsed)
	}

	// A link can be removed. Readers are then sent to the document.
	removed := f.apply(`{"reason": "The link is dead", "operations": [{"set_passage_uri": {"passage": "acme-10k-2025/customer-concentration", "remove": true}}]}`)
	if got := f.cited(concentration, ""); got.Registered.URI != "" || got.URI != "https://example.com/acme-10k" || got.Registered.Quote != evidence.Quote ||
		!slices.Equal(removed.PassageURIs, []wiki.PassageURIChange{{Passage: concentration, From: link.To}}) {
		t.Errorf("a removed link: %+v, result %+v", got.Registered, removed)
	}

	for name, refusal := range map[string]struct {
		code       wiki.Code
		operations string
		says       string
	}{
		"nothing to remove": {wiki.CodeValidationFailed, `{"set_passage_uri": {"passage": "acme-10k-2025/customer-concentration", "remove": true}}`, "no link to remove"},
		"no uri given":      {wiki.CodeValidationFailed, `{"set_passage_uri": {"passage": "acme-10k-2025/debt-maturities"}}`, "or remove set to true"},
		"an empty uri":      {wiki.CodeValidationFailed, `{"set_passage_uri": {"passage": "acme-10k-2025/debt-maturities", "uri": " "}}`, "or remove set to true"},
		"both":              {wiki.CodeValidationFailed, `{"set_passage_uri": {"passage": "acme-10k-2025/debt-maturities", "uri": "https://example.com/x", "remove": true}}`, "not both"},
		"the same link":     {wiki.CodeValidationFailed, `{"set_passage_uri": {"passage": "acme-10k-2025/debt-maturities", "uri": "https://example.com/h/3py"}}`, "already opens at"},
		"no passage named":  {wiki.CodeValidationFailed, `{"set_passage_uri": {"passage": " ", "uri": "https://example.com/x"}}`, "needs the key"},
		"a source":          {wiki.CodeValidationFailed, `{"set_passage_uri": {"passage": "acme-10k-2025", "uri": "https://example.com/x"}}`, "is a source, not a passage"},
		"an unknown key":    {wiki.CodeNotFound, `{"set_passage_uri": {"passage": "acme-10k-2025/debt-maturity", "uri": "https://example.com/x"}}`, "acme-10k-2025/debt-maturities"},
		"twice": {wiki.CodeValidationFailed, `{"set_passage_uri": {"passage": "acme-10k-2025/debt-maturities", "uri": "https://example.com/x"}},
			{"set_passage_uri": {"passage": "acme-10k-2025/debt-maturities", "uri": "https://example.com/y"}}`, "set twice"},
		"put then repaired": {wiki.CodeValidationFailed, `{"put_passage": {"key": "acme-10k-2025/debt-maturities", "source": "acme-10k-2025", "locator": "Note 7, Debt", "quote": "The term loan matures in March 2029."}},
			{"set_passage_uri": {"passage": "acme-10k-2025/debt-maturities", "uri": "https://example.com/x"}}`, "Give its uri there"},
		"repaired then put": {wiki.CodeValidationFailed, `{"set_passage_uri": {"passage": "acme-10k-2025/debt-maturities", "uri": "https://example.com/x"}},
			{"put_passage": {"key": "acme-10k-2025/debt-maturities", "source": "acme-10k-2025", "locator": "Note 7, Debt", "quote": "The term loan matures in March 2029."}}`, "set earlier in this change"},
	} {
		refused := f.refuse(refusal.code, `{"reason": "Repair", "operations": [`+refusal.operations+`]}`)
		if !strings.Contains(refused.Message, refusal.says) {
			t.Errorf("%s: %v", name, refused)
		}
	}
	if f.passage(maturities).URI != "https://example.com/h/3py" {
		t.Errorf("a refused repair changed the link: %+v", f.passage(maturities))
	}
}

func TestPassagesAreChecked(t *testing.T) {
	f := setup(t, wiki.Options{})
	f.apply(citedPassages)
	seq := f.seq()
	for name, refusal := range map[string]struct {
		code       wiki.Code
		operations string
		says       string
	}{
		"no locator":         {wiki.CodeValidationFailed, `{"put_passage": {"key": "acme-10k-2025/x", "source": "acme-10k-2025", "locator": " ", "quote": "x"}}`, "needs a locator"},
		"nothing to find it": {wiki.CodeValidationFailed, `{"put_passage": {"key": "acme-10k-2025/x", "source": "acme-10k-2025", "locator": "p. 1", "quote": "  "}}`, "exact words"},
		"context alone":      {wiki.CodeValidationFailed, `{"put_passage": {"key": "acme-10k-2025/x", "source": "acme-10k-2025", "locator": "p. 1", "external_ref": "h:1", "prefix": "Before "}}`, "no quote"},
		"a bad key":          {wiki.CodeValidationFailed, `{"put_passage": {"key": "acme 10k/x", "source": "acme-10k-2025", "locator": "p. 1", "quote": "x"}}`, "cannot be a passage key"},
		"no source":          {wiki.CodeValidationFailed, `{"put_passage": {"key": "acme-10k-2025/x", "source": " ", "locator": "p. 1", "quote": "x"}}`, "needs the key of the source"},
		"an unknown source":  {wiki.CodeUnknownSource, `{"put_passage": {"key": "acme-10k-2024/x", "source": "acme-10k-2024", "locator": "p. 1", "quote": "x"}}`, "Register the source with put_source"},
		"a passage of a passage": {wiki.CodeValidationFailed, `{"put_passage": {"key": "acme-10k-2025/leases/first", "source": "acme-10k-2025/leases", "locator": "p. 1", "quote": "x"}}`,
			`give "acme-10k-2025" as the source`},
		"a passage of a passage put in the change": {wiki.CodeValidationFailed, `{"put_passage": {"key": "acme-10k-2025/x", "source": "acme-10k-2025", "locator": "p. 1", "quote": "x"}},
			{"put_passage": {"key": "acme-10k-2025/x/y", "source": "acme-10k-2025/x", "locator": "p. 1", "quote": "y"}}`, `give "acme-10k-2025" as the source`},
		"put twice": {wiki.CodeValidationFailed, `{"put_passage": {"key": "acme-10k-2025/x", "source": "acme-10k-2025", "locator": "p. 1", "quote": "x"}},
			{"put_passage": {"key": "acme-10k-2025/x", "source": "acme-10k-2025", "locator": "p. 1", "quote": "x"}}`, "put twice"},
		"a long quote": {wiki.CodeLimitExceeded, `{"put_passage": {"key": "acme-10k-2025/x", "source": "acme-10k-2025", "locator": "p. 1", "quote": "` + strings.Repeat("word ", 1000) + `"}}`, "the quote of a passage"},
		"a long uri":   {wiki.CodeLimitExceeded, `{"set_passage_uri": {"passage": "acme-10k-2025/leases", "uri": "https://example.com/` + strings.Repeat("a", 2100) + `"}}`, "the uri of a passage"},
		"cited before it is put": {wiki.CodeUnknownSource, `{"edit_page": {"page": "companies/borealis", "expected_revision": 1, "edits": [{"append": {"text": "See [@acme-10k-2025/late]."}}]}},
			{"put_passage": {"key": "acme-10k-2025/late", "source": "acme-10k-2025", "locator": "p. 1", "quote": "x"}}`, "put_passage earlier"},
	} {
		refused := f.refuse(refusal.code, `{"reason": "Check", "operations": [`+refusal.operations+`]}`)
		if !strings.Contains(refused.Message, refusal.says) {
			t.Errorf("%s: %v", name, refused)
		}
	}

	// A misspelled passage key is answered with the ones the source has.
	refused := f.refuse(wiki.CodeUnknownSource, `{"reason": "Cite", "operations": [
		{"edit_page": {"page": "companies/borealis", "expected_revision": 1, "edits": [{"append": {"text": "See [@acme-10k-2025/customer-concentratio]."}}]}}]}`)
	if near, _ := refused.Details["closest"].([]string); !slices.Contains(near, concentration) {
		t.Errorf("suggestions: %+v", refused.Details)
	}
	refused = f.refuse(wiki.CodeUnknownSource, `{"reason": "Relate", "operations": [
		{"add_relation": {"type": "mentions", "from": "companies/borealis", "to": "companies/acme", "citations": [{"source": "acme-10k-2025/debt"}]}}]}`)
	if near, _ := refused.Details["closest"].([]string); !slices.Contains(near, maturities) {
		t.Errorf("suggestions for a relation: %+v", refused.Details)
	}
	_, err := f.service.Source(f.ctx, research, "acme-10k-2025/lease", "")
	if missing := wantCode(t, err, wiki.CodeNotFound); !strings.Contains(missing.Message, leases) {
		t.Errorf("a misspelled key on a read: %v", missing)
	}
	if f.seq() != seq {
		t.Error("a refused change was written")
	}
}

func TestDryRunAndFailureLeaveNoPassages(t *testing.T) {
	f := setup(t, wiki.Options{})
	seq := f.seq()
	absent := func(when string) {
		t.Helper()
		for _, key := range []string{filing, concentration, maturities, leases} {
			if _, err := f.service.Source(f.ctx, research, key, ""); !wiki.HasCode(err, wiki.CodeNotFound) {
				t.Errorf("%s: %s is registered: %v", when, key, err)
			}
		}
		if listed, err := f.service.Sources(f.ctx, research, wiki.ListRequest{}); err != nil || len(listed.Items) != 0 {
			t.Errorf("%s: sources %+v, %v", when, listed, err)
		}
		if f.seq() != seq || f.page("companies/acme").Revision != 1 || len(f.relations("companies/acme", true)) != 0 {
			t.Errorf("%s: the wiki changed", when)
		}
	}

	rehearsal := change(t, citedPassages)
	rehearsal.DryRun = true
	result, err := f.service.Apply(f.ctx, research, rehearsal)
	if err != nil || !result.DryRun || !slices.Equal(result.Passages, []string{concentration, maturities, leases}) || !slices.Equal(result.Sources, []string{filing}) {
		t.Errorf("a dry run: %+v, %v", result, err)
	}
	absent("after a dry run")

	// The last operation fails, after the source, its passages and the page
	// that cites them were all worked out.
	failing := change(t, citedPassages)
	failing.Operations = append(failing.Operations, wiki.Operation{ArchivePage: &wiki.ArchivePage{Page: "companies/nowhere"}})
	_, err = f.service.Apply(f.ctx, research, failing)
	wantCode(t, err, wiki.CodeNotFound)
	absent("after a failed change")

	// The keys are still free.
	f.apply(citedPassages)
	if f.passage(concentration).URI != "https://example.com/h/3px" {
		t.Error("the change did not apply afterwards")
	}
}

// A writer that commits between another's planning and its commit cannot make
// the second one break a rule. The store checks again.
func TestPassageRulesHoldAtCommit(t *testing.T) {
	type race struct {
		name    string
		rival   string
		change  string
		code    wiki.Code
		says    string
		outcome func(t *testing.T, f *fixture)
	}
	for _, r := range []race{
		{
			name:   "the key is given other evidence",
			rival:  `{"put_passage": {"key": "acme-10k-2025/capex", "source": "acme-10k-2025", "locator": "p. 40", "quote": "Capital spending was $210 million."}}`,
			change: `{"put_passage": {"key": "acme-10k-2025/capex", "source": "acme-10k-2025", "locator": "p. 40", "quote": "Capital spending was $120 million."}}`,
			code:   wiki.CodeSourceMismatch, says: "quote",
			outcome: func(t *testing.T, f *fixture) {
				if got := f.passage("acme-10k-2025/capex"); got.Quote != "Capital spending was $210 million." {
					t.Errorf("the passage: %+v", got)
				}
			},
		},
		{
			name:   "the key becomes a source",
			rival:  `{"put_source": {"key": "acme-10k-2025/capex", "title": "A source after all"}}`,
			change: `{"put_passage": {"key": "acme-10k-2025/capex", "source": "acme-10k-2025", "locator": "p. 40", "quote": "Capital spending was $120 million."}}`,
			code:   wiki.CodeSourceMismatch, says: "names a source",
			outcome: func(t *testing.T, f *fixture) {
				if got := f.cited("acme-10k-2025/capex", ""); got.Registered != nil || got.Title != "A source after all" {
					t.Errorf("the key: %+v", got)
				}
			},
		},
		{
			name:   "the key becomes a passage",
			rival:  `{"put_passage": {"key": "acme-capex", "source": "acme-10k-2025", "locator": "p. 40", "quote": "Capital spending was $210 million."}}`,
			change: `{"put_source": {"key": "acme-capex", "title": "A source after all"}}`,
			code:   wiki.CodeSourceMismatch, says: "names a passage",
			outcome: func(t *testing.T, f *fixture) {
				if got := f.passage("acme-capex"); got.Source != filing {
					t.Errorf("the key: %+v", got)
				}
			},
		},
		{
			name:   "the link is repaired by someone else",
			rival:  `{"set_passage_uri": {"passage": "acme-10k-2025/debt-maturities", "uri": "https://example.com/theirs"}}`,
			change: `{"set_passage_uri": {"passage": "acme-10k-2025/debt-maturities", "uri": "https://example.com/mine"}}`,
			code:   wiki.CodeConflict, says: "https://example.com/theirs",
			outcome: func(t *testing.T, f *fixture) {
				if got := f.passage(maturities); got.URI != "https://example.com/theirs" {
					t.Errorf("the link: %+v", got)
				}
			},
		},
	} {
		t.Run(r.name, func(t *testing.T) {
			f := setup(t, wiki.Options{})
			f.apply(citedPassages)
			racer := &racing{Store: f.db, before: func() {
				f.apply(`{"reason": "Get there first", "operations": [` + r.rival + `]}`)
			}}
			// The losing change also creates a page, which must not survive it.
			_, err := f.serve(racer, wiki.Options{}).Apply(f.ctx, research, change(t, `{"reason": "Arrive second", "operations": [
				{"create_page": {"slug": "assets/plant", "kind": "asset", "title": "Plant"}}, `+r.change+`]}`))
			if refused := wantCode(t, err, r.code); !strings.Contains(refused.Message, r.says) {
				t.Errorf("refusal: %v", refused)
			}
			if racer.before != nil {
				t.Fatal("the rival never ran")
			}
			if _, err := f.store.PageBySlug(f.ctx, "assets/plant"); !wiki.HasCode(err, wiki.CodeNotFound) {
				t.Errorf("the losing change left a page: %v", err)
			}
			r.outcome(t, f)
		})
	}
}

func TestResolverIsAskedAboutAPassageInItsSource(t *testing.T) {
	resolver := &vault{}
	f := setup(t, wiki.Options{Resolver: resolver})
	f.apply(citedPassages)
	// Each citation is resolved in the document, at the passage's own locator
	// unless the citation gives one. The relation's first citation repeats one
	// the page already made, and is not asked about twice.
	want := []string{
		"acme-10k-2025 Note 10, Concentrations", "acme-10k-2025 Note 7, Debt", "acme-10k-2025 Note 8, p. 91",
		"acme-10k-2025 Note 2", "acme-10k-2025 ", "acme-10k-2025 Note 10",
	}
	if !slices.Equal(resolver.asked, want) {
		t.Errorf("asked: %q", resolver.asked)
	}

	resolver.asked = nil
	cited := f.cited(maturities, "")
	if cited.Passage == nil || cited.Passage.Text != "..." || cited.Registered == nil || cited.Key != filing {
		t.Errorf("a passage with a resolver: %+v", cited)
	}
	f.cited(maturities, " table  2 ")
	if !slices.Equal(resolver.asked, []string{"acme-10k-2025 Note 7, Debt", "acme-10k-2025 table 2"}) {
		t.Errorf("asked on reads: %q", resolver.asked)
	}

	// The host can refuse a passage as it can refuse any citation.
	refused := f.refuse(wiki.CodeNotFound, `{"reason": "Cite past the end", "operations": [
		{"put_passage": {"key": "acme-10k-2025/appendix", "source": "acme-10k-2025", "locator": "p. 999", "quote": "x"}},
		{"edit_page": {"page": "companies/borealis", "expected_revision": 1, "edits": [{"append": {"text": "See [@acme-10k-2025/appendix]."}}]}}]}`)
	if !strings.Contains(refused.Message, "[@acme-10k-2025/appendix]") || !strings.Contains(refused.Message, "80 pages") {
		t.Errorf("refusal: %v", refused)
	}
	if _, err := f.service.Source(f.ctx, research, "acme-10k-2025/appendix", ""); !wiki.HasCode(err, wiki.CodeNotFound) {
		t.Errorf("a refused citation left its passage registered: %v", err)
	}
}

func TestAPageListsOnlySoManyPassages(t *testing.T) {
	f := setup(t, wiki.Options{})
	operations := []wiki.Operation{{PutSource: &wiki.PutSource{Source: wiki.Source{Key: filing, Title: "Acme 2025 Form 10-K"}}}}
	var body strings.Builder
	for i := range 51 {
		key := fmt.Sprintf("%s/p%02d", filing, i)
		operations = append(operations, wiki.Operation{PutPassage: &wiki.PutPassage{PassageRecord: wiki.PassageRecord{
			Key: key, Source: filing, Locator: fmt.Sprintf("p. %d", i), Quote: fmt.Sprintf("Sentence %d.", i),
		}}})
		fmt.Fprintf(&body, "Claim %d [@%s].\n\n", i, key)
	}
	operations = append(operations, wiki.Operation{CreatePage: &wiki.CreatePage{Slug: "assets/plant", Kind: "asset", Content: wiki.Content{Title: "Plant", Body: body.String()}}})
	if _, err := f.service.Apply(f.ctx, research, wiki.Change{Reason: "Cite a great deal", Operations: operations}); err != nil {
		t.Fatal(err)
	}
	view := f.read(wiki.ReadRequest{Page: "assets/plant", Full: true})
	if len(view.Passages) != 50 || len(view.Sources) != 1 || !view.SourcesTruncated || view.Passages[49].Key != filing+"/p49" {
		t.Errorf("%d passages, %d sources, truncated %t", len(view.Passages), len(view.Sources), view.SourcesTruncated)
	}
}

func TestPassagesAskForPermission(t *testing.T) {
	f := setup(t, wiki.Options{})
	f.apply(citedPassages)
	readOnly := f.serve(f.db, wiki.Options{Authorizer: wiki.AuthorizerFunc(func(_ context.Context, _ wiki.Principal, _ wiki.Wiki, permission wiki.Permission) error {
		if permission == wiki.PermissionRead {
			return nil
		}
		return &wiki.Error{Code: wiki.CodeForbidden, Message: "this caller can only read"}
	})})
	for _, operation := range []string{
		`{"put_passage": {"key": "acme-10k-2025/x", "source": "acme-10k-2025", "locator": "p. 1", "quote": "x"}}`,
		`{"set_passage_uri": {"passage": "acme-10k-2025/leases", "uri": "https://example.com/x"}}`,
	} {
		_, err := readOnly.Apply(f.ctx, research, change(t, `{"reason": "Try", "operations": [`+operation+`]}`))
		wantCode(t, err, wiki.CodeForbidden)
	}
	if listed, err := readOnly.Passages(f.ctx, research, filing, wiki.ListRequest{}); err != nil || len(listed.Items) != 3 {
		t.Errorf("a reader lists passages: %+v, %v", listed, err)
	}
	if _, err := f.service.Passages(context.Background(), research, filing, wiki.ListRequest{}); !wiki.HasCode(err, wiki.CodeUnauthenticated) {
		t.Errorf("with no caller: %v", err)
	}
}

func TestMultiFieldValidationReturnsSingleWikiError(t *testing.T) {
	f := setup(t, wiki.Options{})
	_, err := f.service.Apply(f.ctx, research, wiki.Change{
		Reason: "Register invalid source",
		Operations: []wiki.Operation{{PutSource: &wiki.PutSource{Source: wiki.Source{
			Key:   "bad-src",
			Title: "bad\x00title",
			URI:   "bad\x00uri",
		}}}},
	})
	coded, ok := err.(*wiki.Error)
	if !ok {
		t.Fatalf("expected direct *wiki.Error, got %T: %v", err, err)
	}
	if coded.Code != wiki.CodeValidationFailed {
		t.Fatalf("expected validation_failed, got %s: %v", coded.Code, coded)
	}
}
