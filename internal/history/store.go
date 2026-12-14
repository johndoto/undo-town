package history

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// Options for opening a Store. The zero value is fine.
type Options struct {
	// SegmentBytes is the size at which a new segment file is started.
	SegmentBytes int64
	// SnapshotEvery is the number of changes between snapshots. A snapshot is
	// also held back until there have been as many changes as there are rows, so
	// that big tables don't spend all their time being copied.
	SnapshotEvery int
	// Everyday is the label of transactions that are ordinary life. Timeline marks
	// everything else as somebody's doing.
	Everyday string
	// ReadOnly opens a store that another process may be writing to.
	ReadOnly bool
}

// entry is what the store remembers about a record without reading it again.
type entry struct {
	off      int64
	time     int64 // commit time in microseconds, or that of an earlier record if it is later
	size     uint32
	seg      uint32
	rows     uint32 // rows touched, counting every row a truncate removed
	kind     Kind
	mark     MarkKind
	rowMarks uint64 // which rows it may have touched, see row.go
}

type segment struct {
	first uint64
	file  *os.File
	size  int64
}

// Store is the history on disk, plus the newest state of every table in memory.
//
// One goroutine may write (Append, Sync, Begin). Any number may read. Readers
// only ever see records that are safely on disk.
type Store struct {
	dir  string
	opts Options

	// Used by the writer only.
	pending    []*Record
	buf        []byte
	sizes      []uint32
	sinceSnap  int
	broken     error
	nextSeq    uint64
	pendingLSN uint64

	mu        sync.RWMutex
	segs      []*segment
	index     []entry // index[0] is record 1
	snapshots []uint64
	snapBytes int64
	shapes    []shape
	undos     map[uint64]undoing // by the record they undo
	state     *State
	mismatch  error
	changed   chan struct{}
	cutOff    int64 // bytes of a torn record removed by Open
}

// shape is the set of tables in force from one Start record until the next.
type shape struct {
	start    *Record
	systemID string
	tables   map[string]*Table
}

// undoing is the newest undo of a record.
type undoing struct {
	by     uint64
	partly bool
}

