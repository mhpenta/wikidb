package engine

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mhpenta/wikidb/wiki"
)

const (
	// DefaultListLimit is how many items a list returns when no limit is given.
	DefaultListLimit = 50
	// MaxListLimit is the most items one call may return.
	MaxListLimit = 500
)

// New builds the full store on top of an engine's operations.
func New(backend Backend) wiki.SchemaStore {
	return &database{backend: backend, now: func() time.Time {
		// Postgres keeps microseconds, so nothing finer is ever stored.
		return time.Now().UTC().Truncate(time.Microsecond)
	}}
}

type database struct {
	backend Backend
	now     func() time.Time
}

func (d *database) InWiki(id wiki.WikiID) wiki.WikiStore { return &wikiStore{db: d, id: id} }

func (d *database) Migrate(ctx context.Context) error     { return d.backend.Migrate(ctx) }
func (d *database) CheckSchema(ctx context.Context) error { return d.backend.CheckSchema(ctx) }
func (d *database) Close() error                          { return d.backend.Close() }

func (d *database) CreateWiki(ctx context.Context, slug, name string) (wiki.Wiki, error) {
	if slug == "" || name == "" {
		return wiki.Wiki{}, invalid("a wiki needs a slug and a name")
	}
	if !validText(slug) || !validText(name) {
		return wiki.Wiki{}, invalid("a wiki's slug and name must be valid text")
	}
	id, err := wiki.NewID[wiki.WikiID]()
	if err != nil {
		return wiki.Wiki{}, err
	}
	created := wiki.Wiki{ID: id, Slug: slug, Name: name, CreatedAt: d.now()}
	err = d.backend.WithTx(ctx, func(q Queries) error {
		_, err := q.GetWikiBySlug(ctx, slug)
		if err == nil {
			return &wiki.Error{Code: wiki.CodeAlreadyExists, Message: fmt.Sprintf("wiki %q already exists", slug)}
		}
		if !notFound(err) {
			return err
		}
		return q.CreateWiki(ctx, created)
	})
	if err != nil {
		return wiki.Wiki{}, err
	}
	return created, nil
}

func (d *database) Wiki(ctx context.Context, id wiki.WikiID) (wiki.Wiki, error) {
	return d.backend.GetWiki(ctx, id)
}

func (d *database) WikiBySlug(ctx context.Context, slug string) (wiki.Wiki, error) {
	return d.backend.GetWikiBySlug(ctx, slug)
}

func (d *database) ListWikis(ctx context.Context, list wiki.ListRequest) (wiki.List[wiki.Wiki], error) {
	limit, after, err := page[string](list)
	if err != nil {
		return wiki.List[wiki.Wiki]{}, err
	}
	rows, err := d.backend.ListWikis(ctx, after, limit+1)
	if err != nil {
		return wiki.List[wiki.Wiki]{}, err
	}
	return paginate(rows, limit, func(w wiki.Wiki) string { return w.Slug })
}

type wikiStore struct {
	db *database
	id wiki.WikiID
}

func (s *wikiStore) q() Queries { return s.db.backend }

func invalid(format string, args ...any) error {
	return &wiki.Error{Code: wiki.CodeValidationFailed, Message: fmt.Sprintf(format, args...)}
}

func notFound(err error) bool { return wiki.HasCode(err, wiki.CodeNotFound) }

