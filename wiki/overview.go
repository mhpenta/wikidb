package wiki

import (
	"context"
	"slices"

	"github.com/mhpenta/wikidb/markdown"
)

// Overview is what an agent needs before it uses a wiki: its vocabulary, the
// host's guidance, and how much is in it.
type Overview struct {
	Wiki          Wiki           `json:"wiki"`
	Conventions   string         `json:"conventions,omitempty"`
	PageKinds     []PageKind     `json:"page_kinds"`
	RelationTypes []RelationType `json:"relation_types"`
	Stats         Stats          `json:"stats"`
	// Home is the wiki's home page, or where it would be.
	Home HomePage `json:"home"`
	// Limits are the limits the host set, so an agent knows how large a page
	// can be and when one comes back as an outline.
	Limits Limits `json:"limits"`
}

// HomePage is a wiki's way in: one short page, kept by the agents that write
// the wiki, that says what the wiki covers and links to its main pages. An
// agent that starts from it reaches most pages by following links, and searches
// only for the rest.
//
// The home page is the page at the slug the host chose in Options.Home. It is
// never counted as an orphan, since nothing needs to link to it.
type HomePage struct {
	Slug string `json:"slug"`
	// Missing means the wiki has no page at the slug yet, or has archived it.
	// The other fields are then empty.
	Missing  bool   `json:"missing,omitempty"`
	Title    string `json:"title,omitempty"`
	Summary  string `json:"summary,omitempty"`
	Revision int    `json:"revision,omitempty"`
	// Body is the whole body, unless it is over Limits.HomeBodyBytes. Then
	// Truncated is set, Body holds the text before the first heading, and
	// Outline lists the sections there are to read.
	Body      string    `json:"body,omitempty"`
	BodyBytes int       `json:"body_bytes,omitempty"`
	Truncated bool      `json:"truncated,omitempty"`
	Outline   []Heading `json:"outline,omitempty"`
}

// Overview describes a wiki. It needs PermissionRead, as every read does.
func (s *Service) Overview(ctx context.Context, wiki string) (Overview, error) {
	in, err := s.open(ctx, wiki, PermissionRead)
	if err != nil {
		return Overview{}, err
	}
	overview := Overview{Wiki: in.wiki, Conventions: s.conventions, Limits: s.limits}
	if overview.PageKinds, err = in.store.PageKinds(ctx); err != nil {
		return Overview{}, err
	}
	if overview.RelationTypes, err = in.store.RelationTypes(ctx); err != nil {
		return Overview{}, err
	}
	if overview.Stats, err = in.store.Stats(ctx); err != nil {
		return Overview{}, err
	}
	overview.Home = HomePage{Slug: s.home, Missing: true}
	page, found, err := s.homePage(ctx, in.store)
	if err != nil || !found {
		return overview, err
	}
	revision, err := in.store.Revision(ctx, page.ID, page.Revision)
	if err != nil {
		return Overview{}, err
	}
	home := HomePage{Slug: page.Slug, Title: revision.Title, Summary: revision.Summary, Revision: page.Revision, BodyBytes: len(revision.Body)}
	document := markdown.Parse(revision.Body)
	if home.Body, home.Truncated = short(document, revision.Body, s.limits.HomeBodyBytes); home.Truncated {
		home.Outline = outline(document)
	}
	overview.Home = home

	// The store counts the home page as an orphan when nothing leads to it.
	orphan, err := isOrphan(ctx, in.store, page)
	if err != nil {
		return Overview{}, err
	}
	if orphan && overview.Stats.Orphans > 0 {
		overview.Stats.Orphans--
	}
	return overview, nil
}

// homePage finds the wiki's home page. An archived one counts as none.
func (s *Service) homePage(ctx context.Context, store WikiStore) (Page, bool, error) {
	page, err := store.PageBySlug(ctx, s.home)
	if HasCode(err, CodeNotFound) {
		return Page{}, false, nil
	}
	return page, err == nil && page.ArchivedAt == nil, err
}

// isOrphan reports whether a page has no current relations and no incoming
// links from other unarchived pages.
func isOrphan(ctx context.Context, store WikiStore, page Page) (bool, error) {
	related, err := store.Relations(ctx, RelationFilter{Page: page.ID}, ListRequest{Limit: 1})
	if err != nil || len(related.Items) > 0 {
		return false, err
	}
	var request ListRequest
	for {
		backlinks, err := store.Backlinks(ctx, page.ID, request)
		if err != nil {
			return false, err
		}
		if slices.ContainsFunc(backlinks.Items, func(from PageSummary) bool { return !from.Archived && from.Slug != page.Slug }) {
			return false, nil
		}
		if backlinks.NextCursor == "" {
			return true, nil
		}
		request.Cursor = backlinks.NextCursor
	}
}
