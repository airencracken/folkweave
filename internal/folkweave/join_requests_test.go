// SPDX-License-Identifier: AGPL-3.0-or-later

package folkweave

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/airencracken/comfylib/join"
	"github.com/airencracken/comfylib/join/jointest"
	"github.com/airencracken/comfylib/token"
	"golang.org/x/crypto/bcrypt"
)

const requesterPassword = "a-requester-password"

func minHash(password string) (string, error) {
	b, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	return string(b), err
}

// TestJoinStoreKeepsTheContract runs comfylib's Store contract against the
// users table, with Folkweave's real sign-in check.
func TestJoinStoreKeepsTheContract(t *testing.T) {
	dummy, err := minHash("unused-account-password")
	if err != nil {
		t.Fatal(err)
	}
	jointest.CheckStore(t, jointest.StoreSetup{
		Open: func(t *testing.T) (join.Store, int64) {
			s, err := Open(filepath.Join(t.TempDir(), "data"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = s.Close() })
			hash, err := minHash(jointest.ExistingPassword)
			if err != nil {
				t.Fatal(err)
			}
			res, err := s.db.Exec("INSERT INTO users(username,password_hash,name,role,created_at) VALUES(?,?,?,'member',1)", jointest.Existing, hash, "Existing")
			if err != nil {
				t.Fatal(err)
			}
			id, _ := res.LastInsertId()
			return joinStore{s}, id
		},
		Hash: minHash,
		Authenticate: func(t *testing.T, store join.Store, username, password string) (int64, error) {
			u, _, err := authenticate(context.Background(), store.(joinStore).s, []byte(dummy), username, password)
			return u.ID, err
		},
		Privileged: func(t *testing.T, store join.Store, id int64) bool {
			var role string
			if err := store.(joinStore).s.db.QueryRow("SELECT role FROM users WHERE id=?", id).Scan(&role); err != nil {
				t.Fatal(err)
			}
			return role == "owner"
		},
	})
}

