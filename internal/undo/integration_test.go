//go:build integration

// These tests need a real Postgres. Run them with:
//
//	docker compose -f compose.test.yaml run --rm test
//	docker compose -f compose.test.yaml down -v
package undo

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"undo-town/internal/describe"
	"undo-town/internal/history"
	"undo-town/internal/recorder"
	"undo-town/internal/town"
)

// lab is the whole thing: the town in Postgres, a running recorder and an Undoer.
type lab struct {
	t     *testing.T
	ctx   context.Context
	url   string
	conn  *pgx.Conn
	store *history.Store
	undo  *Undoer
}

// extra has the kinds of column and key that the town doesn't.
const extra = `
CREATE TABLE odd (id int GENERATED ALWAYS AS IDENTITY PRIMARY KEY, ok boolean, n numeric(12,4), f float8, at timestamptz,
	d interval, j jsonb, raw bytea, list text[], code char(5), "say ""hi""" text);
INSERT INTO odd (ok, n, f, at, d, j, raw, list, code, "say ""hi""") VALUES
	(true, 1.5, 0.1, '2024-02-29 12:00:00.123456+02', '1 year 2 days', '{"a": [1, null]}', '\x00ff', '{a,"b c",NULL}', 'ab', NULL),
	(false, 'NaN', 'Infinity', 'infinity', '-3 hours', 'null', '', '{}', '', 'it''s');
CREATE TABLE staff (id int PRIMARY KEY, boss int REFERENCES staff, desk int UNIQUE CHECK (desk < 100));
INSERT INTO staff VALUES (1, NULL, 1), (2, 1, 2), (3, 2, 3), (4, 3, 4);
CREATE TABLE pair (a int, b text, boss int REFERENCES staff ON UPDATE CASCADE, PRIMARY KEY (a, b));
INSERT INTO pair VALUES (1, 'x', 1), (1, 'y', 4);
`

func newLab(t *testing.T) *lab {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		t.Fatal("DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	conn, err := recorder.Connect(ctx, url, "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(context.Background()) })
	l := &lab{t: t, ctx: ctx, url: url, conn: conn}
	l.sql(`SELECT pg_drop_replication_slot(slot_name) FROM pg_replication_slots`)
	l.sql(`DROP PUBLICATION IF EXISTS ` + recorder.Publication)
	l.sql(`DROP SCHEMA public CASCADE`)
	l.sql(`CREATE SCHEMA public`)
	if _, err := town.Found(ctx, conn); err != nil {
		t.Fatal(err)
	}
	l.sql(extra)

	if l.store, err = history.Open(t.TempDir(), history.Options{SnapshotEvery: 150}); err != nil {
		t.Fatal(err)
	}
	rec := recorder.New(url, l.store, slog.New(slog.DiscardHandler))
	rctx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); rec.Run(rctx) }()
	t.Cleanup(func() { stop(); <-done; l.store.Close() })
	l.until("recording", func() bool { return rec.Status().State == "recording" })
	l.undo = New(url, l.store)
	return l
}

func (l *lab) until(what string, ok func() bool) {
	l.t.Helper()
	for end := time.Now().Add(20 * time.Second); !ok(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(end) {
			l.t.Fatal("timed out waiting for: " + what)
		}
	}
}

func (l *lab) sql(q string) {
	l.t.Helper()
	// Several statements in one simple query are one transaction.
	if _, err := l.conn.PgConn().Exec(l.ctx, q).ReadAll(); err != nil {
		l.t.Fatalf("%s: %v", q, err)
	}
}

// do runs SQL and returns the number of the record that it became. Anything done
// with sql before it must have been recorded.
func (l *lab) do(q string) uint64 {
	l.t.Helper()
	before := l.store.Last()
	l.sql(q)
	return l.wait(before)
}

func (l *lab) wait(before uint64) (seq uint64) {
	l.t.Helper()
	l.until("the change to be recorded", func() bool {
		l.store.Range(before+1, l.store.Last(), func(r *history.Record) error {
			if r.Kind == history.Txn {
				seq = r.Seq
			}
			return nil
		})
		return seq > 0
	})
	return seq
}

