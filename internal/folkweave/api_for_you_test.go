// SPDX-License-Identifier: AGPL-3.0-or-later

package folkweave

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func decodeForYou(t *testing.T, w *httptest.ResponseRecorder) forYouPage {
	t.Helper()
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/json" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(w.Code, w.Header(), w.Body)
	}
	var page forYouPage
	decoder := json.NewDecoder(bytes.NewReader(w.Body.Bytes()))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&page); err != nil || page.Items == nil {
		t.Fatal(err, w.Body)
	}
	return page
}

func waitingIDs(t *testing.T, s *Store, user int64) []int64 {
	t.Helper()
	page, err := s.forYou(t.Context(), user, forYouMax, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	ids := []int64{}
	for _, item := range page.Items {
		ids = append(ids, item.ID)
	}
	return ids
}

func TestForYouContract(t *testing.T) {
	s, app, c := webFixture(t)
	c.signIn(t, "owner")
	key := createKey(t, c, "Overlook")
	if w := keyRequest(app, "GET", "/api/v1/for-you", key); w.Body.String() != "{\"items\":[],\"more\":false}\n" {
		t.Fatal("empty", w.Code, w.Body)
	}
	sam := testMember(t, s, "sam")
	jo := testMember(t, s, "joan")
	mine := readingPost(t, s, 1, "Gran is home from the hospital.\n\nShe would like visitors.")
	theirs := readingPost(t, s, sam, "Who has the ladder?")
	readingReply(t, s, jo, theirs, "Before anybody followed")
	if err := s.setDiscussionFollow(t.Context(), 1, theirs, true); err != nil {
		t.Fatal(err)
	}
	reply := readingReply(t, s, sam, mine, "Shall we take her on Sunday?")
	followed := readingReply(t, s, jo, theirs, strings.Repeat("ladder ", 200))
	page := decodeForYou(t, keyRequest(app, "GET", "/api/v1/for-you", key))
	if len(page.Items) != 2 || page.More {
		t.Fatalf("%+v", page)
	}
	second, first := page.Items[0], page.Items[1]
	if first.Kind != "reply" || first.ID != reply || first.Page != mine || first.From != "Sam" || first.Text != "Shall we take her on Sunday?" ||
		first.About != "Gran is home from the hospital. She would like visitors." || time.Since(first.At) > time.Minute || first.At.Location() != time.UTC {
		t.Fatalf("reply %+v", first)
	}
	if second.Kind != "followed" || second.ID != followed || second.Page != theirs || second.From != "Joan" ||
		utf8.RuneCountInString(second.Text) > timelineExcerpt || !strings.HasSuffix(second.Text, "…") {
		t.Fatalf("followed %+v", second)
	}
	// The newest one, and word that there is another.
	if page = decodeForYou(t, keyRequest(app, "GET", "/api/v1/for-you?limit=1", key)); len(page.Items) != 1 || !page.More || page.Items[0].ID != followed {
		t.Fatalf("limit %+v", page)
	}
	if page = decodeForYou(t, keyRequest(app, "GET", "/api/v1/for-you?limit=2", key)); len(page.Items) != 2 || page.More {
		t.Fatalf("exact limit %+v", page)
	}
	for _, query := range []string{"limit=0", "limit=21", "limit=02", "limit=1&limit=2", "limit=%zz", "limit=2&user=2", "user=2", "before=1"} {
		if w := keyRequest(app, "GET", "/api/v1/for-you?"+query, key); w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", query, w.Code)
		}
	}
	if w := keyRequest(app, "GET", "/api/v1/for-you", ""); w.Code != http.StatusUnauthorized {
		t.Fatal("no key", w.Code)
	}
	if w := keyRequest(app, "POST", "/api/v1/for-you", key); w.Code != http.StatusMethodNotAllowed && w.Code != http.StatusForbidden && w.Code != http.StatusUnauthorized {
		t.Fatal("POST", w.Code)
	}
}

// Asking what waits changes nothing, and a reply leaves by Folkweave's own
// mark or by an answer.
func TestForYouLeavesOnlyWhenDealtWith(t *testing.T) {
	s, app, c := webFixture(t)
	c.signIn(t, "owner")
	key := createKey(t, c, "Overlook")
	sam := testMember(t, s, "sam")
	post := readingPost(t, s, 1, "Mine")
	other := readingPost(t, s, 1, "Also mine")
	first := readingReply(t, s, sam, post, "One")
	second := readingReply(t, s, sam, other, "Two")
	for range 3 {
		if page := decodeForYou(t, keyRequest(app, "GET", "/api/v1/for-you", key)); len(page.Items) != 2 {
			t.Fatalf("reading marked something: %+v", page)
		}
	}
	var marks int
	if err := s.db.QueryRow("SELECT count(*) FROM reader_progress").Scan(&marks); err != nil || marks != 0 {
		t.Fatal("reading wrote progress", marks, err)
	}
	if page, err := s.replyInbox(t.Context(), 1, 0, true); err != nil || len(page.Replies) != 2 {
		t.Fatal("the Replies page lost a reply", err)
	}
	readingReply(t, s, 1, post, "My answer")
	if got := waitingIDs(t, s, 1); !slices.Equal(got, []int64{second}) {
		t.Fatal("after an answer", got, first)
	}
	later := readingReply(t, s, sam, post, "And another thing")
	if got := waitingIDs(t, s, 1); !slices.Equal(got, []int64{later, second}) {
		t.Fatal("after a newer reply", got)
	}
	if err := s.markReadingProgress(t.Context(), 1, second, 0, false); err != nil {
		t.Fatal(err)
	}
	if got := waitingIDs(t, s, 1); !slices.Equal(got, []int64{later}) {
		t.Fatal("after marking seen", got)
	}
	// Two weeks on, it waits only on the Replies page.
	old := time.Now().Add(-forYouAge)
	for at, want := range map[int64]int{old.Add(time.Minute).UnixMilli(): 1, old.Add(-time.Minute).UnixMilli(): 0} {
		if _, err := s.db.Exec("UPDATE replies SET created_at=? WHERE id=?", at, later); err != nil {
			t.Fatal(err)
		}
		if got := waitingIDs(t, s, 1); len(got) != want {
			t.Fatal("age", at, got)
		}
	}
}

