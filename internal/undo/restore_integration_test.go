//go:build integration

package undo

import (
	"context"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"undo-town/internal/describe"
	"undo-town/internal/history"
	"undo-town/internal/town"
)

// repaired checks the answer of an undo or restore, waits until it is on record, and
// returns that record.
func (l *lab) repaired(res *Result, err error) *history.Record {
	l.t.Helper()
	if err != nil {
		l.t.Fatal(err)
	}
	if len(res.Changes) == 0 {
		l.t.Fatalf("nothing was done: %+v", res.Left)
	}
	var r *history.Record
	l.until("the repair to be recorded", func() bool {
		l.store.Range(1, l.store.Last(), func(x *history.Record) error {
			if x.Label == res.Label {
				r = x // the newest, if there are more with the same label
			}
			return nil
		})
		return r != nil && len(r.Changes) >= len(res.Changes)
	})
	if err := l.store.Mismatch(); err != nil {
		l.t.Error(err)
	}
	return r
}

// problem checks that something was refused in words that can be shown.
func (l *lab) problem(want string) func(*Result, error) {
	return func(res *Result, err error) {
		l.t.Helper()
		if p, ok := err.(Problem); !ok || !strings.Contains(string(p), want) {
			l.t.Errorf("got %+v, %v; want a problem with %q", res, err, want)
		}
	}
}

func TestRestoreTablesOneByOne(t *testing.T) {
	l := newLab(t)
	l.do(`INSERT INTO trees (kind, x, y) VALUES ('oak', 98, 98)`)
	then, before := l.store.Last(), l.look()
	l.do(`TRUNCATE buildings, shops, people, trees, odd RESTART IDENTITY`)
	l.do(`UPDATE roads SET surface = 'mud'`)
	l.do(`INSERT INTO trees (kind, x, y) VALUES ('palm', 97, 97)`)

	// Shops can't do without their buildings, and this says so.
	res, err := l.undo.RestoreTable(l.ctx, then, "shops")
	if err != nil || len(res.Changes) != 0 || len(res.Left) == 0 || res.Left[0].Reason != describe.Orphan {
		t.Fatalf("%+v, %v", res, err)
	}
	for _, table := range []string{"buildings", "shops", "people", "trees", "roads", "odd"} {
		r := l.repaired(l.undo.RestoreTable(l.ctx, then, table))
		if p := r.Repairs(); p.How != history.Restore || p.Of != then || p.Left != "" {
			t.Errorf("%s: %+v", table, p)
		}
		if now := l.look()[table]; now != before[table] {
			t.Errorf("%s isn't as it was:\n%s\nbefore:\n%s", table, now, before[table])
		}
	}
	l.same(before)
	if res, err := l.undo.RestoreTable(l.ctx, then, "trees"); err != nil || len(res.Changes)+len(res.Left) > 0 {
		t.Errorf("a second time did something: %+v, %v", res, err)
	}
	// New rows still get free numbers.
	l.sql(`INSERT INTO buildings (name, kind, x, y, walls, roof) VALUES ('new', 'house', 77, 77, 'mint', 'red')`)
}

