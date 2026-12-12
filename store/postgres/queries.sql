-- Wikis

-- name: CreateWiki :exec
INSERT INTO wikis (id, slug, name, created_at) VALUES (sqlc.arg(id), sqlc.arg(slug), sqlc.arg(name), sqlc.arg(created_at));

-- name: GetWiki :one
SELECT * FROM wikis WHERE id = sqlc.arg(id);

-- name: GetWikiBySlug :one
SELECT * FROM wikis WHERE slug = sqlc.arg(slug);

-- name: ListWikis :many
SELECT * FROM wikis WHERE slug > sqlc.arg(after_slug) ORDER BY slug LIMIT sqlc.arg(row_limit);

-- Changes

-- NextSeq must be a change's first statement. It locks the wiki's row, so the
-- wiki's changes commit in sequence order.
-- name: NextSeq :one
UPDATE wikis SET last_seq = last_seq + 1 WHERE id = sqlc.arg(id) RETURNING last_seq;

-- name: InsertChange :exec
INSERT INTO changes (id, wiki_id, seq, actor, agent, reason, idempotency_key, fingerprint, result, created_at)
VALUES (sqlc.arg(id), sqlc.arg(wiki_id), sqlc.arg(seq), sqlc.arg(actor), sqlc.arg(agent), sqlc.arg(reason), sqlc.narg(idempotency_key), sqlc.arg(fingerprint), sqlc.arg(result), sqlc.arg(created_at));

-- name: GetChangeByKey :one
SELECT * FROM changes WHERE wiki_id = sqlc.arg(wiki_id) AND idempotency_key = sqlc.arg(idempotency_key)::text;

-- name: ListChanges :many
SELECT * FROM changes WHERE wiki_id = sqlc.arg(wiki_id) AND seq > sqlc.arg(after_seq) ORDER BY seq LIMIT sqlc.arg(row_limit);

-- Vocabulary

-- Lock the same wiki row as NextSeq before changing any definition.
-- name: BumpVocabulary :exec
UPDATE wikis SET vocabulary_version = vocabulary_version + 1 WHERE id = sqlc.arg(id);

-- name: PutPageKind :exec
INSERT INTO page_kinds (wiki_id, name, description, properties_schema)
VALUES (sqlc.arg(wiki_id), sqlc.arg(name), sqlc.arg(description), sqlc.narg(properties_schema))
ON CONFLICT (wiki_id, name) DO UPDATE SET description = EXCLUDED.description, properties_schema = EXCLUDED.properties_schema;

-- name: ListPageKinds :many
SELECT * FROM page_kinds WHERE wiki_id = sqlc.arg(wiki_id) ORDER BY name;

-- name: PutRelationType :exec
INSERT INTO relation_types (wiki_id, name, description, inverse_label, is_symmetric, from_kinds, to_kinds, properties_schema)
VALUES (sqlc.arg(wiki_id), sqlc.arg(name), sqlc.arg(description), sqlc.arg(inverse_label), sqlc.arg(is_symmetric), sqlc.arg(from_kinds), sqlc.arg(to_kinds), sqlc.narg(properties_schema))
ON CONFLICT (wiki_id, name) DO UPDATE SET description = EXCLUDED.description, inverse_label = EXCLUDED.inverse_label,
    is_symmetric = EXCLUDED.is_symmetric, from_kinds = EXCLUDED.from_kinds, to_kinds = EXCLUDED.to_kinds, properties_schema = EXCLUDED.properties_schema;

-- name: ListRelationTypes :many
SELECT * FROM relation_types WHERE wiki_id = sqlc.arg(wiki_id) ORDER BY name;

-- Pages

-- name: InsertPage :exec
INSERT INTO pages (id, wiki_id, slug, kind, current_revision, created_at)
VALUES (sqlc.arg(id), sqlc.arg(wiki_id), sqlc.arg(slug), sqlc.arg(kind), sqlc.arg(current_revision), sqlc.arg(created_at));

-- name: GetPage :one
SELECT * FROM pages WHERE wiki_id = sqlc.arg(wiki_id) AND id = sqlc.arg(id);

-- name: GetPageBySlug :one
SELECT * FROM pages WHERE wiki_id = sqlc.arg(wiki_id) AND slug = sqlc.arg(slug);

