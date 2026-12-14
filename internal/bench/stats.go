// Package bench holds what the two proof commands share: a busy town to write
// to, a ledger of what was committed, the checks against the history, and a few
// small sums. The commands themselves are in cmd/bench.
package bench

import (
	"fmt"
	"math"
	"slices"
	"time"
)

// Durations summarises many timings.
type Durations struct {
	N    int
	Mean time.Duration
	P50  time.Duration
	P99  time.Duration // the slowest 1% took at least this long
	Max  time.Duration
}

// Spread works out the summary of d without changing it. Percentiles are by
// nearest rank: P99 is a time that was really measured, not an estimate between two.
func Spread(d []time.Duration) Durations {
	if len(d) == 0 {
		return Durations{}
	}
	s := slices.Clone(d)
	slices.Sort(s)
	var sum time.Duration
	for _, v := range s {
		sum += v
	}
	rank := func(q float64) time.Duration { return s[int(math.Ceil(q*float64(len(s))))-1] }
	return Durations{N: len(s), Mean: sum / time.Duration(len(s)), P50: rank(0.5), P99: rank(0.99), Max: s[len(s)-1]}
}

// PerMillion scales an amount for some number of changes to a million changes.
func PerMillion(amount float64, changes uint64) float64 {
	if changes == 0 {
		return 0
	}
	return amount * 1e6 / float64(changes)
}

// Size prints a number of bytes the way people say it.
func Size(n int64) string {
	units := []string{"B", "KB", "MB", "GB", "TB"}
	v, u := float64(n), 0
	for v >= 1024 && u < len(units)-1 {
		v /= 1024
		u++
	}
	switch {
	case u == 0:
		return fmt.Sprintf("%d B", n)
	case v < 10:
		return fmt.Sprintf("%.1f %s", v, units[u])
	}
	return fmt.Sprintf("%.0f %s", v, units[u])
}

// Millis prints a duration in milliseconds, with sensible precision.
func Millis(d time.Duration) string {
	ms := d.Seconds() * 1000
	switch {
	case ms < 1:
		return fmt.Sprintf("%.2f ms", ms)
	case ms < 10:
		return fmt.Sprintf("%.1f ms", ms)
	}
	return fmt.Sprintf("%.0f ms", ms)
}
