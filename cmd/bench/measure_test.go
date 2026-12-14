package main

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"undo-town/internal/bench"
)

// slowCommit stands in for Writer.Do: every transaction takes a while, and one
// whose context ends before it is done gets no answer to its COMMIT, as with a
// real connection.
func slowCommit(took time.Duration) func(context.Context, *bench.Writer) (int, bench.Outcome, time.Duration) {
	return func(ctx context.Context, _ *bench.Writer) (int, bench.Outcome, time.Duration) {
		select {
		case <-ctx.Done():
			return 3, bench.Unsure, took
		case <-time.After(took):
			return 3, bench.Committed, took
		}
	}
}

// Ending a phase must not cut short the transactions the writers are in the
// middle of. When it did, their COMMITs went unanswered, were counted as
// committed, and the measurements waited for changes that had never happened.
func TestEndingAPhaseLetsTransactionsFinish(t *testing.T) {
	ws := make([]*bench.Writer, 4)
	for i := range ws {
		ws[i] = &bench.Writer{}
	}
	for _, rate := range []float64{0, 400} {
		load := writePhase(t.Context(), ws, rate, func(d time.Duration) bool { return d >= 150*time.Millisecond }, slowCommit(30*time.Millisecond))
		if load.unsure != 0 || load.refused != 0 {
			t.Errorf("rate %v: %d unanswered and %d refused, want none", rate, load.unsure, load.refused)
		}
		if load.txns == 0 || load.changes != 3*load.txns || len(load.commits) != load.txns {
			t.Errorf("rate %v: %d transactions, %d changes, %d commit times", rate, load.txns, load.changes, len(load.commits))
		}
	}
}

// What got no answer may never have happened, so the recorder isn't asked to
// have it.
func TestUnansweredChangesAreNotWaitedFor(t *testing.T) {
	ws := []*bench.Writer{{}, {}}
	var n atomic.Int64
	load := writePhase(t.Context(), ws, 0, func(time.Duration) bool { return n.Load() >= 40 },
		func(context.Context, *bench.Writer) (int, bench.Outcome, time.Duration) {
			time.Sleep(time.Millisecond)
			switch n.Add(1) % 4 {
			case 0:
				return 5, bench.Unsure, time.Millisecond
			case 1:
				return 0, bench.RolledBack, 0
			}
			return 2, bench.Committed, time.Millisecond
		})
	if load.txns+load.unsure+load.refused != int(n.Load()) {
		t.Fatalf("%d+%d+%d counted of %d", load.txns, load.unsure, load.refused, n.Load())
	}
	if load.unsure == 0 || load.changes != 2*load.txns {
		t.Errorf("%d committed with %d changes, %d unanswered: unanswered rows must not be in the changes", load.txns, load.changes, load.unsure)
	}
}

// When the whole run is stopped, a transaction may be cut short; that is the
// only time.
func TestStoppingTheRunCutsTransactionsShort(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(100*time.Millisecond, cancel)
	done := make(chan phaseLoad)
	go func() {
		done <- writePhase(ctx, []*bench.Writer{{}}, 0, func(time.Duration) bool { return false }, slowCommit(time.Hour))
	}()
	select {
	case load := <-done:
		if load.unsure != 1 {
			t.Errorf("%d unanswered, want the one cut short", load.unsure)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the phase didn't end when the run was stopped")
	}
}
