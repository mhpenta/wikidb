package postgres

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mhpenta/wikidb/internal/engine"
	"github.com/mhpenta/wikidb/store/internal/upgradetest"
)

// A database written before passages existed is brought up to date in place,
// and what it held reads as it did.
func TestUpgradeFromTheFirstSchema(t *testing.T) {
	address := os.Getenv(urlVariable)
	if address == "" {
		t.Skip(urlVariable + " is not set")
	}
	ctx := context.Background()
	all, err := engine.LoadMigrations(migrations, "migrations")
	if err != nil || len(all) < 2 {
		t.Fatalf("migrations: %d, %v", len(all), err)
	}
	schema := "wikidb_test_" + strings.ReplaceAll(newID().String(), "-", "")
	config, err := pgxpool.ParseConfig(address)
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.RuntimeParams["search_path"] = pgx.Identifier{schema}.Sanitize()
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(ctx, "DROP SCHEMA IF EXISTS "+schema+" CASCADE"); err != nil {
			t.Errorf("drop test schema: %v", err)
		}
		pool.Close()
	})

	old := &backend{queries: newQueries(pool), pool: pool, schema: schema}
	if err := old.migrate(ctx, all[:1]); err != nil {
		t.Fatal(err)
	}
	if err := old.WithTx(ctx, func(q engine.Queries) error { return upgradetest.SeedFirstSchema(ctx, q) }); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "SELECT count(*) FROM passages"); err == nil {
		t.Fatal("the first schema should have no passages table")
	}

	store := engine.New(old)
	if err := store.CheckSchema(ctx); err == nil || !strings.Contains(err.Error(), "002_passages.sql is pending") {
		t.Fatalf("expected a pending passage migration, got %v", err)
	}
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.CheckSchema(ctx); err != nil {
		t.Fatal(err)
	}
	upgradetest.Upgraded(t, store)
}
