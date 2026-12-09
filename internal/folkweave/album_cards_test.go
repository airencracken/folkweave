// SPDX-License-Identifier: AGPL-3.0-or-later

package folkweave

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/quick"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/airencracken/comfylib/token"
)

// fakeImvault answers like Imvault's share link routes, with knobs for the
// ways a real one can go wrong.
type fakeImvault struct {
	server   *httptest.Server
	code     string
	requests atomic.Int64
	mu       sync.Mutex
	paths    []string
	title    string
	count    int
	expires  time.Time
	tiles    []string // as written into the summary
	gone     bool
	summary  func(w http.ResponseWriter) bool // overrides the summary when it returns true
	tile     func(w http.ResponseWriter) bool
}

func newFakeImvault(t *testing.T) *fakeImvault {
	t.Helper()
	f := &fakeImvault{code: token.NewPrefixed("shr").Full, title: "Summer at the lake", count: 7, expires: time.Now().Add(72 * time.Hour)}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.requests.Add(1)
		f.mu.Lock()
		f.paths = append(f.paths, r.URL.RequestURI())
		gone, summary, tile := f.gone, f.summary, f.tile
		title, count, expires, tiles := f.title, f.count, f.expires, f.tiles
		f.mu.Unlock()
		base := "/s/" + f.code
		switch {
		case gone:
			http.NotFound(w, r)
		case r.URL.Path == base+"/summary":
			if summary != nil && summary(w) {
				return
			}
			if tiles == nil {
				// Imvault adds a cache-busting version to each thumbnail URL.
				tiles = []string{f.server.URL + base + "/f/aaaa/thumb?v=2dd546a0e4484055", f.server.URL + base + "/f/bbbb/thumb?v=0a1b"}
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"title": title, "description": "", "file_count": count, "more": max(count-len(tiles), 0),
				"tiles": tiles, "url": f.server.URL + base, "expires_at": expires.UTC().Format(time.RFC3339)})
		case strings.HasPrefix(r.URL.Path, base+"/f/") && strings.HasSuffix(r.URL.Path, "/thumb"):
			if tile != nil && tile(w) {
				return
			}
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(testJPEG(t, 640, 480))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeImvault) link() string { return f.server.URL + "/s/" + f.code }

func (f *fakeImvault) set(change func(*fakeImvault)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change(f)
}

