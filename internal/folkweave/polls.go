// SPDX-License-Identifier: AGPL-3.0-or-later

package folkweave

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Polls follow Witmoot's design: a question with two to ten choices, single
// or multiple answers, an optional closing time, early closing by the person
// who asked or an owner, and results that name who chose what.
const (
	maxPollChoices    = 10
	pollQuestionLimit = 160
	pollChoiceLimit   = 120
	pollHorizon       = 2 * 365 * 24 * time.Hour
)

var (
	errPollClosed = errors.New("this poll is closed")
	errPollChoice = errors.New("choose from this poll's answers")
)

// pollDraft is what the member typed, kept to refill the form after an error.
type pollDraft struct {
	Question, Choices, Closes string
	Multiple                  bool
}

func (d pollDraft) Started() bool {
	return d.Question != "" || d.Choices != "" || d.Closes != "" || d.Multiple
}

type pollSpec struct {
	Question string
	Choices  []string
	Multiple bool
	// ClosesAt is zero for a poll that stays open until someone closes it.
	ClosesAt time.Time
}

// Poll is a post's poll as one viewer sees it.
type Poll struct {
	Question string       `json:"question"`
	Multiple bool         `json:"multiple"`
	ClosesAt *time.Time   `json:"closes_at,omitempty"`
	Closed   bool         `json:"closed"`
	Choices  []PollChoice `json:"choices"`
	// Voters counts people; in a multiple-choice poll it is the base of
	// each percentage.
	Voters int  `json:"voters"`
	Voted  bool `json:"-"`
}

type PollChoice struct {
	Position int    `json:"position"`
	Label    string `json:"label"`
	Votes    int    `json:"votes"`
	Percent  int    `json:"percent"`
	// Selected is the viewer's own vote.
	Selected bool `json:"selected"`
	// Voters names who chose this answer: votes are not anonymous.
	Voters []string `json:"voters,omitempty"`
}

// VoterList names the members who chose this answer, for display.
func (c PollChoice) VoterList() string { return strings.Join(c.Voters, ", ") }

func pollFields(form url.Values) (pollDraft, error) {
	var values [4]string
	for i, field := range []string{"poll_question", "poll_choices", "poll_closes", "poll_multiple"} {
		if len(form[field]) > 1 {
			return pollDraft{}, ErrInvalid
		}
		values[i] = form.Get(field)
	}
	if values[3] != "" && values[3] != "1" {
		return pollDraft{}, ErrInvalid
	}
	return pollDraft{Question: strings.TrimSpace(values[0]), Choices: strings.TrimSpace(values[1]), Closes: strings.TrimSpace(values[2]), Multiple: values[3] == "1"}, nil
}

// parsePoll checks a draft. An untouched draft is no poll. Closing times are
// read in the member's time zone and must fall within the next two years.
func parsePoll(draft pollDraft, zone string, now time.Time) (*pollSpec, error) {
	if !draft.Started() {
		return nil, nil
	}
	if !validPollLine(draft.Question, pollQuestionLimit) {
		return nil, fmt.Errorf("give the poll a question of up to 160 characters: %w", ErrInvalid)
	}
	poll := &pollSpec{Question: draft.Question, Multiple: draft.Multiple}
	if len(draft.Choices) > maxPollChoices*(pollChoiceLimit*4+2) {
		return nil, fmt.Errorf("use two to ten choices of up to 120 characters each: %w", ErrInvalid)
	}
	for line := range strings.SplitSeq(draft.Choices, "\n") {
		choice := strings.TrimSpace(line)
		if choice == "" {
			continue
		}
		if !validPollLine(choice, pollChoiceLimit) || len(poll.Choices) == maxPollChoices {
			return nil, fmt.Errorf("use two to ten choices of up to 120 characters each: %w", ErrInvalid)
		}
		for _, prior := range poll.Choices {
			if strings.EqualFold(prior, choice) {
				return nil, fmt.Errorf("each choice in a poll must be different: %w", ErrInvalid)
			}
		}
		poll.Choices = append(poll.Choices, choice)
	}
	if len(poll.Choices) < 2 {
		return nil, fmt.Errorf("add at least two choices to the poll: %w", ErrInvalid)
	}
	if draft.Closes != "" {
		location, err := time.LoadLocation(zone)
		if err != nil {
			return nil, ErrInvalid
		}
		at, err := parseEventTime(draft.Closes, location)
		if err != nil || !at.After(now) || at.After(now.Add(pollHorizon)) {
			return nil, fmt.Errorf("choose a closing time in the next two years, or leave it empty: %w", ErrInvalid)
		}
		poll.ClosesAt = at.UTC()
	}
	return poll, nil
}