// takeBack undoes a record, and returns the record of the undo and what it says
// was left alone.
func (l *lab) takeBack(seq uint64) (uint64, string) {
	l.t.Helper()
	before := l.store.Last()
	res, err := l.undo.Undo(l.ctx, seq)
	if err != nil {
		l.t.Fatal(err)
	}
	if len(res.Changes) == 0 {
		l.t.Fatalf("nothing was undone: %+v", res.Left)
	}
	var r *history.Record
	var left string
	l.until("the undo to be recorded", func() bool {
		l.store.Range(before+1, l.store.Last(), func(x *history.Record) error {
			if of, _, note := x.Undoes(); of == seq {
				r, left = x, note
			}
			return nil
		})
		return r != nil
	})
	// Postgres may do one thing twice because of ON UPDATE CASCADE, but never less.
	if len(r.Changes) < len(res.Changes) {
		l.t.Errorf("claimed %d changes, but Postgres made %d", len(res.Changes), len(r.Changes))
	}
	if err := l.store.Mismatch(); err != nil {
		l.t.Error(err)
	}
	return r.Seq, left
}

// lastTree plants one more tree once the townsfolk have stopped, and waits until
// it is on record. Records come in the order Postgres committed them, so then
// everything before it is on record too. Waiting for any new record isn't enough:
// that could be one of the townsfolk's last ones, or an undo.
func (l *lab) lastTree() {
	l.t.Helper()
	before := l.store.Last()
	l.sql(`INSERT INTO trees (kind, x, y) VALUES ('last', 97, 97)`)
	l.until("the last tree to be recorded", func() (found bool) {
		l.store.Range(before+1, l.store.Last(), func(r *history.Record) error {
			for _, c := range r.Changes {
				found = found || c.Table == "trees" && c.Op == history.Insert && slices.Contains(c.New, history.Text("last"))
			}
			return nil
		})
		return found
	})
}

// undoneBy says whether a record after before is the undo of record seq.
func (l *lab) undoneBy(before, seq uint64) (found bool) {
	l.store.Range(before+1, l.store.Last(), func(x *history.Record) error {
		if of, _, _ := x.Undoes(); of == seq {
			found = true
		}
		return nil
	})
	return found
}

// look returns every row of every table as text, straight from the database.
func (l *lab) look() map[string]string {
	l.t.Helper()
	out := map[string]string{}
	for table, key := range map[string]string{"buildings": "id", "people": "id", "shops": "id", "trees": "id", "roads": "x, y", "odd": "id", "staff": "id", "pair": "a, b"} {
		res, err := l.conn.PgConn().Exec(l.ctx, "SELECT * FROM "+table+" ORDER BY "+key).ReadAll()
		if err != nil {
			l.t.Fatal(err)
		}
		var b strings.Builder
		for _, r := range res[0].Rows {
			fmt.Fprintf(&b, "%q\n", r)
		}
		out[table] = b.String()
	}
	return out
}

func (l *lab) same(want map[string]string) {
	l.t.Helper()
	for table, now := range l.look() {
		if now != want[table] {
			l.t.Errorf("%s differs.\nnow:\n%s\nbefore:\n%s", table, now, want[table])
		}
	}
}

func (l *lab) one(q string) (s string) {
	l.t.Helper()
	if err := l.conn.QueryRow(l.ctx, "SELECT coalesce(("+q+")::text, 'NULL')").Scan(&s); err != nil {
		l.t.Fatal(err)
	}
	return s
}

