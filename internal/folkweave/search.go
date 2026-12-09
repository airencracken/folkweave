package folkweave

import (
	"context"
	"database/sql/driver"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"modernc.org/sqlite"
)

const searchLength = 120

// SQLite's built-in lower only recognizes ASCII. Fold case in Go so the
// result excerpt and the database match letters the same way.
func init() {
	sqlite.MustRegisterDeterministicScalarFunction("folkweave_lower", 1,
		func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
			text, _ := args[0].(string)
			return strings.ToLower(text), nil
		})
}

const (
	postMatch = iota
	replyMatch
	photoMatch
)

type searchPosition [5]int64 // timestamp, post ID, kind, reply ID, photo position

type searchHit struct {
	position searchPosition
	Author   string
	Text     string
	PhotoID  string
}

func (h searchHit) Kind() string {
	switch h.position[2] {
	case replyMatch:
		return "Reply"
	case photoMatch:
		return "Photo description"
	default:
		return "Post"
	}
}

// Anchor identifies the same result even when newer matches shift its position.
func (h searchHit) Anchor() string {
	return fmt.Sprintf("result-%d-%d-%d-%d", h.position[1], h.position[2], h.position[3], h.position[4])
}

func (h searchHit) URL() string {
	switch h.position[2] {
	case replyMatch:
		return fmt.Sprintf("/posts/%d#reply-%d", h.position[1], h.position[3])
	case photoMatch:
		return photoViewURL(h.position[1], h.PhotoID)
	default:
		return (Post{ID: h.position[1]}).URL()
	}
}

func (h searchHit) ReadingURL(origin string) string {
	if h.position[2] == photoMatch {
		return h.URL()
	}
	return listPostLink(h.URL(), origin, h.Anchor())
}

type searchPage struct {
	searchFilter
	Hits []searchHit
	Next string
}

type searchFilter struct {
	Query, Author, From, Through, Kind string
	Saved                              bool
}

func (f searchFilter) Active() bool {
	f.Saved = false
	return f != (searchFilter{})
}

func (f searchFilter) values() url.Values {
	params := url.Values{}
	for key, value := range map[string]string{
		"q": f.Query, "author": f.Author, "from": f.From, "through": f.Through, "kind": f.Kind,
	} {
		if value != "" {
			params.Set(key, value)
		}
	}
	if f.Saved {
		params.Set("scope", "saved")
	}
	return params
}

func searchDate(day string, inclusiveEnd bool) (int64, error) {
	if day == "" {
		return 0, nil
	}
	date, err := time.Parse(time.DateOnly, day)
	if err != nil || date.Format(time.DateOnly) != day {
		return 0, ErrInvalid
	}
	if inclusiveEnd {
		date = date.AddDate(0, 0, 1)
	}
	// created_at is in milliseconds, like every Folkweave timestamp.
	return date.UnixMilli(), nil
}

func searchBefore(raw string) (searchPosition, error) {
	if len(raw) > 120 {
		return searchPosition{}, ErrInvalid
	}
	data, err := base64.RawURLEncoding.DecodeString(raw)
	var parts []int64
	if err != nil || json.Unmarshal(data, &parts) != nil || len(parts) != 5 || parts[1] < 1 ||
		parts[2] < postMatch || parts[2] > photoMatch || parts[3] < 0 || parts[4] < 0 {
		return searchPosition{}, ErrInvalid
	}
	return searchPosition(parts), nil
}

