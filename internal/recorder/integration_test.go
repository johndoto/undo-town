//go:build integration

// These tests need a real Postgres. Run them with:
//
//	docker compose -f compose.test.yaml run --rm test
//	docker compose -f compose.test.yaml down -v
package recorder

import (
	"context"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"undo-town/internal/history"
)

const testSchema = `
DROP SCHEMA public CASCADE; CREATE SCHEMA public;
CREATE TABLE parent (id bigint PRIMARY KEY, name text, big text);
CREATE TABLE child (a int, b text, parent_id bigint REFERENCES parent ON DELETE CASCADE, PRIMARY KEY (a, b));
CREATE TABLE odd (id int PRIMARY KEY, ok boolean, n numeric(12,4), f float8, at timestamptz, d interval,
	j jsonb, raw bytea, list text[], code char(5));
CREATE TABLE "Strange ""name""" ("the key" uuid PRIMARY KEY DEFAULT gen_random_uuid(), "select" text);
CREATE TABLE keyless (x int);
CREATE TABLE computed (id int PRIMARY KEY, twice int GENERATED ALWAYS AS (id * 2) STORED);
INSERT INTO computed VALUES (1);
INSERT INTO parent VALUES (1, 'first', repeat('x', 10)), (2, NULL, '');
INSERT INTO odd VALUES (1, true, 1.5, 0.1, '2024-02-29 12:00:00.123456+02', '1 year 2 days', '{"a": [1, null]}', '\x00ff', '{a,"b c",NULL}', 'ab');
INSERT INTO odd VALUES (2, false, 'NaN', 'Infinity', 'infinity', '-3 hours', 'null', '', '{}', '');
`

type lab struct {
	t     *testing.T
	ctx   context.Context
	url   string
	db    *pgxpool.Pool
	dir   string
	store *history.Store
	rec   *Recorder
	stop  func()
}

