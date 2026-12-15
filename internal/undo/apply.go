package undo

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"undo-town/internal/describe"
	"undo-town/internal/history"
	"undo-town/internal/recorder"
)

// Undoer takes back transactions, and puts back rows and tables, in the live database.
type Undoer struct {
	url   string
	store *history.Store
	mu    sync.Mutex // one undo at a time, so that a double click finds the work done

	// MaxRows, if set, is the most rows one undo or restore may change. Asked
	// for more, it changes nothing and says so. The public demo sets it, so that
	// one click can't keep a small machine busy for long.
	MaxRows int
}

// tooMany refuses work over MaxRows.
func (u *Undoer) tooMany(rows int) error {
	if u.MaxRows <= 0 || rows <= u.MaxRows {
		return nil
	}
	return Problem(fmt.Sprintf("That would change %d rows, and here one undo or restore may change at most %d. Nothing was changed.", rows, u.MaxRows))
}

func New(url string, store *history.Store) *Undoer { return &Undoer{url: url, store: store} }

// Result is what came of an undo.
type Result struct {
	Changes []history.Change // what was done to the database, in order
	Left    []describe.Left  // what was not, and why
	Label   string           // how it is signed in the history, if anything was done
}

// Problem is an error that can be shown to the visitor as it is. When one is
// returned, nothing has changed.
type Problem string

func (p Problem) Error() string { return string(p) }

const (
	notFound = Problem("There is no such change in the history.")
	notData  = Problem("Only changes to the tables can be undone.")
	otherDB  = Problem("That change was made in another database, before this one.")
	busy     = Problem("Somebody else is working on the same rows and hasn't committed yet. Try again in a moment.")

	noSuchRow   = Problem("There is no such row in the history.")
	noSuchTable = Problem("There was no such table on record at that moment.")
	noMoment    = Problem("There is no such moment in the history.")
	otherDBThen = Problem("That moment belongs to another database, before this one.")
	untouched   = Problem("That change didn't touch this row.")
	notYet      = Problem("It wasn't there at that moment, so there is nothing to put back.")
)

// Undo takes back the transaction in record seq, and keeps what came after it.
func (u *Undoer) Undo(ctx context.Context, seq uint64) (*Result, error) {
	return u.undo(ctx, seq, "", nil)
}

// undo takes back a whole transaction or, if a table is given, only what it did to
// one row of it.
func (u *Undoer) undo(ctx context.Context, seq uint64, table string, key []string) (*Result, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if seq == 0 || seq > u.store.Last() {
		return nil, notFound
	}
	rec, err := u.store.Read(seq)
	if err != nil {
		return nil, err
	}
	if rec.Kind != history.Txn {
		return nil, notData
	}
	if !u.store.SameDatabase(seq) {
		return nil, otherDB
	}
	if slices.ContainsFunc(rec.Changes, func(c history.Change) bool { return c.Op == history.Truncate }) {
		before, err := u.store.StateAt(seq - 1)
		if err != nil {
			return nil, err
		}
		rec = expand(rec, before)
	}
	steps := net(rec, u.store.Tables(seq))
	if table == "" {
		// Known before going near the database. (One row of a big change may
		// be few enough, which shows once its family is known.)
		if err := u.tooMany(len(steps)); err != nil {
			return nil, err
		}
	}
	var row history.Row
	if table != "" {
		t := u.store.Tables(seq)[table]
		if t == nil {
			return nil, noSuchTable
		}
		if row = t.ByKey(key); row == nil {
			return nil, noSuchRow
		}
		// A key the change never touched is turned away here, before the
		// database is asked anything. (Its family starts from these steps.)
		if !slices.ContainsFunc(steps, func(s step) bool {
			return s.table == table && (s.before != nil && t.KeyOf(s.before) == t.KeyOf(row) || s.after != nil && t.KeyOf(s.after) == t.KeyOf(row))
		}) {
			return nil, untouched
		}
	}

	return u.run(ctx, seq, func(conn *pgx.Conn, j *job) ([]history.Change, error) {
		j.sign = history.UndoLabel
		mine := steps
		if table != "" {
			if mine = j.family(steps, table, row); len(mine) == 0 {
				return nil, untouched
			}
			if len(mine) < len(steps) {
				j.sign = history.RowUndoLabel
			}
		}
		return u.takeBack(ctx, conn, j, mine)
	})
}

