package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/mhpenta/wikidb/internal/engine"
	"github.com/mhpenta/wikidb/store/sqlite/internal/gen"
	"github.com/mhpenta/wikidb/wiki"
)

// timeFormat keeps microseconds and a fixed width, so times sort as text.
const timeFormat = "2006-01-02T15:04:05.000000Z"

// queries maps wiki types to generated code, on the reader or inside a
// transaction.
type queries struct {
	q  *gen.Queries
	db gen.DBTX
}

func newQueries(db gen.DBTX) queries { return queries{q: gen.New(db), db: db} }

var _ engine.Queries = queries{}

// missing turns "no rows" into not_found, and leaves other errors alone.
func missing(err error, format string, args ...any) error {
	if errors.Is(err, sql.ErrNoRows) {
		return &wiki.Error{Code: wiki.CodeNotFound, Message: fmt.Sprintf(format, args...) + " was not found"}
	}
	return err
}

func formatTime(t time.Time) string { return t.UTC().Format(timeFormat) }

func parseTime(text string) (time.Time, error) {
	t, err := time.Parse(timeFormat, text)
	if err != nil {
		return time.Time{}, fmt.Errorf("stored time %q: %w", text, err)
	}
	return t, nil
}

func parseID[T ~[16]byte](text string) (T, error) {
	id, err := wiki.ParseID[T](text)
	if err != nil {
		return id, fmt.Errorf("stored id: %w", err)
	}
	return id, nil
}

// optional stores empty JSON as null.
func optional(raw json.RawMessage) *string {
	if len(raw) == 0 {
		return nil
	}
	text := string(raw)
	return &text
}

func raw(text *string) json.RawMessage {
	if text == nil {
		return nil
	}
	return json.RawMessage(*text)
}

func encodeList(values []string) (string, error) {
	if values == nil {
		values = []string{}
	}
	encoded, err := json.Marshal(values)
	return string(encoded), err
}

func decodeList(text string) ([]string, error) {
	var values []string
	if err := json.Unmarshal([]byte(text), &values); err != nil {
		return nil, fmt.Errorf("stored list %q: %w", text, err)
	}
	if len(values) == 0 {
		return nil, nil
	}
	return values, nil
}

func optionalDate(date wiki.Date) *string {
	if date == "" {
		return nil
	}
	text := string(date)
	return &text
}

func date(text *string) wiki.Date {
	if text == nil {
		return ""
	}
	return wiki.Date(*text)
}

func flag(value bool) int64 {
	if value {
		return 1
	}
	return 0
}

// Wikis

func toWiki(row gen.Wiki) (wiki.Wiki, error) {
	id, err := parseID[wiki.WikiID](row.ID)
	if err != nil {
		return wiki.Wiki{}, err
	}
	created, err := parseTime(row.CreatedAt)
	return wiki.Wiki{ID: id, Slug: row.Slug, Name: row.Name, LastSeq: row.LastSeq, VocabularyVersion: row.VocabularyVersion, CreatedAt: created}, err
}

func (s queries) CreateWiki(ctx context.Context, w wiki.Wiki) error {
	return s.q.CreateWiki(ctx, gen.CreateWikiParams{ID: w.ID.String(), Slug: w.Slug, Name: w.Name, CreatedAt: formatTime(w.CreatedAt)})
}

