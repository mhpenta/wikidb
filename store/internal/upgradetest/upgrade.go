// Package upgradetest seeds an initial-schema database and verifies that a
// built-in SQL store preserves existing data and supports newer features after
// migrating.
package upgradetest

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mhpenta/wikidb/internal/engine"
	"github.com/mhpenta/wikidb/wiki"
)

// What SeedFirstSchema writes, and Upgraded looks for.
const (
	oldWiki      = "research"
	oldSource    = "acme-10k"
	oldSourceURI = "https://example.com/acme-10k"
	oldFirstBody = "Acme sells gas [@acme-10k, Note 10]."
	oldBody      = "Acme sells gas [@acme-10k, Note 10]. It owns [[assets/north-field]] [@acme-10k]."
)

func newID[T ~[16]byte]() T {
	id, err := wiki.NewID[T]()
	if err != nil {
		panic(err)
	}
	return id
}

// SeedFirstSchema writes a small wiki into a database that has only the first
// migration, the way a build from before passages wrote one: a source, a page
// with two revisions that cite it with and without a locator, and a relation
// that cites it. It uses only operations that existed then.
//
// An engine's own test calls it between the first migration and the rest, and
// then gives the migrated store to Upgraded.
func SeedFirstSchema(ctx context.Context, q engine.Queries) error {
	created := time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)
	w := newID[wiki.WikiID]()
	if err := q.CreateWiki(ctx, wiki.Wiki{ID: w, Slug: oldWiki, Name: "Research", CreatedAt: created}); err != nil {
		return err
	}
	for _, kind := range []string{"company", "asset"} {
		if err := q.PutPageKind(ctx, w, wiki.PageKind{Name: kind}); err != nil {
			return err
		}
	}
	if err := q.PutRelationType(ctx, w, wiki.RelationType{Name: "owns", InverseLabel: "owned_by"}); err != nil {
		return err
	}
	change := func(reason string, result wiki.ChangeResult) (wiki.ChangeID, error) {
		seq, err := q.NextSeq(ctx, w)
		if err != nil {
			return wiki.ChangeID{}, err
		}
		id := newID[wiki.ChangeID]()
		result.Change, result.Seq = id, seq
		encoded, err := json.Marshal(result)
		if err != nil {
			return id, err
		}
		created = created.Add(time.Hour)
		return id, q.InsertChange(ctx, w, engine.ChangeRow{
			ID: id, Seq: seq, Actor: "marc", Agent: "an-older-build", Reason: reason, Fingerprint: []byte{byte(seq)}, Result: encoded, CreatedAt: created,
		})
	}
	revise := func(id wiki.ChangeID, page wiki.PageID, number int, content wiki.Content, links []string, citations []wiki.Citation) error {
		if err := q.InsertRevision(ctx, w, wiki.Revision{Page: page, Number: number, Change: id, Content: content, CreatedAt: created}); err != nil {
			return err
		}
		if err := q.InsertRevisionCitations(ctx, w, page, number, citations); err != nil {
			return err
		}
		if err := q.ReplacePageNames(ctx, w, page, []engine.Name{{Normalized: wiki.NormalizeName(content.Title), Name: content.Title}}); err != nil {
			return err
		}
		if err := q.ReplaceLinks(ctx, w, page, links); err != nil {
			return err
		}
		return q.PutPageSearch(ctx, w, page, content.Title, content.Summary, content.Body)
	}

	// The first change registers the source and creates both pages.
	acme, field := newID[wiki.PageID](), newID[wiki.PageID]()
	first, err := change("Seed the wiki", wiki.ChangeResult{
		Sources: []string{oldSource},
		Pages: []wiki.PageResult{
			{Slug: "companies/acme", Revision: 1, Created: true, Citations: []wiki.Citation{{Source: oldSource, Locator: "Note 10"}}},
			{Slug: "assets/north-field", Revision: 1, Created: true},
		},
	})
	if err != nil {
		return err
	}
	if _, err := q.PutSource(ctx, w, wiki.Source{Key: oldSource, Title: "Acme 10-K", URI: oldSourceURI}, first); err != nil {
		return err
	}
	for _, page := range []wiki.NewPage{{ID: acme, Slug: "companies/acme", Kind: "company"}, {ID: field, Slug: "assets/north-field", Kind: "asset"}} {
		if err := q.InsertPage(ctx, w, page, created); err != nil {
			return err
		}
	}
	if err := revise(first, acme, 1, wiki.Content{Title: "Acme", Body: oldFirstBody}, nil, []wiki.Citation{{Source: oldSource, Locator: "Note 10"}}); err != nil {
		return err
	}
	if err := revise(first, field, 1, wiki.Content{Title: "North Field", Body: "An offshore gas field."}, nil, nil); err != nil {
		return err
	}

	// The second edits one page, and the third relates the two.
	second, err := change("Say what Acme owns", wiki.ChangeResult{Pages: []wiki.PageResult{{Slug: "companies/acme", Revision: 2}}})
	if err != nil {
		return err
	}
	if advanced, err := q.AdvancePage(ctx, w, acme, 1, 2); err != nil || !advanced {
		return err
	}
	if err := revise(second, acme, 2, wiki.Content{Title: "Acme", Body: oldBody}, []string{"assets/north-field"},
		[]wiki.Citation{{Source: oldSource, Locator: "Note 10"}, {Source: oldSource}}); err != nil {
		return err
	}
	relation := newID[wiki.RelationID]()
	third, err := change("Record the field", wiki.ChangeResult{RelationsAdded: []wiki.RelationID{relation}})
	if err != nil {
		return err
	}
	if err := q.InsertRelation(ctx, w, wiki.Relation{ID: relation, Type: "owns", From: acme, To: field, Created: third}); err != nil {
		return err
	}
	if err := q.InsertRelationCitations(ctx, w, relation, []wiki.Citation{{Source: oldSource, Locator: "p. 34"}}); err != nil {
		return err
	}

	// Simulate a legacy replacement whose old redirect no longer exists.
	_, err = change("Move the field", wiki.ChangeResult{Pages: []wiki.PageResult{{Slug: "assets/moved", MovedFrom: "assets/north-field", Revision: 1}}})
	if err != nil {
		return err
	}
	if err := q.SetPageSlug(ctx, w, field, "assets/moved"); err != nil {
		return err
	}
	if err := q.PutRedirect(ctx, w, "assets/north-field", field); err != nil {
		return err
	}
	fifth, err := change("Replace the field", wiki.ChangeResult{
		Pages:    []wiki.PageResult{{Slug: "assets/north-field", Created: true, Revision: 1}},
		Warnings: []wiki.Warning{{Code: "redirect_replaced", Page: "assets/north-field"}},
	})
	if err != nil {
		return err
	}
	if err := q.DeleteRedirect(ctx, w, "assets/north-field"); err != nil {
		return err
	}
	replacement := newID[wiki.PageID]()
	if err := q.InsertPage(ctx, w, wiki.NewPage{ID: replacement, Slug: "assets/north-field", Kind: "asset"}, created); err != nil {
		return err
	}
	if err := q.PointLinksAt(ctx, w, "assets/north-field", replacement); err != nil {
		return err
	}
	return revise(fifth, replacement, 1, wiki.Content{Title: "New field", Body: "Replacement."}, nil, nil)
}

