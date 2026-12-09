// SPDX-License-Identifier: AGPL-3.0-or-later

package folkweave

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// gate holds Imvault's summary replies until the test lets them through.
type gate struct {
	entered  chan struct{}
	release  chan struct{}
	once     sync.Once
	inFlight atomic.Int64
	most     atomic.Int64
}

// holdSummaries makes the fake Imvault wait at the gate before each summary.
// Replies then continue as usual, with the title the fake had when the
// request arrived.
func holdSummaries(t *testing.T, imvault *fakeImvault) *gate {
	t.Helper()
	g := &gate{entered: make(chan struct{}, 64), release: make(chan struct{})}
	// Open the gate before the fake server closes, so no handler is stuck.
	t.Cleanup(g.open)
	imvault.set(func(f *fakeImvault) {
		f.summary = func(http.ResponseWriter) bool {
			now := g.inFlight.Add(1)
			for {
				most := g.most.Load()
				if now <= most || g.most.CompareAndSwap(most, now) {
					break
				}
			}
			g.entered <- struct{}{}
			<-g.release
			g.inFlight.Add(-1)
			return false
		}
	})
	return g
}

func (g *gate) open() { g.once.Do(func() { close(g.release) }) }

func (g *gate) await(t *testing.T, n int) {
	t.Helper()
	for range n {
		select {
		case <-g.entered:
		case <-time.After(5 * time.Second):
			t.Fatal("Folkweave did not ask Imvault")
		}
	}
}

func editPost(t *testing.T, c *testClient, s *Store, id int64, body string) {
	t.Helper()
	post, err := s.Post(t.Context(), 1, id)
	if err != nil {
		t.Fatal(err)
	}
	if w := c.form(t, fmt.Sprintf("/posts/%d/edit", id), url.Values{"body": {body}, "revision": {fmt.Sprint(post.Revision)}}, false); w.Code != http.StatusSeeOther {
		t.Fatalf("edit: %d %s", w.Code, w.Body)
	}
}

func cardTitle(t *testing.T, s *Store, id int64) string {
	t.Helper()
	var title string
	if err := s.db.QueryRow("SELECT coalesce((SELECT title FROM album_cards WHERE post_id=?),'')", id).Scan(&title); err != nil {
		t.Fatal(err)
	}
	return title
}