func (s queries) GetWiki(ctx context.Context, id wiki.WikiID) (wiki.Wiki, error) {
	row, err := s.q.GetWiki(ctx, id.String())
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
	rows, err := s.q.ListWikis(ctx, gen.ListWikisParams{AfterSlug: afterSlug, RowLimit: int64(limit)})
	if err != nil {
		return nil, err
	}
	return convert(rows, toWiki)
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

// Changes

func (s queries) NextSeq(ctx context.Context, w wiki.WikiID) (int64, error) {
	seq, err := s.q.NextSeq(ctx, w.String())
	return seq, missing(err, "wiki %s", w)
}

func (s queries) InsertChange(ctx context.Context, w wiki.WikiID, change engine.ChangeRow) error {
	var key *string
	if change.IdempotencyKey != "" {
		key = &change.IdempotencyKey
	}
	return s.q.InsertChange(ctx, gen.InsertChangeParams{
		ID: change.ID.String(), WikiID: w.String(), Seq: change.Seq, Actor: change.Actor, Agent: change.Agent, Reason: change.Reason,
		IdempotencyKey: key, Fingerprint: change.Fingerprint, Result: string(change.Result), CreatedAt: formatTime(change.CreatedAt),
	})
}

func toChange(row gen.Change) (engine.ChangeRow, error) {
	id, err := parseID[wiki.ChangeID](row.ID)
	if err != nil {
		return engine.ChangeRow{}, err
	}
	created, err := parseTime(row.CreatedAt)
	change := engine.ChangeRow{
		ID: id, Seq: row.Seq, Actor: row.Actor, Agent: row.Agent, Reason: row.Reason,
		Fingerprint: row.Fingerprint, Result: []byte(row.Result), CreatedAt: created,
	}
	if row.IdempotencyKey != nil {
		change.IdempotencyKey = *row.IdempotencyKey
	}
	return change, err
}

func (s queries) GetChangeByKey(ctx context.Context, w wiki.WikiID, idempotencyKey string) (engine.ChangeRow, error) {
	row, err := s.q.GetChangeByKey(ctx, gen.GetChangeByKeyParams{WikiID: w.String(), IdempotencyKey: idempotencyKey})
	if err != nil {
		return engine.ChangeRow{}, missing(err, "a change with that idempotency key")
	}
	return toChange(row)
}

func (s queries) ListChanges(ctx context.Context, w wiki.WikiID, after int64, limit int) ([]engine.ChangeRow, error) {
	rows, err := s.q.ListChanges(ctx, gen.ListChangesParams{WikiID: w.String(), AfterSeq: after, RowLimit: int64(limit)})
	if err != nil {
		return nil, err
	}
	return convert(rows, toChange)
}

// Vocabulary

func (s queries) BumpVocabulary(ctx context.Context, w wiki.WikiID) error {
	return s.q.BumpVocabulary(ctx, w.String())
}

func (s queries) PutPageKind(ctx context.Context, w wiki.WikiID, kind wiki.PageKind) error {
	return s.q.PutPageKind(ctx, gen.PutPageKindParams{
		WikiID: w.String(), Name: kind.Name, Description: kind.Description, PropertiesSchema: optional(kind.PropertiesSchema),
	})
}

func (s queries) ListPageKinds(ctx context.Context, w wiki.WikiID) ([]wiki.PageKind, error) {
	rows, err := s.q.ListPageKinds(ctx, w.String())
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
		WikiID: w.String(), Name: t.Name, Description: t.Description, InverseLabel: t.InverseLabel, IsSymmetric: flag(t.Symmetric),
		FromKinds: from, ToKinds: to, PropertiesSchema: optional(t.PropertiesSchema),
	})
}

func (s queries) ListRelationTypes(ctx context.Context, w wiki.WikiID) ([]wiki.RelationType, error) {
	rows, err := s.q.ListRelationTypes(ctx, w.String())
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
			Name: row.Name, Description: row.Description, InverseLabel: row.InverseLabel, Symmetric: row.IsSymmetric == 1,
			FromKinds: from, ToKinds: to, PropertiesSchema: raw(row.PropertiesSchema),
		}, err
	})
}

// Pages

func toPage(row gen.Page) (wiki.Page, error) {
	id, err := parseID[wiki.PageID](row.ID)
	if err != nil {
		return wiki.Page{}, err
	}
	created, err := parseTime(row.CreatedAt)
	if err != nil {
		return wiki.Page{}, err
	}
	page := wiki.Page{ID: id, Slug: row.Slug, Kind: row.Kind, RequiresPageID: row.RequiresPageID != 0, Revision: int(row.CurrentRevision), CreatedAt: created}
	if row.ArchivedAt != nil {
		archived, err := parseTime(*row.ArchivedAt)
		if err != nil {
			return wiki.Page{}, err
		}
		page.ArchivedAt = &archived
	}
	return page, nil
}

