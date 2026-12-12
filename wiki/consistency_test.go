package wiki_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/mhpenta/wikidb/wiki"
)

// Interleave a commit after the immutable revision load and before any
// graph query.
type duringRead struct {
	wiki.Store
	afterRevision func()
}

func (s duringRead) InWiki(id wiki.WikiID) wiki.WikiStore {
	return readInterleaving{s.Store.InWiki(id), s.afterRevision}
}

type readInterleaving struct {
	wiki.WikiStore
	afterRevision func()
}

func (s readInterleaving) Revision(ctx context.Context, id wiki.PageID, n int) (wiki.Revision, error) {
	r, err := s.WikiStore.Revision(ctx, id, n)
	if err == nil {
		s.afterRevision()
	}
	return r, err
}

func TestPageReadRetriesWholeGraph(t *testing.T) {
	f := setup(t, wiki.Options{})
	reads := 0
	s := f.serve(duringRead{f.db, func() {
		reads++
		if reads == 1 {
			f.apply(`{"reason":"Rewrite graph","operations":[
				{"edit_page":{"page":"companies/acme","expected_revision":1,"edits":[{"set_body":"See [[not-yet]]."}]}},
				{"edit_page":{"page":"companies/borealis","expected_revision":1,"edits":[{"set_body":"No link."}]}},
				{"add_relation":{"type":"mentions","from":"companies/acme","to":"companies/borealis"}}]}`)
		}
	}}, wiki.Options{})
	view, err := s.Read(f.ctx, research, wiki.ReadRequest{Page: "companies/acme"})
	if err != nil || reads != 2 || view.Revision != 2 || view.Body != "See [[not-yet]]." || !slices.Equal(view.WantedLinks, []string{"not-yet"}) ||
		len(view.Relations) != 1 || view.BacklinkCount != 0 || len(view.Backlinks) != 0 {
		t.Fatalf("mixed read after %d attempts: %+v %v", reads, view, err)
	}

	// A sustained sequence of vocabulary writes cannot leak a partial view.
	s = f.serve(duringRead{f.db, func() {
		if err := f.service.DefineRelationType(f.ctx, research, wiki.RelationType{Name: "mentions"}); err != nil {
			t.Fatal(err)
		}
	}}, wiki.Options{})
	view, err = s.Read(f.ctx, research, wiki.ReadRequest{Page: "companies/acme"})
	wantCode(t, err, wiki.CodeConflict)
	if view.Body != "" {
		t.Fatal("returned a partial view")
	}
}

func TestArchiveWarningsUseFinalGraph(t *testing.T) {
	f := setup(t, wiki.Options{})
	const archive = `{"archive_page":{"page":"companies/acme"}}`
	check := func(want string, ops ...string) {
		t.Helper()
		result := f.apply(`{"reason":"Check","dry_run":true,"operations":[` + strings.Join(append(ops, archive), ",") + `]}`)
		var message string
		for _, w := range result.Warnings {
			if w.Code == "archived_page_linked" {
				message = w.Message
			}
		}
		if (want == "" && message != "") || (want != "" && !strings.Contains(message, want)) {
			t.Fatalf("want link from %q, got %+v", want, result.Warnings)
		}
	}
	const remove = `{"edit_page":{"page":"companies/borealis","expected_revision":1,"edits":[{"set_body":"Removed"}]}}`
	check("companies/borealis", `{"edit_page":{"page":"companies/borealis","expected_revision":1,"edits":[{"set_summary":"Retained"}]}}`)
	check("", remove)
	check("new-page", remove, `{"create_page":{"slug":"new-page","title":"New","kind":"asset","body":"See [[companies/acme]]."}}`)
	check("changed", remove, `{"create_page":{"slug":"changed","title":"Changed","kind":"asset","body":"See [[companies/acme]]."}}`, `{"move_page":{"page":"companies/acme","new_slug":"moved"}}`)

	f.apply(`{"reason":"Remove link","operations":[` + remove + `]}`)
	check("companies/borealis", `{"edit_page":{"page":"companies/borealis","expected_revision":2,"edits":[{"append":{"text":"See [[companies/acme]]."}}]}}`)
	var create, drop []string
	for i := range 6 {
		create = append(create, fmt.Sprintf(`{"create_page":{"slug":"p%d","title":"Page %d","kind":"asset","body":"[[companies/acme]]"}}`, i, i),
			fmt.Sprintf(`{"add_relation":{"type":"mentions","from":"p%d","to":"companies/acme"}}`, i))
		if i < 5 {
			drop = append(drop, fmt.Sprintf(`{"edit_page":{"page":"p%d","expected_revision":1,"edits":[{"set_body":"Gone"}]}}`, i))
		}
	}
	f.apply(`{"reason":"References","operations":[` + strings.Join(create, ",") + `]}`)
	for _, r := range f.relations("companies/acme", false)[:5] {
		drop = append(drop, fmt.Sprintf(`{"end_relation":{"id":"%s"}}`, r.ID))
	}
	check("p5", drop...)
	result := f.apply(`{"reason":"Archive","operations":[` + strings.Join(drop, ",") + "," + archive + `]}`)
	if !slices.Contains(codes(result.Warnings), "archived_page_related") {
		t.Fatalf("missed sixth relation: %+v", result.Warnings)
	}
}

