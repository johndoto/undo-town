package bench

import (
	"slices"
	"sync"

	"undo-town/internal/history"
)

// Ledger is the writers' own account of what they committed. Every transaction
// carries a label that nobody else uses, so afterwards each one can be looked for
// in the history: it must be there exactly once, with every row it changed.
type Ledger struct {
	mu        sync.Mutex
	committed map[string]int // label to number of rows changed
	unsure    map[string]int // COMMIT was sent but its answer never came
}

func NewLedger() *Ledger {
	return &Ledger{committed: map[string]int{}, unsure: map[string]int{}}
}

// Committed notes a transaction that Postgres said it committed.
func (l *Ledger) Committed(label string, rows int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.committed[label] = rows
}

// Unsure notes a transaction whose COMMIT got no answer. It may or may not have
// happened, so the history may have it once or not at all, but never twice.
func (l *Ledger) Unsure(label string, rows int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.unsure[label] = rows
}

// Len is the number of transactions known to be committed.
func (l *Ledger) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.committed)
}

// Check goes through a history, one record at a time, and compares it with a ledger.
type Check struct {
	ledger  *Ledger
	seen    map[string]int // label to how many times it was stored
	rows    map[string]int // label to rows stored the first time
	lastLSN uint64
	v       Verdict
}

// Verdict is what a Check found. Lists are of labels, sorted.
type Verdict struct {
	Expected    int // transactions the writers committed
	Found       int // of those, how many are in the history
	Unsure      int // transactions whose COMMIT got no answer
	UnsureFound int // of those, how many are in the history
	Records     int // transactions in the history, including other people's
	Changes     int // row changes in the history

	Lost    []string // committed, but not in the history
	Doubled []string // in the history more than once
	Short   []string // in the history with fewer or more rows than were changed
	Strange []string // in the history with a label that nobody committed

	OutOfOrder int      // transactions whose log position wasn't after the one before
	Gaps       []string // reasons given for gaps in the history
}

// OK is true if nothing was lost, doubled, cut short, made up, or out of order.
func (v Verdict) OK() bool {
	return len(v.Lost)+len(v.Doubled)+len(v.Short)+len(v.Strange)+v.OutOfOrder+len(v.Gaps) == 0
}

func NewCheck(l *Ledger) *Check {
	return &Check{ledger: l, seen: map[string]int{}, rows: map[string]int{}}
}

// See takes the next record of the history, in order.
func (c *Check) See(r *history.Record) {
	switch r.Kind {
	case history.Start:
		// A Start begins a new log, so positions may start lower again. Only
		// the first one is expected: any later one means a gap was reported.
		c.lastLSN = r.LSN
		if r.Gap {
			c.v.Gaps = append(c.v.Gaps, r.Note)
		}
		return
	case history.Position:
		c.lastLSN = max(c.lastLSN, r.LSN)
		return
	case history.Txn:
	default:
		return
	}
	// A transaction must come after everything before it. Postgres's log
	// position is how the recorder knows what it already has, so a repeat
	// that slipped through would show up here first.
	if r.LSN <= c.lastLSN {
		c.v.OutOfOrder++
	}
	c.lastLSN = max(c.lastLSN, r.LSN)
	c.v.Records++
	c.v.Changes += len(r.Changes)
	if r.Label == "" {
		return
	}
	c.seen[r.Label]++
	if c.seen[r.Label] == 1 {
		c.rows[r.Label] = len(r.Changes)
	}
}

// Verdict compares what was seen with the ledger.
func (c *Check) Verdict() Verdict {
	c.ledger.mu.Lock()
	defer c.ledger.mu.Unlock()
	v := c.v
	v.Expected, v.Unsure = len(c.ledger.committed), len(c.ledger.unsure)
	for label, rows := range c.ledger.committed {
		switch n := c.seen[label]; {
		case n == 0:
			v.Lost = append(v.Lost, label)
		default:
			v.Found++
			if c.rows[label] != rows {
				v.Short = append(v.Short, label)
			}
		}
	}
	for label, rows := range c.ledger.unsure {
		if c.seen[label] > 0 {
			v.UnsureFound++
			if c.rows[label] != rows {
				v.Short = append(v.Short, label)
			}
		}
	}
	for label, n := range c.seen {
		_, ok := c.ledger.committed[label]
		_, maybe := c.ledger.unsure[label]
		if !ok && !maybe {
			v.Strange = append(v.Strange, label)
		} else if n > 1 {
			v.Doubled = append(v.Doubled, label)
		}
	}
	for _, l := range [][]string{v.Lost, v.Doubled, v.Short, v.Strange} {
		slices.Sort(l)
	}
	return v
}