func (s *Store) search(ctx context.Context, viewer int64, filter searchFilter, before string) (searchPage, error) {
	filter.Query = strings.TrimSpace(filter.Query)
	filter.Author = strings.TrimSpace(filter.Author)
	page := searchPage{searchFilter: filter}
	if (filter.Saved && viewer < 1) || !validText(filter.Query, searchLength, false) || !validText(filter.Author, searchLength, false) {
		return page, ErrInvalid
	}
	if !filter.Active() && before == "" {
		return page, nil
	}
	from, err := searchDate(filter.From, false)
	if err != nil {
		return page, err
	}
	through, err := searchDate(filter.Through, true)
	if err != nil || (filter.From != "" && filter.Through != "" && from >= through) {
		return page, ErrInvalid
	}
	kind, ok := map[string]int{"": -1, "post": postMatch, "reply": replyMatch, "photo": photoMatch}[filter.Kind]
	if !ok {
		return page, ErrInvalid
	}
	var cursor searchPosition
	if before != "" {
		var err error
		cursor, err = searchBefore(before)
		if err != nil || !filter.Active() {
			return page, ErrInvalid
		}
	}
	needle := strings.ToLower(filter.Query)
	rows, err := s.db.QueryContext(ctx, `
WITH eligible_posts AS NOT MATERIALIZED (
 SELECT p.* FROM posts p WHERE (?=0 OR EXISTS (SELECT 1 FROM saved WHERE user_id=? AND post_id=p.id))
), hits(stamp,post_id,kind,reply_id,position,photo_id,author,body) AS (
 SELECT p.created_at,p.id,0,0,0,'',u.name,
        trim(coalesce(ev.title || char(10) || ev.place || char(10),'') || p.body)
 FROM eligible_posts p JOIN users u ON p.user_id=u.id
 LEFT JOIN post_events ev ON ev.post_id=p.id
 WHERE p.repost_kind IS NULL AND instr(folkweave_lower(coalesce(ev.title || char(10) || ev.place || char(10),'') || p.body),?)
 UNION ALL
 SELECT r.created_at,r.post_id,1,r.id,0,'',u.name,r.body
 FROM replies r JOIN users u ON r.user_id=u.id JOIN eligible_posts p ON p.id=r.post_id
 WHERE instr(folkweave_lower(r.body),?)
 UNION ALL
 SELECT p.created_at,p.id,2,0,f.position,f.id,u.name,f.alt
 FROM photos f JOIN eligible_posts p ON f.post_id=p.id JOIN users u ON p.user_id=u.id
 WHERE instr(folkweave_lower(f.alt),?)
)
SELECT stamp,post_id,kind,reply_id,position,photo_id,author,body FROM hits
WHERE (?='' OR (stamp,post_id,kind,reply_id,position) < (?,?,?,?,?))
  AND instr(folkweave_lower(author), ?)
  AND (?='' OR stamp>=?) AND (?='' OR stamp<?)
  AND (?=-1 OR kind=?)
ORDER BY stamp DESC,post_id DESC,kind DESC,reply_id DESC,position DESC LIMIT ?`,
		filter.Saved, viewer, needle, needle, needle, before, cursor[0], cursor[1], cursor[2], cursor[3], cursor[4],
		strings.ToLower(filter.Author), filter.From, from, filter.Through, through, kind, kind, PageSize+1)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		var hit searchHit
		pos := &hit.position
		if err := rows.Scan(&pos[0], &pos[1], &pos[2], &pos[3], &pos[4], &hit.PhotoID, &hit.Author, &hit.Text); err != nil {
			return page, err
		}
		if len(page.Hits) == PageSize {
			data, _ := json.Marshal(page.Hits[PageSize-1].position)
			params := filter.values()
			params.Set("before", base64.RawURLEncoding.EncodeToString(data))
			page.Next = "/search?" + params.Encode()
			break
		}
		if needle != "" {
			hit.Text = searchExcerpt(hit.Text, needle)
		} else {
			runes := []rune(hit.Text)
			hit.Text = string(runes[:min(len(runes), 200)])
		}
		page.Hits = append(page.Hits, hit)
	}
	return page, rows.Err()
}

func searchExcerpt(text, needle string) string {
	folded := strings.ToLower(text)
	offset := strings.Index(folded, needle)
	if offset < 0 {
		return text
	}
	runes := []rune(text)
	match := utf8.RuneCountInString(folded[:offset])
	start := max(0, match-65)
	end := min(len(runes), max(start+200, match+utf8.RuneCountInString(needle)))
	excerpt := strings.TrimSpace(string(runes[start:end]))
	if start > 0 {
		excerpt = "…" + excerpt
	}
	if end < len(runes) {
		excerpt += "…"
	}
	return excerpt
}

func (a *App) search(w http.ResponseWriter, r *http.Request) {
	const invalid = "Check your search terms and dates."
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(r.URL.RawQuery) > 4096 {
		a.render(w, r, http.StatusBadRequest, Page{View: "search", Title: "Search", Error: invalid})
		return
	}
	for _, key := range []string{"q", "author", "from", "through", "kind", "scope", "before"} {
		if len(values[key]) > 1 {
			a.render(w, r, http.StatusBadRequest, Page{View: "search", Title: "Search", Error: invalid})
			return
		}
	}
	scope := values.Get("scope")
	if scope != "" && scope != "saved" {
		a.render(w, r, http.StatusBadRequest, Page{View: "search", Title: "Search", Error: invalid})
		return
	}
	filter := searchFilter{Query: values.Get("q"), Author: values.Get("author"), From: values.Get("from"),
		Through: values.Get("through"), Kind: values.Get("kind"), Saved: scope == "saved"}
	result, err := a.store.search(r.Context(), state(r).viewerID(), filter, values.Get("before"))
	if err == ErrInvalid {
		a.render(w, r, http.StatusBadRequest, Page{View: "search", Title: "Search", Error: invalid})
		return
	}
	if err != nil {
		a.fail(w, r, err)
		return
	}
	a.render(w, r, http.StatusOK, Page{View: "search", Title: "Search", Search: result})
}
