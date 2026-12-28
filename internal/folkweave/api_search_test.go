// SPDX-License-Identifier: AGPL-3.0-or-later

package folkweave

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func decodeSearch(t *testing.T, w *httptest.ResponseRecorder) searchItems {
	t.Helper()
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/json" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(w.Code, w.Header(), w.Body)
	}
	var list searchItems
	decoder := json.NewDecoder(bytes.NewReader(w.Body.Bytes()))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&list); err != nil || list.Items == nil {
		t.Fatal(err, w.Body)
	}
	return list
}

func TestSearchAPIContract(t *testing.T) {
	s, app, c := webFixture(t)
	c.signIn(t, "owner")
	key := createKey(t, c, "Overlook")
	ask := func(query string) *httptest.ResponseRecorder {
		return keyRequest(app, "GET", "/api/v1/search?"+query, key)
	}
	if w := ask("q=lake"); w.Body.String() != "{\"items\":[],\"more\":false}\n" {
		t.Fatal("empty", w.Code, w.Body)
	}
	sam := testMember(t, s, "sam")
	photo := testPhoto(t)
	photo.Alt = "The LAKE at sunset"
	withPhoto, err := s.CreatePost(t.Context(), sam, "One evening", testKey(), []Photo{photo})
	if err != nil {
		t.Fatal(err)
	}
	post := readingPost(t, s, 1, strings.Repeat("before ", 60)+"the lake\n\nwas cold "+strings.Repeat("after ", 60))
	reply := readingReply(t, s, sam, post, "I love that lake")
	for i, at := range []string{"UPDATE posts SET created_at=1000000 WHERE id=1", "UPDATE posts SET created_at=2000000 WHERE id=2", "UPDATE replies SET created_at=3000000"} {
		if _, err := s.db.Exec(at); err != nil {
			t.Fatal(i, err)
		}
	}
	list := decodeSearch(t, ask("q=+Lake+"))
	if len(list.Items) != 3 || list.More {
		t.Fatalf("%+v", list)
	}
	if got, want := list.Items[0], (searchItem{Kind: "reply", ID: reply, Page: post, From: "Sam", Text: "I love that lake", At: time.UnixMilli(3000000).UTC()}); got != want {
		t.Errorf("reply %+v", got)
	}
	if got := list.Items[1]; got.Kind != "post" || got.ID != post || got.Page != post || !strings.Contains(got.Text, "the lake was cold") ||
		!strings.HasPrefix(got.Text, "…") || !strings.HasSuffix(got.Text, "…") || utf8.RuneCountInString(got.Text) > timelineExcerpt {
		t.Errorf("post %+v", got)
	}
	if got := list.Items[2]; got.Kind != "photo" || got.ID != withPhoto || got.Page != withPhoto || got.Photo == "" || got.Text != "The LAKE at sunset" {
		t.Errorf("photo %+v", got)
	} else if w := c.request("GET", photoViewURL(got.Page, got.Photo), nil, nil); w.Code != http.StatusOK {
		t.Error("the photo's page", w.Code)
	}
	if list = decodeSearch(t, ask("q=lake&limit=2")); len(list.Items) != 2 || !list.More {
		t.Fatalf("limit %+v", list)
	}
	if list = decodeSearch(t, ask("limit=3&q=lake")); len(list.Items) != 3 || list.More {
		t.Fatalf("exact limit %+v", list)
	}
	for _, query := range []string{"", "q=", "q=+%09+", "q=a&q=b", "q=a&limit=0", "q=a&limit=21", "q=a&limit=02", "q=a&limit=1&limit=1", "q=%zz", "limit=5",
		"q=a&author=sam", "q=a&scope=saved", "q=a&before=x", "q=a%00b", "q=%ff", "q=" + strings.Repeat("x", searchLength+1)} {
		if w := ask(query); w.Code != http.StatusBadRequest {
			t.Errorf("%q: %d", query, w.Code)
		}
	}
	if w := ask("q=" + url.QueryEscape(strings.Repeat("é", searchLength))); w.Code != http.StatusOK {
		t.Error("longest search", w.Code)
	}
	if w := keyRequest(app, "GET", "/api/v1/search?q=lake", ""); w.Code != http.StatusUnauthorized {
		t.Error("no key", w.Code)
	}
	if w := keyRequest(app, "POST", "/api/v1/search?q=lake", key); w.Code != http.StatusMethodNotAllowed && w.Code != http.StatusForbidden {
		t.Error("POST", w.Code)
	}
}