func validPollLine(text string, limit int) bool {
	return text != "" && validText(text, limit, false) && !strings.ContainsFunc(text, unicode.IsControl)
}

func (p *pollSpec) fingerprint() []byte {
	if p == nil {
		return nil
	}
	return fmt.Appendf(nil, "%q|%v|%d|%q", p.Question, p.Multiple, p.ClosesAt.UnixMilli(), p.Choices)
}

func addPoll(ctx context.Context, tx *sql.Tx, postID int64, spec *pollSpec) error {
	if spec == nil {
		return nil
	}
	var closes any
	if !spec.ClosesAt.IsZero() {
		closes = spec.ClosesAt.UnixMilli()
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO post_polls(post_id,question,multiple,closes_at) VALUES(?,?,?,?)", postID, spec.Question, spec.Multiple, closes); err != nil {
		return err
	}
	for i, choice := range spec.Choices {
		if _, err := tx.ExecContext(ctx, "INSERT INTO poll_choices(post_id,position,label) VALUES(?,?,?)", postID, i+1, choice); err != nil {
			return err
		}
	}
	return nil
}

// pollPercents shares base among counts. A single-choice poll uses the
// largest remainder method so the shares add up to exactly 100. A
// multiple-choice poll rounds each answer's share of voters on its own, so
// its shares can add up to more than 100.
func pollPercents(counts []int, base int, multiple bool) []int {
	percents := make([]int, len(counts))
	if base <= 0 {
		return percents
	}
	if multiple {
		for i, count := range counts {
			percents[i] = (count*200 + base) / (2 * base)
		}
		return percents
	}
	remainders := make([]int, len(counts))
	given := 0
	for i, count := range counts {
		percents[i] = count * 100 / base
		remainders[i] = count * 100 % base
		given += percents[i]
	}
	for ; given < 100; given++ {
		best := -1
		for i, remainder := range remainders {
			if remainder > 0 && (best < 0 || remainder > remainders[best]) {
				best = i
			}
		}
		if best < 0 {
			break
		}
		percents[best]++
		remainders[best] = 0
	}
	return percents
}