func TestPostingReturnsBeforeImvaultAnswers(t *testing.T) {
	s, app, owner, imvault := albumFixture(t)
	held := holdSummaries(t, imvault)
	owner.async = true
	posted := make(chan int, 1)
	csrf := owner.csrf(t)
	go func() {
		w := owner.request("POST", "/posts", url.Values{"body": {"Lake photos " + imvault.link()}, "submission": {testKey()}, "csrf": {csrf}}, nil)
		posted <- w.Code
	}()
	select {
	case code := <-posted:
		if code != http.StatusSeeOther {
			t.Fatal("post", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("posting waited for Imvault")
	}
	held.await(t, 1)
	if countRows(t, s, "SELECT count(*) FROM album_cards") != 0 {
		t.Fatal("a card appeared before Imvault answered")
	}
	held.open()
	app.background.wait()
	if countRows(t, s, "SELECT count(*) FROM album_cards") != 1 {
		t.Fatal("the background fetch saved no card")
	}
}

func TestAStaleAlbumFetchNeverOverwritesAnEdit(t *testing.T) {
	t.Run("link removed while fetching", func(t *testing.T) {
		s, app, owner, imvault := albumFixture(t)
		held := holdSummaries(t, imvault)
		owner.async = true
		id := postBody(t, owner, imvault.link())
		held.await(t, 1)
		editPost(t, owner, s, id, "Changed my mind, no album.")
		held.open()
		app.background.wait()
		if n := countRows(t, s, "SELECT count(*) FROM album_cards"); n != 0 {
			t.Fatal("a stale fetch brought back a card for a removed link")
		}
	})
	t.Run("link fetched again while fetching", func(t *testing.T) {
		s, app, owner, imvault := albumFixture(t)
		imvault.set(func(f *fakeImvault) { f.title = "Old title" })
		var calls atomic.Int64
		release := make(chan struct{})
		t.Cleanup(func() {
			select {
			case <-release:
			default:
				close(release)
			}
		})
		entered := make(chan struct{}, 2)
		imvault.set(func(f *fakeImvault) {
			f.summary = func(http.ResponseWriter) bool {
				if calls.Add(1) == 1 {
					entered <- struct{}{}
					<-release
				}
				return false
			}
		})
		owner.async = true
		id := postBody(t, owner, imvault.link())
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			t.Fatal("no fetch")
		}
		imvault.set(func(f *fakeImvault) { f.title = "New title" })
		editPost(t, owner, s, id, "Same album, new words "+imvault.link())
		// The newer fetch finishes first; then the old one is let through.
		for deadline := time.Now().Add(5 * time.Second); cardTitle(t, s, id) != "New title"; {
			if time.Now().After(deadline) {
				t.Fatal("the newer fetch saved no card")
			}
			time.Sleep(5 * time.Millisecond)
		}
		close(release)
		app.background.wait()
		if title := cardTitle(t, s, id); title != "New title" {
			t.Fatalf("a stale fetch overwrote the card with %q", title)
		}
	})
	t.Run("sweep racing an edit", func(t *testing.T) {
		s, app, owner, imvault := albumFixture(t)
		id := postBody(t, owner, imvault.link())
		if _, err := s.db.Exec("UPDATE album_cards SET checked_at=1"); err != nil {
			t.Fatal(err)
		}
		held := holdSummaries(t, imvault)
		swept := make(chan error, 1)
		go func() { swept <- app.SweepAlbumCards(context.Background()) }()
		held.await(t, 1)
		editPost(t, owner, s, id, "No more album.")
		held.open()
		if err := <-swept; err != nil {
			t.Fatal(err)
		}
		if countRows(t, s, "SELECT count(*) FROM album_cards") != 0 {
			t.Fatal("the sweep restored the card of a link the post no longer has")
		}
	})
}

func TestAlbumFetchesRunAFewAtATime(t *testing.T) {
	s, app, owner, imvault := albumFixture(t)
	held := holdSummaries(t, imvault)
	owner.async = true
	for i := range 6 {
		postBody(t, owner, fmt.Sprintf("Album %d %s", i, imvault.link()))
	}
	held.await(t, albumFetchWorkers)
	select {
	case <-held.entered:
		t.Fatal("more than the worker limit asked Imvault at once")
	case <-time.After(100 * time.Millisecond):
	}
	held.open()
	app.background.wait()
	if most := held.most.Load(); most != albumFetchWorkers {
		t.Fatalf("%d fetches ran at once, want %d", most, albumFetchWorkers)
	}
	if n := countRows(t, s, "SELECT count(*) FROM album_cards"); n != 6 {
		t.Fatalf("%d of 6 posts got cards", n)
	}
}

func TestShutdownFinishesOrCancelsAlbumFetches(t *testing.T) {
	t.Run("lets a fetch finish within the deadline", func(t *testing.T) {
		s, app, owner, imvault := albumFixture(t)
		held := holdSummaries(t, imvault)
		owner.async = true
		postBody(t, owner, imvault.link())
		held.await(t, 1)
		done := make(chan error, 1)
		go func() { done <- app.Shutdown(context.Background()) }()
		held.open()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if countRows(t, s, "SELECT count(*) FROM album_cards") != 1 {
			t.Fatal("shutdown dropped a fetch that finished in time")
		}
	})
	t.Run("cancels at the deadline and refuses new work", func(t *testing.T) {
		s, app, owner, imvault := albumFixture(t)
		holdSummaries(t, imvault)
		owner.async = true
		postBody(t, owner, imvault.link())
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		if err := app.Shutdown(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal("shutdown did not report the cut-off fetch", err)
		}
		app.background.wait() // returns at once: nothing is left running
		before := imvault.requests.Load()
		owner.async = false
		postBody(t, owner, "after shutdown "+imvault.link())
		if imvault.requests.Load() != before || countRows(t, s, "SELECT count(*) FROM album_cards") != 0 {
			t.Fatal("work started after shutdown")
		}
		if err := app.Shutdown(context.Background()); err != nil {
			t.Fatal("a second shutdown failed", err)
		}
	})
}

func TestBackgroundWorkLimitsAndRecovers(t *testing.T) {
	work := newBackgroundWork(1, 3)
	release := make(chan struct{})
	var ran atomic.Int64
	for i := range 4 {
		accepted := work.start(func(context.Context) { <-release; ran.Add(1) })
		if accepted != (i < 3) {
			t.Fatalf("job %d accepted=%v with a queue of 3", i, accepted)
		}
	}
	close(release)
	work.wait()
	if ran.Load() != 3 {
		t.Fatal("jobs ran", ran.Load())
	}
	if !work.start(func(context.Context) { panic("boom") }) {
		t.Fatal("refused a job with room")
	}
	work.wait() // a panicking job still counts as finished
	if err := work.stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if work.start(func(context.Context) {}) {
		t.Fatal("accepted a job after stop")
	}
	var none *backgroundWork
	if none.start(func(context.Context) {}) || none.stop(context.Background()) != nil {
		t.Fatal("a missing worker pool accepted work")
	}
	none.wait()
}

// Property: whatever order edits and fetch results arrive in, a card is
// saved only for the post's current revision, and a stale delete keeps it.
func TestAlbumCardRevisionProperty(t *testing.T) {
	s := testStore(t)
	id, err := s.CreatePost(testContext, 1, "start", testKey(), nil)
	if err != nil {
		t.Fatal(err)
	}
	random := rand.New(rand.NewSource(11))
	revision, saved := int64(1), ""
	for step := range 300 {
		switch random.Intn(3) {
		case 0:
			if err := s.EditPost(testContext, 1, id, revision, fmt.Sprint("edit ", step)); err != nil {
				t.Fatal(err)
			}
			revision++
		case 1:
			at := revision - int64(random.Intn(3))
			title := fmt.Sprint("card ", step)
			err := s.SaveAlbumCard(testContext, id, at, AlbumCard{URL: "https://x.test/s/y", Title: title, ExpiresAt: time.Now().Add(time.Hour)}, [][]byte{{1}}, time.Now())
			switch {
			case at == revision && err == nil:
				saved = title
			case at != revision && errors.Is(err, errAlbumStale):
			default:
				t.Fatalf("step %d: save at %d with post at %d: %v", step, at, revision, err)
			}
		default:
			at := revision - int64(random.Intn(2))
			if err := s.DeleteAlbumCard(testContext, id, at); err != nil {
				t.Fatal(err)
			}
			if at == revision {
				saved = ""
			}
		}
		if got := cardTitle(t, s, id); got != saved {
			t.Fatalf("step %d: card %q, want %q", step, got, saved)
		}
	}
	if err := s.SaveAlbumCard(testContext, id+100, 1, AlbumCard{URL: "u", Title: "t", ExpiresAt: time.Now().Add(time.Hour)}, nil, time.Now()); err == nil {
		t.Fatal("saved a card for no post")
	}
}
