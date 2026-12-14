// Package undo takes back one transaction and keeps everything that came after it.
//
// It works in three steps:
//
//   - net (plan.go) boils the transaction down to one step for each row: what it
//     was before, and what the transaction left behind.
//   - decide (plan.go) compares that with the row as it is now. Only what is still
//     as the transaction left it is put back. Newer changes win.
//   - apply (apply.go) carries it out with ordinary SQL, in one transaction.
//
// History is never rewritten: the undo is a new change, recorded like any other,
// and so it can be undone too.
package undo

import (
	"maps"
	"slices"

	"undo-town/internal/describe"
	"undo-town/internal/history"
)

// step is what a transaction did to one row, all in all. No before means the
// transaction added the row, and no after means it deleted it.
type step struct {
	table         string
	before, after history.Row
}

// any returns a version of the row, to call it by its name.
func (s step) any() history.Row {
	if s.before != nil {
		return s.before
	}
	return s.after
}

// expand replaces each truncate by the deletes it amounts to. Postgres doesn't
// say which rows a truncate removed, but st, the tables just before r, does.
// st is used up.
func expand(r *history.Record, st *history.State) *history.Record {
	out := *r
	out.Changes = nil
	for _, c := range r.Changes {
		t := st.Tables[c.Table]
		if c.Op != history.Truncate || t == nil {
			out.Changes = append(out.Changes, c)
		} else {
			for _, k := range slices.Sorted(maps.Keys(t.Rows)) {
				out.Changes = append(out.Changes, history.Change{Table: c.Table, Op: history.Delete, Old: t.Rows[k]})
			}
		}
		st.Apply(&history.Record{Kind: history.Txn, Changes: []history.Change{c}})
	}
	return &out
}

// net adds up everything that happened to each row, following rows whose primary
// key was changed. Rows that ended up as they were are left out.
func net(r *history.Record, tables map[string]*history.Table) []step {
	var all []*step
	at := map[[2]string]*step{} // table and present key to its step
	for _, c := range r.Changes {
		t := tables[c.Table]
		if t == nil || c.Op == history.Truncate {
			continue // see expand
		}
		var s *step
		if c.Old != nil {
			k := [2]string{c.Table, t.KeyOf(c.Old)}
			if s = at[k]; s == nil {
				s = &step{table: c.Table, before: c.Old}
				all = append(all, s)
			}
			if c.New != nil {
				delete(at, k)
			} else {
				at[k] = s // if the same key comes back, it's the same row
			}
		}
		if c.New != nil {
			k := [2]string{c.Table, t.KeyOf(c.New)}
			if s == nil {
				if s = at[k]; s == nil {
					s = &step{table: c.Table}
					all = append(all, s)
				}
			}
			at[k] = s
		}
		s.after = c.New
	}
	var out []step
	for _, s := range all {
		if !slices.Equal(s.before, s.after) {
			out = append(out, *s)
		}
	}
	return out
}

// decide works out how to take back one step, given the row as it is now (nil if
// it isn't there). It returns the change to make, or nil, and what has to be left
// alone, or nil. Both are nil if there is nothing to do.
func decide(s step, t *history.Table, now history.Row) (*history.Change, *describe.Left) {
	leave := func(why describe.Reason, cols ...string) *describe.Left {
		return &describe.Left{Table: s.table, Row: s.any(), Reason: why, Columns: cols}
	}
	switch {
	case s.after == nil: // deleted, so put it back
		switch {
		case now == nil:
			return &history.Change{Table: s.table, Op: history.Insert, New: s.before}, nil
		case slices.Equal(now, s.before):
			return nil, nil
		}
		return nil, leave(describe.Returned)
	case s.before == nil: // added, so take it away
		switch {
		case now == nil:
			return nil, nil
		case slices.Equal(now, s.after):
			return &history.Change{Table: s.table, Op: history.Delete, Old: now}, nil
		}
		return nil, leave(describe.Changed)
	case now == nil:
		return nil, leave(describe.Gone)
	}
	// Changed, so look at each column by itself. Somebody may have changed the mood
	// of a person since, which is no reason not to give them their home back.
	target := slices.Clone(now)
	var newer []string
	for i := range s.before {
		switch {
		case s.before[i] == s.after[i] || now[i] == s.before[i]:
		case now[i] == s.after[i]:
			target[i] = s.before[i]
		default:
			newer = append(newer, t.Columns[i].Name)
		}
	}
	var left *describe.Left
	if len(newer) > 0 {
		left = leave(describe.Changed, newer...)
	}
	if slices.Equal(target, now) {
		return nil, left
	}
	return &history.Change{Table: s.table, Op: history.Update, Old: now, New: target}, left
}