// Upgraded checks a store that was seeded by SeedFirstSchema and then
// migrated: everything written before reads as it did, and the old source and
// pages take passages like new ones.
func Upgraded(t *testing.T, store wiki.Store) {
	t.Helper()
	ctx := wiki.WithPrincipal(context.Background(), wiki.Principal{Actor: "marc"})
	service, err := wiki.New(store, wiki.Options{Authorizer: wiki.AllowAll})
	if err != nil {
		t.Fatal(err)
	}
	found, err := store.WikiBySlug(ctx, oldWiki)
	if err != nil {
		t.Fatal(err)
	}
	ws := store.InWiki(found.ID)
	read := func(request wiki.ReadRequest) wiki.PageView {
		t.Helper()
		request.Page = "companies/acme"
		view, err := service.Read(ctx, oldWiki, request)
		if err != nil {
			t.Fatal(err)
		}
		return view
	}
	// old is what the old revisions must go on saying, checked before and after
	// the wiki is used with passages.
	old := func(when string) {
		t.Helper()
		first, second := read(wiki.ReadRequest{Revision: 1}), read(wiki.ReadRequest{Revision: 2})
		if first.Body != oldFirstBody || second.Body != oldBody {
			t.Errorf("%s: the old revisions read %q and %q", when, first.Body, second.Body)
		}
		for _, view := range []wiki.PageView{first, second} {
			if len(view.Sources) != 1 || view.Sources[0].Key != oldSource || view.Sources[0].URI != oldSourceURI || len(view.Passages) != 0 {
				t.Errorf("%s: revision %d cites %+v and %+v", when, view.Revision, view.Sources, view.Passages)
			}
		}
		page, err := ws.PageBySlug(ctx, "companies/acme")
		if err != nil {
			t.Fatal(err)
		}
		for number, want := range map[int][]wiki.Citation{
			1: {{Source: oldSource, Locator: "Note 10"}},
			2: {{Source: oldSource, Locator: "Note 10"}, {Source: oldSource}},
		} {
			if cited, err := ws.Citations(ctx, page.ID, number); err != nil || !slices.Equal(cited, want) {
				t.Errorf("%s: citations of revision %d: %+v, %v", when, number, cited, err)
			}
		}
		relations, err := service.Relations(ctx, oldWiki, wiki.RelationsRequest{Page: "companies/acme"})
		if err != nil || len(relations.Items) < 1 || !slices.Equal(relations.Items[0].Citations, []wiki.Citation{{Source: oldSource, Locator: "p. 34"}}) {
			t.Errorf("%s: the old relation: %+v, %v", when, relations.Items, err)
		}
		cited, err := service.Source(ctx, oldWiki, oldSource, "Note 10")
		encoded, _ := json.Marshal(cited)
		if err != nil || string(encoded) != `{"key":"acme-10k","title":"Acme 10-K","uri":"https://example.com/acme-10k"}` {
			t.Errorf("%s: the old source: %s, %v", when, encoded, err)
		}
		sources, err := service.Sources(ctx, oldWiki, wiki.ListRequest{})
		if err != nil || len(sources.Items) != 1 || sources.Items[0].Key != oldSource {
			t.Errorf("%s: sources: %+v, %v", when, sources.Items, err)
		}
	}
	old("after the upgrade")
	replacement, err := ws.PageBySlug(ctx, "assets/north-field")
	if err != nil || !replacement.RequiresPageID {
		t.Fatalf("lost legacy redirect replacement: %+v, %v", replacement, err)
	}
	for _, term := range []string{"offshore", "replacement", "sells"} {
		hits, err := ws.Search(ctx, term, wiki.PageFilter{}, wiki.ListRequest{})
		if err != nil || len(hits.Items) != 1 {
			t.Errorf("search for %q after migration: %+v, %v", term, hits, err)
		}
	}
	if current := read(wiki.ReadRequest{}); current.Revision != 2 || current.Body != oldBody || len(current.Relations) != 1 || len(current.WantedLinks) != 0 {
		t.Errorf("the current page after the upgrade: %+v", current)
	}
	feed, err := service.Changes(ctx, oldWiki, 0, 10)
	if err != nil || len(feed.Changes) != 5 || feed.Changes[0].Reason != "Seed the wiki" || !slices.Equal(feed.Changes[0].Sources, []string{oldSource}) {
		t.Errorf("the old change feed: %+v, %v", feed, err)
	}
	if none, err := service.Passages(ctx, oldWiki, oldSource, wiki.ListRequest{}); err != nil || len(none.Items) != 0 {
		t.Errorf("the old source has no passages yet: %+v, %v", none, err)
	}
	// Migrating again changes nothing.
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}

	// The old source takes a passage, and the old page cites it.
	var change wiki.Change
	if err := json.Unmarshal([]byte(`{"reason": "Cite the passage", "operations": [
		{"put_passage": {"key": "acme-10k/customers", "source": "acme-10k", "locator": "Note 10", "quote": "One customer was 14% of revenue.", "uri": "https://example.com/h/1"}},
		{"edit_page": {"page": "companies/acme", "expected_revision": 2, "edits": [{"append": {"text": "One customer is 14% of revenue [@acme-10k/customers]."}}]}}]}`), &change); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Apply(ctx, oldWiki, change); err != nil {
		t.Fatal(err)
	}
	current := read(wiki.ReadRequest{})
	if current.Revision != 3 || len(current.Sources) != 1 || len(current.Passages) != 1 || current.Passages[0].URI != "https://example.com/h/1" || !strings.Contains(current.Body, oldBody) {
		t.Errorf("the page after citing a passage: %+v", current)
	}
	old("after a passage was added")
}
