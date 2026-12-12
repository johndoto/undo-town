// Package recorder listens to Postgres's change feed and writes what it hears to
// the history.
package recorder

import (
	"fmt"
	"strings"

	"github.com/jackc/pglogrepl"

	"undo-town/internal/history"
)

// LabelPrefix marks messages that are meant for the history. Anyone can attach a
// note to their transaction with
//
//	SELECT pg_logical_emit_message(true, 'undo-town', 'some text');
//
// and it travels through the change feed with the changes themselves. The
// townsfolk sign what they do with it, and an undo says what it undoes.
const LabelPrefix = "undo-town"

// decoder turns the messages of one replication session into whole transactions.
//
// Postgres sends a transaction as Begin, the changes, then Commit, and only after
// it has committed, so there is never anything to take back. Before the first
// change to a table in a session it sends a Relation message with the table's
// columns, and again whenever those columns have changed.
type decoder struct {
	tables  map[string]*history.Table // the shapes we are recording
	ids     map[uint32]string         // Postgres's table number to the name we record it under
	stopped map[string]bool           // tables we gave up on
	names   map[uint32]string         // the tables described in this session; "" means ignore
	txn     *history.Record           // the transaction being received, if any
}

func newDecoder(st *history.State) *decoder {
	d := &decoder{tables: map[string]*history.Table{}, ids: map[uint32]string{}, stopped: map[string]bool{}, names: map[uint32]string{}}
	for name, t := range st.Tables {
		d.tables[name] = &t.Table
		d.ids[t.ID] = name
		d.stopped[name] = t.Stopped != ""
	}
	return d
}

// handle takes the next message. It returns the records that are ready to store:
// usually none, one transaction at a Commit, and a Stopped record as soon as a
// table turns out to have a new shape or a new name.
func (d *decoder) handle(msg pglogrepl.Message, lastLSN uint64) ([]*history.Record, error) {
	switch m := msg.(type) {
	case *pglogrepl.BeginMessage:
		d.txn = &history.Record{Kind: history.Txn, XID: m.Xid, Time: m.CommitTime.UTC()}
	case *pglogrepl.CommitMessage:
		r := d.txn
		d.txn = nil
		if r == nil {
			return nil, fmt.Errorf("a commit arrived without a begin")
		}
		r.LSN = uint64(m.TransactionEndLSN)
		// After a restart the feed may repeat transactions we already have.
		// They arrive in log order, so comparing positions is enough.
		if len(r.Changes) == 0 || r.LSN <= lastLSN {
			return nil, nil
		}
		return []*history.Record{r}, nil
	case *pglogrepl.RelationMessage:
		return d.relation(m, lastLSN), nil
	case *pglogrepl.InsertMessage:
		return nil, d.change(m.RelationID, history.Insert, nil, m.Tuple)
	case *pglogrepl.UpdateMessage:
		return nil, d.change(m.RelationID, history.Update, m.OldTuple, m.NewTuple)
	case *pglogrepl.DeleteMessage:
		return nil, d.change(m.RelationID, history.Delete, m.OldTuple, nil)
	case *pglogrepl.TruncateMessage:
		for _, id := range m.RelationIDs {
			if err := d.change(id, history.Truncate, nil, nil); err != nil {
				return nil, err
			}
		}
	case *pglogrepl.LogicalDecodingMessage:
		if d.txn != nil && m.Transactional && m.Prefix == LabelPrefix {
			d.txn.Label = string(m.Content)
		}
	}
	return nil, nil
}

// relation learns which table a number stands for. A table is recognised by that
// number and not by its name, because names can change, and a name that was given
// up can be taken by another table.
func (d *decoder) relation(m *pglogrepl.RelationMessage, lastLSN uint64) []*history.Record {
	d.names[m.RelationID] = ""
	name, ours := d.ids[m.RelationID]
	var why string
	switch {
	case ours:
		if why = nameChange(name, m); why == "" {
			why = shapeChange(d.tables[name], m)
		}
	case m.Namespace == "public" && d.tables[m.RelationName] != nil:
		name, why = m.RelationName, "another table has taken its name"
	default:
		return nil // published, but never recorded
	}
	if d.stopped[name] {
		return nil
	}
	if why == "" {
		d.names[m.RelationID] = name
		return nil
	}
	d.stopped[name] = true
	r := &history.Record{Kind: history.Stopped, LSN: lastLSN, Table: name, Note: why}
	if d.txn != nil {
		r.Time = d.txn.Time
	}
	return []*history.Record{r}
}

