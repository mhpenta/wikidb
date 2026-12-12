package postgres

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/mhpenta/wikidb/store/postgres/internal/gen"
)

// These tests exercise SQL constraints and generated queries directly. Each
// test creates a temporary schema on the server named by WIKIDB_TEST_POSTGRES_URL
// and drops it during cleanup.

const urlVariable = "WIKIDB_TEST_POSTGRES_URL"

type fixture struct {
	t      *testing.T
	conn   *pgx.Conn
	schema string
	wiki   uuid.UUID
}

func newID() uuid.UUID { return uuid.Must(uuid.NewV7()) }

func date(text string) *time.Time {
	day, err := time.Parse("2006-01-02", text)
	if err != nil {
		panic(err)
	}
	return &day
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	url := os.Getenv(urlVariable)
	if url == "" {
		t.Skip(urlVariable + " is not set")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	schema := "wikidb_test_" + strings.ReplaceAll(newID().String(), "-", "")
	t.Cleanup(func() {
		conn.Exec(ctx, "DROP SCHEMA IF EXISTS "+schema+" CASCADE")
		conn.Close(ctx)
	})
	if _, err := conn.Exec(ctx, "CREATE SCHEMA "+schema+"; SET search_path TO "+schema); err != nil {
		t.Fatal(err)
	}
	files, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil || len(files) == 0 {
		t.Fatalf("no migrations: %v", err)
	}
	for _, file := range files {
		content, err := fs.ReadFile(migrations, file)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := conn.Exec(ctx, string(content)); err != nil {
			t.Fatalf("apply %s: %v", file, err)
		}
	}
	f := &fixture{t: t, conn: conn, schema: schema}
	f.wiki = f.newWiki("research")
	return f
}

// connect opens a second connection to the fixture's schema.
func (f *fixture) connect() *pgx.Conn {
	f.t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, os.Getenv(urlVariable))
	f.must(err)
	f.t.Cleanup(func() { conn.Close(ctx) })
	_, err = conn.Exec(ctx, "SET search_path TO "+f.schema)
	f.must(err)
	return conn
}

// newWiki creates a wiki with a small vocabulary and one source.
func (f *fixture) newWiki(slug string) uuid.UUID {
	f.t.Helper()
	ctx, wiki := context.Background(), newID()
	f.must(f.tx(func(q *gen.Queries) error {
		if err := q.CreateWiki(ctx, gen.CreateWikiParams{ID: wiki, Slug: slug, Name: slug, CreatedAt: time.Now()}); err != nil {
			return err
		}
		for _, kind := range []string{"company", "asset"} {
			if err := q.PutPageKind(ctx, gen.PutPageKindParams{WikiID: wiki, Name: kind}); err != nil {
				return err
			}
		}
		if err := q.PutRelationType(ctx, gen.PutRelationTypeParams{
			WikiID: wiki, Name: "owns", InverseLabel: "owned_by", FromKinds: []byte("[]"), ToKinds: []byte("[]"),
		}); err != nil {
			return err
		}
		change, err := newChange(ctx, q, wiki, nil)
		if err != nil {
			return err
		}
		_, err = q.PutSource(ctx, gen.PutSourceParams{WikiID: wiki, SourceKey: "acme-10k", Title: "Acme 10-K", ChangeID: change})
		return err
	}))
	return wiki
}

func (f *fixture) must(err error) {
	f.t.Helper()
	if err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) tx(fn func(*gen.Queries) error) error {
	ctx := context.Background()
	tx, err := f.conn.Begin(ctx)
	if err != nil {
		return err
	}
	if err := fn(gen.New(tx)); err != nil {
		tx.Rollback(ctx)
		return err
	}
	return tx.Commit(ctx)
}

func newChange(ctx context.Context, q *gen.Queries, wiki uuid.UUID, key *string) (uuid.UUID, error) {
	seq, err := q.NextSeq(ctx, wiki)
	if err != nil {
		return uuid.UUID{}, err
	}
	id := newID()
	return id, q.InsertChange(ctx, gen.InsertChangeParams{
		ID: id, WikiID: wiki, Seq: seq, Actor: "marc", Agent: "claude", Reason: "test",
		IdempotencyKey: key, Fingerprint: []byte{1}, Result: []byte("{}"), CreatedAt: time.Now(),
	})
}