// Each disaster, and some that can only come from psql, is undone exactly. Undoing
// the undo brings the disaster back, and undoing that repairs it again.
func TestDisastersAreUndoneExactly(t *testing.T) {
	l := newLab(t)
	disasters := map[string]string{
		"cascade":          `TRUNCATE buildings RESTART IDENTITY CASCADE`,
		"children first":   `DELETE FROM pair; DELETE FROM staff WHERE id = 4; DELETE FROM staff WHERE id = 3; DELETE FROM staff`,
		"chain at once":    `DELETE FROM pair; DELETE FROM staff`,
		"key changed":      `UPDATE staff SET id = 50 WHERE id = 4`,
		"every type":       `DELETE FROM odd`,
		"every type again": `UPDATE odd SET ok = NOT ok, n = n + 1, f = 3, at = now(), d = '1 day', j = '[]', raw = '\x01', list = '{z}', code = 'z', "say ""hi""" = 'hi'`,
		"two-part key":     `DELETE FROM roads; DELETE FROM pair WHERE b = 'y'`,
		"several at once":  `UPDATE people SET mood = 'sad'; DELETE FROM shops WHERE id < 5; INSERT INTO trees (kind, x, y) VALUES ('oak', 99, 99); UPDATE trees SET size = 3 WHERE x = 99`,
		"house swapped":    `DELETE FROM shops; UPDATE buildings SET x = -1 WHERE id = 5; DELETE FROM buildings WHERE id = 6`,
	}
	for _, d := range town.Disasters {
		disasters[d.ID] = strings.TrimSuffix(d.SQL, ";")
	}
	for name, sql := range disasters {
		before := l.look()
		seq := l.do(sql)
		after := l.look()
		undo, left := l.takeBack(seq)
		if left != "" {
			t.Errorf("%s: left alone: %s", name, left)
		}
		l.same(before)
		again, left := l.takeBack(undo)
		if left != "" {
			t.Errorf("%s: undoing the undo left alone: %s", name, left)
		}
		l.same(after)
		l.takeBack(again)
		l.same(before)
		if t.Failed() {
			t.Fatalf("that was: %s", name)
		}
		// There must be nothing left to do.
		if res, err := l.undo.Undo(l.ctx, seq); err != nil || len(res.Changes)+len(res.Left) > 0 {
			t.Errorf("%s: a second undo did something: %+v, %v", name, res, err)
		}
	}
	// New rows still get free numbers, also after RESTART IDENTITY.
	l.sql(`INSERT INTO buildings (name, kind, x, y, walls, roof) VALUES ('new', 'house', 77, 77, 'mint', 'red'); INSERT INTO people (name, shirt, hair) VALUES ('new', 'red', 'red')`)
}

// Doing the same thing twice is easily done. The second time must not pass for a
// change, or it would take the place of the first in the undo bar.
func TestRepeatedDisastersMakeNoDifference(t *testing.T) {
	l := newLab(t)
	for _, sql := range []string{town.Disasters[1].SQL, "TRUNCATE buildings, shops, people, trees CASCADE"} {
		for i, want := range []bool{false, true} {
			r, err := l.store.Read(l.do(strings.TrimSuffix(sql, ";")))
			if err != nil {
				t.Fatal(err)
			}
			if r.Same() != want {
				t.Errorf("%s, time %d: Same is %v, want %v", sql, i+1, r.Same(), want)
			}
		}
	}
}

func TestLaterChangesAreKept(t *testing.T) {
	l := newLab(t)
	// Give some people known homes first.
	l.do(`UPDATE people SET home_id = 10 + id WHERE id <= 8`)
	before := l.look()
	seq := l.do(`DELETE FROM buildings`)
	// Life goes on among the ruins:
	l.sql(`UPDATE people SET mood = 'shocked' WHERE id = 1`)                                                                // a newer value in another column
	l.sql(`INSERT INTO buildings (id, name, kind, x, y, walls, roof) VALUES (500, 'Tent', 'house', 60, 60, 'mint', 'red')`) // a new building elsewhere
	l.sql(`UPDATE people SET home_id = 500 WHERE id = 2`)                                                                   // somebody finds a home there
	l.sql(`DELETE FROM people WHERE id = 3`)                                                                                // somebody leaves
	plot := rowOf(t, l, seq, "14")                                                                                          // the house of person 4 is gone, and somebody builds on its plot
	l.sql(fmt.Sprintf(`INSERT INTO buildings (id, name, kind, x, y, walls, roof) VALUES (501, 'Squat', 'house', %s, %s, 'mint', 'red')`, plot["x"], plot["y"]))
	l.sql(`INSERT INTO trees (kind, x, y) VALUES ('oak', 98, 98)`)

	_, left := l.takeBack(seq)
	for _, want := range []string{"kept the new home they found since", "left town since", plot["name"] + " couldn't come back because something newer has taken its place"} {
		if !strings.Contains(left, want) {
			t.Errorf("should say %q, but says %q", want, left)
		}
	}
	for q, want := range map[string]string{
		`SELECT count(*) FROM buildings`:                        "41", // 40, less the one with a squat on its plot, and two new ones
		`SELECT name FROM buildings WHERE id = 501`:             "Squat",
		`SELECT mood || home_id FROM people WHERE id = 1`:       "shocked11",
		`SELECT home_id FROM people WHERE id = 2`:               "500",
		`SELECT count(*) FROM people WHERE id = 3`:              "0",
		`SELECT home_id FROM people WHERE id = 4`:               "NULL",
		`SELECT home_id FROM people WHERE id = 5`:               "15",
		`SELECT count(*) FROM trees WHERE x = 98`:               "1",
		`SELECT count(*) FROM buildings WHERE id IN (500, 501)`: "2",
	} {
		if got := l.one(q); got != want {
			t.Errorf("%s: got %s, want %s", q, got, want)
		}
	}
	// Everything else is as it was.
	for _, line := range strings.Split(before["buildings"], "\n") {
		if !strings.HasPrefix(line, `["14"`) && !strings.Contains(l.look()["buildings"], line) {
			t.Errorf("missing: %s", line)
		}
	}
	// Once the plot is free again, pressing undo again brings the last bit back.
	if undone, partly := l.store.Undone(seq); !undone || !partly {
		t.Errorf("undone %v, partly %v", undone, partly)
	}
	l.do(`DELETE FROM buildings WHERE id = 501`)
	l.takeBack(seq)
	if got := l.one(`SELECT home_id FROM people WHERE id = 4`); got != "14" {
		t.Errorf("person 4 lives at %s", got)
	}
}

