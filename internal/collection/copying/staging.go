package copying

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/pack"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// This file is about the folder in which the files of a tape wait for the other one. Each job has
// one of its own in the staging folder:
//
//	tapeshelf-copy-57/index    one line for each file that is there as a whole
//	tapeshelf-copy-57/1        the files as they were on the tape, by the numbers in the index
//
// The names on the tape are only in the index, because they can be longer than what the file
// system takes. The index is on the disk before the checkpoint of the job says that a file was
// read. The files themselves may not be after a power cut, so whoever needs one compares its size
// first, and its hash when it goes on the tape.

const folderPrefix = "tapeshelf-copy-"

// folder is where a job keeps its files.
func (k *Kind) folder(job int64) string {
	return filepath.Join(k.StagingDir, folderPrefix+strconv.FormatInt(job, 10))
}

// staged is a file on the original that waits in the folder.
type staged struct {
	// IDs are its numbers in the catalog, as catalog.Recorded has them. The catalog can have
	// several for one file on a tape.
	IDs     []int64 `json:"ids"`
	File    int64   `json:"file"` // its name in the folder
	Name    string  `json:"name"` // on the tape
	Size    int64   `json:"size"`
	ModTime int64   `json:"mtime"` // Unix nanoseconds
	SHA256  []byte  `json:"sha256"`
}

// staging is the folder of a job. It is a checking.Taker, except for Save.
type staging struct {
	dir   string
	files []*staged          // in the order of the tape
	named map[string]*staged // the same by their names on the tape
	bytes int64              // of all of them
	last  int64              // the last number of a file

	index *os.File // nil until something is added
	now   *arriving
	// idle means that nothing is kept any more, because there will be no copy.
	idle bool
}

// arriving is the file that the tape gives at this moment.
type arriving struct {
	tape.File
	number int64
	to     *os.File
	sum    hash.Hash
	size   int64
}

// openStaging reads the index of a folder, which may not be there. What a crash has left of the
// last line does not count.
func openStaging(dir string) (*staging, error) {
	s := &staging{dir: dir, named: map[string]*staged{}}
	index, err := os.Open(filepath.Join(dir, "index"))
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	defer index.Close()
	for lines := bufio.NewReader(index); ; {
		line, err := lines.ReadBytes('\n')
		if err == io.EOF {
			return s, nil
		}
		if err != nil {
			return nil, err
		}
		f := &staged{}
		if json.Unmarshal(line, f) != nil {
			return s, nil
		}
		s.add(f)
	}
}

func (s *staging) add(f *staged) {
	s.last = max(s.last, f.File)
	before := s.named[f.Name]
	if before == nil {
		s.files, s.named[f.Name] = append(s.files, f), f
		s.bytes += f.Size
		return
	}
	// It was read again: after an interruption, or for another entry of the catalog.
	for _, id := range before.IDs {
		if id != f.IDs[0] {
			f.IDs = append(f.IDs, id)
		}
	}
	s.bytes += f.Size - before.Size
	*before = *f
}

// clear deletes everything.
func (s *staging) clear() error {
	err := s.close()
	*s = staging{dir: s.dir, named: map[string]*staged{}}
	return errors.Join(err, os.RemoveAll(s.dir))
}

func (s *staging) close() error {
	var err error
	if s.now != nil {
		err = s.now.to.Close()
	}
	if s.index != nil {
		err = errors.Join(err, s.index.Close())
	}
	s.now, s.index = nil, nil
	return err
}

func (s *staging) path(number int64) string {
	return filepath.Join(s.dir, strconv.FormatInt(number, 10))
}

// whole says whether a file is there, as far as its size tells. It also sets its time again if
// that was lost, because the copy gets it.
func (s *staging) whole(f *staged) bool {
	info, err := os.Stat(s.path(f.File))
	if err != nil || !info.Mode().IsRegular() || info.Size() != f.Size {
		return false
	}
	at := time.Unix(0, f.ModTime)
	return info.ModTime().Equal(at) || os.Chtimes(s.path(f.File), time.Time{}, at) == nil
}

// flush brings the index to the disk. Call it before anything counts as read.
func (s *staging) flush() error {
	if s.index == nil {
		return nil
	}
	return s.index.Sync()
}