func TestLargeCitationBatchOrderAndResolution(t *testing.T) {
	const n = 451
	resolver := &vault{}
	f := setup(t, wiki.Options{Resolver: resolver, Limits: wiki.Limits{MaxOperations: n + 1}})
	apply := func(ops ...wiki.Operation) {
		t.Helper()
		if _, err := f.service.Apply(f.ctx, research, wiki.Change{Reason: "Evidence", Operations: ops}); err != nil {
			t.Fatal(err)
		}
	}
	seed := []wiki.Operation{{PutSource: &wiki.PutSource{Source: wiki.Source{Key: "report", Title: "Report"}}}}
	var body strings.Builder
	var citations []wiki.Citation
	var resolved []string
	for i := range n {
		key := fmt.Sprintf("report/p%d", n-i)
		locator := fmt.Sprintf("page %d", n-i)
		seed = append(seed, wiki.Operation{PutPassage: &wiki.PutPassage{PassageRecord: wiki.PassageRecord{Key: key, Source: "report", Locator: locator, Quote: "Quoted"}}})
		fmt.Fprintf(&body, "[@%s] ", key)
		citations = append(citations, wiki.Citation{Source: key})
		resolved = append(resolved, "report "+locator)
	}
	apply(seed...)
	// A change in the second batch must roll back the first batch as well.
	repairs := make([]wiki.Operation, 0, n)
	for _, citation := range citations {
		repairs = append(repairs, wiki.Operation{SetPassageURI: &wiki.SetPassageURI{Passage: citation.Source, URI: "https://example.org/a"}})
	}
	slow := f.serve(&racing{Store: f.db, before: func() {
		apply(wiki.Operation{SetPassageURI: &wiki.SetPassageURI{Passage: citations[n-1].Source, URI: "https://example.org/b"}})
	}}, wiki.Options{Limits: wiki.Limits{MaxOperations: n}})
	_, err := slow.Apply(f.ctx, research, wiki.Change{Reason: "Repair", Operations: repairs})
	wantCode(t, err, wiki.CodeConflict)
	first, err := f.store.Passage(f.ctx, citations[0].Source)
	if err != nil || first.URI != "" {
		t.Fatalf("partial repair: %+v %v", first, err)
	}
	apply(repairs...)
	last, err := f.store.Passage(f.ctx, citations[n-1].Source)
	if err != nil || last.URI != "https://example.org/a" {
		t.Fatalf("last repair: %+v %v", last, err)
	}
	body.WriteString("[@report, Appendix] [@report/p1, Override]")
	citations = append(citations, wiki.Citation{Source: "report", Locator: "Appendix"}, wiki.Citation{Source: "report/p1", Locator: "Override"})
	resolved = append(resolved, "report Appendix", "report Override")
	text := body.String()
	apply(wiki.Operation{EditPage: &wiki.EditPage{Page: "companies/acme", ExpectedRevision: 1, Edits: []wiki.Edit{{SetBody: &text}}}},
		wiki.Operation{AddRelation: &wiki.AddRelation{Type: "mentions", From: "companies/acme", To: "companies/borealis", Citations: append(slices.Clone(citations), citations[0])}})
	if !slices.Equal(resolver.asked, resolved) {
		t.Fatalf("resolver order, locator or deduplication changed (%d calls)", len(resolver.asked))
	}
	view := f.read(wiki.ReadRequest{Page: "companies/acme", Full: true})
	if !view.SourcesTruncated || len(view.Sources) != 1 || view.Sources[0].Key != "report" || len(view.Passages) != 50 {
		t.Fatal("incorrect evidence truncation")
	}
	for i, p := range view.Passages {
		if p.Key != citations[i].Source {
			t.Fatalf("passage %d: %s", i, p.Key)
		}
	}
	got, err := f.store.Citations(f.ctx, view.PageID, 2)
	if err != nil || !slices.Equal(got, citations) {
		t.Fatalf("revision citation order (%d): %v", len(got), err)
	}
	relations := f.relations(view.Slug, false)
	if len(relations) != 1 || !slices.Equal(relations[0].Citations, citations) {
		t.Fatal("relation citation order")
	}
	f.apply(`{"reason":"Retain","operations":[{"edit_page":{"page":"companies/acme","expected_revision":2,"edits":[{"set_summary":"Keep evidence"}]}}]}`)
	if !slices.Equal(resolver.asked, resolved) {
		t.Fatal("retained citations went back to resolver")
	}
}
