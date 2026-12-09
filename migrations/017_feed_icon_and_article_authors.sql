ALTER TABLE feeds.subscriptions
    ADD COLUMN icon_url text NOT NULL DEFAULT '';

ALTER TABLE articles.entries
    ADD COLUMN author_names text NOT NULL DEFAULT '';
