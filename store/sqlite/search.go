package sqlite

import (
	"context"
	"strings"

	"github.com/mhpenta/wikidb/store/sqlite/internal/gen"
)

// searchPagesSQL is written by hand because sqlc cannot check a query that uses
// FTS5's MATCH, snippet and bm25. It mirrors ListPages: an empty kind, tag or
// prefix matches every page.
//
// bm25 weighs names, then summary, then body, and a lower score is a better
// match. snippet reads from the body, which is column 2.
const searchPagesSQL = `
SELECT p.slug, p.kind, r.title, r.summary, p.current_revision, p.archived_at,
       snippet(page_search, 2, '', '', '...', 30)
FROM page_search
JOIN pages p ON p.id = page_search.page_id
JOIN revisions r ON r.wiki_id = p.wiki_id AND r.page_id = p.id AND r.number = p.current_revision
WHERE page_search MATCH ?1
  AND page_search.wiki_id = ?2
  AND (?3 = '' OR p.kind = ?3)
  AND instr(p.slug, ?4) = 1
  AND (?5 = '' OR EXISTS (
        SELECT 1 FROM page_tags t WHERE t.wiki_id = p.wiki_id AND t.page_id = p.id AND t.tag = ?5))
  AND (?6 = 1 OR p.archived_at IS NULL)
ORDER BY bm25(page_search, 10.0, 4.0, 1.0), p.slug
LIMIT ?7 OFFSET ?8`

type searchPagesParams struct {
	Query           string
	WikiID          string
	Kind            string
	Prefix          string
	Tag             string
	IncludeArchived int64
	RowLimit        int64
	RowOffset       int64
}

type searchPagesRow struct {
	Slug            string
	Kind            string
	Title           string
	Summary         string
	CurrentRevision int64
	ArchivedAt      *string
	Snippet         string
}

func searchPages(ctx context.Context, db gen.DBTX, arg searchPagesParams) ([]searchPagesRow, error) {
	rows, err := db.QueryContext(ctx, searchPagesSQL, arg.Query, arg.WikiID, arg.Kind, arg.Prefix, arg.Tag,
		arg.IncludeArchived, arg.RowLimit, arg.RowOffset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []searchPagesRow
	for rows.Next() {
		var row searchPagesRow
		if err := rows.Scan(&row.Slug, &row.Kind, &row.Title, &row.Summary, &row.CurrentRevision, &row.ArchivedAt, &row.Snippet); err != nil {
			return nil, err
		}
		items = append(items, row)
	}
	return items, rows.Err()
}

// ftsQuery turns what a caller typed into an FTS5 expression that matches pages
// holding every word. Each word is quoted, so a hyphen, a colon or a stray quote
// is text to find and never query syntax. It returns "" when there are no words,
// and FTS5 rejects an empty expression, so the caller must not search with it.
func ftsQuery(text string) string {
	words := strings.Fields(text)
	for i, word := range words {
		words[i] = `"` + strings.ReplaceAll(word, `"`, `""`) + `"`
	}
	return strings.Join(words, " ")
}
