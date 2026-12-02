package folkweave

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestTimelinePinsAreOwnerManaged(t *testing.T) {
	s, app, owner := webFixture(t)
	memberID := testMember(t, s, "member")
	owner.signIn(t, "owner")
	member := &testClient{app: app, cookies: map[string]*http.Cookie{}}
	member.signIn(t, "member")
	id, err := s.CreatePost(t.Context(), memberID, "Bring spare <batteries> this Friday", testKey(), nil)
	if err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/posts/%d", id)
	if w := member.form(t, path+"/pin", url.Values{"pin": {"true"}}, false); w.Code != 403 {
		t.Fatal("non-owner pinned a post", w.Code)
	}
	if w := owner.request("POST", path+"/pin", url.Values{"pin": {"true"}}, nil); w.Code != 403 {
		t.Fatal("pin mutation accepted without CSRF", w.Code)
	}
	if w := owner.form(t, path+"/pin", url.Values{"pin": {"true", "false"}}, false); w.Code != 400 {
		t.Fatal("ambiguous pin accepted", w.Code)
	}
	if w := owner.form(t, path+"/pin", url.Values{"pin": {"true"}}, false); w.Code != 303 {
		t.Fatal("owner could not pin post", w.Code)
	}
	w := member.request(http.MethodGet, "/", nil, nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `aria-label="Pinned posts"`) ||
		!strings.Contains(w.Body.String(), "Bring spare &lt;batteries&gt;") {
		t.Fatal("pinned post is missing or rendered as HTML")
	}
	if w := owner.request(http.MethodGet, path, nil, nil); !strings.Contains(w.Body.String(), "Unpin from timeline") {
		t.Fatal("owner cannot see the pinned state")
	}
	if w := owner.form(t, path+"/pin", url.Values{"pin": {"false"}}, false); w.Code != 303 {
		t.Fatal("owner could not unpin post", w.Code)
	}
	if w := member.request(http.MethodGet, "/", nil, nil); strings.Contains(w.Body.String(), `aria-label="Pinned posts"`) {
		t.Fatal("unpinned item remained in timeline pins")
	}
}

func TestTimelinePinLimitAndDeletion(t *testing.T) {
	s := testStore(t)
	member := testMember(t, s, "member")
	var ids []int64
	for i := range maxPins + 1 {
		id, err := s.CreatePost(t.Context(), 1, fmt.Sprintf("Post %d", i), testKey(), nil)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	for _, id := range ids[:maxPins] {
		if err := s.pinPost(t.Context(), 1, id, true); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.pinPost(t.Context(), member, ids[0], false); !errors.Is(err, ErrForbidden) {
		t.Fatal("member changed a pin through the store", err)
	}
	if err := s.pinPost(t.Context(), 1, ids[0], true); err != nil {
		t.Fatal("pin retry should be idempotent", err)
	}
	if err := s.pinPost(t.Context(), 1, ids[maxPins], true); !errors.Is(err, ErrConflict) {
		t.Fatal("pin limit was not enforced", err)
	}
	if _, err := s.db.Exec("DELETE FROM posts WHERE id=?", ids[0]); err != nil {
		t.Fatal(err)
	}
	if err := s.pinPost(t.Context(), 1, ids[maxPins], true); err != nil {
		t.Fatal("removed post kept its pin", err)
	}
}