// nameChange says how a table's name or schema differs from the recorded one, or
// returns "" if it is still the same.
func nameChange(name string, m *pglogrepl.RelationMessage) string {
	var parts []string
	if m.Namespace != "public" {
		parts = append(parts, fmt.Sprintf("moved to the schema \"%s\"", m.Namespace))
	}
	if m.RelationName != name {
		parts = append(parts, fmt.Sprintf("renamed to \"%s\"", m.RelationName))
	}
	if len(parts) == 0 {
		return ""
	}
	return "it was " + strings.Join(parts, " and ")
}

// shapeChange compares the columns Postgres is about to send with the ones we
// know. It returns "" if they match, or what is different.
func shapeChange(t *history.Table, m *pglogrepl.RelationMessage) string {
	if m.ReplicaIdentity != 'f' {
		return "Postgres no longer sends the old values of its rows (REPLICA IDENTITY isn't FULL any more)"
	}
	known := map[string]history.Column{}
	for _, c := range t.Columns {
		known[c.Name] = c
	}
	var added, changed []string
	for _, c := range m.Columns {
		k, ok := known[c.Name]
		switch {
		case !ok:
			added = append(added, c.Name)
		case k.OID != c.DataType || k.Mod != c.TypeModifier:
			changed = append(changed, c.Name)
		}
		delete(known, c.Name)
	}
	var parts []string
	if len(added) > 0 {
		parts = append(parts, "new column "+strings.Join(added, ", "))
	}
	if len(known) > 0 {
		var gone []string
		for _, c := range t.Columns {
			if _, ok := known[c.Name]; ok {
				gone = append(gone, c.Name)
			}
		}
		parts = append(parts, "column "+strings.Join(gone, ", ")+" is gone")
	}
	if len(changed) > 0 {
		parts = append(parts, "column "+strings.Join(changed, ", ")+" has another type")
	}
	if len(parts) == 0 {
		for i, c := range m.Columns {
			if t.Columns[i].Name != c.Name {
				return "its columns are in another order"
			}
		}
	}
	return strings.Join(parts, "; ")
}

func (d *decoder) change(rel uint32, op history.Op, old, new *pglogrepl.TupleData) error {
	name, ok := d.names[rel]
	if !ok {
		return fmt.Errorf("%s on table number %d, which was never described", op, rel)
	}
	if d.txn == nil {
		return fmt.Errorf("%s on %s outside a transaction", op, name)
	}
	if name == "" {
		return nil
	}
	width := len(d.tables[name].Columns)
	c := history.Change{Table: name, Op: op}
	var err error
	if op == history.Update || op == history.Delete {
		if old == nil {
			return fmt.Errorf("%s on %s came without the old row", op, name)
		}
		if c.Old, err = rowOf(old, nil, width); err != nil {
			return fmt.Errorf("%s on %s: %w", op, name, err)
		}
	}
	if op == history.Insert || op == history.Update {
		if c.New, err = rowOf(new, c.Old, width); err != nil {
			return fmt.Errorf("%s on %s: %w", op, name, err)
		}
	}
	d.txn.Changes = append(d.txn.Changes, c)
	return nil
}

// rowOf copies the values out of a message. Postgres leaves out large values that
// an update didn't touch. Those are taken from the old row.
func rowOf(t *pglogrepl.TupleData, old history.Row, width int) (history.Row, error) {
	if t == nil || len(t.Columns) != width {
		return nil, fmt.Errorf("expected %d columns", width)
	}
	r := make(history.Row, width)
	for i, c := range t.Columns {
		switch c.DataType {
		case pglogrepl.TupleDataTypeNull:
			r[i] = history.Null
		case pglogrepl.TupleDataTypeText:
			r[i] = history.Text(string(c.Data))
		case pglogrepl.TupleDataTypeToast:
			if old == nil {
				return nil, fmt.Errorf("column %d was left out and there is no old row", i+1)
			}
			r[i] = old[i]
		default:
			return nil, fmt.Errorf("column %d has unknown format %q", i+1, c.DataType)
		}
	}
	return r, nil
}
