package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mhpenta/wikidb/store/sqlite"
	"github.com/mhpenta/wikidb/wiki"
)

// output collects what a command writes while the test reads it.
type output struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (o *output) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.buffer.Write(p)
}

func (o *output) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.buffer.String()
}

// command runs one command to its end, as main does.
func command(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errs output
	code = Run(context.Background(), args, &out, &errs)
	return code, out.String(), errs.String()
}

func succeed(t *testing.T, args ...string) (stdout, stderr string) {
	t.Helper()
	code, stdout, stderr := command(t, args...)
	if code != 0 {
		t.Fatalf("wikidb %s failed:\n%s", strings.Join(args, " "), stderr)
	}
	return stdout, stderr
}

// refuse runs a command that must fail, and returns what it said.
func refuse(t *testing.T, want string, args ...string) string {
	t.Helper()
	code, _, stderr := command(t, args...)
	if code != 1 || !strings.Contains(stderr, want) {
		t.Errorf("wikidb %s: exit %d, want a failure that says %q:\n%s", strings.Join(args, " "), code, want, stderr)
	}
	return stderr
}

const vocabulary = `{
	"page_kinds": [{"name": "company", "description": "A business."}, {"name": "asset"}],
	"relation_types": [{"name": "owns", "inverse_label": "owned_by", "from_kinds": ["company"], "to_kinds": ["asset"]}]
}`

