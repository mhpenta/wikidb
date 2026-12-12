package wiki

import (
	"bytes"
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/mhpenta/wikidb/markdown"
)

// draft is a page as the change has left it so far.
type draft struct {
	id   PageID
	kind string
	// stored is the page as the wiki has it. It is zero for a page this change
	// creates.
	stored      Page
	created     bool
	externalIDs []ExternalID
	// first is the slug the page had before the change, or was created with.
	first string
	// slug and archived are the page's state after the operations so far.
	slug     string
	archived bool
	// touched means an operation acted on the page itself, so the result lists
	// it. A page named only as the end of a relation is not touched.
	touched bool

	// content is the page's new revision, if the change writes one, and before
	// is the content it replaces.
	content      *Content
	before       Content
	citations    []Citation
	linksAdded   []string
	linksRemoved []string
}

// page finds the page a slug names, in the draft first and then in the wiki.
func (p *plan) page(slug string) (*draft, error) {
	slug = strings.TrimSpace(slug)
	if slug == "" {
		return nil, invalid("name a page by its slug")
	}
	if d := p.drafted(slug); d != nil {
		return d, nil
	}
	stored, err := findPage(p.ctx, p.store, slug)
	if err != nil {
		return nil, err
	}
	// An old redirect can lead to a page the change already holds.
	if d, ok := p.byID[stored.ID]; ok {
		return d, nil
	}
	d := &draft{
		id: stored.ID, kind: stored.Kind, stored: stored, externalIDs: stored.ExternalIDs,
		first: stored.Slug, slug: stored.Slug, archived: stored.ArchivedAt != nil,
	}
	p.pages = append(p.pages, d)
	p.byID[d.id] = d
	return d, nil
}

// drafted finds a page by a slug this change gave it or moved it away from.
func (p *plan) drafted(slug string) *draft {
	for _, d := range p.pages {
		if d.slug == slug {
			return d
		}
	}
	return p.left[slug]
}

// storedAt finds the draft of the page the wiki has at a slug.
func (p *plan) storedAt(slug string) *draft {
	for _, d := range p.pages {
		if !d.created && d.stored.Slug == slug {
			return d
		}
	}
	return nil
}

// finalTarget resolves a written slug in the finished draft, following
// redirects from this change and earlier ones. Missing targets have zero ID.
func (p *plan) finalTarget(slug string) (PageID, error) {
	if d := p.drafted(slug); d != nil {
		return d.id, nil
	}
	if id, ok := p.targets[slug]; ok {
		return id, nil
	}
	page, err := p.store.PageBySlug(p.ctx, slug)
	if err != nil && !HasCode(err, CodeNotFound) {
		return PageID{}, err
	}
	p.targets[slug] = page.ID
	return page.ID, nil
}

