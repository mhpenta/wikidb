package wiki

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

const maxQueryRunes = 1000

// SearchProvider searches a host's index of current wiki pages. The service
// authorizes the caller in ctx for reading wikiID before calling Search.
// Implementations must be safe for concurrent use and restrict results to
// that wiki and the given filter, including the archive policy, before paging.
//
// Search receives a positive limit and the provider's own opaque cursor.
// Return hits in rank order with plain-text snippets and an empty NextCursor
// on the last page. Find propagates errors without retrying against the store.
type SearchProvider interface {
	Search(ctx context.Context, wikiID WikiID, query string, filter PageFilter, list ListRequest) (List[SearchHit], error)
}

// SearchProviderFunc adapts a function to a SearchProvider.
type SearchProviderFunc func(context.Context, WikiID, string, PageFilter, ListRequest) (List[SearchHit], error)

func (f SearchProviderFunc) Search(ctx context.Context, id WikiID, query string, filter PageFilter, list ListRequest) (List[SearchHit], error) {
	return f(ctx, id, query, filter, list)
}

func (in access) search(ctx context.Context, query string, filter PageFilter, list ListRequest) (List[SearchHit], error) {
	if in.provider == nil {
		return in.store.Search(ctx, query, filter, list)
	}
	limit, err := list.PageSize()
	if err != nil {
		return List[SearchHit]{}, err
	}
	list.Limit = limit
	return in.provider.Search(ctx, in.wiki.ID, query, filter, list)
}

// The problems Find can list.
const (
	// ProblemWanted lists the slugs that pages link to and no page has.
	ProblemWanted = "wanted"
	// ProblemOrphans lists the pages nothing leads to.
	ProblemOrphans = "orphans"
	// ProblemUncitedRelations lists the current relations with no citation.
	ProblemUncitedRelations = "uncited_relations"
)

// FindRequest says how to look for pages. At most one of Query, Name,
// ExternalID and Problem is set. With none, Find lists pages in slug order.
type FindRequest struct {
	// Query is a full-text search of titles, aliases, summaries, bodies and tags.
	Query string `json:"query,omitempty"`
	// Name finds the pages a name stands for: as a slug, as a slug that now
	// redirects, or as a title or an alias, ignoring case and punctuation.
	Name string `json:"name,omitempty"`
	// ExternalID finds the page tied to a record the host owns.
	ExternalID ExternalID `json:"external_id,omitzero"`
	// Problem lists what is wrong with the wiki: one of the Problem constants.
	Problem string `json:"problem,omitempty"`
	// The filter narrows a search or a list. It cannot be used with the others.
	PageFilter
	ListRequest
}

// FindResult is what Find found. Pages is filled by every way of finding except
// two: the wanted problem fills Wanted, since a wanted page is not a page yet,
// and the uncited relations problem fills Relations.
type FindResult struct {
	Pages      []FoundPage    `json:"pages,omitempty"`
	Wanted     []WantedPage   `json:"wanted,omitempty"`
	Relations  []RelationView `json:"relations,omitempty"`
	NextCursor string         `json:"next_cursor,omitempty"`
}

// FoundPage is a page Find found.
type FoundPage struct {
	PageSummary
	// Snippet is a piece of the text a search matched.
	Snippet string `json:"snippet,omitempty"`
	// Matched says how a name or an external ID led to the page: "slug",
	// "redirect", "name" or "external_id".
	Matched string `json:"matched,omitempty"`
}