func TestRestoreTableLeavesWhatIsNotSafe(t *testing.T) {
	l := newLab(t)
	l.do(`DELETE FROM people; DELETE FROM shops`)
	then := l.store.Last()
	l.sql(`INSERT INTO buildings (id, name, kind, x, y, walls, roof) VALUES (500, 'Empty', 'house', 60, 60, 'mint', 'red'), (501, 'Lived in', 'house', 61, 60, 'mint', 'red')`)
	l.sql(`INSERT INTO people (name, home_id, shirt, hair) VALUES ('Newcomer', 501, 'red', 'red')`)
	l.sql(`UPDATE buildings SET roof = 'gold' WHERE id = 5`)
	l.sql(`DELETE FROM buildings WHERE id IN (6, 7)`)
	l.do(`INSERT INTO buildings (id, name, kind, x, y, walls, roof) SELECT 502, 'Squat', 'house', x, y, 'mint', 'red' FROM (VALUES (63, 60)) v (x, y)`)
	r := l.repaired(l.undo.RestoreTable(l.ctx, then, "buildings"))
	if left := r.Repairs().Left; !strings.Contains(left, "Lived in was left alone because something newer depends on it") {
		t.Errorf("says %q", left)
	}
	for q, want := range map[string]string{
		`SELECT count(*) FROM buildings`:                            "41",
		`SELECT count(*) FROM buildings WHERE id IN (500, 502)`:     "0",
		`SELECT count(*) FROM buildings WHERE roof = 'gold'`:        "0",
		`SELECT home_id FROM people WHERE name = 'Newcomer'`:        "501",
		`SELECT count(*) FROM buildings WHERE id IN (5, 6, 7, 501)`: "4",
	} {
		if got := l.one(q); got != want {
			t.Errorf("%s: got %s, want %s", q, got, want)
		}
	}
	// A restore is a change like any other, so it can be undone.
	l.takeBack(r.Seq)
	if got := l.one(`SELECT count(*) || (SELECT roof FROM buildings WHERE id = 5) FROM buildings WHERE id IN (500, 501, 502)`); got != "3gold" {
		t.Errorf("after undoing the restore: %s", got)
	}
}

func TestRestoreRow(t *testing.T) {
	l := newLab(t)
	red := l.do(`UPDATE buildings SET roof = 'red', walls = 'mint' WHERE id = 5`)
	gold := l.do(`UPDATE buildings SET roof = 'gold', walls = 'mint' WHERE id = 5`)
	l.do(`UPDATE buildings SET roof = 'pink', floors = 9`)
	key := []string{"5"}
	// This is blunter than undo: it goes back all the way, whatever came since.
	r := l.repaired(l.undo.RestoreRow(l.ctx, red, "buildings", key))
	if len(r.Changes) != 1 || r.Repairs() != (history.Repair{How: history.Restore, Of: red}) {
		t.Errorf("%+v", r)
	}
	if got := l.one(`SELECT roof || walls || (floors < 9) FROM buildings WHERE id = 5`); got != "redminttrue" {
		t.Errorf("got %s", got)
	}
	if got := l.one(`SELECT count(*) FROM buildings WHERE roof <> 'pink'`); got != "1" {
		t.Errorf("%s roofs changed", got)
	}
	if res, err := l.undo.RestoreRow(l.ctx, red, "buildings", key); err != nil || len(res.Changes)+len(res.Left) > 0 {
		t.Errorf("a second time: %+v, %v", res, err)
	}
	// A lost row comes back, unless its place is taken.
	l.do(`DELETE FROM buildings WHERE id = 5`)
	l.repaired(l.undo.RestoreRow(l.ctx, gold, "buildings", key))
	if got := l.one(`SELECT roof FROM buildings WHERE id = 5`); got != "gold" {
		t.Errorf("got %s", got)
	}
	l.do(`UPDATE buildings SET id = 900 WHERE id = 5`)
	res, err := l.undo.RestoreRow(l.ctx, gold, "buildings", key)
	if err != nil || len(res.Changes) != 0 || len(res.Left) != 1 || res.Left[0].Reason != describe.Taken {
		t.Errorf("%+v, %v", res, err)
	}

	built := l.do(`INSERT INTO roads VALUES (70, 71, 'path')`)
	l.problem("wasn't there at that moment")(l.undo.RestoreRow(l.ctx, gold, "roads", []string{"70", "71"}))
	l.do(`DELETE FROM roads WHERE x = 70`)
	l.repaired(l.undo.RestoreRow(l.ctx, built, "roads", []string{"70", "71"}))
	l.problem("no such row")(l.undo.RestoreRow(l.ctx, built, "roads", []string{"70"}))
	l.problem("no such table")(l.undo.RestoreRow(l.ctx, built, "stars", []string{"70"}))
	l.problem("no such moment")(l.undo.RestoreRow(l.ctx, 99999, "roads", []string{"70", "71"}))
}

