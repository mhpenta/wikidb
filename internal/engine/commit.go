package engine

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/mhpenta/wikidb/wiki"
)

// errReplayed rolls back a commit whose idempotency key was already used. The
// caller gets the first result, and nothing is written.
var errReplayed = errors.New("change was already committed")

func (s *wikiStore) Commit(ctx context.Context, change wiki.PreparedChange) (wiki.ChangeResult, error) {
	if err := checkPrepared(change); err != nil {
		return wiki.ChangeResult{}, err
	}
	if change.CreatedAt.IsZero() {
		change.CreatedAt = s.db.now()
	}
	var result wiki.ChangeResult
	err := s.db.backend.WithTx(ctx, func(q Queries) error {
		c := &commit{ctx: ctx, q: q, wiki: s.id, change: change}
		var err error
		result, err = c.run()
		return err
	})
	if err != nil && !errors.Is(err, errReplayed) {
		return wiki.ChangeResult{}, err
	}
	return result, nil
}

func (s *wikiStore) FindChange(ctx context.Context, idempotencyKey string, fingerprint []byte) (wiki.ChangeResult, bool, error) {
	if idempotencyKey == "" {
		return wiki.ChangeResult{}, false, nil
	}
	row, err := s.q().GetChangeByKey(ctx, s.id, idempotencyKey)
	if notFound(err) {
		return wiki.ChangeResult{}, false, nil
	}
	if err != nil {
		return wiki.ChangeResult{}, false, err
	}
	result, err := replay(row, fingerprint)
	return result, err == nil, err
}

// replay returns the stored result of a change, for a retry that has the same
// content.
func replay(row ChangeRow, fingerprint []byte) (wiki.ChangeResult, error) {
	if !bytes.Equal(row.Fingerprint, fingerprint) {
		return wiki.ChangeResult{}, &wiki.Error{
			Code:    wiki.CodeIdempotencyMismatch,
			Message: "this idempotency key was already used by a change with different content",
		}
	}
	var result wiki.ChangeResult
	if err := json.Unmarshal(row.Result, &result); err != nil {
		return wiki.ChangeResult{}, fmt.Errorf("read change %s: %w", row.ID, err)
	}
	result.Replayed = true
	return result, nil
}

