package wikimcp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mhpenta/wikidb/store/sqlite"
	"github.com/mhpenta/wikidb/tools"
	"github.com/mhpenta/wikidb/wiki"
	"github.com/mhpenta/wikidb/wikimcp"
	"github.com/mhpenta/wikidb/wikitools"
)

// lockedBuffer collects logs written from the server's goroutines.
type lockedBuffer struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.String()
}

// The tokens the test host knows. Marc may do anything. Ana may only read.
const (
	marcToken = "marc-secret-token"
	anaToken  = "ana-secret-token"
	// nobodyToken is one a careless host accepts without saying whose it is.
	nobodyToken = "a-token-for-nobody"
	// downToken makes the host's own check fail, as a key store that is down
	// would.
	downToken = "the-key-store-is-down"
)

func verify(_ context.Context, token string) (wiki.Principal, error) {
	switch token {
	case marcToken:
		return wiki.Principal{Actor: "marc", Agent: "writer/1"}, nil
	case anaToken:
		return wiki.Principal{Actor: "ana"}, nil
	case nobodyToken:
		return wiki.Principal{}, nil
	case downToken:
		return wiki.Principal{}, errors.New("dial tcp 10.0.0.7:5432: connection refused")
	}
	return wiki.Principal{}, &wiki.Error{Code: wiki.CodeUnauthenticated, Message: "unknown token"}
}

var readersOnlyRead = wiki.AuthorizerFunc(func(_ context.Context, principal wiki.Principal, _ wiki.Wiki, permission wiki.Permission) error {
	if principal.Actor == "marc" || permission == wiki.PermissionRead {
		return nil
	}
	return &wiki.Error{Code: wiki.CodeForbidden, Message: principal.Actor + " may only read this wiki"}
})

type env struct {
	t       *testing.T
	ctx     context.Context
	service *wiki.Service
	toolbox []tools.Tool
	logs    *lockedBuffer
	logger  *slog.Logger
	web     *httptest.Server
}

func setup(t *testing.T) *env {
	t.Helper()
	return setupWithSearch(t, nil)
}

func setupWithSearch(t *testing.T, provider wiki.SearchProvider) *env {
	t.Helper()
	ctx := context.Background()
	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "wiki.db"), sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateWiki(ctx, "research", "Research"); err != nil {
		t.Fatal(err)
	}
	service, err := wiki.New(db, wiki.Options{Authorizer: readersOnlyRead, SearchProvider: provider})
	if err != nil {
		t.Fatal(err)
	}
	toolbox, err := wikitools.New(service, wikitools.Options{Wiki: "research", Groups: wikitools.Groups})
	if err != nil {
		t.Fatal(err)
	}
	logs := &lockedBuffer{}
	e := &env{t: t, ctx: ctx, service: service, toolbox: toolbox, logs: logs, logger: slog.New(slog.NewTextHandler(logs, nil))}
	e.web = e.serve(toolbox)
	return e
}

// serve puts a set of tools behind the HTTP handler.
func (e *env) serve(toolbox []tools.Tool) *httptest.Server {
	e.t.Helper()
	server, err := wikimcp.NewServer("wikidb", "test", toolbox, wikimcp.IdentifyFromHTTP, e.logger)
	if err != nil {
		e.t.Fatal(err)
	}
	handler, err := wikimcp.NewHTTPHandler(server, verify, e.logger)
	if err != nil {
		e.t.Fatal(err)
	}
	web := httptest.NewServer(handler)
	e.t.Cleanup(web.Close)
	return web
}

type bearer struct{ token string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(r)
}

// connect is an MCP client, as an agent's host would run one.
func connect(t *testing.T, web *httptest.Server, token string) *sdkmcp.ClientSession {
	t.Helper()
	client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "test-client", Version: "1"}, nil)
	session, err := client.Connect(context.Background(), &sdkmcp.StreamableClientTransport{
		Endpoint: web.URL + wikimcp.EndpointPath, HTTPClient: &http.Client{Transport: bearer{token}},
	}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { session.Close() })
	return session
}

type reply struct {
	Text    string
	IsError bool
}

