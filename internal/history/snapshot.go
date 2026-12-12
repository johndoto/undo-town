package history

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
)

// writeSnapshot saves the whole state as one checksummed frame. It is written
// under a temporary name and renamed once it is safely on disk, so a file called
// .snap is always complete.
func writeSnapshot(dir string, s *State) (int64, error) {
	e := &encoder{b: make([]byte, 0, 64*s.RowCount()+1024)}
	e.uint(s.Seq)
	e.uint(s.LSN)
	e.time(s.Time)
	e.str(s.SystemID)
	e.uint(uint64(len(s.Tables)))
	for _, t := range s.Tables {
		e.uint(uint64(t.ID))
		e.str(t.Name)
		e.str(t.Stopped)
		e.uint(uint64(len(t.Columns)))
		for _, c := range t.Columns {
			e.str(c.Name)
			e.str(c.Type)
			e.uint(uint64(c.OID))
			e.int(int64(c.Mod))
		}
		e.uint(uint64(len(t.Key)))
		for _, k := range t.Key {
			e.uint(uint64(k))
		}
		e.uint(uint64(len(t.Rows)))
		for _, r := range t.Rows {
			e.row(r, nil)
		}
	}
	data := appendFrame([]byte(snapshotMagic), e.b)

	final := filepath.Join(dir, snapshotName(s.Seq))
	f, err := os.Create(final + ".tmp")
	if err != nil {
		return 0, err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(final+".tmp", final)
	}
	if err == nil {
		err = syncDir(dir)
	}
	return int64(len(data)), err
}

func readSnapshot(dir string, seq uint64) (*State, error) {
	name := snapshotName(seq)
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return nil, err
	}
	if !bytes.HasPrefix(data, []byte(snapshotMagic)) {
		return nil, fmt.Errorf("%s is not a snapshot file", name)
	}
	data = data[headerSize:]
	payload, err := readFrame(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}

	d := &decoder{b: payload}
	s := &State{Tables: map[string]*TableState{}}
	s.Seq = d.uint()
	s.LSN = d.uint()
	s.Time = d.time()
	s.SystemID = d.str()
	for range d.count() {
		t := &TableState{}
		t.ID = uint32(d.uint())
		t.Name = d.str()
		t.Stopped = d.str()
		t.Columns = make([]Column, d.count())
		for i := range t.Columns {
			t.Columns[i] = Column{Name: d.str(), Type: d.str(), OID: uint32(d.uint()), Mod: int32(d.int())}
		}
		t.Key = make([]int, d.count())
		for i := range t.Key {
			t.Key[i] = int(d.uint())
		}
		n := d.count()
		t.Rows = make(map[string]Row, n)
		for range n {
			r := d.row(nil)
			t.Rows[t.KeyOf(r)] = r
		}
		s.Tables[t.Name] = t
	}
	if d.err != nil {
		return nil, fmt.Errorf("%s: %w", name, d.err)
	}
	return s, nil
}
