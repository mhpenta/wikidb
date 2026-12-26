package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/mhpenta/wikidb/wiki"
	"github.com/mhpenta/wikidb/wikiview"
)

func prepareView(o options, stdout io.Writer, logger *slog.Logger) (func(context.Context, wiki.Store) error, error) {
	host, _, err := net.SplitHostPort(o.address)
	if err != nil {
		return nil, fmt.Errorf("--addr: %w", err)
	}
	if !loopback(host) {
		return nil, errors.New("the viewer needs a loopback --addr, such as 127.0.0.1:8081")
	}
	principal, err := caller(o)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, store wiki.Store) error {
		selected, err := store.WikiBySlug(ctx, o.wiki)
		if err != nil {
			return err
		}
		service, err := wiki.New(store, wiki.Options{
			Authorizer: wiki.AuthorizerFunc(func(_ context.Context, _ wiki.Principal, _ wiki.Wiki, permission wiki.Permission) error {
				if permission == wiki.PermissionRead {
					return nil
				}
				return &wiki.Error{Code: wiki.CodeForbidden, Message: "the viewer permits reads"}
			}),
		})
		if err != nil {
			return err
		}
		handler, err := wikiview.New(service, wikiview.Options{Wiki: selected, Logger: logger})
		if err != nil {
			return err
		}
		return serveViewer(ctx, o.address, localViewer(handler, principal), stdout)
	}, nil
}

func serveViewer(ctx context.Context, address string, handler http.Handler, stdout io.Writer) error {
	var config net.ListenConfig
	listener, err := config.Listen(ctx, "tcp", address)
	if err != nil {
		return fmt.Errorf("listen for viewer: %w", err)
	}
	defer listener.Close()
	server := &http.Server{
		Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second,
	}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	fmt.Fprintf(stdout, "View the wiki at http://%s/\n", listener.Addr())
	select {
	case err := <-done:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("serve viewer: %w", err)
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdown); err != nil {
			_ = server.Close()
			return fmt.Errorf("shut down viewer: %w", err)
		}
		return nil
	}
}

// Only the standalone viewer supplies one local identity for all requests.
func localViewer(handler http.Handler, principal wiki.Principal) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if name, _, err := net.SplitHostPort(host); err == nil {
			host = name
		}
		if !loopback(strings.Trim(host, "[]")) {
			http.Error(w, "The viewer is available only on loopback.", http.StatusForbidden)
			return
		}
		handler.ServeHTTP(w, r.WithContext(wiki.WithPrincipal(r.Context(), principal)))
	})
}