func testJPEG(t *testing.T, width, height int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for x := range width {
		img.Set(x, x%height, color.RGBA{R: 200, G: 120, B: 40, A: 255})
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, img, nil); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// albumFixture is a signed-in owner on a Folkweave configured with the fake
// Imvault in its Apps menu.
func albumFixture(t *testing.T) (*Store, *App, *testClient, *fakeImvault) {
	t.Helper()
	imvault := newFakeImvault(t)
	t.Setenv("FOLKWEAVE_APPS", fmt.Sprintf(`[{"id":"imvault","url":%q}]`, imvault.server.URL))
	s, app, owner := webFixture(t)
	owner.signIn(t, "owner")
	return s, app, owner, imvault
}

func postBody(t *testing.T, c *testClient, body string) int64 {
	t.Helper()
	if w := c.form(t, "/posts", url.Values{"body": {body}, "submission": {testKey()}}, false); w.Code != http.StatusSeeOther {
		t.Fatalf("could not post: %d %s", w.Code, w.Body)
	}
	var id int64
	if err := c.app.store.db.QueryRow("SELECT max(id) FROM posts").Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func countRows(t *testing.T, s *Store, query string, args ...any) int {
	t.Helper()
	var n int
	if err := s.db.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestAlbumLinkBecomesACollageCard(t *testing.T) {
	s, app, owner, imvault := albumFixture(t)
	id := postBody(t, owner, "Photos from the weekend: "+imvault.link()+".")
	page := owner.request("GET", fmt.Sprintf("/posts/%d", id), nil, nil).Body.String()
	for _, want := range []string{`class="album-card comfy-collage-host"`, `href="` + imvault.link() + `"`, "Summer at the lake", "7 photos and clips",
		`class="comfy-collage"`, fmt.Sprintf(`src="/posts/%d/album/0"`, id), fmt.Sprintf(`src="/posts/%d/album/1"`, id), "comfy-collage-more"} {
		if !strings.Contains(page, want) {
			t.Fatalf("the card is missing %q", want)
		}
	}
	if timeline := owner.request("GET", "/", nil, nil).Body.String(); !strings.Contains(timeline, "Summer at the lake") {
		t.Fatal("the timeline does not show the card")
	}

	w := owner.request("GET", fmt.Sprintf("/posts/%d/album/0", id), nil, nil)
	if w.Code != 200 || w.Header().Get("Content-Type") != "image/jpeg" || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("tile: %d %q %q", w.Code, w.Header().Get("Content-Type"), w.Header().Get("Cache-Control"))
	}
	for _, path := range imvault.paths {
		if strings.Contains(path, "?") {
			t.Fatalf("the tile query was forwarded to Imvault: %q", path)
		}
	}
	if config, err := jpeg.DecodeConfig(bytes.NewReader(w.Body.Bytes())); err != nil || config.Width != albumTileWidth {
		t.Fatalf("the tile was not re-encoded at %d pixels: %+v %v", albumTileWidth, config, err)
	}
	for _, path := range []string{"/album/2", "/album/4", "/album/-1", "/album/01", "/album/x"} {
		if w := owner.request("GET", fmt.Sprintf("/posts/%d%s", id, path), nil, nil); w.Code != http.StatusNotFound {
			t.Errorf("%s: %d", path, w.Code)
		}
	}
	anonymous := &testClient{app: app, cookies: map[string]*http.Cookie{}}
	if w := anonymous.request("GET", fmt.Sprintf("/posts/%d/album/0", id), nil, nil); w.Code == 200 || w.Header().Get("Content-Type") == "image/jpeg" {
		t.Fatal("a signed-out visitor got a copied tile", w.Code)
	}

	post, err := s.Post(t.Context(), 1, id)
	if err != nil || post.Album == nil || post.Album.URL != imvault.link() || post.Album.FileCount != 7 {
		t.Fatalf("the post's JSON lacks the album: %+v %v", post.Album, err)
	}
	encoded, _ := json.Marshal(post)
	if !strings.Contains(string(encoded), `"album":{"url":`) || strings.Contains(string(encoded), "Tiles") {
		t.Fatalf("album JSON contract changed: %s", encoded)
	}

	// Editing the link away removes the copy; editing it back fetches again.
	edit := func(body string) {
		t.Helper()
		post, err := s.Post(t.Context(), 1, id)
		if err != nil {
			t.Fatal(err)
		}
		if w := owner.form(t, fmt.Sprintf("/posts/%d/edit", id), url.Values{"body": {body}, "revision": {fmt.Sprint(post.Revision)}}, false); w.Code != http.StatusSeeOther {
			t.Fatalf("edit: %d %s", w.Code, w.Body)
		}
	}
	edit("Never mind.")
	if countRows(t, s, "SELECT count(*) FROM album_cards") != 0 || countRows(t, s, "SELECT count(*) FROM album_card_tiles") != 0 {
		t.Fatal("removing the link kept the copy")
	}
	edit("Here it is again " + imvault.link())
	if countRows(t, s, "SELECT count(*) FROM album_card_tiles WHERE post_id=?", id) != 2 {
		t.Fatal("restoring the link did not bring the card back")
	}
	// Deleting the post deletes the copy.
	if w := owner.form(t, fmt.Sprintf("/posts/%d/delete", id), url.Values{"confirmation": {"delete"}}, false); w.Code != http.StatusSeeOther {
		t.Fatal("delete", w.Code)
	}
	if countRows(t, s, "SELECT count(*) FROM album_cards") != 0 || countRows(t, s, "SELECT count(*) FROM album_card_tiles") != 0 {
		t.Fatal("a deleted post kept its album copy")
	}
}

func TestAlbumCardShowsOnARepost(t *testing.T) {
	s, app, owner, imvault := albumFixture(t)
	testMember(t, s, "alice")
	id := postBody(t, owner, imvault.link())
	alice := &testClient{app: app, cookies: map[string]*http.Cookie{}}
	alice.signIn(t, "alice")
	if w := alice.form(t, fmt.Sprintf("/posts/%d/repost", id), url.Values{}, false); w.Code != http.StatusSeeOther {
		t.Fatal("repost", w.Code, w.Body)
	}
	if page := alice.request("GET", "/", nil, nil).Body.String(); strings.Count(page, `class="album-card comfy-collage-host"`) != 2 {
		t.Fatal("the repost does not carry the original's card")
	}
}

func TestAlbumCardFallsBackToALinkWhenTheAlbumStopsBeingShared(t *testing.T) {
	s, app, owner, imvault := albumFixture(t)
	id := postBody(t, owner, imvault.link())
	path := fmt.Sprintf("/posts/%d", id)

	// Imvault unreachable: the card stays until it can be confirmed either way.
	if _, err := s.db.Exec("UPDATE album_cards SET checked_at=1"); err != nil {
		t.Fatal(err)
	}
	imvault.set(func(f *fakeImvault) {
		f.summary = func(w http.ResponseWriter) bool { w.WriteHeader(http.StatusBadGateway); return true }
	})
	if err := app.SweepAlbumCards(t.Context()); err != nil {
		t.Fatal(err)
	}
	if countRows(t, s, "SELECT count(*) FROM album_cards") != 1 {
		t.Fatal("an unreachable Imvault removed the card")
	}

	// Revoked: Imvault answers 404 and the copy goes.
	imvault.set(func(f *fakeImvault) { f.summary = nil; f.gone = true })
	if err := app.SweepAlbumCards(t.Context()); err != nil {
		t.Fatal(err)
	}
	if countRows(t, s, "SELECT count(*) FROM album_cards") != 0 || countRows(t, s, "SELECT count(*) FROM album_card_tiles") != 0 {
		t.Fatal("a revoked link kept its copy")
	}
	page := owner.request("GET", path, nil, nil).Body.String()
	if strings.Contains(page, "album-card") || !strings.Contains(page, `<a href="`+imvault.link()+`" rel="noreferrer noopener">`) {
		t.Fatal("a revoked album did not fall back to the plain link")
	}

	// Expired: hidden at once, before any sweep, and deleted by the next one.
	imvault.set(func(f *fakeImvault) { f.gone = false })
	edit := url.Values{"body": {"again " + imvault.link()}}
	post, _ := s.Post(t.Context(), 1, id)
	edit.Set("revision", fmt.Sprint(post.Revision))
	owner.form(t, path+"/edit", edit, false)
	if countRows(t, s, "SELECT count(*) FROM album_cards") != 1 {
		t.Fatal("setup: no card")
	}
	if _, err := s.db.Exec("UPDATE album_cards SET expires_at=?", time.Now().Add(-time.Second).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if page := owner.request("GET", path, nil, nil).Body.String(); strings.Contains(page, "album-card") {
		t.Fatal("an expired card was still drawn")
	}
	if w := owner.request("GET", path+"/album/0", nil, nil); w.Code != http.StatusNotFound {
		t.Fatal("an expired tile was still served", w.Code)
	}
	if err := app.SweepAlbumCards(t.Context()); err != nil {
		t.Fatal(err)
	}
	if countRows(t, s, "SELECT count(*) FROM album_card_tiles") != 0 {
		t.Fatal("the sweep kept an expired copy")
	}

	// A summary already past its deadline means the link is over: an existing
	// card is removed, and a new post gets none.
	post, _ = s.Post(t.Context(), 1, id)
	edit.Set("revision", fmt.Sprint(post.Revision))
	owner.form(t, path+"/edit", edit, false)
	if _, err := s.db.Exec("UPDATE album_cards SET checked_at=1"); err != nil || countRows(t, s, "SELECT count(*) FROM album_cards") != 1 {
		t.Fatal("setup: no card", err)
	}
	imvault.set(func(f *fakeImvault) { f.expires = time.Now().Add(-time.Minute) })
	if err := app.SweepAlbumCards(t.Context()); err != nil {
		t.Fatal(err)
	}
	if countRows(t, s, "SELECT count(*) FROM album_cards") != 0 {
		t.Fatal("an expired summary kept the card")
	}
	if postBody(t, owner, imvault.link()) == 0 || countRows(t, s, "SELECT count(*) FROM album_cards") != 0 {
		t.Fatal("an expired summary became a card")
	}
}

func TestAlbumCardsGoWhenImvaultIsNoLongerConfigured(t *testing.T) {
	s, _, owner, imvault := albumFixture(t)
	postBody(t, owner, imvault.link())
	t.Setenv("FOLKWEAVE_APPS", "")
	plain, err := NewApp(s, Config{BaseURL: "http://example.test"})
	if err != nil {
		t.Fatal(err)
	}
	if err := plain.SweepAlbumCards(t.Context()); err != nil {
		t.Fatal(err)
	}
	if countRows(t, s, "SELECT count(*) FROM album_cards") != 0 {
		t.Fatal("cards outlived the Imvault connection")
	}
	before := imvault.requests.Load()
	other := &testClient{app: plain, cookies: map[string]*http.Cookie{}}
	other.signIn(t, "owner")
	postBody(t, other, imvault.link())
	if imvault.requests.Load() != before || countRows(t, s, "SELECT count(*) FROM album_cards") != 0 {
		t.Fatal("Folkweave contacted Imvault without being configured to")
	}
}

func TestAlbumCardsOnlyEverContactTheConfiguredImvault(t *testing.T) {
	s, _, owner, imvault := albumFixture(t)
	elsewhere := newFakeImvault(t)
	elsewhere.code = imvault.code
	u, _ := url.Parse(imvault.server.URL)
	for _, body := range []string{
		elsewhere.link(), // another host
		strings.Replace(imvault.link(), "http://", "https://", 1), // another scheme
		"http://user:pw@" + u.Host + "/s/" + imvault.code,         // credentials
		imvault.link() + "?x=1",                                   // query
		imvault.link() + "#frag",                                  // fragment
		imvault.link() + "/summary",                               // a deeper path
		imvault.server.URL + "/a/" + imvault.code,                 // not a share path
		imvault.server.URL + "/s/shr_notvalid",                    // not a share code
		imvault.server.URL + "/s/abc_" + strings.TrimPrefix(imvault.code, "shr_"),
		imvault.server.URL + "/s/" + imvault.code + "%2Fsummary",
		"<a href=\"" + imvault.server.URL + "\">nothing</a>",
	} {
		postBody(t, owner, body)
	}
	if n := imvault.requests.Load() + elsewhere.requests.Load(); n != 0 {
		t.Fatalf("Folkweave made %d requests for links it should ignore", n)
	}
	if countRows(t, s, "SELECT count(*) FROM album_cards") != 0 {
		t.Fatal("an ignored link became a card")
	}

	// The host in a tile URL is never contacted: only its path is used, against
	// the configured Imvault.
	imvault.set(func(f *fakeImvault) {
		f.tiles = []string{elsewhere.server.URL + "/s/" + f.code + "/f/zzzz/thumb"}
	})
	id := postBody(t, owner, imvault.link())
	if elsewhere.requests.Load() != 0 || countRows(t, s, "SELECT count(*) FROM album_card_tiles WHERE post_id=?", id) != 1 {
		t.Fatal("a tile host from Imvault's reply was contacted")
	}

	// A redirect is never followed.
	imvault.set(func(f *fakeImvault) {
		f.tiles = nil
		f.summary = func(w http.ResponseWriter) bool {
			w.Header().Set("Location", elsewhere.link()+"/summary")
			w.WriteHeader(http.StatusFound)
			return true
		}
	})
	postBody(t, owner, "redirected "+imvault.link())
	if elsewhere.requests.Load() != 0 {
		t.Fatal("Folkweave followed a redirect away from Imvault")
	}
}

func TestAlbumCardsRejectMalformedReplies(t *testing.T) {
	big := image.NewGray(image.Rect(0, 0, albumTileMaxSide+1, 1))
	var huge bytes.Buffer
	if err := png.Encode(&huge, big); err != nil {
		t.Fatal(err)
	}
	summary := func(contentType, body string) func(http.ResponseWriter) bool {
		return func(w http.ResponseWriter) bool {
			w.Header().Set("Content-Type", contentType)
			_, _ = w.Write([]byte(body))
			return true
		}
	}
	tile := func(body []byte) func(http.ResponseWriter) bool {
		return func(w http.ResponseWriter) bool { _, _ = w.Write(body); return true }
	}
	future := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	cases := map[string]func(*fakeImvault){
		"not JSON": func(f *fakeImvault) { f.summary = summary("text/html", "<html></html>") },
		"JSON served as HTML": func(f *fakeImvault) {
			f.summary = summary("text/html", `{"title":"a","file_count":0,"tiles":[],"expires_at":"`+future+`"}`)
		},
		"broken JSON": func(f *fakeImvault) { f.summary = summary("application/json", `{"title":`) },
		"trailing JSON": func(f *fakeImvault) {
			f.summary = summary("application/json", `{"title":"a","expires_at":"`+future+`"} {}`)
		},
		"no deadline":    func(f *fakeImvault) { f.summary = summary("application/json", `{"title":"a"}`) },
		"bad deadline":   func(f *fakeImvault) { f.summary = summary("application/json", `{"title":"a","expires_at":"tomorrow"}`) },
		"negative count": func(f *fakeImvault) { f.count = -1 },
		"too big": func(f *fakeImvault) {
			// Valid JSON padded past the limit, so only the size check refuses it.
			f.summary = summary("application/json", `{"title":"a","expires_at":"`+future+`"}`+strings.Repeat(" ", albumSummaryLimit))
		},
		"five tiles": func(f *fakeImvault) {
			for i := range 5 {
				f.tiles = append(f.tiles, fmt.Sprintf("/s/%s/f/t%d/thumb", f.code, i))
			}
		},
		"another link's tile": func(f *fakeImvault) { f.tiles = []string{"/s/" + token.NewPrefixed("shr").Full + "/f/aaaa/thumb"} },
		"not a thumbnail":     func(f *fakeImvault) { f.tiles = []string{"/s/" + f.code + "/f/aaaa/raw"} },
		"traversal":           func(f *fakeImvault) { f.tiles = []string{"/s/" + f.code + "/f/../../admin/thumb"} },
		"encoded traversal":   func(f *fakeImvault) { f.tiles = []string{"/s/" + f.code + "/f/%2e%2e%2fadmin/thumb"} },
		"tile not an image":   func(f *fakeImvault) { f.tile = tile([]byte("<svg onload=alert(1)>")) },
		"tile too wide":       func(f *fakeImvault) { f.tile = tile(huge.Bytes()) },
		"tile too large": func(f *fakeImvault) {
			f.tile = tile(bytes.Repeat([]byte{0xff}, albumTileFetchLimit+1))
		},
		"tile missing": func(f *fakeImvault) {
			f.tile = func(w http.ResponseWriter) bool { w.WriteHeader(http.StatusInternalServerError); return true }
		},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			s, _, owner, imvault := albumFixture(t)
			imvault.set(change)
			postBody(t, owner, imvault.link())
			if countRows(t, s, "SELECT count(*) FROM album_cards") != 0 {
				t.Fatal("a malformed reply became a card")
			}
			if name == "five tiles" && len(imvault.paths) != 1 {
				t.Fatalf("fetched tiles for a summary with too many: %v", imvault.paths)
			}
			for _, path := range imvault.paths {
				if !strings.HasPrefix(path, "/s/"+imvault.code+"/") {
					t.Fatalf("Folkweave requested %q", path)
				}
			}
		})
	}
}

func TestAlbumCardTextIsCleanedAndEscaped(t *testing.T) {
	_, _, owner, imvault := albumFixture(t)
	imvault.set(func(f *fakeImvault) {
		f.title = "<script>alert(1)</script>\u0007 Lake\u202e\n\ttrip " + strings.Repeat("x", 300)
		f.count = 1
	})
	id := postBody(t, owner, imvault.link())
	page := owner.request("GET", fmt.Sprintf("/posts/%d", id), nil, nil).Body.String()
	if strings.Contains(page, "<script>alert") || !strings.Contains(page, "&lt;script&gt;alert(1)&lt;/script&gt; Lake") || !strings.Contains(page, "1 photo or clip") {
		t.Fatal("the album title was not cleaned and escaped")
	}
	imvault.set(func(f *fakeImvault) { f.title = " \t " })
	id = postBody(t, owner, "untitled "+imvault.link())
	if page := owner.request("GET", fmt.Sprintf("/posts/%d", id), nil, nil).Body.String(); !strings.Contains(page, "Shared album") {
		t.Fatal("an untitled album had no title")
	}
}

func TestShareCodeRecognisesOnlyConfiguredAlbumLinks(t *testing.T) {
	code := token.NewPrefixed("shr").Full
	source, err := imvaultSource(`[{"id":"songstead","url":"https://music.example.org"},{"id":"imvault","url":"https://photos.example.org/vault/"}]`)
	if err != nil || source == nil {
		t.Fatal(source, err)
	}
	for body, want := range map[string]string{
		"look https://photos.example.org/vault/s/" + code + ".": "https://photos.example.org/vault/s/" + code,
		"(https://PHOTOS.example.org/vault/s/" + code + ")":     "https://PHOTOS.example.org/vault/s/" + code,
		"https://photos.example.org/s/" + code:                  "",
		"https://photos.example.org/vault/s/" + code + "/":      "",
		"https://photos.example.org/vaultx/s/" + code:           "",
		"https://photos.example.org.evil.test/vault/s/" + code:  "",
		"https://photos.example.org:8443/vault/s/" + code:       "",
		"https://music.example.org/vault/s/" + code:             "",
		"no links here": "",
		"first https://x.test/ then https://photos.example.org/vault/s/" + code: "https://photos.example.org/vault/s/" + code,
	} {
		got, gotCode, ok := source.shareCode(body)
		if got != want || ok != (want != "") || ok && gotCode != code {
			t.Errorf("%q: got %q %q %v", body, got, gotCode, ok)
		}
	}
	var none *albumSource
	if _, _, ok := none.shareCode("https://photos.example.org/vault/s/" + code); ok {
		t.Fatal("no Imvault recognised a link")
	}
	if source, err := imvaultSource(`[{"id":"songstead","url":"https://music.example.org"}]`); err != nil || source != nil {
		t.Fatal("an Apps menu without Imvault produced a source")
	}
	if _, err := imvaultSource(`[{"id":"imvault","url":"ftp://photos.example.org"}]`); err == nil {
		t.Fatal("an invalid Apps menu was accepted")
	}
}

func TestTilePathKeepsOnlyThisLinksThumbnails(t *testing.T) {
	base := "/s/shr_abc_def"
	for raw, want := range map[string]string{
		"https://anywhere.test/s/shr_abc_def/f/a1b2/thumb":       base + "/f/a1b2/thumb",
		"/s/shr_abc_def/f/a1b2/thumb":                            base + "/f/a1b2/thumb",
		"/s/shr_abc_def/f/a1b2/preview":                          "",
		"/s/shr_abc_def/f//thumb":                                "",
		"/s/shr_abc_def/f/a/b/thumb":                             "",
		"/s/shr_abc_def/f/A1/thumb":                              "",
		"/s/shr_other/f/a1b2/thumb":                              "",
		"/s/shr_abc_def/f/a1b2/thumb?v=1&x=../../y":              base + "/f/a1b2/thumb",
		"/s/shr_abc_def/f/a1b2/thumb#top":                        "",
		"//user@host/s/shr_abc_def/f/a1b2/thumb":                 "",
		"/s/shr_abc_def/f/" + strings.Repeat("a", 65) + "/thumb": "",
	} {
		got, ok := tilePath(raw, base)
		if got != want || ok != (want != "") {
			t.Errorf("%q: got %q %v", raw, got, ok)
		}
	}
}

func TestCardTextProperties(t *testing.T) {
	property := func(value string, limit uint8) bool {
		n := int(limit%250) + 1
		out := cardText(value, n)
		if !utf8.ValidString(out) || utf8.RuneCountInString(out) > n || out != strings.TrimSpace(out) && strings.TrimSpace(out) != "" {
			return false
		}
		for _, r := range out {
			if unicode.IsControl(r) || r == ' ' || r == ' ' {
				return false
			}
		}
		return !strings.Contains(out, "  ")
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 2000, Rand: rand.New(rand.NewSource(7))}); err != nil {
		t.Fatal(err)
	}
}