// checkPrepared refuses a change the service could not have meant. It looks at
// nothing in the database.
func checkPrepared(change wiki.PreparedChange) error {
	switch {
	case change.ID.IsZero():
		return invalid("a prepared change needs an id")
	case change.Principal.Actor == "":
		return invalid("a prepared change needs an actor")
	case strings.TrimSpace(change.Reason) == "":
		return invalid("a prepared change needs a reason")
	case len(change.Fingerprint) == 0:
		return invalid("a prepared change needs a fingerprint")
	}
	created := map[wiki.PageID]bool{}
	for _, page := range change.Pages {
		if page.ID.IsZero() || page.Slug == "" || page.Kind == "" {
			return invalid("a new page needs an id, a slug and a kind")
		}
		if created[page.ID] {
			return invalid("page %s is created twice", page.ID)
		}
		created[page.ID] = true
	}
	revised := map[wiki.PageID]bool{}
	for _, revision := range change.Revisions {
		if revised[revision.Page] {
			return invalid("page %s is given two revisions", revision.Page)
		}
		revised[revision.Page] = true
		if revision.Number < 1 {
			return invalid("page %s is given revision number %d", revision.Page, revision.Number)
		}
		if created[revision.Page] != (revision.Number == 1) {
			return invalid("revision 1 belongs to a new page, and only to a new page: page %s", revision.Page)
		}
		if revision.Title == "" {
			return invalid("page %s needs a title", revision.Page)
		}
		for _, target := range revision.Links {
			if len(target) > wiki.MaxLinkTargetBytes {
				return &wiki.Error{
					Code:    wiki.CodeLimitExceeded,
					Message: fmt.Sprintf("link target on page %s is %d bytes, and the limit is %d", revision.Page, len(target), wiki.MaxLinkTargetBytes),
					Details: map[string]any{"size": len(target), "limit": wiki.MaxLinkTargetBytes},
				}
			}
		}
	}
	for id := range created {
		if !revised[id] {
			return invalid("new page %s has no first revision", id)
		}
	}
	for _, relation := range change.Relations {
		if relation.ID.IsZero() || relation.Type == "" {
			return invalid("a new relation needs an id and a type")
		}
		if err := cmp.Or(relation.ValidFrom.Validate(), relation.ValidTo.Validate()); err != nil {
			return err
		}
		if relation.ValidFrom != "" && relation.ValidTo != "" && relation.ValidTo < relation.ValidFrom {
			return invalid("relation %s ends before it starts", relation.ID)
		}
	}
	registered := map[string]bool{}
	for _, source := range change.Sources {
		registered[source.Key] = true
	}
	for _, passage := range change.Passages {
		switch {
		case passage.Key == "" || passage.Source == "" || passage.Locator == "":
			return invalid("a passage needs a key, a source and a locator")
		case passage.Quote == "" && passage.ExternalRef == "":
			return invalid("passage %q needs a quote or an external_ref to say which passage it is", passage.Key)
		case registered[passage.Key]:
			return invalid("the key %q is registered twice", passage.Key)
		}
		registered[passage.Key] = true
	}
	repaired := map[string]bool{}
	for _, link := range change.PassageURIs {
		if link.Passage == "" || link.From == link.To || repaired[link.Passage] {
			return invalid("a passage's link is changed once, to something else: %q", link.Passage)
		}
		repaired[link.Passage] = true
	}
	for _, ending := range change.EndRelations {
		if ending.Reason != wiki.EndReasonEnded && ending.Reason != wiki.EndReasonRetracted {
			return invalid("relation %s is ended with an unknown reason %q", ending.Relation, ending.Reason)
		}
		if err := ending.ValidTo.Validate(); err != nil {
			return err
		}
	}
	return nil
}

// commit applies one prepared change inside a transaction.
type commit struct {
	ctx    context.Context
	q      Queries
	wiki   wiki.WikiID
	change wiki.PreparedChange
	// Committed evidence used for merging this change's registrations.
	documents map[string]wiki.Source
	passages  map[string]wiki.PassageRecord
}

func (c *commit) run() (wiki.ChangeResult, error) {
	// Taking the sequence number comes first. It holds the wiki, so everything
	// checked below stays true until this transaction ends.
	seq, err := c.q.NextSeq(c.ctx, c.wiki)
	if err != nil {
		return wiki.ChangeResult{}, err
	}
	if key := c.change.IdempotencyKey; key != "" {
		row, err := c.q.GetChangeByKey(c.ctx, c.wiki, key)
		if err == nil {
			result, err := replay(row, c.change.Fingerprint)
			if err != nil {
				return wiki.ChangeResult{}, err
			}
			return result, errReplayed
		}
		if !notFound(err) {
			return wiki.ChangeResult{}, err
		}
	}

	// Definition writes lock the same row as NextSeq. Check after replay
	// so an already committed request remains safe to retry indefinitely.
	if expected := c.change.ExpectedVocabulary; expected != nil {
		current, err := c.q.GetWiki(c.ctx, c.wiki)
		if err != nil {
			return wiki.ChangeResult{}, err
		}
		if current.VocabularyVersion != *expected {
			return wiki.ChangeResult{}, &wiki.Error{Code: wiki.CodeConflict,
				Message: "page kinds or relation types changed during validation. Review the definitions and retry"}
		}
	}

	result := c.change.Result
	result.Change, result.Seq, result.DryRun, result.Replayed = c.change.ID, seq, false, false
	encoded, err := json.Marshal(result)
	if err != nil {
		return wiki.ChangeResult{}, fmt.Errorf("encode change result: %w", err)
	}
	if err := c.q.InsertChange(c.ctx, c.wiki, ChangeRow{
		ID: c.change.ID, Seq: seq, Actor: c.change.Principal.Actor, Agent: c.change.Principal.Agent, Reason: c.change.Reason,
		IdempotencyKey: c.change.IdempotencyKey, Fingerprint: c.change.Fingerprint, Result: encoded, CreatedAt: c.change.CreatedAt,
	}); err != nil {
		return wiki.ChangeResult{}, err
	}

	// The order matters. Sources come before their passages, and both before
	// anything that cites them. New pages and moves come before revisions, so a
	// link written in this change finds the page that now has the slug.
	for _, step := range []func() error{
		c.loadRegistrations, c.putSources, c.putPassages, c.setPassageURIs, c.checkCited,
		c.checkExpectations, c.createPages, c.movePages, c.writeRevisions, c.archivePages, c.addRelations, c.endRelations,
	} {
		if err := step(); err != nil {
			return wiki.ChangeResult{}, err
		}
	}
	return result, nil
}

