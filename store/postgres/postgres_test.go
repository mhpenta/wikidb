package postgres

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/mhpenta/wikidb/store/storetest"
	"github.com/mhpenta/wikidb/wiki"
)

func TestDuplicateWikiMapsUniqueViolation(t *testing.T) {
	dup := &pgconn.PgError{Code: "23505", ConstraintName: "wikis_slug_key"}
	if err := duplicateWiki("research", dup); !wiki.HasCode(err, wiki.CodeAlreadyExists) {
		t.Fatalf("duplicate slug: got %v, want already_exists", err)
	}
	other := &pgconn.PgError{Code: "23505", ConstraintName: "wikis_pkey"}
	if err := duplicateWiki("research", other); err != other {
		t.Fatalf("other constraint: got %v, want original error", err)
	}
}

// TestStore gives each test a schema of its own on the server named by
// WIKIDB_TEST_POSTGRES_URL, and drops it afterwards.
func TestStore(t *testing.T) {
	url := os.Getenv(urlVariable)
	if url == "" {
		t.Skip(urlVariable + " is not set")
	}
	storetest.Run(t, func(t *testing.T) wiki.Store {
		ctx := context.Background()
		schema := "wikidb_test_" + strings.ReplaceAll(newID().String(), "-", "")
		store, err := Open(ctx, url, Options{Schema: schema})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			store.Close()
			admin, err := pgx.Connect(ctx, url)
			if err != nil {
				t.Errorf("drop test schema: %v", err)
				return
			}
			defer admin.Close(ctx)
			if _, err := admin.Exec(ctx, "DROP SCHEMA IF EXISTS "+schema+" CASCADE"); err != nil {
				t.Errorf("drop test schema: %v", err)
			}
		})
		if err := store.Migrate(ctx); err != nil {
			t.Fatal(err)
		}
		return store
	})
}
