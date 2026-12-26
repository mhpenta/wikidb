package wiki

import (
	"context"
	"time"
)

// Store is a whole database. It deals only with things above the wiki level.
// Reaching a wiki's data requires InWiki, so a wiki cannot be forgotten.
type Store interface {
	// InWiki returns a handle whose every call is limited to one wiki. It does not
	// check that the wiki exists. Reads of a wiki that does not exist find nothing,
	// and Commit reports not_found.
	InWiki(WikiID) WikiStore

	CreateWiki(ctx context.Context, slug, name string) (Wiki, error)
	// Wiki and WikiBySlug must return current LastSeq and VocabularyVersion
	// counters for read consistency and optimistic concurrency control.
	Wiki(ctx context.Context, id WikiID) (Wiki, error)
	WikiBySlug(ctx context.Context, slug string) (Wiki, error)
	ListWikis(ctx context.Context, list ListRequest) (List[Wiki], error)

	// Migrate brings the database to the schema this build expects. Opening a
	// store never migrates it.
	Migrate(ctx context.Context) error
	Close() error
}

// SchemaStore is a Store whose migration ledger can be checked without writing.
// The built-in stores provide it for hosts that manage migrations separately.
type SchemaStore interface {
	Store
	CheckSchema(ctx context.Context) error
}

// WikiStore is one wiki's data. Transactions are not exposed: Commit is the single
// atomic write, which keeps every engine's guarantees testable.
type WikiStore interface {
	// Commit applies a prepared change atomically and gives it the wiki's next
	// sequence number. Inside the transaction it checks the idempotency key,
	// page expectations, names guarded by NewRevision.RequireFreeNames, and
	// that each ended relation is still current.
	//
	// It also keeps derived data in step with the new revisions: the links, names,
	// citations and search text of each page touched. A link whose target slug now
	// exists is pointed at that page, including links written before the page was.
	Commit(ctx context.Context, change PreparedChange) (ChangeResult, error)

	// FindChange returns the result of a change already made with this key. It
	// returns false if there is none, and idempotency_mismatch if the key was used
	// with a different fingerprint.
	FindChange(ctx context.Context, idempotencyKey string, fingerprint []byte) (ChangeResult, bool, error)

	// Changes lists committed changes with a sequence number above after, oldest
	// first. It never skips a change that commits late.
	Changes(ctx context.Context, after int64, limit int) ([]ChangeRecord, error)

	Page(ctx context.Context, id PageID) (Page, error)
	// PageBySlug follows a redirect left by a move. The page returned then has a
	// different slug from the one asked for.
	PageBySlug(ctx context.Context, slug string) (Page, error)
	PageByExternalID(ctx context.Context, id ExternalID) (Page, error)
	// PagesByName finds pages whose title or an alias is this name, compared as
	// NormalizeName leaves them. It drives name resolution and the duplicate check.
	PagesByName(ctx context.Context, name string) ([]PageSummary, error)
	ListPages(ctx context.Context, filter PageFilter, list ListRequest) (List[PageSummary], error)
	// PageSummaries returns the pages with these IDs. An ID that names no page is
	// left out of the result.
	PageSummaries(ctx context.Context, ids []PageID) (map[PageID]PageSummary, error)
	// Search matches the titles, aliases, summaries, bodies and tags of current
	// revisions. Ranking can differ between engines.
	Search(ctx context.Context, query string, filter PageFilter, list ListRequest) (List[SearchHit], error)

	// Revision returns one revision of a page by number.
	Revision(ctx context.Context, page PageID, number int) (Revision, error)
	// History lists a page's revisions, newest first.
	History(ctx context.Context, page PageID, list ListRequest) (List[RevisionInfo], error)
	// Citations lists the sources one revision of a page cites, in body order.
	Citations(ctx context.Context, page PageID, number int) ([]Citation, error)

	// Links lists the links in a page's current revision.
	Links(ctx context.Context, page PageID) ([]Link, error)
	// Backlinks lists the pages whose current revision links to a page.
	Backlinks(ctx context.Context, page PageID, list ListRequest) (List[PageSummary], error)
	// CountBacklinks counts the pages that Backlinks lists.
	CountBacklinks(ctx context.Context, page PageID) (int, error)
	// WantedPages lists the slugs that pages link to and no page has, in slug
	// order. Links written in archived pages do not count.
	WantedPages(ctx context.Context, list ListRequest) (List[WantedPage], error)
	// Orphans lists the pages nothing leads to: no other page links to them, and
	// they have no current relation. Archived pages are left out, and a link
	// written in an archived page leads nowhere.
	Orphans(ctx context.Context, list ListRequest) (List[PageSummary], error)
	// Stats counts what the wiki holds and what is wrong with it.
	Stats(ctx context.Context) (Stats, error)

	Relation(ctx context.Context, id RelationID) (Relation, error)
	Relations(ctx context.Context, filter RelationFilter, list ListRequest) (List[Relation], error)

	// Source returns a document by its key. The key of a passage is not found
	// here: Passage returns it.
	Source(ctx context.Context, key string) (Source, error)
	// ListSources lists documents in key order. Passages are not among them.
	ListSources(ctx context.Context, list ListRequest) (List[Source], error)
	// Passage returns a registered passage by its key.
	Passage(ctx context.Context, key string) (PassageRecord, error)
	// Passages lists the passages registered in one document, in key order.
	Passages(ctx context.Context, source string, list ListRequest) (List[PassageRecord], error)

	// PutPageKind and PutRelationType add a definition or replace the one with the
	// same name. Vocabulary is not part of a change and has no history.
	PutPageKind(ctx context.Context, kind PageKind) error
	PageKinds(ctx context.Context) ([]PageKind, error)
	PutRelationType(ctx context.Context, relationType RelationType) error
	RelationTypes(ctx context.Context) ([]RelationType, error)
}

