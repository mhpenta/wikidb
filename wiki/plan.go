package wiki

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

// maxWarnings is how many warnings one result carries.
const maxWarnings = 30

// plan works a change out before anything is written. Operations run in order
// against a draft of the wiki: the stored pages they name, plus everything the
// earlier operations of the same change did. That is how a later operation can
// use a page or a source an earlier one created.
type plan struct {
	ctx     context.Context
	service *Service
	store   WikiStore

	// Revisions follow operation order. An edit can free a name for the next create.
	revisions []NewRevision
	// pages are the pages the change names, in the order it first named them.
	pages []*draft
	byID  map[PageID]*draft
	// left holds the slugs that pages moved away from in this change. Each will
	// redirect to its page, so it still names that page here.
	left map[string]*draft
	// The original owners of redirects replaced in this change, and a cache
	// of link destinations used only once all moves have been planned.
	reused  map[string]PageID
	targets map[string]PageID
	// claimed holds the external IDs given to new pages in this change.
	claimed map[string]string
	moves   []PageMove

	// sources are those the change puts. stored are those read from the wiki.
	sources     map[string]sourceUpdate
	sourceOrder []string
	stored      map[string]Source
	lookedUp    map[string]bool // includes keys absent from the database
	resolved    map[Citation]bool
	// passages are those the change puts, and storedPassages those read from
	// the wiki. uris are the links the change repairs.
	passages       map[string]passageUpdate
	passageOrder   []string
	storedPassages map[string]PassageRecord
	uris           []PassageURIChange

	// kinds and types are the wiki's vocabulary, read when first needed.
	kinds map[string]PageKind
	types map[string]RelationType

	additions []addition
	endings   []RelationEnding
	ending    map[RelationID]bool
	// ended holds the relations the change ends, as the wiki has them.
	ended map[RelationID]Relation
	// listed caches the current relations of one page and type.
	listed map[string][]Relation

	warnings []Warning
}

func newPlan(ctx context.Context, service *Service, store WikiStore) *plan {
	return &plan{
		ctx: ctx, service: service, store: store,
		byID: map[PageID]*draft{}, left: map[string]*draft{}, claimed: map[string]string{},
		reused: map[string]PageID{}, targets: map[string]PageID{},
		sources: map[string]sourceUpdate{}, stored: map[string]Source{}, lookedUp: map[string]bool{}, resolved: map[Citation]bool{},
		passages: map[string]passageUpdate{}, storedPassages: map[string]PassageRecord{},
		ending: map[RelationID]bool{}, ended: map[RelationID]Relation{}, listed: map[string][]Relation{},
	}
}

func (p *plan) prepare(operations []Operation) (PreparedChange, error) {
	// Registration keys are known before planning. Load only committed
	// records here. Pending operations still become visible in input order.
	var keys []string
	for _, op := range operations {
		switch {
		case op.PutSource != nil:
			keys = append(keys, op.PutSource.Key)
		case op.PutPassage != nil:
			keys = append(keys, op.PutPassage.Key, op.PutPassage.Source)
		case op.SetPassageURI != nil:
			keys = append(keys, op.SetPassageURI.Passage)
		}
	}
	if err := p.preload(keys); err != nil {
		return PreparedChange{}, err
	}
	for i, operation := range operations {
		if err := p.apply(operation); err != nil {
			return PreparedChange{}, located(err, i, operation.Kind(), len(operations))
		}
	}
	return p.finish()
}

func (p *plan) apply(operation Operation) error {
	switch {
	case operation.CreatePage != nil:
		return p.createPage(operation.CreatePage)
	case operation.EditPage != nil:
		return p.editPage(operation.EditPage)
	case operation.MovePage != nil:
		return p.movePage(operation.MovePage)
	case operation.ArchivePage != nil:
		return p.setArchived(operation.ArchivePage.Page, true)
	case operation.UnarchivePage != nil:
		return p.setArchived(operation.UnarchivePage.Page, false)
	case operation.AddRelation != nil:
		return p.addRelation(operation.AddRelation)
	case operation.EndRelation != nil:
		return p.endRelation(operation.EndRelation)
	case operation.PutSource != nil:
		return p.putSource(operation.PutSource.Source)
	case operation.PutPassage != nil:
		return p.putPassage(operation.PutPassage.PassageRecord)
	case operation.SetPassageURI != nil:
		return p.setPassageURI(operation.SetPassageURI)
	}
	return invalid("the operation is empty")
}

