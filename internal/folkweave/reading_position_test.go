package folkweave

import (
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

func TestReadingPositionReturnsToPostLists(t *testing.T) {
	s, _, client := webFixture(t)
	client.signIn(t, "owner")
	id, err := s.CreatePost(t.Context(), 1, "Starlight on the edge of town", testKey(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SavePost(t.Context(), 1, id, true); err != nil {
		t.Fatal(err)
	}
	postURL := fmt.Sprintf("/posts/%d", id)
	for _, tc := range []struct {
		list, label, anchor, link string
	}{
		{"/", "Back to the timeline", fmt.Sprintf("post-%d", id), "post-date"},
		{"/saved", "Back to saved posts", fmt.Sprintf("post-%d", id), "post-date"},
		{"/catch-up", "Back to Catch up", fmt.Sprintf("post-%d", id), "post-date"},
		{"/people/1", "Back to the member’s posts", fmt.Sprintf("post-%d", id), "post-date"},
		{"/search?q=Starlight&kind=post", "Back to search results", fmt.Sprintf("result-%d-0-0-0", id), ""},
	} {
		t.Run(tc.list, func(t *testing.T) {
			list := client.request(http.MethodGet, tc.list, nil, nil)
			body := list.Body.String()
			if list.Code != http.StatusOK || !strings.Contains(body, `id="`+tc.anchor+`"`) {
				t.Fatalf("list returned %d without the post anchor %q", list.Code, tc.anchor)
			}
			link := `href="(` + regexp.QuoteMeta(postURL) + `\?[^"]+)"`
			if tc.link != "" {
				link = `class="` + tc.link + `" ` + link
			}
			match := regexp.MustCompile(link).FindStringSubmatch(body)
			if len(match) != 2 {
				t.Fatal("missing detail link")
			}
			detailURL := html.UnescapeString(match[1])
			detail := client.request(http.MethodGet, detailURL, nil, nil)
			want := tc.list + "#" + tc.anchor
			if detail.Code != http.StatusOK || !strings.Contains(detail.Body.String(), `class="back" href="`+html.EscapeString(want)+`">`+tc.label+`</a>`) {
				t.Fatalf("detail returned %d without a back link to %q", detail.Code, want)
			}
		})
	}
}

func TestReadingPositionSurvivesReply(t *testing.T) {
	s, _, client := webFixture(t)
	client.signIn(t, "owner")
	id, err := s.CreatePost(t.Context(), 1, "An open discussion", testKey(), nil)
	if err != nil {
		t.Fatal(err)
	}
	target := fmt.Sprintf("/saved#post-%d", id)
	query := url.Values{"return_to": {target}}.Encode()
	path := fmt.Sprintf("/posts/%d", id)
	values := url.Values{"body": {"A new reply"}, "submission": {testKey()}}
	w := client.form(t, path+"/replies?"+query, values, true)
	wantForm := `action="` + html.EscapeString(path+"/replies?"+query) + `"`
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), wantForm) {
		t.Fatalf("HTMX reply lost its return context: %d", w.Code)
	}
	w = client.form(t, path+"/replies?"+query, values, false)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != path+"?"+query+"#replies" {
		t.Fatalf("reply returned %d to %q", w.Code, w.Header().Get("Location"))
	}
	count := 0
	if err := s.db.QueryRow("SELECT count(*) FROM replies").Scan(&count); err != nil || count != 1 {
		t.Fatalf("retry with return context changed reply count: %d %v", count, err)
	}
}

func TestReadingPositionRejectsUnsafeReturn(t *testing.T) {
	for _, input := range []string{
		"//evil.example/#post-1", "https://evil.example/#post-1", "/%2f/evil.example", "/saved%2f../",
		"/\\evil.example", "/logout", "/posts/1", "/people/../../saved", "/people/0#post-1",
		"/saved?before=%ZZ#post-1", "/?page=1#post-%00", "/?page=1#post-0", "/search?q=hello#post-1",
	} {
		if back := postReturn(url.Values{"return_to": {input}}); back.URL != "/" {
			t.Errorf("accepted %q as %q", input, back.URL)
		}
	}
	if back := postReturn(url.Values{"return_to": {"/saved#post-1", "/#post-1"}}); back.URL != "/" {
		t.Fatalf("accepted duplicate return_to as %q", back.URL)
	}
}

func FuzzReadingPositionRoundTrip(f *testing.F) {
	f.Add("trails & skies", int64(1))
	f.Add("日本語 #search", int64(9223372036854775807))
	f.Fuzz(func(t *testing.T, query string, id int64) {
		if id < 1 || len(query) > 120 {
			return
		}
		list := "/search?" + url.Values{"q": {query}}.Encode()
		anchor := fmt.Sprintf("result-%d-1-2-0", id)
		detail, err := url.Parse(listPostLink(fmt.Sprintf("/posts/%d#reply-2", id), list, anchor))
		if err != nil || detail.Fragment != "reply-2" {
			t.Fatalf("lost destination fragment: %v %v", detail, err)
		}
		if back := postReturn(detail.Query()); back.URL != list+"#"+anchor {
			t.Fatalf("lost return context: %q", back.URL)
		}
	})
}
