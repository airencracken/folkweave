// SPDX-License-Identifier: AGPL-3.0-or-later

package folkweave

import (
	"context"
	"database/sql"
	"errors"
	"html/template"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/airencracken/comfylib/clientip"
	"github.com/airencracken/comfylib/join"
	"github.com/airencracken/comfylib/keyfile"
	passwords "github.com/airencracken/comfylib/password"
	"golang.org/x/crypto/bcrypt"
)

// Requests to join. Folkweave stays invitation-only unless an owner turns on
// "Let people ask to join" in Settings. Then anybody can ask at /ask: that
// makes a pending account, which holds its username and can do nothing until
// an owner approves it on the People page. Invitations keep working either
// way and never wait for approval.

const (
	// askPrefix is where the request form and waiting page live.
	askPrefix = "/ask"
	// joinKeyFile signs waiting tickets. It lives in the data directory
	// beside the database and is made on first start.
	joinKeyFile = "join.key"
	// joinViaForm is how a request that came through /ask is labelled.
	joinViaForm = "form"
)

// errBadCredentials is the sign-in failure for a wrong username or password.
var errBadCredentials = errors.New("that username and password did not match")

// unusablePassword is stored for an account made without a password. It is
// never a bcrypt hash, so no password matches it.
const unusablePassword = "!"

// joinStore keeps pending accounts on the users table for comfylib's join.
type joinStore struct{ s *Store }

var _ join.Store = joinStore{}

func unixTime(seconds sql.NullInt64) time.Time {
	if !seconds.Valid {
		return time.Time{}
	}
	return time.Unix(seconds.Int64, 0).UTC()
}

// Create makes a pending account. The store's single connection serializes
// transactions, so the cap and the username check cannot race.
func (j joinStore) Create(ctx context.Context, account join.NewAccount, limit int) (join.Request, error) {
	if !account.Identity.IsZero() {
		return join.Request{}, errors.New("folkweave does not make accounts from provider sign-in")
	}
	tx, err := j.s.db.BeginTx(ctx, nil)
	if err != nil {
		return join.Request{}, err
	}
	defer func() { _ = tx.Rollback() }()
	requested := account.Requested.UTC().Truncate(time.Second)
	var waiting int
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM users WHERE join_nonce IS NOT NULL AND join_requested_at>?", requested.Add(-join.Lifetime).Unix()).Scan(&waiting); err != nil {
		return join.Request{}, err
	}
	if waiting >= limit {
		return join.Request{}, join.ErrPaused
	}
	var taken bool
	if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM users WHERE username=?)", account.Username).Scan(&taken); err != nil {
		return join.Request{}, err
	}
	if taken {
		return join.Request{}, join.ErrTaken
	}
	hash := account.PasswordHash
	if hash == "" {
		hash = unusablePassword
	}
	// A pending account's display name is its username until the member
	// changes it.
	res, err := tx.ExecContext(ctx, `INSERT INTO users(username,password_hash,name,role,created_at,join_nonce,join_requested_at,join_message,join_via)
VALUES(?,?,?,'member',?,?,?,?,?)`, account.Username, hash, account.Username, requested.UnixMilli(), account.Nonce, requested.Unix(), account.Message, account.Via)
	if err != nil {
		return join.Request{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return join.Request{}, err
	}
	if err = tx.Commit(); err != nil {
		return join.Request{}, err
	}
	return join.Request{ID: id, Username: account.Username, Message: account.Message, Via: account.Via, Requested: requested, Nonce: account.Nonce, State: join.Pending}, nil
}

const joinColumns = "id,username,join_nonce,join_requested_at,join_message,join_via,join_approved_at,join_approved_by"

