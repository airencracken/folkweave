// SPDX-License-Identifier: AGPL-3.0-or-later

package folkweave

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/airencracken/comfylib/connect"
	"github.com/airencracken/comfylib/connect/connecttest"
	"github.com/airencracken/comfylib/totp"
	"github.com/airencracken/comfylib/twofactor"
	"golang.org/x/crypto/bcrypt"
)

// connectOrigin is where these tests serve Folkweave. Connections need HTTPS
// or loopback.
const connectOrigin = "https://example.test"

func connectFixture(t *testing.T) (*Store, *testClient) {
	t.Helper()
	s := testStore(t)
	app, err := NewApp(s, Config{BaseURL: connectOrigin})
	if err != nil {
		t.Fatal(err)
	}
	return s, &testClient{app: app, cookies: map[string]*http.Cookie{}}
}

// connectVerifier is the secret Overlook keeps until it trades a code.
var connectVerifier = base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("v", 32)))

// beginConnect returns the approval page's path as Overlook asks for it.
func beginConnect() string {
	challenge := sha256.Sum256([]byte(connectVerifier))
	return connect.Path + "?" + connect.Request{
		Reader: "overlook", From: connecttest.Reader, State: connectVerifier,
		Challenge: base64.RawURLEncoding.EncodeToString(challenge[:]),
	}.Values().Encode()
}

// decide posts the approval form as a browser would.
func decide(t *testing.T, c *testClient, path string, extra url.Values) *httptest.ResponseRecorder {
	t.Helper()
	values, err := url.ParseQuery(strings.TrimPrefix(path, connect.Path+"?"))
	if err != nil {
		t.Fatal(err)
	}
	values.Set("csrf", c.csrf(t))
	values.Set("decision", "allow")
	values.Set("current_password", testPassword)
	for key, value := range extra {
		values[key] = value
	}
	return c.request("POST", connect.Path, values, map[string]string{"Origin": connectOrigin})
}

// approve allows a connection and returns the JSON that trades its code.
func approve(t *testing.T, c *testClient) string {
	t.Helper()
	w := decide(t, c, beginConnect(), nil)
	back, err := url.Parse(w.Header().Get("Location"))
	if err != nil || w.Code != http.StatusSeeOther || back.Query().Get("iss") != connectOrigin {
		t.Fatal("approval", w.Code, back, w.Body)
	}
	body, err := json.Marshal(map[string]string{"code": back.Query().Get("code"), "verifier": connectVerifier, "from": connecttest.Reader})
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

// server sends a request as Overlook's server does: no cookies, no form.
func server(app *App, path, contentType, body, key string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", connectOrigin+path, strings.NewReader(body))
	r.RemoteAddr = "192.0.2.61:12345"
	r.Header.Set("Content-Type", contentType)
	if key != "" {
		r.Header.Set("Authorization", "Bearer "+key)
	}
	w := httptest.NewRecorder()
	app.ServeHTTP(w, r)
	return w
}

func exchange(app *App, body string) *httptest.ResponseRecorder {
	return server(app, connect.TokenPath, "application/json", body, "")
}

func TestAppServesConnect(t *testing.T) {
	s := testStore(t)
	var app *App
	running := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { app.ServeHTTP(w, r) }))
	t.Cleanup(running.Close)
	var err error
	if app, err = NewApp(s, Config{BaseURL: running.URL}); err != nil {
		t.Fatal(err)
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	origin, _ := url.Parse(running.URL)
	session, err := s.NewSession(testContext, 1)
	if err != nil {
		t.Fatal(err)
	}
	jar.SetCookies(origin, []*http.Cookie{{Name: app.cookieName("session"), Value: session}})
	connecttest.Check(t, connecttest.App{
		ID: "folkweave", URL: running.URL, Member: &http.Client{Jar: jar},
		Username: "owner", Password: testPassword, ReadPath: "/api/v1/me", SignIn: "/login",
		ChangePassword: func(t *testing.T) {
			// As set-password does, from another process.
			other, err := Open(filepath.Dir(s.Path))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = other.Close() }()
			hash, err := bcrypt.GenerateFromPassword([]byte("another-long-password"), bcrypt.MinCost)
			if err != nil {
				t.Fatal(err)
			}
			if err := other.SetPassword(testContext, "owner", string(hash)); err != nil {
				t.Fatal(err)
			}
		},
	})
	if n := countRows(t, s, "SELECT count(*) FROM api_keys"); n != 0 {
		t.Fatal("the checks left keys", n)
	}
}

