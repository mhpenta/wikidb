package wiki_test

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/mhpenta/wikidb/wiki"
)

func foundSlugs(pages []wiki.FoundPage) []string {
	slugs := []string{}
	for _, page := range pages {
		slugs = append(slugs, page.Slug)
	}
	return slugs
}

func (f *fixture) find(request wiki.FindRequest) wiki.FindResult {
	f.t.Helper()
	result, err := f.service.Find(f.ctx, research, request)
	if err != nil {
		f.t.Fatalf("find %+v: %v", request, err)
	}
	return result
}

func (f *fixture) read(request wiki.ReadRequest) wiki.PageView {
	f.t.Helper()
	view, err := f.service.Read(f.ctx, research, request)
	if err != nil {
		f.t.Fatalf("read %+v: %v", request, err)
	}
	// An agent gets the view as JSON, so it must always encode.
	if _, err := json.Marshal(view); err != nil {
		f.t.Fatalf("view does not encode: %v", err)
	}
	return view
}

func TestOverview(t *testing.T) {
	f := setup(t, wiki.Options{})
	f.service = f.serve(f.db, wiki.Options{Conventions: "  Cite every number.  "})
	f.apply(jointVenture)

	overview, err := f.service.Overview(f.ctx, research)
	if err != nil {
		t.Fatal(err)
	}
	if overview.Wiki.Slug != research || overview.Conventions != "Cite every number." || len(overview.PageKinds) != 3 || len(overview.RelationTypes) != 4 {
		t.Errorf("overview: %+v", overview)
	}
	stats := overview.Stats
	if stats.Pages["company"] != 2 || stats.Pages["asset"] != 2 || stats.Sources != 1 || stats.Relations != 5 ||
		stats.UncitedRelations != 1 || stats.WantedPages != 0 || stats.Orphans != 0 || stats.ArchivedPages != 0 {
		t.Errorf("stats: %+v", stats)
	}
}