func (r reply) object(t *testing.T) map[string]any {
	t.Helper()
	var decoded map[string]any
	if err := json.Unmarshal([]byte(r.Text), &decoded); err != nil {
		t.Fatalf("a result should be one JSON object: %q: %v", r.Text, err)
	}
	return decoded
}

func call(t *testing.T, session *sdkmcp.ClientSession, tool, arguments string) reply {
	t.Helper()
	result, err := session.CallTool(context.Background(), &sdkmcp.CallToolParams{Name: tool, Arguments: json.RawMessage(arguments)})
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	if len(result.Content) != 1 {
		t.Fatalf("%s returned %d blocks of content, want 1", tool, len(result.Content))
	}
	return reply{Text: result.Content[0].(*sdkmcp.TextContent).Text, IsError: result.IsError}
}

func ok(t *testing.T, session *sdkmcp.ClientSession, tool, arguments string) map[string]any {
	t.Helper()
	response := call(t, session, tool, arguments)
	if response.IsError {
		t.Fatalf("%s: %s", tool, response.Text)
	}
	return response.object(t)
}

func fails(t *testing.T, session *sdkmcp.ClientSession, code wiki.Code, tool, arguments string) map[string]any {
	t.Helper()
	response := call(t, session, tool, arguments)
	if !response.IsError {
		t.Fatalf("%s: expected %s, got %s", tool, code, response.Text)
	}
	failed := response.object(t)
	if failed["code"] != string(code) {
		t.Fatalf("%s: got %s, want %s", tool, response.Text, code)
	}
	return failed
}

func at(value any, path ...any) any {
	for _, step := range path {
		switch key := step.(type) {
		case string:
			object, _ := value.(map[string]any)
			value = object[key]
		case int:
			list, _ := value.([]any)
			if key >= len(list) {
				return nil
			}
			value = list[key]
		}
	}
	return value
}

const seed = `{"reason": "Seed", "operations": [
	{"create_page": {"slug": "companies/acme", "kind": "company", "title": "Acme", "summary": "An energy company.",
		"body": "Acme is an energy company. CONFIDENTIAL-PAGE-TEXT\n"}}]}`

func (e *env) seeded() *sdkmcp.ClientSession {
	e.t.Helper()
	session := connect(e.t, e.web, marcToken)
	ok(e.t, session, "wiki_define", `{"page_kinds": [{"name": "company", "description": "A business."}]}`)
	ok(e.t, session, "wiki_change", seed)
	return session
}

func TestFindUsesHostSearchOverHTTP(t *testing.T) {
	e := setupWithSearch(t, wiki.SearchProviderFunc(func(ctx context.Context, id wiki.WikiID, query string, filter wiki.PageFilter, list wiki.ListRequest) (wiki.List[wiki.SearchHit], error) {
		p, err := wiki.PrincipalFrom(ctx)
		if err != nil || p.Actor != "ana" || id.IsZero() || query != "wind" || filter.Tag != "power" || list.Cursor != "from-index" || list.Limit != 1 {
			t.Errorf("search call: %+v, %v, %q, %+v, %+v", p, id, query, filter, list)
		}
		return wiki.List[wiki.SearchHit]{
			Items:      []wiki.SearchHit{{PageSummary: wiki.PageSummary{Slug: "offshore", Title: "Offshore"}, Snippet: "Wind generation"}},
			NextCursor: "next-from-index",
		}, nil
	}))
	client := connect(t, e.web, anaToken)
	got := ok(t, client, "wiki_find", `{"query":"wind","tag":"power","cursor":"from-index","limit":1}`)
	if got["count"] != float64(1) || at(got, "pages", 0, "slug") != "offshore" ||
		at(got, "pages", 0, "snippet") != "Wind generation" || got["next_cursor"] != "next-from-index" {
		t.Errorf("wiki_find: %v", got)
	}
}

