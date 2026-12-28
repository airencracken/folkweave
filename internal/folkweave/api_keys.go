// SPDX-License-Identifier: AGPL-3.0-or-later

package folkweave

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/airencracken/comfylib/analytics"
	"github.com/airencracken/comfylib/apiscope"
	passwords "github.com/airencracken/comfylib/password"
	"github.com/airencracken/comfylib/token"
	"golang.org/x/crypto/bcrypt"
)

// API keys let a member's own tools, such as an Overlook widget, read what
// that member can read, without a browser session. Folkweave's API only
// reads, so "read" is the only scope; it is declared through comfylib's
// shared scope package so keys work like every other Comfyware app's, and so
// a later scope can't be granted to existing keys by accident.
var Scopes = apiscope.MustDeclare(
	apiscope.Scope{Name: "read", Label: "Read", Description: "See the timeline, posts, replies, photos and clips you can see when signed in, and which replies to you are waiting. Cannot post, reply, vote or change anything."},
)

const (
	apiKeyScheme    = "fwk"
	maxAPIKeys      = 10
	maxAPIKeyName   = 80
	apiKeyUseUpdate = time.Hour
)

var apiBearer = apiscope.Bearer{Shape: apiscope.Prefixed(apiKeyScheme)}

var (
	errTooManyKeys      = errors.New("too many API keys")
	errKeyPassword      = errors.New("wrong password for an API key")
	errKeyPasswordLimit = errors.New("too many wrong passwords for an API key")
)

const (
	tooManyKeysMessage     = "You have 10 keys already. Revoke one you no longer use first."
	tooManyAttemptsMessage = "Too many attempts. Try again in 15 minutes."
)

// APIKey is a key as listed to its owner. The secret is never stored.
type APIKey struct {
	ID       int64
	Name     string
	Grant    apiscope.Grant
	Created  time.Time
	LastUsed *time.Time
}

// CreateAPIKey makes a key for an active member and returns it, the only
// time the whole key exists outside the request that uses it.
func (s *Store) CreateAPIKey(ctx context.Context, userID int64, name string, grant apiscope.Grant, now time.Time) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || !validText(name, maxAPIKeyName, false) || !grant.Valid() || grant.Empty() {
		return "", ErrInvalid
	}
	key := token.NewPrefixed(apiKeyScheme)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	if err = requireUser(ctx, tx, userID, false); err != nil {
		return "", err
	}
	var count int
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM api_keys WHERE user_id=?", userID).Scan(&count); err != nil {
		return "", err
	}
	if count >= maxAPIKeys {
		return "", errTooManyKeys
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO api_keys(user_id,name,prefix,hash,scopes,created_at) VALUES(?,?,?,?,?,?)",
		userID, name, key.Prefix, key.Hash, grant.String(), now.UnixMilli()); err != nil {
		return "", err
	}
	return key.Full, tx.Commit()
}

// APIKeys lists a member's keys, newest first.
func (s *Store) APIKeys(ctx context.Context, userID int64) ([]APIKey, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id,name,scopes,created_at,last_used_at FROM api_keys WHERE user_id=? ORDER BY id DESC", userID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	keys := []APIKey{}
	for rows.Next() {
		var key APIKey
		var scopes string
		var created int64
		var used sql.NullInt64
		if err := rows.Scan(&key.ID, &key.Name, &scopes, &created, &used); err != nil {
			return nil, err
		}
		if key.Grant, err = Scopes.Parse(scopes); err != nil {
			return nil, err
		}
		key.Created = time.UnixMilli(created).UTC()
		if used.Valid {
			at := time.UnixMilli(used.Int64).UTC()
			key.LastUsed = &at
		}
		keys = append(keys, key)
	}
	return keys, rows.Err()
}

// CountAPIKeys is how many keys a member holds.
func (s *Store) CountAPIKeys(ctx context.Context, userID int64) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM api_keys WHERE user_id=?", userID).Scan(&n)
	return n, err
}

