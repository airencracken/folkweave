// SPDX-License-Identifier: AGPL-3.0-or-later

package folkweave

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestExcerptProperty(t *testing.T) {
	random := rand.New(rand.NewPCG(8, 9))
	alphabet := []rune("ab c\n\té\U0001F600.")
	for range 3000 {
		var b strings.Builder
		for range random.IntN(400) {
			b.WriteRune(alphabet[random.IntN(len(alphabet))])
		}
		in := b.String()
		limit := 1 + random.IntN(300)
		out := excerpt(in, limit)
		flat := strings.Join(strings.Fields(in), " ")
		if !utf8.ValidString(out) || utf8.RuneCountInString(out) > limit || strings.ContainsAny(out, "\n\t") {
			t.Fatalf("excerpt(%q, %d) = %q", in, limit, out)
		}
		if utf8.RuneCountInString(flat) <= limit {
			if out != flat {
				t.Fatalf("short text changed: %q", out)
			}
		} else if !strings.HasSuffix(out, "…") || !strings.HasPrefix(flat, strings.TrimSuffix(out, "…")) {
			t.Fatalf("long text %q became %q", flat, out)
		}
	}
	if got := excerpt("one two three four five six seven eight nine ten", 22); got != "one two three four…" {
		t.Fatalf("word boundary: %q", got)
	}
}

func TestTimelineSummaryContract(t *testing.T) {
	s, app, c := webFixture(t)
	c.signIn(t, "owner")
	alice := testMember(t, s, "alice")
	long := strings.Repeat("word ", 100)
	first, err := s.CreatePost(testContext, alice, "First\n\nwith  spacing", testKey(), []Photo{testPhoto(t)})
	if err != nil {
		t.Fatal(err)
	}
	clip, err := NormalizeClip(readClip(t, "clip.webm"), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.createPost(testContext, 1, long, testKey(), nil, []Clip{clip}, nil, nil); err != nil {
		t.Fatal(err)
	}
	pollID := sharePoll(t, c, pollForm("Lunch?", "Soup\nSalad", false))
	if _, err := s.CreateRepost(testContext, 1, first, false); err != nil {
		t.Fatal(err)
	}
	key := createKey(t, c, "Widget")

	w := keyRequest(app, "GET", "/api/v1/timeline?limit=4", key)
	if w.Code != 200 || w.Header().Get("Content-Type") != "application/json" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(w.Code, w.Header())
	}
	var summary timelineSummary
	decoder := json.NewDecoder(bytes.NewReader(w.Body.Bytes()))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&summary); err != nil {
		t.Fatal(err, w.Body)
	}
	if summary.Group.Title == "" || summary.Group.URL != "http://example.test/" || len(summary.Posts) != 4 || time.Since(summary.Generated) > time.Minute {
		t.Fatalf("summary %+v", summary)
	}
	repost, poll, clipPost, photoPost := summary.Posts[0], summary.Posts[1], summary.Posts[2], summary.Posts[3]
	if repost.Kind != "repost" || repost.RepostOf != "Alice" || repost.Text != "First with spacing" || repost.Photos != 1 || repost.Photo == nil {
		t.Fatalf("repost %+v", repost)
	}
	if poll.ID != pollID || !poll.Poll || poll.Kind != "post" || poll.URL != fmt.Sprintf("http://example.test/posts/%d", pollID) {
		t.Fatalf("poll %+v", poll)
	}
	if clipPost.Clips != 1 || utf8.RuneCountInString(clipPost.Text) > timelineExcerpt || !strings.HasSuffix(clipPost.Text, "…") || clipPost.Photo != nil {
		t.Fatalf("clip post %+v", clipPost)
	}
	if photoPost.Author.ID != alice || photoPost.Author.Username != "alice" || photoPost.Photos != 1 || photoPost.Photo == nil || photoPost.Text != "First with spacing" {
		t.Fatalf("photo post %+v", photoPost)
	}
	// The preview paths work with the same key.
	if w := keyRequest(app, "GET", photoPost.Photo.Thumbnail, key); w.Code != 200 || w.Header().Get("Content-Type") != "image/jpeg" {
		t.Fatal("thumbnail", w.Code)
	}
	if w := keyRequest(app, "GET", photoPost.Photo.Path, key); w.Code != 200 {
		t.Fatal("photo", w.Code)
	}
	w = keyRequest(app, "GET", "/api/v1/timeline?limit=2", key)
	if err := json.Unmarshal(w.Body.Bytes(), &summary); err != nil || len(summary.Posts) != 2 || summary.Posts[0].ID != repost.ID {
		t.Fatal("limit 2", len(summary.Posts), err)
	}
	// The default is five, and a session reads it too.
	w = c.request("GET", "/api/v1/timeline", nil, nil)
	if err := json.Unmarshal(w.Body.Bytes(), &summary); err != nil || len(summary.Posts) != 4 {
		t.Fatal("session", w.Code, err)
	}
	var raw map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &raw); err != nil || raw["posts"] == nil {
		t.Fatal("posts must be an array")
	}
	for _, private := range []string{"password", "token", "session", "bio", "your_response", "voters"} {
		if strings.Contains(w.Body.String(), `"`+private) {
			t.Error("the summary carries", private)
		}
	}
}

func TestTimelineRefusesOddQueries(t *testing.T) {
	_, app, c := webFixture(t)
	c.signIn(t, "owner")
	key := createKey(t, c, "Widget")
	for _, query := range []string{"limit=0", "limit=21", "limit=-1", "limit=five", "limit=05", "limit=1&limit=2", "limit=%zz", "before=abc", "limit=3&x=1", "limit=" + strings.Repeat("9", 40)} {
		w := keyRequest(app, "GET", "/api/v1/timeline?"+query, key)
		if w.Code != http.StatusBadRequest || w.Header().Get("Content-Type") != "application/json" {
			t.Errorf("%s: %d", query, w.Code)
		}
	}
	for n := 1; n <= timelineMax; n++ {
		if w := keyRequest(app, "GET", "/api/v1/timeline?"+url.Values{"limit": {fmt.Sprint(n)}}.Encode(), key); w.Code != 200 {
			t.Fatal("limit", n, w.Code)
		}
	}
	if w := keyRequest(app, "GET", "/api/v1/timeline", ""); w.Code != http.StatusUnauthorized {
		t.Fatal("no key", w.Code)
	}
}

func TestTimelineIsEmptyButValidOnANewGroup(t *testing.T) {
	_, _, c := webFixture(t)
	c.signIn(t, "owner")
	w := c.request("GET", "/api/v1/timeline", nil, nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"posts":[]`) {
		t.Fatal(w.Code, w.Body)
	}
}