func (p *plan) warn(code, page, format string, args ...any) {
	p.warnings = append(p.warnings, Warning{Code: code, Message: fmt.Sprintf(format, args...), Page: page})
}

// finish turns the draft into rows for the store and the result for the
// caller, and adds the warnings that depend on the change as a whole.
func (p *plan) finish() (PreparedChange, error) {
	prepared := PreparedChange{Moves: p.moves, Revisions: p.revisions, EndRelations: p.endings}
	result := &prepared.Result
	for _, key := range p.sourceOrder {
		prepared.Sources = append(prepared.Sources, p.sources[key].input)
		result.Sources = append(result.Sources, key)
	}
	for _, key := range p.passageOrder {
		prepared.Passages = append(prepared.Passages, p.passages[key].input)
		result.Passages = append(result.Passages, key)
	}
	prepared.PassageURIs, result.PassageURIs = p.uris, p.uris
	for _, d := range p.pages {
		wasArchived := d.stored.ArchivedAt != nil
		if d.created {
			prepared.Pages = append(prepared.Pages, NewPage{ID: d.id, Slug: d.first, Kind: d.kind, ExternalIDs: d.externalIDs})
		}
		revision := d.stored.Revision
		if !d.created {
			var expect Expectation
			if d.content != nil {
				expect.Revision = revision
				expect.Archived = &wasArchived
			}
			if d.content != nil || d.slug != d.first {
				expect.Slug = d.first
			}
			if d.archived != wasArchived {
				expect.Archived = &wasArchived
			}
			if expect.Revision > 0 || expect.Slug != "" || expect.Archived != nil {
				expect.Page = d.id
				prepared.Expect = append(prepared.Expect, expect)
			}
		}
		if d.content != nil {
			revision++
			if err := p.warnWanted(d); err != nil {
				return PreparedChange{}, err
			}
			if limit := p.service.limits.HomeBodyBytes; d.slug == p.service.home && limit >= 0 && len(d.content.Body) > limit {
				p.warn("home_page_large", d.slug, "the home page is %d bytes, and the overview shows it whole only up to %d. Keep it to what the wiki covers and links to its main pages, and move the rest into those pages", len(d.content.Body), limit)
			}
		}
		switch {
		case d.archived && !wasArchived:
			prepared.Archive = append(prepared.Archive, d.id)
			if err := p.warnInUse(d); err != nil {
				return PreparedChange{}, err
			}
		case !d.archived && wasArchived:
			prepared.Unarchive = append(prepared.Unarchive, d.id)
		}
		if !d.touched {
			continue
		}
		page := PageResult{
			Slug: d.slug, Revision: revision, Created: d.created,
			Archived: d.archived && !wasArchived, Unarchived: !d.archived && wasArchived,
			LinksAdded: d.linksAdded, LinksRemoved: d.linksRemoved, Citations: d.citations,
		}
		if d.slug != d.first {
			page.MovedFrom = d.first
		}
		result.Pages = append(result.Pages, page)
	}
	for _, added := range p.additions {
		prepared.Relations = append(prepared.Relations, added.relation)
		result.RelationsAdded = append(result.RelationsAdded, added.relation.ID)
		if err := p.warnRelation(added); err != nil {
			return PreparedChange{}, err
		}
	}
	for _, ending := range p.endings {
		result.RelationsEnded = append(result.RelationsEnded, ending.Relation)
	}
	if extra := len(p.warnings) - maxWarnings; extra > 0 {
		p.warnings = append(p.warnings[:maxWarnings], Warning{Code: "more_warnings", Message: fmt.Sprintf("%d more warnings are not shown", extra)})
	}
	result.Warnings = p.warnings
	return prepared, nil
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

// unknownName refuses a page kind or relation type the wiki has not defined,
// and lists the ones it has.
func unknownName(what, field, name string, defined []string) error {
	refused := &Error{Code: CodeValidationFailed, Details: map[string]any{field: name, field + "s": defined}}
	switch {
	case len(defined) == 0:
		refused.Message = fmt.Sprintf("this wiki has no %ss yet. An admin must define %q before it can be used", what, name)
	case name == "":
		refused.Message = fmt.Sprintf("name a %s. This wiki has: %s", what, strings.Join(defined, ", "))
	default:
		refused.Message = fmt.Sprintf("this wiki has no %s %q. It has: %s", what, name, strings.Join(defined, ", "))
	}
	return refused
}
