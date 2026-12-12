package wiki_test

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/mhpenta/wikidb/wiki"
)

func TestEditIdentitySurvivesMovesAndReuse(t *testing.T) {
	f := setup(t, wiki.Options{})
	old := f.read(wiki.ReadRequest{Page: "companies/acme"})
	if old.PageID.IsZero() || old.RequiresPageID {
		t.Fatalf("unexpected identity: %+v", old)
	}
	f.apply(`{"reason":"Move","operations":[{"move_page":{"page":"companies/acme","new_slug":"original"}}]}`)
	alias := f.read(wiki.ReadRequest{Page: "companies/acme"})
	if alias.PageID != old.PageID || alias.RequiresPageID {
		t.Fatalf("redirect: %+v", alias)
	}
	edit := func(guard string) string {
		return fmt.Sprintf(`{"edit_page":{"page":"companies/acme",%s"expected_revision":1,"edits":[{"set_summary":"Confirmed"}]}}`, guard)
	}
	request := func(guard string) string {
		return `{"reason":"Update","operations":[` + edit(guard) + `]}`
	}
	const move = `{"move_page":{"page":"companies/borealis","new_slug":"companies/acme"}}`
	f.refuse(wiki.CodeConflict, `{"reason":"Move and edit","operations":[`+move+`,`+edit("")+`]}`)
	f.apply(`{"reason":"Reuse","operations":[` + move + `]}`)
	current := f.read(wiki.ReadRequest{Page: "companies/acme"})
	if current.PageID == old.PageID || !current.RequiresPageID {
		t.Fatalf("missing guard: %+v", current)
	}
	f.apply(`{"reason":"Move replacement again","operations":[{"move_page":{"page":"companies/acme","new_slug":"replacement"}}]}`)
	seq := f.seq()
	f.refuse(wiki.CodeConflict, request(""))
	f.refuse(wiki.CodeConflict, request(fmt.Sprintf(`"expected_page_id":"%s",`, old.PageID)))
	if f.seq() != seq || f.page("replacement").Revision != 1 {
		t.Fatal("stale edit committed")
	}
	f.apply(request(fmt.Sprintf(`"expected_page_id":"%s",`, current.PageID)))
	if f.content("replacement").Summary != "Confirmed" {
		t.Fatal("confirmed edit was lost")
	}
}

func TestEditRacingSlugReassignment(t *testing.T) {
	f := setup(t, wiki.Options{})
	slow := f.serve(&racing{Store: f.db, before: func() {
		f.apply(`{"reason":"Move","operations":[{"move_page":{"page":"companies/acme","new_slug":"original"}}]}`)
		f.apply(`{"reason":"New owner","operations":[{"create_page":{"slug":"companies/acme","kind":"asset","title":"Replacement"}}]}`)
	}}, wiki.Options{})
	_, err := slow.Apply(f.ctx, research, change(t, `{"reason":"Update","operations":[{"edit_page":{"page":"companies/acme","expected_revision":1,"edits":[{"set_summary":"Late"}]}}]}`))
	wantCode(t, err, wiki.CodeConflict)
	if f.page("original").Revision != 1 || f.page("companies/acme").Revision != 1 {
		t.Fatal("racing edit wrote a revision")
	}
}

func TestWriteOnlyCannotPreviewConflictOrReplay(t *testing.T) {
	f := setup(t, wiki.Options{})
	writer := f.serve(f.db, wiki.Options{Authorizer: wiki.AuthorizerFunc(func(_ context.Context, _ wiki.Principal, _ wiki.Wiki, p wiki.Permission) error {
		if p == wiki.PermissionWrite {
			return nil
		}
		return &wiki.Error{Code: wiki.CodeForbidden, Message: "read denied"}
	})})
	const payload = `{"reason":"Change","idempotency_key":"guard","operations":[{"edit_page":{"page":"companies/acme","expected_revision":1,"edits":[{"set_body":"Confidential"}]}}]}`
	check := func(req wiki.Change) {
		t.Helper()
		before := f.seq()
		result, err := writer.Apply(f.ctx, research, req)
		denied := wantCode(t, err, wiki.CodeForbidden)
		if len(denied.Details) != 0 || !reflect.DeepEqual(result, wiki.ChangeResult{}) || f.seq() != before {
			t.Fatalf("write-only result: %+v, %+v", result, denied)
		}
	}
	req := change(t, payload)
	req.DryRun = true
	check(req)
	req.DryRun = false
	check(req)
	f.apply(payload)
	check(req)
	req.IdempotencyKey = ""
	check(req)
}