// joinRouteFixture is an app on jointest's host with an owner, a member, a
// post and an API key, for the route contract.
func joinRouteFixture(t *testing.T) (*Store, *App, *time.Time) {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "data"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	hash, _ := minHash("a-long-test-password")
	if err = s.Bootstrap(testContext, "owner", hash, "Rosalind Quill", "The Quill Household"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.CreatePost(testContext, 1, "Private family photograph", testKey(), nil); err != nil {
		t.Fatal(err)
	}
	app, err := NewApp(s, Config{BaseURL: "http://join.test"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	app.clock = func() time.Time { return now }
	return s, app, &now
}

var loginCSRF = regexp.MustCompile(`name="csrf" value="([a-f0-9]+)"`)

// signInAt signs in through the real form on handler h at host and returns
// every cookie set on the way, without following the redirect.
func signInAt(t *testing.T, h http.Handler, host, username, password string) ([]*http.Cookie, *httptest.ResponseRecorder) {
	t.Helper()
	get := httptest.NewRecorder()
	h.ServeHTTP(get, httptest.NewRequest("GET", "http://"+host+"/login", nil))
	match := loginCSRF.FindStringSubmatch(get.Body.String())
	if match == nil {
		t.Fatalf("no sign-in form: %d", get.Code)
	}
	cookies := get.Result().Cookies()
	post := httptest.NewRequest("POST", "http://"+host+"/login", strings.NewReader(url.Values{"username": {username}, "password": {password}, "csrf": {match[1]}}.Encode()))
	post.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for _, c := range cookies {
		post.AddCookie(c)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, post)
	return append(cookies, w.Result().Cookies()...), w
}

// memberGetRoutes are member pages a signed-in member reads.
var memberGetRoutes = []string{"/", "/saved", "/on-this-day", "/catch-up", "/replies", "/search", "/people", "/people/1", "/posts/1", "/account", "/account/api-keys", "/account/export", "/invitations", "/settings", "/admin/metrics"}

// TestJoinRoutesKeepTheContract runs comfylib's route contract against the
// whole app.
func TestJoinRoutesKeepTheContract(t *testing.T) {
	s, app, now := joinRouteFixture(t)
	jointest.CheckRoutes(t, jointest.RoutesSetup{
		Handler:  app,
		Requests: app.requests,
		Pages:    app.joinPages,
		Open: func(t *testing.T) {
			if err := s.SetAskToJoin(testContext, 1, true); err != nil {
				t.Fatal(err)
			}
			// The contract sends six requests from one address.
			if err := s.SetJoinLimits(testContext, 1, join.Limits{Waiting: 50, PerHour: 60}); err != nil {
				t.Fatal(err)
			}
		},
		SignIn: func(t *testing.T, username, password string) []*http.Cookie {
			cookies, _ := signInAt(t, app, "join.test", username, password)
			return cookies
		},
		MemberRoutes: memberGetRoutes,
		APIRoutes: []jointest.Route{
			{Method: "GET", Path: "/api/v1/me"}, {Method: "GET", Path: "/api/v1/posts"},
			{Method: "GET", Path: "/api/v1/posts/1"}, {Method: "GET", Path: "/api/v1/timeline"},
		},
		APICredential: func(t *testing.T, id int64) func(*http.Request) {
			return plantAPIKey(t, s, id)
		},
		Owner: 1,
		Privileged: func(t *testing.T, id int64) bool {
			var role string
			if err := s.db.QueryRow("SELECT role FROM users WHERE id=?", id).Scan(&role); err != nil {
				t.Fatal(err)
			}
			return role == "owner"
		},
		Advance:   func(t *testing.T, d time.Duration) { *now = now.Add(d) },
		Forbidden: []string{"Private family photograph", "Rosalind Quill", "The Quill Household"},
	})
}

// plantAPIKey inserts a working API key row for any account, bypassing the
// pages that refuse to make one for an account waiting for approval.
func plantAPIKey(t *testing.T, s *Store, id int64) func(*http.Request) {
	t.Helper()
	key := token.NewPrefixed(apiKeyScheme)
	if _, err := s.db.Exec("INSERT INTO api_keys(user_id,name,prefix,hash,scopes,created_at) VALUES(?,?,?,?,?,1)", id, "planted", key.Prefix, key.Hash, Scopes.All().String()); err != nil {
		t.Fatal(err)
	}
	return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+key.Full) }
}

var joinCSRFPattern = regexp.MustCompile(`name="` + join.CSRFField + `" value="([^"]+)"`)

// ask sends the request form as c and returns the response.
func (c *testClient) ask(t *testing.T, values url.Values) *httptest.ResponseRecorder {
	t.Helper()
	form := c.request("GET", "/ask", nil, nil)
	match := joinCSRFPattern.FindStringSubmatch(form.Body.String())
	if match == nil {
		t.Fatalf("no request form: %d %s", form.Code, form.Body.String())
	}
	values.Set(join.CSRFField, match[1])
	return c.request("POST", "/ask", values, nil)
}

func askValues(username, message string) url.Values {
	return url.Values{"username": {username}, "password": {requesterPassword}, "confirm": {requesterPassword}, "message": {message}}
}

func (c *testClient) fresh() *testClient {
	return &testClient{app: c.app, cookies: map[string]*http.Cookie{}, ip: c.ip}
}

// openRequests turns requests on as the owner signed in on owner.
func openRequests(t *testing.T, owner *testClient) {
	t.Helper()
	if w := owner.form(t, "/settings/join", url.Values{"ask_to_join": {"1"}}, false); w.Code != 303 {
		t.Fatalf("turn requests on: %d %s", w.Code, w.Body.String())
	}
}

// requestToJoin asks to join as a new browser and returns it with the
// pending account.
func requestToJoin(t *testing.T, s *Store, base *testClient, username, message string) (*testClient, join.Request) {
	t.Helper()
	requester := base.fresh()
	if w := requester.ask(t, askValues(username, message)); w.Code != 303 || w.Header().Get("Location") != "/ask/waiting" {
		t.Fatalf("ask as %s: %d %s", username, w.Code, w.Body.String())
	}
	var id int64
	if err := s.db.QueryRow("SELECT id FROM users WHERE username=?", username).Scan(&id); err != nil {
		t.Fatal(err)
	}
	r, err := (joinStore{s}).Lookup(testContext, id)
	if err != nil || r.State != join.Pending {
		t.Fatal(r, err)
	}
	return requester, r
}

func TestRequestsToJoinAreOffUntilAnOwnerTurnsThemOn(t *testing.T) {
	s, _, owner := webFixture(t)
	visitor := owner.fresh()
	if w := visitor.request("GET", "/ask", nil, nil); w.Code != 404 || !strings.Contains(w.Body.String(), "not taking requests") {
		t.Fatalf("the form was open by default: %d", w.Code)
	}
	for _, path := range []string{"/login", "/join"} {
		if w := visitor.request("GET", path, nil, nil); strings.Contains(w.Body.String(), `href="/ask"`) {
			t.Fatalf("%s links to the closed form", path)
		}
	}
	if mode, err := s.SignupMode(testContext); err != nil || mode != join.ModeInviteOnly {
		t.Fatal(mode, err)
	}
	owner.signIn(t, "owner")
	page := owner.request("GET", "/settings", nil, nil).Body.String()
	if !strings.Contains(page, "Let people ask to join") || strings.Contains(page, `name="ask_to_join" value="1" checked`) || !strings.Contains(page, `name="waiting_limit"`) {
		t.Fatal("settings do not offer requests, off, with limits")
	}
	openRequests(t, owner)
	if !strings.Contains(owner.request("GET", "/settings", nil, nil).Body.String(), `name="ask_to_join" value="1" checked`) {
		t.Fatal("the setting did not stay on")
	}
	if mode, _ := s.SignupMode(testContext); mode != join.ModeRequests {
		t.Fatal("mode", mode)
	}
	for _, path := range []string{"/login", "/join"} {
		if w := visitor.request("GET", path, nil, nil); !strings.Contains(w.Body.String(), `href="/ask"`) {
			t.Fatalf("%s does not link to the open form", path)
		}
	}
	if w := visitor.request("GET", "/ask", nil, nil); w.Code != 200 || !strings.Contains(w.Body.String(), "Ask to join") || !strings.Contains(w.Body.String(), "Folkweave") {
		t.Fatalf("the form is not in Folkweave's page: %d", w.Code)
	}
	if w := owner.form(t, "/settings/join", url.Values{}, false); w.Code != 303 {
		t.Fatal(w.Code)
	}
	if mode, _ := s.SignupMode(testContext); mode != join.ModeInviteOnly {
		t.Fatal("unticking did not turn requests off", mode)
	}
	if w := owner.form(t, "/settings/join", url.Values{"ask_to_join": {"yes"}}, false); w.Code != 422 {
		t.Fatal("a malformed setting was accepted", w.Code)
	}
}

func TestOnlyOwnersAnswerRequestsAndChangeTheirSettings(t *testing.T) {
	s, _, owner := webFixture(t)
	testMember(t, s, "member")
	owner.signIn(t, "owner")
	openRequests(t, owner)
	_, r := requestToJoin(t, s, owner, "hopeful", "Hello")
	member := owner.fresh()
	member.signIn(t, "member")
	for path, values := range map[string]url.Values{
		"/settings/join":        {"ask_to_join": {"1"}},
		"/settings/join/limits": {"waiting_limit": {"9"}, "hourly_limit": {"9"}},
		"/people/requests":      {"request": {join.RequestField(r.Key())}, "decision": {"approve"}},
	} {
		if w := member.form(t, path, values, false); w.Code != 403 {
			t.Fatalf("a member posted %s: %d", path, w.Code)
		}
	}
	if got, _ := (joinStore{s}).Lookup(testContext, r.ID); got.State != join.Pending {
		t.Fatal("a member answered a request")
	}
	if l, _ := s.JoinLimits(testContext); l != join.DefaultLimits() {
		t.Fatal("a member changed the limits", l)
	}
	page := member.request("GET", "/people", nil, nil).Body.String()
	if strings.Contains(page, "hopeful") || strings.Contains(page, "Requests to join") || strings.Contains(page, "comfy-join-badge") {
		t.Fatal("a member saw the queue")
	}
	if err := s.SetAskToJoin(testContext, 2, false); !errors.Is(err, ErrForbidden) {
		t.Fatal("the store let a member change the setting", err)
	}
	if err := s.SetJoinLimits(testContext, 2, join.DefaultLimits()); !errors.Is(err, ErrForbidden) {
		t.Fatal("the store let a member change the limits", err)
	}
	if err := s.SetJoinLimits(testContext, 1, join.Limits{Waiting: 0, PerHour: 5}); !errors.Is(err, ErrInvalid) {
		t.Fatal("the store kept limits outside their bounds", err)
	}
}

func TestOwnerApprovesARequestAndTheMemberJoins(t *testing.T) {
	s, _, owner := webFixture(t)
	owner.signIn(t, "owner")
	openRequests(t, owner)
	requester, r := requestToJoin(t, s, owner, "hopeful", "I'm Ana's cousin.\nWe met at the picnic.")
	waiting := requester.request("GET", "/ask/waiting", nil, nil).Body.String()
	if !strings.Contains(waiting, "Your request is waiting for an owner to approve it") || !strings.Contains(waiting, "picnic") {
		t.Fatal("the waiting page", waiting)
	}
	for _, path := range []string{"/", "/people", "/account"} {
		if w := requester.request("GET", path, nil, nil); w.Code != 303 || w.Header().Get("Location") != "/ask/waiting" {
			t.Fatalf("pending %s: %d %s", path, w.Code, w.Header().Get("Location"))
		}
	}

	timeline := owner.request("GET", "/", nil, nil).Body.String()
	if !strings.Contains(timeline, "1 request to join") || !strings.Contains(timeline, `href="/people#comfy-join-queue-title"`) {
		t.Fatal("the owner's badge is missing")
	}
	people := owner.request("GET", "/people", nil, nil).Body.String()
	if !strings.Contains(people, "Requests to join") || !strings.Contains(people, "hopeful") || !strings.Contains(people, "We met at the picnic.") || !strings.Contains(people, "Ask to join page") {
		t.Fatal("the queue does not show the request", people)
	}
	if strings.Count(people, `href="/people/`+fmt.Sprint(r.ID)+`"`) != 0 {
		t.Fatal("the pending account is listed as a member")
	}
	w := owner.form(t, "/people/requests", url.Values{"request": {join.RequestField(r.Key())}, "decision": {"approve"}}, false)
	if w.Code != 303 || w.Header().Get("Location") != "/people?request=approved" {
		t.Fatal(w.Code, w.Header().Get("Location"))
	}
	people = owner.request("GET", "/people?request=approved", nil, nil).Body.String()
	if !strings.Contains(people, "Approved. They can sign in now.") || !strings.Contains(people, "Joined by request") || !strings.Contains(people, "approved by <bdi class=\"comfy-join-username\">Owner</bdi>") || strings.Contains(owner.request("GET", "/", nil, nil).Body.String(), "comfy-join-badge") {
		t.Fatal("approval did not record and clear the request", people)
	}
	u, err := s.User(testContext, r.ID)
	if err != nil || u.Role != "member" || u.Owner() || u.Name != "hopeful" {
		t.Fatal("approval did not make an ordinary member", u, err)
	}
	if !strings.Contains(requester.request("GET", "/ask/waiting", nil, nil).Body.String(), "Your request was approved") {
		t.Fatal("the old ticket does not say the request was approved")
	}
	member := owner.fresh()
	cookies, res := signInAt(t, member.app, "example.test", "hopeful", requesterPassword)
	if res.Code != 303 || res.Header().Get("Location") != "/" {
		t.Fatal("an approved member could not sign in", res.Code, res.Header().Get("Location"))
	}
	for _, c := range cookies {
		member.cookies[c.Name] = c
	}
	if w := member.request("GET", "/", nil, nil); w.Code != 200 || !strings.Contains(w.Body.String(), "Something to share?") {
		t.Fatal("the new member cannot use the timeline", w.Code)
	}
	if w := member.form(t, "/posts", url.Values{"body": {"Hello, everyone"}, "submission": {testKey()}}, false); w.Code != 303 {
		t.Fatal("the new member cannot post", w.Code)
	}
	// Replaying the decision changes nothing.
	for _, decision := range []string{"approve", "decline"} {
		w = owner.form(t, "/people/requests", url.Values{"request": {join.RequestField(r.Key())}, "decision": {decision}}, false)
		if w.Header().Get("Location") != "/people?request=gone" {
			t.Fatal("a replayed decision", decision, w.Header().Get("Location"))
		}
	}
	if _, err := s.User(testContext, r.ID); err != nil {
		t.Fatal("a replayed decline removed the member", err)
	}
}

func TestOwnerDeclinesARequestAndItIsGone(t *testing.T) {
	s, _, owner := webFixture(t)
	owner.signIn(t, "owner")
	openRequests(t, owner)
	requester, r := requestToJoin(t, s, owner, "hopeful", "")
	w := owner.form(t, "/people/requests", url.Values{"request": {join.RequestField(r.Key())}, "decision": {"decline"}}, false)
	if w.Header().Get("Location") != "/people?request=declined" {
		t.Fatal(w.Code, w.Header().Get("Location"))
	}
	if n := countRows(t, s, "SELECT count(*) FROM users WHERE username='hopeful'"); n != 0 {
		t.Fatal("declining kept the account")
	}
	if !strings.Contains(owner.request("GET", "/people?request=declined", nil, nil).Body.String(), "Declined. The request was deleted.") {
		t.Fatal("no notice")
	}
	if w := requester.request("GET", "/", nil, nil); w.Header().Get("Location") != "/login" {
		t.Fatal("a declined ticket still opens the waiting page", w.Header().Get("Location"))
	}
	// The username is free again.
	requestToJoin(t, s, owner, "hopeful", "Second try")
}

func TestDecisionsNeedTheOwnersTokenAndAWellFormedRequest(t *testing.T) {
	s, _, owner := webFixture(t)
	member := testMember(t, s, "member")
	owner.signIn(t, "owner")
	openRequests(t, owner)
	_, r := requestToJoin(t, s, owner, "hopeful", "")
	// No CSRF token.
	if w := owner.request("POST", "/people/requests", url.Values{"request": {join.RequestField(r.Key())}, "decision": {"approve"}}, nil); w.Code != 403 {
		t.Fatal("a decision without the token", w.Code)
	}
	for _, values := range []url.Values{
		{"request": {join.RequestField(r.Key())}, "decision": {"promote"}},
		{"request": {fmt.Sprint(r.ID)}, "decision": {"approve"}},
		{"request": {"0." + r.Nonce}, "decision": {"approve"}},
		{"request": {"-1." + r.Nonce}, "decision": {"approve"}},
		{"request": {fmt.Sprintf("%d.%s", r.ID, strings.ToUpper(r.Nonce))}, "decision": {"approve"}},
		{"request": {fmt.Sprintf("%d.%s'--", r.ID, r.Nonce)}, "decision": {"approve"}},
		{"decision": {"approve"}},
	} {
		if w := owner.form(t, "/people/requests", values, false); w.Code != 422 {
			t.Fatal("a malformed decision", values, w.Code)
		}
	}
	// A spoofed id: an ordinary member's, or the right id with another nonce.
	for _, key := range []join.Key{{ID: member, Nonce: r.Nonce}, {ID: member, Nonce: join.NewNonce()}, {ID: r.ID, Nonce: join.NewNonce()}, {ID: 1, Nonce: r.Nonce}} {
		for _, decision := range []string{"approve", "decline"} {
			w := owner.form(t, "/people/requests", url.Values{"request": {join.RequestField(key)}, "decision": {decision}}, false)
			if w.Header().Get("Location") != "/people?request=gone" {
				t.Fatal("a spoofed decision", key, decision, w.Code)
			}
		}
	}
	if _, err := s.User(testContext, member); err != nil {
		t.Fatal("a spoofed decline removed a member", err)
	}
	if got, _ := (joinStore{s}).Lookup(testContext, r.ID); got.State != join.Pending {
		t.Fatal("a spoofed decision changed the request")
	}
}

func TestPendingAccountsSignInOnlyToTheWaitingPage(t *testing.T) {
	s, app, owner := webFixture(t)
	owner.signIn(t, "owner")
	openRequests(t, owner)
	_, r := requestToJoin(t, s, owner, "hopeful", "")
	_, w := signInAt(t, app, "example.test", "hopeful", "the-wrong-password")
	if w.Code != 422 || !strings.Contains(w.Body.String(), "That username and password did not match.") {
		t.Fatal("a wrong password", w.Code)
	}
	cookies, w := signInAt(t, app, "example.test", "hopeful", requesterPassword)
	if w.Code != 303 || w.Header().Get("Location") != "/ask/waiting" {
		t.Fatal("a pending sign-in", w.Code, w.Header().Get("Location"))
	}
	for _, c := range cookies {
		if c.Name == app.cookieName("session") && c.MaxAge >= 0 {
			t.Fatal("a pending account got a session")
		}
	}
	if n := countRows(t, s, "SELECT count(*) FROM sessions WHERE user_id=?", r.ID); n != 0 {
		t.Fatal("a pending account has sessions", n)
	}
	// Every credential and member lookup refuses the account.
	if _, err := s.User(testContext, r.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("User found a pending account", err)
	}
	if _, err := s.NewSession(testContext, r.ID); !errors.Is(err, ErrForbidden) {
		t.Fatal("NewSession made a session for a pending account", err)
	}
	if _, err := s.CreateAPIKey(testContext, r.ID, "mine", Scopes.All(), time.Now()); !errors.Is(err, ErrForbidden) {
		t.Fatal("a pending account made an API key", err)
	}
	if err := s.Profile(testContext, r.ID, "Someone", ""); !errors.Is(err, ErrForbidden) {
		t.Fatal("a pending account changed its profile", err)
	}
	if err := s.SetDisabled(testContext, 1, r.ID, true); !errors.Is(err, ErrForbidden) {
		t.Fatal("an owner suspended a pending account", err)
	}
	hash, _ := minHash("a-replacement-password")
	if err := s.SetPassword(testContext, "hopeful", hash); !errors.Is(err, ErrNoMember) {
		t.Fatal("set-password changed a pending account", err)
	}
	if _, err := s.newInvitation(testContext, r.ID, 1, 7); !errors.Is(err, ErrForbidden) {
		t.Fatal("a pending account made an invitation", err)
	}
	if err := s.SetTimezone(testContext, r.ID, "Europe/Paris"); err == nil {
		if n := countRows(t, s, "SELECT count(*) FROM comfy_display_timezones WHERE member=?", r.ID); n != 0 {
			t.Fatal("a pending account saved a time zone")
		}
	}
	people, err := s.People(testContext, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range people {
		if p.ID == r.ID {
			t.Fatal("People lists a pending account")
		}
	}
	session, err := s.NewSession(testContext, 1)
	if err != nil {
		t.Fatal(err)
	}
	// Even a session row planted for the account is refused.
	if _, err := s.db.Exec("UPDATE sessions SET user_id=? WHERE token_hash=?", r.ID, token.Hash(session)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Session(testContext, token.Hash(session)); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("a planted session worked for a pending account", err)
	}
	planted := owner.fresh()
	planted.cookies[app.cookieName("session")] = &http.Cookie{Name: app.cookieName("session"), Value: session}
	if w := planted.request("GET", "/", nil, nil); w.Code != 303 || w.Header().Get("Location") != "/login" {
		t.Fatal("a planted session opened the timeline", w.Code)
	}
	credential := plantAPIKey(t, s, r.ID)
	for _, path := range []string{"/api/v1/me", "/api/v1/posts", "/api/v1/timeline"} {
		req := httptest.NewRequest("GET", "http://example.test"+path, nil)
		credential(req)
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, req)
		if rec.Code != 401 && rec.Code != 403 {
			t.Fatal("a pending account's key worked", path, rec.Code)
		}
	}
	metrics := owner.request("GET", "/admin/metrics", nil, nil).Body.String()
	if !regexp.MustCompile(`Members\D+1\D`).MatchString(metrics) {
		t.Fatal("the member count includes the pending account")
	}
	if w := owner.request("GET", fmt.Sprintf("/people/%d", r.ID), nil, nil); w.Code != 404 {
		t.Fatal("a pending account has a profile page", w.Code)
	}
}

// memberRoutePattern finds the member and owner routes registered in web.go.
var memberRoutePattern = regexp.MustCompile(`mux\.HandleFunc\("(GET|POST) (/[^"]*)", a\.(private|owner)\(`)

// TestPendingAccountsGetTheWaitingPageOnEveryMemberRoute reads every member
// route from web.go and sends a pending account's browser to each.
func TestPendingAccountsGetTheWaitingPageOnEveryMemberRoute(t *testing.T) {
	source, err := os.ReadFile("web.go")
	if err != nil {
		t.Fatal(err)
	}
	routes := memberRoutePattern.FindAllStringSubmatch(string(source), -1)
	if len(routes) < 40 {
		t.Fatalf("found only %d member routes", len(routes))
	}
	s, _, owner := webFixture(t)
	if _, err := s.CreatePost(testContext, 1, "Private family photograph", testKey(), nil); err != nil {
		t.Fatal(err)
	}
	owner.signIn(t, "owner")
	openRequests(t, owner)
	requester, _ := requestToJoin(t, s, owner, "hopeful", "")
	csrf := requester.csrf(t)
	paths := strings.NewReplacer("{id}", "1", "{photo}", "1", "{tile}", "0", "{$}", "")
	for _, route := range routes {
		method, path := route[1], paths.Replace(route[2])
		var values url.Values
		if method == "POST" {
			values = url.Values{"csrf": {csrf}}
		}
		w := requester.request(method, path, values, nil)
		switch {
		case strings.HasPrefix(path, "/photos/") || strings.HasPrefix(path, "/clips/"):
			if w.Code != 404 {
				t.Errorf("%s %s = %d, want 404", method, path, w.Code)
			}
		case w.Code != 303 || w.Header().Get("Location") != "/ask/waiting":
			t.Errorf("%s %s = %d to %q, want the waiting page", method, path, w.Code, w.Header().Get("Location"))
		}
		if strings.Contains(w.Body.String(), "Private family photograph") {
			t.Errorf("%s %s leaked a post", method, path)
		}
	}
}

func TestInvitationsSkipApprovalWhetherOrNotRequestsAreOn(t *testing.T) {
	for _, ask := range []bool{false, true} {
		t.Run(fmt.Sprint("ask=", ask), func(t *testing.T) {
			s, _, owner := webFixture(t)
			if err := s.SetAskToJoin(testContext, 1, ask); err != nil {
				t.Fatal(err)
			}
			invite, err := s.NewInvitation(testContext, 1, 2)
			if err != nil {
				t.Fatal(err)
			}
			guest := owner.fresh()
			w := guest.form(t, "/join", url.Values{"invite": {invite}, "name": {"Guest"}, "username": {"guest"}, "password": {requesterPassword}}, false)
			if w.Code != 303 || w.Header().Get("Location") != "/" {
				t.Fatal("an invitation did not let the guest in at once", w.Code, w.Body.String())
			}
			if w := guest.request("GET", "/", nil, nil); w.Code != 200 {
				t.Fatal("the invited guest cannot read", w.Code)
			}
			if n := countRows(t, s, "SELECT count(*) FROM users WHERE username='guest' AND join_nonce IS NULL AND join_approved_at IS NULL"); n != 1 {
				t.Fatal("the invited guest is not an ordinary member")
			}
		})
	}
}

func TestTakenUsernamesUseFolkweavesWording(t *testing.T) {
	s, _, owner := webFixture(t)
	owner.signIn(t, "owner")
	openRequests(t, owner)
	requestToJoin(t, s, owner, "hopeful", "")
	for _, name := range []string{"owner", "hopeful"} {
		w := owner.fresh().ask(t, askValues(name, ""))
		if w.Code != 409 || !strings.Contains(w.Body.String(), "That username is already in use.") {
			t.Fatal("a taken username", name, w.Code)
		}
	}
	// Registration sees the pending account's username as taken too.
	invite, _ := s.NewInvitation(testContext, 1, 1)
	w := owner.fresh().form(t, "/join", url.Values{"invite": {invite}, "name": {"Other"}, "username": {"hopeful"}, "password": {requesterPassword}}, false)
	if w.Code != 422 || !strings.Contains(w.Body.String(), "That username is already in use.") {
		t.Fatal("registration took a pending account's username", w.Code)
	}
}

func TestTheRequestFormRefusesAdversarialInput(t *testing.T) {
	s, _, owner := webFixture(t)
	owner.signIn(t, "owner")
	openRequests(t, owner)
	if err := s.SetJoinLimits(testContext, 1, join.Limits{Waiting: 50, PerHour: 60}); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name   string
		values url.Values
		status int
		says   string
	}{
		{"long message", askValues("longwinded", strings.Repeat("a", 501)), 400, "Keep the message to 500 characters."},
		{"invalid UTF-8", askValues("badbytes", "\xff\xfe"), 400, "500 characters"},
		{"uppercase", askValues("Hopeful", ""), 400, "lowercase letters"},
		{"too short", askValues("ab", ""), 400, "lowercase letters"},
		{"too long", askValues(strings.Repeat("a", 33), ""), 400, "lowercase letters"},
		{"over 64 bytes", askValues(strings.Repeat("a", 65), ""), 400, "without spaces or invisible characters"},
		{"space", askValues("two words", ""), 400, "without spaces"},
		{"bidi override", askValues("abc\u202edef", ""), 400, "invisible characters"},
		{"zero width", askValues("abc\u200bdef", ""), 400, "invisible characters"},
		{"accented", askValues("café", ""), 400, "lowercase letters"},
		{"control", askValues("abc\x00def", ""), 400, "invisible characters"},
		{"short password", url.Values{"username": {"shortpw"}, "password": {"short"}, "confirm": {"short"}}, 400, "12"},
		{"mismatch", url.Values{"username": {"mismatch"}, "password": {requesterPassword}, "confirm": {requesterPassword + "x"}}, 400, "do not match"},
		{"password over 72 bytes", url.Values{"username": {"longpw"}, "password": {strings.Repeat("p", 73)}, "confirm": {strings.Repeat("p", 73)}}, 400, ""},
	}
	for _, c := range cases {
		w := owner.fresh().ask(t, c.values)
		if w.Code != c.status || !strings.Contains(w.Body.String(), c.says) {
			t.Errorf("%s: %d %s", c.name, w.Code, w.Body.String())
		}
	}
	if n := countRows(t, s, "SELECT count(*) FROM users WHERE join_nonce IS NOT NULL"); n != 0 {
		t.Fatal("refused requests made accounts", n)
	}
	// Bidirectional controls are taken out of the message, and markup is
	// shown as text.
	_, r := requestToJoin(t, s, owner, "hopeful", "hi \u202egnirts\u202c <script>alert(1)</script>")
	if strings.ContainsAny(r.Message, "\u202e\u202c") {
		t.Fatalf("bidi controls kept: %q", r.Message)
	}
	people := owner.request("GET", "/people", nil, nil).Body.String()
	if strings.Contains(people, "<script>alert(1)</script>") || !strings.Contains(people, "&lt;script&gt;") {
		t.Fatal("the message was not escaped")
	}
	// The form's own token is required, and a body over 16 KiB is refused.
	visitor := owner.fresh()
	if w := visitor.request("POST", "/ask", askValues("notoken", ""), nil); w.Code != 403 {
		t.Fatal("a request without the form token", w.Code)
	}
	big := askValues("bigbody", "")
	big.Set("padding", strings.Repeat("x", 17<<10))
	if w := visitor.ask(t, big); w.Code != 413 {
		t.Fatal("an oversized request", w.Code)
	}
	repeated := askValues("twice", "")
	repeated.Add("username", "again")
	if w := visitor.ask(t, repeated); w.Code != 400 {
		t.Fatal("a repeated field", w.Code)
	}
	if n := countRows(t, s, "SELECT count(*) FROM users WHERE username IN ('notoken','bigbody','twice','again')"); n != 0 {
		t.Fatal("refused posts made accounts")
	}
}

