//go:build integration

// These tests need a real Postgres. Run them with:
//
//	docker compose -f compose.test.yaml run --rm test
//	docker compose -f compose.test.yaml down -v
package town_test

import (
	"context"
	"log/slog"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"undo-town/internal/history"
	"undo-town/internal/recorder"
	"undo-town/internal/town"
)

// TestPauseStopsTheTownsfolk runs busy townsfolk and the real recorder, pauses them
// in the middle of it, and checks in the history that nothing of theirs was
// committed during the pause, while a change by hand still was.
func TestPauseStopsTheTownsfolk(t *testing.T) {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		t.Fatal("DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	db, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	sql := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	sql(`SELECT pg_drop_replication_slot(slot_name) FROM pg_replication_slots`)
	sql(`DROP PUBLICATION IF EXISTS ` + recorder.Publication)
	sql(`DROP SCHEMA IF EXISTS townsfolk CASCADE`)
	sql(`DROP SCHEMA public CASCADE`)
	sql(`CREATE SCHEMA public`)
	conn, err := recorder.Connect(ctx, url, "test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := town.Found(ctx, conn); err != nil {
		t.Fatal(err)
	}
	conn.Close(ctx)

	// A database that never had the switch has no pauses, and isn't paused.
	if got, err := town.Pauses(ctx, db, 10); err != nil || len(got) != 0 {
		t.Fatalf("pauses before the switch exists: %v, %v", got, err)
	}

	store, err := history.Open(t.TempDir(), history.Options{Everyday: town.Signature})
	if err != nil {
		t.Fatal(err)
	}
	rec := recorder.New(url, store, slog.New(slog.DiscardHandler))
	rctx, stopRecording := context.WithCancel(ctx)
	recorded := make(chan struct{})
	go func() { defer close(recorded); rec.Run(rctx) }()
	defer func() { stopRecording(); <-recorded; store.Close() }()

	// Busy townsfolk, so that some are always halfway through a transaction.
	defer town.Resume(context.Background(), db) // never leave the next test with a quiet town
	lctx, stopLiving := context.WithCancel(ctx)
	var living sync.WaitGroup
	living.Go(func() { town.Live(lctx, db, 300, slog.New(slog.DiscardHandler)) })
	defer func() { stopLiving(); living.Wait() }()

	// townsfolk lists the times of their records from seq on.
	townsfolk := func(from uint64) (times []time.Time, byHand int) {
		t.Helper()
		if err := store.Range(from, store.Last(), func(r *history.Record) error {
			switch {
			case r.Kind != history.Txn:
			case r.Label == town.Signature:
				times = append(times, r.Time)
			default:
				byHand++
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return times, byHand
	}
	until := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(30 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("timed out waiting for %s", what)
			}
		}
	}
	until("the townsfolk", func() bool { got, _ := townsfolk(1); return len(got) > 50 })

	for round := range 3 {
		began, err := town.Pause(ctx, db)
		if err != nil {
			t.Fatal(err)
		}
		if again, err := town.Pause(ctx, db); err != nil || !again.Equal(began) {
			t.Fatalf("pausing twice: %v, %v; want the first pause, %v", again, err, began)
		}
		mark := store.Last()
		time.Sleep(700 * time.Millisecond)
		// Somebody in psql is not one of the townsfolk.
		sql(`DELETE FROM trees WHERE id = (SELECT min(id) FROM trees)`)
		until("the DELETE by hand", func() bool { _, n := townsfolk(mark + 1); return n == 1 })
		time.Sleep(500 * time.Millisecond)
		after := store.Last()
		got, _ := townsfolk(1)
		for _, at := range got {
			if at.After(began) {
				t.Fatalf("round %d: a townsfolk change was committed at %v, after the pause began at %v", round, at, began)
			}
		}
		if err := town.Resume(ctx, db); err != nil {
			t.Fatal(err)
		}
		until("the townsfolk again", func() bool { got, _ := townsfolk(after + 1); return len(got) > 20 })

		list, err := town.Pauses(ctx, db, 10)
		if err != nil || len(list) != round+1 {
			t.Fatalf("round %d: pauses %v, %v", round, list, err)
		}
		last := list[len(list)-1]
		if !last.From.Equal(began) || last.To.IsZero() {
			t.Fatalf("round %d: the newest pause is %+v, began %v", round, last, began)
		}
		got, _ = townsfolk(after + 1)
		for _, at := range got {
			if at.Before(last.To) {
				t.Fatalf("round %d: a townsfolk change was committed at %v, before the pause ended at %v", round, at, last.To)
			}
		}
	}
	if err := town.Resume(ctx, db); err != nil {
		t.Fatal(err) // resuming when nobody is paused does nothing
	}
}
