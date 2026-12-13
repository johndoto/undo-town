package history

import (
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2030, 1, 2, 3, 4, 5, 678000, time.UTC)

func houses() Table {
	return Table{ID: 16385, Name: "houses", Key: []int{0}, Columns: []Column{
		{Name: "id", Type: "bigint", OID: 20, Mod: -1},
		{Name: "roof", Type: "text", OID: 25, Mod: -1},
		{Name: "note", Type: "text", OID: 25, Mod: -1},
	}}
}

func row(id int, roof string) Row { return Row{Text(fmt.Sprint(id)), Text(roof), Null} }

func insert(id int, roof string) Change {
	return Change{Table: "houses", Op: Insert, New: row(id, roof)}
}

func begin(t *testing.T, s *Store) {
	t.Helper()
	st := NewState("sys1", []Table{houses()})
	st.LSN, st.Time = 100, t0
	if err := s.Begin(st, "first", false); err != nil {
		t.Fatal(err)
	}
}

func open(t *testing.T, dir string, o Options) *Store {
	t.Helper()
	s, err := Open(dir, o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func add(t *testing.T, s *Store, lsn uint64, cs ...Change) {
	t.Helper()
	if err := s.Append(&Record{Kind: Txn, LSN: lsn, Time: t0.Add(time.Duration(lsn) * time.Second), XID: uint32(lsn), Changes: cs}); err != nil {
		t.Fatal(err)
	}
	if err := s.Sync(); err != nil {
		t.Fatal(err)
	}
}

func rows(s *State) map[string]Row { return s.Tables["houses"].Rows }

func TestRecordSurvivesEncoding(t *testing.T) {
	for _, r := range []*Record{
		{Seq: 1, Kind: Start, LSN: 1 << 60, Time: t0, Note: "hello", Gap: true},
		{Seq: 300, Kind: Stopped, LSN: 5, Time: t0, Table: "houses", Note: "new column"},
		{Seq: 301, Kind: Position, LSN: 6, Time: t0},
		{Seq: 2, Kind: Txn, LSN: 7, Time: t0, XID: 4000000000, Label: "undo:1", Changes: []Change{
			insert(1, ""), // an empty text is not NULL
			{Table: "houses", Op: Update, Old: row(1, "red"), New: Row{Text("1"), Null, Text("naïve 🏠\x00")}},
			{Table: "houses", Op: Delete, Old: row(1, strings.Repeat("x", 5000))},
			{Table: "people", Op: Truncate, Removed: 48},
		}},
	} {
		b := encodeRecord(r)
		got, err := decodeRecord(b)
		if err != nil || !reflect.DeepEqual(got, r) {
			t.Errorf("got %+v, %v\nwant %+v", got, err, r)
		}
		// Cutting or extending the bytes must give an error, never a panic.
		for i := range b {
			if _, err := decodeRecord(b[:i]); err == nil {
				t.Errorf("kind %v cut to %d of %d bytes was accepted", r.Kind, i, len(b))
			}
		}
		if _, err := decodeRecord(append(b, 0)); err == nil {
			t.Error("extra bytes were accepted")
		}
	}
}

func FuzzDecodeRecord(f *testing.F) {
	f.Add(encodeRecord(&Record{Seq: 2, Kind: Txn, Changes: []Change{insert(1, "red")}}))
	f.Fuzz(func(t *testing.T, b []byte) { decodeRecord(b) })
}

func TestKeyPartsDontRunTogether(t *testing.T) {
	tb := Table{Key: []int{0, 1}}
	if tb.KeyOf(Row{Text("ab"), Text("c")}) == tb.KeyOf(Row{Text("a"), Text("bc")}) {
		t.Fatal("different keys look the same")
	}
}

func TestReopenGivesTheSameState(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, Options{})
	begin(t, s)
	add(t, s, 110, insert(1, "red"), insert(2, "blue"))
	add(t, s, 120, Change{Table: "houses", Op: Update, Old: row(1, "red"), New: row(7, "green")})
	add(t, s, 130, Change{Table: "houses", Op: Delete, Old: row(2, "blue")})
	s.Close()

	s = open(t, dir, Options{})
	want := map[string]Row{"1:7": row(7, "green")}
	s.View(func(st *State) {
		if !reflect.DeepEqual(rows(st), want) || st.Seq != 4 || st.LSN != 130 || st.SystemID != "sys1" {
			t.Fatalf("got %+v, seq %d, lsn %d", rows(st), st.Seq, st.LSN)
		}
	})
	if s.LastLSN() != 130 {
		t.Fatalf("LastLSN = %d", s.LastLSN())
	}
	add(t, s, 140, insert(3, "pink"))
	if r, err := s.Read(5); err != nil || r.Changes[0].New[1].Text != "pink" {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestNothingIsVisibleBeforeSync(t *testing.T) {
	s := open(t, t.TempDir(), Options{})
	begin(t, s)
	changed := s.Changed()
	s.Append(&Record{Kind: Txn, LSN: 110, Time: t0, Changes: []Change{insert(1, "red")}})
	if s.Last() != 1 {
		t.Fatal("a record showed up before it was on disk")
	}
	select {
	case <-changed:
		t.Fatal("readers were told too early")
	default:
	}
	s.Sync()
	<-changed
	if s.Last() != 2 {
		t.Fatal("the record didn't show up")
	}
}

// A crash can leave any number of bytes of the last record. Whatever that number
// is, opening again must keep everything before it and carry on writing.
func TestTornTailIsCutOff(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, Options{})
	begin(t, s)
	add(t, s, 110, insert(1, "red"))
	keep := s.segs[0].size
	add(t, s, 120, insert(2, "blue"), insert(3, "blue"))
	s.Close()
	path := filepath.Join(dir, segmentName(1))
	whole, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	damage := map[string][]byte{"flipped bit": append([]byte{}, whole...), "zeros": append(append([]byte{}, whole[:keep]...), make([]byte, 500)...)}
	damage["flipped bit"][len(whole)-3] ^= 1
	for n := keep; n < int64(len(whole)); n++ {
		damage[fmt.Sprintf("cut at %d", n)] = whole[:n]
	}
	for name, data := range damage {
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		s, err := Open(dir, Options{})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if s.Last() != 2 || s.LastLSN() != 110 {
			t.Fatalf("%s: last = %d", name, s.Last())
		}
		if cut := s.CutOff(); cut != int64(len(data))-keep {
			t.Fatalf("%s: says %d bytes were cut off, but %d were", name, cut, int64(len(data))-keep)
		}
		add(t, s, 120, insert(9, "new"))
		s.Close()
		s = open(t, dir, Options{})
		if s.CutOff() != 0 {
			t.Fatalf("%s: a whole history was cut", name)
		}
		if r, err := s.Read(3); err != nil || r.Changes[0].New[0].Text != "9" {
			t.Fatalf("%s: after the repair: %+v %v", name, r, err)
		}
		s.Close()
	}
}

func TestDamageInTheMiddleIsAnError(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, Options{SegmentBytes: 200})
	begin(t, s)
	for i := range 20 {
		add(t, s, uint64(110+i), insert(i, "red"))
	}
	if len(s.segs) < 3 {
		t.Fatal("expected several files")
	}
	s.Close()
	path := filepath.Join(dir, segmentName(1))
	b, _ := os.ReadFile(path)
	b[len(b)-3] ^= 1
	os.WriteFile(path, b, 0o644)
	if _, err := Open(dir, Options{}); err == nil || !strings.Contains(err.Error(), "damaged") {
		t.Fatalf("got %v", err)
	}
}

func TestDyingWhileStartingAFile(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, Options{})
	begin(t, s)
	s.Close()
	os.WriteFile(filepath.Join(dir, segmentName(2)), []byte("UND"), 0o644)
	s = open(t, dir, Options{})
	add(t, s, 110, insert(1, "red"))
	if s.Last() != 2 {
		t.Fatal(s.Last())
	}
}

