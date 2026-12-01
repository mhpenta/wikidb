// Package storetest holds a store to the contract in wiki.Store. Every engine
// runs the same tests, so they cannot drift apart.
package storetest

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mhpenta/wikidb/wiki"
)

// Run runs every test against a store. open returns a fresh, migrated store for
// one test and closes it when the test ends.
func Run(t *testing.T, open func(t *testing.T) wiki.Store) {
	tests := []struct {
		name string
		run  func(*env)
	}{
		{"MigrateTwiceIsSafe", testMigrateTwice},
		{"Wikis", testWikis},
		{"PreparedChangeIsChecked", testPreparedChangeIsChecked},
		{"CreatePageAndReadItBack", testCreateAndRead},
		{"VocabularyIsRequired", testVocabulary},
		{"SlugsAndExternalIDsAreUnique", testUnique},
		{"EditAdvancesTheRevision", testEdit},
		{"StaleEditConflicts", testStaleEdit},
		{"ExpectationsGuardPagesNotEdited", testExpectations},
		{"FailedChangeLeavesNothing", testAtomic},
		{"RetryReturnsTheFirstResult", testRetry},
		{"DerivedDataFollowsTheCurrentRevision", testDerived},
		{"LinksFindPagesCreatedLater", testWantedLinks},
		{"MoveKeepsIdentityAndLeavesARedirect", testMove},
		{"ArchivedPagesAreHidden", testArchive},
		{"Relations", testRelations},
		{"RelationsAsOfADay", testRelationsAsOf},
		{"Sources", testSources},
		{"Passages", testPassages},
		{"PassageLinksAreRepaired", testPassageLinks},
		{"WikisAreIsolated", testIsolation},
		{"HistoryPagesNewestFirst", testHistory},
		{"ListsPageWithCursors", testPaging},
		{"Search", testSearch},
		{"StatsAndProblems", testStatsAndProblems},
		{"ChangeFeed", testChangeFeed},
		{"ConcurrentEditsOneWins", testConcurrentEdits},
		{"ConcurrentCreateWikiOneWins", testConcurrentCreateWiki},
		{"ConcurrentRetriesCommitOnce", testConcurrentRetries},
		{"ConcurrentSourcesNameOneDocument", testConcurrentSources},
		{"ConcurrentPassagesNameOnePieceOfEvidence", testConcurrentPassages},
		{"FeedReaderMissesNothing", testFeedReader},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			test.run(newEnv(t, open(t)))
		})
	}
}

// env is one test's store, with a wiki that has a small vocabulary.
type env struct {
	*testing.T
	ctx   context.Context
	store wiki.Store
	wiki  wiki.Wiki
	ws    wiki.WikiStore
}

func newEnv(t *testing.T, store wiki.Store) *env {
	e := &env{T: t, ctx: context.Background(), store: store}
	e.wiki, e.ws = e.newWiki("research")
	return e
}

func (e *env) newWiki(slug string) (wiki.Wiki, wiki.WikiStore) {
	e.Helper()
	created, err := e.store.CreateWiki(e.ctx, slug, "The "+slug+" wiki")
	e.must(err)
	ws := e.store.InWiki(created.ID)
	for _, kind := range []string{"company", "asset"} {
		e.must(ws.PutPageKind(e.ctx, wiki.PageKind{Name: kind, Description: "A " + kind}))
	}
	e.must(ws.PutRelationType(e.ctx, wiki.RelationType{Name: "owns", InverseLabel: "owned_by", FromKinds: []string{"company"}}))
	e.must(ws.PutRelationType(e.ctx, wiki.RelationType{Name: "jv_partner", Symmetric: true}))
	return created, ws
}

func (e *env) must(err error) {
	e.Helper()
	if err != nil {
		e.Fatal(err)
	}
}

func (e *env) wantCode(err error, code wiki.Code) {
	e.Helper()
	if !wiki.HasCode(err, code) {
		e.Fatalf("got %v, want an error with code %s", err, code)
	}
}

func newID[T ~[16]byte]() T {
	id, err := wiki.NewID[T]()
	if err != nil {
		panic(err)
	}
	return id
}

// prepared returns a valid change that does nothing yet.
func prepared() wiki.PreparedChange {
	fingerprint := make([]byte, 8)
	rand.Read(fingerprint)
	return wiki.PreparedChange{
		ID:          newID[wiki.ChangeID](),
		Principal:   wiki.Principal{Actor: "marc", Agent: "claude"},
		Reason:      "test",
		Fingerprint: fingerprint,
	}
}

// addPage adds a new page and its first revision to a change.
func addPage(change *wiki.PreparedChange, slug, kind string, content wiki.Content, links ...string) wiki.PageID {
	id := newID[wiki.PageID]()
	if content.Title == "" {
		content.Title = slug
	}
	change.Pages = append(change.Pages, wiki.NewPage{ID: id, Slug: slug, Kind: kind})
	change.Revisions = append(change.Revisions, wiki.NewRevision{Page: id, Number: 1, Content: content, Links: links})
	change.Result.Pages = append(change.Result.Pages, wiki.PageResult{Slug: slug, Revision: 1, Created: true})
	return id
}

// addEdit adds the next revision of an existing page to a change.
func addEdit(change *wiki.PreparedChange, page wiki.PageID, number int, content wiki.Content, links ...string) {
	if content.Title == "" {
		content.Title = "Edited"
	}
	change.Revisions = append(change.Revisions, wiki.NewRevision{Page: page, Number: number, Content: content, Links: links})
}

func (e *env) commit(change wiki.PreparedChange) wiki.ChangeResult {
	e.Helper()
	result, err := e.ws.Commit(e.ctx, change)
	e.must(err)
	return result
}

// createPage commits a change that creates one page.
func (e *env) createPage(slug, kind string, content wiki.Content, links ...string) wiki.PageID {
	e.Helper()
	change := prepared()
	id := addPage(&change, slug, kind, content, links...)
	e.commit(change)
	return id
}

func (e *env) edit(page wiki.PageID, number int, content wiki.Content, links ...string) error {
	change := prepared()
	addEdit(&change, page, number, content, links...)
	_, err := e.ws.Commit(e.ctx, change)
	return err
}

func slugs(pages []wiki.PageSummary) string {
	out := make([]string, len(pages))
	for i, page := range pages {
		out[i] = page.Slug
	}
	return strings.Join(out, " ")
}

func (e *env) listed(filter wiki.PageFilter) string {
	e.Helper()
	list, err := e.ws.ListPages(e.ctx, filter, wiki.ListRequest{})
	e.must(err)
	return slugs(list.Items)
}

// found returns the slugs a search finds, in slug order, since rank is the
// engine's business.
func (e *env) found(query string, filter wiki.PageFilter) string {
	e.Helper()
	list, err := e.ws.Search(e.ctx, query, filter, wiki.ListRequest{})
	e.must(err)
	out := make([]string, len(list.Items))
	for i, hit := range list.Items {
		out[i] = hit.Slug
	}
	sort.Strings(out)
	return strings.Join(out, " ")
}

func (e *env) feed() []wiki.ChangeRecord {
	e.Helper()
	records, err := e.ws.Changes(e.ctx, 0, 0)
	e.must(err)
	return records
}

func testMigrateTwice(e *env) {
	e.must(e.store.Migrate(e.ctx))
	e.createPage("companies/acme", "company", wiki.Content{})
	e.must(e.store.Migrate(e.ctx))
	if got := e.listed(wiki.PageFilter{}); got != "companies/acme" {
		e.Errorf("after migrating again: %q", got)
	}
}

func testWikis(e *env) {
	_, err := e.store.CreateWiki(e.ctx, "research", "Again")
	e.wantCode(err, wiki.CodeAlreadyExists)
	_, err = e.store.CreateWiki(e.ctx, "", "No slug")
	e.wantCode(err, wiki.CodeValidationFailed)

	bySlug, err := e.store.WikiBySlug(e.ctx, "research")
	e.must(err)
	byID, err := e.store.Wiki(e.ctx, e.wiki.ID)
	e.must(err)
	if bySlug.ID != e.wiki.ID || byID.Slug != "research" || byID.Name != "The research wiki" || !byID.CreatedAt.Equal(e.wiki.CreatedAt) {
		e.Errorf("got %+v and %+v, want %+v", bySlug, byID, e.wiki)
	}
	_, err = e.store.WikiBySlug(e.ctx, "nowhere")
	e.wantCode(err, wiki.CodeNotFound)
	_, err = e.store.Wiki(e.ctx, newID[wiki.WikiID]())
	e.wantCode(err, wiki.CodeNotFound)

	e.newWiki("alpha")
	e.newWiki("zulu")
	first, err := e.store.ListWikis(e.ctx, wiki.ListRequest{Limit: 2})
	e.must(err)
	rest, err := e.store.ListWikis(e.ctx, wiki.ListRequest{Limit: 2, Cursor: first.NextCursor})
	e.must(err)
	if len(first.Items) != 2 || first.Items[0].Slug != "alpha" || first.Items[1].Slug != "research" ||
		len(rest.Items) != 1 || rest.Items[0].Slug != "zulu" || rest.NextCursor != "" {
		e.Errorf("listing in pages: %+v then %+v", first, rest)
	}

	// A change needs a wiki that exists.
	change := prepared()
	addPage(&change, "a", "company", wiki.Content{})
	_, err = e.store.InWiki(newID[wiki.WikiID]()).Commit(e.ctx, change)
	e.wantCode(err, wiki.CodeNotFound)
}

func testPreparedChangeIsChecked(e *env) {
	page := e.createPage("companies/acme", "company", wiki.Content{})
	cases := map[string]func(*wiki.PreparedChange){
		"no id":                      func(c *wiki.PreparedChange) { c.ID = wiki.ChangeID{} },
		"no actor":                   func(c *wiki.PreparedChange) { c.Principal.Actor = "" },
		"no reason":                  func(c *wiki.PreparedChange) { c.Reason = " " },
		"no fingerprint":             func(c *wiki.PreparedChange) { c.Fingerprint = nil },
		"a new page with no content": func(c *wiki.PreparedChange) { c.Revisions = nil },
		"a page revised twice":       func(c *wiki.PreparedChange) { addEdit(c, c.Pages[0].ID, 2, wiki.Content{}) },
		"revision 1 of an old page":  func(c *wiki.PreparedChange) { addEdit(c, page, 1, wiki.Content{}) },
		"a page with no title":       func(c *wiki.PreparedChange) { c.Revisions[0].Title = "" },
		"a relation with a bad date": func(c *wiki.PreparedChange) {
			c.Relations = []wiki.Relation{{ID: newID[wiki.RelationID](), Type: "owns", From: page, To: page, ValidFrom: "2019-02-30"}}
		},
		"a relation that ends before it starts": func(c *wiki.PreparedChange) {
			c.Relations = []wiki.Relation{{ID: newID[wiki.RelationID](), Type: "owns", From: page, To: page, ValidFrom: "2020-01-01", ValidTo: "2019-01-01"}}
		},
	}
	for name, breakIt := range cases {
		change := prepared()
		addPage(&change, "assets/"+strings.ReplaceAll(name, " ", "-"), "asset", wiki.Content{})
		breakIt(&change)
		if _, err := e.ws.Commit(e.ctx, change); !wiki.HasCode(err, wiki.CodeValidationFailed) {
			e.Errorf("%s: got %v, want validation_failed", name, err)
		}
	}
	if got := e.listed(wiki.PageFilter{}); got != "companies/acme" {
		e.Errorf("a refused change wrote something: %q", got)
	}
	overlong := prepared()
	addPage(&overlong, "assets/overlong-link", "asset", wiki.Content{}, strings.Repeat("a", wiki.MaxLinkTargetBytes+1))
	if _, err := e.ws.Commit(e.ctx, overlong); !wiki.HasCode(err, wiki.CodeLimitExceeded) {
		e.Errorf("overlong link target: got %v, want limit_exceeded", err)
	}
}