func TestHomePage(t *testing.T) {
	f := setup(t, wiki.Options{})
	overview := func(service *wiki.Service) wiki.Overview {
		t.Helper()
		got, err := service.Overview(f.ctx, research)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	orphans := func() []string {
		t.Helper()
		return foundSlugs(f.find(wiki.FindRequest{Problem: wiki.ProblemOrphans}).Pages)
	}

	// A wiki starts without a home page, and says where one would go.
	start := overview(f.service)
	if !reflect.DeepEqual(start.Home, wiki.HomePage{Slug: "home", Missing: true}) || start.Stats.Orphans != 1 || start.Limits.HomeBodyBytes != wiki.DefaultHomeBodyBytes {
		t.Errorf("a wiki with no home page: %+v, %+v", start.Home, start.Stats)
	}

	// The home page is an ordinary page. Nothing links to it but itself, and it
	// is still not an orphan.
	const body = "Start with [[companies/acme]]. This page is [[home]].\n"
	created := f.apply(`{"reason": "Start a home page", "operations": [{"create_page": {"slug": "home", "kind": "definition", "title": "Research wiki",
		"summary": "Energy companies and their assets.", "body": "` + strings.TrimSuffix(body, "\n") + `\n"}}]}`)
	if len(created.Warnings) != 0 {
		t.Errorf("warnings: %+v", created.Warnings)
	}
	got := overview(f.service)
	want := wiki.HomePage{Slug: "home", Title: "Research wiki", Summary: "Energy companies and their assets.", Revision: 1,
		Body: body, BodyBytes: len(body)}
	if !reflect.DeepEqual(got.Home, want) {
		t.Errorf("the home page: %+v", got.Home)
	}
	if stored, err := f.store.Stats(f.ctx); err != nil || stored.Orphans != 2 || got.Stats.Orphans != 1 || !slices.Equal(orphans(), []string{"companies/borealis"}) {
		t.Errorf("the home page should not count as an orphan: store %+v, overview %+v, listed %v", stored, got.Stats, orphans())
	}
	// Once a relation or a link leads to it, there is nothing to leave out of
	// the count.
	related := f.apply(`{"reason": "Relate", "operations": [{"add_relation": {"type": "mentions", "from": "home", "to": "companies/acme"}}]}`)
	if stored, err := f.store.Stats(f.ctx); err != nil || stored.Orphans != 1 || overview(f.service).Stats.Orphans != 1 {
		t.Errorf("orphans once the home page has a relation: store %+v, overview %+v", stored, overview(f.service).Stats)
	}
	f.apply(`{"reason": "Unrelate", "operations": [{"end_relation": {"id": "` + related.RelationsAdded[0].String() + `", "retracted": true}}]}`)
	f.apply(`{"reason": "Link home", "operations": [{"edit_page": {"page": "companies/acme", "expected_revision": 1, "edits": [{"append": {"text": "See [[home]]."}}]}}]}`)
	if linked := overview(f.service); linked.Stats.Orphans != 1 || !slices.Equal(orphans(), []string{"companies/borealis"}) {
		t.Errorf("orphans once the home page is linked: %+v, %v", linked.Stats, orphans())
	}

	// A home page that has grown is cut in the overview, and whoever grows it
	// is told.
	small := f.serve(f.db, wiki.Options{Limits: wiki.Limits{HomeBodyBytes: 100}})
	grow := `{"reason": "List everything", "operations": [{"edit_page": {"page": "home", "expected_revision": 1, "edits": [
		{"append": {"text": "## Companies\n\n` + strings.Repeat("- A company\\n", 20) + `"}}]}}]}`
	grown, err := small.Apply(f.ctx, research, change(t, grow))
	if err != nil || !slices.Equal(codes(grown.Warnings), []string{"home_page_large"}) || grown.Warnings[0].Page != "home" {
		t.Fatalf("growing the home page: %+v, %v", grown, err)
	}
	// The limit is for the home page alone.
	other, err := small.Apply(f.ctx, research, change(t, `{"reason": "Grow another page", "operations": [{"edit_page": {"page": "companies/borealis", "expected_revision": 1, "edits": [
		{"append": {"text": "`+strings.Repeat("More about Borealis. ", 20)+`"}}]}}]}`))
	if err != nil || len(other.Warnings) != 0 {
		t.Errorf("growing another page: %+v, %v", other, err)
	}
	cut := overview(small).Home
	if !cut.Truncated || cut.Body != body+"\n" || len(cut.Outline) != 1 || cut.Outline[0].Text != "Companies" || cut.BodyBytes < 200 || cut.Revision != 2 {
		t.Errorf("a large home page: %+v", cut)
	}
	whole := f.serve(f.db, wiki.Options{Limits: wiki.Limits{HomeBodyBytes: -1}})
	if all := overview(whole).Home; all.Truncated || len(all.Body) != all.BodyBytes || all.Outline != nil {
		t.Errorf("a home page with no limit: %+v", all)
	}
	trimmed, err := whole.Apply(f.ctx, research, change(t, `{"reason": "Trim", "operations": [{"edit_page": {"page": "home", "expected_revision": 2, "edits": [{"append": {"text": "More."}}]}}]}`))
	if err != nil || len(trimmed.Warnings) != 0 {
		t.Errorf("with no limit there is nothing to warn about: %+v, %v", trimmed, err)
	}

	// The page follows its slug when it moves. Archived, it is missing again.
	f.apply(`{"reason": "Rename", "operations": [{"move_page": {"page": "home", "new_slug": "start"}}]}`)
	if moved := overview(f.service).Home; moved.Slug != "start" || moved.Missing || !slices.Equal(orphans(), []string{"companies/borealis"}) {
		t.Errorf("a home page that moved: %+v, %v", moved, orphans())
	}
	f.apply(`{"reason": "Retire", "operations": [{"archive_page": {"page": "start"}}]}`)
	if archived := overview(f.service).Home; !reflect.DeepEqual(archived, wiki.HomePage{Slug: "home", Missing: true}) {
		t.Errorf("an archived home page: %+v", archived)
	}

	// A host can put the home page elsewhere.
	elsewhere := f.serve(f.db, wiki.Options{Home: " companies/acme "})
	if home := overview(elsewhere).Home; home.Slug != "companies/acme" || home.Title != "Acme" || home.Missing {
		t.Errorf("a home page at another slug: %+v", home)
	}
	if _, err := wiki.New(f.db, wiki.Options{Authorizer: wiki.AllowAll, Home: "Not A Slug"}); err == nil {
		t.Error("a home that is not a slug should be refused")
	}
}

func TestFind(t *testing.T) {
	f := setup(t, wiki.Options{})
	first := f.apply(jointVenture)
	f.apply(`{"reason": "More", "operations": [
		{"create_page": {"slug": "definitions/ebitda", "kind": "definition", "title": "Adjusted EBITDA", "tags": ["metric"],
			"external_ids": [{"scheme": "glossary", "value": "42"}], "body": "See [[definitions/ebit]] and [[assets/north-field]]."}},
		{"move_page": {"page": "assets/north-field", "new_slug": "assets/north-field-gas"}}]}`)

	// A name is resolved every way it could be meant.
	for name, want := range map[string]string{
		"ACME corp.":         "companies/acme name",
		"companies/acme":     "companies/acme slug",
		"Companies/Acme":     "companies/acme slug",
		"assets/north-field": "assets/north-field-gas redirect",
		"north field":        "assets/north-field-gas name",
		" Borealis ":         "companies/borealis name",
	} {
		result := f.find(wiki.FindRequest{Name: name})
		if len(result.Pages) != 1 || result.Pages[0].Slug+" "+result.Pages[0].Matched != want || result.Pages[0].Title == "" {
			t.Errorf("name %q: got %+v, want %s", name, result.Pages, want)
		}
	}
	if result := f.find(wiki.FindRequest{Name: "Cobalt"}); len(result.Pages) != 0 {
		t.Errorf("a name no page has should find nothing: %+v", result.Pages)
	}

	byID := f.find(wiki.FindRequest{ExternalID: wiki.ExternalID{Scheme: "glossary", Value: "42"}})
	if len(byID.Pages) != 1 || byID.Pages[0].Slug != "definitions/ebitda" || byID.Pages[0].Matched != "external_id" {
		t.Errorf("external id: %+v", byID.Pages)
	}
	if result := f.find(wiki.FindRequest{ExternalID: wiki.ExternalID{Scheme: "glossary", Value: "43"}}); len(result.Pages) != 0 {
		t.Errorf("an unknown external id should find nothing: %+v", result.Pages)
	}

	searched := f.find(wiki.FindRequest{Query: "leased"})
	if !slices.Equal(foundSlugs(searched.Pages), []string{"assets/north-field-pipeline"}) || !strings.Contains(searched.Pages[0].Snippet, "leased") {
		t.Errorf("search: %+v", searched.Pages)
	}
	if narrowed := f.find(wiki.FindRequest{Query: "acme", PageFilter: wiki.PageFilter{Kind: "asset"}}); len(narrowed.Pages) != 2 {
		t.Errorf("a search narrowed to assets: %+v", narrowed.Pages)
	}

	// With nothing to look for, Find lists pages, a few at a time.
	all := f.find(wiki.FindRequest{})
	if !slices.Equal(foundSlugs(all.Pages), []string{"assets/north-field-gas", "assets/north-field-pipeline", "companies/acme", "companies/borealis", "definitions/ebitda"}) {
		t.Errorf("list: %v", foundSlugs(all.Pages))
	}
	page := f.find(wiki.FindRequest{PageFilter: wiki.PageFilter{Prefix: "assets/"}, ListRequest: wiki.ListRequest{Limit: 1}})
	rest := f.find(wiki.FindRequest{PageFilter: wiki.PageFilter{Prefix: "assets/"}, ListRequest: wiki.ListRequest{Limit: 1, Cursor: page.NextCursor}})
	if page.NextCursor == "" || !slices.Equal(foundSlugs(rest.Pages), []string{"assets/north-field-pipeline"}) || rest.NextCursor != "" {
		t.Errorf("paging: %+v then %+v", page, rest)
	}
	if tagged := f.find(wiki.FindRequest{PageFilter: wiki.PageFilter{Tag: "metric"}}); !slices.Equal(foundSlugs(tagged.Pages), []string{"definitions/ebitda"}) {
		t.Errorf("tag: %+v", tagged.Pages)
	}

	// Problems.
	wanted := f.find(wiki.FindRequest{Problem: wiki.ProblemWanted})
	if len(wanted.Wanted) != 1 || wanted.Wanted[0] != (wiki.WantedPage{Slug: "definitions/ebit", LinkedFrom: 1, Example: "definitions/ebitda"}) || len(wanted.Pages) != 0 {
		t.Errorf("wanted: %+v", wanted)
	}
	if orphans := f.find(wiki.FindRequest{Problem: wiki.ProblemOrphans}); !slices.Equal(foundSlugs(orphans.Pages), []string{"definitions/ebitda"}) {
		t.Errorf("orphans: %+v", orphans.Pages)
	}
	uncited := f.find(wiki.FindRequest{Problem: wiki.ProblemUncitedRelations})
	if len(uncited.Relations) != 1 {
		t.Fatalf("uncited relations: %+v", uncited.Relations)
	}
	if relation := uncited.Relations[0]; relation.ID != first.RelationsAdded[3] || relation.Type != "owns" || relation.Direction != "" || relation.Label != "" ||
		relation.From != (wiki.PageRef{Slug: "companies/acme", Title: "Acme", Kind: "company"}) || relation.To.Slug != "assets/north-field-pipeline" || relation.To.Title != "North Field export pipeline" {
		t.Errorf("uncited relation: %+v", relation)
	}

	for name, request := range map[string]wiki.FindRequest{
		"two ways at once":   {Query: "acme", Name: "Acme"},
		"a filter on a name": {Name: "Acme", PageFilter: wiki.PageFilter{Kind: "company"}},
		"an unknown problem": {Problem: "typos"},
		"half an id":         {ExternalID: wiki.ExternalID{Scheme: "glossary"}},
	} {
		if _, err := f.service.Find(f.ctx, research, request); !wiki.HasCode(err, wiki.CodeValidationFailed) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func TestRead(t *testing.T) {
	f := setup(t, wiki.Options{})
	f.apply(jointVenture)

	acme := f.read(wiki.ReadRequest{Page: "companies/acme"})
	if acme.Slug != "companies/acme" || acme.Kind != "company" || acme.Revision != 2 || acme.CurrentRevision != 2 || acme.Title != "Acme" ||
		!slices.Equal(acme.Aliases, []string{"Acme Corp"}) || !sameJSON(acme.Properties, `{"ticker": "ACM"}`) || acme.RedirectedFrom != "" || acme.Archived || acme.Truncated {
		t.Errorf("acme: %+v", acme)
	}
	if !strings.Contains(acme.Body, "- 50% of [[assets/north-field]]") || acme.BodyBytes != len(acme.Body) {
		t.Errorf("body: %q", acme.Body)
	}
	if len(acme.Outline) != 2 || acme.Outline[0].Text != "Assets" || acme.Outline[0].Level != 2 || acme.Outline[0].Bytes == 0 || acme.Outline[1].Text != "History" {
		t.Errorf("outline: %+v", acme.Outline)
	}
	if len(acme.Sources) != 1 || acme.Sources[0].Key != "acme-10k-2025" || acme.Sources[0].Title != "Acme 2025 Form 10-K" {
		t.Errorf("sources: %+v", acme.Sources)
	}
	var backlinks []string
	for _, page := range acme.Backlinks {
		backlinks = append(backlinks, page.Slug)
	}
	if acme.BacklinkCount != 3 || !slices.Equal(backlinks, []string{"assets/north-field", "assets/north-field-pipeline", "companies/borealis"}) {
		t.Errorf("backlinks: %d, %v", acme.BacklinkCount, backlinks)
	}
	var read []string
	for _, relation := range acme.Relations {
		other := relation.To
		if relation.Direction == "in" {
			other = relation.From
		}
		read = append(read, relation.Label+" "+relation.Direction+" "+other.Title)
	}
	if !slices.Equal(read, []string{"owns out North Field", "jv_partner both Borealis Energy", "owns out North Field export pipeline"}) || acme.RelationsNext != "" {
		t.Errorf("relations: %q", read)
	}

	// From the asset, the same relations read the other way.
	field := f.read(wiki.ReadRequest{Page: "assets/north-field"})
	if len(field.Relations) != 2 || field.Relations[0].Label != "owned_by" || field.Relations[0].Direction != "in" || field.Relations[0].From.Title != "Acme" ||
		!sameJSON(field.Relations[0].Properties, `{"share": 0.5}`) || field.Relations[0].ValidFrom != "2019-01-01" || len(field.Relations[0].Citations) != 1 {
		t.Errorf("relations of the field: %+v", field.Relations)
	}
	// A type with no inverse label keeps its name, and the direction tells.
	pipeline := f.read(wiki.ReadRequest{Page: "assets/north-field-pipeline"})
	if got := pipeline.Relations[1]; got.Label != "leases" || got.Direction != "in" || got.From.Slug != "companies/borealis" {
		t.Errorf("lease seen from the pipeline: %+v", got)
	}

	// An older revision comes without what describes the wiki as it is now.
	old := f.read(wiki.ReadRequest{Page: "companies/acme", Revision: 1})
	if old.Revision != 1 || old.CurrentRevision != 2 || strings.Contains(old.Body, "north-field") || len(old.Sources) != 0 || len(old.Relations) != 0 || old.BacklinkCount != 0 {
		t.Errorf("revision 1: %+v", old)
	}
	missing := wantCode(t, readError(f, wiki.ReadRequest{Page: "companies/acme", Revision: 9}), wiki.CodeNotFound)
	if !strings.Contains(missing.Message, "from 1 to 2") {
		t.Errorf("message: %s", missing.Message)
	}

	section := f.read(wiki.ReadRequest{Page: "companies/acme", Section: "assets"})
	if !strings.HasPrefix(section.Body, "## Assets\n") || strings.Contains(section.Body, "History") || section.BodyBytes <= len(section.Body) {
		t.Errorf("section: %q", section.Body)
	}
	noSection := wantCode(t, readError(f, wiki.ReadRequest{Page: "companies/acme", Section: "Liabilities"}), wiki.CodeSectionNotFound)
	if sections, _ := noSection.Details["sections"].([]string); !slices.Equal(sections, []string{"Assets", "History"}) {
		t.Errorf("details: %+v", noSection.Details)
	}

	noPage := wantCode(t, readError(f, wiki.ReadRequest{Page: "companies/acmee"}), wiki.CodeNotFound)
	if suggestions, _ := noPage.Details["suggestions"].([]string); !slices.Contains(suggestions, "companies/acme") {
		t.Errorf("details: %+v", noPage.Details)
	}

	// A moved page is read by its old slug, and says so. Archiving hides it from
	// lists but not from a reader who names it.
	f.apply(`{"reason": "Rename and retire", "operations": [
		{"move_page": {"page": "companies/borealis", "new_slug": "companies/borealis-energy"}},
		{"archive_page": {"page": "companies/borealis"}},
		{"edit_page": {"page": "companies/acme", "expected_revision": 2, "edits": [{"append": {"text": "See also [[assets/rig]]."}}]}}]}`)
	moved := f.read(wiki.ReadRequest{Page: "companies/borealis"})
	if moved.Slug != "companies/borealis-energy" || moved.RedirectedFrom != "companies/borealis" || !moved.Archived {
		t.Errorf("moved page: %+v", moved)
	}
	again := f.read(wiki.ReadRequest{Page: "companies/acme"})
	if !slices.Equal(again.WantedLinks, []string{"assets/rig"}) || again.Relations[1].To.Slug != "companies/borealis-energy" || !again.Relations[1].To.Archived {
		t.Errorf("acme after the move: wanted %v, partner %+v", again.WantedLinks, again.Relations[1].To)
	}
}

func readError(f *fixture, request wiki.ReadRequest) error {
	_, err := f.service.Read(f.ctx, research, request)
	return err
}

func TestReadLargePages(t *testing.T) {
	f := setup(t, wiki.Options{})
	small := f.serve(f.db, wiki.Options{Limits: wiki.Limits{ReadBodyBytes: 60}})
	read := func(request wiki.ReadRequest) wiki.PageView {
		t.Helper()
		view, err := small.Read(f.ctx, research, request)
		if err != nil {
			t.Fatal(err)
		}
		return view
	}

	// Over the limit, the reader gets the text before the first heading and an
	// outline with the size of each section.
	outlined := read(wiki.ReadRequest{Page: "companies/acme"})
	if !outlined.Truncated || outlined.Body != "Acme is an energy company.\n\n" || outlined.BodyBytes < 60 || len(outlined.Outline) != 2 {
		t.Errorf("outlined: %+v", outlined)
	}
	total := len(outlined.Body)
	for _, heading := range outlined.Outline {
		total += heading.Bytes
	}
	if total != outlined.BodyBytes {
		t.Errorf("the lead and the sections come to %d bytes, and the body has %d", total, outlined.BodyBytes)
	}
	if section := read(wiki.ReadRequest{Page: "companies/acme", Section: "History"}); section.Truncated || !strings.Contains(section.Body, "Founded in 1990.") {
		t.Errorf("a section is returned whole: %+v", section)
	}
	if full := read(wiki.ReadRequest{Page: "companies/acme", Full: true}); full.Truncated || len(full.Body) != full.BodyBytes {
		t.Errorf("full: %+v", full)
	}
	if short := read(wiki.ReadRequest{Page: "companies/borealis"}); short.Truncated || short.Body == "" {
		t.Errorf("a short page is returned whole: %+v", short)
	}

	// The limit is the host's to set. A negative one turns outlines off, and the
	// default leaves a page of ordinary size whole.
	never := f.serve(f.db, wiki.Options{Limits: wiki.Limits{ReadBodyBytes: -1}})
	if view, err := never.Read(f.ctx, research, wiki.ReadRequest{Page: "companies/acme"}); err != nil || view.Truncated || len(view.Body) != view.BodyBytes {
		t.Errorf("with outlines off: %+v, %v", view, err)
	}
	if got := never.Limits().ReadBodyBytes; got != -1 {
		t.Errorf("limit: %d", got)
	}
	if got := f.service.Limits().ReadBodyBytes; got != wiki.DefaultReadBodyBytes {
		t.Errorf("default limit: %d", got)
	}
	if view := f.read(wiki.ReadRequest{Page: "companies/acme"}); view.Truncated {
		t.Errorf("a short page under the default limit: %+v", view)
	}
	if overview, err := small.Overview(f.ctx, research); err != nil || overview.Limits.ReadBodyBytes != 60 || overview.Limits.MaxOperations != wiki.DefaultMaxOperations {
		t.Errorf("the overview should give the limits in force: %+v, %v", overview.Limits, err)
	}

	// A long body with no headings has nothing to outline.
	f.apply(`{"reason": "Add", "operations": [{"create_page": {"slug": "assets/rig", "kind": "asset", "title": "Rig", "body": "` + strings.Repeat("A long line. ", 20) + `"}}]}`)
	if blob := read(wiki.ReadRequest{Page: "assets/rig"}); !blob.Truncated || blob.Body != "" || len(blob.Outline) != 0 || blob.BodyBytes < 200 {
		t.Errorf("a long body with no headings: %+v", blob)
	}
}

func TestReadSourcesFollowTheReturnedBody(t *testing.T) {
	f := setup(t, wiki.Options{Limits: wiki.Limits{ReadBodyBytes: 60}})
	seed := wiki.Change{Reason: "Add a research page with many sources"}
	register := func(key string) {
		seed.Operations = append(seed.Operations, wiki.Operation{
			PutSource: &wiki.PutSource{Source: wiki.Source{Key: key, Title: key}},
		})
	}
	register("lead")
	register("late")
	var citations []string
	for i := range 50 {
		key := fmt.Sprintf("filing-%02d", i)
		register(key)
		citations = append(citations, "[@"+key+"]")
	}
	body := "Lead [@lead].\n\n## Earlier sources\n\n" + strings.Join(citations, " ") +
		"\n\n## Later sources\n\nClaim [@late; @lead]. Repeated [@late].\n"
	seed.Operations = append(seed.Operations, wiki.Operation{CreatePage: &wiki.CreatePage{
		Slug: "assets/sourced", Kind: "asset", Content: wiki.Content{Title: "Sourced asset", Body: body},
	}})
	if _, err := f.service.Apply(f.ctx, research, seed); err != nil {
		t.Fatal(err)
	}

	full := f.read(wiki.ReadRequest{Page: "assets/sourced", Full: true})
	if !full.SourcesTruncated || len(full.Sources) != 50 || full.Sources[0].Key != "lead" {
		t.Fatalf("whole read returned %d sources, truncated %t", len(full.Sources), full.SourcesTruncated)
	}
	section := f.read(wiki.ReadRequest{Page: "assets/sourced", Section: "Later sources"})
	if section.SourcesTruncated || len(section.Sources) != 2 || section.Sources[0].Key != "late" || section.Sources[1].Key != "lead" {
		t.Errorf("section sources: %+v, truncated %t", section.Sources, section.SourcesTruncated)
	}
	exact := f.read(wiki.ReadRequest{Page: "assets/sourced", Section: "Earlier sources"})
	if exact.SourcesTruncated || len(exact.Sources) != 50 {
		t.Errorf("a section at the limit returned %d sources, truncated %t", len(exact.Sources), exact.SourcesTruncated)
	}
	lead := f.read(wiki.ReadRequest{Page: "assets/sourced"})
	if !lead.Truncated || lead.SourcesTruncated || len(lead.Sources) != 1 || lead.Sources[0].Key != "lead" {
		t.Errorf("lead sources: %+v, body truncated %t, sources truncated %t", lead.Sources, lead.Truncated, lead.SourcesTruncated)
	}
}

func TestRelationsAndBacklinks(t *testing.T) {
	f := setup(t, wiki.Options{})
	first := f.apply(jointVenture)
	f.apply(`{"reason": "The lease ended", "operations": [{"end_relation": {"id": "` + first.RelationsAdded[4].String() + `", "valid_to": "2026-06-30"}}]}`)

	list := func(request wiki.RelationsRequest) wiki.List[wiki.RelationView] {
		t.Helper()
		listed, err := f.service.Relations(f.ctx, research, request)
		if err != nil {
			t.Fatal(err)
		}
		return listed
	}
	if owned := list(wiki.RelationsRequest{Page: "companies/acme", Type: "owns"}); len(owned.Items) != 2 || owned.Items[0].Direction != "out" {
		t.Errorf("what acme owns: %+v", owned.Items)
	}
	if current := list(wiki.RelationsRequest{Page: "companies/borealis"}); len(current.Items) != 2 {
		t.Errorf("borealis's current relations: %+v", current.Items)
	}
	if view := f.read(wiki.ReadRequest{Page: "companies/borealis"}); len(view.Relations) != 2 {
		t.Errorf("a page is shown with its current relations only: %+v", view.Relations)
	}
	ended := list(wiki.RelationsRequest{Page: "companies/borealis", Type: "leases", IncludeEnded: true})
	if len(ended.Items) != 1 || ended.Items[0].Ended != wiki.EndReasonEnded || ended.Items[0].ValidTo != "2026-06-30" {
		t.Errorf("the ended lease: %+v", ended.Items)
	}
	// The whole wiki, a few at a time. No page is the viewer, so nothing has a direction.
	page := list(wiki.RelationsRequest{ListRequest: wiki.ListRequest{Limit: 3}})
	rest := list(wiki.RelationsRequest{ListRequest: wiki.ListRequest{Limit: 3, Cursor: page.NextCursor}})
	if len(page.Items) != 3 || page.NextCursor == "" || len(rest.Items) != 1 || rest.NextCursor != "" || page.Items[0].Direction != "" {
		t.Errorf("paging: %d then %d", len(page.Items), len(rest.Items))
	}
	if none := list(wiki.RelationsRequest{Page: "companies/acme", Type: "leases"}); none.Items == nil || len(none.Items) != 0 {
		t.Errorf("no relations should be an empty list: %+v", none.Items)
	}

	// Who leased the pipeline at the end of 2025, and who did the day the lease
	// ended? The first answer is a relation the wiki no longer counts as current.
	then := list(wiki.RelationsRequest{Page: "assets/north-field-pipeline", Type: "leases", AsOf: " 2025-12-31 "})
	if len(then.Items) != 1 || then.Items[0].From.Slug != "companies/borealis" || then.Items[0].Direction != "in" || then.Items[0].Ended != wiki.EndReasonEnded {
		t.Errorf("the lease at the end of 2025: %+v", then.Items)
	}
	if later := list(wiki.RelationsRequest{Page: "assets/north-field-pipeline", Type: "leases", AsOf: "2026-06-30"}); len(later.Items) != 0 {
		t.Errorf("the lease on the day it ended: %+v", later.Items)
	}
	if before := list(wiki.RelationsRequest{Page: "assets/north-field", AsOf: "2018-12-31"}); len(before.Items) != 0 {
		t.Errorf("owners of the field before 2019: %+v", before.Items)
	}
	_, err := f.service.Relations(f.ctx, research, wiki.RelationsRequest{AsOf: "2025-12-31", IncludeEnded: true})
	if refused := wantCode(t, err, wiki.CodeValidationFailed); !strings.Contains(refused.Message, "include_ended") {
		t.Errorf("error: %+v", refused)
	}
	_, err = f.service.Relations(f.ctx, research, wiki.RelationsRequest{AsOf: "end of 2025"})
	wantCode(t, err, wiki.CodeValidationFailed)

	_, err = f.service.Relations(f.ctx, research, wiki.RelationsRequest{Type: "controls"})
	wantCode(t, err, wiki.CodeValidationFailed)
	_, err = f.service.Relations(f.ctx, research, wiki.RelationsRequest{Page: "companies/nobody"})
	wantCode(t, err, wiki.CodeNotFound)

	backlinks, err := f.service.Backlinks(f.ctx, research, "companies/acme", wiki.ListRequest{Limit: 2})
	if err != nil || len(backlinks.Items) != 2 || backlinks.NextCursor == "" {
		t.Errorf("backlinks: %+v, %v", backlinks, err)
	}
}

func TestHistoryAndDiff(t *testing.T) {
	f := setup(t, wiki.Options{})
	f.apply(jointVenture)
	f.apply(`{"reason": "Rename", "operations": [{"edit_page": {"page": "companies/acme", "expected_revision": 2, "edits": [
		{"set_title": "Acme Energy"}, {"set_tags": ["energy"]}, {"set_properties": {"ticker": "ACE"}}]}}]}`)

	history, err := f.service.History(f.ctx, research, "companies/acme", wiki.ListRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(history.Items) != 3 || history.Items[0].Number != 3 || history.Items[0].Reason != "Rename" || history.Items[0].Actor != "marc" ||
		history.Items[0].Agent != "test-agent" || history.Items[2].Reason != "Seed the companies" {
		t.Errorf("history: %+v", history.Items)
	}

	diff := func(from, to int) wiki.RevisionDiff {
		t.Helper()
		got, err := f.service.Diff(f.ctx, research, "companies/acme", from, to)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := json.Marshal(got); err != nil {
			t.Fatalf("diff does not encode: %v", err)
		}
		return got
	}
	// With no revisions named, the latest change.
	latest := diff(0, 0)
	if latest.From != 2 || latest.To != 3 || !slices.Equal(latest.Changed, []string{"title", "properties", "tags"}) || latest.BodyDiff != "" || len(latest.Fields) != 3 {
		t.Errorf("latest: %+v", latest)
	}
	if title := latest.Fields[0]; title.Field != "title" || title.From != "Acme" || title.To != "Acme Energy" {
		t.Errorf("title change: %+v", title)
	}
	if tags := latest.Fields[2]; !slices.Equal(tags.From.([]string), []string{}) || !slices.Equal(tags.To.([]string), []string{"energy"}) {
		t.Errorf("tags change: %+v", tags)
	}
	body := diff(1, 2)
	if !slices.Equal(body.Changed, []string{"body"}) || !strings.Contains(body.BodyDiff, "\n - An office\n+- 50% of [[assets/north-field]]") || body.BodyDiffTruncated {
		t.Errorf("body diff: %+v", body)
	}
	// Backwards works too, and the first revision is compared with nothing.
	if back := diff(2, 1); !strings.Contains(back.BodyDiff, "\n-- 50% of [[assets/north-field]]") {
		t.Errorf("backwards: %s", back.BodyDiff)
	}
	first := diff(0, 1)
	if first.From != 0 || first.To != 1 || !slices.Contains(first.Changed, "title") || !strings.HasPrefix(first.BodyDiff, "@@ -1,0 +1,") {
		t.Errorf("first revision: %+v", first)
	}
	_, err = f.service.Diff(f.ctx, research, "companies/acme", 2, 2)
	wantCode(t, err, wiki.CodeValidationFailed)
	_, err = f.service.Diff(f.ctx, research, "companies/acme", 1, 9)
	wantCode(t, err, wiki.CodeNotFound)
	_, err = f.service.Diff(f.ctx, research, "companies/acme", -1, 2)
	wantCode(t, err, wiki.CodeNotFound)

	// The change feed, from the start and then from where the reader got to.
	feed, err := f.service.Changes(f.ctx, research, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(feed.Changes) != 3 || feed.Changes[1].Reason != "Record the North Field JV and pipeline lease from Acme's 2025 10-K" ||
		len(feed.Changes[1].Pages) != 3 || feed.Next != feed.Changes[2].Seq {
		t.Errorf("feed: %+v", feed)
	}
	one, err := f.service.Changes(f.ctx, research, feed.Changes[0].Seq, 1)
	if err != nil || len(one.Changes) != 1 || one.Changes[0].Seq != feed.Changes[1].Seq || one.Next != feed.Changes[1].Seq {
		t.Errorf("one change: %+v, %v", one, err)
	}
	caughtUp, err := f.service.Changes(f.ctx, research, feed.Next, 0)
	if err != nil || caughtUp.Changes == nil || len(caughtUp.Changes) != 0 || caughtUp.Next != feed.Next {
		t.Errorf("caught up: %+v, %v", caughtUp, err)
	}
	_, err = f.service.Changes(f.ctx, research, -1, 0)
	wantCode(t, err, wiki.CodeValidationFailed)
}

func TestSourcesAndPassages(t *testing.T) {
	resolver := &vault{}
	f := setup(t, wiki.Options{})
	f.apply(jointVenture)

	listed, err := f.service.Sources(f.ctx, research, wiki.ListRequest{})
	if err != nil || len(listed.Items) != 1 || listed.Items[0].URI != "https://example.com/acme-10k" {
		t.Errorf("sources: %+v, %v", listed, err)
	}
	plain, err := f.service.Source(f.ctx, research, "acme-10k-2025", "p. 34")
	if err != nil || plain.Title != "Acme 2025 Form 10-K" || plain.Passage != nil {
		t.Errorf("without a resolver there is no passage: %+v, %v", plain, err)
	}
	_, err = f.service.Source(f.ctx, research, "acme-10k-2024", "")
	missing := wantCode(t, err, wiki.CodeNotFound)
	if near, _ := missing.Details["closest"].([]string); !slices.Equal(near, []string{"acme-10k-2025"}) {
		t.Errorf("details: %+v", missing.Details)
	}

	resolving := f.serve(f.db, wiki.Options{Resolver: resolver})
	cited, err := resolving.Source(f.ctx, research, "acme-10k-2025", " p. 34 ")
	if err != nil || cited.Passage == nil || cited.Passage.Text != "..." || !slices.Equal(resolver.asked, []string{"acme-10k-2025 p. 34"}) {
		t.Errorf("with a resolver: %+v, %v, asked %v", cited, err, resolver.asked)
	}
	_, err = resolving.Source(f.ctx, research, "acme-10k-2025", "p. 999")
	wantCode(t, err, wiki.CodeNotFound)
}

func TestReadsAskForReadPermission(t *testing.T) {
	var asked []wiki.Permission
	writeOnly := wiki.AuthorizerFunc(func(_ context.Context, _ wiki.Principal, _ wiki.Wiki, permission wiki.Permission) error {
		asked = append(asked, permission)
		if permission == wiki.PermissionRead {
			return &wiki.Error{Code: wiki.CodeForbidden, Message: "this caller cannot read"}
		}
		return nil
	})
	f := setup(t, wiki.Options{})
	guarded := f.serve(f.db, wiki.Options{Authorizer: writeOnly})
	reads := map[string]func(context.Context) error{
		"overview": func(ctx context.Context) error { _, err := guarded.Overview(ctx, research); return err },
		"find":     func(ctx context.Context) error { _, err := guarded.Find(ctx, research, wiki.FindRequest{}); return err },
		"read": func(ctx context.Context) error {
			_, err := guarded.Read(ctx, research, wiki.ReadRequest{Page: "companies/acme"})
			return err
		},
		"relations": func(ctx context.Context) error {
			_, err := guarded.Relations(ctx, research, wiki.RelationsRequest{})
			return err
		},
		"backlinks": func(ctx context.Context) error {
			_, err := guarded.Backlinks(ctx, research, "companies/acme", wiki.ListRequest{})
			return err
		},
		"history": func(ctx context.Context) error {
			_, err := guarded.History(ctx, research, "companies/acme", wiki.ListRequest{})
			return err
		},
		"diff": func(ctx context.Context) error {
			_, err := guarded.Diff(ctx, research, "companies/acme", 0, 0)
			return err
		},
		"changes": func(ctx context.Context) error { _, err := guarded.Changes(ctx, research, 0, 0); return err },
		"source":  func(ctx context.Context) error { _, err := guarded.Source(ctx, research, "x", ""); return err },
		"sources": func(ctx context.Context) error {
			_, err := guarded.Sources(ctx, research, wiki.ListRequest{})
			return err
		},
		"passages": func(ctx context.Context) error {
			_, err := guarded.Passages(ctx, research, "x", wiki.ListRequest{})
			return err
		},
		"authorize": func(ctx context.Context) error {
			return guarded.Authorize(ctx, research, wiki.PermissionRead)
		},
	}
	for name, read := range reads {
		asked = nil
		if err := read(f.ctx); !wiki.HasCode(err, wiki.CodeForbidden) {
			t.Errorf("%s: got %v, want forbidden", name, err)
		}
		if !slices.Equal(asked, []wiki.Permission{wiki.PermissionRead}) {
			t.Errorf("%s asked for %v", name, asked)
		}
		if err := read(context.Background()); !wiki.HasCode(err, wiki.CodeUnauthenticated) {
			t.Errorf("%s with no caller: got %v, want unauthenticated", name, err)
		}
	}
}

func TestOrphansPaginationSkipsHomeWithoutShortPage(t *testing.T) {
	f := setup(t, wiki.Options{Home: "a-home"})
	f.apply(`{
		"reason": "Create home and an extra orphan",
		"operations": [
			{"create_page": {"slug": "a-home", "kind": "definition", "title": "Home"}},
			{"create_page": {"slug": "notes/alpha", "kind": "definition", "title": "Alpha"}}
		]
	}`)
	want := foundSlugs(f.find(wiki.FindRequest{Problem: wiki.ProblemOrphans}).Pages)
	if len(want) < 2 || slices.Contains(want, "a-home") {
		t.Fatalf("unexpected orphans: %v", want)
	}
	// With limit 1, a-home sorts first and must be skipped without returning an
	// empty page while orphans remain.
	var got []string
	var cursor string
	for {
		page := f.find(wiki.FindRequest{Problem: wiki.ProblemOrphans, ListRequest: wiki.ListRequest{Limit: 1, Cursor: cursor}})
		if len(page.Pages) != 1 {
			t.Fatalf("expected 1 orphan per page, got %v (next=%q)", foundSlugs(page.Pages), page.NextCursor)
		}
		got = append(got, page.Pages[0].Slug)
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	if !slices.Equal(got, want) {
		t.Fatalf("paginated orphans = %v, want %v", got, want)
	}
	// With limit equal to the total count, a-home is topped up so all orphans fit
	// on one final page with no next cursor.
	all := f.find(wiki.FindRequest{Problem: wiki.ProblemOrphans, ListRequest: wiki.ListRequest{Limit: len(want)}})
	if !slices.Equal(foundSlugs(all.Pages), want) || all.NextCursor != "" {
		t.Fatalf("single full page: slugs=%v next=%q", foundSlugs(all.Pages), all.NextCursor)
	}
}