func (s queries) InsertPage(ctx context.Context, w wiki.WikiID, page wiki.NewPage, createdAt time.Time) error {
	return s.q.InsertPage(ctx, gen.InsertPageParams{
		ID: page.ID.String(), WikiID: w.String(), Slug: page.Slug, Kind: page.Kind, CurrentRevision: 1, CreatedAt: formatTime(createdAt),
	})
}

func (s queries) GetPage(ctx context.Context, w wiki.WikiID, id wiki.PageID) (wiki.Page, error) {
	row, err := s.q.GetPage(ctx, gen.GetPageParams{WikiID: w.String(), ID: id.String()})
	if err != nil {
		return wiki.Page{}, missing(err, "page %s", id)
	}
	return toPage(row)
}

func (s queries) GetPageBySlug(ctx context.Context, w wiki.WikiID, slug string) (wiki.Page, error) {
	row, err := s.q.GetPageBySlug(ctx, gen.GetPageBySlugParams{WikiID: w.String(), Slug: slug})
	if err != nil {
		return wiki.Page{}, missing(err, "page %q", slug)
	}
	return toPage(row)
}

func (s queries) GetPageByRedirect(ctx context.Context, w wiki.WikiID, slug string) (wiki.Page, error) {
	row, err := s.q.GetPageByRedirect(ctx, gen.GetPageByRedirectParams{WikiID: w.String(), Slug: slug})
	if err != nil {
		return wiki.Page{}, missing(err, "page %q", slug)
	}
	return toPage(row)
}

func (s queries) GetPageByExternalID(ctx context.Context, w wiki.WikiID, id wiki.ExternalID) (wiki.Page, error) {
	row, err := s.q.GetPageByExternalID(ctx, gen.GetPageByExternalIDParams{WikiID: w.String(), Scheme: id.Scheme, Value: id.Value})
	if err != nil {
		return wiki.Page{}, missing(err, "a page with the external id %s", id)
	}
	return toPage(row)
}

func (s queries) AdvancePage(ctx context.Context, w wiki.WikiID, id wiki.PageID, expected, next int) (bool, error) {
	rows, err := s.q.AdvancePage(ctx, gen.AdvancePageParams{
		WikiID: w.String(), ID: id.String(), ExpectedRevision: int64(expected), NewRevision: int64(next),
	})
	return rows == 1, err
}

func (s queries) SetPageSlug(ctx context.Context, w wiki.WikiID, id wiki.PageID, slug string) error {
	return s.q.SetPageSlug(ctx, gen.SetPageSlugParams{WikiID: w.String(), ID: id.String(), Slug: slug})
}

func (s queries) SetPageArchived(ctx context.Context, w wiki.WikiID, id wiki.PageID, at *time.Time) error {
	var archived *string
	if at != nil {
		text := formatTime(*at)
		archived = &text
	}
	return s.q.SetPageArchived(ctx, gen.SetPageArchivedParams{WikiID: w.String(), ID: id.String(), ArchivedAt: archived})
}

func (s queries) PutRedirect(ctx context.Context, w wiki.WikiID, slug string, page wiki.PageID) error {
	return s.q.PutRedirect(ctx, gen.PutRedirectParams{WikiID: w.String(), Slug: slug, PageID: page.String()})
}

func (s queries) DeleteRedirect(ctx context.Context, w wiki.WikiID, slug string) error {
	return s.q.DeleteRedirect(ctx, gen.DeleteRedirectParams{WikiID: w.String(), Slug: slug})
}