func TestOwnersChangeTheLimitsWhileFolkweaveRuns(t *testing.T) {
	s, _, owner := webFixture(t)
	owner.signIn(t, "owner")
	openRequests(t, owner)
	if w := owner.form(t, "/settings/join/limits", url.Values{"waiting_limit": {"2"}, "hourly_limit": {"30"}}, false); w.Code != 303 {
		t.Fatal(w.Code, w.Body.String())
	}
	if l, _ := s.JoinLimits(testContext); l != (join.Limits{Waiting: 2, PerHour: 30}) {
		t.Fatal("limits", l)
	}
	page := owner.request("GET", "/settings", nil, nil).Body.String()
	if !strings.Contains(page, `name="waiting_limit" type="number" inputmode="numeric" required min="1" max="1000" value="2"`) {
		t.Fatal("the form does not show the saved limits")
	}
	for _, values := range []url.Values{
		{"waiting_limit": {"0"}, "hourly_limit": {"5"}},
		{"waiting_limit": {"1001"}, "hourly_limit": {"5"}},
		{"waiting_limit": {"50"}, "hourly_limit": {"61"}},
		{"waiting_limit": {"-3"}, "hourly_limit": {"5"}},
		{"waiting_limit": {"5e1"}, "hourly_limit": {"5"}},
		{"waiting_limit": {"٥"}, "hourly_limit": {"5"}},
	} {
		w := owner.form(t, "/settings/join/limits", values, false)
		if w.Code != 422 || !strings.Contains(w.Body.String(), "Choose 1 to 1000 waiting requests") {
			t.Fatal("limits outside their bounds", values, w.Code)
		}
	}
	if l, _ := s.JoinLimits(testContext); l != (join.Limits{Waiting: 2, PerHour: 30}) {
		t.Fatal("refused limits changed the stored ones", l)
	}
	// The new cap applies at once.
	requestToJoin(t, s, owner, "first", "")
	requestToJoin(t, s, owner, "second", "")
	if w := owner.fresh().request("GET", "/ask", nil, nil); w.Code != 200 || !strings.Contains(w.Body.String(), "Requests to join are paused") || strings.Contains(w.Body.String(), `name="username"`) {
		t.Fatal("the cap did not apply", w.Code)
	}
	if !strings.Contains(owner.request("GET", "/people", nil, nil).Body.String(), "New requests are paused") {
		t.Fatal("the queue does not say requests are paused")
	}
	// And the hourly rate: one per hour from this network.
	if w := owner.form(t, "/settings/join/limits", url.Values{"waiting_limit": {"50"}, "hourly_limit": {"1"}}, false); w.Code != 303 {
		t.Fatal(w.Code)
	}
	requestToJoin(t, s, owner, "third", "")
	if w := owner.fresh().ask(t, askValues("fourth", "")); w.Code != 429 {
		t.Fatal("the hourly rate did not apply", w.Code)
	}
	other := owner.fresh()
	other.ip = "198.51.100.7"
	if w := other.ask(t, askValues("fourth", "")); w.Code != 303 {
		t.Fatal("another network was limited", w.Code)
	}
}

