// SPDX-License-Identifier: AGPL-3.0-or-later

package folkweave

import (
	"encoding/base64"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"
)

// Other apps, such as Imvault's "Share to Folkweave", send people to
// GET /share?text=...&url=... to start a post. The route only fills in the
// composer: nothing is posted until the member presses Share. See
// docs/suite.md for the contract.
const (
	maxShareText     = 500
	maxShareTextSize = 1000
	maxShareURL      = 1500
	shareReturnAge   = 15 * 60
)

// shareDraft reads and checks a share request. Both parameters are
// optional, but at least one is needed; each may appear once.
func shareDraft(q url.Values) (text, link string, ok bool) {
	for key, values := range q {
		if (key == "text" || key == "url") && len(values) != 1 {
			return "", "", false
		}
	}
	text = strings.Join(strings.Fields(q.Get("text")), " ")
	link = strings.TrimSpace(q.Get("url"))
	if !validText(text, maxShareText, false) || len(text) > maxShareTextSize || len(link) > maxShareURL || text == "" && link == "" {
		return "", "", false
	}
	if link != "" {
		u, err := url.Parse(link)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || !validText(link, maxShareURL, false) || strings.ContainsAny(link, " <>\"\\") {
			return "", "", false
		}
		link = u.String()
	}
	return text, link, true
}

func shareBody(text, link string) string {
	switch {
	case text == "":
		return link
	case link == "":
		return text
	}
	return text + "\n\n" + link
}

// share fills in the composer from a share request. Signed-out visitors
// sign in first and come back to the same draft.
func (a *App) share(w http.ResponseWriter, r *http.Request) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	text, link, ok := shareDraft(q)
	ok = ok && err == nil && len(r.URL.RawQuery) <= 8192
	if state(r).User == nil {
		if ok {
			a.cookie(w, "share", encodeShareReturn(text, link), shareReturnAge)
		}
		a.redirect(w, r, "/login")
		return
	}
	a.cookie(w, "share", "", -1)
	p, err := a.timelineContent(r, false, "")
	if err != nil {
		a.fail(w, r, err)
		return
	}
	status := http.StatusOK
	if ok {
		p.Body = shareBody(text, link)
		p.Notice = "Check the post, add anything you like, then press Share. Nothing is posted until you do."
	} else {
		status = http.StatusBadRequest
		p.Error = "That share link was too long or not complete, so nothing was filled in."
	}
	p.Title = "Share a post"
	a.render(w, r, status, p)
}

// encodeShareReturn keeps a checked draft in a short-lived cookie. Sign-in
// with a password, two-factor codes or community accounts all finish on the
// timeline, which sends the member back to /share once.
func encodeShareReturn(text, link string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(url.Values{"text": {text}, "url": {link}}.Encode()))
}

// shareReturn is the local /share address saved before sign-in, if any.
func (a *App) shareReturn(r *http.Request) (string, bool) {
	cookie, err := r.Cookie(a.cookieName("share"))
	if err != nil || cookie.Value == "" {
		return "", false
	}
	raw, err := base64.RawURLEncoding.DecodeString(cookie.Value)
	if err != nil || !utf8.Valid(raw) {
		return "", false
	}
	q, err := url.ParseQuery(string(raw))
	if err != nil {
		return "", false
	}
	text, link, ok := shareDraft(q)
	if !ok {
		return "", false
	}
	return "/share?" + url.Values{"text": {text}, "url": {link}}.Encode(), true
}
