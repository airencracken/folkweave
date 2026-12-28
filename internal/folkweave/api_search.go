// SPDX-License-Identifier: AGPL-3.0-or-later

package folkweave

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// searchItem has the same shape in every Comfyware app that serves
// GET /api/v1/search. It carries IDs, not addresses: the caller knows where
// Folkweave is.
type searchItem struct {
	// Kind is "post", "reply" or "photo".
	Kind string `json:"kind"`
	// ID is the reply's for a reply, and the post's otherwise.
	ID int64 `json:"id"`
	// Page is the post the match is on.
	Page int64  `json:"page_id"`
	From string `json:"from"`
	Text string `json:"text"`
	// Photo is the photo whose description matched.
	Photo string    `json:"photo,omitempty"`
	At    time.Time `json:"at"`
}

type searchItems struct {
	Items []searchItem `json:"items"`
	More  bool         `json:"more"`
}

// searchFor is the first limit results of the Search page for query.
func (s *Store) searchFor(ctx context.Context, viewer int64, query string, limit int) (searchItems, error) {
	list := searchItems{Items: []searchItem{}}
	page, err := s.search(ctx, viewer, searchFilter{Query: query}, "")
	if err != nil {
		return list, err
	}
	list.More = page.Next != "" || len(page.Hits) > limit
	for _, hit := range page.Hits[:min(limit, len(page.Hits))] {
		item := searchItem{Kind: "post", ID: hit.position[1], Page: hit.position[1], From: hit.Author,
			Text: excerpt(hit.Text, timelineExcerpt), At: time.UnixMilli(hit.position[0]).UTC().Truncate(time.Second)}
		switch hit.position[2] {
		case replyMatch:
			item.Kind, item.ID = "reply", hit.position[3]
		case photoMatch:
			item.Kind, item.Photo = "photo", hit.PhotoID
		}
		list.Items = append(list.Items, item)
	}
	return list, nil
}

// apiSearch finds what the Search page finds. What was asked is never logged,
// so no error carries it.
func (a *App) apiSearch(w http.ResponseWriter, r *http.Request) {
	const invalid = "Search for 1 to 120 characters, once, with a limit from 1 to 20 and nothing else."
	q, err := url.ParseQuery(r.URL.RawQuery)
	limit, ok := queryLimit(q, forYouDefault, forYouMax)
	q.Del("limit")
	if err != nil || !ok || len(q) != 1 || len(q["q"]) != 1 || strings.TrimSpace(q.Get("q")) == "" {
		a.problems.Write(w, r, http.StatusBadRequest, invalid, nil)
		return
	}
	list, err := a.store.searchFor(r.Context(), state(r).User.ID, q.Get("q"), limit)
	if errors.Is(err, ErrInvalid) {
		a.problems.Write(w, r, http.StatusBadRequest, invalid, nil)
		return
	}
	if err != nil {
		a.fail(w, r, err)
		return
	}
	a.json(w, list)
}