func newLab(t *testing.T) *lab {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		t.Fatal("DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	t.Cleanup(cancel)
	db, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	l := &lab{t: t, ctx: ctx, url: url, db: db, dir: t.TempDir()}
	l.sql(`SELECT pg_drop_replication_slot(slot_name) FROM pg_replication_slots`)
	l.sql(`DROP PUBLICATION IF EXISTS ` + Publication)
	l.sql(testSchema)
	l.start()
	t.Cleanup(func() { l.stop() })
	return l
}

func (l *lab) sql(q string, args ...any) {
	l.t.Helper()
	if _, err := l.db.Exec(l.ctx, q, args...); err != nil {
		l.t.Fatalf("%s: %v", q, err)
	}
}

// start opens the history and records in the background until stop is called.
func (l *lab) start() {
	l.t.Helper()
	store, err := history.Open(l.dir, history.Options{SegmentBytes: 64 << 10, SnapshotEvery: 200})
	if err != nil {
		l.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(l.ctx)
	done := make(chan struct{})
	rec := New(l.url, store, slog.New(slog.DiscardHandler))
	go func() {
		defer close(done)
		if err := rec.Run(ctx); err != nil {
			l.t.Errorf("recorder: %v", err)
		}
	}()
	l.store, l.rec = store, rec
	l.stop = sync.OnceFunc(func() { cancel(); <-done; store.Close() })
	l.until("recording", func() bool { return rec.Status().State == "recording" })
}

func (l *lab) until(what string, ok func() bool) {
	l.t.Helper()
	for end := time.Now().Add(30 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			l.t.Fatalf("timed out waiting for: %s (status %+v)", what, l.rec.Status())
		}
	}
}

// catchUp waits until everything committed so far has been stored, by committing
// one more change and waiting for that.
func (l *lab) catchUp() {
	l.t.Helper()
	mark := fmt.Sprint("mark ", rand.Int64())
	l.sql(`INSERT INTO "Strange ""name""" ("select") VALUES ($1)`, mark)
	l.until("the marker", func() bool {
		rs, err := l.store.List(0, 5, 0)
		if err != nil {
			l.t.Fatal(err)
		}
		for _, r := range rs {
			for _, c := range r.Changes {
				if len(c.New) == 2 && c.New[1].Text == mark {
					return true
				}
			}
		}
		return false
	})
}

// compare checks our copy against the real tables, value by value.
func (l *lab) compare() {
	l.t.Helper()
	conn, err := Connect(l.ctx, l.url, "test")
	if err != nil {
		l.t.Fatal(err)
	}
	defer hangUp(conn)
	tables, _, err := FindTables(l.ctx, conn)
	if err != nil {
		l.t.Fatal(err)
	}
	real := history.NewState("", tables)
	var snapshot string
	tx, err := l.db.BeginTx(l.ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		l.t.Fatal(err)
	}
	defer tx.Rollback(l.ctx)
	if err := tx.QueryRow(l.ctx, `SELECT pg_export_snapshot()`).Scan(&snapshot); err != nil {
		l.t.Fatal(err)
	}
	if err := copyTables(l.ctx, conn, snapshot, real); err != nil {
		l.t.Fatal(err)
	}
	if err := l.store.Mismatch(); err != nil {
		l.t.Error(err)
	}
	rebuilt, err := l.store.StateAt(l.store.Last())
	if err != nil {
		l.t.Fatal(err)
	}
	if len(real.Tables) != 4 {
		l.t.Fatalf("%d tables", len(real.Tables))
	}
	for name, want := range real.Tables {
		if got := rebuilt.Tables[name]; !reflect.DeepEqual(got.Rows, want.Rows) {
			l.t.Errorf("%s differs: %d rows rebuilt, %d in the database", name, len(got.Rows), len(want.Rows))
		}
	}
}

func (l *lab) newest() *history.Record {
	l.t.Helper()
	rs, err := l.store.List(0, 1, 0)
	if err != nil || len(rs) == 0 {
		l.t.Fatal(err)
	}
	return rs[0]
}

func TestEveryKindOfChange(t *testing.T) {
	l := newLab(t)
	l.compare() // the first copy alone
	if first, _ := l.store.Read(1); !strings.Contains(first.Note, "computed") || !strings.Contains(first.Note, "keyless") {
		t.Errorf("the first record should name the tables that are left out: %q", first.Note)
	}
	l.sql(`UPDATE computed SET id = 2`) // must still be allowed
	l.sql(`INSERT INTO odd SELECT 10, ok, n, f, at, d, j, raw, list, code FROM odd WHERE id = 1`)
	l.sql(`UPDATE odd SET ok = NOT ok, at = at + interval '1 microsecond', list = array_append(list, 'ü') WHERE id < 10`)
	// A value too big to sit in its row. Postgres leaves it out when it didn't change.
	l.sql(`INSERT INTO parent SELECT 3, 'big', string_agg(md5(g::text), '') FROM generate_series(1, 5000) g`)
	l.sql(`UPDATE parent SET name = 'still big' WHERE id = 3`)
	l.sql(`UPDATE parent SET id = 4 WHERE id = 3`)
	l.sql(`INSERT INTO child SELECT g, 'b', 4 FROM generate_series(1, 30) g`)
	l.sql(`INSERT INTO keyless VALUES (1)`)
	l.catchUp()
	l.compare()

	l.sql(`DELETE FROM parent WHERE id = 4`) // takes its children along
	l.until("the delete", func() bool { return len(l.newest().Changes) == 31 })

	tx, err := l.db.Begin(l.ctx)
	if err != nil {
		t.Fatal(err)
	}
	tx.Exec(l.ctx, `DELETE FROM parent`)
	tx.Rollback(l.ctx)
	before := l.store.Last()
	l.catchUp()
	if l.store.Last() != before+1 {
		t.Error("something that was rolled back got recorded")
	}

	l.sql(`INSERT INTO child VALUES (99, 'x', 1)`)
	l.sql(`TRUNCATE parent CASCADE`)
	l.until("the truncate", func() bool { c := l.newest().Changes; return len(c) == 2 && c[0].Op == history.Truncate })
	removed := map[string]int{}
	for _, c := range l.newest().Changes {
		removed[c.Table] = c.Removed
	}
	if removed["parent"] != 2 || removed["child"] != 1 {
		t.Errorf("counted %v", removed)
	}
	l.compare()
}

// Writers hammer the database while the recorder is stopped and started again and
// again. Afterwards every committed transaction must be there exactly once.
func TestRestartsLoseAndRepeatNothing(t *testing.T) {
	l := newLab(t)
	const writers, each = 4, 2500
	var wg sync.WaitGroup
	for w := range writers {
		wg.Go(func() {
			r := rand.New(rand.NewPCG(uint64(w), 9))
			for i := range each {
				id := 1000*(w+1) + r.IntN(50)
				err := pgx.BeginFunc(l.ctx, l.db, func(tx pgx.Tx) error {
					if _, err := tx.Exec(l.ctx, `SELECT pg_logical_emit_message(true, $1, $2)`, LabelPrefix, fmt.Sprintf("%d/%d", w, i)); err != nil {
						return err
					}
					if _, err := tx.Exec(l.ctx, `INSERT INTO parent VALUES ($1, $2, $3) ON CONFLICT (id) DO UPDATE SET name = excluded.name`, id, fmt.Sprint(i), strings.Repeat("z", r.IntN(300))); err != nil {
						return err
					}
					_, err := tx.Exec(l.ctx, `DELETE FROM parent WHERE id = $1`, 1000*(w+1)+r.IntN(50))
					return err
				})
				if err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	finished := make(chan struct{})
	go func() { wg.Wait(); close(finished) }()
	restarts := 0
	for running := true; running; restarts++ {
		select {
		case <-finished:
			running = false
		case <-time.After(40 * time.Millisecond):
		}
		l.stop()
		l.start()
	}
	l.catchUp()
	seen := map[string]int{}
	if err := l.store.Range(1, l.store.Last(), func(r *history.Record) error {
		if r.Label != "" {
			seen[r.Label]++
		}
		if r.Kind == history.Start && r.Gap {
			t.Errorf("an ordinary restart was taken for a gap: %s", r.Note)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for w := range writers {
		for i := range each {
			if n := seen[fmt.Sprintf("%d/%d", w, i)]; n != 1 {
				t.Errorf("transaction %d/%d was stored %d times", w, i, n)
			}
		}
	}
	l.compare()
	t.Logf("%d restarts during %d transactions", restarts, writers*each)
}

func TestNewColumnStopsTheTable(t *testing.T) {
	l := newLab(t)
	l.sql(`ALTER TABLE parent ADD COLUMN surprise int DEFAULT 5`)
	l.sql(`UPDATE parent SET surprise = 6`)
	l.sql(`INSERT INTO child VALUES (1, 'still recorded', 1)`)
	l.catchUp()
	l.store.View(func(st *history.State) {
		if !strings.Contains(st.Tables["parent"].Stopped, "surprise") {
			t.Errorf("parent: %q", st.Tables["parent"].Stopped)
		}
		if len(st.Tables["child"].Rows) != 1 {
			t.Error("the other tables should go on")
		}
	})
	l.stop()
	l.start()
	l.sql(`UPDATE parent SET surprise = 7`)
	l.catchUp()
	l.store.Range(1, l.store.Last(), func(r *history.Record) error {
		for _, c := range r.Changes {
			if c.Table == "parent" {
				t.Error("stored a change with an unknown shape")
			}
		}
		return nil
	})
}

// A renamed or moved table arrives under a name the recorder has never heard of.
// That has to be announced, also if it happened while the recorder was away.
func TestRenamedTableIsStopped(t *testing.T) {
	for name, c := range map[string]struct {
		away         bool
		alter, after string
		table, want  string
	}{
		"renamed":            {false, `ALTER TABLE parent RENAME TO elder`, `DELETE FROM elder WHERE id = 2`, "parent", `"elder"`},
		"renamed while away": {true, `ALTER TABLE parent RENAME TO elder`, `DELETE FROM elder WHERE id = 2`, "parent", `"elder"`},
		"truncated":          {false, `ALTER TABLE odd RENAME TO even`, `TRUNCATE even`, "odd", `"even"`},
		"moved":              {false, `DROP SCHEMA IF EXISTS attic CASCADE; CREATE SCHEMA attic; ALTER TABLE odd SET SCHEMA attic`, `DELETE FROM attic.odd`, "odd", `"attic"`},
		"name reused": {false, `ALTER TABLE parent RENAME TO elder; CREATE TABLE parent (id bigint PRIMARY KEY, name text, big text)`,
			`DELETE FROM elder WHERE id = 2`, "parent", `"elder"`},
	} {
		t.Run(name, func(t *testing.T) {
			l := newLab(t)
			l.sql(`INSERT INTO child VALUES (1, 'before', 1)`)
			l.catchUp()
			if c.away {
				l.stop()
			}
			l.sql(c.alter)
			l.sql(c.after)
			if c.away {
				l.start()
			}
			l.catchUp()
			check := func() {
				t.Helper()
				notes := 0
				if err := l.store.Range(1, l.store.Last(), func(r *history.Record) error {
					if r.Kind == history.Stopped {
						notes++
						if r.Table != c.table || !strings.Contains(r.Note, c.want) {
							t.Errorf("stopped %s: %q", r.Table, r.Note)
						}
					}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
				if notes != 1 {
					t.Errorf("announced %d times", notes)
				}
				l.store.View(func(st *history.State) {
					if !strings.Contains(st.Tables[c.table].Stopped, c.want) {
						t.Errorf("%s: stopped is %q", c.table, st.Tables[c.table].Stopped)
					}
				})
			}
			check()
			l.stop()
			l.start()
			l.sql(c.after)
			l.sql(`UPDATE child SET b = 'after'`)
			l.catchUp()
			check()
			l.store.View(func(st *history.State) {
				for _, row := range st.Tables["child"].Rows {
					if row[1].Text != "after" {
						t.Error("the other tables should go on")
					}
				}
			})
		})
	}
}

func TestLostSlotIsReportedAsAGap(t *testing.T) {
	l := newLab(t)
	l.sql(`INSERT INTO child VALUES (1, 'seen', 1)`)
	l.catchUp()
	l.stop()
	l.sql(`SELECT pg_drop_replication_slot($1)`, Slot)
	l.sql(`INSERT INTO child VALUES (2, 'missed', 1)`)
	l.start()
	if g := l.store.LastGap(); g == nil || !strings.Contains(g.Note, "slot") {
		t.Fatalf("gap: %+v", g)
	}
	l.sql(`INSERT INTO child VALUES (3, 'seen again', 1)`)
	l.catchUp()
	l.compare()
}