func (s queries) InsertExternalID(ctx context.Context, w wiki.WikiID, page wiki.PageID, id wiki.ExternalID) error {
	return s.q.InsertExternalID(ctx, gen.InsertExternalIDParams{WikiID: w.String(), Scheme: id.Scheme, Value: id.Value, PageID: page.String()})
}

func (s queries) ListExternalIDs(ctx context.Context, w wiki.WikiID, page wiki.PageID) ([]wiki.ExternalID, error) {
	rows, err := s.q.ListExternalIDs(ctx, gen.ListExternalIDsParams{WikiID: w.String(), PageID: page.String()})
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
		WikiID: w.String(), AfterSlug: afterSlug, Kind: filter.Kind, Prefix: filter.Prefix, Tag: filter.Tag,
		IncludeArchived: flag(filter.IncludeArchived), RowLimit: int64(limit),
	})
	if err != nil {
		return nil, err
	}
	return convert(rows, toSummary)
}

func (s queries) ListPagesByName(ctx context.Context, w wiki.WikiID, normalized string) ([]wiki.PageSummary, error) {
	rows, err := s.q.ListPagesByName(ctx, gen.ListPagesByNameParams{WikiID: w.String(), Normalized: normalized})
	if err != nil {
		return nil, err
	}
	return convert(rows, func(row gen.ListPagesByNameRow) (wiki.PageSummary, error) { return toSummary(gen.ListPagesRow(row)) })
}

// Derived data

func (s queries) ReplacePageNames(ctx context.Context, w wiki.WikiID, page wiki.PageID, names []engine.Name) error {
	if err := s.q.DeletePageNames(ctx, gen.DeletePageNamesParams{WikiID: w.String(), PageID: page.String()}); err != nil {
		return err
	}
	for _, name := range names {
		if err := s.q.InsertPageName(ctx, gen.InsertPageNameParams{
			WikiID: w.String(), PageID: page.String(), Normalized: name.Normalized, Name: name.Name,
		}); err != nil {
			return err
		}
	}
	return nil
}

func (s queries) ReplacePageTags(ctx context.Context, w wiki.WikiID, page wiki.PageID, tags []string) error {
	if err := s.q.DeletePageTags(ctx, gen.DeletePageTagsParams{WikiID: w.String(), PageID: page.String()}); err != nil {
		return err
	}
	for _, tag := range tags {
		if err := s.q.InsertPageTag(ctx, gen.InsertPageTagParams{WikiID: w.String(), Tag: tag, PageID: page.String()}); err != nil {
			return err
		}
	}
	return nil
}

func (s queries) ReplaceLinks(ctx context.Context, w wiki.WikiID, page wiki.PageID, targets []string) error {
	if err := s.q.DeleteLinks(ctx, gen.DeleteLinksParams{WikiID: w.String(), FromPageID: page.String()}); err != nil {
		return err
	}
	for _, target := range targets {
		if err := s.q.InsertLink(ctx, gen.InsertLinkParams{WikiID: w.String(), FromPageID: page.String(), TargetSlug: target}); err != nil {
			return err
		}
	}
	return nil
}

func (s queries) PointLinksAt(ctx context.Context, w wiki.WikiID, slug string, page wiki.PageID) error {
	id := page.String()
	return s.q.PointLinksAt(ctx, gen.PointLinksAtParams{WikiID: w.String(), TargetSlug: slug, PageID: &id})
}

func (s queries) ListLinks(ctx context.Context, w wiki.WikiID, page wiki.PageID) ([]wiki.Link, error) {
	rows, err := s.q.ListLinks(ctx, gen.ListLinksParams{WikiID: w.String(), FromPageID: page.String()})
	if err != nil {
		return nil, err
	}
	return convert(rows, func(row gen.Link) (wiki.Link, error) {
		link := wiki.Link{From: page, Target: row.TargetSlug}
		if row.ToPageID == nil {
			return link, nil
		}
		to, err := parseID[wiki.PageID](*row.ToPageID)
		link.To = to
		return link, err
	})
}