func TestConnectPageKeepsItsOwnHeaders(t *testing.T) {
	_, c := connectFixture(t)
	c.signIn(t, "owner")
	w := c.request("GET", beginConnect(), nil, nil)
	policy := w.Header().Get("Content-Security-Policy")
	if w.Code != 200 || !strings.Contains(policy, "form-action 'self' "+connecttest.Reader) || strings.Contains(policy, "script-src") {
		t.Fatal("approval page policy", w.Code, policy)
	}
	// no-referrer would make browsers send "Origin: null" with the form.
	if got := w.Header().Values("Referrer-Policy"); len(got) != 1 || got[0] != "same-origin" {
		t.Fatal("referrer policy", got)
	}
	for _, sheet := range regexp.MustCompile(`rel="stylesheet" href="([^"]+)"`).FindAllStringSubmatch(w.Body.String(), -1) {
		if got := c.request("GET", sheet[1], nil, nil); got.Code != 200 {
			t.Error("missing stylesheet", sheet[1], got.Code)
		}
	}
	// Only the configured public address answers.
	r := httptest.NewRequest("GET", "https://elsewhere.test"+connect.AboutPath, nil)
	other := httptest.NewRecorder()
	c.app.ServeHTTP(other, r)
	if other.Code != http.StatusBadRequest {
		t.Fatal("another host reached connect", other.Code)
	}
}

func TestConnectMakesOneReadOnlyKey(t *testing.T) {
	s, c := connectFixture(t)
	c.signIn(t, "owner")
	if w := exchange(c.app, approve(t, c)); w.Code != 200 {
		t.Fatal("exchange", w.Code, w.Body)
	}
	keys, err := s.APIKeys(testContext, 1)
	if err != nil || len(keys) != 1 || keys[0].Name != "Overlook (home.example.org)" || fmt.Sprint(keys[0].Grant.Names()) != "[read]" {
		t.Fatal("stored keys", keys, err)
	}
	if page := c.request("GET", "/account/api-keys", nil, nil).Body.String(); !strings.Contains(page, "To connect Overlook, press Connect in Overlook itself.") {
		t.Fatal("the keys page does not mention connecting")
	}
}

func TestConnectRefusesAccountsThatLostAccess(t *testing.T) {
	for name, change := range map[string]string{
		"suspended": "UPDATE users SET disabled=1 WHERE username='alice'",
		"pending":   "UPDATE users SET join_nonce='" + strings.Repeat("a", 32) + "' WHERE username='alice'",
	} {
		t.Run(name, func(t *testing.T) {
			s, c := connectFixture(t)
			testMember(t, s, "alice")
			c.signIn(t, "alice")
			body := approve(t, c)
			path := beginConnect()
			if _, err := s.db.Exec(change); err != nil {
				t.Fatal(err)
			}
			if w := exchange(c.app, body); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "This account can no longer sign in.") {
				t.Error("exchange", w.Code, w.Body)
			}
			// Nor can they approve another with the session they had.
			if w := c.request("GET", path, nil, nil); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
				t.Error("approval page", w.Code)
			}
			if n := countRows(t, s, "SELECT count(*) FROM api_keys"); n != 0 {
				t.Error("keys", n)
			}
		})
	}
}

// Suspension revokes keys for good, so a restored member approves again.
func TestSuspensionEndsAWaitingApproval(t *testing.T) {
	s, c := connectFixture(t)
	alice := testMember(t, s, "alice")
	c.signIn(t, "alice")
	body := approve(t, c)
	for _, disabled := range []bool{true, false} {
		if err := s.SetDisabled(testContext, 1, alice, disabled); err != nil {
			t.Fatal(err)
		}
	}
	if w := exchange(c.app, body); w.Code != http.StatusBadRequest {
		t.Fatal("exchange", w.Code, w.Body)
	}
	if n := countRows(t, s, "SELECT count(*) FROM api_keys"); n != 0 {
		t.Fatal("keys", n)
	}
	c = &testClient{app: c.app, cookies: map[string]*http.Cookie{}}
	c.signIn(t, "alice")
	if w := exchange(c.app, approve(t, c)); w.Code != 200 {
		t.Fatal("a restored member can't connect", w.Code, w.Body)
	}
}

