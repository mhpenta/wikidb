// Package engine holds the storage logic shared by every engine: the commit
// rules, pagination and limits. An engine supplies only the small operations in
// Backend, so the rules cannot drift between Postgres and SQLite.
package engine

import (
	"context"
	"time"

	"github.com/mhpenta/wikidb/wiki"
)

// Backend is what a storage engine must supply.
type Backend interface {
	// The Queries of a Backend run outside any transaction and are used for reads.
	Queries
	// WithTx runs fn in one write transaction, then commits, or rolls back if fn
	// returns an error. A change's first statement is NextSeq, which makes the
	// writers of one wiki run one at a time. fn can therefore check and then write
	// without another writer of that wiki getting in between.
	WithTx(ctx context.Context, fn func(Queries) error) error
	Migrate(ctx context.Context) error
	CheckSchema(ctx context.Context) error
	Close() error
}

// ChangeRow is a committed change as it is stored. Result is a ChangeResult as
// JSON.
type ChangeRow struct {
	ID             wiki.ChangeID
	Seq            int64
	Actor          string
	Agent          string
	Reason         string
	IdempotencyKey string
	Fingerprint    []byte
	Result         []byte
	CreatedAt      time.Time
}

// Name is a title or an alias of a page, with the form it is looked up by.
type Name struct {
	Normalized string
	Name       string
}