func TestRequestsExpireAfterThirtyDays(t *testing.T) {
	s, app, owner := webFixture(t)
	now := time.Now()
	app.clock = func() time.Time { return now }
	owner.signIn(t, "owner")
	openRequests(t, owner)
	requester, r := requestToJoin(t, s, owner, "hopeful", "")
	now = now.Add(join.Lifetime)
	if strings.Contains(owner.request("GET", "/", nil, nil).Body.String(), "comfy-join-badge") {
		t.Fatal("an expired request still counts")
	}
	if w := requester.request("GET", "/", nil, nil); w.Header().Get("Location") != "/login" {
		t.Fatal("an expired ticket still opens the waiting page")
	}
	// Opening the queue deletes it.
	if page := owner.request("GET", "/people", nil, nil).Body.String(); strings.Contains(page, "hopeful") {
		t.Fatal("an expired request is listed")
	}
	if _, err := (joinStore{s}).Lookup(testContext, r.ID); !errors.Is(err, join.ErrNotFound) {
		t.Fatal("an expired request was not deleted", err)
	}
}

func TestConcurrentRequestsNeverPassTheCap(t *testing.T) {
	s, _, owner := webFixture(t)
	owner.signIn(t, "owner")
	openRequests(t, owner)
	if err := s.SetJoinLimits(testContext, 1, join.Limits{Waiting: 5, PerHour: 60}); err != nil {
		t.Fatal(err)
	}
	const tries = 24
	browsers := make([]*testClient, tries)
	tokens := make([]string, tries)
	for i := range browsers {
		browsers[i] = owner.fresh()
		browsers[i].async = true
		form := browsers[i].request("GET", "/ask", nil, nil)
		tokens[i] = joinCSRFPattern.FindStringSubmatch(form.Body.String())[1]
	}
	var made atomic.Int32
	var wg sync.WaitGroup
	for i := range browsers {
		wg.Go(func() {
			values := askValues(fmt.Sprintf("racer%d", i), "")
			values.Set(join.CSRFField, tokens[i])
			req := httptest.NewRequest("POST", "http://example.test/ask", strings.NewReader(values.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			for _, c := range browsers[i].cookies {
				req.AddCookie(c)
			}
			w := httptest.NewRecorder()
			owner.app.ServeHTTP(w, req)
			if w.Code == 303 {
				made.Add(1)
			} else if w.Code != 503 {
				t.Errorf("racer %d: %d", i, w.Code)
			}
		})
	}
	wg.Wait()
	if made.Load() != 5 || countRows(t, s, "SELECT count(*) FROM users WHERE join_nonce IS NOT NULL") != 5 {
		t.Fatal("the cap let through", made.Load())
	}
}

func TestApproveAndDeclineRaceHasOneWinner(t *testing.T) {
	s, app, owner := webFixture(t)
	owner.signIn(t, "owner")
	openRequests(t, owner)
	if err := s.SetJoinLimits(testContext, 1, join.Limits{Waiting: 50, PerHour: 60}); err != nil {
		t.Fatal(err)
	}
	for round := range 10 {
		_, r := requestToJoin(t, s, owner, fmt.Sprintf("racer%d", round), "")
		var wins atomic.Int32
		var wg sync.WaitGroup
		for _, action := range []join.Action{join.Approve, join.Decline, join.Approve, join.Decline} {
			wg.Go(func() {
				err := app.requests.Decide(testContext, join.Decision{Key: r.Key(), Action: action}, 1)
				if err == nil {
					wins.Add(1)
				} else if !errors.Is(err, join.ErrNotFound) {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		if wins.Load() != 1 {
			t.Fatal("decisions that won", wins.Load())
		}
		pending := countRows(t, s, "SELECT count(*) FROM users WHERE id=? AND join_nonce IS NOT NULL", r.ID)
		if pending != 0 {
			t.Fatal("the request is still pending")
		}
	}
}

// TestRequestStateProperty runs random requests, approvals, declines and
// expiry and checks after each step that members and pending accounts never
// mix.
func TestRequestStateProperty(t *testing.T) {
	s, app, owner := webFixture(t)
	now := time.Now()
	app.clock = func() time.Time { return now }
	if err := s.SetAskToJoin(testContext, 1, true); err != nil {
		t.Fatal(err)
	}
	if err := s.SetJoinLimits(testContext, 1, join.Limits{Waiting: 1000, PerHour: 60}); err != nil {
		t.Fatal(err)
	}
	rng := rand.New(rand.NewSource(7))
	pending := map[int64]join.Request{}
	members := map[int64]bool{1: true}
	alphabet := []rune("abcxyz_09 ÉéשׁЖ\u202e\u200b\n<>&\"'")
	for step := range 60 {
		switch rng.Intn(5) {
		case 0, 1:
			message := make([]rune, rng.Intn(40))
			for i := range message {
				message[i] = alphabet[rng.Intn(len(alphabet))]
			}
			r, err := app.requests.Submit(testContext, join.Submission{Username: fmt.Sprintf("user%d", step), Password: requesterPassword, Confirm: requesterPassword, Message: string(message)})
			if err != nil {
				t.Fatal(err)
			}
			want, _ := join.Clean(string(message))
			if r.Message != want {
				t.Fatalf("stored %q for %q", r.Message, string(message))
			}
			pending[r.ID] = r
		case 2:
			for id, r := range pending {
				if err := app.requests.Approve(testContext, r.Key(), 1); err != nil {
					t.Fatal(err)
				}
				delete(pending, id)
				members[id] = true
				break
			}
		case 3:
			for id, r := range pending {
				if err := app.requests.Decline(testContext, r.Key()); err != nil {
					t.Fatal(err)
				}
				delete(pending, id)
				break
			}
		case 4:
			now = now.Add(time.Duration(rng.Intn(10)) * 24 * time.Hour)
			if _, err := app.requests.Expire(testContext); err != nil {
				t.Fatal(err)
			}
			for id, r := range pending {
				if !r.Live(now) {
					delete(pending, id)
				}
			}
		}
		people, err := s.People(testContext, true)
		if err != nil {
			t.Fatal(err)
		}
		if len(people) != len(members) {
			t.Fatalf("step %d: %d people, want %d members", step, len(people), len(members))
		}
		for _, p := range people {
			if !members[p.ID] || p.Owner() != (p.ID == 1) {
				t.Fatalf("step %d: %+v is not a member, or the wrong role", step, p)
			}
		}
		if n, _ := app.requests.Count(testContext); n != len(pending) {
			t.Fatalf("step %d: %d waiting, want %d", step, n, len(pending))
		}
	}
	_ = owner
}

func TestSchemaTwelveAddsRequestsToJoinOnUpgrade(t *testing.T) {
	// A database as Folkweave 0.17.0 left it, with an owner and settings.
	dir := downgrade(t, 11)
	legacy, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: filepath.Join(dir, "folkweave.db")}).String())
	if err != nil {
		t.Fatal(err)
	}
	hash, _ := minHash("a-long-test-password")
	if _, err = legacy.Exec("INSERT INTO users(username,password_hash,name,role,created_at) VALUES('owner',?,'Owner','owner',1),('member',?,'Member','member',2); INSERT INTO settings(id,title) VALUES(1,'Old group')", hash, hash); err != nil {
		t.Fatal(err)
	}
	if err = legacy.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.Check(testContext); err != nil {
		t.Fatal(err)
	}
	if mode, err := s.SignupMode(testContext); err != nil || mode != join.ModeInviteOnly {
		t.Fatal("an upgrade turned requests on", mode, err)
	}
	if l, err := s.JoinLimits(testContext); err != nil || l != join.DefaultLimits() {
		t.Fatal("limits", l, err)
	}
	if n := countRows(t, s, "SELECT count(*) FROM sqlite_schema WHERE type='index' AND name='users_join_pending'"); n != 1 {
		t.Fatal("the pending index is missing")
	}
	if n := countRows(t, s, "SELECT count(*) FROM users"); n != 2 {
		t.Fatal("the upgrade lost accounts", n)
	}
	if u, _, err := s.Credentials(testContext, "member"); err != nil || u.Pending || u.Role != "member" {
		t.Fatal("an existing member is not a member after the upgrade", u, err)
	}
	checkJoinColumns(t, s)
}

func TestFreshInstallHasRequestsToJoin(t *testing.T) {
	s := testStore(t)
	var version int
	if err := s.db.QueryRow("SELECT version FROM schema_version").Scan(&version); err != nil || version != 12 {
		t.Fatal(version, err)
	}
	checkJoinColumns(t, s)
	// Before setup there are no settings, and requests stay closed.
	empty, err := Open(filepath.Join(t.TempDir(), "data"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = empty.Close() }()
	if mode, err := empty.SignupMode(testContext); err != nil || mode != join.ModeInviteOnly {
		t.Fatal(mode, err)
	}
	if l, err := empty.JoinLimits(testContext); err != nil || l != join.DefaultLimits() {
		t.Fatal(l, err)
	}
}

// checkJoinColumns checks the schema's constraints on the join columns.
func checkJoinColumns(t *testing.T, s *Store) {
	t.Helper()
	if n := countRows(t, s, "SELECT count(*) FROM users WHERE join_nonce IS NOT NULL OR join_approved_at IS NOT NULL"); n != 0 {
		t.Fatal("existing accounts became pending or approved")
	}
	nonce := join.NewNonce()
	for _, bad := range []string{
		"UPDATE users SET join_nonce='" + nonce[:31] + "' WHERE id=1",
		"UPDATE users SET join_nonce='" + strings.ToUpper(nonce) + "' WHERE id=1",
		"UPDATE users SET join_nonce='" + nonce[:31] + "g' WHERE id=1",
		"UPDATE users SET join_message='" + strings.Repeat("a", 501) + "' WHERE id=1",
		"UPDATE users SET join_approved_by=999 WHERE id=1",
		"UPDATE settings SET ask_to_join=2",
		"UPDATE settings SET join_waiting_limit=0",
		"UPDATE settings SET join_waiting_limit=1001",
		"UPDATE settings SET join_hourly_limit=61",
	} {
		if _, err := s.db.Exec(bad); err == nil {
			t.Errorf("the schema allowed %s", bad)
		}
	}
	hash, _ := minHash(requesterPassword)
	if _, err := s.db.Exec("INSERT INTO users(username,password_hash,name,role,created_at) VALUES('approver',?,'Approver','owner',1)", hash); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("UPDATE users SET join_approved_by=(SELECT id FROM users WHERE username='approver'),join_approved_at=1,join_requested_at=1 WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("DELETE FROM users WHERE username='approver'"); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, s, "SELECT count(*) FROM users WHERE id=1 AND join_approved_by IS NULL AND join_approved_at=1"); n != 1 {
		t.Fatal("deleting the approver did not clear join_approved_by")
	}
}

func TestSchemaTwelveRollsBackOnConflict(t *testing.T) {
	dir := downgrade(t, 11, "ALTER TABLE settings ADD COLUMN join_hourly_limit INTEGER")
	if _, err := Open(dir); err == nil {
		t.Fatal("a conflicting schema migrated")
	}
	dsn := (&url.URL{Scheme: "file", Path: filepath.Join(dir, "folkweave.db")}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var version, columns int
	if err := db.QueryRow("SELECT version FROM schema_version").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT count(*) FROM pragma_table_info('users') WHERE name LIKE 'join_%'").Scan(&columns); err != nil {
		t.Fatal(err)
	}
	if version != 11 || columns != 0 {
		t.Fatal("the failed migration left a partial schema", version, columns)
	}
}

func TestJoinRecordNamesAGoneApprover(t *testing.T) {
	s, app, owner := webFixture(t)
	owner.signIn(t, "owner")
	openRequests(t, owner)
	hash, _ := minHash("a-second-owner-password")
	if err := s.CreateOwner(testContext, "second", hash, "Second Owner", "unused"); err != nil {
		t.Fatal(err)
	}
	var second int64
	_ = s.db.QueryRow("SELECT id FROM users WHERE username='second'").Scan(&second)
	_, r := requestToJoin(t, s, owner, "hopeful", "Hello there")
	if err := app.requests.Approve(testContext, r.Key(), second); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(owner.request("GET", "/people", nil, nil).Body.String(), "Second Owner") {
		t.Fatal("the record does not name the approver")
	}
	if _, err := s.db.Exec("DELETE FROM users WHERE id=?", second); err != nil {
		t.Fatal(err)
	}
	page := owner.request("GET", "/people", nil, nil).Body.String()
	if !strings.Contains(page, "an owner whose account is gone") || !strings.Contains(page, "Hello there") {
		t.Fatal("the record after the approver was deleted", page)
	}
}

func TestJoinKeyIsKeptInTheDataDirectory(t *testing.T) {
	s, _, owner := webFixture(t)
	path := filepath.Join(filepath.Dir(s.Path), joinKeyFile)
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("join key", info, err)
	}
	owner.signIn(t, "owner")
	openRequests(t, owner)
	requester, _ := requestToJoin(t, s, owner, "hopeful", "")
	// A second app on the same data directory honours the same tickets.
	again, err := NewApp(s, Config{BaseURL: "http://example.test"})
	if err != nil {
		t.Fatal(err)
	}
	requester.app = again
	if w := requester.request("GET", "/", nil, nil); w.Header().Get("Location") != "/ask/waiting" {
		t.Fatal("a restart lost the waiting ticket", w.Header().Get("Location"))
	}
	if err := os.WriteFile(path, []byte("not a key\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewApp(s, Config{BaseURL: "http://example.test"}); err == nil {
		t.Fatal("an invalid key file was accepted")
	}
}

func TestRequestRoutesExist(t *testing.T) {
	s, app, owner := webFixture(t)
	owner.signIn(t, "owner")
	openRequests(t, owner)
	visitor := owner.fresh()
	for _, route := range []struct {
		method, path string
		status       int
	}{
		{"GET", "/ask", 200}, {"HEAD", "/ask", 200}, {"GET", "/ask/", 200},
		{"GET", "/ask/waiting", 303}, {"POST", "/ask/withdraw", 303}, {"POST", "/ask/leave", 303},
		{"GET", "/ask/withdraw", 405}, {"PUT", "/ask", 405}, {"GET", "/ask/other", 404},
		{"POST", "/people/requests", 303}, {"POST", "/settings/join", 303}, {"POST", "/settings/join/limits", 303},
	} {
		var values url.Values
		if route.method == "POST" {
			values = url.Values{}
		}
		w := visitor.request(route.method, route.path, values, nil)
		if strings.HasPrefix(route.path, "/people/") || strings.HasPrefix(route.path, "/settings/") {
			// Owner routes send a signed-out visitor to sign in.
			if w.Code != 403 && w.Code != 303 {
				t.Errorf("%s %s = %d", route.method, route.path, w.Code)
			}
			continue
		}
		if w.Code != route.status {
			t.Errorf("%s %s = %d, want %d", route.method, route.path, w.Code, route.status)
		}
	}
	// The owner routes answer an owner.
	for path, values := range map[string]url.Values{
		"/people/requests":      {"request": {"1." + join.NewNonce()}, "decision": {"decline"}},
		"/settings/join":        {"ask_to_join": {"1"}},
		"/settings/join/limits": {"waiting_limit": {"50"}, "hourly_limit": {"5"}},
	} {
		if w := owner.form(t, path, values, false); w.Code != 303 {
			t.Errorf("POST %s = %d", path, w.Code)
		}
	}
	for _, path := range []string{"/settings/join", "/people/requests"} {
		if w := owner.request("GET", path, nil, nil); w.Code == 200 {
			t.Errorf("GET %s = 200, want no page", path)
		}
	}
	// Community sign-in refuses an account waiting for approval.
	_, r := requestToJoin(t, s, owner, "hopeful", "")
	req := httptest.NewRequest("GET", "http://example.test/auth/shared/callback", nil)
	if _, err := app.sharedSignIn(httptest.NewRecorder(), req, r.ID); err == nil {
		t.Fatal("community sign-in opened a pending account")
	}
}
