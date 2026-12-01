package wiki_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/mhpenta/wikidb/store/postgres"
	"github.com/mhpenta/wikidb/store/sqlite"
	"github.com/mhpenta/wikidb/wiki"
)

const research = "research"

// fixture is a service on a fresh wiki seeded with a small research vocabulary
// and two company pages.
type fixture struct {
	t       *testing.T
	service *wiki.Service
	db      wiki.Store
	store   wiki.WikiStore
	ctx     context.Context
}

func setup(t *testing.T, options wiki.Options) *fixture {
	t.Helper()
	ctx := context.Background()
	db := openStore(t)
	created, err := db.CreateWiki(ctx, research, "Research")
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, db: db, store: db.InWiki(created.ID), ctx: wiki.WithPrincipal(ctx, wiki.Principal{Actor: "marc", Agent: "test-agent"})}
	f.service = f.serve(db, options)

	for _, kind := range []wiki.PageKind{
		{Name: "company", PropertiesSchema: json.RawMessage(`{"type": "object", "properties": {"ticker": {"type": "string"}}}`)},
		{Name: "asset"},
		{Name: "definition"},
	} {
		if err := f.service.DefinePageKind(f.ctx, research, kind); err != nil {
			t.Fatal(err)
		}
	}
	for _, relationType := range []wiki.RelationType{
		{Name: "owns", InverseLabel: "owned_by", FromKinds: []string{"company"}, ToKinds: []string{"asset"},
			PropertiesSchema: json.RawMessage(`{"type": "object", "properties": {"share": {"type": "number", "minimum": 0, "maximum": 1}}, "additionalProperties": false}`)},
		{Name: "leases", FromKinds: []string{"company"}, ToKinds: []string{"asset"}},
		{Name: "jv_partner", Symmetric: true, FromKinds: []string{"company"}, ToKinds: []string{"company"}},
		{Name: "mentions"},
	} {
		if err := f.service.DefineRelationType(f.ctx, research, relationType); err != nil {
			t.Fatal(err)
		}
	}
	f.apply(`{"reason": "Seed the companies", "operations": [
		{"create_page": {"slug": "companies/acme", "kind": "company", "title": "Acme", "aliases": ["Acme Corp"],
			"summary": "An energy company.", "properties": {"ticker": "ACM"},
			"body": "Acme is an energy company.\n\n## Assets\n\n- An office\n\n## History\n\nFounded in 1990.\n"}},
		{"create_page": {"slug": "companies/borealis", "kind": "company", "title": "Borealis Energy", "aliases": ["Borealis"],
			"body": "Borealis is a partner of [[companies/acme]].\n"}}
	]}`)
	return f
}

// postgresURL names a Postgres server to run these tests on. Without it they
// run on SQLite. The service must behave the same on both.
const postgresURL = "WIKIDB_TEST_POSTGRES_URL"

func openStore(t *testing.T) wiki.Store {
	t.Helper()
	ctx := context.Background()
	var db wiki.Store
	var err error
	if url := os.Getenv(postgresURL); url != "" {
		id, _ := wiki.NewID[wiki.ChangeID]()
		schema := "wikidb_service_" + strings.ReplaceAll(id.String(), "-", "")
		if db, err = postgres.Open(ctx, url, postgres.Options{Schema: schema}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			db.Close()
			admin, err := pgx.Connect(ctx, url)
			if err != nil {
				t.Errorf("drop test schema: %v", err)
				return
			}
			defer admin.Close(ctx)
			if _, err := admin.Exec(ctx, "DROP SCHEMA IF EXISTS "+schema+" CASCADE"); err != nil {
				t.Errorf("drop test schema: %v", err)
			}
		})
	} else {
		if db, err = sqlite.Open(ctx, filepath.Join(t.TempDir(), "wiki.db"), sqlite.Options{}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
	}
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	return db
}

func (f *fixture) serve(db wiki.Store, options wiki.Options) *wiki.Service {
	f.t.Helper()
	if options.Authorizer == nil {
		options.Authorizer = wiki.AllowAll
	}
	service, err := wiki.New(db, options)
	if err != nil {
		f.t.Fatal(err)
	}
	return service
}

// change decodes a JSON change and fails the test on unknown fields.
func change(t *testing.T, text string) wiki.Change {
	t.Helper()
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.DisallowUnknownFields()
	var decoded wiki.Change
	if err := decoder.Decode(&decoded); err != nil {
		t.Fatalf("decode change: %v\n%s", err, text)
	}
	return decoded
}

func (f *fixture) apply(text string) wiki.ChangeResult {
	f.t.Helper()
	result, err := f.service.Apply(f.ctx, research, change(f.t, text))
	if err != nil {
		f.t.Fatalf("apply: %v", err)
	}
	return result
}

// refuse applies a change that must fail with the given code.
func (f *fixture) refuse(code wiki.Code, text string) *wiki.Error {
	f.t.Helper()
	_, err := f.service.Apply(f.ctx, research, change(f.t, text))
	return wantCode(f.t, err, code)
}

func wantCode(t *testing.T, err error, code wiki.Code) *wiki.Error {
	t.Helper()
	var coded *wiki.Error
	if !errors.As(err, &coded) {
		t.Fatalf("got error %v, want one with code %s", err, code)
	}
	if coded.Code != code {
		t.Fatalf("got %s (%s), want %s", coded.Code, coded.Message, code)
	}
	// An agent reads the error as JSON, so it must always encode.
	if _, err := json.Marshal(coded); err != nil {
		t.Fatalf("error does not encode: %v", err)
	}
	return coded
}

func (f *fixture) page(slug string) wiki.Page {
	f.t.Helper()
	page, err := f.store.PageBySlug(f.ctx, slug)
	if err != nil {
		f.t.Fatalf("page %s: %v", slug, err)
	}
	return page
}

func (f *fixture) content(slug string) wiki.Content {
	f.t.Helper()
	page := f.page(slug)
	revision, err := f.store.Revision(f.ctx, page.ID, page.Revision)
	if err != nil {
		f.t.Fatal(err)
	}
	return revision.Content
}

func (f *fixture) relations(slug string, includeEnded bool) []wiki.Relation {
	f.t.Helper()
	listed, err := f.store.Relations(f.ctx, wiki.RelationFilter{Page: f.page(slug).ID, IncludeEnded: includeEnded}, wiki.ListRequest{})
	if err != nil {
		f.t.Fatal(err)
	}
	return listed.Items
}

// seq returns the wiki's latest sequence number, which shows whether anything
// was written.
func (f *fixture) seq() int64 {
	f.t.Helper()
	changes, err := f.store.Changes(f.ctx, 0, 500)
	if err != nil {
		f.t.Fatal(err)
	}
	if len(changes) == 0 {
		return 0
	}
	return changes[len(changes)-1].Seq
}

// sameJSON compares JSON by value. Postgres returns objects in its own layout.
func sameJSON(got json.RawMessage, want string) bool {
	var a, b any
	return json.Unmarshal(got, &a) == nil && json.Unmarshal([]byte(want), &b) == nil && reflect.DeepEqual(a, b)
}

func codes(warnings []wiki.Warning) []string {
	found := []string{}
	for _, warning := range warnings {
		found = append(found, warning.Code)
	}
	return found
}

func pageResult(t *testing.T, result wiki.ChangeResult, slug string) wiki.PageResult {
	t.Helper()
	for _, page := range result.Pages {
		if page.Slug == slug {
			return page
		}
	}
	t.Fatalf("result has no page %s: %+v", slug, result.Pages)
	return wiki.PageResult{}
}

// jointVenture records a joint venture and pipeline lease as one atomic change.
const jointVenture = `{
	"reason": "Record the North Field JV and pipeline lease from Acme's 2025 10-K",
	"operations": [
		{"put_source": {"key": "acme-10k-2025", "title": "Acme 2025 Form 10-K", "uri": "https://example.com/acme-10k"}},
		{"create_page": {"slug": "assets/north-field", "kind": "asset", "title": "North Field",
			"body": "Offshore gas field operated by [[companies/acme]] [@acme-10k-2025, p. 34]."}},
		{"create_page": {"slug": "assets/north-field-pipeline", "kind": "asset", "title": "North Field export pipeline",
			"body": "Owned by [[companies/acme]] and leased to [[companies/borealis]] [@acme-10k-2025, p. 36]."}},
		{"add_relation": {"type": "owns", "from": "companies/acme", "to": "assets/north-field",
			"properties": {"share": 0.5}, "valid_from": "2019-01-01",
			"citations": [{"source": "acme-10k-2025", "locator": "p. 34"}]}},
		{"add_relation": {"type": "owns", "from": "companies/borealis", "to": "assets/north-field",
			"properties": {"share": 0.5}, "valid_from": "2019-01-01",
			"citations": [{"source": "acme-10k-2025", "locator": "p. 34"}]}},
		{"add_relation": {"type": "jv_partner", "from": "companies/acme", "to": "companies/borealis",
			"citations": [{"source": "acme-10k-2025", "locator": "p. 34"}]}},
		{"add_relation": {"type": "owns", "from": "companies/acme", "to": "assets/north-field-pipeline"}},
		{"add_relation": {"type": "leases", "from": "companies/borealis", "to": "assets/north-field-pipeline",
			"citations": [{"source": "acme-10k-2025", "locator": "p. 36"}]}},
		{"edit_page": {"page": "companies/acme", "expected_revision": 1, "edits": [
			{"append": {"section": "Assets", "text": "- 50% of [[assets/north-field]], with [[companies/borealis]] [@acme-10k-2025, p. 34]"}}]}}
	]
}`

