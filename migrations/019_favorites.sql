-- Prevent legacy favorite updates between the backfill and trigger installation.
LOCK TABLE articles.entries IN SHARE ROW EXCLUSIVE MODE;

CREATE TABLE articles.favorites (
    article_id bigint PRIMARY KEY REFERENCES articles.entries(id) ON DELETE CASCADE,
    added_at timestamptz NOT NULL DEFAULT now()
);

INSERT INTO articles.favorites (article_id)
SELECT id FROM articles.entries WHERE favorite;

GRANT SELECT, INSERT, DELETE ON articles.favorites TO articles_app;

-- Keep writes from older application versions compatible with the new table.
CREATE FUNCTION articles.sync_legacy_favorite() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.favorite THEN
        INSERT INTO articles.favorites (article_id) VALUES (NEW.id)
        ON CONFLICT DO NOTHING;
    ELSE
        DELETE FROM articles.favorites WHERE article_id = NEW.id;
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER sync_inserted_favorite
AFTER INSERT ON articles.entries
FOR EACH ROW WHEN (NEW.favorite)
EXECUTE FUNCTION articles.sync_legacy_favorite();

CREATE TRIGGER sync_updated_favorite
AFTER UPDATE OF favorite ON articles.entries
FOR EACH ROW WHEN (OLD.favorite IS DISTINCT FROM NEW.favorite)
EXECUTE FUNCTION articles.sync_legacy_favorite();