// rowOf finds a deleted row in a record by its id.
func rowOf(t *testing.T, l *lab, seq uint64, id string) map[string]string {
	t.Helper()
	r, err := l.store.Read(seq)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range r.Changes {
		if c.Op == history.Delete && c.Table == "buildings" && c.Old[0].Text == id {
			out := map[string]string{}
			for i, col := range l.store.Tables(seq)["buildings"].Columns {
				out[col.Name] = c.Old[i].Text
			}
			return out
		}
	}
	t.Fatalf("no building %s in record %d", id, seq)
	return nil
}

func TestAddedRowsWithNewerOnesOnTopAreKept(t *testing.T) {
	l := newLab(t)
	built := l.do(`INSERT INTO buildings (id, name, kind, x, y, walls, roof) VALUES (600, 'New', 'house', 60, 60, 'mint', 'red')`)
	l.do(`INSERT INTO shops (building_id, name, trade, special) VALUES (600, 'Hats', 'hats', 'straw')`)
	res, err := l.undo.Undo(l.ctx, built)
	if err != nil || len(res.Changes) != 0 || len(res.Left) != 1 || res.Left[0].Reason != describe.InUse {
		t.Fatalf("%+v, %v", res, err)
	}
	if l.one(`SELECT count(*) FROM shops WHERE building_id = 600`) != "1" {
		t.Error("the undo took a newer shop along")
	}
	l.do(`DELETE FROM shops WHERE building_id = 600`)
	l.takeBack(built)
	if l.one(`SELECT count(*) FROM buildings WHERE id = 600`) != "0" {
		t.Error("the building should be gone now")
	}
}

func TestPeopleComeBackWithoutALostHome(t *testing.T) {
	l := newLab(t)
	l.do(`UPDATE people SET home_id = 20 WHERE id = 1`)
	left20 := l.do(`DELETE FROM people WHERE id = 1`)
	shop := l.one(`SELECT id FROM shops WHERE building_id = 4`)
	closed := l.do(`DELETE FROM shops WHERE building_id = 4`)
	l.do(`DELETE FROM buildings WHERE id IN (4, 20)`)
	if _, left := l.takeBack(left20); !strings.Contains(left, "no home to go back to") {
		t.Errorf("says %q", left)
	}
	if got := l.one(`SELECT coalesce(home_id, 0) FROM people WHERE id = 1`); got != "0" {
		t.Errorf("home %s", got)
	}
	// A shop can't do without its building.
	res, err := l.undo.Undo(l.ctx, closed)
	if err != nil || len(res.Changes) != 0 || len(res.Left) != 1 || res.Left[0].Reason != describe.Orphan {
		t.Errorf("shop %s: %+v, %v", shop, res, err)
	}
}

func TestChangedTablesAreLeftAlone(t *testing.T) {
	l := newLab(t)
	seq := l.do(`DELETE FROM trees; DELETE FROM odd`)
	l.sql(`ALTER TABLE trees RENAME TO bushes`)
	_, left := l.takeBack(seq)
	if !strings.Contains(left, "trees were left alone because the table was dropped, renamed") {
		t.Errorf("says %q", left)
	}
	if l.one(`SELECT count(*) FROM odd`) != "2" {
		t.Error("the other table should be back")
	}
	if l.one(`SELECT count(*) FROM bushes`) != "0" {
		t.Error("the renamed table should be left alone")
	}
	// It gets its name back, but the recorder has noticed by now and given up on it.
	l.sql(`INSERT INTO bushes (kind, x, y) VALUES ('oak', 1, 1)`)
	l.until("trees to be given up", func() bool {
		stopped := ""
		l.store.View(func(st *history.State) { stopped = st.Tables["trees"].Stopped })
		return stopped != ""
	})
	l.sql(`ALTER TABLE bushes RENAME TO trees`)
	res, err := l.undo.Undo(l.ctx, seq)
	if err != nil || len(res.Changes) != 0 || len(res.Left) == 0 || res.Left[0].Reason != describe.NotRecorded {
		t.Errorf("%+v, %v", res, err)
	}
}

