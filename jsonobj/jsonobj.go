// Package jsonobj is a small helper over github.com/google/jsonschema-go for tool
// schemas, plus strict decoding of JSON that will become permanent records.
package jsonobj

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"

	"github.com/google/jsonschema-go/jsonschema"
)

// Overrides replace the generated schema for specific types. Use them for types
// the generator cannot express, such as recursive ones.
type Overrides = map[reflect.Type]*jsonschema.Schema

// SchemaFor infers a schema that callers can refine and reuse as a type override.
func SchemaFor(t reflect.Type, overrides Overrides) (*jsonschema.Schema, error) {
	// A raw message holds a JSON value, so leave its schema open.
	merged := Overrides{reflect.TypeFor[json.RawMessage](): {}}
	for key, value := range overrides {
		merged[key] = value
	}
	return jsonschema.ForType(t, &jsonschema.ForOptions{TypeSchemas: merged})
}

// FromType generates a JSON schema for T as a plain map.
func FromType[T any](overrides Overrides) (map[string]any, error) {
	schema, err := SchemaFor(reflect.TypeFor[T](), overrides)
	if err != nil {
		return nil, fmt.Errorf("generate schema: %w", err)
	}
	encoded, err := schema.MarshalJSON()
	if err != nil {
		return nil, fmt.Errorf("encode schema: %w", err)
	}
	var result map[string]any
	if err := json.Unmarshal(encoded, &result); err != nil {
		return nil, fmt.Errorf("decode schema: %w", err)
	}
	return result, nil
}

// DecodeStrict reads exactly one JSON value into T. It refuses unknown fields and
// trailing data, attempts no repair, and keeps numbers in interface fields exact.
func DecodeStrict[T any](raw []byte) (T, error) {
	var value T
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		var zero T
		return zero, err
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		var zero T
		return zero, errors.New("unexpected data after the JSON value")
	}
	return value, nil
}