type page struct {
	slug, kind, title, summary, body string
	aliases, tags, links             []string
}

// createPage inserts a page, its first revision, and the data derived from it.
func createPage(ctx context.Context, q *gen.Queries, wiki uuid.UUID, p page) (uuid.UUID, error) {
	id := newID()
	change, err := newChange(ctx, q, wiki, nil)
	if err != nil {
		return id, err
	}
	if err := q.InsertPage(ctx, gen.InsertPageParams{ID: id, WikiID: wiki, Slug: p.slug, Kind: p.kind, CurrentRevision: 1, CreatedAt: time.Now()}); err != nil {
		return id, err
	}
	if err := q.InsertRevision(ctx, gen.InsertRevisionParams{
		WikiID: wiki, PageID: id, Number: 1, ChangeID: change, Title: p.title, Summary: p.summary,
		Aliases: []byte("[]"), Body: p.body, Tags: []byte("[]"), CreatedAt: time.Now(),
	}); err != nil {
		return id, err
	}
	if err := q.DeleteRedirect(ctx, gen.DeleteRedirectParams{WikiID: wiki, Slug: p.slug}); err != nil {
		return id, err
	}
	if err := q.PointLinksAt(ctx, gen.PointLinksAtParams{WikiID: wiki, TargetSlug: p.slug, PageID: &id}); err != nil {
		return id, err
	}
	for _, name := range append([]string{p.title}, p.aliases...) {
		if err := q.InsertPageName(ctx, gen.InsertPageNameParams{WikiID: wiki, PageID: id, Normalized: strings.ToLower(name), Name: name}); err != nil {
			return id, err
		}
	}
	for _, tag := range p.tags {
		if err := q.InsertPageTag(ctx, gen.InsertPageTagParams{WikiID: wiki, Tag: tag, PageID: id}); err != nil {
			return id, err
		}
	}
	for _, target := range p.links {
		if err := q.InsertLink(ctx, gen.InsertLinkParams{WikiID: wiki, FromPageID: id, TargetSlug: target}); err != nil {
			return id, err
		}
	}
	return id, q.PutPageSearch(ctx, gen.PutPageSearchParams{
		WikiID: wiki, PageID: id, Names: strings.Join(append([]string{p.title}, p.aliases...), "\n"), Summary: p.summary, Body: p.body,
	})
}

func (f *fixture) page(wiki uuid.UUID, p page) uuid.UUID {
	f.t.Helper()
	var id uuid.UUID
	f.must(f.tx(func(q *gen.Queries) (err error) {
		id, err = createPage(context.Background(), q, wiki, p)
		return err
	}))
	return id
}

var (
	acme       = page{slug: "companies/acme", kind: "company", title: "Acme", aliases: []string{"Acme Corp"}, summary: "An energy company.", body: "Acme operates offshore gas fields. See [[assets/north-field]].", tags: []string{"energy"}, links: []string{"assets/north-field"}}
	northField = page{slug: "assets/north-field", kind: "asset", title: "North Field", body: "An offshore gas field."}
)

func slugs[T any](rows []T, slug func(T) string) string {
	var out []string
	for _, row := range rows {
		out = append(out, slug(row))
	}
	return strings.Join(out, " ")
}

func TestPageNeedsItsRevision(t *testing.T) {
	f, ctx := newFixture(t), context.Background()
	err := f.tx(func(q *gen.Queries) error {
		return q.InsertPage(ctx, gen.InsertPageParams{ID: newID(), WikiID: f.wiki, Slug: "a", Kind: "company", CurrentRevision: 1, CreatedAt: time.Now()})
	})
	if err == nil {
		t.Fatal("a page with no revision committed")
	}
}