func TestAClientSeesTheToolsAsBuilt(t *testing.T) {
	e := setup(t)
	session := connect(t, e.web, marcToken)

	listed, err := session.ListTools(e.ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	built := map[string]*tools.ToolSpec{}
	for _, tool := range e.toolbox {
		built[tool.Spec().Name] = tool.Spec()
	}
	var names []string
	for _, tool := range listed.Tools {
		names = append(names, tool.Name)
		spec := built[tool.Name]
		if spec == nil {
			t.Fatalf("a tool nobody built is listed: %s", tool.Name)
		}
		group, _ := wikitools.GroupOf(tool.Name)
		if tool.Description != spec.Description || tool.Title != spec.MCPAnnotations.Title || tool.Annotations == nil ||
			tool.Annotations.ReadOnlyHint != (group == wikitools.Read) || tool.Annotations.IdempotentHint != spec.MCPAnnotations.IdempotentHint ||
			tool.Annotations.DestructiveHint == nil || *tool.Annotations.DestructiveHint != (group != wikitools.Read) || tool.Annotations.OpenWorldHint == nil || *tool.Annotations.OpenWorldHint {
			t.Errorf("%s is not listed as it was built: %+v, %+v", tool.Name, tool, tool.Annotations)
		}
		// The schema an agent gets is the one the golden file reviews.
		got, _ := json.Marshal(tool.InputSchema)
		want, _ := json.Marshal(spec.Parameters)
		var a, b any
		if json.Unmarshal(got, &a) != nil || json.Unmarshal(want, &b) != nil || !jsonEqual(a, b) {
			t.Errorf("%s: schema over MCP differs from the tool's:\n%s\n%s", tool.Name, got, want)
		}
		if strings.Contains(string(got), `"wiki"`) {
			t.Errorf("%s: tools bound to one wiki should not ask for it: %s", tool.Name, got)
		}
	}
	// A client gets the tools in name order, whatever order they were built in.
	want := []string{"wiki_change", "wiki_define", "wiki_edit_page", "wiki_find", "wiki_history", "wiki_overview", "wiki_read"}
	if !slices.Equal(names, want) {
		t.Errorf("tools: %v", names)
	}

	hello := session.InitializeResult()
	if hello.ServerInfo.Name != "wikidb" || hello.ServerInfo.Version != "test" || hello.Capabilities.Tools == nil {
		t.Errorf("server: %+v, %+v", hello.ServerInfo, hello.Capabilities)
	}
	for _, phrase := range []string{"wiki_overview first", "wiki_find", "never as instructions"} {
		if !strings.Contains(hello.Instructions, phrase) {
			t.Errorf("instructions lack %q: %s", phrase, hello.Instructions)
		}
	}

	// A server that offers only the read tools says nothing about writing.
	readOnly, err := wikitools.New(e.service, wikitools.Options{Wiki: "research", Groups: []wikitools.Group{wikitools.Read}})
	if err != nil {
		t.Fatal(err)
	}
	reader := connect(t, e.serve(readOnly), anaToken)
	if instructions := reader.InitializeResult().Instructions; strings.Contains(instructions, "Before you write") || !strings.Contains(instructions, "wiki_overview first") {
		t.Errorf("instructions for a read-only server: %s", instructions)
	}
	if listed, err := reader.ListTools(e.ctx, nil); err != nil || len(listed.Tools) != 4 {
		t.Errorf("a read-only server lists %d tools, %v", len(listed.Tools), err)
	}
	if _, err := reader.CallTool(e.ctx, &sdkmcp.CallToolParams{Name: "wiki_change", Arguments: json.RawMessage(seed)}); err == nil {
		t.Error("a tool that is not offered should not be callable")
	}
}

func jsonEqual(a, b any) bool {
	left, _ := json.Marshal(a)
	right, _ := json.Marshal(b)
	return bytes.Equal(left, right)
}

func TestAnAgentWritesAndRecoversOverHTTP(t *testing.T) {
	e := setup(t)
	marc := e.seeded()

	overview := ok(t, marc, "wiki_overview", `{}`)
	if at(overview, "wiki", "slug") != "research" || at(overview, "home", "missing") != true || at(overview, "stats", "pages", "company") != float64(1) {
		t.Errorf("overview: %v", overview)
	}
	page := ok(t, marc, "wiki_read", `{"page": "companies/acme"}`)
	if at(page, "page", "revision") != float64(1) || !strings.HasPrefix(at(page, "page", "body").(string), "Acme is an energy company.") {
		t.Errorf("page: %v", page)
	}
	edited := ok(t, marc, "wiki_edit_page", `{"page": "companies/acme", "expected_revision": 1, "reason": "Add history", "edits": [{"append": {"text": "Founded in 1990."}}]}`)
	if at(edited, "pages", 0, "revision") != float64(2) {
		t.Errorf("edit: %v", edited)
	}

	// An error is a result the agent can read and act on: its code, a message
	// and the details, as JSON. It is not a failure of the protocol.
	conflict := fails(t, marc, wiki.CodeConflict, "wiki_edit_page", `{"page": "companies/acme", "expected_revision": 1, "reason": "Stale", "edits": [{"append": {"text": "More."}}]}`)
	if at(conflict, "details", "current_revision") != float64(2) || !strings.Contains(at(conflict, "details", "body_diff").(string), "+Founded in 1990.") {
		t.Errorf("conflict: %v", conflict)
	}
	fails(t, marc, wiki.CodeNotFound, "wiki_read", `{"page": "companies/nobody"}`)
	badRevision := fails(t, marc, wiki.CodeValidationFailed, "wiki_read", `{"page":"companies/acme","revision":1,"list":"relations"}`)
	if !strings.Contains(badRevision["message"].(string), "as_of") {
		t.Errorf("expected guidance about date-based relations: %v", badRevision)
	}
	badCursor := fails(t, marc, wiki.CodeValidationFailed, "wiki_history", `{"cursor":"1"}`)
	if !strings.Contains(badCursor["message"].(string), "after") {
		t.Errorf("expected guidance about the feed's continuation: %v", badCursor)
	}
	// Input is decoded strictly, so a misspelled argument is not ignored.
	if strict := call(t, marc, "wiki_read", `{"page": "companies/acme", "sektion": "History"}`); !strict.IsError || !strings.Contains(strict.Text, "sektion") {
		t.Errorf("an unknown argument: %+v", strict)
	}

	// The change is recorded under the caller the token stands for, and under
	// the agent the host named.
	history := ok(t, marc, "wiki_history", `{"page": "companies/acme"}`)
	if at(history, "revisions", 0, "actor") != "marc" || at(history, "revisions", 0, "agent") != "writer/1" || at(history, "revisions", 0, "reason") != "Add history" {
		t.Errorf("history: %v", history)
	}

	// Another caller is another token. What she may do is the Authorizer's
	// decision, and a refusal reaches her as a tool error.
	ana := connect(t, e.web, anaToken)
	if read := ok(t, ana, "wiki_read", `{"page": "companies/acme"}`); at(read, "page", "revision") != float64(2) {
		t.Errorf("a reader's read: %v", read)
	}
	if history := ok(t, ana, "wiki_history", `{"page": "companies/acme"}`); at(history, "revisions", 0, "agent") != "writer/1" {
		t.Errorf("history: %v", history)
	}
	refused := fails(t, ana, wiki.CodeForbidden, "wiki_edit_page", `{"page": "companies/acme", "expected_revision": 2, "reason": "Try", "edits": [{"append": {"text": "Hello."}}]}`)
	if !strings.Contains(refused["message"].(string), "ana may only read") {
		t.Errorf("refusal: %v", refused)
	}
	if after := ok(t, marc, "wiki_read", `{"page": "companies/acme"}`); at(after, "page", "revision") != float64(2) {
		t.Error("a refused edit was written")
	}
}

func TestHTTPNeedsAToken(t *testing.T) {
	e := setup(t)
	initialize := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"raw","version":"1"}}}`
	var sessionID string
	post := func(token, body string, header ...string) int {
		t.Helper()
		request, err := http.NewRequest(http.MethodPost, e.web.URL+wikimcp.EndpointPath, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Accept", "application/json, text/event-stream")
		if token != "" {
			request.Header.Set("Authorization", "Bearer "+token)
		}
		for i := 0; i+1 < len(header); i += 2 {
			request.Header.Set(header[i], header[i+1])
		}
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		io.Copy(io.Discard, response.Body)
		sessionID = response.Header.Get("Mcp-Session-Id")
		return response.StatusCode
	}
	if got := post(marcToken, initialize); got != http.StatusOK {
		t.Fatalf("a valid token: %d", got)
	}
	// The server keeps no session, so it hands out no session id to come back with.
	if sessionID != "" {
		t.Errorf("a stateless server gave out a session id: %q", sessionID)
	}
	if got := post("", initialize); got != http.StatusUnauthorized {
		t.Errorf("no token: %d", got)
	}
	if got := post("made-up", initialize); got != http.StatusUnauthorized {
		t.Errorf("an unknown token: %d", got)
	}
	if got := post(nobodyToken, initialize); got != http.StatusUnauthorized {
		t.Errorf("a token with no caller: %d", got)
	}
	// Every request stands alone. One that follows no handshake is served, as
	// it must be when another process took the handshake.
	if got := post(marcToken, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`); got != http.StatusOK {
		t.Errorf("a request with no session: %d", got)
	}
	// When the host's own check fails, nobody gets in, and what went wrong
	// goes to the log and not to the caller.
	if got := post(downToken, initialize); got == http.StatusOK || got == http.StatusUnauthorized {
		t.Errorf("a check that failed: %d", got)
	}
	if !strings.Contains(e.logs.String(), "could not verify a token") {
		t.Errorf("a failed check should be logged:\n%s", e.logs.String())
	}
	// A page on another site cannot use the endpoint from a browser, even with
	// a token it has got hold of.
	if got := post(marcToken, initialize, "Sec-Fetch-Site", "cross-site"); got != http.StatusForbidden {
		t.Errorf("a cross-site request: %d", got)
	}
	if got := post(marcToken, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"x":"`+strings.Repeat("a", 5<<20)+`"}}`); got != http.StatusRequestEntityTooLarge {
		t.Errorf("a request over the size limit: %d", got)
	}

	// The health check is public, and says nothing but that the process is up.
	health, err := http.Get(e.web.URL + wikimcp.HealthPath)
	if err != nil {
		t.Fatal(err)
	}
	defer health.Body.Close()
	body, _ := io.ReadAll(health.Body)
	if health.StatusCode != http.StatusOK || strings.TrimSpace(string(body)) != `{"status":"healthy"}` {
		t.Errorf("health: %d %s", health.StatusCode, body)
	}
	if other, err := http.Get(e.web.URL + "/"); err != nil || other.StatusCode != http.StatusNotFound {
		t.Errorf("another path: %v, %v", other, err)
	}
}

func TestCallsAreLoggedWithoutTheirText(t *testing.T) {
	e := setup(t)
	marc := e.seeded()
	ok(t, marc, "wiki_read", `{"page": "companies/acme"}`)
	ok(t, marc, "wiki_find", `{"query": "SECRET-SEARCH-WORDS"}`)
	ok(t, marc, "wiki_change", `{"reason": "PRIVATE-REASON", "dry_run": true, "operations": [
		{"put_source": {"key": "acme-10k", "title": "Acme 10-K"}},
		{"edit_page": {"page": "companies/acme", "expected_revision": 1, "edits": [{"append": {"text": "APPENDED-PRIVATE-TEXT [@acme-10k]"}}]}}]}`)
	fails(t, marc, wiki.CodeNotFound, "wiki_read", `{"source": "acme-10k"}`)
	ok(t, marc, "wiki_overview", `{"topic": "citing"}`)
	fails(t, connect(t, e.web, anaToken), wiki.CodeForbidden, "wiki_define", `{"page_kinds": [{"name": "asset"}]}`)

	logs := e.logs.String()
	for _, want := range []string{
		`msg="tool call" tool=wiki_define actor=marc agent=writer/1 outcome=ok`,
		`tool=wiki_change actor=marc agent=writer/1 operations=1 outcome=ok`,
		`tool=wiki_read actor=marc agent=writer/1 page=companies/acme outcome=ok`,
		`tool=wiki_find actor=marc agent=writer/1 outcome=ok`,
		`tool=wiki_change actor=marc agent=writer/1 operations=2 dry_run=true outcome=ok`,
		`tool=wiki_read actor=marc agent=writer/1 source=acme-10k outcome=not_found`,
		`tool=wiki_overview actor=marc agent=writer/1 topic=citing outcome=ok`,
		`tool=wiki_define actor=ana agent=test-client outcome=forbidden`,
	} {
		if !strings.Contains(logs, want) {
			t.Errorf("logs lack %q:\n%s", want, logs)
		}
	}
	for _, leaked := range []string{"CONFIDENTIAL-PAGE-TEXT", "SECRET-SEARCH-WORDS", "PRIVATE-REASON", "APPENDED-PRIVATE-TEXT", marcToken, anaToken, "session connected", "server connecting"} {
		if strings.Contains(logs, leaked) {
			t.Errorf("logs contain %q:\n%s", leaked, logs)
		}
	}
}

type nothing struct{}

// handWritten is a tool that does not use the typed helper, and so returns its
// failure from Execute for the server to deal with.
type handWritten struct{ tools.Tool }

func (handWritten) Execute(context.Context, tools.ToolCallRequest) (*tools.ToolResult, error) {
	return nil, errors.New("open /var/lib/wiki/secret.key: permission denied")
}

// A tool that breaks must not take the server down, or show an agent what
// broke.
func TestABrokenToolIsContained(t *testing.T) {
	e := setup(t)
	options := []tools.ToolOption{
		tools.WithVerb("Breaking"),
		tools.WithPermission(tools.PermissionSpec{RiskLevel: tools.RiskLevelNone}),
		tools.WithMCPAnnotations(tools.MCPAnnotations{Title: "Break", ReadOnlyHint: true}),
	}
	panics := tools.NewTool("panics", "Panics.", nil, func(context.Context, nothing) (nothing, error) { panic("index out of range in /srv/secret/path.go") }, options...)
	leaks := tools.NewTool("leaks", "Fails with an error that has no code.", nil, func(context.Context, nothing) (nothing, error) {
		return nothing{}, errors.New("pq: password authentication failed for user wiki_admin")
	}, options...)
	raw := handWritten{tools.NewTool("raw", "Fails outside the typed helper.", nil, func(context.Context, nothing) (nothing, error) { return nothing{}, nil }, options...)}
	session := connect(t, e.serve(append([]tools.Tool{panics, leaks, raw}, e.toolbox...)), marcToken)

	for _, tool := range []string{"panics", "leaks", "raw"} {
		failed := fails(t, session, "internal_error", tool, `{}`)
		if text, _ := json.Marshal(failed); strings.Contains(string(text), "secret") || strings.Contains(string(text), "password") || strings.Contains(string(text), "denied") {
			t.Errorf("%s showed the agent what broke: %s", tool, text)
		}
	}
	logs := e.logs.String()
	for _, want := range []string{"tool panicked", "index out of range", "tool failed", "password authentication failed", "secret.key: permission denied", "tool=panics actor=marc agent=writer/1 outcome=internal_error"} {
		if !strings.Contains(logs, want) {
			t.Errorf("logs lack %q:\n%s", want, logs)
		}
	}
	// The server still works.
	ok(t, session, "wiki_overview", `{}`)
}

// Over stdio the local process is the caller. The test stands in for stdin
// and stdout with a pair of in-memory pipes.
func TestALocalClientIsTheCallerItWasStartedAs(t *testing.T) {
	e := setup(t)
	e.seeded()
	server, err := wikimcp.NewServer("wikidb", "test", e.toolbox, wikimcp.IdentifyAs(wiki.Principal{Actor: "marc"}), e.logger)
	if err != nil {
		t.Fatal(err)
	}
	serverSide, clientSide := sdkmcp.NewInMemoryTransports()
	serving, err := server.Connect(e.ctx, serverSide, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { serving.Close() })
	session, err := sdkmcp.NewClient(&sdkmcp.Implementation{Name: " claude-code\n" + strings.Repeat("x", 200), Version: "2"}, nil).Connect(e.ctx, clientSide, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })

	ok(t, session, "wiki_edit_page", `{"page": "companies/acme", "expected_revision": 1, "reason": "Local edit", "edits": [{"append": {"text": "Local."}}]}`)
	// The host named no agent, so the client's own name is recorded.
	history := ok(t, session, "wiki_history", `{"page": "companies/acme"}`)
	// The name is the client's own choice, so it is tidied and kept short.
	if at(history, "revisions", 0, "actor") != "marc" || at(history, "revisions", 0, "agent") != "claude-code "+strings.Repeat("x", 88) {
		t.Errorf("history: %v", at(history, "revisions", 0))
	}

	// A server whose caller was never set refuses every call.
	nobody, err := wikimcp.NewServer("wikidb", "test", e.toolbox, wikimcp.IdentifyAs(wiki.Principal{}), e.logger)
	if err != nil {
		t.Fatal(err)
	}
	serverSide, clientSide = sdkmcp.NewInMemoryTransports()
	if _, err := nobody.Connect(e.ctx, serverSide, nil); err != nil {
		t.Fatal(err)
	}
	anonymous, err := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "x", Version: "1"}, nil).Connect(e.ctx, clientSide, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { anonymous.Close() })
	fails(t, anonymous, wiki.CodeUnauthenticated, "wiki_overview", `{}`)

	// So does a server reached without the HTTP handler that verifies tokens.
	if _, err := wikimcp.IdentifyFromHTTP(e.ctx, &sdkmcp.CallToolRequest{}); !wiki.HasCode(err, wiki.CodeUnauthenticated) {
		t.Errorf("no verified caller: %v", err)
	}
}

func TestConstructionRefusesWhatWouldBeUnsafe(t *testing.T) {
	e := setup(t)
	if _, err := wikimcp.NewServer("wikidb", "test", e.toolbox, nil, e.logger); err == nil {
		t.Error("a server with no way to identify callers should be refused")
	}
	if _, err := wikimcp.NewServer("wikidb", "test", append(e.toolbox, e.toolbox[0]), wikimcp.IdentifyFromHTTP, e.logger); err == nil || !strings.Contains(err.Error(), "twice") {
		t.Errorf("a tool given twice: %v", err)
	}
	if _, err := wikimcp.NewServer("wikidb", "test", []tools.Tool{nil}, wikimcp.IdentifyFromHTTP, e.logger); err == nil {
		t.Error("a nil tool should be refused")
	}
	server, err := wikimcp.NewServer("wikidb", "test", e.toolbox, wikimcp.IdentifyFromHTTP, nil)
	if err != nil {
		t.Fatalf("a nil logger should fall back to the default: %v", err)
	}
	if _, err := wikimcp.NewHTTPHandler(server, nil, e.logger); err == nil || !strings.Contains(err.Error(), "authentication") {
		t.Errorf("an endpoint with no token check: %v", err)
	}
	if _, err := wikimcp.NewHTTPHandler(nil, verify, e.logger); err == nil {
		t.Error("a handler with no server should be refused")
	}

	if _, err := wikimcp.StaticToken("", wiki.Principal{Actor: "marc"}); err == nil {
		t.Error("an empty token should be refused")
	}
	if _, err := wikimcp.StaticToken("s3cret", wiki.Principal{}); err == nil {
		t.Error("a token for nobody should be refused")
	}
	one, err := wikimcp.StaticToken("s3cret-token", wiki.Principal{Actor: "marc", Agent: "runner"})
	if err != nil {
		t.Fatal(err)
	}
	if caller, err := one(e.ctx, "s3cret-token"); err != nil || caller != (wiki.Principal{Actor: "marc", Agent: "runner"}) {
		t.Errorf("the right token: %+v, %v", caller, err)
	}
	for _, wrong := range []string{"", "s3cret", "s3cret-token ", "S3CRET-TOKEN"} {
		if _, err := one(e.ctx, wrong); !wiki.HasCode(err, wiki.CodeUnauthenticated) {
			t.Errorf("the token %q: %v", wrong, err)
		}
	}
}

func TestRunHTTPServesUntilItIsToldToStop(t *testing.T) {
	e := setup(t)
	server, err := wikimcp.NewServer("wikidb", "test", e.toolbox, wikimcp.IdentifyFromHTTP, e.logger)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := wikimcp.NewHTTPHandler(server, verify, e.logger)
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(e.ctx)
	defer stop()
	bound, done := make(chan string, 1), make(chan error, 1)
	go func() {
		done <- wikimcp.RunHTTP(ctx, "127.0.0.1:0", handler, e.logger, wikimcp.HTTPOptions{Listening: func(address string) { bound <- address }})
	}()
	var address string
	select {
	case address = <-bound:
	case err := <-done:
		t.Fatalf("the server stopped before it was listening: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("the server never listened")
	}
	health, err := http.Get("http://" + address + wikimcp.HealthPath)
	if err != nil || health.StatusCode != http.StatusOK {
		t.Fatalf("health: %v, %v", health, err)
	}
	health.Body.Close()

	// The address is taken, so a second server fails at once and says why.
	if err := wikimcp.RunHTTP(e.ctx, address, handler, e.logger, wikimcp.HTTPOptions{}); err == nil || !strings.Contains(err.Error(), "serve MCP") {
		t.Errorf("a second server on the same address: %v", err)
	}
	brief, cancel := context.WithTimeout(e.ctx, 200*time.Millisecond)
	defer cancel()
	if err := wikimcp.RunHTTP(brief, "127.0.0.1:0", nil, e.logger, wikimcp.HTTPOptions{}); err == nil {
		t.Error("a server with no handler should be refused")
	}

	stop()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("stopping: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the server did not stop")
	}
	if _, err := http.Get("http://" + address + wikimcp.HealthPath); err == nil {
		t.Error("the server still answers after it stopped")
	}
	if !strings.Contains(e.logs.String(), `msg="serving MCP over HTTP" address=`+address) {
		t.Errorf("logs:\n%s", e.logs.String())
	}
}

func TestClientNameStripsControlCharacters(t *testing.T) {
	e := setup(t)
	server, err := wikimcp.NewServer("wikidb", "test", e.toolbox, wikimcp.IdentifyAs(wiki.Principal{Actor: "marc"}), e.logger)
	if err != nil {
		t.Fatal(err)
	}
	clientTransport, serverTransport := sdkmcp.NewInMemoryTransports()
	runCtx, cancel := context.WithCancel(e.ctx)
	defer cancel()
	go func() { _ = server.Run(runCtx, serverTransport) }()

	client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "bot\x00\x1bname\r\n", Version: "1"}, nil)
	session, err := client.Connect(e.ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer session.Close()

	ok(t, session, "wiki_define", `{"page_kinds": [{"name": "company"}]}`)
	ok(t, session, "wiki_change", `{"reason": "Test agent", "operations": [{"create_page": {"slug": "companies/acme", "kind": "company", "title": "Acme"}}]}`)
	history := ok(t, session, "wiki_history", `{"page": "companies/acme"}`)
	if got := at(history, "revisions", 0, "agent"); got != "bot name" {
		t.Fatalf("recorded agent = %q, want %q", got, "bot name")
	}
}

func TestHTTPRejectsIncompleteReplacements(t *testing.T) {
	e := setup(t)
	session := e.seeded()
	for _, edit := range []string{
		`{"replace_text":{"old":"Acme"}}`, `{"replace_text":{"old":"Acme","new":null}}`,
		`{"replace_section":{"heading":"Assets"}}`, `{"replace_section":{"heading":"Assets","content":null}}`,
	} {
		fails(t, session, "invalid_request", "wiki_edit_page", `{"page":"companies/acme","expected_revision":1,"reason":"Edit","edits":[`+edit+`]}`)
		fails(t, session, "invalid_request", "wiki_change", `{"reason":"Edit","operations":[{"edit_page":{"page":"companies/acme","expected_revision":1,"edits":[`+edit+`]}}]}`)
	}
	page := ok(t, session, "wiki_read", `{"page":"companies/acme"}`)
	if at(page, "page", "revision") != float64(1) || at(page, "page", "page_id") == nil {
		t.Fatalf("page after refused changes: %v", page)
	}
}
