-- Every table carries wiki_id, and every foreign key includes it, so a row in one
-- wiki can never point at a row in another.
--
-- IDs and timestamps are text. JSON is text that json_valid has checked.

-- A change first takes its wiki's next sequence number from last_seq. SQLite has
-- one writer at a time, so sequence order is commit order.
CREATE TABLE wikis (
    id         TEXT PRIMARY KEY,
    slug       TEXT NOT NULL UNIQUE,
    name       TEXT NOT NULL,
    last_seq   INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL
) STRICT;

-- One row per committed change. The row is written first in its transaction, so
-- everything else the change writes can point at it.
CREATE TABLE changes (
    id              TEXT PRIMARY KEY,
    wiki_id         TEXT NOT NULL REFERENCES wikis(id),
    seq             INTEGER NOT NULL CHECK (seq > 0),
    actor           TEXT NOT NULL,
    agent           TEXT NOT NULL,
    reason          TEXT NOT NULL,
    idempotency_key TEXT,
    fingerprint     BLOB NOT NULL,
    result          TEXT NOT NULL CHECK (json_valid(result)),
    created_at      TEXT NOT NULL,
    UNIQUE (wiki_id, seq),
    UNIQUE (wiki_id, idempotency_key),
    UNIQUE (wiki_id, id)
) STRICT;

-- Vocabulary. A page's kind and a relation's type must be registered first.
CREATE TABLE page_kinds (
    wiki_id           TEXT NOT NULL REFERENCES wikis(id),
    name              TEXT NOT NULL,
    description       TEXT NOT NULL,
    properties_schema TEXT CHECK (properties_schema IS NULL OR json_valid(properties_schema)),
    PRIMARY KEY (wiki_id, name)
) STRICT;

CREATE TABLE relation_types (
    wiki_id           TEXT NOT NULL REFERENCES wikis(id),
    name              TEXT NOT NULL,
    description       TEXT NOT NULL,
    inverse_label     TEXT NOT NULL,
    is_symmetric      INTEGER NOT NULL CHECK (is_symmetric IN (0, 1)),
    from_kinds        TEXT NOT NULL CHECK (json_valid(from_kinds)),
    to_kinds          TEXT NOT NULL CHECK (json_valid(to_kinds)),
    properties_schema TEXT CHECK (properties_schema IS NULL OR json_valid(properties_schema)),
    PRIMARY KEY (wiki_id, name)
) STRICT;

-- A page and its first revision point at each other, so that check waits until
-- commit.
CREATE TABLE pages (
    id               TEXT PRIMARY KEY,
    wiki_id          TEXT NOT NULL REFERENCES wikis(id),
    slug             TEXT NOT NULL,
    kind             TEXT NOT NULL,
    current_revision INTEGER NOT NULL,
    archived_at      TEXT,
    created_at       TEXT NOT NULL,
    UNIQUE (wiki_id, slug),
    UNIQUE (wiki_id, id),
    FOREIGN KEY (wiki_id, kind) REFERENCES page_kinds(wiki_id, name),
    FOREIGN KEY (wiki_id, id, current_revision) REFERENCES revisions(wiki_id, page_id, number) DEFERRABLE INITIALLY DEFERRED
) STRICT;
CREATE INDEX pages_kind ON pages (wiki_id, kind);

-- A revision is identified by its page and number. Numbers start at 1.
CREATE TABLE revisions (
    wiki_id    TEXT NOT NULL,
    page_id    TEXT NOT NULL,
    number     INTEGER NOT NULL CHECK (number > 0),
    change_id  TEXT NOT NULL,
    title      TEXT NOT NULL,
    summary    TEXT NOT NULL,
    aliases    TEXT NOT NULL CHECK (json_valid(aliases)),
    body       TEXT NOT NULL,
    properties TEXT CHECK (properties IS NULL OR json_valid(properties)),
    tags       TEXT NOT NULL CHECK (json_valid(tags)),
    created_at TEXT NOT NULL,
    PRIMARY KEY (wiki_id, page_id, number),
    FOREIGN KEY (wiki_id, page_id) REFERENCES pages(wiki_id, id),
    FOREIGN KEY (wiki_id, change_id) REFERENCES changes(wiki_id, id)
) STRICT;
CREATE INDEX revisions_change ON revisions (wiki_id, change_id);