// work finds out what has to be done, within the transaction in which it will be done.
type work func(conn *pgx.Conn, j *job) ([]history.Change, error)

// run carries out some work that goes back to record seq.
func (u *Undoer) run(ctx context.Context, seq uint64, do work) (*Result, error) {
	conn, err := recorder.Connect(ctx, u.url, "undo-town undo")
	if err != nil {
		return nil, err
	}
	defer conn.Close(context.WithoutCancel(ctx))
	for try := 1; ; try++ {
		res, err := u.attempt(ctx, conn, seq, do)
		var pe *pgconn.PgError
		if errors.As(err, &pe) {
			switch {
			case pe.Code[:2] == "40" && try < 5:
				continue // Postgres broke a deadlock and picked us. Nothing is done yet, so go again.
			case pe.Code[:2] == "40" || pe.Code == "55P03":
				return nil, busy
			}
		}
		return res, err
	}
}

// job is one undo or restore in progress, within one database transaction.
type job struct {
	conn   *pgconn.PgConn
	tables map[string]*history.Table // as they were when the change was made
	links  []link
	sign   func(seq uint64, partly bool, left string) string // makes the label
	res    Result
}

func (u *Undoer) attempt(ctx context.Context, conn *pgx.Conn, seq uint64, do work) (*Result, error) {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	// Constraints that wait for the commit would fail there, with no way to tell
	// which row was to blame. So have them all checked at once.
	if _, err := tx.Exec(ctx, "SET LOCAL lock_timeout = '4s'"); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, "SET CONSTRAINTS ALL IMMEDIATE"); err != nil {
		return nil, err
	}
	j := &job{conn: conn.PgConn(), tables: u.store.Tables(seq)}
	if j.links, err = findLinks(ctx, conn); err != nil {
		return nil, err
	}
	todo, err := do(conn, j)
	if err != nil {
		return nil, err
	}
	if err := u.tooMany(len(todo)); err != nil {
		return nil, err // rolled back: nothing was changed
	}
	if err := j.apply(ctx, todo); err != nil {
		return nil, err
	}
	if len(j.res.Changes) == 0 {
		return &j.res, nil
	}
	if err := j.moveSequences(ctx, conn); err != nil {
		return nil, err
	}
	// Sign it, so that the history knows what this was and what was left alone.
	j.res.Label = j.sign(seq, describe.Missing(j.res.Left), describe.LeftAlone(j.res.Left, describe.Lookup{Table: func(n string) *history.Table { return j.tables[n] }}))
	if _, err := tx.Exec(ctx, "SELECT pg_logical_emit_message(true, $1, $2)", recorder.LabelPrefix, j.res.Label); err != nil {
		return nil, err
	}
	return &j.res, tx.Commit(ctx)
}

// takeBack compares what a transaction did with how things are now, and returns what
// can be put back.
func (u *Undoer) takeBack(ctx context.Context, conn *pgx.Conn, j *job, steps []step) ([]history.Change, error) {
	why, err := u.unusable(ctx, conn, j)
	if err != nil {
		return nil, err
	}
	steps = slices.DeleteFunc(slices.Clone(steps), func(s step) bool {
		if why[s.table] != "" {
			j.res.Left = append(j.res.Left, describe.Left{Table: s.table, Row: s.any(), Reason: why[s.table]})
		}
		return why[s.table] != ""
	})

	// Look at the rows as they are, and lock them so that they stay that way.
	now, err := j.lockRows(ctx, steps)
	if err != nil {
		return nil, err
	}
	done, err := j.backUnderOldKey(ctx, steps, now)
	if err != nil {
		return nil, err
	}
	var todo []history.Change
	for i, s := range steps {
		if done[i] {
			continue
		}
		change, left := decide(s, j.tables[s.table], now[i])
		if change != nil {
			todo = append(todo, *change)
		}
		if left != nil {
			j.res.Left = append(j.res.Left, *left)
		}
	}
	return todo, nil
}

