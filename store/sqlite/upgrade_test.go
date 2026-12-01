package sqlite

import (
	"context"
	"net/url"
	"path/filepath"
	"testing"

	"github.com/mhpenta/wikidb/internal/engine"
	"github.com/mhpenta/wikidb/store/internal/upgradetest"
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
	if err := old.WithTx(ctx, func(q engine.Queries) error { return upgradetest.SeedFirstSchema(ctx, q) }); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.ExecContext(ctx, "SELECT count(*) FROM passages"); err == nil {
		t.Fatal("the first schema should have no passages table")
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
	upgradetest.Upgraded(t, store)
}