// Whatever members do, each sees exactly the replies written to them.
func TestForYouProperty(t *testing.T) {
	s := testStore(t)
	members := []int64{1, testMember(t, s, "sam"), testMember(t, s, "joan")}
	type reply struct{ id, post, author int64 }
	random := rand.New(rand.NewPCG(3, 4))
	var posts, owners []int64
	var replies []reply
	seen := map[int64]int64{}
	follows := map[[2]int64]int64{}
	for step := range 250 {
		member := members[random.IntN(len(members))]
		switch action := random.IntN(10); {
		case len(posts) == 0 || action == 0:
			posts, owners = append(posts, readingPost(t, s, member, fmt.Sprint("Post ", step))), append(owners, member)
		case action < 7:
			post := posts[random.IntN(len(posts))]
			replies = append(replies, reply{readingReply(t, s, member, post, fmt.Sprint("Reply ", step)), post, member})
		case action == 7 && len(replies) > 0:
			through := replies[random.IntN(len(replies))].id
			if err := s.markReadingProgress(t.Context(), member, through, 0, false); err != nil {
				t.Fatal(err)
			}
			seen[member] = max(seen[member], through)
		default:
			i := random.IntN(len(posts))
			place := [2]int64{member, posts[i]}
			if _, following := follows[place]; owners[i] == member || following {
				continue
			}
			if err := s.setDiscussionFollow(t.Context(), member, posts[i], true); err != nil {
				t.Fatal(err)
			}
			follows[place] = 0
			if len(replies) > 0 {
				follows[place] = replies[len(replies)-1].id
			}
		}
		for _, reader := range members {
			want := []int64{}
			for i := len(replies) - 1; i >= 0; i-- {
				r := replies[i]
				after, following := follows[[2]int64{reader, r.post}]
				own := owners[slices.Index(posts, r.post)] == reader
				answered := slices.ContainsFunc(replies[i:], func(later reply) bool { return later.post == r.post && later.author == reader })
				if r.author != reader && (own || following && r.id > after) && r.id > seen[reader] && !answered {
					want = append(want, r.id)
				}
			}
			if got := waitingIDs(t, s, reader); !slices.Equal(got, want[:min(len(want), forYouMax)]) {
				t.Fatalf("step %d, member %d: %v, want %v", step, reader, got, want)
			}
		}
	}
}

// One member's key never shows what waits for another, and never says who
// has seen or saved anything.
func TestForYouStaysWithItsMember(t *testing.T) {
	s, app, c := webFixture(t)
	c.signIn(t, "owner")
	key := createKey(t, c, "Overlook")
	sam := testMember(t, s, "sam")
	jo := testMember(t, s, "joan")
	readingReply(t, s, jo, readingPost(t, s, sam, "For Sam"), "Only for Sam")
	w := keyRequest(app, "GET", "/api/v1/for-you", key)
	if page := decodeForYou(t, w); len(page.Items) != 0 {
		t.Fatal("another member's reply", w.Body)
	}
	hostile := "<script>alert(1)</script>\x00\u202e " + strings.Repeat("x", 3000)
	post := readingPost(t, s, 1, "Mine")
	if _, err := s.db.Exec("INSERT INTO replies(post_id,user_id,body,created_at,submission_key,fingerprint) VALUES(?,?,?,?,?,'x')", post, sam, hostile[:200], time.Now().UnixMilli(), testKey()); err != nil {
		t.Fatal(err)
	}
	w = keyRequest(app, "GET", "/api/v1/for-you", key)
	if page := decodeForYou(t, w); len(page.Items) != 1 || strings.Contains(w.Body.String(), "<script>") {
		t.Fatal("hostile text", w.Body)
	}
	for _, private := range []string{"seen", "saved", "username", "email", "role", "bio"} {
		if strings.Contains(w.Body.String(), `"`+private) {
			t.Error("the list carries", private)
		}
	}
	if _, err := s.db.Exec("UPDATE users SET disabled=1 WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	if w := keyRequest(app, "GET", "/api/v1/for-you", key); w.Code != http.StatusUnauthorized {
		t.Fatal("a suspended member's key", w.Code)
	}
}