-- name: GetPageByRedirect :one
SELECT p.* FROM page_redirects d
JOIN pages p ON p.wiki_id = d.wiki_id AND p.id = d.page_id
WHERE d.wiki_id = sqlc.arg(wiki_id) AND d.slug = sqlc.arg(slug);

-- name: GetPageByExternalID :one
SELECT p.* FROM page_external_ids e
JOIN pages p ON p.wiki_id = e.wiki_id AND p.id = e.page_id
WHERE e.wiki_id = sqlc.arg(wiki_id) AND e.scheme = sqlc.arg(scheme) AND e.value = sqlc.arg(value);

-- AdvancePage makes a new revision current, but only if the page is still at the
-- revision the edit was based on. No row changed means a conflict.
-- name: AdvancePage :execrows
UPDATE pages SET current_revision = sqlc.arg(new_revision)
WHERE wiki_id = sqlc.arg(wiki_id) AND id = sqlc.arg(id) AND current_revision = sqlc.arg(expected_revision);

-- name: SetPageSlug :exec
UPDATE pages SET slug = sqlc.arg(slug) WHERE wiki_id = sqlc.arg(wiki_id) AND id = sqlc.arg(id);

-- name: SetPageArchived :exec
UPDATE pages SET archived_at = sqlc.narg(archived_at) WHERE wiki_id = sqlc.arg(wiki_id) AND id = sqlc.arg(id);

-- name: PutRedirect :exec
INSERT INTO page_redirects (wiki_id, slug, page_id) VALUES (sqlc.arg(wiki_id), sqlc.arg(slug), sqlc.arg(page_id))
ON CONFLICT (wiki_id, slug) DO UPDATE SET page_id = EXCLUDED.page_id;

-- DeleteRedirect removes a redirect after installing the new owner.
-- name: DeleteRedirect :exec
DELETE FROM page_redirects WHERE wiki_id = sqlc.arg(wiki_id) AND slug = sqlc.arg(slug);

-- name: InsertExternalID :exec
INSERT INTO page_external_ids (wiki_id, scheme, value, page_id) VALUES (sqlc.arg(wiki_id), sqlc.arg(scheme), sqlc.arg(value), sqlc.arg(page_id));

-- name: ListExternalIDs :many
SELECT scheme, value FROM page_external_ids WHERE wiki_id = sqlc.arg(wiki_id) AND page_id = sqlc.arg(page_id) ORDER BY scheme, value;

-- An empty kind, tag or prefix matches every page.
-- name: ListPages :many
SELECT p.slug, p.kind, r.title, r.summary, p.current_revision, p.archived_at
FROM pages p
JOIN revisions r ON r.wiki_id = p.wiki_id AND r.page_id = p.id AND r.number = p.current_revision
WHERE p.wiki_id = sqlc.arg(wiki_id)
  AND p.slug > sqlc.arg(after_slug)
  AND (sqlc.arg(kind)::text = '' OR p.kind = sqlc.arg(kind))
  AND starts_with(p.slug, sqlc.arg(prefix)::text)
  AND (sqlc.arg(tag)::text = '' OR EXISTS (
        SELECT 1 FROM page_tags t WHERE t.wiki_id = p.wiki_id AND t.page_id = p.id AND t.tag = sqlc.arg(tag)))
  AND (sqlc.arg(include_archived)::boolean OR p.archived_at IS NULL)
ORDER BY p.slug
LIMIT sqlc.arg(row_limit);

-- name: ListPagesByName :many
SELECT DISTINCT p.slug, p.kind, r.title, r.summary, p.current_revision, p.archived_at
FROM page_names n
JOIN pages p ON p.wiki_id = n.wiki_id AND p.id = n.page_id
JOIN revisions r ON r.wiki_id = p.wiki_id AND r.page_id = p.id AND r.number = p.current_revision
WHERE n.wiki_id = sqlc.arg(wiki_id) AND n.normalized = sqlc.arg(normalized)
ORDER BY p.slug;

-- Derived data for a page's current revision

-- name: DeletePageNames :exec
DELETE FROM page_names WHERE wiki_id = sqlc.arg(wiki_id) AND page_id = sqlc.arg(page_id);

-- name: InsertPageName :exec
INSERT INTO page_names (wiki_id, page_id, normalized, name) VALUES (sqlc.arg(wiki_id), sqlc.arg(page_id), sqlc.arg(normalized), sqlc.arg(name))
ON CONFLICT DO NOTHING;