// Rebuilding any moment from the nearest snapshot must match the tables as they
// really were. Here a plain map plays the part of the real tables.
func TestEveryMomentCanBeRebuilt(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, Options{SegmentBytes: 2000, SnapshotEvery: 25})
	begin(t, s)
	rnd := rand.New(rand.NewPCG(1, 2))
	live := map[int]string{}
	truth := []map[int]string{nil, {}}
	for i := range 400 {
		var cs []Change
		for range 1 + rnd.IntN(4) {
			id, roof := rnd.IntN(30), fmt.Sprint("roof", rnd.IntN(1000))
			old, ok := live[id]
			switch {
			case !ok:
				cs = append(cs, insert(id, roof))
				live[id] = roof
			case rnd.IntN(3) == 0:
				cs = append(cs, Change{Table: "houses", Op: Delete, Old: row(id, old)})
				delete(live, id)
			default:
				cs = append(cs, Change{Table: "houses", Op: Update, Old: row(id, old), New: row(id, roof)})
				live[id] = roof
			}
		}
		if i%90 == 89 {
			cs = append(cs, Change{Table: "houses", Op: Truncate})
			live = map[int]string{}
		}
		add(t, s, uint64(200+i), cs...)
		copied := map[int]string{}
		for k, v := range live {
			copied[k] = v
		}
		truth = append(truth, copied)
	}
	if err := s.Mismatch(); err != nil {
		t.Fatal(err)
	}
	if st := s.Stats(); st.Snapshots < 5 || st.Segments < 5 {
		t.Fatalf("%+v", st)
	}
	s.Close()
	s = open(t, dir, Options{})
	for seq := 1; seq < len(truth); seq++ {
		st, err := s.StateAt(uint64(seq))
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]Row{}
		tb := houses()
		for id, roof := range truth[seq] {
			want[tb.KeyOf(row(id, roof))] = row(id, roof)
		}
		if st.Seq != uint64(seq) || !reflect.DeepEqual(rows(st), want) {
			t.Fatalf("record %d: got %v want %v", seq, rows(st), want)
		}
	}
}

