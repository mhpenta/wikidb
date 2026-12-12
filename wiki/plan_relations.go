package wiki

import (
	"fmt"
	"slices"
	"strings"
)

// addition is a relation the change adds.
type addition struct {
	relation     Relation
	relationType RelationType
	from, to     *draft
}

func (p *plan) relationType(name string) (RelationType, error) {
	if p.types == nil {
		types, err := p.store.RelationTypes(p.ctx)
		if err != nil {
			return RelationType{}, err
		}
		p.types = map[string]RelationType{}
		for _, relationType := range types {
			p.types[relationType.Name] = relationType
		}
	}
	name = strings.TrimSpace(name)
	if relationType, ok := p.types[name]; ok {
		return relationType, nil
	}
	return RelationType{}, unknownName("relation type", "type", name, sortedKeys(p.types))
}

func (p *plan) addRelation(op *AddRelation) error {
	relationType, err := p.relationType(op.Type)
	if err != nil {
		return err
	}
	from, err := p.page(op.From)
	if err != nil {
		return err
	}
	to, err := p.page(op.To)
	if err != nil {
		return err
	}
	if from == to {
		return invalid("a relation needs two different pages, and both ends are %q", from.slug)
	}
	if !fits(relationType, from.kind, to.kind) {
		refused := &Error{
			Code: CodeValidationFailed,
			Message: fmt.Sprintf("a %s relation runs from %s to %s, but %q is a %s page and %q is a %s page",
				relationType.Name, anyOf(relationType.FromKinds), anyOf(relationType.ToKinds), from.slug, from.kind, to.slug, to.kind),
			Details: map[string]any{"type": relationType.Name, "from_kinds": relationType.FromKinds, "to_kinds": relationType.ToKinds},
		}
		if fits(relationType, to.kind, from.kind) {
			refused.Message += fmt.Sprintf(". Swap them: from %q to %q", to.slug, from.slug)
		}
		return refused
	}
	properties, err := cleanObject("the properties", op.Properties, MaxPropertiesBytes)
	if err != nil {
		return err
	}
	problems, err := p.service.schemas.check(relationType.PropertiesSchema, properties)
	if err != nil {
		return err
	}
	if len(problems) > 0 {
		return misfit(fmt.Sprintf("a %s relation", relationType.Name), problems)
	}
	if op.ValidFrom != "" && op.ValidTo != "" && op.ValidTo < op.ValidFrom {
		return invalid("the relation ends on %s, before it starts on %s", op.ValidTo, op.ValidFrom)
	}
	note := strings.TrimSpace(op.Note)
	if err := checkText("the note", note, maxNoteRunes); err != nil {
		return err
	}
	if err := p.preloadCitations(op.Citations); err != nil {
		return err
	}
	var citations []Citation
	seen := make(map[Citation]bool)
	for _, citation := range op.Citations {
		citation = Citation{Source: strings.TrimSpace(citation.Source), Locator: oneLine(citation.Locator)}
		if citation.Source == "" {
			return invalid("a citation needs the key of its source")
		}
		if err := checkText("a locator", citation.Locator, maxSummaryRunes); err != nil {
			return err
		}
		if seen[citation] {
			continue
		}
		if err := p.cite(citation, true); err != nil {
			return err
		}
		seen[citation] = true
		citations = append(citations, citation)
	}
	id, err := NewID[RelationID]()
	if err != nil {
		return err
	}
	p.additions = append(p.additions, addition{
		relation: Relation{
			ID: id, Type: relationType.Name, From: from.id, To: to.id,
			Properties: properties, ValidFrom: op.ValidFrom, ValidTo: op.ValidTo, Note: note, Citations: citations,
		},
		relationType: relationType, from: from, to: to,
	})
	return nil
}

// fits reports whether a relation type allows these kinds at its ends. A
// symmetric type reads the same both ways, so either way round fits.
func fits(relationType RelationType, from, to string) bool {
	allows := func(kinds []string, kind string) bool { return len(kinds) == 0 || slices.Contains(kinds, kind) }
	if allows(relationType.FromKinds, from) && allows(relationType.ToKinds, to) {
		return true
	}
	return relationType.Symmetric && allows(relationType.FromKinds, to) && allows(relationType.ToKinds, from)
}

func anyOf(kinds []string) string {
	switch len(kinds) {
	case 0:
		return "any page"
	case 1:
		return "a " + kinds[0] + " page"
	}
	return "a page that is one of " + strings.Join(kinds, ", ")
}

