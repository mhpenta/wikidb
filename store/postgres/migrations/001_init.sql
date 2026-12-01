-- Every table carries wiki_id, and every foreign key includes it, so a row in one
-- wiki can never point at a row in another.

-- A wiki's writers run one at a time. A change first takes the wiki's next
-- sequence number, which locks this row until the change commits. Sequence order
-- is therefore commit order, and a reader of the change feed never misses one.
CREATE TABLE wikis (
    id         UUID PRIMARY KEY,
    slug       TEXT NOT NULL UNIQUE,
    name       TEXT NOT NULL,
    last_seq   BIGINT NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL
);

-- One row per committed change. The row is written first in its transaction, so
-- everything else the change writes can point at it.
CREATE TABLE changes (
    id              UUID PRIMARY KEY,
    wiki_id         UUID NOT NULL REFERENCES wikis(id),
    seq             BIGINT NOT NULL CHECK (seq > 0),
    actor           TEXT NOT NULL,
    agent           TEXT NOT NULL,
    reason          TEXT NOT NULL,
    idempotency_key TEXT,
    fingerprint     BYTEA NOT NULL,
    result          JSONB NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL,
    UNIQUE (wiki_id, seq),
    UNIQUE (wiki_id, idempotency_key),
    UNIQUE (wiki_id, id)
);

-- Vocabulary. A page's kind and a relation's type must be registered first.
CREATE TABLE page_kinds (
    wiki_id           UUID NOT NULL REFERENCES wikis(id),
    name              TEXT NOT NULL,
    description       TEXT NOT NULL,
    properties_schema JSONB,
    PRIMARY KEY (wiki_id, name)
);

CREATE TABLE relation_types (
    wiki_id           UUID NOT NULL REFERENCES wikis(id),
    name              TEXT NOT NULL,
    description       TEXT NOT NULL,
    inverse_label     TEXT NOT NULL,
    is_symmetric      BOOLEAN NOT NULL,
    from_kinds        JSONB NOT NULL,
    to_kinds          JSONB NOT NULL,
    properties_schema JSONB,
    PRIMARY KEY (wiki_id, name)
);

CREATE TABLE pages (
    id               UUID PRIMARY KEY,
    wiki_id          UUID NOT NULL REFERENCES wikis(id),
    slug             TEXT NOT NULL,
    kind             TEXT NOT NULL,
    current_revision INTEGER NOT NULL,
    archived_at      TIMESTAMPTZ,
    created_at       TIMESTAMPTZ NOT NULL,
    UNIQUE (wiki_id, slug),
    UNIQUE (wiki_id, id),
    FOREIGN KEY (wiki_id, kind) REFERENCES page_kinds(wiki_id, name)
);
CREATE INDEX pages_kind ON pages (wiki_id, kind);

-- A revision is identified by its page and number. Numbers start at 1.
CREATE TABLE revisions (
    wiki_id    UUID NOT NULL,
    page_id    UUID NOT NULL,
    number     INTEGER NOT NULL CHECK (number > 0),
    change_id  UUID NOT NULL,
    title      TEXT NOT NULL,
    summary    TEXT NOT NULL,
    aliases    JSONB NOT NULL,
    body       TEXT NOT NULL,
    properties JSONB,
    tags       JSONB NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (wiki_id, page_id, number),
    FOREIGN KEY (wiki_id, page_id) REFERENCES pages(wiki_id, id),
    FOREIGN KEY (wiki_id, change_id) REFERENCES changes(wiki_id, id)
);
CREATE INDEX revisions_change ON revisions (wiki_id, change_id);

-- A page and its first revision point at each other, so this check waits until
-- commit.
ALTER TABLE pages ADD FOREIGN KEY (wiki_id, id, current_revision)
    REFERENCES revisions(wiki_id, page_id, number) DEFERRABLE INITIALLY DEFERRED;