func testCreateAndRead(e *env) {
	change := prepared()
	change.Sources = []wiki.Source{{Key: "acme-10k", Title: "Acme 10-K", URI: "https://example.com/10k", Version: "2025", Metadata: []byte(`{"form":"10-K"}`)}}
	content := wiki.Content{
		Title: "Acme", Summary: "An energy company.", Aliases: []string{"Acme Corp", "ACME"},
		Body:       "Acme operates [[assets/north-field]] [@acme-10k, p. 34].",
		Properties: []byte(`{"ticker": "ACM", "share": 0.5}`), Tags: []string{"energy", "offshore"},
	}
	id := addPage(&change, "companies/acme", "company", content, "assets/north-field")
	change.Pages[0].ExternalIDs = []wiki.ExternalID{{Scheme: "cik", Value: "0000320193"}}
	change.Revisions[0].Citations = []wiki.Citation{{Source: "acme-10k", Locator: "p. 34"}}
	result := e.commit(change)
	if result.Change != change.ID || result.Seq != 1 || result.Replayed || len(result.Pages) != 1 {
		e.Errorf("result: %+v", result)
	}

	page, err := e.ws.Page(e.ctx, id)
	e.must(err)
	if page.Slug != "companies/acme" || page.Kind != "company" || page.Revision != 1 || page.ArchivedAt != nil ||
		len(page.ExternalIDs) != 1 || page.ExternalIDs[0].String() != "cik:0000320193" || page.CreatedAt.IsZero() {
		e.Errorf("page: %+v", page)
	}
	for name, read := range map[string]func() (wiki.Page, error){
		"by slug": func() (wiki.Page, error) { return e.ws.PageBySlug(e.ctx, "companies/acme") },
		"by external id": func() (wiki.Page, error) {
			return e.ws.PageByExternalID(e.ctx, wiki.ExternalID{Scheme: "cik", Value: "0000320193"})
		},
	} {
		got, err := read()
		e.must(err)
		if got.ID != id || len(got.ExternalIDs) != 1 {
			e.Errorf("%s: %+v", name, got)
		}
	}
	_, err = e.ws.PageBySlug(e.ctx, "companies/nobody")
	e.wantCode(err, wiki.CodeNotFound)
	_, err = e.ws.PageByExternalID(e.ctx, wiki.ExternalID{Scheme: "cik", Value: "1"})
	e.wantCode(err, wiki.CodeNotFound)

	revision, err := e.ws.Revision(e.ctx, id, 1)
	e.must(err)
	if revision.Page != id || revision.Number != 1 || revision.Change != change.ID ||
		revision.Title != content.Title || revision.Summary != content.Summary || revision.Body != content.Body ||
		strings.Join(revision.Aliases, ",") != "Acme Corp,ACME" || strings.Join(revision.Tags, ",") != "energy,offshore" {
		e.Errorf("revision: %+v", revision)
	}
	// JSON is kept by meaning. Postgres does not keep its spacing or key order.
	if properties := string(revision.Properties); !strings.Contains(properties, `"ACM"`) || !strings.Contains(properties, "0.5") {
		e.Errorf("properties: %s", properties)
	}
	_, err = e.ws.Revision(e.ctx, id, 2)
	e.wantCode(err, wiki.CodeNotFound)

	citations, err := e.ws.Citations(e.ctx, id, 1)
	e.must(err)
	if len(citations) != 1 || citations[0] != (wiki.Citation{Source: "acme-10k", Locator: "p. 34"}) {
		e.Errorf("citations: %+v", citations)
	}
	source, err := e.ws.Source(e.ctx, "acme-10k")
	e.must(err)
	if source.Title != "Acme 10-K" || source.URI != "https://example.com/10k" || source.Version != "2025" || !strings.Contains(string(source.Metadata), "10-K") {
		e.Errorf("source: %+v", source)
	}

	// A page with nothing optional reads back with nothing optional.
	bare := e.createPage("assets/bare", "asset", wiki.Content{Title: "Bare"})
	revision, err = e.ws.Revision(e.ctx, bare, 1)
	e.must(err)
	if revision.Aliases != nil || revision.Tags != nil || revision.Properties != nil || revision.Body != "" {
		e.Errorf("bare revision: %+v", revision)
	}
}

func testVocabulary(e *env) {
	change := prepared()
	addPage(&change, "planets/mars", "planet", wiki.Content{})
	_, err := e.ws.Commit(e.ctx, change)
	e.wantCode(err, wiki.CodeValidationFailed)

	acme := e.createPage("companies/acme", "company", wiki.Content{})
	change = prepared()
	change.Relations = []wiki.Relation{{ID: newID[wiki.RelationID](), Type: "leases", From: acme, To: acme}}
	_, err = e.ws.Commit(e.ctx, change)
	e.wantCode(err, wiki.CodeValidationFailed)

	// Putting a definition again updates it.
	e.must(e.ws.PutPageKind(e.ctx, wiki.PageKind{Name: "company", Description: "Updated", PropertiesSchema: []byte(`{"type":"object"}`)}))
	e.must(e.ws.PutRelationType(e.ctx, wiki.RelationType{Name: "owns", Description: "Updated", ToKinds: []string{"asset"}}))
	kinds, err := e.ws.PageKinds(e.ctx)
	e.must(err)
	if len(kinds) != 2 || kinds[1].Name != "company" || kinds[1].Description != "Updated" || len(kinds[1].PropertiesSchema) == 0 || kinds[0].PropertiesSchema != nil {
		e.Errorf("kinds: %+v", kinds)
	}
	types, err := e.ws.RelationTypes(e.ctx)
	e.must(err)
	if len(types) != 2 || types[0].Name != "jv_partner" || !types[0].Symmetric || types[1].Description != "Updated" ||
		strings.Join(types[1].ToKinds, ",") != "asset" || types[1].FromKinds != nil {
		e.Errorf("relation types: %+v", types)
	}
	e.wantCode(e.ws.PutPageKind(e.ctx, wiki.PageKind{}), wiki.CodeValidationFailed)
}

func testUnique(e *env) {
	change := prepared()
	addPage(&change, "companies/acme", "company", wiki.Content{})
	change.Pages[0].ExternalIDs = []wiki.ExternalID{{Scheme: "cik", Value: "1"}}
	e.commit(change)

	change = prepared()
	addPage(&change, "companies/acme", "company", wiki.Content{})
	_, err := e.ws.Commit(e.ctx, change)
	e.wantCode(err, wiki.CodeAlreadyExists)

	change = prepared()
	addPage(&change, "companies/other", "company", wiki.Content{})
	change.Pages[0].ExternalIDs = []wiki.ExternalID{{Scheme: "cik", Value: "1"}}
	_, err = e.ws.Commit(e.ctx, change)
	e.wantCode(err, wiki.CodeAlreadyExists)

	// Two new pages in one change cannot share a slug either.
	change = prepared()
	addPage(&change, "assets/field", "asset", wiki.Content{})
	addPage(&change, "assets/field", "asset", wiki.Content{})
	_, err = e.ws.Commit(e.ctx, change)
	e.wantCode(err, wiki.CodeAlreadyExists)
	if got := e.listed(wiki.PageFilter{}); got != "companies/acme" {
		e.Errorf("pages: %q", got)
	}
}

func testEdit(e *env) {
	id := e.createPage("companies/acme", "company", wiki.Content{Title: "Acme", Body: "First."})
	e.must(e.edit(id, 2, wiki.Content{Title: "Acme Corporation", Body: "Second."}))
	page, err := e.ws.Page(e.ctx, id)
	e.must(err)
	if page.Revision != 2 {
		e.Fatalf("the page is at revision %d", page.Revision)
	}
	first, err := e.ws.Revision(e.ctx, id, 1)
	e.must(err)
	second, err := e.ws.Revision(e.ctx, id, 2)
	e.must(err)
	if first.Body != "First." || second.Body != "Second." || second.Title != "Acme Corporation" {
		e.Errorf("revisions: %+v and %+v", first, second)
	}
}

func testStaleEdit(e *env) {
	id := e.createPage("companies/acme", "company", wiki.Content{})
	e.must(e.edit(id, 2, wiki.Content{Body: "The winner."}))
	err := e.edit(id, 2, wiki.Content{Body: "The loser."})
	e.wantCode(err, wiki.CodeConflict)
	var coded *wiki.Error
	if errors.As(err, &coded); coded.Details["current_revision"] != 2 || coded.Details["page"] != "companies/acme" {
		e.Errorf("the conflict should name the page and its current revision: %+v", coded.Details)
	}
	e.wantCode(e.edit(id, 4, wiki.Content{}), wiki.CodeConflict)
	e.wantCode(e.edit(newID[wiki.PageID](), 2, wiki.Content{}), wiki.CodeNotFound)
	current, err := e.ws.Revision(e.ctx, id, 2)
	e.must(err)
	if current.Body != "The winner." {
		e.Errorf("the losing edit was written: %q", current.Body)
	}
}

func testExpectations(e *env) {
	acme := e.createPage("companies/acme", "company", wiki.Content{})
	field := e.createPage("assets/field", "asset", wiki.Content{})
	e.must(e.edit(acme, 2, wiki.Content{}))

	// The change edits the field, and says it relied on Acme being at revision 1.
	change := prepared()
	addEdit(&change, field, 2, wiki.Content{})
	change.Expect = []wiki.Expectation{{Page: acme, Revision: 1}}
	_, err := e.ws.Commit(e.ctx, change)
	e.wantCode(err, wiki.CodeConflict)
	if page, _ := e.ws.Page(e.ctx, field); page.Revision != 1 {
		e.Errorf("the field was edited anyway: revision %d", page.Revision)
	}
	change = prepared()
	addEdit(&change, field, 2, wiki.Content{})
	change.Expect = []wiki.Expectation{{Page: acme, Revision: 2}}
	e.commit(change)

	// Slug and archive expectations can guard moves and archive changes without a revision check.
	change = prepared()
	change.Moves = []wiki.PageMove{{Page: acme, NewSlug: "companies/acme-moved"}}
	change.Expect = []wiki.Expectation{{Page: acme, Slug: "companies/stale"}}
	_, err = e.ws.Commit(e.ctx, change)
	e.wantCode(err, wiki.CodeConflict)

	archived := true
	change = prepared()
	change.Archive = []wiki.PageID{acme}
	change.Expect = []wiki.Expectation{{Page: acme, Archived: &archived}}
	_, err = e.ws.Commit(e.ctx, change)
	e.wantCode(err, wiki.CodeConflict)
}

