// SPDX-License-Identifier: AGPL-3.0-or-later

package folkweave

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// GET /api/v1/timeline is a small summary of the newest posts for widgets,
// such as Overlook's: short plain text, counts instead of contents, and
// paths for one preview image. Everything in it is already in
// /api/v1/posts; this shape just saves a widget from reading whole posts.
const (
	timelineDefault = 5
	timelineMax     = 20
	timelineExcerpt = 280
)

type timelineGroup struct {
	Title string `json:"title"`
	URL   string `json:"url"`
}

type timelineAuthor struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Username string `json:"username"`
}

type timelinePhoto struct {
	Alt       string `json:"alt"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	Path      string `json:"path"`
	Thumbnail string `json:"thumbnail"`
}

type timelineEvent struct {
	Title  string    `json:"title"`
	Starts time.Time `json:"starts_at"`
}

type timelineItem struct {
	ID       int64          `json:"id"`
	URL      string         `json:"url"`
	Kind     string         `json:"kind"`
	Author   timelineAuthor `json:"author"`
	Created  time.Time      `json:"created_at"`
	Edited   bool           `json:"edited"`
	Text     string         `json:"text"`
	Photos   int            `json:"photos"`
	Clips    int            `json:"clips"`
	Replies  int            `json:"replies"`
	Poll     bool           `json:"poll"`
	Event    *timelineEvent `json:"event,omitempty"`
	Photo    *timelinePhoto `json:"photo,omitempty"`
	RepostOf string         `json:"repost_of,omitempty"`
}

type timelineSummary struct {
	Group     timelineGroup  `json:"group"`
	Posts     []timelineItem `json:"posts"`
	Generated time.Time      `json:"generated_at"`
}

// excerpt is text as one line of at most limit characters, cut at a word
// boundary when one is near, with an ellipsis when anything was left out.
func excerpt(text string, limit int) string {
	text = strings.Join(strings.Fields(text), " ")
	if utf8.RuneCountInString(text) <= limit {
		return text
	}
	runes := []rune(text)[:limit-1]
	cut := string(runes)
	if space := strings.LastIndexByte(cut, ' '); space > len(cut)*3/4 {
		cut = cut[:space]
	}
	return strings.TrimRight(cut, " ") + "…"
}

// queryLimit reads limit from q, or takes fallback without one.
func queryLimit(q url.Values, fallback, most int) (int, bool) {
	values, ok := q["limit"]
	if !ok {
		return fallback, true
	}
	n, err := strconv.Atoi(values[0])
	if len(values) != 1 || err != nil || n < 1 || n > most || strconv.Itoa(n) != values[0] {
		return 0, false
	}
	return n, true
}

func (a *App) apiTimeline(w http.ResponseWriter, r *http.Request) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	limit, ok := queryLimit(q, timelineDefault, timelineMax)
	if err != nil || !ok {
		a.problems.Write(w, r, http.StatusBadRequest, "Choose a limit from 1 to 20.", nil)
		return
	}
	for key := range q {
		if key != "limit" {
			a.problems.Write(w, r, http.StatusBadRequest, "The timeline takes only a limit.", nil)
			return
		}
	}
	settings, err := a.store.Settings(r.Context())
	if err != nil {
		a.fail(w, r, err)
		return
	}
	page, err := a.store.Posts(r.Context(), state(r).User.ID, "", false, 0)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	base := a.base.String()
	summary := timelineSummary{Group: timelineGroup{Title: settings.Title, URL: base + "/"}, Posts: []timelineItem{}, Generated: time.Now().UTC().Truncate(time.Second)}
	for _, post := range page.Posts[:min(limit, len(page.Posts))] {
		item := timelineItem{ID: post.ID, URL: base + post.URL(), Kind: "post", Created: post.Created, Edited: post.Edited,
			Author: timelineAuthor{ID: post.Author.ID, Name: post.Author.Name, Username: post.Author.Username},
			Text:   excerpt(post.Body, timelineExcerpt), Photos: len(post.Photos), Clips: len(post.Clips), Replies: post.ReplyCount, Poll: post.Poll != nil}
		photos := post.Photos
		if post.Repost != nil {
			item.Kind = "repost"
			if original := post.Repost.Original; original != nil {
				item.RepostOf = original.AuthorName
				item.Text = excerpt(original.Body, timelineExcerpt)
				item.Photos, item.Clips, item.Poll, photos = len(original.Photos), len(original.Clips), original.Poll != nil, original.Photos
			}
		}
		if post.Event != nil {
			item.Event = &timelineEvent{Title: post.Event.Title, Starts: post.Event.Start}
		}
		if len(photos) > 0 {
			first := photos[0]
			item.Photo = &timelinePhoto{Alt: first.Alt, Width: first.Width, Height: first.Height, Path: first.URL(), Thumbnail: first.URL() + "?width=320"}
		}
		summary.Posts = append(summary.Posts, item)
	}
	a.json(w, summary)
}
