package history

import (
	"encoding/binary"
	"errors"
	"fmt"
	"time"
)

// The bytes of a record are a plain list of fields: numbers as varints (small
// numbers take one byte) and strings as a length followed by the text. There is
// no field naming or versioning per record. The version is in the file header.
//
// A value in a row is written as one number, then maybe some text:
//
//	0        NULL
//	1        same as the old row (only in the new row of an update)
//	n+2      a text of n bytes, which follows
//
// "Same as the old row" matters because most updates touch one column out of
// many. The old row is always stored in full, since undo needs it.
const (
	tagNull = 0
	tagSame = 1
	tagText = 2
)

var errCorrupt = errors.New("record is damaged")

type encoder struct{ b []byte }

func (e *encoder) uint(v uint64) { e.b = binary.AppendUvarint(e.b, v) }
func (e *encoder) int(v int64)   { e.b = binary.AppendVarint(e.b, v) }
func (e *encoder) str(s string)  { e.uint(uint64(len(s))); e.b = append(e.b, s...) }
func (e *encoder) time(t time.Time) {
	e.int(t.UnixMicro())
}
func (e *encoder) bool(v bool) {
	if v {
		e.b = append(e.b, 1)
	} else {
		e.b = append(e.b, 0)
	}
}

// row writes a row. If base is given, values equal to it are written as "same".
func (e *encoder) row(r, base Row) {
	e.uint(uint64(len(r)))
	for i, v := range r {
		switch {
		case i < len(base) && base[i] == v:
			e.uint(tagSame)
		case v.Null:
			e.uint(tagNull)
		default:
			e.uint(uint64(len(v.Text)) + tagText)
			e.b = append(e.b, v.Text...)
		}
	}
}

// decoder reads what encoder wrote. After the first problem it only returns
// zero values, and err says what went wrong, so callers can check once at the end.
type decoder struct {
	b   []byte
	err error
}

func (d *decoder) fail() {
	if d.err == nil {
		d.err = errCorrupt
	}
	d.b = nil
}

func (d *decoder) uint() uint64 {
	v, n := binary.Uvarint(d.b)
	if n <= 0 {
		d.fail()
		return 0
	}
	d.b = d.b[n:]
	return v
}

func (d *decoder) int() int64 {
	v, n := binary.Varint(d.b)
	if n <= 0 {
		d.fail()
		return 0
	}
	d.b = d.b[n:]
	return v
}

func (d *decoder) take(n uint64) string {
	if n > uint64(len(d.b)) {
		d.fail()
		return ""
	}
	s := string(d.b[:n])
	d.b = d.b[n:]
	return s
}

func (d *decoder) str() string     { return d.take(d.uint()) }
func (d *decoder) bool() bool      { return d.take(1) == "\x01" }
func (d *decoder) time() time.Time { return time.UnixMicro(d.int()).UTC() }

// count reads the length of a list. Every item takes at least one byte, so a
// count larger than what's left is damage, not a reason to allocate gigabytes.
func (d *decoder) count() int {
	n := d.uint()
	if n > uint64(len(d.b)) {
		d.fail()
		return 0
	}
	return int(n)
}

func (d *decoder) row(base Row) Row {
	n := d.count()
	if n == 0 {
		return nil
	}
	r := make(Row, n)
	for i := range r {
		switch tag := d.uint(); tag {
		case tagNull:
			r[i] = Null
		case tagSame:
			if i >= len(base) {
				d.fail()
				return nil
			}
			r[i] = base[i]
		default:
			r[i].Text = d.take(tag - tagText)
		}
	}
	return r
}

func encodeRecord(r *Record) []byte {
	e := &encoder{b: make([]byte, 0, 256)}
	e.uint(r.Seq)
	e.b = append(e.b, byte(r.Kind))
	e.uint(r.LSN)
	e.time(r.Time)
	switch r.Kind {
	case Txn:
		e.uint(uint64(r.XID))
		e.str(r.Label)
		// Table names are written once, then referred to by position.
		index := map[string]uint64{}
		var names []string
		for _, c := range r.Changes {
			if _, ok := index[c.Table]; !ok {
				index[c.Table] = uint64(len(names))
				names = append(names, c.Table)
			}
		}
		e.uint(uint64(len(names)))
		for _, n := range names {
			e.str(n)
		}
		e.uint(uint64(len(r.Changes)))
		for _, c := range r.Changes {
			e.uint(index[c.Table])
			e.b = append(e.b, byte(c.Op))
			switch c.Op {
			case Insert:
				e.row(c.New, nil)
			case Update:
				e.row(c.Old, nil)
				e.row(c.New, c.Old)
			case Delete:
				e.row(c.Old, nil)
			case Truncate:
				e.uint(uint64(c.Removed))
			}
		}
	case Start:
		e.str(r.Note)
		e.bool(r.Gap)
	case Stopped:
		e.str(r.Table)
		e.str(r.Note)
	}
	return e.b
}

func decodeRecord(b []byte) (*Record, error) {
	d := &decoder{b: b}
	r := &Record{Seq: d.uint()}
	if k := d.take(1); k != "" {
		r.Kind = Kind(k[0])
	}
	r.LSN = d.uint()
	r.Time = d.time()
	switch r.Kind {
	case Txn:
		r.XID = uint32(d.uint())
		r.Label = d.str()
		names := make([]string, d.count())
		for i := range names {
			names[i] = d.str()
		}
		r.Changes = make([]Change, d.count())
		for i := range r.Changes {
			c := &r.Changes[i]
			t := d.uint()
			op := d.take(1)
			if d.err != nil || t >= uint64(len(names)) {
				return nil, errCorrupt
			}
			c.Table, c.Op = names[t], Op(op[0])
			switch c.Op {
			case Insert:
				c.New = d.row(nil)
			case Update:
				c.Old = d.row(nil)
				c.New = d.row(c.Old)
			case Delete:
				c.Old = d.row(nil)
			case Truncate:
				c.Removed = int(d.uint())
			default:
				return nil, errCorrupt
			}
		}
	case Start:
		r.Note = d.str()
		r.Gap = d.bool()
	case Stopped:
		r.Table = d.str()
		r.Note = d.str()
	case Position:
	default:
		return nil, fmt.Errorf("%w: unknown kind %d", errCorrupt, r.Kind)
	}
	if d.err == nil && len(d.b) != 0 {
		d.fail()
	}
	return r, d.err
}