func TestOpenTransactionElsewhere(t *testing.T) {
	l := newLab(t)
	seq := l.do(`UPDATE buildings SET roof = 'pink'`)
	other, err := pgx.Connect(l.ctx, l.url)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close(l.ctx)
	tx, _ := other.Begin(l.ctx)
	tx.Exec(l.ctx, `UPDATE buildings SET walls = 'mint' WHERE id = 5`)
	if _, err := l.undo.Undo(l.ctx, seq); err != busy {
		t.Errorf("got %v", err)
	}
	if l.one(`SELECT count(*) FROM buildings WHERE roof <> 'pink'`) != "0" {
		t.Error("half an undo")
	}
	tx.Rollback(l.ctx)
	l.takeBack(seq)
}

// The town is as busy as a load test while disasters strike and are undone.
func TestUndoInABusyTown(t *testing.T) {
	l := newLab(t)
	pool, err := pgxpool.New(l.ctx, l.url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	ctx, stop := context.WithCancel(l.ctx)
	lived := make(chan struct{})
	go func() { defer close(lived); town.Live(ctx, pool, 600, slog.New(slog.DiscardHandler)) }()
	defer func() { stop(); <-lived }()

	for round := range 12 {
		d := town.Disasters[round%len(town.Disasters)]
		time.Sleep(150 * time.Millisecond)
		before := l.store.Last()
		if _, err := town.Strike(l.ctx, l.conn, d.ID); err != nil {
			t.Fatal(err)
		}
		var seq uint64
		l.until("the disaster", func() bool {
			l.store.Range(before+1, l.store.Last(), func(r *history.Record) error {
				if r.Kind == history.Txn && r.Label == "" {
					seq = r.Seq
				}
				return nil
			})
			return seq > 0
		})
		var ids []string
		rec, err := l.store.Read(seq)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range rec.Changes {
			if c.Op == history.Delete && c.Table == "buildings" {
				ids = append(ids, c.Old[0].Text)
			}
		}
		time.Sleep(100 * time.Millisecond)
		start := time.Now()
		last := l.store.Last()
		res, err := l.undo.Undo(l.ctx, seq)
		if err != nil {
			t.Fatalf("%s: %v", d.ID, err)
		}
		if len(res.Changes) > 0 {
			l.until("the undo of "+d.ID+" to be recorded", func() bool { return l.undoneBy(last, seq) })
		}
		t.Logf("%s: put back %d rows in %v, left %d: %s", d.ID, len(res.Changes), time.Since(start).Round(time.Millisecond), len(res.Left),
			describe.LeftAlone(res.Left, describe.Lookup{Table: func(n string) *history.Table { return l.store.Tables(seq)[n] }}))
		for _, c := range res.Changes {
			if c.Table == "buildings" && c.Op == history.Insert {
				ids = slices.DeleteFunc(ids, func(id string) bool { return id == c.New[0].Text })
			}
		}
		for _, x := range res.Left {
			if x.Table == "buildings" {
				ids = slices.DeleteFunc(ids, func(id string) bool { return id == x.Row[0].Text })
			}
		}
		if len(ids) > 0 {
			t.Errorf("%s: buildings %v neither came back nor were accounted for", d.ID, ids)
		}
	}
	stop()
	<-lived
	// The record still matches the database, row for row.
	l.lastTree()
	if err := l.store.Mismatch(); err != nil {
		t.Error(err)
	}
	for _, table := range []string{"buildings", "people", "shops", "trees"} {
		n := 0
		l.store.View(func(st *history.State) { n = len(st.Tables[table].Rows) })
		if got := l.one("SELECT count(*) FROM " + table); got != fmt.Sprint(n) {
			t.Errorf("%s: %s rows in the database, %d on record", table, got, n)
		}
	}
}

func TestWhatCannotBeUndone(t *testing.T) {
	l := newLab(t)
	for seq, want := range map[uint64]error{0: notFound, 1: notData, 999: notFound} {
		if _, err := l.undo.Undo(l.ctx, seq); err != want {
			t.Errorf("record %d: %v", seq, err)
		}
	}
}
