package wikimcp

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

// The SDK gets a logger that drops its routine messages and keeps its warnings
// and errors, whatever it adds to the logger first.
func TestTheSDKLogsOnlyWhatMatters(t *testing.T) {
	var written bytes.Buffer
	quiet := slog.New(quietHandler{slog.NewTextHandler(&written, &slog.HandlerOptions{Level: slog.LevelDebug})})
	for _, logger := range []*slog.Logger{quiet, quiet.With("session", "1"), quiet.WithGroup("mcp")} {
		logger.Debug("routine")
		logger.Info("session connected")
		logger.Warn("slow client")
		logger.Error("could not write the response")
	}
	logs := written.String()
	if strings.Contains(logs, "routine") || strings.Contains(logs, "session connected") {
		t.Errorf("routine messages got through:\n%s", logs)
	}
	if strings.Count(logs, "slow client") != 3 || strings.Count(logs, "could not write the response") != 3 || !strings.Contains(logs, "session=1") {
		t.Errorf("warnings and errors should get through:\n%s", logs)
	}
	// A host that logs only errors still gets only errors.
	strict := quietHandler{slog.NewTextHandler(&written, &slog.HandlerOptions{Level: slog.LevelError})}
	if strict.Enabled(context.Background(), slog.LevelWarn) || !strict.Enabled(context.Background(), slog.LevelError) {
		t.Error("the host's own level should still apply")
	}
}

func TestOutcomePrefersSucceededResponseOverCanceledContext(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()

	if got := outcome(canceled, &sdkmcp.CallToolResult{}); got != "ok" {
		t.Errorf("succeeded call with canceled context: got %q, want ok", got)
	}
	if got := outcome(canceled, &sdkmcp.CallToolResult{IsError: true}); got != "canceled" {
		t.Errorf("failed call with canceled context: got %q, want canceled", got)
	}
	if got := outcome(canceled, nil); got != "canceled" {
		t.Errorf("nil response with canceled context: got %q, want canceled", got)
	}
}
