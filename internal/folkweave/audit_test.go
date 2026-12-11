// SPDX-License-Identifier: AGPL-3.0-or-later

package folkweave

import (
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// countPageStatements signs in the owner and returns how many statements
// each path sends to SQLite on a warm request.
func countPageStatements(t *testing.T, posts int, paths ...string) map[string]int {
	t.Helper()
	s := testStore(t)
	log := logQueries(t, s)
	alice := testMember(t, s, "alice")
	for i := range posts {
		var photos []Photo
		if i%2 == 0 {
			photos = []Photo{testPhoto(t), testPhoto(t)}
		}
		var poll *pollSpec
		if i%5 == 0 {
			poll = &pollSpec{Question: "Which day?", Choices: []string{"Saturday", "Sunday"}}
		}
		id, err := s.createPost(testContext, 1, fmt.Sprintf("Post %d", i), testKey(), photos, nil, nil, poll)
		if err != nil {
			t.Fatal(err)
		}
		if i%3 == 0 {
			if err := s.SaveAlbumCard(testContext, id, 1, AlbumCard{URL: "https://photos.example.org/s/x", Title: "Album", ExpiresAt: time.Now().Add(time.Hour)}, [][]byte{{1}}, time.Now()); err != nil {
				t.Fatal(err)
			}
		}
		if i%4 == 0 {
			if _, err := s.CreateRepost(testContext, alice, id, false); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.SavePost(testContext, 1, id, true); err != nil {
			t.Fatal(err)
		}
		if poll != nil {
			if err := s.votePoll(testContext, id, alice, []int{1 + i%2}); err != nil {
				t.Fatal(err)
			}
		}
	}
	app, err := NewApp(s, Config{BaseURL: "http://example.test"})
	if err != nil {
		t.Fatal(err)
	}
	client := &testClient{app: app, cookies: map[string]*http.Cookie{}}
	client.signIn(t, "owner")
	counts := map[string]int{}
	for _, path := range paths {
		if w := client.request("GET", path, nil, nil); w.Code != http.StatusOK {
			t.Fatalf("%s: %d", path, w.Code)
		}
		log.take()
		client.request("GET", path, nil, nil)
		counts[path] = len(log.take())
	}
	return counts
}

// Regression: every post on a page cost two more queries, one for its photos
// and one for its album card.
func TestReadingPagesUseAFixedNumberOfQueries(t *testing.T) {
	day := time.Now().Format(time.DateOnly)
	paths := []string{"/", "/saved", "/catch-up", "/people/1", "/on-this-day?day=" + day, "/api/v1/posts"}
	few, many := countPageStatements(t, 2, paths...), countPageStatements(t, 3*PageSize, paths...)
	for _, path := range paths {
		if few[path] != many[path] {
			t.Errorf("%s: %d statements with 2 posts, %d with a full page", path, few[path], many[path])
		}
	}
}

func TestBatchedMediaKeepsEachPostsOwnPhotosInOrder(t *testing.T) {
	s := testStore(t)
	alice := testMember(t, s, "alice")
	var ids []int64
	var photoIDs [][]string
	for i := range 4 {
		photos := make([]Photo, i)
		for j := range photos {
			photos[j] = testPhoto(t)
			photos[j].Alt = fmt.Sprintf("post %d photo %d", i, j)
		}
		id, err := s.CreatePost(testContext, 1, fmt.Sprint("post ", i), testKey(), photos)
		if err != nil {
			t.Fatal(err)
		}
		post, err := s.Post(testContext, 1, id)
		if err != nil {
			t.Fatal(err)
		}
		var list []string
		for _, photo := range post.Photos {
			list = append(list, photo.ID)
		}
		ids, photoIDs = append(ids, id), append(photoIDs, list)
	}
	repost, err := s.CreateRepost(testContext, alice, ids[3], false)
	if err != nil {
		t.Fatal(err)
	}
	page, err := s.Posts(testContext, 1, "", false, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, post := range page.Posts {
		if post.ID == repost {
			if post.Repost.Original == nil || len(post.Repost.Original.Photos) != 3 || post.Repost.Original.Photos[2].ID != photoIDs[3][2] || len(post.Photos) != 0 {
				t.Fatalf("the repost lost the original's photos: %+v", post.Repost.Original)
			}
			continue
		}
		index := int(post.ID - ids[0])
		if post.Photos == nil || len(post.Photos) != len(photoIDs[index]) {
			t.Fatalf("post %d has %d photos, want %d", post.ID, len(post.Photos), len(photoIDs[index]))
		}
		for j, photo := range post.Photos {
			if photo.ID != photoIDs[index][j] || photo.Alt != fmt.Sprintf("post %d photo %d", index, j) {
				t.Fatalf("post %d photo %d is %+v", post.ID, j, photo)
			}
		}
	}
}

// explain returns SQLite's plan for a query as one string.
func explain(t *testing.T, s *Store, query string, args ...any) string {
	t.Helper()
	rows, err := s.db.Query("EXPLAIN QUERY PLAN "+query, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	return strings.Join(plan, "\n")
}

func TestReadingQueriesUseTheirIndexes(t *testing.T) {
	s := testStore(t)
	windows := `[[0,86400000],[31536000000,31622400000]]`
	for name, check := range map[string]struct {
		query, want, refuse string
		args                []any
	}{
		"on this day reads only the days": {
			query: anniversaryQuery, args: []any{1, windows, 0, 0, 21}, want: "USING INDEX posts_created", refuse: "SCAN p\n",
		},
		"the oldest post comes from the index": {
			query: "SELECT min(created_at) FROM posts", want: "posts_created",
		},
		"photo lists never read photo bytes": {
			query: photoListQuery, args: []any{"[1,2]"}, want: "USING COVERING INDEX photos_listing",
		},
		"saved posts start from the saved list": {
			query: postSelect + " WHERE p.id<=?" + savedFilter + " ORDER BY p.id DESC LIMIT 21",
			args:  []any{1, 100, 1}, want: "SEARCH v USING COVERING INDEX sqlite_autoindex_saved_1 (user_id=?)", refuse: "(rowid<?)",
		},
		"pins start from the pins": {
			query: pinnedQuery, args: []any{5}, want: "SCAN pin", refuse: "SCAN p ",
		},
	} {
		plan := explain(t, s, check.query, check.args...)
		if !strings.Contains(plan, check.want) || check.refuse != "" && strings.Contains(plan+"\n", check.refuse) {
			t.Errorf("%s: plan is\n%s", name, plan)
		}
	}
}

// undoSchema12 removes what schema 12 added for requests to join.
var undoSchema12 = []string{
	"DROP INDEX users_join_pending",
	"ALTER TABLE users DROP COLUMN join_nonce",
	"ALTER TABLE users DROP COLUMN join_requested_at",
	"ALTER TABLE users DROP COLUMN join_message",
	"ALTER TABLE users DROP COLUMN join_via",
	"ALTER TABLE users DROP COLUMN join_approved_at",
	"ALTER TABLE users DROP COLUMN join_approved_by",
	"ALTER TABLE settings DROP COLUMN ask_to_join",
	"ALTER TABLE settings DROP COLUMN join_waiting_limit",
	"ALTER TABLE settings DROP COLUMN join_hourly_limit",
}

// downgrade makes a current database look like it was written by an older
// Folkweave, by running statements that undo the newer schema.
func downgrade(t *testing.T, version int, undo ...string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "data")
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if version < 12 {
		undo = append(undoSchema12[:len(undoSchema12):len(undoSchema12)], undo...)
	}
	for _, statement := range append(undo, "DROP TABLE schema_version",
		fmt.Sprintf("CREATE TABLE schema_version(version INTEGER NOT NULL CHECK(version=%d))", version),
		fmt.Sprintf("INSERT INTO schema_version VALUES(%d)", version)) {
		if _, err := s.db.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestSchemaEightAddsReadingIndexesOnUpgrade(t *testing.T) {
	dir := downgrade(t, 7, "DROP INDEX photos_listing", "DROP INDEX posts_created")
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.Check(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, s, "SELECT count(*) FROM sqlite_schema WHERE type='index' AND name IN ('photos_listing','posts_created')"); n != 2 {
		t.Fatalf("the upgrade made %d of the 2 reading indexes", n)
	}
}
