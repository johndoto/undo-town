package recorder

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pglogrepl"

	"undo-town/internal/history"
)

var when = time.Date(2030, 5, 6, 7, 8, 9, 0, time.UTC)

func testDecoder() *decoder {
	return newDecoder(history.NewState("sys", []history.Table{
		{ID: 1, Name: "houses", Key: []int{0}, Columns: []history.Column{{Name: "id", OID: 20, Mod: -1}, {Name: "roof", OID: 25, Mod: -1}}},
		{ID: 2, Name: "trees", Key: []int{0}, Columns: []history.Column{{Name: "id", OID: 20, Mod: -1}}},
	}))
}

func relation(id uint32, name string, cols ...string) *pglogrepl.RelationMessage {
	m := &pglogrepl.RelationMessage{RelationID: id, Namespace: "public", RelationName: name, ReplicaIdentity: 'f'}
	for _, c := range cols {
		oid := uint32(25)
		if c == "id" {
			oid = 20
		}
		m.Columns = append(m.Columns, &pglogrepl.RelationMessageColumn{Name: c, DataType: oid, TypeModifier: -1})
	}
	return m
}

func tuple(vals ...string) *pglogrepl.TupleData {
	t := &pglogrepl.TupleData{}
	for _, v := range vals {
		c := &pglogrepl.TupleDataColumn{DataType: 't', Data: []byte(v)}
		switch v {
		case "<null>":
			c = &pglogrepl.TupleDataColumn{DataType: 'n'}
		case "<unchanged>":
			c = &pglogrepl.TupleDataColumn{DataType: 'u'}
		}
		t.Columns = append(t.Columns, c)
	}
	return t
}

func feed(t *testing.T, d *decoder, last uint64, msgs ...pglogrepl.Message) (out []*history.Record) {
	t.Helper()
	for _, m := range msgs {
		rs, err := d.handle(m, last)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, rs...)
	}
	return out
}

var (
	beginMsg  = &pglogrepl.BeginMessage{Xid: 77, CommitTime: when}
	commitMsg = &pglogrepl.CommitMessage{CommitLSN: 990, TransactionEndLSN: 1000}
)

func TestWholeTransaction(t *testing.T) {
	v := func(s ...string) (r history.Row) {
		for _, x := range s {
			r = append(r, history.Text(x))
		}
		return
	}
	got := feed(t, testDecoder(), 500,
		beginMsg,
		relation(1, "houses", "id", "roof"),
		&pglogrepl.InsertMessage{RelationID: 1, Tuple: tuple("5", "<null>")},
		&pglogrepl.UpdateMessage{RelationID: 1, OldTuple: tuple("5", "big"), NewTuple: tuple("6", "<unchanged>")},
		&pglogrepl.LogicalDecodingMessage{Transactional: true, Prefix: LabelPrefix, Content: []byte("hello")},
		&pglogrepl.LogicalDecodingMessage{Transactional: true, Prefix: "someone else", Content: []byte("no")},
		&pglogrepl.DeleteMessage{RelationID: 1, OldTuple: tuple("6", "big")},
		relation(2, "trees", "id"),
		&pglogrepl.TruncateMessage{RelationIDs: []uint32{1, 2}},
		commitMsg)
	want := []*history.Record{{Kind: history.Txn, XID: 77, LSN: 1000, Time: when, Label: "hello", Changes: []history.Change{
		{Table: "houses", Op: history.Insert, New: history.Row{history.Text("5"), history.Null}},
		{Table: "houses", Op: history.Update, Old: v("5", "big"), New: v("6", "big")},
		{Table: "houses", Op: history.Delete, Old: v("6", "big")},
		{Table: "houses", Op: history.Truncate},
		{Table: "trees", Op: history.Truncate},
	}}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v", got[0])
	}
}

func TestRepeatsAreSkipped(t *testing.T) {
	msgs := []pglogrepl.Message{beginMsg, relation(1, "houses", "id", "roof"),
		&pglogrepl.InsertMessage{RelationID: 1, Tuple: tuple("5", "red")}, commitMsg}
	if got := feed(t, testDecoder(), 1000, msgs...); len(got) != 0 {
		t.Fatal("stored a transaction twice")
	}
	if got := feed(t, testDecoder(), 999, msgs...); len(got) != 1 {
		t.Fatal("skipped a new transaction")
	}
}

