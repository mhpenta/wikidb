package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"strings"
)

// Migration is one numbered SQL file.
type Migration struct {
	Name     string
	SQL      string
	Checksum string
}

// CheckMigrations verifies that the ledger matches every migration in this build.
func CheckMigrations(files fs.FS, applied map[string]string) error {
	all, err := LoadMigrations(files, "migrations")
	if err != nil {
		return err
	}
	pending, err := PendingMigrations(all, applied)
	if err != nil {
		return err
	}
	if len(pending) > 0 {
		return fmt.Errorf("migration %s is pending", pending[0].Name)
	}
	return nil
}

// LoadMigrations reads the .sql files in a directory, in name order.
func LoadMigrations(files fs.FS, dir string) ([]Migration, error) {
	entries, err := fs.ReadDir(files, dir)
	if err != nil {
		return nil, fmt.Errorf("read migrations: %w", err)
	}
	migrations := make([]Migration, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		content, err := fs.ReadFile(files, dir+"/"+entry.Name())
		if err != nil {
			return nil, fmt.Errorf("read migration %s: %w", entry.Name(), err)
		}
		sum := sha256.Sum256(content)
		migrations = append(migrations, Migration{Name: entry.Name(), SQL: string(content), Checksum: hex.EncodeToString(sum[:])})
	}
	return migrations, nil
}

// PendingMigrations returns what still needs applying, given the name and
// checksum of each migration already applied. It refuses a database whose history
// does not match this build: an applied file that was edited, or one this build
// does not know.
func PendingMigrations(all []Migration, applied map[string]string) ([]Migration, error) {
	known := make(map[string]bool, len(all))
	var pending []Migration
	for _, migration := range all {
		known[migration.Name] = true
		checksum, done := applied[migration.Name]
		if !done {
			pending = append(pending, migration)
			continue
		}
		if checksum != migration.Checksum {
			return nil, fmt.Errorf("migration %s was edited after being applied", migration.Name)
		}
	}
	for name := range applied {
		if !known[name] {
			return nil, fmt.Errorf("database has migration %s, which this build does not know", name)
		}
	}
	return pending, nil
}