// polls loads the polls of the posts in ids, a JSON array, as viewer sees
// them: three queries however many posts there are, and one when none of
// them has a poll. Suspended members' votes are left out, as their RSVPs are.
func (s *Store) polls(ctx context.Context, viewer int64, ids string, now time.Time) (map[int64]*Poll, error) {
	polls := map[int64]*Poll{}
	rows, err := s.db.QueryContext(ctx, `SELECT post_id,question,multiple,closes_at,closed FROM post_polls
 WHERE post_id IN (SELECT value FROM json_each(?))`, ids)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		var poll Poll
		var closes sql.NullInt64
		var closed bool
		if err := rows.Scan(&id, &poll.Question, &poll.Multiple, &closes, &closed); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if closes.Valid {
			at := time.UnixMilli(closes.Int64).UTC()
			poll.ClosesAt = &at
		}
		poll.Closed = closed || closes.Valid && closes.Int64 <= now.UnixMilli()
		poll.Choices = []PollChoice{}
		polls[id] = &poll
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil || len(polls) == 0 {
		return polls, err
	}
	rows, err = s.db.QueryContext(ctx, `SELECT post_id,position,label FROM poll_choices
 WHERE post_id IN (SELECT value FROM json_each(?)) ORDER BY post_id,position`, ids)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		var choice PollChoice
		if err := rows.Scan(&id, &choice.Position, &choice.Label); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if poll := polls[id]; poll != nil {
			poll.Choices = append(poll.Choices, choice)
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	type ballot struct {
		post, voter int64
		position    int
	}
	rows, err = s.db.QueryContext(ctx, `SELECT v.post_id,v.position,v.user_id,u.name FROM poll_votes v JOIN users u ON u.id=v.user_id
 WHERE v.post_id IN (SELECT value FROM json_each(?)) AND u.disabled=0 ORDER BY u.name COLLATE NOCASE,u.id`, ids)
	if err != nil {
		return nil, err
	}
	voters := map[int64]map[int64]bool{}
	for rows.Next() {
		var b ballot
		var name string
		if err := rows.Scan(&b.post, &b.position, &b.voter, &name); err != nil {
			_ = rows.Close()
			return nil, err
		}
		poll := polls[b.post]
		if poll == nil || b.position < 1 || b.position > len(poll.Choices) || poll.Choices[b.position-1].Position != b.position {
			continue
		}
		choice := &poll.Choices[b.position-1]
		choice.Votes++
		choice.Voters = append(choice.Voters, name)
		if b.voter == viewer && viewer != 0 {
			choice.Selected, poll.Voted = true, true
		}
		if voters[b.post] == nil {
			voters[b.post] = map[int64]bool{}
		}
		voters[b.post][b.voter] = true
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	for id, poll := range polls {
		poll.Voters = len(voters[id])
		counts := make([]int, len(poll.Choices))
		total := 0
		for i, choice := range poll.Choices {
			counts[i] = choice.Votes
			total += choice.Votes
		}
		base := total
		if poll.Multiple {
			base = poll.Voters
		}
		for i, percent := range pollPercents(counts, base, poll.Multiple) {
			poll.Choices[i].Percent = percent
		}
	}
	return polls, nil
}

// postPoll returns one post's poll and author, or sql.ErrNoRows.
func (s *Store) postPoll(ctx context.Context, viewer, id int64) (Post, error) {
	post := Post{ID: id}
	if err := s.db.QueryRowContext(ctx, "SELECT u.id,u.name,u.username,u.role FROM posts p JOIN users u ON u.id=p.user_id WHERE p.id=?", id).Scan(&post.Author.ID, &post.Author.Name, &post.Author.Username, &post.Author.Role); err != nil {
		return post, err
	}
	polls, err := s.polls(ctx, viewer, fmt.Sprintf("[%d]", id), time.Now())
	if err != nil {
		return post, err
	}
	if post.Poll = polls[id]; post.Poll == nil {
		return post, sql.ErrNoRows
	}
	return post, nil
}

type pollState struct {
	author           int64
	closed, multiple bool
}

func openPoll(ctx context.Context, tx *sql.Tx, post int64, now time.Time) (pollState, error) {
	var state pollState
	var closes sql.NullInt64
	err := tx.QueryRowContext(ctx, "SELECT p.user_id,pp.closed,pp.multiple,pp.closes_at FROM post_polls pp JOIN posts p ON p.id=pp.post_id WHERE pp.post_id=?", post).
		Scan(&state.author, &state.closed, &state.multiple, &closes)
	state.closed = state.closed || closes.Valid && closes.Int64 <= now.UnixMilli()
	return state, err
}

// votePoll replaces actor's ballot with choices in one transaction, so a
// changed vote never counts twice and a refused vote leaves the old one.
func (s *Store) votePoll(ctx context.Context, post, actor int64, choices []int) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := requireUser(ctx, tx, actor, false); err != nil {
		return err
	}
	poll, err := openPoll(ctx, tx, post, time.Now())
	if err != nil {
		return err
	}
	if poll.closed {
		return errPollClosed
	}
	if len(choices) == 0 || len(choices) > maxPollChoices || !poll.multiple && len(choices) != 1 {
		return errPollChoice
	}
	seen := map[int]bool{}
	for _, choice := range choices {
		if seen[choice] {
			return errPollChoice
		}
		seen[choice] = true
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM poll_votes WHERE post_id=? AND user_id=?", post, actor); err != nil {
		return err
	}
	for _, choice := range choices {
		result, err := tx.ExecContext(ctx, `INSERT INTO poll_votes(post_id,user_id,position)
 SELECT post_id,?,position FROM poll_choices WHERE post_id=? AND position=?`, actor, post, choice)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil {
			return err
		} else if n != 1 {
			return errPollChoice
		}
	}
	return tx.Commit()
}

// closePoll lets the person who asked, or an owner, close a poll early. A
// closed poll keeps its results.
func (s *Store) closePoll(ctx context.Context, post, actor int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := requireUser(ctx, tx, actor, false); err != nil {
		return err
	}
	poll, err := openPoll(ctx, tx, post, time.Now())
	if err != nil {
		return err
	}
	if poll.author != actor {
		if err := requireUser(ctx, tx, actor, true); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, "UPDATE post_polls SET closed=1 WHERE post_id=?", post); err != nil {
		return err
	}
	return tx.Commit()
}

func canClosePoll(u *User, p Post) bool {
	return u != nil && p.Poll != nil && !p.Poll.Closed && (u.ID == p.Author.ID || u.Owner())
}

func (a *App) vote(w http.ResponseWriter, r *http.Request) {
	id, err := routeID(r)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	values := r.PostForm["choice"]
	if len(values) == 0 || len(values) > maxPollChoices {
		a.pollError(w, r, errPollChoice)
		return
	}
	choices := make([]int, 0, len(values))
	for _, value := range values {
		choice, err := strconv.Atoi(value)
		if err != nil || choice < 1 || choice > maxPollChoices || strconv.Itoa(choice) != value {
			a.pollError(w, r, errPollChoice)
			return
		}
		choices = append(choices, choice)
	}
	a.afterPollChange(w, r, id, a.store.votePoll(r.Context(), id, state(r).User.ID, choices))
}

func (a *App) closePollEarly(w http.ResponseWriter, r *http.Request) {
	id, err := routeID(r)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	a.afterPollChange(w, r, id, a.store.closePoll(r.Context(), id, state(r).User.ID))
}

func (a *App) pollError(w http.ResponseWriter, r *http.Request, err error) {
	status := http.StatusBadRequest
	if errors.Is(err, errPollClosed) {
		status = http.StatusConflict
	}
	a.problems.Write(w, r, status, sentence(err.Error()), nil)
}

// afterPollChange answers a vote or a close: the redrawn poll for HTMX, or a
// redirect back to the poll for a plain form.
func (a *App) afterPollChange(w http.ResponseWriter, r *http.Request, id int64, err error) {
	switch {
	case errors.Is(err, errPollClosed) || errors.Is(err, errPollChoice):
		a.pollError(w, r, err)
		return
	case err != nil:
		a.fail(w, r, err)
		return
	}
	if r.Header.Get("HX-Request") != "true" {
		a.redirect(w, r, readingLink(fmt.Sprintf("/posts/%d#poll-%d", id, id), postReturn(r.URL.Query()).URL))
		return
	}
	post, err := a.store.postPoll(r.Context(), state(r).viewerID(), id)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	a.partial(w, r, http.StatusOK, "poll", Page{Post: post})
}

// pollResults serves the results on their own so open pages can refresh the
// counts. Status 286 tells HTMX to stop asking once the poll is gone.
func (a *App) pollResults(w http.ResponseWriter, r *http.Request) {
	id, err := routeID(r)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	if r.Header.Get("HX-Request") != "true" {
		a.redirect(w, r, fmt.Sprintf("/posts/%d#poll-%d", id, id))
		return
	}
	post, err := a.store.postPoll(r.Context(), state(r).viewerID(), id)
	if errors.Is(err, sql.ErrNoRows) {
		w.WriteHeader(286)
		return
	}
	if err != nil {
		a.fail(w, r, err)
		return
	}
	a.partial(w, r, http.StatusOK, "poll-results", Page{Post: post})
}