func TestListPagesFilters(t *testing.T) {
	f, ctx := newFixture(t), context.Background()
	f.page(f.wiki, acme)
	f.page(f.wiki, northField)
	q := gen.New(f.conn)
	cases := []struct {
		name   string
		params gen.ListPagesParams
		want   string
	}{
		{"all", gen.ListPagesParams{}, "assets/north-field companies/acme"},
		{"after a slug", gen.ListPagesParams{AfterSlug: "assets/north-field"}, "companies/acme"},
		{"kind", gen.ListPagesParams{Kind: "asset"}, "assets/north-field"},
		{"prefix", gen.ListPagesParams{Prefix: "companies/"}, "companies/acme"},
		{"tag", gen.ListPagesParams{Tag: "energy"}, "companies/acme"},
		{"tag nobody has", gen.ListPagesParams{Tag: "mining"}, ""},
	}
	for _, test := range cases {
		test.params.WikiID, test.params.RowLimit = f.wiki, 10
		rows, err := q.ListPages(ctx, test.params)
		f.must(err)
		if got := slugs(rows, func(r gen.ListPagesRow) string { return r.Slug }); got != test.want {
			t.Errorf("%s: got %q, want %q", test.name, got, test.want)
		}
	}
	named, err := q.ListPagesByName(ctx, gen.ListPagesByNameParams{WikiID: f.wiki, Normalized: "acme corp"})
	f.must(err)
	if len(named) != 1 || named[0].Slug != "companies/acme" || named[0].Title != "Acme" {
		t.Errorf("by alias: got %+v", named)
	}
}

func TestVocabularyAndSlugsAreEnforced(t *testing.T) {
	f := newFixture(t)
	f.page(f.wiki, acme)
	create := func(wiki uuid.UUID, p page) error {
		return f.tx(func(q *gen.Queries) error {
			_, err := createPage(context.Background(), q, wiki, p)
			return err
		})
	}
	if err := create(f.wiki, page{slug: "planets/mars", kind: "planet", title: "Mars"}); err == nil {
		t.Error("a page of an unregistered kind was created")
	}
	if err := create(f.wiki, page{slug: acme.slug, kind: "company", title: "Other"}); err == nil {
		t.Error("two pages took one slug")
	}
	if err := create(f.newWiki("other"), page{slug: acme.slug, kind: "company", title: "Other"}); err != nil {
		t.Errorf("the same slug in another wiki: %v", err)
	}
}

func TestAdvancePageDetectsConflict(t *testing.T) {
	f, ctx := newFixture(t), context.Background()
	id := f.page(f.wiki, northField)
	advance := func(expected, next int32) (rows int64) {
		f.must(f.tx(func(q *gen.Queries) error {
			change, err := newChange(ctx, q, f.wiki, nil)
			if err != nil {
				return err
			}
			rows, err = q.AdvancePage(ctx, gen.AdvancePageParams{WikiID: f.wiki, ID: id, ExpectedRevision: expected, NewRevision: next})
			if err != nil || rows == 0 {
				return err
			}
			return q.InsertRevision(ctx, gen.InsertRevisionParams{
				WikiID: f.wiki, PageID: id, Number: next, ChangeID: change, Title: "North Field",
				Aliases: []byte("[]"), Tags: []byte("[]"), CreatedAt: time.Now(),
			})
		}))
		return rows
	}
	if advance(1, 2) != 1 {
		t.Fatal("an edit based on the current revision did not apply")
	}
	if advance(1, 2) != 0 {
		t.Fatal("an edit based on a stale revision applied")
	}
	history, err := gen.New(f.conn).ListHistory(ctx, gen.ListHistoryParams{WikiID: f.wiki, PageID: id, BeforeNumber: 100, RowLimit: 10})
	f.must(err)
	if len(history) != 2 || history[0].Number != 2 || history[0].Actor != "marc" || history[0].Agent != "claude" {
		t.Errorf("history: got %+v", history)
	}
}

func TestHistoryIsImmutable(t *testing.T) {
	f := newFixture(t)
	f.page(f.wiki, acme)
	for _, statement := range []string{
		`UPDATE revisions SET body = 'rewritten'`,
		`DELETE FROM revisions`,
		`UPDATE changes SET reason = 'rewritten'`,
		`DELETE FROM changes`,
	} {
		if _, err := f.conn.Exec(context.Background(), statement); err == nil || !strings.Contains(err.Error(), "immutable") {
			t.Errorf("%s: got %v, want an immutable error", statement, err)
		}
	}
}