-- The old slugs of moved pages. A slug is never both a page and a redirect.
CREATE TABLE page_redirects (
    wiki_id TEXT NOT NULL,
    slug    TEXT NOT NULL,
    page_id TEXT NOT NULL,
    PRIMARY KEY (wiki_id, slug),
    FOREIGN KEY (wiki_id, page_id) REFERENCES pages(wiki_id, id)
) STRICT;
CREATE INDEX page_redirects_page ON page_redirects (wiki_id, page_id);

CREATE TABLE page_external_ids (
    wiki_id TEXT NOT NULL,
    scheme  TEXT NOT NULL,
    value   TEXT NOT NULL,
    page_id TEXT NOT NULL,
    PRIMARY KEY (wiki_id, scheme, value),
    FOREIGN KEY (wiki_id, page_id) REFERENCES pages(wiki_id, id)
) STRICT;
CREATE INDEX page_external_ids_page ON page_external_ids (wiki_id, page_id);

-- The four tables below are derived from each page's current revision and are
-- rewritten in the same transaction that makes a revision current.

-- The title and aliases of each page, normalized for lookup.
CREATE TABLE page_names (
    wiki_id    TEXT NOT NULL,
    page_id    TEXT NOT NULL,
    normalized TEXT NOT NULL,
    name       TEXT NOT NULL,
    PRIMARY KEY (wiki_id, page_id, normalized),
    FOREIGN KEY (wiki_id, page_id) REFERENCES pages(wiki_id, id)
) STRICT;
CREATE INDEX page_names_normalized ON page_names (wiki_id, normalized);

CREATE TABLE page_tags (
    wiki_id TEXT NOT NULL,
    tag     TEXT NOT NULL,
    page_id TEXT NOT NULL,
    PRIMARY KEY (wiki_id, tag, page_id),
    FOREIGN KEY (wiki_id, page_id) REFERENCES pages(wiki_id, id)
) STRICT;
CREATE INDEX page_tags_page ON page_tags (wiki_id, page_id);

-- to_page_id is null while the target slug names no page: a wanted page.
CREATE TABLE links (
    wiki_id      TEXT NOT NULL,
    from_page_id TEXT NOT NULL,
    target_slug  TEXT NOT NULL,
    to_page_id   TEXT,
    PRIMARY KEY (wiki_id, from_page_id, target_slug),
    FOREIGN KEY (wiki_id, from_page_id) REFERENCES pages(wiki_id, id),
    FOREIGN KEY (wiki_id, to_page_id) REFERENCES pages(wiki_id, id)
) STRICT;
CREATE INDEX links_to ON links (wiki_id, to_page_id);
CREATE INDEX links_target ON links (wiki_id, target_slug);

-- One row per page, holding the text of its current revision. A virtual table
-- cannot have foreign keys, so the store removes and adds rows itself.
CREATE VIRTUAL TABLE page_search USING fts5(
    names,
    summary,
    body,
    wiki_id UNINDEXED,
    page_id UNINDEXED,
    tokenize = 'porter unicode61'
);

-- A source's key is its identity. Its other fields can be updated in place.
CREATE TABLE sources (
    wiki_id           TEXT NOT NULL REFERENCES wikis(id),
    source_key        TEXT NOT NULL,
    title             TEXT NOT NULL,
    uri               TEXT NOT NULL,
    external_ref      TEXT NOT NULL,
    version           TEXT NOT NULL,
    metadata          TEXT CHECK (metadata IS NULL OR json_valid(metadata)),
    created_change_id TEXT NOT NULL,
    updated_change_id TEXT NOT NULL,
    PRIMARY KEY (wiki_id, source_key),
    FOREIGN KEY (wiki_id, created_change_id) REFERENCES changes(wiki_id, id),
    FOREIGN KEY (wiki_id, updated_change_id) REFERENCES changes(wiki_id, id)
) STRICT;
CREATE INDEX sources_created ON sources (wiki_id, created_change_id);
CREATE INDEX sources_updated ON sources (wiki_id, updated_change_id);

