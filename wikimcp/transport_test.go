package wikimcp

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mhpenta/wikidb/wiki"
)

// RunStdio is run over a pair of in-memory pipes in place of stdin and stdout.
// A client that hangs up and a context that ends are both a normal stop.
func TestStdioStopsCleanly(t *testing.T) {
	server, err := NewServer("wikidb", "test", nil, IdentifyAs(wiki.Principal{Actor: "marc"}), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	wait := func(done chan error) error {
		t.Helper()
		select {
		case err := <-done:
			return err
		case <-time.After(5 * time.Second):
			t.Fatal("the server did not stop")
			return nil
		}
	}

	serverSide, clientSide := sdkmcp.NewInMemoryTransports()
	done := make(chan error, 1)
	go func() { done <- run(context.Background(), server, serverSide) }()
	session, err := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "local", Version: "1"}, nil).Connect(context.Background(), clientSide, nil)
	if err != nil {
		t.Fatal(err)
	}
	if listed, err := session.ListTools(context.Background(), nil); err != nil || len(listed.Tools) != 0 {
		t.Errorf("tools: %+v, %v", listed, err)
	}
	session.Close()
	if err := wait(done); err != nil {
		t.Errorf("after the client hung up: %v", err)
	}

	ctx, stop := context.WithCancel(context.Background())
	serverSide, _ = sdkmcp.NewInMemoryTransports()
	go func() { done <- run(ctx, server, serverSide) }()
	stop()
	if err := wait(done); err != nil {
		t.Errorf("after the context ended: %v", err)
	}

	if err := RunStdio(context.Background(), nil); err == nil {
		t.Error("stdio with no server should be refused")
	}
	// A pipe that closes is a hang-up however it is reported.
	for _, closed := range []error{io.EOF, sdkmcp.ErrConnectionClosed} {
		if err := run(context.Background(), server, broken{closed}); err != nil {
			t.Errorf("a pipe that closed with %v: %v", closed, err)
		}
	}
	// Anything else is a real failure, and is reported.
	if err := run(context.Background(), server, broken{errBroken}); err == nil || !errors.Is(err, errBroken) {
		t.Errorf("a transport that cannot connect: %v", err)
	}
}

var errBroken = errors.New("the pipe is broken")

// broken is a transport that fails as soon as it is used.
type broken struct{ err error }

func (b broken) Connect(context.Context) (sdkmcp.Connection, error) { return nil, b.err }