func TestJointVentureExample(t *testing.T) {
	f := setup(t, wiki.Options{})
	result := f.apply(jointVenture)

	if result.Change.IsZero() || result.Seq == 0 || result.DryRun || result.Replayed {
		t.Errorf("result is not that of a new commit: %+v", result)
	}
	if len(result.Pages) != 3 {
		t.Fatalf("got %d pages, want 3: %+v", len(result.Pages), result.Pages)
	}
	if field := pageResult(t, result, "assets/north-field"); !field.Created || field.Revision != 1 ||
		!slices.Equal(field.LinksAdded, []string{"companies/acme"}) ||
		!slices.Equal(field.Citations, []wiki.Citation{{Source: "acme-10k-2025", Locator: "p. 34"}}) {
		t.Errorf("north field: %+v", field)
	}
	acme := pageResult(t, result, "companies/acme")
	if acme.Created || acme.Revision != 2 || !slices.Equal(acme.LinksAdded, []string{"assets/north-field", "companies/borealis"}) || len(acme.LinksRemoved) != 0 {
		t.Errorf("acme: %+v", acme)
	}
	if len(result.RelationsAdded) != 5 || !slices.Equal(result.Sources, []string{"acme-10k-2025"}) {
		t.Errorf("relations %d, sources %v", len(result.RelationsAdded), result.Sources)
	}
	if got := codes(result.Warnings); !slices.Equal(got, []string{"uncited_relation"}) {
		t.Errorf("warnings: %+v", result.Warnings)
	}

	// The wiki now shows it from Borealis's side.
	if related := f.relations("companies/borealis", false); len(related) != 3 {
		t.Errorf("borealis has %d relations, want 3", len(related))
	}
	body := f.content("companies/acme").Body
	if !strings.Contains(body, "- An office\n- 50% of [[assets/north-field]]") {
		t.Errorf("the new item did not join the list:\n%s", body)
	}
	backlinks, err := f.store.Backlinks(f.ctx, f.page("assets/north-field").ID, wiki.ListRequest{})
	if err != nil || len(backlinks.Items) != 1 || backlinks.Items[0].Slug != "companies/acme" {
		t.Errorf("backlinks: %+v, %v", backlinks.Items, err)
	}
	changes, err := f.store.Changes(f.ctx, result.Seq-1, 10)
	if err != nil || len(changes) != 1 || changes[0].Actor != "marc" || changes[0].Agent != "test-agent" || !strings.HasPrefix(changes[0].Reason, "Record the North Field JV") {
		t.Errorf("change feed: %+v, %v", changes, err)
	}
}

func TestDryRunWritesNothing(t *testing.T) {
	f := setup(t, wiki.Options{})
	before := f.seq()
	dry := change(t, jointVenture)
	dry.DryRun = true
	result, err := f.service.Apply(f.ctx, research, dry)
	if err != nil {
		t.Fatal(err)
	}
	if !result.DryRun || !result.Change.IsZero() || result.Seq != 0 || len(result.RelationsAdded) != 0 {
		t.Errorf("dry run result: %+v", result)
	}
	if len(result.Pages) != 3 || pageResult(t, result, "companies/acme").Revision != 2 || len(result.Warnings) != 1 {
		t.Errorf("a dry run should report what the change would do: %+v", result)
	}
	if f.seq() != before || f.page("companies/acme").Revision != 1 {
		t.Error("a dry run wrote something")
	}
	if _, err := f.store.PageBySlug(f.ctx, "assets/north-field"); !wiki.HasCode(err, wiki.CodeNotFound) {
		t.Errorf("a dry run created a page: %v", err)
	}
	// The real change still applies afterwards.
	f.apply(jointVenture)
}