func testAtomic(e *env) {
	acme := e.createPage("companies/acme", "company", wiki.Content{Title: "Acme"})
	before := len(e.feed())

	// Everything here is fine except the last relation, whose type is unknown.
	change := prepared()
	change.Sources = []wiki.Source{{Key: "report", Title: "Report"}}
	field := addPage(&change, "assets/field", "asset", wiki.Content{})
	addEdit(&change, acme, 2, wiki.Content{Title: "Renamed", Tags: []string{"changed"}}, "assets/field")
	change.Moves = []wiki.PageMove{{Page: acme, NewSlug: "companies/acme-corp"}}
	change.Archive = []wiki.PageID{acme}
	change.Relations = []wiki.Relation{
		{ID: newID[wiki.RelationID](), Type: "owns", From: acme, To: field},
		{ID: newID[wiki.RelationID](), Type: "nonsense", From: acme, To: field},
	}
	_, err := e.ws.Commit(e.ctx, change)
	e.wantCode(err, wiki.CodeValidationFailed)

	if got := e.listed(wiki.PageFilter{}); got != "companies/acme" {
		e.Errorf("pages after a failed change: %q", got)
	}
	page, err := e.ws.Page(e.ctx, acme)
	e.must(err)
	if page.Revision != 1 || page.ArchivedAt != nil {
		e.Errorf("page after a failed change: %+v", page)
	}
	if _, err := e.ws.Source(e.ctx, "report"); !wiki.HasCode(err, wiki.CodeNotFound) {
		e.Errorf("the source was kept: %v", err)
	}
	relations, err := e.ws.Relations(e.ctx, wiki.RelationFilter{IncludeEnded: true}, wiki.ListRequest{})
	e.must(err)
	links, err := e.ws.Links(e.ctx, acme)
	e.must(err)
	if len(relations.Items) != 0 || len(links) != 0 || len(e.feed()) != before {
		e.Errorf("left behind: %d relations, %d links, %d changes", len(relations.Items), len(links), len(e.feed())-before)
	}
	// The failed change used no sequence number.
	if result := e.commit(func() wiki.PreparedChange {
		c := prepared()
		addPage(&c, "assets/next", "asset", wiki.Content{})
		return c
	}()); result.Seq != int64(before)+1 {
		e.Errorf("the next change got seq %d, want %d", result.Seq, before+1)
	}
}

func testRetry(e *env) {
	change := prepared()
	change.IdempotencyKey = "create-acme"
	addPage(&change, "companies/acme", "company", wiki.Content{})
	first := e.commit(change)

	// A retry is a new prepared change with the same key and content.
	retry := prepared()
	retry.IdempotencyKey, retry.Fingerprint = change.IdempotencyKey, change.Fingerprint
	addPage(&retry, "companies/acme", "company", wiki.Content{})
	second := e.commit(retry)
	if !second.Replayed || second.Change != first.Change || second.Seq != first.Seq || len(second.Pages) != 1 {
		e.Errorf("retry: %+v, first: %+v", second, first)
	}
	if len(e.feed()) != 1 {
		e.Errorf("the retry wrote a change: %d in the feed", len(e.feed()))
	}

	found, ok, err := e.ws.FindChange(e.ctx, "create-acme", change.Fingerprint)
	e.must(err)
	if !ok || found.Change != first.Change || !found.Replayed {
		e.Errorf("find: %+v %v", found, ok)
	}
	_, ok, err = e.ws.FindChange(e.ctx, "never-used", change.Fingerprint)
	if ok || err != nil {
		e.Errorf("find with an unused key: %v %v", ok, err)
	}

	different := prepared()
	different.IdempotencyKey = change.IdempotencyKey
	addPage(&different, "companies/other", "company", wiki.Content{})
	_, err = e.ws.Commit(e.ctx, different)
	e.wantCode(err, wiki.CodeIdempotencyMismatch)
	_, _, err = e.ws.FindChange(e.ctx, "create-acme", different.Fingerprint)
	e.wantCode(err, wiki.CodeIdempotencyMismatch)

	// The same key is free in another wiki.
	_, other := e.newWiki("other")
	_, err = other.Commit(e.ctx, func() wiki.PreparedChange {
		c := prepared()
		c.IdempotencyKey = change.IdempotencyKey
		addPage(&c, "companies/acme", "company", wiki.Content{})
		return c
	}())
	e.must(err)
}

func testDerived(e *env) {
	e.createPage("assets/rig", "asset", wiki.Content{Title: "Rig"})
	e.createPage("assets/mill", "asset", wiki.Content{Title: "Mill"})
	change := prepared()
	change.Sources = []wiki.Source{{Key: "old", Title: "Old"}, {Key: "new", Title: "New"}}
	id := addPage(&change, "companies/acme", "company", wiki.Content{
		Title: "Acme Oil", Aliases: []string{"Acme Petroleum"}, Body: "Drills for crude.", Tags: []string{"oil"},
	}, "assets/rig")
	change.Revisions[0].Citations = []wiki.Citation{{Source: "old", Locator: "p. 1"}}
	e.commit(change)

	change = prepared()
	addEdit(&change, id, 2, wiki.Content{
		Title: "Acme Wind", Aliases: []string{"Acme Renewables"}, Body: "Builds turbines.", Tags: []string{"wind"},
	}, "assets/mill", "assets/mill")
	change.Revisions[0].Citations = []wiki.Citation{{Source: "new"}, {Source: "new", Locator: "p. 9"}}
	e.commit(change)

	named := func(name string) string {
		pages, err := e.ws.PagesByName(e.ctx, name)
		e.must(err)
		return slugs(pages)
	}
	linked := func() string {
		links, err := e.ws.Links(e.ctx, id)
		e.must(err)
		out := make([]string, len(links))
		for i, link := range links {
			out[i] = link.Target
		}
		return strings.Join(out, " ")
	}
	cited := func(number int) string {
		citations, err := e.ws.Citations(e.ctx, id, number)
		e.must(err)
		return fmt.Sprint(citations)
	}
	checks := []struct{ what, got, want string }{
		{"the old title", named("Acme Oil"), ""},
		{"the old alias", named("acme petroleum"), ""},
		{"the new title, whatever its case and punctuation", named("  ACME, wind! "), "companies/acme"},
		{"the new alias", named("Acme Renewables"), "companies/acme"},
		{"no name at all", named("?!"), ""},
		{"the old tag", e.listed(wiki.PageFilter{Tag: "oil"}), ""},
		{"the new tag", e.listed(wiki.PageFilter{Tag: "wind"}), "companies/acme"},
		{"links", linked(), "assets/mill"},
		{"a word only the old body had", e.found("crude", wiki.PageFilter{}), ""},
		{"a word the new body has", e.found("turbines", wiki.PageFilter{}), "companies/acme"},
		{"a word the new title has", e.found("wind", wiki.PageFilter{}), "companies/acme"},
		{"the old revision's citations", cited(1), "[{old p. 1}]"},
		{"the new revision's citations", cited(2), "[{new } {new p. 9}]"},
	}
	for _, check := range checks {
		if check.got != check.want {
			e.Errorf("%s: got %q, want %q", check.what, check.got, check.want)
		}
	}

	change = prepared()
	addEdit(&change, id, 3, wiki.Content{Body: "Cites nothing real."})
	change.Revisions[0].Citations = []wiki.Citation{{Source: "never-registered"}}
	_, err := e.ws.Commit(e.ctx, change)
	e.wantCode(err, wiki.CodeUnknownSource)
}

func testWantedLinks(e *env) {
	acme := e.createPage("companies/acme", "company", wiki.Content{}, "assets/field", "companies/acme")
	links, err := e.ws.Links(e.ctx, acme)
	e.must(err)
	if len(links) != 2 || links[0].Target != "assets/field" || !links[0].To.IsZero() || links[0].From != acme || links[1].To != acme {
		e.Fatalf("a link to no page should be wanted, and a link to itself should resolve: %+v", links)
	}

	field := e.createPage("assets/field", "asset", wiki.Content{})
	links, err = e.ws.Links(e.ctx, acme)
	e.must(err)
	if links[0].To != field {
		e.Errorf("the link written before the page should now reach it: %+v", links[0])
	}
	backlinks, err := e.ws.Backlinks(e.ctx, field, wiki.ListRequest{})
	e.must(err)
	if slugs(backlinks.Items) != "companies/acme" {
		e.Errorf("backlinks: %q", slugs(backlinks.Items))
	}

	// Pages created together can link to each other in either order.
	change := prepared()
	first := addPage(&change, "assets/a", "asset", wiki.Content{}, "assets/b")
	second := addPage(&change, "assets/b", "asset", wiki.Content{}, "assets/a")
	e.commit(change)
	for from, to := range map[wiki.PageID]wiki.PageID{first: second, second: first} {
		links, err := e.ws.Links(e.ctx, from)
		e.must(err)
		if len(links) != 1 || links[0].To != to {
			e.Errorf("links between pages created together: %+v", links)
		}
	}
}

func testMove(e *env) {
	field := e.createPage("assets/north-field", "asset", wiki.Content{Title: "North Field"})
	acme := e.createPage("companies/acme", "company", wiki.Content{}, "assets/north-field")
	change := prepared()
	relation := newID[wiki.RelationID]()
	change.Relations = []wiki.Relation{{ID: relation, Type: "owns", From: acme, To: field}}
	e.commit(change)

	// Move the field, and in the same change write a link to its new slug.
	change = prepared()
	change.Moves = []wiki.PageMove{{Page: field, NewSlug: "assets/north"}}
	borealis := addPage(&change, "companies/borealis", "company", wiki.Content{}, "assets/north")
	e.commit(change)

	moved, err := e.ws.PageBySlug(e.ctx, "assets/north")
	e.must(err)
	viaOld, err := e.ws.PageBySlug(e.ctx, "assets/north-field")
	e.must(err)
	if moved.ID != field || viaOld.ID != field || viaOld.Slug != "assets/north" || moved.Revision != 1 {
		e.Errorf("after the move: %+v, and through the old slug: %+v", moved, viaOld)
	}
	history, err := e.ws.History(e.ctx, field, wiki.ListRequest{})
	e.must(err)
	kept, err := e.ws.Relation(e.ctx, relation)
	e.must(err)
	backlinks, err := e.ws.Backlinks(e.ctx, field, wiki.ListRequest{})
	e.must(err)
	if len(history.Items) != 1 || kept.To != field || slugs(backlinks.Items) != "companies/acme companies/borealis" {
		e.Errorf("the move lost something: %d revisions, relation to %s, backlinks %q", len(history.Items), kept.To, slugs(backlinks.Items))
	}
	// A link written to the old slug after the move follows the redirect.
	late := e.createPage("companies/late", "company", wiki.Content{}, "assets/north-field")
	links, err := e.ws.Links(e.ctx, late)
	e.must(err)
	if len(links) != 1 || links[0].To != field {
		e.Errorf("a link to the old slug: %+v", links)
	}

	// A slug another page holds cannot be taken.
	change = prepared()
	change.Moves = []wiki.PageMove{{Page: field, NewSlug: "companies/acme"}}
	_, err = e.ws.Commit(e.ctx, change)
	e.wantCode(err, wiki.CodeAlreadyExists)

	// A new page can take the old slug. The redirect gives way, and links written
	// to that slug now reach the new page.
	replacement := e.createPage("assets/north-field", "asset", wiki.Content{Title: "A different field"})
	now, err := e.ws.PageBySlug(e.ctx, "assets/north-field")
	e.must(err)
	links, err = e.ws.Links(e.ctx, acme)
	e.must(err)
	if now.ID != replacement || links[0].To != replacement {
		e.Errorf("the old slug should belong to the new page: page %s, link to %s", now.ID, links[0].To)
	}
	// Borealis linked to the new slug, so it still reaches the moved page.
	links, err = e.ws.Links(e.ctx, borealis)
	e.must(err)
	if links[0].To != field {
		e.Errorf("a link to the new slug: %+v", links)
	}

	// Moving back over its own redirect works too.
	change = prepared()
	change.Moves = []wiki.PageMove{{Page: field, NewSlug: "assets/north-2"}, {Page: field, NewSlug: "assets/north"}}
	e.commit(change)
	if back, err := e.ws.PageBySlug(e.ctx, "assets/north"); err != nil || back.ID != field || back.Slug != "assets/north" {
		e.Errorf("moving back: %+v %v", back, err)
	}
}

