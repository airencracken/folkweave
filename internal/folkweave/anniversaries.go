package folkweave

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/airencracken/comfylib/displaytime"
)

func anniversaryWindows(day time.Time, firstYear int) [][2]int64 {
	windows := make([][2]int64, 0)
	for year := max(1, firstYear); year < day.Year(); year++ {
		start := time.Date(year, day.Month(), day.Day(), 0, 0, 0, 0, day.Location())
		if start.Month() != day.Month() || start.Day() != day.Day() {
			continue
		}
		end := time.Date(year, day.Month(), day.Day()+1, 0, 0, 0, 0, day.Location())
		windows = append(windows, [2]int64{start.UnixMilli(), end.UnixMilli()})
	}
	return windows
}

// anniversaryQuery reads the posts of each earlier year's day, given as a
// JSON list of [start, end) millisecond ranges. Each range is a search on
// posts_created, so the page reads only those days' posts.
const anniversaryQuery = postSelect + ` WHERE p.id IN (SELECT day.id FROM json_each(?) d
 CROSS JOIN posts day ON day.created_at>=json_extract(d.value,'$[0]') AND day.created_at<json_extract(d.value,'$[1]')
 WHERE day.repost_kind IS NULL) AND (?=0 OR p.id<?)
 ORDER BY p.id DESC LIMIT ?`

func (s *Store) anniversaries(ctx context.Context, viewer, before int64, day time.Time) (PostPage, error) {
	var earliest sql.NullInt64
	if err := s.db.QueryRowContext(ctx, `SELECT min(created_at) FROM posts`).Scan(&earliest); err != nil || !earliest.Valid {
		return PostPage{}, err
	}
	windows := anniversaryWindows(day, time.UnixMilli(earliest.Int64).In(day.Location()).Year())
	if len(windows) == 0 {
		return PostPage{}, nil
	}
	encoded, err := json.Marshal(windows)
	if err != nil {
		return PostPage{}, err
	}
	posts, more, err := s.loadPostPage(ctx, viewer, anniversaryQuery, viewer, string(encoded), before, before, PageSize+1)
	page := PostPage{Posts: posts}
	if err == nil && more {
		page.Next = "/on-this-day?" + url.Values{"day": {day.Format(time.DateOnly)}, "before": {strconv.FormatInt(posts[len(posts)-1].ID, 10)}}.Encode()
	}
	return page, err
}

func (a *App) onThisDay(w http.ResponseWriter, r *http.Request) {
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(values["day"]) > 1 {
		a.fail(w, r, ErrInvalid)
		return
	}
	zone := displaytime.New(preferredTimezone(r)).Location()
	today := time.Now().In(zone).Format(time.DateOnly)
	dayLabel := values.Get("day")
	if dayLabel == "" {
		dayLabel = today
	}
	day, dayErr := time.ParseInLocation(time.DateOnly, dayLabel, zone)
	before, positionErr := readPosition(values, "before", false)
	if dayErr != nil || positionErr != nil || day.Format(time.DateOnly) != dayLabel || dayLabel > today {
		a.fail(w, r, ErrInvalid)
		return
	}
	page, err := a.store.anniversaries(r.Context(), state(r).viewerID(), before, day)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	a.render(w, r, http.StatusOK, Page{View: "on-this-day", Title: "On this day", Feed: page, Anniversary: day.Format("January 2")})
}
