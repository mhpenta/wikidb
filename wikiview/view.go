// Package wikiview serves a read-only HTML viewer for one wiki.
// Hosts authenticate each request and set the caller with wiki.WithPrincipal.
package wikiview

import (
	"bytes"
	"crypto/rand"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/mhpenta/wikidb/wiki"
	"github.com/mhpenta/wikidb/wikiui"
	g "maragu.dev/gomponents"
	h "maragu.dev/gomponents/html"
)

//go:embed view.css
var viewerCSS string

//go:embed view.js
var viewerJS string

var stylesheet = wikiui.Stylesheet() + "\n" + viewerCSS +
	wikiui.DarkTheme().CSS(":root[data-theme=dark]") +
	"@media (prefers-color-scheme: dark) {\n" + wikiui.DarkTheme().CSS(":root:not([data-theme=light])") + "}\n"

const contentPolicy = "default-src 'none'; style-src 'self'; img-src 'self' data:; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

// Options configures a viewer. Wiki.Slug selects the wiki in the service
// and Wiki.Name is the title shown in the header, defaulting to the slug.
type Options struct {
	Wiki wiki.Wiki
	// BasePath is the mount point, such as "/wiki". The default is "/".
	BasePath string
	// Navigation appends links to host routes after the built-in tabs.
	Navigation []Link
	// Logger defaults to slog.Default().
	Logger *slog.Logger
}

// Link points to a host route. Href is an absolute path on the same site,
// independent of the viewer's BasePath.
type Link struct {
	Label string
	Href  string
}

type viewer struct {
	service    *wiki.Service
	wiki       wiki.Wiki
	base       string
	navigation []Link
	logger     *slog.Logger
}

// New returns a handler for the viewer and its assets. Mount it on a ServeMux
// at the base path with a trailing slash. The handler reads the principal
// from each request's context and leaves the service's lifetime to the host.
func New(service *wiki.Service, options Options) (http.Handler, error) {
	if service == nil || strings.TrimSpace(options.Wiki.Slug) == "" {
		return nil, errors.New("wikiview: a service and wiki slug are required")
	}
	if options.Wiki.Name == "" {
		options.Wiki.Name = options.Wiki.Slug
	}
	base := strings.TrimSuffix(options.BasePath, "/")
	if base != "" && (!path.IsAbs(base) || base == "/" || path.Clean(base) != base ||
		(&url.URL{Path: base}).EscapedPath() != base) {
		return nil, fmt.Errorf("wikiview: invalid base path %q", options.BasePath)
	}
	for _, link := range options.Navigation {
		u, err := url.Parse(link.Href)
		if err != nil || strings.TrimSpace(link.Label) == "" || !strings.HasPrefix(link.Href, "/") ||
			strings.HasPrefix(link.Href, "//") || strings.ContainsRune(link.Href, '\\') || strings.HasPrefix(u.Path, "//") {
			return nil, fmt.Errorf("wikiview: invalid navigation link %q", link.Href)
		}
	}
	if options.Logger == nil {
		options.Logger = slog.Default()
	}
	v := &viewer{
		service: service, wiki: options.Wiki, base: base,
		navigation: slices.Clone(options.Navigation), logger: options.Logger,
	}
	return v.routes(), nil
}

func (v *viewer) routes() http.Handler {
	mux := http.NewServeMux()
	get := func(route string, handler http.HandlerFunc) {
		mux.HandleFunc("GET "+v.base+route, handler)
	}
	get("/{$}", v.home)
	get("/browse", v.browse)
	get("/pages/{slug...}", v.page)
	get("/history/{slug...}", v.history)
	get("/diff/{slug...}", v.diff)
	get("/activity", v.activity)
	get("/source", v.source)
	get("/assets/view.css", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		_, _ = io.WriteString(w, stylesheet)
	})
	get("/assets/view.js", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		_, _ = io.WriteString(w, viewerJS)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", contentPolicy)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		mux.ServeHTTP(w, r)
	})
}

