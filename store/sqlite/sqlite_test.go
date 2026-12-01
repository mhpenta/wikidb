package sqlite

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mhpenta/wikidb/store/storetest"
	"github.com/mhpenta/wikidb/wiki"
)

func TestStore(t *testing.T) {
	storetest.Run(t, func(t *testing.T) wiki.Store {
		ctx := context.Background()
		store, err := Open(ctx, filepath.Join(t.TempDir(), "wiki.db"), Options{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { store.Close() })
		if err := store.Migrate(ctx); err != nil {
			t.Fatal(err)
		}
		return store
	})
}

func TestOpenEscapesSpecialURIPathCharacters(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "wiki #1?mode=rw&%20test.db")

	store, err := Open(ctx, path, Options{BusyTimeout: 2 * time.Second, MaxReaders: 2})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	if err := store.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if _, err := store.CreateWiki(ctx, "research", "Research"); err != nil {
		t.Fatalf("create wiki: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("expected database file at %q: %v", path, err)
	}

	// Verify pragmas were not truncated by # or altered by ? in the filename.
	raw, err := open(ctx, path, nil, 2*time.Second, 1)
	if err != nil {
		t.Fatalf("open raw: %v", err)
	}
	defer raw.Close()
	var fk int
	if err := raw.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&fk); err != nil || fk != 1 {
		t.Fatalf("PRAGMA foreign_keys = %d, err = %v; want 1", fk, err)
	}
	var timeout int
	if err := raw.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&timeout); err != nil || timeout != 2000 {
		t.Fatalf("PRAGMA busy_timeout = %d, err = %v; want 2000", timeout, err)
	}
	var mode string
	if err := raw.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); err != nil || mode != "wal" {
		t.Fatalf("PRAGMA journal_mode = %q, err = %v; want wal", mode, err)
	}

	reader, err := Open(ctx, path, Options{ReadOnly: true})
	if err != nil {
		t.Fatalf("open read-only: %v", err)
	}
	t.Cleanup(func() { reader.Close() })
	if err := reader.CheckSchema(ctx); err != nil {
		t.Fatalf("check schema: %v", err)
	}
	got, err := reader.WikiBySlug(ctx, "research")
	if err != nil || got.Name != "Research" {
		t.Fatalf("read wiki: %+v, %v", got, err)
	}
	if _, err := reader.CreateWiki(ctx, "other", "Other"); !wiki.HasCode(err, wiki.CodeForbidden) {
		t.Fatalf("read-only write: got %v, want forbidden", err)
	}
}

func TestOpenRejectsNegativeOptions(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "wiki.db")
	if _, err := Open(ctx, path, Options{BusyTimeout: -time.Second}); err == nil {
		t.Error("expected error for negative BusyTimeout")
	}
	if _, err := Open(ctx, path, Options{MaxReaders: -1}); err == nil {
		t.Error("expected error for negative MaxReaders")
	}
}
