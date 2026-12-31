package postgres

import (
	"context"
	"database/sql"
	"errors"
	"rss-reader/internal/articles"
	"time"
)

// Store persists articles in the articles database.
type Store struct{ db *sql.DB }

// New creates an article store.
func New(db *sql.DB) *Store { return &Store{db: db} }

// Save inserts or updates an article while preserving its reading state.
func (s *Store) Save(ctx context.Context, a articles.Article) error {
	a, err := articles.NormalizeForSave(a)
	if err != nil {
		return err
	}
	hasPublished := !a.PublishedAt.IsZero()
	if !hasPublished {
		a.PublishedAt = time.Now()
	}
	_, err = s.db.ExecContext(
		ctx,
		`INSERT INTO articles.entries (
			source_id, external_id, source_name, url, title, body_text, body_html, published_at, thumbnail_url, author_names
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $10, $11)
		ON CONFLICT (source_id, external_id) DO UPDATE SET
			source_name = EXCLUDED.source_name,
			url = EXCLUDED.url,
			title = EXCLUDED.title,
			body_text = EXCLUDED.body_text,
			body_html = EXCLUDED.body_html,
			thumbnail_url = EXCLUDED.thumbnail_url,
			author_names = EXCLUDED.author_names,
			published_at = CASE WHEN $9 THEN EXCLUDED.published_at ELSE entries.published_at END,
			deleted_at = CASE WHEN EXCLUDED.source_id = 0 THEN NULL ELSE entries.deleted_at END
		WHERE (entries.source_name, entries.url, entries.title, entries.body_text, entries.body_html, entries.thumbnail_url, entries.author_names)
			IS DISTINCT FROM (EXCLUDED.source_name, EXCLUDED.url, EXCLUDED.title, EXCLUDED.body_text, EXCLUDED.body_html, EXCLUDED.thumbnail_url, EXCLUDED.author_names)
			OR ($9 AND entries.published_at IS DISTINCT FROM EXCLUDED.published_at)
			OR (EXCLUDED.source_id = 0 AND entries.deleted_at IS NOT NULL)`,
		a.SourceID,
		a.ExternalID,
		a.SourceName,
		a.URL,
		a.Title,
		a.BodyText,
		a.BodyHTML,
		a.PublishedAt,
		hasPublished,
		a.ThumbnailURL,
		a.AuthorNames,
	)
	return err
}

const columns = `e.id,e.source_id,e.external_id,e.source_name,e.url,e.title,e.body_text,e.body_html,e.published_at,e.is_read,
 EXISTS (SELECT 1 FROM articles.favorites fav WHERE fav.article_id=e.id),
 COALESCE(f.body_html,''),COALESCE(f.body_text,''),COALESCE(f.source_url,''),f.fetched_at,e.full_fetch_error,e.author_names`
const fullContentJoin = ` LEFT JOIN articles.full_contents f ON f.article_id=e.id`

func scan(row interface{ Scan(...any) error }) (articles.Article, error) {
	var a articles.Article
	err := row.Scan(
		&a.ID,
		&a.SourceID,
		&a.ExternalID,
		&a.SourceName,
		&a.URL,
		&a.Title,
		&a.BodyText,
		&a.BodyHTML,
		&a.PublishedAt,
		&a.IsRead,
		&a.Favorite,
		&a.FullBodyHTML,
		&a.FullBodyText,
		&a.FullSourceURL,
		&a.FullFetchedAt,
		&a.FullFetchError,
		&a.AuthorNames,
	)
	return a, err
}

// Get returns an article that has not been deleted.
func (s *Store) Get(ctx context.Context, id int64) (articles.Article, error) {
	return scan(s.db.QueryRowContext(ctx, `SELECT `+columns+` FROM articles.entries e`+fullContentJoin+` WHERE e.id=$1 AND e.deleted_at IS NULL`, id))
}

