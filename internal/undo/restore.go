package undo

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/jackc/pgx/v5"

	"undo-town/internal/describe"
	"undo-town/internal/history"
)

// Restoring is blunter than undoing. An undo takes back one change and respects what
// came after it. A restore makes a row, or a whole table, what it was at some moment,
// so newer values are replaced on purpose. They stay in the history, and the restore
// can be undone.
//
// The database still has the last word: what its rules don't allow, such as two
// houses on one plot, is left alone and reported.

// UndoRow takes back what record seq did to one row. If the row was deleted or added
// there, then whatever went or came along with it in the same transaction goes with
// it: a house comes back with its shop and the people who lived there.
func (u *Undoer) UndoRow(ctx context.Context, seq uint64, table string, key []string) (*Result, error) {
	return u.undo(ctx, seq, table, key)
}

// RestoreRow puts one row back as it was just after record seq.
func (u *Undoer) RestoreRow(ctx context.Context, seq uint64, table string, key []string) (*Result, error) {
	return u.restore(ctx, seq, table, func(then *history.TableState) (map[string]history.Row, func(*job) (map[string]history.Row, error), error) {
		row := then.ByKey(key)
		if row == nil {
			return nil, nil, noSuchRow
		}
		k := then.KeyOf(row)
		was := then.Rows[k]
		if was == nil {
			return nil, nil, notYet
		}
		return map[string]history.Row{k: was}, func(j *job) (map[string]history.Row, error) {
			now, err := j.lockRows(ctx, []step{{table: table, before: was}})
			if err != nil || now[0] == nil {
				return nil, err
			}
			return map[string]history.Row{k: now[0]}, nil
		}, nil
	})
}

// RestoreTable puts a whole table back as it was just after record seq. Rows that
// were added since are taken away, unless something belongs to them.
func (u *Undoer) RestoreTable(ctx context.Context, seq uint64, table string) (*Result, error) {
	return u.restore(ctx, seq, table, func(then *history.TableState) (map[string]history.Row, func(*job) (map[string]history.Row, error), error) {
		return then.Rows, func(j *job) (map[string]history.Row, error) { return j.lockTable(ctx, &then.Table) }, nil
	})
}

// restore looks up the table as it was. choose returns the rows that should be as they
// were then, and how to read and lock those rows as they are now.
func (u *Undoer) restore(ctx context.Context, seq uint64, table string,
	choose func(then *history.TableState) (map[string]history.Row, func(*job) (map[string]history.Row, error), error)) (*Result, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if seq == 0 || seq > u.store.Last() {
		return nil, noMoment
	}
	if !u.store.SameDatabase(seq) {
		return nil, otherDBThen
	}
	st, err := u.store.StateAt(seq)
	if err != nil {
		return nil, err
	}
	then := st.Tables[table]
	if then == nil {
		return nil, noSuchTable
	}
	if then.Stopped != "" {
		return nil, Problem(fmt.Sprintf("The table %q wasn't being recorded any more at that moment, so nobody knows what was in it.", table))
	}
	want, look, err := choose(then)
	if err != nil {
		return nil, err
	}
	return u.run(ctx, seq, func(conn *pgx.Conn, j *job) ([]history.Change, error) {
		why, err := u.unusable(ctx, conn, j)
		if err != nil {
			return nil, err
		}
		switch why[table] {
		case describe.Reshaped:
			return nil, Problem(fmt.Sprintf("The table %q was dropped, renamed or given other columns since, so its old rows don't fit any more. Nothing was changed.", table))
		case describe.NotRecorded:
			return nil, Problem(fmt.Sprintf("The table %q is no longer being recorded, so this would leave no trace and couldn't be undone. Nothing was changed.", table))
		}
		now, err := look(j)
		if err != nil {
			return nil, err
		}
		j.sign = history.RestoreLabel
		return differences(table, want, now), nil
	})
}

// differences lists the changes that turn the rows in now into those in want.
func differences(table string, want, now map[string]history.Row) []history.Change {
	var away, change, back []history.Change
	for _, k := range slices.Sorted(maps.Keys(now)) {
		if want[k] == nil {
			away = append(away, history.Change{Table: table, Op: history.Delete, Old: now[k]})
		}
	}
	for _, k := range slices.Sorted(maps.Keys(want)) {
		switch {
		case now[k] == nil:
			back = append(back, history.Change{Table: table, Op: history.Insert, New: want[k]})
		case !slices.Equal(now[k], want[k]):
			change = append(change, history.Change{Table: table, Op: history.Update, Old: now[k], New: want[k]})
		}
	}
	return slices.Concat(away, change, back)
}

// lockTable reads a whole table, and keeps everybody else from writing to it until
// this transaction ends. Otherwise rows could slip in between looking and restoring.
func (j *job) lockTable(ctx context.Context, t *history.Table) (map[string]history.Row, error) {
	name := fullName(t.Name)
	results, err := j.conn.Exec(ctx, "LOCK TABLE "+name+" IN SHARE ROW EXCLUSIVE MODE; SELECT "+columnList(t)+" FROM "+name).ReadAll()
	if err != nil {
		return nil, err
	}
	out := map[string]history.Row{}
	for _, values := range results[1].Rows {
		row := rowFrom(values)
		out[t.KeyOf(row)] = row
	}
	return out, nil
}

// family picks the step of one row, and the steps of rows that belonged to it and came
// or went with it. Foreign keys tell which those are.
func (j *job) family(steps []step, table string, key history.Row) (out []step) {
	t := j.tables[table]
	in := make([]bool, len(steps))
	var found []step // to look for the families of
	for i, s := range steps {
		is := func(r history.Row) bool { return r != nil && t.KeyOf(r) == t.KeyOf(key) }
		if s.table == table && (is(s.before) || is(s.after)) {
			in[i] = true
			found = append(found, s)
		}
	}
	for len(found) > 0 {
		owner := found[0]
		found = found[1:]
		if owner.before != nil && owner.after != nil {
			continue // it was there all along, so nothing came or went with it
		}
		for _, l := range j.links {
			if l.parent != fullName(owner.table) {
				continue
			}
			to := j.pick(owner.table, owner.any(), l.parentCols)
			belongs := func(table string, r history.Row) bool {
				return r != nil && slices.Equal(j.pick(table, r, l.childCols), to)
			}
			for i, s := range steps {
				if in[i] || fullName(s.table) != l.child {
					continue
				}
				if was, is := belongs(s.table, s.before), belongs(s.table, s.after); was != is && was == (owner.before != nil) {
					in[i] = true
					found = append(found, s)
				}
			}
		}
	}
	for i, s := range steps {
		if in[i] {
			out = append(out, s)
		}
	}
	return out
}