-- The old slugs of moved pages. A slug is never both a page and a redirect.
CREATE TABLE page_redirects (
    wiki_id UUID NOT NULL,
    slug    TEXT NOT NULL,
    page_id UUID NOT NULL,
    PRIMARY KEY (wiki_id, slug),
    FOREIGN KEY (wiki_id, page_id) REFERENCES pages(wiki_id, id)
);
CREATE INDEX page_redirects_page ON page_redirects (wiki_id, page_id);

CREATE TABLE page_external_ids (
    wiki_id UUID NOT NULL,
    scheme  TEXT NOT NULL,
    value   TEXT NOT NULL,
    page_id UUID NOT NULL,
    PRIMARY KEY (wiki_id, scheme, value),
    FOREIGN KEY (wiki_id, page_id) REFERENCES pages(wiki_id, id)
);
CREATE INDEX page_external_ids_page ON page_external_ids (wiki_id, page_id);

-- The four tables below are derived from each page's current revision and are
-- rewritten in the same transaction that makes a revision current.

-- The title and aliases of each page, normalized for lookup.
CREATE TABLE page_names (
    wiki_id    UUID NOT NULL,
    page_id    UUID NOT NULL,
    normalized TEXT NOT NULL,
    name       TEXT NOT NULL,
    PRIMARY KEY (wiki_id, page_id, normalized),
    FOREIGN KEY (wiki_id, page_id) REFERENCES pages(wiki_id, id)
);
CREATE INDEX page_names_normalized ON page_names (wiki_id, normalized);

CREATE TABLE page_tags (
    wiki_id UUID NOT NULL,
    tag     TEXT NOT NULL,
    page_id UUID NOT NULL,
    PRIMARY KEY (wiki_id, tag, page_id),
    FOREIGN KEY (wiki_id, page_id) REFERENCES pages(wiki_id, id)
);
CREATE INDEX page_tags_page ON page_tags (wiki_id, page_id);

-- to_page_id is null while the target slug names no page: a wanted page.
CREATE TABLE links (
    wiki_id      UUID NOT NULL,
    from_page_id UUID NOT NULL,
    target_slug  TEXT NOT NULL,
    to_page_id   UUID,
    PRIMARY KEY (wiki_id, from_page_id, target_slug),
    FOREIGN KEY (wiki_id, from_page_id) REFERENCES pages(wiki_id, id),
    FOREIGN KEY (wiki_id, to_page_id) REFERENCES pages(wiki_id, id)
);
CREATE INDEX links_to ON links (wiki_id, to_page_id);
CREATE INDEX links_target ON links (wiki_id, target_slug);

CREATE TABLE page_search (
    wiki_id  UUID NOT NULL,
    page_id  UUID NOT NULL,
    document TSVECTOR NOT NULL,
    PRIMARY KEY (wiki_id, page_id),
    FOREIGN KEY (wiki_id, page_id) REFERENCES pages(wiki_id, id)
);
CREATE INDEX page_search_document ON page_search USING GIN (document);

-- A source's key is its identity. Its other fields can be updated in place.
CREATE TABLE sources (
    wiki_id           UUID NOT NULL REFERENCES wikis(id),
    source_key        TEXT NOT NULL,
    title             TEXT NOT NULL,
    uri               TEXT NOT NULL,
    external_ref      TEXT NOT NULL,
    version           TEXT NOT NULL,
    metadata          JSONB,
    created_change_id UUID NOT NULL,
    updated_change_id UUID NOT NULL,
    PRIMARY KEY (wiki_id, source_key),
    FOREIGN KEY (wiki_id, created_change_id) REFERENCES changes(wiki_id, id),
    FOREIGN KEY (wiki_id, updated_change_id) REFERENCES changes(wiki_id, id)
);
CREATE INDEX sources_created ON sources (wiki_id, created_change_id);
CREATE INDEX sources_updated ON sources (wiki_id, updated_change_id);