-- name: DeletePageTags :exec
DELETE FROM page_tags WHERE wiki_id = sqlc.arg(wiki_id) AND page_id = sqlc.arg(page_id);

-- name: InsertPageTag :exec
INSERT INTO page_tags (wiki_id, tag, page_id) VALUES (sqlc.arg(wiki_id), sqlc.arg(tag), sqlc.arg(page_id))
ON CONFLICT DO NOTHING;

-- name: DeleteLinks :exec
DELETE FROM links WHERE wiki_id = sqlc.arg(wiki_id) AND from_page_id = sqlc.arg(from_page_id);

-- InsertLink points the link at the page with the target slug, or at the page a
-- redirect from that slug leads to. With neither, the target is a wanted page.
-- name: InsertLink :exec
INSERT INTO links (wiki_id, from_page_id, target_slug, to_page_id)
VALUES (sqlc.arg(wiki_id), sqlc.arg(from_page_id), sqlc.arg(target_slug), COALESCE(
    (SELECT p.id FROM pages p WHERE p.wiki_id = sqlc.arg(wiki_id) AND p.slug = sqlc.arg(target_slug)),
    (SELECT d.page_id FROM page_redirects d WHERE d.wiki_id = sqlc.arg(wiki_id) AND d.slug = sqlc.arg(target_slug))))
ON CONFLICT DO NOTHING;

-- PointLinksAt runs when a page takes a slug, by being created or moved. Links
-- already written to that slug then lead to the page.
-- name: PointLinksAt :exec
UPDATE links SET to_page_id = sqlc.arg(page_id) WHERE wiki_id = sqlc.arg(wiki_id) AND target_slug = sqlc.arg(target_slug);

-- name: ListLinks :many
SELECT * FROM links WHERE wiki_id = sqlc.arg(wiki_id) AND from_page_id = sqlc.arg(from_page_id) ORDER BY target_slug;

-- name: ListBacklinks :many
SELECT DISTINCT p.slug, p.kind, r.title, r.summary, p.current_revision, p.archived_at
FROM links l
JOIN pages p ON p.wiki_id = l.wiki_id AND p.id = l.from_page_id
JOIN revisions r ON r.wiki_id = p.wiki_id AND r.page_id = p.id AND r.number = p.current_revision
WHERE l.wiki_id = sqlc.arg(wiki_id) AND l.to_page_id = sqlc.arg(page_id)::uuid AND p.slug > sqlc.arg(after_slug)
ORDER BY p.slug
LIMIT sqlc.arg(row_limit);

-- names holds the title and aliases, and summary also holds the tags.
-- name: PutPageSearch :exec
INSERT INTO page_search (wiki_id, page_id, document)
VALUES (sqlc.arg(wiki_id), sqlc.arg(page_id),
    setweight(to_tsvector('english', sqlc.arg(names)::text), 'A')
    || setweight(to_tsvector('english', sqlc.arg(summary)::text), 'B')
    || setweight(to_tsvector('english', sqlc.arg(body)::text), 'C'))
ON CONFLICT (wiki_id, page_id) DO UPDATE SET document = EXCLUDED.document;

-- The query uses web search syntax: words, "quoted phrases", OR and -word.
-- name: SearchPages :many
SELECT p.slug, p.kind, r.title, r.summary, p.current_revision, p.archived_at,
       ts_headline('english', r.body, q.query, 'StartSel="", StopSel="", MaxWords=30, MinWords=10')::text AS snippet
FROM websearch_to_tsquery('english', sqlc.arg(query)::text) AS q(query)
JOIN page_search s ON s.document @@ q.query
JOIN pages p ON p.wiki_id = s.wiki_id AND p.id = s.page_id
JOIN revisions r ON r.wiki_id = p.wiki_id AND r.page_id = p.id AND r.number = p.current_revision
WHERE s.wiki_id = sqlc.arg(wiki_id)
  AND (sqlc.arg(kind)::text = '' OR p.kind = sqlc.arg(kind))
  AND starts_with(p.slug, sqlc.arg(prefix)::text)
  AND (sqlc.arg(tag)::text = '' OR EXISTS (
        SELECT 1 FROM page_tags t WHERE t.wiki_id = p.wiki_id AND t.page_id = p.id AND t.tag = sqlc.arg(tag)))
  AND (sqlc.arg(include_archived)::boolean OR p.archived_at IS NULL)
