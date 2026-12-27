package folkweave

import (
	"errors"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/airencracken/comfylib/analytics"
	"github.com/airencracken/comfylib/invitation"
	"github.com/airencracken/comfylib/join"
	"github.com/airencracken/comfylib/token"
	"github.com/airencracken/comfylib/ui"
)

func (a *App) loginForm(w http.ResponseWriter, r *http.Request) {
	a.render(w, r, 200, Page{View: "login", Title: "Sign in"})
}
func (a *App) joinForm(w http.ResponseWriter, r *http.Request) {
	a.render(w, r, 200, Page{View: "join", Title: "Join the group", Invite: r.URL.Query().Get("invite")})
}
func (a *App) login(w http.ResponseWriter, r *http.Request) {
	if !a.authAllowed(w, r) {
		return
	}
	username := r.PostForm.Get("username")
	u, hash, err := authenticate(r.Context(), a.store, a.dummyHash, username, r.PostForm.Get("password"))
	// An account waiting for approval gets its waiting page, never a
	// session.
	if errors.Is(err, join.ErrPending) && a.joinPages.SignedIn(w, r, u.ID) == nil {
		return
	}
	if errors.Is(err, errBadCredentials) || errors.Is(err, join.ErrPending) {
		a.countSecurity(r, analytics.RecordFailedSignIn)
		a.render(w, r, 422, Page{View: "login", Title: "Sign in", Username: username, Error: "That username and password did not match."})
		return
	}
	if err != nil {
		a.fail(w, r, err)
		return
	}
	if a.finishFirstFactor(w, r, u.ID, hash) {
		return
	}
	a.signIn(w, r, u.ID)
}
func (a *App) join(w http.ResponseWriter, r *http.Request) {
	if !a.authAllowed(w, r) {
		return
	}
	username := strings.ToLower(strings.TrimSpace(r.PostForm.Get("username")))
	name := strings.TrimSpace(r.PostForm.Get("name"))
	password := r.PostForm.Get("password")
	secret := r.PostForm.Get("invite")
	p := Page{View: "join", Title: "Join the group", Username: username, Name: name, Invite: secret}
	err := ValidateCredentials(username, password)
	if err == nil && (name == "" || !validText(name, 80, false)) {
		err = errors.New("choose a display name up to 80 characters")
	}
	if err == nil && !validToken(secret) {
		err = ErrInvitation
	}
	if err != nil {
		if errors.Is(err, ErrInvitation) {
			a.countSecurity(r, analytics.RecordRejectedToken)
		}
		p.Error = sentence(err.Error())
		a.render(w, r, 422, p)
		return
	}
	hash, err := HashPassword(password)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	id, err := a.store.Register(r.Context(), username, hash, name, secret)
	if err != nil {
		if errors.Is(err, ErrInvitation) {
			a.countSecurity(r, analytics.RecordRejectedToken)
		}
		if errors.Is(err, ErrInvitation) || errors.Is(err, ErrUsername) {
			p.Error = sentence(err.Error())
			a.render(w, r, 422, p)
		} else {
			a.fail(w, r, err)
		}
		return
	}
	a.signIn(w, r, id)
}
func (a *App) signIn(w http.ResponseWriter, r *http.Request, id int64) {
	secret, err := a.store.NewSession(r.Context(), id)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	a.cookie(w, "session", secret, 7*86400)
	a.cookie(w, "form", "", -1)
	a.redirect(w, r, "/")
}

// afterSignIn is where somebody who has just signed in was going. Every
// sign-in, second factors and community accounts included, finishes on the
// timeline, which asks here. A share draft goes first; a waiting connection
// opens on the next visit to the timeline.
func (a *App) afterSignIn(w http.ResponseWriter, r *http.Request) string {
	if _, err := r.Cookie(a.cookieName("share")); err == nil {
		a.cookie(w, "share", "", -1)
		if target, ok := a.shareReturn(r); ok {
			return target
		}
	}
	return a.connect.AfterSignIn(r, "/")
}
func (a *App) logout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(a.cookieName("session")); err == nil {
		if err = a.store.DeleteSession(r.Context(), token.Hash(cookie.Value)); err != nil {
			a.fail(w, r, err)
			return
		}
	}
	a.cookie(w, "session", "", -1)
	a.cookie(w, "form", "", -1)
	w.Header().Set("Clear-Site-Data", `"cache", "storage"`)
	a.redirect(w, r, "/login")
}

