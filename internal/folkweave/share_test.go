// SPDX-License-Identifier: AGPL-3.0-or-later

package folkweave

import (
	"html"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestShareDraftChecksEveryField(t *testing.T) {
	long := "https://photos.example.org/s/" + strings.Repeat("a", maxShareURL)
	cases := []struct {
		query, text, link string
		ok                bool
	}{
		{"text=Summer+at+the+lake&url=https%3A%2F%2Fphotos.example.org%2Fs%2Fshr_abc", "Summer at the lake", "https://photos.example.org/s/shr_abc", true},
		{"url=https%3A%2F%2Fphotos.example.org%2Fs%2Fshr_abc&text=Summer+at+the+lake", "Summer at the lake", "https://photos.example.org/s/shr_abc", true},
		{"url=http%3A%2F%2Fexample.org%2Fa%3Fb%3Dc%2526d", "", "http://example.org/a?b=c%26d", true},
		{"text=++Lots+of%0A%0Aspace++", "Lots of space", "", true},
		{"text=Only+words&other=ignored", "Only words", "", true},
		{"", "", "", false},
		{"text=&url=", "", "", false},
		{"url=javascript:alert(1)", "", "", false},
		{"url=data:text/html,hi", "", "", false},
		{"url=//example.org/x", "", "", false},
		{"url=/posts/1", "", "", false},
		{"url=https://user:pass@example.org/", "", "", false},
		{"url=https://example.org/%3Cscript%3E%22", "https://example.org/%3Cscript%3E%22", "", false},
		{"url=https://", "", "", false},
		{"url=ftp://example.org/", "", "", false},
		{"text=a&text=b", "", "", false},
		{"url=https://a.example/&url=https://b.example/", "", "", false},
		{"text=" + strings.Repeat("x", maxShareText+1), "", "", false},
		{"text=" + url.QueryEscape(strings.Repeat("\U0001F600", 300)), "", "", false},
		{"text=bad%00byte", "", "", false},
		{"text=bad%FFutf8", "", "", false},
		{"url=" + url.QueryEscape(long), "", "", false},
		{"url=" + url.QueryEscape("https://example.org/"+strings.Repeat("\u00e9", 800)), "", "", false},
	}
	for _, c := range cases {
		q, err := url.ParseQuery(c.query)
		if err != nil {
			t.Fatal(err)
		}
		text, link, ok := shareDraft(q)
		if ok != c.ok || ok && (text != c.text || link != c.link) {
			t.Errorf("%q: got %q %q %v", c.query, text, link, ok)
		}
	}
	if text, _, ok := shareDraft(url.Values{"text": {strings.Repeat("y", maxShareText)}}); !ok || utf8.RuneCountInString(text) != maxShareText {
		t.Error("text of exactly the limit was refused")
	}
}

// Property: whatever arrives, an accepted draft is short, single-line text
// and an absolute web address, and a saved return address reads back the
// same draft.
func TestShareDraftProperty(t *testing.T) {
	random := rand.New(rand.NewPCG(3, 4))
	alphabet := []rune("ab \n\t<>\"'&%?=#:/.\x00é\U0001F600")
	pick := func(n int) string {
		var b strings.Builder
		for range n {
			b.WriteRune(alphabet[random.IntN(len(alphabet))])
		}
		return b.String()
	}
	_, app, _ := webFixture(t)
	for range 3000 {
		q := url.Values{}
		if random.IntN(3) > 0 {
			q.Set("text", pick(random.IntN(40)))
		}
		if random.IntN(3) > 0 {
			q.Set("url", []string{"https://", "http://", "javascript:", ""}[random.IntN(4)]+"example.org/"+pick(random.IntN(30)))
		}
		text, link, ok := shareDraft(q)
		if !ok {
			continue
		}
		if strings.ContainsAny(text, "\n\t\x00") || utf8.RuneCountInString(text) > maxShareText || text != strings.TrimSpace(text) {
			t.Fatalf("text %q", text)
		}
		if link != "" && !strings.HasPrefix(link, "https://") && !strings.HasPrefix(link, "http://") {
			t.Fatalf("link %q", link)
		}
		r, _ := http.NewRequest("GET", "/", nil)
		r.AddCookie(&http.Cookie{Name: app.cookieName("share"), Value: encodeShareReturn(text, link)})
		target, ok := app.shareReturn(r)
		back, err := url.Parse(target)
		if !ok || err != nil || back.Path != "/share" {
			t.Fatalf("return %q %v", target, err)
		}
		if t2, l2, ok := shareDraft(back.Query()); !ok || t2 != text || l2 != link {
			t.Fatalf("round trip changed %q %q into %q %q", text, link, t2, l2)
		}
	}
}

func TestShareRouteFillsTheComposerOnly(t *testing.T) {
	s, _, c := webFixture(t)
	c.signIn(t, "owner")
	w := c.request("GET", "/share?url=https%3A%2F%2Fphotos.example.org%2Fs%2Fshr_abc&text=Summer+%3Cb%3Eat%3C%2Fb%3E+the+lake", nil, nil)
	body := w.Body.String()
	if w.Code != 200 || !strings.Contains(body, ">Summer &lt;b&gt;at&lt;/b&gt; the lake\n\nhttps://photos.example.org/s/shr_abc</textarea>") || !strings.Contains(body, "Nothing is posted until you do.") {
		t.Fatal("composer not filled", w.Code, body)
	}
	if strings.Contains(body, "<b>at</b>") {
		t.Fatal("shared text was not escaped")
	}
	if n := countRows(t, s, "SELECT count(*) FROM posts"); n != 0 {
		t.Fatal("the share link posted by itself")
	}
	// A bad link explains itself and fills in nothing.
	w = c.request("GET", "/share?url=javascript:alert(1)", nil, nil)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "nothing was filled in") || strings.Contains(w.Body.String(), "javascript:") {
		t.Fatal("bad share link", w.Code)
	}
	if w = c.request("GET", "/share?text=fine&url=%zz", nil, nil); w.Code != http.StatusBadRequest {
		t.Fatal("a malformed query was half read", w.Code)
	}
	if w = c.request("POST", "/share?text=x", url.Values{}, nil); w.Code == 200 {
		t.Fatal("share must be GET only", w.Code)
	}
	// Sharing the filled-in draft makes the post as usual.
	values := url.Values{"body": {html.UnescapeString("Summer at the lake\n\nhttps://photos.example.org/s/shr_abc")}, "submission": {testKey()}}
	if w = c.form(t, "/posts", values, false); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
}

