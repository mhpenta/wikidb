package wiki_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/mhpenta/wikidb/wiki"
)

func TestAfterCommit(t *testing.T) {
	f := setup(t, wiki.Options{})
	w, err := f.db.WikiBySlug(f.ctx, research)
	if err != nil {
		t.Fatal(err)
	}
	var calls []int64
	service := f.serve(f.db, wiki.Options{AfterCommit: func(ctx context.Context, id wiki.WikiID, seq int64) error {
		calls = append(calls, seq)
		feed, err := f.db.InWiki(id).Changes(ctx, seq-1, 1)
		if id != w.ID || err != nil || len(feed) != 1 || feed[0].Seq != seq || len(feed[0].Pages) != 2 {
			t.Fatalf("hook could not read committed change %d: %+v, %v", seq, feed, err)
		}
		return errors.New("private downstream detail")
	}})
	change := wiki.Change{Reason: "Add two topics", IdempotencyKey: "two-topics"}
	for _, slug := range []string{"first", "second"} {
		change.Operations = append(change.Operations, wiki.Operation{CreatePage: &wiki.CreatePage{Slug: slug, Kind: "asset", Content: wiki.Content{Title: slug}}})
	}
	change.DryRun = true
	if _, err := service.Apply(f.ctx, research, change); err != nil || len(calls) != 0 {
		t.Fatalf("dry run: calls %v, %v", calls, err)
	}
	change.DryRun = false
	result, err := service.Apply(f.ctx, research, change)
	if err != nil || !slices.Equal(calls, []int64{result.Seq}) || !slices.Contains(codes(result.Warnings), "after_commit_failed") {
		t.Fatalf("commit: %+v, calls %v, %v", result, calls, err)
	}
	replay, err := service.Apply(f.ctx, research, change)
	if err != nil || !replay.Replayed || len(calls) != 1 || slices.Contains(codes(replay.Warnings), "after_commit_failed") {
		t.Fatalf("replay: %+v, calls %v, %v", replay, calls, err)
	}
	change.IdempotencyKey = ""
	if _, err := service.Apply(f.ctx, research, change); err == nil || len(calls) != 1 {
		t.Fatalf("failed change: calls %v, %v", calls, err)
	}
}

// The store may discover the replay only after another writer has committed
// and a definition has changed. The first result still wins.
func TestAfterCommitAtConcurrentReplay(t *testing.T) {
	f := setup(t, wiki.Options{})
	var calls int
	options := wiki.Options{AfterCommit: func(context.Context, wiki.WikiID, int64) error { calls++; return nil }}
	req := change(t, `{"reason":"Set summary","idempotency_key":"concurrent","operations":[{"edit_page":{"page":"companies/acme","expected_revision":1,"edits":[{"set_summary":"Updated"}]}}]}`)
	first := f.serve(f.db, options)
	slow := f.serve(&racing{Store: f.db, before: func() {
		if _, err := first.Apply(f.ctx, research, req); err != nil {
			t.Fatal(err)
		}
		if err := first.DefinePageKind(f.ctx, research, wiki.PageKind{Name: "company"}); err != nil {
			t.Fatal(err)
		}
	}}, options)
	result, err := slow.Apply(f.ctx, research, req)
	if err != nil || !result.Replayed || calls != 1 {
		t.Fatalf("commit-time replay: %+v, calls %d, %v", result, calls, err)
	}
}