func TestNewShapeStopsOnlyThatTable(t *testing.T) {
	d := testDecoder()
	got := feed(t, d, 500,
		beginMsg,
		relation(1, "houses", "id", "roof", "chimney"),
		&pglogrepl.InsertMessage{RelationID: 1, Tuple: tuple("5", "red", "tall")},
		relation(2, "trees", "id"),
		&pglogrepl.InsertMessage{RelationID: 2, Tuple: tuple("9")},
		commitMsg)
	if len(got) != 2 || got[0].Kind != history.Stopped || got[0].Table != "houses" || !strings.Contains(got[0].Note, "chimney") {
		t.Fatalf("got %+v", got)
	}
	// The note must not claim the position of the transaction, which isn't stored yet.
	if got[0].LSN != 500 {
		t.Fatalf("lsn %d", got[0].LSN)
	}
	if len(got[1].Changes) != 1 || got[1].Changes[0].Table != "trees" {
		t.Fatalf("got %+v", got[1])
	}
	if again := feed(t, d, 1000, beginMsg, relation(1, "houses", "id", "roof")); len(again) != 0 {
		t.Fatal("a stopped table must stay stopped")
	}
}

func TestRenamedOrMovedTableIsStopped(t *testing.T) {
	moved := relation(2, "trees", "id")
	moved.Namespace = "attic"
	both := relation(2, "bushes", "id")
	both.Namespace = "attic"
	stranger := relation(9, "trees", "id")
	taken := relation(2, "houses", "id") // must not be mistaken for the other recorded table
	for want, m := range map[string]*pglogrepl.RelationMessage{
		`it was renamed to "bushes"`:                                 relation(2, "bushes", "id"),
		`it was moved to the schema "attic"`:                         moved,
		`it was moved to the schema "attic" and renamed to "bushes"`: both,
		`it was renamed to "houses"`:                                 taken,
		`another table has taken its name`:                           stranger,
	} {
		d := testDecoder()
		got := feed(t, d, 500, beginMsg, m,
			&pglogrepl.DeleteMessage{RelationID: m.RelationID, OldTuple: tuple("9")},
			relation(1, "houses", "id", "roof"),
			&pglogrepl.InsertMessage{RelationID: 1, Tuple: tuple("5", "red")},
			commitMsg)
		if len(got) != 2 || got[0].Kind != history.Stopped || got[0].Table != "trees" || got[0].Note != want || got[0].LSN != 500 {
			t.Errorf("want %q, got %+v", want, got)
			continue
		}
		if len(got[1].Changes) != 1 || got[1].Changes[0].Table != "houses" {
			t.Errorf("the other tables should go on: %+v", got[1])
		}
		if again := feed(t, d, 1000, beginMsg, m, relation(2, "trees", "id")); len(again) != 0 {
			t.Errorf("announced twice: %+v", again[0])
		}
	}
	// A published table that was never recorded isn't news.
	if got := feed(t, testDecoder(), 500, beginMsg, relation(9, "clouds", "id")); len(got) != 0 {
		t.Errorf("got %+v", got[0])
	}
}

func TestShapeChange(t *testing.T) {
	tb := testDecoder().tables["houses"]
	retyped := relation(1, "houses", "id", "roof")
	retyped.Columns[1].DataType = 1043
	for want, m := range map[string]*pglogrepl.RelationMessage{
		"":                                    relation(1, "houses", "id", "roof"),
		"new column a, b":                     relation(1, "houses", "id", "roof", "a", "b"),
		"column roof is gone":                 relation(1, "houses", "id"),
		"column roof has another type":        retyped,
		"new column top; column roof is gone": relation(1, "houses", "id", "top"),
		"its columns are in another order":    relation(1, "houses", "roof", "id"),
	} {
		if got := shapeChange(tb, m); got != want {
			t.Errorf("got %q want %q", got, want)
		}
	}
	noOld := relation(1, "houses", "id", "roof")
	noOld.ReplicaIdentity = 'd'
	if shapeChange(tb, noOld) == "" {
		t.Error("losing the old values must be noticed")
	}
}

func TestMeterRate(t *testing.T) {
	m := newMeter()
	now := time.Now()
	m.started = now.Add(-time.Minute)
	rec := &history.Record{Kind: history.Txn, Time: now.Add(-7 * time.Millisecond), Changes: make([]history.Change, 50)}
	m.captured([]*history.Record{rec, rec}, now)
	c, rate := m.Read(now.Add(time.Second))
	if rate != 10 || c.Changes != 100 || c.Txns != 2 || c.Delay != 7*time.Millisecond || c.DelayCounts[3] != 2 {
		t.Fatalf("rate %v, %+v", rate, c)
	}
	if _, rate := m.Read(now.Add(time.Minute)); rate != 0 {
		t.Fatalf("old changes still count: %v", rate)
	}
}
