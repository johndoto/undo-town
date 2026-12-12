package history

import (
	"fmt"
	"reflect"
	"testing"
)

func update(old, new Row) Change { return Change{Table: "houses", Op: Update, Old: old, New: new} }
func remove(r Row) Change        { return Change{Table: "houses", Op: Delete, Old: r} }

// story gives the history of one house as short lines, newest first, reading it
// in pages of the given size.
func story(t *testing.T, s *Store, id string, page int) (out []string) {
	t.Helper()
	key, before := []string{id}, uint64(0)
	show := func(r Row) string {
		if r == nil {
			return "-"
		}
		return r[0].Text + r[1].Text
	}
	for {
		list, next, err := s.RowHistory("houses", key, before, page)
		if err != nil {
			t.Fatal(err)
		}
		if len(list) > page {
			t.Fatalf("a page of %d has %d", page, len(list))
		}
		for _, c := range list {
			line := fmt.Sprintf("%d %s %s>%s", c.Seq, c.Kind, show(c.Old), show(c.New))
			if c.Others > 0 {
				line += fmt.Sprintf(" +%d", c.Others)
			}
			out = append(out, line)
		}
		if next == nil {
			return out
		}
		key, before = next.Key, next.Before
	}
}

func TestRowHistory(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, Options{SnapshotEvery: 5})
	st := NewState("sys1", []Table{houses()})
	st.LSN, st.Time = 100, t0
	for _, r := range []Row{row(1, "red"), row(2, "red")} {
		st.Tables["houses"].Rows[st.Tables["houses"].KeyOf(r)] = r
	}
	if err := s.Begin(st, "first", false); err != nil {
		t.Fatal(err)
	}
	truncate := Change{Table: "houses", Op: Truncate}
	add(t, s, 102, update(row(1, "red"), row(1, "blue")))                                          // 2
	add(t, s, 103, insert(3, "red"))                                                               // 3: another house
	add(t, s, 104, update(row(1, "blue"), row(1, "pink")), update(row(2, "red"), row(2, "pink")))  // 4: two at once
	add(t, s, 105, update(row(1, "pink"), row(1, "pink")))                                         // 5: no difference
	add(t, s, 106, update(row(1, "pink"), row(1, "mint")), update(row(1, "mint"), row(1, "gold"))) // 6: twice in one go
	add(t, s, 107, remove(row(1, "gold")))                                                         // 7
	add(t, s, 108, truncate)                                                                       // 8: it wasn't there
	add(t, s, 109, insert(1, "gold"))                                                              // 9
	add(t, s, 110, update(row(1, "gold"), row(7, "gold")))                                         // 10: another number
	add(t, s, 111, update(row(7, "gold"), row(7, "teal")), insert(8, "x"), truncate)               // 11
	add(t, s, 112, insert(7, "teal"), remove(row(7, "teal")))                                      // 12: came and went
	add(t, s, 113, truncate, insert(7, "plum"))                                                    // 13
	want := []string{
		"13 change ->7plum",
		"11 change 7gold>- +2",
		"10 change 1gold>7gold",
		"9 change ->1gold",
		"7 change 1gold>-",
		"6 change 1pink>1gold",
		"4 change 1blue>1pink +1",
		"2 change 1red>1blue",
		"1 start ->1red",
	}
	check := func(s *Store) {
		t.Helper()
		for _, page := range []int{100, 1, 2} {
			if got := story(t, s, "7", page); !reflect.DeepEqual(got, want) {
				t.Errorf("in pages of %d:\ngot  %q\nwant %q", page, got, want)
			}
		}
		// Under its old number it's the same house, up to when it got the new one.
		if got := story(t, s, "1", 100); !reflect.DeepEqual(got, want[2:]) {
			t.Errorf("by its old number: %q", got)
		}
		if got := story(t, s, "99", 100); got != nil {
			t.Errorf("a house that never was: %q", got)
		}
	}
	check(s)
	s.Close()
	check(open(t, dir, Options{ReadOnly: true})) // the same after reading the files again

	for _, key := range [][]string{nil, {"1", "2"}} {
		if _, _, err := s.RowHistory("houses", key, 0, 10); err == nil {
			t.Errorf("key %q was accepted", key)
		}
	}
	if _, _, err := s.RowHistory("stars", []string{"1"}, 0, 10); err == nil {
		t.Error("a table that isn't there was accepted")
	}
}

// What happened during a gap isn't known, but that something did is.
func TestRowHistoryOverAGap(t *testing.T) {
	s := open(t, t.TempDir(), Options{})
	begin(t, s)
	add(t, s, 102, insert(1, "red"), insert(2, "red")) // 2
	again := func(system string, rows ...Row) {
		t.Helper()
		st := NewState(system, []Table{houses()})
		st.LSN, st.Time = 200, t0
		for _, r := range rows {
			st.Tables["houses"].Rows[st.Tables["houses"].KeyOf(r)] = r
		}
		if err := s.Begin(st, "gap", true); err != nil {
			t.Fatal(err)
		}
	}
	again("sys1", row(1, "red"), row(2, "blue")) // 3
	add(t, s, 301, insert(3, "red"))             // 4
	for id, want := range map[string][]string{
		"1": {"2 change ->1red +1"},
		"2": {"3 start 2red>2blue", "2 change ->2red +1"},
		"3": {"4 change ->3red"},
	} {
		if got := story(t, s, id, 100); !reflect.DeepEqual(got, want) {
			t.Errorf("house %s: %q", id, got)
		}
	}
	// Rows of another database are other rows, even if they look the same.
	again("sys2", row(1, "red")) // 5
	if got := story(t, s, "1", 100); !reflect.DeepEqual(got, []string{"5 start ->1red"}) {
		t.Errorf("after another database: %q", got)
	}
}

func TestLabels(t *testing.T) {
	for label, want := range map[string]Repair{
		UndoLabel(12, false, ""):             {How: WholeUndo, Of: 12},
		UndoLabel(12, true, "A shop: gone."): {How: WholeUndo, Of: 12, Partly: true, Left: "A shop: gone."},
		RowUndoLabel(12, true, "x"):          {How: RowUndo, Of: 12, Partly: true, Left: "x"},
		RestoreLabel(12, false, "x"):         {How: Restore, Of: 12, Left: "x"},
		"undo 40":                            {}, // points forwards
		"undo me":                            {},
		"townsfolk":                          {},
	} {
		r := &Record{Seq: 20, Label: label}
		if got := r.Repairs(); got != want {
			t.Errorf("%q: %+v", label, got)
		}
		of, partly, left := r.Undoes()
		if want.How != WholeUndo {
			want = Repair{}
		}
		if of != want.Of || partly != want.Partly || left != want.Left {
			t.Errorf("%q undoes %d %v %q", label, of, partly, left)
		}
	}
}