// page reads a list request: its limit, and the position its cursor holds. With
// no cursor the position is the zero value, which every list starts from.
func page[T any](list wiki.ListRequest) (limit int, after T, err error) {
	switch {
	case list.Limit < 0:
		return 0, after, invalid("limit cannot be negative")
	case list.Limit > MaxListLimit:
		return 0, after, &wiki.Error{Code: wiki.CodeLimitExceeded, Message: fmt.Sprintf("limit is at most %d", MaxListLimit)}
	case list.Limit == 0:
		limit = DefaultListLimit
	default:
		limit = list.Limit
	}
	if list.Cursor == "" {
		return limit, after, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(list.Cursor)
	if err != nil {
		return 0, after, invalid("cursor is not valid")
	}
	if err := json.Unmarshal(raw, &after); err != nil {
		return 0, after, invalid("cursor is not valid")
	}
	if text, ok := any(after).(string); ok && !validText(text) {
		return 0, after, invalid("cursor is not valid")
	}
	return limit, after, nil
}

func validText(s string) bool { return utf8.ValidString(s) && !strings.ContainsRune(s, 0) }

func cursor(position any) (string, error) {
	encoded, err := json.Marshal(position)
	if err != nil {
		return "", fmt.Errorf("encode cursor: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(encoded), nil
}

// paginate takes rows fetched with one extra, which shows whether more remain.
// The cursor holds the position of the last row returned.
func paginate[T, K any](rows []T, limit int, position func(T) K) (wiki.List[T], error) {
	if rows == nil {
		rows = []T{}
	}
	if len(rows) <= limit {
		return wiki.List[T]{Items: rows}, nil
	}
	rows = rows[:limit]
	next, err := cursor(position(rows[limit-1]))
	if err != nil {
		return wiki.List[T]{}, err
	}
	return wiki.List[T]{Items: rows, NextCursor: next}, nil
}

func (s *wikiStore) Page(ctx context.Context, id wiki.PageID) (wiki.Page, error) {
	return s.withExternalIDs(ctx)(s.q().GetPage(ctx, s.id, id))
}

func (s *wikiStore) PageBySlug(ctx context.Context, slug string) (wiki.Page, error) {
	found, err := s.q().GetPageBySlug(ctx, s.id, slug)
	if notFound(err) {
		found, err = s.q().GetPageByRedirect(ctx, s.id, slug)
	}
	return s.withExternalIDs(ctx)(found, err)
}

func (s *wikiStore) PageByExternalID(ctx context.Context, id wiki.ExternalID) (wiki.Page, error) {
	return s.withExternalIDs(ctx)(s.q().GetPageByExternalID(ctx, s.id, id))
}

func (s *wikiStore) withExternalIDs(ctx context.Context) func(wiki.Page, error) (wiki.Page, error) {
	return func(found wiki.Page, err error) (wiki.Page, error) {
		if err != nil {
			return wiki.Page{}, err
		}
		found.ExternalIDs, err = s.q().ListExternalIDs(ctx, s.id, found.ID)
		if err != nil {
			return wiki.Page{}, err
		}
		return found, nil
	}
}

func (s *wikiStore) PagesByName(ctx context.Context, name string) ([]wiki.PageSummary, error) {
	normalized := wiki.NormalizeName(name)
	if normalized == "" {
		return []wiki.PageSummary{}, nil
	}
	rows, err := s.q().ListPagesByName(ctx, s.id, normalized)
	if rows == nil {
		rows = []wiki.PageSummary{}
	}
	return rows, err
}

func (s *wikiStore) ListPages(ctx context.Context, filter wiki.PageFilter, list wiki.ListRequest) (wiki.List[wiki.PageSummary], error) {
	limit, after, err := page[string](list)
	if err != nil {
		return wiki.List[wiki.PageSummary]{}, err
	}
	rows, err := s.q().ListPages(ctx, s.id, filter, after, limit+1)
	if err != nil {
		return wiki.List[wiki.PageSummary]{}, err
	}
	return paginate(rows, limit, func(p wiki.PageSummary) string { return p.Slug })
}

func (s *wikiStore) PageSummaries(ctx context.Context, ids []wiki.PageID) (map[wiki.PageID]wiki.PageSummary, error) {
	if len(ids) == 0 {
		return map[wiki.PageID]wiki.PageSummary{}, nil
	}
	return s.q().ListPagesByID(ctx, s.id, ids)
}

func (s *wikiStore) CountBacklinks(ctx context.Context, id wiki.PageID) (int, error) {
	return s.q().CountBacklinks(ctx, s.id, id)
}

func (s *wikiStore) WantedPages(ctx context.Context, list wiki.ListRequest) (wiki.List[wiki.WantedPage], error) {
	limit, after, err := page[string](list)
	if err != nil {
		return wiki.List[wiki.WantedPage]{}, err
	}
	rows, err := s.q().ListWantedPages(ctx, s.id, after, limit+1)
	if err != nil {
		return wiki.List[wiki.WantedPage]{}, err
	}
	return paginate(rows, limit, func(wanted wiki.WantedPage) string { return wanted.Slug })
}

func (s *wikiStore) Orphans(ctx context.Context, list wiki.ListRequest) (wiki.List[wiki.PageSummary], error) {
	limit, after, err := page[string](list)
	if err != nil {
		return wiki.List[wiki.PageSummary]{}, err
	}
	rows, err := s.q().ListOrphans(ctx, s.id, after, limit+1)
	if err != nil {
		return wiki.List[wiki.PageSummary]{}, err
	}
	return paginate(rows, limit, func(p wiki.PageSummary) string { return p.Slug })
}

func (s *wikiStore) Stats(ctx context.Context) (wiki.Stats, error) {
	stats, err := s.q().Stats(ctx, s.id)
	if stats.Pages == nil {
		stats.Pages = map[string]int{}
	}
	return stats, err
}

// Search pages by offset, because rank gives no stable position to resume from.
func (s *wikiStore) Search(ctx context.Context, query string, filter wiki.PageFilter, list wiki.ListRequest) (wiki.List[wiki.SearchHit], error) {
	limit, offset, err := page[int](list)
	if err != nil {
		return wiki.List[wiki.SearchHit]{}, err
	}
	if offset < 0 {
		return wiki.List[wiki.SearchHit]{}, invalid("cursor is not valid")
	}
	rows, err := s.q().SearchPages(ctx, s.id, query, filter, limit+1, offset)
	if err != nil {
		return wiki.List[wiki.SearchHit]{}, err
	}
	return paginate(rows, limit, func(wiki.SearchHit) int { return offset + limit })
}

func (s *wikiStore) Revision(ctx context.Context, id wiki.PageID, number int) (wiki.Revision, error) {
	return s.q().GetRevision(ctx, s.id, id, number)
}

func (s *wikiStore) History(ctx context.Context, id wiki.PageID, list wiki.ListRequest) (wiki.List[wiki.RevisionInfo], error) {
	limit, before, err := page[int](list)
	if err != nil {
		return wiki.List[wiki.RevisionInfo]{}, err
	}
	if list.Cursor == "" {
		before = math.MaxInt32
	}
	rows, err := s.q().ListHistory(ctx, s.id, id, before, limit+1)
	if err != nil {
		return wiki.List[wiki.RevisionInfo]{}, err
	}
	return paginate(rows, limit, func(r wiki.RevisionInfo) int { return r.Number })
}

func (s *wikiStore) Citations(ctx context.Context, id wiki.PageID, number int) ([]wiki.Citation, error) {
	rows, err := s.q().ListRevisionCitations(ctx, s.id, id, number)
	if rows == nil {
		rows = []wiki.Citation{}
	}
	return rows, err
}

func (s *wikiStore) Links(ctx context.Context, id wiki.PageID) ([]wiki.Link, error) {
	rows, err := s.q().ListLinks(ctx, s.id, id)
	if rows == nil {
		rows = []wiki.Link{}
	}
	return rows, err
}

func (s *wikiStore) Backlinks(ctx context.Context, id wiki.PageID, list wiki.ListRequest) (wiki.List[wiki.PageSummary], error) {
	limit, after, err := page[string](list)
	if err != nil {
		return wiki.List[wiki.PageSummary]{}, err
	}
	rows, err := s.q().ListBacklinks(ctx, s.id, id, after, limit+1)
	if err != nil {
		return wiki.List[wiki.PageSummary]{}, err
	}
	return paginate(rows, limit, func(p wiki.PageSummary) string { return p.Slug })
}

func (s *wikiStore) Relation(ctx context.Context, id wiki.RelationID) (wiki.Relation, error) {
	relation, err := s.q().GetRelation(ctx, s.id, id)
	if err != nil {
		return wiki.Relation{}, err
	}
	cited, err := s.q().ListRelationCitations(ctx, s.id, []wiki.RelationID{id})
	if err != nil {
		return wiki.Relation{}, err
	}
	relation.Citations = cited[id]
	return relation, nil
}

func (s *wikiStore) Relations(ctx context.Context, filter wiki.RelationFilter, list wiki.ListRequest) (wiki.List[wiki.Relation], error) {
	limit, after, err := page[wiki.RelationID](list)
	if err != nil {
		return wiki.List[wiki.Relation]{}, err
	}
	if err := filter.AsOf.Validate(); err != nil {
		return wiki.List[wiki.Relation]{}, err
	}
	rows, err := s.q().ListRelations(ctx, s.id, filter, after, limit+1)
	if err != nil {
		return wiki.List[wiki.Relation]{}, err
	}
	listed, err := paginate(rows, limit, func(r wiki.Relation) wiki.RelationID { return r.ID })
	if err != nil || len(listed.Items) == 0 {
		return listed, err
	}
	ids := make([]wiki.RelationID, len(listed.Items))
	for i, relation := range listed.Items {
		ids[i] = relation.ID
	}
	cited, err := s.q().ListRelationCitations(ctx, s.id, ids)
	if err != nil {
		return wiki.List[wiki.Relation]{}, err
	}
	for i := range listed.Items {
		listed.Items[i].Citations = cited[listed.Items[i].ID]
	}
	return listed, nil
}

func (s *wikiStore) Source(ctx context.Context, key string) (wiki.Source, error) {
	return s.q().GetSource(ctx, s.id, key)
}

func (s *wikiStore) ListSources(ctx context.Context, list wiki.ListRequest) (wiki.List[wiki.Source], error) {
	limit, after, err := page[string](list)
	if err != nil {
		return wiki.List[wiki.Source]{}, err
	}
	rows, err := s.q().ListSources(ctx, s.id, after, limit+1)
	if err != nil {
		return wiki.List[wiki.Source]{}, err
	}
	return paginate(rows, limit, func(source wiki.Source) string { return source.Key })
}

func (s *wikiStore) Passage(ctx context.Context, key string) (wiki.PassageRecord, error) {
	return s.q().GetPassage(ctx, s.id, key)
}

func (s *wikiStore) Passages(ctx context.Context, source string, list wiki.ListRequest) (wiki.List[wiki.PassageRecord], error) {
	limit, after, err := page[string](list)
	if err != nil {
		return wiki.List[wiki.PassageRecord]{}, err
	}
	rows, err := s.q().ListPassages(ctx, s.id, source, after, limit+1)
	if err != nil {
		return wiki.List[wiki.PassageRecord]{}, err
	}
	return paginate(rows, limit, func(passage wiki.PassageRecord) string { return passage.Key })
}

func (s *wikiStore) PutPageKind(ctx context.Context, kind wiki.PageKind) error {
	if kind.Name == "" {
		return invalid("a page kind needs a name")
	}
	return s.db.backend.WithTx(ctx, func(q Queries) error {
		if err := q.BumpVocabulary(ctx, s.id); err != nil {
			return err
		}
		return q.PutPageKind(ctx, s.id, kind)
	})
}

func (s *wikiStore) PageKinds(ctx context.Context) ([]wiki.PageKind, error) {
	rows, err := s.q().ListPageKinds(ctx, s.id)
	if rows == nil {
		rows = []wiki.PageKind{}
	}
	return rows, err
}

func (s *wikiStore) PutRelationType(ctx context.Context, relationType wiki.RelationType) error {
	if relationType.Name == "" {
		return invalid("a relation type needs a name")
	}
	return s.db.backend.WithTx(ctx, func(q Queries) error {
		if err := q.BumpVocabulary(ctx, s.id); err != nil {
			return err
		}
		return q.PutRelationType(ctx, s.id, relationType)
	})
}

func (s *wikiStore) RelationTypes(ctx context.Context) ([]wiki.RelationType, error) {
	rows, err := s.q().ListRelationTypes(ctx, s.id)
	if rows == nil {
		rows = []wiki.RelationType{}
	}
	return rows, err
}

func (s *wikiStore) Changes(ctx context.Context, after int64, limit int) ([]wiki.ChangeRecord, error) {
	limit, _, err := page[int](wiki.ListRequest{Limit: limit})
	if err != nil {
		return nil, err
	}
	rows, err := s.q().ListChanges(ctx, s.id, after, limit)
	if err != nil {
		return nil, err
	}
	records := make([]wiki.ChangeRecord, len(rows))
	for i, row := range rows {
		record := wiki.ChangeRecord{Actor: row.Actor, Agent: row.Agent, Reason: row.Reason, CreatedAt: row.CreatedAt}
		if err := json.Unmarshal(row.Result, &record.ChangeResult); err != nil {
			return nil, fmt.Errorf("read change %s: %w", row.ID, err)
		}
		records[i] = record
	}
	return records, nil
}