func TestUndoOneRowOfABigChange(t *testing.T) {
	l := newLab(t)
	l.do(`UPDATE people SET home_id = 4 WHERE id <= 3`)
	l.do(`UPDATE people SET home_id = 9 WHERE id = 4`)
	before := l.look()
	seq := l.do(`DELETE FROM buildings`)
	shops := l.one(`SELECT count(*) FROM shops`)

	// The house comes back with its shop and its people, and the rest stays gone.
	r := l.repaired(l.undo.UndoRow(l.ctx, seq, "buildings", []string{"4"}))
	if p := r.Repairs(); p != (history.Repair{How: history.RowUndo, Of: seq}) {
		t.Errorf("%+v", p)
	}
	for q, want := range map[string]string{
		`SELECT count(*) FROM buildings`:                               "1",
		`SELECT count(*) FROM shops WHERE building_id = 4`:             "1",
		`SELECT count(*) FROM people WHERE id <= 3`:                    "3",
		`SELECT count(*) FROM people WHERE home_id <> 4`:               "0",
		`SELECT count(*) >= 3 FROM people WHERE home_id = 4`:           "true",
		`SELECT count(*) FROM shops WHERE building_id <> 4`:            shops,
		`SELECT count(*) FROM people WHERE id = 4 AND home_id IS NULL`: "1",
	} {
		if got := l.one(q); got != want {
			t.Errorf("%s: got %s, want %s", q, got, want)
		}
	}
	if undone, _ := l.store.Undone(seq); undone {
		t.Error("the whole change counts as undone")
	}
	// Somebody can't go back to a house that is still gone.
	res, err := l.undo.UndoRow(l.ctx, seq, "people", []string{"4"})
	if err != nil || len(res.Changes) != 0 || len(res.Left) != 1 || res.Left[0].Reason != describe.Orphan {
		t.Errorf("%+v, %v", res, err)
	}
	// And then the rest, as if nothing had been done by halves.
	if _, left := l.takeBack(seq); left != "" {
		t.Errorf("left alone: %s", left)
	}
	l.same(before)

	// If the row was all there was to it, the whole change has been undone.
	one := l.do(`UPDATE buildings SET roof = 'gold' WHERE id = 4`)
	l.repaired(l.undo.UndoRow(l.ctx, one, "buildings", []string{"4"}))
	if undone, _ := l.store.Undone(one); !undone {
		t.Error("should count as undone")
	}
	l.problem("didn't touch this row")(l.undo.UndoRow(l.ctx, one, "buildings", []string{"5"}))
	l.problem("no such row")(l.undo.UndoRow(l.ctx, one, "buildings", nil))

	// One row of a truncate, which comes without its rows.
	l.do(`UPDATE buildings SET roof = 'teal' WHERE id = 4`)
	before = l.look()
	seq = l.do(`TRUNCATE buildings, shops, people`)
	l.repaired(l.undo.UndoRow(l.ctx, seq, "buildings", []string{"4"}))
	if got := l.one(`SELECT count(*) || min(roof) || (SELECT count(*) FROM shops) FROM buildings`); got != "1teal1" {
		t.Errorf("got %s", got)
	}
	l.takeBack(seq)
	l.same(before)
}

func TestRestoreRefusesChangedTables(t *testing.T) {
	l := newLab(t)
	then := l.do(`UPDATE trees SET size = 1`)
	l.do(`UPDATE trees SET size = 2`)
	l.sql(`ALTER TABLE trees ADD COLUMN leaves int`)
	l.problem(`The table "trees" was dropped, renamed or given other columns`)(l.undo.RestoreTable(l.ctx, then, "trees"))
	l.problem(`The table "trees" was dropped, renamed or given other columns`)(l.undo.RestoreRow(l.ctx, then, "trees", []string{"1"}))
	l.sql(`UPDATE trees SET size = 3`) // now the recorder notices and gives up
	l.until("trees to be given up", func() bool {
		stopped := ""
		l.store.View(func(st *history.State) { stopped = st.Tables["trees"].Stopped })
		return stopped != ""
	})
	l.sql(`ALTER TABLE trees DROP COLUMN leaves`)
	l.problem(`is no longer being recorded`)(l.undo.RestoreTable(l.ctx, then, "trees"))
	l.problem(`wasn't being recorded any more at that moment`)(l.undo.RestoreTable(l.ctx, l.store.Last(), "trees"))
	if got := l.one(`SELECT count(*) FROM trees WHERE size <> 3`); got != "0" {
		t.Errorf("%s trees were changed", got)
	}
}

