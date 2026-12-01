package wiki

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

const (
	// MaxSchemaBytes limits the JSON Schema of a page kind or a relation type.
	MaxSchemaBytes = 64 << 10
	// MaxPropertiesBytes limits the properties of a page or a relation.
	MaxPropertiesBytes = 64 << 10
	// maxProblems keeps a validation error small enough for an agent to read.
	maxProblems = 20
	schemaURL   = "wikidb:///schema.json"
)

// Problem is one reason properties do not match their schema.
type Problem struct {
	// Path points at the value that is wrong, such as "/ticker". It is empty for
	// the properties object itself.
	Path    string `json:"path"`
	Message string `json:"message"`
}

// schemas compiles each schema once. A compiled schema is kept under its own
// text, so a kind that is redefined never reads a stale one.
type schemas struct {
	compiled sync.Map // string to *jsonschema.Schema
}

// check returns what is wrong with a properties object. No schema means nothing
// can be wrong, and no properties are checked as an empty object, so a schema's
// required fields still apply.
func (s *schemas) check(definition, properties json.RawMessage) ([]Problem, error) {
	if len(bytes.TrimSpace(definition)) == 0 {
		return nil, nil
	}
	var compiled *jsonschema.Schema
	if cached, ok := s.compiled.Load(string(definition)); ok {
		compiled = cached.(*jsonschema.Schema)
	} else {
		var err error
		if compiled, err = compileSchema(definition); err != nil {
			return nil, fmt.Errorf("compile stored schema: %w", err)
		}
		s.compiled.Store(string(definition), compiled)
	}
	if len(properties) == 0 {
		properties = json.RawMessage("{}")
	}
	instance, err := jsonschema.UnmarshalJSON(bytes.NewReader(properties))
	if err != nil {
		return []Problem{{Message: "is not valid JSON"}}, nil
	}
	err = compiled.Validate(instance)
	if err == nil {
		return nil, nil
	}
	var validation *jsonschema.ValidationError
	if !errors.As(err, &validation) {
		return []Problem{{Message: err.Error()}}, nil
	}
	var problems []Problem
	for _, unit := range validation.BasicOutput().Errors {
		if unit.Error == nil {
			continue
		}
		if len(problems) == maxProblems {
			break
		}
		problems = append(problems, Problem{Path: unit.InstanceLocation, Message: unit.Error.String()})
	}
	if len(problems) == 0 {
		problems = []Problem{{Message: err.Error()}}
	}
	return problems, nil
}

func compileSchema(definition []byte) (*jsonschema.Schema, error) {
	document, err := jsonschema.UnmarshalJSON(bytes.NewReader(definition))
	if err != nil {
		return nil, err
	}
	compiler := jsonschema.NewCompiler()
	compiler.DefaultDraft(jsonschema.Draft2020)
	// A schema may come from an agent, so a $ref must not read files or call out.
	compiler.UseLoader(noLoader{})
	if err := compiler.AddResource(schemaURL, document); err != nil {
		return nil, err
	}
	return compiler.Compile(schemaURL)
}

type noLoader struct{}

func (noLoader) Load(url string) (any, error) {
	return nil, fmt.Errorf("a schema cannot refer to %q: only references within the schema are allowed", url)
}

// cleanSchema checks a JSON Schema a caller supplied and returns it in canonical
// form. No schema comes back as nil.
func cleanSchema(what string, definition json.RawMessage) (json.RawMessage, error) {
	canonical, err := cleanObject(what, definition, MaxSchemaBytes)
	if err != nil || canonical == nil {
		return nil, err
	}
	if _, err := compileSchema(canonical); err != nil {
		return nil, invalid("%s is not a JSON Schema that can be used: %v", what, err)
	}
	return canonical, nil
}

// cleanObject checks that raw JSON is one object, and returns it with sorted
// keys and no extra space, so equal objects are equal bytes. Nothing, null and
// an empty object all come back as nil.
func cleanObject(what string, raw json.RawMessage, maxBytes int) (json.RawMessage, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	if !utf8.Valid(raw) {
		return nil, invalid("%s holds bytes that are not text", what)
	}
	if len(raw) > maxBytes {
		return nil, &Error{
			Code:    CodeLimitExceeded,
			Message: fmt.Sprintf("%s is %d bytes, and the limit is %d", what, len(raw), maxBytes),
			Details: map[string]any{"size": len(raw), "limit": maxBytes},
		}
	}
	value, err := decodeExact(raw)
	if err != nil {
		return nil, invalid("%s is not valid JSON", what)
	}
	object, ok := value.(map[string]any)
	if !ok {
		return nil, invalid("%s must be a JSON object", what)
	}
	if len(object) == 0 {
		return nil, nil
	}
	if hasNullByte(object) {
		return nil, invalid("%s holds bytes that are not text", what)
	}
	return encodeCanonical(object)
}

func hasNullByte(value any) bool {
	switch node := value.(type) {
	case string:
		return strings.ContainsRune(node, 0)
	case map[string]any:
		for key, item := range node {
			if strings.ContainsRune(key, 0) || hasNullByte(item) {
				return true
			}
		}
	case []any:
		for _, item := range node {
			if hasNullByte(item) {
				return true
			}
		}
	}
	return false
}

// canonical gives equal JSON equal bytes, whatever its spacing and the order of
// its keys. Nothing, null and an empty object all come back as nil. Text that is
// not JSON comes back as it was.
func canonical(raw json.RawMessage) []byte {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	value, err := decodeExact(raw)
	if err != nil {
		return raw
	}
	if object, ok := value.(map[string]any); value == nil || (ok && len(object) == 0) {
		return nil
	}
	encoded, err := encodeCanonical(value)
	if err != nil {
		return raw
	}
	return encoded
}

// decodeExact reads one JSON value and keeps every number's exact digits.
func decodeExact(raw []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, errors.New("more than one JSON value")
	}
	return value, nil
}

// encodeCanonical writes a decoded value with sorted keys and no extra space.
func encodeCanonical(value any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buffer.Bytes(), "\n"), nil
}
