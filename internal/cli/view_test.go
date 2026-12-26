package cli

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mhpenta/wikidb/store/sqlite"
	"github.com/mhpenta/wikidb/wiki"
)

func TestViewBrowsesAnExistingWiki(t *testing.T) {
	db := filepath.Join(t.TempDir(), "wiki.db")
	succeed(t, "define", "--db", db, "--wiki", "research", "--file", write(t, "vocabulary.json", vocabulary))
	ctx := wiki.WithPrincipal(context.Background(), wiki.Principal{Actor: "researcher"})
	store, err := sqlite.Open(ctx, db, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	service, err := wiki.New(store, wiki.Options{Authorizer: wiki.AllowAll})
	if err != nil {
		t.Fatal(err)
	}
	apply := func(payload string) {
		t.Helper()
		var change wiki.Change
		if err := json.Unmarshal([]byte(payload), &change); err != nil {
			t.Fatal(err)
		}
		if _, err := service.Apply(ctx, "research", change); err != nil {
			t.Fatal(err)
		}
	}
	apply(`{"reason":"Seed research","operations":[
		{"put_source":{"key":"filing-1","title":"Primary filing","uri":"https://example.com/filing"}},
		{"create_page":{"slug":"home","kind":"company","title":"Research home","body":"See [[assets/field|North Field]]."}},
		{"create_page":{"slug":"assets/field","kind":"asset","title":"North Field","body":"## Capacity\n\n40 MW [@filing-1, p. 2]. Reference: survey-912.","tags":["under-construction"],"external_ids":[{"scheme":"register","value":"137005"}]}}
	]}`)
	apply(`{"reason":"Correct capacity","operations":[
		{"edit_page":{"page":"assets/field","expected_revision":1,"edits":[{"replace_text":{"old":"40 MW","new":"50 MW"}}]}}
	]}`)
	endpoint, stop := startHTTP(t, "view", "--db", db, "--wiki", "research", "--addr", "127.0.0.1:0")
	client := &http.Client{Timeout: 5 * time.Second}
	request := func(method, path, host string, status int, contains ...string) {
		t.Helper()
		req, err := http.NewRequest(method, strings.TrimSuffix(endpoint, "/")+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		if host != "" {
			req.Host = host
		}
		response, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != status {
			t.Errorf("%s %s: status %d, want %d", method, path, response.StatusCode, status)
		}
		for _, wanted := range contains {
			if !strings.Contains(string(body), wanted) {
				t.Errorf("%s missing %q", path, wanted)
			}
		}
	}
	request("GET", "/", "", http.StatusOK, "Research home", `href="/pages/assets/field">North Field`)
	request("GET", "/browse?q=North&kind=asset&tag=under-construction", "", http.StatusOK, "North Field")
	request("GET", "/browse?q=register%3A137005&kind=asset&tag=under-construction", "", http.StatusOK, `href="/pages/assets/field">North Field`)
	request("GET", "/browse?q=register%3A137005&kind=company", "", http.StatusOK, "No pages match these filters.")
	request("GET", "/browse?q=register%3A137005&tag=other", "", http.StatusOK, "No pages match these filters.")
	request("GET", "/browse?q=Reference%3A+survey-912", "", http.StatusOK, `href="/pages/assets/field">North Field`)
	request("GET", "/pages/assets/field?section=Capacity", "", http.StatusOK, "50 MW", "locator=p.+2", "<code>register:137005</code>", "Last updated <time datetime=")
	request("GET", "/source?key=filing-1&locator=p.+2", "", http.StatusOK, "Primary filing", "Locator: p. 2", "https://example.com/filing")
	request("GET", "/history/assets/field", "", http.StatusOK, "Correct capacity", "/diff/assets/field?to=2")
	request("GET", "/pages/assets/field?revision=1", "", http.StatusOK, "40 MW", "Latest revision", "Revision dated <time datetime=")
	request("GET", "/activity", "", http.StatusOK, "Seed research", "Correct capacity")
	request("GET", "/diff/assets/field?to=2", "", http.StatusOK, "kb-diff-remove", "40 MW", "kb-diff-add", "50 MW")
	request("GET", "/assets/view.css", "", http.StatusOK, ".kb-page", ".view-header")
	request("GET", "/pages/absent", "", http.StatusNotFound, "Browse pages")
	request("GET", "/pages/assets/field?section=Absent", "", http.StatusNotFound, "no heading")
	request("GET", "/pages/assets/field?revision=-1", "", http.StatusBadRequest, "nonnegative integer")
	request("POST", "/pages/assets/field", "", http.StatusMethodNotAllowed)
	request("GET", "/", "other.example", http.StatusForbidden)
	if code, logs := stop(); code != 0 {
		t.Errorf("viewer exited %d: %s", code, logs)
	}
}

func TestViewDoesNotCreateAMissingSQLiteFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.db")
	refuse(t, "open sqlite", "view", "--db", path)
	if exists(path) {
		t.Fatal("view created the database")
	}
}

// A citation opens its saved passage directly. When the citation has only a
// locator, the viewer shows it alongside a link to the document.
func TestViewOpensThePassageBehindAClaim(t *testing.T) {
	db := filepath.Join(t.TempDir(), "wiki.db")
	succeed(t, "define", "--db", db, "--wiki", "research", "--file", write(t, "vocabulary.json", vocabulary))
	ctx := wiki.WithPrincipal(context.Background(), wiki.Principal{Actor: "researcher"})
	store, err := sqlite.Open(ctx, db, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	service, err := wiki.New(store, wiki.Options{Authorizer: wiki.AllowAll})
	if err != nil {
		t.Fatal(err)
	}
	apply := func(payload string) {
		t.Helper()
		var change wiki.Change
		if err := json.Unmarshal([]byte(payload), &change); err != nil {
			t.Fatal(err)
		}
		if _, err := service.Apply(ctx, "research", change); err != nil {
			t.Fatal(err)
		}
	}
	apply(`{"reason":"Seed research","operations":[
		{"put_source":{"key":"filing-1","title":"Primary filing","uri":"https://example.com/filing"}},
		{"put_passage":{"key":"filing-1/customers","source":"filing-1","locator":"Note 10","quote":"One customer was 14% of revenue.","prefix":"In 2025, ","suffix":" No other","uri":"https://example.com/h/1"}},
		{"put_passage":{"key":"filing-1/debt","source":"filing-1","locator":"Note 7","quote":"The loan matures in 2029.","uri":"https://example.com/h/2"}},
		{"put_passage":{"key":"filing-1/leases","source":"filing-1","locator":"Table 3, p. 91","external_ref":"highlight:3"}},
		{"put_passage":{"key":"filing-1/unsafe","source":"filing-1","locator":"p. 5","quote":"x","uri":"javascript:alert(1)"}},
		{"create_page":{"slug":"companies/acme","kind":"company","title":"Acme","body":"One customer [@filing-1/customers]. Debt [@filing-1/debt]. Leases [@filing-1/leases; @filing-1/unsafe]. See [@filing-1, p. 2]."}},
		{"create_page":{"slug":"assets/field","kind":"asset","title":"North Field"}},
		{"add_relation":{"type":"owns","from":"companies/acme","to":"assets/field","citations":[{"source":"filing-1/debt"}]}}
	]}`)
	endpoint, stop := startHTTP(t, "view", "--db", db, "--wiki", "research", "--addr", "127.0.0.1:0")
	client := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	get := func(path string) string {
		t.Helper()
		response, err := client.Get(strings.TrimSuffix(endpoint, "/") + path)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		if err != nil || response.StatusCode != http.StatusOK {
			t.Fatalf("%s: status %d, %v", path, response.StatusCode, err)
		}
		return string(body)
	}
	check := func(path, body string, wanted, unwanted []string) {
		t.Helper()
		for _, text := range wanted {
			if !strings.Contains(body, text) {
				t.Errorf("%s is missing %q", path, text)
			}
		}
		for _, text := range unwanted {
			if strings.Contains(body, text) {
				t.Errorf("%s should not hold %q", path, text)
			}
		}
	}
	const (
		openPassage    = `<a class="view-button" href="https://example.com/h/1">Open passage</a>`
		quietDoc       = `<a class="view-button view-button-quiet" href="https://example.com/filing">Open document</a>`
		primaryDoc     = `<a class="view-button" href="https://example.com/filing">Open document</a>`
		documentButton = `>Primary filing</button>`
	)

	// The page lists the document once, with the passages cited from it, and
	// renders native popovers with the passage evidence and source links.
	page := get("/pages/companies/acme")
	check("the page", page, []string{
		documentButton + `<ul class="kb-passages"><li><span class="kb-passage-entry"><span class="kb-passage-tag kb-cite-highlight" aria-hidden="true">a</span><button type="button" class="kb-cite-trigger" popovertarget=`,
		`>Note 10</button></span></li><li><span class="kb-passage-entry"><span class="kb-passage-tag kb-cite-highlight" aria-hidden="true">b</span><button type="button" class="kb-cite-trigger" popovertarget=`,
		`>Note 7</button></span></li>`,
		`title="Primary filing, Note 10 · Highlighted passage" aria-label="Citation 1a (highlighted passage): Primary filing, Note 10">1a</button>`,
		`title="Primary filing, p. 2" aria-label="Citation 1: Primary filing, p. 2">1</button>`,
		`<ul class="kb-inline-list"><li><button type="button" class="kb-cite-trigger kb-cite-badge kb-cite-highlight" popovertarget=`,
		`title="Primary filing, Note 7 · Highlighted passage" aria-label="Citation 1b (highlighted passage): Primary filing, Note 7">1b</button></li></ul>`,
		`<span class="kb-muted">In 2025, </span><mark>One customer was 14% of revenue.</mark><span class="kb-muted"> No other</span>`,
		`<a class="kb-popover-button kb-popover-button-primary" href="https://example.com/h/1" target="_blank" rel="noopener noreferrer">Open passage</a>`,
		`<a class="kb-popover-details" href="/source?key=filing-1%2Fcustomers">Details</a>`,
		`<a class="kb-popover-details" href="/source?key=filing-1&amp;locator=p.+2">Details</a>`,
	}, []string{"javascript:"})
	if strings.Count(page, documentButton) != 1 {
		t.Errorf("the document is listed %d times", strings.Count(page, documentButton))
	}

	checkRedirect := func(key, want string) {
		t.Helper()
		response, err := client.Get(strings.TrimSuffix(endpoint, "/") + "/source?key=" + url.QueryEscape(key) + "&open=passage")
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		if _, err := io.Copy(io.Discard, response.Body); err != nil {
			t.Fatal(err)
		}
		if location := response.Header.Get("Location"); response.StatusCode != http.StatusFound || location != want {
			t.Errorf("%s: got %d to %q, want %d to %q", key, response.StatusCode, location, http.StatusFound, want)
		}
	}
	checkRedirect("filing-1/customers", "https://example.com/h/1")
	checkRedirect("filing-1/debt", "https://example.com/h/2")

	// Direct links to the source details still show the underlying evidence.
	first := get("/source?key=filing-1%2Fcustomers")
	check("a passage with a link", first, []string{
		openPassage, quietDoc, "Locator: Note 10", "Primary filing", `Passage of <a href="/source?key=filing-1">filing-1</a>`,
		`<span class="view-muted">In 2025, </span><mark>One customer was 14% of revenue.</mark><span class="view-muted"> No other</span>`,
	}, []string{primaryDoc, "Open source"})
	if strings.Index(first, "Open passage") > strings.Index(first, "Open document") {
		t.Error("the passage should be offered before the document")
	}
	check("the other passage", get("/source?key=filing-1%2Fdebt"),
		[]string{`<a class="view-button" href="https://example.com/h/2">Open passage</a>`, quietDoc, "Locator: Note 7"}, []string{"https://example.com/h/1"})

	// A passage without a usable URL shows its locator and a document link.
	check("a passage with no link", get("/source?key=filing-1%2Fleases&open=passage"),
		[]string{primaryDoc, "Locator: Table 3, p. 91", "Reference: highlight:3", "no link of its own"}, []string{"Open passage", "view-button-quiet"})
	check("a passage with an unsafe link", get("/source?key=filing-1%2Funsafe&open=passage"),
		[]string{primaryDoc, "Locator: p. 5"}, []string{"Open passage", "javascript:"})

	// The document page shows the cited locator and lists registered passages.
	check("the document", get("/source?key=filing-1&locator=p.+2&open=passage"), []string{
		`<a class="view-button" href="https://example.com/filing">Open source</a>`, "Locator: p. 2",
		`<a href="/source?key=filing-1%2Fcustomers&amp;open=passage">Note 10</a>`, `<a href="/source?key=filing-1%2Fleases&amp;open=passage">Table 3, p. 91</a>`,
	}, []string{"Open passage", "Open document"})

	// A repaired link shows at once, on a page that was not revised.
	apply(`{"reason":"The filing viewer moved","operations":[{"set_passage_uri":{"passage":"filing-1/customers","uri":"https://example.com/highlights/1"}}]}`)
	checkRedirect("filing-1/customers", "https://example.com/highlights/1")
	check("the passage after a repair", get("/source?key=filing-1%2Fcustomers"),
		[]string{`<a class="view-button" href="https://example.com/highlights/1">Open passage</a>`, quietDoc}, []string{"https://example.com/h/1"})
	check("the page after a repair", get("/pages/companies/acme"), []string{"Revision 1", `href="https://example.com/highlights/1"`}, []string{"Latest revision", "Revision 2", "https://example.com/h/1"})
	check("the activity", get("/activity"), []string{
		"The filing viewer moved", "1 passage link changed", "https://example.com/h/1 → https://example.com/highlights/1",
		"4 passages", `<a href="/source?key=filing-1%2Fleases">filing-1/leases</a>`,
	}, nil)
	client.CloseIdleConnections()
	if code, logs := stop(); code != 0 {
		t.Errorf("viewer exited %d: %s", code, logs)
	}
}

// firstSchemaDB creates a wiki as it existed before passages were introduced.
func firstSchemaDB(t *testing.T) string {
	t.Helper()
	first, err := os.ReadFile(filepath.Join("..", "..", "store", "sqlite", "migrations", "001_init.sql"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "wiki.db")
	old, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(first)
	for _, statement := range []string{
		string(first),
		`CREATE TABLE wikidb_migrations (name TEXT PRIMARY KEY, checksum TEXT NOT NULL, applied_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP)`,
		`INSERT INTO wikidb_migrations (name, checksum) VALUES ('001_init.sql', '` + hex.EncodeToString(sum[:]) + `')`,
		`INSERT INTO wikis (id, slug, name, created_at) VALUES ('019a0000-0000-7000-8000-000000000001', 'research', 'Research', '2026-01-05T10:00:00.000000Z')`,
	} {
		if _, err := old.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestViewAsksForADatabaseThatIsBehindToBeMigrated(t *testing.T) {
	path := firstSchemaDB(t)
	// A viewer that started anyway would serve until stopped, so give it a
	// moment and no more.
	waiting, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var out, errs output
	if code := Run(waiting, []string{"view", "--db", path, "--wiki", "research", "--addr", "127.0.0.1:0"}, &out, &errs); code != 1 || !strings.Contains(errs.String(), "Run wikidb migrate") {
		t.Fatalf("the viewer on a database that is behind: exit %d, %s%s", code, out.String(), errs.String())
	}
	succeed(t, "migrate", "--db", path)
	endpoint, stop := startHTTP(t, "view", "--db", path, "--wiki", "research", "--addr", "127.0.0.1:0")
	response, err := http.Get(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Errorf("the viewer on a migrated database: status %d", response.StatusCode)
	}
	if code, logs := stop(); code != 0 {
		t.Errorf("viewer exited %d: %s", code, logs)
	}
}