func (v *viewer) link(path string, query url.Values) string {
	return (&url.URL{Path: v.base + path, RawQuery: query.Encode()}).String()
}

func (v *viewer) pageLink(slug, section string) string {
	var query url.Values
	if section != "" {
		query = url.Values{"section": {section}}
	}
	return v.link("/pages/"+slug, query)
}

func (v *viewer) sourceLink(key, locator string) string {
	query := url.Values{"key": {key}}
	if locator != "" {
		query.Set("locator", locator)
	}
	return v.link("/source", query)
}

func (v *viewer) citationLink(key, locator string) string {
	return v.sourceLink(key, locator) + "&open=passage"
}

func (v *viewer) revisionLink(slug string, revision int) string {
	return v.link("/pages/"+slug, url.Values{"revision": {strconv.Itoa(revision)}})
}

func (v *viewer) diffLink(slug string, revision int) string {
	return v.link("/diff/"+slug, url.Values{"to": {strconv.Itoa(revision)}})
}

func (v *viewer) links() wikiui.Links {
	return wikiui.Links{Page: v.pageLink, Source: v.sourceLink}
}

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

func (v *viewer) problem(w http.ResponseWriter, r *http.Request, err error) {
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
	// Some query parameters are parsed before the first service call. Keep
	// the wiki name and host navigation private if read access is unknown.
	if status == http.StatusForbidden || status == http.StatusInternalServerError ||
		(status == http.StatusBadRequest && v.service.Authorize(r.Context(), v.wiki.Slug, wiki.PermissionRead) != nil) {
		http.Error(w, message, status)
		return
	}
	v.render(w, status, http.StatusText(status), "", h.Section(h.Class("view-card view-error"),
		h.H1(g.Text(http.StatusText(status))), h.P(g.Text(message)), h.A(h.Href(v.base+"/browse"), g.Text("Browse pages")),
	))
}

func (v *viewer) render(w http.ResponseWriter, status int, title, active string, content ...g.Node) {
	nonce := rand.Text()
	tab := func(label, href, key string) g.Node {
		return h.A(h.Href(href), g.If(active == key, h.Aria("current", "page")), g.Text(label))
	}
	document := h.Doctype(h.HTML(h.Lang("en"),
		h.Head(
			h.Meta(g.Attr("charset", "utf-8")),
			h.Meta(h.Name("viewport"), h.Content("width=device-width, initial-scale=1")),
			h.TitleEl(g.Text(title+" · "+v.wiki.Name)),
			h.Link(h.Rel("stylesheet"), h.Href(v.base+"/assets/view.css")),
			h.Script(h.Src(v.base+"/assets/view.js"), g.Attr("nonce", nonce), g.Attr("data-viewer")),
		),
		h.Body(
			h.A(h.Href("#content"), h.Class("view-skip"), g.Text("Skip to content")),
			h.Header(h.Class("view-header"),
				h.Div(h.Class("view-shell view-header-inner"),
					h.A(h.Class("view-brand"), h.Href(v.base+"/"), h.Span(h.Class("view-mark"), h.Aria("hidden", "true")), g.Text(v.wiki.Name)),
					h.Nav(h.Class("view-nav"), h.Aria("label", "Wiki"),
						tab("Overview", v.base+"/", "home"), tab("Pages", v.base+"/browse", "browse"), tab("Activity", v.base+"/activity", "activity"),
						g.Map(v.navigation, func(link Link) g.Node {
							return h.A(h.Href(link.Href), g.Text(link.Label))
						}),
					),
					h.Label(h.Class("view-theme"), g.Attr("hidden"), g.Text("Theme"),
						h.Select(h.ID("viewer-theme"),
							h.Option(h.Value("system"), g.Text("System")),
							h.Option(h.Value("light"), g.Text("Light")),
							h.Option(h.Value("dark"), g.Text("Dark")),
						),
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
	w.Header().Set("Content-Security-Policy", contentPolicy+"; script-src 'nonce-"+nonce+"'")
	w.WriteHeader(status)
	_, _ = w.Write(rendered.Bytes())
}
