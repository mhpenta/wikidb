ALTER TABLE wikis ADD COLUMN vocabulary_version BIGINT NOT NULL DEFAULT 0;
ALTER TABLE pages ADD COLUMN requires_page_id BOOLEAN NOT NULL DEFAULT FALSE;

-- Recover prior reassignments from the change feed, including replacements
-- that have since moved again. A normal move leaves only a redirect.
WITH moves AS (
    SELECT c.wiki_id, p ->> 'moved_from' AS slug
    FROM changes c, jsonb_array_elements(c.result -> 'pages') p
    WHERE p ->> 'moved_from' IS NOT NULL
), replacements AS (
    SELECT c.wiki_id, w ->> 'page' AS slug
    FROM changes c, jsonb_array_elements(c.result -> 'warnings') w
    WHERE w ->> 'code' = 'redirect_replaced'
)
UPDATE pages SET requires_page_id = TRUE
WHERE (wiki_id, slug) IN (SELECT * FROM moves UNION SELECT * FROM replacements)
   OR (wiki_id, id) IN (
       SELECT wiki_id, page_id FROM page_redirects
       WHERE (wiki_id, slug) IN (
           SELECT * FROM replacements UNION
           SELECT wiki_id, slug FROM moves GROUP BY wiki_id, slug HAVING count(*) > 1
       )
   );

-- The engine installs the new owner before removing the old redirect.
CREATE FUNCTION wikidb_protect_reassigned_page() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE pages SET requires_page_id = TRUE
    WHERE wiki_id = OLD.wiki_id AND slug = OLD.slug AND id <> OLD.page_id;
    RETURN OLD;
END $$;
CREATE TRIGGER protect_reassigned_page AFTER DELETE ON page_redirects
    FOR EACH ROW EXECUTE FUNCTION wikidb_protect_reassigned_page();