// unusable names the tables that are gone, renamed or reshaped, or that the recorder
// has given up on, and says which.
func (u *Undoer) unusable(ctx context.Context, conn *pgx.Conn, j *job) (map[string]describe.Reason, error) {
	live, _, err := recorder.FindTables(ctx, conn)
	if err != nil {
		return nil, err
	}
	why := map[string]describe.Reason{}
	for name, then := range j.tables {
		if !slices.ContainsFunc(live, func(now history.Table) bool { return reflect.DeepEqual(now, *then) }) {
			why[name] = describe.Reshaped
		}
	}
	u.store.View(func(st *history.State) {
		for name, t := range st.Tables {
			if t.Stopped != "" && why[name] == "" {
				why[name] = describe.NotRecorded
			}
		}
	})
	return why, nil
}

// link is a foreign key: rows of child belong to rows of parent.
type link struct {
	name          string
	child, parent string // quoted, with their schema
	childCols     []string
	parentCols    []string
	setsNull      bool // ON DELETE SET NULL
}

func findLinks(ctx context.Context, conn *pgx.Conn) ([]link, error) {
	rows, err := conn.Query(ctx, `
		SELECT c.conname, cn.nspname, ct.relname, pn.nspname, pt.relname,
		       ARRAY(SELECT a.attname::text FROM unnest(c.conkey) WITH ORDINALITY k(n, i)
		             JOIN pg_attribute a ON a.attrelid = c.conrelid AND a.attnum = k.n ORDER BY k.i),
		       ARRAY(SELECT a.attname::text FROM unnest(c.confkey) WITH ORDINALITY k(n, i)
		             JOIN pg_attribute a ON a.attrelid = c.confrelid AND a.attnum = k.n ORDER BY k.i),
		       c.confdeltype = 'n'
		FROM pg_constraint c
		JOIN pg_class ct ON ct.oid = c.conrelid JOIN pg_namespace cn ON cn.oid = ct.relnamespace
		JOIN pg_class pt ON pt.oid = c.confrelid JOIN pg_namespace pn ON pn.oid = pt.relnamespace
		WHERE c.contype = 'f' AND c.conparentid = 0`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (l link, err error) {
		var child, parent pgx.Identifier = make([]string, 2), make([]string, 2)
		err = row.Scan(&l.name, &child[0], &child[1], &parent[0], &parent[1], &l.childCols, &l.parentCols, &l.setsNull)
		l.child, l.parent = child.Sanitize(), parent.Sanitize()
		return l, err
	})
}

// --- SQL ---

func quote(name string) string { return pgx.Identifier{name}.Sanitize() }

func fullName(table string) string { return pgx.Identifier{"public", table}.Sanitize() }

// query is a statement under construction. Values travel as text, next to the
// statement and never inside it, with the column's own type. So a value goes back
// in exactly as the change feed sent it.
type query struct {
	sql    strings.Builder
	values [][]byte
	types  []uint32
}

func (q *query) add(s string) { q.sql.WriteString(s) }

func (q *query) value(t *history.Table, i int, v history.Value) {
	if v.Null {
		q.values = append(q.values, nil)
	} else {
		q.values = append(q.values, []byte(v.Text))
	}
	q.types = append(q.types, t.Columns[i].OID)
	fmt.Fprintf(&q.sql, "$%d", len(q.values))
}

