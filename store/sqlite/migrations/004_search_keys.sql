-- Only rowid supports indexed point writes in the FTS5 table. Store that
-- number explicitly so VACUUM cannot renumber a page's search key.
CREATE TABLE page_search_keys (
    search_id INTEGER PRIMARY KEY,
    wiki_id TEXT NOT NULL,
    page_id TEXT NOT NULL,
    UNIQUE (wiki_id, page_id),
    FOREIGN KEY (wiki_id, page_id) REFERENCES pages(wiki_id, id)
) STRICT;

-- Adopt existing rowids in place, including gaps. Leave all FTS text intact.
INSERT INTO page_search_keys (search_id, wiki_id, page_id)
SELECT rowid, wiki_id, page_id FROM page_search;

INSERT INTO page_search_keys (wiki_id, page_id)
SELECT wiki_id, id FROM pages
EXCEPT SELECT wiki_id, page_id FROM page_search_keys;

CREATE TRIGGER allocate_search_key AFTER INSERT ON pages
BEGIN
    INSERT INTO page_search_keys (wiki_id, page_id) VALUES (NEW.wiki_id, NEW.id);
END;
