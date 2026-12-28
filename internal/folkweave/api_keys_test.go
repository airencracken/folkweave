// SPDX-License-Identifier: AGPL-3.0-or-later

package folkweave

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/airencracken/comfylib/apiscope"
	"github.com/airencracken/comfylib/apiscope/apiscopetest"
	"github.com/airencracken/comfylib/token"
	"golang.org/x/crypto/bcrypt"
)

// testPassword is every fixture member's password.
const testPassword = "a-long-test-password"

var newKeyPattern = regexp.MustCompile(`value="(fwk_[0-9a-z]{12}_[0-9a-z]{32})"`)

// createKey makes a key through the account page and returns it.
func createKey(t *testing.T, c *testClient, name string) string {
	t.Helper()
	w := c.form(t, "/account/api-keys", url.Values{"name": {name}, "scope": {"read"}, "password": {testPassword}}, false)
	match := newKeyPattern.FindStringSubmatch(w.Body.String())
	if w.Code != http.StatusCreated || len(match) != 2 {
		t.Fatalf("create key: %d %s", w.Code, w.Body)
	}
	return match[1]
}

// keyRequest sends a request with only an API key, no cookies.
func keyRequest(app *App, method, path, key string, headers ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://example.test"+path, nil)
	r.RemoteAddr = "192.0.2.60:12345"
	if key != "" {
		r.Header.Set("Authorization", "Bearer "+key)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		r.Header.Add(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	app.ServeHTTP(w, r)
	return w
}

func TestAPIKeysThroughTheRouter(t *testing.T) {
	s, app, c := webFixture(t)
	c.signIn(t, "owner")
	if _, err := s.CreatePost(testContext, 1, "Visible to keys", testKey(), []Photo{testPhoto(t)}); err != nil {
		t.Fatal(err)
	}
	key := createKey(t, c, "Kitchen dashboard")

	// The key is shown once: the list names it but never repeats it.
	page := c.request("GET", "/account/api-keys", nil, nil).Body.String()
	if strings.Contains(page, key) || !strings.Contains(page, "Kitchen dashboard") || !strings.Contains(page, "not used yet") {
		t.Fatal("key list", page)
	}
	var stored string
	if err := s.db.QueryRow("SELECT hash FROM api_keys").Scan(&stored); err != nil || strings.Contains(stored, key) || len(stored) != 64 {
		t.Fatal("the key was stored, not its digest", err)
	}

	// The key reads the API, photos and the caller's identity.
	w := keyRequest(app, "GET", "/api/v1/me", key)
	var me struct {
		ID     int64    `json:"id"`
		Scopes []string `json:"scopes"`
		Key    bool     `json:"key"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &me) != nil || me.ID != 1 || fmt.Sprint(me.Scopes) != "[read]" || !me.Key {
		t.Fatal("me", w.Code, w.Body)
	}
	w = keyRequest(app, "GET", "/api/v1/posts", key)
	var feed PostPage
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &feed) != nil || len(feed.Posts) != 1 {
		t.Fatal("posts", w.Code)
	}
	if w = keyRequest(app, "GET", feed.Posts[0].Photos[0].URL(), key); w.Code != 200 || w.Header().Get("Content-Type") != "image/jpeg" {
		t.Fatal("photo with a key", w.Code)
	}
	if w = keyRequest(app, "HEAD", "/api/v1/posts", key); w.Code != 200 {
		t.Fatal("HEAD", w.Code)
	}
	var used int64
	if err := s.db.QueryRow("SELECT coalesce(last_used_at,0) FROM api_keys").Scan(&used); err != nil || used == 0 {
		t.Fatal("last use not recorded", err)
	}

	// A session reports itself as such.
	w = c.request("GET", "/api/v1/me", nil, nil)
	if json.Unmarshal(w.Body.Bytes(), &me) != nil || me.Key || fmt.Sprint(me.Scopes) != "[read]" {
		t.Fatal("session me", w.Body)
	}

	// A key opens nothing outside the API and its media.
	for _, path := range []string{"/", "/account", "/account/api-keys", "/account/export", "/settings", feed.Posts[0].URL()} {
		if w = keyRequest(app, "GET", path, key); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
			t.Error("a key opened", path, w.Code)
		}
	}
	for _, path := range []string{"/posts", "/account/api-keys", "/api/v1/posts"} {
		if w = keyRequest(app, "POST", path, key); w.Code == 200 || w.Code == http.StatusSeeOther || w.Code == http.StatusCreated {
			t.Error("a key could post to", path, w.Code)
		}
	}
	// Even with a form cookie and a matching form token, which any non-browser
	// client can make up, a key can't submit a form.
	basis, _ := token.New()
	form := url.Values{"csrf": {token.SessionCSRF(basis, "folkweave-csrf-v1")}, "body": {"Posted with a key"}, "submission": {testKey()}}
	r := httptest.NewRequest("POST", "http://example.test/posts", strings.NewReader(form.Encode()))
	r.RemoteAddr = "192.0.2.60:12345"
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Authorization", "Bearer "+key)
	r.AddCookie(&http.Cookie{Name: app.cookieName("form"), Value: basis})
	w = httptest.NewRecorder()
	app.ServeHTTP(w, r)
	if w.Code == http.StatusSeeOther && w.Header().Get("Location") != "/login" {
		t.Fatal("a key posted through the form", w.Code, w.Header())
	}
	if n := countRows(t, s, "SELECT count(*) FROM posts"); n != 1 {
		t.Fatal("a key changed something")
	}

	// A request with a key is judged by the key, even beside a session.
	alice := testMember(t, s, "alice")
	aliceClient := &testClient{app: app, cookies: map[string]*http.Cookie{}}
	aliceClient.signIn(t, "alice")
	aliceKey := createKey(t, aliceClient, "Alice's phone")
	r = httptest.NewRequest("GET", "http://example.test/api/v1/me", nil)
	r.RemoteAddr = "192.0.2.60:12345"
	r.Header.Set("Authorization", "Bearer "+aliceKey)
	for _, cookie := range c.cookies {
		r.AddCookie(cookie)
	}
	w = httptest.NewRecorder()
	app.ServeHTTP(w, r)
	if json.Unmarshal(w.Body.Bytes(), &me) != nil || me.ID != alice || !me.Key {
		t.Fatal("the session overrode the key", w.Body)
	}
	r.Header.Set("Authorization", "Bearer fwk_000000000000_00000000000000000000000000000000")
	w = httptest.NewRecorder()
	app.ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatal("a bad key fell back to the session", w.Code)
	}

	// Members revoke only their own keys.
	var aliceKeyID, ownerKeyID int64
	if err := s.db.QueryRow("SELECT id FROM api_keys WHERE user_id=?", alice).Scan(&aliceKeyID); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow("SELECT id FROM api_keys WHERE user_id=1").Scan(&ownerKeyID); err != nil {
		t.Fatal(err)
	}
	if w = c.form(t, fmt.Sprintf("/account/api-keys/%d/revoke", aliceKeyID), url.Values{}, false); w.Code != http.StatusNotFound {
		t.Fatal("revoked another member's key", w.Code)
	}
	if w = keyRequest(app, "GET", "/api/v1/me", aliceKey); w.Code != 200 {
		t.Fatal("alice's key stopped", w.Code)
	}
	if w = c.form(t, fmt.Sprintf("/account/api-keys/%d/revoke", ownerKeyID), url.Values{}, false); w.Code != http.StatusSeeOther {
		t.Fatal("revoke", w.Code)
	}
	w = keyRequest(app, "GET", "/api/v1/me", key)
	if w.Code != http.StatusUnauthorized || !strings.Contains(w.Header().Get("WWW-Authenticate"), `error="invalid_token"`) {
		t.Fatal("a revoked key still works", w.Code)
	}
	for _, path := range []string{"/account/api-keys/0/revoke", "/account/api-keys/x/revoke", "/account/api-keys/-1/revoke"} {
		if code := c.form(t, path, url.Values{}, false).Code; code != 422 && code != 404 {
			t.Error(path, code)
		}
	}
}

func TestAPIKeyFormRefusals(t *testing.T) {
	s, _, c := webFixture(t)
	c.signIn(t, "owner")
	for name, values := range map[string]url.Values{
		"no name":            {"name": {"  "}, "scope": {"read"}},
		"a long name":        {"name": {strings.Repeat("n", 81)}, "scope": {"read"}},
		"a control char":     {"name": {"bad\x01name"}, "scope": {"read"}},
		"no permission":      {"name": {"Widget"}},
		"an unknown scope":   {"name": {"Widget"}, "scope": {"write"}},
		"a look-alike scope": {"name": {"Widget"}, "scope": {"Read"}},
		"an empty scope":     {"name": {"Widget"}, "scope": {""}},
	} {
		values.Set("password", testPassword)
		if w := c.form(t, "/account/api-keys", values, false); w.Code != http.StatusUnprocessableEntity || newKeyPattern.MatchString(w.Body.String()) {
			t.Error(name, w.Code)
		}
	}
	if code := c.form(t, "/account/api-keys", url.Values{"name": {"Twice"}, "scope": {"read", "read"}, "password": {testPassword}}, false).Code; code != http.StatusCreated {
		t.Fatal("repeated permissions collapse", code)
	}
	for i := range maxAPIKeys - 1 {
		createKey(t, c, fmt.Sprintf("Key %d", i))
	}
	w := c.form(t, "/account/api-keys", url.Values{"name": {"Eleventh"}, "scope": {"read"}, "password": {testPassword}}, false)
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "You have 10 keys already.") {
		t.Fatal("eleventh key", w.Code)
	}
	if n := countRows(t, s, "SELECT count(*) FROM api_keys"); n != maxAPIKeys {
		t.Fatal("keys", n)
	}
	// Signed out, the pages are not there.
	signedOut := &testClient{app: c.app, cookies: map[string]*http.Cookie{}}
	if w := signedOut.request("GET", "/account/api-keys", nil, nil); w.Code != http.StatusSeeOther {
		t.Fatal("signed out", w.Code)
	}
}

func TestCreatingAKeyAsksForTheCurrentPassword(t *testing.T) {
	s, app, c := webFixture(t)
	alice := testMember(t, s, "alice")
	hash, _ := bcrypt.GenerateFromPassword([]byte("alice-own-long-password"), bcrypt.MinCost)
	if _, err := s.db.Exec("UPDATE users SET password_hash=? WHERE id=?", string(hash), alice); err != nil {
		t.Fatal(err)
	}
	c.signIn(t, "owner")
	page := c.request("GET", "/account/api-keys", nil, nil).Body.String()
	if !strings.Contains(page, `<label for="key-password">Current password</label><input id="key-password" name="password" type="password" autocomplete="current-password" required`) {
		t.Fatal("the form does not ask for the current password")
	}
	for name, password := range map[string][]string{
		"no password":             nil,
		"an empty password":       {""},
		"a wrong password":        {"not-the-password-at-all"},
		"another member's":        {"alice-own-long-password"},
		"a case change":           {strings.ToUpper(testPassword)},
		"a prefix":                {testPassword[:12]},
		"a password plus a tail":  {testPassword + "x"},
		"over bcrypt's 72 bytes":  {testPassword + strings.Repeat("x", 72)},
		"a NUL inside":            {testPassword + "\x00"},
		"twice, the second right": {"wrong-long-password", testPassword},
	} {
		w := c.form(t, "/account/api-keys", url.Values{"name": {"Widget"}, "scope": {"read"}, "password": password}, false)
		if name == "twice, the second right" {
			// A repeated field is a malformed form, refused before the handler.
			if w.Code != http.StatusBadRequest {
				t.Error(name, w.Code)
			}
		} else if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "Enter your current password to create a key.") || newKeyPattern.MatchString(w.Body.String()) {
			t.Error(name, w.Code)
		}
		if strings.Contains(w.Body.String(), testPassword) {
			t.Error(name, "the password was echoed")
		}
	}
	if n := countRows(t, s, "SELECT count(*) FROM api_keys"); n != 0 {
		t.Fatal("a key was made without the password", n)
	}
	// The name survives a refusal so the member only retypes the password.
	w := c.form(t, "/account/api-keys", url.Values{"name": {"Hall tablet"}, "scope": {"read"}, "password": {"wrong-long-password"}}, false)
	if !strings.Contains(w.Body.String(), `value="Hall tablet"`) {
		t.Fatal("the name was lost")
	}
	// Alice's own password makes her key, and the owner's does not.
	aliceClient := &testClient{app: app, cookies: map[string]*http.Cookie{}}
	csrf := aliceClient.csrf(t)
	if w := aliceClient.request("POST", "/login", url.Values{"username": {"alice"}, "password": {"alice-own-long-password"}, "csrf": {csrf}}, nil); w.Code != http.StatusSeeOther {
		t.Fatal("alice sign-in", w.Code)
	}
	if w := aliceClient.form(t, "/account/api-keys", url.Values{"name": {"Phone"}, "scope": {"read"}, "password": {testPassword}}, false); w.Code != http.StatusUnprocessableEntity {
		t.Fatal("alice made a key with the owner's password", w.Code)
	}
	if w := aliceClient.form(t, "/account/api-keys", url.Values{"name": {"Phone"}, "scope": {"read"}, "password": {"alice-own-long-password"}}, false); w.Code != http.StatusCreated {
		t.Fatal("alice's key", w.Code)
	}
	if n := countRows(t, s, "SELECT count(*) FROM api_keys WHERE user_id=?", alice); n != 1 {
		t.Fatal("alice's keys", n)
	}
}

func TestKeyPasswordGuessesAreLimitedPerMember(t *testing.T) {
	s, app, c := webFixture(t)
	testMember(t, s, "alice")
	c.signIn(t, "owner")
	// Right passwords never spend an attempt.
	for i := range 3 {
		createKey(t, c, fmt.Sprintf("Key %d", i))
	}
	// 20 wrong guesses; one more refusal of a correct password is 429.
	tried := 0
	for range 20 {
		if w := c.form(t, "/account/api-keys", url.Values{"name": {"Guess"}, "scope": {"read"}, "password": {"guessed-long-password"}}, false); w.Code != http.StatusUnprocessableEntity {
			t.Fatal("guess", tried, w.Code)
		}
		tried++
	}
	w := c.form(t, "/account/api-keys", url.Values{"name": {"Real"}, "scope": {"read"}, "password": {testPassword}}, false)
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") != "900" || newKeyPattern.MatchString(w.Body.String()) {
		t.Fatal("the limit did not hold", w.Code, w.Header())
	}
	if n := countRows(t, s, "SELECT count(*) FROM api_keys"); n != 3 {
		t.Fatal("keys", n)
	}
	// Another member is not locked out by the owner's guesses.
	aliceClient := &testClient{app: app, cookies: map[string]*http.Cookie{}}
	aliceClient.signIn(t, "alice")
	createKey(t, aliceClient, "Phone")
}

func TestAPIRefusalsFollowRFC6750(t *testing.T) {
	_, app, c := webFixture(t)
	c.signIn(t, "owner")
	key := createKey(t, c, "Widget")
	cases := []struct {
		name      string
		key       string
		headers   []string
		challenge string
	}{
		{"no key", "", nil, `Bearer realm="folkweave"`},
		{"an unknown key", "fwk_abcdefabcdef_abcdefabcdefabcdefabcdefabcdefab", nil, `Bearer realm="folkweave", error="invalid_token"`},
		{"another app's key", "imv_abcdefabcdef_abcdefabcdefabcdefabcdefabcdefab", nil, `Bearer realm="folkweave", error="invalid_token"`},
		{"a truncated key", key[:len(key)-1], nil, `Bearer realm="folkweave", error="invalid_token"`},
		{"a key in two headers", key, []string{"Authorization", "Bearer " + key}, `Bearer realm="folkweave", error="invalid_token"`},
		{"an empty bearer", "", []string{"Authorization", "Bearer "}, `Bearer realm="folkweave", error="invalid_token"`},
	}
	for _, c := range cases {
		w := keyRequest(app, "GET", "/api/v1/posts", c.key, c.headers...)
		if w.Code != http.StatusUnauthorized || w.Header().Get("WWW-Authenticate") != c.challenge || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Content-Type") != "application/json" {
			t.Errorf("%s: %d %q", c.name, w.Code, w.Header())
		}
		if c.key != "" && strings.Contains(w.Body.String(), c.key) {
			t.Errorf("%s: the refusal echoed the key", c.name)
		}
	}
	// Basic credentials added by a proxy are not a key.
	if w := keyRequest(app, "GET", "/api/v1/posts", "", "Authorization", "Basic dXNlcjpwYXNz"); w.Code != http.StatusUnauthorized || w.Header().Get("WWW-Authenticate") != `Bearer realm="folkweave"` {
		t.Fatal("basic", w.Code, w.Header())
	}
	// Unknown API paths and methods reach no handler.
	if w := keyRequest(app, "GET", "/api/v1/nothing", key); w.Code != 404 {
		t.Fatal("unknown path", w.Code)
	}
	if w := keyRequest(app, "DELETE", "/api/v1/posts", key); w.Code != http.StatusMethodNotAllowed && w.Code != http.StatusForbidden {
		t.Fatal("unknown method", w.Code)
	}
	// A photo asked for with a bad key is simply not there.
	if w := keyRequest(app, "GET", "/photos/"+strings.Repeat("a", 32), "fwk_abcdefabcdef_abcdefabcdefabcdefabcdefabcdefab"); w.Code != 404 {
		t.Fatal("photo with a bad key", w.Code)
	}
}

// registeredPatterns reads every pattern the app registers on its main mux.
func registeredPatterns(t *testing.T) []string {
	t.Helper()
	source, err := os.ReadFile("web.go")
	if err != nil {
		t.Fatal(err)
	}
	var patterns []string
	for _, match := range regexp.MustCompile(`mux\.Handle(?:Func)?\("([^"]+)"`).FindAllStringSubmatch(string(source), -1) {
		if match[1] != "/api/v1/" { // where the scoped router is mounted
			patterns = append(patterns, match[1])
		}
	}
	if len(patterns) < 40 {
		t.Fatal("found too few routes", len(patterns))
	}
	return patterns
}

func TestEveryAPIRouteDeclaresAScope(t *testing.T) {
	s, app, _ := webFixture(t)
	if _, err := s.CreatePost(testContext, 1, "Probe", testKey(), nil); err != nil {
		t.Fatal(err)
	}
	routes := app.api.Routes()
	want := map[string]string{"GET /api/v1/for-you": "read", "GET /api/v1/me": "read", "GET /api/v1/posts": "read", "GET /api/v1/posts/{id}": "read", "GET /api/v1/search": "read", "GET /api/v1/shared": "read", "GET /api/v1/timeline": "read"}
	for _, route := range routes {
		if want[route.Pattern()] != route.Scope {
			t.Errorf("route %s needs %q", route.Pattern(), route.Scope)
		}
		delete(want, route.Pattern())
	}
	for pattern := range want {
		t.Errorf("route %s is missing", pattern)
	}
	apiscopetest.Declared(t, app.api, registeredPatterns(t))
	apiscopetest.Coverage(t, app.api, func(t testing.TB, method, path string, grant apiscope.Grant) *http.Response {
		key := ""
		if grant.Valid() {
			if grant.Empty() {
				return nil // Folkweave can't store a key with no permission.
			}
			full, err := s.CreateAPIKey(testContext, 1, "Probe", grant, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			key = full
		}
		return keyRequest(app, method, path, key).Result()
	})
}

func TestSuspensionAndPasswordResetsEndKeys(t *testing.T) {
	s, app, c := webFixture(t)
	alice := testMember(t, s, "alice")
	aliceClient := &testClient{app: app, cookies: map[string]*http.Cookie{}}
	aliceClient.signIn(t, "alice")
	key := createKey(t, aliceClient, "Phone")

	// Suspension takes effect on the next request, even before any clean-up.
	if _, err := s.db.Exec("UPDATE users SET disabled=1 WHERE id=?", alice); err != nil {
		t.Fatal(err)
	}
	if w := keyRequest(app, "GET", "/api/v1/me", key); w.Code != http.StatusUnauthorized {
		t.Fatal("a suspended member's key worked", w.Code)
	}
	if _, err := s.db.Exec("UPDATE users SET disabled=0 WHERE id=?", alice); err != nil {
		t.Fatal(err)
	}
	if w := keyRequest(app, "GET", "/api/v1/me", key); w.Code != 200 {
		t.Fatal("restored", w.Code)
	}
	// Suspending through the owner's page removes the keys with the sessions.
	c.signIn(t, "owner")
	if w := c.form(t, fmt.Sprintf("/people/%d/status", alice), url.Values{"disabled": {"1"}}, false); w.Code != http.StatusSeeOther {
		t.Fatal("suspend", w.Code, w.Body)
	}
	if n := countRows(t, s, "SELECT (SELECT count(*) FROM api_keys)+(SELECT count(*) FROM sessions WHERE user_id=?)", alice); n != 0 {
		t.Fatal("suspension left keys or sessions", n)
	}
	if err := s.SetDisabled(testContext, 1, alice, false); err != nil {
		t.Fatal(err)
	}
	if w := keyRequest(app, "GET", "/api/v1/me", key); w.Code != http.StatusUnauthorized {
		t.Fatal("a key came back with the member", w.Code)
	}

	// An owner's password reset revokes every key and session at once.
	aliceClient = &testClient{app: app, cookies: map[string]*http.Cookie{}}
	aliceClient.signIn(t, "alice")
	key = createKey(t, aliceClient, "Laptop")
	hash, _ := bcrypt.GenerateFromPassword([]byte("another-long-password"), bcrypt.MinCost)
	if err := s.SetPassword(testContext, "alice", string(hash)); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, s, "SELECT (SELECT count(*) FROM api_keys)+(SELECT count(*) FROM sessions WHERE user_id=?)", alice); n != 0 {
		t.Fatal("a reset left keys or sessions", n)
	}
	if w := keyRequest(app, "GET", "/api/v1/me", key); w.Code != http.StatusUnauthorized {
		t.Fatal("a key survived a reset", w.Code)
	}
}

func TestPasswordResetIsAtomic(t *testing.T) {
	s, app, _ := webFixture(t)
	alice := testMember(t, s, "alice")
	aliceClient := &testClient{app: app, cookies: map[string]*http.Cookie{}}
	aliceClient.signIn(t, "alice")
	key := createKey(t, aliceClient, "Phone")
	var before string
	if err := s.db.QueryRow("SELECT password_hash FROM users WHERE id=?", alice).Scan(&before); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("CREATE TEMP TRIGGER keep_keys BEFORE DELETE ON api_keys BEGIN SELECT RAISE(ABORT,'disk full'); END"); err != nil {
		t.Fatal(err)
	}
	hash, _ := bcrypt.GenerateFromPassword([]byte("another-long-password"), bcrypt.MinCost)
	if err := s.SetPassword(testContext, "alice", string(hash)); err == nil {
		t.Fatal("the failure was hidden")
	}
	var after string
	if err := s.db.QueryRow("SELECT password_hash FROM users WHERE id=?", alice).Scan(&after); err != nil || after != before {
		t.Fatal("the password changed although the keys stayed", err)
	}
	if n := countRows(t, s, "SELECT count(*) FROM sessions WHERE user_id=?", alice); n == 0 {
		t.Fatal("sessions ended although the reset failed")
	}
	if w := keyRequest(app, "GET", "/api/v1/me", key); w.Code != 200 {
		t.Fatal("the key stopped although the reset failed", w.Code)
	}
}

// Property: no presented string other than an issued key authenticates,
// and none makes the server fail.
func TestOnlyIssuedKeysAuthenticateProperty(t *testing.T) {
	s, app, c := webFixture(t)
	c.signIn(t, "owner")
	key := createKey(t, c, "Real")
	random := rand.New(rand.NewPCG(5, 6))
	alphabet := "0123456789abcdefghijklmnopqrstuvwxyz_-.~+/=ABC \t\"'"
	for range 2000 {
		var b strings.Builder
		switch random.IntN(3) {
		case 0: // a near miss of the real key
			raw := []byte(key)
			raw[random.IntN(len(raw))] = alphabet[random.IntN(len(alphabet))]
			b.Write(raw)
		case 1: // the right shape, random contents
			b.WriteString("fwk_")
			for range 12 {
				b.WriteByte(alphabet[random.IntN(36)])
			}
			b.WriteString("_")
			for range 32 {
				b.WriteByte(alphabet[random.IntN(36)])
			}
		default:
			for range random.IntN(80) {
				b.WriteByte(alphabet[random.IntN(len(alphabet))])
			}
		}
		presented := b.String()
		if presented == key {
			continue
		}
		w := keyRequest(app, "GET", "/api/v1/me", "", "Authorization", "Bearer "+presented)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("%q: %d", presented, w.Code)
		}
	}
	if n := countRows(t, s, "SELECT count(*) FROM api_keys"); n != 1 {
		t.Fatal("keys", n)
	}
}

