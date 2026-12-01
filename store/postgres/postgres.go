// Package postgres is the PostgreSQL store.
package postgres

import (
	"context"
	"embed"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mhpenta/wikidb/internal/engine"
	"github.com/mhpenta/wikidb/store/postgres/internal/gen"
	"github.com/mhpenta/wikidb/wiki"
)

// migrations are applied in name order. A file is never edited once released.
//
//go:embed migrations/*.sql
var migrations embed.FS

// migrateLock keeps two processes from migrating one database at once.
const migrateLock = 0x77696b6964620000 // "wikidb"

// Options configure a store that opens its own connections.
type Options struct {
	// Schema is the Postgres schema that holds the wiki's tables, so they can share
	// a database with the host's own. Migrate creates it. Empty means the
	// connection's default search path.
	Schema string
}

// Open connects to a database. Call Migrate before using it.
func Open(ctx context.Context, url string, options Options) (wiki.SchemaStore, error) {
	config, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("open postgres: %w", err)
	}
	if options.Schema != "" {
		config.ConnConfig.RuntimeParams["search_path"] = pgx.Identifier{options.Schema}.Sanitize()
	}
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return nil, fmt.Errorf("open postgres: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("open postgres: %w", err)
	}
	return engine.New(&backend{queries: newQueries(pool), pool: pool, schema: options.Schema, owned: true}), nil
}

// New builds a store on a pool the host already has. The host decides which
// schema the pool's connections use, and closes the pool itself.
func New(pool *pgxpool.Pool) wiki.SchemaStore {
	return engine.New(&backend{queries: newQueries(pool), pool: pool})
}

type backend struct {
	queries
	pool   *pgxpool.Pool
	schema string
	// owned means Open made the pool, so Close closes it.
	owned bool
}

func (b *backend) Close() error {
	if b.owned {
		b.pool.Close()
	}
	return nil
}

// WithTx runs at READ COMMITTED, the default. That is what makes NextSeq enough:
// once a change holds its wiki's row, each later statement sees everything the
// writer before it committed.
func (b *backend) WithTx(ctx context.Context, fn func(engine.Queries) error) error {
	return pgx.BeginFunc(ctx, b.pool, func(tx pgx.Tx) error { return fn(newQueries(tx)) })
}

func (b *backend) Migrate(ctx context.Context) error {
	all, err := engine.LoadMigrations(migrations, "migrations")
	if err != nil {
		return err
	}
	return b.migrate(ctx, all)
}

func (b *backend) CheckSchema(ctx context.Context) error {
	applied, err := appliedMigrations(ctx, b.pool)
	if err != nil {
		return err
	}
	return engine.CheckMigrations(migrations, applied)
}

func appliedMigrations(ctx context.Context, db gen.DBTX) (map[string]string, error) {
	rows, err := db.Query(ctx, "SELECT name, checksum FROM wikidb_migrations")
	if err != nil {
		return nil, fmt.Errorf("read migration ledger: %w", err)
	}
	applied := map[string]string{}
	var name, checksum string
	if _, err := pgx.ForEachRow(rows, []any{&name, &checksum}, func() error {
		applied[name] = checksum
		return nil
	}); err != nil {
		return nil, fmt.Errorf("read migration ledger: %w", err)
	}
	return applied, nil
}

// migrate applies those of the given migrations that the database lacks.
func (b *backend) migrate(ctx context.Context, all []engine.Migration) error {
	return pgx.BeginFunc(ctx, b.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", int64(migrateLock)); err != nil {
			return fmt.Errorf("take migration lock: %w", err)
		}
		if b.schema != "" {
			if _, err := tx.Exec(ctx, "CREATE SCHEMA IF NOT EXISTS "+pgx.Identifier{b.schema}.Sanitize()); err != nil {
				return fmt.Errorf("create schema: %w", err)
			}
		}
		if _, err := tx.Exec(ctx, `CREATE TABLE IF NOT EXISTS wikidb_migrations (
			name TEXT PRIMARY KEY, checksum TEXT NOT NULL, applied_at TIMESTAMPTZ NOT NULL DEFAULT now())`); err != nil {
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
			if _, err := tx.Exec(ctx, migration.SQL); err != nil {
				return fmt.Errorf("apply migration %s: %w", migration.Name, err)
			}
			if _, err := tx.Exec(ctx, "INSERT INTO wikidb_migrations (name, checksum) VALUES ($1, $2)", migration.Name, migration.Checksum); err != nil {
				return fmt.Errorf("record migration %s: %w", migration.Name, err)
			}
		}
		return nil
	})
}
