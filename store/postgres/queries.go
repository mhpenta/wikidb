package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/mhpenta/wikidb/internal/engine"
	"github.com/mhpenta/wikidb/store/postgres/internal/gen"
	"github.com/mhpenta/wikidb/wiki"
)

const dayFormat = "2006-01-02"

// queries maps wiki types to generated code, on the pool or inside a
// transaction.
type queries struct {
	q *gen.Queries
}

func newQueries(db gen.DBTX) queries { return queries{q: gen.New(db)} }

var _ engine.Queries = queries{}

// missing turns "no rows" into not_found, and leaves other errors alone.
func missing(err error, format string, args ...any) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return &wiki.Error{Code: wiki.CodeNotFound, Message: fmt.Sprintf(format, args...) + " was not found"}
	}
	return err
}

// optional stores empty JSON as null.
func optional(raw json.RawMessage) []byte {
	if len(raw) == 0 {
		return nil
	}
	return raw
}

func raw(stored []byte) json.RawMessage {
	if len(stored) == 0 {
		return nil
	}
	return json.RawMessage(stored)
}

func encodeList(values []string) ([]byte, error) {
	if values == nil {
		values = []string{}
	}
	return json.Marshal(values)
}

func decodeList(stored []byte) ([]string, error) {
	var values []string
	if err := json.Unmarshal(stored, &values); err != nil {
		return nil, fmt.Errorf("stored list %q: %w", stored, err)
	}
	if len(values) == 0 {
		return nil, nil
	}
	return values, nil
}

func fromDay(day wiki.Date) (*time.Time, error) {
	if day == "" {
		return nil, nil
	}
	t, err := time.Parse(dayFormat, string(day))
	if err != nil {
		return nil, &wiki.Error{Code: wiki.CodeValidationFailed, Message: fmt.Sprintf("date %q must be a real day written as YYYY-MM-DD", string(day))}
	}
	return &t, nil
}

func toDay(t *time.Time) wiki.Date {
	if t == nil {
		return ""
	}
	return wiki.Date(t.Format(dayFormat))
}

func utc(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	moved := t.UTC()
	return &moved
}

