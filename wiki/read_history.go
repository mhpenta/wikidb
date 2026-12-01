package wiki

import (
	"context"
	"slices"
)

const (
	historyDiffLines = 200
	historyContext   = 3
)

// History lists a page's revisions, newest first, with who made each and why.
func (s *Service) History(ctx context.Context, wiki, page string, list ListRequest) (List[RevisionInfo], error) {
	in, err := s.open(ctx, wiki, PermissionRead)
	if err != nil {
		return List[RevisionInfo]{}, err
	}
	found, err := findPage(ctx, in.store, page)
	if err != nil {
		return List[RevisionInfo]{}, err
	}
	return in.store.History(ctx, found.ID, list)
}

// RevisionDiff is what changed between two revisions of a page.
type RevisionDiff struct {
	Page string `json:"page"`
	From int    `json:"from"`
	To   int    `json:"to"`
	// Changed names the parts that differ: title, summary, aliases, body,
	// properties and tags.
	Changed []string `json:"changed"`
	// Fields holds the old and the new value of each part that differs, except
	// the body.
	Fields []FieldChange `json:"fields,omitempty"`
	// BodyDiff is the change to the body, in unified diff form.
	BodyDiff          string `json:"body_diff,omitempty"`
	BodyDiffTruncated bool   `json:"body_diff_truncated,omitempty"`
}

// FieldChange is the old and the new value of one part of a page.
type FieldChange struct {
	Field string `json:"field"`
	From  any    `json:"from"`
	To    any    `json:"to"`
}

// Diff compares two revisions of a page. A zero to means the current revision,
// and a zero from means the revision before to. The first revision is compared
// with an empty page.
func (s *Service) Diff(ctx context.Context, wiki, page string, from, to int) (RevisionDiff, error) {
	in, err := s.open(ctx, wiki, PermissionRead)
	if err != nil {
		return RevisionDiff{}, err
	}
	found, err := findPage(ctx, in.store, page)
	if err != nil {
		return RevisionDiff{}, err
	}
	if to == 0 {
		to = found.Revision
	}
	explicit := from != 0
	if !explicit {
		from = to - 1
	}
	if explicit && from == to {
		return RevisionDiff{}, invalid("from and to are both revision %d. Give two different revisions", to)
	}
	after, err := loadRevision(ctx, in.store, found, to)
	if err != nil {
		return RevisionDiff{}, err
	}
	var before Revision
	if explicit || from > 0 {
		if before, err = loadRevision(ctx, in.store, found, from); err != nil {
			return RevisionDiff{}, err
		}
	}
	diff := RevisionDiff{Page: found.Slug, From: from, To: to}
	diff.Changed, diff.Fields = compare(before.Content, after.Content)
	diff.BodyDiff, diff.BodyDiffTruncated = diffLines(before.Body, after.Body, historyContext, historyDiffLines)
	return diff, nil
}

// compare names the parts of a page that differ between two revisions, and
// gives both values of each part except the body, which a diff shows better.
func compare(before, after Content) (changed []string, fields []FieldChange) {
	changed = []string{}
	note := func(name string, same bool, from, to any) {
		if same {
			return
		}
		changed = append(changed, name)
		if name != "body" {
			fields = append(fields, FieldChange{Field: name, From: from, To: to})
		}
	}
	list := func(values []string) []string {
		if values == nil {
			return []string{}
		}
		return values
	}
	note("title", before.Title == after.Title, before.Title, after.Title)
	note("summary", before.Summary == after.Summary, before.Summary, after.Summary)
	note("aliases", slices.Equal(before.Aliases, after.Aliases), list(before.Aliases), list(after.Aliases))
	note("body", before.Body == after.Body, nil, nil)
	note("properties", string(canonical(before.Properties)) == string(canonical(after.Properties)), before.Properties, after.Properties)
	note("tags", slices.Equal(before.Tags, after.Tags), list(before.Tags), list(after.Tags))
	return changed, fields
}

// ChangeFeed is a run of the wiki's changes, oldest first.
type ChangeFeed struct {
	Changes []ChangeRecord `json:"changes"`
	// Next is the sequence number to pass as after to get the changes that
	// follow. It never skips a change, even one that commits late.
	Next int64 `json:"next"`
}

// Changes lists the changes committed after a sequence number, so a caller can
// catch up on what others did. Start from zero to read from the beginning.
func (s *Service) Changes(ctx context.Context, wiki string, after int64, limit int) (ChangeFeed, error) {
	in, err := s.open(ctx, wiki, PermissionRead)
	if err != nil {
		return ChangeFeed{}, err
	}
	if after < 0 {
		return ChangeFeed{}, invalid("after is a sequence number, and cannot be negative")
	}
	changes, err := in.store.Changes(ctx, after, limit)
	if err != nil {
		return ChangeFeed{}, err
	}
	feed := ChangeFeed{Changes: changes, Next: after}
	if feed.Changes == nil {
		feed.Changes = []ChangeRecord{}
	}
	if len(changes) > 0 {
		feed.Next = changes[len(changes)-1].Seq
	}
	return feed, nil
}