// Load existing records under the wiki lock. A missing record in either
// map is authoritative for this transaction.
func (c *commit) loadRegistrations() error {
	var keys []string
	for _, source := range c.change.Sources {
		keys = append(keys, source.Key)
	}
	for _, passage := range c.change.Passages {
		keys = append(keys, passage.Key, passage.Source)
	}
	for _, repair := range c.change.PassageURIs {
		keys = append(keys, repair.Passage)
	}
	if len(keys) == 0 {
		return nil
	}
	var err error
	c.documents, c.passages, err = lookupEvidence(c.ctx, c.q, c.wiki, unique(keys))
	return err
}

func (c *commit) putSources() error {
	for _, source := range c.change.Sources {
		if source.Key == "" || source.Title == "" {
			return invalid("a source needs a key and a title")
		}
		// A key that names a passage cannot come to name a document.
		if passage, ok := c.passages[source.Key]; ok {
			return &wiki.Error{
				Code:    wiki.CodeSourceMismatch,
				Message: fmt.Sprintf("the key %q names a passage of the source %q, and cannot name a source", source.Key, passage.Source),
				Details: map[string]any{"passage": source.Key, "stored": passage},
			}
		}
		stored, err := c.q.PutSource(c.ctx, c.wiki, source, c.change.ID)
		if err != nil {
			return err
		}
		// A key names one document for good. If the source was already stored
		// as a different one, the write above left that alone, and the change
		// fails here with nothing written.
		if _, err := stored.Merge(source); err != nil {
			return err
		}
		c.documents[source.Key] = stored
	}
	return nil
}

// putPassages registers passages. The wiki is held for writing, so what is
// checked here stays true until the change commits.
func (c *commit) putPassages() error {
	var inserts, updates []wiki.PassageRecord
	for _, passage := range c.change.Passages {
		// A passage belongs to a document that is registered.
		if _, ok := c.documents[passage.Source]; !ok {
			if parent, ok := c.passages[passage.Source]; ok {
				return &wiki.Error{
					Code:    wiki.CodeValidationFailed,
					Message: fmt.Sprintf("passage %q cannot be part of %q, which is itself a passage of the source %q", passage.Key, parent.Key, parent.Source),
					Details: map[string]any{"passage": passage.Key, "source": parent.Source},
				}
			}
			return &wiki.Error{
				Code:    wiki.CodeUnknownSource,
				Message: fmt.Sprintf("passage %q is in the source %q, and no source has that key", passage.Key, passage.Source),
				Details: map[string]any{"passage": passage.Key, "source": passage.Source},
			}
		}
		stored, exists := c.passages[passage.Key]
		if !exists {
			if document, ok := c.documents[passage.Key]; ok {
				return &wiki.Error{
					Code:    wiki.CodeSourceMismatch,
					Message: fmt.Sprintf("the key %q names a source, and cannot name a passage", passage.Key),
					Details: map[string]any{"source": passage.Key, "stored": document},
				}
			}
			inserts = append(inserts, passage)
			c.passages[passage.Key] = passage
		} else {
			// The key already names evidence. A put may add to what identifies
			// it, and never changes it.
			merged, err := stored.Merge(passage)
			if err != nil {
				return err
			}
			if merged != stored {
				c.passages[passage.Key] = merged
				updates = append(updates, merged)
			}
		}
	}
	for batch := range slices.Chunk(inserts, evidenceBatchSize) {
		if err := c.q.InsertPassages(c.ctx, c.wiki, batch, c.change.ID); err != nil {
			return err
		}
	}
	return c.updatePassages(updates)
}

