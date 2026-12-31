package postgres

import (
	"context"
	"errors"
	"fmt"
	"math"
	"rss-reader/internal/articles"
	"slices"
	"strings"
)

const pageSize = 20

const (
	favoriteExists = `EXISTS (SELECT 1 FROM articles.favorites fav WHERE fav.article_id=entries.id)`
	listColumns    = `id,source_id,source_name,url,title,published_at,is_read,` + favoriteExists + `,thumbnail_url`
)

// Search returns list metadata and the total number of matches. Get loads an article's body.
func (s *Store) Search(ctx context.Context, q articles.Query) (r articles.Result, err error) {
	r = articles.Result{Page: q.Page}
	if r.Page < 1 {
		r.Page = 1
	}

	// Escape LIKE metacharacters so user queries are literal substring searches.
	pattern := "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(strings.TrimSpace(q.Text)) + "%"
	where := ` WHERE deleted_at IS NULL
		AND (
			$1 = '%%' OR title ILIKE $1 OR body_text ILIKE $1
			OR EXISTS (
				SELECT 1 FROM articles.full_contents f
				WHERE f.article_id = entries.id AND f.body_text ILIKE $1
			)
		)
		AND ($2::bigint = 0 OR source_id = $2)
		AND ($4::bigint[] IS NULL OR source_id = ANY($4::bigint[]))
		AND (
			$3 = ''
			OR ($3 = 'unread' AND NOT is_read)
			OR ($3 = 'read' AND is_read)
			OR ($3 = 'favorites' AND ` + favoriteExists + `)
			OR ($3 = 'unread-favorites' AND NOT is_read AND ` + favoriteExists + `)
		)`
	args := []any{pattern, q.FeedID, q.View, q.FeedIDs}

	history := q.View == "history"
	forwardOnly := q.ForwardOnly && !q.BeforeAnchor
	if history {
		where += " AND last_opened_at IS NOT NULL"
		args[2] = ""
	}

	descending := q.NewestFirst != (q.AnchorID > 0 && q.BeforeAnchor)
	direction, compare := " ASC", ">"
	if descending {
		direction, compare = " DESC", "<"
	}
	// Use a matching tuple for ordering and cursor comparisons. Reversing a
	// page reverses every key, including the read-state group.
	rank := ""
	keys := []string{"published_at", "id"}
	if q.View == "favorites" {
		rank = "is_read"
		if q.NewestFirst {
			rank = "(NOT is_read)"
		}
		keys = append([]string{rank}, keys...)
	}
	order := strings.Join(keys, direction+", ") + direction
	offset := 0
	limit := pageSize
	switch {
	case history:
		order = "last_opened_at DESC, id DESC"
		if !forwardOnly {
			if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM articles.entries"+where, args...).Scan(&r.Total); err != nil {
				return r, err
			}
		}
		if !q.HistoryBefore.IsZero() && q.AnchorID > 0 {
			where += " AND (last_opened_at,id) < ($5,$6)"
			args = append(args, q.HistoryBefore, q.AnchorID)
		}
		limit++
	case q.AnchorID > 0:
		cursorColumns := strings.Join(keys, ",")
		boundary := "(" + cursorColumns + ") " + compare
		if q.AnchorPublishedAt.IsZero() {
			// Older links carry only the boundary article ID.
			boundary += " (SELECT " + cursorColumns + " FROM articles.entries WHERE id=$5)"
			args = append(args, q.AnchorID)
		} else {
			args = append(args, q.AnchorPublishedAt, q.AnchorID)
			switch {
			case rank == "":
				boundary += " ($5,$6)"
			case q.AnchorRead == nil:
				// Compatibility with links created before the read-state cursor.
				boundary += " (SELECT " + rank + ",$5::timestamptz,id FROM articles.entries WHERE id=$6)"
			default:
				anchorRank := *q.AnchorRead
				if q.NewestFirst {
					anchorRank = !anchorRank
				}
				boundary += " ($7,$5,$6)"
				args = append(args, anchorRank)
			}
		}
		if forwardOnly {
			limit++
		} else {
			var onRequestedSide, onOtherSide int
			count := "SELECT count(*), count(*) FILTER (WHERE " + boundary + "), count(*) FILTER (WHERE NOT (" + boundary + "))"
			if err := s.db.QueryRowContext(ctx, count+" FROM articles.entries"+where, args...).Scan(&r.Total, &onRequestedSide, &onOtherSide); err != nil {
				return r, err
			}
			r.HasPrevious, r.HasNext = onOtherSide > 0, onRequestedSide > pageSize
			if q.BeforeAnchor {
				r.HasPrevious, r.HasNext = r.HasNext, r.HasPrevious
			}
		}
		where += " AND " + boundary
	case forwardOnly:
		if r.Page-1 > math.MaxInt/pageSize {
			return r, nil
		}
		offset = (r.Page - 1) * pageSize
		limit++
	default:
		if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM articles.entries`+where, args...).Scan(&r.Total); err != nil {
			return r, err
		}
		r.Pages = max(1, (r.Total+pageSize-1)/pageSize)
		r.Page = min(r.Page, r.Pages)
		r.HasPrevious, r.HasNext = r.Page > 1, r.Page < r.Pages
		offset = (r.Page - 1) * pageSize
	}

	args = append(args, limit, offset)
	projection := listColumns
	if history {
		projection += ",last_opened_at"
	}
	paging := fmt.Sprintf(" LIMIT $%d OFFSET $%d", len(args)-1, len(args))
	rows, err := s.db.QueryContext(ctx, `SELECT `+projection+` FROM articles.entries`+where+` ORDER BY `+order+paging, args...) // #nosec G202 -- SQL uses fixed fragments and generated placeholder indexes; user values are bound.
	if err != nil {
		return r, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()

	for rows.Next() {
		var a articles.Article
		dest := []any{
			&a.ID,
			&a.SourceID,
			&a.SourceName,
			&a.URL,
			&a.Title,
			&a.PublishedAt,
			&a.IsRead,
			&a.Favorite,
			&a.ThumbnailURL,
		}
		if history {
			dest = append(dest, &a.LastOpenedAt)
		}
		if err := rows.Scan(dest...); err != nil {
			return r, err
		}
		r.Items = append(r.Items, a)
	}

	if limit > pageSize && len(r.Items) > pageSize {
		r.HasNext = true
		r.Items = r.Items[:pageSize]
	}
	if !history && q.AnchorID > 0 && q.BeforeAnchor {
		slices.Reverse(r.Items)
	}
	return r, rows.Err()
}