func (s queries) ListBacklinks(ctx context.Context, w wiki.WikiID, page wiki.PageID, afterSlug string, limit int) ([]wiki.PageSummary, error) {
	rows, err := s.q.ListBacklinks(ctx, gen.ListBacklinksParams{WikiID: w.String(), PageID: page.String(), AfterSlug: afterSlug, RowLimit: int64(limit)})
	if err != nil {
		return nil, err
	}
	return convert(rows, func(row gen.ListBacklinksRow) (wiki.PageSummary, error) { return toSummary(gen.ListPagesRow(row)) })
}

func (s queries) PutPageSearch(ctx context.Context, w wiki.WikiID, page wiki.PageID, names, summary, body string) error {
	n, err := s.q.InsertPageSearch(ctx, gen.InsertPageSearchParams{Names: names, Summary: summary, Body: body, WikiID: w.String(), PageID: page.String()})
	if err == nil && n != 1 {
		return fmt.Errorf("missing search key for page %s", page)
	}
	return err
}

func (s queries) SearchPages(ctx context.Context, w wiki.WikiID, query string, filter wiki.PageFilter, limit, offset int) ([]wiki.SearchHit, error) {
	expression := ftsQuery(query)
	if expression == "" {
		return nil, nil
	}
	rows, err := searchPages(ctx, s.db, searchPagesParams{
		Query: expression, WikiID: w.String(), Kind: filter.Kind, Prefix: filter.Prefix, Tag: filter.Tag,
		IncludeArchived: flag(filter.IncludeArchived), RowLimit: int64(limit), RowOffset: int64(offset),
	})
	if err != nil {
		return nil, err
	}
	return convert(rows, func(row searchPagesRow) (wiki.SearchHit, error) {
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
		WikiID: w.String(), PageID: revision.Page.String(), Number: int64(revision.Number), ChangeID: revision.Change.String(),
		Title: revision.Title, Summary: revision.Summary, Aliases: aliases, Body: revision.Body,
		Properties: optional(revision.Properties), Tags: tags, CreatedAt: formatTime(revision.CreatedAt),
	})
}

func (s queries) GetRevision(ctx context.Context, w wiki.WikiID, page wiki.PageID, number int) (wiki.Revision, error) {
	row, err := s.q.GetRevision(ctx, gen.GetRevisionParams{WikiID: w.String(), PageID: page.String(), Number: int64(number)})
	if err != nil {
		return wiki.Revision{}, missing(err, "revision %d of page %s", number, page)
	}
	change, err := parseID[wiki.ChangeID](row.ChangeID)
	if err != nil {
		return wiki.Revision{}, err
	}
	created, err := parseTime(row.CreatedAt)
	if err != nil {
		return wiki.Revision{}, err
	}
	aliases, err := decodeList(row.Aliases)
	if err != nil {
		return wiki.Revision{}, err
	}
	tags, err := decodeList(row.Tags)
	return wiki.Revision{
		Page: page, Number: int(row.Number), Change: change, CreatedAt: created,
		Content: wiki.Content{Title: row.Title, Summary: row.Summary, Aliases: aliases, Body: row.Body, Properties: raw(row.Properties), Tags: tags},
	}, err
}

func (s queries) ListHistory(ctx context.Context, w wiki.WikiID, page wiki.PageID, before, limit int) ([]wiki.RevisionInfo, error) {
	rows, err := s.q.ListHistory(ctx, gen.ListHistoryParams{WikiID: w.String(), PageID: page.String(), BeforeNumber: int64(before), RowLimit: int64(limit)})
	if err != nil {
		return nil, err
	}
	return convert(rows, func(row gen.ListHistoryRow) (wiki.RevisionInfo, error) {
		change, err := parseID[wiki.ChangeID](row.ChangeID)
		if err != nil {
			return wiki.RevisionInfo{}, err
		}
		created, err := parseTime(row.CreatedAt)
		return wiki.RevisionInfo{Number: int(row.Number), Change: change, Actor: row.Actor, Agent: row.Agent, Reason: row.Reason, CreatedAt: created}, err
	})
}