func write(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func TestMigrateAndDefine(t *testing.T) {
	db := filepath.Join(t.TempDir(), "wiki.db")
	if stdout, _ := succeed(t, "migrate", "--db", db); !strings.Contains(stdout, "up to date") {
		t.Errorf("migrate: %s", stdout)
	}
	// The database can also be named in the environment, to keep a password
	// out of the process list.
	t.Setenv(databaseVariable, db)
	succeed(t, "migrate")

	stdout, _ := succeed(t, "define", "--wiki", "research", "--wiki-name", "Research", "--actor", "marc", "--file", write(t, "vocabulary.json", vocabulary))
	for _, want := range []string{"defined the page kind company", "defined the page kind asset", "defined the relation type owns"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("define lacks %q: %s", want, stdout)
		}
	}
	// Defining again replaces, and the wiki is not made twice.
	succeed(t, "define", "--wiki", "research", "--file", write(t, "vocabulary.json", vocabulary))

	ctx := context.Background()
	store, err := sqlite.Open(ctx, db, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	made, err := store.WikiBySlug(ctx, "research")
	if err != nil || made.Name != "Research" {
		t.Fatalf("the wiki: %+v, %v", made, err)
	}
	kinds, _ := store.InWiki(made.ID).PageKinds(ctx)
	types, _ := store.InWiki(made.ID).RelationTypes(ctx)
	if len(kinds) != 2 || len(types) != 1 || types[0].InverseLabel != "owned_by" {
		t.Errorf("vocabulary: %+v, %+v", kinds, types)
	}
	if wikis, _ := store.ListWikis(ctx, wiki.ListRequest{}); len(wikis.Items) != 1 {
		t.Errorf("wikis: %+v", wikis.Items)
	}

	// A definition the service refuses is reported with its name, which the
	// service's own message does not always give.
	refuse(t, `page kind "asset": validation_failed: the properties schema`, "define", "--wiki", "research",
		"--file", write(t, "bad.json", `{"page_kinds": [{"name": "asset", "properties_schema": {"type": "strng"}}]}`))
	refuse(t, `relation type "leases": validation_failed`, "define", "--wiki", "research",
		"--file", write(t, "bad.json", `{"relation_types": [{"name": "leases", "properties_schema": {"type": "strng"}}]}`))
}

// Whatever is wrong with a command is found before the database is opened, so
// a mistake changes nothing and makes no file.
func TestMistakesChangeNothing(t *testing.T) {
	t.Setenv(databaseVariable, "")
	t.Setenv(tokenVariable, "")
	db := filepath.Join(t.TempDir(), "wiki.db")
	tokens := filepath.Join(t.TempDir(), "token.txt")

	refuse(t, "a command is required")
	refuse(t, `unknown command "start"`, "start", "--db", db)
	refuse(t, "name the database", "migrate")
	refuse(t, "takes flags only", "migrate", "--db", db, "now")
	refuse(t, "flag provided but not defined", "migrate", "--db", db, "--wiki", "research")
	refuse(t, "--schema is for a Postgres database", "migrate", "--db", db, "--schema", "wiki")
	refuse(t, "cannot be a wiki's slug", "stdio", "--db", db, "--wiki", "My Wiki")

	refuse(t, "define needs --file", "define", "--db", db)
	refuse(t, "no such file", "define", "--db", db, "--file", filepath.Join(t.TempDir(), "missing.json"))
	refuse(t, `unknown field "kinds"`, "define", "--db", db, "--file", write(t, "typo.json", `{"kinds": []}`))
	refuse(t, "defines no page kinds", "define", "--db", db, "--file", write(t, "empty.json", `{}`))
	refuse(t, "unexpected data after the JSON value", "define", "--db", db, "--file", write(t, "two.json", vocabulary+"\n"+vocabulary))

	refuse(t, "serve needs a token", "serve", "--db", db)
	refuse(t, "--schema is for a Postgres database", "serve", "--db", db, "--schema", "wiki", "--token-file", tokens)
	refuse(t, "open sqlite", "serve", "--db", filepath.Join(t.TempDir(), "missing-dir", "wiki.db"), "--token-file", tokens)
	refuse(t, `"everything" is not a tool group`, "serve", "--db", db, "--token-file", tokens, "--groups", "read,everything")
	refuse(t, "names no tool group", "stdio", "--db", db, "--groups", " , ")
	refuse(t, "--addr", "serve", "--db", db, "--token-file", tokens, "--addr", "8080")
	refuse(t, "no such file", "stdio", "--db", db, "--conventions", filepath.Join(t.TempDir(), "missing.md"))
	if said := refuse(t, "needs at least 24", "serve", "--db", db, "--token-file", write(t, "weak.txt", "hunter2\n")); strings.Contains(said, "hunter2") {
		t.Errorf("a refused token should not be repeated: %s", said)
	}
	refuse(t, "holds a space", "serve", "--db", db, "--token-file", write(t, "spaced.txt", "a token with spaces in it, long enough"))
	t.Setenv(tokenVariable, "short")
	refuse(t, "$WIKIDB_TOKEN has 5 characters", "serve", "--db", db)

	if exists(db) {
		t.Error("a refused command made the database")
	}
	if exists(tokens) {
		t.Error("a refused command made the token file")
	}

	// Help is not a failure.
	for _, args := range [][]string{{"help"}, {"--help"}, {"serve", "-h"}} {
		if code, stdout, stderr := command(t, args...); code != 0 || !strings.Contains(stdout+stderr, "usage: wikidb") {
			t.Errorf("wikidb %v: exit %d\n%s%s", args, code, stdout, stderr)
		}
	}
	if code, stdout, _ := command(t, "version"); code != 0 || strings.TrimSpace(stdout) != "wikidb "+serverVersion {
		t.Errorf("version: %d %q", code, stdout)
	}
}

func TestNoMigrateRefusesADatabaseThatIsBehind(t *testing.T) {
	db := filepath.Join(t.TempDir(), "wiki.db")
	file := write(t, "vocabulary.json", vocabulary)
	if code, _, stderr := command(t, "define", "--db", db, "--no-migrate", "--file", file); code != 1 || stderr == "" {
		t.Errorf("a database with no tables: exit %d, %s", code, stderr)
	}
	succeed(t, "migrate", "--db", db)
	succeed(t, "define", "--db", db, "--no-migrate", "--file", file)

	// This database already supports define, but lacks the passages migration.
	old := firstSchemaDB(t)
	refuse(t, "002_passages.sql is pending", "define", "--db", old, "--wiki", "new-wiki", "--no-migrate", "--file", file)
	// Inspect the legacy schema directly. The current store expects the
	// vocabulary counter added by migration 003.
	reader, err := sql.Open("sqlite", "file:"+old+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	var count int
	if err := reader.QueryRow("SELECT count(*) FROM wikis WHERE slug = 'new-wiki'").Scan(&count); err != nil || count != 0 {
		t.Fatalf("refused define left %d wikis: %v", count, err)
	}
}

type bearer struct{ token string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(r)
}

func call(t *testing.T, session *sdkmcp.ClientSession, tool, arguments string) map[string]any {
	t.Helper()
	result, err := session.CallTool(context.Background(), &sdkmcp.CallToolParams{Name: tool, Arguments: json.RawMessage(arguments)})
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	text := result.Content[0].(*sdkmcp.TextContent).Text
	if result.IsError {
		t.Fatalf("%s: %s", tool, text)
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(text), &decoded); err != nil {
		t.Fatalf("%s: %q: %v", tool, text, err)
	}
	return decoded
}

func toolNames(t *testing.T, session *sdkmcp.ClientSession) []string {
	t.Helper()
	listed, err := session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range listed.Tools {
		names = append(names, tool.Name)
	}
	return names
}

const addAcme = `{"reason": "Add Acme", "operations": [{"create_page": {"slug": "companies/acme", "kind": "company", "title": "Acme", "body": "An energy company."}}]}`

// serve starts the server as main would and returns its endpoint, and a
// function that stops it and returns its exit code and logs.
func serve(t *testing.T, args ...string) (endpoint string, stop func() (int, string)) {
	t.Helper()
	return startHTTP(t, "serve", args...)
}

func startHTTP(t *testing.T, name string, args ...string) (endpoint string, stop func() (int, string)) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	var out, errs output
	done := make(chan int, 1)
	go func() { done <- Run(ctx, append([]string{name}, args...), &out, &errs) }()
	stop = func() (int, string) {
		cancel()
		select {
		case code := <-done:
			return code, errs.String()
		case <-time.After(15 * time.Second):
			t.Fatal("the server did not stop")
			return 0, ""
		}
	}
	t.Cleanup(func() { cancel() })
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if _, after, found := strings.Cut(out.String(), " at "); found && strings.HasSuffix(after, "\n") {
			return strings.TrimSpace(after), stop
		}
		select {
		case code := <-done:
			t.Fatalf("the server stopped with %d before it listened:\n%s", code, errs.String())
		case <-time.After(20 * time.Millisecond):
		}
	}
	t.Fatalf("the server never listened:\n%s", errs.String())
	return "", nil
}

