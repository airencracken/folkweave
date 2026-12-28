// SPDX-License-Identifier: AGPL-3.0-or-later

package folkweave

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

const (
	sharedMax  = 20
	sharedText = 1200
	// sharedSpan leaves room for a week in which the clocks change.
	sharedSpan = 8 * 24 * time.Hour
)

// sharedItem is one post in GET /api/v1/shared. Comfyware apps that serve this
// route share its shape, and it carries IDs, not addresses.
type sharedItem struct {
	Kind   string        `json:"kind"`
	ID     int64         `json:"id"`
	Page   int64         `json:"page_id"`
	From   string        `json:"from"`
	Text   string        `json:"text"`
	Photos []sharedPhoto `json:"photos,omitempty"`
	Event  *sharedEvent  `json:"event,omitempty"`
	At     time.Time     `json:"at"`
}

// sharedPhoto is at /photos/ID.
type sharedPhoto struct {
	ID     string `json:"id"`
	Alt    string `json:"alt"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

type sharedEvent struct {
	Title  string    `json:"title"`
	Place  string    `json:"place,omitempty"`
	Starts time.Time `json:"starts_at"`
	Ends   time.Time `json:"ends_at"`
}

type sharedItems struct {
	Items []sharedItem `json:"items"`
	More  bool         `json:"more"`
}

// sharedWindow reads which stretch of time to look at. The caller names both ends,
// so what a week is stays its business.
func sharedWindow(raw string) (from, until time.Time, limit int, ok bool) {
	values, err := url.ParseQuery(raw)
	if err != nil || len(values["from"]) != 1 || len(values["until"]) != 1 || len(values["limit"]) > 1 {
		return from, until, 0, false
	}
	from, fromErr := time.Parse(time.RFC3339, values.Get("from"))
	until, untilErr := time.Parse(time.RFC3339, values.Get("until"))
	limit = sharedMax
	if values.Has("limit") {
		limit, err = strconv.Atoi(values.Get("limit"))
		if err != nil || limit < 1 || limit > sharedMax || strconv.Itoa(limit) != values.Get("limit") {
			return from, until, 0, false
		}
	}
	values.Del("from")
	values.Del("until")
	values.Del("limit")
	ok = errors.Join(fromErr, untilErr) == nil && len(values) == 0 && from.Year() >= 2000 && until.Year() < 10000 &&
		until.After(from) && until.Sub(from) <= sharedSpan
	return from, until, limit, ok
}

// sharedBetween lists the posts from from up to until, newest first. Reposts
// are left out: they show something again, and may be of any age.
func (s *Store) sharedBetween(ctx context.Context, viewer int64, from, until time.Time, limit int) (sharedItems, error) {
	list := sharedItems{Items: []sharedItem{}}
	posts, more, err := s.loadPostPage(ctx, viewer, postSelect+` WHERE p.created_at>=? AND p.created_at<? AND coalesce(p.repost_kind,'')=''
 ORDER BY p.created_at DESC,p.id DESC LIMIT ?`, viewer, from.UnixMilli(), until.UnixMilli(), limit+1)
	if err != nil {
		return list, err
	}
	list.More = more || len(posts) > limit
	for _, post := range posts[:min(limit, len(posts))] {
		item := sharedItem{Kind: "post", ID: post.ID, Page: post.ID, From: post.Author.Name, Text: excerpt(post.Body, sharedText), At: post.Created.UTC().Truncate(time.Second)}
		if item.Text == "" && post.Poll != nil {
			item.Text = excerpt(post.Poll.Question, sharedText)
		}
		for _, photo := range post.Photos {
			item.Photos = append(item.Photos, sharedPhoto{ID: photo.ID, Alt: photo.Alt, Width: photo.Width, Height: photo.Height})
		}
		if e := post.Event; e != nil {
			item.Event = &sharedEvent{Title: e.Title, Place: e.Place, Starts: e.Start.UTC(), Ends: e.End.UTC()}
		}
		list.Items = append(list.Items, item)
	}
	return list, nil
}

// apiShared lists what was posted in a stretch of time, for Overlook's Sunday
// paper. It marks nothing as seen.
func (a *App) apiShared(w http.ResponseWriter, r *http.Request) {
	from, until, limit, ok := sharedWindow(r.URL.RawQuery)
	if !ok {
		a.problems.Write(w, r, http.StatusBadRequest, "Give from and until as times such as 2026-12-20T08:00:00Z, at most 8 days apart, and optionally a limit from 1 to 20.", nil)
		return
	}
	list, err := a.store.sharedBetween(r.Context(), state(r).User.ID, from, until, limit)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	a.json(w, list)
}