func testArchive(e *env) {
	acme := e.createPage("companies/acme", "company", wiki.Content{Body: "Sells anvils."})
	e.createPage("companies/borealis", "company", wiki.Content{Body: "Sells anvils too."})
	change := prepared()
	change.Archive = []wiki.PageID{acme}
	e.commit(change)

	page, err := e.ws.Page(e.ctx, acme)
	e.must(err)
	if page.ArchivedAt == nil {
		e.Fatal("the page is not archived")
	}
	all := wiki.PageFilter{IncludeArchived: true}
	checks := []struct{ what, got, want string }{
		{"listing", e.listed(wiki.PageFilter{}), "companies/borealis"},
		{"listing with archived", e.listed(all), "companies/acme companies/borealis"},
		{"search", e.found("anvils", wiki.PageFilter{}), "companies/borealis"},
		{"search with archived", e.found("anvils", all), "companies/acme companies/borealis"},
	}
	for _, check := range checks {
		if check.got != check.want {
			e.Errorf("%s: got %q, want %q", check.what, check.got, check.want)
		}
	}
	list, err := e.ws.ListPages(e.ctx, all, wiki.ListRequest{})
	e.must(err)
	if !list.Items[0].Archived || list.Items[1].Archived {
		e.Errorf("the archived flag: %+v", list.Items)
	}
	// An archived page can still be read by slug, and its history is kept.
	if _, err := e.ws.PageBySlug(e.ctx, "companies/acme"); err != nil {
		e.Errorf("reading an archived page: %v", err)
	}

	change = prepared()
	change.Unarchive = []wiki.PageID{acme}
	e.commit(change)
	if got := e.listed(wiki.PageFilter{}); got != "companies/acme companies/borealis" {
		e.Errorf("after unarchiving: %q", got)
	}
	change = prepared()
	change.Archive = []wiki.PageID{newID[wiki.PageID]()}
	_, err = e.ws.Commit(e.ctx, change)
	e.wantCode(err, wiki.CodeNotFound)
}

func testRelations(e *env) {
	acme := e.createPage("companies/acme", "company", wiki.Content{})
	borealis := e.createPage("companies/borealis", "company", wiki.Content{})
	field := e.createPage("assets/field", "asset", wiki.Content{})

	// One change registers a source, cites it, and relates three pages.
	change := prepared()
	change.Sources = []wiki.Source{{Key: "10k", Title: "10-K"}}
	owns, partner := newID[wiki.RelationID](), newID[wiki.RelationID]()
	change.Relations = []wiki.Relation{
		{ID: owns, Type: "owns", From: acme, To: field, Properties: []byte(`{"share":0.5}`), ValidFrom: "2019-01-01", Note: "Operator.",
			Citations: []wiki.Citation{{Source: "10k", Locator: "p. 34"}, {Source: "10k", Locator: "p. 35"}}},
		{ID: partner, Type: "jv_partner", From: acme, To: borealis},
	}
	e.commit(change)

	got, err := e.ws.Relation(e.ctx, owns)
	e.must(err)
	if got.Type != "owns" || got.From != acme || got.To != field || !strings.Contains(string(got.Properties), "0.5") ||
		got.ValidFrom != "2019-01-01" || got.ValidTo != "" || got.Note != "Operator." || got.Created != change.ID || got.End != nil ||
		len(got.Citations) != 2 || got.Citations[1].Locator != "p. 35" {
		e.Errorf("relation: %+v", got)
	}
	count := func(filter wiki.RelationFilter) int {
		list, err := e.ws.Relations(e.ctx, filter, wiki.ListRequest{})
		e.must(err)
		return len(list.Items)
	}
	counts := []struct {
		what   string
		filter wiki.RelationFilter
		want   int
	}{
		{"all", wiki.RelationFilter{}, 2},
		{"from a page", wiki.RelationFilter{Page: acme}, 2},
		{"to a page", wiki.RelationFilter{Page: field}, 1},
		{"of a type", wiki.RelationFilter{Page: acme, Type: "jv_partner"}, 1},
		{"of a type nobody used", wiki.RelationFilter{Type: "leases"}, 0},
	}
	for _, check := range counts {
		if got := count(check.filter); got != check.want {
			e.Errorf("relations %s: got %d, want %d", check.what, got, check.want)
		}
	}
	list, err := e.ws.Relations(e.ctx, wiki.RelationFilter{Page: field}, wiki.ListRequest{})
	e.must(err)
	if len(list.Items[0].Citations) != 2 {
		e.Errorf("a listed relation should carry its citations: %+v", list.Items[0])
	}

	refused := []struct {
		what     string
		relation wiki.Relation
		code     wiki.Code
	}{
		{"an unknown source", wiki.Relation{Type: "owns", From: acme, To: field, Citations: []wiki.Citation{{Source: "nope"}}}, wiki.CodeUnknownSource},
		{"a page that does not exist", wiki.Relation{Type: "owns", From: acme, To: newID[wiki.PageID]()}, wiki.CodeNotFound},
	}
	for _, test := range refused {
		change := prepared()
		test.relation.ID = newID[wiki.RelationID]()
		change.Relations = []wiki.Relation{test.relation}
		if _, err := e.ws.Commit(e.ctx, change); !wiki.HasCode(err, test.code) {
			e.Errorf("a relation with %s: got %v, want %s", test.what, err, test.code)
		}
	}

	// End one relation with a date, and retract the other.
	end := func(ending wiki.RelationEnding) (wiki.PreparedChange, error) {
		change := prepared()
		change.EndRelations = []wiki.RelationEnding{ending}
		_, err := e.ws.Commit(e.ctx, change)
		return change, err
	}
	_, err = end(wiki.RelationEnding{Relation: owns, ValidTo: "2018-01-01", Reason: wiki.EndReasonEnded})
	e.wantCode(err, wiki.CodeValidationFailed)
	ending, err := end(wiki.RelationEnding{Relation: owns, ValidTo: "2024-06-30", Reason: wiki.EndReasonEnded})
	e.must(err)
	_, err = end(wiki.RelationEnding{Relation: partner, Reason: wiki.EndReasonRetracted})
	e.must(err)

	got, err = e.ws.Relation(e.ctx, owns)
	e.must(err)
	retracted, err := e.ws.Relation(e.ctx, partner)
	e.must(err)
	if got.End == nil || got.End.Change != ending.ID || got.End.Reason != wiki.EndReasonEnded || got.ValidTo != "2024-06-30" || got.ValidFrom != "2019-01-01" ||
		retracted.End == nil || retracted.End.Reason != wiki.EndReasonRetracted || retracted.ValidTo != "" {
		e.Errorf("after ending: %+v and %+v", got, retracted)
	}
	_, err = end(wiki.RelationEnding{Relation: owns, Reason: wiki.EndReasonEnded})
	e.wantCode(err, wiki.CodeConflict)
	_, err = end(wiki.RelationEnding{Relation: newID[wiki.RelationID](), Reason: wiki.EndReasonEnded})
	e.wantCode(err, wiki.CodeNotFound)
	if count(wiki.RelationFilter{}) != 0 || count(wiki.RelationFilter{IncludeEnded: true}) != 2 {
		e.Errorf("ended relations should be listed only on request")
	}

	// Relations page in the order they were made.
	change = prepared()
	for range 5 {
		change.Relations = append(change.Relations, wiki.Relation{ID: newID[wiki.RelationID](), Type: "owns", From: acme, To: field})
	}
	e.commit(change)
	var seen []wiki.RelationID
	request := wiki.ListRequest{Limit: 2}
	for {
		list, err := e.ws.Relations(e.ctx, wiki.RelationFilter{}, request)
		e.must(err)
		for _, relation := range list.Items {
			seen = append(seen, relation.ID)
		}
		if list.NextCursor == "" {
			break
		}
		request.Cursor = list.NextCursor
	}
	if len(seen) != 5 {
		e.Fatalf("paging found %d relations, want 5", len(seen))
	}
	for i, relation := range change.Relations {
		if seen[i] != relation.ID {
			e.Errorf("relation %d is out of order", i)
		}
	}
}

func testRelationsAsOf(e *env) {
	acme := e.createPage("companies/acme", "company", wiki.Content{})
	borealis := e.createPage("companies/borealis", "company", wiki.Content{})
	field := e.createPage("assets/field", "asset", wiki.Content{})

	// Acme owned the field from 2019 until it sold it to Borealis in mid 2024.
	// A partnership was recorded by mistake. An older claim to the field was
	// ended without a date. A sale to come is already on record.
	ids := map[wiki.RelationID]string{}
	relation := func(name string, relation wiki.Relation) wiki.Relation {
		relation.ID = newID[wiki.RelationID]()
		ids[relation.ID] = name
		return relation
	}
	sold := relation("sold", wiki.Relation{Type: "owns", From: acme, To: field, ValidFrom: "2019-01-01"})
	bought := relation("bought", wiki.Relation{Type: "owns", From: borealis, To: field, ValidFrom: "2024-06-30"})
	mistake := relation("mistake", wiki.Relation{Type: "jv_partner", From: acme, To: borealis})
	undated := relation("undated", wiki.Relation{Type: "jv_partner", From: borealis, To: field})
	planned := relation("planned", wiki.Relation{Type: "owns", From: acme, To: field, ValidFrom: "2030-01-01", ValidTo: "2031-01-01"})
	change := prepared()
	change.Relations = []wiki.Relation{sold, bought, mistake, undated, planned}
	e.commit(change)

	change = prepared()
	// The end is recorded late in the evening of 10 March, west of Greenwich.
	// The day that counts is the one in UTC, which is 11 March.
	change.CreatedAt = time.Date(2025, 3, 10, 22, 0, 0, 0, time.FixedZone("", -5*60*60))
	change.EndRelations = []wiki.RelationEnding{
		{Relation: sold.ID, ValidTo: "2024-06-30", Reason: wiki.EndReasonEnded},
		{Relation: mistake.ID, Reason: wiki.EndReasonRetracted},
		{Relation: undated.ID, Reason: wiki.EndReasonEnded},
	}
	e.commit(change)

	held := func(filter wiki.RelationFilter) string {
		e.Helper()
		list, err := e.ws.Relations(e.ctx, filter, wiki.ListRequest{})
		e.must(err)
		var names []string
		for _, relation := range list.Items {
			names = append(names, ids[relation.ID])
		}
		sort.Strings(names)
		return strings.Join(names, " ")
	}
	for _, test := range []struct {
		day  wiki.Date
		want string
	}{
		{"2018-12-31", "undated"},        // an unknown start is early enough
		{"2019-01-01", "sold undated"},   // the first day counts
		{"2024-06-29", "sold undated"},   // an ended relation held then
		{"2024-06-30", "bought undated"}, // valid_to is the first day it no longer held
		{"2025-03-11", "bought undated"}, // it may have held until its end was recorded
		{"2025-03-12", "bought"},         // and not after
		{"2030-06-01", "bought planned"}, // a relation yet to begin
		{"2031-01-01", "bought"},         // and one that has run out, though nobody ended it
	} {
		if got := held(wiki.RelationFilter{AsOf: test.day}); got != test.want {
			e.Errorf("as of %s: got %q, want %q", test.day, got, test.want)
		}
		// Asking for ended relations as well changes nothing: a day already
		// looks through them, and a retracted relation never held.
		if got := held(wiki.RelationFilter{AsOf: test.day, IncludeEnded: true}); got != test.want {
			e.Errorf("as of %s with ended relations: got %q, want %q", test.day, got, test.want)
		}
	}
	if got := held(wiki.RelationFilter{AsOf: "2019-01-01", Type: "owns"}); got != "sold" {
		e.Errorf("as of a day, by type: %q", got)
	}
	if got := held(wiki.RelationFilter{AsOf: "2024-06-29", Page: acme}); got != "sold" {
		e.Errorf("as of a day, by page: %q", got)
	}
	if got := held(wiki.RelationFilter{}); got != "bought planned" {
		e.Errorf("current relations: %q", got)
	}
	_, err := e.ws.Relations(e.ctx, wiki.RelationFilter{AsOf: "2024-02-30"}, wiki.ListRequest{})
	e.wantCode(err, wiki.CodeValidationFailed)
}