func (a *App) timeline(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/" && state(r).User != nil && r.Header.Get("HX-Request") != "true" {
		if target := a.afterSignIn(w, r); target != "/" {
			a.redirect(w, r, target)
			return
		}
	}
	p, err := a.timelineContent(r, r.URL.Path == "/saved", r.URL.Query().Get("before"))
	if err != nil {
		a.fail(w, r, err)
		return
	}
	if r.Header.Get("HX-Request") == "true" {
		a.partial(w, r, 200, "feed", p)
	} else {
		a.render(w, r, 200, p)
	}
}

func (a *App) timelineContent(r *http.Request, saved bool, before string) (Page, error) {
	feed, err := a.store.Posts(r.Context(), state(r).viewerID(), before, saved, 0)
	if err != nil {
		return Page{}, err
	}
	p := Page{View: "timeline", Title: "Timeline", Feed: feed, Saved: saved}
	if saved {
		p.Title = "Saved posts"
	}
	if !saved && before == "" {
		p.Pins, err = a.store.pinnedPosts(r.Context())
	}
	return p, err
}
func (a *App) updates(w http.ResponseWriter, r *http.Request) {
	after, err := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	if err != nil || after < 0 {
		a.fail(w, r, ErrInvalid)
		return
	}
	var exists bool
	if err = a.store.db.QueryRowContext(r.Context(), "SELECT EXISTS(SELECT 1 FROM posts WHERE id>?)", after).Scan(&exists); err != nil {
		a.fail(w, r, err)
		return
	}
	a.partial(w, r, 200, "updates", Page{OOB: exists})
}
func (a *App) createPost(w http.ResponseWriter, r *http.Request) {
	body, key := r.PostForm.Get("body"), r.PostForm.Get("submission")
	var photos []Photo
	var clips []Clip
	if r.MultipartForm != nil {
		files, alts := r.MultipartForm.File["photos"], r.PostForm["photo_alt"]
		if len(files) > MaxPhotos || len(alts) > MaxPhotos {
			a.postError(w, r, body, key, fmt.Sprintf("Choose up to %d photos.", MaxPhotos))
			return
		}
		for name := range r.MultipartForm.File {
			if name != "photos" && name != "clips" {
				slog.Warn("rejected post with an unexpected attachment field", "field", logValue(name))
				a.postError(w, r, body, key, malformedSubmission)
				return
			}
		}
		for i, file := range files {
			if file.Size > MaxPhotoBytes {
				a.postError(w, r, body, key, "Choose photos up to "+ui.Size(MaxPhotoBytes)+" each.")
				return
			}
			reader, err := file.Open()
			if err != nil {
				a.fail(w, r, err)
				return
			}
			data, err := io.ReadAll(io.LimitReader(reader, MaxPhotoBytes+1))
			reader.Close()
			if err != nil {
				a.fail(w, r, err)
				return
			}
			alt := ""
			if i < len(alts) {
				alt = alts[i]
			}
			photo, err := NormalizePhoto(data, alt)
			if err != nil {
				a.postError(w, r, body, key, sentence(err.Error()))
				return
			}
			photos = append(photos, photo)
		}
		for _, extra := range alts[min(len(files), len(alts)):] {
			if strings.TrimSpace(extra) != "" {
				a.postError(w, r, body, key, "Each description needs a matching photo.")
				return
			}
		}
		var message string
		if clips, message = readClips(r, len(files)); message != "" {
			a.postError(w, r, body, key, message)
			return
		}
	}
	event, err := parseEvent(r.PostForm, preferredTimezone(r))
	if err != nil {
		a.postError(w, r, body, key, "Enter an event title and a valid start and end time in your time zone.")
		return
	}
	draft, err := pollFields(r.PostForm)
	if err != nil {
		a.postError(w, r, body, key, malformedSubmission)
		return
	}
	poll, err := parsePoll(draft, preferredTimezone(r), time.Now())
	if err != nil {
		a.postDraftError(w, r, Page{Body: body, Submission: key, PollDraft: draft}, sentence(strings.TrimSuffix(err.Error(), ": "+ErrInvalid.Error())))
		return
	}
	postID, err := a.store.createPost(r.Context(), state(r).User.ID, body, key, photos, clips, event, poll)
	if err != nil {
		if errors.Is(err, ErrInvalid) || errors.Is(err, ErrConflict) {
			message := "Write something or attach a photo. Posts can have up to 10,000 characters."
			if errors.Is(err, ErrConflict) {
				message = err.Error()
			}
			a.postError(w, r, body, key, message)
		} else {
			a.fail(w, r, err)
		}
		return
	}
	a.scheduleAlbumCard(r.Context(), postID, 0, body)
	if len(clips) > 0 {
		a.scheduleClipPosters(postID)
	}
	if r.Header.Get("HX-Request") != "true" {
		a.redirect(w, r, "/")
		return
	}
	p, err := a.timelineContent(r, false, "")
	if err != nil {
		a.fail(w, r, err)
		return
	}
	p.OOB = true
	p = a.page(r, p)
	w.Header().Set("HX-Trigger", "folkweave:posted")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(201)
	a.templates.ExecuteTemplate(w, preferredTimezone(r), "composer", p)
	a.templates.ExecuteTemplate(w, preferredTimezone(r), "feed", p)
}

