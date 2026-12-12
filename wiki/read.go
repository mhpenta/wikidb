package wiki

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mhpenta/wikidb/markdown"
)

const (
	// DefaultReadBodyBytes is the largest body Read returns whole unless a host
	// sets Limits.ReadBodyBytes.
	DefaultReadBodyBytes = 32 << 10

	// How much of what surrounds a page Read returns with it.
	readRelations = 50
	readBacklinks = 10
	readSources   = 50
)

// ReadRequest names a page to read, and how much of it.
type ReadRequest struct {
	Page string `json:"page"`
	// Revision is the revision to show. Zero means the current one.
	Revision int `json:"revision,omitempty"`
	// Section shows one section of the body in place of the whole body. It is a
	// heading, named the way an edit names one.
	Section string `json:"section,omitempty"`
	// Full returns the whole body even when it is over the read limit.
	Full bool `json:"full,omitempty"`
}

// PageView is a page with what an agent needs to understand it and edit it.
type PageView struct {
	// PageID is stable across moves. Send it as expected_page_id on edits.
	PageID         PageID `json:"page_id"`
	RequiresPageID bool   `json:"requires_page_id,omitempty"`

	Slug string `json:"slug"`
	// RedirectedFrom is the slug that was asked for, when a redirect led here.
	RedirectedFrom string       `json:"redirected_from,omitempty"`
	Kind           string       `json:"kind"`
	ExternalIDs    []ExternalID `json:"external_ids,omitempty"`
	Archived       bool         `json:"archived,omitempty"`
	// Revision is the revision shown. CurrentRevision is the page's latest, which
	// is the one an edit must be based on.
	Revision        int `json:"revision"`
	CurrentRevision int `json:"current_revision"`
	// RevisionCreatedAt is the timestamp of the revision shown.
	RevisionCreatedAt time.Time `json:"revision_created_at,omitzero"`

	Title      string          `json:"title"`
	Summary    string          `json:"summary,omitempty"`
	Aliases    []string        `json:"aliases,omitempty"`
	Properties json.RawMessage `json:"properties,omitempty"`
	Tags       []string        `json:"tags,omitempty"`

	// Body is the body, or the one section that was asked for.
	Body string `json:"body"`
	// BodyBytes is the size of the whole body.
	BodyBytes int `json:"body_bytes"`
	// Truncated means the body is over the read limit, so Body holds only the
	// text before the first heading, or nothing if that alone is over the limit.
	// The outline says which sections there are to ask for.
	Truncated bool      `json:"truncated,omitempty"`
	Outline   []Heading `json:"outline,omitempty"`

	// Sources are the sources cited in Body, each once, in the order cited. A
	// source appears once however many of its passages are cited.
	Sources []Source `json:"sources,omitempty"`
	// Passages are the registered passages cited in Body, each once, in the
	// order cited. Each names its source, which is among Sources.
	Passages []PassageRecord `json:"passages,omitempty"`
	// SourcesTruncated reports that Body cites more sources or passages than
	// the read returns.
	SourcesTruncated bool `json:"sources_truncated,omitempty"`

	// The fields below describe the wiki as it is now, so they are filled only
	// when the current revision is shown.

	// WantedLinks are the slugs the body links to that no page has.
	WantedLinks []string `json:"wanted_links,omitempty"`
	// Relations are the page's current relations, in both directions.
	// RelationsNext is set when there are more: pass it to Relations.
	Relations     []RelationView `json:"relations,omitempty"`
	RelationsNext string         `json:"relations_next,omitempty"`
	// BacklinkCount is how many pages link here. Backlinks are the first few.
	BacklinkCount int           `json:"backlink_count"`
	Backlinks     []PageSummary `json:"backlinks,omitempty"`
}

// Heading is a heading in a page's outline.
type Heading struct {
	// Level is the number of # marks, from 1 to 6.
	Level int    `json:"level"`
	Text  string `json:"text"`
	// Bytes is the size of the heading's whole section, subsections included.
	Bytes int `json:"bytes"`
}

// Read returns one page.
func (s *Service) Read(ctx context.Context, wiki string, request ReadRequest) (PageView, error) {
	in, err := s.open(ctx, wiki, PermissionRead)
	if err != nil {
		return PageView{}, err
	}
	// Each change advances LastSeq atomically with its revisions and graph.
	// Bracket the complete view, including relation labels, with both counters.
	for range 3 {
		view, readErr := s.readPage(ctx, in.store, request)
		current, err := s.store.Wiki(ctx, in.wiki.ID)
		if err != nil {
			return PageView{}, err
		}
		if current.LastSeq == in.wiki.LastSeq && current.VocabularyVersion == in.wiki.VocabularyVersion {
			return view, readErr
		}
		in.wiki = current
	}
	return PageView{}, &Error{Code: CodeConflict, Message: "the wiki changed repeatedly during the read. Retry the request"}
}