func connect(t *testing.T, endpoint, token string) (*sdkmcp.ClientSession, error) {
	t.Helper()
	client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "test-client", Version: "1"}, nil)
	session, err := client.Connect(context.Background(), &sdkmcp.StreamableClientTransport{
		Endpoint: endpoint, HTTPClient: &http.Client{Transport: bearer{token}},
	}, nil)
	if err == nil {
		t.Cleanup(func() { session.Close() })
	}
	return session, err
}

func TestServeOverHTTP(t *testing.T) {
	t.Setenv(tokenVariable, "")
	dir := t.TempDir()
	db, tokens := filepath.Join(dir, "wiki.db"), filepath.Join(dir, "token.txt")
	succeed(t, "define", "--db", db, "--wiki", "research", "--file", write(t, "vocabulary.json", vocabulary))
	conventions := write(t, "conventions.md", "Cite every number.\n")

	endpoint, stop := serve(t, "--db", db, "--wiki", "research", "--addr", "127.0.0.1:0", "--token-file", tokens, "--actor", "marc", "--conventions", conventions)
	if !strings.HasPrefix(endpoint, "http://127.0.0.1:") || !strings.HasSuffix(endpoint, "/mcp") || strings.Contains(endpoint, defaultAddress) {
		t.Fatalf("endpoint: %q", endpoint)
	}

	// The first run made a token that only its owner can read.
	content, err := os.ReadFile(tokens)
	if err != nil {
		t.Fatal(err)
	}
	token := strings.TrimSpace(string(content))
	if info, _ := os.Stat(tokens); len(token) != 64 || info.Mode().Perm() != 0o600 {
		t.Errorf("the token file: %d characters, mode %v", len(token), info.Mode().Perm())
	}

	if _, err := connect(t, endpoint, "not-the-token-not-the-token-not"); err == nil {
		t.Error("a client with the wrong token connected")
	}
	session, err := connect(t, endpoint, token)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	// By default an agent can read and write, and cannot change the vocabulary.
	if names := toolNames(t, session); !slices.Equal(names, []string{"wiki_change", "wiki_edit_page", "wiki_find", "wiki_history", "wiki_overview", "wiki_read"}) {
		t.Errorf("tools: %v", names)
	}
	if hello := session.InitializeResult(); hello.ServerInfo.Name != "wikidb" || hello.ServerInfo.Version != serverVersion {
		t.Errorf("server: %+v", hello.ServerInfo)
	}
	overview := call(t, session, "wiki_overview", `{}`)
	if at(overview, "wiki", "slug") != "research" || overview["conventions"] != "Cite every number." || len(overview["page_kinds"].([]any)) != 2 {
		t.Errorf("overview: %v", overview)
	}
	call(t, session, "wiki_change", addAcme)
	history := call(t, session, "wiki_history", `{"page": "companies/acme"}`)
	if at(history, "revisions", 0, "actor") != "marc" || at(history, "revisions", 0, "agent") != "test-client" {
		t.Errorf("history: %v", history)
	}

	code, logs := stop()
	if code != 0 {
		t.Errorf("stopping: exit %d\n%s", code, logs)
	}
	for _, want := range []string{`msg="made a new token"`, `msg="tool call" tool=wiki_change actor=marc agent=test-client operations=1 outcome=ok`} {
		if !strings.Contains(logs, want) {
			t.Errorf("logs lack %q:\n%s", want, logs)
		}
	}
	if strings.Contains(logs, token) || strings.Contains(logs, "can be reached from other machines") {
		t.Errorf("logs:\n%s", logs)
	}

	// The next run keeps the token and the wiki. Offered the admin tools and
	// nothing to write with, the agent sees exactly those.
	endpoint, stop = serve(t, "--db", db, "--wiki", "research", "--addr", "127.0.0.1:0", "--token-file", tokens, "--groups", "read, admin")
	again, err := connect(t, endpoint, token)
	if err != nil {
		t.Fatalf("the token should still work: %v", err)
	}
	if names := toolNames(t, again); !slices.Equal(names, []string{"wiki_define", "wiki_find", "wiki_history", "wiki_overview", "wiki_read"}) {
		t.Errorf("tools: %v", names)
	}
	if page := call(t, again, "wiki_read", `{"page": "companies/acme"}`); at(page, "page", "body") != "An energy company." {
		t.Errorf("the page after a restart: %v", page)
	}
	if _, logs := stop(); strings.Contains(logs, "made a new token") || strings.Contains(logs, "made a new wiki") {
		t.Errorf("the second run should reuse the token and the wiki:\n%s", logs)
	}

	// A token from the environment works when no file is named, and a file
	// others can read is pointed out.
	if err := os.Chmod(tokens, 0o644); err != nil {
		t.Fatal(err)
	}
	envToken := rand.Text()
	t.Setenv(tokenVariable, envToken)
	endpoint, stop = serve(t, "--db", db, "--wiki", "research", "--addr", "127.0.0.1:0")
	if _, err := connect(t, endpoint, envToken); err != nil {
		t.Errorf("the token from the environment: %v", err)
	}
	if _, err := connect(t, endpoint, token); err == nil {
		t.Error("the token file was used though it was not named")
	}
	stop()
	// A named file wins over the environment.
	endpoint, stop = serve(t, "--db", db, "--wiki", "research", "--addr", "127.0.0.1:0", "--token-file", tokens)
	if _, err := connect(t, endpoint, token); err != nil {
		t.Errorf("the token in the file: %v", err)
	}
	if _, err := connect(t, endpoint, envToken); err == nil {
		t.Error("the environment's token was used though a file was named")
	}
	if _, logs := stop(); !strings.Contains(logs, "can be read by other users") {
		t.Errorf("a token file others can read should be pointed out:\n%s", logs)
	}
}

