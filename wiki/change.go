package wiki

import (
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Change is one atomic write. Either every operation is applied or none is.
// Operations run in order, so a later one can use a page, a source or a passage
// that an earlier one created.
type Change struct {
	// Reason says why, for the page history and the change feed.
	Reason string `json:"reason" jsonschema:"Why the change is made. It is shown in page history and in the change feed."`
	// IdempotencyKey makes a retry safe. The same key and content returns the first
	// result. The same key with different content is an idempotency_mismatch.
	IdempotencyKey string `json:"idempotency_key,omitempty" jsonschema:"Optional. Makes a retry safe: sending the same key and content again returns the first result and writes nothing."`
	// DryRun validates the change and returns its result without writing anything.
	DryRun     bool        `json:"dry_run,omitempty" jsonschema:"Check the change and return what it would do, without writing anything. The result carries a preview to review."`
	Operations []Operation `json:"operations" jsonschema:"Applied in order, all or none. Each operation sets exactly one field. A later one can use a page, a source or a passage an earlier one created."`
}

// Operation is one step of a change. Exactly one field is set.
//
// Operations name pages by slug. A slug that has been moved still works.
type Operation struct {
	CreatePage    *CreatePage    `json:"create_page,omitempty" jsonschema:"Add a page with its first revision."`
	EditPage      *EditPage      `json:"edit_page,omitempty" jsonschema:"Add a revision to an existing page."`
	MovePage      *MovePage      `json:"move_page,omitempty" jsonschema:"Give a page a new slug. The old slug then redirects to it."`
	ArchivePage   *ArchivePage   `json:"archive_page,omitempty" jsonschema:"Hide a page from lists and search. Its history is kept."`
	UnarchivePage *UnarchivePage `json:"unarchive_page,omitempty" jsonschema:"Bring an archived page back."`
	AddRelation   *AddRelation   `json:"add_relation,omitempty" jsonschema:"Record a typed relation between two pages."`
	EndRelation   *EndRelation   `json:"end_relation,omitempty" jsonschema:"End a current relation, with the day it stopped holding or as a mistake."`
	PutSource     *PutSource     `json:"put_source,omitempty" jsonschema:"Register a source so it can be cited. Putting a key again is safe: the title and metadata are updated, and uri, external_ref and version can be filled in but never changed. A new version of a document is a new source with a new key."`
	PutPassage    *PutPassage    `json:"put_passage,omitempty" jsonschema:"Register one passage of a registered source under a key of its own, so a claim can cite exactly what supports it. Putting a key again is safe: the locator is updated, and what identifies the passage can be filled in but never changed. Evidence that has changed is a new passage with a new key."`
	SetPassageURI *SetPassageURI `json:"set_passage_uri,omitempty" jsonschema:"Repair or remove the link that opens a registered passage. Every citation of the passage follows, and no page gets a new revision."`
}

// CreatePage adds a page with its first revision.
type CreatePage struct {
	Slug string `json:"slug" jsonschema:"The new page slug, such as companies/acme: lower-case letters, digits and - _ . in parts separated by /."`
	Kind string `json:"kind" jsonschema:"A page kind this wiki defines. wiki_overview lists them."`
	Content
	ExternalIDs []ExternalID `json:"external_ids,omitempty"`
	// AllowDuplicateName creates the page even though its title or an alias matches
	// an existing page. Without it, the change fails with possible_duplicate.
	AllowDuplicateName bool `json:"allow_duplicate_name,omitempty" jsonschema:"Create the page even though its title or an alias matches an existing page. Set it only when this is a different subject with the same name."`
}

// EditPage adds a revision to a page. The edits apply in order to the expected
// revision. A change can edit a page only once.
type EditPage struct {
	// ExpectedPageID ties the edit to the page read, even if the slug changes hands.
	ExpectedPageID PageID `json:"expected_page_id,omitzero" jsonschema:"Send the page_id from wiki_read with each edit. Required when requires_page_id is true."`
	Page           string `json:"page" jsonschema:"The slug of the page."`
	// ExpectedRevision is the revision number the edits are based on. If the page
	// has moved on, the change fails with a conflict.
	ExpectedRevision int    `json:"expected_revision" jsonschema:"The revision number the edits are based on, as wiki_read returned it. If the page has moved on, the change fails with a conflict."`
	Edits            []Edit `json:"edits" jsonschema:"Applied in order. Each edit sets exactly one field."`
}

// Edit is one modification of a page's content. Exactly one field is set.
type Edit struct {
	ReplaceText    *ReplaceText    `json:"replace_text,omitempty" jsonschema:"Swap one exact piece of body text."`
	ReplaceSection *ReplaceSection `json:"replace_section,omitempty" jsonschema:"Replace everything under one heading."`
	Append         *Append         `json:"append,omitempty" jsonschema:"Add text at the end of the body, or at the end of one section."`
	SetBody        *string         `json:"set_body,omitempty" jsonschema:"Replace the whole body. Prefer the smaller edits when they will do."`
	SetTitle       *string         `json:"set_title,omitempty" jsonschema:"Replace the title."`
	SetSummary     *string         `json:"set_summary,omitempty" jsonschema:"Replace the one-line summary."`
	SetAliases     *[]string       `json:"set_aliases,omitempty" jsonschema:"Replace the whole list of aliases."`
	SetTags        *[]string       `json:"set_tags,omitempty" jsonschema:"Replace the whole list of tags."`
	// SetProperties replaces the whole properties object.
	SetProperties json.RawMessage `json:"set_properties,omitempty" jsonschema:"Replace the whole properties object. null clears it."`
	// RevertTo sets all content to that of an earlier revision.
	RevertTo *int `json:"revert_to,omitempty" jsonschema:"Restore all content from this earlier revision number, as a new revision."`
}

// ReplaceText swaps one exact piece of body text. Old must appear exactly once.
type ReplaceText struct {
	Old string `json:"old" jsonschema:"Text that appears exactly once in the body. Copy it exactly, spaces and line breaks included."`
	New string `json:"new" jsonschema:"The text to put in its place. Use an empty string to delete it."`
}

// ReplaceSection replaces everything under a heading, up to the next heading of
// the same or a higher level. The heading line itself stays.
type ReplaceSection struct {
	// Heading selects a section by text. Leading # marks also match its level.
	Heading string `json:"heading" jsonschema:"The heading text, without # marks. Write it with its marks, as in ### Notes, to pick one of two headings with the same text."`
	Content string `json:"content" jsonschema:"The new text under the heading (an empty string clears it), up to the next heading of the same or a higher level. The heading line itself stays."`
}

// Append adds text at the end of the body or to a named section before its
// first subsection.
type Append struct {
	Section string `json:"section,omitempty" jsonschema:"A heading. The text is added at the end of that section, before its first subsection. Omit it to add at the end of the body."`
	Text    string `json:"text" jsonschema:"The text to add. A list item added after a list item joins the list."`
}

// MovePage changes a page's slug. The old slug redirects to the page.
type MovePage struct {
	Page    string `json:"page" jsonschema:"The slug of the page."`
	NewSlug string `json:"new_slug" jsonschema:"The slug to move the page to."`
}

// ArchivePage hides a page from lists and search. Its history is kept.
type ArchivePage struct {
	Page string `json:"page" jsonschema:"The slug of the page."`
}

// UnarchivePage brings an archived page back.
type UnarchivePage struct {
	Page string `json:"page" jsonschema:"The slug of the page."`
}

// AddRelation records a typed relation between two pages.
type AddRelation struct {
	Type       string          `json:"type" jsonschema:"A relation type this wiki defines. wiki_overview lists them."`
	From       string          `json:"from" jsonschema:"The slug of the page the relation runs from."`
	To         string          `json:"to" jsonschema:"The slug of the page the relation runs to."`
	Properties json.RawMessage `json:"properties,omitempty" jsonschema:"A JSON object of structured facts about the relation, such as a share."`
	ValidFrom  Date            `json:"valid_from,omitempty" jsonschema:"The day the relation began to hold in the world, as YYYY-MM-DD."`
	ValidTo    Date            `json:"valid_to,omitempty" jsonschema:"The day it stopped holding, as YYYY-MM-DD, when that is already known."`
	Note       string          `json:"note,omitempty" jsonschema:"A short remark, such as how two companies differ in using a shared definition."`
	Citations  []Citation      `json:"citations,omitempty" jsonschema:"The sources that support the relation."`
}

// EndRelation ends a current relation. It is named either by ID, or by Type, From
// and To, which must then match exactly one current relation.
type EndRelation struct {
	ID   RelationID `json:"id,omitzero" jsonschema:"The id of the relation to end. Give this, or type, from and to."`
	Type string     `json:"type,omitempty" jsonschema:"With from and to, names the one current relation of this type between two pages."`
	From string     `json:"from,omitempty" jsonschema:"The slug of the page the relation runs from."`
	To   string     `json:"to,omitempty" jsonschema:"The slug of the page the relation runs to."`
	// ValidTo is the day the relation stopped holding in the world.
	ValidTo Date `json:"valid_to,omitempty" jsonschema:"The day the relation stopped holding in the world, as YYYY-MM-DD."`
	// Retracted means the relation was a mistake and never held. It cannot be
	// combined with ValidTo.
	Retracted bool `json:"retracted,omitempty" jsonschema:"The relation was a mistake and never held. It cannot be combined with valid_to."`
}

// PutSource registers a source, or brings up to date the one that has this key,
// as Source.Merge describes. It cannot make a key name a different document.
type PutSource struct {
	Source
}

// PutPassage registers a passage of a source, or brings up to date the one
// that has this key, as PassageRecord.Merge describes. It cannot make a key
// name other evidence, or move a passage to another source.
type PutPassage struct {
	PassageRecord
}

// SetPassageURI changes where a registered passage opens, or removes its link.
// It is how a broken link is repaired. The passage's key and evidence stay as
// they are, so every citation of it follows without a new page revision, and
// the change is recorded like any other: who made it, why, and the URI before
// and after.
type SetPassageURI struct {
	Passage string `json:"passage" jsonschema:"The key of a registered passage."`
	// URI is where the passage now opens.
	URI string `json:"uri,omitempty" jsonschema:"Where the passage now opens. Give this, or remove."`
	// Remove takes the link away, and a reader is sent to the passage's source
	// instead. It is asked for by name, so that leaving the URI out by mistake
	// never removes a link.
	Remove bool `json:"remove,omitempty" jsonschema:"Take the link away, so that readers are sent to the source. Not with uri."`
}

// Validate checks the shape of a change: that it has a reason, and that every
// operation and edit sets exactly one field. It looks at nothing in the wiki.
func (c Change) Validate() error {
	if strings.TrimSpace(c.Reason) == "" {
		return invalid("a change needs a reason")
	}
	if len(c.Operations) == 0 {
		return invalid("a change needs at least one operation")
	}
	for i, operation := range c.Operations {
		if err := operation.validate(i); err != nil {
			return err
		}
	}
	return nil
}

// Kind returns the name of the operation's one set field, such as "edit_page".
// It returns "" for an operation that does not set exactly one.
func (o Operation) Kind() string {
	if set := o.setFields(); len(set) == 1 {
		return set[0]
	}
	return ""
}

func (o Operation) setFields() []string {
	var set []string
	add := func(present bool, name string) {
		if present {
			set = append(set, name)
		}
	}
	add(o.CreatePage != nil, "create_page")
	add(o.EditPage != nil, "edit_page")
	add(o.MovePage != nil, "move_page")
	add(o.ArchivePage != nil, "archive_page")
	add(o.UnarchivePage != nil, "unarchive_page")
	add(o.AddRelation != nil, "add_relation")
	add(o.EndRelation != nil, "end_relation")
	add(o.PutSource != nil, "put_source")
	add(o.PutPassage != nil, "put_passage")
	add(o.SetPassageURI != nil, "set_passage_uri")
	return set
}

func (e Edit) setFields() []string {
	var set []string
	add := func(present bool, name string) {
		if present {
			set = append(set, name)
		}
	}
	add(e.ReplaceText != nil, "replace_text")
	add(e.ReplaceSection != nil, "replace_section")
	add(e.Append != nil, "append")
	add(e.SetBody != nil, "set_body")
	add(e.SetTitle != nil, "set_title")
	add(e.SetSummary != nil, "set_summary")
	add(e.SetAliases != nil, "set_aliases")
	add(e.SetTags != nil, "set_tags")
	add(e.SetProperties != nil, "set_properties")
	add(e.RevertTo != nil, "revert_to")
	return set
}

func (o Operation) validate(index int) error {
	if err := exactlyOne(o, "operation", index); err != nil {
		return err
	}
	switch {
	case o.EditPage != nil:
		if o.EditPage.ExpectedRevision < 1 {
			return invalid("operation %d: edit_page needs the expected_revision it is based on", index)
		}
		if len(o.EditPage.Edits) == 0 {
			return invalid("operation %d: edit_page needs at least one edit", index)
		}
		for i, edit := range o.EditPage.Edits {
			if err := exactlyOne(edit, "edit", i); err != nil {
				return invalid("operation %d: %s", index, errorMessage(err))
			}
		}
	case o.AddRelation != nil:
		for _, date := range []Date{o.AddRelation.ValidFrom, o.AddRelation.ValidTo} {
			if err := date.Validate(); err != nil {
				return invalid("operation %d: %s", index, errorMessage(err))
			}
		}
	case o.SetPassageURI != nil:
		if (strings.TrimSpace(o.SetPassageURI.URI) != "") == o.SetPassageURI.Remove {
			return invalid("operation %d: set_passage_uri takes the new uri, or remove set to true, and not both", index)
		}
	case o.EndRelation != nil:
		end := o.EndRelation
		idOnly := !end.ID.IsZero() && end.Type == "" && end.From == "" && end.To == ""
		endpointsOnly := end.ID.IsZero() && end.Type != "" && end.From != "" && end.To != ""
		if !idOnly && !endpointsOnly {
			return invalid("operation %d: end_relation names a relation by id, or by type, from and to", index)
		}
		if end.Retracted && end.ValidTo != "" {
			return invalid("operation %d: end_relation cannot both retract a relation and give it a valid_to", index)
		}
		if err := end.ValidTo.Validate(); err != nil {
			return invalid("operation %d: %s", index, errorMessage(err))
		}
	}
	return nil
}

type unionFields interface {
	setFields() []string
}

func exactlyOne(union unionFields, what string, index int) error {
	switch set := union.setFields(); len(set) {
	case 1:
		return nil
	case 0:
		return invalid("%s %d is empty: set exactly one of its fields", what, index)
	default:
		return invalid("%s %d sets %s: set exactly one", what, index, strings.Join(set, ", "))
	}
}

func errorMessage(err error) string {
	var coded *Error
	if errors.As(err, &coded) {
		return coded.Message
	}
	return err.Error()
}

// ChangeResult is what a change did. A dry run returns the same result with no
// change ID or sequence number, and with a Preview.
type ChangeResult struct {
	Change ChangeID `json:"change,omitzero"`
	// Seq orders the changes of one wiki. It is the cursor of the change feed.
	Seq    int64 `json:"seq,omitempty"`
	DryRun bool  `json:"dry_run,omitempty"`
	// Replayed means this is the stored result of an earlier change that used the
	// same idempotency key. Nothing was written this time.
	Replayed bool         `json:"replayed,omitempty"`
	Pages    []PageResult `json:"pages,omitempty"`
	// RelationsAdded and RelationsEnded are in the order of their operations.
	RelationsAdded []RelationID `json:"relations_added,omitempty"`
	RelationsEnded []RelationID `json:"relations_ended,omitempty"`
	// Sources lists the keys of the sources the change registered or updated.
	Sources []string `json:"sources,omitempty"`
	// Passages lists the keys of the passages the change registered or updated.
	Passages []string `json:"passages,omitempty"`
	// PassageURIs lists the passages whose link the change repaired or removed.
	PassageURIs []PassageURIChange `json:"passage_uris,omitempty"`
	Warnings    []Warning          `json:"warnings,omitempty"`
	// Preview shows what the change would write. Only a dry run sets it.
	Preview *Preview `json:"preview,omitempty"`
}

// PageResult is what a change did to one page.
type PageResult struct {
	Slug string `json:"slug"`
	// Revision is the page's current revision number after the change.
	Revision int  `json:"revision"`
	Created  bool `json:"created,omitempty"`
	// MovedFrom is the slug the page had before this change moved it.
	MovedFrom  string `json:"moved_from,omitempty"`
	Archived   bool   `json:"archived,omitempty"`
	Unarchived bool   `json:"unarchived,omitempty"`
	// LinksAdded and LinksRemoved compare the new revision's links with the old.
	LinksAdded   []string `json:"links_added,omitempty"`
	LinksRemoved []string `json:"links_removed,omitempty"`
	// Citations are those of the new revision.
	Citations []Citation `json:"citations,omitempty"`
}

// PassageURIChange is a passage's link before and after a change. Either can be
// empty: a passage need not have a link.
type PassageURIChange struct {
	Passage string `json:"passage"`
	From    string `json:"from,omitempty"`
	To      string `json:"to,omitempty"`
}

// Warning is a problem that did not stop the change, such as a link to a page
// that does not exist yet or a relation with no citation.
type Warning struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	// Page is the slug the warning is about, when it is about one page.
	Page string `json:"page,omitempty"`
}

// ChangeRecord is a committed change, as the change feed shows it.
type ChangeRecord struct {
	Actor     string    `json:"actor"`
	Agent     string    `json:"agent,omitempty"`
	Reason    string    `json:"reason"`
	CreatedAt time.Time `json:"created_at"`
	ChangeResult
}
