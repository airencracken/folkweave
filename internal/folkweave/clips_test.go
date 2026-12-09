// SPDX-License-Identifier: AGPL-3.0-or-later

package folkweave

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"math/rand/v2"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The fixtures in testdata were made with ffmpeg from its test patterns; the
// clips carry a title, comment, location, date and track name that all
// contain SECRET.
func readClip(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// padWebM grows a WebM clip with a Void element after its Segment.
func padWebM(t *testing.T, size int) []byte {
	t.Helper()
	data := readClip(t, "clip.webm")
	pad := make([]byte, size-len(data))
	voidElement(pad, 0, len(pad))
	return append(data, pad...)
}

func TestNormalizeClipKeepsVideoAndRemovesMetadata(t *testing.T) {
	for _, name := range []string{"clip.webm", "clip.mp4"} {
		original := readClip(t, name)
		if !bytes.Contains(original, []byte("SECRET")) {
			t.Fatal(name, "fixture lost its metadata")
		}
		kept := bytes.Clone(original)
		clip, err := NormalizeClip(original, "A test pattern")
		if err != nil {
			t.Fatal(name, err)
		}
		if !bytes.Equal(original, kept) {
			t.Fatal(name, "NormalizeClip changed its input")
		}
		want := strings.TrimPrefix(filepath.Ext(name), ".")
		if clip.Kind != want || clip.MIME() != "video/"+want || clip.Width != 64 || clip.Height != 48 || clip.Size != int64(len(original)) || len(clip.Data) != len(original) {
			t.Fatalf("%s: %+v", name, clip)
		}
		// The sound encoder's name inside the AAC stream stays; the one in the
		// MP4 sample description goes.
		for _, leak := range []string{"SECRET", "Lavf", "libx264", "+51.5"} {
			if bytes.Contains(clip.Data, []byte(leak)) {
				t.Fatalf("%s still contains %q", name, leak)
			}
		}
		// A cleaned clip is clean already, so cleaning it again changes nothing.
		again, err := NormalizeClip(clip.Data, "A test pattern")
		if err != nil || !bytes.Equal(again.Data, clip.Data) {
			t.Fatal(name, "cleaning is not stable", err)
		}
		if _, err := exec.LookPath("ffmpeg"); err == nil {
			path := filepath.Join(t.TempDir(), name)
			if err := os.WriteFile(path, clip.Data, 0o600); err != nil {
				t.Fatal(err)
			}
			if out, err := exec.Command("ffmpeg", "-v", "error", "-xerror", "-i", path, "-f", "null", "-").CombinedOutput(); err != nil {
				t.Fatalf("%s no longer plays: %v %s", name, err, out)
			}
		}
	}
}

func TestNormalizeClipRefusesWhatItCantClean(t *testing.T) {
	jpeg := testPhoto(t).Data
	quicktime := bytes.Clone(readClip(t, "clip.mp4"))
	copy(quicktime[8:12], "qt  ") // the compatible brands still list isom
	mkv := bytes.Replace(readClip(t, "clip.webm"), []byte("webm"), []byte("mkvx"), 1)
	cases := []struct {
		name string
		data []byte
		alt  string
		want error
	}{
		{"subtitled WebM", readClip(t, "subtitled.webm"), "", errClipTrack},
		{"subtitled MP4", readClip(t, "subtitled.mp4"), "", errClipTrack},
		{"sound only", readClip(t, "audio.webm"), "", errClipNoVideo},
		{"a photo", jpeg, "", errClipFormat},
		{"QuickTime", quicktime, "", errClipFormat},
		{"Matroska that is not WebM", mkv, "", errClipFormat},
		{"empty", nil, "", errClipFormat},
		{"text", []byte("<html><script>alert(1)</script>"), "", errClipFormat},
		{"too large", padWebM(t, MaxClipBytes+1), "", errClipTooLarge},
		{"junk after the clip", append(readClip(t, "clip.webm"), "trailing"...), "", errClipFormat},
		{"tags after the clip", append(readClip(t, "clip.webm"), 0x12, 0x54, 0xc3, 0x67, 0x84, 'S', 'E', 'C', 'R'), "", errClipFormat},
	}
	for _, c := range cases {
		if _, err := NormalizeClip(c.data, c.alt); !errors.Is(err, c.want) {
			t.Errorf("%s: got %v, want %v", c.name, err, c.want)
		}
	}
	if _, err := NormalizeClip(readClip(t, "clip.webm"), strings.Repeat("a", 1001)); err == nil {
		t.Error("a 1,001 character description was accepted")
	}
	if _, err := NormalizeClip(readClip(t, "clip.webm"), "bad\x00control"); err == nil {
		t.Error("a description with a control character was accepted")
	}
	if clip, err := NormalizeClip(padWebM(t, MaxClipBytes), ""); err != nil || clip.Size != MaxClipBytes {
		t.Error("a clip of exactly the limit was refused", err)
	}
}

// Adversarial input: every truncation and thousands of corrupted copies must
// either be refused or come back as a clip of the same size, never panic.
func TestNormalizeClipSurvivesDamagedFiles(t *testing.T) {
	random := rand.New(rand.NewPCG(7, 9))
	for _, name := range []string{"clip.webm", "clip.mp4", "subtitled.webm", "subtitled.mp4"} {
		original := readClip(t, name)
		for cut := 0; cut < len(original); cut += 1 + cut/40 {
			if clip, err := NormalizeClip(original[:cut], ""); err == nil && clip.Size != int64(cut) {
				t.Fatal(name, "truncated clip changed size")
			}
		}
		for range 3000 {
			damaged := bytes.Clone(original)
			for range 1 + random.IntN(8) {
				damaged[random.IntN(len(damaged))] = byte(random.Uint32())
			}
			if clip, err := NormalizeClip(damaged, ""); err == nil && (clip.Size != int64(len(damaged)) || clip.Kind == "") {
				t.Fatal(name, "a damaged clip came back wrong")
			}
		}
	}
}

func FuzzNormalizeClip(f *testing.F) {
	for _, name := range []string{"clip.webm", "clip.mp4", "subtitled.webm"} {
		data, err := os.ReadFile(filepath.Join("testdata", name))
		if err != nil {
			f.Fatal(err)
		}
		f.Add(data)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if clip, err := NormalizeClip(data, ""); err == nil {
			if again, err := NormalizeClip(clip.Data, ""); err != nil || !bytes.Equal(again.Data, clip.Data) {
				t.Fatal("cleaning is not stable")
			}
		}
	})
}