// readClips reads and checks the clips of a new post. A non-empty message
// says what to change.
func readClips(r *http.Request, photos int) ([]Clip, string) {
	files, alts := r.MultipartForm.File["clips"], r.PostForm["clip_alt"]
	if len(files) > MaxClips || len(alts) > MaxClips {
		return nil, fmt.Sprintf("Choose up to %d clips.", MaxClips)
	}
	if photos+len(files) > MaxPhotos {
		return nil, fmt.Sprintf("A post can have up to %d photos and clips together.", MaxPhotos)
	}
	var clips []Clip
	var total int64
	for i, file := range files {
		total += file.Size
		if file.Size > MaxClipBytes {
			return nil, sentence(errClipTooLarge.Error())
		}
		if total > MaxPostClipBytes {
			return nil, "A post's clips can add up to " + ui.Size(MaxPostClipBytes) + "."
		}
		reader, err := file.Open()
		if err != nil {
			return nil, malformedSubmission
		}
		data, err := io.ReadAll(io.LimitReader(reader, MaxClipBytes+1))
		_ = reader.Close()
		if err != nil {
			return nil, malformedSubmission
		}
		alt := ""
		if i < len(alts) {
			alt = alts[i]
		}
		clip, err := NormalizeClip(data, alt)
		if err != nil {
			return nil, sentence(err.Error())
		}
		clips = append(clips, clip)
	}
	for _, extra := range alts[min(len(files), len(alts)):] {
		if strings.TrimSpace(extra) != "" {
			return nil, "Each clip description needs a matching clip."
		}
	}
	return clips, ""
}

func (a *App) postError(w http.ResponseWriter, r *http.Request, body, key, message string) {
	a.postDraftError(w, r, Page{Body: body, Submission: key}, message)
}