func (s *Service) readPage(ctx context.Context, store WikiStore, request ReadRequest) (PageView, error) {
	asked := strings.TrimSpace(request.Page)
	page, err := findPage(ctx, store, asked)
	if err != nil {
		return PageView{}, err
	}
	number := request.Revision
	if number == 0 {
		number = page.Revision
	}
	revision, err := loadRevision(ctx, store, page, number)
	if err != nil {
		return PageView{}, err
	}
	view := PageView{
		PageID: page.ID, RequiresPageID: page.RequiresPageID,
		Slug: page.Slug, Kind: page.Kind, ExternalIDs: page.ExternalIDs, Archived: page.ArchivedAt != nil,
		Revision: number, CurrentRevision: page.Revision, RevisionCreatedAt: revision.CreatedAt,
		Title: revision.Title, Summary: revision.Summary, Aliases: revision.Aliases, Properties: revision.Properties, Tags: revision.Tags,
		Body: revision.Body, BodyBytes: len(revision.Body),
	}
	if page.Slug != asked {
		view.RedirectedFrom = asked
	}

	document := markdown.Parse(revision.Body)
	view.Outline = outline(document)
	section := strings.TrimSpace(request.Section)
	switch {
	case section != "":
		if view.Body, err = document.Section(request.Section); err != nil {
			if coded, ok := sectionError(err); ok {
				return PageView{}, coded
			}
			return PageView{}, err
		}
	case !request.Full:
		view.Body, view.Truncated = short(document, revision.Body, s.limits.ReadBodyBytes)
	}

	var keys []string
	if section == "" && !view.Truncated {
		cited, err := store.Citations(ctx, page.ID, number)
		if err != nil {
			return PageView{}, err
		}
		for _, citation := range cited {
			keys = append(keys, citation.Source)
		}
	} else {
		for _, citation := range markdown.Parse(view.Body).Citations() {
			keys = append(keys, citation.Key)
		}
	}
	if err := view.addEvidence(ctx, store, keys); err != nil {
		return PageView{}, err
	}
	if number != page.Revision {
		return view, nil
	}

	links, err := store.Links(ctx, page.ID)
	if err != nil {
		return PageView{}, err
	}
	for _, link := range links {
		if link.To.IsZero() {
			view.WantedLinks = append(view.WantedLinks, link.Target)
		}
	}
	relations, err := store.Relations(ctx, RelationFilter{Page: page.ID}, ListRequest{Limit: readRelations})
	if err != nil {
		return PageView{}, err
	}
	if view.Relations, err = viewRelations(ctx, store, relations.Items, page.ID); err != nil {
		return PageView{}, err
	}
	view.RelationsNext = relations.NextCursor
	if view.BacklinkCount, err = store.CountBacklinks(ctx, page.ID); err != nil {
		return PageView{}, err
	}
	backlinks, err := store.Backlinks(ctx, page.ID, ListRequest{Limit: readBacklinks})
	if err != nil {
		return PageView{}, err
	}
	view.Backlinks = backlinks.Items
	return view, nil
}

// Backlinks lists the pages whose current revision links to a page.
func (s *Service) Backlinks(ctx context.Context, wiki, page string, list ListRequest) (List[PageSummary], error) {
	in, err := s.open(ctx, wiki, PermissionRead)
	if err != nil {
		return List[PageSummary]{}, err
	}
	found, err := findPage(ctx, in.store, page)
	if err != nil {
		return List[PageSummary]{}, err
	}
	return in.store.Backlinks(ctx, found.ID, list)
}

// short returns what is shown of a body: all of it, or when it is over the
// limit, only the text before its first heading. It shows nothing when that
// text is over the limit too, or when the body has no headings to list.
func short(document *markdown.Document, body string, limit int) (shown string, truncated bool) {
	if limit < 0 || len(body) <= limit {
		return body, false
	}
	if shown = document.Lead(); len(shown) > limit || len(document.Outline()) == 0 {
		shown = ""
	}
	return shown, true
}

func outline(document *markdown.Document) []Heading {
	var headings []Heading
	for _, heading := range document.Outline() {
		headings = append(headings, Heading{Level: heading.Level, Text: heading.Text, Bytes: heading.Size})
	}
	return headings
}

// loadRevision returns one revision of a page, and says which revisions the
// page has when it is asked for one it does not have.
func loadRevision(ctx context.Context, store WikiStore, page Page, number int) (Revision, error) {
	if number >= 1 && number <= page.Revision {
		revision, err := store.Revision(ctx, page.ID, number)
		if !HasCode(err, CodeNotFound) {
			return revision, err
		}
	}
	return Revision{}, &Error{
		Code:    CodeNotFound,
		Message: fmt.Sprintf("page %q has no revision %d. Its revisions run from 1 to %d", page.Slug, number, page.Revision),
		Details: map[string]any{"page": page.Slug, "current_revision": page.Revision},
	}
}

// sectionError turns a markdown section lookup failure into an Error for an agent.
func sectionError(err error) (*Error, bool) {
	var missing *markdown.SectionNotFoundError
	var several *markdown.AmbiguousSectionError
	switch {
	case errors.As(err, &missing):
		sections := missing.Available
		if sections == nil {
			sections = []string{}
		}
		return &Error{
			Code:    CodeSectionNotFound,
			Message: fmt.Sprintf("the page has no heading %q", missing.Heading),
			Details: map[string]any{"sections": sections},
		}, true
	case errors.As(err, &several):
		matches := make([]map[string]any, len(several.Matches))
		for i, match := range several.Matches {
			matches[i] = map[string]any{"line": match.Line, "heading": strings.Repeat("#", match.Level) + " " + match.Text}
		}
		return &Error{
			Code:    CodeAmbiguousText,
			Message: fmt.Sprintf("%d headings read %q. Write the heading with its # marks to pick one by level", len(matches), several.Heading),
			Details: map[string]any{"count": len(matches), "matches": matches},
		}, true
	}
	return nil, false
}