func TestAPIKeySchemaAndUpgrade(t *testing.T) {
	s := testStore(t)
	for _, statement := range []string{
		"INSERT INTO api_keys(user_id,name,prefix,hash,scopes,created_at) VALUES(1,'','abcdefabcdef','" + strings.Repeat("a", 64) + "','read',1)",
		"INSERT INTO api_keys(user_id,name,prefix,hash,scopes,created_at) VALUES(1,'x','short','" + strings.Repeat("a", 64) + "','read',1)",
		"INSERT INTO api_keys(user_id,name,prefix,hash,scopes,created_at) VALUES(1,'x','abcdefabcdef','short','read',1)",
		"INSERT INTO api_keys(user_id,name,prefix,hash,scopes,created_at) VALUES(1,'x','abcdefabcdef','" + strings.Repeat("a", 64) + "','',1)",
		"INSERT INTO api_keys(user_id,name,prefix,hash,scopes,created_at) VALUES(999,'x','abcdefabcdef','" + strings.Repeat("a", 64) + "','read',1)",
	} {
		if _, err := s.db.Exec(statement); err == nil {
			t.Errorf("the schema allowed %s", statement)
		}
	}
	if _, err := s.CreateAPIKey(testContext, 1, "One", Scopes.All(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("UPDATE api_keys SET prefix=(SELECT prefix FROM api_keys LIMIT 1) WHERE 0"); err != nil {
		t.Fatal(err)
	}
	// A stored list Folkweave can't read is no key at all.
	if _, err := s.db.Exec("UPDATE api_keys SET scopes='write'"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.APIKeys(testContext, 1); err == nil {
		t.Fatal("an unreadable scope list was listed")
	}

	dir := downgrade(t, 10, "DROP TABLE api_keys")
	upgraded, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = upgraded.Close() })
	if err := upgraded.Check(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, upgraded, "SELECT count(*) FROM sqlite_schema WHERE name IN ('api_keys','api_keys_user')"); n != 2 {
		t.Fatal("the upgrade made", n, "of 2 objects")
	}
}

func TestKeyUserRefusesStoredGarbage(t *testing.T) {
	s, app, c := webFixture(t)
	c.signIn(t, "owner")
	key := createKey(t, c, "Real")
	if _, err := s.db.Exec("UPDATE api_keys SET scopes='read write'"); err != nil {
		t.Fatal(err)
	}
	if w := keyRequest(app, "GET", "/api/v1/me", key); w.Code != http.StatusUnauthorized {
		t.Fatal("a key with an unreadable scope list worked", w.Code)
	}
	if _, _, err := s.KeyUser(testContext, key, time.Now()); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("an unreadable scope list was accepted by the store", err)
	}
}