func (s queries) InsertRevisionCitations(ctx context.Context, w wiki.WikiID, page wiki.PageID, number int, citations []wiki.Citation) error {
	if len(citations) == 0 {
		return nil
	}
	data, err := json.Marshal(citations)
	if err != nil {
		return err
	}
	return s.q.InsertRevisionCitations(ctx, gen.InsertRevisionCitationsParams{
		WikiID: w.String(), PageID: page.String(), Number: int64(number), Citations: string(data),
	})
}

func (s queries) ListRevisionCitations(ctx context.Context, w wiki.WikiID, page wiki.PageID, number int) ([]wiki.Citation, error) {
	rows, err := s.q.ListRevisionCitations(ctx, gen.ListRevisionCitationsParams{WikiID: w.String(), PageID: page.String(), Number: int64(number)})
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
		WikiID: w.String(), SourceKey: source.Key, Title: source.Title, Uri: source.URI, ExternalRef: source.ExternalRef,
		Version: source.Version, Metadata: optional(source.Metadata), ChangeID: change.String(),
	})
	if err != nil {
		return wiki.Source{}, err
	}
	return toSource(row)
}

func (s queries) ListRegisteredKeys(ctx context.Context, w wiki.WikiID, keys []string) ([]string, error) {
	return s.q.ListRegisteredKeys(ctx, gen.ListRegisteredKeysParams{WikiID: w.String(), Keys: keys})
}

func (s queries) ListSourcesByKey(ctx context.Context, w wiki.WikiID, keys []string) ([]wiki.Source, error) {
	rows, err := s.q.ListSourcesByKey(ctx, gen.ListSourcesByKeyParams{WikiID: w.String(), Keys: keys})
	if err != nil {
		return nil, err
	}
	return convert(rows, toSource)
}

func (s queries) ListPassagesByKey(ctx context.Context, w wiki.WikiID, keys []string) ([]wiki.PassageRecord, error) {
	rows, err := s.q.ListPassagesByKey(ctx, gen.ListPassagesByKeyParams{WikiID: w.String(), Keys: keys})
	if err != nil {
		return nil, err
	}
	return convert(rows, toPassage)
}

func (s queries) GetSource(ctx context.Context, w wiki.WikiID, key string) (wiki.Source, error) {
	row, err := s.q.GetSource(ctx, gen.GetSourceParams{WikiID: w.String(), SourceKey: key})
	if err != nil {
		return wiki.Source{}, missing(err, "source %q", key)
	}
	return toSource(row)
}

func (s queries) ListSources(ctx context.Context, w wiki.WikiID, afterKey string, limit int) ([]wiki.Source, error) {
	rows, err := s.q.ListSources(ctx, gen.ListSourcesParams{WikiID: w.String(), AfterKey: afterKey, RowLimit: int64(limit)})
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
	args := gen.InsertPassageKeysParams{WikiID: w.String(), ChangeID: change.String(), Records: string(data)}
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
	// sqlc's SQLite grammar cannot parse UPDATE FROM.
	const stmt = `UPDATE passages SET
		locator = json_extract(j.value, '$.locator'), quote = coalesce(json_extract(j.value, '$.quote'), ''),
		prefix = coalesce(json_extract(j.value, '$.prefix'), ''), suffix = coalesce(json_extract(j.value, '$.suffix'), ''),
		external_ref = coalesce(json_extract(j.value, '$.external_ref'), ''), version = coalesce(json_extract(j.value, '$.version'), ''),
		uri = coalesce(json_extract(j.value, '$.uri'), ''), updated_change_id = ?
		FROM json_each(?) j
		WHERE passages.wiki_id = ? AND passages.passage_key = json_extract(j.value, '$.key')`
	result, err := s.db.ExecContext(ctx, stmt, change.String(), string(data), w.String())
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err == nil && rows != int64(len(passages)) {
		return &wiki.Error{Code: wiki.CodeNotFound, Message: "a passage to update was not found"}
	}
	return err
}