// RevokeAPIKey removes one of the member's own keys.
func (s *Store) RevokeAPIKey(ctx context.Context, userID, id int64) error {
	result, err := s.db.ExecContext(ctx, "DELETE FROM api_keys WHERE id=? AND user_id=?", id, userID)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return sql.ErrNoRows
	}
	return nil
}

// revokeAPIKeys removes every key a member holds, inside a transaction that
// also ends their sessions.
func revokeAPIKeys(ctx context.Context, tx *sql.Tx, userID int64) error {
	_, err := tx.ExecContext(ctx, "DELETE FROM api_keys WHERE user_id=?", userID)
	return err
}

// KeyUser finds the active member a presented key belongs to and what it may
// do. Keys of suspended members are never accepted.
func (s *Store) KeyUser(ctx context.Context, presented string, now time.Time) (User, apiscope.Grant, error) {
	prefix, ok := token.SplitPrefixed(apiKeyScheme, presented)
	if !ok {
		return User{}, apiscope.Grant{}, sql.ErrNoRows
	}
	var u User
	var id int64
	var hash, scopes string
	var used sql.NullInt64
	err := s.db.QueryRowContext(ctx, "SELECT k.id,k.hash,k.scopes,k.last_used_at,u.id,u.username,u.name,u.bio,u.role,u.disabled FROM api_keys k JOIN users u ON u.id=k.user_id WHERE k.prefix=? AND u.disabled=0 AND u.join_nonce IS NULL", prefix).
		Scan(&id, &hash, &scopes, &used, &u.ID, &u.Username, &u.Name, &u.Bio, &u.Role, &u.Disabled)
	if err != nil {
		return User{}, apiscope.Grant{}, err
	}
	if !token.VerifyPrefixed(presented, hash) {
		return User{}, apiscope.Grant{}, sql.ErrNoRows
	}
	grant, err := Scopes.Parse(scopes)
	if err != nil {
		// A stored list Folkweave can't read is treated as no key at all.
		return User{}, apiscope.Grant{}, sql.ErrNoRows
	}
	if !used.Valid || now.Sub(time.UnixMilli(used.Int64)) >= apiKeyUseUpdate {
		if _, err := s.db.ExecContext(ctx, "UPDATE api_keys SET last_used_at=? WHERE id=?", now.UnixMilli(), id); err != nil {
			return User{}, apiscope.Grant{}, err
		}
	}
	return u, grant, nil
}

// keyPath reports whether a request may be made with an API key: reads of
// the API and of the photos and clips it refers to. Everything else uses
// the browser session only, so a key can never submit a form.
func keyPath(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	return strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/photos/") || strings.HasPrefix(r.URL.Path, "/clips/")
}

// newAPIRouter declares every API route with the scope it needs.
func (a *App) newAPIRouter() *apiscope.Router {
	api := &apiscope.Router{
		Set:    Scopes,
		Prefix: "/api/v1/",
		Realm:  "folkweave",
		Bearer: apiBearer,
		Refuse: func(w http.ResponseWriter, r *http.Request, refusal apiscope.Refusal) {
			a.problems.Write(w, r, refusal.Status, refusal.Message, nil)
		},
	}
	api.HandleFunc("GET /api/v1/for-you", "read", a.apiForYou)
	api.HandleFunc("GET /api/v1/search", "read", a.apiSearch)
	api.HandleFunc("GET /api/v1/shared", "read", a.apiShared)
	api.HandleFunc("GET /api/v1/me", "read", a.apiMe)
	api.HandleFunc("GET /api/v1/posts", "read", a.apiPosts)
	api.HandleFunc("GET /api/v1/posts/{id}", "read", a.apiPost)
	api.HandleFunc("GET /api/v1/timeline", "read", a.apiTimeline)
	return api
}

