package engine

import (
	"context"
	"fmt"
	"slices"

	"github.com/mhpenta/wikidb/wiki"
)

// Leave room for the wiki ID in SQLite's parameter list.
const evidenceBatchSize = 400

// LookupEvidence is the optional bulk read used by the planner and page view.
func (s *wikiStore) LookupEvidence(ctx context.Context, keys []string) (map[string]wiki.Source, map[string]wiki.PassageRecord, error) {
	return lookupEvidence(ctx, s.q(), s.id, keys)
}

func lookupEvidence(ctx context.Context, q Queries, w wiki.WikiID, keys []string) (map[string]wiki.Source, map[string]wiki.PassageRecord, error) {
	passages := make(map[string]wiki.PassageRecord)
	for batch := range slices.Chunk(keys, evidenceBatchSize) {
		rows, err := q.ListPassagesByKey(ctx, w, batch)
		if err != nil {
			return nil, nil, err
		}
		for _, passage := range rows {
			passages[passage.Key] = passage
		}
	}

	// Deduplicate across all batches, including direct citations of parents.
	documents := make([]string, 0, len(keys))
	for _, key := range keys {
		if passage, ok := passages[key]; ok {
			key = passage.Source
		}
		documents = append(documents, key)
	}
	sources := make(map[string]wiki.Source)
	for batch := range slices.Chunk(unique(documents), evidenceBatchSize) {
		rows, err := q.ListSourcesByKey(ctx, w, batch)
		if err != nil {
			return nil, nil, err
		}
		for _, source := range rows {
			sources[source.Key] = source
		}
	}
	return sources, passages, nil
}

// checkCited checks all revisions and relations against the same registry,
// after this transaction has registered any new documents and passages.
func (c *commit) checkCited() error {
	var keys []string
	seen := make(map[string]bool)
	collect := func(citations []wiki.Citation) {
		for _, citation := range citations {
			if !seen[citation.Source] {
				keys = append(keys, citation.Source)
				seen[citation.Source] = true
			}
		}
	}
	for _, revision := range c.change.Revisions {
		collect(revision.Citations)
	}
	for _, relation := range c.change.Relations {
		collect(relation.Citations)
	}
	for batch := range slices.Chunk(keys, evidenceBatchSize) {
		registered, err := c.q.ListRegisteredKeys(c.ctx, c.wiki, batch)
		if err != nil {
			return err
		}
		for _, key := range registered {
			delete(seen, key)
		}
		for _, key := range batch {
			if seen[key] {
				return &wiki.Error{
					Code:    wiki.CodeUnknownSource,
					Message: fmt.Sprintf("no source or passage has the key %q", key),
					Details: map[string]any{"source": key},
				}
			}
		}
	}
	return nil
}
