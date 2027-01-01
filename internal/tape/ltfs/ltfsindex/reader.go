package ltfsindex

import (
	"fmt"
	"io"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// Source reads the blocks of a tape, as scsi.Device does.
type Source interface {
	// Locate moves the tape to a block of a partition, which ReadBlock returns next.
	Locate(partition uint8, block uint64) error
	// ReadBlock returns the next block, or its first limit bytes. It fails when there is
	// something else, such as a file mark. The slice is valid until the next call.
	ReadBlock(limit int) ([]byte, error)
}

// Tape reads files from the blocks of a tape. It is for one goroutine, and for one file at a
// time, because a tape has one head.
type Tape struct {
	source Source
	label  Label

	// next is the place of the head, if known.
	next  place
	known bool
	// block is the last one that was read, if it is not nil. Two ranges that follow each other
	// often share a block, and to read it again the tape would have to turn round twice.
	block []byte
	last  place
}

type place struct {
	partition string
	block     int64
}

// NewTape returns a reader for the volume with a label, which must be the one at the
// beginning of partition 0. Nothing else may move the tape while it is in use.
func NewTape(source Source, label Label) (*Tape, error) {
	if err := label.check(); err != nil {
		return nil, err
	}
	return &Tape{source: source, label: label}, nil
}

// Open returns length bytes of a file from offset on, or all up to its end when length is
// tape.ToEnd. The file must be from an index of this volume. The tape moves only when the
// result is read, by at most one block with each Read, and only forward while the data
// lies in order. A Read that failed can be repeated.
func (t *Tape) Open(f File, offset, length int64) (io.Reader, error) {
	if length == tape.ToEnd {
		length = f.Size - offset
	}
	if offset < 0 || length < 0 || offset > f.Size || length > f.Size-offset {
		return nil, fmt.Errorf("%s: bytes %d+%d are outside the file of %d bytes", f.Path, offset, length, f.Size)
	}
	return &reader{t: t, f: f, offset: offset, end: offset + length}, nil
}

type reader struct {
	t           *Tape
	f           File
	offset, end int64
	extent      int // no extent before this one has bytes from offset on
}

func (r *reader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if r.offset >= r.end {
		return 0, io.EOF
	}
	p = p[:min(int64(len(p)), r.end-r.offset)]
	for r.extent < len(r.f.Extents) && r.f.Extents[r.extent].end() <= r.offset {
		r.extent++
	}
	hole := r.end
	if r.extent < len(r.f.Extents) {
		e := r.f.Extents[r.extent]
		if e.FileOffset <= r.offset {
			data, err := r.t.read(e, r.offset-e.FileOffset)
			if err != nil {
				return 0, fmt.Errorf("%s, byte %d: %w", r.f.Path, r.offset, err)
			}
			n := copy(p, data)
			r.offset += int64(n)
			return n, nil
		}
		hole = e.FileOffset
	}
	n := min(int64(len(p)), hole-r.offset)
	clear(p[:n])
	r.offset += n
	return int(n), nil
}

func (e Extent) end() int64 { return e.FileOffset + e.Bytes }

// read returns what the block with a byte of an extent has of the extent from that byte on.
func (t *Tape) read(e Extent, offset int64) ([]byte, error) {
	size := int64(t.label.BlockSize)
	n := (e.ByteOffset + offset) / size
	from := (e.ByteOffset + offset) % size
	to := min(size, e.ByteOffset+e.Bytes-n*size)
	at := place{e.Partition, e.Block + n}
	if err := t.fetch(at); err != nil {
		return nil, fmt.Errorf("block %d of partition %s: %w", at.block, at.partition, err)
	}
	if int64(len(t.block)) < to {
		return nil, fmt.Errorf("block %d of partition %s has %d bytes, and the index needs %d", at.block, at.partition, len(t.block), to)
	}
	return t.block[from:to], nil
}

// fetch makes block the one at a place.
func (t *Tape) fetch(at place) error {
	if t.block != nil && t.last == at {
		return nil
	}
	t.block = nil
	if !t.known || t.next != at {
		t.known = false
		partition := uint8(0)
		if at.partition != t.label.Partition {
			partition = 1
		}
		if err := t.source.Locate(partition, uint64(at.block)); err != nil {
			return err
		}
	}
	t.known = false // also after a file mark: the head is behind it, and it was not expected
	block, err := t.source.ReadBlock(t.label.BlockSize)
	if err != nil {
		return err
	}
	t.block, t.last = block, at
	t.next, t.known = place{at.partition, at.block + 1}, true
	return nil
}
