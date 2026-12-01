package tools

import (
	"encoding/json"
	"errors"
)

// ToolResult is the outcome of a tool execution.
type ToolResult struct {
	Name string `json:"name,omitempty"`

	// Output is the result of a successful call.
	Output any `json:"output,omitempty"`

	// Error describes a failed call. It is kept apart from Output so the two
	// cannot be confused.
	Error *string `json:"error,omitempty"`
}

// CodedError is an error a caller can act on. Its JSON form is returned to the
// caller as is, so it must hold nothing private.
type CodedError interface {
	error
	ErrorCode() string
}

type inputError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *inputError) Error() string     { return e.Message }
func (e *inputError) ErrorCode() string { return e.Code }

// NewErrorResult turns an error into a result. A CodedError is returned in full.
// Anything else is logged by the caller and replaced by a generic message, so
// internal details do not reach an agent.
func NewErrorResult(err error) (result *ToolResult, internal bool) {
	var coded CodedError
	if !errors.As(err, &coded) {
		coded, internal = &inputError{Code: "internal_error", Message: "the tool failed unexpectedly"}, true
	}
	encoded, marshalErr := json.Marshal(coded)
	if marshalErr != nil {
		encoded = []byte(`{"code":"internal_error","message":"the tool failed unexpectedly"}`)
		internal = true
	}
	text := string(encoded)
	return &ToolResult{Error: &text}, internal
}