func TestLinksFollowPages(t *testing.T) {
	f, ctx := newFixture(t), context.Background()
	acmeID := f.page(f.wiki, acme)
	q := gen.New(f.conn)

	links, err := q.ListLinks(ctx, gen.ListLinksParams{WikiID: f.wiki, FromPageID: acmeID})
	f.must(err)
	if len(links) != 1 || links[0].ToPageID != nil {
		t.Fatalf("a link to a page that does not exist should be wanted: %+v", links)
	}

	fieldID := f.page(f.wiki, northField)
	backlinks := func() string {
		rows, err := q.ListBacklinks(ctx, gen.ListBacklinksParams{WikiID: f.wiki, PageID: fieldID, RowLimit: 10})
		f.must(err)
		return slugs(rows, func(r gen.ListBacklinksRow) string { return r.Slug })
	}
	if got := backlinks(); got != "companies/acme" {
		t.Fatalf("creating the page should claim the link written before it: got %q", got)
	}

	// Move the field. Its old slug becomes a redirect, and old links still arrive.
	f.must(f.tx(func(q *gen.Queries) error {
		if err := q.SetPageSlug(ctx, gen.SetPageSlugParams{WikiID: f.wiki, ID: fieldID, Slug: "assets/north"}); err != nil {
			return err
		}
		return q.PutRedirect(ctx, gen.PutRedirectParams{WikiID: f.wiki, Slug: northField.slug, PageID: fieldID})
	}))
	moved, err := q.GetPageByRedirect(ctx, gen.GetPageByRedirectParams{WikiID: f.wiki, Slug: northField.slug})
	f.must(err)
	if moved.ID != fieldID || moved.Slug != "assets/north" {
		t.Errorf("redirect: got %+v", moved)
	}
	f.page(f.wiki, page{slug: "companies/borealis", kind: "company", title: "Borealis", links: []string{northField.slug}})
	if got := backlinks(); got != "companies/acme companies/borealis" {
		t.Errorf("a link written to the old slug should follow the redirect: got %q", got)
	}
}

func TestRelations(t *testing.T) {
	f, ctx := newFixture(t), context.Background()
	acmeID, fieldID := f.page(f.wiki, acme), f.page(f.wiki, northField)
	relate := func(wiki uuid.UUID, change func(*gen.InsertRelationParams), source string) (uuid.UUID, error) {
		id := newID()
		return id, f.tx(func(q *gen.Queries) error {
			changeID, err := newChange(ctx, q, wiki, nil)
			if err != nil {
				return err
			}
			params := gen.InsertRelationParams{ID: id, WikiID: wiki, Type: "owns", FromPageID: acmeID, ToPageID: fieldID, ValidFrom: date("2019-01-01"), CreatedChangeID: changeID}
			if change != nil {
				change(&params)
			}
			if err := q.InsertRelation(ctx, params); err != nil {
				return err
			}
			data, err := json.Marshal([]map[string]string{{"source": source, "locator": "p. 34"}})
			if err != nil {
				return err
			}
			return q.InsertRelationCitations(ctx, gen.InsertRelationCitationsParams{WikiID: wiki, RelationID: id, Citations: data})
		})
	}

	id, err := relate(f.wiki, nil, "acme-10k")
	f.must(err)
	rejected := []struct {
		name   string
		wiki   uuid.UUID
		change func(*gen.InsertRelationParams)
		source string
	}{
		{"an end before the start", f.wiki, func(p *gen.InsertRelationParams) { p.ValidTo = date("2018-01-01") }, "acme-10k"},
		{"an unregistered type", f.wiki, func(p *gen.InsertRelationParams) { p.Type = "leases" }, "acme-10k"},
		{"an unknown source", f.wiki, nil, "nobody-registered-this"},
		{"pages in another wiki", f.newWiki("other"), nil, "acme-10k"},
	}
	for _, test := range rejected {
		if _, err := relate(test.wiki, test.change, test.source); err == nil {
			t.Errorf("a relation with %s was accepted", test.name)
		}
	}

	q := gen.New(f.conn)
	list := func(includeEnded bool) int {
		rows, err := q.ListRelations(ctx, gen.ListRelationsParams{WikiID: f.wiki, PageID: &fieldID, Type: "owns", IncludeEnded: includeEnded, RowLimit: 10})
		f.must(err)
		return len(rows)
	}
	if list(false) != 1 {
		t.Fatal("the relation is not listed from its target page")
	}
	everything, err := q.ListRelations(ctx, gen.ListRelationsParams{WikiID: f.wiki, RowLimit: 10})
	f.must(err)
	if len(everything) != 1 || everything[0].ValidFrom == nil || everything[0].ValidFrom.Format("2006-01-02") != "2019-01-01" {
		t.Errorf("listing with no page: got %+v", everything)
	}
	citations, err := q.ListRelationCitations(ctx, gen.ListRelationCitationsParams{WikiID: f.wiki, RelationIds: []uuid.UUID{id}})
	f.must(err)
	if len(citations) != 1 || citations[0].SourceKey != "acme-10k" {
		t.Errorf("citations: got %+v", citations)
	}

	end := func() (rows int64) {
		f.must(f.tx(func(q *gen.Queries) error {
			change, err := newChange(ctx, q, f.wiki, nil)
			if err != nil {
				return err
			}
			rows, err = q.EndRelation(ctx, gen.EndRelationParams{WikiID: f.wiki, ID: id, EndedChangeID: change, EndReason: "ended", ValidTo: date("2024-06-30")})
			return err
		}))
		return rows
	}
	if end() != 1 {
		t.Fatal("a current relation could not be ended")
	}
	if end() != 0 {
		t.Fatal("a relation was ended twice")
	}
	if list(false) != 0 || list(true) != 1 {
		t.Errorf("an ended relation should be listed only on request: current %d, with ended %d", list(false), list(true))
	}
}

