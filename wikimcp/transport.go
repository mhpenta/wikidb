package wikimcp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"time"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

// DefaultShutdownTimeout bounds how long RunHTTP waits for requests in flight.
// It sits below the 10 seconds that Docker and Cloud Run allow between SIGTERM
// and SIGKILL.
const DefaultShutdownTimeout = 8 * time.Second

// HTTPOptions tune RunHTTP. The zero value suits MCP.
type HTTPOptions struct {
	// ShutdownTimeout bounds how long requests in flight get to finish once the
	// context ends. Zero means DefaultShutdownTimeout.
	ShutdownTimeout time.Duration
	// Listening is called with the address the server is bound to, once it is.
	// With an address such as "127.0.0.1:0" this is how a caller learns the
	// port.
	Listening func(address string)
}

// RunHTTP serves a handler on an address, such as "127.0.0.1:8080", until the
// context ends. It then stops taking requests and waits for the ones in flight.
// A host that already has an HTTP server mounts the handler there instead.
func RunHTTP(ctx context.Context, address string, handler http.Handler, logger *slog.Logger, options HTTPOptions) error {
	if handler == nil {
		return errors.New("wikimcp: an HTTP server needs a handler")
	}
	if logger == nil {
		logger = slog.Default()
	}
	timeout := options.ShutdownTimeout
	if timeout <= 0 {
		timeout = DefaultShutdownTimeout
	}
	var config net.ListenConfig
	listener, err := config.Listen(ctx, "tcp", address)
	if err != nil {
		return fmt.Errorf("serve MCP: %w", err)
	}
	server := &http.Server{
		Handler: handler, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 60 * time.Second, IdleTimeout: 60 * time.Second,
		// A streamed response must not have a fixed deadline to be written by.
		WriteTimeout: 0,
	}
	bound := listener.Addr().String()
	logger.Info("serving MCP over HTTP", "address", bound, "endpoint", EndpointPath)
	if options.Listening != nil {
		options.Listening(bound)
	}
	failed := make(chan error, 1)
	go func() {
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			failed <- err
		}
	}()
	select {
	case err := <-failed:
		return fmt.Errorf("serve MCP: %w", err)
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if err := server.Shutdown(shutdown); err != nil {
		// Requests still running are cut off, so the process can exit.
		_ = server.Close()
		return fmt.Errorf("shut down MCP: %w", err)
	}
	return nil
}

// RunStdio serves over stdin and stdout until the client closes them or the
// context ends. Both stay reserved for the protocol, so logs must go to stderr.
func RunStdio(ctx context.Context, server *sdkmcp.Server) error {
	if server == nil {
		return errors.New("wikimcp: stdio needs a server")
	}
	return run(ctx, server, &sdkmcp.StdioTransport{})
}

func run(ctx context.Context, server *sdkmcp.Server, transport sdkmcp.Transport) error {
	err := server.Run(ctx, transport)
	if err == nil || errors.Is(err, io.EOF) || errors.Is(err, sdkmcp.ErrConnectionClosed) || (ctx.Err() != nil && errors.Is(err, ctx.Err())) {
		return nil
	}
	return fmt.Errorf("serve MCP over stdio: %w", err)
}
