package cli

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/mhpenta/wikidb/wiki"
	"github.com/mhpenta/wikidb/wikiui"
	g "maragu.dev/gomponents"
	h "maragu.dev/gomponents/html"
)

//go:embed view.css
var viewerCSS string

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
		v := viewer{service: service, wiki: selected, principal: principal, logger: logger}
		return serveViewer(ctx, o.address, v.routes(), stdout)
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

type viewer struct {
	service   *wiki.Service
	wiki      wiki.Wiki
	principal wiki.Principal
	logger    *slog.Logger
}

func (v viewer) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", v.home)
	mux.HandleFunc("GET /browse", v.browse)
	mux.HandleFunc("GET /pages/{slug...}", v.page)
	mux.HandleFunc("GET /history/{slug...}", v.history)
	mux.HandleFunc("GET /diff/{slug...}", v.diff)
	mux.HandleFunc("GET /activity", v.activity)
	mux.HandleFunc("GET /source", v.source)
	mux.HandleFunc("GET /assets/view.css", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		_, _ = io.WriteString(w, wikiui.Stylesheet()+"\n"+viewerCSS)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if name, _, err := net.SplitHostPort(host); err == nil {
			host = name
		}
		if !loopback(strings.Trim(host, "[]")) {
			http.Error(w, "The viewer is available only on loopback.", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; img-src 'self' data:; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		mux.ServeHTTP(w, r.WithContext(wiki.WithPrincipal(r.Context(), v.principal)))
	})
}

func viewLink(path string, query url.Values) string {
	return (&url.URL{Path: path, RawQuery: query.Encode()}).String()
}

func pageLink(slug, section string) string {
	var query url.Values
	if section != "" {
		query = url.Values{"section": {section}}
	}
	return viewLink("/pages/"+slug, query)
}

func sourceLink(key, locator string) string {
	query := url.Values{"key": {key}}
	if locator != "" {
		query.Set("locator", locator)
	}
	return viewLink("/source", query)
}

func citationLink(key, locator string) string {
	return sourceLink(key, locator) + "&open=passage"
}

func revisionLink(slug string, revision int) string {
	return viewLink("/pages/"+slug, url.Values{"revision": {strconv.Itoa(revision)}})
}

func diffLink(slug string, revision int) string {
	return viewLink("/diff/"+slug, url.Values{"to": {strconv.Itoa(revision)}})
}

var viewerLinks = wikiui.Links{Page: pageLink, Source: sourceLink}

func queryNumber(r *http.Request, name string) (int, error) {
	value := r.URL.Query().Get(name)
	if value == "" {
		return 0, nil
	}
	number, err := strconv.Atoi(value)
	if err != nil || number < 0 {
		return 0, &wiki.Error{Code: wiki.CodeValidationFailed, Message: fmt.Sprintf("%s must be a nonnegative integer", name)}
	}
	return number, nil
}

func (v viewer) problem(w http.ResponseWriter, r *http.Request, err error) {
	status, message := http.StatusInternalServerError, "The viewer could not load this information."
	var problem *wiki.Error
	if errors.As(err, &problem) {
		switch problem.Code {
		case wiki.CodeNotFound, wiki.CodeSectionNotFound:
			status, message = http.StatusNotFound, problem.Message
		case wiki.CodeForbidden, wiki.CodeUnauthenticated:
			status, message = http.StatusForbidden, problem.Message
		case wiki.CodeValidationFailed, wiki.CodeLimitExceeded, wiki.CodeAmbiguousText:
			status, message = http.StatusBadRequest, problem.Message
		}
	}
	if status == http.StatusInternalServerError {
		v.logger.Error("viewer request failed", "path", r.URL.Path, "error", err)
	}
	v.render(w, status, http.StatusText(status), "", h.Section(h.Class("view-card view-error"),
		h.H1(g.Text(http.StatusText(status))), h.P(g.Text(message)), h.A(h.Href("/browse"), g.Text("Browse pages")),
	))
}

func (v viewer) render(w http.ResponseWriter, status int, title, active string, content ...g.Node) {
	tab := func(label, href, key string) g.Node {
		return h.A(h.Href(href), g.If(active == key, h.Aria("current", "page")), g.Text(label))
	}
	document := h.Doctype(h.HTML(h.Lang("en"),
		h.Head(
			h.Meta(g.Attr("charset", "utf-8")),
			h.Meta(h.Name("viewport"), h.Content("width=device-width, initial-scale=1")),
			h.TitleEl(g.Text(title+" · "+v.wiki.Name)),
			h.Link(h.Rel("stylesheet"), h.Href("/assets/view.css")),
		),
		h.Body(
			h.A(h.Href("#content"), h.Class("view-skip"), g.Text("Skip to content")),
			h.Header(h.Class("view-header"),
				h.Div(h.Class("view-shell view-header-inner"),
					h.A(h.Class("view-brand"), h.Href("/"), h.Span(h.Class("view-mark"), h.Aria("hidden", "true")), g.Text(v.wiki.Name)),
					h.Nav(h.Class("view-nav"), h.Aria("label", "Wiki"),
						tab("Overview", "/", "home"), tab("Pages", "/browse", "browse"), tab("Activity", "/activity", "activity"),
					),
				),
			),
			h.Main(h.ID("content"), h.Class("view-shell view-content"), g.Group(content)),
		),
	))
	var rendered bytes.Buffer
	if err := document.Render(&rendered); err != nil {
		v.logger.Error("render viewer page", "error", err)
		http.Error(w, "Could not render the page.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(rendered.Bytes())
}