// Open reads the history in dir, creating the folder if needed. Every checksum is
// verified. A torn record at the very end, which is what a crash leaves behind,
// is cut off. Damage anywhere else is an error, because it isn't something a
// crash can cause.
func Open(dir string, opts Options) (*Store, error) {
	if opts.SegmentBytes == 0 {
		opts.SegmentBytes = 16 << 20
	}
	if opts.SnapshotEvery == 0 {
		opts.SnapshotEvery = 2000
	}
	if !opts.ReadOnly {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	s := &Store{dir: dir, opts: opts, changed: make(chan struct{}), undos: map[uint64]undoing{}, state: NewState("", nil)}
	if err := s.load(); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) load() error {
	firsts, err := listFiles(s.dir, ".log")
	if err != nil {
		return err
	}
	for i, first := range firsts {
		if want := uint64(len(s.index)) + 1; first != want {
			return fmt.Errorf("history file %s should start at record %d: a file is missing", segmentName(first), want)
		}
		if err := s.loadSegment(first, i == len(firsts)-1); err != nil {
			return err
		}
	}
	last := uint64(len(s.index))
	s.nextSeq = last + 1

	// A snapshot newer than the last record belongs to a Start that was never
	// finished. It describes a moment the history doesn't know about.
	snaps, err := listFiles(s.dir, ".snap")
	if err != nil {
		return err
	}
	for _, n := range snaps {
		path := filepath.Join(s.dir, snapshotName(n))
		if n > last {
			if !s.opts.ReadOnly {
				if err := os.Remove(path); err != nil {
					return err
				}
			}
			continue
		}
		if fi, err := os.Stat(path); err == nil {
			s.snapBytes += fi.Size()
		}
		s.snapshots = append(s.snapshots, n)
	}
	if !s.opts.ReadOnly {
		if tmp, _ := filepath.Glob(filepath.Join(s.dir, "*.tmp")); len(tmp) > 0 {
			for _, t := range tmp {
				os.Remove(t)
			}
		}
	}

	if last == 0 {
		return nil
	}
	st, err := s.StateAt(last)
	if err != nil {
		return err
	}
	s.state = st
	for i := len(s.index) - 1; i >= 0 && len(s.snapshots) > 0 && uint64(i+1) > s.snapshots[len(s.snapshots)-1]; i-- {
		s.sinceSnap += int(s.index[i].rows)
	}
	return nil
}

// loadSegment checks one file and adds its records to the index.
func (s *Store) loadSegment(first uint64, newest bool) error {
	name := segmentName(first)
	flag := os.O_RDWR
	if s.opts.ReadOnly {
		flag = os.O_RDONLY
	}
	f, err := os.OpenFile(filepath.Join(s.dir, name), flag, 0)
	if err != nil {
		return err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	seg := &segment{first: first, file: f, size: headerSize}
	s.segs = append(s.segs, seg)

	r := bufio.NewReaderSize(f, 1<<20)
	magic := make([]byte, headerSize)
	if _, err := io.ReadFull(r, magic); err != nil || string(magic) != segmentMagic {
		if newest && s.opts.ReadOnly && fi.Size() < headerSize {
			return nil // the writer is just starting this file
		}
		if newest && fi.Size() <= headerSize && !s.opts.ReadOnly {
			// The machine died while starting this file. Nothing was in it yet.
			f.Close()
			s.segs = s.segs[:len(s.segs)-1]
			nf, err := createSegment(s.dir, first)
			if err != nil {
				return err
			}
			s.segs = append(s.segs, &segment{first: first, file: nf, size: headerSize})
			return nil
		}
		return fmt.Errorf("%s is not a history file", name)
	}

	for {
		payload, err := readFrame(r, fi.Size()-seg.size)
		if err == io.EOF {
			return nil
		}
		var rec *Record
		if err == nil {
			rec, err = decodeRecord(payload)
		}
		if err != nil {
			if !newest || !(errors.Is(err, errTorn) || errors.Is(err, errCorrupt)) {
				return fmt.Errorf("history file %s is damaged at byte %d: %w", name, seg.size, err)
			}
			if s.opts.ReadOnly {
				return nil
			}
			if err := f.Truncate(seg.size); err != nil {
				return err
			}
			s.cutOff = fi.Size() - seg.size
			return f.Sync()
		}
		if want := uint64(len(s.index)) + 1; rec.Seq != want {
			return fmt.Errorf("history file %s holds record %d where %d should be", name, rec.Seq, want)
		}
		if rec.Kind == Start {
			st, err := readSnapshot(s.dir, rec.Seq)
			if err != nil {
				return fmt.Errorf("the snapshot that recording started from is unreadable: %w", err)
			}
			s.shapes = append(s.shapes, newShape(rec, st))
		}
		s.index = append(s.index, s.entryFor(rec, seg.size, len(payload), len(s.segs)-1))
		s.noteUndo(rec)
		seg.size += int64(frameHeader + len(payload))
	}
}

// entryFor makes the index entry for the record that comes next.
//
// Transactions that commit at nearly the same moment can be in the log in another
// order than their times say. The order of the log is the true one, so a time is
// never allowed to go back. That keeps the index sorted by time as well.
func (s *Store) entryFor(r *Record, off int64, size, seg int) entry {
	at := r.Time.UnixMicro()
	if n := len(s.index); n > 0 {
		at = max(at, s.index[n-1].time)
	}
	return entry{off: off, time: at, size: uint32(size), seg: uint32(seg), rows: uint32(r.Rows()), kind: r.Kind, mark: s.markFor(r), rowMarks: s.rowMarks(r)}
}

func (s *Store) noteUndo(r *Record) {
	if of, partly, _ := r.Undoes(); of > 0 {
		s.undos[of] = undoing{by: r.Seq, partly: partly}
	}
}

// Undone tells whether a record has been undone, and whether something was still
// missing then. If the undo was itself undone, the record counts again.
func (s *Store) Undone(seq uint64) (undone, partly bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	u, ok := s.undos[seq]
	if !ok {
		return false, false
	}
	undone = true
	// An undo is always newer than what it undoes, so this comes to an end.
	for next, ok := s.undos[u.by]; ok; next, ok = s.undos[next.by] {
		undone = !undone
	}
	return undone, undone && u.partly
}

func newShape(start *Record, st *State) shape {
	sh := shape{start: start, systemID: st.SystemID, tables: map[string]*Table{}}
	for name, t := range st.Tables {
		sh.tables[name] = &t.Table
	}
	return sh
}

// Close closes the files. Anything appended but not synced is dropped.
func (s *Store) Close() error {
	var first error
	for _, seg := range s.segs {
		if err := seg.file.Close(); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// Begin starts recording from a full copy of the tables. It is used the first
// time, and again with gap set when changes may have been missed.
//
// The snapshot goes to disk before the record that points to it. If we die in
// between, the leftover snapshot is ignored and the caller simply begins again.
func (s *Store) Begin(st *State, note string, gap bool) error {
	if err := s.Sync(); err != nil {
		return err
	}
	st.Seq = s.nextSeq
	size, err := writeSnapshot(s.dir, st)
	if err != nil {
		return err
	}
	rec := &Record{Kind: Start, LSN: st.LSN, Time: st.Time, Note: note, Gap: gap}
	if err := s.append(rec); err != nil {
		return err
	}
	return s.commit(func() {
		s.snapshots = append(s.snapshots, st.Seq)
		s.snapBytes += size
		s.shapes = append(s.shapes, newShape(rec, st))
		s.state = st
		s.sinceSnap = 0
	})
}

// Append adds a record to the batch waiting for the next Sync, and numbers it.
func (s *Store) Append(r *Record) error {
	for i := range r.Changes {
		if r.Changes[i].Op == Truncate {
			// Counting the rows needs the state just before this record.
			if err := s.Sync(); err != nil {
				return err
			}
			s.state.countTruncated(r)
			break
		}
	}
	return s.append(r)
}

func (s *Store) append(r *Record) error {
	if s.broken != nil {
		return s.broken
	}
	r.Seq = s.nextSeq
	s.nextSeq++
	s.pendingLSN = r.LSN
	payload := encodeRecord(r)
	s.buf = appendFrame(s.buf, payload)
	s.sizes = append(s.sizes, uint32(len(payload)))
	s.pending = append(s.pending, r)
	return nil
}

// Pending is the number of bytes waiting for a Sync.
func (s *Store) Pending() int { return len(s.buf) }

// Sync writes everything appended so far to disk, waits until the disk says it is
// safe, and only then shows it to readers. After an error the store refuses
// further writes: what is on disk is unknown, and opening it again sorts that out.
func (s *Store) Sync() error {
	if s.broken != nil || len(s.pending) == 0 {
		return s.broken
	}
	if err := s.commit(nil); err != nil {
		return err
	}
	if s.sinceSnap >= s.opts.SnapshotEvery && s.sinceSnap >= s.state.RowCount() {
		size, err := writeSnapshot(s.dir, s.state)
		if err != nil {
			s.broken = fmt.Errorf("writing a snapshot: %w", err)
			return s.broken
		}
		s.mu.Lock()
		s.snapshots = append(s.snapshots, s.state.Seq)
		s.snapBytes += size
		s.mu.Unlock()
		s.sinceSnap = 0
	}
	return nil
}

// commit does the work of Sync. If replace is given it is called in place of
// applying the records to the current state.
func (s *Store) commit(replace func()) error {
	fail := func(err error) error {
		s.broken = fmt.Errorf("writing history: %w", err)
		return s.broken
	}
	if n := len(s.segs); n == 0 || s.segs[n-1].size >= s.opts.SegmentBytes {
		f, err := createSegment(s.dir, s.pending[0].Seq)
		if err != nil {
			return fail(err)
		}
		s.mu.Lock()
		s.segs = append(s.segs, &segment{first: s.pending[0].Seq, file: f, size: headerSize})
		s.mu.Unlock()
	}
	seg := s.segs[len(s.segs)-1]
	if _, err := seg.file.WriteAt(s.buf, seg.size); err != nil {
		return fail(err)
	}
	if err := seg.file.Sync(); err != nil {
		return fail(err)
	}

	s.mu.Lock()
	for i, r := range s.pending {
		s.index = append(s.index, s.entryFor(r, seg.size, int(s.sizes[i]), len(s.segs)-1))
		s.noteUndo(r)
		seg.size += frameHeader + int64(s.sizes[i])
		if replace == nil {
			if err := s.state.Apply(r); err != nil && s.mismatch == nil {
				s.mismatch = err
			}
			s.sinceSnap += r.Rows()
		}
	}
	if replace != nil {
		replace()
	}
	close(s.changed)
	s.changed = make(chan struct{})
	s.mu.Unlock()

	s.pending, s.sizes, s.buf = s.pending[:0], s.sizes[:0], s.buf[:0]
	if cap(s.buf) > 8<<20 {
		s.buf = nil // one huge transaction shouldn't hold on to memory for good
	}
	return nil
}

// Last is the number of the newest record on disk, or 0.
func (s *Store) Last() uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return uint64(len(s.index))
}

// LastLSN is the position in Postgres's log up to which everything has been
// appended. It includes records that still wait for a Sync.
func (s *Store) LastLSN() uint64 {
	if len(s.pending) > 0 {
		return s.pendingLSN
	}
	return s.state.LSN
}

// CutOff is the number of bytes that Open removed from the end of the newest
// file, because they were a record that a crash had left half-written. It is 0
// after a clean stop.
func (s *Store) CutOff() int64 { return s.cutOff }

// Changed returns a channel that is closed when there are new records.
func (s *Store) Changed() <-chan struct{} {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.changed
}

// View calls f with the newest state. f must not keep it or change it.
func (s *Store) View(f func(*State)) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	f(s.state)
}

// Mismatch returns the first change that didn't fit the recorded tables, or nil.
// It should always be nil. Anything else is a bug worth shouting about.
func (s *Store) Mismatch() error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.mismatch
}

// Stats describes the history on disk.
type Stats struct {
	Records   uint64
	Segments  int
	Snapshots int
	LogBytes  int64
	SnapBytes int64
}

func (s *Store) Stats() Stats {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st := Stats{Records: uint64(len(s.index)), Segments: len(s.segs), Snapshots: len(s.snapshots), SnapBytes: s.snapBytes}
	for _, seg := range s.segs {
		st.LogBytes += seg.size
	}
	return st
}

// Tables returns the shape of every table as it was at the given record.
func (s *Store) Tables(seq uint64) map[string]*Table {
	s.mu.RLock()
	defer s.mu.RUnlock()
	i := sort.Search(len(s.shapes), func(i int) bool { return s.shapes[i].start.Seq > seq })
	if i == 0 {
		return nil
	}
	return s.shapes[i-1].tables
}

// SameDatabase tells whether a record came from the database that is being
// recorded now, and not from an earlier one.
func (s *Store) SameDatabase(seq uint64) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	i := sort.Search(len(s.shapes), func(i int) bool { return s.shapes[i].start.Seq > seq })
	return i > 0 && s.shapes[i-1].systemID == s.state.SystemID
}