// ListRequest asks for one page of a list.
type ListRequest struct {
	// Limit is the most items to return. Zero means the store's default.
	Limit  int    `json:"limit,omitempty"`
	Cursor string `json:"cursor,omitempty"`
}

// PageSize validates the limit used by the built-in stores and SearchProvider.
// A zero limit selects 50 items. A request can ask for at most 500.
func (r ListRequest) PageSize() (int, error) {
	switch {
	case r.Limit < 0:
		return 0, invalid("limit cannot be negative")
	case r.Limit > 500:
		return 0, &Error{Code: CodeLimitExceeded, Message: "limit is at most 500"}
	case r.Limit == 0:
		return 50, nil
	default:
		return r.Limit, nil
	}
}

// List is one page of results. An empty NextCursor means there are no more.
type List[T any] struct {
	Items      []T    `json:"items"`
	NextCursor string `json:"next_cursor,omitempty"`
}

// PageFilter narrows a list or a search. Empty fields match everything.
type PageFilter struct {
	Kind string `json:"kind,omitempty"`
	Tag  string `json:"tag,omitempty"`
	// Prefix matches slugs that start with it, such as "companies/".
	Prefix          string `json:"prefix,omitempty"`
	IncludeArchived bool   `json:"include_archived,omitempty"`
}

// SearchHit is a page that matched a search.
type SearchHit struct {
	PageSummary
	// Snippet is a short piece of the matching text.
	Snippet string `json:"snippet,omitempty"`
}

// RelationFilter narrows a list of relations. Empty fields match everything.
type RelationFilter struct {
	// Page matches relations with this page at either end.
	Page PageID `json:"page,omitzero"`
	Type string `json:"type,omitempty"`
	// IncludeEnded also returns relations that were ended or retracted.
	IncludeEnded bool `json:"include_ended,omitempty"`
	// AsOf keeps the relations that held in the world on that day, whether or
	// not the wiki has since ended them. A relation held on a day if it was not
	// retracted, began on or before the day, and had not stopped by it: ValidTo
	// is the first day it no longer held. An unknown start counts as early
	// enough. A relation that was ended with no ValidTo may have held until the
	// day its end was recorded, so it is kept up to that day.
	AsOf Date `json:"as_of,omitempty"`
	// Uncited keeps only the relations that have no citation.
	Uncited bool `json:"uncited,omitempty"`
}