ORDER BY ts_rank(s.document, q.query) DESC, p.slug
LIMIT sqlc.arg(row_limit) OFFSET sqlc.arg(row_offset);

-- Revisions

-- name: InsertRevision :exec
INSERT INTO revisions (wiki_id, page_id, number, change_id, title, summary, aliases, body, properties, tags, created_at)
VALUES (sqlc.arg(wiki_id), sqlc.arg(page_id), sqlc.arg(number), sqlc.arg(change_id), sqlc.arg(title), sqlc.arg(summary), sqlc.arg(aliases), sqlc.arg(body), sqlc.narg(properties), sqlc.arg(tags), sqlc.arg(created_at));

-- name: GetRevision :one
SELECT * FROM revisions WHERE wiki_id = sqlc.arg(wiki_id) AND page_id = sqlc.arg(page_id) AND number = sqlc.arg(number);

-- ListHistory is newest first. Pass a number above the newest to start.
-- name: ListHistory :many
SELECT r.number, r.change_id, c.actor, c.agent, c.reason, r.created_at
FROM revisions r
JOIN changes c ON c.wiki_id = r.wiki_id AND c.id = r.change_id
WHERE r.wiki_id = sqlc.arg(wiki_id) AND r.page_id = sqlc.arg(page_id) AND r.number < sqlc.arg(before_number)
ORDER BY r.number DESC
LIMIT sqlc.arg(row_limit);

-- name: InsertRevisionCitations :exec
INSERT INTO revision_citations (wiki_id, page_id, number, ordinal, source_key, locator)
SELECT sqlc.arg(wiki_id)::uuid, sqlc.arg(page_id)::uuid, sqlc.arg(number)::int, j.ordinality::int,
       j.value ->> 'source', coalesce(j.value ->> 'locator', '')
FROM jsonb_array_elements(sqlc.arg(citations)::jsonb) WITH ORDINALITY j;

-- name: ListRevisionCitations :many
SELECT source_key, locator FROM revision_citations
WHERE wiki_id = sqlc.arg(wiki_id) AND page_id = sqlc.arg(page_id) AND number = sqlc.arg(number)
ORDER BY ordinal;

-- Sources

-- PutSource registers a source, or brings up to date the one with its key. It
-- keeps the change that first registered the source. The uri, external_ref and
-- version say which document the key names, so each is filled in only while it
-- is empty. The caller compares the row returned with what it asked for.
-- name: PutSource :one
INSERT INTO sources (wiki_id, source_key, title, uri, external_ref, version, metadata, created_change_id, updated_change_id)
VALUES (sqlc.arg(wiki_id), sqlc.arg(source_key), sqlc.arg(title), sqlc.arg(uri), sqlc.arg(external_ref), sqlc.arg(version), sqlc.narg(metadata), sqlc.arg(change_id), sqlc.arg(change_id))
ON CONFLICT (wiki_id, source_key) DO UPDATE SET title = EXCLUDED.title,
    uri = CASE WHEN sources.uri = '' THEN EXCLUDED.uri ELSE sources.uri END,
    external_ref = CASE WHEN sources.external_ref = '' THEN EXCLUDED.external_ref ELSE sources.external_ref END,
    version = CASE WHEN sources.version = '' THEN EXCLUDED.version ELSE sources.version END,
    metadata = COALESCE(EXCLUDED.metadata, sources.metadata),
    updated_change_id = EXCLUDED.updated_change_id
RETURNING *;

-- Both documents and passages register a key in sources.
-- name: ListRegisteredKeys :many
SELECT source_key FROM sources
WHERE wiki_id = sqlc.arg(wiki_id) AND source_key = ANY(sqlc.arg(keys)::text[]);

-- name: ListPassagesByKey :many
SELECT * FROM passages
WHERE wiki_id = sqlc.arg(wiki_id) AND passage_key = ANY(sqlc.arg(keys)::text[]);

-- name: ListSourcesByKey :many
SELECT s.* FROM sources s
WHERE s.wiki_id = sqlc.arg(wiki_id) AND s.source_key = ANY(sqlc.arg(keys)::text[])
  AND NOT EXISTS (SELECT 1 FROM passages p WHERE p.wiki_id = s.wiki_id AND p.passage_key = s.source_key);