// A key whose member could read a photo is still refused by the media route
// when it lacks the route's scope. Folkweave's only scope is "read", so this
// uses a grant from a separate scope set, which the route must not accept.
func TestMediaRoutesCheckTheKeysScope(t *testing.T) {
	s, app, _ := webFixture(t)
	if _, err := s.CreatePost(testContext, 1, "Photo", testKey(), []Photo{testPhoto(t)}); err != nil {
		t.Fatal(err)
	}
	post, err := s.Post(testContext, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	owner, err := s.User(testContext, 1)
	if err != nil {
		t.Fatal(err)
	}
	other := apiscope.MustDeclare(apiscope.Scope{Name: "read", Label: "Read", Description: "Another app's read."})
	r := httptest.NewRequest("GET", "http://example.test"+post.Photos[0].URL(), nil)
	r = r.WithContext(apiscope.WithGrant(context.WithValue(r.Context(), contextKey{}, requestState{User: &owner, Key: true}), other.All()))
	r.SetPathValue("id", post.Photos[0].ID)
	w := httptest.NewRecorder()
	app.keyed("read", app.photo)(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatal("a grant from another scope set reached a photo", w.Code)
	}
	r = r.WithContext(apiscope.WithGrant(r.Context(), Scopes.All()))
	w = httptest.NewRecorder()
	app.keyed("read", app.photo)(w, r)
	if w.Code != 200 {
		t.Fatal("a read key was refused a photo", w.Code)
	}
}