// Queries are single database operations with no rules of their own. A lookup of
// a missing row returns a wiki.Error with CodeNotFound. Pages and relations come
// back without their external IDs and citations, which have queries of their own.
type Queries interface {
	CreateWiki(ctx context.Context, w wiki.Wiki) error
	GetWiki(ctx context.Context, id wiki.WikiID) (wiki.Wiki, error)
	GetWikiBySlug(ctx context.Context, slug string) (wiki.Wiki, error)
	ListWikis(ctx context.Context, afterSlug string, limit int) ([]wiki.Wiki, error)

	// NextSeq takes the wiki's next sequence number and holds the wiki for writing
	// until the transaction ends. It returns not_found for a wiki that does not exist.
	NextSeq(ctx context.Context, w wiki.WikiID) (int64, error)
	InsertChange(ctx context.Context, w wiki.WikiID, change ChangeRow) error
	GetChangeByKey(ctx context.Context, w wiki.WikiID, idempotencyKey string) (ChangeRow, error)
	ListChanges(ctx context.Context, w wiki.WikiID, after int64, limit int) ([]ChangeRow, error)

	BumpVocabulary(ctx context.Context, w wiki.WikiID) error
	PutPageKind(ctx context.Context, w wiki.WikiID, kind wiki.PageKind) error
	ListPageKinds(ctx context.Context, w wiki.WikiID) ([]wiki.PageKind, error)
	PutRelationType(ctx context.Context, w wiki.WikiID, relationType wiki.RelationType) error
	ListRelationTypes(ctx context.Context, w wiki.WikiID) ([]wiki.RelationType, error)

	// InsertPage adds a page whose current revision is 1. The revision itself must
	// be inserted before the transaction commits.
	InsertPage(ctx context.Context, w wiki.WikiID, page wiki.NewPage, createdAt time.Time) error
	GetPage(ctx context.Context, w wiki.WikiID, id wiki.PageID) (wiki.Page, error)
	GetPageBySlug(ctx context.Context, w wiki.WikiID, slug string) (wiki.Page, error)
	GetPageByRedirect(ctx context.Context, w wiki.WikiID, slug string) (wiki.Page, error)
	GetPageByExternalID(ctx context.Context, w wiki.WikiID, id wiki.ExternalID) (wiki.Page, error)
	// AdvancePage makes next the page's current revision if it is still at
	// expected, and reports whether it was.
	AdvancePage(ctx context.Context, w wiki.WikiID, id wiki.PageID, expected, next int) (bool, error)
	SetPageSlug(ctx context.Context, w wiki.WikiID, id wiki.PageID, slug string) error
	SetPageArchived(ctx context.Context, w wiki.WikiID, id wiki.PageID, at *time.Time) error
	PutRedirect(ctx context.Context, w wiki.WikiID, slug string, page wiki.PageID) error
	DeleteRedirect(ctx context.Context, w wiki.WikiID, slug string) error
	InsertExternalID(ctx context.Context, w wiki.WikiID, page wiki.PageID, id wiki.ExternalID) error
	ListExternalIDs(ctx context.Context, w wiki.WikiID, page wiki.PageID) ([]wiki.ExternalID, error)
	ListPages(ctx context.Context, w wiki.WikiID, filter wiki.PageFilter, afterSlug string, limit int) ([]wiki.PageSummary, error)
	ListPagesByName(ctx context.Context, w wiki.WikiID, normalized string) ([]wiki.PageSummary, error)
	ListPagesByID(ctx context.Context, w wiki.WikiID, ids []wiki.PageID) (map[wiki.PageID]wiki.PageSummary, error)

	// The Replace and Put operations below rewrite what is derived from a page's
	// current revision.
	ReplacePageNames(ctx context.Context, w wiki.WikiID, page wiki.PageID, names []Name) error
	ReplacePageTags(ctx context.Context, w wiki.WikiID, page wiki.PageID, tags []string) error
	// ReplaceLinks points each link at the page that has the target slug, or that a
	// redirect from it leads to. A target with neither is a wanted page.
	ReplaceLinks(ctx context.Context, w wiki.WikiID, page wiki.PageID, targets []string) error
	// PointLinksAt makes every link written to a slug lead to a page.
	PointLinksAt(ctx context.Context, w wiki.WikiID, slug string, page wiki.PageID) error
	ListLinks(ctx context.Context, w wiki.WikiID, page wiki.PageID) ([]wiki.Link, error)
	ListBacklinks(ctx context.Context, w wiki.WikiID, page wiki.PageID, afterSlug string, limit int) ([]wiki.PageSummary, error)
	CountBacklinks(ctx context.Context, w wiki.WikiID, page wiki.PageID) (int, error)
	ListWantedPages(ctx context.Context, w wiki.WikiID, afterSlug string, limit int) ([]wiki.WantedPage, error)
	ListOrphans(ctx context.Context, w wiki.WikiID, afterSlug string, limit int) ([]wiki.PageSummary, error)
	// Stats counts what a wiki holds. Its counts need not come from one moment.
	Stats(ctx context.Context, w wiki.WikiID) (wiki.Stats, error)
	PutPageSearch(ctx context.Context, w wiki.WikiID, page wiki.PageID, names, summary, body string) error
	// SearchPages takes what a caller typed. It must never fail on its syntax.
	SearchPages(ctx context.Context, w wiki.WikiID, query string, filter wiki.PageFilter, limit, offset int) ([]wiki.SearchHit, error)

	InsertRevision(ctx context.Context, w wiki.WikiID, revision wiki.Revision) error
	GetRevision(ctx context.Context, w wiki.WikiID, page wiki.PageID, number int) (wiki.Revision, error)
	// ListHistory lists revisions numbered below before, newest first.
	ListHistory(ctx context.Context, w wiki.WikiID, page wiki.PageID, before, limit int) ([]wiki.RevisionInfo, error)
	InsertRevisionCitations(ctx context.Context, w wiki.WikiID, page wiki.PageID, number int, citations []wiki.Citation) error
	ListRevisionCitations(ctx context.Context, w wiki.WikiID, page wiki.PageID, number int) ([]wiki.Citation, error)

	// PutSource adds a source, or brings up to date the one with its key, and
	// returns the source as it is now stored. It never replaces a uri, an
	// external_ref or a version that is already set.
	PutSource(ctx context.Context, w wiki.WikiID, source wiki.Source, change wiki.ChangeID) (wiki.Source, error)
	// The registry contains both documents and passages.
	ListRegisteredKeys(ctx context.Context, w wiki.WikiID, keys []string) ([]string, error)
	ListSourcesByKey(ctx context.Context, w wiki.WikiID, keys []string) ([]wiki.Source, error)
	ListPassagesByKey(ctx context.Context, w wiki.WikiID, keys []string) ([]wiki.PassageRecord, error)
	// GetSource and ListSources return documents. The key of a passage is
	// registered beside them, and neither returns it.
	GetSource(ctx context.Context, w wiki.WikiID, key string) (wiki.Source, error)
	ListSources(ctx context.Context, w wiki.WikiID, afterKey string, limit int) ([]wiki.Source, error)

	// InsertPassages registers all keys before inserting evidence.
	InsertPassages(ctx context.Context, w wiki.WikiID, passages []wiki.PassageRecord, change wiki.ChangeID) error
	// UpdatePassages preserves each passage's key and parent document.
	UpdatePassages(ctx context.Context, w wiki.WikiID, passages []wiki.PassageRecord, change wiki.ChangeID) error
	GetPassage(ctx context.Context, w wiki.WikiID, key string) (wiki.PassageRecord, error)
	ListPassages(ctx context.Context, w wiki.WikiID, source, afterKey string, limit int) ([]wiki.PassageRecord, error)

	InsertRelation(ctx context.Context, w wiki.WikiID, relation wiki.Relation) error
	GetRelation(ctx context.Context, w wiki.WikiID, id wiki.RelationID) (wiki.Relation, error)
	// EndRelation ends a relation if it is still current, and reports whether it
	// was. An empty validTo keeps the date the relation has.
	EndRelation(ctx context.Context, w wiki.WikiID, id wiki.RelationID, change wiki.ChangeID, reason wiki.EndReason, validTo wiki.Date) (bool, error)
	ListRelations(ctx context.Context, w wiki.WikiID, filter wiki.RelationFilter, after wiki.RelationID, limit int) ([]wiki.Relation, error)
	InsertRelationCitations(ctx context.Context, w wiki.WikiID, relation wiki.RelationID, citations []wiki.Citation) error
	ListRelationCitations(ctx context.Context, w wiki.WikiID, relations []wiki.RelationID) (map[wiki.RelationID][]wiki.Citation, error)
}
