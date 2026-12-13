package main

import (
	"testing"
	"time"

	"undo-town/internal/history"
)

// The crash test's own torn records must look like the real thing to the store:
// cut off on the next open, with every whole record kept.
func TestTearIsCutOffByTheStore(t *testing.T) {
	dir := t.TempDir()
	s, err := history.Open(dir, history.Options{})
	if err != nil {
		t.Fatal(err)
	}
	table := history.Table{ID: 1, Name: "houses", Columns: []history.Column{{Name: "id", Type: "integer"}, {Name: "roof", Type: "text"}}, Key: []int{0}}
	st := history.NewState("sys", []history.Table{table})
	st.LSN, st.Time = 100, time.Now()
	if err := s.Begin(st, "first", false); err != nil {
		t.Fatal(err)
	}
	if torn, err := tear(dir); err != nil || !torn {
		// The Start record is a whole record too, so there is something to tear.
		t.Fatalf("tear of a file with one record: %v %v", torn, err)
	}
	s.Close()
	s, err = history.Open(dir, history.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 20 {
		row := history.Row{history.Text(string(rune('a' + i))), history.Text("red")}
		if err := s.Append(&history.Record{Kind: history.Txn, LSN: uint64(110 + i), Time: time.Now(), Changes: []history.Change{{Table: "houses", Op: history.Insert, New: row}}}); err != nil {
			t.Fatal(err)
		}
		if err := s.Sync(); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()
	for range 10 {
		if torn, err := tear(dir); err != nil || !torn {
			t.Fatalf("tear: %v %v", torn, err)
		}
		s, err := history.Open(dir, history.Options{})
		if err != nil {
			t.Fatal(err)
		}
		if s.CutOff() == 0 || s.Last() != 21 || s.LastLSN() != 129 {
			t.Fatalf("cut %d, last %d at %d", s.CutOff(), s.Last(), s.LastLSN())
		}
		s.Close()
	}
}

func TestReadingTheRecordersLog(t *testing.T) {
	p := &recorderProcess{ready: make(chan struct{})}
	ready := false
	p.heard(`time=2026-12-13T15:03:45.794Z level=WARN msg="cut off a half-written record at the end of the history; Postgres will send it again" bytes=812`, func() { ready = true })
	p.heard(`time=2026-12-13T15:03:45.900Z level=INFO msg=recording from=0/1732F790 records=4123`, func() { ready = true })
	if p.cut != 812 || p.from != 0x1732F790 || !ready {
		t.Errorf("cut %d, from %v, ready %v", p.cut, p.from, ready)
	}
}