func testSources(e *env) {
	put := func(sources ...wiki.Source) wiki.PreparedChange {
		change := prepared()
		change.Sources = sources
		e.commit(change)
		return change
	}
	put(wiki.Source{Key: "b", Title: "B", ExternalRef: "doc:7", Version: "v1"}, wiki.Source{Key: "a", Title: "A"}, wiki.Source{Key: "c", Title: "C"})
	// Putting a key again brings its title and metadata up to date and fills in
	// what was empty. What is left out is kept.
	put(wiki.Source{Key: "b", Title: "B, revised", URI: "https://example.com/b", Metadata: []byte(`{"pages": 12}`)})
	put(wiki.Source{Key: "b", Title: "B, revised twice"})
	source, err := e.ws.Source(e.ctx, "b")
	e.must(err)
	if source.Title != "B, revised twice" || source.Version != "v1" || source.ExternalRef != "doc:7" || source.URI != "https://example.com/b" || !strings.Contains(string(source.Metadata), "12") {
		e.Errorf("an updated source: %+v", source)
	}

	// A key names one document for good. A put that would make it name another
	// fails, and takes the rest of its change with it.
	for _, other := range []wiki.Source{
		{Key: "b", Title: "B", Version: "v2"},
		{Key: "b", Title: "B", ExternalRef: "doc:8"},
		{Key: "b", Title: "B", URI: "https://example.com/other"},
	} {
		change := prepared()
		change.Sources = []wiki.Source{{Key: "d", Title: "D"}, other}
		_, err := e.ws.Commit(e.ctx, change)
		e.wantCode(err, wiki.CodeSourceMismatch)
	}
	if _, err := e.ws.Source(e.ctx, "d"); !wiki.HasCode(err, wiki.CodeNotFound) {
		e.Errorf("a refused change left a source behind: %v", err)
	}
	if kept, err := e.ws.Source(e.ctx, "b"); err != nil || kept.Title != source.Title || kept.URI != source.URI || kept.ExternalRef != source.ExternalRef || kept.Version != source.Version {
		e.Errorf("a refused put changed the source: %+v, %v", kept, err)
	}
	_, err = e.ws.Source(e.ctx, "z")
	e.wantCode(err, wiki.CodeNotFound)

	first, err := e.ws.ListSources(e.ctx, wiki.ListRequest{Limit: 2})
	e.must(err)
	rest, err := e.ws.ListSources(e.ctx, wiki.ListRequest{Limit: 2, Cursor: first.NextCursor})
	e.must(err)
	if len(first.Items) != 2 || first.Items[0].Key != "a" || first.Items[1].Key != "b" || len(rest.Items) != 1 || rest.Items[0].Key != "c" || rest.NextCursor != "" {
		e.Errorf("sources in pages: %+v then %+v", first, rest)
	}

	change := prepared()
	change.Sources = []wiki.Source{{Key: "untitled"}}
	_, err = e.ws.Commit(e.ctx, change)
	e.wantCode(err, wiki.CodeValidationFailed)
}

// filing registers a document and two passages in it, cites them from a page
// and a relation, all in one change, and returns the page.
func (e *env) filing() wiki.PageID {
	e.Helper()
	change := prepared()
	change.Sources = []wiki.Source{{Key: "acme-10k", Title: "Acme 10-K", URI: "https://example.com/acme-10k"}}
	change.Passages = []wiki.PassageRecord{
		{Key: "acme-10k/customers", Source: "acme-10k", Locator: "Note 10", Quote: "One customer was 14% of revenue.", Prefix: "In 2025, ",
			ExternalRef: "highlight:1", Version: "sha256:aa", URI: "https://example.com/h/1"},
		{Key: "acme-10k/debt", Source: "acme-10k", Locator: "Note 7", ExternalRef: "highlight:2"},
	}
	acme := addPage(&change, "acme", "company", wiki.Content{Title: "Acme"})
	field := addPage(&change, "north-field", "asset", wiki.Content{Title: "North Field"})
	change.Revisions[0].Citations = []wiki.Citation{{Source: "acme-10k/customers"}, {Source: "acme-10k", Locator: "p. 3"}, {Source: "acme-10k/debt", Locator: "table 2"}}
	change.Relations = []wiki.Relation{{ID: newID[wiki.RelationID](), Type: "owns", From: acme, To: field, Citations: []wiki.Citation{{Source: "acme-10k/debt"}}}}
	e.commit(change)
	return acme
}

func (e *env) passage(key string) wiki.PassageRecord {
	e.Helper()
	passage, err := e.ws.Passage(e.ctx, key)
	e.must(err)
	return passage
}

func testPassages(e *env) {
	acme := e.filing()
	customers := wiki.PassageRecord{
		Key: "acme-10k/customers", Source: "acme-10k", Locator: "Note 10", Quote: "One customer was 14% of revenue.", Prefix: "In 2025, ",
		ExternalRef: "highlight:1", Version: "sha256:aa", URI: "https://example.com/h/1",
	}
	if got := e.passage("acme-10k/customers"); got != customers {
		e.Errorf("a passage read back: %+v", got)
	}

	// A passage and a document share one space of keys, and are read apart.
	_, err := e.ws.Source(e.ctx, "acme-10k/customers")
	e.wantCode(err, wiki.CodeNotFound)
	_, err = e.ws.Passage(e.ctx, "acme-10k")
	e.wantCode(err, wiki.CodeNotFound)
	_, err = e.ws.Passage(e.ctx, "acme-10k/nothing")
	e.wantCode(err, wiki.CodeNotFound)
	other := prepared()
	other.Sources = []wiki.Source{{Key: "acme-10q", Title: "Acme 10-Q"}}
	e.commit(other)
	sources, err := e.ws.ListSources(e.ctx, wiki.ListRequest{})
	e.must(err)
	stats, err := e.ws.Stats(e.ctx)
	e.must(err)
	if len(sources.Items) != 2 || sources.Items[0].Key != "acme-10k" || sources.Items[1].Key != "acme-10q" || stats.Sources != 2 {
		e.Errorf("documents: %+v, counted %d", sources.Items, stats.Sources)
	}
	first, err := e.ws.Passages(e.ctx, "acme-10k", wiki.ListRequest{Limit: 1})
	e.must(err)
	rest, err := e.ws.Passages(e.ctx, "acme-10k", wiki.ListRequest{Limit: 1, Cursor: first.NextCursor})
	e.must(err)
	if len(first.Items) != 1 || first.Items[0] != customers || len(rest.Items) != 1 || rest.Items[0].Key != "acme-10k/debt" || rest.NextCursor != "" {
		e.Errorf("passages in pages: %+v then %+v", first, rest)
	}
	if none, err := e.ws.Passages(e.ctx, "acme-10k/customers", wiki.ListRequest{}); err != nil || len(none.Items) != 0 {
		e.Errorf("a passage has no passages: %+v, %v", none, err)
	}

	// Citations hold a passage's key as they hold a document's.
	cited, err := e.ws.Citations(e.ctx, acme, 1)
	e.must(err)
	if want := []wiki.Citation{{Source: "acme-10k/customers"}, {Source: "acme-10k", Locator: "p. 3"}, {Source: "acme-10k/debt", Locator: "table 2"}}; !slices.Equal(cited, want) {
		e.Errorf("citations of the page: %+v", cited)
	}
	relations, err := e.ws.Relations(e.ctx, wiki.RelationFilter{Page: acme}, wiki.ListRequest{})
	e.must(err)
	if len(relations.Items) != 1 || !slices.Equal(relations.Items[0].Citations, []wiki.Citation{{Source: "acme-10k/debt"}}) {
		e.Errorf("citations of the relation: %+v", relations.Items)
	}

	// Each put comes with a source of its own, which is written if and only if
	// the passages are.
	puts := 0
	put := func(passages ...wiki.PassageRecord) error {
		e.Helper()
		puts++
		beside := fmt.Sprintf("beside-%d", puts)
		change := prepared()
		change.Sources = []wiki.Source{{Key: beside, Title: "Written with the passages, or not at all"}}
		change.Passages = passages
		_, err := e.ws.Commit(e.ctx, change)
		if _, found := e.ws.Source(e.ctx, beside); (found == nil) != (err == nil) {
			e.Errorf("a change was not whole: it returned %v, and its source: %v", err, found)
		}
		return err
	}
	// Putting a passage again fills in what was empty, replaces the locator,
	// and keeps the rest, the link included.
	e.must(put(customers))
	e.must(put(
		wiki.PassageRecord{Key: "acme-10k/debt", Source: "acme-10k", Locator: "Note 7, p. 80", Quote: "The loan matures in 2029.", Suffix: " Interest", URI: "https://example.com/h/2"},
		wiki.PassageRecord{Key: "acme-10k/customers", Source: "acme-10k", Locator: "Note 10", ExternalRef: "highlight:1", URI: "https://example.com/other"},
	))
	debt := wiki.PassageRecord{
		Key: "acme-10k/debt", Source: "acme-10k", Locator: "Note 7, p. 80", Quote: "The loan matures in 2029.", Suffix: " Interest",
		ExternalRef: "highlight:2", URI: "https://example.com/h/2",
	}
	if got := e.passage("acme-10k/debt"); got != debt {
		e.Errorf("a passage filled in: %+v", got)
	}
	if got := e.passage("acme-10k/customers"); got != customers {
		e.Errorf("a passage put again with less: %+v", got)
	}

	// A key names one piece of evidence in one document, for good.
	e.must(put(wiki.PassageRecord{Key: "acme-10q/cash", Source: "acme-10q", Locator: "p. 2", Quote: "Cash was $40 million."}))
	for _, other := range []wiki.PassageRecord{
		{Key: "acme-10k/customers", Source: "acme-10k", Locator: "Note 10", Quote: "One customer was 41% of revenue."},
		{Key: "acme-10k/customers", Source: "acme-10k", Locator: "Note 10", Quote: customers.Quote, Prefix: "In 2024, "},
		{Key: "acme-10k/debt", Source: "acme-10k", Locator: "Note 7", Quote: debt.Quote, Suffix: " Fees"},
		{Key: "acme-10k/customers", Source: "acme-10k", Locator: "Note 10", ExternalRef: "highlight:9"},
		{Key: "acme-10k/customers", Source: "acme-10k", Locator: "Note 10", ExternalRef: "highlight:1", Version: "sha256:bb"},
		{Key: "acme-10k/customers", Source: "acme-10q", Locator: "Note 10", ExternalRef: "highlight:1"},
		// A document's key cannot become a passage's.
		{Key: "acme-10q", Source: "acme-10k", Locator: "p. 1", Quote: "x"},
	} {
		e.wantCode(put(wiki.PassageRecord{Key: "acme-10k/new", Source: "acme-10k", Locator: "p. 1", Quote: "x"}, other), wiki.CodeSourceMismatch)
	}
	// Nor a passage's key a document's.
	change := prepared()
	change.Sources = []wiki.Source{{Key: "acme-10k/debt", Title: "Debt"}}
	_, err = e.ws.Commit(e.ctx, change)
	e.wantCode(err, wiki.CodeSourceMismatch)

	// A passage is part of a registered document, not of another passage.
	e.wantCode(put(wiki.PassageRecord{Key: "nowhere/x", Source: "nowhere", Locator: "p. 1", Quote: "x"}), wiki.CodeUnknownSource)
	e.wantCode(put(wiki.PassageRecord{Key: "acme-10k/debt/x", Source: "acme-10k/debt", Locator: "p. 1", Quote: "x"}), wiki.CodeValidationFailed)
	e.wantCode(put(
		wiki.PassageRecord{Key: "acme-10k/new", Source: "acme-10k", Locator: "p. 1", Quote: "x"},
		wiki.PassageRecord{Key: "acme-10k/new/x", Source: "acme-10k/new", Locator: "p. 1", Quote: "x"},
	), wiki.CodeValidationFailed)
	// It needs a locator, and its words or a reference to say which passage it is.
	for _, short := range []wiki.PassageRecord{
		{Key: "acme-10k/new", Source: "acme-10k", Quote: "x"},
		{Key: "acme-10k/new", Source: "acme-10k", Locator: "p. 1"},
		{Key: "acme-10k/new", Locator: "p. 1", Quote: "x"},
		{Source: "acme-10k", Locator: "p. 1", Quote: "x"},
	} {
		e.wantCode(put(short), wiki.CodeValidationFailed)
	}
	// One change registers a key once.
	e.wantCode(put(
		wiki.PassageRecord{Key: "acme-10k/new", Source: "acme-10k", Locator: "p. 1", Quote: "x"},
		wiki.PassageRecord{Key: "acme-10k/new", Source: "acme-10k", Locator: "p. 1", Quote: "x"},
	), wiki.CodeValidationFailed)
	change = prepared()
	change.Sources = []wiki.Source{{Key: "twice", Title: "Twice"}}
	change.Passages = []wiki.PassageRecord{{Key: "twice", Source: "acme-10k", Locator: "p. 1", Quote: "x"}}
	_, err = e.ws.Commit(e.ctx, change)
	e.wantCode(err, wiki.CodeValidationFailed)

	// None of the refused changes registered anything, and a citation of a
	// key that names nothing is still refused.
	for _, key := range []string{"acme-10k/new", "acme-10k/new/x", "nowhere/x", "twice"} {
		if _, err := e.ws.Passage(e.ctx, key); !wiki.HasCode(err, wiki.CodeNotFound) {
			e.Errorf("a refused change left the passage %s: %v", key, err)
		}
		if _, err := e.ws.Source(e.ctx, key); !wiki.HasCode(err, wiki.CodeNotFound) {
			e.Errorf("a refused change left the key %s: %v", key, err)
		}
	}
	change = prepared()
	addEdit(&change, acme, 2, wiki.Content{})
	change.Revisions[0].Citations = []wiki.Citation{{Source: "acme-10k/new"}}
	_, err = e.ws.Commit(e.ctx, change)
	e.wantCode(err, wiki.CodeUnknownSource)
	if got := e.passage("acme-10k/customers"); got != customers {
		e.Errorf("the refused puts changed a passage: %+v", got)
	}

	// Another wiki sees none of it, and can use the same keys.
	_, second := e.newWiki("other")
	if _, err := second.Passage(e.ctx, "acme-10k/customers"); !wiki.HasCode(err, wiki.CodeNotFound) {
		e.Errorf("a passage read from another wiki: %v", err)
	}
	elsewhere := prepared()
	elsewhere.Sources = []wiki.Source{{Key: "acme-10k/customers", Title: "A document here"}}
	if _, err := second.Commit(e.ctx, elsewhere); err != nil {
		e.Errorf("the key is free in another wiki: %v", err)
	}
	if got := e.passage("acme-10k/customers"); got != customers {
		e.Errorf("another wiki changed a passage: %+v", got)
	}
}

