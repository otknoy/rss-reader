// Package postgres implements PostgreSQL persistence for subscriptions.
package postgres

import (
	"context"
	"database/sql"
)

// Inspect returns a bounded page of raw records from a feed-owned table.
func (s *Store) Inspect(ctx context.Context, table string, limit, offset int64) ([]byte, error) {
	var query, order string
	switch table {
	case "subscriptions":
		query = `SELECT id, url, title, active, checked_at, last_error, created_at,
			ttl_minutes, next_fetch_at, last_success_at, etag, last_modified, folder_id, icon_url
			FROM feeds.subscriptions ORDER BY id DESC LIMIT $1 OFFSET $2`
		order = "id DESC"
	case "folders":
		query = "SELECT id, name, sort_position FROM feeds.folders ORDER BY id DESC LIMIT $1 OFFSET $2"
		order = "id DESC"
	case "closed_folders":
		query = "SELECT folder_id FROM feeds.closed_folders ORDER BY folder_id NULLS FIRST LIMIT $1 OFFSET $2"
		order = "folder_id NULLS FIRST"
	default:
		return nil, sql.ErrNoRows
	}
	var data []byte
	err := s.db.QueryRowContext(
		ctx,
		"SELECT COALESCE(jsonb_agg(t ORDER BY "+order+"), '[]'::jsonb) FROM ("+query+") AS t",
		limit,
		offset,
	).Scan(&data)
	return data, err
}
