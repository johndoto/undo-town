package history

import (
	"reflect"
	"testing"
	"time"
)

// at makes a moment, in seconds after the hour the tests begin at.
func at(sec float64) time.Time { return t0.Add(time.Duration(sec * float64(time.Second))) }

func addAt(t *testing.T, s *Store, sec float64, label string, cs ...Change) {
	t.Helper()
	if err := s.Append(&Record{Kind: Txn, LSN: s.LastLSN() + 1, Time: at(sec), Label: label, Changes: cs}); err != nil {
		t.Fatal(err)
	}
	if err := s.Sync(); err != nil {
		t.Fatal(err)
	}
}

func TestFindingAMoment(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, Options{})
	if got := s.SeqAt(at(5)); got != 0 {
		t.Fatalf("an empty history has no moments, got %d", got)
	}
	begin(t, s)                        // 1, at 0 seconds
	addAt(t, s, 10, "", insert(1, "")) // 2
	addAt(t, s, 20, "", insert(2, "")) // 3
	// Two transactions can commit so close together that their times are the
	// other way round. The order of the log is the one that counts.
	addAt(t, s, 19, "", insert(3, "")) // 4
	addAt(t, s, 30, "", insert(4, "")) // 5
	check := func() {
		t.Helper()
		for _, c := range []struct {
			sec  float64
			want uint64
		}{{-5, 1}, {0, 1}, {9.999999, 1}, {10, 2}, {19.5, 2}, {20, 4}, {29, 4}, {30, 5}, {999, 5}} {
			if got := s.SeqAt(at(c.sec)); got != c.want {
				t.Errorf("at %v seconds: record %d, want %d", c.sec, got, c.want)
			}
		}
	}
	check()
	s.Close()
	s = open(t, dir, Options{})
	check()
}

func TestSteppingSkipsPositions(t *testing.T) {
	s := open(t, t.TempDir(), Options{})
	begin(t, s)                                                  // 1
	addAt(t, s, 1, "", insert(1, ""))                            // 2
	s.Append(&Record{Kind: Position, LSN: 9999, Time: at(2)})    // 3
	s.Append(&Record{Kind: Position, LSN: 10000, Time: at(3)})   // 4
	addAt(t, s, 4, "", insert(2, ""))                            // 5
	s.Append(&Record{Kind: Position, LSN: 1000000, Time: at(5)}) // 6
	s.Sync()
	for _, c := range []struct {
		from uint64
		by   int
		want uint64
	}{{4, 0, 2}, {5, 0, 5}, {6, 0, 5}, {5, -1, 2}, {6, -1, 2}, {2, -1, 1}, {1, -1, 1}, {2, 1, 5}, {1, 1, 2}, {5, 1, 5}, {6, 1, 5}, {5, -2, 1}, {1, 10, 5}, {5, -10, 1}, {99, 0, 5}} {
		if got := s.Step(c.from, c.by); got != c.want {
			t.Errorf("%d steps from %d: got %d, want %d", c.by, c.from, got, c.want)
		}
	}
}

func TestTimeline(t *testing.T) {
	dir := t.TempDir()
	opts := Options{Everyday: "neighbours"}
	s := open(t, dir, opts)
	begin(t, s)                                                                                        // 1
	addAt(t, s, 10, "neighbours", insert(1, "a"))                                                      // 2
	addAt(t, s, 11, "neighbours", insert(2, "a"), insert(3, "a"))                                      // 3
	addAt(t, s, 12, "neighbours", insert(4, "a"))                                                      // 4
	addAt(t, s, 13, "", Change{Table: "houses", Op: Update, Old: row(1, "a"), New: row(1, "a")})       // 5: no difference
	addAt(t, s, 14, "", Change{Table: "houses", Op: Delete, Old: row(1, "a")})                         // 6: somebody's doing
	addAt(t, s, 14.5, "", Change{Table: "houses", Op: Truncate})                                       // 7: the same, and bigger
	addAt(t, s, 14.8, UndoLabel(7, false, ""), insert(2, "a"), insert(3, "a"), insert(4, "a"))         // 8
	addAt(t, s, 4000, "neighbours", insert(9, "a"))                                                    // 9, after a long silence
	s.Append(&Record{Kind: Stopped, LSN: s.LastLSN() + 1, Time: at(4001), Table: "houses", Note: "x"}) // 10
	s.Sync()

	// Bars begin at whole steps of the clock, so that they stay put as time goes on.
	bar := func(sec float64) int64 { return at(sec).Truncate(2 * time.Second).UnixMicro() }
	check := func() {
		t.Helper()
		got := s.Timeline(at(-100), at(4005), 10)
		if !got.From.Equal(at(0)) || !got.To.Equal(at(4005)) {
			t.Errorf("from %v to %v", got.From, got.To)
		}
		// 20 seconds are left without the silence, so bars of 2 seconds are enough.
		if got.Step != 2*time.Second {
			t.Errorf("bars of %v", got.Step)
		}
		if want := []Pause{{at(14.8), at(4000)}}; !reflect.DeepEqual(got.Pauses, want) {
			t.Errorf("pauses %v", got.Pauses)
		}
		rows := map[int64]int{}
		for _, b := range got.Bars {
			rows[b.Start.UnixMicro()] = b.Rows
		}
		if want := map[int64]int{bar(10): 1, bar(11): 3, bar(4000): 1}; !reflect.DeepEqual(rows, want) {
			t.Errorf("bars %v, want %v", rows, want)
		}
		var marks []Mark
		for _, m := range got.Marks {
			m.Time = m.Time.UTC()
			marks = append(marks, m)
		}
		// Of two things in the same bar only the biggest of each kind is marked.
		if want := []Mark{{7, at(14.5), 3, ByHand}, {8, at(14.8), 3, Undoing}, {10, at(4001), 0, Trouble}}; !reflect.DeepEqual(marks, want) {
			t.Errorf("marks %v\nwant  %v", marks, want)
		}
	}
	check()

	// A part of it: what falls outside isn't there, and the silence is cut at the edge.
	part := s.Timeline(at(1000), at(4001), 10)
	if len(part.Bars) != 1 || len(part.Marks) != 1 || !reflect.DeepEqual(part.Pauses, []Pause{{at(1000), at(4000)}}) {
		t.Errorf("a part: %+v", part)
	}
	// After the last change the silence goes on until now.
	if late := s.Timeline(at(4000), at(9000), 10); !reflect.DeepEqual(late.Pauses, []Pause{{at(4001), at(9000)}}) {
		t.Errorf("late: %+v", late)
	}
	s.Close()
	s = open(t, dir, opts)
	check()
}