// To implements checking.Taker.
func (s *staging) To(f tape.File) (io.Writer, error) {
	if s.idle {
		return io.Discard, nil
	}
	if s.now == nil || s.now.Path != f.Path { // otherwise the same file comes again
		if err := s.drop(); err != nil {
			return nil, err
		}
		if s.index == nil {
			if err := s.create(); err != nil {
				return nil, stagingError{err}
			}
		}
		to, err := os.OpenFile(s.path(s.last+1), os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o600)
		if err != nil {
			return nil, stagingError{err}
		}
		s.last++
		s.now = &arriving{File: f, number: s.last, to: to}
	}
	if _, err := s.now.to.Seek(0, io.SeekStart); err != nil {
		return nil, stagingError{err}
	}
	if err := s.now.to.Truncate(0); err != nil {
		return nil, stagingError{err}
	}
	s.now.sum, s.now.size = sha256.New(), 0
	return s.now, nil
}

// create makes the folder and opens the index behind its last whole line.
func (s *staging) create() error {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	index, err := os.OpenFile(filepath.Join(s.dir, "index"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	content, err := io.ReadAll(index)
	if err == nil {
		end := int64(bytes.LastIndexByte(content, '\n') + 1)
		if err = index.Truncate(end); err == nil {
			_, err = index.Seek(end, io.SeekStart)
		}
	}
	if err != nil {
		return errors.Join(err, index.Close())
	}
	s.index = index
	return nil
}

func (a *arriving) Write(p []byte) (int, error) {
	n, err := a.to.Write(p)
	a.sum.Write(p[:n])
	if a.size += int64(n); err != nil {
		return n, stagingError{err}
	}
	return n, nil
}

// drop deletes a file that did not arrive as a whole.
func (s *staging) drop() error {
	if s.now == nil {
		return nil
	}
	a := s.now
	s.now = nil
	if err := errors.Join(a.to.Close(), os.Remove(s.path(a.number))); err != nil {
		return stagingError{err}
	}
	return nil
}

// Taken implements checking.Taker.
func (s *staging) Taken(id int64, f tape.File, wrong error) error {
	a := s.now
	if wrong != nil || s.idle {
		return s.drop()
	}
	if a == nil || a.Path != f.Path {
		return fmt.Errorf("the content of %s has not arrived", f.Path)
	}
	s.now = nil
	// The copy gets the same time as the original, and not the one of now.
	err := errors.Join(a.to.Close(), os.Chtimes(s.path(a.number), time.Time{}, a.ModTime))
	if err != nil {
		return stagingError{err}
	}
	var old int64
	if before := s.named[f.Path]; before != nil {
		old = before.File
	}
	one := &staged{IDs: []int64{id}, File: a.number, Name: f.Path, Size: a.size, ModTime: a.ModTime.UnixNano(), SHA256: a.sum.Sum(nil)}
	s.add(one)
	line, err := json.Marshal(s.named[f.Path])
	if err == nil {
		_, err = s.index.Write(append(line, '\n'))
	}
	if err == nil && old != 0 {
		err = os.Remove(s.path(old))
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return stagingError{err}
	}
	return nil
}

// Volume implements checking.Taker.
func (s *staging) Volume() pack.Volume { return s }

// Stat returns the file that arrives.
func (s *staging) Stat(name string) (tape.File, error) {
	if s.now == nil || s.now.Path != name {
		return tape.File{}, fmt.Errorf("%s: %w", name, os.ErrNotExist)
	}
	return tape.File{Path: name, Size: s.now.size}, nil
}

// Open reads the file that arrives.
func (s *staging) Open(_ context.Context, name string, offset, length int64) (io.ReadCloser, error) {
	if _, err := s.Stat(name); err != nil {
		return nil, err
	}
	if length == tape.ToEnd {
		length = s.now.size - offset
	}
	return io.NopCloser(io.NewSectionReader(s.now.to, offset, length)), nil
}

// stagingError is one of the staging folder. The tapes are fine.
type stagingError struct{ error }

func (e stagingError) Unwrap() error { return e.error }

// hash returns the hash of a file as the catalog has it.
func (f *staged) hash() (h catalog.SHA256) {
	copy(h[:], f.SHA256)
	return h
}

// leftovers returns the numbers of the jobs that have a folder.
func (k *Kind) leftovers() (jobs []int64) {
	entries, err := os.ReadDir(k.StagingDir)
	if err != nil {
		return nil // there is none, and whoever needs it says so
	}
	for _, e := range entries {
		number, ok := strings.CutPrefix(e.Name(), folderPrefix)
		if id, err := strconv.ParseInt(number, 10, 64); ok && err == nil && e.IsDir() {
			jobs = append(jobs, id)
		}
	}
	return jobs
}