// Property: a Void element of any length parses as one element that fills
// exactly the span it replaced.
func TestVoidElementFillsItsSpanProperty(t *testing.T) {
	for length := 2; length < 600; length++ {
		b := bytes.Repeat([]byte{0xff}, length)
		voidElement(b, 0, length)
		e, ok := readElement(b, 0, length)
		if !ok || e.id != ebmlVoid || e.end != length || e.unknownSize {
			t.Fatalf("length %d: %+v %v", length, e, ok)
		}
	}
}

// Property: a stored clip reads back the same through any range.
func TestClipChunksAndReaderProperty(t *testing.T) {
	s := testStore(t)
	random := rand.New(rand.NewPCG(1, 2))
	for _, size := range []int{1, clipChunkBytes - 1, clipChunkBytes, clipChunkBytes + 1, 3*clipChunkBytes + 17} {
		data := make([]byte, size)
		for i := range data {
			data[i] = byte(random.Uint32())
		}
		chunks := clipChunks(data)
		if !bytes.Equal(bytes.Join(chunks, nil), data) || len(chunks) != (size+clipChunkBytes-1)/clipChunkBytes {
			t.Fatal("chunks do not rebuild the clip", size)
		}
		clip := Clip{Kind: "webm", Size: int64(size), Data: data}
		var postID int64
		if err := s.db.QueryRow("INSERT INTO posts(user_id,body,created_at,submission_key,fingerprint) VALUES(1,'clip',1,?,?) RETURNING id", testKey(), testKey()).Scan(&postID); err != nil {
			t.Fatal(err)
		}
		tx, err := s.db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		if err := addClips(testContext, tx, postID, []Clip{clip}); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		stored := (*s.mustClips(t, postID))[0]
		for range 40 {
			from := random.Int64N(int64(size))
			length := 1 + random.Int64N(int64(size)-from)
			reader := s.clipReader(testContext, stored)
			if _, err := reader.Seek(from, io.SeekStart); err != nil {
				t.Fatal(err)
			}
			got := make([]byte, length)
			if _, err := io.ReadFull(reader, got); err != nil || !bytes.Equal(got, data[from:from+length]) {
				t.Fatalf("size %d range %d+%d read wrong: %v", size, from, length, err)
			}
		}
		all, err := io.ReadAll(s.clipReader(testContext, stored))
		if err != nil || !bytes.Equal(all, data) {
			t.Fatal("a whole read differs", err)
		}
		end, err := s.clipReader(testContext, stored).Seek(-1, io.SeekEnd)
		if err != nil || end != int64(size)-1 {
			t.Fatal("seek from the end", end, err)
		}
		if _, err := s.clipReader(testContext, stored).Seek(-1, io.SeekStart); err == nil {
			t.Fatal("a negative position was accepted")
		}
	}
}