// takeSlug checks that a page can be given a slug. A redirect gives way to a
// page, with a warning, because old links to the slug now lead somewhere new.
func (p *plan) takeSlug(slug string) error {
	taken := &Error{Code: CodeAlreadyExists, Message: fmt.Sprintf("a page already has the slug %q", slug), Details: map[string]any{"page": slug}}
	for _, d := range p.pages {
		if d.slug == slug {
			return taken
		}
	}
	if p.left[slug] != nil {
		return invalid("the slug %q is freed by a move in this same change. It can be used again only in a later change", slug)
	}
	stored, err := p.store.PageBySlug(p.ctx, slug)
	if HasCode(err, CodeNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if stored.Slug == slug {
		return taken
	}
	p.reused[slug] = stored.ID
	p.warn("redirect_replaced", slug, "the slug %q used to redirect to %q. It now names this page, so old links to it lead here", slug, stored.Slug)
	return nil
}

func (p *plan) pageKind(name string) (PageKind, error) {
	if p.kinds == nil {
		kinds, err := p.store.PageKinds(p.ctx)
		if err != nil {
			return PageKind{}, err
		}
		p.kinds = map[string]PageKind{}
		for _, kind := range kinds {
			p.kinds[kind.Name] = kind
		}
	}
	name = strings.TrimSpace(name)
	if kind, ok := p.kinds[name]; ok {
		return kind, nil
	}
	return PageKind{}, unknownName("page kind", "kind", name, sortedKeys(p.kinds))
}

func (p *plan) createPage(op *CreatePage) error {
	slug := strings.TrimSpace(op.Slug)
	if err := checkSlug(slug); err != nil {
		return err
	}
	kind, err := p.pageKind(op.Kind)
	if err != nil {
		return err
	}
	if err := p.takeSlug(slug); err != nil {
		return err
	}
	content, err := p.service.clean(op.Content)
	if err != nil {
		return err
	}
	content.Properties, err = cleanObject("the properties", content.Properties, MaxPropertiesBytes)
	if err != nil {
		return err
	}
	problems, err := p.service.schemas.check(kind.PropertiesSchema, content.Properties)
	if err != nil {
		return err
	}
	if len(problems) > 0 {
		return misfit(fmt.Sprintf("a %s page", kind.Name), problems)
	}
	externalIDs, err := p.claim(op.ExternalIDs)
	if err != nil {
		return err
	}
	if !op.AllowDuplicateName {
		if err := CheckNewPageNames(content, p.pagesByName); err != nil {
			return err
		}
	}
	id, err := NewID[PageID]()
	if err != nil {
		return err
	}
	d := &draft{id: id, kind: kind.Name, created: true, externalIDs: externalIDs, first: slug, slug: slug, touched: true}
	if err := p.revise(d, content, Content{}, !op.AllowDuplicateName); err != nil {
		return err
	}
	for _, external := range externalIDs {
		p.claimed[external.String()] = slug
	}
	p.pages = append(p.pages, d)
	p.byID[d.id] = d
	return nil
}

// claim checks the external IDs of a new page: that each is well formed, and
// that no other page has it.
func (p *plan) claim(ids []ExternalID) ([]ExternalID, error) {
	var claimed []ExternalID
	for _, external := range ids {
		external = ExternalID{Scheme: strings.TrimSpace(external.Scheme), Value: strings.TrimSpace(external.Value)}
		if external.Scheme == "" || external.Value == "" {
			return nil, invalid("an external id needs a scheme and a value, such as cik and 0000320193")
		}
		if strings.ContainsAny(external.Scheme, ": \t\r\n") {
			return nil, invalid("the scheme %q of an external id cannot hold a colon or a space", external.Scheme)
		}
		if err := cmp.Or(checkText("an external id", external.Scheme, maxNameRunes), checkText("an external id", external.Value, maxTitleRunes)); err != nil {
			return nil, err
		}
		if slices.Contains(claimed, external) {
			continue
		}
		holder := p.claimed[external.String()]
		if holder == "" {
			stored, err := p.store.PageByExternalID(p.ctx, external)
			if err != nil && !HasCode(err, CodeNotFound) {
				return nil, err
			}
			if err == nil {
				holder = stored.Slug
				if d := p.byID[stored.ID]; d != nil {
					holder = d.slug
				}
			}
		}
		if holder != "" {
			return nil, &Error{
				Code:    CodeAlreadyExists,
				Message: fmt.Sprintf("external id %s already belongs to page %q", external, holder),
				Details: map[string]any{"external_id": external.String(), "page": holder},
			}
		}
		claimed = append(claimed, external)
	}
	return claimed, nil
}

// pagesByName looks up a normalized name as earlier operations have left it.
func (p *plan) pagesByName(normalized string) ([]PageSummary, error) {
	var found []PageSummary
	for _, d := range p.pages {
		if d.content != nil && slices.ContainsFunc(contentNames(*d.content), func(name string) bool { return NormalizeName(name) == normalized }) {
			found = append(found, PageSummary{Slug: d.slug, Title: d.content.Title, Kind: d.kind, Archived: d.archived})
		}
	}
	stored, err := p.store.PagesByName(p.ctx, normalized)
	if err != nil {
		return nil, err
	}
	for _, page := range stored {
		if d := p.storedAt(page.Slug); d != nil {
			if d.content != nil {
				continue // Its new revision was considered above.
			}
			page.Slug, page.Archived = d.slug, d.archived
		}
		found = append(found, page)
	}
	return found, nil
}

func (p *plan) editPage(op *EditPage) error {
	d, err := p.page(op.Page)
	if err != nil {
		return err
	}
	previous, reused := p.reused[strings.TrimSpace(op.Page)]
	needsID := d.stored.RequiresPageID || (reused && previous != d.id)
	switch {
	case d.created:
		return invalid("page %q is created in this same change. Put its content in create_page", d.slug)
	case d.content != nil:
		return invalid("page %q is edited twice in this change. Put all of its edits in one edit_page", d.slug)
	case op.ExpectedPageID != d.id && (needsID || !op.ExpectedPageID.IsZero()):
		return &Error{
			Code:    CodeConflict,
			Message: fmt.Sprintf("read %q again and send its page_id as expected_page_id to confirm the edit target", op.Page),
			Details: map[string]any{"page": d.slug, "requires_page_id": true},
		}
	case d.archived:
		return invalid("page %q is archived. Unarchive it before editing it", d.slug)
	case d.stored.Revision != op.ExpectedRevision:
		return p.service.conflict(p.ctx, p.store, d.stored, op.ExpectedRevision)
	}
	current, err := p.store.Revision(p.ctx, d.id, d.stored.Revision)
	if err != nil {
		return err
	}
	load := func(number int) (Content, error) {
		revision, err := p.store.Revision(p.ctx, d.id, number)
		if HasCode(err, CodeNotFound) {
			return Content{}, &Error{
				Code:    CodeNotFound,
				Message: fmt.Sprintf("page %q has no revision %d. Its revisions run from 1 to %d", d.slug, number, d.stored.Revision),
				Details: map[string]any{"page": d.slug, "current_revision": d.stored.Revision},
			}
		}
		return revision.Content, err
	}
	// A stored JSONB value can expand on retrieval. Only set_properties
	// supplies new input, even if the change also restores an old revision.
	edited, err := applyEdits(current.Content, op.Edits, load, true)
	if err != nil {
		return err
	}
	content, err := p.service.clean(edited)
	if err != nil {
		return err
	}
	if sameContent(content, current.Content) {
		return invalid("the edits leave the page exactly as it was")
	}

	// Properties the edit set must fit the schema. Properties it left alone are
	// only reported, so a schema that changed under a page does not block every
	// later edit of that page.
	kind, err := p.pageKind(d.kind)
	if err != nil {
		return err
	}
	problems, err := p.service.schemas.check(kind.PropertiesSchema, content.Properties)
	if err != nil {
		return err
	}
	if len(problems) > 0 {
		if !bytes.Equal(canonical(content.Properties), canonical(current.Properties)) {
			return misfit(fmt.Sprintf("a %s page", kind.Name), problems)
		}
		p.warn("properties_do_not_fit", d.slug, "the properties of %q no longer fit the schema of %s pages: %s", d.slug, kind.Name, describe(problems))
	}

	// A new name that another page has is a warning here and not an error. The
	// page already exists, so there is no second page to prevent.
	var added []string
	had := contentNames(current.Content)
	for _, name := range contentNames(content) {
		if !slices.ContainsFunc(had, func(old string) bool { return NormalizeName(old) == NormalizeName(name) }) {
			added = append(added, name)
		}
	}
	holders, err := matchNames(added, p.pagesByName)
	if err != nil {
		return err
	}
	for _, other := range holders {
		p.warn("duplicate_name", d.slug, "page %q also has the name %q", other.Slug, other.Name)
	}

	d.touched = true
	return p.revise(d, content, current.Content, false)
}

// misfit is the error for properties that do not fit their schema.
func misfit(what string, problems []Problem) error {
	return &Error{
		Code:    CodeValidationFailed,
		Message: fmt.Sprintf("the properties do not fit the schema of %s: %s", what, describe(problems)),
		Details: map[string]any{"problems": problems},
	}
}

// describe puts the first few problems in a sentence.
func describe(problems []Problem) string {
	var parts []string
	for i, problem := range problems {
		if i == 3 {
			parts = append(parts, fmt.Sprintf("and %d more", len(problems)-i))
			break
		}
		if problem.Path == "" {
			parts = append(parts, problem.Message)
		} else {
			parts = append(parts, problem.Path+" "+problem.Message)
		}
	}
	return strings.Join(parts, "; ")
}

// revise gives a page its new revision. It reads the body's links and
// citations, and checks every cited source. previous is the content the new
// revision replaces, which decides what counts as new.
func (p *plan) revise(d *draft, content, previous Content, requireFreeNames bool) error {
	body := markdown.Parse(content.Body)
	was := markdown.Parse(previous.Body)

	cited := map[Citation]bool{}
	for _, citation := range was.Citations() {
		cited[Citation{Source: citation.Key, Locator: citation.Locator}] = true
	}
	var citations []Citation
	for _, written := range body.Citations() {
		citations = append(citations, Citation{Source: written.Key, Locator: written.Locator})
	}
	if err := p.preloadCitations(citations); err != nil {
		return err
	}
	for _, citation := range citations {
		if err := p.cite(citation, !cited[citation]); err != nil {
			return err
		}
	}

	links, linked := linkTargets(body), linkTargets(was)
	p.revisions = append(p.revisions, NewRevision{
		Page: d.id, Number: d.stored.Revision + 1, Content: content, Links: links, Citations: citations,
		RequireFreeNames: requireFreeNames,
	})
	d.content, d.before, d.citations = &content, previous, citations
	d.linksAdded, d.linksRemoved = without(links, linked), without(linked, links)
	return nil
}

// linkTargets lists the slugs a body links to, each once, in the order written.
// Overlong targets can never name a slug or title and are ignored.
func linkTargets(body *markdown.Document) []string {
	var targets []string
	for _, link := range body.Links() {
		if len(link.Target) > MaxLinkTargetBytes {
			continue
		}
		if !slices.Contains(targets, link.Target) {
			targets = append(targets, link.Target)
		}
	}
	return targets
}

// without returns the values of a that are not in b.
func without(a, b []string) []string {
	var out []string
	for _, value := range a {
		if !slices.Contains(b, value) {
			out = append(out, value)
		}
	}
	return out
}

func (p *plan) movePage(op *MovePage) error {
	d, err := p.page(op.Page)
	if err != nil {
		return err
	}
	slug := strings.TrimSpace(op.NewSlug)
	if err := checkSlug(slug); err != nil {
		return err
	}
	if slug == d.slug {
		return invalid("page %q already has that slug", d.slug)
	}
	if err := p.takeSlug(slug); err != nil {
		return err
	}
	p.moves = append(p.moves, PageMove{Page: d.id, NewSlug: slug})
	p.left[d.slug] = d
	d.slug, d.touched = slug, true
	return nil
}

func (p *plan) setArchived(slug string, archived bool) error {
	d, err := p.page(slug)
	if err != nil {
		return err
	}
	if d.archived == archived {
		if archived {
			return invalid("page %q is already archived", d.slug)
		}
		return invalid("page %q is not archived", d.slug)
	}
	d.archived, d.touched = archived, true
	return nil
}

// warnWanted reports the links a new revision adds to pages that do not exist.
// It runs once the whole change is known, since a later operation may create
// the page an earlier one links to.
func (p *plan) warnWanted(d *draft) error {
	for _, target := range d.linksAdded {
		id, err := p.finalTarget(target)
		if err != nil {
			return err
		}
		if !id.IsZero() {
			continue
		}
		message := fmt.Sprintf("[[%s]] links to a page that does not exist yet", target)
		named, err := matchNames([]string{target}, p.pagesByName)
		if err != nil {
			return err
		}
		switch {
		case len(named) == 1:
			message += fmt.Sprintf(". A page has that name: write [[%s]]", named[0].Slug)
		case !ValidSlug(target):
			message += ". A link names a page by its slug"
		}
		p.warn("wanted_page", d.slug, "%s", message)
	}
	return nil
}

// warnInUse reports that a page being archived is still linked to or related.
func (p *plan) warnInUse(d *draft) error {
	const examples = 5
	var from []string
	// Every revision replaces all of its old links. Inspect final targets
	// even for a summary-only edit and for pages created by this change.
	for _, rev := range p.revisions {
		if rev.Page == d.id {
			continue
		}
		for _, slug := range rev.Links {
			id, err := p.finalTarget(slug)
			if err != nil {
				return err
			}
			if id == d.id {
				from = append(from, p.byID[rev.Page].slug)
				break
			}
		}
		if len(from) == examples {
			break
		}
	}

	// Five examples bound the message, not the number of candidates. A
	// change can remove a full page of backlinks or end as many relations.
	req := ListRequest{Limit: examples}
	for !d.created && len(from) < examples {
		links, err := p.store.Backlinks(p.ctx, d.id, req)
		if err != nil {
			return err
		}
		for _, page := range links.Items {
			slug := page.Slug
			if other := p.storedAt(slug); other != nil {
				if other == d || other.content != nil {
					continue
				}
				slug = other.slug
			}
			from = append(from, slug)
			if len(from) == examples {
				break
			}
		}
		if links.NextCursor == "" {
			break
		}
		req.Cursor = links.NextCursor
	}
	if len(from) > 0 {
		p.warn("archived_page_linked", d.slug, "%q is archived but other pages still link to it, such as %s", d.slug, strings.Join(from, ", "))
	}
	if d.created {
		return nil
	}
	req = ListRequest{Limit: examples}
	for {
		relations, err := p.store.Relations(p.ctx, RelationFilter{Page: d.id}, req)
		if err != nil {
			return err
		}
		for _, relation := range relations.Items {
			if !p.ending[relation.ID] {
				p.warn("archived_page_related", d.slug, "%q is archived but still has current relations. End the ones that no longer hold", d.slug)
				return nil
			}
		}
		if relations.NextCursor == "" {
			return nil
		}
		req.Cursor = relations.NextCursor
	}
}