func TestTruncateIsCounted(t *testing.T) {
	s := open(t, t.TempDir(), Options{})
	begin(t, s)
	add(t, s, 110, insert(1, "a"), insert(2, "b"), insert(3, "c"))
	trunc := Change{Table: "houses", Op: Truncate}
	add(t, s, 120, insert(4, "d"), Change{Table: "houses", Op: Delete, Old: row(1, "a")}, trunc, insert(5, "e"), trunc)
	r, err := s.Read(3)
	if err != nil {
		t.Fatal(err)
	}
	if r.Changes[2].Removed != 3 || r.Changes[4].Removed != 1 {
		t.Fatalf("counted %d and %d", r.Changes[2].Removed, r.Changes[4].Removed)
	}
}

func TestBeginningAgainAfterAGap(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, Options{})
	begin(t, s)
	add(t, s, 500, insert(1, "red"))

	// The second copy has another shape, and a lower log position, as it would
	// if the database was replaced.
	wider := houses()
	wider.Columns = append(wider.Columns, Column{Name: "extra", Type: "text"})
	st := NewState("sys2", []Table{wider})
	st.LSN, st.Time = 50, t0
	st.Tables["houses"].Rows["1:8"] = append(row(8, "gold"), Text("x"))
	if err := s.Begin(st, "lost touch", true); err != nil {
		t.Fatal(err)
	}
	// A leftover from a Begin that never finished must not matter.
	leftover := NewState("sys3", nil)
	leftover.Seq = 4
	if _, err := writeSnapshot(dir, leftover); err != nil {
		t.Fatal(err)
	}
	s.Close()

	s = open(t, dir, Options{})
	if s.LastLSN() != 50 || s.Last() != 3 {
		t.Fatalf("lsn %d last %d", s.LastLSN(), s.Last())
	}
	s.View(func(st *State) {
		if len(rows(st)) != 1 || rows(st)["1:8"] == nil || st.SystemID != "sys2" {
			t.Fatalf("%+v", rows(st))
		}
	})
	if old, err := s.StateAt(2); err != nil || rows(old)["1:1"] == nil {
		t.Fatalf("the time before the gap is gone: %v", err)
	}
	if g := s.LastGap(); g == nil || g.Seq != 3 || g.Note != "lost touch" {
		t.Fatalf("gap %+v", g)
	}
	if len(s.Tables(2)["houses"].Columns) != 3 || len(s.Tables(3)["houses"].Columns) != 4 {
		t.Fatal("wrong table shape for the moment")
	}
}

func TestListSkipsPositions(t *testing.T) {
	s := open(t, t.TempDir(), Options{})
	begin(t, s)
	add(t, s, 110, insert(1, "red"))
	s.Append(&Record{Kind: Position, LSN: 115, Time: t0})
	s.Append(&Record{Kind: Stopped, LSN: 115, Time: t0, Table: "houses", Note: "why"})
	add(t, s, 120, insert(2, "red"))
	got := func(before uint64, limit, minRows int) (out []uint64) {
		rs, err := s.List(before, limit, minRows)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rs {
			out = append(out, r.Seq)
		}
		return
	}
	if a := got(0, 10, 0); !reflect.DeepEqual(a, []uint64{5, 4, 2, 1}) {
		t.Fatal(a)
	}
	if a := got(4, 1, 0); !reflect.DeepEqual(a, []uint64{2}) {
		t.Fatal(a)
	}
	add(t, s, 130, Change{Table: "houses", Op: Truncate}) // two rows
	if a := got(0, 10, 2); !reflect.DeepEqual(a, []uint64{6}) {
		t.Fatal(a)
	}
	s.View(func(st *State) {
		if st.Tables["houses"].Stopped != "why" {
			t.Fatal("the table should be marked as stopped")
		}
	})
}

