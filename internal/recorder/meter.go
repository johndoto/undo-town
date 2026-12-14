package recorder

import (
	"sync"
	"time"

	"undo-town/internal/history"
)

// DelayBuckets are the upper limits, in seconds, of the commit-to-disk histogram.
var DelayBuckets = [...]float64{0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 5, 30}

const window = 10 // seconds that "per second" figures are averaged over

// Counts are totals since the program started.
type Counts struct {
	Txns, Changes uint64
	Delay         time.Duration // newest transaction: from commit to safely on disk
	DelaySum      time.Duration
	DelayCounts   [len(DelayBuckets) + 1]uint64 // one per bucket, plus one for anything slower
}

// Meter counts what the recorder does.
type Meter struct {
	mu      sync.Mutex
	started time.Time
	counts  Counts
	ring    [window + 1]struct { // changes in each of the last few seconds
		second  int64
		changes int
	}
}

func newMeter() *Meter { return &Meter{started: time.Now()} }

func (m *Meter) captured(recs []*history.Record, now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range recs {
		if r.Kind != history.Txn {
			continue
		}
		m.counts.Txns++
		m.counts.Changes += uint64(len(r.Changes))
		// Two clocks are involved, so a tiny negative delay is possible.
		d := max(now.Sub(r.Time), 0)
		m.counts.Delay = d
		m.counts.DelaySum += d
		i := 0
		for i < len(DelayBuckets) && d.Seconds() > DelayBuckets[i] {
			i++
		}
		m.counts.DelayCounts[i]++
		slot := &m.ring[now.Unix()%int64(len(m.ring))]
		if slot.second != now.Unix() {
			slot.second, slot.changes = now.Unix(), 0
		}
		slot.changes += len(r.Changes)
	}
}

// Read returns the totals and the recent number of changes per second.
func (m *Meter) Read(now time.Time) (Counts, float64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, s := range m.ring {
		// The current second isn't over yet, so it doesn't count.
		if age := now.Unix() - s.second; age >= 1 && age <= window {
			n += s.changes
		}
	}
	secs := min(max(now.Sub(m.started).Seconds(), 1), window)
	return m.counts, float64(n) / secs
}
