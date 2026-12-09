// SPDX-License-Identifier: AGPL-3.0-or-later

package folkweave

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"testing/quick"
	"time"
)

func pollForm(question, choices string, multiple bool) url.Values {
	values := url.Values{"body": {"Help us decide"}, "submission": {testKey()}, "poll_question": {question}, "poll_choices": {choices}}
	if multiple {
		values.Set("poll_multiple", "1")
	}
	return values
}

func sharePoll(t *testing.T, c *testClient, values url.Values) int64 {
	t.Helper()
	if w := c.form(t, "/posts", values, false); w.Code != http.StatusSeeOther {
		t.Fatalf("share poll: %d %s", w.Code, w.Body)
	}
	var id int64
	if err := c.app.store.db.QueryRow("SELECT max(id) FROM posts").Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func castVote(t *testing.T, c *testClient, id int64, choices ...string) int {
	t.Helper()
	values := url.Values{"choice": choices}
	return c.form(t, fmt.Sprintf("/posts/%d/vote", id), values, false).Code
}

func pollFixture(t *testing.T) (*Store, *App, *testClient, *testClient) {
	t.Helper()
	s, app, owner := webFixture(t)
	testMember(t, s, "alice")
	owner.signIn(t, "owner")
	alice := &testClient{app: app, cookies: map[string]*http.Cookie{}}
	alice.signIn(t, "alice")
	return s, app, owner, alice
}

func TestParsePollChecksEveryField(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	ok := pollDraft{Question: "Where shall we eat?", Choices: "Park\nHarbour"}
	if poll, err := parsePoll(pollDraft{}, "UTC", now); poll != nil || err != nil {
		t.Fatal("an empty draft became a poll", poll, err)
	}
	poll, err := parsePoll(pollDraft{Question: ok.Question, Choices: " Park \n\n Harbour\r\n", Closes: "2026-12-10T09:30", Multiple: true}, "Pacific/Auckland", now)
	if err != nil || len(poll.Choices) != 2 || poll.Choices[1] != "Harbour" || !poll.Multiple {
		t.Fatal(poll, err)
	}
	if want := time.Date(2026, 12, 9, 20, 30, 0, 0, time.UTC); !poll.ClosesAt.Equal(want) {
		t.Fatalf("closing time not read in the member's zone: %v", poll.ClosesAt)
	}
	for name, draft := range map[string]pollDraft{
		"only multiple ticked": {Multiple: true},
		"no question":          {Choices: ok.Choices},
		"long question":        {Question: strings.Repeat("q", 161), Choices: ok.Choices},
		"control in question":  {Question: "a\u0007b", Choices: ok.Choices},
		"one choice":           {Question: "q", Choices: "Park"},
		"eleven choices":       {Question: "q", Choices: "1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n11"},
		"long choice":          {Question: "q", Choices: "a\n" + strings.Repeat("b", 121)},
		"same choice twice":    {Question: "q", Choices: "Park\npARK"},
		"control in choice":    {Question: "q", Choices: "a\nb\u0000"},
		"invalid UTF-8":        {Question: "q\xff", Choices: ok.Choices},
		"closes in the past":   {Question: "q", Choices: ok.Choices, Closes: "2026-12-09T11:00"},
		"closes too late":      {Question: "q", Choices: ok.Choices, Closes: "2029-01-01T00:00"},
		"closes malformed":     {Question: "q", Choices: ok.Choices, Closes: "tomorrow"},
		"closes with seconds":  {Question: "q", Choices: ok.Choices, Closes: "2026-12-10T09:30:00"},
		"huge choice list":     {Question: "q", Choices: strings.Repeat("a", 20000)},
	} {
		if _, err := parsePoll(draft, "UTC", now); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := parsePoll(ok, "Not/AZone", now); err != nil {
		t.Fatal("a poll without a closing time needs no zone", err)
	}
	if _, err := parsePoll(pollDraft{Question: "q", Choices: ok.Choices, Closes: "2026-12-10T09:30"}, "Not/AZone", now); err == nil {
		t.Fatal("an unknown zone was accepted")
	}
}

func TestPollPercentProperties(t *testing.T) {
	property := func(raw []uint8, extra uint8, multiple bool) bool {
		counts := make([]int, min(len(raw), maxPollChoices))
		total, most := 0, 0
		for i := range counts {
			counts[i] = int(raw[i] % 50)
			total += counts[i]
			most = max(most, counts[i])
		}
		base := total
		if multiple && total > 0 {
			base = most + int(extra%3) // voters: at least the busiest answer's
		}
		percents := pollPercents(counts, base, multiple)
		sum := 0
		for i, percent := range percents {
			if percent < 0 || percent > 100 || counts[i] == 0 && percent != 0 {
				return false
			}
			sum += percent
		}
		if base == 0 {
			return sum == 0
		}
		return multiple || sum == 100
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 3000, Rand: rand.New(rand.NewSource(3))}); err != nil {
		t.Fatal(err)
	}
	if got := pollPercents([]int{1, 1, 1}, 3, false); got[0]+got[1]+got[2] != 100 {
		t.Fatal("thirds do not add up to 100", got)
	}
	if got := pollPercents([]int{2, 1}, 2, true); got[0] != 100 || got[1] != 50 {
		t.Fatal("multiple-choice shares are not shares of voters", got)
	}
}

func TestPollVotingThroughTheRouter(t *testing.T) {
	s, app, owner, alice := pollFixture(t)
	id := sharePoll(t, owner, pollForm("Where shall we eat?", "Park\nHarbour\nHome", false))
	page := alice.request("GET", fmt.Sprintf("/posts/%d", id), nil, nil).Body.String()
	for _, want := range []string{`id="poll-` + fmt.Sprint(id), "Where shall we eat?", "Votes are not anonymous", `type="radio" name="choice" value="2"`,
		fmt.Sprintf(`action="/posts/%d/vote"`, id), `method="post"`, "0 people have voted"} {
		if !strings.Contains(page, want) {
			t.Fatalf("poll page lacks %q", want)
		}
	}
	if strings.Contains(page, "Close poll now") {
		t.Fatal("a member who did not ask can close the poll")
	}
	if code := castVote(t, alice, id, "2"); code != http.StatusSeeOther {
		t.Fatal("vote", code)
	}
	if code := castVote(t, owner, id, "2"); code != http.StatusSeeOther {
		t.Fatal("vote", code)
	}
	// Changing a vote replaces it.
	if code := castVote(t, alice, id, "1"); code != http.StatusSeeOther {
		t.Fatal("change vote", code)
	}
	post, err := s.Post(t.Context(), 1, id)
	if err != nil || post.Poll == nil {
		t.Fatal(post.Poll, err)
	}
	if post.Poll.Voters != 2 || post.Poll.Choices[0].Votes != 1 || post.Poll.Choices[1].Votes != 1 || post.Poll.Choices[1].Percent != 50 || !post.Poll.Choices[1].Selected || post.Poll.Choices[0].Selected {
		t.Fatalf("results: %+v", post.Poll)
	}
	if post.Poll.Choices[0].VoterList() != "Alice" {
		t.Fatal("voters are not named", post.Poll.Choices[0].Voters)
	}
	page = owner.request("GET", fmt.Sprintf("/posts/%d", id), nil, nil).Body.String()
	for _, want := range []string{"Chosen by Alice", "1 vote, 50%", "(your vote)", "Close poll now", "2 people have voted", `hx-trigger="every 30s"`} {
		if !strings.Contains(page, want) {
			t.Fatalf("results lack %q", want)
		}
	}
	timeline := alice.request("GET", "/", nil, nil).Body.String()
	if !strings.Contains(timeline, "Where shall we eat?") || !strings.Contains(timeline, "Chosen by Owner") {
		t.Fatal("the timeline does not show the poll")
	}

	// Bad answers are refused and leave the vote alone.
	for _, choices := range [][]string{{"1", "2"}, {"4"}, {"0"}, {"x"}, {"01"}, {"+1"}, {}, {"1", "1"}} {
		if code := castVote(t, alice, id, choices...); code != http.StatusBadRequest {
			t.Errorf("vote %q: %d", choices, code)
		}
	}
	if n := countRows(t, s, "SELECT count(*) FROM poll_votes WHERE user_id=2 AND position=1"); n != 1 {
		t.Fatal("a refused vote changed the ballot")
	}

	// HTMX gets the redrawn poll; the results refresh stops when the post goes.
	csrf := alice.csrf(t)
	w := alice.request("POST", fmt.Sprintf("/posts/%d/vote", id), url.Values{"choice": {"3"}, "csrf": {csrf}}, map[string]string{"HX-Request": "true"})
	if w.Code != 200 || !strings.HasPrefix(w.Body.String(), `<section class="post-poll"`) || !strings.Contains(w.Body.String(), "Change your vote") {
		t.Fatalf("HTMX vote: %d %s", w.Code, w.Body)
	}
	if w := alice.request("GET", fmt.Sprintf("/posts/%d/poll", id), nil, nil); w.Code != http.StatusSeeOther {
		t.Fatal("results without HTMX should go to the post", w.Code)
	}
	w = alice.request("GET", fmt.Sprintf("/posts/%d/poll", id), nil, map[string]string{"HX-Request": "true"})
	if w.Code != 200 || !strings.HasPrefix(w.Body.String(), `<div class="poll-results"`) {
		t.Fatalf("results fragment: %d %s", w.Code, w.Body)
	}
	plain, err := s.CreatePost(t.Context(), 1, "no poll here", testKey(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if w := alice.request("GET", fmt.Sprintf("/posts/%d/poll", plain), nil, map[string]string{"HX-Request": "true"}); w.Code != 286 {
		t.Fatal("a post without a poll should stop the refresh", w.Code)
	}
	if code := castVote(t, alice, plain, "1"); code != http.StatusNotFound {
		t.Fatal("voted on a post without a poll", code)
	}
	_ = app
}

func TestMultipleChoicePollsAndClosing(t *testing.T) {
	s, _, owner, alice := pollFixture(t)
	id := sharePoll(t, alice, pollForm("Which weekends work?", "First\nSecond\nThird", true))
	if code := castVote(t, owner, id, "1", "3"); code != http.StatusSeeOther {
		t.Fatal("vote", code)
	}
	if code := castVote(t, alice, id, "1"); code != http.StatusSeeOther {
		t.Fatal("vote", code)
	}
	if code := castVote(t, alice, id, "2", "2"); code != http.StatusBadRequest {
		t.Fatal("a repeated answer was not refused", code)
	}
	post, _ := s.Post(t.Context(), 1, id)
	if post.Poll.Voters != 2 || post.Poll.Choices[0].Percent != 100 || post.Poll.Choices[2].Percent != 50 {
		t.Fatalf("multiple-choice results: %+v", post.Poll.Choices)
	}
	page := owner.request("GET", fmt.Sprintf("/posts/%d", id), nil, nil).Body.String()
	if !strings.Contains(page, `type="checkbox" name="choice"`) || !strings.Contains(page, "can pass 100%") {
		t.Fatal("multiple-choice poll drawn as single choice")
	}

	// Alice asked, so she may close it; a third member may not.
	bob := testMember(t, s, "bob")
	other := &testClient{app: owner.app, cookies: map[string]*http.Cookie{}}
	other.signIn(t, "bob")
	if w := other.form(t, fmt.Sprintf("/posts/%d/poll/close", id), url.Values{}, false); w.Code != http.StatusForbidden {
		t.Fatal("another member closed the poll", w.Code)
	}
	if w := alice.form(t, fmt.Sprintf("/posts/%d/poll/close", id), url.Values{}, false); w.Code != http.StatusSeeOther {
		t.Fatal("close", w.Code)
	}
	if code := castVote(t, other, id, "2"); code != http.StatusConflict {
		t.Fatal("voted on a closed poll", code)
	}
	page = owner.request("GET", fmt.Sprintf("/posts/%d", id), nil, nil).Body.String()
	if !strings.Contains(page, "This poll is closed.") || strings.Contains(page, fmt.Sprintf(`action="/posts/%d/vote"`, id)) || strings.Contains(page, `hx-trigger="every 30s"`) {
		t.Fatal("a closed poll still offers voting or keeps refreshing")
	}
	if !strings.Contains(page, "Chosen by Alice, Owner") {
		t.Fatal("a closed poll lost its results")
	}
	_ = bob

	// An owner can close anyone's poll; a closing time closes it by itself.
	second := sharePoll(t, alice, pollForm("Tea or coffee?", "Tea\nCoffee", false))
	if w := owner.form(t, fmt.Sprintf("/posts/%d/poll/close", second), url.Values{}, false); w.Code != http.StatusSeeOther {
		t.Fatal("owner close", w.Code)
	}
	third := sharePoll(t, alice, pollForm("Hat or scarf?", "Hat\nScarf", false))
	if _, err := s.db.Exec("UPDATE post_polls SET closes_at=? WHERE post_id=?", time.Now().Add(-time.Second).UnixMilli(), third); err != nil {
		t.Fatal(err)
	}
	if code := castVote(t, owner, third, "1"); code != http.StatusConflict {
		t.Fatal("voted after the closing time", code)
	}
}

func TestPollComposerKeepsTheDraftAndTheClosingTime(t *testing.T) {
	s, _, owner, _ := pollFixture(t)
	values := pollForm("Only one choice?", "Lonely", true)
	w := owner.form(t, "/posts", values, false)
	body := w.Body.String()
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(body, "Add at least two choices to the poll.") || !strings.Contains(body, `value="Only one choice?"`) || !strings.Contains(body, ">Lonely</textarea>") || !strings.Contains(body, `name="poll_multiple" value="1" checked`) {
		t.Fatalf("draft not kept: %d", w.Code)
	}
	if n := countRows(t, s, "SELECT count(*) FROM posts"); n != 0 {
		t.Fatal("a refused poll was posted")
	}
	closes := time.Now().Add(48 * time.Hour).UTC().Format("2006-01-02T15:04")
	values = pollForm("When?", "Now\nLater", false)
	values.Set("body", "")
	values.Set("poll_closes", closes)
	id := sharePoll(t, owner, values)
	post, err := s.Post(t.Context(), 1, id)
	if err != nil || post.Poll == nil || post.Poll.ClosesAt == nil || post.Poll.ClosesAt.Format("2006-01-02T15:04") != closes || post.Body != "" {
		t.Fatal("a poll-only post with a closing time", post.Poll, err)
	}
	// Repeating the submission keeps one post; editing keeps the poll.
	if w := owner.form(t, "/posts", values, false); w.Code != http.StatusSeeOther || countRows(t, s, "SELECT count(*) FROM posts") != 1 {
		t.Fatal("a retried poll posted twice", w.Code)
	}
	if w := owner.form(t, fmt.Sprintf("/posts/%d/edit", id), url.Values{"body": {""}, "revision": {"1"}}, false); w.Code != http.StatusSeeOther {
		t.Fatal("a poll-only post could not be edited", w.Code, w.Body)
	}
	if n := countRows(t, s, "SELECT count(*) FROM poll_choices WHERE post_id=?", id); n != 2 {
		t.Fatal("editing changed the poll")
	}
	if !strings.Contains(owner.request("GET", fmt.Sprintf("/posts/%d/edit", id), nil, nil).Body.String(), "The poll and its votes stay as they are.") {
		t.Fatal("the edit form does not explain the poll stays")
	}
	for _, field := range []string{"poll_question", "poll_multiple"} {
		values := pollForm("q", "a\nb", false)
		values[field] = []string{"x", "y"}
		if w := owner.form(t, "/posts", values, false); w.Code != http.StatusBadRequest {
			t.Errorf("repeated %s: %d", field, w.Code)
		}
	}
	values = pollForm("q", "a\nb", false)
	values.Set("poll_multiple", "yes")
	if w := owner.form(t, "/posts", values, false); w.Code != http.StatusUnprocessableEntity {
		t.Error("odd poll_multiple accepted", w.Code)
	}
}

func TestPollsFollowPostsSuspensionAndExport(t *testing.T) {
	s, _, owner, alice := pollFixture(t)
	id := sharePoll(t, owner, pollForm("Picnic food?", "Bread\nFruit", true))
	castVote(t, alice, id, "1", "2")
	castVote(t, owner, id, "2")

	// Suspended members' votes leave the results, as their RSVPs do.
	if err := s.SetDisabled(t.Context(), 1, 2, true); err != nil {
		t.Fatal(err)
	}
	post, _ := s.Post(t.Context(), 1, id)
	if post.Poll.Voters != 1 || post.Poll.Choices[0].Votes != 0 {
		t.Fatalf("a suspended member's vote still counts: %+v", post.Poll)
	}
	if err := s.SetDisabled(t.Context(), 1, 2, false); err != nil {
		t.Fatal(err)
	}
	alice.cookies = map[string]*http.Cookie{} // suspension ended her sessions
	alice.signIn(t, "alice")

	// The export carries counts, your own vote, and nobody else's name.
	user, _ := s.User(t.Context(), 2)
	var out bytes.Buffer
	if err := s.writeAccountArchive(t.Context(), &out, user); err != nil {
		t.Fatal(err)
	}
	archive, _ := zip.NewReader(bytes.NewReader(out.Bytes()), int64(out.Len()))
	file, _ := archive.File[0].Open()
	var data accountArchive
	if err := json.NewDecoder(file).Decode(&data); err != nil {
		t.Fatal(err)
	}
	if len(data.PollVotes) != 1 || data.PollVotes[0].PostID != id || data.PollVotes[0].Question != "Picnic food?" || strings.Join(data.PollVotes[0].Choices, ",") != "Bread,Fruit" {
		t.Fatalf("exported votes: %+v", data.PollVotes)
	}
	owners, _ := s.User(t.Context(), 1)
	out.Reset()
	if err := s.writeAccountArchive(t.Context(), &out, owners); err != nil {
		t.Fatal(err)
	}
	archive, _ = zip.NewReader(bytes.NewReader(out.Bytes()), int64(out.Len()))
	file, _ = archive.File[0].Open()
	data = accountArchive{}
	if err := json.NewDecoder(file).Decode(&data); err != nil || len(data.Posts) != 1 || data.Posts[0].Poll == nil || data.Posts[0].Poll.Choices[1].Votes != 2 {
		t.Fatalf("the asker's export lacks the poll counts: %+v %v", data.Posts, err)
	}
	for _, choice := range data.Posts[0].Poll.Choices {
		if len(choice.Voters) != 0 {
			t.Fatal("the owner's export names who voted", choice.Voters)
		}
	}

	// Removing the post removes the poll, its choices and its votes.
	if w := owner.form(t, fmt.Sprintf("/posts/%d/delete", id), url.Values{"confirmation": {"delete"}}, false); w.Code != http.StatusSeeOther {
		t.Fatal("delete", w.Code)
	}
	for _, table := range []string{"post_polls", "poll_choices", "poll_votes"} {
		if n := countRows(t, s, "SELECT count(*) FROM "+table); n != 0 {
			t.Fatalf("%s kept %d rows after the post was removed", table, n)
		}
	}
	// Deleting a member row, which Folkweave itself never does, takes their votes too.
	second := sharePoll(t, owner, pollForm("Again?", "Yes\nNo", false))
	castVote(t, alice, second, "1")
	if _, err := s.db.Exec("DELETE FROM users WHERE id=2"); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, s, "SELECT count(*) FROM poll_votes WHERE user_id=2"); n != 0 {
		t.Fatal("a deleted member's votes stayed", n)
	}
}

func TestPollAPIContractAndRoutes(t *testing.T) {
	_, _, owner, alice := pollFixture(t)
	id := sharePoll(t, owner, pollForm("Lunch?", "Soup\nSalad", false))
	castVote(t, alice, id, "2")
	var post map[string]any
	if err := json.Unmarshal(alice.request("GET", fmt.Sprintf("/api/v1/posts/%d", id), nil, nil).Body.Bytes(), &post); err != nil {
		t.Fatal(err)
	}
	poll, _ := post["poll"].(map[string]any)
	if poll == nil || poll["question"] != "Lunch?" || poll["multiple"] != false || poll["closed"] != false || poll["voters"] != float64(1) || poll["closes_at"] != nil {
		t.Fatalf("poll JSON: %v", poll)
	}
	choices, _ := poll["choices"].([]any)
	second, _ := choices[1].(map[string]any)
	if len(choices) != 2 || second["label"] != "Salad" || second["position"] != float64(2) || second["votes"] != float64(1) || second["percent"] != float64(100) || second["selected"] != true {
		t.Fatalf("choice JSON: %v", choices)
	}
	if voters, _ := second["voters"].([]any); len(voters) != 1 || voters[0] != "Alice" {
		t.Fatal("voters not listed", second)
	}
	for _, path := range []string{"/vote", "/poll/close"} {
		if w := alice.request("GET", fmt.Sprintf("/posts/%d%s", id, path), nil, nil); w.Code != http.StatusMethodNotAllowed {
			t.Errorf("GET %s: %d", path, w.Code)
		}
	}
	anonymous := &testClient{app: owner.app, cookies: map[string]*http.Cookie{}}
	for _, path := range []string{fmt.Sprintf("/posts/%d/poll", id)} {
		if w := anonymous.request("GET", path, nil, map[string]string{"HX-Request": "true"}); w.Header().Get("HX-Redirect") != "/login" || strings.Contains(w.Body.String(), "Lunch?") {
			t.Errorf("signed-out visitor read %s", path)
		}
	}
	if w := owner.request("POST", fmt.Sprintf("/posts/%d/vote", id), url.Values{"choice": {"1"}}, nil); w.Code != http.StatusForbidden {
		t.Fatal("a vote without CSRF was accepted", w.Code)
	}
}

func TestPollSchemaAndAtomicVotes(t *testing.T) {
	s, _, owner, alice := pollFixture(t)
	id := sharePoll(t, owner, pollForm("Colour?", "Red\nBlue\nGreen", true))
	for name, statement := range map[string]string{
		"eleventh choice":       "INSERT INTO poll_choices(post_id,position,label) VALUES(?,11,'x')",
		"empty choice":          "INSERT INTO poll_choices(post_id,position,label) VALUES(?,4,'')",
		"long choice":           "INSERT INTO poll_choices(post_id,position,label) VALUES(?,4,'" + strings.Repeat("x", 121) + "')",
		"vote for no choice":    "INSERT INTO poll_votes(post_id,user_id,position) VALUES(?,1,9)",
		"second poll on a post": "INSERT INTO post_polls(post_id,question,multiple) VALUES(?,'q',0)",
		"long question":         "UPDATE post_polls SET question='" + strings.Repeat("q", 161) + "' WHERE post_id=?",
		"odd multiple":          "UPDATE post_polls SET multiple=2 WHERE post_id=?",
		"poll for no post":      "INSERT INTO post_polls(post_id,question,multiple) VALUES(?+1000,'q',0)",
		"vote by nobody":        "INSERT INTO poll_votes(post_id,user_id,position) VALUES(?,999,1)",
		"zero closing time":     "UPDATE post_polls SET closes_at=0 WHERE post_id=?",
	} {
		if _, err := s.db.Exec(statement, id); err == nil {
			t.Errorf("the schema accepted a %s", name)
		}
		_, _ = s.db.Exec("DELETE FROM poll_votes")
	}

	// A refused vote leaves the previous ballot whole.
	if err := s.votePoll(t.Context(), id, 2, []int{1, 2}); err != nil {
		t.Fatal(err)
	}
	if err := s.votePoll(t.Context(), id, 2, []int{3, 7}); err == nil {
		t.Fatal("a vote naming a missing choice was accepted")
	}
	if n := countRows(t, s, "SELECT count(*) FROM poll_votes WHERE user_id=2"); n != 2 {
		t.Fatal("a refused vote damaged the ballot", n)
	}

	// Concurrent votes by one member leave exactly one of the ballots.
	var group sync.WaitGroup
	ballots := [][]int{{1}, {2, 3}, {1, 2, 3}, {3}}
	for i := range 16 {
		group.Add(1)
		go func() {
			defer group.Done()
			_ = s.votePoll(t.Context(), id, 2, ballots[i%len(ballots)])
		}()
	}
	group.Wait()
	var got []int
	rows, err := s.db.Query("SELECT position FROM poll_votes WHERE user_id=2 ORDER BY position")
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var position int
		_ = rows.Scan(&position)
		got = append(got, position)
	}
	_ = rows.Close()
	matched := false
	for _, ballot := range ballots {
		matched = matched || fmt.Sprint(ballot) == fmt.Sprint(got)
	}
	if !matched {
		t.Fatalf("concurrent votes left a mixed ballot %v", got)
	}
	_ = alice
}

func TestSchemaNineAddsPollsOnUpgrade(t *testing.T) {
	dir := downgrade(t, 8, "DROP TABLE poll_votes", "DROP TABLE poll_choices", "DROP TABLE post_polls")
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.Check(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, s, "SELECT count(*) FROM sqlite_schema WHERE type='table' AND name IN ('post_polls','poll_choices','poll_votes')"); n != 3 {
		t.Fatalf("the upgrade made %d of the 3 poll tables", n)
	}
}
