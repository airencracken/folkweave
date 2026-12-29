package folkweave

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/airencracken/comfylib/admin"
	"github.com/airencracken/comfylib/analytics"
	"github.com/airencracken/comfylib/apiscope"
	"github.com/airencracken/comfylib/displaytime"
	"github.com/airencracken/comfylib/invitation"
	"github.com/airencracken/comfylib/join"
	"github.com/airencracken/comfylib/problem"
	"github.com/airencracken/comfylib/ratelimit"
	"github.com/airencracken/comfylib/suite"
	"github.com/airencracken/comfylib/twofactor"
	"html/template"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/airencracken/comfylib/autobackup"
	"github.com/airencracken/comfylib/clientip"
	"github.com/airencracken/comfylib/connect"
	"github.com/airencracken/comfylib/token"
	"github.com/airencracken/comfylib/ui"
	"golang.org/x/crypto/bcrypt"
)

//go:embed templates/*.html static/*.css static/app.js static/*.svg static/loom.webp static/favicon-32.png static/*.min.js static/*.LICENSE static/vendor.json
var assets embed.FS

type Config struct {
	Version        string
	BaseURL        string
	TrustedProxies string
	// PlainHTTP is FOLKWEAVE_HOME_HTTP: whether Overlook may connect without
	// HTTPS on the home network.
	PlainHTTP connect.PlainHTTP
}
type App struct {
	factor    *twofactor.HTTP
	readOnly  bool
	store     *Store
	config    Config
	base      *url.URL
	handler   http.Handler
	templates *displaytime.Templates
	dummyHash []byte
	resolver  clientip.Resolver
	limiter   rateLimiter
	// keyPasswords counts wrong current passwords when making API keys.
	keyPasswords     rateLimiter
	uploads, exports chan struct{}
	monitor          *analytics.Monitor
	problems         problem.Writer
	Backups          *autobackup.Runner
	// albums is the configured Imvault, for album link cards; nil without one.
	albums *albumSource
	// background fetches album cards and makes clip posters off the
	// request path.
	background *backgroundWork
	// api serves /api/v1/, each route behind the scope it declares.
	api *apiscope.Router
	// posters makes a clip's poster from its first frame; nil without ffmpeg.
	posters posterMaker
	// requests and joinPages take requests to join; nil in the read-only
	// demo.
	requests  *join.Requests
	joinPages *join.Pages
	// connect lets Overlook ask for a read-only key; nil in the read-only
	// demo.
	connect *connect.Provider
	// clock, when set, replaces time.Now for requests to join.
	clock func() time.Time
}
type requestState struct {
	User *User
	CSRF string
	// Key is set when the request was made with an API key rather than a
	// browser session.
	Key bool
}

func (s requestState) viewerID() int64 {
	if s.User == nil {
		return 0
	}
	return s.User.ID
}

type contextKey struct{}

func state(r *http.Request) requestState {
	v, _ := r.Context().Value(contextKey{}).(requestState)
	return v
}

type Page struct {
	APIKeys                                                                   []APIKey
	APIScopes                                                                 []apiscope.Scope
	NewAPIKey                                                                 string
	Pins                                                                      []pinnedPost
	PostPinned                                                                bool
	FactorEnabled                                                             bool
	FactorContent                                                             template.HTML
	TimezoneControl                                                           displaytime.Preference
	TimezoneInput                                                             *string
	TimezoneError, TimezoneNotice                                             string
	Overview                                                                  admin.View
	View, Title, Error, Body, Username, Name, Bio, Invite, Submission, Notice string
	Settings                                                                  Settings
	User                                                                      *User
	CSRF                                                                      string
	Feed                                                                      PostPage
	Anniversary                                                               string
	CatchUp                                                                   catchUpPage
	Inbox                                                                     replyInboxPage
	FollowingDiscussion                                                       bool
	Post                                                                      Post
	PollDraft                                                                 pollDraft
	ReadingList                                                               string
	ReadingBack                                                               readingBack
	Photo                                                                     photoView
	Search                                                                    searchPage
	People                                                                    []User
	Invitations                                                               []Invitation
	InviteBrowse                                                              invitation.Browse
	OlderInvites                                                              string
	Saved                                                                     bool
	ReadOnly                                                                  bool
	OOB                                                                       bool
	Author                                                                    int64
	InviteURL                                                                 string
	Backup                                                                    autobackup.Status
	SitePalette                                                               ui.Palette
	PaletteAttrs                                                              template.HTMLAttr
	// JoinContent is a request page's content, JoinBadge the count of
	// waiting requests beside an owner's Admin link, JoinQueue the owners'
	// queue on People, JoinRecords how members who asked to join came in,
	// and JoinLimits the owner's limits form.
	JoinContent, JoinBadge, JoinQueue, JoinLimits template.HTML
	JoinRecords                                   map[int64]template.HTML
	// AskToJoin is set when the request form is open.
	AskToJoin bool
}

