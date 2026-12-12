package sqlite

import (
	"context"
	"database/sql"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mhpenta/wikidb/internal/engine"
	"github.com/mhpenta/wikidb/store/internal/upgradetest"
	"github.com/mhpenta/wikidb/wiki"
)

// A database written before passages existed is brought up to date in place,
// and what it held reads as it did.
func TestUpgradeFromTheFirstSchema(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "wiki.db")
	all, err := engine.LoadMigrations(migrations, "migrations")
	if err != nil || len(all) < 2 {
		t.Fatalf("migrations: %d, %v", len(all), err)
	}

	writer, err := open(ctx, path, url.Values{"_txlock": {"immediate"}}, DefaultBusyTimeout, 1)
	if err != nil {
		t.Fatal(err)
	}
	old := &backend{queries: newQueries(writer), reader: writer, writer: writer}
	if err := old.migrate(ctx, all[:1]); err != nil {
		t.Fatal(err)
	}
	if err := old.withTx(ctx, func(tx *sql.Tx) error {
		return upgradetest.SeedFirstSchema(ctx, firstSchemaQueries{newQueries(tx), tx})
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.ExecContext(ctx, "SELECT count(*) FROM passages"); err == nil {
		t.Fatal("the first schema should have no passages table")
	}
	var oldKey int64
	if err := writer.QueryRow("SELECT rowid FROM page_search WHERE names='Acme'").Scan(&oldKey); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	store, err := Open(ctx, path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	reader, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	checkKey := func() {
		t.Helper()
		var id int64
		if err := reader.QueryRow(`SELECT search_id FROM page_search_keys k JOIN page_search s ON s.rowid=k.search_id
			WHERE s.names='Acme' AND k.page_id=s.page_id AND k.wiki_id=s.wiki_id`).Scan(&id); err != nil || id != oldKey {
			t.Fatalf("expected legacy FTS key %d, got %d: %v", oldKey, id, err)
		}
	}
	checkKey()
	upgradetest.Upgraded(t, store)
	checkKey()
}

// The original FTS writer predates the mapping table. Seed real legacy
// search rows so the migration has to preserve them.
type firstSchemaQueries struct {
	queries
	tx *sql.Tx
}

func (q firstSchemaQueries) PutPageSearch(ctx context.Context, w wiki.WikiID, page wiki.PageID, names, summary, body string) error {
	if _, err := q.tx.ExecContext(ctx, "DELETE FROM page_search WHERE wiki_id=? AND page_id=?", w.String(), page.String()); err != nil {
		return err
	}
	_, err := q.tx.ExecContext(ctx, "INSERT INTO page_search(names,summary,body,wiki_id,page_id) VALUES(?,?,?,?,?)",
		names, summary, body, w.String(), page.String())
	return err
}

func TestSearchKeysSurviveVacuumAndRebuild(t *testing.T) {
	f := newFixture(t)
	first := f.page(f.wiki, page{slug: "one", kind: "asset", title: "One", body: "previousword"})
	f.page(f.wiki, page{slug: "two", kind: "asset", title: "Two", body: "untouchedword"})
	key := func() int64 {
		var id int64
		f.must(f.db.QueryRow(`SELECT k.search_id FROM page_search_keys k JOIN page_search s ON s.rowid=k.search_id
			WHERE k.wiki_id=? AND k.page_id=? AND k.page_id=s.page_id AND k.wiki_id=s.wiki_id`, f.wiki, first).Scan(&id))
		return id
	}
	original := key()
	w, err := wiki.ParseID[wiki.WikiID](f.wiki)
	f.must(err)
	id, err := wiki.ParseID[wiki.PageID](first)
	f.must(err)
	q := newQueries(f.db)
	for i, stmt := range []string{"VACUUM", "INSERT INTO page_search(page_search) VALUES('rebuild')"} {
		_, err := f.db.Exec(stmt)
		f.must(err)
		f.must(q.PutPageSearch(t.Context(), w, id, "One", "Summary", []string{"updatedword", "finalword"}[i]))
		if key() != original {
			t.Fatal("search rowid changed")
		}
		for term, want := range map[string]int{"previousword": 0, "untouchedword": 1, "updatedword": 1 - i, "finalword": i} {
			var count int
			f.must(f.db.QueryRow("SELECT count(*) FROM page_search WHERE page_search MATCH ?", term).Scan(&count))
			if count != want {
				t.Errorf("after %s: %q has %d matches, want %d", stmt, term, count, want)
			}
		}
	}
}

// Inspect the actual sqlc statement used for both inserts and replacements.
type searchPlan struct {
	*sql.DB
	plan []string
}

func (s *searchPlan) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	rows, err := s.QueryContext(ctx, "EXPLAIN QUERY PLAN "+query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			return nil, err
		}
		s.plan = append(s.plan, detail)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return s.DB.ExecContext(ctx, query, args...)
}

func TestPageSearchWriteUsesIndexedLookup(t *testing.T) {
	f := newFixture(t)
	id, err := wiki.ParseID[wiki.PageID](f.page(f.wiki, acme))
	f.must(err)
	w, err := wiki.ParseID[wiki.WikiID](f.wiki)
	f.must(err)
	db := &searchPlan{DB: f.db}
	f.must(newQueries(db).PutPageSearch(t.Context(), w, id, "Acme", "", "Updated"))
	plan := strings.Join(db.plan, "\n")
	if strings.Contains(plan, "SCAN ") || !strings.Contains(plan, "SEARCH k USING") {
		t.Fatalf("unindexed search write:\n%s", plan)
	}
}
