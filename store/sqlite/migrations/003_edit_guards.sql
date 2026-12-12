ALTER TABLE wikis ADD COLUMN vocabulary_version INTEGER NOT NULL DEFAULT 0;
ALTER TABLE pages ADD COLUMN requires_page_id INTEGER NOT NULL DEFAULT 0;

-- A former address which is a live slug again may have changed hands.
-- Include replacements that have since become redirects themselves.
WITH moves AS (
    SELECT c.wiki_id, p.value ->> 'moved_from' AS slug
    FROM changes c, json_each(c.result, '$.pages') p
    WHERE p.value ->> 'moved_from' IS NOT NULL
), replacements AS (
    SELECT c.wiki_id, w.value ->> 'page' AS slug
    FROM changes c, json_each(c.result, '$.warnings') w
    WHERE w.value ->> 'code' = 'redirect_replaced'
)
UPDATE pages SET requires_page_id = 1
WHERE (wiki_id, slug) IN (SELECT * FROM moves UNION SELECT * FROM replacements)
   OR (wiki_id, id) IN (
       SELECT wiki_id, page_id FROM page_redirects
       WHERE (wiki_id, slug) IN (
           SELECT * FROM replacements UNION
           SELECT wiki_id, slug FROM moves GROUP BY wiki_id, slug HAVING count(*) > 1
       )
   );

-- The engine installs the new owner before removing the old redirect.
-- Returning to the same page's old address is safe.
CREATE TRIGGER protect_reassigned_page AFTER DELETE ON page_redirects
BEGIN
    UPDATE pages SET requires_page_id = 1
    WHERE wiki_id = OLD.wiki_id AND slug = OLD.slug AND id <> OLD.page_id;
END;