func TestVocabularyChangeRollsBackPreparedChange(t *testing.T) {
	for _, tc := range []struct{ name, operation string }{
		{"create", `{"create_page":{"slug":"new","title":"New","kind":"company"}}`},
		{"edit", `{"edit_page":{"page":"companies/acme","expected_revision":1,"edits":[{"set_properties":{"ticker":"A"}}]}}`},
		{"relation", `{"add_relation":{"type":"mentions","from":"companies/acme","to":"companies/borealis"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t, wiki.Options{})
			before := f.seq()
			hooks := 0
			slow := f.serve(&racing{Store: f.db, before: func() {
				var err error
				if tc.name == "relation" {
					err = f.service.DefineRelationType(f.ctx, research, wiki.RelationType{Name: "mentions", FromKinds: []string{"asset"}})
				} else {
					err = f.service.DefinePageKind(f.ctx, research, wiki.PageKind{Name: "company", PropertiesSchema: json.RawMessage(`{"required":["country"]}`)})
				}
				if err != nil {
					t.Fatal(err)
				}
			}}, wiki.Options{AfterCommit: func(context.Context, wiki.WikiID, int64) error { hooks++; return nil }})
			payload := `{"reason":"Change","operations":[` + tc.operation + `]}`
			_, err := slow.Apply(f.ctx, research, change(t, payload))
			wantCode(t, err, wiki.CodeConflict)
			if f.seq() != before || hooks != 0 {
				t.Fatalf("advanced feed or ran hook: %d %d", f.seq(), hooks)
			}
			f.refuse(wiki.CodeValidationFailed, payload)
		})
	}
}

func TestPropertiesLimitAppliesOnlyToInput(t *testing.T) {
	f := setup(t, wiki.Options{})
	// Compact JSON fits. JSONB prints a space after each comma on retrieval.
	raw := `{"values":[` + strings.Repeat("0,", 23999) + `0]}`
	f.apply(`{"reason":"Create","operations":[{"create_page":{"slug":"data","kind":"asset","title":"Data","properties":` + raw + `}}]}`)
	f.apply(`{"reason":"Summarize","operations":[{"edit_page":{"page":"data","expected_revision":1,"edits":[{"set_summary":"Summary"}]}}]}`)
	f.apply(`{"reason":"Clear","operations":[{"edit_page":{"page":"data","expected_revision":2,"edits":[{"set_properties":null}]}}]}`)
	if len(f.content("data").Properties) != 0 {
		t.Fatal("null did not clear properties")
	}
	f.apply(`{"reason":"Revert","operations":[{"edit_page":{"page":"data","expected_revision":3,"edits":[{"set_properties":{"x":1}},{"revert_to":2}]}}]}`)
	if c := f.content("data"); c.Summary != "Summary" || !sameJSON(c.Properties, raw) {
		t.Fatal("stored properties changed")
	}
	large := `{"x":"` + strings.Repeat("a", wiki.MaxPropertiesBytes) + `"}`
	f.refuse(wiki.CodeLimitExceeded, `{"reason":"Oversized","operations":[{"create_page":{"slug":"big","kind":"asset","title":"Big","properties":`+large+`}}]}`)
	f.refuse(wiki.CodeLimitExceeded, `{"reason":"Oversized","operations":[{"edit_page":{"page":"data","expected_revision":4,"edits":[{"revert_to":1},{"set_properties":`+large+`} ]}}]}`)
}

func TestFinalNewlinePreviewAndHistory(t *testing.T) {
	f := setup(t, wiki.Options{})
	for i, body := range []string{"Borealis is a partner of [[companies/acme]].", "Borealis is a partner of [[companies/acme]].\n"} {
		op := wiki.EditPage{Page: "companies/borealis", ExpectedRevision: i + 1, Edits: []wiki.Edit{{SetBody: &body}}}
		req := wiki.Change{Reason: "Change final newline", DryRun: true, Operations: []wiki.Operation{{EditPage: &op}}}
		dry, err := f.service.Apply(f.ctx, research, req)
		if err != nil {
			t.Fatal(err)
		}
		req.DryRun = false
		if _, err := f.service.Apply(f.ctx, research, req); err != nil {
			t.Fatal(err)
		}
		diff, err := f.service.Diff(f.ctx, research, op.Page, i+1, i+2)
		if err != nil {
			t.Fatal(err)
		}
		marker := "\\ No newline at end of file\n"
		if dry.Preview.Pages[0].BodyDiff != diff.BodyDiff || strings.Count(diff.BodyDiff, marker) != 1 || strings.HasSuffix(diff.BodyDiff, marker) != (i == 0) {
			t.Fatalf("preview/history mismatch at %d: %q %q", i, dry.Preview.Pages[0].BodyDiff, diff.BodyDiff)
		}
	}
}