func (s *Store) mustClips(t *testing.T, postID int64) *[]Clip {
	t.Helper()
	clips, err := s.clipLists(testContext, fmt.Sprintf("[%d]", postID))
	if err != nil || len(clips[postID]) == 0 {
		t.Fatal("no clips", err)
	}
	list := clips[postID]
	return &list
}

type upload struct {
	field, name string
	data        []byte
}

// postMultipart shares a post through the router with the given fields and
// files.
func postMultipart(t *testing.T, c *testClient, fields map[string][]string, files ...upload) *httptest.ResponseRecorder {
	t.Helper()
	var buffer bytes.Buffer
	writer := multipart.NewWriter(&buffer)
	_ = writer.WriteField("csrf", c.csrf(t))
	if _, ok := fields["submission"]; !ok {
		_ = writer.WriteField("submission", testKey())
	}
	for key, values := range fields {
		for _, value := range values {
			_ = writer.WriteField(key, value)
		}
	}
	for _, file := range files {
		part, err := writer.CreateFormFile(file.field, file.name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = part.Write(file.data)
	}
	_ = writer.Close()
	r := httptest.NewRequest("POST", "http://example.test/posts", &buffer)
	r.RemoteAddr = "192.0.2.50:12345"
	r.Header.Set("Content-Type", writer.FormDataContentType())
	for _, cookie := range c.cookies {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	c.app.ServeHTTP(w, r)
	c.app.background.wait()
	return w
}

func fakePosters(calls *int) posterMaker {
	return func(_ context.Context, path, kind string) ([]byte, error) {
		*calls++
		if _, err := os.Stat(path); err != nil || kind == "" {
			return nil, errors.New("no clip file")
		}
		frame := image.NewRGBA(image.Rect(0, 0, 1280, 720))
		frame.Set(3, 3, color.RGBA{R: 200, A: 255})
		var out bytes.Buffer
		err := png.Encode(&out, frame)
		return out.Bytes(), err
	}
}

func TestClipsThroughTheRouter(t *testing.T) {
	s, app, c := webFixture(t)
	calls := 0
	app.posters = fakePosters(&calls)
	c.signIn(t, "owner")
	webm, mp4 := readClip(t, "clip.webm"), readClip(t, "clip.mp4")
	w := postMultipart(t, c, map[string][]string{"body": {"Two clips"}, "clip_alt": {"A test pattern", "The same, as MP4"}},
		upload{"clips", "a.webm", webm}, upload{"clips", "b.mp4", mp4})
	if w.Code != http.StatusSeeOther {
		t.Fatal(w.Code, w.Body.String())
	}
	post, err := s.Post(testContext, 1, 1)
	if err != nil || len(post.Clips) != 2 || post.Clips[0].Kind != "webm" || post.Clips[1].Kind != "mp4" || post.Clips[0].Alt != "A test pattern" {
		t.Fatalf("clips not attached in order: %+v %v", post.Clips, err)
	}
	if calls != 2 || !post.Clips[0].Poster || !post.Clips[1].Poster {
		t.Fatal("posters were not made in the background", calls, post.Clips)
	}
	clip := post.Clips[0]

	// The page plays clips only when asked, with a poster and a fallback link.
	page := c.request("GET", "/posts/1", nil, nil).Body.String()
	for _, want := range []string{`<video controls preload="none" playsinline poster="` + clip.PosterURL() + `"`, `<source src="` + clip.URL() + `" type="video/webm">`, `aria-label="A test pattern"`, `download="clip.webm"`} {
		if !strings.Contains(page, want) {
			t.Fatalf("the post page lacks %s", want)
		}
	}

	// Range requests let players seek.
	w = c.request("GET", clip.URL(), nil, map[string]string{"Range": "bytes=100-199"})
	if w.Code != http.StatusPartialContent || w.Body.Len() != 100 || w.Header().Get("Content-Range") != fmt.Sprintf("bytes 100-199/%d", clip.Size) || w.Header().Get("Accept-Ranges") != "bytes" {
		t.Fatal("range", w.Code, w.Header(), w.Body.Len())
	}
	stored, _ := io.ReadAll(s.clipReader(testContext, clip))
	if !bytes.Equal(w.Body.Bytes(), stored[100:200]) {
		t.Fatal("range returned the wrong bytes")
	}
	w = c.request("GET", clip.URL(), nil, nil)
	if w.Code != 200 || w.Header().Get("Content-Type") != "video/webm" || w.Header().Get("X-Content-Type-Options") != "nosniff" || int64(w.Body.Len()) != clip.Size || bytes.Contains(w.Body.Bytes(), []byte("SECRET")) {
		t.Fatal("whole clip", w.Code, w.Header())
	}
	if w = c.request("GET", clip.URL(), nil, map[string]string{"Range": fmt.Sprintf("bytes=%d-", clip.Size+5)}); w.Code != http.StatusRequestedRangeNotSatisfiable {
		t.Fatal("an impossible range", w.Code)
	}
	w = c.request("GET", clip.PosterURL(), nil, nil)
	poster, _, err := image.DecodeConfig(bytes.NewReader(w.Body.Bytes()))
	if w.Code != 200 || w.Header().Get("Content-Type") != "image/jpeg" || err != nil || poster.Width != posterWidth || poster.Height != 540 {
		t.Fatal("poster", w.Code, poster, err)
	}
	for _, path := range []string{"/clips/nothex", "/clips/" + strings.Repeat("a", 32), "/clips/" + strings.Repeat("a", 32) + "/poster"} {
		if code := c.request("GET", path, nil, nil).Code; code != 404 {
			t.Error(path, code)
		}
	}

	// The export carries the member's own clips.
	w = c.request("GET", "/account/export", nil, nil)
	archive, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]int64{}
	for _, file := range archive.File {
		names[file.Name] = int64(file.UncompressedSize64)
	}
	if names["clips/"+clip.ID+".webm"] != clip.Size || names["clips/"+post.Clips[1].ID+".mp4"] != post.Clips[1].Size {
		t.Fatal("the export lacks the clips", names)
	}

	// Signed out, clips and posters are not there.
	c.form(t, "/logout", url.Values{}, false)
	for _, path := range []string{clip.URL(), clip.PosterURL()} {
		if code := c.request("GET", path, nil, nil).Code; code != 404 {
			t.Fatal("signed out", path, code)
		}
	}

	// Removing the post removes its clips, chunks and posters.
	if _, err := s.db.Exec("DELETE FROM posts WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, s, "SELECT (SELECT count(*) FROM clips)+(SELECT count(*) FROM clip_chunks)"); n != 0 {
		t.Fatal("clips outlived their post", n)
	}
}

func TestClipLimitsAndRefusals(t *testing.T) {
	s, app, c := webFixture(t)
	app.posters = nil
	c.signIn(t, "owner")
	webm := readClip(t, "clip.webm")
	photo := testPhoto(t).Data
	refuse := func(name, want string, fields map[string][]string, files ...upload) {
		t.Helper()
		if fields == nil {
			fields = map[string][]string{}
		}
		fields["body"] = []string{"Keep this draft"}
		w := postMultipart(t, c, fields, files...)
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), want) || !strings.Contains(w.Body.String(), "Keep this draft") {
			t.Fatalf("%s: %d, want %q in %s", name, w.Code, want, w.Body)
		}
		if n := countRows(t, s, "SELECT count(*) FROM posts"); n != 0 {
			t.Fatal(name, "made a post")
		}
	}
	four := []upload{{"clips", "1.webm", webm}, {"clips", "2.webm", webm}, {"clips", "3.webm", webm}, {"clips", "4.webm", webm}}
	refuse("four clips", "Choose up to 3 clips.", nil, four...)
	mixed := []upload{{"clips", "1.webm", webm}}
	for i := range MaxPhotos {
		mixed = append(mixed, upload{"photos", fmt.Sprintf("%d.jpg", i), photo})
	}
	refuse("eleven attachments", "up to 10 photos and clips together", nil, mixed...)
	refuse("a photo as a clip", "Choose WebM or MP4 video clips.", nil, upload{"clips", "photo.webm", photo})
	refuse("a subtitled clip", "subtitle", nil, upload{"clips", "s.mp4", readClip(t, "subtitled.mp4")})
	refuse("a stray description", "Each clip description needs a matching clip.", map[string][]string{"clip_alt": {"No clip here"}})
	refuse("too large", "Choose clips up to 20 MiB each.", nil, upload{"clips", "big.webm", padWebM(t, MaxClipBytes+1)})
	big := padWebM(t, 14<<20)
	refuse("over the post limit", "A post&#39;s clips can add up to 40 MiB.", nil, upload{"clips", "1.webm", big}, upload{"clips", "2.webm", big}, upload{"clips", "3.webm", big})
	refuse("an unknown file field", "", nil, upload{"video", "1.webm", webm})

	// The store refuses the same things if a caller skips the handler.
	clip, err := NormalizeClip(webm, "")
	if err != nil {
		t.Fatal(err)
	}
	photos := make([]Photo, MaxPhotos)
	for i := range photos {
		photos[i] = testPhoto(t)
	}
	bad := clip
	bad.Kind = "mov"
	for name, args := range map[string]struct {
		photos []Photo
		clips  []Clip
	}{
		"four clips":         {nil, []Clip{clip, clip, clip, clip}},
		"eleven attachments": {photos, []Clip{clip}},
		"an unknown kind":    {nil, []Clip{bad}},
		"a size mismatch":    {nil, []Clip{{Kind: "webm", Size: 9, Data: webm}}},
	} {
		if _, err := s.createPost(testContext, 1, "", testKey(), args.photos, args.clips, nil, nil); !errors.Is(err, ErrInvalid) {
			t.Error(name, err)
		}
	}
	// A clip alone is a post.
	if _, err := s.createPost(testContext, 1, "", testKey(), nil, []Clip{clip}, nil, nil); err != nil {
		t.Fatal("a clip-only post was refused", err)
	}
}