-- The citations written in one revision's body, in order.
CREATE TABLE revision_citations (
    wiki_id    UUID NOT NULL,
    page_id    UUID NOT NULL,
    number     INTEGER NOT NULL,
    ordinal    INTEGER NOT NULL,
    source_key TEXT NOT NULL,
    locator    TEXT NOT NULL,
    PRIMARY KEY (wiki_id, page_id, number, ordinal),
    FOREIGN KEY (wiki_id, page_id, number) REFERENCES revisions(wiki_id, page_id, number),
    FOREIGN KEY (wiki_id, source_key) REFERENCES sources(wiki_id, source_key)
);
CREATE INDEX revision_citations_source ON revision_citations (wiki_id, source_key);

-- A relation is never revised. It can only be ended, once.
CREATE TABLE relations (
    id                UUID PRIMARY KEY,
    wiki_id           UUID NOT NULL,
    type              TEXT NOT NULL,
    from_page_id      UUID NOT NULL,
    to_page_id        UUID NOT NULL,
    properties        JSONB,
    valid_from        DATE,
    valid_to          DATE,
    note              TEXT NOT NULL,
    created_change_id UUID NOT NULL,
    ended_change_id   UUID,
    end_reason        TEXT CHECK (end_reason IN ('ended', 'retracted')),
    UNIQUE (wiki_id, id),
    CHECK ((ended_change_id IS NULL) = (end_reason IS NULL)),
    CHECK (valid_from <= valid_to),
    FOREIGN KEY (wiki_id, type) REFERENCES relation_types(wiki_id, name),
    FOREIGN KEY (wiki_id, from_page_id) REFERENCES pages(wiki_id, id),
    FOREIGN KEY (wiki_id, to_page_id) REFERENCES pages(wiki_id, id),
    FOREIGN KEY (wiki_id, created_change_id) REFERENCES changes(wiki_id, id),
    FOREIGN KEY (wiki_id, ended_change_id) REFERENCES changes(wiki_id, id)
);
CREATE INDEX relations_from ON relations (wiki_id, from_page_id, type);
CREATE INDEX relations_to ON relations (wiki_id, to_page_id, type);
CREATE INDEX relations_type ON relations (wiki_id, type);
CREATE INDEX relations_created ON relations (wiki_id, created_change_id);
CREATE INDEX relations_ended ON relations (wiki_id, ended_change_id);

CREATE TABLE relation_citations (
    wiki_id     UUID NOT NULL,
    relation_id UUID NOT NULL,
    ordinal     INTEGER NOT NULL,
    source_key  TEXT NOT NULL,
    locator     TEXT NOT NULL,
    PRIMARY KEY (wiki_id, relation_id, ordinal),
    FOREIGN KEY (wiki_id, relation_id) REFERENCES relations(wiki_id, id),
    FOREIGN KEY (wiki_id, source_key) REFERENCES sources(wiki_id, source_key)
);
CREATE INDEX relation_citations_source ON relation_citations (wiki_id, source_key);

-- History cannot change.
CREATE FUNCTION wikidb_immutable() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION '% is immutable', TG_TABLE_NAME;
END $$;

CREATE TRIGGER changes_immutable BEFORE UPDATE OR DELETE ON changes
    FOR EACH ROW EXECUTE FUNCTION wikidb_immutable();
CREATE TRIGGER revisions_immutable BEFORE UPDATE OR DELETE ON revisions
    FOR EACH ROW EXECUTE FUNCTION wikidb_immutable();
CREATE TRIGGER revision_citations_immutable BEFORE UPDATE OR DELETE ON revision_citations
    FOR EACH ROW EXECUTE FUNCTION wikidb_immutable();
CREATE TRIGGER relation_citations_immutable BEFORE UPDATE OR DELETE ON relation_citations
    FOR EACH ROW EXECUTE FUNCTION wikidb_immutable();