-- The citations written in one revision's body, in order.
CREATE TABLE revision_citations (
    wiki_id    TEXT NOT NULL,
    page_id    TEXT NOT NULL,
    number     INTEGER NOT NULL,
    ordinal    INTEGER NOT NULL,
    source_key TEXT NOT NULL,
    locator    TEXT NOT NULL,
    PRIMARY KEY (wiki_id, page_id, number, ordinal),
    FOREIGN KEY (wiki_id, page_id, number) REFERENCES revisions(wiki_id, page_id, number),
    FOREIGN KEY (wiki_id, source_key) REFERENCES sources(wiki_id, source_key)
) STRICT;
CREATE INDEX revision_citations_source ON revision_citations (wiki_id, source_key);

-- A relation is never revised. It can only be ended, once. The date checks accept
-- null and reject anything that is not a real day written as YYYY-MM-DD.
CREATE TABLE relations (
    id                TEXT PRIMARY KEY,
    wiki_id           TEXT NOT NULL,
    type              TEXT NOT NULL,
    from_page_id      TEXT NOT NULL,
    to_page_id        TEXT NOT NULL,
    properties        TEXT CHECK (properties IS NULL OR json_valid(properties)),
    valid_from        TEXT CHECK (valid_from IS date(valid_from)),
    valid_to          TEXT CHECK (valid_to IS date(valid_to)),
    note              TEXT NOT NULL,
    created_change_id TEXT NOT NULL,
    ended_change_id   TEXT,
    end_reason        TEXT CHECK (end_reason IN ('ended', 'retracted')),
    UNIQUE (wiki_id, id),
    CHECK ((ended_change_id IS NULL) = (end_reason IS NULL)),
    CHECK (valid_from <= valid_to),
    FOREIGN KEY (wiki_id, type) REFERENCES relation_types(wiki_id, name),
    FOREIGN KEY (wiki_id, from_page_id) REFERENCES pages(wiki_id, id),
    FOREIGN KEY (wiki_id, to_page_id) REFERENCES pages(wiki_id, id),
    FOREIGN KEY (wiki_id, created_change_id) REFERENCES changes(wiki_id, id),
    FOREIGN KEY (wiki_id, ended_change_id) REFERENCES changes(wiki_id, id)
) STRICT;
CREATE INDEX relations_from ON relations (wiki_id, from_page_id, type);
CREATE INDEX relations_to ON relations (wiki_id, to_page_id, type);
CREATE INDEX relations_type ON relations (wiki_id, type);
CREATE INDEX relations_created ON relations (wiki_id, created_change_id);
CREATE INDEX relations_ended ON relations (wiki_id, ended_change_id);

CREATE TABLE relation_citations (
    wiki_id     TEXT NOT NULL,
    relation_id TEXT NOT NULL,
    ordinal     INTEGER NOT NULL,
    source_key  TEXT NOT NULL,
    locator     TEXT NOT NULL,
    PRIMARY KEY (wiki_id, relation_id, ordinal),
    FOREIGN KEY (wiki_id, relation_id) REFERENCES relations(wiki_id, id),
    FOREIGN KEY (wiki_id, source_key) REFERENCES sources(wiki_id, source_key)
) STRICT;
CREATE INDEX relation_citations_source ON relation_citations (wiki_id, source_key);

-- History cannot change.
CREATE TRIGGER changes_no_update BEFORE UPDATE ON changes
BEGIN SELECT RAISE(ABORT, 'changes is immutable'); END;
CREATE TRIGGER changes_no_delete BEFORE DELETE ON changes
BEGIN SELECT RAISE(ABORT, 'changes is immutable'); END;
CREATE TRIGGER revisions_no_update BEFORE UPDATE ON revisions
BEGIN SELECT RAISE(ABORT, 'revisions is immutable'); END;
CREATE TRIGGER revisions_no_delete BEFORE DELETE ON revisions
BEGIN SELECT RAISE(ABORT, 'revisions is immutable'); END;
CREATE TRIGGER revision_citations_no_update BEFORE UPDATE ON revision_citations
BEGIN SELECT RAISE(ABORT, 'revision_citations is immutable'); END;
CREATE TRIGGER revision_citations_no_delete BEFORE DELETE ON revision_citations
BEGIN SELECT RAISE(ABORT, 'revision_citations is immutable'); END;
CREATE TRIGGER relation_citations_no_update BEFORE UPDATE ON relation_citations
BEGIN SELECT RAISE(ABORT, 'relation_citations is immutable'); END;
CREATE TRIGGER relation_citations_no_delete BEFORE DELETE ON relation_citations
BEGIN SELECT RAISE(ABORT, 'relation_citations is immutable'); END;