func TestShareSignsInFirstAndComesBack(t *testing.T) {
	_, _, c := webFixture(t)
	share := "/share?text=Summer+at+the+lake&url=https%3A%2F%2Fphotos.example.org%2Fs%2Fshr_abc"
	w := c.request("GET", share, nil, nil)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
		t.Fatal("signed out", w.Code, w.Header())
	}
	cookie := c.cookies[c.app.cookieName("share")]
	if cookie == nil || !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode || cookie.MaxAge != shareReturnAge {
		t.Fatal("the draft was not kept for sign-in", cookie)
	}
	c.signIn(t, "owner")
	w = c.request("GET", "/", nil, nil)
	target := w.Header().Get("Location")
	if w.Code != http.StatusSeeOther || !strings.HasPrefix(target, "/share?") {
		t.Fatal("sign-in did not return to the share", w.Code, target)
	}
	if c.cookies[c.app.cookieName("share")] != nil {
		t.Fatal("the return cookie was not cleared")
	}
	w = c.request("GET", target, nil, nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Summer at the lake\n\nhttps://photos.example.org/s/shr_abc</textarea>") {
		t.Fatal("the draft was lost", w.Code)
	}
	// Only once: the next visit to the timeline stays there.
	if w = c.request("GET", "/", nil, nil); w.Code != 200 {
		t.Fatal("the return happened twice", w.Code)
	}
	// A bad share while signed out saves nothing, and a forged cookie is
	// ignored and cleared.
	c.form(t, "/logout", url.Values{}, false)
	c.request("GET", "/share?url=javascript:alert(1)", nil, nil)
	if c.cookies[c.app.cookieName("share")] != nil {
		t.Fatal("a bad share was saved")
	}
	c.cookies[c.app.cookieName("share")] = &http.Cookie{Name: c.app.cookieName("share"), Value: encodeShareReturn("", "javascript:alert(1)")}
	c.signIn(t, "owner")
	if w = c.request("GET", "/", nil, nil); w.Code != 200 || c.cookies[c.app.cookieName("share")] != nil {
		t.Fatal("a forged return cookie was followed or kept", w.Code)
	}
	for _, junk := range []string{"%%%", "bm90IGEgcXVlcnk7Ow", strings.Repeat("A", 5000)} {
		c.cookies[c.app.cookieName("share")] = &http.Cookie{Name: c.app.cookieName("share"), Value: junk}
		if w = c.request("GET", "/", nil, nil); w.Code != 200 {
			t.Fatal("junk cookie", junk, w.Code)
		}
	}
}

func TestShareRouteIsAbsentFromTheReadOnlyDemo(t *testing.T) {
	app, closeDemo, err := NewReadOnlyDemo(t.Context(), Config{BaseURL: "http://example.test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeDemo() })
	c := &testClient{app: app, cookies: map[string]*http.Cookie{}}
	if code := c.request("GET", "/share?text=hi", nil, nil).Code; code != 404 {
		t.Fatal("the demo offered sharing", code)
	}
}

// The timeline opens on people's posts: the form waits behind one line, and
// opens by itself only when it already holds something.
func TestComposerOpensOnlyWithContent(t *testing.T) {
	_, _, c := webFixture(t)
	c.signIn(t, "owner")
	for path, open := range map[string]bool{"/": false, "/share?text=Hello": true, "/share?url=javascript:alert(1)": true} {
		body := c.request("GET", path, nil, nil).Body.String()
		if strings.Count(body, `<details class="composer-box"`) != 1 || strings.Contains(body, `<details class="composer-box" x-ref="box" open>`) != open {
			t.Errorf("%s: form open should be %v", path, open)
		}
	}
}
