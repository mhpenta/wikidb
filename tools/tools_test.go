package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

type codedError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *codedError) Error() string     { return e.Message }
func (e *codedError) ErrorCode() string { return e.Code }

type input struct {
	Name  string `json:"name"`
	Value any    `json:"value,omitempty"`
}

func newTestTool(handler func(context.Context, input) (string, error)) Tool {
	return NewTool("test", "A test tool.", nil, handler)
}

func execute(t *testing.T, tool Tool, arguments string) *ToolResult {
	t.Helper()
	result, err := tool.Execute(context.Background(), ToolCallRequest{Arguments: json.RawMessage(arguments)})
	if err != nil {
		t.Fatalf("Execute returned an error instead of a result: %v", err)
	}
	return result
}

func TestArgumentsAreStrict(t *testing.T) {
	calls := 0
	tool := newTestTool(func(context.Context, input) (string, error) {
		calls++
		return "ok", nil
	})
	for name, arguments := range map[string]string{
		"misspelled field": `{"nmae":"x"}`,
		"text around json": `Sure! Here it is: {"name":"x"} Hope that helps.`,
		"two values":       `{"name":"x"}{"name":"y"}`,
		"truncated":        `{"name":"x"`,
		"code fence":       "```json\n{\"name\":\"x\"}\n```",
	} {
		result := execute(t, tool, arguments)
		if result.Name != "test" || result.Error == nil || !strings.Contains(*result.Error, "invalid_request") {
			t.Errorf("%s: %+v", name, result)
		}
	}
	if calls != 0 {
		t.Fatalf("handler ran %d times on bad input", calls)
	}
	if result := execute(t, tool, `{"name":"x"}`); result.Error != nil || result.Output != "ok" {
		t.Fatalf("good input: %+v", result)
	}
	if result := execute(t, tool, ``); result.Error != nil {
		t.Fatalf("no arguments: %+v", result)
	}
}

func TestNumbersStayExact(t *testing.T) {
	var got any
	tool := newTestTool(func(_ context.Context, in input) (string, error) {
		got = in.Value
		return "", nil
	})
	execute(t, tool, `{"value":12345678901234567.89}`)
	if number, ok := got.(json.Number); !ok || number.String() != "12345678901234567.89" {
		t.Fatalf("got %#v", got)
	}
}

func TestErrorsAreCodedOrHidden(t *testing.T) {
	coded := newTestTool(func(context.Context, input) (string, error) {
		return "", &codedError{Code: "revision_conflict", Message: "changed"}
	})
	result := execute(t, coded, `{}`)
	if result.Name != "test" || result.Error == nil || !strings.Contains(*result.Error, "revision_conflict") {
		t.Fatalf("coded: %+v", result)
	}
	internal := newTestTool(func(context.Context, input) (string, error) {
		return "", errors.New("pq: password authentication failed for user admin")
	})
	result = execute(t, internal, `{}`)
	if result.Name != "test" || result.Error == nil || strings.Contains(*result.Error, "password") || !strings.Contains(*result.Error, "internal_error") {
		t.Fatalf("internal details reached the caller: %+v", result)
	}
}

func TestValidate(t *testing.T) {
	if err := Validate(newTestTool(nil)); err != nil {
		t.Fatal(err)
	}
	if err := Validate(NewTool("bad name!", "d", nil, func(context.Context, input) (string, error) { return "", nil })); err == nil {
		t.Error("bad name accepted")
	}
	if err := Validate(NewTool("n", "", nil, func(context.Context, input) (string, error) { return "", nil })); err == nil {
		t.Error("empty description accepted")
	}
}
