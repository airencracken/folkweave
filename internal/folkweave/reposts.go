package folkweave

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/airencracken/comfylib/token"
)

type Repost struct {
	Kind     string          `json:"kind"`
	PostID   int64           `json:"post_id,omitempty"`
	ReplyID  int64           `json:"reply_id,omitempty"`
	Original *RepostOriginal `json:"original,omitempty"`
}

type RepostOriginal struct {
	AuthorID   int64      `json:"author_id"`
	AuthorName string     `json:"author_name"`
	Body       string     `json:"body"`
	Photos     []Photo    `json:"photos,omitempty"`
	Album      *AlbumCard `json:"album,omitempty"`
	Poll       *Poll      `json:"poll,omitempty"`
	Clips      []Clip     `json:"clips,omitempty"`
}

func (r Repost) URL() string {
	path := fmt.Sprintf("/posts/%d", r.PostID)
	if r.ReplyID != 0 {
		return fmt.Sprintf("%s#reply-%d", path, r.ReplyID)
	}
	return path
}

func (s *Store) loadPostPhotos(ctx context.Context, viewer int64, p *Post) error {
	posts := []Post{*p}
	if err := s.attachMedia(ctx, viewer, posts); err != nil {
		return err
	}
	*p = posts[0]
	return nil
}

// mediaSource is the post whose photos and album card a timeline entry
// shows: its own, or the original's for a repost of a post. Zero means none.
func mediaSource(p Post) int64 {
	switch {
	case p.Repost == nil:
		return p.ID
	case p.Repost.Kind == "post" && p.Repost.Original != nil:
		return p.Repost.PostID
	}
	return 0
}

// photoListQuery lists the photos of the posts in a JSON array. The
// photos_listing index covers it, so SQLite never reads the photo bytes.
const photoListQuery = `SELECT post_id,id,alt,width,height FROM photos
 WHERE post_id IN (SELECT value FROM json_each(?)) ORDER BY post_id,position`

// attachMedia fills in photos, album cards and polls for a page of posts with
// a fixed number of queries, however many posts the page has.
func (s *Store) attachMedia(ctx context.Context, viewer int64, posts []Post) error {
	ids := make([]int64, 0, len(posts))
	for _, p := range posts {
		if id := mediaSource(p); id != 0 {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	list, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	photos := map[int64][]Photo{}
	rows, err := s.db.QueryContext(ctx, photoListQuery, string(list))
	if err != nil {
		return err
	}
	for rows.Next() {
		var postID int64
		var photo Photo
		if err := rows.Scan(&postID, &photo.ID, &photo.Alt, &photo.Width, &photo.Height); err != nil {
			_ = rows.Close()
			return err
		}
		photos[postID] = append(photos[postID], photo)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	now := time.Now()
	albums, err := s.albumCards(ctx, string(list), now)
	if err != nil {
		return err
	}
	polls, err := s.polls(ctx, viewer, string(list), now)
	if err != nil {
		return err
	}
	clips, err := s.clipLists(ctx, string(list))
	if err != nil {
		return err
	}
	for i := range posts {
		id := mediaSource(posts[i])
		if id == 0 {
			continue
		}
		found := photos[id]
		if found == nil {
			found = []Photo{}
		}
		videos := clips[id]
		if videos == nil {
			videos = []Clip{}
		}
		if posts[i].Repost == nil {
			posts[i].Photos, posts[i].Album = found, albums[id]
			posts[i].Poll, posts[i].Clips = polls[id], videos
		} else {
			posts[i].Repost.Original.Photos, posts[i].Repost.Original.Album = found, albums[id]
			posts[i].Repost.Original.Poll, posts[i].Repost.Original.Clips = polls[id], clips[id]
		}
	}
	return nil
}

// CreateRepost puts a reference on the timeline. Repeating the action opens
// the member's existing repost, leaving its date and discussion intact.
func (s *Store) CreateRepost(ctx context.Context, actor, source int64, reply bool) (int64, error) {
	kind, column := "post", "repost_post_id"
	lookup := "SELECT user_id FROM posts WHERE id=? AND repost_kind IS NULL"
	if reply {
		kind, column = "reply", "repost_reply_id"
		lookup = "SELECT user_id FROM replies WHERE id=?"
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if err := requireUser(ctx, tx, actor, false); err != nil {
		return 0, err
	}
	var author int64
	if err := tx.QueryRowContext(ctx, lookup, source).Scan(&author); err != nil {
		return 0, err
	}
	if author == actor {
		return 0, ErrForbidden
	}

	var id int64
	err = tx.QueryRowContext(ctx, "SELECT id FROM posts WHERE user_id=? AND "+column+"=?", actor, source).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	key, print := token.New()
	insert := "INSERT INTO posts(user_id,body,created_at,submission_key,fingerprint,repost_kind," + column + ") VALUES(?,'',?,?,?,?,?) RETURNING id"
	if err := tx.QueryRowContext(ctx, insert, actor, time.Now().UnixMilli(), key, print, kind, source).Scan(&id); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

func (a *App) repost(reply bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		source, err := routeID(r)
		if err != nil {
			a.fail(w, r, err)
			return
		}
		id, err := a.store.CreateRepost(r.Context(), state(r).User.ID, source, reply)
		if err != nil {
			a.fail(w, r, err)
			return
		}
		a.redirect(w, r, Post{ID: id}.URL())
	}
}
