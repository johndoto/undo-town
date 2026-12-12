// Package history is the memory of Undo Town: every committed change to the
// database, kept in plain files on disk.
//
// It has three ideas in it, one per file pair:
//
//   - record.go, codec.go: a Record is one committed transaction. Whole
//     transactions are the unit of storage, so half of one can never be seen.
//   - segment.go, snapshot.go: records are appended to segment files, each
//     with a checksum. Now and then the full contents of every table are saved
//     as a snapshot, so that looking back doesn't mean starting from the start.
//   - state.go, store.go: replaying records over a snapshot gives the tables as
//     they were after any record.
package history

import (
	"fmt"
	"hash/maphash"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Value is one column of one row, in the text form Postgres uses. Keeping text
// means the recorder never has to understand a type to store it faithfully.
type Value struct {
	Text string
	Null bool
}

// Text makes a non-null Value.
func Text(s string) Value { return Value{Text: s} }

// Null is the SQL NULL.
var Null = Value{Null: true}

// Row holds one value per column, in the table's column order.
type Row []Value

// Column describes one column of a recorded table.
type Column struct {
	Name string
	Type string // as Postgres prints it, for example "timestamp with time zone"
	OID  uint32 // the type's id, which the change feed sends
	Mod  int32  // the type's modifier, such as the 20 in varchar(20)
}

// Table describes a recorded table. Key lists the positions of the primary key
// columns, because a change is matched to its row by primary key.
type Table struct {
	ID      uint32 // Postgres's own number for it, which stays the same when it is renamed
	Name    string
	Columns []Column
	Key     []int
}

// KeyOf builds a map key from a row's primary key values. Each part is prefixed
// with its length so that ("ab","c") and ("a","bc") stay different.
func (t *Table) KeyOf(row Row) string {
	var b strings.Builder
	for _, i := range t.Key {
		if i < len(row) {
			fmt.Fprintf(&b, "%d:%s", len(row[i].Text), row[i].Text)
		}
	}
	return b.String()
}

// Op says what a Change did.
type Op byte

const (
	Insert   Op = 'I'
	Update   Op = 'U'
	Delete   Op = 'D'
	Truncate Op = 'T'
)

func (o Op) String() string {
	switch o {
	case Insert:
		return "insert"
	case Update:
		return "update"
	case Delete:
		return "delete"
	case Truncate:
		return "truncate"
	}
	return fmt.Sprintf("op(%d)", byte(o))
}

// Change is what happened to one row, or to a whole table for a Truncate.
type Change struct {
	Table string
	Op    Op
	Old   Row // the row before: updates and deletes
	New   Row // the row after: inserts and updates

	// Removed is the number of rows a Truncate emptied out. Postgres only says
	// "this table was truncated", so the store counts them itself. The rows can
	// be rebuilt from the records before this one.
	Removed int
}

// Kind says what a Record is.
type Kind byte

const (
	// Txn is one committed transaction.
	Txn Kind = 1
	// Start marks the place where recording began, or began again after a gap.
	// A snapshot with the same number holds the tables at that moment.
	Start Kind = 2
	// Stopped says that one table is no longer recorded, and why.
	Stopped Kind = 3
	// Position only notes how far the change feed has been read, so that
	// Postgres can throw away log we have no more use for. It is never listed.
	Position Kind = 4
)

func (k Kind) String() string {
	switch k {
	case Txn:
		return "change"
	case Start:
		return "start"
	case Stopped:
		return "stopped"
	case Position:
		return "position"
	}
	return fmt.Sprintf("kind(%d)", byte(k))
}

// Record is one entry in the history.
type Record struct {
	Seq  uint64 // 1, 2, 3 ... with no holes, so a lost record would show
	Kind Kind
	LSN  uint64    // where this ended in Postgres's log. Never goes backwards except at a Start.
	Time time.Time // commit time, to the microsecond

	XID     uint32   // Txn: the Postgres transaction id
	Label   string   // Txn: a note the writer attached with pg_logical_emit_message
	Changes []Change // Txn: in the order they happened

	Table string // Stopped: which table
	Note  string // Start and Stopped: the reason, in plain words
	Gap   bool   // Start: true if changes before this point may be missing
}

// KeyValues returns a row's primary key, one value per key column.
func (t *Table) KeyValues(row Row) []string {
	out := make([]string, len(t.Key))
	for n, i := range t.Key {
		out[n] = row[i].Text
	}
	return out
}

// ByKey makes a row of which only the primary key is filled in, to look others up
// with. It returns nil if that isn't the right number of values.
func (t *Table) ByKey(values []string) Row {
	if len(values) != len(t.Key) {
		return nil
	}
	row := make(Row, len(t.Columns))
	for n, i := range t.Key {
		row[i] = Text(values[n])
	}
	return row
}

// RepairKind says in which way a transaction put something back.
type RepairKind string

const (
	WholeUndo RepairKind = "undo"        // it took back a whole transaction
	RowUndo   RepairKind = "undo row of" // it took back what a transaction did to one row
	Restore   RepairKind = "restore"     // it put a row or a table back as it was after a record
)

// Repair is what a label tells about a transaction that put something back.
type Repair struct {
	How    RepairKind
	Of     uint64 // the record it goes back to, or 0 if this isn't a repair
	Partly bool   // something is still missing
	Left   string // what was left alone and why, if anything
}

// label writes a repair down, for example "undo 12 partly: The shop couldn't come back".
func (p Repair) label() string {
	label := fmt.Sprintf("%s %d", p.How, p.Of)
	if p.Partly {
		label += " partly"
	}
	if p.Left != "" {
		label += ": " + p.Left
	}
	return label
}

// These make the labels that mark a transaction as a repair.
func UndoLabel(seq uint64, partly bool, left string) string {
	return Repair{WholeUndo, seq, partly, left}.label()
}
func RowUndoLabel(seq uint64, partly bool, left string) string {
	return Repair{RowUndo, seq, partly, left}.label()
}
func RestoreLabel(seq uint64, partly bool, left string) string {
	return Repair{Restore, seq, partly, left}.label()
}

// Repairs reads such a label. Anyone can write labels, so one that points forwards
// is not believed.
func (r *Record) Repairs() Repair {
	for _, how := range []RepairKind{RowUndo, WholeUndo, Restore} {
		rest, ok := strings.CutPrefix(r.Label, string(how)+" ")
		if !ok {
			continue
		}
		number, left, _ := strings.Cut(rest, ": ")
		number, partly := strings.CutSuffix(number, " partly")
		seq, err := strconv.ParseUint(number, 10, 64)
		if err == nil && seq > 0 && seq < r.Seq {
			return Repair{how, seq, partly, left}
		}
	}
	return Repair{}
}

// Undoes tells which record r takes back as a whole, or 0.
func (r *Record) Undoes() (seq uint64, partly bool, left string) {
	if p := r.Repairs(); p.How == WholeUndo {
		return p.Of, p.Partly, p.Left
	}
	return 0, false, ""
}

// Rows is the number of rows a transaction touched. A truncate counts as every
// row it removed.
func (r *Record) Rows() int {
	n := 0
	for i := range r.Changes {
		if r.Changes[i].Op == Truncate {
			n += r.Changes[i].Removed
		} else {
			n++
		}
	}
	return n
}

// Same tells whether an update wrote a row again without changing it. Postgres
// sends those too, because to Postgres it is a new version of the row.
func (c *Change) Same() bool { return c.Op == Update && slices.Equal(c.Old, c.New) }

var rowSeed = maphash.MakeSeed()

// Same tells whether a transaction left every row as it was, all in all.
//
// That is so if the rows it put in are exactly the rows it took out, in any order.
// Each row is hashed, the hashes that went in are added and the ones that went out
// subtracted, which needs next to no memory however large the transaction is.
func (r *Record) Same() bool {
	var h maphash.Hash
	h.SetSeed(rowSeed)
	hash := func(table string, row Row) uint64 {
		if row == nil {
			return 0
		}
		h.Reset()
		maphash.WriteComparable(&h, table)
		for _, v := range row {
			maphash.WriteComparable(&h, v)
		}
		return h.Sum64()
	}
	var sum uint64
	for i := range r.Changes {
		c := &r.Changes[i]
		if c.Op == Truncate && c.Removed > 0 {
			return false // which rows those were isn't known here
		}
		if !c.Same() {
			sum += hash(c.Table, c.New) - hash(c.Table, c.Old)
		}
	}
	return sum == 0
}