func (c *commit) updatePassages(updates []wiki.PassageRecord) error {
	for batch := range slices.Chunk(updates, evidenceBatchSize) {
		if err := c.q.UpdatePassages(c.ctx, c.wiki, batch, c.change.ID); err != nil {
			return err
		}
	}
	return nil
}

// setPassageURIs repairs links. Each must still be what the change was planned
// against, so one repair never silently undoes another.
func (c *commit) setPassageURIs() error {
	var updates []wiki.PassageRecord
	for _, link := range c.change.PassageURIs {
		stored, exists := c.passages[link.Passage]
		if !exists {
			return &wiki.Error{
				Code:    wiki.CodeNotFound,
				Message: fmt.Sprintf("no passage has the key %q", link.Passage),
				Details: map[string]any{"passage": link.Passage},
			}
		}
		if stored.URI != link.From {
			return &wiki.Error{
				Code:    wiki.CodeConflict,
				Message: fmt.Sprintf("the link of passage %q has changed: it is now %q. Read the passage again before repairing its link", link.Passage, stored.URI),
				Details: map[string]any{"passage": link.Passage, "current_uri": stored.URI},
			}
		}
		stored.URI = link.To
		updates = append(updates, stored)
	}
	return c.updatePassages(updates)
}

func (c *commit) checkExpectations() error {
	for _, expected := range c.change.Expect {
		page, err := c.q.GetPage(c.ctx, c.wiki, expected.Page)
		if err != nil {
			return err
		}
		if expected.Revision != 0 && page.Revision != expected.Revision {
			return conflict(page, expected.Revision)
		}
		if expected.Slug != "" && page.Slug != expected.Slug {
			return &wiki.Error{
				Code:    wiki.CodeConflict,
				Message: fmt.Sprintf("page %q has moved to %q. Read it again before retrying", expected.Slug, page.Slug),
				Details: map[string]any{"page": page.Slug, "expected_slug": expected.Slug, "current_revision": page.Revision},
			}
		}
		archived := page.ArchivedAt != nil
		if expected.Archived != nil && archived != *expected.Archived {
			status := "unarchived"
			if archived {
				status = "archived"
			}
			return &wiki.Error{
				Code:    wiki.CodeConflict,
				Message: fmt.Sprintf("page %q is now %s. Read it again before retrying", page.Slug, status),
				Details: map[string]any{"page": page.Slug, "current_revision": page.Revision, "archived": archived, "expected_archived": *expected.Archived},
			}
		}
	}
	return nil
}

func conflict(page wiki.Page, expected int) error {
	return &wiki.Error{
		Code:    wiki.CodeConflict,
		Message: fmt.Sprintf("page %q is at revision %d, not %d", page.Slug, page.Revision, expected),
		Details: map[string]any{"page": page.Slug, "current_revision": page.Revision, "expected_revision": expected},
	}
}

