package history

import (
	"fmt"
	"time"
)

// TableState is the contents of one table at some moment.
type TableState struct {
	Table
	Rows    map[string]Row // by primary key, see Table.KeyOf
	Stopped string         // why this table is no longer recorded, or ""
}

// State is the contents of every recorded table at some moment. Rows are never
// changed in place, only replaced, so they can be shared between states.
type State struct {
	Seq      uint64
	LSN      uint64
	Time     time.Time
	SystemID string // which Postgres this came from
	Tables   map[string]*TableState
}

// NewState makes an empty state with the given tables.
func NewState(systemID string, tables []Table) *State {
	s := &State{SystemID: systemID, Tables: map[string]*TableState{}}
	for _, t := range tables {
		s.Tables[t.Name] = &TableState{Table: t, Rows: map[string]Row{}}
	}
	return s
}

// RowCount is the number of rows in all tables together.
func (s *State) RowCount() int {
	n := 0
	for _, t := range s.Tables {
		n += len(t.Rows)
	}
	return n
}

// Apply moves the state forward by one record.
//
// A change that doesn't fit, such as deleting a row that isn't there, would mean
// the copy no longer matches the database. Apply does what it can and returns
// an error so that it gets noticed.
func (s *State) Apply(r *Record) error {
	var bad error
	misfit := func(c *Change, what string) {
		if bad == nil {
			bad = fmt.Errorf("record %d: %s on %s: %s", r.Seq, c.Op, c.Table, what)
		}
	}
	switch r.Kind {
	case Stopped:
		if t := s.Tables[r.Table]; t != nil {
			t.Stopped = r.Note
		}
	case Txn:
		for i := range r.Changes {
			c := &r.Changes[i]
			t := s.Tables[c.Table]
			if t == nil {
				misfit(c, "table is not recorded")
				continue
			}
			switch c.Op {
			case Insert:
				k := t.KeyOf(c.New)
				if _, ok := t.Rows[k]; ok {
					misfit(c, "row is already there")
				}
				t.Rows[k] = c.New
			case Update:
				k := t.KeyOf(c.Old)
				if _, ok := t.Rows[k]; !ok {
					misfit(c, "row is missing")
				}
				delete(t.Rows, k)
				t.Rows[t.KeyOf(c.New)] = c.New
			case Delete:
				k := t.KeyOf(c.Old)
				if _, ok := t.Rows[k]; !ok {
					misfit(c, "row is missing")
				}
				delete(t.Rows, k)
			case Truncate:
				t.Rows = map[string]Row{}
			}
		}
	}
	s.Seq, s.LSN, s.Time = r.Seq, r.LSN, r.Time
	return bad
}

// countTruncated fills in how many rows each truncate in r removes, given the
// state just before r.
func (s *State) countTruncated(r *Record) {
	added := map[string]int{} // rows added so far by r itself
	for i := range r.Changes {
		c := &r.Changes[i]
		switch c.Op {
		case Insert:
			added[c.Table]++
		case Delete:
			added[c.Table]--
		case Truncate:
			if t := s.Tables[c.Table]; t != nil {
				c.Removed = len(t.Rows) + added[c.Table]
				added[c.Table] = -len(t.Rows)
			}
		}
	}
}