func convert[Row, Out any](rows []Row, one func(Row) (Out, error)) ([]Out, error) {
	out := make([]Out, 0, len(rows))
	for _, row := range rows {
		item, err := one(row)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, nil
}

// Wikis

func toWiki(row gen.Wiki) (wiki.Wiki, error) {
	return wiki.Wiki{ID: wiki.WikiID(row.ID), Slug: row.Slug, Name: row.Name, LastSeq: row.LastSeq, VocabularyVersion: row.VocabularyVersion, CreatedAt: row.CreatedAt.UTC()}, nil
}

func (s queries) CreateWiki(ctx context.Context, w wiki.Wiki) error {
	return duplicateWiki(w.Slug, s.q.CreateWiki(ctx, gen.CreateWikiParams{ID: uuid.UUID(w.ID), Slug: w.Slug, Name: w.Name, CreatedAt: w.CreatedAt}))
}

func duplicateWiki(slug string, err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "wikis_slug_key" {
		return &wiki.Error{Code: wiki.CodeAlreadyExists, Message: fmt.Sprintf("wiki %q already exists", slug)}
	}
	return err
}

func (s queries) GetWiki(ctx context.Context, id wiki.WikiID) (wiki.Wiki, error) {
	row, err := s.q.GetWiki(ctx, uuid.UUID(id))
	if err != nil {
		return wiki.Wiki{}, missing(err, "wiki %s", id)
	}
	return toWiki(row)
}

func (s queries) GetWikiBySlug(ctx context.Context, slug string) (wiki.Wiki, error) {
	row, err := s.q.GetWikiBySlug(ctx, slug)
	if err != nil {
		return wiki.Wiki{}, missing(err, "wiki %q", slug)
	}
	return toWiki(row)
}

func (s queries) ListWikis(ctx context.Context, afterSlug string, limit int) ([]wiki.Wiki, error) {
	rows, err := s.q.ListWikis(ctx, gen.ListWikisParams{AfterSlug: afterSlug, RowLimit: int32(limit)})
	if err != nil {
		return nil, err
	}
	return convert(rows, toWiki)
}

// Changes

func (s queries) NextSeq(ctx context.Context, w wiki.WikiID) (int64, error) {
	seq, err := s.q.NextSeq(ctx, uuid.UUID(w))
	return seq, missing(err, "wiki %s", w)
}

func (s queries) InsertChange(ctx context.Context, w wiki.WikiID, change engine.ChangeRow) error {
	var key *string
	if change.IdempotencyKey != "" {
		key = &change.IdempotencyKey
	}
	return s.q.InsertChange(ctx, gen.InsertChangeParams{
		ID: uuid.UUID(change.ID), WikiID: uuid.UUID(w), Seq: change.Seq, Actor: change.Actor, Agent: change.Agent, Reason: change.Reason,
		IdempotencyKey: key, Fingerprint: change.Fingerprint, Result: change.Result, CreatedAt: change.CreatedAt,
	})
}

func toChange(row gen.Change) (engine.ChangeRow, error) {
	change := engine.ChangeRow{
		ID: wiki.ChangeID(row.ID), Seq: row.Seq, Actor: row.Actor, Agent: row.Agent, Reason: row.Reason,
		Fingerprint: row.Fingerprint, Result: row.Result, CreatedAt: row.CreatedAt.UTC(),
	}
	if row.IdempotencyKey != nil {
		change.IdempotencyKey = *row.IdempotencyKey
	}
	return change, nil
}

func (s queries) GetChangeByKey(ctx context.Context, w wiki.WikiID, idempotencyKey string) (engine.ChangeRow, error) {
	row, err := s.q.GetChangeByKey(ctx, gen.GetChangeByKeyParams{WikiID: uuid.UUID(w), IdempotencyKey: idempotencyKey})
	if err != nil {
		return engine.ChangeRow{}, missing(err, "a change with that idempotency key")
	}
	return toChange(row)
}

func (s queries) ListChanges(ctx context.Context, w wiki.WikiID, after int64, limit int) ([]engine.ChangeRow, error) {
	rows, err := s.q.ListChanges(ctx, gen.ListChangesParams{WikiID: uuid.UUID(w), AfterSeq: after, RowLimit: int32(limit)})
	if err != nil {
		return nil, err
	}
	return convert(rows, toChange)
}

// Vocabulary

func (s queries) BumpVocabulary(ctx context.Context, w wiki.WikiID) error {
	return s.q.BumpVocabulary(ctx, uuid.UUID(w))
}

func (s queries) PutPageKind(ctx context.Context, w wiki.WikiID, kind wiki.PageKind) error {
	return s.q.PutPageKind(ctx, gen.PutPageKindParams{
		WikiID: uuid.UUID(w), Name: kind.Name, Description: kind.Description, PropertiesSchema: optional(kind.PropertiesSchema),
	})
}

func (s queries) ListPageKinds(ctx context.Context, w wiki.WikiID) ([]wiki.PageKind, error) {
	rows, err := s.q.ListPageKinds(ctx, uuid.UUID(w))
	if err != nil {
		return nil, err
	}
	return convert(rows, func(row gen.PageKind) (wiki.PageKind, error) {
		return wiki.PageKind{Name: row.Name, Description: row.Description, PropertiesSchema: raw(row.PropertiesSchema)}, nil
	})
}

func (s queries) PutRelationType(ctx context.Context, w wiki.WikiID, t wiki.RelationType) error {
	from, err := encodeList(t.FromKinds)
	if err != nil {
		return err
	}
	to, err := encodeList(t.ToKinds)
	if err != nil {
		return err
	}
	return s.q.PutRelationType(ctx, gen.PutRelationTypeParams{
		WikiID: uuid.UUID(w), Name: t.Name, Description: t.Description, InverseLabel: t.InverseLabel, IsSymmetric: t.Symmetric,
		FromKinds: from, ToKinds: to, PropertiesSchema: optional(t.PropertiesSchema),
	})
}

func (s queries) ListRelationTypes(ctx context.Context, w wiki.WikiID) ([]wiki.RelationType, error) {
	rows, err := s.q.ListRelationTypes(ctx, uuid.UUID(w))
	if err != nil {
		return nil, err
	}
	return convert(rows, func(row gen.RelationType) (wiki.RelationType, error) {
		from, err := decodeList(row.FromKinds)
		if err != nil {
			return wiki.RelationType{}, err
		}
		to, err := decodeList(row.ToKinds)
		return wiki.RelationType{
			Name: row.Name, Description: row.Description, InverseLabel: row.InverseLabel, Symmetric: row.IsSymmetric,
			FromKinds: from, ToKinds: to, PropertiesSchema: raw(row.PropertiesSchema),
		}, err
	})
}

// Pages

func toPage(row gen.Page) (wiki.Page, error) {
	return wiki.Page{
		ID: wiki.PageID(row.ID), Slug: row.Slug, Kind: row.Kind, RequiresPageID: row.RequiresPageID, Revision: int(row.CurrentRevision),
		ArchivedAt: utc(row.ArchivedAt), CreatedAt: row.CreatedAt.UTC(),
	}, nil
}

func (s queries) InsertPage(ctx context.Context, w wiki.WikiID, created wiki.NewPage, createdAt time.Time) error {
	return s.q.InsertPage(ctx, gen.InsertPageParams{
		ID: uuid.UUID(created.ID), WikiID: uuid.UUID(w), Slug: created.Slug, Kind: created.Kind, CurrentRevision: 1, CreatedAt: createdAt,
	})
}

func (s queries) GetPage(ctx context.Context, w wiki.WikiID, id wiki.PageID) (wiki.Page, error) {
	row, err := s.q.GetPage(ctx, gen.GetPageParams{WikiID: uuid.UUID(w), ID: uuid.UUID(id)})
	if err != nil {
		return wiki.Page{}, missing(err, "page %s", id)
	}
	return toPage(row)
}

func (s queries) GetPageBySlug(ctx context.Context, w wiki.WikiID, slug string) (wiki.Page, error) {
	row, err := s.q.GetPageBySlug(ctx, gen.GetPageBySlugParams{WikiID: uuid.UUID(w), Slug: slug})
	if err != nil {
		return wiki.Page{}, missing(err, "page %q", slug)
	}
	return toPage(row)
}

func (s queries) GetPageByRedirect(ctx context.Context, w wiki.WikiID, slug string) (wiki.Page, error) {
	row, err := s.q.GetPageByRedirect(ctx, gen.GetPageByRedirectParams{WikiID: uuid.UUID(w), Slug: slug})
	if err != nil {
		return wiki.Page{}, missing(err, "page %q", slug)
	}
	return toPage(row)
}

func (s queries) GetPageByExternalID(ctx context.Context, w wiki.WikiID, id wiki.ExternalID) (wiki.Page, error) {
	row, err := s.q.GetPageByExternalID(ctx, gen.GetPageByExternalIDParams{WikiID: uuid.UUID(w), Scheme: id.Scheme, Value: id.Value})
	if err != nil {
		return wiki.Page{}, missing(err, "a page with the external id %s", id)
	}
	return toPage(row)
}

func (s queries) AdvancePage(ctx context.Context, w wiki.WikiID, id wiki.PageID, expected, next int) (bool, error) {
	rows, err := s.q.AdvancePage(ctx, gen.AdvancePageParams{
		WikiID: uuid.UUID(w), ID: uuid.UUID(id), ExpectedRevision: int32(expected), NewRevision: int32(next),
	})
	return rows == 1, err
}

func (s queries) SetPageSlug(ctx context.Context, w wiki.WikiID, id wiki.PageID, slug string) error {
	return s.q.SetPageSlug(ctx, gen.SetPageSlugParams{WikiID: uuid.UUID(w), ID: uuid.UUID(id), Slug: slug})
}

func (s queries) SetPageArchived(ctx context.Context, w wiki.WikiID, id wiki.PageID, at *time.Time) error {
	return s.q.SetPageArchived(ctx, gen.SetPageArchivedParams{WikiID: uuid.UUID(w), ID: uuid.UUID(id), ArchivedAt: at})
}

func (s queries) PutRedirect(ctx context.Context, w wiki.WikiID, slug string, target wiki.PageID) error {
	return s.q.PutRedirect(ctx, gen.PutRedirectParams{WikiID: uuid.UUID(w), Slug: slug, PageID: uuid.UUID(target)})
}

func (s queries) DeleteRedirect(ctx context.Context, w wiki.WikiID, slug string) error {
	return s.q.DeleteRedirect(ctx, gen.DeleteRedirectParams{WikiID: uuid.UUID(w), Slug: slug})
}

func (s queries) InsertExternalID(ctx context.Context, w wiki.WikiID, holder wiki.PageID, id wiki.ExternalID) error {
	return s.q.InsertExternalID(ctx, gen.InsertExternalIDParams{WikiID: uuid.UUID(w), Scheme: id.Scheme, Value: id.Value, PageID: uuid.UUID(holder)})
}

func (s queries) ListExternalIDs(ctx context.Context, w wiki.WikiID, holder wiki.PageID) ([]wiki.ExternalID, error) {
	rows, err := s.q.ListExternalIDs(ctx, gen.ListExternalIDsParams{WikiID: uuid.UUID(w), PageID: uuid.UUID(holder)})
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return convert(rows, func(row gen.ListExternalIDsRow) (wiki.ExternalID, error) {
		return wiki.ExternalID{Scheme: row.Scheme, Value: row.Value}, nil
	})
}

// toSummary reads the row shape that every list of pages returns.
func toSummary(row gen.ListPagesRow) (wiki.PageSummary, error) {
	return wiki.PageSummary{
		Slug: row.Slug, Kind: row.Kind, Title: row.Title, Summary: row.Summary,
		Revision: int(row.CurrentRevision), Archived: row.ArchivedAt != nil,
	}, nil
}

func (s queries) ListPages(ctx context.Context, w wiki.WikiID, filter wiki.PageFilter, afterSlug string, limit int) ([]wiki.PageSummary, error) {
	rows, err := s.q.ListPages(ctx, gen.ListPagesParams{
		WikiID: uuid.UUID(w), AfterSlug: afterSlug, Kind: filter.Kind, Prefix: filter.Prefix, Tag: filter.Tag,
		IncludeArchived: filter.IncludeArchived, RowLimit: int32(limit),
	})
	if err != nil {
		return nil, err
	}
	return convert(rows, toSummary)
}

func (s queries) ListPagesByName(ctx context.Context, w wiki.WikiID, normalized string) ([]wiki.PageSummary, error) {
	rows, err := s.q.ListPagesByName(ctx, gen.ListPagesByNameParams{WikiID: uuid.UUID(w), Normalized: normalized})
	if err != nil {
		return nil, err
	}
	return convert(rows, func(row gen.ListPagesByNameRow) (wiki.PageSummary, error) { return toSummary(gen.ListPagesRow(row)) })
}

// Derived data

func (s queries) ReplacePageNames(ctx context.Context, w wiki.WikiID, id wiki.PageID, names []engine.Name) error {
	if err := s.q.DeletePageNames(ctx, gen.DeletePageNamesParams{WikiID: uuid.UUID(w), PageID: uuid.UUID(id)}); err != nil {
		return err
	}
	for _, name := range names {
		if err := s.q.InsertPageName(ctx, gen.InsertPageNameParams{
			WikiID: uuid.UUID(w), PageID: uuid.UUID(id), Normalized: name.Normalized, Name: name.Name,
		}); err != nil {
			return err
		}
	}
	return nil
}

func (s queries) ReplacePageTags(ctx context.Context, w wiki.WikiID, id wiki.PageID, tags []string) error {
	if err := s.q.DeletePageTags(ctx, gen.DeletePageTagsParams{WikiID: uuid.UUID(w), PageID: uuid.UUID(id)}); err != nil {
		return err
	}
	for _, tag := range tags {
		if err := s.q.InsertPageTag(ctx, gen.InsertPageTagParams{WikiID: uuid.UUID(w), Tag: tag, PageID: uuid.UUID(id)}); err != nil {
			return err
		}
	}
	return nil
}

func (s queries) ReplaceLinks(ctx context.Context, w wiki.WikiID, from wiki.PageID, targets []string) error {
	if err := s.q.DeleteLinks(ctx, gen.DeleteLinksParams{WikiID: uuid.UUID(w), FromPageID: uuid.UUID(from)}); err != nil {
		return err
	}
	for _, target := range targets {
		if err := s.q.InsertLink(ctx, gen.InsertLinkParams{WikiID: uuid.UUID(w), FromPageID: uuid.UUID(from), TargetSlug: target}); err != nil {
			return err
		}
	}
	return nil
}

func (s queries) PointLinksAt(ctx context.Context, w wiki.WikiID, slug string, target wiki.PageID) error {
	id := uuid.UUID(target)
	return s.q.PointLinksAt(ctx, gen.PointLinksAtParams{WikiID: uuid.UUID(w), TargetSlug: slug, PageID: &id})
}

func (s queries) ListLinks(ctx context.Context, w wiki.WikiID, from wiki.PageID) ([]wiki.Link, error) {
	rows, err := s.q.ListLinks(ctx, gen.ListLinksParams{WikiID: uuid.UUID(w), FromPageID: uuid.UUID(from)})
	if err != nil {
		return nil, err
	}
	return convert(rows, func(row gen.Link) (wiki.Link, error) {
		link := wiki.Link{From: from, Target: row.TargetSlug}
		if row.ToPageID != nil {
			link.To = wiki.PageID(*row.ToPageID)
		}
		return link, nil
	})
}

func (s queries) ListBacklinks(ctx context.Context, w wiki.WikiID, target wiki.PageID, afterSlug string, limit int) ([]wiki.PageSummary, error) {
	rows, err := s.q.ListBacklinks(ctx, gen.ListBacklinksParams{WikiID: uuid.UUID(w), PageID: uuid.UUID(target), AfterSlug: afterSlug, RowLimit: int32(limit)})
	if err != nil {
		return nil, err
	}
	return convert(rows, func(row gen.ListBacklinksRow) (wiki.PageSummary, error) { return toSummary(gen.ListPagesRow(row)) })
}

func (s queries) PutPageSearch(ctx context.Context, w wiki.WikiID, id wiki.PageID, names, summary, body string) error {
	return s.q.PutPageSearch(ctx, gen.PutPageSearchParams{WikiID: uuid.UUID(w), PageID: uuid.UUID(id), Names: names, Summary: summary, Body: body})
}

// SearchPages hands the caller's text to websearch_to_tsquery, which reads any
// text as a query and never raises a syntax error.
func (s queries) SearchPages(ctx context.Context, w wiki.WikiID, query string, filter wiki.PageFilter, limit, offset int) ([]wiki.SearchHit, error) {
	rows, err := s.q.SearchPages(ctx, gen.SearchPagesParams{
		Query: query, WikiID: uuid.UUID(w), Kind: filter.Kind, Prefix: filter.Prefix, Tag: filter.Tag,
		IncludeArchived: filter.IncludeArchived, RowLimit: int32(limit), RowOffset: int32(offset),
	})
	if err != nil {
		return nil, err
	}
	return convert(rows, func(row gen.SearchPagesRow) (wiki.SearchHit, error) {
		return wiki.SearchHit{
			PageSummary: wiki.PageSummary{
				Slug: row.Slug, Kind: row.Kind, Title: row.Title, Summary: row.Summary,
				Revision: int(row.CurrentRevision), Archived: row.ArchivedAt != nil,
			},
			Snippet: row.Snippet,
		}, nil
	})
}

// Revisions

func (s queries) InsertRevision(ctx context.Context, w wiki.WikiID, revision wiki.Revision) error {
	aliases, err := encodeList(revision.Aliases)
	if err != nil {
		return err
	}
	tags, err := encodeList(revision.Tags)
	if err != nil {
		return err
	}
	return s.q.InsertRevision(ctx, gen.InsertRevisionParams{
		WikiID: uuid.UUID(w), PageID: uuid.UUID(revision.Page), Number: int32(revision.Number), ChangeID: uuid.UUID(revision.Change),
		Title: revision.Title, Summary: revision.Summary, Aliases: aliases, Body: revision.Body,
		Properties: optional(revision.Properties), Tags: tags, CreatedAt: revision.CreatedAt,
	})
}

func (s queries) GetRevision(ctx context.Context, w wiki.WikiID, id wiki.PageID, number int) (wiki.Revision, error) {
	row, err := s.q.GetRevision(ctx, gen.GetRevisionParams{WikiID: uuid.UUID(w), PageID: uuid.UUID(id), Number: int32(number)})
	if err != nil {
		return wiki.Revision{}, missing(err, "revision %d of page %s", number, id)
	}
	aliases, err := decodeList(row.Aliases)
	if err != nil {
		return wiki.Revision{}, err
	}
	tags, err := decodeList(row.Tags)
	return wiki.Revision{
		Page: id, Number: int(row.Number), Change: wiki.ChangeID(row.ChangeID), CreatedAt: row.CreatedAt.UTC(),
		Content: wiki.Content{Title: row.Title, Summary: row.Summary, Aliases: aliases, Body: row.Body, Properties: raw(row.Properties), Tags: tags},
	}, err
}

func (s queries) ListHistory(ctx context.Context, w wiki.WikiID, id wiki.PageID, before, limit int) ([]wiki.RevisionInfo, error) {
	rows, err := s.q.ListHistory(ctx, gen.ListHistoryParams{WikiID: uuid.UUID(w), PageID: uuid.UUID(id), BeforeNumber: int32(before), RowLimit: int32(limit)})
	if err != nil {
		return nil, err
	}
	return convert(rows, func(row gen.ListHistoryRow) (wiki.RevisionInfo, error) {
		return wiki.RevisionInfo{
			Number: int(row.Number), Change: wiki.ChangeID(row.ChangeID), Actor: row.Actor, Agent: row.Agent, Reason: row.Reason, CreatedAt: row.CreatedAt.UTC(),
		}, nil
	})
}

func (s queries) InsertRevisionCitations(ctx context.Context, w wiki.WikiID, id wiki.PageID, number int, citations []wiki.Citation) error {
	if len(citations) == 0 {
		return nil
	}
	data, err := json.Marshal(citations)
	if err != nil {
		return err
	}
	return s.q.InsertRevisionCitations(ctx, gen.InsertRevisionCitationsParams{
		WikiID: uuid.UUID(w), PageID: uuid.UUID(id), Number: int32(number), Citations: data,
	})
}

func (s queries) ListRevisionCitations(ctx context.Context, w wiki.WikiID, id wiki.PageID, number int) ([]wiki.Citation, error) {
	rows, err := s.q.ListRevisionCitations(ctx, gen.ListRevisionCitationsParams{WikiID: uuid.UUID(w), PageID: uuid.UUID(id), Number: int32(number)})
	if err != nil {
		return nil, err
	}
	return convert(rows, func(row gen.ListRevisionCitationsRow) (wiki.Citation, error) {
		return wiki.Citation{Source: row.SourceKey, Locator: row.Locator}, nil
	})
}

// Sources

func toSource(row gen.Source) (wiki.Source, error) {
	return wiki.Source{
		Key: row.SourceKey, Title: row.Title, URI: row.Uri, ExternalRef: row.ExternalRef, Version: row.Version, Metadata: raw(row.Metadata),
	}, nil
}

func (s queries) PutSource(ctx context.Context, w wiki.WikiID, source wiki.Source, change wiki.ChangeID) (wiki.Source, error) {
	row, err := s.q.PutSource(ctx, gen.PutSourceParams{
		WikiID: uuid.UUID(w), SourceKey: source.Key, Title: source.Title, Uri: source.URI, ExternalRef: source.ExternalRef,
		Version: source.Version, Metadata: optional(source.Metadata), ChangeID: uuid.UUID(change),
	})
	if err != nil {
		return wiki.Source{}, err
	}
	return toSource(row)
}

func (s queries) ListRegisteredKeys(ctx context.Context, w wiki.WikiID, keys []string) ([]string, error) {
	return s.q.ListRegisteredKeys(ctx, gen.ListRegisteredKeysParams{WikiID: uuid.UUID(w), Keys: keys})
}

func (s queries) ListSourcesByKey(ctx context.Context, w wiki.WikiID, keys []string) ([]wiki.Source, error) {
	rows, err := s.q.ListSourcesByKey(ctx, gen.ListSourcesByKeyParams{WikiID: uuid.UUID(w), Keys: keys})
	if err != nil {
		return nil, err
	}
	return convert(rows, toSource)
}

func (s queries) ListPassagesByKey(ctx context.Context, w wiki.WikiID, keys []string) ([]wiki.PassageRecord, error) {
	rows, err := s.q.ListPassagesByKey(ctx, gen.ListPassagesByKeyParams{WikiID: uuid.UUID(w), Keys: keys})
	if err != nil {
		return nil, err
	}
	return convert(rows, toPassage)
}

func (s queries) GetSource(ctx context.Context, w wiki.WikiID, key string) (wiki.Source, error) {
	row, err := s.q.GetSource(ctx, gen.GetSourceParams{WikiID: uuid.UUID(w), SourceKey: key})
	if err != nil {
		return wiki.Source{}, missing(err, "source %q", key)
	}
	return toSource(row)
}

func (s queries) ListSources(ctx context.Context, w wiki.WikiID, afterKey string, limit int) ([]wiki.Source, error) {
	rows, err := s.q.ListSources(ctx, gen.ListSourcesParams{WikiID: uuid.UUID(w), AfterKey: afterKey, RowLimit: int32(limit)})
	if err != nil {
		return nil, err
	}
	return convert(rows, toSource)
}

// Passages

func toPassage(row gen.Passage) (wiki.PassageRecord, error) {
	return wiki.PassageRecord{
		Key: row.PassageKey, Source: row.DocumentKey, Locator: row.Locator, Quote: row.Quote, Prefix: row.Prefix, Suffix: row.Suffix,
		ExternalRef: row.ExternalRef, Version: row.Version, URI: row.Uri,
	}, nil
}

func (s queries) InsertPassages(ctx context.Context, w wiki.WikiID, passages []wiki.PassageRecord, change wiki.ChangeID) error {
	data, err := json.Marshal(passages)
	if err != nil {
		return err
	}
	args := gen.InsertPassageKeysParams{WikiID: uuid.UUID(w), ChangeID: uuid.UUID(change), Records: data}
	if err := s.q.InsertPassageKeys(ctx, args); err != nil {
		return err
	}
	return s.q.InsertPassages(ctx, gen.InsertPassagesParams(args))
}

func (s queries) UpdatePassages(ctx context.Context, w wiki.WikiID, passages []wiki.PassageRecord, change wiki.ChangeID) error {
	data, err := json.Marshal(passages)
	if err != nil {
		return err
	}
	rows, err := s.q.UpdatePassages(ctx, gen.UpdatePassagesParams{WikiID: uuid.UUID(w), ChangeID: uuid.UUID(change), Records: data})
	if err == nil && rows != int64(len(passages)) {
		return &wiki.Error{Code: wiki.CodeNotFound, Message: "a passage to update was not found"}
	}
	return err
}

func (s queries) GetPassage(ctx context.Context, w wiki.WikiID, key string) (wiki.PassageRecord, error) {
	row, err := s.q.GetPassage(ctx, gen.GetPassageParams{WikiID: uuid.UUID(w), PassageKey: key})
	if err != nil {
		return wiki.PassageRecord{}, missing(err, "passage %q", key)
	}
	return toPassage(row)
}

func (s queries) ListPassages(ctx context.Context, w wiki.WikiID, source, afterKey string, limit int) ([]wiki.PassageRecord, error) {
	rows, err := s.q.ListPassages(ctx, gen.ListPassagesParams{WikiID: uuid.UUID(w), DocumentKey: source, AfterKey: afterKey, RowLimit: int32(limit)})
	if err != nil {
		return nil, err
	}
	return convert(rows, toPassage)
}

// Relations

func toRelation(row gen.Relation) (wiki.Relation, error) {
	relation := wiki.Relation{
		ID: wiki.RelationID(row.ID), Type: row.Type, From: wiki.PageID(row.FromPageID), To: wiki.PageID(row.ToPageID),
		Properties: raw(row.Properties), ValidFrom: toDay(row.ValidFrom), ValidTo: toDay(row.ValidTo), Note: row.Note,
		Created: wiki.ChangeID(row.CreatedChangeID),
	}
	if row.EndedChangeID != nil && row.EndReason != nil {
		relation.End = &wiki.RelationEnd{Change: wiki.ChangeID(*row.EndedChangeID), Reason: wiki.EndReason(*row.EndReason)}
	}
	return relation, nil
}

func (s queries) InsertRelation(ctx context.Context, w wiki.WikiID, relation wiki.Relation) error {
	from, err := fromDay(relation.ValidFrom)
	if err != nil {
		return err
	}
	to, err := fromDay(relation.ValidTo)
	if err != nil {
		return err
	}
	return s.q.InsertRelation(ctx, gen.InsertRelationParams{
		ID: uuid.UUID(relation.ID), WikiID: uuid.UUID(w), Type: relation.Type, FromPageID: uuid.UUID(relation.From), ToPageID: uuid.UUID(relation.To),
		Properties: optional(relation.Properties), ValidFrom: from, ValidTo: to, Note: relation.Note, CreatedChangeID: uuid.UUID(relation.Created),
	})
}

func (s queries) GetRelation(ctx context.Context, w wiki.WikiID, id wiki.RelationID) (wiki.Relation, error) {
	row, err := s.q.GetRelation(ctx, gen.GetRelationParams{WikiID: uuid.UUID(w), ID: uuid.UUID(id)})
	if err != nil {
		return wiki.Relation{}, missing(err, "relation %s", id)
	}
	return toRelation(row)
}

func (s queries) EndRelation(ctx context.Context, w wiki.WikiID, id wiki.RelationID, change wiki.ChangeID, reason wiki.EndReason, validTo wiki.Date) (bool, error) {
	to, err := fromDay(validTo)
	if err != nil {
		return false, err
	}
	rows, err := s.q.EndRelation(ctx, gen.EndRelationParams{
		WikiID: uuid.UUID(w), ID: uuid.UUID(id), EndedChangeID: uuid.UUID(change), EndReason: string(reason), ValidTo: to,
	})
	return rows == 1, err
}

func (s queries) ListRelations(ctx context.Context, w wiki.WikiID, filter wiki.RelationFilter, after wiki.RelationID, limit int) ([]wiki.Relation, error) {
	var either *uuid.UUID
	if !filter.Page.IsZero() {
		id := uuid.UUID(filter.Page)
		either = &id
	}
	asOf, err := fromDay(filter.AsOf)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.ListRelations(ctx, gen.ListRelationsParams{
		WikiID: uuid.UUID(w), AfterID: uuid.UUID(after), PageID: either, Type: filter.Type,
		IncludeEnded: filter.IncludeEnded, AsOf: asOf, Uncited: filter.Uncited, RowLimit: int32(limit),
	})
	if err != nil {
		return nil, err
	}
	return convert(rows, toRelation)
}

func (s queries) InsertRelationCitations(ctx context.Context, w wiki.WikiID, relation wiki.RelationID, citations []wiki.Citation) error {
	if len(citations) == 0 {
		return nil
	}
	data, err := json.Marshal(citations)
	if err != nil {
		return err
	}
	return s.q.InsertRelationCitations(ctx, gen.InsertRelationCitationsParams{
		WikiID: uuid.UUID(w), RelationID: uuid.UUID(relation), Citations: data,
	})
}

func (s queries) ListRelationCitations(ctx context.Context, w wiki.WikiID, relations []wiki.RelationID) (map[wiki.RelationID][]wiki.Citation, error) {
	ids := make([]uuid.UUID, len(relations))
	for i, id := range relations {
		ids[i] = uuid.UUID(id)
	}
	rows, err := s.q.ListRelationCitations(ctx, gen.ListRelationCitationsParams{WikiID: uuid.UUID(w), RelationIds: ids})
	if err != nil {
		return nil, err
	}
	cited := map[wiki.RelationID][]wiki.Citation{}
	for _, row := range rows {
		id := wiki.RelationID(row.RelationID)
		cited[id] = append(cited[id], wiki.Citation{Source: row.SourceKey, Locator: row.Locator})
	}
	return cited, nil
}

// Reading a wiki as a whole

func (s queries) ListPagesByID(ctx context.Context, w wiki.WikiID, ids []wiki.PageID) (map[wiki.PageID]wiki.PageSummary, error) {
	wanted := make([]uuid.UUID, len(ids))
	for i, id := range ids {
		wanted[i] = uuid.UUID(id)
	}
	rows, err := s.q.ListPagesByID(ctx, gen.ListPagesByIDParams{WikiID: uuid.UUID(w), PageIds: wanted})
	if err != nil {
		return nil, err
	}
	pages := make(map[wiki.PageID]wiki.PageSummary, len(rows))
	for _, row := range rows {
		pages[wiki.PageID(row.ID)] = wiki.PageSummary{
			Slug: row.Slug, Kind: row.Kind, Title: row.Title, Summary: row.Summary,
			Revision: int(row.CurrentRevision), Archived: row.ArchivedAt != nil,
		}
	}
	return pages, nil
}

func (s queries) CountBacklinks(ctx context.Context, w wiki.WikiID, target wiki.PageID) (int, error) {
	count, err := s.q.CountBacklinks(ctx, gen.CountBacklinksParams{WikiID: uuid.UUID(w), PageID: uuid.UUID(target)})
	return int(count), err
}

func (s queries) ListWantedPages(ctx context.Context, w wiki.WikiID, afterSlug string, limit int) ([]wiki.WantedPage, error) {
	rows, err := s.q.ListWantedPages(ctx, gen.ListWantedPagesParams{WikiID: uuid.UUID(w), AfterSlug: afterSlug, RowLimit: int32(limit)})
	if err != nil {
		return nil, err
	}
	return convert(rows, func(row gen.ListWantedPagesRow) (wiki.WantedPage, error) {
		return wiki.WantedPage{Slug: row.TargetSlug, LinkedFrom: int(row.LinkedFrom), Example: row.Example}, nil
	})
}

func (s queries) ListOrphans(ctx context.Context, w wiki.WikiID, afterSlug string, limit int) ([]wiki.PageSummary, error) {
	rows, err := s.q.ListOrphans(ctx, gen.ListOrphansParams{WikiID: uuid.UUID(w), AfterSlug: afterSlug, RowLimit: int32(limit)})
	if err != nil {
		return nil, err
	}
	return convert(rows, func(row gen.ListOrphansRow) (wiki.PageSummary, error) { return toSummary(gen.ListPagesRow(row)) })
}

func (s queries) Stats(ctx context.Context, w wiki.WikiID) (wiki.Stats, error) {
	id := uuid.UUID(w)
	stats := wiki.Stats{Pages: map[string]int{}}
	kinds, err := s.q.CountPagesByKind(ctx, id)
	if err != nil {
		return wiki.Stats{}, err
	}
	for _, kind := range kinds {
		stats.Pages[kind.Kind] = int(kind.Pages)
	}
	for _, count := range []struct {
		into  *int
		query func(context.Context, uuid.UUID) (int64, error)
	}{
		{&stats.ArchivedPages, s.q.CountArchivedPages},
		{&stats.Sources, s.q.CountSources},
		{&stats.Relations, s.q.CountCurrentRelations},
		{&stats.WantedPages, s.q.CountWantedPages},
		{&stats.Orphans, s.q.CountOrphans},
		{&stats.UncitedRelations, s.q.CountUncitedRelations},
	} {
		n, err := count.query(ctx, id)
		if err != nil {
			return wiki.Stats{}, err
		}
		*count.into = int(n)
	}
	return stats, nil
}