// LastGap returns the newest Start record that followed a gap, or nil.
func (s *Store) LastGap() *Record {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for i := len(s.shapes) - 1; i >= 0; i-- {
		if s.shapes[i].start.Gap {
			return s.shapes[i].start
		}
	}
	return nil
}

// Range calls f for each record from first to last, in order.
func (s *Store) Range(first, last uint64, f func(*Record) error) error {
	const chunk = 1 << 20
	for first = max(first, 1); first <= last; {
		// Read as many neighbouring records as fit in one chunk.
		s.mu.RLock()
		if last > uint64(len(s.index)) {
			last = uint64(len(s.index))
			if first > last {
				s.mu.RUnlock()
				return nil
			}
		}
		from := s.index[first-1]
		run := s.index[first-1 : first]
		for first-1+uint64(len(run)) < last {
			e := s.index[first-1+uint64(len(run))]
			if e.seg != from.seg || e.off+int64(e.size) > from.off+chunk {
				break
			}
			run = s.index[first-1 : first+uint64(len(run))]
		}
		file := s.segs[from.seg].file
		s.mu.RUnlock()

		end := run[len(run)-1]
		buf := make([]byte, end.off+frameHeader+int64(end.size)-from.off)
		if _, err := file.ReadAt(buf, from.off); err != nil {
			return err
		}
		r := bytes.NewReader(buf)
		for range run {
			payload, err := readFrame(r, int64(r.Len()))
			if err != nil {
				return fmt.Errorf("record %d: %w", first, err)
			}
			rec, err := decodeRecord(payload)
			if err != nil {
				return fmt.Errorf("record %d: %w", first, err)
			}
			if err := f(rec); err != nil {
				return err
			}
			first++
		}
	}
	return nil
}

