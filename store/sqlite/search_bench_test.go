package sqlite

import (
	"database/sql"
	"fmt"
	"io/fs"
	"testing"

	"github.com/mhpenta/wikidb/wiki"
)

// Measure just the production search write inside a transaction. Bulk seed
// pages and search text without timing the rest of a revision or fsync.
func BenchmarkSearchUpdate(b *testing.B) {
	for _, n := range []int{1000, 10000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			ctx := b.Context()
			db, err := sql.Open("sqlite", ":memory:")
			if err != nil {
				b.Fatal(err)
			}
			defer db.Close()
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				b.Fatal(err)
			}
			defer tx.Rollback()
			exec := func(stmt string, args ...any) {
				b.Helper()
				if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
					b.Fatal(err)
				}
			}
			files, err := fs.Glob(migrations, "migrations/*.sql")
			if err != nil {
				b.Fatal(err)
			}
			for _, file := range files {
				data, err := migrations.ReadFile(file)
				if err != nil {
					b.Fatal(err)
				}
				exec(string(data))
			}
			w, err := wiki.NewID[wiki.WikiID]()
			if err != nil {
				b.Fatal(err)
			}
			id := wiki.PageID{1}
			exec("INSERT INTO wikis(id, slug, name, created_at) VALUES (?, 'bench','Bench','now')", w.String())
			exec("INSERT INTO page_kinds(wiki_id, name, description) VALUES (?, 'note', '')", w.String())
			exec(`WITH RECURSIVE ids(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM ids WHERE i<?)
				INSERT INTO pages(id,wiki_id,slug,kind,current_revision,created_at)
				SELECT CASE WHEN i=1 THEN ? ELSE printf('p%d',i) END,?,printf('page%d',i),'note',1,'now' FROM ids`, n, id.String(), w.String())
			exec(`INSERT INTO page_search(rowid,names,summary,body,wiki_id,page_id)
				SELECT rowid,'Title','Summary','Initial body',wiki_id,id FROM pages`)
			q := newQueries(tx)
			for b.Loop() {
				if err := q.PutPageSearch(ctx, w, id, "Title", "Summary", "Updated body"); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