func testPassageLinks(e *env) {
	acme := e.filing()
	repair := func(links ...wiki.PassageURIChange) (wiki.ChangeResult, error) {
		change := prepared()
		change.Reason = "The viewer moved"
		change.Sources = []wiki.Source{{Key: "beside", Title: "Written with the repair, or not at all"}}
		change.PassageURIs = links
		change.Result.PassageURIs = links
		return e.ws.Commit(e.ctx, change)
	}
	moved := wiki.PassageURIChange{Passage: "acme-10k/customers", From: "https://example.com/h/1", To: "https://example.com/highlights/1"}
	added := wiki.PassageURIChange{Passage: "acme-10k/debt", To: "https://example.com/highlights/2"}
	before := e.passage("acme-10k/customers")
	_, err := repair(moved, added)
	e.must(err)

	// Only the link changed, and no page was touched to change it.
	before.URI = moved.To
	if got := e.passage("acme-10k/customers"); got != before {
		e.Errorf("a repaired passage: %+v", got)
	}
	if got := e.passage("acme-10k/debt"); got.URI != added.To || got.ExternalRef != "highlight:2" {
		e.Errorf("a passage given its first link: %+v", got)
	}
	page, err := e.ws.Page(e.ctx, acme)
	e.must(err)
	cited, err := e.ws.Citations(e.ctx, acme, 1)
	e.must(err)
	if page.Revision != 1 || len(cited) != 3 || cited[0].Source != "acme-10k/customers" {
		e.Errorf("the page after a repair: revision %d, citations %+v", page.Revision, cited)
	}
	// The change feed keeps both links.
	feed := e.feed()
	if last := feed[len(feed)-1]; last.Reason != "The viewer moved" || !slices.Equal(last.PassageURIs, []wiki.PassageURIChange{moved, added}) {
		e.Errorf("the repair as recorded: %+v", last)
	}

	// A repair planned against a link that has since changed is a conflict, and
	// takes its whole change with it.
	_, err = repair(wiki.PassageURIChange{Passage: "acme-10k/debt", From: added.To, To: "https://example.com/x"}, wiki.PassageURIChange{Passage: "acme-10k/customers", From: moved.From, To: "https://example.com/y"})
	e.wantCode(err, wiki.CodeConflict)
	var conflict *wiki.Error
	if errors.As(err, &conflict); conflict.Details["current_uri"] != moved.To || conflict.Details["passage"] != "acme-10k/customers" {
		e.Errorf("conflict: %+v", conflict)
	}
	_, err = repair(wiki.PassageURIChange{Passage: "acme-10k/nothing", To: "https://example.com/x"})
	e.wantCode(err, wiki.CodeNotFound)
	_, err = repair(wiki.PassageURIChange{Passage: "acme-10k", To: "https://example.com/x"})
	e.wantCode(err, wiki.CodeNotFound)
	for _, malformed := range [][]wiki.PassageURIChange{
		{{Passage: "acme-10k/debt", From: added.To, To: added.To}},
		{{From: "a", To: "b"}},
		{{Passage: "acme-10k/debt", From: added.To, To: "https://example.com/x"}, {Passage: "acme-10k/debt", From: "https://example.com/x", To: "https://example.com/y"}},
	} {
		_, err = repair(malformed...)
		e.wantCode(err, wiki.CodeValidationFailed)
	}
	if e.passage("acme-10k/debt").URI != added.To || e.passage("acme-10k/customers").URI != moved.To {
		e.Error("a refused repair changed a link")
	}
	if _, err := e.ws.Source(e.ctx, "beside"); err != nil {
		e.Errorf("the first repair's change was not whole: %v", err)
	}
	if sources, err := e.ws.ListSources(e.ctx, wiki.ListRequest{}); err != nil || len(sources.Items) != 2 {
		e.Errorf("a refused repair left something behind: %+v, %v", sources, err)
	}

	// A link can be removed.
	_, err = repair(wiki.PassageURIChange{Passage: "acme-10k/customers", From: moved.To})
	e.must(err)
	before.URI = ""
	if got := e.passage("acme-10k/customers"); got != before {
		e.Errorf("a passage with its link removed: %+v", got)
	}
}

func testIsolation(e *env) {
	_, other := e.newWiki("other")
	change := prepared()
	change.Sources = []wiki.Source{{Key: "10k", Title: "10-K"}}
	acme := addPage(&change, "companies/acme", "company", wiki.Content{Title: "Acme", Body: "Sells anvils."})
	change.Pages[0].ExternalIDs = []wiki.ExternalID{{Scheme: "cik", Value: "1"}}
	relation := newID[wiki.RelationID]()
	change.Relations = []wiki.Relation{{ID: relation, Type: "jv_partner", From: acme, To: acme}}
	e.commit(change)

	// Through the other wiki, none of it exists.
	_, err := other.Page(e.ctx, acme)
	e.wantCode(err, wiki.CodeNotFound)
	_, err = other.PageBySlug(e.ctx, "companies/acme")
	e.wantCode(err, wiki.CodeNotFound)
	_, err = other.PageByExternalID(e.ctx, wiki.ExternalID{Scheme: "cik", Value: "1"})
	e.wantCode(err, wiki.CodeNotFound)
	_, err = other.Revision(e.ctx, acme, 1)
	e.wantCode(err, wiki.CodeNotFound)
	_, err = other.Relation(e.ctx, relation)
	e.wantCode(err, wiki.CodeNotFound)
	_, err = other.Source(e.ctx, "10k")
	e.wantCode(err, wiki.CodeNotFound)

	pages, err := other.ListPages(e.ctx, wiki.PageFilter{}, wiki.ListRequest{})
	e.must(err)
	hits, err := other.Search(e.ctx, "anvils", wiki.PageFilter{}, wiki.ListRequest{})
	e.must(err)
	named, err := other.PagesByName(e.ctx, "Acme")
	e.must(err)
	relations, err := other.Relations(e.ctx, wiki.RelationFilter{IncludeEnded: true}, wiki.ListRequest{})
	e.must(err)
	history, err := other.History(e.ctx, acme, wiki.ListRequest{})
	e.must(err)
	changes, err := other.Changes(e.ctx, 0, 0)
	e.must(err)
	if len(pages.Items)+len(hits.Items)+len(named)+len(relations.Items)+len(history.Items)+len(changes) != 0 {
		e.Errorf("one wiki can see another's data")
	}

	// And it cannot write to it.
	attempts := map[string]func(*wiki.PreparedChange){
		"edit":    func(c *wiki.PreparedChange) { addEdit(c, acme, 2, wiki.Content{}) },
		"move":    func(c *wiki.PreparedChange) { c.Moves = []wiki.PageMove{{Page: acme, NewSlug: "x"}} },
		"archive": func(c *wiki.PreparedChange) { c.Archive = []wiki.PageID{acme} },
		"relate": func(c *wiki.PreparedChange) {
			c.Relations = []wiki.Relation{{ID: newID[wiki.RelationID](), Type: "jv_partner", From: acme, To: acme}}
		},
		"end": func(c *wiki.PreparedChange) {
			c.EndRelations = []wiki.RelationEnding{{Relation: relation, Reason: wiki.EndReasonEnded}}
		},
		"expect": func(c *wiki.PreparedChange) { c.Expect = []wiki.Expectation{{Page: acme, Revision: 1}} },
		"cite": func(c *wiki.PreparedChange) {
			addPage(c, "a", "company", wiki.Content{})
			c.Revisions[0].Citations = []wiki.Citation{{Source: "10k"}}
		},
	}
	for name, attempt := range attempts {
		change := prepared()
		attempt(&change)
		_, err := other.Commit(e.ctx, change)
		if !wiki.HasCode(err, wiki.CodeNotFound) && !wiki.HasCode(err, wiki.CodeUnknownSource) {
			e.Errorf("%s across wikis: got %v", name, err)
		}
	}
	// A link in the other wiki to the same slug stays wanted.
	change = prepared()
	linker := addPage(&change, "companies/linker", "company", wiki.Content{}, "companies/acme")
	_, err = other.Commit(e.ctx, change)
	e.must(err)
	links, err := other.Links(e.ctx, linker)
	e.must(err)
	if len(links) != 1 || !links[0].To.IsZero() {
		e.Errorf("a link reached a page in another wiki: %+v", links)
	}
	// Each wiki counts its own changes.
	if feed := e.feed(); len(feed) != 1 || feed[0].Seq != 1 {
		e.Errorf("the first wiki's feed: %+v", feed)
	}
}

