-- The old application must be stopped before this migration.
LOCK TABLE articles.entries IN ACCESS EXCLUSIVE MODE;
LOCK TABLE articles.favorites IN SHARE ROW EXCLUSIVE MODE;

DO $$
BEGIN
    IF EXISTS (
        SELECT 1
        FROM articles.entries e
        LEFT JOIN articles.favorites f ON f.article_id = e.id
        WHERE e.favorite IS DISTINCT FROM (f.article_id IS NOT NULL)
    ) THEN
        RAISE EXCEPTION 'legacy favorite flags differ from articles.favorites';
    END IF;
END;
$$;

DROP TRIGGER sync_inserted_favorite ON articles.entries;
DROP TRIGGER sync_updated_favorite ON articles.entries;
DROP FUNCTION articles.sync_legacy_favorite();

ALTER TABLE articles.entries DROP COLUMN favorite;
