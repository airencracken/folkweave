// SPDX-License-Identifier: AGPL-3.0-or-later

package folkweave

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

// GET /api/v1/for-you lists replies the member has not dealt with, for
// Overlook's Today page: on their own posts, and in discussions they follow.
// It reads what the Replies page reads and changes nothing. A reply leaves
// when the member marks Replies seen or answers later in the same
// discussion, and after forYouAge it waits only on the Replies page: a member
// who never marks Replies seen would otherwise get every reply ever written.
const (
	forYouDefault = 10
	forYouMax     = 20
	forYouAge     = 14 * 24 * time.Hour
	forYouAbout   = 120
)

// forYouItem has the same shape in every Comfyware app that serves this
// route. It carries IDs, not addresses: the caller knows where Folkweave is.
type forYouItem struct {
	// Kind is "reply" for one on the member's own post, or "followed".
	Kind string `json:"kind"`
	ID   int64  `json:"id"`
	// Page is the post the reply is on.
	Page  int64     `json:"page_id"`
	From  string    `json:"from"`
	Text  string    `json:"text"`
	About string    `json:"about"`
	At    time.Time `json:"at"`
}

type forYouPage struct {
	Items []forYouItem `json:"items"`
	More  bool         `json:"more"`
}

func (s *Store) forYou(ctx context.Context, user int64, limit int, now time.Time) (forYouPage, error) {
	page := forYouPage{Items: []forYouItem{}}
	rows, err := s.db.QueryContext(ctx, followedReplies+`
SELECT r.id,r.post_id,u.name,r.body,r.created_at,p.body,p.user_id=?
FROM following f JOIN replies r ON r.post_id=f.post_id
JOIN users u ON u.id=r.user_id JOIN posts p ON p.id=r.post_id
CROSS JOIN progress
WHERE r.user_id<>? AND r.id>f.after_reply_id AND r.id>progress.seen AND r.created_at>=?
 AND NOT EXISTS(SELECT 1 FROM replies answer WHERE answer.post_id=r.post_id AND answer.user_id=? AND answer.id>r.id)
ORDER BY r.id DESC LIMIT ?`, user, user, user, user, user, user, now.Add(-forYouAge).UnixMilli(), user, limit+1)
	if err != nil {
		return page, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		item := forYouItem{Kind: "followed"}
		var body, post string
		var created int64
		var own bool
		if err := rows.Scan(&item.ID, &item.Page, &item.From, &body, &created, &post, &own); err != nil {
			return page, err
		}
		if own {
			item.Kind = "reply"
		}
		item.Text, item.About = excerpt(body, timelineExcerpt), excerpt(post, forYouAbout)
		item.At = time.UnixMilli(created).UTC().Truncate(time.Second)
		page.Items = append(page.Items, item)
	}
	if page.More = len(page.Items) > limit; page.More {
		page.Items = page.Items[:limit]
	}
	return page, rows.Err()
}

func (a *App) apiForYou(w http.ResponseWriter, r *http.Request) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	limit, ok := queryLimit(q, forYouDefault, forYouMax)
	if err != nil || !ok || len(q) > 1 || (len(q) == 1 && !q.Has("limit")) {
		a.problems.Write(w, r, http.StatusBadRequest, "Choose a limit from 1 to 20, and nothing else.", nil)
		return
	}
	page, err := a.store.forYou(r.Context(), state(r).User.ID, limit, time.Now())
	if err != nil {
		a.fail(w, r, err)
		return
	}
	a.json(w, page)
}
