package history

import (
	"errors"
	"fmt"
	"hash/maphash"
	"slices"
)

// This file answers "what happened to this row?".
//
// Reading the whole history for every question would be slow, and an index of every
// row would grow without end. So each record gets 64 bits instead, and each row it
// touched sets one of them, picked by its primary key. A record whose bit isn't set
// can't have touched the row, which rules out nearly all of them without reading a
// single byte from disk. A bit that is set only means "perhaps", so those are read.

const anyRow = ^uint64(0)

func rowMark(table string, t *Table, row Row) uint64 {
	var h maphash.Hash
	h.SetSeed(rowSeed)
	maphash.WriteComparable(&h, table)
	for _, i := range t.Key {
		if i < len(row) {
			maphash.WriteComparable(&h, row[i].Text)
		}
	}
	return 1 << (h.Sum64() & 63)
}

func (s *Store) rowMarks(r *Record) uint64 {
	switch {
	case r.Kind == Position:
		return 0
	case r.Kind != Txn || len(s.shapes) == 0:
		return anyRow
	}
	tables := s.shapes[len(s.shapes)-1].tables
	var marks uint64
	for i := range r.Changes {
		c := &r.Changes[i]
		t := tables[c.Table]
		if t == nil || c.Op == Truncate {
			return anyRow // which rows those were isn't in the record
		}
		if c.Old != nil {
			marks |= rowMark(c.Table, t, c.Old)
		}
		if c.New != nil {
			marks |= rowMark(c.Table, t, c.New)
		}
	}
	return marks
}

// RowChange is what one record did to one row, all in all.
type RowChange struct {
	*Record     // Kind is Start where recording began or went on after a gap, and Stopped if the table was given up
	Old     Row // nil if the row wasn't there before
	New     Row // nil if it wasn't there after
	Others  int // how many other changes to rows were in the same transaction
}

// RowPlace is where to go on reading the history of a row.
type RowPlace struct {
	Key    []string
	Before uint64
}

// ErrNoSuchRow means that no row can have that table and key.
var ErrNoSuchRow = errors.New("there is no such table, or its key looks different")

// RowHistory lists what happened to the row with the given primary key, newest first.
// It starts with the record before the given one, or with the newest if before is 0,
// and returns at most limit changes and where to go on, or nil at the beginning.
//
// The row is followed back through changes of its key. Records that left it as it was
// aren't listed.
func (s *Store) RowHistory(table string, key []string, before uint64, limit int) (list []RowChange, next *RowPlace, err error) {
	s.mu.RLock()
	index := s.index // entries never change, so this can be read without the lock
	s.mu.RUnlock()
	if n := uint64(len(index)) + 1; before == 0 || before > n {
		before = n
	}
	t := s.Tables(before - 1)[table]
	if t == nil || t.ByKey(key) == nil {
		return nil, nil, ErrNoSuchRow
	}
	row := t.ByKey(key)
	mark := rowMark(table, t, row)
	for seq := before - 1; seq > 0; seq-- {
		if index[seq-1].rowMarks&mark == 0 {
			continue
		}
		if len(list) == limit {
			return list, &RowPlace{t.KeyValues(row), seq + 1}, nil
		}
		r, err := s.Read(seq)
		if err != nil {
			return nil, nil, err
		}
		if shape := s.Tables(seq)[table]; shape == nil {
			return list, nil, nil // it wasn't recorded yet
		} else {
			t = shape
		}
		switch r.Kind {
		case Stopped:
			if r.Table == table {
				list = append(list, RowChange{Record: r})
			}
		case Start:
			old, now, begins, err := s.acrossStart(r, t, row)
			if err != nil {
				return nil, nil, err
			}
			if !slices.Equal(old, now) {
				list = append(list, RowChange{Record: r, Old: old, New: now})
			}
			if begins {
				return list, nil, nil
			}
		case Txn:
			c, err := s.didTo(r, t, row)
			if err != nil {
				return nil, nil, err
			}
			if !slices.Equal(c.Old, c.New) {
				list = append(list, c)
			}
			if c.Old != nil {
				row = c.Old // it may have had another key before
				mark = rowMark(table, t, row)
			}
		}
	}
	return list, nil, nil
}

// didTo sums up what r did to the row that has the key of row after it, or that had it
// before. Both sides are nil if it did nothing.
func (s *Store) didTo(r *Record, t *Table, row Row) (RowChange, error) {
	out := RowChange{Record: r, Others: r.Rows()}
	touched := false
	step := func(old, new Row) {
		if !touched {
			touched, out.New = true, new
		}
		out.Old = old
		out.Others--
		if old != nil {
			row = old
		}
	}
	for i := len(r.Changes) - 1; i >= 0; i-- {
		c := &r.Changes[i]
		switch {
		case c.Table != t.Name:
		case c.Op == Truncate:
			if c.Removed == 0 {
				continue
			}
			st, err := s.StateAt(r.Seq - 1)
			if err != nil {
				return out, err
			}
			st.Apply(&Record{Kind: Txn, Changes: r.Changes[:i]})
			if old := st.Tables[t.Name].Rows[t.KeyOf(row)]; old != nil {
				step(old, nil)
			}
		case c.New != nil && t.sameKey(c.New, row), c.Old != nil && t.sameKey(c.Old, row):
			step(c.Old, c.New)
		}
	}
	return out, nil
}

// acrossStart compares a row just before and just after a Start record, which is all
// there is to know about a gap. begins is true if the history of this database starts
// there.
func (s *Store) acrossStart(r *Record, t *Table, row Row) (old, now Row, begins bool, err error) {
	after, err := readSnapshot(s.dir, r.Seq)
	if err != nil {
		return nil, nil, false, err
	}
	now = after.Tables[t.Name].Rows[t.KeyOf(row)]
	if r.Seq == 1 {
		return nil, now, true, nil
	}
	before, err := s.StateAt(r.Seq - 1)
	if err != nil {
		return nil, nil, false, fmt.Errorf("the moment before a gap: %w", err)
	}
	was := before.Tables[t.Name]
	if before.SystemID != after.SystemID || was == nil || len(was.Key) != len(t.Key) {
		return nil, now, true, nil
	}
	return was.Rows[t.KeyOf(row)], now, false, nil
}

func (t *Table) sameKey(a, b Row) bool {
	return !slices.ContainsFunc(t.Key, func(i int) bool { return a[i] != b[i] })
}