func TestDryRunShowsWhatWouldChange(t *testing.T) {
	f := setup(t, wiki.Options{})
	dry := change(t, jointVenture)
	dry.DryRun = true
	result, err := f.service.Apply(f.ctx, research, dry)
	if err != nil {
		t.Fatal(err)
	}
	preview := result.Preview
	if preview == nil || len(preview.Pages) != 3 || len(preview.RelationsAdded) != 5 || len(preview.RelationsEnded) != 0 {
		t.Fatalf("preview: %+v", preview)
	}
	// A new page is compared with an empty one. An edit shows the lines it adds.
	created, edited := preview.Pages[0], preview.Pages[2]
	if created.Page != "assets/north-field" || !slices.Equal(created.Changed, []string{"title", "body"}) ||
		created.BodyDiff != "@@ -1,0 +1,1 @@\n+Offshore gas field operated by [[companies/acme]] [@acme-10k-2025, p. 34].\n" {
		t.Errorf("a created page: %+v", created)
	}
	if edited.Page != "companies/acme" || !slices.Equal(edited.Changed, []string{"body"}) || len(edited.Fields) != 0 ||
		!strings.Contains(edited.BodyDiff, " - An office\n+- 50% of [[assets/north-field]], with [[companies/borealis]] [@acme-10k-2025, p. 34]\n") {
		t.Errorf("an edited page: %+v", edited)
	}
	// A new relation names its pages, one of which does not exist yet. It has
	// no ID, since none was made.
	owns := preview.RelationsAdded[0]
	if !owns.ID.IsZero() || owns.Type != "owns" || owns.From.Slug != "companies/acme" || owns.From.Title != "Acme" ||
		owns.To != (wiki.PageRef{Slug: "assets/north-field", Title: "North Field", Kind: "asset"}) ||
		owns.ValidFrom != "2019-01-01" || !sameJSON(owns.Properties, `{"share": 0.5}`) || len(owns.Citations) != 1 {
		t.Errorf("a relation to add: %+v", owns)
	}
	encoded, _ := json.Marshal(owns)
	if strings.Contains(string(encoded), `"id"`) {
		t.Errorf("a relation that does not exist should show no id: %s", encoded)
	}

	// A change that is made carries no preview, and neither does its record.
	made := f.apply(jointVenture)
	feed, err := f.service.Changes(f.ctx, research, made.Seq-1, 1)
	if made.Preview != nil || err != nil || feed.Changes[0].Preview != nil {
		t.Errorf("a preview outside a dry run: %+v, %+v, %v", made.Preview, feed, err)
	}

	// Fields other than the body show both values. An ended relation is shown
	// as the change would leave it, between pages as the change would leave them.
	rewrite, err := f.service.Apply(f.ctx, research, change(t, `{"reason": "Sell the field", "dry_run": true, "operations": [
		{"edit_page": {"page": "assets/north-field", "expected_revision": 1, "edits": [{"set_title": "North Field (sold)"}, {"set_tags": ["sold"]}]}},
		{"move_page": {"page": "assets/north-field", "new_slug": "assets/north-field-sold"}},
		{"end_relation": {"type": "owns", "from": "companies/acme", "to": "assets/north-field", "valid_to": "2026-06-30"}},
		{"end_relation": {"type": "jv_partner", "from": "companies/borealis", "to": "companies/acme", "retracted": true}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	preview = rewrite.Preview
	if len(preview.Pages) != 1 || len(preview.RelationsEnded) != 2 || len(preview.RelationsAdded) != 0 {
		t.Fatalf("preview: %+v", preview)
	}
	page := preview.Pages[0]
	if page.Page != "assets/north-field-sold" || !slices.Equal(page.Changed, []string{"title", "tags"}) || page.BodyDiff != "" || page.BodyDiffTruncated ||
		!reflect.DeepEqual(page.Fields, []wiki.FieldChange{{Field: "title", From: "North Field", To: "North Field (sold)"}, {Field: "tags", From: []string{}, To: []string{"sold"}}}) {
		t.Errorf("a retitled page: %+v", page)
	}
	sold, retracted := preview.RelationsEnded[0], preview.RelationsEnded[1]
	if sold.ID != made.RelationsAdded[0] || sold.Ended != wiki.EndReasonEnded || sold.ValidFrom != "2019-01-01" || sold.ValidTo != "2026-06-30" ||
		sold.To != (wiki.PageRef{Slug: "assets/north-field-sold", Title: "North Field (sold)", Kind: "asset"}) {
		t.Errorf("an ended relation: %+v", sold)
	}
	if retracted.ID != made.RelationsAdded[2] || retracted.Ended != wiki.EndReasonRetracted || retracted.ValidTo != "" {
		t.Errorf("a retracted relation: %+v", retracted)
	}
	if len(f.relations("companies/acme", false)) != 3 {
		t.Error("a dry run ended a relation")
	}
}

func TestDryRunShowsAnEditLateInALongLine(t *testing.T) {
	f := setup(t, wiki.Options{})
	prefix := strings.Repeat("油", 100)
	suffix := strings.Repeat(" field data", 50)
	seed := wiki.Change{
		Reason: "Record production",
		Operations: []wiki.Operation{{CreatePage: &wiki.CreatePage{
			Slug: "assets/field", Kind: "asset",
			Content: wiki.Content{Title: "Field", Body: prefix + " Output was 40. " + suffix},
		}}},
	}
	if _, err := f.service.Apply(f.ctx, research, seed); err != nil {
		t.Fatal(err)
	}
	dry := f.apply(`{"reason": "Correct production", "dry_run": true, "operations": [
		{"edit_page": {"page": "assets/field", "expected_revision": 1, "edits": [
			{"replace_text": {"old": "Output was 40.", "new": "Output was 50."}}
		]}}
	]}`)
	if dry.Preview == nil || len(dry.Preview.Pages) != 1 {
		t.Fatalf("want one preview page, got %+v", dry.Preview)
	}
	page := dry.Preview.Pages[0]
	if !page.BodyDiffTruncated || !strings.Contains(page.BodyDiff, "Output was 40.") ||
		!strings.Contains(page.BodyDiff, "Output was 50.") || strings.ContainsRune(page.BodyDiff, '�') {
		t.Errorf("want both values in a valid, truncated excerpt, got %+v", page)
	}
}

func TestDryRunBoundsItsDiffs(t *testing.T) {
	f := setup(t, wiki.Options{})
	var operations []string
	for i, name := range []string{"a", "b", "c", "d"} {
		lines := 150
		if i == 0 {
			lines = 50
		}
		body := strings.Repeat("A line of "+name+".\\n", lines)
		operations = append(operations, `{"create_page": {"slug": "assets/`+name+`", "kind": "asset", "title": "Asset `+name+`", "body": "`+body+`"}}`)
	}
	result, err := f.service.Apply(f.ctx, research, change(t, `{"reason": "Add four long pages", "dry_run": true, "operations": [`+strings.Join(operations, ",")+`]}`))
	if err != nil {
		t.Fatal(err)
	}
	total := 0
	for i, page := range result.Preview.Pages {
		lines := strings.Count(page.BodyDiff, "\n+")
		total += lines
		// Each page is cut at 100 lines, and the change at 300. The first page
		// is short and shown whole, which leaves the last one 50 lines.
		if want := []int{50, 100, 100, 50}[i]; lines != want || page.BodyDiffTruncated != (i > 0) {
			t.Errorf("page %d shows %d lines, truncated %v", i, lines, page.BodyDiffTruncated)
		}
	}
	if total != 300 {
		t.Errorf("the preview shows %d lines", total)
	}
}

func TestRetryReturnsTheFirstResult(t *testing.T) {
	f := setup(t, wiki.Options{})
	keyed := change(t, jointVenture)
	keyed.IdempotencyKey = "jv-1"
	first, err := f.service.Apply(f.ctx, research, keyed)
	if err != nil {
		t.Fatal(err)
	}
	after := f.seq()

	// The retry is the same change with its JSON laid out differently. Applied
	// afresh it would conflict, since Acme is no longer at revision 1.
	again := change(t, strings.ReplaceAll(jointVenture, `"properties": {"share": 0.5}, "valid_from": "2019-01-01"`, `"valid_from": "2019-01-01", "properties": { "share": 0.5 }`))
	again.IdempotencyKey = "jv-1"
	second, err := f.service.Apply(f.ctx, research, again)
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	if !second.Replayed || second.Change != first.Change || second.Seq != first.Seq || len(second.Pages) != 3 {
		t.Errorf("retry result: %+v", second)
	}
	if f.seq() != after {
		t.Error("the retry wrote a change")
	}

	different := change(t, `{"reason": "Something else", "idempotency_key": "jv-1", "operations": [{"archive_page": {"page": "companies/acme"}}]}`)
	_, err = f.service.Apply(f.ctx, research, different)
	wantCode(t, err, wiki.CodeIdempotencyMismatch)

	// Another caller cannot use the key to read the first caller's result.
	other := wiki.WithPrincipal(context.Background(), wiki.Principal{Actor: "someone-else"})
	_, err = f.service.Apply(other, research, keyed)
	wantCode(t, err, wiki.CodeIdempotencyMismatch)
}

func TestStaleEditGetsADiff(t *testing.T) {
	f := setup(t, wiki.Options{})
	f.apply(`{"reason": "Correct the founding year", "operations": [{"edit_page": {"page": "companies/acme", "expected_revision": 1, "edits": [
		{"replace_text": {"old": "Founded in 1990.", "new": "Founded in 1989."}}, {"set_summary": "An oil and gas company."}]}}]}`)

	refused := f.refuse(wiki.CodeConflict, `{"reason": "Add an office", "operations": [{"edit_page": {"page": "companies/acme", "expected_revision": 1, "edits": [
		{"append": {"section": "Assets", "text": "- A second office"}}]}}]}`)
	if refused.Details["current_revision"] != 2 || refused.Details["expected_revision"] != 1 || refused.Details["page"] != "companies/acme" {
		t.Errorf("details: %+v", refused.Details)
	}
	if changed, _ := refused.Details["changed"].([]string); !slices.Equal(changed, []string{"summary", "body"}) {
		t.Errorf("changed: %v", refused.Details["changed"])
	}
	diff, _ := refused.Details["body_diff"].(string)
	if !strings.Contains(diff, "-Founded in 1990.\n+Founded in 1989.\n") || !strings.HasPrefix(diff, "@@ ") {
		t.Errorf("diff:\n%s", diff)
	}
	if strings.HasPrefix(refused.Message, "operation") {
		t.Errorf("a change with one operation should not name it: %s", refused.Message)
	}

	future := f.refuse(wiki.CodeConflict, `{"reason": "x", "operations": [{"edit_page": {"page": "companies/acme", "expected_revision": 9, "edits": [{"set_summary": "y"}]}}]}`)
	if _, has := future.Details["body_diff"]; has || !strings.Contains(future.Message, "no revision 9") {
		t.Errorf("an expected revision that does not exist: %+v", future)
	}
}

// racing lets another request commit at a specific point in a service call.
type racing struct {
	wiki.Store
	before    func()
	afterMiss func()
}

func (r *racing) InWiki(id wiki.WikiID) wiki.WikiStore {
	return &racingWiki{WikiStore: r.Store.InWiki(id), racing: r}
}

type racingWiki struct {
	wiki.WikiStore
	racing *racing
}

func (w *racingWiki) Commit(ctx context.Context, prepared wiki.PreparedChange) (wiki.ChangeResult, error) {
	if before := w.racing.before; before != nil {
		w.racing.before = nil
		before()
	}
	return w.WikiStore.Commit(ctx, prepared)
}

func (w *racingWiki) FindChange(ctx context.Context, key string, fingerprint []byte) (wiki.ChangeResult, bool, error) {
	result, found, err := w.WikiStore.FindChange(ctx, key, fingerprint)
	if after := w.racing.afterMiss; after != nil && err == nil && !found {
		w.racing.afterMiss = nil
		after()
	}
	return result, found, err
}

func TestRetryThatMissesTheFirstLookup(t *testing.T) {
	for _, samePayload := range []bool{true, false} {
		name := "different payload"
		if samePayload {
			name = "same payload"
		}
		t.Run(name, func(t *testing.T) {
			f := setup(t, wiki.Options{})
			payload := `{"reason": "Update Acme", "idempotency_key": "acme-summary", "operations": [
				{"edit_page": {"page": "companies/acme", "expected_revision": 1, "edits": [{"set_summary": "Updated."}]}}
			]}`
			var first wiki.ChangeResult
			race := &racing{Store: f.db, afterMiss: func() { first = f.apply(payload) }}
			retry := change(t, payload)
			if !samePayload {
				retry.Reason = "A different reason"
			}
			result, err := f.serve(race, wiki.Options{}).Apply(f.ctx, research, retry)
			if samePayload {
				if err != nil || !result.Replayed || result.Change != first.Change || result.Seq != first.Seq {
					t.Errorf("want replay of %+v, got %+v, %v", first, result, err)
				}
			} else {
				wantCode(t, err, wiki.CodeIdempotencyMismatch)
			}
			if page := f.page("companies/acme"); page.Revision != 2 {
				t.Errorf("want one edit, got revision %d", page.Revision)
			}
		})
	}
}

func TestConflictAtCommitReadsTheSame(t *testing.T) {
	f := setup(t, wiki.Options{})
	race := &racing{Store: f.db}
	race.before = func() {
		f.apply(`{"reason": "Win the race", "operations": [{"edit_page": {"page": "companies/acme", "expected_revision": 1, "edits": [
			{"replace_text": {"old": "Founded in 1990.", "new": "Founded in 1989."}}]}}]}`)
	}
	slow := f.serve(race, wiki.Options{})
	_, err := slow.Apply(f.ctx, research, change(t, `{"reason": "Lose the race", "operations": [{"edit_page": {"page": "companies/acme", "expected_revision": 1, "edits": [
		{"append": {"text": "More."}}]}}]}`))
	refused := wantCode(t, err, wiki.CodeConflict)
	if diff, _ := refused.Details["body_diff"].(string); !strings.Contains(diff, "+Founded in 1989.") || refused.Details["current_revision"] != 2 {
		t.Errorf("a conflict found at commit should carry the same help: %+v", refused.Details)
	}
	if f.page("companies/acme").Revision != 2 {
		t.Error("the losing edit was written")
	}
}

func TestDuplicateNames(t *testing.T) {
	f := setup(t, wiki.Options{})
	refused := f.refuse(wiki.CodePossibleDuplicate, `{"reason": "Add Acme", "operations": [
		{"create_page": {"slug": "companies/acme-corporation", "kind": "company", "title": "ACME corp."}}]}`)
	encoded, _ := json.Marshal(refused.Details)
	if !strings.Contains(string(encoded), `"slug":"companies/acme"`) || !strings.Contains(refused.Message, "allow_duplicate_name") {
		t.Errorf("the error should name the existing page: %s, %s", refused.Message, encoded)
	}

	// An alias counts, and so does a page created earlier in the same change.
	f.refuse(wiki.CodePossibleDuplicate, `{"reason": "Add Borealis", "operations": [
		{"create_page": {"slug": "companies/b", "kind": "company", "title": "Borealis Holdings", "aliases": ["BOREALIS"]}}]}`)
	inChange := f.refuse(wiki.CodePossibleDuplicate, `{"reason": "Add Cobalt twice", "operations": [
		{"create_page": {"slug": "companies/cobalt", "kind": "company", "title": "Cobalt"}},
		{"create_page": {"slug": "companies/cobalt-inc", "kind": "company", "title": "Cobalt Inc", "aliases": ["Cobalt"]}}]}`)
	if inChange.Details["operation"] != 1 || !strings.HasPrefix(inChange.Message, "operation 1 (create_page): ") {
		t.Errorf("the error should name the second operation: %+v", inChange)
	}

	result := f.apply(`{"reason": "Add the other Acme", "operations": [
		{"create_page": {"slug": "companies/acme-uk", "kind": "company", "title": "Acme", "allow_duplicate_name": true}}]}`)
	if len(result.Pages) != 1 || !result.Pages[0].Created {
		t.Errorf("allow_duplicate_name should create the page: %+v", result)
	}

	// Renaming an existing page onto another page's name only warns.
	renamed := f.apply(`{"reason": "Rename", "operations": [{"edit_page": {"page": "companies/borealis", "expected_revision": 1, "edits": [
		{"set_aliases": ["Borealis", "Acme Corp"]}]}}]}`)
	if !slices.Contains(codes(renamed.Warnings), "duplicate_name") {
		t.Errorf("warnings: %+v", renamed.Warnings)
	}

	// A name that a page gives up in a change is free for a new page in that
	// same change.
	f.apply(`{"reason": "Split Borealis", "operations": [
		{"edit_page": {"page": "companies/borealis", "expected_revision": 2, "edits": [{"set_title": "Boreal"}, {"set_aliases": []}]}},
		{"create_page": {"slug": "companies/borealis-energy", "kind": "company", "title": "Borealis Energy"}}]}`)
}

func TestConcurrentCreateChecksNamesAtCommit(t *testing.T) {
	f := setup(t, wiki.Options{})
	slow := f.serve(&racing{Store: f.db, before: func() {
		f.apply(`{"reason":"Register the company","operations":[
			{"create_page":{"slug":"cobalt","kind":"company","title":"Cobalt Holdings","aliases":["Cobalt Inc."]}}
		]}`)
	}}, wiki.Options{})
	request := change(t, `{"reason":"Register another company","operations":[
		{"put_source":{"key":"filing","title":"Filing"}},
		{"create_page":{"slug":"other-cobalt","kind":"company","title":"COBALT INC"}}
	]}`)
	_, err := slow.Apply(f.ctx, research, request)
	refused := wantCode(t, err, wiki.CodePossibleDuplicate)
	encoded, err := json.Marshal(refused.Details["matches"])
	if err != nil || !strings.Contains(string(encoded), `"slug":"cobalt"`) {
		t.Fatalf("expected the competing page in matches, got %s (%v)", encoded, err)
	}
	_, err = f.store.Source(f.ctx, "filing")
	wantCode(t, err, wiki.CodeNotFound)
	_, err = f.store.PageBySlug(f.ctx, "other-cobalt")
	wantCode(t, err, wiki.CodeNotFound)

	request.Operations[1].CreatePage.AllowDuplicateName = true
	if _, err := slow.Apply(f.ctx, research, request); err != nil {
		t.Fatalf("explicit duplicate: %v", err)
	}
}

func TestCreateChecksNamesInOperationOrder(t *testing.T) {
	f := setup(t, wiki.Options{})
	// Acme is mentioned first, but its rename happens after the new page exists.
	result := f.apply(`{"reason":"Record the two companies","operations":[
		{"add_relation":{"type":"mentions","from":"companies/acme","to":"companies/borealis"}},
		{"create_page":{"slug":"cobalt","kind":"company","title":"Cobalt"}},
		{"edit_page":{"page":"companies/acme","expected_revision":1,"edits":[{"set_aliases":["Cobalt"]}]}}
	]}`)
	if !slices.Contains(codes(result.Warnings), "duplicate_name") {
		t.Errorf("expected the later edit to warn about the new page: %+v", result.Warnings)
	}
}

func TestUnknownSource(t *testing.T) {
	f := setup(t, wiki.Options{})
	f.apply(`{"reason": "Register the filing", "operations": [{"put_source": {"key": "acme-10k-2025", "title": "Acme 2025 Form 10-K"}}]}`)

	refused := f.refuse(wiki.CodeUnknownSource, `{"reason": "Cite", "operations": [{"edit_page": {"page": "companies/acme", "expected_revision": 1, "edits": [
		{"append": {"text": "Revenue rose [@acme-10k-2024, p. 3]."}}]}}]}`)
	if near, _ := refused.Details["closest"].([]string); !slices.Equal(near, []string{"acme-10k-2025"}) || refused.Details["source"] != "acme-10k-2024" {
		t.Errorf("details: %+v", refused.Details)
	}
	f.refuse(wiki.CodeUnknownSource, `{"reason": "Relate", "operations": [
		{"add_relation": {"type": "mentions", "from": "companies/acme", "to": "companies/borealis", "citations": [{"source": "nowhere"}]}}]}`)

	// A source put later in the change is too late for an earlier operation.
	f.refuse(wiki.CodeUnknownSource, `{"reason": "Wrong order", "operations": [
		{"edit_page": {"page": "companies/acme", "expected_revision": 1, "edits": [{"append": {"text": "See [@late]."}}]}},
		{"put_source": {"key": "late", "title": "Late"}}]}`)

	replaced := f.apply(`{"reason": "Fix the title", "operations": [{"put_source": {"key": "acme-10k-2025", "title": "Acme Form 10-K for 2025"}}]}`)
	if !slices.Equal(codes(replaced.Warnings), []string{"source_updated"}) {
		t.Errorf("warnings: %+v", replaced.Warnings)
	}
	same := f.apply(`{"reason": "Put it again", "operations": [{"put_source": {"key": "acme-10k-2025", "title": "Acme Form 10-K for 2025"}}]}`)
	if len(same.Warnings) != 0 {
		t.Errorf("putting the same source again should not warn: %+v", same.Warnings)
	}
	f.refuse(wiki.CodeValidationFailed, `{"reason": "Bad key", "operations": [{"put_source": {"key": "acme 10k", "title": "x"}}]}`)
}

// filings resolves a passage from the document a source names, which is how a
// host that keeps every version of a document would do it.
type filings map[string]string

func (f filings) Resolve(_ context.Context, source wiki.Source, locator string) (wiki.Passage, error) {
	text, ok := f[source.ExternalRef+"@"+source.Version]
	if !ok {
		return wiki.Passage{}, &wiki.Error{Code: wiki.CodeNotFound, Message: "no such document"}
	}
	return wiki.Passage{Text: text, Version: source.Version}, nil
}

func TestASourceKeepsItsDocument(t *testing.T) {
	f := setup(t, wiki.Options{Resolver: filings{
		"doc:812@2026-02-01": "Revenue was $4.1 billion.",
		"doc:812@2026-08-15": "Revenue was $3.8 billion, as restated.",
	}})
	f.apply(`{"reason": "Record revenue", "operations": [
		{"put_source": {"key": "acme-10k-2025", "title": "Acme 2025 Form 10-K", "external_ref": "doc:812", "version": "2026-02-01", "metadata": {"form": "10-K"}}},
		{"edit_page": {"page": "companies/acme", "expected_revision": 1, "edits": [{"append": {"text": "Revenue was $4.1 billion [@acme-10k-2025, p. 34]."}}]}}]}`)

	// The filing is restated. Its key cannot be pointed at the new version,
	// since revision 2 cites what the old version says.
	refused := f.refuse(wiki.CodeSourceMismatch, `{"reason": "Restate", "operations": [
		{"put_source": {"key": "acme-10k-2025", "title": "Acme 2025 Form 10-K/A", "external_ref": "doc:812", "version": "2026-08-15"}},
		{"edit_page": {"page": "companies/acme", "expected_revision": 2, "edits": [{"replace_text": {"old": "$4.1 billion", "new": "$3.8 billion"}}]}}]}`)
	stored, _ := refused.Details["stored"].(wiki.Source)
	if fields, _ := refused.Details["fields"].([]string); !slices.Equal(fields, []string{"version"}) || stored.Version != "2026-02-01" ||
		refused.Details["operation"] != 0 || !strings.Contains(refused.Message, "new key") {
		t.Errorf("error: %+v", refused)
	}
	if f.page("companies/acme").Revision != 2 {
		t.Error("a refused change was written")
	}

	// The restatement is a new source, and the page moves on to it.
	f.apply(`{"reason": "Restate revenue", "operations": [
		{"put_source": {"key": "acme-10k-2025-a", "title": "Acme 2025 Form 10-K/A", "external_ref": "doc:812", "version": "2026-08-15"}},
		{"edit_page": {"page": "companies/acme", "expected_revision": 2, "edits": [{"replace_text": {
			"old": "$4.1 billion [@acme-10k-2025, p. 34]", "new": "$3.8 billion [@acme-10k-2025-a, p. 34]"}}]}}]}`)

	// The old revision still cites what its author read.
	old := f.read(wiki.ReadRequest{Page: "companies/acme", Revision: 2})
	if len(old.Sources) != 1 || old.Sources[0].Key != "acme-10k-2025" || old.Sources[0].Version != "2026-02-01" {
		t.Errorf("the sources of revision 2: %+v", old.Sources)
	}
	passage := func(key string) string {
		cited, err := f.service.Source(f.ctx, research, key, "p. 34")
		if err != nil || cited.Passage == nil {
			t.Fatalf("source %s: %+v, %v", key, cited, err)
		}
		return cited.Passage.Text
	}
	if passage("acme-10k-2025") != "Revenue was $4.1 billion." || passage("acme-10k-2025-a") != "Revenue was $3.8 billion, as restated." {
		t.Errorf("passages: %q and %q", passage("acme-10k-2025"), passage("acme-10k-2025-a"))
	}
	if now := f.read(wiki.ReadRequest{Page: "companies/acme"}); len(now.Sources) != 1 || now.Sources[0].Key != "acme-10k-2025-a" {
		t.Errorf("the sources of the current revision: %+v", now.Sources)
	}

	// What was left empty can be filled in, once. Putting the key again with
	// less changes nothing, so an agent can register a source it is not sure
	// is there.
	filled := f.apply(`{"reason": "Add the link", "operations": [{"put_source": {"key": "acme-10k-2025", "title": "Acme 2025 Form 10-K", "uri": "https://example.com/10k"}}]}`)
	again := f.apply(`{"reason": "Make sure it is there", "operations": [{"put_source": {"key": "acme-10k-2025", "title": "Acme 2025 Form 10-K"}}]}`)
	if len(filled.Warnings) != 0 || len(again.Warnings) != 0 {
		t.Errorf("warnings: %+v, %+v", filled.Warnings, again.Warnings)
	}
	source, err := f.store.Source(f.ctx, "acme-10k-2025")
	if err != nil || source.URI != "https://example.com/10k" || source.ExternalRef != "doc:812" || source.Version != "2026-02-01" || !sameJSON(source.Metadata, `{"form": "10-K"}`) {
		t.Errorf("the source: %+v, %v", source, err)
	}
	moved := f.refuse(wiki.CodeSourceMismatch, `{"reason": "Move it", "operations": [{"put_source": {"key": "acme-10k-2025", "title": "Acme 2025 Form 10-K", "uri": "https://example.com/other", "external_ref": "doc:900"}}]}`)
	if fields, _ := moved.Details["fields"].([]string); !slices.Equal(fields, []string{"uri", "external_ref"}) {
		t.Errorf("fields: %+v", moved.Details)
	}
}

// Two writers register one new key as two different documents. The second is
// refused when it commits, though the key was free when it was planned.
func TestASourceKeepsItsDocumentInARace(t *testing.T) {
	f := setup(t, wiki.Options{})
	race := &racing{Store: f.db}
	race.before = func() {
		f.apply(`{"reason": "Win the race", "operations": [{"put_source": {"key": "acme-10k-2025", "title": "Acme 2025 Form 10-K", "version": "2026-02-01"}}]}`)
	}
	slow := f.serve(race, wiki.Options{})
	_, err := slow.Apply(f.ctx, research, change(t, `{"reason": "Lose the race", "operations": [
		{"put_source": {"key": "acme-10k-2025", "title": "Acme 2025 Form 10-K/A", "version": "2026-08-15"}},
		{"edit_page": {"page": "companies/acme", "expected_revision": 1, "edits": [{"append": {"text": "Restated [@acme-10k-2025]."}}]}}]}`))
	wantCode(t, err, wiki.CodeSourceMismatch)
	source, err := f.store.Source(f.ctx, "acme-10k-2025")
	if err != nil || source.Version != "2026-02-01" || source.Title != "Acme 2025 Form 10-K" || f.page("companies/acme").Revision != 1 {
		t.Errorf("the losing change was written: %+v, %v", source, err)
	}
}

func TestTitleOnlySourceUpdateKeepsConcurrentMetadata(t *testing.T) {
	f := setup(t, wiki.Options{})
	f.apply(`{"reason": "Register", "operations": [
		{"put_source": {"key": "filing", "title": "Original", "metadata": {"year": 2024}}}
	]}`)
	race := &racing{Store: f.db, before: func() {
		f.apply(`{"reason": "Correct the year", "operations": [
			{"put_source": {"key": "filing", "title": "Original", "metadata": {"year": 2025}}}
		]}`)
	}}
	slow := f.serve(race, wiki.Options{})
	_, err := slow.Apply(f.ctx, research, change(t, `{"reason": "Retitle", "operations": [
		{"put_source": {"key": "filing", "title": "Retitled"}}
	]}`))
	if err != nil {
		t.Fatal(err)
	}
	source, err := f.store.Source(f.ctx, "filing")
	if err != nil || source.Title != "Retitled" || !sameJSON(source.Metadata, `{"year": 2025}`) {
		t.Errorf("want updated title and metadata, got %+v, %v", source, err)
	}
}

func TestSlugs(t *testing.T) {
	f := setup(t, wiki.Options{})
	invalid := f.refuse(wiki.CodeValidationFailed, `{"reason": "Add", "operations": [
		{"create_page": {"slug": "Companies/Cobalt Mining", "kind": "company", "title": "Cobalt Mining"}}]}`)
	if invalid.Details["suggestion"] != "companies/cobalt-mining" {
		t.Errorf("details: %+v", invalid.Details)
	}
	f.refuse(wiki.CodeAlreadyExists, `{"reason": "Add", "operations": [
		{"create_page": {"slug": "companies/acme", "kind": "company", "title": "Another", "allow_duplicate_name": true}}]}`)

	for wrong, want := range map[string]string{
		"companies/acmee":     "companies/acme", // spelled almost the same
		"acme-corp":           "companies/acme", // an alias, as a slug
		"firms/borealis":      "companies/borealis",
		"Companies/Acme Corp": "companies/acme",
	} {
		missing := f.refuse(wiki.CodeNotFound, `{"reason": "Archive", "operations": [{"archive_page": {"page": "`+wrong+`"}}]}`)
		if suggestions, _ := missing.Details["suggestions"].([]string); !slices.Contains(suggestions, want) {
			t.Errorf("%s: suggestions %v, want %s", wrong, missing.Details["suggestions"], want)
		}
	}
	nothing := f.refuse(wiki.CodeNotFound, `{"reason": "Archive", "operations": [{"archive_page": {"page": "zzz/qqq"}}]}`)
	if _, has := nothing.Details["suggestions"]; has {
		t.Errorf("nothing is close to zzz/qqq: %+v", nothing.Details)
	}

	unknownKind := f.refuse(wiki.CodeValidationFailed, `{"reason": "Add", "operations": [
		{"create_page": {"slug": "people/ada", "kind": "person", "title": "Ada"}}]}`)
	if kinds, _ := unknownKind.Details["kinds"].([]string); !slices.Equal(kinds, []string{"asset", "company", "definition"}) {
		t.Errorf("details: %+v", unknownKind.Details)
	}
}

func TestExternalIDs(t *testing.T) {
	f := setup(t, wiki.Options{})
	f.apply(`{"reason": "Add", "operations": [
		{"create_page": {"slug": "companies/cobalt", "kind": "company", "title": "Cobalt", "external_ids": [{"scheme": "cik", "value": "0001"}]}}]}`)
	if page, err := f.store.PageByExternalID(f.ctx, wiki.ExternalID{Scheme: "cik", Value: "0001"}); err != nil || page.Slug != "companies/cobalt" {
		t.Errorf("lookup by external id: %+v, %v", page, err)
	}
	held := f.refuse(wiki.CodeAlreadyExists, `{"reason": "Add", "operations": [
		{"create_page": {"slug": "companies/cobalt-2", "kind": "company", "title": "Cobalt Two", "external_ids": [{"scheme": "cik", "value": "0001"}]}}]}`)
	if held.Details["page"] != "companies/cobalt" {
		t.Errorf("details: %+v", held.Details)
	}
	f.refuse(wiki.CodeAlreadyExists, `{"reason": "Add two", "operations": [
		{"create_page": {"slug": "companies/d", "kind": "company", "title": "D", "external_ids": [{"scheme": "cik", "value": "0002"}]}},
		{"create_page": {"slug": "companies/e", "kind": "company", "title": "E", "external_ids": [{"scheme": "cik", "value": "0002"}]}}]}`)
	f.refuse(wiki.CodeValidationFailed, `{"reason": "Add", "operations": [
		{"create_page": {"slug": "companies/f", "kind": "company", "title": "F", "external_ids": [{"scheme": "my:scheme", "value": "1"}]}}]}`)
}

func TestEditsThroughTheService(t *testing.T) {
	f := setup(t, wiki.Options{})
	// An edit error keeps its code and details, and gains its place in the change.
	ambiguous := f.refuse(wiki.CodeAmbiguousText, `{"reason": "Two things", "operations": [
		{"archive_page": {"page": "companies/borealis"}},
		{"edit_page": {"page": "companies/acme", "expected_revision": 1, "edits": [{"replace_text": {"old": "is", "new": "was"}}]}}]}`)
	if ambiguous.Details["operation"] != 1 || ambiguous.Details["count"] != 2 || !strings.HasPrefix(ambiguous.Message, "operation 1 (edit_page): edit 0: ") {
		t.Errorf("error: %+v", ambiguous)
	}
	if f.page("companies/borealis").ArchivedAt != nil {
		t.Error("the first operation of a failed change was applied")
	}
	missing := f.refuse(wiki.CodeSectionNotFound, `{"reason": "x", "operations": [{"edit_page": {"page": "companies/acme", "expected_revision": 1, "edits": [
		{"append": {"section": "Liabilities", "text": "None."}}]}}]}`)
	if sections, _ := missing.Details["sections"].([]string); !slices.Equal(sections, []string{"Assets", "History"}) {
		t.Errorf("details: %+v", missing.Details)
	}

	// Content is tidied on the way in.
	f.apply(`{"reason": "Tidy", "operations": [{"edit_page": {"page": "companies/acme", "expected_revision": 1, "edits": [
		{"set_title": "  Acme   Energy "}, {"set_aliases": ["Acme Corp", "acme  energy", "ACME CORP.", " Acme "]}, {"set_tags": ["Energy", "energy", " Oil  Gas "]},
		{"set_properties": {"ticker": "ACM", "country": "US"}}]}}]}`)
	got := f.content("companies/acme")
	if got.Title != "Acme Energy" || !slices.Equal(got.Aliases, []string{"Acme Corp", "Acme"}) || !slices.Equal(got.Tags, []string{"energy", "oil gas"}) ||
		!sameJSON(got.Properties, `{"ticker": "ACM", "country": "US"}`) {
		t.Errorf("content: %+v, properties %s", got, got.Properties)
	}
	// An edit that only reorders properties, or repeats a tag in other letters,
	// changes nothing.
	f.refuse(wiki.CodeValidationFailed, `{"reason": "Nothing", "operations": [{"edit_page": {"page": "companies/acme", "expected_revision": 2, "edits": [
		{"set_properties": {"ticker": "ACM", "country": "US"}}, {"set_tags": ["ENERGY", "Oil Gas"]}]}}]}`)

	// Reverting brings the first revision back as a new one.
	reverted := f.apply(`{"reason": "Undo", "operations": [{"edit_page": {"page": "companies/acme", "expected_revision": 2, "edits": [{"revert_to": 1}]}}]}`)
	if reverted.Pages[0].Revision != 3 || f.content("companies/acme").Title != "Acme" {
		t.Errorf("revert: %+v", reverted.Pages)
	}
	gone := f.refuse(wiki.CodeNotFound, `{"reason": "Undo", "operations": [{"edit_page": {"page": "companies/acme", "expected_revision": 3, "edits": [{"revert_to": 7}]}}]}`)
	if !strings.Contains(gone.Message, "from 1 to 3") {
		t.Errorf("message: %s", gone.Message)
	}

	f.refuse(wiki.CodeValidationFailed, `{"reason": "Twice", "operations": [
		{"edit_page": {"page": "companies/acme", "expected_revision": 3, "edits": [{"set_summary": "a"}]}},
		{"edit_page": {"page": "companies/acme", "expected_revision": 3, "edits": [{"set_summary": "b"}]}}]}`)
	f.refuse(wiki.CodeValidationFailed, `{"reason": "Create then edit", "operations": [
		{"create_page": {"slug": "assets/rig", "kind": "asset", "title": "Rig"}},
		{"edit_page": {"page": "assets/rig", "expected_revision": 1, "edits": [{"set_summary": "b"}]}}]}`)
}

func TestMoves(t *testing.T) {
	f := setup(t, wiki.Options{})
	acme := f.page("companies/acme").ID

	// After a move, the old and the new slug both name the page in later
	// operations of the same change.
	result := f.apply(`{"reason": "Rename Acme", "operations": [
		{"move_page": {"page": "companies/acme", "new_slug": "companies/acme-energy"}},
		{"edit_page": {"page": "companies/acme", "expected_revision": 1, "edits": [{"set_title": "Acme Energy"}]}},
		{"add_relation": {"type": "jv_partner", "from": "companies/acme-energy", "to": "companies/borealis"}}]}`)
	moved := pageResult(t, result, "companies/acme-energy")
	if len(result.Pages) != 1 || moved.MovedFrom != "companies/acme" || moved.Revision != 2 {
		t.Errorf("pages: %+v", result.Pages)
	}
	if page := f.page("companies/acme"); page.ID != acme || page.Slug != "companies/acme-energy" {
		t.Errorf("the old slug should redirect: %+v", page)
	}

	// A slug freed in a change cannot be taken again in that same change.
	f.refuse(wiki.CodeValidationFailed, `{"reason": "Swap", "operations": [
		{"move_page": {"page": "companies/borealis", "new_slug": "companies/borealis-energy"}},
		{"create_page": {"slug": "companies/borealis", "kind": "company", "title": "Borealis Two"}}]}`)
	f.refuse(wiki.CodeAlreadyExists, `{"reason": "Collide", "operations": [{"move_page": {"page": "companies/borealis", "new_slug": "companies/acme-energy"}}]}`)
	f.refuse(wiki.CodeValidationFailed, `{"reason": "Nowhere", "operations": [{"move_page": {"page": "companies/borealis", "new_slug": "companies/borealis"}}]}`)

	// A page can take a slug that only redirects, and the result says so.
	taken := f.apply(`{"reason": "Reuse the old slug", "operations": [
		{"create_page": {"slug": "companies/acme", "kind": "company", "title": "Acme Holdings"}}]}`)
	if !slices.Equal(codes(taken.Warnings), []string{"redirect_replaced"}) {
		t.Errorf("warnings: %+v", taken.Warnings)
	}
	if page := f.page("companies/acme"); page.ID == acme {
		t.Error("the slug should now name the new page")
	}

	// Moving a new page within the change that creates it also works.
	both := f.apply(`{"reason": "Create and move", "operations": [
		{"create_page": {"slug": "assets/rig", "kind": "asset", "title": "Rig"}},
		{"move_page": {"page": "assets/rig", "new_slug": "assets/rig-1"}},
		{"archive_page": {"page": "assets/rig"}}]}`)
	if page := pageResult(t, both, "assets/rig-1"); !page.Created || page.MovedFrom != "assets/rig" || !page.Archived {
		t.Errorf("page: %+v", page)
	}
	if page := f.page("assets/rig"); page.Slug != "assets/rig-1" || page.ArchivedAt == nil {
		t.Errorf("stored: %+v", page)
	}
}

func TestArchiving(t *testing.T) {
	f := setup(t, wiki.Options{})
	f.apply(`{"reason": "Relate", "operations": [{"add_relation": {"type": "jv_partner", "from": "companies/acme", "to": "companies/borealis"}}]}`)

	archived := f.apply(`{"reason": "Archive Acme", "operations": [{"archive_page": {"page": "companies/acme"}}]}`)
	if page := archived.Pages[0]; !page.Archived || page.Revision != 1 {
		t.Errorf("page: %+v", page)
	}
	if got := codes(archived.Warnings); !slices.Equal(got, []string{"archived_page_linked", "archived_page_related"}) {
		t.Errorf("warnings: %+v", archived.Warnings)
	}
	if f.page("companies/acme").ArchivedAt == nil {
		t.Error("the page is not archived")
	}
	f.refuse(wiki.CodeValidationFailed, `{"reason": "Again", "operations": [{"archive_page": {"page": "companies/acme"}}]}`)
	f.refuse(wiki.CodeValidationFailed, `{"reason": "Not archived", "operations": [{"unarchive_page": {"page": "companies/borealis"}}]}`)
	f.refuse(wiki.CodeValidationFailed, `{"reason": "Edit", "operations": [{"edit_page": {"page": "companies/acme", "expected_revision": 1, "edits": [{"set_summary": "x"}]}}]}`)

	// Unarchiving and editing in one change works, in that order.
	back := f.apply(`{"reason": "Bring Acme back", "operations": [
		{"unarchive_page": {"page": "companies/acme"}},
		{"edit_page": {"page": "companies/acme", "expected_revision": 1, "edits": [{"set_summary": "Back."}]}}]}`)
	if page := back.Pages[0]; !page.Unarchived || page.Archived || page.Revision != 2 {
		t.Errorf("page: %+v", page)
	}
	if f.page("companies/acme").ArchivedAt != nil {
		t.Error("the page is still archived")
	}

	// Archiving and unarchiving in one change comes to nothing, whatever the order.
	f.apply(`{"reason": "Archive Borealis", "operations": [{"archive_page": {"page": "companies/borealis"}}]}`)
	net := f.apply(`{"reason": "There and back", "operations": [
		{"unarchive_page": {"page": "companies/borealis"}}, {"archive_page": {"page": "companies/borealis"}},
		{"put_source": {"key": "s", "title": "S"}}]}`)
	if page := net.Pages[0]; page.Archived || page.Unarchived || f.page("companies/borealis").ArchivedAt == nil {
		t.Errorf("page: %+v", page)
	}
	if len(net.Warnings) != 0 {
		t.Errorf("a page that stays archived was not archived by this change, so it earns no warning: %+v", net.Warnings)
	}
}

func TestEditConflictsWithConcurrentArchive(t *testing.T) {
	f := setup(t, wiki.Options{})
	race := &racing{Store: f.db, before: func() {
		f.apply(`{"reason": "Archive Acme", "operations": [{"archive_page": {"page": "companies/acme"}}]}`)
	}}
	slow := f.serve(race, wiki.Options{})
	_, err := slow.Apply(f.ctx, research, change(t, `{"reason": "Update Acme", "operations": [
		{"put_source": {"key": "filing", "title": "Filing"}},
		{"edit_page": {"page": "companies/acme", "expected_revision": 1, "edits": [{"set_summary": "Updated."}]}}
	]}`))
	conflict := wantCode(t, err, wiki.CodeConflict)
	if conflict.Details["archived"] != true || !strings.Contains(conflict.Message, "now archived") {
		t.Errorf("want archive conflict, got %+v", conflict)
	}
	if page := f.page("companies/acme"); page.ArchivedAt == nil || page.Revision != 1 {
		t.Errorf("want archived page at revision 1, got %+v", page)
	}
	_, err = f.store.Source(f.ctx, "filing")
	wantCode(t, err, wiki.CodeNotFound)
}

func TestRelations(t *testing.T) {
	f := setup(t, wiki.Options{})
	f.apply(`{"reason": "Add the field", "operations": [{"create_page": {"slug": "assets/north-field", "kind": "asset", "title": "North Field"}}]}`)

	backwards := f.refuse(wiki.CodeValidationFailed, `{"reason": "Own", "operations": [
		{"add_relation": {"type": "owns", "from": "assets/north-field", "to": "companies/acme"}}]}`)
	if !strings.Contains(backwards.Message, `Swap them: from "companies/acme" to "assets/north-field"`) {
		t.Errorf("message: %s", backwards.Message)
	}
	f.refuse(wiki.CodeValidationFailed, `{"reason": "Own", "operations": [{"add_relation": {"type": "owns", "from": "companies/acme", "to": "companies/borealis"}}]}`)
	f.refuse(wiki.CodeValidationFailed, `{"reason": "Self", "operations": [{"add_relation": {"type": "mentions", "from": "companies/acme", "to": "companies/acme"}}]}`)
	unknown := f.refuse(wiki.CodeValidationFailed, `{"reason": "Own", "operations": [{"add_relation": {"type": "controls", "from": "companies/acme", "to": "assets/north-field"}}]}`)
	if types, _ := unknown.Details["types"].([]string); !slices.Equal(types, []string{"jv_partner", "leases", "mentions", "owns"}) {
		t.Errorf("details: %+v", unknown.Details)
	}
	share := f.refuse(wiki.CodeValidationFailed, `{"reason": "Own", "operations": [
		{"add_relation": {"type": "owns", "from": "companies/acme", "to": "assets/north-field", "properties": {"share": 50}}}]}`)
	if problems, _ := share.Details["problems"].([]wiki.Problem); len(problems) != 1 || problems[0].Path != "/share" {
		t.Errorf("details: %+v", share.Details)
	}
	f.refuse(wiki.CodeValidationFailed, `{"reason": "Own", "operations": [
		{"add_relation": {"type": "owns", "from": "companies/acme", "to": "assets/north-field", "valid_from": "2020-01-01", "valid_to": "2019-01-01"}}]}`)

	first := f.apply(`{"reason": "Own 40%", "operations": [
		{"add_relation": {"type": "owns", "from": "companies/acme", "to": "assets/north-field", "properties": {"share": 0.4}, "valid_from": "2019-01-01"}},
		{"add_relation": {"type": "jv_partner", "from": "companies/acme", "to": "companies/borealis"}}]}`)

	// A symmetric relation is found from either end.
	other := f.apply(`{"reason": "Partner again", "operations": [{"add_relation": {"type": "jv_partner", "from": "companies/borealis", "to": "companies/acme"}}]}`)
	if !slices.Contains(codes(other.Warnings), "similar_relation") {
		t.Errorf("warnings: %+v", other.Warnings)
	}
	many := f.refuse(wiki.CodeValidationFailed, `{"reason": "End", "operations": [{"end_relation": {"type": "jv_partner", "from": "companies/acme", "to": "companies/borealis"}}]}`)
	if matches, _ := many.Details["matches"].([]wiki.Relation); len(matches) != 2 {
		t.Errorf("details: %+v", many.Details)
	}

	// Correcting a relation: end the old one and add the new one in one change.
	// The new one is then no duplicate.
	corrected := f.apply(`{"reason": "The share rose to 50%", "operations": [
		{"add_relation": {"type": "owns", "from": "companies/acme", "to": "assets/north-field", "properties": {"share": 0.5}, "valid_from": "2021-01-01"}},
		{"end_relation": {"type": "owns", "from": "companies/acme", "to": "assets/north-field", "valid_to": "2020-12-31"}}]}`)
	if !slices.Equal(corrected.RelationsEnded, first.RelationsAdded[:1]) || slices.Contains(codes(corrected.Warnings), "similar_relation") {
		t.Errorf("result: %+v", corrected)
	}
	ended, err := f.store.Relation(f.ctx, first.RelationsAdded[0])
	if err != nil || ended.End == nil || ended.End.Reason != wiki.EndReasonEnded || ended.ValidTo != "2020-12-31" {
		t.Errorf("ended relation: %+v, %v", ended, err)
	}

	f.refuse(wiki.CodeValidationFailed, `{"reason": "Too early", "operations": [
		{"end_relation": {"type": "owns", "from": "companies/acme", "to": "assets/north-field", "valid_to": "2001-01-01"}}]}`)
	retracted := f.apply(`{"reason": "Never partners twice", "operations": [{"end_relation": {"id": "` + other.RelationsAdded[0].String() + `", "retracted": true}}]}`)
	if got, _ := f.store.Relation(f.ctx, retracted.RelationsEnded[0]); got.End == nil || got.End.Reason != wiki.EndReasonRetracted {
		t.Errorf("retracted relation: %+v", got)
	}
	f.refuse(wiki.CodeConflict, `{"reason": "Again", "operations": [{"end_relation": {"id": "`+other.RelationsAdded[0].String()+`"}}]}`)
	f.refuse(wiki.CodeNotFound, `{"reason": "None", "operations": [{"end_relation": {"type": "leases", "from": "companies/acme", "to": "assets/north-field"}}]}`)
	f.refuse(wiki.CodeValidationFailed, `{"reason": "Twice", "operations": [
		{"end_relation": {"type": "jv_partner", "from": "companies/acme", "to": "companies/borealis"}},
		{"end_relation": {"id": "`+first.RelationsAdded[1].String()+`"}}]}`)
	if current := f.relations("companies/acme", false); len(current) != 2 {
		t.Errorf("acme has %d current relations, want 2", len(current))
	}
}

func TestPropertiesAndSchemas(t *testing.T) {
	f := setup(t, wiki.Options{})
	wrong := f.refuse(wiki.CodeValidationFailed, `{"reason": "Add", "operations": [
		{"create_page": {"slug": "companies/cobalt", "kind": "company", "title": "Cobalt", "properties": {"ticker": 7}}}]}`)
	if problems, _ := wrong.Details["problems"].([]wiki.Problem); len(problems) != 1 || problems[0].Path != "/ticker" {
		t.Errorf("details: %+v", wrong.Details)
	}
	f.refuse(wiki.CodeValidationFailed, `{"reason": "Add", "operations": [
		{"create_page": {"slug": "companies/cobalt", "kind": "company", "title": "Cobalt", "properties": ["ticker"]}}]}`)

	// The kind's schema becomes stricter. Borealis has no ticker.
	strict := wiki.PageKind{Name: "company", PropertiesSchema: json.RawMessage(`{"type": "object", "required": ["ticker"], "properties": {"ticker": {"type": "string"}}}`)}
	if err := f.service.DefinePageKind(f.ctx, research, strict); err != nil {
		t.Fatal(err)
	}
	f.refuse(wiki.CodeValidationFailed, `{"reason": "Add", "operations": [{"create_page": {"slug": "companies/cobalt", "kind": "company", "title": "Cobalt"}}]}`)

	// An edit that leaves the properties alone goes through with a warning.
	warned := f.apply(`{"reason": "Summarize", "operations": [{"edit_page": {"page": "companies/borealis", "expected_revision": 1, "edits": [{"set_summary": "A partner."}]}}]}`)
	if !slices.Equal(codes(warned.Warnings), []string{"properties_do_not_fit"}) {
		t.Errorf("warnings: %+v", warned.Warnings)
	}
	// An edit that sets them must get them right.
	f.refuse(wiki.CodeValidationFailed, `{"reason": "Set", "operations": [{"edit_page": {"page": "companies/borealis", "expected_revision": 2, "edits": [{"set_properties": {"country": "NO"}}]}}]}`)
	fixed := f.apply(`{"reason": "Set", "operations": [{"edit_page": {"page": "companies/borealis", "expected_revision": 2, "edits": [{"set_properties": {"ticker": "BOR"}}]}}]}`)
	if len(fixed.Warnings) != 0 {
		t.Errorf("warnings: %+v", fixed.Warnings)
	}
}

func TestDefinitions(t *testing.T) {
	f := setup(t, wiki.Options{})
	for name, kind := range map[string]wiki.PageKind{
		"upper case name":   {Name: "Person"},
		"schema not object": {Name: "person", PropertiesSchema: json.RawMessage(`"string"`)},
		"schema is broken":  {Name: "person", PropertiesSchema: json.RawMessage(`{"type": "objekt"}`)},
		"schema calls out":  {Name: "person", PropertiesSchema: json.RawMessage(`{"$ref": "https://example.com/person.json"}`)},
	} {
		if err := f.service.DefinePageKind(f.ctx, research, kind); !wiki.HasCode(err, wiki.CodeValidationFailed) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	for name, relationType := range map[string]wiki.RelationType{
		"unknown kind":           {Name: "employs", ToKinds: []string{"person"}},
		"symmetric with inverse": {Name: "peer", Symmetric: true, InverseLabel: "peer_of"},
		"bad name":               {Name: "works at"},
	} {
		if err := f.service.DefineRelationType(f.ctx, research, relationType); !wiki.HasCode(err, wiki.CodeValidationFailed) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	if err := f.service.DefinePageKind(f.ctx, research, wiki.PageKind{Name: "person", Description: " Someone. "}); err != nil {
		t.Fatal(err)
	}
	if err := f.service.DefineRelationType(f.ctx, research, wiki.RelationType{Name: "employs", FromKinds: []string{"company", "company"}, ToKinds: []string{"person"}}); err != nil {
		t.Fatal(err)
	}
	types, err := f.store.RelationTypes(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(types, func(relationType wiki.RelationType) bool { return relationType.Name == "employs" })
	if i < 0 || !slices.Equal(types[i].FromKinds, []string{"company"}) {
		t.Errorf("types: %+v", types)
	}
}

func TestAuthorization(t *testing.T) {
	var asked []wiki.Permission
	readOnly := wiki.AuthorizerFunc(func(_ context.Context, principal wiki.Principal, w wiki.Wiki, permission wiki.Permission) error {
		asked = append(asked, permission)
		if principal.Actor == "admin" || w.Slug != research {
			return nil
		}
		return &wiki.Error{Code: wiki.CodeForbidden, Message: "this caller can only read"}
	})
	f := setup(t, wiki.Options{})
	guarded := f.serve(f.db, wiki.Options{Authorizer: readOnly})
	archive := change(t, `{"reason": "Archive", "operations": [{"archive_page": {"page": "companies/acme"}}]}`)

	_, err := guarded.Apply(context.Background(), research, archive)
	wantCode(t, err, wiki.CodeUnauthenticated)
	_, err = guarded.Apply(f.ctx, research, archive)
	wantCode(t, err, wiki.CodeForbidden)
	err = guarded.DefinePageKind(f.ctx, research, wiki.PageKind{Name: "person"})
	wantCode(t, err, wiki.CodeForbidden)
	if !slices.Equal(asked, []wiki.Permission{wiki.PermissionWrite, wiki.PermissionAdmin}) {
		t.Errorf("permissions asked for: %v", asked)
	}
	// A dry run needs the same permission as the real change.
	dry := archive
	dry.DryRun = true
	_, err = guarded.Apply(f.ctx, research, dry)
	wantCode(t, err, wiki.CodeForbidden)
	if f.page("companies/acme").ArchivedAt != nil {
		t.Error("a refused change was applied")
	}

	admin := wiki.WithPrincipal(context.Background(), wiki.Principal{Actor: "admin"})
	if _, err := guarded.Apply(admin, research, archive); err != nil {
		t.Errorf("the admin should be allowed: %v", err)
	}
	_, err = guarded.Apply(admin, "no-such-wiki", archive)
	wantCode(t, err, wiki.CodeNotFound)

	if _, err := wiki.New(f.db, wiki.Options{}); err == nil {
		t.Error("a service with no authorizer should not be built")
	}
}

// vault resolves every citation except those of one page of one source.
type vault struct{ asked []string }

func (v *vault) Resolve(_ context.Context, source wiki.Source, locator string) (wiki.Passage, error) {
	v.asked = append(v.asked, source.Key+" "+locator)
	if locator == "p. 999" {
		return wiki.Passage{}, &wiki.Error{Code: wiki.CodeNotFound, Message: "the document has 80 pages"}
	}
	return wiki.Passage{Text: "..."}, nil
}

func TestResolverSeesNewCitations(t *testing.T) {
	resolver := &vault{}
	f := setup(t, wiki.Options{Resolver: resolver})
	f.apply(`{"reason": "Cite", "operations": [
		{"put_source": {"key": "acme-10k-2025", "title": "Acme 2025 Form 10-K", "external_ref": "doc:812"}},
		{"edit_page": {"page": "companies/acme", "expected_revision": 1, "edits": [{"append": {"text": "Revenue rose [@acme-10k-2025, p. 3]."}}]}}]}`)
	if !slices.Equal(resolver.asked, []string{"acme-10k-2025 p. 3"}) {
		t.Errorf("asked: %v", resolver.asked)
	}

	// The next edit adds one citation. The one already there is not asked about.
	resolver.asked = nil
	f.apply(`{"reason": "Cite more", "operations": [
		{"edit_page": {"page": "companies/acme", "expected_revision": 2, "edits": [{"append": {"text": "Costs fell [@acme-10k-2025, p. 4]."}}]}},
		{"add_relation": {"type": "mentions", "from": "companies/acme", "to": "companies/borealis", "citations": [{"source": "acme-10k-2025", "locator": "p. 4"}]}}]}`)
	if !slices.Equal(resolver.asked, []string{"acme-10k-2025 p. 4"}) {
		t.Errorf("asked: %v", resolver.asked)
	}

	refused := f.refuse(wiki.CodeNotFound, `{"reason": "Cite badly", "operations": [
		{"edit_page": {"page": "companies/acme", "expected_revision": 3, "edits": [{"append": {"text": "Profit [@acme-10k-2025, p. 999]."}}]}}]}`)
	if !strings.Contains(refused.Message, "[@acme-10k-2025, p. 999]") || !strings.Contains(refused.Message, "80 pages") || refused.Details["locator"] != "p. 999" {
		t.Errorf("error: %+v", refused)
	}
	if f.page("companies/acme").Revision != 3 {
		t.Error("a refused citation was written")
	}
}

func TestWantedPages(t *testing.T) {
	f := setup(t, wiki.Options{})
	result := f.apply(`{"reason": "Link", "operations": [
		{"edit_page": {"page": "companies/acme", "expected_revision": 1, "edits": [
			{"append": {"text": "See [[assets/rig]], [[assets/platform]], [[Borealis]] and [[companies/borealis]]. Not a link: ` + "`[[code]]`" + `."}}]}},
		{"create_page": {"slug": "assets/rig", "kind": "asset", "title": "Rig"}}]}`)
	var wanted []string
	for _, warning := range result.Warnings {
		if warning.Code != "wanted_page" || warning.Page != "companies/acme" {
			t.Errorf("unexpected warning: %+v", warning)
		}
		wanted = append(wanted, warning.Message)
	}
	if len(wanted) != 2 || !strings.Contains(wanted[0], "[[assets/platform]]") || !strings.Contains(wanted[1], "write [[companies/borealis]]") {
		t.Errorf("warnings: %q", wanted)
	}
	acme := pageResult(t, result, "companies/acme")
	if !slices.Equal(acme.LinksAdded, []string{"assets/rig", "assets/platform", "Borealis", "companies/borealis"}) {
		t.Errorf("links added: %v", acme.LinksAdded)
	}

	// Taking a link out is reported, and an old wanted link is not repeated.
	next := f.apply(`{"reason": "Unlink", "operations": [{"edit_page": {"page": "companies/acme", "expected_revision": 2, "edits": [
		{"replace_text": {"old": "[[assets/rig]], ", "new": ""}}]}}]}`)
	if page := next.Pages[0]; !slices.Equal(page.LinksRemoved, []string{"assets/rig"}) || len(page.LinksAdded) != 0 || len(next.Warnings) != 0 {
		t.Errorf("result: %+v", next)
	}
}

func TestFailedChangeLeavesNothing(t *testing.T) {
	f := setup(t, wiki.Options{})
	before := f.seq()
	broken := strings.Replace(jointVenture, `"type": "leases", "from": "companies/borealis"`, `"type": "leases", "from": "companies/nobody"`, 1)
	refused := f.refuse(wiki.CodeNotFound, broken)
	if refused.Details["operation"] != 7 {
		t.Errorf("details: %+v", refused.Details)
	}
	if f.seq() != before || f.page("companies/acme").Revision != 1 {
		t.Error("a failed change wrote something")
	}
	for _, slug := range []string{"assets/north-field", "assets/north-field-pipeline"} {
		if _, err := f.store.PageBySlug(f.ctx, slug); !wiki.HasCode(err, wiki.CodeNotFound) {
			t.Errorf("%s exists after a failed change: %v", slug, err)
		}
	}
	if _, err := f.store.Source(f.ctx, "acme-10k-2025"); !wiki.HasCode(err, wiki.CodeNotFound) {
		t.Errorf("the source exists after a failed change: %v", err)
	}
}

func TestLimits(t *testing.T) {
	f := setup(t, wiki.Options{})
	small := f.serve(f.db, wiki.Options{Limits: wiki.Limits{MaxOperations: 2, MaxBodyBytes: 40}})
	if got := small.Limits(); got.MaxOperations != 2 || got.MaxBodyBytes != 40 {
		t.Errorf("limits: %+v", got)
	}
	if got := f.service.Limits(); got.MaxOperations != wiki.DefaultMaxOperations || got.MaxBodyBytes != wiki.DefaultMaxBodyBytes {
		t.Errorf("default limits: %+v", got)
	}
	_, err := small.Apply(f.ctx, research, change(t, `{"reason": "Three", "operations": [
		{"put_source": {"key": "a", "title": "A"}}, {"put_source": {"key": "b", "title": "B"}}, {"put_source": {"key": "c", "title": "C"}}]}`))
	wantCode(t, err, wiki.CodeLimitExceeded)
	_, err = small.Apply(f.ctx, research, change(t, `{"reason": "Long", "operations": [
		{"create_page": {"slug": "assets/rig", "kind": "asset", "title": "Rig", "body": "`+strings.Repeat("word ", 10)+`"}}]}`))
	if limit := wantCode(t, err, wiki.CodeLimitExceeded); limit.Details["limit"] != 40 || limit.Details["size"] != 50 {
		t.Errorf("details: %+v", limit.Details)
	}

	for name, text := range map[string]string{
		"no reason":       `{"reason": " ", "operations": [{"archive_page": {"page": "companies/acme"}}]}`,
		"no operations":   `{"reason": "x", "operations": []}`,
		"key with spaces": `{"reason": "x", "idempotency_key": "a b", "operations": [{"archive_page": {"page": "companies/acme"}}]}`,
		"no title":        `{"reason": "x", "operations": [{"create_page": {"slug": "assets/rig", "kind": "asset", "title": " "}}]}`,
		"a NUL byte":      `{"reason": "x", "operations": [{"create_page": {"slug": "assets/rig", "kind": "asset", "title": "Rig", "body": "a\u0000b"}}]}`,
	} {
		if _, err := f.service.Apply(f.ctx, research, change(t, text)); !wiki.HasCode(err, wiki.CodeValidationFailed) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	long := bytes.Repeat([]byte("k"), 201)
	_, err = f.service.Apply(f.ctx, research, change(t, `{"reason": "x", "idempotency_key": "`+string(long)+`", "operations": [{"archive_page": {"page": "companies/acme"}}]}`))
	wantCode(t, err, wiki.CodeLimitExceeded)
}

func TestLongLinkTargetsAreIgnored(t *testing.T) {
	f := setup(t, wiki.Options{})
	huge := strings.Repeat("a", wiki.MaxLinkTargetBytes+500)
	result := f.apply(`{"reason": "Long bracket", "operations": [
		{"create_page": {"slug": "assets/rig", "kind": "asset", "title": "Rig", "body": "See [[companies/acme]] and [[` + huge + `]]."}}]}`)
	rig := pageResult(t, result, "assets/rig")
	if !slices.Equal(rig.LinksAdded, []string{"companies/acme"}) {
		t.Fatalf("links added: %v, want only companies/acme", rig.LinksAdded)
	}
	links, err := f.store.Links(f.ctx, f.page("assets/rig").ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(links) != 1 || links[0].Target != "companies/acme" {
		t.Fatalf("stored links: %+v", links)
	}
}

func TestNullBytesAndTrailingJSONAreRejected(t *testing.T) {
	f := setup(t, wiki.Options{})

	// NUL bytes inside JSON properties, metadata, or schemas must be rejected.
	for name, op := range map[string]wiki.Operation{
		"page properties value": {CreatePage: &wiki.CreatePage{Slug: "assets/p1", Kind: "asset", Content: wiki.Content{Title: "P1", Properties: json.RawMessage(`{"k":"a\u0000b"}`)}}},
		"page properties key":   {CreatePage: &wiki.CreatePage{Slug: "assets/p2", Kind: "asset", Content: wiki.Content{Title: "P2", Properties: json.RawMessage(`{"a\u0000b":"v"}`)}}},
		"source metadata":       {PutSource: &wiki.PutSource{Source: wiki.Source{Key: "src-nul", Title: "S", Metadata: json.RawMessage(`{"nested":["\u0000"]}`)}}},
		"relation properties":   {AddRelation: &wiki.AddRelation{Type: "jv_partner", From: "companies/acme", To: "companies/borealis", Properties: json.RawMessage(`{"note":"\u0000"}`)}},
		"trailing brace":        {CreatePage: &wiki.CreatePage{Slug: "assets/p3", Kind: "asset", Content: wiki.Content{Title: "P3", Properties: json.RawMessage(`{"k":"v"}}`)}}},
		"trailing bracket":      {CreatePage: &wiki.CreatePage{Slug: "assets/p4", Kind: "asset", Content: wiki.Content{Title: "P4", Properties: json.RawMessage(`{"k":"v"}]`)}}},
	} {
		_, err := f.service.Apply(f.ctx, research, wiki.Change{Reason: "Test", Operations: []wiki.Operation{op}})
		if !wiki.HasCode(err, wiki.CodeValidationFailed) {
			t.Errorf("%s: got %v, want validation_failed", name, err)
		}
	}

	// Trailing tokens and NUL bytes in kind/relation schemas.
	for name, raw := range map[string]string{
		"trailing brace":   `{"type":"object"}}`,
		"trailing bracket": `{"type":"object"}]`,
		"nul byte":         `{"description":"a\u0000b"}`,
	} {
		err := f.service.DefinePageKind(f.ctx, research, wiki.PageKind{Name: "bad_kind", PropertiesSchema: json.RawMessage(raw)})
		if !wiki.HasCode(err, wiki.CodeValidationFailed) {
			t.Errorf("schema %s: got %v, want validation_failed", name, err)
		}
	}

	// NUL bytes in principal actor/agent or read/find parameters.
	badActor := wiki.WithPrincipal(context.Background(), wiki.Principal{Actor: "a\x00b"})
	if _, err := f.service.Overview(badActor, research); !wiki.HasCode(err, wiki.CodeValidationFailed) {
		t.Errorf("bad actor: got %v, want validation_failed", err)
	}
	badAgent := wiki.WithPrincipal(context.Background(), wiki.Principal{Actor: "marc", Agent: "bot\x001"})
	if _, err := f.service.Overview(badAgent, research); !wiki.HasCode(err, wiki.CodeValidationFailed) {
		t.Errorf("bad agent: got %v, want validation_failed", err)
	}
	for name, req := range map[string]wiki.FindRequest{
		"name":   {Name: "a\x00b"},
		"kind":   {PageFilter: wiki.PageFilter{Kind: "a\x00b"}},
		"tag":    {PageFilter: wiki.PageFilter{Tag: "a\x00b"}},
		"prefix": {PageFilter: wiki.PageFilter{Prefix: "a\x00b"}},
		"ext id": {ExternalID: wiki.ExternalID{Scheme: "cik", Value: "1\x002"}},
	} {
		if _, err := f.service.Find(f.ctx, research, req); !wiki.HasCode(err, wiki.CodeValidationFailed) {
			t.Errorf("find %s: got %v, want validation_failed", name, err)
		}
	}
	if _, err := f.service.Read(f.ctx, research, wiki.ReadRequest{Page: "companies/acme\x00"}); !wiki.HasCode(err, wiki.CodeValidationFailed) {
		t.Errorf("read bad slug: got %v, want validation_failed", err)
	}
	if _, err := f.service.Source(f.ctx, research, "src\x00", ""); !wiki.HasCode(err, wiki.CodeValidationFailed) {
		t.Errorf("source bad key: got %v, want validation_failed", err)
	}
	if _, err := f.service.Passages(f.ctx, research, "src\x00", wiki.ListRequest{}); !wiki.HasCode(err, wiki.CodeValidationFailed) {
		t.Errorf("passages bad source: got %v, want validation_failed", err)
	}
}

// barrierStore holds Commit calls until the expected number of callers arrive,
// so two Apply calls deterministically plan against the same state before racing to commit.
type barrierStore struct {
	wiki.Store
	ready sync.WaitGroup
}

func (b *barrierStore) InWiki(id wiki.WikiID) wiki.WikiStore {
	return &barrierWikiStore{WikiStore: b.Store.InWiki(id), ready: &b.ready}
}

type barrierWikiStore struct {
	wiki.WikiStore
	ready *sync.WaitGroup
}

func (b *barrierWikiStore) Commit(ctx context.Context, change wiki.PreparedChange) (wiki.ChangeResult, error) {
	b.ready.Done()
	b.ready.Wait()
	return b.WikiStore.Commit(ctx, change)
}

func TestConcurrentMoveAndArchiveConflict(t *testing.T) {
	f := setup(t, wiki.Options{})

	race := func(t *testing.T, changes ...wiki.Change) (wins int, conflicts int) {
		t.Helper()
		barrier := &barrierStore{Store: f.db}
		barrier.ready.Add(len(changes))
		service := f.serve(barrier, wiki.Options{})
		errs := make(chan error, len(changes))
		for _, ch := range changes {
			go func() {
				_, err := service.Apply(f.ctx, research, ch)
				errs <- err
			}()
		}
		for range changes {
			err := <-errs
			switch {
			case err == nil:
				wins++
			case wiki.HasCode(err, wiki.CodeConflict):
				conflicts++
			default:
				t.Errorf("unexpected error: %v", err)
			}
		}
		return wins, conflicts
	}

	// Two concurrent moves of the same page: one wins, the other conflicts.
	wins, conflicts := race(t,
		wiki.Change{Reason: "Move A", Operations: []wiki.Operation{{MovePage: &wiki.MovePage{Page: "companies/acme", NewSlug: "companies/acme-a"}}}},
		wiki.Change{Reason: "Move B", Operations: []wiki.Operation{{MovePage: &wiki.MovePage{Page: "companies/acme", NewSlug: "companies/acme-b"}}}},
	)
	if wins != 1 || conflicts != 1 {
		t.Fatalf("concurrent moves: wins=%d conflicts=%d, want 1 and 1", wins, conflicts)
	}

	// Two concurrent archives of the same page: one wins, the other conflicts.
	wins, conflicts = race(t,
		wiki.Change{Reason: "Archive 1", Operations: []wiki.Operation{{ArchivePage: &wiki.ArchivePage{Page: "companies/borealis"}}}},
		wiki.Change{Reason: "Archive 2", Operations: []wiki.Operation{{ArchivePage: &wiki.ArchivePage{Page: "companies/borealis"}}}},
	)
	if wins != 1 || conflicts != 1 {
		t.Fatalf("concurrent archives: wins=%d conflicts=%d, want 1 and 1", wins, conflicts)
	}

	// Two concurrent unarchives of the same page: one wins, the other conflicts.
	wins, conflicts = race(t,
		wiki.Change{Reason: "Unarchive 1", Operations: []wiki.Operation{{UnarchivePage: &wiki.UnarchivePage{Page: "companies/borealis"}}}},
		wiki.Change{Reason: "Unarchive 2", Operations: []wiki.Operation{{UnarchivePage: &wiki.UnarchivePage{Page: "companies/borealis"}}}},
	)
	if wins != 1 || conflicts != 1 {
		t.Fatalf("concurrent unarchives: wins=%d conflicts=%d, want 1 and 1", wins, conflicts)
	}

	// Verify the winning move recorded the true original slug.
	feed, err := f.service.Changes(f.ctx, research, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	var moves int
	for _, rec := range feed.Changes {
		for _, p := range rec.Pages {
			if p.MovedFrom != "" {
				moves++
				if p.MovedFrom != "companies/acme" {
					t.Errorf("recorded MovedFrom = %q, want companies/acme", p.MovedFrom)
				}
			}
		}
	}
	if moves != 1 {
		t.Errorf("expected exactly 1 move in change feed, got %d", moves)
	}
}