func testHistory(e *env) {
	id := e.createPage("companies/acme", "company", wiki.Content{})
	for number := 2; number <= 5; number++ {
		change := prepared()
		change.Reason = fmt.Sprintf("edit %d", number)
		change.Principal = wiki.Principal{Actor: "ana", Agent: "reviewer"}
		addEdit(&change, id, number, wiki.Content{})
		e.commit(change)
	}
	var numbers []int
	request := wiki.ListRequest{Limit: 2}
	for {
		list, err := e.ws.History(e.ctx, id, request)
		e.must(err)
		for _, revision := range list.Items {
			numbers = append(numbers, revision.Number)
			if revision.Number == 5 && (revision.Actor != "ana" || revision.Agent != "reviewer" || revision.Reason != "edit 5" || revision.CreatedAt.IsZero() || revision.Change.IsZero()) {
				e.Errorf("history entry: %+v", revision)
			}
		}
		if list.NextCursor == "" {
			break
		}
		request.Cursor = list.NextCursor
	}
	if fmt.Sprint(numbers) != "[5 4 3 2 1]" {
		e.Errorf("history: %v", numbers)
	}
}

func testPaging(e *env) {
	for _, name := range []string{"e", "c", "a", "d", "b"} {
		e.createPage("companies/"+name, "company", wiki.Content{})
	}
	e.createPage("assets/z", "asset", wiki.Content{})
	var seen []string
	request := wiki.ListRequest{Limit: 2}
	for {
		list, err := e.ws.ListPages(e.ctx, wiki.PageFilter{Prefix: "companies/"}, request)
		e.must(err)
		if len(list.Items) > 2 {
			e.Fatalf("a page of %d items with a limit of 2", len(list.Items))
		}
		for _, page := range list.Items {
			seen = append(seen, strings.TrimPrefix(page.Slug, "companies/"))
		}
		if list.NextCursor == "" {
			break
		}
		request.Cursor = list.NextCursor
	}
	if strings.Join(seen, "") != "abcde" {
		e.Errorf("paged through %v", seen)
	}
	if got := e.listed(wiki.PageFilter{Kind: "asset"}); got != "assets/z" {
		e.Errorf("by kind: %q", got)
	}
	// A prefix is text, with no wildcards.
	if got := e.listed(wiki.PageFilter{Prefix: "companies_"}); got != "" {
		e.Errorf("a prefix with an underscore matched %q", got)
	}

	_, err := e.ws.ListPages(e.ctx, wiki.PageFilter{}, wiki.ListRequest{Cursor: "not a cursor"})
	e.wantCode(err, wiki.CodeValidationFailed)
	_, err = e.ws.ListPages(e.ctx, wiki.PageFilter{}, wiki.ListRequest{Limit: -1})
	e.wantCode(err, wiki.CodeValidationFailed)
	_, err = e.ws.ListPages(e.ctx, wiki.PageFilter{}, wiki.ListRequest{Limit: 100000})
	e.wantCode(err, wiki.CodeLimitExceeded)
	empty, err := e.ws.ListPages(e.ctx, wiki.PageFilter{Kind: "nothing"}, wiki.ListRequest{})
	e.must(err)
	if empty.Items == nil || len(empty.Items) != 0 {
		e.Errorf("an empty list should be empty, not nil: %#v", empty.Items)
	}
}

func testSearch(e *env) {
	e.createPage("companies/acme", "company", wiki.Content{
		Title: "Acme", Aliases: []string{"Acme Petroleum"}, Summary: "An energy company.", Body: "Acme operates offshore gas fields.", Tags: []string{"hydrocarbons"},
	})
	e.createPage("assets/north-field", "asset", wiki.Content{Title: "North Field", Body: "An offshore gas field."})
	cases := []struct {
		what, query string
		filter      wiki.PageFilter
		want        string
	}{
		{"a word in two bodies", "offshore", wiki.PageFilter{}, "assets/north-field companies/acme"},
		{"a word in another form", "operating", wiki.PageFilter{}, "companies/acme"},
		{"a title", "north field", wiki.PageFilter{}, "assets/north-field"},
		{"an alias", "petroleum", wiki.PageFilter{}, "companies/acme"},
		{"a summary", "energy", wiki.PageFilter{}, "companies/acme"},
		{"a tag", "hydrocarbons", wiki.PageFilter{}, "companies/acme"},
		{"every word is needed", "offshore acme", wiki.PageFilter{}, "companies/acme"},
		{"by kind", "offshore", wiki.PageFilter{Kind: "asset"}, "assets/north-field"},
		{"by prefix", "offshore", wiki.PageFilter{Prefix: "companies/"}, "companies/acme"},
		{"by tag", "offshore", wiki.PageFilter{Tag: "hydrocarbons"}, "companies/acme"},
		{"a word nobody wrote", "zeppelin", wiki.PageFilter{}, ""},
		{"nothing typed", "   ", wiki.PageFilter{}, ""},
	}
	for _, test := range cases {
		if got := e.found(test.query, test.filter); got != test.want {
			e.Errorf("searching for %s (%q): got %q, want %q", test.what, test.query, got, test.want)
		}
	}
	// Whatever a caller types is a search, never a syntax error.
	for _, query := range []string{`"unclosed`, `gas AND (`, `title:acme`, `north-field`, `a* OR -b NEAR(c)`, `'; DROP TABLE pages; --`} {
		if _, err := e.ws.Search(e.ctx, query, wiki.PageFilter{}, wiki.ListRequest{}); err != nil {
			e.Errorf("searching for %q: %v", query, err)
		}
	}

	hits, err := e.ws.Search(e.ctx, "operates", wiki.PageFilter{}, wiki.ListRequest{})
	e.must(err)
	if len(hits.Items) != 1 || hits.Items[0].Title != "Acme" || hits.Items[0].Revision != 1 || !strings.Contains(hits.Items[0].Snippet, "operates") {
		e.Errorf("a hit: %+v", hits.Items)
	}
	first, err := e.ws.Search(e.ctx, "offshore", wiki.PageFilter{}, wiki.ListRequest{Limit: 1})
	e.must(err)
	second, err := e.ws.Search(e.ctx, "offshore", wiki.PageFilter{}, wiki.ListRequest{Limit: 1, Cursor: first.NextCursor})
	e.must(err)
	if len(first.Items) != 1 || len(second.Items) != 1 || first.Items[0].Slug == second.Items[0].Slug || second.NextCursor != "" {
		e.Errorf("search in pages: %+v then %+v", first, second)
	}
}

func testChangeFeed(e *env) {
	for i, slug := range []string{"companies/a", "companies/b", "companies/c"} {
		change := prepared()
		change.Reason = fmt.Sprintf("create %d", i+1)
		change.Result.Warnings = []wiki.Warning{{Code: "wanted_page", Message: "x", Page: slug}}
		addPage(&change, slug, "company", wiki.Content{})
		e.commit(change)
	}
	feed := e.feed()
	if len(feed) != 3 {
		e.Fatalf("the feed has %d changes", len(feed))
	}
	for i, record := range feed {
		if record.Seq != int64(i+1) || record.Reason != fmt.Sprintf("create %d", i+1) || record.Actor != "marc" || record.Agent != "claude" ||
			record.Change.IsZero() || record.CreatedAt.IsZero() || len(record.Pages) != 1 || !record.Pages[0].Created || len(record.Warnings) != 1 || record.Replayed {
			e.Errorf("record %d: %+v", i, record)
		}
	}
	after, err := e.ws.Changes(e.ctx, 2, 10)
	e.must(err)
	limited, err := e.ws.Changes(e.ctx, 0, 2)
	e.must(err)
	if len(after) != 1 || after[0].Seq != 3 || len(limited) != 2 || limited[1].Seq != 2 {
		e.Errorf("after 2: %d changes, limited to 2: %d changes", len(after), len(limited))
	}
}

func testConcurrentEdits(e *env) {
	id := e.createPage("companies/acme", "company", wiki.Content{})
	const writers = 8
	results := make(chan error, writers)
	for i := range writers {
		go func() { results <- e.edit(id, 2, wiki.Content{Body: fmt.Sprintf("writer %d", i)}) }()
	}
	var won int
	for range writers {
		err := <-results
		switch {
		case err == nil:
			won++
		case !wiki.HasCode(err, wiki.CodeConflict):
			e.Errorf("a losing writer got %v, want a conflict", err)
		}
	}
	page, err := e.ws.Page(e.ctx, id)
	e.must(err)
	if won != 1 || page.Revision != 2 {
		e.Errorf("%d writers won, and the page is at revision %d", won, page.Revision)
	}
}

func testConcurrentCreateWiki(e *env) {
	const writers = 8
	results := make(chan error, writers)
	for range writers {
		go func() {
			_, err := e.store.CreateWiki(e.ctx, "shared", "Shared")
			results <- err
		}()
	}
	var won int
	for range writers {
		err := <-results
		switch {
		case err == nil:
			won++
		case !wiki.HasCode(err, wiki.CodeAlreadyExists):
			e.Errorf("a losing CreateWiki got %v, want already_exists", err)
		}
	}
	if won != 1 {
		e.Errorf("%d writers created the wiki, want 1", won)
	}
}

// Several writers register one new key at the same moment, each as a different
// version of a document. One wins, and the key names its version for good.
func testConcurrentSources(e *env) {
	const writers = 8
	type outcome struct {
		version string
		err     error
	}
	results := make(chan outcome, writers)
	for i := range writers {
		go func() {
			change := prepared()
			version := fmt.Sprintf("v%d", i)
			change.Sources = []wiki.Source{{Key: "acme-10k", Title: "Acme 10-K", Version: version}}
			_, err := e.ws.Commit(e.ctx, change)
			results <- outcome{version, err}
		}()
	}
	var winners []string
	for range writers {
		result := <-results
		switch {
		case result.err == nil:
			winners = append(winners, result.version)
		case !wiki.HasCode(result.err, wiki.CodeSourceMismatch):
			e.Errorf("a losing writer got %v, want a source mismatch", result.err)
		}
	}
	source, err := e.ws.Source(e.ctx, "acme-10k")
	e.must(err)
	if len(winners) != 1 || source.Version != winners[0] {
		e.Errorf("writers %v won, and the source has version %q", winners, source.Version)
	}
}