func scanRequest(row scanner) (join.Request, error) {
	var r join.Request
	var nonce sql.NullString
	var requested, approved, approver sql.NullInt64
	if err := row.Scan(&r.ID, &r.Username, &nonce, &requested, &r.Message, &r.Via, &approved, &approver); err != nil {
		return join.Request{}, err
	}
	switch {
	case nonce.Valid:
		r.State, r.Nonce, r.Requested = join.Pending, nonce.String, unixTime(requested)
	case approved.Valid:
		r.State, r.Requested, r.Approved, r.Approver = join.Member, unixTime(requested), unixTime(approved), approver.Int64
	default:
		// A member who did not join by request has no record.
		return join.Request{ID: r.ID, Username: r.Username, State: join.Member}, nil
	}
	return r, nil
}

func (j joinStore) Lookup(ctx context.Context, id int64) (join.Request, error) {
	r, err := scanRequest(j.s.db.QueryRowContext(ctx, "SELECT "+joinColumns+" FROM users WHERE id=?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return join.Request{}, join.ErrNotFound
	}
	return r, err
}

func (j joinStore) List(ctx context.Context, since time.Time) ([]join.Request, error) {
	rows, err := j.s.db.QueryContext(ctx, "SELECT "+joinColumns+" FROM users WHERE join_nonce IS NOT NULL AND join_requested_at>? ORDER BY join_requested_at,id", since.Unix())
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []join.Request{}
	for rows.Next() {
		r, err := scanRequest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (j joinStore) Count(ctx context.Context, since time.Time) (int, error) {
	var n int
	err := j.s.db.QueryRowContext(ctx, "SELECT count(*) FROM users WHERE join_nonce IS NOT NULL AND join_requested_at>?", since.Unix()).Scan(&n)
	return n, err
}

// Approve makes the pending account an ordinary member. The role was set to
// member when the request was made and is never touched here.
func (j joinStore) Approve(ctx context.Context, key join.Key, approver int64, at, since time.Time) (bool, error) {
	res, err := j.s.db.ExecContext(ctx, "UPDATE users SET join_nonce=NULL,join_approved_by=?,join_approved_at=? WHERE id=? AND join_nonce=? AND join_requested_at>?",
		approver, at.Unix(), key.ID, key.Nonce, since.Unix())
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func (j joinStore) Remove(ctx context.Context, key join.Key) (bool, error) {
	res, err := j.s.db.ExecContext(ctx, "DELETE FROM users WHERE id=? AND join_nonce=?", key.ID, key.Nonce)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func (j joinStore) Expire(ctx context.Context, before time.Time) (int, error) {
	res, err := j.s.db.ExecContext(ctx, "DELETE FROM users WHERE join_nonce IS NOT NULL AND join_requested_at<=?", before.Unix())
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

// SignupMode is invite-only unless an owner lets people ask to join.
func (s *Store) SignupMode(ctx context.Context) (join.Mode, error) {
	var ask bool
	err := s.db.QueryRowContext(ctx, "SELECT ask_to_join FROM settings WHERE id=1").Scan(&ask)
	if errors.Is(err, sql.ErrNoRows) {
		return join.ModeInviteOnly, nil
	}
	if err != nil {
		return "", err
	}
	if ask {
		return join.ModeRequests, nil
	}
	return join.ModeInviteOnly, nil
}

// JoinLimits returns the owner's limits on requests to join.
func (s *Store) JoinLimits(ctx context.Context) (join.Limits, error) {
	var l join.Limits
	err := s.db.QueryRowContext(ctx, "SELECT join_waiting_limit,join_hourly_limit FROM settings WHERE id=1").Scan(&l.Waiting, &l.PerHour)
	if errors.Is(err, sql.ErrNoRows) {
		return join.DefaultLimits(), nil
	}
	return l, err
}

// SetAskToJoin turns requests to join on or off. Only an owner may.
func (s *Store) SetAskToJoin(ctx context.Context, actor int64, ask bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err = requireUser(ctx, tx, actor, true); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE settings SET ask_to_join=? WHERE id=1", ask); err != nil {
		return err
	}
	return tx.Commit()
}

// SetJoinLimits stores the owner's limits on requests to join.
func (s *Store) SetJoinLimits(ctx context.Context, actor int64, l join.Limits) error {
	if !l.Valid() {
		return ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err = requireUser(ctx, tx, actor, true); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE settings SET join_waiting_limit=?,join_hourly_limit=? WHERE id=1", l.Waiting, l.PerHour); err != nil {
		return err
	}
	return tx.Commit()
}

// joinRecords returns how each member who joined by request came in, with
// the approving owner's display name, by member id.
func (s *Store) joinRecords(ctx context.Context) (map[int64]join.Record, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT u.id,u.username,u.join_nonce,u.join_requested_at,u.join_message,u.join_via,u.join_approved_at,u.join_approved_by,coalesce(a.name,'')
FROM users u LEFT JOIN users a ON a.id=u.join_approved_by WHERE u.join_nonce IS NULL AND u.join_approved_at IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[int64]join.Record{}
	for rows.Next() {
		var r join.Request
		var nonce sql.NullString
		var requested, approved, approver sql.NullInt64
		var name string
		if err = rows.Scan(&r.ID, &r.Username, &nonce, &requested, &r.Message, &r.Via, &approved, &approver, &name); err != nil {
			return nil, err
		}
		r.State, r.Requested, r.Approved, r.Approver = join.Member, unixTime(requested), unixTime(approved), approver.Int64
		out[r.ID] = join.Record{Request: r, Approver: name}
	}
	return out, rows.Err()
}

// authenticate is sign-in's username and password check. It returns
// join.ErrPending, with the account, for an account waiting for approval
// whose password matched, and errBadCredentials for anything else that
// fails. dummy is compared against when no account matches, so a missing
// username takes as long as a wrong password.
func authenticate(ctx context.Context, s *Store, dummy []byte, username, password string) (User, string, error) {
	u, hash, err := s.Credentials(ctx, username)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return User{}, "", err
	}
	if err != nil {
		hash = string(dummy)
	}
	match := bcrypt.CompareHashAndPassword([]byte(hash), []byte(password))
	if err != nil || match != nil || !passwords.Fits(password) || u.Disabled {
		return User{}, "", errBadCredentials
	}
	if u.Pending {
		return u, "", join.ErrPending
	}
	return u, hash, nil
}

// formMessage is an error whose text a form shows as it is.
type formMessage string

func (m formMessage) Error() string { return string(m) }

// validUsername is Folkweave's username rule, as registration applies it.
func validUsername(username string) error {
	if !usernamePattern.MatchString(username) {
		return formMessage("Use 3–32 lowercase letters, numbers or underscores; start with a letter.")
	}
	return nil
}

// setupJoin makes the request pages. Their ticket key lives beside the
// database.
func (a *App) setupJoin() error {
	secret, err := keyfile.LoadOrCreate(filepath.Join(filepath.Dir(a.store.Path), joinKeyFile), 32, keyfile.Hex)
	if err != nil {
		return err
	}
	a.requests, err = join.New(join.Config{
		Store:    joinStore{a.store},
		Mode:     a.store.SignupMode,
		Hash:     HashPassword,
		Username: validUsername,
		Secret:   secret,
		Limits:   a.store.JoinLimits,
		Taken:    sentence(ErrUsername.Error()),
		Now:      func() time.Time { return a.now() },
	})
	if err != nil {
		return err
	}
	a.joinPages, err = a.requests.Pages(join.PagesConfig{
		Prefix: askPrefix, SignIn: "/login", Cookie: "folkweave", Secure: a.base.Scheme == "https",
		RateKey:      func(r *http.Request) string { return clientip.NetworkKey(a.resolver.Client(r)) },
		UsernameHint: "3–32 lowercase letters, numbers or underscores. Start with a letter.",
		Layout: func(w http.ResponseWriter, r *http.Request, status int, title string, content template.HTML) {
			a.render(w, r, status, Page{View: "join-request", Title: title, JoinContent: content})
		},
	})
	return err
}

// now is the clock requests to join use.
func (a *App) now() time.Time {
	if a.clock != nil {
		return a.clock()
	}
	return time.Now()
}

// askPath reports whether a request is for the request pages, which check
// their own CSRF token because a requester has no session.
func askPath(path string) bool {
	return path == askPrefix || strings.HasPrefix(path, askPrefix+"/")
}

// askToJoin reports whether the request form is open.
func (a *App) askToJoin(r *http.Request) bool {
	if a.requests == nil {
		return false
	}
	open, err := a.requests.Open(r.Context())
	if err != nil {
		slog.Warn("read the sign-up mode", "error", err)
	}
	return open
}

// joinBadge is the count of waiting requests beside an owner's Admin link.
func (a *App) joinBadge(r *http.Request) template.HTML {
	if a.requests == nil {
		return ""
	}
	n, err := a.requests.Count(r.Context())
	if err != nil {
		slog.Warn("count requests to join", "error", err)
		return ""
	}
	return join.Badge(n)
}

// joinNotices are what the People page says after an owner's decision.
var joinNotices = map[string]string{
	"approved": "Approved. They can sign in now.",
	"declined": "Declined. The request was deleted.",
	"gone":     "That request is no longer waiting.",
}

// joinQueue renders the owners' queue on the People page, first deleting
// requests nobody answered in time.
func (a *App) joinQueue(r *http.Request) (template.HTML, error) {
	if _, err := a.requests.Expire(r.Context()); err != nil {
		return "", err
	}
	list, err := a.requests.List(r.Context())
	if err != nil {
		return "", err
	}
	if len(list) == 0 && !a.askToJoin(r) {
		return "", nil
	}
	paused, err := a.requests.Paused(r.Context())
	if err != nil {
		return "", err
	}
	return join.Queue{Requests: list, Action: "/people/requests", CSRFField: "csrf", CSRF: state(r).CSRF,
		Now: a.now(), Notice: joinNotices[r.URL.Query().Get("request")], Paused: paused, Labels: map[string]string{joinViaForm: "Ask to join page"}}.HTML(), nil
}

// decideRequest applies an owner's Approve or Decline from the queue.
func (a *App) decideRequest(w http.ResponseWriter, r *http.Request) {
	d, err := join.ParseDecision(r.PostForm)
	if err != nil {
		a.fail(w, r, ErrInvalid)
		return
	}
	err = a.requests.Decide(r.Context(), d, state(r).User.ID)
	notice := "approved"
	if d.Action == join.Decline {
		notice = "declined"
	}
	switch {
	case errors.Is(err, join.ErrNotFound):
		notice = "gone"
	case err != nil:
		a.fail(w, r, err)
		return
	}
	a.redirect(w, r, "/people?request="+notice)
}

// configureJoin saves the owner's "Let people ask to join" choice.
func (a *App) configureJoin(w http.ResponseWriter, r *http.Request) {
	value := r.PostForm.Get("ask_to_join")
	if value != "" && value != "1" {
		a.fail(w, r, ErrInvalid)
		return
	}
	if err := a.store.SetAskToJoin(r.Context(), state(r).User.ID, value == "1"); err != nil {
		a.fail(w, r, err)
		return
	}
	a.redirect(w, r, "/settings")
}

// configureJoinLimits saves the owner's limits on requests to join.
func (a *App) configureJoinLimits(w http.ResponseWriter, r *http.Request) {
	limits, err := join.ParseLimitsForm(r.PostForm)
	if err == nil {
		err = a.store.SetJoinLimits(r.Context(), state(r).User.ID, limits)
	}
	if errors.Is(err, join.ErrLimits) {
		a.renderSettings(w, r, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if err != nil {
		a.fail(w, r, err)
		return
	}
	a.redirect(w, r, "/settings")
}

// joinSettings renders the limits form for the Settings page.
func (a *App) joinSettings(r *http.Request, problem string) (bool, template.HTML, error) {
	limits, err := a.store.JoinLimits(r.Context())
	if err != nil {
		return false, "", err
	}
	mode, err := a.store.SignupMode(r.Context())
	if err != nil {
		return false, "", err
	}
	return mode == join.ModeRequests, join.LimitsForm{Action: "/settings/join/limits", CSRFField: "csrf", CSRF: state(r).CSRF, Limits: limits, Error: problem}.HTML(), nil
}