// WantedPage is a slug that pages link to and no page has.
type WantedPage struct {
	Slug string `json:"slug"`
	// LinkedFrom is how many pages link to it.
	LinkedFrom int `json:"linked_from"`
	// Example is the slug of one page that links to it.
	Example string `json:"example"`
}

// Stats counts what a wiki holds, and what is wrong with it.
type Stats struct {
	// Pages counts the pages of each kind that are not archived.
	Pages         map[string]int `json:"pages"`
	ArchivedPages int            `json:"archived_pages"`
	// Sources counts documents. The passages registered in them are not counted.
	Sources int `json:"sources"`
	// Relations counts current relations.
	Relations int `json:"relations"`

	// WantedPages, Orphans and UncitedRelations count the wiki's open problems.
	// WikiStore.WantedPages, WikiStore.Orphans and a RelationFilter with Uncited
	// list what each one counts.
	WantedPages      int `json:"wanted_pages"`
	Orphans          int `json:"orphans"`
	UncitedRelations int `json:"uncited_relations"`
}

// PreparedChange is a change the service has authorized, validated and resolved
// into rows. Slugs have become page IDs, edits have become whole revisions, and
// links and citations have been parsed from each new body.
type PreparedChange struct {
	ID             ChangeID
	Principal      Principal
	Reason         string
	IdempotencyKey string
	// Fingerprint is a hash of the change's content, used to detect a reused
	// idempotency key.
	Fingerprint []byte
	CreatedAt   time.Time

	// ExpectedVocabulary is the version observed before validation. Commit
	// must compare it after acquiring the wiki lock and checking for replay.
	ExpectedVocabulary *int64

	// Expect lists the state each edited page must still be in. Commit returns a
	// conflict if its revision or expected archive status has changed.
	Expect []Expectation

	Pages     []NewPage
	Revisions []NewRevision // In edit and create operation order.
	Moves     []PageMove
	Archive   []PageID
	Unarchive []PageID
	// Sources are written before revisions and relations, which may cite them.
	// Commit applies Source.Merge to a source whose key is already stored, and
	// fails with source_mismatch if the key would come to name another document.
	Sources []Source
	// Passages are written after sources and before anything that cites them.
	// Commit checks again that each one's source is a registered document and
	// that its key is free or already names the same evidence, as
	// PassageRecord.Merge describes.
	Passages []PassageRecord
	// PassageURIs are links to repair. Commit returns a conflict if a passage's
	// URI is no longer the From the change was planned against.
	PassageURIs  []PassageURIChange
	Relations    []Relation
	EndRelations []RelationEnding

	// Result is stored with the change and returned by Commit, which fills in the
	// change ID and sequence number.
	Result ChangeResult
}

// Expectation is the state a page must be in for a change to apply. Zero fields
// are not checked.
type Expectation struct {
	Page     PageID
	Revision int
	// Slug is the expected slug before any operation in the change.
	Slug string
	// Archived is the expected archive status before any operation in the change.
	Archived *bool
}

// NewPage is a page to create. Its first revision is in PreparedChange.Revisions.
type NewPage struct {
	ID          PageID
	Slug        string
	Kind        string
	ExternalIDs []ExternalID
}

// NewRevision is a revision to write and make current, with what was parsed from
// its body.
type NewRevision struct {
	Page   PageID
	Number int
	Content
	// RequireFreeNames makes Commit check the new page's title and aliases
	// against names held after the preceding revisions in this change.
	RequireFreeNames bool
	// Links are the target slugs written in the body, without duplicates.
	Links []string
	// Citations are the body's citations, in order.
	Citations []Citation
}

// PageMove gives a page a new slug. The store keeps the old slug as a redirect.
type PageMove struct {
	Page    PageID
	NewSlug string
}

// RelationEnding ends a relation that must still be current.
type RelationEnding struct {
	Relation RelationID
	// ValidTo replaces the relation's valid_to when it is set.
	ValidTo Date
	Reason  EndReason
}
