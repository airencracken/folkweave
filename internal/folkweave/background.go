// SPDX-License-Identifier: AGPL-3.0-or-later

package folkweave

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
)

// backgroundWork runs jobs off the request path: at most a few at once, with
// a bounded number waiting, so a slow neighbour such as Imvault never holds
// up a member and a burst of posts cannot pile up unbounded goroutines.
type backgroundWork struct {
	ctx    context.Context
	cancel context.CancelFunc
	slots  chan struct{}
	limit  int

	mu      sync.Mutex
	idle    *sync.Cond
	pending int
	closed  bool
}

func newBackgroundWork(workers, limit int) *backgroundWork {
	ctx, cancel := context.WithCancel(context.Background())
	b := &backgroundWork{ctx: ctx, cancel: cancel, slots: make(chan struct{}, workers), limit: limit}
	b.idle = sync.NewCond(&b.mu)
	return b
}

// start queues job and reports whether it was accepted. It refuses work once
// stop has begun, or when limit jobs are already running or waiting.
func (b *backgroundWork) start(job func(context.Context)) bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	if b.closed || b.pending >= b.limit {
		b.mu.Unlock()
		return false
	}
	b.pending++
	b.mu.Unlock()
	go func() {
		defer b.finish()
		select {
		case b.slots <- struct{}{}:
			defer func() { <-b.slots }()
		case <-b.ctx.Done():
			return
		}
		if b.ctx.Err() != nil {
			return
		}
		defer func() {
			if failure := recover(); failure != nil {
				slog.Error("background job failed", "error", fmt.Sprint(failure))
			}
		}()
		job(b.ctx)
	}()
	return true
}

func (b *backgroundWork) finish() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.pending--
	if b.pending == 0 {
		b.idle.Broadcast()
	}
}

// wait returns once no job is running or waiting.
func (b *backgroundWork) wait() {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for b.pending > 0 {
		b.idle.Wait()
	}
}

// stop refuses new jobs and lets queued ones finish until ctx ends. Then it
// cancels whatever is left and waits for those jobs to return, so nothing
// touches the database after stop returns.
func (b *backgroundWork) stop(ctx context.Context) error {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	b.closed = true
	b.mu.Unlock()
	finished := make(chan struct{})
	go func() {
		b.wait()
		close(finished)
	}()
	select {
	case <-finished:
		b.cancel()
		return nil
	case <-ctx.Done():
		b.cancel()
		<-finished
		return ctx.Err()
	}
}
