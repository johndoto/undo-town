package undo

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"undo-town/internal/history"
)

// An undo over MaxRows is refused before the database is even asked: the
// Undoer here points at a database that isn't there.
func TestUndoOverTheCapIsRefused(t *testing.T) {
	store, err := history.Open(t.TempDir(), history.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	st := history.NewState("sys", []history.Table{{Name: "trees", Key: []int{0}, Columns: []history.Column{{Name: "id"}, {Name: "kind"}}}})
	st.Time = time.UnixMilli(1000)
	if err := store.Begin(st, "Recording started", false); err != nil {
		t.Fatal(err)
	}
	var planted []history.Change
	for i := range 5 {
		planted = append(planted, history.Change{Table: "trees", Op: history.Insert, New: history.Row{history.Text(fmt.Sprint(i)), history.Text("oak")}})
	}
	store.Append(&history.Record{Kind: history.Txn, LSN: 10, Changes: planted})
	if err := store.Sync(); err != nil {
		t.Fatal(err)
	}
	seq := store.Last()
	u := New("postgres://nobody@127.0.0.1:1/none?connect_timeout=1", store)
	ctx := context.Background()

	u.MaxRows = 4
	_, err = u.Undo(ctx, seq)
	var p Problem
	if !errors.As(err, &p) || !strings.Contains(string(p), "5 rows") || !strings.Contains(string(p), "at most 4") {
		t.Fatalf("5 rows with a cap of 4 gave %v", err)
	}

	// At the cap, or with no cap, it goes on to the database (which isn't there).
	for _, max := range []int{5, 0} {
		u.MaxRows = max
		if _, err := u.Undo(ctx, seq); err == nil || errors.As(err, &p) {
			t.Errorf("cap %d: got %v, want a failure to reach the database", max, err)
		}
	}
}
