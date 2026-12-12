package history

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

// A file in the history folder is an 8 byte header followed by frames. A frame
// wraps one record so that damage can be detected:
//
//	4 bytes   length of the record
//	4 bytes   CRC-32C checksum of the record
//	n bytes   the record
//
// If the machine dies in the middle of a write, the last frame is too short or
// its checksum is wrong, and it gets cut off when the store is next opened.
const (
	segmentMagic  = "UNDOLOG1"
	snapshotMagic = "UNDOSNP1"
	headerSize    = 8
	frameHeader   = 8
)

var crcTable = crc32.MakeTable(crc32.Castagnoli)

var errTorn = errors.New("torn or damaged frame")

func appendFrame(dst, payload []byte) []byte {
	dst = binary.LittleEndian.AppendUint32(dst, uint32(len(payload)))
	dst = binary.LittleEndian.AppendUint32(dst, crc32.Checksum(payload, crcTable))
	return append(dst, payload...)
}

// readFrame reads the next frame. It returns io.EOF at a clean end, and errTorn
// if what's there isn't a whole, undamaged frame. limit is the number of bytes
// left in the file, so a garbage length can't ask for a huge buffer.
func readFrame(r io.Reader, limit int64) ([]byte, error) {
	var h [frameHeader]byte
	if n, err := io.ReadFull(r, h[:]); err != nil {
		if n == 0 && err == io.EOF {
			return nil, io.EOF
		}
		if err == io.ErrUnexpectedEOF {
			return nil, errTorn
		}
		return nil, err
	}
	size := int64(binary.LittleEndian.Uint32(h[0:]))
	if size == 0 || size > limit-frameHeader {
		return nil, errTorn
	}
	payload := make([]byte, size)
	if _, err := io.ReadFull(r, payload); err != nil {
		return nil, errTorn
	}
	if crc32.Checksum(payload, crcTable) != binary.LittleEndian.Uint32(h[4:]) {
		return nil, errTorn
	}
	return payload, nil
}

// Files are named after the number of the first record in them.
func segmentName(seq uint64) string  { return fmt.Sprintf("%012d.log", seq) }
func snapshotName(seq uint64) string { return fmt.Sprintf("%012d.snap", seq) }

// listFiles returns the record numbers of all files with the given ending, in order.
func listFiles(dir, ext string) ([]uint64, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []uint64
	for _, e := range entries {
		if name, ok := strings.CutSuffix(e.Name(), ext); ok {
			if n, err := strconv.ParseUint(name, 10, 64); err == nil {
				out = append(out, n)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out, nil
}

// syncDir makes a new, renamed or deleted file name survive a power cut. Syncing
// the file alone doesn't do that on Linux. Windows can't sync a folder.
func syncDir(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

// createSegment starts a new segment file that is safely on disk, header and name.
func createSegment(dir string, first uint64) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(dir, segmentName(first)), os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o644)
	if err != nil {
		return nil, err
	}
	_, err = f.Write([]byte(segmentMagic))
	if err == nil {
		err = f.Sync()
	}
	if err == nil {
		err = syncDir(dir)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}
