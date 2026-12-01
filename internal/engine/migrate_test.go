package engine

import (
	"strings"
	"testing"
	"testing/fstest"
)

func TestPendingMigrations(t *testing.T) {
	files := fstest.MapFS{
		"migrations/002_more.sql":      {Data: []byte("CREATE TABLE b (id TEXT);")},
		"migrations/001_init.sql":      {Data: []byte("CREATE TABLE a (id TEXT);")},
		"migrations/README.md":         {Data: []byte("ignore me")},
		"migrations/nested/003_no.sql": {Data: []byte("ignore dir")},
	}
	all, err := LoadMigrations(files, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 || all[0].Name != "001_init.sql" || all[1].Name != "002_more.sql" || all[0].Checksum == all[1].Checksum {
		t.Fatalf("loaded %+v", all)
	}

	pending, err := PendingMigrations(all, map[string]string{})
	if err != nil || len(pending) != 2 {
		t.Errorf("a new database: %d pending, %v", len(pending), err)
	}
	pending, err = PendingMigrations(all, map[string]string{"001_init.sql": all[0].Checksum})
	if err != nil || len(pending) != 1 || pending[0].Name != "002_more.sql" {
		t.Errorf("a database one behind: %+v, %v", pending, err)
	}
	pending, err = PendingMigrations(all, map[string]string{"001_init.sql": all[0].Checksum, "002_more.sql": all[1].Checksum})
	if err != nil || len(pending) != 0 {
		t.Errorf("an up to date database: %+v, %v", pending, err)
	}
	if _, err := PendingMigrations(all, map[string]string{"001_init.sql": "something else"}); err == nil || !strings.Contains(err.Error(), "edited") {
		t.Errorf("an edited migration: %v", err)
	}
	if _, err := PendingMigrations(all, map[string]string{"003_future.sql": "x"}); err == nil || !strings.Contains(err.Error(), "does not know") {
		t.Errorf("a migration from a newer build: %v", err)
	}
}