func TestReadOnlyLeavesATornTailAlone(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, Options{})
	begin(t, s)
	path := filepath.Join(dir, segmentName(1))
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.Write([]byte{9, 0, 0, 0, 1, 2})
	f.Close()
	before, _ := os.ReadFile(path)
	r := open(t, dir, Options{ReadOnly: true})
	if r.Last() != 1 {
		t.Fatal(r.Last())
	}
	if after, _ := os.ReadFile(path); len(after) != len(before) {
		t.Fatal("a reader changed the file")
	}
}

func TestUndoneIsRemembered(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, Options{})
	begin(t, s) // record 1
	say := func(label string) {
		t.Helper()
		if err := s.Append(&Record{Kind: Txn, LSN: 100 + s.Last(), Time: t0, Label: label, Changes: []Change{insert(int(s.Last()), "red")}}); err != nil {
			t.Fatal(err)
		}
		if err := s.Sync(); err != nil {
			t.Fatal(err)
		}
	}
	check := func(seq uint64, undone, partly bool) {
		t.Helper()
		if u, p := s.Undone(seq); u != undone || p != partly {
			t.Errorf("record %d: undone %v, partly %v", seq, u, p)
		}
	}
	say("")                             // 2
	say(UndoLabel(2, true, "one left")) // 3
	say("undo 99")                      // 4 points forwards: nonsense
	say("undo me")                      // 5 likewise
	check(2, true, true)
	check(99, false, false)
	say(UndoLabel(3, false, "")) // 6 undoes the undo
	check(2, false, false)
	check(3, true, false)
	s.Close()
	s = open(t, dir, Options{})
	check(2, false, false)
	say(UndoLabel(6, false, "someone left")) // 7 and that one too
	check(2, true, true)
	check(3, false, false)
	if !s.SameDatabase(2) {
		t.Error("it's the same database")
	}
}

func TestSame(t *testing.T) {
	ins := func(v ...string) Change { return Change{Table: "t", Op: Insert, New: textRow(v)} }
	del := func(v ...string) Change { return Change{Table: "t", Op: Delete, Old: textRow(v)} }
	upd := func(old, new string) Change {
		return Change{Table: "t", Op: Update, Old: textRow([]string{"1", old}), New: textRow([]string{"1", new})}
	}
	elsewhere := ins("1", "a")
	elsewhere.Table = "u"
	for name, c := range map[string]struct {
		same    bool
		changes []Change
	}{
		"written again":            {true, []Change{upd("pink", "pink"), upd("pink", "pink")}},
		"there and back":           {true, []Change{upd("red", "pink"), upd("pink", "red")}},
		"deleted and added again":  {true, []Change{del("1", "a"), del("2", "b"), ins("2", "b"), ins("1", "a")}},
		"added and deleted again":  {true, []Change{ins("1", "a"), del("1", "a")}},
		"emptied an empty table":   {true, []Change{{Table: "t", Op: Truncate}}},
		"one of many changed":      {false, []Change{upd("pink", "pink"), upd("red", "pink")}},
		"values traded places":     {false, []Change{del("1", "a"), del("2", "b"), ins("2", "a"), ins("1", "b")}},
		"moved to another table":   {false, []Change{del("1", "a"), elsewhere}},
		"cut in another place":     {false, []Change{del("1", "ab", "c"), ins("1", "a", "bc")}},
		"NULL isn't an empty text": {false, []Change{{Table: "t", Op: Update, Old: Row{Null}, New: Row{Text("")}}}},
		"deleted":                  {false, []Change{del("1", "a")}},
		"emptied":                  {false, []Change{{Table: "t", Op: Truncate, Removed: 2}}},
	} {
		if got := (&Record{Kind: Txn, Changes: c.changes}).Same(); got != c.same {
			t.Errorf("%s: %v, want %v", name, got, c.same)
		}
	}
}

func textRow(v []string) (r Row) {
	for _, s := range v {
		r = append(r, Text(s))
	}
	return r
}
