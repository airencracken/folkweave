package folkweave

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestOnThisDayUsesLocalDatesAndPrivateTimeline(t *testing.T) {
	s, _, c := webFixture(t)
	ctx := t.Context()
	if err := s.SetTimezone(ctx, 1, "America/Los_Angeles"); err != nil {
		t.Fatal(err)
	}
	seed := func(text, stamp string) {
		t.Helper()
		id := readingPost(t, s, 1, text)
		d, err := time.Parse(time.RFC3339, stamp)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.ExecContext(ctx, "UPDATE posts SET created_at=? WHERE id=?", d.UnixMilli(), id); err != nil {
			t.Fatal(err)
		}
	}
	seed("Late dinner memory", "2025-07-05T06:30:00Z")
	seed("Early in the next day", "2025-07-05T07:01:00Z")
	seed("Current year picnic", "2026-07-04T10:00:00Z")
	path := "/on-this-day?day=2026-07-04"
	if w := c.request("GET", path, nil, nil); w.Code != http.StatusSeeOther {
		t.Fatal("guest could access past posts", w.Code)
	}
	c.signIn(t, "owner")
	w := c.request("GET", path, nil, nil)
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Body.String(), "Late dinner memory") ||
		strings.Contains(w.Body.String(), "Early in the next day") || strings.Contains(w.Body.String(), "Current year picnic") ||
		!strings.Contains(w.Body.String(), "return_to=%2Fon-this-day") {
		t.Fatal("day was evaluated in the wrong timezone or lost its return link", w.Code)
	}
	for _, q := range []string{"day=2026-02-29", "day=9999-01-01", "day=2026-01-01&day=2026-01-02", "before=-1"} {
		if w := c.request("GET", "/on-this-day?"+q, nil, nil); w.Code != http.StatusUnprocessableEntity {
			t.Fatal("invalid date/cursor was accepted", q, w.Code)
		}
	}
	for i := range PageSize + 1 {
		seed(fmt.Sprintf("An earlier memory %d", i), "2025-07-04T20:00:00Z")
	}
	day, err := time.Parse(time.DateOnly, "2026-07-04")
	if err != nil {
		t.Fatal(err)
	}
	page, err := s.anniversaries(ctx, 1, 0, day)
	if err != nil || len(page.Posts) != PageSize {
		t.Fatal("invalid first page", len(page.Posts), err)
	}
	next, err := url.Parse(page.Next)
	if err != nil || next.Query().Get("day") != "2026-07-04" || next.Query().Get("before") == "" {
		t.Fatal("next page did not preserve its local date", page.Next, err)
	}
}

func TestAnniversaryWindowsRespectLeapDayAndDaylightSaving(t *testing.T) {
	zone, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		t.Fatal(err)
	}
	leap := anniversaryWindows(time.Date(2028, time.February, 29, 0, 0, 0, 0, zone), 2023)
	if len(leap) != 1 || time.UnixMilli(leap[0][0]).In(zone).Year() != 2024 {
		t.Fatal("Feb 29 was normalized to a different date in a non-leap year", leap)
	}
	dst := anniversaryWindows(time.Date(2027, time.March, 8, 0, 0, 0, 0, zone), 2026)
	if len(dst) != 1 || dst[0][1]-dst[0][0] != (23*time.Hour).Milliseconds() {
		t.Fatal("daylight saving should shorten this date to 23 hours", dst)
	}
}