func TestClipAPIContractAndRoutes(t *testing.T) {
	s, _, c := webFixture(t)
	c.signIn(t, "owner")
	clip, err := NormalizeClip(readClip(t, "clip.mp4"), "Pattern")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.createPost(testContext, 1, "With a clip", testKey(), nil, []Clip{clip}, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.createPost(testContext, 1, "Without", testKey(), nil, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	w := c.request("GET", "/api/v1/posts", nil, nil)
	var raw struct {
		Posts []map[string]json.RawMessage `json:"posts"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &raw); err != nil || len(raw.Posts) != 2 {
		t.Fatal(err, w.Body.String())
	}
	if string(raw.Posts[0]["clips"]) != "[]" {
		t.Fatal("a post without clips must list an empty array", string(raw.Posts[0]["clips"]))
	}
	var clips []map[string]any
	if err := json.Unmarshal(raw.Posts[1]["clips"], &clips); err != nil || len(clips) != 1 {
		t.Fatal(err)
	}
	keys := make([]string, 0, len(clips[0]))
	for key := range clips[0] {
		keys = append(keys, key)
	}
	if fmt.Sprint(len(keys)) != "7" || clips[0]["kind"] != "mp4" || clips[0]["alt"] != "Pattern" || clips[0]["width"] != float64(64) || clips[0]["poster"] != false {
		t.Fatal("clip contract", clips[0])
	}
	if _, ok := clips[0]["data"]; ok {
		t.Fatal("the API leaked clip bytes")
	}
	// Route existence, and the policy that lets the page play its own clips.
	id := clips[0]["id"].(string)
	if code := c.request("GET", "/clips/"+id, nil, nil).Code; code != 200 {
		t.Fatal("clip route", code)
	}
	if code := c.request("GET", "/clips/"+id+"/poster", nil, nil).Code; code != 404 {
		t.Fatal("a missing poster", code)
	}
	if code := c.request("POST", "/clips/"+id, nil, nil).Code; code != http.StatusMethodNotAllowed && code != http.StatusForbidden {
		t.Fatal("clips are read-only", code)
	}
	csp := c.request("GET", "/", nil, nil).Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "media-src 'self'") || strings.Contains(csp, "media-src *") {
		t.Fatal("csp", csp)
	}
}

func TestClipSchemaAndAtomicPosts(t *testing.T) {
	s := testStore(t)
	clip, err := NormalizeClip(readClip(t, "clip.webm"), "")
	if err != nil {
		t.Fatal(err)
	}
	// A failure partway through storing a clip leaves no post behind.
	if _, err := s.db.Exec("CREATE TEMP TRIGGER fail_chunk BEFORE INSERT ON clip_chunks BEGIN SELECT RAISE(ABORT,'disk full'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.createPost(testContext, 1, "Half a clip", testKey(), []Photo{testPhoto(t)}, []Clip{clip}, nil, nil); err == nil {
		t.Fatal("the failure was hidden")
	}
	if n := countRows(t, s, "SELECT (SELECT count(*) FROM posts)+(SELECT count(*) FROM photos)+(SELECT count(*) FROM clips)"); n != 0 {
		t.Fatal("a failed post left rows behind", n)
	}
	if _, err := s.db.Exec("DROP TRIGGER fail_chunk"); err != nil {
		t.Fatal(err)
	}
	id, err := s.createPost(testContext, 1, "Whole", testKey(), nil, []Clip{clip}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	clipID := (*s.mustClips(t, id))[0].ID
	metrics, err := s.Metrics(testContext, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]int64{}
	for _, m := range metrics {
		found[m.Label] = m.Value
	}
	if found["Video clips"] != 1 || found["Clip bytes"] != clip.Size {
		t.Fatal("clip metrics", found)
	}
	for _, statement := range []string{
		"INSERT INTO clips(id,post_id,position,kind,alt,size) VALUES('short',1,1,'webm','',1)",
		fmt.Sprintf("INSERT INTO clips(id,post_id,position,kind,alt,size) VALUES('%s',%d,1,'mov','',1)", strings.Repeat("b", 32), id),
		fmt.Sprintf("INSERT INTO clips(id,post_id,position,kind,alt,size) VALUES('%s',%d,3,'webm','',1)", strings.Repeat("b", 32), id),
		fmt.Sprintf("INSERT INTO clips(id,post_id,position,kind,alt,size) VALUES('%s',%d,0,'webm','',1)", strings.Repeat("b", 32), id),
		fmt.Sprintf("INSERT INTO clips(id,post_id,position,kind,alt,size) VALUES('%s',%d,1,'webm','',20971521)", strings.Repeat("b", 32), id),
		fmt.Sprintf("INSERT INTO clips(id,post_id,position,kind,alt,size) VALUES('%s',999,1,'webm','',1)", strings.Repeat("b", 32)),
		fmt.Sprintf("INSERT INTO clip_chunks(clip_id,seq,data) VALUES('%s',0,x'00')", clipID),
		fmt.Sprintf("INSERT INTO clip_chunks(clip_id,seq,data) VALUES('%s',80,x'00')", clipID),
		fmt.Sprintf("INSERT INTO clip_chunks(clip_id,seq,data) VALUES('%s',5,zeroblob(262145))", clipID),
		fmt.Sprintf("UPDATE clips SET poster=zeroblob(524289) WHERE id='%s'", clipID),
	} {
		if _, err := s.db.Exec(statement); err == nil {
			t.Errorf("the schema allowed %s", statement)
		}
	}
}

func TestSchemaTenAddsClipsOnUpgrade(t *testing.T) {
	dir := downgrade(t, 9, "DROP TABLE clip_chunks", "DROP TABLE clips")
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.Check(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, s, "SELECT count(*) FROM sqlite_schema WHERE type='table' AND name IN ('clips','clip_chunks')"); n != 2 {
		t.Fatalf("the upgrade made %d of the 2 clip tables", n)
	}
}

func TestPosterJPEGKeepsOnlyPixels(t *testing.T) {
	if _, err := posterJPEG([]byte("not an image")); err == nil {
		t.Fatal("junk became a poster")
	}
	huge := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x01\x00\x00\x00\x01\x00\x00\x08\x02\x00\x00\x00")
	if _, err := posterJPEG(huge); err == nil {
		t.Fatal("a 65536 by 65536 frame was decoded")
	}
	frame := image.NewRGBA(image.Rect(0, 0, 320, 180))
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, frame); err != nil {
		t.Fatal(err)
	}
	out, err := posterJPEG(buffer.Bytes())
	config, format, decodeErr := image.DecodeConfig(bytes.NewReader(out))
	if err != nil || decodeErr != nil || format != "jpeg" || config.Width != 320 || config.Height != 180 {
		t.Fatal("small frames keep their size", err, decodeErr, format, config)
	}
}

// The real ffmpeg poster maker, when ffmpeg is installed.
func TestFFmpegPosterWhenAvailable(t *testing.T) {
	maker := ffmpegPoster()
	if maker == nil {
		t.Skip("ffmpeg is not installed; clips have no posters")
	}
	for _, name := range []string{"clip.webm", "clip.mp4"} {
		path := filepath.Join(t.TempDir(), name)
		clip, err := NormalizeClip(readClip(t, name), "")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, clip.Data, 0o600); err != nil {
			t.Fatal(err)
		}
		frame, err := maker(t.Context(), path, clip.Kind)
		if err != nil {
			t.Fatal(name, err)
		}
		poster, err := posterJPEG(frame)
		if err != nil {
			t.Fatal(name, err)
		}
		if config, _, err := image.DecodeConfig(bytes.NewReader(poster)); err != nil || config.Width != 64 {
			t.Fatal(name, config, err)
		}
	}
	// A cancelled context stops ffmpeg.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := maker(ctx, filepath.Join("testdata", "clip.webm"), "webm"); err == nil {
		t.Fatal("ffmpeg ran after cancellation")
	}
}

func TestLimitedWriterStopsAtTheLimit(t *testing.T) {
	var out bytes.Buffer
	w := &limitedWriter{w: &out, left: 4}
	if n, err := w.Write([]byte("abcd")); n != 4 || err != nil {
		t.Fatal(n, err)
	}
	if _, err := w.Write([]byte("e")); err == nil || out.String() != "abcd" {
		t.Fatal("wrote past the limit", out.String())
	}
}
