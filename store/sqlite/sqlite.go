// Package sqlite is the SQLite store: one database file, with no server to run.
package sqlite

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/mhpenta/wikidb/internal/engine"
	"github.com/mhpenta/wikidb/store/sqlite/internal/gen"
	"github.com/mhpenta/wikidb/wiki"
)

// migrations are applied in name order. A file is never edited once released.
//
//go:embed migrations/*.sql
var migrations embed.FS

const (
	// DefaultBusyTimeout is how long SQLite waits for a locked database when
	// Options.BusyTimeout is zero.
	DefaultBusyTimeout = 5 * time.Second
	// DefaultMaxReaders is how many reader connections Open allows when
	// Options.MaxReaders is zero.
	DefaultMaxReaders = 8
)

// Options configure a SQLite store. Zero fields take the defaults.
type Options struct {
	// ReadOnly opens an existing database file without a writer connection.
	ReadOnly bool
	// BusyTimeout is how long SQLite waits for a locked database before failing.
	// Zero uses DefaultBusyTimeout.
	BusyTimeout time.Duration
	// MaxReaders is the maximum number of concurrent reader connections. Zero
	// uses DefaultMaxReaders.
	MaxReaders int
}

// Open opens or creates a database file, or opens an existing file when
// options.ReadOnly is true. Call Migrate before using a writable store.
func Open(ctx context.Context, path string, options Options) (wiki.SchemaStore, error) {
	if options.BusyTimeout < 0 {
		return nil, errors.New("open sqlite: busy timeout cannot be negative")
	}
	if options.MaxReaders < 0 {
		return nil, errors.New("open sqlite: max readers cannot be negative")
	}
	if options.BusyTimeout == 0 {
		options.BusyTimeout = DefaultBusyTimeout
	}
	if options.MaxReaders == 0 {
		options.MaxReaders = DefaultMaxReaders
	}
	if options.ReadOnly {
		reader, err := open(ctx, path, url.Values{"mode": {"ro"}}, options.BusyTimeout, options.MaxReaders)
		if err != nil {
			return nil, err
		}
		return engine.New(&backend{queries: newQueries(reader), reader: reader}), nil
	}
	// One connection writes, and begins each transaction by taking the write lock.
	// SQLite allows one writer anyway, and this way a writer waits its turn instead
	// of failing halfway.
	writer, err := open(ctx, path, url.Values{"_txlock": {"immediate"}}, options.BusyTimeout, 1)
	if err != nil {
		return nil, err
	}
	reader, err := open(ctx, path, url.Values{"_pragma": {"query_only(1)"}}, options.BusyTimeout, options.MaxReaders)
	if err != nil {
		writer.Close()
		return nil, err
	}
	return engine.New(&backend{queries: newQueries(reader), reader: reader, writer: writer}), nil
}

// OpenReadOnly opens an existing SQLite database for reading. It is a shortcut
// for Open(ctx, path, Options{ReadOnly: true}).
func OpenReadOnly(ctx context.Context, path string) (wiki.SchemaStore, error) {
	return Open(ctx, path, Options{ReadOnly: true})
}

func open(ctx context.Context, path string, extra url.Values, busyTimeout time.Duration, connections int) (*sql.DB, error) {
	timeoutMS := max(int64(1), int64(busyTimeout/time.Millisecond))
	// busy_timeout goes first, so the other settings wait for a process holding the
	// database instead of failing at once.
	options := url.Values{"_pragma": {fmt.Sprintf("busy_timeout(%d)", timeoutMS), "foreign_keys(1)"}}
	if extra.Get("mode") != "ro" {
		options["_pragma"] = append(options["_pragma"], "journal_mode(WAL)", "synchronous(FULL)")
	}
	for key, values := range extra {
		options[key] = append(options[key], values...)
	}
	db, err := sql.Open("sqlite", "file:"+escapeURIPath(path)+"?"+options.Encode())
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	db.SetMaxOpenConns(connections)
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	return db, nil
}

// escapeURIPath encodes characters that have meaning in a SQLite file: URI so a
// filename holding %, ? or # cannot truncate or inject query parameters.
var sqliteURIPathEscaper = strings.NewReplacer("%", "%25", "?", "%3F", "#", "%23")

func escapeURIPath(path string) string { return sqliteURIPathEscaper.Replace(path) }

type backend struct {
	queries
	reader, writer *sql.DB
}

func (b *backend) Close() error {
	if b.writer == nil {
		return b.reader.Close()
	}
	return errors.Join(b.reader.Close(), b.writer.Close())
}

func (b *backend) WithTx(ctx context.Context, fn func(engine.Queries) error) error {
	return b.withTx(ctx, func(tx *sql.Tx) error { return fn(newQueries(tx)) })
}

func (b *backend) withTx(ctx context.Context, fn func(*sql.Tx) error) error {
	if b.writer == nil {
		return &wiki.Error{Code: wiki.CodeForbidden, Message: "the SQLite database was opened read-only"}
	}
	tx, err := b.writer.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin write: %w", err)
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

func (b *backend) Migrate(ctx context.Context) error {
	all, err := engine.LoadMigrations(migrations, "migrations")
	if err != nil {
		return err
	}
	return b.migrate(ctx, all)
}

func (b *backend) CheckSchema(ctx context.Context) error {
	applied, err := appliedMigrations(ctx, b.reader)
	if err != nil {
		return err
	}
	return engine.CheckMigrations(migrations, applied)
}

// migrate applies those of the given migrations that the database lacks.
func (b *backend) migrate(ctx context.Context, all []engine.Migration) error {
	return b.withTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS wikidb_migrations (
			name TEXT PRIMARY KEY, checksum TEXT NOT NULL, applied_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP)`); err != nil {
			return fmt.Errorf("create migration ledger: %w", err)
		}
		applied, err := appliedMigrations(ctx, tx)
		if err != nil {
			return err
		}
		pending, err := engine.PendingMigrations(all, applied)
		if err != nil {
			return err
		}
		for _, migration := range pending {
			if _, err := tx.ExecContext(ctx, migration.SQL); err != nil {
				return fmt.Errorf("apply migration %s: %w", migration.Name, err)
			}
			if _, err := tx.ExecContext(ctx, "INSERT INTO wikidb_migrations (name, checksum) VALUES (?, ?)", migration.Name, migration.Checksum); err != nil {
				return fmt.Errorf("record migration %s: %w", migration.Name, err)
			}
		}
		return nil
	})
}

func appliedMigrations(ctx context.Context, db gen.DBTX) (map[string]string, error) {
	rows, err := db.QueryContext(ctx, "SELECT name, checksum FROM wikidb_migrations")
	if err != nil {
		return nil, fmt.Errorf("read migration ledger: %w", err)
	}
	defer rows.Close()
	applied := map[string]string{}
	for rows.Next() {
		var name, checksum string
		if err := rows.Scan(&name, &checksum); err != nil {
			return nil, fmt.Errorf("read migration ledger: %w", err)
		}
		applied[name] = checksum
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read migration ledger: %w", err)
	}
	return applied, nil
}
