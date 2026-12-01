package tools

import (
	"context"
	"fmt"

	"github.com/mhpenta/wikidb/jsonobj"
)

// TypedTool turns a typed function into a Tool.
type TypedTool[In, Out any] struct {
	spec    *ToolSpec
	handler func(context.Context, In) (Out, error)
}

func (t *TypedTool[In, Out]) Spec() *ToolSpec { return t.spec }

// Execute rejects malformed JSON, unknown fields, and trailing data before
// calling the handler.
func (t *TypedTool[In, Out]) Execute(ctx context.Context, req ToolCallRequest) (*ToolResult, error) {
	arguments := req.Arguments
	if len(arguments) == 0 {
		arguments = []byte("{}")
	}
	input, err := jsonobj.DecodeStrict[In](arguments)
	if err != nil {
		result, _ := NewErrorResult(&inputError{Code: "invalid_request", Message: "invalid arguments: " + err.Error()})
		result.Name = t.spec.Name
		return result, nil
	}
	output, err := t.handler(ctx, input)
	if err != nil {
		result, internal := NewErrorResult(err)
		result.Name = t.spec.Name
		// A call the client stopped waiting for is not a server fault.
		if internal && ctx.Err() == nil {
			req.Log().Error("tool failed", "tool", t.spec.Name, "error", err)
		}
		return result, nil
	}
	return &ToolResult{Name: t.spec.Name, Output: output}, nil
}

// ToolOption configures a tool's spec.
type ToolOption func(*ToolSpec)

func WithType(toolType string) ToolOption {
	return func(spec *ToolSpec) { spec.Type = toolType }
}

func WithVerb(verb string) ToolOption {
	return func(spec *ToolSpec) { spec.UI.Verb = verb }
}

func WithLongRunning(longRunning bool) ToolOption {
	return func(spec *ToolSpec) { spec.UI.LongRunning = longRunning }
}

func WithSummary(summary string) ToolOption {
	return func(spec *ToolSpec) { spec.Summary = summary }
}

func WithPermission(permission PermissionSpec) ToolOption {
	return func(spec *ToolSpec) { spec.Permission = permission }
}

func WithMCPAnnotations(annotations MCPAnnotations) ToolOption {
	return func(spec *ToolSpec) { spec.MCPAnnotations = &annotations }
}

// NewTool builds a tool from a function, generating its input schema from In.
func NewTool[In, Out any](name, description string, overrides jsonobj.Overrides, handler func(context.Context, In) (Out, error), opts ...ToolOption) Tool {
	schema, err := jsonobj.FromType[In](overrides)
	if err != nil {
		panic(fmt.Sprintf("tool %s: %v", name, err))
	}
	spec := &ToolSpec{Name: name, Type: name + "_v1", Description: description, Parameters: schema}
	for _, opt := range opts {
		opt(spec)
	}
	return &TypedTool[In, Out]{spec: spec, handler: handler}
}
