package engine

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/mhpenta/wikidb/wiki"
)

// Any single-key fallback here would call the nil embedded Queries.
type evidenceQueries struct {
	Queries
	passages, registry []int
	documents          []string
	missing            string
}

func (q *evidenceQueries) ListPassagesByKey(_ context.Context, _ wiki.WikiID, keys []string) ([]wiki.PassageRecord, error) {
	q.passages = append(q.passages, len(keys))
	var rows []wiki.PassageRecord
	for _, key := range keys {
		if key != "parent" {
			rows = append(rows, wiki.PassageRecord{Key: key, Source: "parent"})
		}
	}
	return rows, nil
}

func (q *evidenceQueries) ListSourcesByKey(_ context.Context, _ wiki.WikiID, keys []string) ([]wiki.Source, error) {
	q.documents = append(q.documents, keys...)
	return []wiki.Source{{Key: "parent"}}, nil
}

func (q *evidenceQueries) ListRegisteredKeys(_ context.Context, _ wiki.WikiID, keys []string) ([]string, error) {
	q.registry = append(q.registry, len(keys))
	var found []string
	for _, key := range keys {
		if key != q.missing {
			found = append(found, key)
		}
	}
	return found, nil
}

func TestEvidenceQueryCounts(t *testing.T) {
	const n = evidenceBatchSize + 17
	keys := []string{"parent"}
	for i := range n {
		keys = append(keys, fmt.Sprint(i))
	}
	q := &evidenceQueries{}
	sources, passages, err := lookupEvidence(t.Context(), q, wiki.WikiID{}, keys)
	if err != nil || len(sources) != 1 || len(passages) != n || !slices.Equal(q.documents, []string{"parent"}) ||
		!slices.Equal(q.passages, []int{evidenceBatchSize, 18}) {
		t.Fatalf("passage batches %v, documents %v, err %v", q.passages, q.documents, err)
	}
	var citations []wiki.Citation
	for _, key := range keys {
		citations = append(citations, wiki.Citation{Source: key})
	}
	c := commit{ctx: t.Context(), q: q, change: wiki.PreparedChange{
		Revisions: []wiki.NewRevision{{Citations: citations}},
		Relations: []wiki.Relation{{Citations: citations}},
	}}
	if err := c.checkCited(); err != nil || !slices.Equal(q.registry, q.passages) {
		t.Fatalf("registry batches %v, err %v", q.registry, err)
	}
	q.missing = keys[len(keys)-1]
	if err := c.checkCited(); !wiki.HasCode(err, wiki.CodeUnknownSource) {
		t.Fatalf("unregistered final key: %v", err)
	}
}
