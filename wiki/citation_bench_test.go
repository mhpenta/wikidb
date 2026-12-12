package wiki_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/mhpenta/wikidb/wiki"
)

// BenchmarkCitations measures the service including planning, SQL and, for
// edits, durable commit. All passages share one parent document. Set
// WIKIDB_TEST_POSTGRES_URL to exercise PostgreSQL instead of SQLite.
func BenchmarkCitations(b *testing.B) {
	for _, n := range []int{0, 10, 50, 450} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			db := openStore(b)
			ctx := wiki.WithPrincipal(b.Context(), wiki.Principal{Actor: "benchmark"})
			check := func(err error) {
				b.Helper()
				if err != nil {
					b.Fatal(err)
				}
			}
			_, err := db.CreateWiki(ctx, research, "Research")
			check(err)
			svc, err := wiki.New(db, wiki.Options{Authorizer: wiki.AllowAll})
			check(err)
			check(svc.DefinePageKind(ctx, research, wiki.PageKind{Name: "note"}))
			apply := func(ops ...wiki.Operation) {
				_, err := svc.Apply(ctx, research, wiki.Change{Reason: "benchmark", Operations: ops})
				check(err)
			}
			apply(wiki.Operation{PutSource: &wiki.PutSource{Source: wiki.Source{Key: "report", Title: "Report"}}})
			var body strings.Builder
			var ops []wiki.Operation
			for i := range n {
				key := fmt.Sprintf("report/p%d", i)
				fmt.Fprintf(&body, "Fact [@%s].\n", key)
				ops = append(ops, wiki.Operation{PutPassage: &wiki.PutPassage{PassageRecord: wiki.PassageRecord{
					Key: key, Source: "report", Locator: fmt.Sprint(i), Quote: "Fact",
				}}})
				if len(ops) == wiki.DefaultMaxOperations || i == n-1 {
					apply(ops...)
					ops = nil
				}
			}
			apply(wiki.Operation{CreatePage: &wiki.CreatePage{Slug: "note", Kind: "note", Content: wiki.Content{Title: "Note", Body: body.String()}}})
			b.Run("Read", func(b *testing.B) {
				for b.Loop() {
					view, err := svc.Read(ctx, research, wiki.ReadRequest{Page: "note", Full: true})
					if err != nil || len(view.Passages) != min(n, 50) || view.SourcesTruncated != (n > 50) {
						b.Fatalf("read %d citations: %v", len(view.Passages), err)
					}
				}
			})
			b.Run("Edit", func(b *testing.B) {
				view, err := svc.Read(ctx, research, wiki.ReadRequest{Page: "note"})
				check(err)
				rev := view.CurrentRevision
				for b.Loop() {
					summary := fmt.Sprint(rev)
					apply(wiki.Operation{EditPage: &wiki.EditPage{Page: "note", ExpectedRevision: rev, Edits: []wiki.Edit{{SetSummary: &summary}}}})
					rev++
				}
			})
		})
	}
}