// A fresh database and a wiki nobody made yet are enough to start.
func TestServeStartsFromNothing(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "wiki.db")
	endpoint, stop := serve(t, "--db", db, "--addr", "localhost:0", "--token-file", filepath.Join(dir, "token.txt"), "--groups", "read,write,admin")
	content, _ := os.ReadFile(filepath.Join(dir, "token.txt"))
	session, err := connect(t, endpoint, strings.TrimSpace(string(content)))
	if err != nil {
		t.Fatal(err)
	}
	call(t, session, "wiki_define", `{"page_kinds": [{"name": "company"}]}`)
	call(t, session, "wiki_change", addAcme)
	if overview := call(t, session, "wiki_overview", `{}`); at(overview, "wiki", "slug") != defaultWiki || at(overview, "stats", "pages", "company") != float64(1) {
		t.Errorf("overview: %v", overview)
	}
	if _, logs := stop(); !strings.Contains(logs, `msg="made a new wiki" wiki=wiki`) {
		t.Errorf("logs:\n%s", logs)
	}
}

// Serving beyond this machine is allowed, since the token is a real secret, but
// the operator is told that the traffic is not encrypted.
func TestServingBeyondThisMachineIsPointedOut(t *testing.T) {
	t.Setenv(tokenVariable, rand.Text())
	prepare := func(address string) string {
		t.Helper()
		var logs output
		_, err := prepareServe(options{wiki: "research", actor: "marc", groups: "read", address: address}, &logs, slog.New(slog.NewTextHandler(&logs, nil)))
		if err != nil {
			t.Fatal(err)
		}
		return logs.String()
	}
	if logs := prepare("0.0.0.0:8080"); !strings.Contains(logs, "can be reached from other machines") || !strings.Contains(logs, "TLS") {
		t.Errorf("an address every machine can reach:\n%s", logs)
	}
	if logs := prepare(":8080"); !strings.Contains(logs, "can be reached from other machines") {
		t.Errorf("an address with no host:\n%s", logs)
	}
	if logs := prepare("[::1]:8080"); logs != "" {
		t.Errorf("this machine only:\n%s", logs)
	}
}

