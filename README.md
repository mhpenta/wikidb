# wikidb

`wikidb` is a Go library for embedding a structured, auditable wiki database as durable memory for LLM agents. Pages have revision history, JSON Schema-validated kinds, source and passage citations, Markdown links, and typed temporal relations. Multiple page and relation edits commit atomically over a shared SQLite or PostgreSQL engine.

```sh
go get github.com/mhpenta/wikidb
```

## Embed as a Go library

Wire a storage backend (`store/sqlite` or `store/postgres`) into [`wiki.Service`](wiki/service.go) with your own `Authorizer` (and optional `SourceResolver`), then expose the tools directly to your agent loop via [`wikitools`](wikitools/wikitools.go) or over MCP via [`wikimcp`](wikimcp/wikimcp.go):

```go
store, err := sqlite.Open(ctx, "wiki.sqlite", sqlite.Options{})
if err != nil {
	return err
}
defer store.Close()

if err := store.Migrate(ctx); err != nil {
	return err
}

svc, err := wiki.New(store, wiki.Options{Authorizer: wiki.AllowAll})
if err != nil {
	return err
}

toolbox, err := wikitools.New(svc, wikitools.Options{Wiki: "research"})
```

- [`wiki`](wiki/service.go) — domain model, validation, planner, and `Service` API (`Overview`, `Find`, `Read`, `History`, `Apply`, `DefinePageKind`, `DefineRelationType`).
- [`store/sqlite`](store/sqlite/) & [`store/postgres`](store/postgres/) — storage backends sharing the [transactional commit engine](internal/engine/commit.go) and [conformance suite](store/storetest/storetest.go).
- [`wikitools`](wikitools/tools.go) & [`wikimcp`](wikimcp/wikimcp.go) — agent tool definitions (`wiki_overview`, `wiki_find`, `wiki_read`, `wiki_history`, `wiki_edit_page`, `wiki_change`, `wiki_define`) and MCP stdio/HTTP server.
- [`wikiui`](wikiui/page.go) — embeddable Gomponents fragments and styles for rendering wiki pages, citations, and diffs.

## Standalone CLI

[`cmd/wikidb`](cmd/wikidb/main.go) is a small reference CLI for running a local wiki, serving MCP (`stdio` or HTTP `serve`), and opening the read-only viewer (`view`). Requires Go 1.27.4+:

```sh
demo_dir=$(mktemp -d)
export WIKIDB_DB="$demo_dir/wiki.sqlite"
echo '{"page_kinds":[{"name":"note","description":"A research note."}]}' > "$demo_dir/kinds.json"
go run ./cmd/wikidb define --file "$demo_dir/kinds.json"
go run ./cmd/wikidb view --addr 127.0.0.1:0
```

To point an MCP client at that database, launch `go run ./cmd/wikidb stdio --db <path>` (or `serve` for HTTP `/mcp` with a bearer token).

## Testing & guide

Run `go test ./...` for the SQLite suite, or set `WIKIDB_TEST_POSTGRES_URL` to run the PostgreSQL conformance tests as well. See the [agent guide](guide/topics/getting-started.md) for how agents find, cite, link, and edit pages.
