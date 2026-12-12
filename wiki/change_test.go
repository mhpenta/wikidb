package wiki

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// jointVenture is a worked multi-operation change covering sources, pages,
// relations and edits. Decoding it strictly checks the JSON wire format.
const jointVenture = `{
  "reason": "Record the North Field JV and pipeline lease from Acme's 2025 10-K",
  "operations": [
    {"put_source": {"key": "acme-10k-2025", "title": "Acme 2025 Form 10-K", "uri": "https://example.com/10k"}},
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
    {"edit_page": {"page": "companies/acme", "expected_revision": 12, "edits": [
      {"append": {"section": "Assets", "text": "- 50% of [[assets/north-field]], with [[companies/borealis]] [@acme-10k-2025, p. 34]"}}]}}
  ]
}`

func decodeStrict(t *testing.T, text string) Change {
	t.Helper()
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.DisallowUnknownFields()
	var change Change
	if err := decoder.Decode(&change); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return change
}

func TestJointVentureDecodesAndValidates(t *testing.T) {
	change := decodeStrict(t, jointVenture)
	if err := change.Validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}
	var kinds []string
	for _, operation := range change.Operations {
		kinds = append(kinds, operation.Kind())
	}
	want := "put_source create_page create_page add_relation add_relation add_relation add_relation add_relation edit_page"
	if got := strings.Join(kinds, " "); got != want {
		t.Errorf("operation kinds = %s, want %s", got, want)
	}
	if page := change.Operations[1].CreatePage; page.Title != "North Field" || page.Slug != "assets/north-field" {
		t.Errorf("create_page did not decode its flattened content: %+v", page)
	}
	if source := change.Operations[0].PutSource; source.Key != "acme-10k-2025" {
		t.Errorf("put_source did not decode its flattened source: %+v", source)
	}
}

func TestChangeRoundTripsThroughJSON(t *testing.T) {
	change := decodeStrict(t, jointVenture)
	encoded, err := json.Marshal(change)
	if err != nil {
		t.Fatal(err)
	}
	again, err := json.Marshal(decodeStrict(t, string(encoded)))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(encoded, again) {
		t.Errorf("round trip changed the change:\n%s\n%s", encoded, again)
	}
}

func TestValidateRejectsMalformedChanges(t *testing.T) {
	title, body := "T", "B"
	edit := func(edits ...Edit) Operation {
		return Operation{EditPage: &EditPage{Page: "a", ExpectedRevision: 1, Edits: edits}}
	}
	id, err := NewID[RelationID]()
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name   string
		change Change
		want   string
	}{
		{"no reason", Change{Operations: []Operation{{ArchivePage: &ArchivePage{Page: "a"}}}}, "needs a reason"},
		{"no operations", Change{Reason: "r"}, "at least one operation"},
		{"empty operation", Change{Reason: "r", Operations: []Operation{{}}}, "operation 0 is empty"},
		{"two operations in one", Change{Reason: "r", Operations: []Operation{{
			ArchivePage: &ArchivePage{Page: "a"}, MovePage: &MovePage{Page: "a", NewSlug: "b"},
		}}}, "sets move_page, archive_page"},
		{"edit without a base", Change{Reason: "r", Operations: []Operation{
			{EditPage: &EditPage{Page: "a", Edits: []Edit{{SetTitle: &title}}}},
		}}, "expected_revision"},
		{"edit with no edits", Change{Reason: "r", Operations: []Operation{edit()}}, "at least one edit"},
		{"two edits in one", Change{Reason: "r", Operations: []Operation{
			edit(Edit{SetTitle: &title, SetBody: &body}),
		}}, "edit 0 sets set_body, set_title"},
		{"bad date", Change{Reason: "r", Operations: []Operation{
			{AddRelation: &AddRelation{Type: "owns", From: "a", To: "b", ValidFrom: "2019-02-30"}},
		}}, "YYYY-MM-DD"},
		{"end names nothing", Change{Reason: "r", Operations: []Operation{{EndRelation: &EndRelation{}}}}, "by id, or by type"},
		{"end names both ways", Change{Reason: "r", Operations: []Operation{
			{EndRelation: &EndRelation{ID: id, Type: "owns", From: "a", To: "b"}},
		}}, "by id, or by type"},
		{"end mixes id and type", Change{Reason: "r", Operations: []Operation{
			{EndRelation: &EndRelation{ID: id, Type: "owns"}},
		}}, "by id, or by type"},
		{"end mixes id and endpoints", Change{Reason: "r", Operations: []Operation{
			{EndRelation: &EndRelation{ID: id, From: "a", To: "b"}},
		}}, "by id, or by type"},
		{"end with incomplete endpoints", Change{Reason: "r", Operations: []Operation{
			{EndRelation: &EndRelation{Type: "owns", From: "a"}},
		}}, "by id, or by type"},
		{"retract with a date", Change{Reason: "r", Operations: []Operation{
			{EndRelation: &EndRelation{ID: id, Retracted: true, ValidTo: "2024-01-01"}},
		}}, "cannot both retract"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			err := test.change.Validate()
			if !HasCode(err, CodeValidationFailed) {
				t.Fatalf("got %v, want validation_failed", err)
			}
			if !strings.Contains(err.Error(), test.want) {
				t.Errorf("got %q, want it to mention %q", err, test.want)
			}
		})
	}
}