// Open marks an article as read and reports whether that changed its state.
func (s *Store) Open(ctx context.Context, id int64) (_ articles.Article, _ bool, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return articles.Article{}, false, err
	}
	defer func() {
		if rollbackErr := tx.Rollback(); !errors.Is(rollbackErr, sql.ErrTxDone) {
			err = errors.Join(err, rollbackErr)
		}
	}()

	result, err := tx.ExecContext(ctx, `UPDATE articles.entries SET is_read=true
		WHERE id=$1 AND deleted_at IS NULL AND NOT is_read`, id)
	if err != nil {
		return articles.Article{}, false, err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return articles.Article{}, false, err
	}
	article, err := scan(tx.QueryRowContext(ctx, `SELECT `+columns+` FROM articles.entries e`+fullContentJoin+
		` WHERE e.id=$1 AND e.deleted_at IS NULL`, id))
	if err != nil {
		return articles.Article{}, false, err
	}
	return article, count > 0, tx.Commit()
}

// SetState updates the read or favorite state of an article.
func (s *Store) SetState(ctx context.Context, id int64, kind string, value bool) error {
	switch kind {
	case "favorite":
		return s.setFavorite(ctx, id, value)
	case "read":
	default:
		return errors.New("unknown state")
	}
	result, err := s.db.ExecContext(
		ctx,
		`UPDATE articles.entries SET is_read=$2 WHERE id=$1 AND deleted_at IS NULL`,
		id,
		value,
	)
	return affected(result, err)
}

// setFavorite registers or removes a favorite for an existing article.
func (s *Store) setFavorite(ctx context.Context, id int64, value bool) (err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if rollbackErr := tx.Rollback(); !errors.Is(rollbackErr, sql.ErrTxDone) {
			err = errors.Join(err, rollbackErr)
		}
	}()

	// Serialize favorite changes with bulk read and article deletion.
	var lockedID int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM articles.entries
		WHERE id=$1 AND deleted_at IS NULL FOR UPDATE`, id).Scan(&lockedID); err != nil {
		return err
	}
	if value {
		_, err = tx.ExecContext(ctx, `INSERT INTO articles.favorites (article_id) VALUES ($1)
			ON CONFLICT DO NOTHING`, id)
	} else {
		_, err = tx.ExecContext(ctx, `DELETE FROM articles.favorites WHERE article_id=$1`, id)
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

// MarkRead marks the specified non-deleted, non-favorite articles as read.
func (s *Store) MarkRead(ctx context.Context, ids []int64) (_ int64, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() {
		if rollbackErr := tx.Rollback(); !errors.Is(rollbackErr, sql.ErrTxDone) {
			err = errors.Join(err, rollbackErr)
		}
	}()

	// Check favorites after acquiring entry locks so concurrent registrations
	// are visible to the update.
	if _, err := tx.ExecContext(ctx, `SELECT id FROM articles.entries
		WHERE id=ANY($1::bigint[]) ORDER BY id FOR UPDATE`, ids); err != nil {
		return 0, err
	}
	result, err := tx.ExecContext(ctx, `UPDATE articles.entries SET is_read=true
		WHERE id=ANY($1::bigint[]) AND deleted_at IS NULL AND NOT is_read
		AND NOT EXISTS (SELECT 1 FROM articles.favorites fav WHERE fav.article_id=entries.id)`, ids)
	if err != nil {
		return 0, err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	return count, tx.Commit()
}

func affected(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// Delete marks an article as deleted.
func (s *Store) Delete(ctx context.Context, id int64) error {
	r, e := s.db.ExecContext(ctx, `UPDATE articles.entries SET deleted_at=now() WHERE id=$1 AND deleted_at IS NULL`, id)
	return affected(r, e)
}

// UnreadByFeed returns unread counts grouped by source ID, including manual articles at ID 0.
func (s *Store) UnreadByFeed(ctx context.Context) (counts map[int64]int, err error) {
	rows, err := s.db.QueryContext(ctx, `SELECT source_id, count(*) FROM articles.entries
		WHERE deleted_at IS NULL AND NOT is_read GROUP BY source_id`)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	counts = make(map[int64]int)
	for rows.Next() {
		var id int64
		var count int
		if err := rows.Scan(&id, &count); err != nil {
			return nil, err
		}
		counts[id] = count
	}
	return counts, rows.Err()
}

// Ping checks connectivity to the article database.
func (s *Store) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }
