package spool

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"slices"
	"sync/atomic"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/guard"
)

// store is the folder of a spool. Its journal says what is in it, and a file has one part after the
// other:
//
//	journal       one line for each step
//	<id>-<n>.<k>  part k of file n, from 0 on
//
// A part is made of pieces, each with its length and a sum. The id is a new one for each journal,
// so a part that a power cut has brought back never belongs to another journal.
//
// Nothing here is flushed to the disk. After a power cut, a line of the journal or a piece can be
// missing or wrong, and the sums show that. Begin then takes what is whole.
type store struct {
	files files
	guard *guard.Guard
	log   *slog.Logger

	id string

	// These belong to the call that has the turn onJournal.
	journal file
	end     int64
	// closed means that the journal is not written any more: a step of it has failed, and what comes
	// later must not look as if it had not.
	closed bool

	// lost means that a line may be missing, also because the disk did not answer and the line did not
	// get its turn. The next call with the turn ends the journal then.
	lost atomic.Bool
}

const (
	journalName = "journal"
	format      = 1
)

// Calls with the same one take turns.
const (
	onFilling  = "filling"
	onEmptying = "emptying"
	onCleaning = "cleaning"
	onJournal  = "journal"
)

// stallAfter is how long the disk may take for one call. It may have to spin up.
const stallAfter = 2 * time.Minute

// do makes a call that may never return.
func do[T any](ctx context.Context, s *store, turn string, f func() (T, error)) (T, error) {
	return guard.Within(ctx, s.guard, turn, stallAfter, func(context.Context) (T, error) { return f() })
}

func call(s *store, turn string, f func() error) error {
	_, err := do(context.Background(), s, turn, func() (struct{}, error) { return struct{}{}, f() })
	return err
}

func (s *store) free(ctx context.Context) (int64, error) { return do(ctx, s, onFilling, s.files.Free) }

// line is a line of the journal, with one of these steps.
type line struct {
	// Format, Volume and Key are in the first line: whose files these are.
	Format int    `json:"format,omitempty"`
	ID     string `json:"id,omitempty"`
	Volume string `json:"volume,omitempty"`
	Key    string `json:"key,omitempty"`

	// File is the number of a file that is complete.
	File    int64     `json:"file,omitempty"`
	Path    string    `json:"path,omitempty"`
	ModTime time.Time `json:"mod_time,omitzero"`
	Size    int64     `json:"size,omitempty"`
	Parts   []int64   `json:"parts,omitempty"`

	// Mark is the number of the last file in front of a mark.
	Mark int64 `json:"mark,omitempty"`
	// Index is the number of the last file that an index on the tape has, with all before it.
	Index int64 `json:"index,omitempty"`
	// Changed means that files on the tape get another name or are removed. Until the next Index,
	// nobody can tell from a name whether the tape has a file already.
	Changed bool `json:"changed,omitempty"`
}

var castagnoli = crc32.MakeTable(crc32.Castagnoli)

func checksum(p []byte) uint32 { return crc32.Checksum(p, castagnoli) }

// note adds a line to the journal. Nothing depends on it but what Begin can do later, so a
// failure only ends the journal.
func (s *store) note(l line) {
	err := call(s, onJournal, func() error {
		if s.closed || s.journal == nil {
			return nil
		}
		text, err := json.Marshal(l)
		if s.lost.Load() {
			err = errors.New("a line before this one is missing")
		}
		if err == nil {
			text = fmt.Appendf(nil, "%08x %s\n", checksum(text), text)
			_, err = s.journal.WriteAt(text, s.end)
		}
		if err != nil {
			s.closed = true
			_ = s.files.Remove(journalName)
			return err
		}
		s.end += int64(len(text))
		return nil
	})
	if err != nil {
		s.lost.Store(true)
		s.log.Warn("the journal of the spool cannot be written; what is in it will not be used after an interruption", "err", err)
	}
}

// load returns what an earlier mount has left of a volume and key, up to its last mark. That is
// nothing if the folder has files of others, or such of another version.
func (s *store) load(volume, key string) []*entry {
	text, err := s.text()
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			s.log.Warn("the journal of the spool cannot be read", "err", err)
		}
		return nil
	}
	j := parse(text)
	if j.head.Format != format || j.head.Volume != volume || j.head.Key != key || key == "" {
		return nil
	}
	s.id = j.head.ID
	if j.changed {
		return nil
	}
	return slices.DeleteFunc(j.entries, func(e *entry) bool { return e.n > j.marked })
}

// text returns the journal as it is on the disk.
func (s *store) text() ([]byte, error) {
	return do(context.Background(), s, onJournal, func() ([]byte, error) {
		names, err := s.files.Names()
		if err != nil {
			return nil, err
		}
		size, ok := names[journalName]
		if !ok {
			return nil, fs.ErrNotExist
		}
		f, err := s.files.Open(journalName)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		text := make([]byte, size)
		n, err := f.ReadAt(text, 0)
		if err == io.EOF {
			err = nil
		}
		return text[:n], err
	})
}