func TestSetAliasesCanClear(t *testing.T) {
	var edit Edit
	if err := json.Unmarshal([]byte(`{"set_aliases": []}`), &edit); err != nil {
		t.Fatal(err)
	}
	if edit.SetAliases == nil || len(*edit.SetAliases) != 0 {
		t.Fatalf("an empty list must decode as set and empty, got %v", edit.SetAliases)
	}
	if err := exactlyOne(edit, "edit", 0); err != nil {
		t.Errorf("clearing aliases is one edit: %v", err)
	}
}

func TestPrincipalFromFailsClosed(t *testing.T) {
	if _, err := PrincipalFrom(context.Background()); !HasCode(err, CodeUnauthenticated) {
		t.Errorf("no caller: got %v, want unauthenticated", err)
	}
	if _, err := PrincipalFrom(WithPrincipal(context.Background(), Principal{Agent: "a"})); !HasCode(err, CodeUnauthenticated) {
		t.Errorf("caller with no actor: got %v, want unauthenticated", err)
	}
	got, err := PrincipalFrom(WithPrincipal(context.Background(), Principal{Actor: "marc", Agent: "claude"}))
	if err != nil || got.Actor != "marc" || got.Agent != "claude" {
		t.Errorf("got %+v, %v", got, err)
	}
}

func TestUnionSetFieldsCoversEveryField(t *testing.T) {
	check := func(t *testing.T, typ reflect.Type) {
		t.Helper()
		for i := range typ.NumField() {
			field := typ.Field(i)
			name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
			value := reflect.New(typ).Elem()
			switch field.Type.Kind() {
			case reflect.Pointer:
				value.Field(i).Set(reflect.New(field.Type.Elem()))
			case reflect.Slice:
				value.Field(i).Set(reflect.MakeSlice(field.Type, 0, 0))
			default:
				t.Fatalf("%s.%s has unexpected non-nilable kind %s", typ.Name(), field.Name, field.Type.Kind())
			}
			got := value.Interface().(unionFields).setFields()
			if !slices.Equal(got, []string{name}) {
				t.Errorf("%s.%s: setFields() = %v, want [%s]", typ.Name(), field.Name, got, name)
			}
		}
	}
	check(t, reflect.TypeFor[Operation]())
	check(t, reflect.TypeFor[Edit]())
}

func TestReplacementRequiresExplicitString(t *testing.T) {
	for _, input := range []string{
		`{"replace_text":{"old":"x"}}`, `{"replace_text":{"old":"x","new":null}}`,
		`{"replace_text":{"old":"x","new":"","typo":true}}`,
		`{"replace_section":{"heading":"Notes"}}`, `{"replace_section":{"heading":"Notes","content":null}}`,
		`{"replace_section":{"heading":"Notes","content":"","typo":true}}`,
	} {
		var edit Edit
		if err := json.Unmarshal([]byte(input), &edit); err == nil {
			t.Errorf("accepted %s", input)
		}
	}
	var edits []Edit
	if err := json.Unmarshal([]byte(`[{"replace_text":{"old":"x","new":""}},{"replace_section":{"heading":"Notes","content":""}},{"set_properties":null}]`), &edits); err != nil {
		t.Fatal(err)
	}
	got, err := ApplyEdits(Content{Body: "x\n## Notes\nitem\n", Properties: json.RawMessage(`{"x":1}`)}, edits, nil)
	if err != nil || strings.TrimSpace(got.Body) != "## Notes" || len(got.Properties) != 0 {
		t.Fatalf("explicit deletion: %+v, %v", got, err)
	}
}