// Everybody is busy while tables are put back. At the moment of each restore the table
// must be exactly what it was then, except for the rows that it says it left alone.
func TestRestoreInABusyTown(t *testing.T) {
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

	tables := []string{"trees", "buildings", "shops", "people"}
	for round := range 16 {
		table := tables[round%len(tables)]
		then := l.store.Last()
		time.Sleep(300 * time.Millisecond)
		if round%8 == 5 {
			l.sql(`DELETE FROM buildings`)
		}
		start := time.Now()
		res, err := l.undo.RestoreTable(l.ctx, then, table)
		took := time.Since(start).Round(time.Millisecond)
		r := l.repaired(res, err)
		want, err := l.store.StateAt(then)
		if err != nil {
			t.Fatal(err)
		}
		got, err := l.store.StateAt(r.Seq)
		if err != nil {
			t.Fatal(err)
		}
		off := differences(table, want.Tables[table].Rows, got.Tables[table].Rows)
		t.Logf("%s: %d changes in %v, left %d: %s", table, len(res.Changes), took, len(res.Left), r.Repairs().Left)
		if len(off) != len(res.Left) {
			t.Errorf("%s: %d rows differ from then, but %d were reported", table, len(off), len(res.Left))
		}
	}
	stop()
	<-lived
	l.lastTree()
	if err := l.store.Mismatch(); err != nil {
		t.Error(err)
	}
	// And the history of a row tells the same as the tables do.
	var now map[string]history.Row
	l.store.View(func(st *history.State) { now = maps.Clone(st.Tables["buildings"].Rows) })
	shape := l.store.Tables(l.store.Last())["buildings"]
	for _, row := range now {
		list, next, err := l.store.RowHistory("buildings", shape.KeyValues(row), 0, 5000)
		if err != nil || next != nil || len(list) == 0 || !slices.Equal(list[0].New, row) {
			t.Fatalf("building %s: %d changes, %v", row[0].Text, len(list), err)
		}
		for i := 1; i < len(list); i++ {
			if !slices.Equal(list[i].New, list[i-1].Old) {
				t.Errorf("building %s: record %d ends as %v, but %d begins with %v", row[0].Text, list[i].Seq, list[i].New, list[i-1].Seq, list[i-1].Old)
			}
		}
	}
}

// With a cap on rows, an undo or restore over it changes nothing and says so,
// while one row of the same big change can still be taken back.
func TestCapOnRows(t *testing.T) {
	l := newLab(t)
	then, before := l.store.Last(), l.look()
	id := l.one(`SELECT min(id) FROM trees WHERE size <> 3`)
	seq := l.do(`UPDATE trees SET size = 3 WHERE size <> 3`)
	after := l.look()

	l.undo.MaxRows = 2
	l.problem("at most 2")(l.undo.Undo(l.ctx, seq))
	l.problem("at most 2")(l.undo.RestoreTable(l.ctx, then, "trees"))
	l.same(after)

	r := l.repaired(l.undo.UndoRow(l.ctx, seq, "trees", []string{id}))
	if len(r.Changes) != 1 {
		t.Errorf("one row's undo changed %d rows", len(r.Changes))
	}
	l.undo.MaxRows = 0
	l.repaired(l.undo.RestoreTable(l.ctx, then, "trees"))
	l.same(before)
}
