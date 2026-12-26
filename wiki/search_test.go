package wiki_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/mhpenta/wikidb/wiki"
)

func TestSearchProvider(t *testing.T) {
	f := setup(t, wiki.Options{})
	w, err := f.db.WikiBySlug(f.ctx, research)
	if err != nil {
		t.Fatal(err)
	}
	other, err := f.db.CreateWiki(f.ctx, "other", "Other")
	if err != nil {
		t.Fatal(err)
	}
	filter := wiki.PageFilter{Kind: "company", Prefix: "companies/", Tag: "energy", IncludeArchived: true}
	list := wiki.ListRequest{Limit: 2, Cursor: "index:after/4=="}
	hits := []wiki.SearchHit{
		{PageSummary: wiki.PageSummary{Slug: "companies/borealis", Title: "Borealis Energy", Kind: "company", Revision: 4, Archived: true}, Snippet: "First match"},
		{PageSummary: wiki.PageSummary{Slug: "companies/acme", Title: "Acme", Kind: "company", Revision: 2}, Snippet: "Second match"},
	}
	var calls []wiki.WikiID
	down := errors.New("index unavailable")
	provider := wiki.SearchProviderFunc(func(ctx context.Context, id wiki.WikiID, q string, got wiki.PageFilter, page wiki.ListRequest) (wiki.List[wiki.SearchHit], error) {
		calls = append(calls, id)
		if p, err := wiki.PrincipalFrom(ctx); err != nil || p != (wiki.Principal{Actor: "marc", Agent: "test-agent"}) {
			t.Fatalf("caller = %+v, %v", p, err)
		}
		if q == "Acme" {
			if page.Limit != 50 {
				t.Fatalf("default limit = %d", page.Limit)
			}
			return wiki.List[wiki.SearchHit]{}, down
		}
		if q != "host index" || got != filter || page != list {
			t.Fatalf("search = %q, %+v, %+v", q, got, page)
		}
		if id == other.ID {
			return wiki.List[wiki.SearchHit]{}, nil
		}
		return wiki.List[wiki.SearchHit]{Items: hits, NextCursor: "index:after/6=="}, nil
	})
	s := f.serve(f.db, wiki.Options{SearchProvider: provider})
	req := wiki.FindRequest{Query: " host index ", PageFilter: filter, ListRequest: list}
	found, err := s.Find(f.ctx, " research ", req)
	want := []wiki.FoundPage{
		{PageSummary: hits[0].PageSummary, Snippet: hits[0].Snippet},
		{PageSummary: hits[1].PageSummary, Snippet: hits[1].Snippet},
	}
	if err != nil || !slices.Equal(found.Pages, want) || found.NextCursor != "index:after/6==" {
		t.Fatalf("search result = %+v, %v", found, err)
	}
	if result, err := s.Find(f.ctx, "other", req); err != nil || len(result.Pages) != 0 {
		t.Fatalf("other wiki = %+v, %v", result, err)
	}
	acme := wiki.FindRequest{Query: "Acme"}
	if _, err := s.Find(f.ctx, research, acme); !errors.Is(err, down) {
		t.Fatalf("provider failure = %v", err)
	}
	if result, err := f.service.Find(f.ctx, research, acme); err != nil || len(result.Pages) == 0 {
		t.Fatalf("default search = %+v, %v", result, err)
	}
	if !slices.Equal(calls, []wiki.WikiID{w.ID, other.ID, w.ID}) {
		t.Errorf("provider calls = %v", calls)
	}
}

func TestSearchProviderOnlyReceivesAuthorizedFullTextQueries(t *testing.T) {
	f := setup(t, wiki.Options{})
	s := f.serve(f.db, wiki.Options{
		Authorizer: wiki.AuthorizerFunc(func(_ context.Context, p wiki.Principal, _ wiki.Wiki, permission wiki.Permission) error {
			if p.Actor != "marc" || permission != wiki.PermissionRead {
				return &wiki.Error{Code: wiki.CodeForbidden}
			}
			return nil
		}),
		SearchProvider: wiki.SearchProviderFunc(func(_ context.Context, _ wiki.WikiID, q string, _ wiki.PageFilter, _ wiki.ListRequest) (wiki.List[wiki.SearchHit], error) {
			t.Fatalf("unexpected full-text search for %q", q)
			return wiki.List[wiki.SearchHit]{}, nil
		}),
	})
	guest := wiki.WithPrincipal(t.Context(), wiki.Principal{Actor: "guest"})
	for _, tc := range []struct {
		ctx  context.Context
		req  wiki.FindRequest
		code wiki.Code
	}{
		{t.Context(), wiki.FindRequest{Query: "secret"}, wiki.CodeUnauthenticated},
		{guest, wiki.FindRequest{Query: "secret"}, wiki.CodeForbidden},
		{f.ctx, wiki.FindRequest{Query: "x", Name: "Acme"}, wiki.CodeValidationFailed},
		{f.ctx, wiki.FindRequest{Query: strings.Repeat("x", 1001)}, wiki.CodeLimitExceeded},
		{f.ctx, wiki.FindRequest{Query: "x", PageFilter: wiki.PageFilter{Tag: "bad\x00"}}, wiki.CodeValidationFailed},
		{f.ctx, wiki.FindRequest{Query: "x", ListRequest: wiki.ListRequest{Limit: -1}}, wiki.CodeValidationFailed},
		{f.ctx, wiki.FindRequest{Query: "x", ListRequest: wiki.ListRequest{Limit: 501}}, wiki.CodeLimitExceeded},
	} {
		if _, err := s.Find(tc.ctx, research, tc.req); !wiki.HasCode(err, tc.code) {
			t.Errorf("Find(%+v) = %v, want %s", tc.req, err, tc.code)
		}
	}
	for _, req := range []wiki.FindRequest{
		{Query: "  ", PageFilter: wiki.PageFilter{Kind: "company"}},
		{Name: "Acme"}, {ExternalID: wiki.ExternalID{Scheme: "ticker", Value: "ABC"}},
		{Problem: wiki.ProblemWanted}, {Problem: wiki.ProblemOrphans}, {Problem: wiki.ProblemUncitedRelations},
	} {
		if _, err := s.Find(f.ctx, research, req); err != nil {
			t.Errorf("Find(%+v) = %v", req, err)
		}
	}
}

func TestMissingPageSuggestionsUseSearchProvider(t *testing.T) {
	f := setup(t, wiki.Options{SearchProvider: wiki.SearchProviderFunc(func(_ context.Context, _ wiki.WikiID, q string, _ wiki.PageFilter, list wiki.ListRequest) (wiki.List[wiki.SearchHit], error) {
		if q != "northern lights" || list.Limit != 3 {
			t.Fatalf("suggestion search = %q, %+v", q, list)
		}
		return wiki.List[wiki.SearchHit]{Items: []wiki.SearchHit{{PageSummary: wiki.PageSummary{Slug: "companies/borealis"}}}}, nil
	})})
	_, err := f.service.Read(f.ctx, research, wiki.ReadRequest{Page: "unknown/northern-lights"})
	if !wiki.HasCode(err, wiki.CodeNotFound) || !strings.Contains(err.Error(), "companies/borealis") {
		t.Errorf("missing page = %v", err)
	}
}
