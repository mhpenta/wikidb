package wiki

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func ptr[T any](value T) *T { return &value }

var acme = Content{
	Title:      "Acme",
	Summary:    "An energy company.",
	Aliases:    []string{"Acme Corp"},
	Body:       "Acme owns 40% of North Field.\n\n## Assets\n\n- North Field\n\n## History\n\nFounded in 1990.\n",
	Properties: json.RawMessage(`{"ticker": "ACM"}`),
	Tags:       []string{"energy"},
}

func TestApplyEdits(t *testing.T) {
	got, err := ApplyEdits(acme, []Edit{
		{ReplaceText: &ReplaceText{Old: "owns 40%", New: "owns 50%"}},
		{Append: &Append{Section: "assets", Text: "- South Field [@acme-10k, p. 4]"}},
		{ReplaceSection: &ReplaceSection{Heading: "History", Content: "Founded in 1989."}},
		{Append: &Append{Text: "## See also\n\n- [[companies/borealis]]"}},
		{SetTitle: ptr("  Acme Energy ")},
		{SetSummary: ptr("An offshore energy company.")},
		{SetAliases: &[]string{"Acme Corp", "ACME"}},
		{SetTags: &[]string{}},
		{SetProperties: json.RawMessage(` {"ticker": "ACME", "country": "NO"} `)},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	wantBody := "Acme owns 50% of North Field.\n\n## Assets\n\n- North Field\n- South Field [@acme-10k, p. 4]\n\n## History\n\nFounded in 1989.\n\n## See also\n\n- [[companies/borealis]]\n"
	if got.Body != wantBody {
		t.Errorf("body:\ngot  %q\nwant %q", got.Body, wantBody)
	}
	if got.Title != "Acme Energy" || got.Summary != "An offshore energy company." || strings.Join(got.Aliases, ",") != "Acme Corp,ACME" ||
		got.Tags == nil || len(got.Tags) != 0 || string(got.Properties) != `{"ticker": "ACME", "country": "NO"}` {
		t.Errorf("fields: %+v", got)
	}
	// The content passed in is untouched.
	if acme.Title != "Acme" || len(acme.Aliases) != 1 || len(acme.Tags) != 1 || !strings.Contains(acme.Body, "40%") {
		t.Errorf("the original was changed: %+v", acme)
	}

	// Each edit sees the result of the one before.
	got, err = ApplyEdits(acme, []Edit{
		{SetBody: ptr("## New\n\none\n")},
		{Append: &Append{Section: "New", Text: "two"}},
		{ReplaceText: &ReplaceText{Old: "one\n\ntwo", New: "three"}},
	}, nil)
	if err != nil || got.Body != "## New\n\nthree\n" {
		t.Errorf("chained edits: %q, %v", got.Body, err)
	}

	cleared, err := ApplyEdits(acme, []Edit{{SetProperties: json.RawMessage(`null`)}}, nil)
	if err != nil || cleared.Properties != nil {
		t.Errorf("clearing properties: %s, %v", cleared.Properties, err)
	}
}

func TestApplyEditsRevert(t *testing.T) {
	old := Content{Title: "Acme Oil", Body: "The first version.\n"}
	load := func(revision int) (Content, error) {
		if revision != 3 {
			return Content{}, &Error{Code: CodeNotFound, Message: "revision 9 was not found"}
		}
		return old, nil
	}
	got, err := ApplyEdits(acme, []Edit{{RevertTo: ptr(3)}, {Append: &Append{Text: "Restored."}}}, load)
	if err != nil || got.Title != "Acme Oil" || got.Body != "The first version.\n\nRestored.\n" || got.Aliases != nil || got.Properties != nil {
		t.Errorf("revert then append: %+v, %v", got, err)
	}
	if _, err := ApplyEdits(acme, []Edit{{RevertTo: ptr(9)}}, load); !HasCode(err, CodeNotFound) {
		t.Errorf("a revision that does not exist: %v", err)
	}
	if _, err := ApplyEdits(acme, []Edit{{RevertTo: ptr(0)}}, load); !HasCode(err, CodeValidationFailed) {
		t.Errorf("revision zero: %v", err)
	}
	if _, err := ApplyEdits(acme, []Edit{{RevertTo: ptr(3)}}, nil); !HasCode(err, CodeValidationFailed) {
		t.Errorf("no loader: %v", err)
	}
	// Reverting to what the page already says is not a change.
	if _, err := ApplyEdits(old, []Edit{{RevertTo: ptr(3)}}, load); !HasCode(err, CodeValidationFailed) {
		t.Errorf("reverting to the same content: %v", err)
	}
}

func TestApplyEditsErrors(t *testing.T) {
	twice := Content{Title: "T", Body: "## Notes\n\nNorth Field.\n\n## Assets\n\n### Notes\n\nNorth Field.\n"}
	cases := []struct {
		name    string
		content Content
		edits   []Edit
		code    Code
		check   func(*Error) bool
	}{
		{"old text that is not there", acme, []Edit{{ReplaceText: &ReplaceText{Old: "owns 45%", New: "x"}}}, CodeTextNotFound,
			func(e *Error) bool { return e.Details["whitespace_differs"] == false && e.Details["edit"] == 0 }},
		{"old text with the wrong spacing", acme, []Edit{{SetTitle: ptr("X")}, {ReplaceText: &ReplaceText{Old: "Acme  owns 40%", New: "x"}}}, CodeTextNotFound,
			func(e *Error) bool {
				return e.Details["whitespace_differs"] == true && e.Details["edit"] == 1 && strings.Contains(e.Message, "edit 1")
			}},
		{"old text that appears twice", twice, []Edit{{ReplaceText: &ReplaceText{Old: "North Field.", New: "x"}}}, CodeAmbiguousText,
			func(e *Error) bool {
				matches := e.Details["matches"].([]map[string]any)
				return e.Details["count"] == 2 && len(matches) == 2 && matches[0]["line"] == 3 && matches[1]["context"] == "North Field."
			}},
		{"a heading the page lacks", acme, []Edit{{Append: &Append{Section: "Liabilities", Text: "x"}}}, CodeSectionNotFound,
			func(e *Error) bool { return strings.Join(e.Details["sections"].([]string), ",") == "Assets,History" }},
		{"a heading on a page with none", Content{Title: "T", Body: "Text."}, []Edit{{ReplaceSection: &ReplaceSection{Heading: "Assets", Content: "x"}}}, CodeSectionNotFound,
			func(e *Error) bool { return e.Details["sections"] != nil && len(e.Details["sections"].([]string)) == 0 }},
		{"a heading that appears twice", twice, []Edit{{ReplaceSection: &ReplaceSection{Heading: "Notes", Content: "x"}}}, CodeAmbiguousText,
			func(e *Error) bool {
				matches := e.Details["matches"].([]map[string]any)
				return len(matches) == 2 && matches[0]["heading"] == "## Notes" && matches[1]["heading"] == "### Notes" && matches[1]["line"] == 7
			}},
		{"no edits", acme, nil, CodeValidationFailed, nil},
		{"an empty edit", acme, []Edit{{}}, CodeValidationFailed, nil},
		{"two edits in one", acme, []Edit{{SetTitle: ptr("A"), SetBody: ptr("b")}}, CodeValidationFailed, nil},
		{"no old text", acme, []Edit{{ReplaceText: &ReplaceText{New: "x"}}}, CodeValidationFailed, nil},
		{"the same old and new text", acme, []Edit{{ReplaceText: &ReplaceText{Old: "Acme", New: "Acme"}}}, CodeValidationFailed, nil},
		{"no heading", acme, []Edit{{ReplaceSection: &ReplaceSection{Content: "x"}}}, CodeValidationFailed, nil},
		{"nothing to append", acme, []Edit{{Append: &Append{Text: " \n"}}}, CodeValidationFailed, nil},
		{"an empty title", acme, []Edit{{SetTitle: ptr("  ")}}, CodeValidationFailed, nil},
		{"properties that are a list", acme, []Edit{{SetProperties: json.RawMessage(`[1]`)}}, CodeValidationFailed, nil},
		{"properties that are not JSON", acme, []Edit{{SetProperties: json.RawMessage(`{"a":`)}}, CodeValidationFailed, nil},
		{"the same title", acme, []Edit{{SetTitle: ptr("Acme")}}, CodeValidationFailed, nil},
		{"the same properties, spaced differently", acme, []Edit{{SetProperties: json.RawMessage(`{"ticker":"ACM"}`)}}, CodeValidationFailed, nil},
		{"a change and its undoing", acme, []Edit{{SetTitle: ptr("X")}, {SetTitle: ptr("Acme")}}, CodeValidationFailed, nil},
	}
	for _, test := range cases {
		_, err := ApplyEdits(test.content, test.edits, nil)
		var coded *Error
		if !errors.As(err, &coded) || coded.Code != test.code {
			t.Errorf("%s: got %v, want %s", test.name, err, test.code)
			continue
		}
		if test.check != nil && !test.check(coded) {
			t.Errorf("%s: the error does not carry what an agent needs: %s %+v", test.name, coded.Message, coded.Details)
		}
		// Whatever the error carries must survive being sent to an agent.
		if _, err := json.Marshal(coded); err != nil {
			t.Errorf("%s: the error cannot be encoded: %v", test.name, err)
		}
	}
}