func (s queries) GetPassage(ctx context.Context, w wiki.WikiID, key string) (wiki.PassageRecord, error) {
	row, err := s.q.GetPassage(ctx, gen.GetPassageParams{WikiID: w.String(), PassageKey: key})
	if err != nil {
		return wiki.PassageRecord{}, missing(err, "passage %q", key)
	}
	return toPassage(row)
}

func (s queries) ListPassages(ctx context.Context, w wiki.WikiID, source, afterKey string, limit int) ([]wiki.PassageRecord, error) {
	rows, err := s.q.ListPassages(ctx, gen.ListPassagesParams{WikiID: w.String(), DocumentKey: source, AfterKey: afterKey, RowLimit: int64(limit)})
	if err != nil {
		return nil, err
	}
	return convert(rows, toPassage)
}

// Relations

func toRelation(row gen.Relation) (wiki.Relation, error) {
	relation := wiki.Relation{
		Type: row.Type, Properties: raw(row.Properties), ValidFrom: date(row.ValidFrom), ValidTo: date(row.ValidTo), Note: row.Note,
	}
	var err error
	if relation.ID, err = parseID[wiki.RelationID](row.ID); err != nil {
		return wiki.Relation{}, err
	}
	if relation.From, err = parseID[wiki.PageID](row.FromPageID); err != nil {
		return wiki.Relation{}, err
	}
	if relation.To, err = parseID[wiki.PageID](row.ToPageID); err != nil {
		return wiki.Relation{}, err
	}
	if relation.Created, err = parseID[wiki.ChangeID](row.CreatedChangeID); err != nil {
		return wiki.Relation{}, err
	}
	if row.EndedChangeID != nil && row.EndReason != nil {
		change, err := parseID[wiki.ChangeID](*row.EndedChangeID)
		if err != nil {
			return wiki.Relation{}, err
		}
		relation.End = &wiki.RelationEnd{Change: change, Reason: wiki.EndReason(*row.EndReason)}
	}
	return relation, nil
}

func (s queries) InsertRelation(ctx context.Context, w wiki.WikiID, relation wiki.Relation) error {
	return s.q.InsertRelation(ctx, gen.InsertRelationParams{
		ID: relation.ID.String(), WikiID: w.String(), Type: relation.Type, FromPageID: relation.From.String(), ToPageID: relation.To.String(),
		Properties: optional(relation.Properties), ValidFrom: optionalDate(relation.ValidFrom), ValidTo: optionalDate(relation.ValidTo),
		Note: relation.Note, CreatedChangeID: relation.Created.String(),
	})
}

func (s queries) GetRelation(ctx context.Context, w wiki.WikiID, id wiki.RelationID) (wiki.Relation, error) {
	row, err := s.q.GetRelation(ctx, gen.GetRelationParams{WikiID: w.String(), ID: id.String()})
	if err != nil {
		return wiki.Relation{}, missing(err, "relation %s", id)
	}
	return toRelation(row)
}

func (s queries) EndRelation(ctx context.Context, w wiki.WikiID, id wiki.RelationID, change wiki.ChangeID, reason wiki.EndReason, validTo wiki.Date) (bool, error) {
	rows, err := s.q.EndRelation(ctx, gen.EndRelationParams{
		WikiID: w.String(), ID: id.String(), EndedChangeID: change.String(), EndReason: string(reason), ValidTo: optionalDate(validTo),
	})
	return rows == 1, err
}

