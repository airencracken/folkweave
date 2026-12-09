// SPDX-License-Identifier: AGPL-3.0-or-later

package folkweave

import (
	"database/sql"
	"fmt"
	"math/rand"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// The scale test seeds a large group and reports how long each reading page
// takes, how many statements it sends to SQLite, and their query plans. It is
// slow, so it runs only on demand:
//
//	make test-scale
//
// or FOLKWEAVE_SCALE=1 go test -run TestScale -v ./internal/folkweave
const (
	scaleMembers = 50
	scalePosts   = 10000
	scaleReplies = 30000
)

type scaleData struct {
	busyPost  int64 // the post with the most replies
	member    int64
	lastPost  int64
	deepAfter string // a timeline cursor about halfway down
}

func seedScale(t *testing.T, s *Store) scaleData {
	t.Helper()
	random := rand.New(rand.NewSource(42))
	hash, err := bcrypt.GenerateFromPassword([]byte("a-long-test-password"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	exec := func(query string, args ...any) sql.Result {
		t.Helper()
		result, err := tx.Exec(query, args...)
		if err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		return result
	}
	now := time.Now()
	for i := 2; i <= scaleMembers; i++ {
		exec("INSERT INTO users(username,password_hash,name,role,created_at) VALUES(?,?,?,'member',?)",
			fmt.Sprintf("member%02d", i), string(hash), fmt.Sprintf("Member %02d", i), now.UnixMilli())
	}
	words := strings.Fields("lake garden supper birthday rain walk bread tomatoes school train sunday harbour kite cousins recipe autumn snow picnic market fiddle")
	sentence := func(n int) string {
		parts := make([]string, n)
		for i := range parts {
			parts[i] = words[random.Intn(len(words))]
		}
		return strings.Join(parts, " ")
	}
	photo := testJPEG(t, 32, 24)
	span := 5 * 365 * 24 * time.Hour
	start := now.Add(-span)
	step := span / scalePosts
	var data scaleData
	for i := range scalePosts {
		author := random.Intn(scaleMembers) + 1
		created := start.Add(time.Duration(i) * step).UnixMilli()
		key := fmt.Sprintf("%064x", i)
		if i > 100 && random.Intn(20) == 0 {
			source := random.Intn(i-1) + 1
			exec("INSERT OR IGNORE INTO posts(user_id,body,created_at,submission_key,fingerprint,repost_kind,repost_post_id) VALUES(?,'',?,?,?,'post',?)",
				author, created, key, key, source)
			continue
		}
		result := exec("INSERT INTO posts(user_id,body,created_at,submission_key,fingerprint) VALUES(?,?,?,?,?)",
			author, sentence(10+random.Intn(60)), created, key, key)
		id, _ := result.LastInsertId()
		if random.Intn(10) < 3 {
			for position := range 1 + random.Intn(4) {
				// Shared copies are tens to hundreds of KiB; the size decides
				// how much of each row SQLite keeps on the table's own pages.
				exec("INSERT INTO photos(id,post_id,position,alt,data,width,height) VALUES(?,?,?,?,?||zeroblob(?),32,24)",
					fmt.Sprintf("%032x", id*16+int64(position)), id, position, sentence(6), photo, 4096+random.Intn(60<<10))
			}
		}
		if random.Intn(30) == 0 {
			exec("INSERT INTO album_cards(post_id,url,title,file_count,expires_at,checked_at) VALUES(?,?,?,?,?,?)",
				id, "https://photos.example.org/s/shr_x", "Album", 12, now.Add(48*time.Hour).UnixMilli(), now.UnixMilli())
			for position := range 2 {
				exec("INSERT INTO album_card_tiles(post_id,position,data) VALUES(?,?,?)", id, position, photo)
			}
		}
		if random.Intn(50) == 0 {
			starts := now.Add(time.Duration(random.Intn(1000)) * time.Hour).Unix()
			exec("INSERT INTO post_events(post_id,uid,title,place,starts,ends) VALUES(?,?,?,?,?,?)", id, key, "Supper", "Garden", starts, starts+3600)
			for member := 1; member <= scaleMembers; member += 3 {
				exec("INSERT INTO event_rsvps(post_id,user_id,response) VALUES(?,?,'going')", id, member)
			}
		}
	}
	if err := tx.QueryRow("SELECT max(id) FROM posts").Scan(&data.lastPost); err != nil {
		t.Fatal(err)
	}
	// Replies cluster on recent posts, the way discussions do.
	for i := range scaleReplies {
		post := data.lastPost - int64(random.ExpFloat64()*float64(data.lastPost)/6)%data.lastPost
		var count int
		if err := tx.QueryRow("SELECT count(*) FROM replies WHERE post_id=?", post).Scan(&count); err != nil || count >= 500 {
			continue
		}
		key := fmt.Sprintf("%064x", i)
		exec("INSERT INTO replies(post_id,user_id,body,created_at,submission_key,fingerprint) SELECT id,?,?,created_at+?,?,? FROM posts WHERE id=?",
			random.Intn(scaleMembers)+1, sentence(5+random.Intn(30)), int64(i), key, key, post)
	}
	exec("INSERT INTO saved VALUES(3,5)") // member03 kept a single early post
	for member := 1; member <= scaleMembers; member++ {
		for i := 0; i < 100 && member != 3; i++ {
			exec("INSERT OR IGNORE INTO saved VALUES(?,?)", member, random.Int63n(data.lastPost)+1)
		}
		for range 30 {
			exec("INSERT OR IGNORE INTO discussion_follows SELECT ?,id,0 FROM posts WHERE id=? AND user_id<>?", member, random.Int63n(data.lastPost)+1, member)
		}
	}
	exec("INSERT INTO reader_progress(user_id,caught_up_post_id,seen_reply_id) VALUES(1,?,?)", data.lastPost-1000, scaleReplies-2000)
	if err := tx.QueryRow("SELECT post_id FROM replies GROUP BY post_id ORDER BY count(*) DESC LIMIT 1").Scan(&data.busyPost); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	// Folkweave never runs ANALYZE, so the plans here are the ones a real
	// group gets.
	data.member = 2
	data.deepAfter = encodeCursor(cursor{Before: data.lastPost / 2, Anchor: data.lastPost})
	return data
}

type scalePage struct {
	name, path string
	fastest    time.Duration
	median     time.Duration
	statements int
	scans      []string
}

// smallTables may be scanned whole; they hold a row per member or setting.
var smallTables = []string{"users", "settings", "sessions", "schema_version", "pinned_posts", "reader_progress", "comfy_display_timezones", "json_each", "sqlite_sequence"}

// planScans lists the plan steps that walk a table or index without a
// search key. A walk in index order can still stop early at a LIMIT, so read
// each one with its query.
func planScans(t testing.TB, s *Store, statement loggedStatement) []string {
	t.Helper()
	upper := strings.ToUpper(strings.TrimSpace(statement.query))
	if !strings.HasPrefix(upper, "SELECT") && !strings.HasPrefix(upper, "WITH") {
		return nil
	}
	args := make([]any, len(statement.args))
	for i, arg := range statement.args {
		args[i] = arg.Value
	}
	rows, err := s.db.Query("EXPLAIN QUERY PLAN "+statement.query, args...)
	if err != nil {
		t.Fatalf("explain %q: %v", statement.query, err)
	}
	defer func() { _ = rows.Close() }()
	var scans []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		fields := strings.Fields(detail)
		if len(fields) < 2 || fields[0] != "SCAN" {
			continue
		}
		name := fields[1]
		if slices.Contains(smallTables, name) || name == "CONSTANT" || name == "u" || name == "member" || name == "source" || name == "author" {
			continue
		}
		scans = append(scans, detail)
	}
	return scans
}

func measureScale(t testing.TB, s *Store, log *queryLog, client *testClient, name, path string) scalePage {
	t.Helper()
	page := scalePage{name: name, path: path}
	if w := client.request("GET", path, nil, nil); w.Code != http.StatusOK {
		t.Fatalf("%s: %d %s", path, w.Code, w.Body)
	}
	log.take()
	var times []time.Duration
	for range 9 {
		began := time.Now()
		if w := client.request("GET", path, nil, nil); w.Code != http.StatusOK {
			t.Fatalf("%s: %d", path, w.Code)
		}
		times = append(times, time.Since(began))
	}
	slices.Sort(times)
	page.fastest, page.median = times[0], times[len(times)/2]
	log.take()
	if w := client.request("GET", path, nil, nil); w.Code != http.StatusOK {
		t.Fatalf("%s: %d", path, w.Code)
	}
	statements := log.take()
	page.statements = len(statements)
	seen := map[string]bool{}
	for _, statement := range statements {
		if seen[statement.query] {
			continue
		}
		seen[statement.query] = true
		for _, scan := range planScans(t, s, statement) {
			page.scans = append(page.scans, fmt.Sprintf("%s  [%s]", scan, oneLine(statement.query, 90)))
		}
	}
	log.take()
	return page
}

func oneLine(query string, limit int) string {
	text := strings.Join(strings.Fields(query), " ")
	if len(text) > limit {
		text = text[:limit] + "…"
	}
	return text
}

func TestScale(t *testing.T) {
	if os.Getenv("FOLKWEAVE_SCALE") != "1" {
		t.Skip("set FOLKWEAVE_SCALE=1 (or run make test-scale) to seed 10,000 posts and measure the reading pages")
	}
	s := testStore(t)
	log := logQueries(t, s)
	began := time.Now()
	data := seedScale(t, s)
	t.Logf("seeded %d members, %d posts, %d replies, %d photos, %d album cards in %v", countRows(t, s, "SELECT count(*) FROM users"),
		countRows(t, s, "SELECT count(*) FROM posts"), countRows(t, s, "SELECT count(*) FROM replies"),
		countRows(t, s, "SELECT count(*) FROM photos"), countRows(t, s, "SELECT count(*) FROM album_cards"), time.Since(began).Round(time.Millisecond))
	app, err := NewApp(s, Config{BaseURL: "http://example.test"})
	if err != nil {
		t.Fatal(err)
	}
	owner := &testClient{app: app, cookies: map[string]*http.Cookie{}}
	owner.signIn(t, "owner")
	sparse := &testClient{app: app, cookies: map[string]*http.Cookie{}}
	sparse.signIn(t, "member03")
	day := time.Now().Format(time.DateOnly)
	pages := []scalePage{
		measureScale(t, s, log, owner, "timeline", "/"),
		measureScale(t, s, log, owner, "timeline, halfway down", "/?before="+data.deepAfter),
		measureScale(t, s, log, owner, "saved", "/saved"),
		measureScale(t, s, log, sparse, "saved, one early post", "/saved"),
		measureScale(t, s, log, owner, "catch up", "/catch-up"),
		measureScale(t, s, log, owner, "on this day", "/on-this-day?day="+day),
		measureScale(t, s, log, owner, "search text", "/search?q=harbour+kite"),
		measureScale(t, s, log, owner, "search author", "/search?author=Member+07"),
		measureScale(t, s, log, owner, "search saved", "/search?q=lake&scope=saved"),
		measureScale(t, s, log, owner, "replies inbox", "/replies"),
		measureScale(t, s, log, owner, "person", fmt.Sprintf("/people/%d", data.member)),
		measureScale(t, s, log, owner, "busy post", fmt.Sprintf("/posts/%d", data.busyPost)),
		measureScale(t, s, log, owner, "API posts", "/api/v1/posts"),
	}
	var report strings.Builder
	fmt.Fprintf(&report, "\n%-24s %10s %10s %11s\n", "page", "fastest", "median", "statements")
	for _, page := range pages {
		fmt.Fprintf(&report, "%-24s %10s %10s %11d\n", page.name, page.fastest.Round(10*time.Microsecond), page.median.Round(10*time.Microsecond), page.statements)
	}
	for _, page := range pages {
		for _, scan := range page.scans {
			fmt.Fprintf(&report, "full scan on %s: %s\n", page.name, scan)
		}
	}
	t.Log(report.String())
}
