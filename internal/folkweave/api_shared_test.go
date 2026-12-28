// SPDX-License-Identifier: AGPL-3.0-or-later

package folkweave

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// The week the tests ask about.
const (
	paperWeek  = "from=2026-12-20T08:00:00Z&until=2026-12-27T08:00:00Z"
	paperStart = int64(1797753600)
	paperEnd   = int64(1798358400)
)

func decodeShared(t *testing.T, w *httptest.ResponseRecorder) sharedItems {
	t.Helper()
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/json" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(w.Code, w.Header(), w.Body)
	}
	var list sharedItems
	decoder := json.NewDecoder(bytes.NewReader(w.Body.Bytes()))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&list); err != nil || list.Items == nil {
		t.Fatal(err, w.Body)
	}
	return list
}

func TestSharedAPIContract(t *testing.T) {
	s, app, c := webFixture(t)
	c.signIn(t, "owner")
	key := createKey(t, c, "Overlook")
	ask := func(query string) *httptest.ResponseRecorder {
		return keyRequest(app, "GET", "/api/v1/shared?"+query, key)
	}
	if w := ask(paperWeek); w.Body.String() != "{\"items\":[],\"more\":false}\n" {
		t.Fatal("empty", w.Code, w.Body)
	}
	sam := testMember(t, s, "sam")
	photo := testPhoto(t)
	photo.Alt = "The jetty"
	withPhoto, err := s.CreatePost(t.Context(), sam, "One <b>evening</b>\n\nat the lake", testKey(), []Photo{photo})
	if err != nil {
		t.Fatal(err)
	}
	long := readingPost(t, s, 1, strings.Repeat("word ", 600))
	readingReply(t, s, sam, long, "a reply")
	at := func(id, milli int64) {
		t.Helper()
		if _, err := s.db.Exec("UPDATE posts SET created_at=? WHERE id=?", milli, id); err != nil {
			t.Fatal(err)
		}
	}
	at(withPhoto, paperStart*1000)
	at(long, paperEnd*1000-1)
	if _, err := s.db.Exec("INSERT INTO post_events(post_id,uid,title,place,starts,ends) VALUES(?,'u','Picnic','The park',?,?)", withPhoto, paperEnd, paperEnd+3600); err != nil {
		t.Fatal(err)
	}
	w := ask(paperWeek)
	list := decodeShared(t, w)
	if len(list.Items) != 2 || list.More || list.Items[0].ID != long || utf8.RuneCountInString(list.Items[0].Text) > sharedText || !strings.HasSuffix(list.Items[0].Text, "…") {
		t.Fatalf("%+v", list)
	}
	got := list.Items[1]
	if got.Kind != "post" || got.ID != withPhoto || got.Page != withPhoto || got.From != "Sam" || got.Text != "One <b>evening</b> at the lake" || !got.At.Equal(time.Unix(paperStart, 0)) ||
		len(got.Photos) != 1 || got.Photos[0].Alt != "The jetty" || got.Photos[0].Width < 1 || got.Event == nil || got.Event.Title != "Picnic" || got.Event.Place != "The park" || !got.Event.Starts.Equal(time.Unix(paperEnd, 0)) {
		t.Errorf("%+v", got)
	} else if w := keyRequest(app, "GET", "/photos/"+got.Photos[0].ID+"?width=960", key); w.Code != http.StatusOK {
		t.Error("the photo", w.Code)
	}
	for _, private := range []string{"saved", "username", "email", "role", "seen", "replies", "a reply", "your_response"} {
		if strings.Contains(w.Body.String(), private) {
			t.Error("the list carries", private)
		}
	}
	if list = decodeShared(t, ask(paperWeek+"&limit=1")); len(list.Items) != 1 || !list.More {
		t.Errorf("limit %+v", list)
	}
	if list = decodeShared(t, ask(paperWeek+"&limit=2")); len(list.Items) != 2 || list.More {
		t.Errorf("exact limit %+v", list)
	}
	at(withPhoto, paperStart*1000-1)
	at(long, paperEnd*1000)
	if list = decodeShared(t, ask(paperWeek)); len(list.Items) != 0 {
		t.Errorf("another week's posts: %+v", list)
	}
	if w := ask("from=2026-12-20"); w.Code != http.StatusBadRequest {
		t.Error("a bad request", w.Code)
	}
	if w := keyRequest(app, "GET", "/api/v1/shared?"+paperWeek, ""); w.Code != http.StatusUnauthorized {
		t.Error("no key", w.Code)
	}
}

