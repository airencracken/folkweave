// SPDX-License-Identifier: AGPL-3.0-or-later

package folkweave

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

type Event struct {
	UID      string    `json:"-"`
	Title    string    `json:"title"`
	Place    string    `json:"place,omitempty"`
	Start    time.Time `json:"starts_at"`
	End      time.Time `json:"ends_at"`
	Going    int       `json:"going"`
	Maybe    int       `json:"maybe"`
	Response string    `json:"your_response,omitempty"`
}

func (e Event) valid() bool {
	return validText(e.Title, 100, false) && strings.TrimSpace(e.Title) != "" && validText(e.Place, 240, false) &&
		e.Start.Unix() > 0 && e.Start.Year() <= 9999 && e.End.Year() <= 9999 &&
		e.End.After(e.Start) && e.End.Sub(e.Start) <= 7*24*time.Hour
}

func parseEvent(form url.Values, name string) (*Event, error) {
	var values [4]string
	for i, field := range []string{"event_title", "event_place", "event_start", "event_end"} {
		if len(form[field]) > 1 {
			return nil, ErrInvalid
		}
		values[i] = strings.TrimSpace(form.Get(field))
	}
	if values == [4]string{} {
		return nil, nil
	}
	zone, err := time.LoadLocation(name)
	if err != nil {
		return nil, ErrInvalid
	}
	start, err := parseEventTime(values[2], zone)
	if err != nil {
		return nil, err
	}
	end := start.Add(time.Hour)
	if values[3] != "" {
		end, err = parseEventTime(values[3], zone)
		if err != nil {
			return nil, err
		}
	}
	event := &Event{Title: values[0], Place: values[1], Start: start.UTC(), End: end.UTC()}
	if !event.valid() {
		return nil, ErrInvalid
	}
	return event, nil
}

func parseEventTime(raw string, zone *time.Location) (time.Time, error) {
	const layout = "2006-01-02T15:04"
	stamp, err := time.ParseInLocation(layout, raw, zone)
	if err != nil || stamp.Format(layout) != raw {
		return time.Time{}, ErrInvalid
	}
	return stamp, nil
}

func (s *Store) respondToEvent(ctx context.Context, user, post int64, response string) error {
	switch response {
	case "", "going", "maybe", "declined":
	default:
		return ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := requireUser(ctx, tx, user, false); err != nil {
		return err
	}
	var id int64
	if err := tx.QueryRowContext(ctx, "SELECT post_id FROM post_events WHERE post_id=?", post).Scan(&id); err != nil {
		return err
	}
	if response == "" {
		_, err = tx.ExecContext(ctx, "DELETE FROM event_rsvps WHERE post_id=? AND user_id=?", post, user)
	} else {
		_, err = tx.ExecContext(ctx, `INSERT INTO event_rsvps(post_id,user_id,response) VALUES(?,?,?)
			ON CONFLICT(post_id,user_id) DO UPDATE SET response=excluded.response`, post, user, response)
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (a *App) eventResponse(w http.ResponseWriter, r *http.Request) {
	id, err := routeID(r)
	if err == nil {
		if len(r.PostForm["response"]) != 1 {
			err = ErrInvalid
		} else {
			err = a.store.respondToEvent(r.Context(), state(r).User.ID, id, r.PostForm.Get("response"))
		}
	}
	if err != nil {
		a.fail(w, r, err)
		return
	}
	a.redirect(w, r, fmt.Sprintf("/posts/%d#event-%d", id, id))
}

var calendarText = strings.NewReplacer("\\", "\\\\", "\r\n", "\\n", "\r", "\\n", "\n", "\\n", ";", "\\;", ",", "\\,")

func calendarLine(b *strings.Builder, line string) {
	for len(line) > 75 {
		end := 75
		for !utf8.RuneStart(line[end]) {
			end--
		}
		b.WriteString(line[:end] + "\r\n")
		line = " " + line[end:]
	}
	b.WriteString(line + "\r\n")
}

func eventCalendar(event Event, created time.Time, revision int64, address string) string {
	const utc = "20060102T150405Z"
	var b strings.Builder
	for _, line := range []string{
		"BEGIN:VCALENDAR", "VERSION:2.0", "PRODID:-//Comfyware//Folkweave//EN", "BEGIN:VEVENT",
		"UID:" + event.UID + "@folkweave", "DTSTAMP:" + created.UTC().Format(utc),
		fmt.Sprintf("SEQUENCE:%d", revision),
		"DTSTART:" + event.Start.UTC().Format(utc), "DTEND:" + event.End.UTC().Format(utc),
		"SUMMARY:" + calendarText.Replace(event.Title), "LOCATION:" + calendarText.Replace(event.Place),
		"URL:" + address, "END:VEVENT", "END:VCALENDAR",
	} {
		calendarLine(&b, line)
	}
	return b.String()
}

func (a *App) downloadEvent(w http.ResponseWriter, r *http.Request) {
	id, err := routeID(r)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	post, err := a.store.Post(r.Context(), state(r).viewerID(), id)
	if err == nil && post.Event == nil {
		err = sql.ErrNoRows
	}
	if err != nil {
		a.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="folkweave-event.ics"`)
	w.Header().Set("Cache-Control", "private, no-store")
	fmt.Fprint(w, eventCalendar(*post.Event, post.Created, post.Revision, strings.TrimRight(a.config.BaseURL, "/")+post.URL()))
}

func eventInputTime(stamp time.Time, name string) string {
	if stamp.IsZero() {
		return ""
	}
	zone, err := time.LoadLocation(name)
	if err != nil {
		zone = time.UTC
	}
	return stamp.In(zone).Format("2006-01-02T15:04")
}