func (c *commit) createPages() error {
	if len(c.change.Pages) == 0 {
		return nil
	}
	kinds, err := c.q.ListPageKinds(c.ctx, c.wiki)
	if err != nil {
		return err
	}
	registered := map[string]bool{}
	for _, kind := range kinds {
		registered[kind.Name] = true
	}
	for _, page := range c.change.Pages {
		if !registered[page.Kind] {
			return &wiki.Error{
				Code:    wiki.CodeValidationFailed,
				Message: fmt.Sprintf("page %q has kind %q, which this wiki has not registered", page.Slug, page.Kind),
				Details: map[string]any{"page": page.Slug, "kind": page.Kind},
			}
		}
		if err := c.checkSlug(page.Slug); err != nil {
			return err
		}
		if err := c.q.InsertPage(c.ctx, c.wiki, page, c.change.CreatedAt); err != nil {
			return err
		}
		if err := c.q.DeleteRedirect(c.ctx, c.wiki, page.Slug); err != nil {
			return err
		}
		if err := c.q.PointLinksAt(c.ctx, c.wiki, page.Slug, page.ID); err != nil {
			return err
		}
		for _, external := range page.ExternalIDs {
			if external.Scheme == "" || external.Value == "" {
				return invalid("an external id on page %q needs a scheme and a value", page.Slug)
			}
			holder, err := c.q.GetPageByExternalID(c.ctx, c.wiki, external)
			if err == nil {
				return &wiki.Error{
					Code:    wiki.CodeAlreadyExists,
					Message: fmt.Sprintf("external id %s already belongs to page %q", external, holder.Slug),
					Details: map[string]any{"external_id": external.String(), "page": holder.Slug},
				}
			}
			if !notFound(err) {
				return err
			}
			if err := c.q.InsertExternalID(c.ctx, c.wiki, page.ID, external); err != nil {
				return err
			}
		}
	}
	return nil
}

// checkSlug leaves any redirect in place until its replacement is installed.
// Deleting it then marks a new owner as requiring a page ID on future edits.
func (c *commit) checkSlug(slug string) error {
	holder, err := c.q.GetPageBySlug(c.ctx, c.wiki, slug)
	if err == nil {
		return &wiki.Error{
			Code:    wiki.CodeAlreadyExists,
			Message: fmt.Sprintf("a page already has the slug %q", slug),
			Details: map[string]any{"page": holder.Slug},
		}
	}
	if !notFound(err) {
		return err
	}
	return nil
}

func (c *commit) movePages() error {
	for _, move := range c.change.Moves {
		page, err := c.q.GetPage(c.ctx, c.wiki, move.Page)
		if err != nil {
			return err
		}
		if move.NewSlug == "" {
			return invalid("page %q cannot move to an empty slug", page.Slug)
		}
		if move.NewSlug == page.Slug {
			continue
		}
		if err := c.checkSlug(move.NewSlug); err != nil {
			return err
		}
		if err := c.q.SetPageSlug(c.ctx, c.wiki, page.ID, move.NewSlug); err != nil {
			return err
		}
		if err := c.q.DeleteRedirect(c.ctx, c.wiki, move.NewSlug); err != nil {
			return err
		}
		if err := c.q.PutRedirect(c.ctx, c.wiki, page.Slug, page.ID); err != nil {
			return err
		}
		if err := c.q.PointLinksAt(c.ctx, c.wiki, move.NewSlug, page.ID); err != nil {
			return err
		}
	}
	return nil
}

func (c *commit) writeRevisions() error {
	for _, revision := range c.change.Revisions {
		if revision.RequireFreeNames {
			err := wiki.CheckNewPageNames(revision.Content, func(normalized string) ([]wiki.PageSummary, error) {
				return c.q.ListPagesByName(c.ctx, c.wiki, normalized)
			})
			if err != nil {
				return err
			}
		}
		if revision.Number > 1 {
			advanced, err := c.q.AdvancePage(c.ctx, c.wiki, revision.Page, revision.Number-1, revision.Number)
			if err != nil {
				return err
			}
			if !advanced {
				page, err := c.q.GetPage(c.ctx, c.wiki, revision.Page)
				if err != nil {
					return err
				}
				return conflict(page, revision.Number-1)
			}
		}
		if err := c.q.InsertRevision(c.ctx, c.wiki, wiki.Revision{
			Page: revision.Page, Number: revision.Number, Change: c.change.ID, Content: revision.Content, CreatedAt: c.change.CreatedAt,
		}); err != nil {
			return err
		}
		if err := c.q.InsertRevisionCitations(c.ctx, c.wiki, revision.Page, revision.Number, revision.Citations); err != nil {
			return err
		}
		if err := c.derive(revision); err != nil {
			return err
		}
	}
	return nil
}