// Whatever is asked, the route returns the start of the Search page's own
// list, and only literal matches: no query is SQL or a wildcard.
func TestSearchAPIMatchesTheSearchPage(t *testing.T) {
	s := testStore(t)
	members := []int64{1, testMember(t, s, "sam")}
	random := rand.New(rand.NewPCG(5, 6))
	words := []string{"lake", "Lake", "100%", "a_b", "Ünder", "o'clock", `"quoted"`, "';--", "birthday", `\`}
	text := func() string {
		out := make([]string, 1+random.IntN(4))
		for i := range out {
			out[i] = words[random.IntN(len(words))]
		}
		return strings.Join(out, " ")
	}
	var posts []int64
	for range 90 {
		member := members[random.IntN(2)]
		if len(posts) == 0 || random.IntN(3) > 0 {
			posts = append(posts, readingPost(t, s, member, text()))
		} else {
			readingReply(t, s, member, posts[random.IntN(len(posts))], text())
		}
	}
	paged := false
	for _, query := range append(words, "%", "_", "*", "' OR 1=1 --", "ünder", "lake birthday", "nothing like it") {
		page, err := s.search(t.Context(), 1, searchFilter{Query: query}, "")
		if err != nil {
			t.Fatal(query, err)
		}
		paged = paged || page.Next != ""
		for _, limit := range []int{1, 7, forYouMax} {
			list, err := s.searchFor(t.Context(), 1, query, limit)
			if err != nil || len(list.Items) != min(limit, len(page.Hits)) || list.More != (len(page.Hits) > limit || page.Next != "") {
				t.Fatalf("%q limit %d: %d items, more %t, page %d %q, %v", query, limit, len(list.Items), list.More, len(page.Hits), page.Next, err)
			}
			for i, item := range list.Items {
				if item.Page != page.Hits[i].position[1] || !strings.Contains(strings.ToLower(item.Text), strings.ToLower(query)) {
					t.Fatalf("%q item %d: %+v", query, i, item)
				}
			}
		}
	}
	if !paged {
		t.Fatal("no query filled a page")
	}
}

// A search leaves nothing behind: no log line has its words, even when the
// search fails. The reply holds nothing private either.
func TestSearchAPILeavesNoTrace(t *testing.T) {
	var log bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	s, app, c := webFixture(t)
	c.signIn(t, "owner")
	key := createKey(t, c, "Overlook")
	readingPost(t, s, 1, "Our zanzibar plans")
	if w := keyRequest(app, "GET", "/api/v1/search?q=zanzibar", key); len(decodeSearch(t, w).Items) != 1 {
		t.Fatal(w.Body)
	} else {
		for _, private := range []string{"saved", "username", "email", "role", "bio", "seen"} {
			if strings.Contains(w.Body.String(), `"`+private) {
				t.Error("a result carries", private)
			}
		}
	}
	for _, query := range []string{"q=zanzibar", "q=zanzibar&limit=99", "q=zanzibar%00", "q=zanzibar&q=zanzibar"} {
		keyRequest(app, "GET", "/api/v1/search?"+query, key)
		c.request("GET", "/search?"+query, nil, nil)
	}
	if _, err := s.db.Exec("ALTER TABLE photos RENAME COLUMN alt TO alt_gone"); err != nil {
		t.Fatal(err)
	}
	if w := keyRequest(app, "GET", "/api/v1/search?q=zanzibar", key); w.Code != http.StatusInternalServerError {
		t.Fatal("broken database", w.Code)
	}
	if log.Len() == 0 {
		t.Fatal("the failure was not logged")
	}
	if strings.Contains(strings.ToLower(log.String()), "zanzibar") {
		t.Error("the log has the search:", log.String())
	}
	if _, err := s.db.Exec("UPDATE users SET disabled=1 WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	if w := keyRequest(app, "GET", "/api/v1/search?q=zanzibar", key); w.Code != http.StatusUnauthorized {
		t.Error("a suspended member's key", w.Code)
	}
}

func TestSearchApprovalCoversSearching(t *testing.T) {
	read, _ := Scopes.Lookup("read")
	for _, words := range []string{"posts", "replies", "photos", "you can see when signed in"} {
		if !strings.Contains(read.Description, words) {
			t.Errorf("the approval does not mention %q", words)
		}
	}
}