// Read returns one record.
func (s *Store) Read(seq uint64) (*Record, error) {
	var out *Record
	err := s.Range(seq, seq, func(r *Record) error { out = r; return nil })
	if err == nil && out == nil {
		err = fmt.Errorf("there is no record %d", seq)
	}
	return out, err
}

// List returns up to limit records older than before, newest first. A before of 0
// means the newest. With minRows above 0 it returns only transactions that touched
// at least that many rows. Position records are left out: they aren't about the data.
func (s *Store) List(before uint64, limit, minRows int) ([]*Record, error) {
	s.mu.RLock()
	if n := uint64(len(s.index)) + 1; before == 0 || before > n {
		before = n
	}
	var want []uint64
	for seq := before - 1; seq > 0 && len(want) < limit; seq-- {
		if e := s.index[seq-1]; e.kind != Position && int(e.rows) >= minRows {
			want = append(want, seq)
		}
	}
	s.mu.RUnlock()
	out := make([]*Record, 0, len(want))
	for _, seq := range want {
		r, err := s.Read(seq)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

// StateAt rebuilds every table as it was just after the given record: the nearest
// snapshot before it, plus the records since.
func (s *Store) StateAt(seq uint64) (*State, error) {
	s.mu.RLock()
	i := sort.Search(len(s.snapshots), func(i int) bool { return s.snapshots[i] > seq })
	snaps := s.snapshots[:i]
	s.mu.RUnlock()

	var problems []string
	for i := len(snaps) - 1; i >= 0; i-- {
		st, err := readSnapshot(s.dir, snaps[i])
		if err != nil {
			problems = append(problems, err.Error())
			continue // an older snapshot and a longer replay give the same answer
		}
		err = s.Range(st.Seq+1, seq, func(r *Record) error {
			if r.Kind == Start {
				next, err := readSnapshot(s.dir, r.Seq)
				if err != nil {
					return err
				}
				st = next
				return nil
			}
			return st.Apply(r)
		})
		return st, err
	}
	return nil, fmt.Errorf("no usable snapshot before record %d %s", seq, strings.Join(problems, "; "))
}
