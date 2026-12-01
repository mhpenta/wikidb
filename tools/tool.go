// Package tools is the contract every wikidb tool is exposed through. MCP is
// one adapter over it, and an internal agent can call the same tools directly.
package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
)

// ToolCallRequest contains all information needed to execute a tool call.
type ToolCallRequest struct {
	// Arguments contains the JSON parameters for the tool.
	Arguments json.RawMessage

	// ParentToolID is the tool call ID from the parent agent for a sub-agent call.
	ParentToolID string

	// Depth is the nesting level of this tool call. Zero is top level.
	Depth int

	// SessionPath is a parent/subagent combined session key.
	SessionPath string

	// Logger is the slog logger passed from the parent.
	Logger *slog.Logger
}

func (r ToolCallRequest) Log() *slog.Logger {
	if r.Logger != nil {
		return r.Logger
	}
	return slog.Default()
}

// Tool defines the interface that all tools must implement.
type Tool interface {
	// Spec returns the tool's specification.
	Spec() *ToolSpec

	// Execute runs the tool with the given request.
	Execute(ctx context.Context, req ToolCallRequest) (*ToolResult, error)
}

// ToolSpec describes a tool.
type ToolSpec struct {
	Name        string `json:"name,omitempty"`
	Type        string `json:"type,omitempty"`
	Description string `json:"description,omitempty"`
	Summary     string `json:"summary,omitempty"`

	// Parameters is the tool's input JSON schema.
	Parameters map[string]any `json:"parameters,omitempty"`

	// Output is the tool's output JSON schema, when one is published.
	Output map[string]any `json:"output,omitempty"`

	// Sequential means the tool must not run in parallel with other tools.
	Sequential bool `json:"sequential,omitempty"`

	UI UI `json:"ui,omitempty"`

	// Permission describes the tool to an agent's approval system. It is a hint:
	// authorization is always enforced by the services.
	Permission PermissionSpec `json:"permission,omitempty"`

	// MCPAnnotations describes the tool's side effects to MCP clients. These are
	// also hints, not enforcement.
	MCPAnnotations *MCPAnnotations `json:"mcp_annotations,omitempty"`
}

// MCPAnnotations are the standard MCP safety and retry hints.
type MCPAnnotations struct {
	Title           string `json:"title,omitempty"`
	ReadOnlyHint    bool   `json:"read_only_hint"`
	DestructiveHint bool   `json:"destructive_hint"`
	OpenWorldHint   bool   `json:"open_world_hint"`
	IdempotentHint  bool   `json:"idempotent_hint"`
}

// UI provides display hints.
type UI struct {
	// Verb is a present progressive phrase, such as "Searching for objects".
	Verb        string `json:"verb,omitempty"`
	LongRunning bool   `json:"long_running,omitempty"`
}

// PermissionSpec describes a tool to an agent's approval system.
type PermissionSpec struct {
	RiskLevel        RiskLevel `json:"risk_level,omitempty"`
	RequiresApproval bool      `json:"requires_approval,omitempty"`
}

// RiskLevel indicates the potential impact of a tool execution.
type RiskLevel int

const (
	RiskLevelUnset RiskLevel = iota
	RiskLevelNone
	RiskLevelLow
	RiskLevelMedium
	RiskLevelHigh
)

const maxToolNameLength = 64

// Validate checks that a tool can be registered.
func Validate(t Tool) error {
	if t == nil {
		return fmt.Errorf("tool cannot be nil")
	}
	spec := t.Spec()
	if spec == nil {
		return fmt.Errorf("tool spec cannot be nil")
	}
	if spec.Name == "" {
		return fmt.Errorf("tool spec must include a non-empty name")
	}
	if len(spec.Name) > maxToolNameLength {
		return fmt.Errorf("tool name must not exceed %d characters", maxToolNameLength)
	}
	for _, char := range spec.Name {
		if (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') || (char >= '0' && char <= '9') || char == '_' || char == '-' {
			continue
		}
		return fmt.Errorf("tool name must contain only alphanumeric characters, underscores, or hyphens")
	}
	if spec.Description == "" {
		return fmt.Errorf("tool spec description cannot be empty")
	}
	if spec.Parameters == nil {
		return fmt.Errorf("tool spec parameters cannot be nil")
	}
	return nil
}