// Palettes lists the shared palettes for the owner's site colors setting.
func (Page) Palettes() []ui.Palette { return ui.Palettes() }

// defaultPalette is Folkweave's site palette until an owner picks another.
const defaultPalette = ui.Sage

func NewApp(store *Store, c Config) (*App, error) {
	return newApp(store, c, false)
}

func newApp(store *Store, c Config, readOnly bool) (*App, error) {
	suiteFuncs, suiteErr := suite.TemplateFuncs("FOLKWEAVE_")
	if suiteErr != nil {
		return nil, suiteErr
	}
	u, err := url.Parse(c.BaseURL)
	if err != nil || u == nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return nil, errors.New("base URL must be a complete HTTP or HTTPS origin")
	}
	u.Path = ""
	trusted, err := clientip.ParseTrusted(c.TrustedProxies, "FOLKWEAVE_TRUSTED_PROXIES")
	if err != nil {
		return nil, err
	}
	dummy, err := bcrypt.GenerateFromPassword([]byte("unused-account-password"), bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}
	functions := template.FuncMap{"eventInputTime": eventInputTime, "themePicker": ui.ThemePicker, "photoLimit": func() string { return ui.Size(MaxPhotoBytes) }, "clipLimit": func() string { return ui.Size(MaxClipBytes) }, "clipPostLimit": func() string { return ui.Size(MaxPostClipBytes) }, "clipCount": func() int { return MaxClips }, "clipBytes": func() int64 { return MaxClipBytes }, "photoBytes": func() int64 { return MaxPhotoBytes }, "photoCount": func() int { return MaxPhotos }, "photoNumber": func(index int) int { return index + 1 }, "timezonePreference": displaytime.RenderPreference, "adminSummary": admin.Render, "backupNotice": admin.BackupNotice, "backupDetails": admin.BackupDetails, "linkify": linkify, "canEdit": func(u *User, p Post) bool { return u != nil && u.ID == p.Author.ID && p.Repost == nil }, "canDelete": func(u *User, id int64) bool { return u != nil && (u.Owner() || u.ID == id) }}
	functions["photoGallery"] = func(id int64, photos []Photo) photoGallery { return photoGallery{PostID: id, Photos: photos} }
	functions["photoViewURL"] = photoViewURL
	functions["readingLink"] = readingLink
	functions["listPostLink"] = listPostLink
	functions["postContext"] = func(root Page, post Post) Page { root.Post = post; return root }
	functions["canClosePoll"] = canClosePoll
	t, err := template.New("pages").Funcs(suiteFuncs).Funcs(functions).Funcs(displaytime.New("UTC").Funcs()).ParseFS(assets, "templates/*.html")
	if err != nil {
		return nil, err
	}
	bound, err := displaytime.NewTemplates(t, nil)
	if err != nil {
		return nil, err
	}
	var albums *albumSource
	if !readOnly {
		if albums, err = imvaultSource(os.Getenv("FOLKWEAVE_APPS")); err != nil {
			return nil, err
		}
	}
	a := &App{albums: albums, background: newBackgroundWork(albumFetchWorkers, albumFetchQueue), posters: ffmpegPoster(), readOnly: readOnly, store: store, config: c, base: u, templates: bound, dummyHash: dummy, resolver: clientip.Resolver{Trusted: trusted}, uploads: make(chan struct{}, 2), exports: make(chan struct{}, 1), monitor: analytics.NewMonitor(store.db)}
	a.problems = problem.Writer{Layout: func(w http.ResponseWriter, r *http.Request, page problem.Page) error {
		return a.renderTo(w, r, page.Status, Page{View: "error-page", Title: page.Title, Error: page.Message})
	}}
	mux := http.NewServeMux()
	static, _ := fs.Sub(assets, "static")
	mux.Handle("GET /static/", http.StripPrefix("/static/", ui.Static(static)))
	mux.Handle("GET /static/comfyware/", http.StripPrefix("/static/comfyware/", ui.Static(ui.Assets())))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprintln(w, "ok")
	})
	if readOnly {
		mux.HandleFunc("GET /{$}", a.timeline)
		mux.HandleFunc("GET /search", a.search)
		mux.HandleFunc("GET /posts/{id}", a.post)
		mux.HandleFunc("GET /posts/{id}/event.ics", a.downloadEvent)
		mux.HandleFunc("GET /posts/{id}/poll", a.pollResults)
		mux.HandleFunc("GET /posts/{id}/photos/{photo}", a.viewPhoto)
		mux.HandleFunc("GET /photos/{id}", a.photo)
		mux.HandleFunc("GET /clips/{id}", a.clip)
		mux.HandleFunc("GET /clips/{id}/poster", a.clipPoster)
		mux.HandleFunc("GET /people", a.people)
		mux.HandleFunc("GET /people/{id}", a.person)
		a.handler = a.middleware(mux)
		return a, nil
	}
	a.api = a.newAPIRouter()
	if err = a.setupJoin(); err != nil {
		return nil, err
	}
	mux.Handle(askPrefix, a.joinPages)
	mux.Handle(askPrefix+"/", a.joinPages)
	if err = a.setupConnect(); err != nil {
		return nil, err
	}
	mux.Handle(connect.Path, a.connect)
	mux.Handle(connect.Path+"/", a.connect)
	mux.HandleFunc("GET /login", a.loginForm)
	mux.HandleFunc("POST /login", a.login)
	mux.HandleFunc("GET /join", a.joinForm)
	mux.HandleFunc("POST /join", a.join)
	mux.HandleFunc("POST /logout", a.private(a.logout))
	mux.HandleFunc("GET /{$}", a.private(a.timeline))
	mux.HandleFunc("GET /saved", a.private(a.timeline))
	mux.HandleFunc("GET /on-this-day", a.private(a.onThisDay))
	mux.HandleFunc("GET /catch-up", a.private(a.catchUp))
	mux.HandleFunc("POST /catch-up", a.private(a.markReadingProgress))
	mux.HandleFunc("GET /replies", a.private(a.replyInbox))
	mux.HandleFunc("POST /replies/seen", a.private(a.markReadingProgress))
	mux.HandleFunc("GET /search", a.private(a.search))
	mux.HandleFunc("GET /updates", a.private(a.updates))
	mux.HandleFunc("POST /posts", a.private(a.createPost))
	mux.HandleFunc("GET /posts/{id}", a.private(a.post))
	mux.HandleFunc("GET /posts/{id}/event.ics", a.private(a.downloadEvent))
	mux.HandleFunc("POST /posts/{id}/rsvp", a.private(a.eventResponse))
	mux.HandleFunc("GET /posts/{id}/poll", a.private(a.pollResults))
	mux.HandleFunc("POST /posts/{id}/vote", a.private(a.vote))
	mux.HandleFunc("POST /posts/{id}/poll/close", a.private(a.closePollEarly))
	mux.HandleFunc("GET /posts/{id}/edit", a.private(a.editForm))
	mux.HandleFunc("POST /posts/{id}/edit", a.private(a.editPost))
	mux.HandleFunc("POST /posts/{id}/delete", a.private(a.deletePost))
	mux.HandleFunc("POST /posts/{id}/save", a.private(a.savePost))
	mux.HandleFunc("POST /posts/{id}/pin", a.owner(a.pinPost))
	mux.HandleFunc("POST /posts/{id}/replies", a.private(a.reply))
	mux.HandleFunc("POST /posts/{id}/follow", a.private(a.followDiscussion))
	mux.HandleFunc("POST /posts/{id}/repost", a.private(a.repost(false)))
	mux.HandleFunc("POST /replies/{id}/repost", a.private(a.repost(true)))
	mux.HandleFunc("POST /replies/{id}/delete", a.private(a.deleteReply))
	mux.HandleFunc("GET /posts/{id}/photos/{photo}", a.private(a.viewPhoto))
	mux.HandleFunc("GET /share", a.share)
	mux.HandleFunc("GET /photos/{id}", a.private(a.keyed("read", a.photo)))
	mux.HandleFunc("GET /clips/{id}", a.private(a.keyed("read", a.clip)))
	mux.HandleFunc("GET /clips/{id}/poster", a.private(a.keyed("read", a.clipPoster)))
	mux.HandleFunc("GET /posts/{id}/album/{tile}", a.private(a.albumTile))
	mux.HandleFunc("GET /people", a.private(a.people))
	mux.HandleFunc("GET /people/{id}", a.private(a.person))
	mux.HandleFunc("POST /people/{id}/status", a.owner(a.memberStatus))
	mux.HandleFunc("POST /people/requests", a.owner(a.decideRequest))
	mux.HandleFunc("GET /account", a.private(a.account))
	mux.HandleFunc("POST /account", a.private(a.profile))
	mux.HandleFunc("POST /account/timezone", a.private(a.saveTimezone))
	mux.HandleFunc("GET /account/export", a.private(a.exportAccount))
	mux.HandleFunc("GET /invitations", a.owner(a.invitations))
	mux.HandleFunc("POST /invitations", a.owner(a.invite))
	mux.HandleFunc("POST /invitations/{id}/revoke", a.owner(a.revokeInvite))
	mux.HandleFunc("GET /admin/metrics", a.owner(a.metrics))
	mux.HandleFunc("GET /settings", a.owner(a.settings))
	mux.HandleFunc("POST /settings", a.owner(a.configure))
	mux.HandleFunc("POST /settings/join", a.owner(a.configureJoin))
	mux.HandleFunc("POST /settings/join/limits", a.owner(a.configureJoinLimits))
	mux.HandleFunc("GET /account/api-keys", a.private(a.apiKeys))
	mux.HandleFunc("POST /account/api-keys", a.private(a.createAPIKey))
	mux.HandleFunc("POST /account/api-keys/{id}/revoke", a.private(a.revokeAPIKey))
	mux.Handle("/api/v1/", a.api)
	if err = a.registerTwoFactor(mux); err != nil {
		return nil, err
	}
	if err = a.registerSharedSignIn(mux); err != nil {
		return nil, err
	}
	a.handler = http.NewCrossOriginProtection().Handler(a.middleware(analytics.Maintenance(store.db, a.monitor.Middleware(mux))))
	return a, nil
}
func (a *App) ServeHTTP(w http.ResponseWriter, r *http.Request) { a.handler.ServeHTTP(w, r) }

