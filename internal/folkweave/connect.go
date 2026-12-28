// SPDX-License-Identifier: AGPL-3.0-or-later

package folkweave

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/airencracken/comfylib/connect"
	"github.com/airencracken/comfylib/token"
	"github.com/airencracken/comfylib/ui"
)

// setupConnect lets a member connect Overlook with one approval instead of a
// copied key. The approval follows the API keys page's rules.
func (a *App) setupConnect() error {
	provider, err := connect.NewProvider(connect.Config{
		App:    "folkweave",
		Scopes: Scopes.Scopes(),
		Member: func(r *http.Request) (connect.Member, bool) {
			u := state(r).User
			if u == nil {
				return connect.Member{}, false
			}
			return connect.Member{ID: u.ID, Name: u.Username}, true
		},
		CSRF: func(r *http.Request) (string, string) { return "csrf", state(r).CSRF },
		CheckCSRF: func(r *http.Request) bool {
			return len(r.PostForm["csrf"]) == 1 && token.Equal(r.PostForm.Get("csrf"), state(r).CSRF)
		},
		Prompt:    a.connectPrompt,
		Confirm:   a.confirmConnect,
		Mint:      a.store.connectKey,
		Stamp:     a.store.keyStamp,
		End:       a.store.EndAPIKey,
		SignIn:    "/login",
		Cookie:    "folkweave",
		Secure:    func(*http.Request) bool { return a.base.Scheme == "https" },
		PlainHTTP: a.config.PlainHTTP,
		Page: connect.Page{
			Stylesheets: []string{"/static/comfyware/components.css", "/static/app.css", "/static/comfyware/palettes.css"},
			Palette: func(r *http.Request) ui.Palette {
				settings, _ := a.store.Settings(r.Context()) // without settings, the default palette
				return ui.SiteDefault(settings.Palette, defaultPalette)
			},
		},
	})
	a.connect = provider
	return err
}

func (a *App) connectPrompt(r *http.Request, m connect.Member) (connect.Prompt, error) {
	held, err := a.store.CountAPIKeys(r.Context(), m.ID)
	if err != nil {
		return connect.Prompt{}, err
	}
	prompt := connect.Prompt{Password: true}
	if held >= maxAPIKeys {
		prompt.Blocked, prompt.LinkURL, prompt.LinkLabel = tooManyKeysMessage, "/account/api-keys", "Manage API keys"
	}
	return prompt, nil
}

func (a *App) confirmConnect(r *http.Request, _ connect.Member, password string) error {
	err := a.checkKeyPassword(r, password)
	switch {
	case errors.Is(err, errKeyPasswordLimit):
		return connect.Problem(tooManyAttemptsMessage)
	case errors.Is(err, errKeyPassword):
		return connect.Problem("Enter your current password to connect.")
	}
	return err
}

// connectKey makes the read-only key for an approved connection.
// CreateAPIKey refuses an account suspended since the approval.
func (s *Store) connectKey(ctx context.Context, member int64, label string) (string, string, error) {
	const unavailable = connect.Problem("This account can no longer sign in.")
	u, err := s.User(ctx, member)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", unavailable
	}
	if err != nil {
		return "", "", err
	}
	grant, err := Scopes.Grant("read")
	if err != nil {
		return "", "", err
	}
	key, err := s.CreateAPIKey(ctx, member, label, grant, time.Now())
	switch {
	case errors.Is(err, ErrForbidden):
		return "", "", unavailable
	case errors.Is(err, errTooManyKeys):
		return "", "", connect.Problem(tooManyKeysMessage)
	}
	return u.Username, key, err
}

// keyStamp changes whenever a member's keys are revoked together: when their
// password is reset, here or from the command line, or a member is suspended.
func (s *Store) keyStamp(ctx context.Context, member int64) (string, error) {
	var hash string
	err := s.db.QueryRowContext(ctx, "SELECT password_hash FROM users WHERE id=?", member).Scan(&hash)
	return token.Hash(hash + " " + strconv.FormatInt(s.suspensions.Load(), 10)), err
}

// EndAPIKey deletes the key presented, matching its whole digest and not
// only its prefix. A key that does not exist is already ended.
func (s *Store) EndAPIKey(ctx context.Context, presented string) error {
	prefix, ok := token.SplitPrefixed(apiKeyScheme, presented)
	if !ok {
		return nil
	}
	_, err := s.db.ExecContext(ctx, "DELETE FROM api_keys WHERE prefix=? AND hash=?", prefix, token.Hash(presented))
	return err
}