func TestLoopback(t *testing.T) {
	for host, want := range map[string]bool{"127.0.0.1": true, "localhost": true, "LOCALHOST": true, "::1": true, "": false, "0.0.0.0": false, "192.168.1.5": false, "example.com": false} {
		if loopback(host) != want {
			t.Errorf("loopback(%q) = %v", host, !want)
		}
	}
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

// The real program, started the way an MCP client starts it, with real pipes
// for stdin and stdout.
func TestStdioAsAClientRunsIt(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary")
	}
	dir := t.TempDir()
	binary := filepath.Join(dir, "wikidb")
	if built, err := exec.Command("go", "build", "-o", binary, "../../cmd/wikidb").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, built)
	}
	db := filepath.Join(dir, "wiki.db")
	if defined, err := exec.Command(binary, "define", "--db", db, "--file", write(t, "vocabulary.json", vocabulary)).CombinedOutput(); err != nil {
		t.Fatalf("define: %v\n%s", err, defined)
	}

	var logs output
	process := exec.Command(binary, "stdio", "--db", db, "--actor", "marc")
	process.Stderr = &logs
	client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "claude-code", Version: "2"}, nil)
	session, err := client.Connect(context.Background(), &sdkmcp.CommandTransport{Command: process}, nil)
	if err != nil {
		t.Fatalf("connect: %v\n%s", err, logs.String())
	}
	if names := toolNames(t, session); len(names) != 6 {
		t.Errorf("tools: %v", names)
	}
	if hello := session.InitializeResult(); hello.ServerInfo.Name != "wikidb" || !strings.Contains(hello.Instructions, "wiki_overview first") {
		t.Errorf("server: %+v, %s", hello.ServerInfo, hello.Instructions)
	}
	call(t, session, "wiki_change", addAcme)
	call(t, session, "wiki_edit_page", `{"page": "companies/acme", "expected_revision": 1, "reason": "Add history", "edits": [{"append": {"text": "Founded in 1990."}}]}`)
	history := call(t, session, "wiki_history", `{"page": "companies/acme"}`)
	if at(history, "revisions", 0, "actor") != "marc" || at(history, "revisions", 0, "agent") != "claude-code" || at(history, "revisions", 0, "number") != float64(2) {
		t.Errorf("history: %v", at(history, "revisions", 0))
	}

	// When the client hangs up, the program ends on its own and without a
	// failure. Its logs went to stderr, since stdout carried the protocol.
	if err := session.Close(); err != nil {
		t.Errorf("close: %v", err)
	}
	if state := process.ProcessState; state == nil || state.ExitCode() != 0 {
		t.Errorf("the program should exit cleanly once its client is gone: %v\n%s", state, logs.String())
	}
	for _, want := range []string{`msg="serving MCP over stdio" wiki=wiki actor=marc`, `tool=wiki_edit_page actor=marc agent=claude-code page=companies/acme outcome=ok`} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("logs lack %q:\n%s", want, logs.String())
		}
	}

	// What it wrote is in the database for the next program to read.
	store, err := sqlite.Open(context.Background(), db, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	made, err := store.WikiBySlug(context.Background(), defaultWiki)
	if err != nil {
		t.Fatal(err)
	}
	if page, err := store.InWiki(made.ID).PageBySlug(context.Background(), "companies/acme"); err != nil || page.Revision != 2 {
		t.Errorf("the page: %+v, %v", page, err)
	}
}