-- name: GetSource :one
SELECT s.* FROM sources s
WHERE s.wiki_id = sqlc.arg(wiki_id) AND s.source_key = sqlc.arg(source_key)
  AND NOT EXISTS (SELECT 1 FROM passages p WHERE p.wiki_id = s.wiki_id AND p.passage_key = s.source_key);

-- name: ListSources :many
SELECT s.* FROM sources s
WHERE s.wiki_id = sqlc.arg(wiki_id) AND s.source_key > sqlc.arg(after_key)
  AND NOT EXISTS (SELECT 1 FROM passages p WHERE p.wiki_id = s.wiki_id AND p.passage_key = s.source_key)
ORDER BY s.source_key
LIMIT sqlc.arg(row_limit);

-- Passages

-- InsertPassageKey registers the key of a new passage, so that citations can
-- name it. It fails if the key is already registered.
-- name: InsertPassageKey :exec
INSERT INTO sources (wiki_id, source_key, title, uri, external_ref, version, metadata, created_change_id, updated_change_id)
VALUES (sqlc.arg(wiki_id), sqlc.arg(passage_key), '', '', '', '', NULL, sqlc.arg(change_id), sqlc.arg(change_id));

-- name: InsertPassage :exec
INSERT INTO passages (wiki_id, passage_key, document_key, locator, quote, prefix, suffix, external_ref, version, uri, created_change_id, updated_change_id)
VALUES (sqlc.arg(wiki_id), sqlc.arg(passage_key), sqlc.arg(document_key), sqlc.arg(locator), sqlc.arg(quote), sqlc.arg(prefix), sqlc.arg(suffix),
        sqlc.arg(external_ref), sqlc.arg(version), sqlc.arg(uri), sqlc.arg(change_id), sqlc.arg(change_id));

-- Register all the new keys before inserting their evidence.
-- name: InsertPassageKeys :exec
INSERT INTO sources (wiki_id, source_key, title, uri, external_ref, version, metadata, created_change_id, updated_change_id)
SELECT sqlc.arg(wiki_id)::uuid, j.value ->> 'key', '', '', '', '', NULL, sqlc.arg(change_id)::uuid, sqlc.arg(change_id)::uuid
FROM jsonb_array_elements(sqlc.arg(records)::jsonb) j;

-- name: InsertPassages :exec
INSERT INTO passages (wiki_id, passage_key, document_key, locator, quote, prefix, suffix, external_ref, version, uri, created_change_id, updated_change_id)
SELECT sqlc.arg(wiki_id)::uuid, j.value ->> 'key', j.value ->> 'source', j.value ->> 'locator',
       coalesce(j.value ->> 'quote', ''), coalesce(j.value ->> 'prefix', ''), coalesce(j.value ->> 'suffix', ''),
       coalesce(j.value ->> 'external_ref', ''), coalesce(j.value ->> 'version', ''), coalesce(j.value ->> 'uri', ''),
       sqlc.arg(change_id)::uuid, sqlc.arg(change_id)::uuid
FROM jsonb_array_elements(sqlc.arg(records)::jsonb) j;

-- name: UpdatePassages :execrows
UPDATE passages SET
    locator = j.value ->> 'locator', quote = coalesce(j.value ->> 'quote', ''),
    prefix = coalesce(j.value ->> 'prefix', ''), suffix = coalesce(j.value ->> 'suffix', ''),
    external_ref = coalesce(j.value ->> 'external_ref', ''), version = coalesce(j.value ->> 'version', ''),
    uri = coalesce(j.value ->> 'uri', ''), updated_change_id = sqlc.arg(change_id)::uuid
FROM jsonb_array_elements(sqlc.arg(records)::jsonb) j
WHERE passages.wiki_id = sqlc.arg(wiki_id)::uuid AND passages.passage_key = j.value ->> 'key';

-- name: GetPassage :one
SELECT * FROM passages WHERE wiki_id = sqlc.arg(wiki_id) AND passage_key = sqlc.arg(passage_key);

-- name: ListPassages :many
SELECT * FROM passages
WHERE wiki_id = sqlc.arg(wiki_id) AND document_key = sqlc.arg(document_key) AND passage_key > sqlc.arg(after_key)
ORDER BY passage_key
LIMIT sqlc.arg(row_limit);

