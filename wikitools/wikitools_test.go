package wikitools_test

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/mhpenta/wikidb/guide"
	"github.com/mhpenta/wikidb/store/sqlite"
	"github.com/mhpenta/wikidb/tools"
	"github.com/mhpenta/wikidb/wiki"
	"github.com/mhpenta/wikidb/wikitools"
)

var update = flag.Bool("update", false, "rewrite the golden file of tool schemas")

// session is an agent's view of a wiki: a list of tools and a caller.
type session struct {
	t       *testing.T
	ctx     context.Context
	service *wiki.Service
	tools   []tools.Tool
}

// failure is the error an agent gets back.
type failure struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Details map[string]any `json:"details"`
}

func newService(t *testing.T, options wiki.Options) *wiki.Service {
	t.Helper()
	ctx := context.Background()
	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "wiki.db"), sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	for _, slug := range []string{"research", "other"} {
		if _, err := db.CreateWiki(ctx, slug, "The "+slug+" wiki"); err != nil {
			t.Fatal(err)
		}
	}
	if options.Authorizer == nil {
		options.Authorizer = wiki.AllowAll
	}
	service, err := wiki.New(db, options)
	if err != nil {
		t.Fatal(err)
	}
	return service
}

// open returns a session on a wiki seeded with a small research vocabulary and
// two company pages, all made through the tools.
func open(t *testing.T, serviceOptions wiki.Options, options wikitools.Options) *session {
	t.Helper()
	s := &session{t: t, service: newService(t, serviceOptions), ctx: wiki.WithPrincipal(context.Background(), wiki.Principal{Actor: "marc", Agent: "test-agent"})}
	everything, err := wikitools.New(s.service, wikitools.Options{Wiki: "research", Groups: wikitools.Groups})
	if err != nil {
		t.Fatal(err)
	}
	setup := &session{t: t, ctx: s.ctx, tools: everything}
	setup.ok("wiki_define", `{
		"page_kinds": [
			{"name": "company", "description": "A business.", "properties_schema": {"type": "object", "properties": {"ticker": {"type": "string"}}}},
			{"name": "asset", "description": "Something a company owns or uses."}],
		"relation_types": [
			{"name": "owns", "inverse_label": "owned_by", "from_kinds": ["company"], "to_kinds": ["asset"]},
			{"name": "leases", "from_kinds": ["company"], "to_kinds": ["asset"]},
			{"name": "jv_partner", "symmetric": true, "from_kinds": ["company"], "to_kinds": ["company"]}]}`)
	setup.ok("wiki_change", `{"reason": "Seed the companies", "operations": [
		{"create_page": {"slug": "companies/acme", "kind": "company", "title": "Acme", "aliases": ["Acme Corp"], "summary": "An energy company.",
			"body": "Acme is an energy company.\n\n## Assets\n\n- An office\n\n## History\n\nFounded in 1990.\n"}},
		{"create_page": {"slug": "companies/borealis", "kind": "company", "title": "Borealis Energy", "aliases": ["Borealis"],
			"body": "Borealis is a partner of [[companies/acme]].\n"}}]}`)
	if s.tools, err = wikitools.New(s.service, options); err != nil {
		t.Fatal(err)
	}
	return s
}

// call runs one tool the way an agent loop does, and returns what the agent
// would see: the output as JSON, or the error.
func (s *session) call(name, arguments string) (map[string]any, *failure) {
	s.t.Helper()
	for _, tool := range s.tools {
		if tool.Spec().Name != name {
			continue
		}
		result, err := tool.Execute(s.ctx, tools.ToolCallRequest{Arguments: json.RawMessage(arguments)})
		if err != nil {
			s.t.Fatalf("%s: %v", name, err)
		}
		if result.Error != nil {
			var failed failure
			if err := json.Unmarshal([]byte(*result.Error), &failed); err != nil {
				s.t.Fatalf("%s returned an error that is not JSON: %s", name, *result.Error)
			}
			return nil, &failed
		}
		encoded, err := json.Marshal(result.Output)
		if err != nil {
			s.t.Fatalf("%s: output does not encode: %v", name, err)
		}
		var output map[string]any
		if err := json.Unmarshal(encoded, &output); err != nil {
			s.t.Fatal(err)
		}
		return output, nil
	}
	s.t.Fatalf("no tool named %s", name)
	return nil, nil
}

func (s *session) ok(name, arguments string) map[string]any {
	s.t.Helper()
	output, failed := s.call(name, arguments)
	if failed != nil {
		s.t.Fatalf("%s failed: %s: %s", name, failed.Code, failed.Message)
	}
	return output
}

func (s *session) fails(code wiki.Code, name, arguments string) *failure {
	s.t.Helper()
	_, failed := s.call(name, arguments)
	if failed == nil {
		s.t.Fatalf("%s succeeded, want %s", name, code)
	}
	if failed.Code != string(code) {
		s.t.Fatalf("%s failed with %s (%s), want %s", name, failed.Code, failed.Message, code)
	}
	return failed
}

// at walks into decoded JSON: at(output, "page", "relations", 0, "label").
func at(value any, path ...any) any {
	for _, step := range path {
		switch key := step.(type) {
		case string:
			object, _ := value.(map[string]any)
			value = object[key]
		case int:
			list, _ := value.([]any)
			if key >= len(list) {
				return nil
			}
			value = list[key]
		}
	}
	return value
}

func count(value any, path ...any) int {
	list, _ := at(value, path...).([]any)
	return len(list)
}

func names(list []tools.Tool) []string {
	var out []string
	for _, tool := range list {
		out = append(out, tool.Spec().Name)
	}
	return out
}