// postDraftError refuses a new post and gives the member their draft back.
func (a *App) postDraftError(w http.ResponseWriter, r *http.Request, draft Page, message string) {
	if r.Header.Get("HX-Request") == "true" {
		a.formError(w, r, 422, message)
		return
	}
	p, err := a.timelineContent(r, false, "")
	if err != nil {
		a.fail(w, r, err)
		return
	}
	p.Body, p.Submission, p.PollDraft, p.Error = draft.Body, draft.Submission, draft.PollDraft, message+" Please reselect any photos and clips."
	a.render(w, r, 422, p)
}
func (a *App) post(w http.ResponseWriter, r *http.Request) {
	id, err := routeID(r)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	post, err := a.store.Post(r.Context(), state(r).viewerID(), id)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	a.renderDiscussion(w, r, 200, Page{View: "post", Title: "Replies", Post: post})
}
func (a *App) reply(w http.ResponseWriter, r *http.Request) {
	id, err := routeID(r)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	body := r.PostForm.Get("body")
	_, err = a.store.AddReply(r.Context(), state(r).User.ID, id, body, r.PostForm.Get("submission"))
	if err != nil {
		if errors.Is(err, ErrInvalid) || errors.Is(err, ErrConflict) {
			if r.Header.Get("HX-Request") == "true" {
				a.formError(w, r, 422, "Write a reply up to 5,000 characters, then try again.")
			} else {
				p, e := a.store.Post(r.Context(), state(r).User.ID, id)
				if e != nil {
					a.fail(w, r, e)
					return
				}
				a.renderDiscussion(w, r, 422, Page{View: "post", Title: "Replies", Post: p, Body: body, Error: "Write a reply up to 5,000 characters.", Submission: r.PostForm.Get("submission")})
			}
		} else {
			a.fail(w, r, err)
		}
		return
	}
	if r.Header.Get("HX-Request") == "true" {
		post, err := a.store.Post(r.Context(), state(r).User.ID, id)
		if err != nil {
			a.fail(w, r, err)
			return
		}
		a.partial(w, r, 200, "discussion", Page{Post: post})
		return
	}
	a.redirect(w, r, readingLink(fmt.Sprintf("/posts/%d#replies", id), postReturn(r.URL.Query()).URL))
}
func (a *App) photo(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if len(id) != 32 || strings.Trim(id, "0123456789abcdef") != "" {
		http.NotFound(w, r)
		return
	}
	var data []byte
	var err error
	if values, ok := r.URL.Query()["width"]; ok {
		width, parseErr := strconv.Atoi(r.URL.Query().Get("width"))
		if len(values) != 1 || parseErr != nil || width != 320 && width != 640 && width != 960 {
			slog.Info("rejected photo preview width", "width", logValue(r.URL.Query().Get("width")))
			http.Error(w, "That photo size is not available.", http.StatusBadRequest)
			return
		}
		select {
		case a.uploads <- struct{}{}:
			defer func() { <-a.uploads }()
		case <-r.Context().Done():
			return
		}
		data, err = a.store.PhotoPreview(r.Context(), id, width)
	} else {
		var photo Photo
		photo, err = a.store.Photo(r.Context(), id)
		data = photo.Data
	}
	if err != nil {
		a.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Content-Disposition", `inline; filename="photo.jpg"`)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Write(data)
}
func (a *App) savePost(w http.ResponseWriter, r *http.Request) {
	id, err := routeID(r)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	value := r.PostForm.Get("save")
	if value != "0" && value != "1" {
		a.fail(w, r, ErrInvalid)
		return
	}
	if err = a.store.SavePost(r.Context(), state(r).User.ID, id, value == "1"); err != nil {
		a.fail(w, r, err)
		return
	}
	if r.Header.Get("HX-Request") == "true" {
		post, err := a.store.Post(r.Context(), state(r).User.ID, id)
		if err != nil {
			a.fail(w, r, err)
			return
		}
		a.partial(w, r, 200, "save-button", Page{Post: post})
		return
	}
	a.redirect(w, r, readingLink(fmt.Sprintf("/posts/%d", id), postReturn(r.URL.Query()).URL))
}
func (a *App) editForm(w http.ResponseWriter, r *http.Request) {
	id, err := routeID(r)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	post, err := a.store.Post(r.Context(), state(r).User.ID, id)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	if post.Author.ID != state(r).User.ID || post.Repost != nil {
		a.fail(w, r, ErrForbidden)
		return
	}
	a.render(w, r, 200, Page{View: "edit", Title: "Edit your post", Post: post, Body: post.Body})
}
func (a *App) editPost(w http.ResponseWriter, r *http.Request) {
	id, err := routeID(r)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	revision, err := strconv.ParseInt(r.PostForm.Get("revision"), 10, 64)
	if err != nil {
		a.fail(w, r, ErrInvalid)
		return
	}
	event, err := parseEvent(r.PostForm, preferredTimezone(r))
	if err != nil {
		a.fail(w, r, err)
		return
	}
	updateEvent := r.PostForm.Has("event_title")
	err = a.store.editPost(r.Context(), state(r).User.ID, id, revision, r.PostForm.Get("body"), event, updateEvent)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	// A saved edit is one revision past the one the form was opened at.
	a.scheduleAlbumCard(r.Context(), id, revision+1, r.PostForm.Get("body"))
	a.redirect(w, r, fmt.Sprintf("/posts/%d", id))
}
func (a *App) deletePost(w http.ResponseWriter, r *http.Request) {
	id, err := routeID(r)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	if r.PostForm.Get("confirmation") != "delete" {
		a.fail(w, r, ErrInvalid)
		return
	}
	if err = a.store.DeleteContent(r.Context(), state(r).User.ID, id, false); err != nil {
		a.fail(w, r, err)
		return
	}
	a.redirect(w, r, "/")
}
func (a *App) deleteReply(w http.ResponseWriter, r *http.Request) {
	id, err := routeID(r)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	if r.PostForm.Get("confirmation") != "delete" {
		a.fail(w, r, ErrInvalid)
		return
	}
	var post int64
	if err = a.store.db.QueryRowContext(r.Context(), "SELECT post_id FROM replies WHERE id=?", id).Scan(&post); err != nil {
		a.fail(w, r, err)
		return
	}
	if err = a.store.DeleteContent(r.Context(), state(r).User.ID, id, true); err != nil {
		a.fail(w, r, err)
		return
	}
	a.redirect(w, r, fmt.Sprintf("/posts/%d#replies", post))
}

func (a *App) people(w http.ResponseWriter, r *http.Request) {
	owner := state(r).User != nil && state(r).User.Owner()
	people, err := a.store.People(r.Context(), owner)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	p := Page{View: "people", Title: "People", People: people}
	if owner && a.requests != nil {
		if p.JoinQueue, err = a.joinQueue(r); err != nil {
			a.fail(w, r, err)
			return
		}
		records, err := a.store.joinRecords(r.Context())
		if err != nil {
			a.fail(w, r, err)
			return
		}
		p.JoinRecords = make(map[int64]template.HTML, len(records))
		for id, record := range records {
			p.JoinRecords[id] = record.HTML()
		}
	}
	a.render(w, r, 200, p)
}
func (a *App) person(w http.ResponseWriter, r *http.Request) {
	id, err := routeID(r)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	person, err := a.store.User(r.Context(), id)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	feed, err := a.store.Posts(r.Context(), state(r).viewerID(), r.URL.Query().Get("before"), false, id)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	a.render(w, r, 200, Page{View: "person", Title: person.Name, Name: person.Name, Bio: person.Bio, Author: id, Feed: feed})
}
func (a *App) memberStatus(w http.ResponseWriter, r *http.Request) {
	id, err := routeID(r)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	value := r.PostForm.Get("disabled")
	if value != "0" && value != "1" {
		a.fail(w, r, ErrInvalid)
		return
	}
	if err = a.store.SetDisabled(r.Context(), state(r).User.ID, id, value == "1"); err != nil {
		a.fail(w, r, err)
		return
	}
	a.redirect(w, r, "/people")
}
func (a *App) account(w http.ResponseWriter, r *http.Request) {
	u := state(r).User
	a.render(w, r, 200, Page{View: "account", Title: "Your account", Name: u.Name, Bio: u.Bio})
}
func (a *App) profile(w http.ResponseWriter, r *http.Request) {
	name, bio := r.PostForm.Get("name"), r.PostForm.Get("bio")
	if err := a.store.Profile(r.Context(), state(r).User.ID, name, bio); err != nil {
		a.render(w, r, 422, Page{View: "account", Title: "Your account", Name: name, Bio: bio, Error: "Choose a name up to 80 characters and a bio up to 1,000 characters."})
		return
	}
	a.redirect(w, r, "/account")
}
func (a *App) invitations(w http.ResponseWriter, r *http.Request) {
	b, err := invitation.ParseBrowse(r.URL.RawQuery)
	if err != nil {
		http.Error(w, "Invalid invitation page.", http.StatusBadRequest)
		return
	}
	a.showInvitations(w, r, b, 200, "")
}
func (a *App) showInvitations(w http.ResponseWriter, r *http.Request, b invitation.Browse, status int, link string) {
	items, err := a.store.invitations(r.Context(), b)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	older := ""
	if len(items) > invitation.PageSize {
		older = b.Older(items[invitation.PageSize].ID)
		items = items[:invitation.PageSize]
	}
	a.render(w, r, status, Page{View: "invitations", Title: "Invitations", Invitations: items, InviteBrowse: b, OlderInvites: older, InviteURL: link})
}
func (a *App) invite(w http.ResponseWriter, r *http.Request) {
	uses, err := strconv.Atoi(r.PostForm.Get("uses"))
	if err != nil {
		a.fail(w, r, ErrInvalid)
		return
	}
	days := invitation.DefaultLifetimeDays
	if r.PostForm.Has("expires_days") {
		days, err = invitation.ParseLifetimeDays(r.PostForm.Get("expires_days"), 0, invitation.MaxLifetimeDays)
		if err != nil {
			a.render(w, r, http.StatusUnprocessableEntity, Page{View: "invitations", Title: "Invitations", Error: "Enter an expiry from 0 to 3650 days."})
			return
		}
	}
	secret, err := a.store.newInvitation(r.Context(), state(r).User.ID, uses, days)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	a.showInvitations(w, r, invitation.Browse{}, 201, a.base.String()+"/join?invite="+secret)
}
func (a *App) revokeInvite(w http.ResponseWriter, r *http.Request) {
	id, err := routeID(r)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	if err = a.store.RevokeInvitation(r.Context(), state(r).User.ID, id); err != nil {
		a.fail(w, r, err)
		return
	}
	a.redirect(w, r, "/invitations")
}
func (a *App) settings(w http.ResponseWriter, r *http.Request) {
	a.renderSettings(w, r, 200, "")
}
func (a *App) renderSettings(w http.ResponseWriter, r *http.Request, status int, problem string) {
	ask, limits, err := a.joinSettings(r, problem)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	a.render(w, r, status, Page{View: "settings", Title: "Settings", Backup: a.Backups.Status(), AskToJoin: ask, JoinLimits: limits})
}
func (a *App) configure(w http.ResponseWriter, r *http.Request) {
	if err := a.store.Configure(r.Context(), state(r).User.ID, r.PostForm.Get("title"), r.PostForm.Get("about"), r.PostForm.Get("palette")); err != nil {
		a.fail(w, r, err)
		return
	}
	a.redirect(w, r, "/settings")
}
func (a *App) apiPosts(w http.ResponseWriter, r *http.Request) {
	p, err := a.store.Posts(r.Context(), state(r).User.ID, r.URL.Query().Get("before"), false, 0)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	a.json(w, p)
}
func (a *App) apiPost(w http.ResponseWriter, r *http.Request) {
	id, err := routeID(r)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	post, err := a.store.Post(r.Context(), state(r).User.ID, id)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	a.json(w, post)
}
