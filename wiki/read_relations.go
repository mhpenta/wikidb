package wiki

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
)

// PageRef names a page at one end of a relation.
type PageRef struct {
	Slug     string `json:"slug"`
	Title    string `json:"title"`
	Kind     string `json:"kind"`
	Archived bool   `json:"archived,omitempty"`
}

// RelationView is a relation with its pages named, so an agent does not have to
// look them up.
type RelationView struct {
	// ID is zero for a relation that a dry run would add.
	ID   RelationID `json:"id,omitzero"`
	Type string     `json:"type"`
	From PageRef    `json:"from"`
	To   PageRef    `json:"to"`
	// Direction and Label say how the relation reads from the page being viewed,
	// and are empty when no page is. Direction is "out" when the page is the from
	// end, "in" when it is the to end, and "both" for a symmetric type. Label is
	// the type's name, or its inverse label when the direction is "in" and the
	// type has one: an owns relation reads "owned_by" from the asset.
	Direction string `json:"direction,omitempty"`
	Label     string `json:"label,omitempty"`

	Properties json.RawMessage `json:"properties,omitempty"`
	ValidFrom  Date            `json:"valid_from,omitempty"`
	ValidTo    Date            `json:"valid_to,omitempty"`
	Note       string          `json:"note,omitempty"`
	Citations  []Citation      `json:"citations,omitempty"`
	// Ended says how the relation stopped being current, if it has.
	Ended EndReason `json:"ended,omitempty"`
}

// viewRelations names the pages of relations. viewer is the page they are seen
// from, or zero.
func viewRelations(ctx context.Context, store WikiStore, relations []Relation, viewer PageID) ([]RelationView, error) {
	if len(relations) == 0 {
		return nil, nil
	}
	var ids []PageID
	for _, relation := range relations {
		for _, id := range []PageID{relation.From, relation.To} {
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
	}
	pages, err := store.PageSummaries(ctx, ids)
	if err != nil {
		return nil, err
	}
	types := map[string]RelationType{}
	if !viewer.IsZero() {
		defined, err := store.RelationTypes(ctx)
		if err != nil {
			return nil, err
		}
		for _, relationType := range defined {
			types[relationType.Name] = relationType
		}
	}
	ref := func(id PageID) PageRef {
		page := pages[id]
		return PageRef{Slug: page.Slug, Title: page.Title, Kind: page.Kind, Archived: page.Archived}
	}
	views := make([]RelationView, len(relations))
	for i, relation := range relations {
		view := RelationView{
			ID: relation.ID, Type: relation.Type, From: ref(relation.From), To: ref(relation.To),
			Properties: relation.Properties, ValidFrom: relation.ValidFrom, ValidTo: relation.ValidTo, Note: relation.Note, Citations: relation.Citations,
		}
		if relation.End != nil {
			view.Ended = relation.End.Reason
		}
		if !viewer.IsZero() {
			relationType := types[relation.Type]
			view.Label = relation.Type
			switch {
			case relationType.Symmetric:
				view.Direction = "both"
			case relation.From == viewer:
				view.Direction = "out"
			default:
				view.Direction = "in"
				if relationType.InverseLabel != "" {
					view.Label = relationType.InverseLabel
				}
			}
		}
		views[i] = view
	}
	return views, nil
}

// RelationsRequest says which relations to list. Empty fields match everything.
type RelationsRequest struct {
	// Page lists the relations with this page at either end.
	Page string `json:"page,omitempty"`
	Type string `json:"type,omitempty"`
	// IncludeEnded also lists relations that were ended or retracted.
	IncludeEnded bool `json:"include_ended,omitempty"`
	// AsOf lists the relations that held in the world on that day, as
	// RelationFilter.AsOf describes. It cannot be used with IncludeEnded.
	AsOf Date `json:"as_of,omitempty"`
	ListRequest
}

// Relations lists relations, oldest first, with their pages named.
//
// By default it lists current relations. IncludeEnded also returns ended and
// retracted relations. A current relation can have a ValidTo in the past.
// Use AsOf to find the relations that held on a particular day.
func (s *Service) Relations(ctx context.Context, wiki string, request RelationsRequest) (List[RelationView], error) {
	in, err := s.open(ctx, wiki, PermissionRead)
	if err != nil {
		return List[RelationView]{}, err
	}
	asOf := Date(strings.TrimSpace(string(request.AsOf)))
	if err := asOf.Validate(); err != nil {
		return List[RelationView]{}, err
	}
	if asOf != "" && request.IncludeEnded {
		return List[RelationView]{}, invalid("as_of lists what held on one day: ended relations that held then, and never retracted ones. Leave include_ended out, or leave as_of out to see every relation")
	}
	filter := RelationFilter{Type: strings.TrimSpace(request.Type), IncludeEnded: request.IncludeEnded, AsOf: asOf}
	if filter.Type != "" {
		defined, err := in.store.RelationTypes(ctx)
		if err != nil {
			return List[RelationView]{}, err
		}
		names := make([]string, len(defined))
		for i, relationType := range defined {
			names[i] = relationType.Name
		}
		if !slices.Contains(names, filter.Type) {
			return List[RelationView]{}, unknownName("relation type", "type", filter.Type, names)
		}
	}
	if strings.TrimSpace(request.Page) != "" {
		page, err := findPage(ctx, in.store, request.Page)
		if err != nil {
			return List[RelationView]{}, err
		}
		filter.Page = page.ID
	}
	listed, err := in.store.Relations(ctx, filter, request.ListRequest)
	if err != nil {
		return List[RelationView]{}, err
	}
	views, err := viewRelations(ctx, in.store, listed.Items, filter.Page)
	if err != nil {
		return List[RelationView]{}, err
	}
	if views == nil {
		views = []RelationView{}
	}
	return List[RelationView]{Items: views, NextCursor: listed.NextCursor}, nil
}