-- Relations

-- name: InsertRelation :exec
INSERT INTO relations (id, wiki_id, type, from_page_id, to_page_id, properties, valid_from, valid_to, note, created_change_id)
VALUES (sqlc.arg(id), sqlc.arg(wiki_id), sqlc.arg(type), sqlc.arg(from_page_id), sqlc.arg(to_page_id), sqlc.narg(properties), sqlc.narg(valid_from), sqlc.narg(valid_to), sqlc.arg(note), sqlc.arg(created_change_id));

-- name: GetRelation :one
SELECT * FROM relations WHERE wiki_id = sqlc.arg(wiki_id) AND id = sqlc.arg(id);

-- EndRelation ends a relation that is still current. No row changed means someone
-- else ended it first. A null valid_to keeps the date the relation already has.
-- name: EndRelation :execrows
UPDATE relations
SET ended_change_id = sqlc.arg(ended_change_id)::uuid, end_reason = sqlc.arg(end_reason)::text, valid_to = COALESCE(sqlc.narg(valid_to), valid_to)
WHERE wiki_id = sqlc.arg(wiki_id) AND id = sqlc.arg(id) AND ended_change_id IS NULL;

-- A null page_id matches every page, and an empty type matches every type.
-- uncited keeps only the relations that have no citation.
-- as_of keeps the relations that held in the world on that day, ended ones
-- included: not retracted, begun on or before the day, and not stopped by it.
-- valid_to is the first day a relation no longer held. A relation that was
-- ended with no valid_to may have held until the day its end was recorded.
-- name: ListRelations :many
SELECT r.* FROM relations r
WHERE r.wiki_id = sqlc.arg(wiki_id)
  AND r.id > sqlc.arg(after_id)
  AND (sqlc.narg(page_id)::uuid IS NULL OR r.from_page_id = sqlc.narg(page_id) OR r.to_page_id = sqlc.narg(page_id))
  AND (sqlc.arg(type)::text = '' OR r.type = sqlc.arg(type))
  AND (sqlc.arg(include_ended)::boolean OR sqlc.narg(as_of)::date IS NOT NULL OR r.ended_change_id IS NULL)
  AND (sqlc.narg(as_of)::date IS NULL OR (
        (r.end_reason IS NULL OR r.end_reason <> 'retracted')
        AND (r.valid_from IS NULL OR r.valid_from <= sqlc.narg(as_of)::date)
        AND CASE
              WHEN r.valid_to IS NOT NULL THEN r.valid_to > sqlc.narg(as_of)::date
              WHEN r.ended_change_id IS NULL THEN TRUE
              ELSE sqlc.narg(as_of)::date <= (
                SELECT (c.created_at AT TIME ZONE 'UTC')::date FROM changes c WHERE c.wiki_id = r.wiki_id AND c.id = r.ended_change_id)
            END))
  AND (NOT sqlc.arg(uncited)::boolean OR NOT EXISTS (
        SELECT 1 FROM relation_citations c WHERE c.wiki_id = r.wiki_id AND c.relation_id = r.id))
ORDER BY r.id
LIMIT sqlc.arg(row_limit);

-- name: InsertRelationCitations :exec
INSERT INTO relation_citations (wiki_id, relation_id, ordinal, source_key, locator)
SELECT sqlc.arg(wiki_id)::uuid, sqlc.arg(relation_id)::uuid, j.ordinality::int,
       j.value ->> 'source', coalesce(j.value ->> 'locator', '')
FROM jsonb_array_elements(sqlc.arg(citations)::jsonb) WITH ORDINALITY j;

-- name: ListRelationCitations :many
SELECT relation_id, source_key, locator FROM relation_citations
WHERE wiki_id = sqlc.arg(wiki_id) AND relation_id = ANY(sqlc.arg(relation_ids)::uuid[])
ORDER BY relation_id, ordinal;

-- Reading a wiki as a whole: what it holds, and what is wrong with it

-- name: ListPagesByID :many
SELECT p.id, p.slug, p.kind, r.title, r.summary, p.current_revision, p.archived_at
FROM pages p
JOIN revisions r ON r.wiki_id = p.wiki_id AND r.page_id = p.id AND r.number = p.current_revision
WHERE p.wiki_id = sqlc.arg(wiki_id) AND p.id = ANY(sqlc.arg(page_ids)::uuid[]);