// Flush writes request counts still held in memory. Call it on shutdown.
func (a *App) Flush(ctx context.Context) error { return a.monitor.Flush(ctx) }

// Shutdown stops background work, letting album cards already being fetched
// finish until ctx ends, then writes request counts. Call it once the server
// has stopped taking requests and before closing the store.
func (a *App) Shutdown(ctx context.Context) error {
	stopped := a.background.stop(ctx)
	return errors.Join(stopped, a.monitor.Flush(ctx))
}

// countSecurity records a security event for the owner dashboard. A failure
// to count is logged and never blocks the request.
func (a *App) countSecurity(r *http.Request, record func(context.Context, analytics.Executor, time.Time) error) {
	if err := record(r.Context(), a.store.db, time.Now()); err != nil {
		slog.Warn("count security event", "error", err)
	}
}
func (a *App) cookieName(name string) string {
	if a.base.Scheme == "https" {
		return "__Host-folkweave_" + name
	}
	return "folkweave_" + name
}
func (a *App) cookie(w http.ResponseWriter, name, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: a.cookieName(name), Value: value, Path: "/", MaxAge: maxAge, HttpOnly: true, Secure: a.base.Scheme == "https", SameSite: http.SameSiteLaxMode})
}

func (a *App) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' blob:; media-src 'self'; connect-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		// Forms need their origin: no-referrer hides it, and over plain HTTP the
		// cross-origin check then has nothing to go by. Other sites still learn nothing.
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Robots-Tag", "noindex, nofollow")
		if r.URL.Path == "/healthz" || strings.HasPrefix(r.URL.Path, "/static/") {
			next.ServeHTTP(w, r)
			return
		}
		if !strings.EqualFold(r.Host, a.base.Host) {
			http.Error(w, "Unknown host", 400)
			return
		}
		if a.readOnly {
			next.ServeHTTP(w, r)
			return
		}
		st := requestState{}
		basis := ""
		var grant apiscope.Grant
		keyed := keyPath(r) && apiBearer.Presented(r)
		if keyed {
			// A request that offers a key is judged by the key alone, even
			// when it also carries a session cookie.
			if presented, err := apiBearer.Token(r); err == nil {
				u, held, err := a.store.KeyUser(r.Context(), presented, time.Now())
				if err == nil {
					u.Timezone, err = a.store.Timezone(r.Context(), u.ID)
				}
				switch {
				case err == nil:
					st.User, st.Key, grant = &u, true, held
				case !errors.Is(err, sql.ErrNoRows):
					a.fail(w, r, err)
					return
				}
			}
		} else if c, err := r.Cookie(a.cookieName("session")); err == nil && validToken(c.Value) {
			u, err := a.store.Session(r.Context(), token.Hash(c.Value))
			if err == nil {
				u.Timezone, err = a.store.Timezone(r.Context(), u.ID)
				if err != nil {
					a.fail(w, r, err)
					return
				}
				st.User = &u
				basis = c.Value
			} else if !errors.Is(err, sql.ErrNoRows) {
				a.fail(w, r, err)
				return
			}
		}
		if basis == "" {
			if c, err := r.Cookie(a.cookieName("form")); err == nil && validToken(c.Value) {
				basis = c.Value
			} else {
				basis, _ = token.New()
				a.cookie(w, "form", basis, 86400)
			}
		}
		st.CSRF = token.SessionCSRF(basis, "folkweave-csrf-v1")
		ctx := context.WithValue(r.Context(), contextKey{}, st)
		if st.User != nil && !st.Key {
			// A signed-in browser may read everything a key could.
			grant = Scopes.All()
		}
		if grant.Valid() {
			ctx = apiscope.WithGrant(ctx, grant)
		}
		r = r.WithContext(ctx)
		// The connect routes read and check their own submissions: a server
		// calls some of them, with no session or form.
		if r.Method == "POST" && !a.connect.Handles(r) {
			limit := int64(256 << 10)
			if askPath(r.URL.Path) {
				// The request pages take at most join's own 16 KiB.
				limit = 16 << 10
			}
			multipart := strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data")
			if multipart && r.URL.Path == "/posts" && st.User != nil {
				limit = MaxPhotos*MaxPhotoBytes + MaxPostClipBytes + (1 << 20)
				select {
				case a.uploads <- struct{}{}:
					defer func() { <-a.uploads }()
				case <-r.Context().Done():
					return
				}
			}
			r.Body = http.MaxBytesReader(w, r.Body, limit)
			var err error
			if multipart {
				err = r.ParseMultipartForm(1 << 20)
				if r.MultipartForm != nil {
					defer r.MultipartForm.RemoveAll()
				}
			} else {
				err = r.ParseForm()
			}
			if err != nil {
				a.formError(w, r, 413, "That submission is too large or could not be read.")
				return
			}
			// The request pages check their own token: a requester has no
			// session, and a pending account carries only its ticket.
			if !askPath(r.URL.Path) && (len(r.PostForm["csrf"]) != 1 || !token.Equal(r.PostForm.Get("csrf"), st.CSRF)) {
				a.formError(w, r, 403, "This form has expired. Reload the page and try again.")
				return
			}
			for key, values := range r.PostForm {
				// Photo and clip descriptions, poll answers and key permissions are the only lists.
				if key != "photo_alt" && key != "clip_alt" && key != "choice" && key != "scope" && len(values) != 1 {
					slog.Warn("rejected form with a repeated field", "path", r.URL.Path, "field", logValue(key))
					a.formError(w, r, 400, malformedSubmission)
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}
func (a *App) private(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if state(r).User == nil {
			if strings.HasPrefix(r.URL.Path, "/api/") {
				a.problems.Write(w, r, http.StatusUnauthorized, "Sign in first.", nil)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/photos/") || strings.HasPrefix(r.URL.Path, "/clips/") {
				http.NotFound(w, r)
				return
			}
			// An account waiting for approval sees its waiting page.
			if a.joinPages != nil && a.joinPages.RedirectPending(w, r) {
				return
			}
			a.redirect(w, r, "/login")
			return
		}
		next(w, r)
	}
}
func (a *App) owner(next http.HandlerFunc) http.HandlerFunc {
	return a.private(func(w http.ResponseWriter, r *http.Request) {
		if !state(r).User.Owner() {
			a.fail(w, r, ErrForbidden)
			return
		}
		next(w, r)
	})
}
func (a *App) redirect(w http.ResponseWriter, r *http.Request, target string) {
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("HX-Redirect", target)
		w.WriteHeader(200)
		return
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}
func (a *App) page(r *http.Request, p Page) Page {
	p.FactorEnabled = a.factor.Enabled()
	if state(r).User != nil && state(r).User.Owner() && (p.View == "settings" || p.View == "metrics") {
		p.Overview = admin.WithOperations(p.Overview, a.config.Version, a.Backups.Status(), "FOLKWEAVE_")
	}
	if p.View == "timeline" && !p.Saved && state(r).User != nil && state(r).User.Owner() {
		p.Backup = a.Backups.Status()
	}
	p.User = state(r).User
	p.ReadOnly = a.readOnly
	if p.User != nil && p.User.Owner() {
		p.JoinBadge = a.joinBadge(r)
	}
	if p.View == "login" || p.View == "join" {
		p.AskToJoin = a.askToJoin(r)
	}
	switch p.View {
	case "timeline", "person", "catch-up", "reply-inbox", "search", "on-this-day":
		if list, ok := readingList(r.URL.RequestURI()); ok {
			p.ReadingList = list.URL
		} else if p.View == "timeline" {
			p.ReadingList = "/" // Composer responses can also contain timeline cards.
		}
	case "post", "":
		p.ReadingBack = postReturn(r.URL.Query())
	}
	p.Overview.Timezone = preferredTimezone(r)
	p.TimezoneControl = timezoneControl(r, p.TimezoneInput, p.TimezoneError, p.TimezoneNotice)
	p.CSRF = state(r).CSRF
	if p.Settings.Title == "" {
		p.Settings, _ = a.store.Settings(r.Context())
	}
	p.SitePalette = ui.SiteDefault(p.Settings.Palette, defaultPalette)
	p.PaletteAttrs = ui.PaletteAttrs(p.SitePalette)
	if !a.readOnly && p.Submission == "" {
		p.Submission, _ = token.New()
	}
	return p
}
func (a *App) render(w http.ResponseWriter, r *http.Request, status int, p Page) {
	if err := a.renderTo(w, r, status, p); err != nil {
		slog.Error("render page", "error", err)
	}
}
func (a *App) renderTo(w http.ResponseWriter, r *http.Request, status int, p Page) error {
	p = a.page(r, p)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	return a.templates.ExecuteTemplate(w, preferredTimezone(r), "layout", p)
}
func (a *App) partial(w http.ResponseWriter, r *http.Request, status int, name string, p Page) {
	p = a.page(r, p)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := a.templates.ExecuteTemplate(w, preferredTimezone(r), name, p); err != nil {
		slog.Error("render fragment", "error", err)
	}
}
func (a *App) formError(w http.ResponseWriter, r *http.Request, status int, message string) {
	if r.Header.Get("HX-Request") == "true" {
		target := "#composer-error"
		if strings.Contains(r.URL.Path, "/replies") {
			target = "#reply-error"
		}
		w.Header().Set("HX-Retarget", target)
		w.Header().Set("HX-Reswap", "innerHTML")
		a.partial(w, r, status, "error", Page{Error: message})
		return
	}
	a.problems.Write(w, r, status, message, nil)
}
func (a *App) fail(w http.ResponseWriter, r *http.Request, err error) {
	status, message, detail := 500, "Something went wrong. Your changes may not have been saved; try the same submission again.", error(nil)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		status, message = 404, "That item could not be found."
	case errors.Is(err, ErrForbidden):
		status, message = 403, "You do not have permission to do that."
	case errors.Is(err, ErrConflict):
		status, message = 409, sentence(err.Error())
	case errors.Is(err, ErrInvalid):
		status, message = 422, "Check the submitted details and try again."
	case errors.Is(err, ErrInvitation) || errors.Is(err, ErrUsername):
		status, message = 422, sentence(err.Error())
	default:
		detail = err
	}
	a.problems.Write(w, r, status, message, detail)
}
func (a *App) json(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(value)
}
func routeID(r *http.Request) (int64, error) {
	value := r.PathValue("id")
	id, err := strconv.ParseInt(value, 10, 64)
	if err != nil || id < 1 || strconv.FormatInt(id, 10) != value {
		return 0, sql.ErrNoRows
	}
	return id, nil
}

