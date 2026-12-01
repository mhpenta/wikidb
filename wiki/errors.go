package wiki

import (
	"errors"
	"fmt"
)

// Code is a stable error identity that an agent or caller can act on.
type Code string

const (
	CodeNotFound Code = "not_found"
	// CodeConflict is an edit based on a revision that is no longer current, or a
	// relation that was ended by someone else. Details name the current state.
	CodeConflict Code = "conflict"
	// CodeAlreadyExists is a slug or external ID that another page holds.
	CodeAlreadyExists Code = "already_exists"
	// CodePossibleDuplicate is a new page whose title or alias matches an existing
	// page. Details name that page.
	CodePossibleDuplicate Code = "possible_duplicate"
	// CodeAmbiguousText is an edit that could mean more than one place: a
	// replace_text whose old text appears more than once, or a heading that more
	// than one section has. Details list the places.
	CodeAmbiguousText Code = "ambiguous_text"
	// CodeTextNotFound is a replace_text whose old text is not in the page body.
	CodeTextNotFound Code = "text_not_found"
	// CodeSectionNotFound is an edit that names a heading the page does not have.
	// Details list the headings it does have.
	CodeSectionNotFound  Code = "section_not_found"
	CodeValidationFailed Code = "validation_failed"
	CodeUnknownSource    Code = "unknown_source"
	// CodeSourceMismatch is a put_source or a put_passage that would make a key
	// name something else: another document, other evidence, or a passage where
	// it names a source. Details name the fields and the stored values.
	CodeSourceMismatch      Code = "source_mismatch"
	CodeIdempotencyMismatch Code = "idempotency_mismatch"
	CodeForbidden           Code = "forbidden"
	CodeUnauthenticated     Code = "unauthenticated"
	CodeLimitExceeded       Code = "limit_exceeded"
)

// Error is a failure with a stable code and the details needed to recover, such
// as the current revision after a conflict. Its JSON form is returned to agents
// as is, so it must hold nothing private.
type Error struct {
	Code    Code           `json:"code"`
	Message string         `json:"message"`
	Details map[string]any `json:"details,omitempty"`
}

func (e *Error) Error() string { return string(e.Code) + ": " + e.Message }

// ErrorCode lets a tool layer report the code without depending on this package.
// It satisfies tools.CodedError.
func (e *Error) ErrorCode() string { return string(e.Code) }

// Is makes errors.Is match on code, so callers can test against a bare
// &Error{Code: ...} without comparing messages.
func (e *Error) Is(target error) bool {
	var other *Error
	return errors.As(target, &other) && other.Code == e.Code
}

// HasCode reports whether err is or wraps an Error with the given code.
func HasCode(err error, code Code) bool {
	return errors.Is(err, &Error{Code: code})
}

func invalid(format string, args ...any) error {
	return &Error{Code: CodeValidationFailed, Message: fmt.Sprintf(format, args...)}
}