// A repost is not news, a poll is its question, and more than a page is said.
func TestSharedAPIKinds(t *testing.T) {
	s := testStore(t)
	from, until := time.Unix(paperStart, 0), time.Unix(paperEnd, 0)
	for range sharedMax + 1 {
		readingPost(t, s, 1, "hello")
	}
	if _, err := s.db.Exec("UPDATE posts SET created_at=?+id", paperStart*1000); err != nil {
		t.Fatal(err)
	}
	list, err := s.sharedBetween(t.Context(), 1, from, until, sharedMax)
	if err != nil || len(list.Items) != sharedMax || !list.More {
		t.Fatal(len(list.Items), list.More, err)
	}
	for i := 1; i < len(list.Items); i++ {
		if list.Items[i].ID >= list.Items[i-1].ID {
			t.Fatal("not newest first")
		}
	}
	if _, err := s.db.Exec("UPDATE posts SET repost_kind='post',repost_post_id=1,body='' WHERE id=3"); err != nil {
		t.Fatal(err)
	}
	if list, err = s.sharedBetween(t.Context(), 1, from, until, sharedMax); err != nil || len(list.Items) != sharedMax || list.More {
		t.Error("reposts", list, err)
	}
}

// The caller says when, exactly and within a week or so; anything else is
// refused rather than guessed at.
func TestSharedWindow(t *testing.T) {
	t.Parallel()
	const ends = "from=2026-12-20T08:00:00Z&until=2026-12-27T08:00:00Z"
	for query, limit := range map[string]int{ends: 20, ends + "&limit=1": 1, "limit=20&" + ends: 20,
		"from=2026-10-25T00:00:00%2B01:00&until=2026-11-01T00:00:00Z": 20, "from=2026-12-20T00:00:00Z&until=2026-12-28T00:00:00Z": 20} {
		if from, until, got, ok := sharedWindow(query); !ok || got != limit || !until.After(from) {
			t.Errorf("%s: %v %v %d %t", query, from, until, got, ok)
		}
	}
	for _, query := range []string{"", "from=2026-12-20T08:00:00Z", "until=2026-12-20T08:00:00Z", ends + "&from=2026-12-20T08:00:00Z", ends + "&until=2026-12-27T08:00:00Z",
		ends + "&limit=0", ends + "&limit=21", ends + "&limit=02", ends + "&limit=", ends + "&limit=1&limit=1", ends + "&user=2", ends + "&page=2", ends + "&%zz",
		"from=2026-12-20&until=2026-12-27", "from=1&until=2", "from=2026-12-27T08:00:00Z&until=2026-12-20T08:00:00Z", "from=2026-12-20T08:00:00Z&until=2026-12-20T08:00:00Z",
		"from=2026-12-20T00:00:00Z&until=2026-12-28T00:00:01Z", "from=1999-12-28T00:00:00Z&until=1999-12-31T00:00:00Z", "from=0001-01-01T00:00:00Z&until=9999-01-01T00:00:00Z"} {
		if _, _, _, ok := sharedWindow(query); ok {
			t.Errorf("%q was accepted", query)
		}
	}
}

func FuzzSharedWindow(f *testing.F) {
	f.Add("from=2026-12-20T08:00:00Z&until=2026-12-27T08:00:00Z&limit=3")
	f.Add("from=0000-01-01T00:00:00Z&until=9999-12-31T23:59:59-23:59")
	f.Fuzz(func(t *testing.T, query string) {
		from, until, limit, ok := sharedWindow(query)
		if ok && (!until.After(from) || until.Sub(from) > sharedSpan || limit < 1 || limit > sharedMax || from.Year() < 2000) {
			t.Fatal(query, from, until, limit)
		}
	})
}