// isRow adds the condition that picks one row by its primary key.
func (q *query) isRow(t *history.Table, row history.Row) {
	for n, i := range t.Key {
		if n > 0 {
			q.add(" AND ")
		}
		q.add(quote(t.Columns[i].Name) + " = ")
		q.value(t, i, row[i])
	}
}

func (q *query) into(b *pgconn.Batch) {
	b.ExecParams(q.sql.String(), q.values, q.types, nil, nil)
}

func columnList(t *history.Table) string {
	var names []string
	for _, c := range t.Columns {
		names = append(names, quote(c.Name))
	}
	return strings.Join(names, ", ")
}

// lockRows fetches the present version of each row, or nil if it isn't there.
func (j *job) lockRows(ctx context.Context, steps []step) ([]history.Row, error) {
	out := make([]history.Row, 0, len(steps))
	for part := range slices.Chunk(steps, 500) {
		b := &pgconn.Batch{}
		for _, s := range part {
			t := j.tables[s.table]
			at := s.after // the row may have been given another key
			if at == nil {
				at = s.before
			}
			q := &query{}
			q.add("SELECT " + columnList(t) + " FROM " + fullName(t.Name) + " WHERE ")
			q.isRow(t, at)
			q.add(" FOR UPDATE")
			q.into(b)
		}
		results, err := j.conn.ExecBatch(ctx, b).ReadAll()
		if err != nil {
			return nil, err
		}
		for _, r := range results {
			if len(r.Rows) == 0 {
				out = append(out, nil)
				continue
			}
			out = append(out, rowFrom(r.Rows[0]))
		}
	}
	return out, nil
}

// rowFrom reads the values of one row in an answer from Postgres.
func rowFrom(values [][]byte) history.Row {
	row := make(history.Row, len(values))
	for i, v := range values {
		if v == nil {
			row[i] = history.Null
		} else {
			row[i] = history.Text(string(v))
		}
	}
	return row
}

// backUnderOldKey finds the rows whose primary key was changed and that have their
// old one back already. Looking for them under the new key finds nothing, which
// isn't the same as being gone.
func (j *job) backUnderOldKey(ctx context.Context, steps []step, now []history.Row) (map[int]bool, error) {
	var at []int
	var old []step
	for i, s := range steps {
		if now[i] == nil && s.before != nil && s.after != nil {
			at = append(at, i)
			old = append(old, step{table: s.table, before: s.before})
		}
	}
	rows, err := j.lockRows(ctx, old)
	if err != nil {
		return nil, err
	}
	done := map[int]bool{}
	for n, row := range rows {
		done[at[n]] = row != nil && slices.Equal(row, steps[at[n]].before)
	}
	return done, nil
}

func (j *job) statement(c *history.Change) *query {
	t, q := j.tables[c.Table], &query{}
	name := fullName(c.Table)
	switch c.Op {
	case history.Insert:
		q.add("INSERT INTO " + name + " (" + columnList(t) + ") OVERRIDING SYSTEM VALUE VALUES (")
		for i, v := range c.New {
			if i > 0 {
				q.add(", ")
			}
			q.value(t, i, v)
		}
		q.add(") ON CONFLICT DO NOTHING")
	case history.Update:
		q.add("UPDATE " + name + " SET ")
		first := true
		for i, v := range c.New {
			if v == c.Old[i] {
				continue
			}
			if !first {
				q.add(", ")
			}
			first = false
			q.add(quote(t.Columns[i].Name) + " = ")
			q.value(t, i, v)
		}
		q.add(" WHERE ")
		q.isRow(t, c.Old)
	case history.Delete:
		// A foreign key with CASCADE or SET NULL would quietly change the rows that
		// belong to this one. Whatever still does is newer, so it stays.
		q.add("DELETE FROM " + name + " AS gone WHERE ")
		q.isRow(t, c.Old)
		for _, l := range j.links {
			if l.parent != name {
				continue
			}
			q.add(" AND NOT EXISTS (SELECT FROM " + l.child + " AS c WHERE ")
			for i := range l.childCols {
				if i > 0 {
					q.add(" AND ")
				}
				q.add("c." + quote(l.childCols[i]) + " = gone." + quote(l.parentCols[i]))
			}
			q.add(")")
		}
	}
	return q
}