func TestCopiedTilesKeepOnlyPixels(t *testing.T) {
	source := testJPEG(t, 300, 200)
	// Splice an APP1 (EXIF) segment with a marker straight after the SOI.
	withMetadata := append([]byte{0xff, 0xd8, 0xff, 0xe1, 0x00, 0x0e}, append([]byte("Exif\x00\x00GPSDATA!"), source[2:]...)...)
	out, err := copyAlbumTile(withMetadata)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(out, []byte("GPSDATA")) || bytes.Contains(out, []byte("Exif")) {
		t.Fatal("metadata survived the copy")
	}
	if config, err := jpeg.DecodeConfig(bytes.NewReader(out)); err != nil || config.Width != 300 || config.Height != 200 {
		t.Fatal("a small tile was resized or broken", config, err)
	}
	for _, bad := range [][]byte{nil, []byte("GIF89a"), source[:len(source)/3]} {
		if _, err := copyAlbumTile(bad); err == nil {
			t.Fatalf("accepted a broken tile of %d bytes", len(bad))
		}
	}
}

func TestAlbumCardSchemaAndAtomicity(t *testing.T) {
	s, _, owner, imvault := albumFixture(t)
	id := postBody(t, owner, imvault.link())
	for name, statement := range map[string]string{
		"fifth tile":       "INSERT INTO album_card_tiles(post_id,position,data) VALUES(?,4,x'00')",
		"empty tile":       "INSERT INTO album_card_tiles(post_id,position,data) VALUES(?,3,x'')",
		"oversized tile":   "INSERT INTO album_card_tiles(post_id,position,data) VALUES(?,3,zeroblob(524289))",
		"orphan tile":      "INSERT INTO album_card_tiles(post_id,position,data) VALUES(?+1000,3,x'00')",
		"second card":      "INSERT INTO album_cards(post_id,url,title,file_count,expires_at,checked_at) VALUES(?,'u','t',0,1,1)",
		"untitled card":    "UPDATE album_cards SET title='' WHERE post_id=?",
		"negative count":   "UPDATE album_cards SET file_count=-1 WHERE post_id=?",
		"card for no post": "INSERT INTO album_cards(post_id,url,title,file_count,expires_at,checked_at) VALUES(?+1000,'u','t',0,1,1)",
	} {
		if _, err := s.db.Exec(statement, id); err == nil {
			t.Errorf("the schema accepted a %s", name)
		}
	}

	// A save that fails part way leaves the previous card whole.
	card, err := s.albumCard(t.Context(), id, time.Now())
	if err != nil || card == nil || card.Tiles != 2 {
		t.Fatal("setup", card, err)
	}
	replacement := AlbumCard{URL: "https://x.test/s/y", Title: "Replacement", FileCount: 3, ExpiresAt: time.Now().Add(time.Hour)}
	if err := s.SaveAlbumCard(t.Context(), id, 1, replacement, [][]byte{{1}, make([]byte, albumTileStoreLimit+1)}, time.Now()); err == nil {
		t.Fatal("an oversized tile was saved")
	}
	after, err := s.albumCard(t.Context(), id, time.Now())
	if err != nil || after == nil || after.Title != card.Title || after.Tiles != 2 {
		t.Fatal("a failed save damaged the previous card", after, err)
	}
	if err := s.SaveAlbumCard(t.Context(), id, 1, replacement, make([][]byte, 5), time.Now()); err == nil {
		t.Fatal("five tiles were saved")
	}
	replacement.ExpiresAt = time.Now().Add(-time.Second)
	if err := s.SaveAlbumCard(t.Context(), id, 1, replacement, nil, time.Now()); err == nil {
		t.Fatal("an expired card was saved")
	}

	// Concurrent refreshes of one post leave exactly one card.
	var group sync.WaitGroup
	for range 8 {
		group.Add(1)
		go func() {
			defer group.Done()
			_ = s.SaveAlbumCard(t.Context(), id, 1, AlbumCard{URL: "https://x.test/s/y", Title: "Race", ExpiresAt: time.Now().Add(time.Hour)}, [][]byte{{1}, {2}, {3}}, time.Now())
		}()
	}
	group.Wait()
	if countRows(t, s, "SELECT count(*) FROM album_cards WHERE post_id=?", id) != 1 || countRows(t, s, "SELECT count(*) FROM album_card_tiles WHERE post_id=?", id) != 3 {
		t.Fatal("concurrent saves left a mixed card")
	}
}

func TestAccountArchiveKeepsTheAlbumLinkButNotItsTiles(t *testing.T) {
	s, _, owner, imvault := albumFixture(t)
	postBody(t, owner, imvault.link())
	user, err := s.User(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := s.writeAccountArchive(t.Context(), &out, user); err != nil {
		t.Fatal(err)
	}
	archive, err := zip.NewReader(bytes.NewReader(out.Bytes()), int64(out.Len()))
	if err != nil {
		t.Fatal(err)
	}
	if len(archive.File) != 1 || archive.File[0].Name != "account.json" {
		t.Fatalf("the archive carries more than account.json: %d files", len(archive.File))
	}
	file, err := archive.File[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	var data struct {
		Posts []struct {
			Album map[string]any `json:"album"`
		} `json:"posts"`
	}
	if err := json.NewDecoder(file).Decode(&data); err != nil || len(data.Posts) != 1 {
		t.Fatal(err)
	}
	album := data.Posts[0].Album
	if album["url"] != imvault.link() || album["title"] != "Summer at the lake" || album["file_count"] != float64(7) || album["expires_at"] == nil || len(album) != 4 {
		t.Fatalf("archived album: %v", album)
	}
}
