package history

import (
	"cmp"
	"slices"
	"sort"
	"time"
)

// This file finds moments and draws up the timeline. It only looks at the index in
// memory, never at the files, so it is quick enough to ask for all the time.

// SeqAt finds the last record that was committed at or before t. A time before the
// history begins gives the first record. It returns 0 if there is no history.
func (s *Store) SeqAt(t time.Time) uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	at := t.UnixMicro()
	n := sort.Search(len(s.index), func(i int) bool { return s.index[i].time > at })
	if n == 0 && len(s.index) > 0 {
		return 1
	}
	return uint64(n)
}

// Step walks a number of records back or forward from seq, and stops at either end.
// Position records don't count, because nothing happened there. A step of 0 from one
// of those gives the record that was really the last thing to happen.
func (s *Store) Step(seq uint64, by int) uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.index) == 0 {
		return 0
	}
	happened := func(n uint64) bool { return s.index[n-1].kind != Position }
	seq = min(max(seq, 1), uint64(len(s.index)))
	for !happened(seq) {
		seq-- // the first record is always a Start, so this ends
	}
	for n := seq; by < 0 && n > 1; {
		if n--; happened(n) {
			seq = n
			by++
		}
	}
	for n := seq; by > 0 && n < uint64(len(s.index)); {
		if n++; happened(n) {
			seq = n
			by--
		}
	}
	return seq
}

// TimeOf gives the time of a record, as the slider sees it.
func (s *Store) TimeOf(seq uint64) time.Time {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if seq == 0 || seq > uint64(len(s.index)) {
		return time.Time{}
	}
	return time.UnixMicro(s.index[seq-1].time).UTC()
}

// MarkKind says why a record stands out on the timeline.
type MarkKind byte

const (
	Unmarked MarkKind = iota
	ByHand            // somebody's doing, not everyday life
	Undoing           // an undo, or something put back as it was
	Trouble           // a gap in the history, or a table that is no longer recorded
	Nothing           // it left every row as it was, so it isn't shown at all
)

func (s *Store) markFor(r *Record) MarkKind {
	switch {
	case r.Kind == Stopped, r.Kind == Start && r.Gap:
		return Trouble
	case r.Kind != Txn, s.opts.Everyday != "" && r.Label == s.opts.Everyday:
		return Unmarked
	case r.Same():
		return Nothing
	}
	if r.Repairs().Of > 0 {
		return Undoing
	}
	return ByHand
}

// Bar is how many rows everyday life changed in one step of time.
type Bar struct {
	Start time.Time
	Rows  int
}

// Mark is one record that stands out.
type Mark struct {
	Seq  uint64
	Time time.Time
	Rows int
	Kind MarkKind
}

// Pause is a long time in which nothing was recorded.
type Pause struct{ From, To time.Time }

// Timeline is a stretch of history in numbers.
type Timeline struct {
	First    time.Time // when the history begins, which may be before From
	From, To time.Time
	Step     time.Duration // how much time one bar stands for
	Bars     []Bar         // in order. Steps without changes are left out.
	Marks    []Mark        // in order, at most one of each kind per step
	Pauses   []Pause
}

const longPause = 3 * time.Minute

var steps = []time.Duration{time.Second, 2 * time.Second, 3 * time.Second, 5 * time.Second, 10 * time.Second,
	15 * time.Second, 30 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute, 10 * time.Minute,
	30 * time.Minute, time.Hour, 3 * time.Hour, 6 * time.Hour, 12 * time.Hour}

// Timeline sums up what happened between two moments in at most about n bars.
//
// Pauses are reported apart and don't count for the size of the bars. Otherwise a
// town that was switched off for the night would have a timeline full of nothing.
func (s *Store) Timeline(from, to time.Time, n int) Timeline {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.index) == 0 {
		return Timeline{First: to, From: to, To: to, Step: steps[0]}
	}
	moment := func(us int64) time.Time { return time.UnixMicro(us).UTC() }
	begin := max(from.UnixMicro(), s.index[0].time)
	end := max(to.UnixMicro(), begin)
	first := sort.Search(len(s.index), func(i int) bool { return s.index[i].time >= begin })
	last := sort.Search(len(s.index), func(i int) bool { return s.index[i].time > end })
	part := s.index[first:last]
	out := Timeline{First: moment(s.index[0].time), From: moment(begin), To: moment(end)}

	busy, before := end-begin, begin
	pause := func(next int64) {
		if next-before >= longPause.Microseconds() {
			out.Pauses = append(out.Pauses, Pause{moment(before), moment(next)})
			busy -= next - before
		}
		before = next
	}
	for i := range part {
		pause(part[i].time)
	}
	pause(end)

	out.Step = steps[len(steps)-1]
	for _, d := range steps {
		if busy <= d.Microseconds()*int64(n) {
			out.Step = d
			break
		}
	}

	step := out.Step.Microseconds()
	current := int64(-1)
	var newest [Nothing]int // by kind: the place in Marks of its mark in this step, plus 1
	for i := range part {
		e := &part[i]
		if at := e.time / step; at != current {
			current = at
			newest = [Nothing]int{}
		}
		switch e.mark {
		case Nothing:
		case Unmarked:
			if e.kind != Txn {
				continue
			}
			if n := len(out.Bars); n == 0 || out.Bars[n-1].Start.UnixMicro() != current*step {
				out.Bars = append(out.Bars, Bar{Start: moment(current * step)})
			}
			out.Bars[len(out.Bars)-1].Rows += int(e.rows)
		default:
			m := Mark{uint64(first + i + 1), moment(e.time), int(e.rows), e.mark}
			if at := newest[e.mark]; at == 0 {
				out.Marks = append(out.Marks, m)
				newest[e.mark] = len(out.Marks)
			} else if m.Rows >= out.Marks[at-1].Rows {
				out.Marks[at-1] = m
			}
		}
	}
	slices.SortFunc(out.Marks, func(a, b Mark) int { return cmp.Compare(a.Seq, b.Seq) })
	return out
}