// Find looks for pages. Finding nothing is not an error: the result is empty.
func (s *Service) Find(ctx context.Context, wiki string, request FindRequest) (FindResult, error) {
	in, err := s.open(ctx, wiki, PermissionRead)
	if err != nil {
		return FindResult{}, err
	}
	request.Query, request.Name, request.Problem = strings.TrimSpace(request.Query), oneLine(request.Name), strings.TrimSpace(request.Problem)
	external := ExternalID{Scheme: strings.TrimSpace(request.ExternalID.Scheme), Value: strings.TrimSpace(request.ExternalID.Value)}
	ways := 0
	for _, set := range []bool{request.Query != "", request.Name != "", external != ExternalID{}, request.Problem != ""} {
		if set {
			ways++
		}
	}
	if ways > 1 {
		return FindResult{}, invalid("give one of query, name, external_id and problem, not several")
	}
	if (request.PageFilter != PageFilter{}) && ways == 1 && request.Query == "" {
		return FindResult{}, invalid("kind, tag, prefix and include_archived narrow a search or a list. They cannot be used with name, external_id or problem")
	}
	if err := checkText("the query", request.Query, maxQueryRunes); err != nil {
		return FindResult{}, err
	}
	for _, field := range []struct {
		what, value string
	}{
		{"the name", request.Name},
		{"the problem", request.Problem},
		{"the external id scheme", external.Scheme},
		{"the external id value", external.Value},
		{"the page kind", request.Kind},
		{"the tag", request.Tag},
		{"the prefix", request.Prefix},
	} {
		if err := checkText(field.what, field.value, 0); err != nil {
			return FindResult{}, err
		}
	}

	switch {
	case request.Name != "":
		pages, err := resolveName(ctx, in.store, request.Name)
		return FindResult{Pages: pages}, err

	case external != ExternalID{}:
		if external.Scheme == "" || external.Value == "" {
			return FindResult{}, invalid("an external id needs a scheme and a value, such as cik and 0000320193")
		}
		page, err := in.store.PageByExternalID(ctx, external)
		if HasCode(err, CodeNotFound) {
			return FindResult{}, nil
		}
		if err != nil {
			return FindResult{}, err
		}
		summaries, err := in.store.PageSummaries(ctx, []PageID{page.ID})
		if err != nil {
			return FindResult{}, err
		}
		return FindResult{Pages: []FoundPage{{PageSummary: summaries[page.ID], Matched: "external_id"}}}, nil

	case request.Problem == ProblemWanted:
		listed, err := in.store.WantedPages(ctx, request.ListRequest)
		return FindResult{Wanted: listed.Items, NextCursor: listed.NextCursor}, err

	case request.Problem == ProblemOrphans:
		listed, err := in.store.Orphans(ctx, request.ListRequest)
		if err != nil {
			return FindResult{}, err
		}
		// Nothing needs to lead to the home page.
		if home, found, err := s.homePage(ctx, in.store); err != nil {
			return FindResult{}, err
		} else if found {
			before := len(listed.Items)
			listed.Items = slices.DeleteFunc(listed.Items, func(page PageSummary) bool { return page.Slug == home.Slug })
			if len(listed.Items) < before && listed.NextCursor != "" {
				// Top up the slot the home page occupied so pagination never
				// returns a short (or empty, at limit 1) page while orphans remain.
				extra, err := in.store.Orphans(ctx, ListRequest{Limit: 1, Cursor: listed.NextCursor})
				if err != nil {
					return FindResult{}, err
				}
				listed.Items = append(listed.Items, extra.Items...)
				listed.NextCursor = extra.NextCursor
			}
		}
		return FindResult{Pages: foundPages(listed.Items), NextCursor: listed.NextCursor}, nil

	case request.Problem == ProblemUncitedRelations:
		listed, err := in.store.Relations(ctx, RelationFilter{Uncited: true}, request.ListRequest)
		if err != nil {
			return FindResult{}, err
		}
		views, err := viewRelations(ctx, in.store, listed.Items, PageID{})
		return FindResult{Relations: views, NextCursor: listed.NextCursor}, err

	case request.Problem != "":
		known := []string{ProblemOrphans, ProblemUncitedRelations, ProblemWanted}
		return FindResult{}, &Error{
			Code:    CodeValidationFailed,
			Message: fmt.Sprintf("%q is not a problem that can be listed. The problems are: %s", request.Problem, strings.Join(known, ", ")),
			Details: map[string]any{"problems": known},
		}

	case request.Query != "":
		listed, err := in.search(ctx, request.Query, request.PageFilter, request.ListRequest)
		if err != nil {
			return FindResult{}, err
		}
		pages := make([]FoundPage, len(listed.Items))
		for i, hit := range listed.Items {
			pages[i] = FoundPage{PageSummary: hit.PageSummary, Snippet: hit.Snippet}
		}
		return FindResult{Pages: pages, NextCursor: listed.NextCursor}, nil
	}
	listed, err := in.store.ListPages(ctx, request.PageFilter, request.ListRequest)
	return FindResult{Pages: foundPages(listed.Items), NextCursor: listed.NextCursor}, err
}

func foundPages(summaries []PageSummary) []FoundPage {
	pages := make([]FoundPage, len(summaries))
	for i, summary := range summaries {
		pages[i] = FoundPage{PageSummary: summary}
	}
	return pages
}

// resolveName finds every page a name could stand for. A page reached by its
// slug comes first, since that is the most exact way to name one. Archived
// pages are found too, and say that they are archived: a page that was archived
// is better brought back than written a second time.
func resolveName(ctx context.Context, store WikiStore, name string) ([]FoundPage, error) {
	var found []FoundPage
	add := func(summary PageSummary, matched string) {
		if !slices.ContainsFunc(found, func(other FoundPage) bool { return other.Slug == summary.Slug }) {
			found = append(found, FoundPage{PageSummary: summary, Matched: matched})
		}
	}
	slugs := []string{name}
	if slug := Slugify(name); slug != "" && slug != name {
		slugs = append(slugs, slug)
	}
	for _, slug := range slugs {
		page, err := store.PageBySlug(ctx, slug)
		if HasCode(err, CodeNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		summaries, err := store.PageSummaries(ctx, []PageID{page.ID})
		if err != nil {
			return nil, err
		}
		matched := "slug"
		if page.Slug != slug {
			matched = "redirect"
		}
		add(summaries[page.ID], matched)
	}
	named, err := store.PagesByName(ctx, name)
	if err != nil {
		return nil, err
	}
	for _, summary := range named {
		add(summary, "name")
	}
	return found, nil
}

// findPage finds the page a slug names, following a redirect. A slug that names
// no page is refused with the slugs the caller may have meant.
func (in access) findPage(ctx context.Context, slug string) (Page, error) {
	slug = strings.TrimSpace(slug)
	if slug == "" {
		return Page{}, invalid("name a page by its slug")
	}
	if err := checkText("the page slug", slug, 0); err != nil {
		return Page{}, err
	}
	page, err := in.store.PageBySlug(ctx, slug)
	if HasCode(err, CodeNotFound) {
		missing := &Error{Code: CodeNotFound, Message: fmt.Sprintf("no page has the slug %q", slug), Details: map[string]any{"page": slug}}
		if suggestions := in.suggestPages(ctx, slug); len(suggestions) > 0 {
			missing.Message += ". Close matches: " + strings.Join(suggestions, ", ")
			missing.Details["suggestions"] = suggestions
		}
		return Page{}, missing
	}
	return page, err
}
