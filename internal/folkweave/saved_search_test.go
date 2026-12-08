package folkweave

import (
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestSavedSearchUsesTheReadersOwnDiscussions(t *testing.T) {
	s, a, owner := webFixture(t)
	readerID := testMember(t, s, "reader")
	reader := &testClient{app: a, cookies: map[string]*http.Cookie{}}
	reader.signIn(t, "reader")
	owner.signIn(t, "owner")
	const path = "/search?q=harbor&scope=saved"
	photo := testPhoto(t)
	photo.Alt = "harbor pier in a photo"
	ctx := t.Context()
	postID, err := s.CreatePost(ctx, 1, "harbor walk from the saved post", testKey(), []Photo{photo})
	if err != nil {
		t.Fatal(err)
	}
	replyID := readingReply(t, s, readerID, postID, "harbor birds in a reply")
	other := readingPost(t, s, readerID, "harbor route from another member's saved post")
	if err := s.SavePost(ctx, readerID, postID, true); err != nil {
		t.Fatal(err)
	}
	if err := s.SavePost(ctx, 1, other, true); err != nil {
		t.Fatal(err)
	}
	if w := reader.request("GET", "/saved", nil, nil); w.Code != 200 || !strings.Contains(w.Body.String(), `href="/search?scope=saved">Search saved posts`) {
		t.Fatal("saved list has no search entry point", w.Code)
	}
	res := reader.request("GET", path, nil, nil)
	if res.Code != 200 || res.Header().Get("Cache-Control") != "no-store" ||
		!strings.Contains(res.Body.String(), `name="scope" value="saved" checked`) ||
		strings.Contains(res.Body.String(), "harbor route") {
		t.Fatal("saved search did not restrict results to the signed-in account", res.Code)
	}
	for _, text := range []string{"harbor walk", "harbor birds", "harbor pier"} {
		if !strings.Contains(res.Body.String(), text) {
			t.Error("missing saved discussion match", text)
		}
	}
	anchor := fmt.Sprintf("result-%d-1-%d-0", postID, replyID)
	link := listPostLink(fmt.Sprintf("/posts/%d#reply-%d", postID, replyID), path, anchor)
	if !strings.Contains(res.Body.String(), html.EscapeString(link)) {
		t.Fatal("reply result lost its return to the saved search")
	}
	if w := owner.request("GET", path, nil, nil); !strings.Contains(w.Body.String(), "harbor route") || strings.Contains(w.Body.String(), "harbor birds") {
		t.Fatal("another member's saved state was visible to the owner")
	}
	if w := reader.request("GET", "/search?q=harbor", nil, nil); !strings.Contains(w.Body.String(), "harbor route") {
		t.Fatal("the default search no longer includes unsaved content")
	}
	if err := s.SavePost(ctx, readerID, postID, false); err != nil {
		t.Fatal(err)
	}
	if w := reader.request("GET", path, nil, nil); !strings.Contains(w.Body.String(), "No results in your saved discussions") {
		t.Fatal("unsaved discussion remained in results")
	}
	guest := &testClient{app: a, cookies: map[string]*http.Cookie{}}
	if w := guest.request("GET", path, nil, nil); w.Code != http.StatusSeeOther || strings.Contains(w.Body.String(), "harbor route") {
		t.Fatal("saved search was exposed without authentication", w.Code)
	}
	for _, input := range []string{"scope=saved&scope=", "scope=9223372036854775807", "scope=%00", "scope=%3Cscript%3E"} {
		w := reader.request("GET", "/search?q=harbor&"+input, nil, nil)
		if w.Code != http.StatusBadRequest || strings.Contains(w.Body.String(), "harbor route") {
			t.Fatal("invalid scope was accepted", input, w.Code)
		}
	}
}

func TestSavedSearchRetainsScopeBeforePaginating(t *testing.T) {
	s := testStore(t)
	member := testMember(t, s, "reader")
	const query = "coastal tide"
	for i := range 2*PageSize + 6 {
		id := readingPost(t, s, member, fmt.Sprintf("%s %d", query, i))
		if i%2 == 0 {
			if err := s.SavePost(t.Context(), member, id, true); err != nil {
				t.Fatal(err)
			}
		}
	}
	filter := searchFilter{Query: query, Kind: "post", Saved: true}
	page, err := s.search(t.Context(), member, filter, "")
	if err != nil || len(page.Hits) != PageSize {
		t.Fatal("unmatched posts crowded out saved results", len(page.Hits), err)
	}
	next, err := url.Parse(page.Next)
	if err != nil || next.Query().Get("scope") != "saved" || next.Query().Get("q") != query || next.Query().Get("kind") != "post" {
		t.Fatal("pagination lost the saved scope or another filter", page.Next, err)
	}
	second, err := s.search(t.Context(), member, filter, next.Query().Get("before"))
	if err != nil || len(second.Hits) != 3 || second.Next != "" || second.Hits[0].position[1] >= page.Hits[PageSize-1].position[1] {
		t.Fatal("saved search skipped or repeated results", second, err)
	}
	if _, err := s.search(t.Context(), 0, filter, ""); err != ErrInvalid {
		t.Fatal("scoped search accepted a missing viewer", err)
	}
}