func TestSequenceAndIdempotencyKeys(t *testing.T) {
	f, ctx := newFixture(t), context.Background()
	other := f.newWiki("other")
	change := func(wiki uuid.UUID, key *string) error {
		return f.tx(func(q *gen.Queries) error {
			_, err := newChange(ctx, q, wiki, key)
			return err
		})
	}
	key := "retry-1"
	f.must(change(f.wiki, nil))
	f.must(change(f.wiki, nil))
	f.must(change(f.wiki, &key))
	if err := change(f.wiki, &key); err == nil {
		t.Error("one idempotency key was used by two changes")
	}
	if err := change(other, &key); err != nil {
		t.Errorf("the same key in another wiki: %v", err)
	}

	q := gen.New(f.conn)
	found, err := q.GetChangeByKey(ctx, gen.GetChangeByKeyParams{WikiID: f.wiki, IdempotencyKey: key})
	f.must(err)
	// The fixture's source took sequence number 1, and the failed change took none.
	if found.Seq != 4 {
		t.Errorf("the keyed change has seq %d, want 4", found.Seq)
	}
	feed, err := q.ListChanges(ctx, gen.ListChangesParams{WikiID: f.wiki, AfterSeq: 2, RowLimit: 10})
	f.must(err)
	if len(feed) != 2 || feed[0].Seq != 3 || feed[1].Seq != 4 {
		t.Errorf("the feed after 2: got %d changes", len(feed))
	}
}

