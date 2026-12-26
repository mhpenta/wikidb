package wikiview_test

import (
	"context"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mhpenta/wikidb/store/sqlite"
	"github.com/mhpenta/wikidb/wiki"
	"github.com/mhpenta/wikidb/wikiview"
)

func newViewerService(t *testing.T, search wiki.SearchProvider) (context.Context, *wiki.Service, wiki.Wiki) {
	t.Helper()
	ctx := wiki.WithPrincipal(t.Context(), wiki.Principal{Actor: "reader"})
	store, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "wiki.db"), sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	selected, err := store.CreateWiki(ctx, "research", "Research")
	if err != nil {
		t.Fatal(err)
	}
	service, err := wiki.New(store, wiki.Options{
		Authorizer: wiki.AuthorizerFunc(func(_ context.Context, p wiki.Principal, w wiki.Wiki, _ wiki.Permission) error {
			if p.Actor != "reader" || w.ID != selected.ID {
				return &wiki.Error{Code: wiki.CodeForbidden, Message: "no access"}
			}
			return nil
		}),
		SearchProvider: search,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := service.DefinePageKind(ctx, selected.Slug, wiki.PageKind{Name: "asset"}); err != nil {
		t.Fatal(err)
	}
	return ctx, service, selected
}

func TestMountedViewer(t *testing.T) {
	calls := 0
	var selected wiki.Wiki
	search := wiki.SearchProviderFunc(func(ctx context.Context, id wiki.WikiID, q string, filter wiki.PageFilter, list wiki.ListRequest) (wiki.List[wiki.SearchHit], error) {
		calls++
		p, err := wiki.PrincipalFrom(ctx)
		if err != nil || p.Actor != "reader" || id != selected.ID || q != "wind" ||
			filter != (wiki.PageFilter{Kind: "asset", Tag: "power"}) || list != (wiki.ListRequest{Limit: 30, Cursor: "after/1"}) {
			t.Fatalf("unexpected search: %+v %v %q %+v %+v", p, id, q, filter, list)
		}
		return wiki.List[wiki.SearchHit]{
			Items:      []wiki.SearchHit{{PageSummary: wiki.PageSummary{Slug: "assets/north", Title: "North"}, Snippet: "Wind <farm>"}},
			NextCursor: "after/2+",
		}, nil
	})
	ctx, service, selected := newViewerService(t, search)
	_, err := service.Apply(ctx, selected.Slug, wiki.Change{Reason: "Add a page", Operations: []wiki.Operation{
		{CreatePage: &wiki.CreatePage{
			Slug: "assets/north", Kind: "asset", Content: wiki.Content{Title: "North", Body: "See [[assets/south]].", Tags: []string{"power"}},
			ExternalIDs: []wiki.ExternalID{{Scheme: "register", Value: "123"}},
		}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	links := []wikiview.Link{{Label: "Chats & notes", Href: "/conversations"}}
	view, err := wikiview.New(service, wikiview.Options{Wiki: selected, BasePath: "/wiki", Navigation: links})
	if err != nil {
		t.Fatal(err)
	}
	links[0].Href = "/changed"
	mux := http.NewServeMux()
	mux.Handle("/wiki/", view)
	mux.HandleFunc("GET /conversations", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "Host search")
	})
	get := func(ctx context.Context, path string, status int, want ...string) {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, "GET", "https://host.example"+path, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != status {
			t.Fatalf("%s returned %d: %s", path, rec.Code, rec.Body)
		}
		if status >= 400 && (strings.Contains(rec.Body.String(), selected.Name) || strings.Contains(rec.Body.String(), "/conversations")) {
			t.Errorf("viewer disclosed its configuration on %s: %s", path, rec.Body)
		}
		for _, text := range want {
			if !strings.Contains(rec.Body.String(), text) {
				t.Errorf("%s missing %q", path, text)
			}
		}
		if strings.HasPrefix(path, "/wiki/") && (rec.Header().Get("Cache-Control") != "no-store" ||
			rec.Header().Get("Content-Security-Policy") == "" || rec.Header().Get("X-Content-Type-Options") != "nosniff" ||
			rec.Header().Get("Referrer-Policy") != "no-referrer") {
			t.Errorf("viewer headers = %v", rec.Header())
		}
	}
	const browse = "/wiki/browse?q=wind&kind=asset&tag=power&cursor=after%2F1"
	get(t.Context(), browse, http.StatusForbidden)
	get(t.Context(), "/wiki/pages/assets/north?revision=bad", http.StatusBadRequest)
	get(wiki.WithPrincipal(ctx, wiki.Principal{Actor: "guest"}), browse, http.StatusForbidden)
	get(ctx, "/wiki/", http.StatusOK, `href="/wiki/assets/view.css"`, `href="/conversations">Chats &amp; notes`)
	get(ctx, "/wiki/assets/view.css", http.StatusOK, ".view-nav", ".kb-page")
	get(ctx, "/conversations", http.StatusOK, "Host search")
	get(ctx, browse, http.StatusOK, `action="/wiki/browse"`, `href="/wiki/pages/assets/north"`, "Wind &lt;farm&gt;",
		`href="/wiki/browse?cursor=after%2F2%2B&amp;kind=asset&amp;q=wind&amp;tag=power"`)
	get(ctx, "/wiki/browse?q=register%3A123", http.StatusOK, "North")
	get(ctx, "/wiki/pages/assets/north", http.StatusOK, `href="/wiki/history/assets/north`, `href="/wiki/pages/assets/south"`)
	get(ctx, "/wiki/activity", http.StatusOK, `href="/wiki/diff/assets/north?to=1`)
	if calls != 1 {
		t.Errorf("search provider called %d times, want one text search", calls)
	}
}

func TestViewerClipboard(t *testing.T) {
	ctx, service, selected := newViewerService(t, nil)
	const original = "## First\n\nSee [[assets/field|Field]] [@survey].\n\n## Sample\n\n~~~go\n\tvar x = \"世界 & </template>\"  \n~~~\n"
	current := "New body"
	apply := func(ops ...wiki.Operation) {
		t.Helper()
		if _, err := service.Apply(ctx, selected.Slug, wiki.Change{Reason: "Change page", Operations: ops}); err != nil {
			t.Fatal(err)
		}
	}
	apply(
		wiki.Operation{PutSource: &wiki.PutSource{Source: wiki.Source{Key: "survey", Title: "Survey"}}},
		wiki.Operation{CreatePage: &wiki.CreatePage{Slug: "home", Kind: "asset", Content: wiki.Content{Title: "Guide", Body: original}}},
	)
	apply(wiki.Operation{EditPage: &wiki.EditPage{Page: "home", ExpectedRevision: 1, Edits: []wiki.Edit{{SetBody: &current}}}})
	const base = "/hub/research/wiki"
	view, err := wikiview.New(service, wikiview.Options{Wiki: selected, BasePath: base + "/"})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle(base+"/", view)
	get := func(ctx context.Context, path string, status int, want ...string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != status {
			t.Fatalf("%s: %d: %s", path, rec.Code, rec.Body)
		}
		for _, piece := range want {
			if !strings.Contains(rec.Body.String(), piece) {
				t.Errorf("%s missing %q", path, piece)
			}
		}
		return rec
	}
	get(ctx, "/", 200, "<template>New body</template>")
	get(ctx, "/pages/home", 200, "<template>New body</template>")
	const historical = "/pages/home?revision=1"
	raw := "<template>" + html.EscapeString(original) + "</template>"
	full := get(ctx, historical, 200, raw, `src="/hub/research/wiki/assets/view.js"`, `class="view-theme" hidden`, `class="kb-copy" hidden aria-label="Copy Markdown"`, `<pre tabindex="0"`)
	section := get(ctx, historical+"&section=Sample", 200, raw, `aria-label="Copy code"`)
	if strings.Contains(section.Body.String(), `id="first"`) {
		t.Error("a section view rendered the full page")
	}
	var previous string
	for _, response := range []*httptest.ResponseRecorder{full, section} {
		policy := response.Header().Get("Content-Security-Policy")
		_, nonce, _ := strings.Cut(policy, "script-src 'nonce-")
		nonce, _, _ = strings.Cut(nonce, "'")
		if nonce == "" || nonce == previous || !strings.Contains(response.Body.String(), `nonce="`+nonce+`"`) ||
			!strings.Contains(policy, "default-src 'none'") || strings.Contains(policy, "unsafe-") {
			t.Errorf("unexpected viewer policy %q", policy)
		}
		previous = nonce
	}
	denied := get(t.Context(), historical, 403)
	if strings.Contains(denied.Body.String(), "Field") || strings.Contains(denied.Body.String(), "template") {
		t.Error("unauthorized request exposed clipboard content")
	}
	apply(wiki.Operation{MovePage: &wiki.MovePage{Page: "home", NewSlug: "old-guide"}})
	apply(wiki.Operation{CreatePage: &wiki.CreatePage{Slug: "home", Kind: "asset", Content: wiki.Content{Title: "Replacement", Body: "Other page"}}})
	get(ctx, "/pages/old-guide?revision=1&section=Sample", 200, raw)
	get(ctx, historical, 200, "<template>Other page</template>")

	get(ctx, "/assets/view.css", 200, ":root[data-theme=dark]", "prefers-color-scheme: dark", ":root:not([data-theme=light])", "overflow-x: auto", "white-space: pre;")
	script := get(ctx, "/assets/view.js", 200, "navigator.clipboard.writeText", "Copied ✓", "field.select()")
	if typ := script.Header().Get("Content-Type"); typ != "text/javascript; charset=utf-8" {
		t.Errorf("script content type %q", typ)
	}
}

func TestViewerConfiguration(t *testing.T) {
	svc := new(wiki.Service)
	w := wiki.Wiki{Slug: "research"}
	if _, err := wikiview.New(nil, wikiview.Options{Wiki: w}); err == nil {
		t.Error("accepted nil service")
	}
	if _, err := wikiview.New(svc, wikiview.Options{}); err == nil {
		t.Error("accepted missing wiki")
	}
	for _, base := range []string{"wiki", "//other", "/wiki/../foo", "/{id}", "/wiki?query"} {
		if _, err := wikiview.New(svc, wikiview.Options{Wiki: w, BasePath: base}); err == nil {
			t.Errorf("accepted base path %q", base)
		}
	}
	for _, href := range []string{"javascript:alert(1)", "//other.example", `/\other.example`, "/%zz"} {
		opts := wikiview.Options{Wiki: w, Navigation: []wikiview.Link{{Label: "Chats", Href: href}}}
		if _, err := wikiview.New(svc, opts); err == nil {
			t.Errorf("accepted navigation href %q", href)
		}
	}
}