-- name: CountBacklinks :one
SELECT count(DISTINCT from_page_id) FROM links WHERE wiki_id = sqlc.arg(wiki_id) AND to_page_id = sqlc.arg(page_id)::uuid;

-- name: CountPagesByKind :many
SELECT kind, count(*) AS pages FROM pages WHERE wiki_id = sqlc.arg(wiki_id) AND archived_at IS NULL GROUP BY kind ORDER BY kind;

-- name: CountArchivedPages :one
SELECT count(*) FROM pages WHERE wiki_id = sqlc.arg(wiki_id) AND archived_at IS NOT NULL;

-- name: CountSources :one
SELECT count(*) FROM sources s
WHERE s.wiki_id = sqlc.arg(wiki_id)
  AND NOT EXISTS (SELECT 1 FROM passages p WHERE p.wiki_id = s.wiki_id AND p.passage_key = s.source_key);

-- name: CountCurrentRelations :one
SELECT count(*) FROM relations WHERE wiki_id = sqlc.arg(wiki_id) AND ended_change_id IS NULL;

-- name: CountUncitedRelations :one
SELECT count(*) FROM relations r
WHERE r.wiki_id = sqlc.arg(wiki_id) AND r.ended_change_id IS NULL
  AND NOT EXISTS (SELECT 1 FROM relation_citations c WHERE c.wiki_id = r.wiki_id AND c.relation_id = r.id);

-- A wanted page is a slug that a page links to and no page has. Links written
-- in archived pages do not count.
-- name: CountWantedPages :one
SELECT count(DISTINCT l.target_slug) FROM links l
JOIN pages p ON p.wiki_id = l.wiki_id AND p.id = l.from_page_id
WHERE l.wiki_id = sqlc.arg(wiki_id) AND l.to_page_id IS NULL AND p.archived_at IS NULL;

-- name: ListWantedPages :many
SELECT l.target_slug, count(*) AS linked_from, min(p.slug)::text AS example
FROM links l
JOIN pages p ON p.wiki_id = l.wiki_id AND p.id = l.from_page_id
WHERE l.wiki_id = sqlc.arg(wiki_id) AND l.to_page_id IS NULL AND p.archived_at IS NULL AND l.target_slug > sqlc.arg(after_slug)
GROUP BY l.target_slug
ORDER BY l.target_slug
LIMIT sqlc.arg(row_limit);

-- An orphan is a page nothing leads to: no other page that is not archived
-- links to it, and it has no current relation.
-- name: CountOrphans :one
SELECT count(*) FROM pages p
WHERE p.wiki_id = sqlc.arg(wiki_id) AND p.archived_at IS NULL
  AND NOT EXISTS (
        SELECT 1 FROM links l
        JOIN pages f ON f.wiki_id = l.wiki_id AND f.id = l.from_page_id
        WHERE l.wiki_id = p.wiki_id AND l.to_page_id = p.id AND l.from_page_id <> p.id AND f.archived_at IS NULL)
  AND NOT EXISTS (
        SELECT 1 FROM relations x
        WHERE x.wiki_id = p.wiki_id AND x.ended_change_id IS NULL AND (x.from_page_id = p.id OR x.to_page_id = p.id));

-- name: ListOrphans :many
SELECT p.slug, p.kind, r.title, r.summary, p.current_revision, p.archived_at
FROM pages p
JOIN revisions r ON r.wiki_id = p.wiki_id AND r.page_id = p.id AND r.number = p.current_revision
WHERE p.wiki_id = sqlc.arg(wiki_id) AND p.archived_at IS NULL AND p.slug > sqlc.arg(after_slug)
  AND NOT EXISTS (
        SELECT 1 FROM links l
        JOIN pages f ON f.wiki_id = l.wiki_id AND f.id = l.from_page_id
        WHERE l.wiki_id = p.wiki_id AND l.to_page_id = p.id AND l.from_page_id <> p.id AND f.archived_at IS NULL)
  AND NOT EXISTS (
        SELECT 1 FROM relations x
        WHERE x.wiki_id = p.wiki_id AND x.ended_change_id IS NULL AND (x.from_page_id = p.id OR x.to_page_id = p.id))
ORDER BY p.slug
LIMIT sqlc.arg(row_limit);