func (s queries) ListRelations(ctx context.Context, w wiki.WikiID, filter wiki.RelationFilter, after wiki.RelationID, limit int) ([]wiki.Relation, error) {
	page := ""
	if !filter.Page.IsZero() {
		page = filter.Page.String()
	}
	rows, err := s.q.ListRelations(ctx, gen.ListRelationsParams{
		WikiID: w.String(), AfterID: after.String(), PageID: page, Type: filter.Type,
		IncludeEnded: flag(filter.IncludeEnded), AsOf: string(filter.AsOf), Uncited: flag(filter.Uncited), RowLimit: int64(limit),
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
		WikiID: w.String(), RelationID: relation.String(), Citations: string(data),
	})
}

func (s queries) ListRelationCitations(ctx context.Context, w wiki.WikiID, relations []wiki.RelationID) (map[wiki.RelationID][]wiki.Citation, error) {
	ids := make([]string, len(relations))
	for i, id := range relations {
		ids[i] = id.String()
	}
	rows, err := s.q.ListRelationCitations(ctx, gen.ListRelationCitationsParams{WikiID: w.String(), RelationIds: ids})
	if err != nil {
		return nil, err
	}
	cited := map[wiki.RelationID][]wiki.Citation{}
	for _, row := range rows {
		id, err := parseID[wiki.RelationID](row.RelationID)
		if err != nil {
			return nil, err
		}
		cited[id] = append(cited[id], wiki.Citation{Source: row.SourceKey, Locator: row.Locator})
	}
	return cited, nil
}

// Reading a wiki as a whole

func (s queries) ListPagesByID(ctx context.Context, w wiki.WikiID, ids []wiki.PageID) (map[wiki.PageID]wiki.PageSummary, error) {
	wanted := make([]string, len(ids))
	for i, id := range ids {
		wanted[i] = id.String()
	}
	rows, err := s.q.ListPagesByID(ctx, gen.ListPagesByIDParams{WikiID: w.String(), PageIds: wanted})
	if err != nil {
		return nil, err
	}
	pages := make(map[wiki.PageID]wiki.PageSummary, len(rows))
	for _, row := range rows {
		id, err := parseID[wiki.PageID](row.ID)
		if err != nil {
			return nil, err
		}
		pages[id] = wiki.PageSummary{
			Slug: row.Slug, Kind: row.Kind, Title: row.Title, Summary: row.Summary,
			Revision: int(row.CurrentRevision), Archived: row.ArchivedAt != nil,
		}
	}
	return pages, nil
}

func (s queries) CountBacklinks(ctx context.Context, w wiki.WikiID, target wiki.PageID) (int, error) {
	count, err := s.q.CountBacklinks(ctx, gen.CountBacklinksParams{WikiID: w.String(), PageID: target.String()})
	return int(count), err
}

func (s queries) ListWantedPages(ctx context.Context, w wiki.WikiID, afterSlug string, limit int) ([]wiki.WantedPage, error) {
	rows, err := s.q.ListWantedPages(ctx, gen.ListWantedPagesParams{WikiID: w.String(), AfterSlug: afterSlug, RowLimit: int64(limit)})
	if err != nil {
		return nil, err
	}
	return convert(rows, func(row gen.ListWantedPagesRow) (wiki.WantedPage, error) {
		return wiki.WantedPage{Slug: row.TargetSlug, LinkedFrom: int(row.LinkedFrom), Example: row.Example}, nil
	})
}

func (s queries) ListOrphans(ctx context.Context, w wiki.WikiID, afterSlug string, limit int) ([]wiki.PageSummary, error) {
	rows, err := s.q.ListOrphans(ctx, gen.ListOrphansParams{WikiID: w.String(), AfterSlug: afterSlug, RowLimit: int64(limit)})
	if err != nil {
		return nil, err
	}
	return convert(rows, func(row gen.ListOrphansRow) (wiki.PageSummary, error) { return toSummary(gen.ListPagesRow(row)) })
}

func (s queries) Stats(ctx context.Context, w wiki.WikiID) (wiki.Stats, error) {
	id := w.String()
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
		query func(context.Context, string) (int64, error)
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