func testConcurrentPassages(e *env) {
	change := prepared()
	change.Sources = []wiki.Source{{Key: "acme-10k", Title: "Acme 10-K"}}
	e.commit(change)

	const writers = 8
	type outcome struct {
		quote string
		err   error
	}
	results := make(chan outcome, writers)
	for i := range writers {
		go func() {
			change := prepared()
			quote := fmt.Sprintf("Revenue was $%d billion.", i)
			change.Passages = []wiki.PassageRecord{{Key: "acme-10k/revenue", Source: "acme-10k", Locator: "p. 3", Quote: quote}}
			_, err := e.ws.Commit(e.ctx, change)
			results <- outcome{quote, err}
		}()
	}
	var winners []string
	for range writers {
		result := <-results
		switch {
		case result.err == nil:
			winners = append(winners, result.quote)
		case !wiki.HasCode(result.err, wiki.CodeSourceMismatch):
			e.Errorf("a losing writer got %v, want a source mismatch", result.err)
		}
	}
	if passage := e.passage("acme-10k/revenue"); len(winners) != 1 || passage.Quote != winners[0] {
		e.Errorf("writers %v won, and the passage quotes %q", winners, passage.Quote)
	}
}

func testConcurrentRetries(e *env) {
	const writers = 8
	fingerprint := []byte("the same content")
	results := make(chan wiki.ChangeResult, writers)
	for range writers {
		go func() {
			change := prepared()
			change.IdempotencyKey, change.Fingerprint = "create-acme", fingerprint
			addPage(&change, "companies/acme", "company", wiki.Content{})
			result, err := e.ws.Commit(e.ctx, change)
			if err != nil {
				e.Errorf("a retry failed: %v", err)
			}
			results <- result
		}()
	}
	changes, fresh := map[wiki.ChangeID]bool{}, 0
	for range writers {
		result := <-results
		changes[result.Change] = true
		if !result.Replayed {
			fresh++
		}
	}
	if len(changes) != 1 || fresh != 1 || len(e.feed()) != 1 {
		e.Errorf("%d distinct changes, %d not replayed, %d in the feed", len(changes), fresh, len(e.feed()))
	}
}

// A reader that pages through the feed while writers commit must see every
// sequence number in order, with none appearing behind its cursor later.
func testFeedReader(e *env) {
	const writers, each = 6, 5
	var writing sync.WaitGroup
	for w := range writers {
		writing.Add(1)
		go func() {
			defer writing.Done()
			for i := range each {
				change := prepared()
				addPage(&change, fmt.Sprintf("companies/w%d-%d", w, i), "company", wiki.Content{})
				if _, err := e.ws.Commit(e.ctx, change); err != nil {
					e.Errorf("writer %d: %v", w, err)
				}
			}
		}()
	}
	done := make(chan struct{})
	go func() { writing.Wait(); close(done) }()

	var position int64
	read := func() {
		records, err := e.ws.Changes(e.ctx, position, 7)
		e.must(err)
		for _, record := range records {
			if record.Seq != position+1 {
				e.Fatalf("the reader was at %d and next saw %d", position, record.Seq)
			}
			position = record.Seq
		}
	}
	for reading := true; reading; {
		select {
		case <-done:
			reading = false
		default:
			read()
		}
	}
	for position < writers*each {
		before := position
		read()
		if position == before {
			break
		}
	}
	if position != writers*each {
		e.Errorf("the reader reached %d of %d changes", position, writers*each)
	}
}

func testStatsAndProblems(e *env) {
	empty, err := e.ws.Stats(e.ctx)
	e.must(err)
	if empty.Pages == nil || len(empty.Pages) != 0 || empty.Sources+empty.Relations+empty.WantedPages+empty.Orphans+empty.UncitedRelations+empty.ArchivedPages != 0 {
		e.Errorf("stats of an empty wiki: %+v", empty)
	}

	// Acme links to the field, to itself, and to two pages that do not exist.
	// Nothing links to the lonely page.
	acme := e.createPage("companies/acme", "company", wiki.Content{Title: "Acme", Summary: "Energy."},
		"assets/field", "companies/acme", "assets/missing", "assets/gone")
	borealis := e.createPage("companies/borealis", "company", wiki.Content{}, "assets/missing")
	field := e.createPage("assets/field", "asset", wiki.Content{})
	e.createPage("assets/lonely", "asset", wiki.Content{}, "assets/lonely")

	change := prepared()
	change.Sources = []wiki.Source{{Key: "10k", Title: "10-K"}}
	partner := newID[wiki.RelationID]()
	change.Relations = []wiki.Relation{
		{ID: newID[wiki.RelationID](), Type: "owns", From: acme, To: field, Citations: []wiki.Citation{{Source: "10k"}}},
		{ID: partner, Type: "jv_partner", From: acme, To: borealis},
	}
	e.commit(change)

	stats := func() wiki.Stats {
		e.Helper()
		got, err := e.ws.Stats(e.ctx)
		e.must(err)
		return got
	}
	wanted := func(list wiki.ListRequest) (string, string) {
		e.Helper()
		got, err := e.ws.WantedPages(e.ctx, list)
		e.must(err)
		var out []string
		for _, page := range got.Items {
			out = append(out, fmt.Sprintf("%s<-%d:%s", page.Slug, page.LinkedFrom, page.Example))
		}
		return strings.Join(out, " "), got.NextCursor
	}
	orphans := func() string {
		e.Helper()
		got, err := e.ws.Orphans(e.ctx, wiki.ListRequest{})
		e.must(err)
		return slugs(got.Items)
	}
	uncited := func() []wiki.Relation {
		e.Helper()
		got, err := e.ws.Relations(e.ctx, wiki.RelationFilter{Uncited: true}, wiki.ListRequest{})
		e.must(err)
		return got.Items
	}

	got := stats()
	if got.Pages["company"] != 2 || got.Pages["asset"] != 2 || len(got.Pages) != 2 || got.ArchivedPages != 0 || got.Sources != 1 || got.Relations != 2 ||
		got.WantedPages != 2 || got.Orphans != 1 || got.UncitedRelations != 1 {
		e.Errorf("stats: %+v", got)
	}
	if list, next := wanted(wiki.ListRequest{}); list != "assets/gone<-1:companies/acme assets/missing<-2:companies/acme" || next != "" {
		e.Errorf("wanted pages: %q, next %q", list, next)
	}
	first, next := wanted(wiki.ListRequest{Limit: 1})
	second, last := wanted(wiki.ListRequest{Limit: 1, Cursor: next})
	if first != "assets/gone<-1:companies/acme" || next == "" || second != "assets/missing<-2:companies/acme" || last != "" {
		e.Errorf("wanted pages in two lists: %q then %q", first, second)
	}
	// The lonely page links only to itself, which does not save it. Acme does
	// the same, and is saved by its relations.
	if list := orphans(); list != "assets/lonely" {
		e.Errorf("orphans: %q", list)
	}
	if list := uncited(); len(list) != 1 || list[0].ID != partner {
		e.Errorf("uncited relations: %+v", list)
	}
	if all, err := e.ws.Relations(e.ctx, wiki.RelationFilter{Page: field, Uncited: true}, wiki.ListRequest{}); err != nil || len(all.Items) != 0 {
		e.Errorf("the field has no uncited relation: %+v, %v", all.Items, err)
	}

	summaries, err := e.ws.PageSummaries(e.ctx, []wiki.PageID{acme, field, newID[wiki.PageID]()})
	e.must(err)
	if len(summaries) != 2 || summaries[acme].Slug != "companies/acme" || summaries[acme].Title != "Acme" || summaries[acme].Summary != "Energy." ||
		summaries[acme].Kind != "company" || summaries[acme].Revision != 1 || summaries[field].Slug != "assets/field" {
		e.Errorf("page summaries: %+v", summaries)
	}
	if none, err := e.ws.PageSummaries(e.ctx, nil); err != nil || len(none) != 0 {
		e.Errorf("no ids should give no pages: %+v, %v", none, err)
	}
	backlinks := func(page wiki.PageID, want int) {
		e.Helper()
		count, err := e.ws.CountBacklinks(e.ctx, page)
		e.must(err)
		list, err := e.ws.Backlinks(e.ctx, page, wiki.ListRequest{})
		e.must(err)
		if count != want || count != len(list.Items) {
			e.Errorf("backlinks counted %d and listed %d, want %d", count, len(list.Items), want)
		}
	}
	backlinks(field, 1)
	backlinks(acme, 1)
	backlinks(borealis, 0)

	// Ending Borealis's only relation leaves nothing that leads to it.
	change = prepared()
	change.EndRelations = []wiki.RelationEnding{{Relation: partner, Reason: wiki.EndReasonEnded}}
	e.commit(change)
	if list := orphans(); list != "assets/lonely companies/borealis" {
		e.Errorf("orphans after the relation ended: %q", list)
	}
	if got := stats(); got.Relations != 1 || got.UncitedRelations != 0 || got.Orphans != 2 || len(uncited()) != 0 {
		e.Errorf("stats after the relation ended: %+v", got)
	}

	// An archived page is not a problem, and neither is what only it links to.
	// The field keeps its relation, so it is no orphan.
	change = prepared()
	change.Archive = []wiki.PageID{acme}
	e.commit(change)
	got = stats()
	if got.Pages["company"] != 1 || got.ArchivedPages != 1 || got.WantedPages != 1 || got.Orphans != 2 {
		e.Errorf("stats after archiving: %+v", got)
	}
	if list, _ := wanted(wiki.ListRequest{}); list != "assets/missing<-1:companies/borealis" {
		e.Errorf("wanted pages after archiving: %q", list)
	}
	if list := orphans(); list != "assets/lonely companies/borealis" {
		e.Errorf("orphans after archiving: %q", list)
	}
	if summaries, err := e.ws.PageSummaries(e.ctx, []wiki.PageID{acme}); err != nil || !summaries[acme].Archived {
		e.Errorf("an archived page should say so: %+v, %v", summaries, err)
	}

	// A page whose only link comes from an archived page is an orphan once its
	// relation ends too.
	owns, err := e.ws.Relations(e.ctx, wiki.RelationFilter{Page: field}, wiki.ListRequest{})
	e.must(err)
	change = prepared()
	change.EndRelations = []wiki.RelationEnding{{Relation: owns.Items[0].ID, Reason: wiki.EndReasonRetracted}}
	e.commit(change)
	if list := orphans(); list != "assets/field assets/lonely companies/borealis" {
		e.Errorf("orphans after the field lost its relation: %q", list)
	}
	if got := stats(); got.Orphans != 3 {
		e.Errorf("the count of orphans should match the list: %+v", got)
	}

	// None of this shows in another wiki.
	_, other := e.newWiki("other")
	elsewhere, err := other.Stats(e.ctx)
	e.must(err)
	if len(elsewhere.Pages) != 0 || elsewhere.Sources != 0 || elsewhere.WantedPages != 0 || elsewhere.Orphans != 0 {
		e.Errorf("another wiki's stats: %+v", elsewhere)
	}
	if summaries, err := other.PageSummaries(e.ctx, []wiki.PageID{acme}); err != nil || len(summaries) != 0 {
		e.Errorf("another wiki can see the page: %+v, %v", summaries, err)
	}
	if list, err := other.WantedPages(e.ctx, wiki.ListRequest{}); err != nil || len(list.Items) != 0 {
		e.Errorf("another wiki's wanted pages: %+v, %v", list.Items, err)
	}

	// A page that links to another by its old slug and by its new one is still
	// one page that links to it.
	moved := e.createPage("assets/rig", "asset", wiki.Content{})
	change = prepared()
	change.Moves = []wiki.PageMove{{Page: moved, NewSlug: "assets/rig-1"}}
	e.commit(change)
	e.createPage("assets/yard", "asset", wiki.Content{}, "assets/rig", "assets/rig-1")
	backlinks(moved, 1)
}