// The same commands work on Postgres, in a schema of their own.
func TestPostgres(t *testing.T) {
	url := os.Getenv("WIKIDB_TEST_POSTGRES_URL")
	if url == "" {
		t.Skip("set WIKIDB_TEST_POSTGRES_URL to run this on Postgres")
	}
	id, _ := wiki.NewID[wiki.ChangeID]()
	schema := "wikidb_runner_" + strings.ReplaceAll(id.String(), "-", "")
	t.Cleanup(func() {
		admin, err := pgx.Connect(context.Background(), url)
		if err != nil {
			t.Errorf("drop test schema: %v", err)
			return
		}
		defer admin.Close(context.Background())
		if _, err := admin.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+schema+" CASCADE"); err != nil {
			t.Errorf("drop test schema: %v", err)
		}
	})
	t.Setenv(databaseVariable, url)
	succeed(t, "migrate", "--schema", schema)
	admin, err := pgx.Connect(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(context.Background())
	var tables int
	if err := admin.QueryRow(context.Background(), "SELECT count(*) FROM information_schema.tables WHERE table_schema = $1", schema).Scan(&tables); err != nil || tables == 0 {
		t.Fatalf("the tables should be in the schema that was named: %d, %v", tables, err)
	}
	succeed(t, "define", "--schema", schema, "--wiki", "research", "--file", write(t, "vocabulary.json", vocabulary))

	tokens := filepath.Join(t.TempDir(), "token.txt")
	endpoint, stop := serve(t, "--schema", schema, "--wiki", "research", "--addr", "127.0.0.1:0", "--token-file", tokens, "--actor", "marc")
	content, _ := os.ReadFile(tokens)
	session, err := connect(t, endpoint, strings.TrimSpace(string(content)))
	if err != nil {
		t.Fatal(err)
	}
	call(t, session, "wiki_change", addAcme)
	if page := call(t, session, "wiki_read", `{"page": "companies/acme"}`); at(page, "page", "revision") != float64(1) {
		t.Errorf("page: %v", page)
	}
	if code, logs := stop(); code != 0 || strings.Contains(logs, url) {
		t.Errorf("stopping: exit %d\n%s", code, logs)
	}
}
