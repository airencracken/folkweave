// SPDX-License-Identifier: AGPL-3.0-or-later

package folkweave

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestEventPostRSVPAndCalendarRespectMembership(t *testing.T) {
	s, app, owner := webFixture(t)
	aliceID := testMember(t, s, "alice")
	owner.signIn(t, "owner")
	member := &testClient{app: app, cookies: map[string]*http.Cookie{}}
	member.signIn(t, "alice")
	anonymous := &testClient{app: app, cookies: map[string]*http.Cookie{}}
	event := url.Values{"body": {"Bring your own antenna."}, "submission": {testKey()},
		"event_title": {"Radio meetup; lunch"}, "event_place": {"Town hall, upstairs"}, "event_start": {"2028-05-10T11:00"}}
	for range 2 {
		if w := owner.form(t, "/posts", event, false); w.Code != 303 {
			t.Fatalf("could not post an event: %d %s", w.Code, w.Body)
		}
	}
	post, err := s.Post(t.Context(), 1, 1)
	if err != nil || post.Event == nil || post.Event.Title != "Radio meetup; lunch" ||
		post.Event.End.Sub(post.Event.Start) != time.Hour {
		t.Fatalf("event did not survive publication: %v", err)
	}
	if rows, err := s.Posts(t.Context(), 1, "", false, 0); err != nil || len(rows.Posts) != 1 {
		t.Fatal("retry duplicated the event post", err)
	}
	path := fmt.Sprintf("/posts/%d", post.ID)
	search, err := s.search(t.Context(), aliceID, searchFilter{Query: "Town hall"}, "")
	if err != nil || len(search.Hits) != 1 {
		t.Fatalf("event location could not be found in post search: %v", err)
	}
	if w := member.request("GET", path, nil, nil); w.Code != 200 || !strings.Contains(w.Body.String(), "Town hall, upstairs") {
		t.Fatal("event details failed to render", w.Code)
	}
	if w := anonymous.request("GET", path+"/event.ics", nil, nil); w.Code == 200 || strings.Contains(w.Body.String(), "Radio meetup") {
		t.Fatal("anonymous calendar request exposed private event data", w.Code)
	}
	for _, response := range []string{"maybe", "going", "going"} {
		if w := member.form(t, path+"/rsvp", url.Values{"response": {response}}, false); w.Code != 303 {
			t.Fatalf("RSVP failed: %d %s", w.Code, w.Body)
		}
	}
	updated, err := s.Post(t.Context(), aliceID, post.ID)
	if err != nil || updated.Event.Going != 1 || updated.Event.Maybe != 0 || updated.Event.Response != "going" {
		t.Fatal("RSVP was not idempotent or per account", err)
	}
	if updated, err := s.Post(t.Context(), 1, post.ID); err != nil || updated.Event.Response != "" {
		t.Fatal("viewing RSVPs exposed another account's response selection", err)
	}
	if w := member.request("POST", path+"/rsvp", url.Values{"response": {"declined"}}, nil); w.Code != 403 {
		t.Fatal("RSVP accepted without a CSRF proof", w.Code)
	}
	ics := member.request("GET", path+"/event.ics", nil, nil)
	if ics.Code != 200 || ics.Header().Get("Content-Type") != "text/calendar; charset=utf-8" ||
		!strings.Contains(ics.Body.String(), "SUMMARY:Radio meetup\\; lunch\r\n") ||
		!strings.Contains(ics.Body.String(), "LOCATION:Town hall\\, upstairs\r\n") ||
		!strings.Contains(ics.Body.String(), "DTSTART:20280510T110000Z\r\n") {
		t.Fatalf("calendar file contract: %d %s", ics.Code, ics.Body)
	}
	edit := url.Values{"body": {"Bring your own antenna."}, "revision": {fmt.Sprint(post.Revision)}, "event_title": {"New meetup time"},
		"event_start": {"2028-05-10T14:00"}, "event_place": {"Town hall"}}
	if w := member.form(t, path+"/edit", edit, false); w.Code != http.StatusForbidden {
		t.Fatalf("another member edited the event: %d", w.Code)
	}
	if w := owner.form(t, path+"/edit", edit, false); w.Code != 303 {
		t.Fatalf("could not edit the event: %d %s", w.Code, w.Body)
	}
	updated, err = s.Post(t.Context(), aliceID, post.ID)
	if err != nil || updated.Event.Going != 1 || updated.Event.UID != post.Event.UID || updated.Event.Start.Hour() != 14 {
		t.Fatal("editing changed the event ID or lost RSVPs", err)
	}
	if _, err := s.db.Exec("UPDATE event_rsvps SET response='made up'"); err == nil {
		t.Fatal("schema accepted an invalid RSVP")
	}
}

func TestCalendarLineFoldingAndInvalidEventTimes(t *testing.T) {
	var folded strings.Builder
	line := "SUMMARY:" + strings.Repeat("é", 190)
	calendarLine(&folded, line)
	if !utf8.ValidString(folded.String()) || strings.ReplaceAll(strings.TrimSuffix(folded.String(), "\r\n"), "\r\n ", "") != line {
		t.Fatal("folding split UTF-8 or changed the event title")
	}
	for _, segment := range strings.Split(folded.String(), "\r\n") {
		if len(segment) > 75 {
			t.Fatal("calendar fold exceeded 75 octets")
		}
	}
	for _, date := range []string{"2028-02-30T12:00", "2028-03-12T02:30", "2028-01-01T00:00\r\nUID:forged"} {
		if _, err := parseEvent(url.Values{"event_title": {"Meetup"}, "event_start": {date}}, "America/Los_Angeles"); err == nil {
			t.Fatalf("invalid calendar time accepted: %q", date)
		}
	}
}