// current lists the relations of one type that a stored page has, ended ones
// left out.
func (p *plan) current(page PageID, relationType string) ([]Relation, error) {
	key := page.String() + " " + relationType
	if relations, ok := p.listed[key]; ok {
		return relations, nil
	}
	var relations []Relation
	var request ListRequest
	for {
		listed, err := p.store.Relations(p.ctx, RelationFilter{Page: page, Type: relationType}, request)
		if err != nil {
			return nil, err
		}
		relations = append(relations, listed.Items...)
		if listed.NextCursor == "" {
			break
		}
		request.Cursor = listed.NextCursor
	}
	p.listed[key] = relations
	return relations, nil
}

// between lists the stored, current relations of a type that join two pages
// and that this change does not end.
func (p *plan) between(relationType RelationType, from, to *draft) ([]Relation, error) {
	if from.created || to.created {
		return nil, nil
	}
	listed, err := p.current(from.id, relationType.Name)
	if err != nil {
		return nil, err
	}
	var found []Relation
	for _, relation := range listed {
		if p.ending[relation.ID] {
			continue
		}
		if (relation.From == from.id && relation.To == to.id) || (relationType.Symmetric && relation.From == to.id && relation.To == from.id) {
			found = append(found, relation)
		}
	}
	return found, nil
}

func (p *plan) endRelation(op *EndRelation) error {
	var relation Relation
	if !op.ID.IsZero() {
		var err error
		relation, err = p.store.Relation(p.ctx, op.ID)
		if HasCode(err, CodeNotFound) {
			return &Error{Code: CodeNotFound, Message: fmt.Sprintf("no relation has the id %s", op.ID), Details: map[string]any{"relation": op.ID.String()}}
		}
		if err != nil {
			return err
		}
		if relation.End != nil {
			return &Error{
				Code:    CodeConflict,
				Message: fmt.Sprintf("relation %s has already been ended", relation.ID),
				Details: map[string]any{"relation": relation.ID.String()},
			}
		}
	} else {
		relationType, err := p.relationType(op.Type)
		if err != nil {
			return err
		}
		from, err := p.page(op.From)
		if err != nil {
			return err
		}
		to, err := p.page(op.To)
		if err != nil {
			return err
		}
		matches, err := p.between(relationType, from, to)
		if err != nil {
			return err
		}
		switch len(matches) {
		case 0:
			return &Error{
				Code:    CodeNotFound,
				Message: fmt.Sprintf("no current %s relation runs from %q to %q", relationType.Name, from.slug, to.slug),
				Details: map[string]any{"type": relationType.Name, "from": from.slug, "to": to.slug},
			}
		case 1:
			relation = matches[0]
		default:
			return &Error{
				Code:    CodeValidationFailed,
				Message: fmt.Sprintf("%d current %s relations run from %q to %q. Name the one to end by its id", len(matches), relationType.Name, from.slug, to.slug),
				Details: map[string]any{"matches": matches},
			}
		}
	}
	if p.ending[relation.ID] {
		return invalid("relation %s is ended twice in this change", relation.ID)
	}
	if op.ValidTo != "" && relation.ValidFrom != "" && op.ValidTo < relation.ValidFrom {
		return invalid("the relation started on %s and cannot end on %s", relation.ValidFrom, op.ValidTo)
	}
	reason := EndReasonEnded
	if op.Retracted {
		reason = EndReasonRetracted
	}
	p.ending[relation.ID], p.ended[relation.ID] = true, relation
	p.endings = append(p.endings, RelationEnding{Relation: relation.ID, ValidTo: op.ValidTo, Reason: reason})
	return nil
}

// warnRelation reports what is doubtful about a new relation.
func (p *plan) warnRelation(added addition) error {
	relation, from, to := added.relation, added.from, added.to
	if len(relation.Citations) == 0 {
		p.warn("uncited_relation", "", "the %s relation from %q to %q has no citation", relation.Type, from.slug, to.slug)
	}
	for _, end := range []*draft{from, to} {
		if end.archived {
			p.warn("archived_page_related", end.slug, "the %s relation from %q to %q has an archived page at one end: %q", relation.Type, from.slug, to.slug, end.slug)
		}
	}
	existing, err := p.between(added.relationType, from, to)
	if err != nil {
		return err
	}
	if len(existing) > 0 {
		p.warn("similar_relation", "", "a current %s relation between %q and %q already exists (%s). If the new one replaces it, end it in the same change",
			relation.Type, from.slug, to.slug, existing[0].ID)
	}
	return nil
}
