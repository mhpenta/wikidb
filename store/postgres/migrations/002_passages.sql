-- A passage is one part of a document that claims cite: a note, a table, a
-- sentence. A document is a row of sources. A passage is a row here, and its key
-- is also registered in sources, as a row with empty fields. That keeps sources
-- the one registry of every key a citation can name. A citation of a passage is
-- held by the same foreign key as a citation of a document, one key can never
-- name both, and no table written before this migration changes.
--
-- document_key is the document the passage belongs to. A key may be spelled
-- "document/passage", but only this column says which document owns it.
--
-- quote, prefix, suffix, external_ref and version say which evidence the key
-- names, so each is filled in once and never changed. locator and uri only help
-- a reader find the evidence, and can be corrected.
CREATE TABLE passages (
    wiki_id           UUID NOT NULL,
    passage_key       TEXT NOT NULL,
    document_key      TEXT NOT NULL,
    locator           TEXT NOT NULL CHECK (locator <> ''),
    quote             TEXT NOT NULL,
    prefix            TEXT NOT NULL,
    suffix            TEXT NOT NULL,
    external_ref      TEXT NOT NULL,
    version           TEXT NOT NULL,
    uri               TEXT NOT NULL,
    created_change_id UUID NOT NULL,
    updated_change_id UUID NOT NULL,
    PRIMARY KEY (wiki_id, passage_key),
    CHECK (passage_key <> document_key),
    -- The exact words or the host's own reference: one of them names the passage.
    CHECK (quote <> '' OR external_ref <> ''),
    FOREIGN KEY (wiki_id, passage_key) REFERENCES sources(wiki_id, source_key),
    FOREIGN KEY (wiki_id, document_key) REFERENCES sources(wiki_id, source_key),
    FOREIGN KEY (wiki_id, created_change_id) REFERENCES changes(wiki_id, id),
    FOREIGN KEY (wiki_id, updated_change_id) REFERENCES changes(wiki_id, id)
);
CREATE INDEX passages_document ON passages (wiki_id, document_key, passage_key);
CREATE INDEX passages_created ON passages (wiki_id, created_change_id);
CREATE INDEX passages_updated ON passages (wiki_id, updated_change_id);

-- The key of a passage is registered in the same change, as a row of sources
-- with no title. A key that already names a document cannot become a passage.
-- And a passage belongs to a document, never to another passage.
CREATE FUNCTION wikidb_passage_insert() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM sources s
        WHERE s.wiki_id = NEW.wiki_id AND s.source_key = NEW.passage_key
          AND s.created_change_id = NEW.created_change_id AND s.title = '') THEN
        RAISE EXCEPTION 'the key of a passage cannot name a document';
    END IF;
    IF EXISTS (
        SELECT 1 FROM passages p
        WHERE p.wiki_id = NEW.wiki_id AND (p.passage_key = NEW.document_key OR p.document_key = NEW.passage_key)) THEN
        RAISE EXCEPTION 'a passage belongs to a document, not to another passage';
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER passages_insert BEFORE INSERT ON passages
    FOR EACH ROW EXECUTE FUNCTION wikidb_passage_insert();

-- A key names one piece of evidence for good.
CREATE FUNCTION wikidb_passage_update() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.wiki_id <> OLD.wiki_id OR NEW.passage_key <> OLD.passage_key OR NEW.document_key <> OLD.document_key
       OR NEW.created_change_id <> OLD.created_change_id
       OR (OLD.quote <> '' AND NEW.quote <> OLD.quote)
       OR (OLD.prefix <> '' AND NEW.prefix <> OLD.prefix)
       OR (OLD.suffix <> '' AND NEW.suffix <> OLD.suffix)
       OR (OLD.external_ref <> '' AND NEW.external_ref <> OLD.external_ref)
       OR (OLD.version <> '' AND NEW.version <> OLD.version) THEN
        RAISE EXCEPTION 'the evidence of a passage is immutable';
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER passages_keep_evidence BEFORE UPDATE ON passages
    FOR EACH ROW EXECUTE FUNCTION wikidb_passage_update();
CREATE TRIGGER passages_no_delete BEFORE DELETE ON passages
    FOR EACH ROW EXECUTE FUNCTION wikidb_immutable();

-- The row that registers a passage's key stays empty, so the key never comes to
-- name a document.
CREATE FUNCTION wikidb_passage_key() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM passages p WHERE p.wiki_id = OLD.wiki_id AND p.passage_key = OLD.source_key) THEN
        RAISE EXCEPTION 'the key of a passage cannot name a document';
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER sources_passage_key BEFORE UPDATE ON sources
    FOR EACH ROW EXECUTE FUNCTION wikidb_passage_key();
