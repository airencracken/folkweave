package folkweave

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"
)

const maxPins = 5

type pinnedPost struct {
	ID    int64
	Label string
}

// pinnedQuery starts from the few pins; CROSS JOIN keeps SQLite from walking
// every post to find them.
const pinnedQuery = `SELECT p.id,substr(p.body,1,400)
FROM pinned_posts pin CROSS JOIN posts p ON p.id=pin.post_id
ORDER BY pin.pinned_at DESC, p.id DESC LIMIT ?`

func (s *Store) pinnedPosts(ctx context.Context) ([]pinnedPost, error) {
	rows, err := s.db.QueryContext(ctx, pinnedQuery, maxPins)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var posts []pinnedPost
	for rows.Next() {
		var post pinnedPost
		var body string
		if err := rows.Scan(&post.ID, &body); err != nil {
			return nil, err
		}
		text := []rune(strings.Join(strings.Fields(body), " "))
		switch {
		case len(text) == 0:
			post.Label = "Open pinned post"
		case len(text) > 100:
			post.Label = string(text[:100]) + "…"
		default:
			post.Label = string(text)
		}
		posts = append(posts, post)
	}
	return posts, rows.Err()
}

func (s *Store) pinPost(ctx context.Context, actor, post int64, pin bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := requireUser(ctx, tx, actor, true); err != nil {
		return err
	}
	var id int64
	if err := tx.QueryRowContext(ctx, "SELECT id FROM posts WHERE id=?", post).Scan(&id); err != nil {
		return err
	}
	if pin {
		var count int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM pinned_posts WHERE post_id<>?", id).Scan(&count); err != nil {
			return err
		}
		if count >= maxPins {
			return fmt.Errorf("remove a pin before adding another: %w", ErrConflict)
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO pinned_posts VALUES(?,?) ON CONFLICT(post_id) DO NOTHING", id, time.Now().UnixMilli()); err != nil {
			return err
		}
	} else if _, err := tx.ExecContext(ctx, "DELETE FROM pinned_posts WHERE post_id=?", id); err != nil {
		return err
	}
	return tx.Commit()
}

func (a *App) pinPost(w http.ResponseWriter, r *http.Request) {
	id, err := routeID(r)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	values := r.PostForm["pin"]
	if len(values) != 1 || values[0] != "true" && values[0] != "false" {
		a.fail(w, r, ErrInvalid)
		return
	}
	if err := a.store.pinPost(r.Context(), state(r).User.ID, id, values[0] == "true"); err != nil {
		a.fail(w, r, err)
		return
	}
	a.redirect(w, r, readingLink(fmt.Sprintf("/posts/%d", id), postReturn(r.URL.Query()).URL))
}