// --- Carrying it out ---

// blocked says why a change can't be made, for now at least.
type blocked struct {
	why    describe.Reason
	detail string
	link   *link // Orphan: the foreign key that has nothing to point to
}

// try makes one change, or tells what is in the way. A savepoint is always open,
// so that a refused change doesn't spoil the rest of the transaction.
func (j *job) try(ctx context.Context, c *history.Change) (*blocked, error) {
	b := &pgconn.Batch{}
	j.statement(c).into(b)
	b.ExecParams("RELEASE SAVEPOINT one_row", nil, nil, nil, nil)
	b.ExecParams("SAVEPOINT one_row", nil, nil, nil, nil)
	results, err := j.conn.ExecBatch(ctx, b).ReadAll()
	if err == nil {
		switch {
		case results[0].CommandTag.RowsAffected() > 0:
			return nil, nil
		case c.Op == history.Insert:
			return &blocked{why: describe.Taken}, nil
		case c.Op == history.Delete:
			return &blocked{why: describe.InUse}, nil
		}
		return &blocked{why: describe.Gone}, nil
	}
	var pe *pgconn.PgError
	if !errors.As(err, &pe) || !isObstacle(pe) {
		return nil, err
	}
	if _, err := j.conn.Exec(ctx, "ROLLBACK TO SAVEPOINT one_row").ReadAll(); err != nil {
		return nil, err
	}
	switch pe.Code {
	case "23505", "23P01": // unique, exclusion
		return &blocked{why: describe.Taken}, nil
	case "23503": // foreign key
		for i, l := range j.links {
			if l.name == pe.ConstraintName && l.child == fullName(c.Table) && c.Op != history.Delete {
				return &blocked{why: describe.Orphan, link: &j.links[i]}, nil
			}
		}
		return &blocked{why: describe.InUse}, nil
	}
	return &blocked{why: describe.Refused, detail: pe.Message}, nil
}

// tryAll makes many changes in one go, which is far quicker than one by one. If
// anything is in the way of any of them it makes none and returns false.
func (j *job) tryAll(ctx context.Context, cs []history.Change) (bool, error) {
	b := &pgconn.Batch{}
	for i := range cs {
		j.statement(&cs[i]).into(b)
	}
	results, err := j.conn.ExecBatch(ctx, b).ReadAll()
	ok := err == nil && !slices.ContainsFunc(results, func(r *pgconn.Result) bool { return r.CommandTag.RowsAffected() == 0 })
	var pe *pgconn.PgError
	if err != nil && (!errors.As(err, &pe) || !isObstacle(pe)) {
		return false, err
	}
	next := "ROLLBACK TO SAVEPOINT one_row"
	if ok {
		next = "RELEASE SAVEPOINT one_row; SAVEPOINT one_row"
	}
	_, err = j.conn.Exec(ctx, next).ReadAll()
	return ok, err
}

// isObstacle tells a broken rule (a constraint, or a trigger that objects) from
// real trouble such as a deadlock or a lost connection.
func isObstacle(pe *pgconn.PgError) bool { return pe.Code[:2] == "23" || pe.Code == "P0001" }