// keyed lets an API key reach a media route only when it holds scope.
// Session requests are unchanged.
func (a *App) keyed(scope string, next http.HandlerFunc) http.HandlerFunc {
	required := a.api.Require(scope, next)
	return func(w http.ResponseWriter, r *http.Request) {
		if state(r).Key {
			required.ServeHTTP(w, r)
			return
		}
		next(w, r)
	}
}

type apiMe struct {
	User
	Scopes []string `json:"scopes"`
	Key    bool     `json:"key"`
}

func (a *App) apiMe(w http.ResponseWriter, r *http.Request) {
	a.json(w, apiMe{User: *state(r).User, Scopes: apiscope.GrantFrom(r.Context()).Names(), Key: state(r).Key})
}

// --- Pages ---

func (a *App) apiKeysPage(w http.ResponseWriter, r *http.Request, status int, p Page) {
	keys, err := a.store.APIKeys(r.Context(), state(r).User.ID)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	p.View, p.Title, p.APIKeys, p.APIScopes = "api-keys", "API keys", keys, Scopes.Scopes()
	a.render(w, r, status, p)
}

func (a *App) apiKeys(w http.ResponseWriter, r *http.Request) {
	a.apiKeysPage(w, r, http.StatusOK, Page{})
}

// checkKeyPassword checks the signed-in member's current password before a
// key is made. A key reads the group as its member until it is revoked, so
// making one asks for the password, as two-factor changes do. Wrong
// passwords are limited per member, so a borrowed session can't guess.
func (a *App) checkKeyPassword(r *http.Request, plain string) error {
	attemptKey := "api-key-password:" + strconv.FormatInt(state(r).User.ID, 10)
	if a.keyPasswords.limited(attemptKey) {
		a.countSecurity(r, analytics.RecordRateLimited)
		return errKeyPasswordLimit
	}
	_, hash, err := a.store.Credentials(r.Context(), state(r).User.Username)
	if err != nil {
		return err
	}
	if !passwords.Fits(plain) || bcrypt.CompareHashAndPassword([]byte(hash), []byte(plain)) != nil {
		a.keyPasswords.allow(attemptKey)
		return errKeyPassword
	}
	return nil
}

func (a *App) createAPIKey(w http.ResponseWriter, r *http.Request) {
	name := r.PostForm.Get("name")
	err := a.checkKeyPassword(r, r.PostForm.Get("password"))
	switch {
	case errors.Is(err, errKeyPasswordLimit):
		w.Header().Set("Retry-After", "900")
		a.problems.Write(w, r, http.StatusTooManyRequests, tooManyAttemptsMessage, nil)
		return
	case errors.Is(err, errKeyPassword):
		a.apiKeysPage(w, r, http.StatusUnprocessableEntity, Page{Name: name, Error: "Enter your current password to create a key."})
		return
	case err != nil:
		a.fail(w, r, err)
		return
	}
	grant, err := Scopes.Grant(r.PostForm["scope"]...)
	if err != nil {
		a.apiKeysPage(w, r, http.StatusUnprocessableEntity, Page{Name: name, Error: "Choose at least one permission."})
		return
	}
	full, err := a.store.CreateAPIKey(r.Context(), state(r).User.ID, name, grant, time.Now())
	switch {
	case errors.Is(err, errTooManyKeys):
		a.apiKeysPage(w, r, http.StatusUnprocessableEntity, Page{Name: name, Error: tooManyKeysMessage})
		return
	case errors.Is(err, ErrInvalid):
		a.apiKeysPage(w, r, http.StatusUnprocessableEntity, Page{Name: name, Error: "Name the key in up to 80 characters, such as the device or app that uses it."})
		return
	case err != nil:
		a.fail(w, r, err)
		return
	}
	a.apiKeysPage(w, r, http.StatusCreated, Page{NewAPIKey: full})
}

func (a *App) revokeAPIKey(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		a.fail(w, r, ErrInvalid)
		return
	}
	if err := a.store.RevokeAPIKey(r.Context(), state(r).User.ID, id); err != nil {
		a.fail(w, r, err)
		return
	}
	a.redirect(w, r, "/account/api-keys")
}