// derive rewrites what is kept about a page's current revision: its names, tags,
// links and search text.
func (c *commit) derive(revision wiki.NewRevision) error {
	var names []Name
	seen := map[string]bool{}
	for _, name := range append([]string{revision.Title}, revision.Aliases...) {
		normalized := wiki.NormalizeName(name)
		if normalized == "" || seen[normalized] {
			continue
		}
		seen[normalized] = true
		names = append(names, Name{Normalized: normalized, Name: name})
	}
	if err := c.q.ReplacePageNames(c.ctx, c.wiki, revision.Page, names); err != nil {
		return err
	}
	if err := c.q.ReplacePageTags(c.ctx, c.wiki, revision.Page, unique(revision.Tags)); err != nil {
		return err
	}
	if err := c.q.ReplaceLinks(c.ctx, c.wiki, revision.Page, unique(revision.Links)); err != nil {
		return err
	}
	return c.q.PutPageSearch(c.ctx, c.wiki, revision.Page,
		strings.Join(append([]string{revision.Title}, revision.Aliases...), "\n"),
		revision.Summary+"\n"+strings.Join(revision.Tags, " "),
		revision.Body)
}

func unique(values []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, value := range values {
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

func (c *commit) archivePages() error {
	for _, id := range c.change.Archive {
		page, err := c.q.GetPage(c.ctx, c.wiki, id)
		if err != nil {
			return err
		}
		if page.ArchivedAt != nil {
			continue
		}
		if err := c.q.SetPageArchived(c.ctx, c.wiki, id, &c.change.CreatedAt); err != nil {
			return err
		}
	}
	for _, id := range c.change.Unarchive {
		if _, err := c.q.GetPage(c.ctx, c.wiki, id); err != nil {
			return err
		}
		if err := c.q.SetPageArchived(c.ctx, c.wiki, id, nil); err != nil {
			return err
		}
	}
	return nil
}

func (c *commit) addRelations() error {
	if len(c.change.Relations) == 0 {
		return nil
	}
	types, err := c.q.ListRelationTypes(c.ctx, c.wiki)
	if err != nil {
		return err
	}
	registered := map[string]bool{}
	for _, relationType := range types {
		registered[relationType.Name] = true
	}
	for _, relation := range c.change.Relations {
		if !registered[relation.Type] {
			return &wiki.Error{
				Code:    wiki.CodeValidationFailed,
				Message: fmt.Sprintf("this wiki has not registered the relation type %q", relation.Type),
				Details: map[string]any{"type": relation.Type},
			}
		}
		for _, end := range []wiki.PageID{relation.From, relation.To} {
			if _, err := c.q.GetPage(c.ctx, c.wiki, end); err != nil {
				return err
			}
		}
		relation.Created, relation.End = c.change.ID, nil
		if err := c.q.InsertRelation(c.ctx, c.wiki, relation); err != nil {
			return err
		}
		if err := c.q.InsertRelationCitations(c.ctx, c.wiki, relation.ID, relation.Citations); err != nil {
			return err
		}
	}
	return nil
}

func (c *commit) endRelations() error {
	for _, ending := range c.change.EndRelations {
		relation, err := c.q.GetRelation(c.ctx, c.wiki, ending.Relation)
		if err != nil {
			return err
		}
		if relation.End != nil {
			return ended(relation)
		}
		if ending.ValidTo != "" && relation.ValidFrom != "" && ending.ValidTo < relation.ValidFrom {
			return invalid("relation %s started on %s and cannot end on %s", relation.ID, relation.ValidFrom, ending.ValidTo)
		}
		done, err := c.q.EndRelation(c.ctx, c.wiki, ending.Relation, c.change.ID, ending.Reason, ending.ValidTo)
		if err != nil {
			return err
		}
		if !done {
			return ended(relation)
		}
	}
	return nil
}

func ended(relation wiki.Relation) error {
	return &wiki.Error{
		Code:    wiki.CodeConflict,
		Message: fmt.Sprintf("relation %s has already been ended", relation.ID),
		Details: map[string]any{"relation": relation.ID.String()},
	}
}