// apply makes the changes. Foreign keys and unique columns demand a certain order,
// such as houses before the people who live in them. Instead of working out that
// order, it goes over what is left again for as long as that gets anywhere.
func (j *job) apply(ctx context.Context, todo []history.Change) error {
	if _, err := j.conn.Exec(ctx, "SAVEPOINT one_row").ReadAll(); err != nil {
		return err
	}
	for len(todo) > 0 {
		var again []history.Change
		var why []*blocked
		for part := range slices.Chunk(todo, 200) {
			ok, err := j.tryAll(ctx, part)
			if err != nil {
				return err
			}
			if ok {
				j.res.Changes = append(j.res.Changes, part...)
				continue
			}
			for _, c := range part {
				b, err := j.try(ctx, &c)
				if err != nil {
					return err
				}
				if b == nil {
					j.res.Changes = append(j.res.Changes, c)
				} else {
					again, why = append(again, c), append(why, b)
				}
			}
		}
		if len(again) == len(todo) {
			if !j.letGo(again, why) {
				for i, c := range again {
					row := c.New
					if c.Op != history.Insert {
						row = c.Old
					}
					j.res.Left = append(j.res.Left, describe.Left{Table: c.Table, Row: row, Reason: why[i].why, Detail: why[i].detail})
				}
				return nil
			}
			again = slices.DeleteFunc(again, func(c history.Change) bool { return slices.Equal(c.Old, c.New) })
		}
		// Children-first in one pass is parents-first in the next.
		slices.Reverse(again)
		todo = again
	}
	return nil
}

// letGo is for rows that can come back only without what they belonged to, such as
// people whose house can't. It cuts that tie and reports true if it found any.
func (j *job) letGo(todo []history.Change, why []*blocked) bool {
	can := func(i int) bool {
		l := why[i].link
		return l != nil && (todo[i].Op == history.Update || l.setsNull)
	}
	// If the owner is itself about to come back this way, wait for it.
	waits := func(i int) bool {
		for k := range todo {
			if k != i && can(k) && todo[k].Op == history.Insert && fullName(todo[k].Table) == why[i].link.parent &&
				slices.Equal(j.pick(todo[i].Table, todo[i].New, why[i].link.childCols), j.pick(todo[k].Table, todo[k].New, why[i].link.parentCols)) {
				return true
			}
		}
		return false
	}
	var ready, all []int
	for i := range todo {
		if can(i) {
			all = append(all, i)
			if !waits(i) {
				ready = append(ready, i)
			}
		}
	}
	if len(ready) == 0 {
		ready = all // they wait for each other
	}
	for _, i := range ready {
		c, t := &todo[i], j.tables[todo[i].Table]
		j.res.Left = append(j.res.Left, describe.Left{Table: c.Table, Row: c.New, Reason: describe.Orphan, Columns: why[i].link.childCols})
		c.New = slices.Clone(c.New)
		for n, col := range t.Columns {
			if slices.Contains(why[i].link.childCols, col.Name) {
				if c.Op == history.Insert {
					c.New[n] = history.Null
				} else {
					c.New[n] = c.Old[n]
				}
			}
		}
	}
	return len(ready) > 0
}

// pick returns some columns of a row by name.
func (j *job) pick(table string, row history.Row, cols []string) history.Row {
	var out history.Row
	for _, name := range cols {
		for i, c := range j.tables[table].Columns {
			if c.Name == name {
				out = append(out, row[i])
			}
		}
	}
	return out
}

// moveSequences makes sure that new rows get numbers above the ones that came
// back. They could be behind after a TRUNCATE ... RESTART IDENTITY.
func (j *job) moveSequences(ctx context.Context, conn *pgx.Conn) error {
	back := map[string]bool{}
	for _, c := range j.res.Changes {
		if c.Op == history.Insert {
			back[c.Table] = true
		}
	}
	for table := range back {
		for _, c := range j.tables[table].Columns {
			var seq *string
			if err := conn.QueryRow(ctx, "SELECT pg_get_serial_sequence($1, $2)", fullName(table), c.Name).Scan(&seq); err != nil {
				return err
			}
			if seq == nil {
				continue
			}
			if _, err := conn.Exec(ctx, "SELECT setval($1::text::regclass, top) FROM (SELECT max("+quote(c.Name)+")::bigint AS top FROM "+fullName(table)+
				") AS t WHERE top > coalesce(pg_sequence_last_value($1::text::regclass), 0)", *seq); err != nil {
				return err
			}
		}
	}
	return nil
}
