package wikimcp

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mhpenta/wikidb/wiki"
)

// logCall writes one line for each tool call. It names fields one by one,
// because arguments and results hold page text, search queries and passages
// from outside documents, none of which belong in logs.
func logCall(ctx context.Context, logger *slog.Logger, tool string, caller wiki.Principal, req *sdkmcp.CallToolRequest, response *sdkmcp.CallToolResult, started time.Time) {
	attrs := []slog.Attr{slog.String("tool", tool)}
	add := func(name, value string) {
		if value != "" {
			attrs = append(attrs, slog.String(name, value))
		}
	}
	add("actor", caller.Actor)
	add("agent", caller.Agent)

	var arguments struct {
		Wiki       string            `json:"wiki"`
		Page       string            `json:"page"`
		Source     string            `json:"source"`
		Topic      string            `json:"topic"`
		DryRun     bool              `json:"dry_run"`
		Operations []json.RawMessage `json:"operations"`
	}
	// A malformed call is reported by its outcome, so a failure to decode it
	// here can be ignored.
	if req != nil && req.Params != nil {
		_ = json.Unmarshal(req.Params.Arguments, &arguments)
	}
	add("wiki", arguments.Wiki)
	add("page", arguments.Page)
	add("source", arguments.Source)
	add("topic", arguments.Topic)
	if count := len(arguments.Operations); count > 0 {
		attrs = append(attrs, slog.Int("operations", count))
	}
	if arguments.DryRun {
		attrs = append(attrs, slog.Bool("dry_run", true))
	}
	attrs = append(attrs, slog.String("outcome", outcome(ctx, response)), slog.Duration("took", time.Since(started).Round(time.Millisecond)))
	logger.LogAttrs(context.Background(), slog.LevelInfo, "tool call", attrs...)
}

// outcome is ok, canceled when the client stopped waiting, or the error code.
func outcome(ctx context.Context, response *sdkmcp.CallToolResult) string {
	if response != nil && !response.IsError {
		return "ok"
	}
	if ctx.Err() != nil {
		return "canceled"
	}
	if response == nil {
		return "ok"
	}
	var coded struct {
		Code string `json:"code"`
	}
	if len(response.Content) > 0 {
		if content, ok := response.Content[0].(*sdkmcp.TextContent); ok && json.Unmarshal([]byte(content.Text), &coded) == nil && coded.Code != "" {
			return coded.Code
		}
	}
	return "error"
}

// quietHandler keeps the SDK's routine messages out of the logs. The endpoint
// is stateless, so the SDK reports a connection and a disconnection for every
// request. Warnings and errors still get through.
type quietHandler struct {
	slog.Handler
}

func (h quietHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return level >= slog.LevelWarn && h.Handler.Enabled(ctx, level)
}

func (h quietHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return quietHandler{h.Handler.WithAttrs(attrs)}
}

func (h quietHandler) WithGroup(name string) slog.Handler {
	return quietHandler{h.Handler.WithGroup(name)}
}