// A reader of the change feed must never see sequence number 3 and later find
// that 2 has appeared behind it. The lock NextSeq takes rules that out: the second
// writer cannot get a number until the first has committed.
func TestWritersToOneWikiRunOneAtATime(t *testing.T) {
	f, ctx := newFixture(t), context.Background()
	first, err := f.conn.Begin(ctx)
	f.must(err)
	firstSeq, err := gen.New(first).NextSeq(ctx, f.wiki)
	f.must(err)

	second := f.connect()
	secondSeq := make(chan int64, 1)
	go func() {
		tx, err := second.Begin(ctx)
		if err != nil {
			t.Error(err)
			return
		}
		seq, err := gen.New(tx).NextSeq(ctx, f.wiki)
		if err != nil {
			t.Error(err)
		}
		tx.Commit(ctx)
		secondSeq <- seq
	}()
	select {
	case seq := <-secondSeq:
		t.Fatalf("the second writer got seq %d while the first was still open", seq)
	case <-time.After(300 * time.Millisecond):
	}
	f.must(first.Commit(ctx))
	select {
	case seq := <-secondSeq:
		if seq != firstSeq+1 {
			t.Errorf("the second writer got seq %d, want %d", seq, firstSeq+1)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the second writer never got a sequence number")
	}

	// A writer to another wiki does not wait.
	other := f.newWiki("other")
	held, err := f.conn.Begin(ctx)
	f.must(err)
	_, err = gen.New(held).NextSeq(ctx, f.wiki)
	f.must(err)
	if _, err := gen.New(second).NextSeq(ctx, other); err != nil {
		t.Errorf("a writer to another wiki: %v", err)
	}
	f.must(held.Rollback(ctx))
}

func TestSearch(t *testing.T) {
	f, ctx := newFixture(t), context.Background()
	other := f.newWiki("other")
	acmeID := f.page(f.wiki, acme)
	f.page(f.wiki, northField)
	f.page(other, page{slug: "companies/rival", kind: "company", title: "Rival", body: "Also operates offshore."})

	// Ranking is the engine's business, so results are compared in slug order.
	search := func(text string, change func(*gen.SearchPagesParams)) string {
		params := gen.SearchPagesParams{Query: text, WikiID: f.wiki, RowLimit: 10}
		if change != nil {
			change(&params)
		}
		rows, err := gen.New(f.conn).SearchPages(ctx, params)
		if err != nil {
			t.Fatalf("search %q: %v", text, err)
		}
		sort.Slice(rows, func(i, j int) bool { return rows[i].Slug < rows[j].Slug })
		return slugs(rows, func(r gen.SearchPagesRow) string { return r.Slug })
	}
	cases := []struct {
		name, text string
		change     func(*gen.SearchPagesParams)
		want       string
	}{
		{"a word in two bodies, this wiki only", "offshore", nil, "assets/north-field companies/acme"},
		{"a stemmed word", "operating", nil, "companies/acme"},
		{"an alias", "corp", nil, "companies/acme"},
		{"every word is required", "offshore acme", nil, "companies/acme"},
		{"filtered by kind", "offshore", func(p *gen.SearchPagesParams) { p.Kind = "asset" }, "assets/north-field"},
		{"an excluded word", "offshore -acme", nil, "assets/north-field"},
	}
	for _, test := range cases {
		if got := search(test.text, test.change); got != test.want {
			t.Errorf("%s: got %q, want %q", test.name, got, test.want)
		}
	}
	// Whatever a caller types is a query, never a syntax error.
	search(`north-field "gas AND (`, nil)
	search("", nil)

	rows, err := gen.New(f.conn).SearchPages(ctx, gen.SearchPagesParams{Query: "operates", WikiID: f.wiki, RowLimit: 10})
	f.must(err)
	if len(rows) != 1 || !strings.Contains(rows[0].Snippet, "operates") {
		t.Errorf("snippet: got %+v", rows)
	}

	archived := time.Now()
	f.must(gen.New(f.conn).SetPageArchived(ctx, gen.SetPageArchivedParams{WikiID: f.wiki, ID: acmeID, ArchivedAt: &archived}))
	if got := search("offshore", nil); got != "assets/north-field" {
		t.Errorf("an archived page was found: %q", got)
	}
	if got := search("offshore", func(p *gen.SearchPagesParams) { p.IncludeArchived = true }); got != "assets/north-field companies/acme" {
		t.Errorf("an archived page was not found on request: %q", got)
	}
}

// The schema itself keeps a passage inside one document and its evidence as
// first written, whatever the code above it does.
func TestPassagesAreHeldByTheSchema(t *testing.T) {
	f, ctx := newFixture(t), context.Background()
	passage := func(key, document string, change func(*gen.InsertPassageParams)) error {
		return f.tx(func(q *gen.Queries) error {
			id, err := newChange(ctx, q, f.wiki, nil)
			if err != nil {
				return err
			}
			if err := q.InsertPassageKey(ctx, gen.InsertPassageKeyParams{WikiID: f.wiki, PassageKey: key, ChangeID: id}); err != nil {
				return err
			}
			params := gen.InsertPassageParams{WikiID: f.wiki, PassageKey: key, DocumentKey: document, Locator: "p. 1", Quote: "Revenue grew.", ChangeID: id}
			if change != nil {
				change(&params)
			}
			return q.InsertPassage(ctx, params)
		})
	}
	f.must(passage("acme-10k/revenue", "acme-10k", nil))
	f.must(f.tx(func(q *gen.Queries) error {
		id, err := newChange(ctx, q, f.wiki, nil)
		if err != nil {
			return err
		}
		_, err = q.PutSource(ctx, gen.PutSourceParams{WikiID: f.wiki, SourceKey: "acme-10q", Title: "Acme 10-Q", ChangeID: id})
		return err
	}))

	for name, attempt := range map[string]func() error{
		"a passage of a passage": func() error { return passage("acme-10k/revenue/first", "acme-10k/revenue", nil) },
		"a passage of nothing":   func() error { return passage("nowhere/revenue", "nowhere", nil) },
		"a passage of itself":    func() error { return passage("acme-10k/self", "acme-10k/self", nil) },
		"a passage with no locator": func() error {
			return passage("acme-10k/x", "acme-10k", func(p *gen.InsertPassageParams) { p.Locator = "" })
		},
		"a passage nothing identifies": func() error {
			return passage("acme-10k/x", "acme-10k", func(p *gen.InsertPassageParams) { p.Quote = "" })
		},
		"a registered key again": func() error { return passage("acme-10q", "acme-10k", nil) },
		"a document made a passage": func() error {
			return f.tx(func(q *gen.Queries) error {
				id, err := newChange(ctx, q, f.wiki, nil)
				if err != nil {
					return err
				}
				return q.InsertPassage(ctx, gen.InsertPassageParams{WikiID: f.wiki, PassageKey: "acme-10q", DocumentKey: "acme-10k", Locator: "p. 1", Quote: "x", ChangeID: id})
			})
		},
		"a document with passages made a passage": func() error {
			return f.tx(func(q *gen.Queries) error {
				id, err := newChange(ctx, q, f.wiki, nil)
				if err != nil {
					return err
				}
				return q.InsertPassage(ctx, gen.InsertPassageParams{WikiID: f.wiki, PassageKey: "acme-10k", DocumentKey: "acme-10q", Locator: "p. 1", Quote: "x", ChangeID: id})
			})
		},
	} {
		if err := attempt(); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if rows, err := gen.New(f.conn).ListPassages(ctx, gen.ListPassagesParams{WikiID: f.wiki, DocumentKey: "acme-10k", RowLimit: 10}); err != nil || len(rows) != 1 {
		t.Fatalf("passages after the refusals: %+v, %v", rows, err)
	}

	// What helps a reader can change, and what was empty can be filled in.
	if _, err := f.conn.Exec(ctx, `UPDATE passages SET locator = 'p. 2', uri = 'https://example.com/h/1', version = 'v1', external_ref = 'h:1', prefix = 'a', suffix = 'b'`); err != nil {
		t.Fatalf("filling a passage in: %v", err)
	}
	if _, err := f.conn.Exec(ctx, `UPDATE passages SET uri = ''`); err != nil {
		t.Fatalf("removing a link: %v", err)
	}
	for statement, want := range map[string]string{
		`UPDATE passages SET quote = 'Revenue fell.'`:                                             "immutable",
		`UPDATE passages SET prefix = 'other'`:                                                    "immutable",
		`UPDATE passages SET suffix = 'other'`:                                                    "immutable",
		`UPDATE passages SET external_ref = 'h:2'`:                                                "immutable",
		`UPDATE passages SET version = 'v2'`:                                                      "immutable",
		`UPDATE passages SET document_key = 'acme-10q'`:                                           "immutable",
		`UPDATE passages SET passage_key = 'acme-10k/r'`:                                          "immutable",
		`DELETE FROM passages`:                                                                    "immutable",
		`UPDATE sources SET title = 'A document after all' WHERE source_key = 'acme-10k/revenue'`: "cannot name a document",
	} {
		if _, err := f.conn.Exec(ctx, statement); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want an error about %q", statement, err, want)
		}
	}
	// A document's title can change after its passages are registered.
	if _, err := f.conn.Exec(ctx, `UPDATE sources SET title = 'Acme Form 10-K' WHERE source_key = 'acme-10k'`); err != nil {
		t.Errorf("updating a document: %v", err)
	}
}
