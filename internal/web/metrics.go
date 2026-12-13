package web

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"undo-town/internal/recorder"
)

// metrics writes the numbers in the Prometheus text format. The format is simple
// enough that a library would be more code than this.
func (s *Server) metrics(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	c, rate := s.rec.Meter().Read(time.Now())
	disk := s.store.Stats()
	one := func(name, kind, help string, v any) {
		fmt.Fprintf(w, "# HELP undo_town_%s %s\n# TYPE undo_town_%s %s\nundo_town_%s %v\n", name, help, name, kind, name, v)
	}
	bit := func(b bool) int {
		if b {
			return 1
		}
		return 0
	}
	one("recording", "gauge", "1 while connected to the change feed.", bit(s.rec.Status().State == "recording"))
	one("transactions_total", "counter", "Transactions stored since the program started.", c.Txns)
	one("changes_total", "counter", "Row changes stored since the program started.", c.Changes)
	one("changes_per_second", "gauge", "Row changes per second over the last 10 seconds.", rate)
	one("records", "gauge", "Records in the history.", disk.Records)
	one("segment_bytes", "gauge", "Size of the segment files.", disk.LogBytes)
	one("snapshot_bytes", "gauge", "Size of the snapshot files.", disk.SnapBytes)
	one("snapshots", "gauge", "Number of snapshot files.", disk.Snapshots)
	one("rewinds_total", "counter", "Past moments rebuilt since the program started.", s.rewinds.Load())
	one("last_rewind_seconds", "gauge", "Time it took to rebuild the newest one.", time.Duration(s.lastRewind.Load()).Seconds())
	if list, ok := s.folk.stretches(context.Background(), time.Second, false); ok {
		one("townsfolk_paused", "gauge", "1 while the townsfolk are paused from the page.", bit(describeTownsfolk(list).Paused))
	}
	one("mismatch", "gauge", "1 if a change didn't fit the recorded tables, which should never happen.", bit(s.store.Mismatch() != nil))

	const h = "undo_town_capture_delay_seconds"
	fmt.Fprintf(w, "# HELP %s Time from commit in Postgres to safely on disk.\n# TYPE %s histogram\n", h, h)
	var sum uint64
	for i, le := range recorder.DelayBuckets {
		sum += c.DelayCounts[i]
		fmt.Fprintf(w, "%s_bucket{le=\"%v\"} %d\n", h, le, sum)
	}
	fmt.Fprintf(w, "%s_bucket{le=\"+Inf\"} %d\n%s_sum %v\n%s_count %d\n", h, c.Txns, h, c.DelaySum.Seconds(), h, c.Txns)
}