// journal is what a journal says, up to the first line that is damaged.
type journal struct {
	head line
	// entries are the complete files that no index on the tape has.
	entries []*entry
	// marked is the last file in front of a mark, and changed what line.Changed says.
	marked  int64
	changed bool
}

func parse(text []byte) (j journal) {
	first := true
	for raw := range bytes.Lines(text) {
		var sum uint32
		var l line
		content, whole := bytes.CutSuffix(raw, []byte("\n"))
		if !whole || len(content) < 9 {
			break
		}
		if _, err := fmt.Sscanf(string(content[:8]), "%08x", &sum); err != nil || sum != checksum(content[9:]) || json.Unmarshal(content[9:], &l) != nil {
			break // a power cut, or the kill of a process that was writing
		}
		switch {
		case first:
			j.head, first = l, false
			if l.Format != format {
				return j
			}
		case l.File > 0:
			j.entries = append(j.entries, &entry{n: l.File, path: l.Path, modTime: l.ModTime, size: l.Size, parts: l.Parts, complete: true})
		case l.Mark > 0:
			j.marked = l.Mark
		case l.Index > 0:
			j.changed = false
			j.entries = slices.DeleteFunc(j.entries, func(e *entry) bool { return e.n <= l.Index })
		case l.Changed:
			j.changed = true
		}
	}
	return j
}

// begin empties the folder and starts a journal. The old one goes first, so whatever is left when
// this is interrupted belongs to none.
func (s *store) begin(volume, key string) error {
	if err := s.clear(); err != nil {
		return err
	}
	id := rand.Text()[:10]
	err := call(s, onJournal, func() error {
		f, err := s.files.Create(journalName)
		if err != nil {
			return err
		}
		s.id, s.journal, s.end, s.closed = id, f, 0, false
		s.lost.Store(false)
		return nil
	})
	if err != nil {
		return err
	}
	s.note(line{Format: format, ID: id, Volume: volume, Key: key})
	return nil
}

// clear empties the folder, whatever is in it.
func (s *store) clear() error {
	s.release()
	names, err := do(context.Background(), s, onJournal, s.files.Names)
	if err != nil {
		return err
	}
	delete(names, journalName)
	for _, name := range append([]string{journalName}, slices.Sorted(maps.Keys(names))...) {
		if err := call(s, onJournal, func() error { return s.files.Remove(name) }); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// release closes the journal, which stays for the next mount if it is whole.
func (s *store) release() {
	_ = call(s, onJournal, func() error {
		if s.journal != nil {
			s.journal.Close()
			s.journal = nil
			if s.lost.Load() && !s.closed {
				_ = s.files.Remove(journalName)
			}
		}
		return nil
	})
}

func (s *store) part(n int64, k int) string { return fmt.Sprintf("%s-%d.%d", s.id, n, k) }

// remove deletes parts. One that stays is deleted by the next begin.
func (s *store) remove(all []part) {
	for _, p := range all {
		err := call(s, onCleaning, func() error { return s.files.Remove(s.part(p.n, p.k)) })
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			s.log.Warn("files cannot be removed from the spool", "err", err)
			return
		}
	}
}

// part is a part of a file on the disk.
type part struct {
	n int64
	k int
}

// head is in front of each piece: its length and its sum.
const head = 8

var errDamaged = errors.New("the disk of the spool has returned something else than what was written")

// seal fills in the head of a piece. The sum also has the place, so that a piece cannot stand for
// another one.
func seal(piece []byte, p part, at int64) {
	binary.LittleEndian.PutUint32(piece, uint32(len(piece)-head))
	binary.LittleEndian.PutUint32(piece[4:], sum(piece[head:], p, at))
}

func sum(data []byte, p part, at int64) uint32 {
	var place [24]byte
	binary.LittleEndian.PutUint64(place[:], uint64(p.n))
	binary.LittleEndian.PutUint64(place[8:], uint64(p.k))
	binary.LittleEndian.PutUint64(place[16:], uint64(at))
	return crc32.Update(checksum(place[:]), castagnoli, data)
}

// read returns the content of the piece at a place, in the memory of block.
func (s *store) read(p part, at int64, block []byte) ([]byte, error) {
	n, err := do(context.Background(), s, onEmptying, func() (int, error) {
		f, err := s.files.Open(s.part(p.n, p.k))
		if err != nil {
			return 0, err
		}
		defer f.Close()
		n, err := f.ReadAt(block, at)
		if err == io.EOF && n == len(block) {
			err = nil
		}
		return n, err
	})
	if err != nil {
		return nil, err
	}
	if n < head {
		return nil, errDamaged
	}
	length := int(binary.LittleEndian.Uint32(block))
	if length < 1 || length > n-head || sum(block[head:head+length], p, at) != binary.LittleEndian.Uint32(block[4:]) {
		return nil, errDamaged
	}
	return block[head : head+length], nil
}