// The golden file holds everything an agent is told about the tools. A change
// to a name, a description or a schema shows up as a change to that file.
func TestToolsMatchTheGoldenFile(t *testing.T) {
	list, err := wikitools.New(newService(t, wiki.Options{}), wikitools.Options{Groups: wikitools.Groups})
	if err != nil {
		t.Fatal(err)
	}
	type described struct {
		Name        string                `json:"name"`
		Group       wikitools.Group       `json:"group"`
		Description string                `json:"description"`
		Annotations *tools.MCPAnnotations `json:"annotations"`
		Risk        tools.RiskLevel       `json:"risk_level"`
		Parameters  map[string]any        `json:"parameters"`
	}
	var all []described
	for _, tool := range list {
		spec := tool.Spec()
		group, known := wikitools.GroupOf(spec.Name)
		if !known || spec.MCPAnnotations == nil || spec.Permission.RiskLevel == tools.RiskLevelUnset || spec.UI.Verb == "" {
			t.Errorf("%s needs a group, annotations, a risk level and a verb", spec.Name)
		}
		if spec.MCPAnnotations != nil && spec.MCPAnnotations.ReadOnlyHint != (group == wikitools.Read) {
			t.Errorf("%s: only the read tools are read-only", spec.Name)
		}
		all = append(all, described{spec.Name, group, spec.Description, spec.MCPAnnotations, spec.Permission.RiskLevel, spec.Parameters})
	}
	got, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	golden := filepath.Join("testdata", "tools.golden.json")
	if *update {
		if err := os.WriteFile(golden, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("%v (run go test ./wikitools -update to write it)", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("what agents see of the tools has changed. Review the difference, then run go test ./wikitools -update")
	}

	// No schema asks an agent to choose between a type and null.
	if bytes.Contains(got, []byte(`"null"`)) {
		t.Error("a schema still offers null as a type")
	}
	t.Logf("the seven tools take %d bytes of schema and description", len(got))
}

func TestWriteSchemasRequireExactlyOneField(t *testing.T) {
	list, err := wikitools.New(newService(t, wiki.Options{}), wikitools.Options{Wiki: "research", Groups: []wikitools.Group{wikitools.Write}})
	if err != nil {
		t.Fatal(err)
	}
	compiler := jsonschema.NewCompiler()
	for _, tool := range list {
		if err := compiler.AddResource(tool.Spec().Name+".json", tool.Spec().Parameters); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		tool, args string
		valid      bool
	}{
		{"wiki_change", `{"reason":"r","operations":[{"archive_page":{"page":"a"}}]}`, true},
		{"wiki_change", `{"reason":"r","operations":[{}]}`, false},
		{"wiki_change", `{"reason":"r","operations":[{"archive_page":{"page":"a"},"unarchive_page":{"page":"b"}}]}`, false},
		{"wiki_change", `{"reason":"r","operations":[{"edit_page":{"page":"a","expected_revision":1,"edits":[{"set_title":"A"},{"set_summary":"B"}]}}]}`, true},
		{"wiki_change", `{"reason":"r","operations":[{"edit_page":{"page":"a","expected_revision":1,"edits":[{}]}}]}`, false},
		{"wiki_change", `{"reason":"r","operations":[{"edit_page":{"page":"a","expected_revision":1,"edits":[{"set_title":"A","set_summary":"B"}]}}]}`, false},
		{"wiki_edit_page", `{"page":"a","expected_revision":1,"reason":"r","edits":[{"set_properties":null}]}`, true},
		{"wiki_edit_page", `{"page":"a","expected_revision":1,"reason":"r","edits":[{}]}`, false},
		{"wiki_edit_page", `{"page":"a","expected_revision":1,"reason":"r","edits":[{"set_title":"A","set_summary":"B"}]}`, false},
	} {
		schema, err := compiler.Compile(tc.tool + ".json")
		if err != nil {
			t.Fatal(err)
		}
		var args any
		if err := json.Unmarshal([]byte(tc.args), &args); err != nil {
			t.Fatal(err)
		}
		if err := schema.Validate(args); (err == nil) != tc.valid {
			t.Errorf("%s %s: want valid=%t, got %v", tc.tool, tc.args, tc.valid, err)
		}
	}
}

func TestGroupsAndBinding(t *testing.T) {
	service := newService(t, wiki.Options{})
	build := func(options wikitools.Options) []tools.Tool {
		t.Helper()
		list, err := wikitools.New(service, options)
		if err != nil {
			t.Fatal(err)
		}
		return list
	}
	if got := names(build(wikitools.Options{})); !slices.Equal(got, []string{"wiki_overview", "wiki_find", "wiki_read", "wiki_history", "wiki_edit_page", "wiki_change"}) {
		t.Errorf("default tools: %v", got)
	}
	if got := names(build(wikitools.Options{Groups: []wikitools.Group{wikitools.Read}})); len(got) != 4 {
		t.Errorf("read tools: %v", got)
	}
	if got := names(build(wikitools.Options{Groups: []wikitools.Group{wikitools.Admin}})); !slices.Equal(got, []string{"wiki_define"}) {
		t.Errorf("admin tools: %v", got)
	}
	if _, err := wikitools.New(service, wikitools.Options{Groups: []wikitools.Group{"everything"}}); err == nil {
		t.Error("an unknown group should be refused")
	}
	if _, err := wikitools.New(nil, wikitools.Options{}); err == nil {
		t.Error("tools need a service")
	}

	// Unbound tools require the wiki. Bound tools do not mention it.
	for _, tool := range build(wikitools.Options{Groups: wikitools.Groups}) {
		spec := tool.Spec()
		if _, has := at(spec.Parameters, "properties").(map[string]any)["wiki"]; !has || !slices.Contains(spec.Parameters["required"].([]any), any("wiki")) {
			t.Errorf("%s should require the wiki", spec.Name)
		}
	}
	for _, tool := range build(wikitools.Options{Wiki: "research", Groups: wikitools.Groups}) {
		if encoded, _ := json.Marshal(tool.Spec().Parameters); bytes.Contains(encoded, []byte(`"wiki"`)) {
			t.Errorf("%s still mentions the wiki argument: %s", tool.Spec().Name, encoded)
		}
	}
}

func TestBoundToolsStayInTheirWiki(t *testing.T) {
	bound := open(t, wiki.Options{}, wikitools.Options{Wiki: "research"})
	if output := bound.ok("wiki_find", `{}`); output["count"] != float64(2) {
		t.Errorf("bound find: %v", output)
	}
	bound.ok("wiki_find", `{"wiki": "research"}`)
	if refused := bound.fails(wiki.CodeValidationFailed, "wiki_find", `{"wiki": "other"}`); !strings.Contains(refused.Message, "research") {
		t.Errorf("message: %s", refused.Message)
	}

	free := &session{t: t, ctx: bound.ctx}
	var err error
	if free.tools, err = wikitools.New(bound.service, wikitools.Options{}); err != nil {
		t.Fatal(err)
	}
	if output := free.ok("wiki_find", `{"wiki": "other"}`); output["count"] != float64(0) {
		t.Errorf("the other wiki should be empty: %v", output)
	}
	free.fails(wiki.CodeValidationFailed, "wiki_find", `{}`)
	free.fails(wiki.CodeNotFound, "wiki_find", `{"wiki": "nowhere"}`)
}

// A worked joint-venture scenario as the tool calls an agent makes, with each
// way it can go wrong and how the agent recovers.
func TestAnAgentRecordsAJointVenture(t *testing.T) {
	s := open(t, wiki.Options{Conventions: "Cite every number."}, wikitools.Options{Wiki: "research"})

	// 1. Learn the wiki.
	overview := s.ok("wiki_overview", `{}`)
	if count(overview, "page_kinds") != 2 || count(overview, "relation_types") != 3 || overview["conventions"] != "Cite every number." ||
		count(overview, "guide") != 5 || at(overview, "stats", "pages", "company") != float64(2) || !strings.Contains(overview["syntax"].(string), "[@key, locator]") ||
		at(overview, "page_kinds", 1, "properties_schema", "properties", "ticker", "type") != "string" {
		t.Errorf("overview: %v", overview)
	}
	if at(overview, "limits", "read_body_bytes") != float64(wiki.DefaultReadBodyBytes) {
		t.Errorf("limits: %v", overview["limits"])
	}
	if topic := s.ok("wiki_overview", `{"topic": "citing"}`); topic["topic"] != "citing" || !strings.Contains(topic["content"].(string), "put_source") || topic["stats"] != nil {
		t.Errorf("topic: %v", topic)
	}
	if missing := s.fails(wiki.CodeNotFound, "wiki_overview", `{"topic": "poetry"}`); count(missing.Details, "topics") != 5 {
		t.Errorf("unknown topic: %+v", missing)
	}

	// 2. Find before creating.
	if found := s.ok("wiki_find", `{"name": "Borealis"}`); at(found, "pages", 0, "slug") != "companies/borealis" || at(found, "pages", 0, "matched") != "name" {
		t.Errorf("find by name: %v", found)
	}
	if found := s.ok("wiki_find", `{"name": "North Field"}`); found["count"] != float64(0) || found["pages"] != nil {
		t.Errorf("a subject with no page: %v", found)
	}

	// 3. Read the page to edit.
	acme := s.ok("wiki_read", `{"page": "companies/acme"}`)
	if at(acme, "page", "revision") != float64(1) || at(acme, "page", "title") != "Acme" || count(acme, "page", "outline") != 2 {
		t.Errorf("read: %v", acme)
	}

	// The agent goes wrong four ways, and each error says how to go on.
	duplicate := s.fails(wiki.CodePossibleDuplicate, "wiki_change", `{"reason": "Add Acme", "operations": [
		{"create_page": {"slug": "companies/acme-corp", "kind": "company", "title": "Acme Corp"}}]}`)
	if at(duplicate.Details, "matches", 0, "slug") != "companies/acme" {
		t.Errorf("duplicate: %+v", duplicate)
	}
	unknown := s.fails(wiki.CodeUnknownSource, "wiki_edit_page", `{"page": "companies/acme", "expected_revision": 1, "reason": "Cite",
		"edits": [{"append": {"text": "Revenue rose [@acme-10k-2025, p. 3]."}}]}`)
	if unknown.Details["source"] != "acme-10k-2025" || !strings.Contains(unknown.Message, "put_source") {
		t.Errorf("unknown source: %+v", unknown)
	}
	ambiguous := s.fails(wiki.CodeAmbiguousText, "wiki_edit_page", `{"page": "companies/acme", "expected_revision": 1, "reason": "Tense",
		"edits": [{"replace_text": {"old": "is", "new": "was"}}]}`)
	if ambiguous.Details["count"] != float64(2) || at(ambiguous.Details, "matches", 0, "line") != float64(1) {
		t.Errorf("ambiguous: %+v", ambiguous)
	}
	dry := s.ok("wiki_edit_page", `{"page": "companies/acme", "expected_revision": 1, "reason": "Tense", "dry_run": true,
		"edits": [{"replace_text": {"old": "Acme is an", "new": "Acme was an"}}]}`)
	if dry["dry_run"] != true || at(dry, "pages", 0, "revision") != float64(2) || at(s.ok("wiki_read", `{"page": "companies/acme"}`), "page", "revision") != float64(1) {
		t.Errorf("a dry run of an edit should report the new revision and write nothing: %v", dry)
	}
	edited := s.ok("wiki_edit_page", `{"page": "companies/acme", "expected_revision": 1, "reason": "Tense",
		"edits": [{"replace_text": {"old": "Acme is an", "new": "Acme was an"}}]}`)
	if at(edited, "pages", 0, "revision") != float64(2) {
		t.Errorf("edit: %v", edited)
	}
	conflict := s.fails(wiki.CodeConflict, "wiki_edit_page", `{"page": "companies/acme", "expected_revision": 1, "reason": "Add an office",
		"edits": [{"append": {"section": "Assets", "text": "- A second office"}}]}`)
	if conflict.Details["current_revision"] != float64(2) || !strings.Contains(conflict.Details["body_diff"].(string), "+Acme was an energy company.") {
		t.Errorf("conflict: %+v", conflict)
	}

	// 4. One change records the joint venture. A dry run shows it first.
	jointVenture := `"reason": "Record the North Field JV and pipeline lease from Acme's 2025 10-K", "operations": [
		{"put_source": {"key": "acme-10k-2025", "title": "Acme 2025 Form 10-K", "uri": "https://example.com/acme-10k"}},
		{"create_page": {"slug": "assets/north-field", "kind": "asset", "title": "North Field",
			"body": "Offshore gas field operated by [[companies/acme]] [@acme-10k-2025, p. 34]."}},
		{"create_page": {"slug": "assets/north-field-pipeline", "kind": "asset", "title": "North Field export pipeline",
			"body": "Owned by [[companies/acme]] and leased to [[companies/borealis]] [@acme-10k-2025, p. 36]."}},
		{"add_relation": {"type": "owns", "from": "companies/acme", "to": "assets/north-field",
			"properties": {"share": 0.5}, "valid_from": "2019-01-01", "citations": [{"source": "acme-10k-2025", "locator": "p. 34"}]}},
		{"add_relation": {"type": "owns", "from": "companies/borealis", "to": "assets/north-field",
			"properties": {"share": 0.5}, "valid_from": "2019-01-01", "citations": [{"source": "acme-10k-2025", "locator": "p. 34"}]}},
		{"add_relation": {"type": "jv_partner", "from": "companies/acme", "to": "companies/borealis",
			"citations": [{"source": "acme-10k-2025", "locator": "p. 34"}]}},
		{"add_relation": {"type": "owns", "from": "companies/acme", "to": "assets/north-field-pipeline"}},
		{"add_relation": {"type": "leases", "from": "companies/borealis", "to": "assets/north-field-pipeline",
			"citations": [{"source": "acme-10k-2025", "locator": "p. 36"}]}},
		{"edit_page": {"page": "companies/acme", "expected_revision": 2, "edits": [
			{"append": {"section": "Assets", "text": "- 50% of [[assets/north-field]], with [[companies/borealis]] [@acme-10k-2025, p. 34]"}}]}}]`
	if dry := s.ok("wiki_change", `{"dry_run": true, `+jointVenture+`}`); dry["dry_run"] != true || count(dry, "pages") != 3 || dry["seq"] != nil {
		t.Errorf("dry run: %v", dry)
	}
	result := s.ok("wiki_change", `{"idempotency_key": "jv-1", `+jointVenture+`}`)
	if count(result, "pages") != 3 || count(result, "relations_added") != 5 || count(result, "warnings") != 1 || at(result, "warnings", 0, "code") != "uncited_relation" ||
		at(result, "pages", 2, "slug") != "companies/acme" || at(result, "pages", 2, "revision") != float64(3) {
		t.Errorf("result: %v", result)
	}
	if retried := s.ok("wiki_change", `{"idempotency_key": "jv-1", `+jointVenture+`}`); retried["replayed"] != true || retried["seq"] != result["seq"] {
		t.Errorf("retry: %v", retried)
	}

	// The wiki now reads the same from the other company.
	borealis := s.ok("wiki_read", `{"page": "companies/borealis"}`)
	if count(borealis, "page", "relations") != 3 || at(borealis, "page", "relations", 0, "to", "title") != "North Field" {
		t.Errorf("borealis: %v", at(borealis, "page", "relations"))
	}
	if problems := s.ok("wiki_find", `{"problem": "uncited_relations"}`); problems["count"] != float64(1) || at(problems, "relations", 0, "to", "slug") != "assets/north-field-pipeline" {
		t.Errorf("uncited relations: %v", problems)
	}
}

func TestReadModes(t *testing.T) {
	s := open(t, wiki.Options{}, wikitools.Options{Wiki: "research"})
	added := s.ok("wiki_change", `{"reason": "Relate", "operations": [
		{"put_source": {"key": "acme-10k-2025", "title": "Acme 2025 Form 10-K"}},
		{"create_page": {"slug": "assets/rig", "kind": "asset", "title": "Rig"}},
		{"add_relation": {"type": "owns", "from": "companies/acme", "to": "assets/rig", "valid_from": "2020-01-01"}},
		{"add_relation": {"type": "jv_partner", "from": "companies/acme", "to": "companies/borealis"}}]}`)
	s.ok("wiki_change", `{"reason": "Sold the rig", "operations": [{"end_relation": {"id": "`+at(added, "relations_added", 0).(string)+`", "valid_to": "2025-12-31"}}]}`)

	if section := s.ok("wiki_read", `{"page": "companies/acme", "section": "History"}`); !strings.HasPrefix(at(section, "page", "body").(string), "## History") {
		t.Errorf("section: %v", section)
	}
	// The page shows what is current. The list can show what ended, and says so.
	if page := s.ok("wiki_read", `{"page": "companies/acme"}`); count(page, "page", "relations") != 1 {
		t.Errorf("current relations: %v", at(page, "page", "relations"))
	}
	ended := s.ok("wiki_read", `{"page": "companies/acme", "list": "relations", "relation_type": "owns", "include_ended": true}`)
	if ended["count"] != float64(1) || at(ended, "relations", 0, "ended") != "ended" || at(ended, "relations", 0, "valid_to") != "2025-12-31" || ended["page"] != nil {
		t.Errorf("ended relations: %v", ended)
	}
	// Who owned the rig at the end of 2024? The wiki has since ended the answer.
	then := s.ok("wiki_read", `{"page": "assets/rig", "list": "relations", "as_of": "2024-12-31"}`)
	if then["count"] != float64(1) || at(then, "relations", 0, "from", "slug") != "companies/acme" || at(then, "relations", 0, "label") != "owned_by" || at(then, "relations", 0, "ended") != "ended" {
		t.Errorf("the owner at the end of 2024: %v", then)
	}
	if later := s.ok("wiki_read", `{"page": "assets/rig", "list": "relations", "as_of": "2025-12-31"}`); later["count"] != float64(0) {
		t.Errorf("the owner on the day of the sale: %v", later)
	}
	if lost := s.fails(wiki.CodeValidationFailed, "wiki_read", `{"page": "assets/rig", "as_of": "2024-12-31"}`); !strings.Contains(lost.Message, "list to relations") {
		t.Errorf("as_of without a list: %+v", lost)
	}
	s.fails(wiki.CodeValidationFailed, "wiki_read", `{"page": "assets/rig", "list": "relations", "as_of": "2024-12-31", "include_ended": true}`)
	s.fails(wiki.CodeValidationFailed, "wiki_read", `{"page": "assets/rig", "list": "relations", "as_of": "last year"}`)
	if none := s.ok("wiki_read", `{"page": "assets/rig", "list": "relations"}`); none["count"] != float64(0) {
		t.Errorf("an empty list should say it is empty: %v", none)
	}
	if backlinks := s.ok("wiki_read", `{"page": "companies/acme", "list": "backlinks"}`); backlinks["count"] != float64(1) || at(backlinks, "backlinks", 0, "slug") != "companies/borealis" {
		t.Errorf("backlinks: %v", backlinks)
	}
	if source := s.ok("wiki_read", `{"source": "acme-10k-2025", "locator": "p. 34"}`); at(source, "source", "title") != "Acme 2025 Form 10-K" || at(source, "source", "passage") != nil {
		t.Errorf("source: %v", source)
	}
	s.fails(wiki.CodeNotFound, "wiki_read", `{"source": "acme-10k-2024"}`)
	s.fails(wiki.CodeValidationFailed, "wiki_read", `{"source": "acme-10k-2025", "page": "companies/acme"}`)
	s.fails(wiki.CodeValidationFailed, "wiki_read", `{"page": "companies/acme", "list": "links"}`)
	for _, args := range []string{
		`{"page":"companies/acme","list":"backlinks","revision":0}`,
		`{"page":"companies/acme","list":"backlinks","section":"History"}`,
		`{"page":"companies/acme","list":"backlinks","relation_type":"owns"}`,
		`{"page":"companies/acme","include_ended":false}`,
		`{"page":"companies/acme","full":true,"section":"History"}`,
		`{"page":"companies/acme","locator":"p. 2"}`,
		`{"page":"companies/acme","limit":0}`,
		`{"source":"acme-10k-2025","revision":1}`,
		`{"source":"acme-10k-2025","cursor":"next"}`,
		`{"source":"acme-10k-2025","list":"passages","full":false}`,
	} {
		s.fails(wiki.CodeValidationFailed, "wiki_read", args)
	}
	s.fails(wiki.CodeValidationFailed, "wiki_read", `{}`)
	if missing := s.fails(wiki.CodeNotFound, "wiki_read", `{"page": "companies/acmee"}`); at(missing.Details, "suggestions", 0) != "companies/acme" {
		t.Errorf("missing page: %+v", missing)
	}
	if byID := s.ok("wiki_find", `{"external_id": "cik:1"}`); byID["count"] != float64(0) {
		t.Errorf("unknown external id: %v", byID)
	}
	s.fails(wiki.CodeValidationFailed, "wiki_find", `{"external_id": "cik"}`)
}

func TestOverviewLeadsWithTheHomePage(t *testing.T) {
	s := open(t, wiki.Options{}, wikitools.Options{Wiki: "research"})
	empty := s.ok("wiki_overview", `{}`)
	if at(empty, "home", "slug") != "home" || at(empty, "home", "missing") != true || at(empty, "limits", "home_body_bytes") != float64(wiki.DefaultHomeBodyBytes) {
		t.Errorf("an overview with no home page: %v, %v", empty["home"], empty["limits"])
	}
	s.ok("wiki_change", `{"reason": "Start a home page", "operations": [{"create_page": {"slug": "home", "kind": "company", "title": "Research wiki",
		"body": "Companies: [[companies/acme]] and [[companies/borealis]]."}}]}`)
	overview := s.ok("wiki_overview", `{}`)
	if at(overview, "home", "body") != "Companies: [[companies/acme]] and [[companies/borealis]]." || at(overview, "home", "revision") != float64(1) || at(overview, "home", "missing") != nil {
		t.Errorf("the home page: %v", overview["home"])
	}
	// The home page is where reading starts, so nothing has to link to it.
	if at(overview, "stats", "orphans") != float64(0) {
		t.Errorf("stats: %v", overview["stats"])
	}
	if topic := s.ok("wiki_overview", `{"topic": "reorganizing"}`); topic["home"] != nil || !strings.Contains(topic["content"].(string), "home page") {
		t.Errorf("a guide topic: %v", topic)
	}
}

func TestAnAgentReviewsAChangeBeforeMakingIt(t *testing.T) {
	s := open(t, wiki.Options{}, wikitools.Options{Wiki: "research"})
	s.ok("wiki_change", `{"reason": "Record the rig", "operations": [
		{"put_source": {"key": "acme-10k-2025", "title": "Acme 2025 Form 10-K", "version": "2026-02-01"}},
		{"create_page": {"slug": "assets/rig", "kind": "asset", "title": "Rig"}},
		{"add_relation": {"type": "owns", "from": "companies/acme", "to": "assets/rig", "citations": [{"source": "acme-10k-2025"}]}}]}`)

	// The filing is restated: the rig was leased, never owned. The agent first
	// tries to point the old key at the new filing, and is told why it cannot.
	rewrite := func(source string) string {
		return `{"reason": "The rig was leased, per the restated filing", "dry_run": true, "operations": [
			` + source + `,
			{"edit_page": {"page": "companies/acme", "expected_revision": 1, "edits": [
				{"replace_text": {"old": "- An office", "new": "- An office\n- A leased rig, [[assets/rig]] [@acme-10k-2025-a, p. 12]"}}]}},
			{"end_relation": {"type": "owns", "from": "companies/acme", "to": "assets/rig", "retracted": true}},
			{"add_relation": {"type": "leases", "from": "companies/acme", "to": "assets/rig", "citations": [{"source": "acme-10k-2025-a", "locator": "p. 12"}]}}]}`
	}
	mismatch := s.fails(wiki.CodeSourceMismatch, "wiki_change", `{"reason": "Restate", "operations": [
		{"put_source": {"key": "acme-10k-2025", "title": "Acme 2025 Form 10-K/A", "version": "2026-08-15"}}]}`)
	if at(mismatch.Details, "fields", 0) != "version" || at(mismatch.Details, "stored", "version") != "2026-02-01" || !strings.Contains(mismatch.Message, "new key") {
		t.Errorf("source mismatch: %+v", mismatch)
	}

	// Under a new key, a dry run shows the rewrite: the text, and the relations.
	change := rewrite(`{"put_source": {"key": "acme-10k-2025-a", "title": "Acme 2025 Form 10-K/A", "version": "2026-08-15"}}`)
	dry := s.ok("wiki_change", change)
	diff, _ := at(dry, "preview", "pages", 0, "body_diff").(string)
	if dry["dry_run"] != true || at(dry, "preview", "pages", 0, "page") != "companies/acme" ||
		!strings.Contains(diff, "\n - An office\n+- A leased rig, [[assets/rig]] [@acme-10k-2025-a, p. 12]\n") {
		t.Errorf("the preview of the page: %v", at(dry, "preview", "pages"))
	}
	ended, added := at(dry, "preview", "relations_ended", 0), at(dry, "preview", "relations_added", 0)
	if at(ended, "type") != "owns" || at(ended, "ended") != "retracted" || at(ended, "to", "slug") != "assets/rig" || at(ended, "id") == nil ||
		at(added, "type") != "leases" || at(added, "from", "title") != "Acme" || at(added, "citations", 0, "locator") != "p. 12" || at(added, "id") != nil {
		t.Errorf("the preview of the relations: %v and %v", ended, added)
	}
	if page := s.ok("wiki_read", `{"page": "companies/acme"}`); at(page, "page", "revision") != float64(1) || count(page, "page", "relations") != 1 {
		t.Errorf("a dry run wrote something: %v", page)
	}

	// The same change without dry_run is made, and its result has no preview.
	made := s.ok("wiki_change", strings.Replace(change, `"dry_run": true, `, "", 1))
	if made["preview"] != nil || made["dry_run"] != nil || count(made, "relations_ended") != 1 {
		t.Errorf("the change: %v", made)
	}
	// One page through wiki_edit_page previews the same way.
	edit := s.ok("wiki_edit_page", `{"page": "assets/rig", "expected_revision": 1, "reason": "Describe", "dry_run": true, "edits": [{"set_summary": "A leased rig."}]}`)
	if at(edit, "preview", "pages", 0, "fields", 0, "to") != "A leased rig." || at(edit, "preview", "pages", 0, "changed", 0) != "summary" {
		t.Errorf("the preview of an edit: %v", edit["preview"])
	}
}

func TestEditPageReplaysTheSameRequest(t *testing.T) {
	s := open(t, wiki.Options{}, wikitools.Options{Wiki: "research"})
	const request = `{"page": "companies/acme", "expected_revision": 1, "reason": "Update summary",
		"idempotency_key": "acme-summary", "edits": [{"set_summary": "A new summary."}]}`
	dry := s.ok("wiki_edit_page", strings.Replace(request, "{", `{"dry_run": true,`, 1))
	if dry["dry_run"] != true || dry["seq"] != nil {
		t.Fatalf("dry run: %v", dry)
	}
	first := s.ok("wiki_edit_page", request)
	retry := s.ok("wiki_edit_page", request)
	if retry["replayed"] != true || retry["seq"] != first["seq"] || retry["change"] != first["change"] {
		t.Errorf("want the first result back, got %v after %v", retry, first)
	}
	s.fails(wiki.CodeIdempotencyMismatch, "wiki_edit_page", strings.Replace(request, "A new summary.", "Something else.", 1))
	history := s.ok("wiki_history", `{"page": "companies/acme"}`)
	if count(history, "revisions") != 2 || at(history, "revisions", 0, "number") != float64(2) {
		t.Errorf("the retry should leave one new revision: %v", history)
	}
}

func TestHistoryModes(t *testing.T) {
	s := open(t, wiki.Options{}, wikitools.Options{Wiki: "research"})
	s.ok("wiki_edit_page", `{"page": "companies/acme", "expected_revision": 1, "reason": "Rename", "edits": [{"set_title": "Acme Energy"}, {"append": {"text": "More."}}]}`)

	revisions := s.ok("wiki_history", `{"page": "companies/acme"}`)
	if count(revisions, "revisions") != 2 || at(revisions, "revisions", 0, "reason") != "Rename" || at(revisions, "revisions", 0, "actor") != "marc" {
		t.Errorf("revisions: %v", revisions)
	}
	first := s.ok("wiki_history", `{"page":"companies/acme","limit":1}`)
	cursor, _ := json.Marshal(first["next_cursor"])
	second := s.ok("wiki_history", `{"page":"companies/acme","limit":1,"cursor":`+string(cursor)+`}`)
	if at(first, "revisions", 0, "number") != float64(2) || at(second, "revisions", 0, "number") != float64(1) {
		t.Errorf("revision history did not advance: %v, %v", first, second)
	}
	latest := s.ok("wiki_history", `{"page": "companies/acme", "diff": true}`)
	if at(latest, "diff", "from") != float64(1) || at(latest, "diff", "to") != float64(2) || at(latest, "diff", "fields", 0, "to") != "Acme Energy" ||
		!strings.Contains(at(latest, "diff", "body_diff").(string), "+More.") {
		t.Errorf("latest diff: %v", latest)
	}
	if back := s.ok("wiki_history", `{"page": "companies/acme", "from": 2, "to": 1}`); at(back, "diff", "fields", 0, "to") != "Acme" {
		t.Errorf("diff backwards: %v", back)
	}

	feed := s.ok("wiki_history", `{}`)
	if count(feed, "changes") != 2 || at(feed, "changes", 1, "reason") != "Rename" || feed["next"] != at(feed, "changes", 1, "seq") {
		t.Errorf("feed: %v", feed)
	}
	next, _ := json.Marshal(feed["next"])
	if caughtUp := s.ok("wiki_history", `{"after": `+string(next)+`}`); caughtUp["changes"] != nil || caughtUp["next"] != feed["next"] {
		t.Errorf("caught up: %v", caughtUp)
	}
	s.fails(wiki.CodeValidationFailed, "wiki_history", `{"diff": true}`)
	s.fails(wiki.CodeValidationFailed, "wiki_history", `{"page": "companies/acme", "after": 1}`)
	s.fails(wiki.CodeValidationFailed, "wiki_history", `{"page":"companies/acme","after":0}`)
	s.fails(wiki.CodeValidationFailed, "wiki_history", `{"page":"companies/acme","diff":true,"limit":1}`)
	s.fails(wiki.CodeValidationFailed, "wiki_history", `{"page":"companies/acme","from":1,"cursor":""}`)
}

// A misspelled field must fail. Ignoring it would write something the agent did
// not mean.
func TestInputIsDecodedStrictly(t *testing.T) {
	s := open(t, wiki.Options{}, wikitools.Options{Wiki: "research", Groups: wikitools.Groups})
	for name, arguments := range map[string]string{
		"wiki_find":      `{"nmae": "Acme"}`,
		"wiki_edit_page": `{"page": "companies/acme", "expected_revision": 1, "reason": "x", "edits": [{"apend": {"text": "y"}}]}`,
		"wiki_change":    `{"reason": "x", "operations": [{"create_page": {"slug": "assets/rig", "kind": "asset", "title": "Rig", "sumary": "y"}}]}`,
		"wiki_read":      `{"page": "companies/acme"} trailing`,
	} {
		_, failed := s.call(name, arguments)
		if failed == nil || failed.Code != "invalid_request" {
			t.Errorf("%s: got %+v, want invalid_request", name, failed)
		}
	}
	s.fails(wiki.CodeValidationFailed, "wiki_define", `{}`)
	s.fails(wiki.CodeValidationFailed, "wiki_define", `{"relation_types": [{"name": "employs", "to_kinds": ["person"]}]}`)
	// A kind and a type that needs it can be defined together.
	if defined := s.ok("wiki_define", `{"page_kinds": [{"name": "person"}], "relation_types": [{"name": "employs", "to_kinds": ["person"]}]}`); count(defined, "page_kinds") != 1 || count(defined, "relation_types") != 1 {
		t.Errorf("defined: %v", defined)
	}
}

func TestToolsFailClosedAndRespectTheAuthorizer(t *testing.T) {
	readers := wiki.AuthorizerFunc(func(_ context.Context, principal wiki.Principal, _ wiki.Wiki, permission wiki.Permission) error {
		if principal.Actor == "marc" || permission == wiki.PermissionRead {
			return nil
		}
		return &wiki.Error{Code: wiki.CodeForbidden, Message: "this caller can only read"}
	})
	s := open(t, wiki.Options{Authorizer: readers}, wikitools.Options{Wiki: "research"})

	// A read-only set of tools shows a reader only what a reader can use.
	reader := &session{t: t, ctx: wiki.WithPrincipal(context.Background(), wiki.Principal{Actor: "guest"})}
	var err error
	if reader.tools, err = wikitools.New(s.service, wikitools.Options{Wiki: "research", Groups: []wikitools.Group{wikitools.Read}}); err != nil {
		t.Fatal(err)
	}
	if overview := reader.ok("wiki_overview", `{}`); count(overview, "guide") != 1 {
		t.Errorf("a reader's guide: %v", overview["guide"])
	}
	reader.fails(wiki.CodeNotFound, "wiki_overview", `{"topic": "citing"}`)

	// Offering a tool does not grant its permission.
	guest := &session{t: t, ctx: reader.ctx, tools: s.tools}
	guest.fails(wiki.CodeForbidden, "wiki_edit_page", `{"page": "companies/acme", "expected_revision": 1, "reason": "x", "edits": [{"set_summary": "y"}]}`)
	nobody := &session{t: t, ctx: context.Background(), tools: s.tools}
	for _, name := range names(s.tools) {
		arguments := `{}`
		if name == "wiki_edit_page" {
			arguments = `{"page": "companies/acme", "expected_revision": 1, "reason": "x", "edits": [{"set_summary": "y"}]}`
		} else if name == "wiki_change" {
			arguments = `{"reason": "x", "operations": [{"archive_page": {"page": "companies/acme"}}]}`
		}
		nobody.fails(wiki.CodeUnauthenticated, name, arguments)
	}
}

// savedHighlight is what a document viewer returns when an agent saves a
// highlight in it: the document, a link to it, the passage's exact words with
// the words around them, a link that opens the passage, and a digest of the
// text the viewer checked the quote against.
type savedHighlight struct {
	SourceReference struct {
		DocumentType string `json:"document_type"`
		DocumentID   string `json:"document_id"`
	} `json:"source_reference"`
	SourceURL      string `json:"source_url"`
	HighlightID    int    `json:"highlight_id"`
	HighlightURL   string `json:"highlight_url"`
	Quote          string `json:"quote"`
	Prefix         string `json:"prefix"`
	Suffix         string `json:"suffix"`
	SourceTextHash string `json:"source_text_hash"`
}

// A saved highlight becomes two records. The document is a source: its link is
// the uri, and the viewer's reference to it is the external_ref. The highlight
// is a passage of that source: its words are the quote, prefix and suffix, its
// id is the external_ref, its lasting link is the uri, and the digest of the
// text it was checked against is the version. The agent adds only what a
// person needs: the keys, a title and a locator.
func TestAnAgentCitesASavedHighlight(t *testing.T) {
	s := open(t, wiki.Options{}, wikitools.Options{Wiki: "research"})
	raw, err := os.ReadFile(filepath.Join("testdata", "saved-highlight.json"))
	if err != nil {
		t.Fatal(err)
	}
	var saved savedHighlight
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	operations, err := json.Marshal([]map[string]any{
		{"put_source": map[string]any{
			"key": "acme-10k-2025", "title": "Acme 2025 Form 10-K", "uri": saved.SourceURL,
			"external_ref": saved.SourceReference.DocumentType + ":" + saved.SourceReference.DocumentID,
		}},
		{"put_passage": map[string]any{
			"key": "acme-10k-2025/revenue-growth", "source": "acme-10k-2025", "locator": "Item 7, Results of operations",
			"quote": saved.Quote, "prefix": saved.Prefix, "suffix": saved.Suffix,
			"external_ref": "highlight:" + strconv.Itoa(saved.HighlightID), "version": saved.SourceTextHash, "uri": saved.HighlightURL,
		}},
		{"edit_page": map[string]any{"page": "companies/acme", "expected_revision": 1, "edits": []map[string]any{
			{"append": map[string]any{"section": "History", "text": "Revenue grew 20% in 2025 [@acme-10k-2025/revenue-growth]."}},
		}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	changed := s.ok("wiki_change", `{"reason": "Record 2025 revenue growth from the 10-K", "operations": `+string(operations)+`}`)
	if at(changed, "passages", 0) != "acme-10k-2025/revenue-growth" || at(changed, "sources", 0) != "acme-10k-2025" || at(changed, "pages", 0, "revision") != 2.0 {
		t.Errorf("result: %v", changed)
	}

	// The page names the document once and the passage with its own link.
	page := s.ok("wiki_read", `{"page": "companies/acme"}`)
	if count(page, "page", "sources") != 1 || at(page, "page", "sources", 0, "uri") != saved.SourceURL ||
		count(page, "page", "passages") != 1 || at(page, "page", "passages", 0, "uri") != saved.HighlightURL || at(page, "page", "passages", 0, "source") != "acme-10k-2025" {
		t.Errorf("page: %v", at(page, "page"))
	}
	// Read by its key, the passage comes inside the document it is part of.
	read := s.ok("wiki_read", `{"source": "acme-10k-2025/revenue-growth"}`)
	passage, _ := at(read, "source", "registered_passage").(map[string]any)
	want := map[string]any{
		"key": "acme-10k-2025/revenue-growth", "source": "acme-10k-2025", "locator": "Item 7, Results of operations",
		"quote": saved.Quote, "prefix": saved.Prefix, "suffix": saved.Suffix,
		"external_ref": "highlight:481516", "version": saved.SourceTextHash, "uri": saved.HighlightURL,
	}
	if at(read, "source", "key") != "acme-10k-2025" || at(read, "source", "uri") != saved.SourceURL || at(read, "source", "external_ref") != "filing:0000000000-26-000012" || !reflect.DeepEqual(passage, want) {
		t.Errorf("the passage by key: %v", at(read, "source"))
	}
	// A document key returns the source record even when a locator is supplied.
	document := s.ok("wiki_read", `{"source": "acme-10k-2025", "locator": "Item 7"}`)
	if fields, _ := at(document, "source").(map[string]any); len(fields) != 4 || fields["title"] != "Acme 2025 Form 10-K" || fields["registered_passage"] != nil {
		t.Errorf("the document by key: %v", at(document, "source"))
	}
	listed := s.ok("wiki_read", `{"source": "acme-10k-2025", "list": "passages"}`)
	if listed["count"] != 1.0 || at(listed, "passages", 0, "key") != "acme-10k-2025/revenue-growth" || listed["source"] != nil {
		t.Errorf("passages of the document: %v", listed)
	}

	// Saving the same highlight again changes nothing and is not an error.
	again := s.ok("wiki_change", `{"reason": "Record it again", "operations": `+string(operations[:bytes.LastIndex(operations, []byte(`,{"edit_page"`))])+`]}`)
	if count(again, "warnings") != 0 || count(again, "pages") != 0 {
		t.Errorf("the same highlight again: %v", again)
	}
	// The same key for other words is refused, and the answer shows what is stored.
	rebound := s.fails(wiki.CodeSourceMismatch, "wiki_change", `{"reason": "Restated", "operations": [
		{"put_passage": {"key": "acme-10k-2025/revenue-growth", "source": "acme-10k-2025", "locator": "Item 7", "quote": "Revenue grew 18%."}}]}`)
	if at(rebound.Details, "stored", "quote") != saved.Quote || at(rebound.Details, "fields", 0) != "quote" {
		t.Errorf("details: %v", rebound.Details)
	}

	// The viewer changes its links. One repair moves every citation, and the
	// page keeps its revision.
	repaired := s.ok("wiki_change", `{"reason": "The viewer changed its highlight links", "operations": [
		{"set_passage_uri": {"passage": "acme-10k-2025/revenue-growth", "uri": "https://viewer.example.com/highlights/481516"}}]}`)
	if at(repaired, "passage_uris", 0, "from") != saved.HighlightURL || at(repaired, "passage_uris", 0, "to") != "https://viewer.example.com/highlights/481516" {
		t.Errorf("repair: %v", repaired)
	}
	page = s.ok("wiki_read", `{"page": "companies/acme"}`)
	if at(page, "page", "passages", 0, "uri") != "https://viewer.example.com/highlights/481516" || at(page, "page", "revision") != 2.0 || at(page, "page", "passages", 0, "quote") != saved.Quote {
		t.Errorf("the page after the repair: %v", at(page, "page", "passages"))
	}
	feed := s.ok("wiki_history", `{"after": 0}`)
	if last := count(feed, "changes") - 1; at(feed, "changes", last, "passage_uris", 0, "passage") != "acme-10k-2025/revenue-growth" || at(feed, "changes", last, "reason") != "The viewer changed its highlight links" {
		t.Errorf("the repair in the change feed: %v", at(feed, "changes", last))
	}
	// A link is never removed by leaving the uri out. Removal is asked for.
	s.fails(wiki.CodeValidationFailed, "wiki_change", `{"reason": "Forgot the uri", "operations": [{"set_passage_uri": {"passage": "acme-10k-2025/revenue-growth"}}]}`)
	s.ok("wiki_change", `{"reason": "The link is dead", "operations": [{"set_passage_uri": {"passage": "acme-10k-2025/revenue-growth", "remove": true}}]}`)
	if bare := s.ok("wiki_read", `{"source": "acme-10k-2025/revenue-growth"}`); at(bare, "source", "registered_passage", "uri") != nil || at(bare, "source", "uri") != saved.SourceURL {
		t.Errorf("the passage with its link removed: %v", at(bare, "source"))
	}

	for name, arguments := range map[string]string{
		"passages of a page":       `{"page": "companies/acme", "list": "passages"}`,
		"passages with a page too": `{"source": "acme-10k-2025", "page": "companies/acme", "list": "passages"}`,
		"passages with a locator":  `{"source": "acme-10k-2025", "locator": "p. 1", "list": "passages"}`,
		"relations of a source":    `{"source": "acme-10k-2025", "list": "relations"}`,
		"passages of a passage":    `{"source": "acme-10k-2025/revenue-growth", "list": "passages"}`,
		"an unknown list":          `{"page": "companies/acme", "list": "sources"}`,
	} {
		if _, failed := s.call("wiki_read", arguments); failed == nil || failed.Code != string(wiki.CodeValidationFailed) {
			t.Errorf("%s: %+v", name, failed)
		}
	}
	s.fails(wiki.CodeNotFound, "wiki_read", `{"source": "acme-10k-2024", "list": "passages"}`)
}

// The citing guide's example is what agents copy, so it has to work as written.
func TestTheCitingGuideExampleWorks(t *testing.T) {
	s := open(t, wiki.Options{}, wikitools.Options{Wiki: "research"})
	content, found := guide.Content("citing")
	blocks := regexp.MustCompile("(?s)```json\n(.*?)```").FindAllStringSubmatch(content, -1)
	if !found || len(blocks) != 2 {
		t.Fatalf("the guide has %d JSON examples", len(blocks))
	}
	// Bring the page to where the example finds it: revision 4, with the two
	// sections it appends to.
	for revision, heading := range []string{"Customers", "Debt", "Notes"} {
		s.ok("wiki_edit_page", fmt.Sprintf(`{"page": "companies/acme", "expected_revision": %d, "reason": "Add a section", "edits": [{"append": {"text": "## %s\n"}}]}`, revision+1, heading))
	}
	// The sample ID belongs to a different wiki. Follow the guide's
	// instruction to substitute the ID returned by this wiki's read.
	s.fails(wiki.CodeConflict, "wiki_change", blocks[0][1])
	current := s.ok("wiki_read", `{"page":"companies/acme"}`)
	id := at(current, "page", "page_id").(string)
	request := strings.Replace(blocks[0][1], "01943a9c-1c00-7000-8000-000000000001", id, 1)
	changed := s.ok("wiki_change", request)
	if count(changed, "passages") != 2 || at(changed, "pages", 0, "revision") != 5.0 || count(changed, "warnings") != 0 {
		t.Errorf("the example change: %v", changed)
	}
	page := s.ok("wiki_read", `{"page": "companies/acme"}`)
	if count(page, "page", "sources") != 1 || at(page, "page", "passages", 0, "uri") != "https://example.com/h/3px" || at(page, "page", "passages", 1, "uri") != nil {
		t.Errorf("the page after the example: %v", at(page, "page", "passages"))
	}
	repaired := s.ok("wiki_change", `{"reason": "The link moved", "operations": [`+blocks[1][1]+`]}`)
	if at(repaired, "passage_uris", 0, "to") != "https://example.com/highlights/4821" {
		t.Errorf("the example repair: %v", repaired)
	}
}

func TestEditTargetsAndExplicitDeletions(t *testing.T) {
	s := open(t, wiki.Options{}, wikitools.Options{Wiki: "research", Groups: wikitools.Groups})
	for _, edit := range []string{
		`{"replace_text":{"old":"Acme"}}`, `{"replace_text":{"old":"Acme","new":null}}`,
		`{"replace_section":{"heading":"Assets"}}`, `{"replace_section":{"heading":"Assets","content":null}}`,
	} {
		for name, args := range map[string]string{
			"wiki_edit_page": `{"page":"companies/acme","expected_revision":1,"reason":"Edit","edits":[` + edit + `]}`,
			"wiki_change":    `{"reason":"Edit","operations":[{"edit_page":{"page":"companies/acme","expected_revision":1,"edits":[` + edit + `]}}]}`,
		} {
			if _, failed := s.call(name, args); failed == nil || failed.Code != "invalid_request" {
				t.Errorf("%s %s: %+v", name, edit, failed)
			}
		}
	}
	read := func(slug string) string {
		page := s.ok("wiki_read", fmt.Sprintf(`{"page":%q}`, slug))
		id, ok := at(page, "page", "page_id").(string)
		if !ok || id == "" {
			t.Fatalf("page ID: %v", page)
		}
		return id
	}
	const request = `{"page":"companies/acme","expected_page_id":%q,"expected_revision":1,"reason":"Clear","edits":[{"replace_text":{"old":"Acme","new":""}},{"replace_section":{"heading":"Assets","content":""}},{"set_properties":null}]}`
	s.fails(wiki.CodeConflict, "wiki_edit_page", fmt.Sprintf(request, read("companies/borealis")))
	s.ok("wiki_edit_page", fmt.Sprintf(request, read("companies/acme")))
	page := s.ok("wiki_read", `{"page":"companies/acme"}`)
	if body := at(page, "page", "body").(string); strings.Contains(body, "Acme") || strings.Contains(body, "office") || !strings.Contains(body, "Founded") {
		t.Fatalf("body after deletion: %q", body)
	}
}
