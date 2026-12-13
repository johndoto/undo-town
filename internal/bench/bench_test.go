package bench

import (
	"strings"
	"testing"
	"time"

	"undo-town/internal/history"
)

func ms(n float64) time.Duration { return time.Duration(n * float64(time.Millisecond)) }

func TestSpread(t *testing.T) {
	var d []time.Duration
	for i := 1; i <= 1000; i++ {
		d = append(d, ms(float64(i)))
	}
	// Out of order on purpose: Spread sorts a copy and leaves the input alone.
	d[0], d[999] = d[999], d[0]
	s := Spread(d)
	if s.N != 1000 || s.P50 != ms(500) || s.P99 != ms(990) || s.Max != ms(1000) || s.Mean != ms(500.5) {
		t.Errorf("got %+v", s)
	}
	if d[0] != ms(1000) {
		t.Error("the input was changed")
	}
	if one := Spread([]time.Duration{ms(3)}); one.P50 != ms(3) || one.P99 != ms(3) || one.Max != ms(3) {
		t.Errorf("one value: %+v", one)
	}
	if none := Spread(nil); none.N != 0 || none.Max != 0 {
		t.Errorf("no values: %+v", none)
	}
}

func txn(seq uint64, lsn uint64, label string, rows int) *history.Record {
	return &history.Record{Seq: seq, Kind: history.Txn, LSN: lsn, Label: label, Changes: make([]history.Change, rows)}
}

func TestLedgerFindsLostDoubledAndUnknown(t *testing.T) {
	l := NewLedger()
	l.Committed("w0/0", 1)
	l.Committed("w0/1", 2)
	l.Committed("w0/2", 1)
	l.Committed("w1/0", 3)
	l.Unsure("w1/1", 1) // the connection broke during COMMIT: either is fine, twice is not
	l.Unsure("w1/2", 1)

	c := NewCheck(l)
	for _, r := range []*history.Record{
		{Seq: 1, Kind: history.Start, LSN: 10},
		txn(2, 20, "w0/0", 1),
		txn(3, 30, "w0/2", 1),
		txn(4, 40, "w0/2", 1), // stored twice
		txn(5, 50, "w1/0", 2), // one of its three rows went missing
		txn(6, 60, "w1/1", 1),
		txn(7, 70, "nobody", 1), // never committed by anyone we know
		txn(8, 80, "", 1),       // somebody else's: not ours to judge
	} {
		c.See(r)
	}
	v := c.Verdict()
	if v.Expected != 4 || v.Found != 3 {
		t.Errorf("expected %d, found %d", v.Expected, v.Found)
	}
	want := map[string][]string{
		"lost":    {"w0/1"},
		"doubled": {"w0/2"},
		"short":   {"w1/0"},
		"strange": {"nobody"},
	}
	got := map[string][]string{"lost": v.Lost, "doubled": v.Doubled, "short": v.Short, "strange": v.Strange}
	for k := range want {
		if strings.Join(got[k], ",") != strings.Join(want[k], ",") {
			t.Errorf("%s: got %v, want %v", k, got[k], want[k])
		}
	}
	if v.UnsureFound != 1 || v.Unsure != 2 {
		t.Errorf("unsure: %d of %d found", v.UnsureFound, v.Unsure)
	}
	if v.OK() {
		t.Error("a broken history passed")
	}
}

func TestCheckFindsLogOrderProblemsAndGaps(t *testing.T) {
	c := NewCheck(NewLedger())
	c.See(&history.Record{Seq: 1, Kind: history.Start, LSN: 10})
	c.See(txn(2, 20, "", 1))
	c.See(txn(3, 20, "", 1)) // the same log position twice: a repeat that wasn't skipped
	c.See(txn(4, 15, "", 1)) // going back
	c.See(&history.Record{Seq: 5, Kind: history.Position, LSN: 30})
	c.See(&history.Record{Seq: 6, Kind: history.Start, LSN: 40, Gap: true, Note: "missing"})
	v := c.Verdict()
	if v.OutOfOrder != 2 {
		t.Errorf("%d records out of log order", v.OutOfOrder)
	}
	if len(v.Gaps) != 1 || v.Gaps[0] != "missing" {
		t.Errorf("gaps: %v", v.Gaps)
	}
	if v.OK() {
		t.Error("passed")
	}
}

func TestCleanHistoryPasses(t *testing.T) {
	l := NewLedger()
	l.Committed("a", 2)
	l.Unsure("b", 1)
	c := NewCheck(l)
	c.See(&history.Record{Seq: 1, Kind: history.Start, LSN: 10})
	c.See(txn(2, 20, "a", 2))
	c.See(&history.Record{Seq: 3, Kind: history.Position, LSN: 25})
	v := c.Verdict()
	if !v.OK() || v.Found != 1 || v.Expected != 1 || v.Changes != 2 {
		t.Errorf("%+v", v)
	}
}

func TestPerMillion(t *testing.T) {
	if got := PerMillion(50_000_000, 250_000); got != 200_000_000 {
		t.Errorf("got %v", got)
	}
	if got := PerMillion(10, 0); got != 0 {
		t.Errorf("no changes: %v", got)
	}
}

func TestSize(t *testing.T) {
	for n, want := range map[int64]string{999: "999 B", 1536: "1.5 KB", 200 << 20: "200 MB", 3 << 30: "3.0 GB"} {
		if got := Size(n); got != want {
			t.Errorf("Size(%d) = %q, want %q", n, got, want)
		}
	}
}