func TestEndingAKeyNeedsItsWholeSecret(t *testing.T) {
	s, c := connectFixture(t)
	first, err := s.CreateAPIKey(testContext, 1, "One", Scopes.All(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateAPIKey(testContext, 1, "Two", Scopes.All(), time.Now()); err != nil {
		t.Fatal(err)
	}
	end := func(key string) {
		t.Helper()
		if w := server(c.app, connect.EndPath, "application/json", "", key); w.Code != http.StatusNoContent {
			t.Fatal("end", w.Code, w.Body)
		}
	}
	// Property: no near miss of a key ends it.
	random := rand.New(rand.NewPCG(7, 8))
	secret := strings.LastIndexByte(first, '_') + 1
	for range 200 {
		wrong := []byte(first)
		at := secret + random.IntN(len(first)-secret)
		if wrong[at]++; first[at] == '9' || first[at] == 'z' {
			wrong[at] = 'a'
		}
		end(string(wrong))
	}
	for _, key := range []string{first[:secret] + strings.Repeat("0", 32), first[:secret-1], "nonsense", "fwk_x_y"} {
		end(key)
	}
	if n := countRows(t, s, "SELECT count(*) FROM api_keys"); n != 2 {
		t.Fatal("a wrong secret deleted a key", n)
	}
	end(first)
	end(first)
	if n := countRows(t, s, "SELECT count(*) FROM api_keys WHERE name='Two'"); n != 1 || countRows(t, s, "SELECT count(*) FROM api_keys") != 1 {
		t.Fatal("ending a key touched another")
	}
}

func TestConnectIsBlockedAtTheKeyLimit(t *testing.T) {
	s, c := connectFixture(t)
	c.signIn(t, "owner")
	for i := range maxAPIKeys - 1 {
		if _, err := s.CreateAPIKey(testContext, 1, fmt.Sprint("Key ", i), Scopes.All(), time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	body := approve(t, c) // the last free place
	if _, err := s.CreateAPIKey(testContext, 1, "Last", Scopes.All(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if w := exchange(c.app, body); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "You have 10 keys already.") {
		t.Fatal("exchange at the limit", w.Code, w.Body)
	}
	path := beginConnect()
	page := c.request("GET", path, nil, nil).Body.String()
	if !strings.Contains(page, "You have 10 keys already.") || !strings.Contains(page, `href="/account/api-keys"`) || strings.Contains(page, `value="allow"`) || strings.Contains(page, `type="password"`) {
		t.Fatal("the page still offers approval", page)
	}
	if w := decide(t, c, path, nil); w.Code != http.StatusForbidden || w.Header().Get("Location") != "" {
		t.Fatal("approval at the limit", w.Code)
	}
	if n := countRows(t, s, "SELECT count(*) FROM api_keys"); n != maxAPIKeys {
		t.Fatal("keys", n)
	}
}

func TestConnectSharesThePasswordLimit(t *testing.T) {
	_, c := connectFixture(t)
	c.signIn(t, "owner")
	path := beginConnect()
	wrong := url.Values{"current_password": {"guessed-long-password"}}
	for i := range 20 {
		if i%2 == 0 {
			if w := decide(t, c, path, wrong); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "Enter your current password to connect.") {
				t.Fatal("connect guess", i, w.Code)
			}
		} else if w := c.form(t, "/account/api-keys", url.Values{"name": {"Guess"}, "scope": {"read"}, "password": wrong["current_password"]}, false); w.Code != http.StatusUnprocessableEntity {
			t.Fatal("keys page guess", i, w.Code)
		}
	}
	if w := decide(t, c, path, nil); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "Too many attempts.") {
		t.Fatal("connect past the limit", w.Code, w.Body)
	}
	if w := c.form(t, "/account/api-keys", url.Values{"name": {"Real"}, "scope": {"read"}, "password": {testPassword}}, false); w.Code != http.StatusTooManyRequests {
		t.Fatal("keys page past the limit", w.Code)
	}
}

// Any other form still needs the session's token, and a malformed approval
// never becomes one.
func TestOnlyConnectSkipsTheFormCheck(t *testing.T) {
	s, c := connectFixture(t)
	c.signIn(t, "owner")
	for _, path := range []string{"/posts", "/account/api-keys", "/connected", "/connect-other"} {
		if w := c.request("POST", path, url.Values{"body": {"No token"}, "submission": {testKey()}}, nil); w.Code != http.StatusForbidden {
			t.Error(path, w.Code)
		}
	}
	path := beginConnect()
	csrf := c.csrf(t)
	for name, extra := range map[string]url.Values{
		"no token":    {"csrf": nil},
		"two tokens":  {"csrf": {csrf, csrf}},
		"wrong token": {"csrf": {strings.Repeat("0", 64)}},
		"two origins": {"from": {connecttest.Reader, "https://evil.example"}},
		"script":      {"from": {"javascript:alert(1)"}},
	} {
		if w := decide(t, c, path, extra); w.Code < 400 || w.Code >= 500 || w.Header().Get("Location") != "" {
			t.Error(name, w.Code, w.Header().Get("Location"))
		}
	}
	for _, body := range []string{"", "{", "[]", `{"code":"x"}`, strings.Repeat("a", 1<<20)} {
		if w := exchange(c.app, body); w.Code < 400 || w.Code >= 500 {
			t.Error("exchange", len(body), w.Code)
		}
	}
	if n := countRows(t, s, "SELECT (SELECT count(*) FROM api_keys)+(SELECT count(*) FROM posts)"); n != 0 {
		t.Fatal("a refused form changed something", n)
	}
}

func TestSigningInReturnsToTheApprovalPage(t *testing.T) {
	// lands follows a finished sign-in from the timeline.
	lands := func(t *testing.T, c *testClient, path string) {
		t.Helper()
		w := c.request("GET", "/", nil, nil)
		if w.Code != http.StatusSeeOther {
			t.Fatal("timeline", w.Code)
		}
		got, _ := url.Parse(w.Header().Get("Location"))
		want, _ := url.Parse(path)
		if got.Path != connect.Path || got.Query().Encode() != want.Query().Encode() {
			t.Fatal("went to", got)
		}
		if w = c.request("GET", got.String(), nil, nil); w.Code != 200 {
			t.Fatal("approval page", w.Code)
		}
		if w = c.request("GET", "/", nil, nil); w.Code != 200 {
			t.Fatal("the timeline kept sending the member back", w.Code)
		}
	}
	ask := func(t *testing.T, c *testClient) string {
		t.Helper()
		path := beginConnect()
		if w := c.request("GET", path, nil, nil); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
			t.Fatal("signed out", w.Code)
		}
		return path
	}
	t.Run("password", func(t *testing.T) {
		_, c := connectFixture(t)
		path := ask(t, c)
		c.signIn(t, "owner")
		lands(t, c, path)
	})
	t.Run("invitation", func(t *testing.T) {
		s, c := connectFixture(t)
		invite, err := s.NewInvitation(testContext, 1, 1)
		if err != nil {
			t.Fatal(err)
		}
		path := ask(t, c)
		if w := c.form(t, "/join", url.Values{"invite": {invite}, "name": {"Guest"}, "username": {"guest"}, "password": {testPassword}}, false); w.Header().Get("Location") != "/" {
			t.Fatal("join", w.Code)
		}
		lands(t, c, path)
	})
	t.Run("community account", func(t *testing.T) {
		_, c := connectFixture(t)
		path := ask(t, c)
		w := httptest.NewRecorder()
		target, err := c.app.sharedSignIn(w, httptest.NewRequest("GET", connectOrigin+"/auth/shared/callback", nil), 1)
		if err != nil || target != "/" {
			t.Fatal(target, err)
		}
		for _, cookie := range w.Result().Cookies() {
			c.cookies[cookie.Name] = cookie
		}
		lands(t, c, path)
	})
	t.Run("a share draft goes first", func(t *testing.T) {
		_, c := connectFixture(t)
		c.request("GET", "/share?text=hello", nil, nil)
		path := ask(t, c)
		c.signIn(t, "owner")
		if w := c.request("GET", "/", nil, nil); !strings.HasPrefix(w.Header().Get("Location"), "/share?") {
			t.Fatal("went to", w.Header().Get("Location"))
		}
		lands(t, c, path)
	})
	t.Run("second factors", func(t *testing.T) {
		t.Setenv("FOLKWEAVE_TOTP_KEY", strings.Repeat("ab", 32))
		_, c := connectFixture(t)
		c.signIn(t, "owner")
		c.form(t, twofactor.AccountPath, url.Values{"action": {"start"}, "password": {testPassword}}, false)
		secret := regexp.MustCompile(`id="authenticator-key">([^<]+)`).FindStringSubmatch(c.request("GET", twofactor.AccountPath, nil, nil).Body.String())
		if len(secret) != 2 {
			t.Fatal("setup key missing")
		}
		now := time.Now()
		code, err := totp.Code(secret[1], now)
		if err != nil {
			t.Fatal(err)
		}
		enabled := c.form(t, twofactor.AccountPath, url.Values{"action": {"enable"}, "code": {code}}, false).Body.String()
		recovery := regexp.MustCompile(`<li><code>([A-Z2-9]{5}-[A-Z2-9]{5})</code></li>`).FindStringSubmatch(enabled)
		if len(recovery) != 2 {
			t.Fatal("recovery codes missing")
		}
		// The enrollment code is spent, so the next step's code signs in.
		next, err := totp.Code(secret[1], now.Add(30*time.Second))
		if err != nil {
			t.Fatal(err)
		}
		for name, code := range map[string]string{"authenticator": next, "recovery": recovery[1]} {
			guest := &testClient{app: c.app, cookies: map[string]*http.Cookie{}}
			path := ask(t, guest)
			guest.signIn(t, "owner")
			if guest.cookies[c.app.cookieName("session")] != nil {
				t.Fatal("the first factor signed in alone")
			}
			if w := guest.form(t, twofactor.LoginPath, url.Values{"code": {code}}, false); w.Code != http.StatusSeeOther {
				t.Fatal(name, w.Code)
			}
			lands(t, guest, path)
		}
	})
}

func TestConnectCookieIsSecureOverHTTPS(t *testing.T) {
	_, c := connectFixture(t)
	c.request("GET", beginConnect(), nil, nil)
	cookie := c.cookies["__Host-folkweave_connect"]
	if cookie == nil || !cookie.Secure || !cookie.HttpOnly {
		t.Fatal("connect cookie", cookie)
	}
}

func TestConnectPasswordCheckFollowsTheMember(t *testing.T) {
	s, c := connectFixture(t)
	alice := testMember(t, s, "alice")
	hash, err := bcrypt.GenerateFromPassword([]byte("alice-own-long-password"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	c.signIn(t, "alice")
	if _, err := s.db.Exec("UPDATE users SET password_hash=? WHERE id=?", string(hash), alice); err != nil {
		t.Fatal(err)
	}
	path := beginConnect()
	if w := decide(t, c, path, nil); w.Code != http.StatusUnprocessableEntity {
		t.Fatal("the owner's password approved alice's connection", w.Code)
	}
	if w := decide(t, c, path, url.Values{"current_password": {"alice-own-long-password"}}); w.Code != http.StatusSeeOther {
		t.Fatal("alice's own password", w.Code)
	}
}

func TestReadOnlyDemoHasNoConnect(t *testing.T) {
	app, cleanup, err := NewReadOnlyDemo(t.Context(), Config{BaseURL: connectOrigin})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cleanup() })
	for _, path := range []string{connect.Path, connect.AboutPath, connect.TokenPath, connect.EndPath} {
		for _, method := range []string{"GET", "POST"} {
			w := httptest.NewRecorder()
			app.ServeHTTP(w, httptest.NewRequest(method, connectOrigin+path, nil))
			if w.Code != http.StatusNotFound {
				t.Error(method, path, w.Code)
			}
		}
	}
}

func TestConnectOnAHomeNetwork(t *testing.T) {
	for mode, allowed := range map[connect.PlainHTTP]bool{connect.ThisMachine: false, connect.HomeNetwork: true} {
		s := testStore(t)
		var app *App
		running := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { app.ServeHTTP(w, r) }))
		t.Cleanup(running.Close)
		var err error
		if app, err = NewApp(s, Config{BaseURL: running.URL, PlainHTTP: mode}); err != nil {
			t.Fatal(err)
		}
		jar, err := cookiejar.New(nil)
		if err != nil {
			t.Fatal(err)
		}
		origin, _ := url.Parse(running.URL)
		session, err := s.NewSession(testContext, 1)
		if err != nil {
			t.Fatal(err)
		}
		jar.SetCookies(origin, []*http.Cookie{{Name: app.cookieName("session"), Value: session}})
		connecttest.CheckHome(t, connecttest.App{ID: "folkweave", SignIn: "/login", URL: running.URL, Member: &http.Client{Jar: jar}}, allowed)
	}
}