var webURL = regexp.MustCompile(`(?i)https?://[^\s<>"']+`)

func linkify(value string) template.HTML {
	var out strings.Builder
	last := 0
	for _, index := range webURL.FindAllStringIndex(value, -1) {
		out.WriteString(template.HTMLEscapeString(value[last:index[0]]))
		raw := value[index[0]:index[1]]
		clean := strings.TrimRight(raw, ".,;!?)")
		u, err := url.Parse(clean)
		if err == nil && u.Hostname() != "" && u.User == nil && !strings.ContainsAny(clean, "\\\x00\r\n") {
			fmt.Fprintf(&out, `<a href="%s" rel="noreferrer noopener">%s</a>%s`, template.HTMLEscapeString(clean), template.HTMLEscapeString(clean), template.HTMLEscapeString(raw[len(clean):]))
		} else {
			out.WriteString(template.HTMLEscapeString(raw))
		}
		last = index[1]
	}
	out.WriteString(template.HTMLEscapeString(value[last:]))
	return template.HTML(out.String())
}

type rateLimiter struct {
	once   sync.Once
	shared *ratelimit.Window
}

func (l *rateLimiter) window() *ratelimit.Window {
	l.once.Do(func() {
		l.shared = ratelimit.NewWindow(ratelimit.WindowConfig{Attempts: 20, Interval: 15 * time.Minute, Capacity: 4096, RejectNew: true})
	})
	return l.shared
}

func (l *rateLimiter) allow(key string) bool {
	ok, _ := l.window().Allow(key)
	return ok
}

// limited reports whether key has used its attempts, without spending one.
func (l *rateLimiter) limited(key string) bool {
	limited, _ := l.window().Peek(key)
	return limited
}
func (a *App) authAllowed(w http.ResponseWriter, r *http.Request) bool {
	if state(r).User != nil {
		a.redirect(w, r, "/")
		return false
	}
	if !a.limiter.allow(clientip.NetworkKey(a.resolver.Client(r))) {
		a.countSecurity(r, analytics.RecordRateLimited)
		w.Header().Set("Retry-After", "900")
		a.problems.Write(w, r, http.StatusTooManyRequests, "Too many attempts. Try again in 15 minutes.", nil)
		return false
	}
	return true
}
func contentType(r *http.Request) string {
	value, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return value
}
