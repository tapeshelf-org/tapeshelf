package relay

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
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/ontape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/pack"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/pipeline"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// This file is about the folder in which the files wait for the new tape. Each job has one of its
// own in the staging folder:
//
//	tapeshelf-copy-57/index    one line for each file that is there as a whole
//	tapeshelf-copy-57/1        the files as they go on the tape, by the numbers in the index
//	tapeshelf-rebuild-58/members-912/1536   files that the job is going to put into a new pack
//
// The names on the tape are only in the index, because they can be longer than what the file
// system takes. The index is on the disk before the checkpoint of the job says that a file was
// read. The files themselves may not be after a power cut, so whoever needs one compares its size
// first, and its hash when it goes on the tape.

// Folder returns where a job keeps its files.
func (b *Base) Folder(job int64) string {
	return filepath.Join(b.StagingDir, b.prefix+strconv.FormatInt(job, 10))
}

// File is a file that waits in the folder. On a tape, it is a file, a part of one or a pack.
type File struct {
	// IDs are the numbers in the catalog of what is on the old tape and the same, as
	// catalog.Recorded has them. The catalog can have several for one file on a tape.
	IDs     []int64 `json:"ids"`
	File    int64   `json:"file"` // its name in the folder
	Name    string  `json:"name"` // on the tape
	Size    int64   `json:"size"`
	ModTime int64   `json:"mtime"` // Unix nanoseconds
	SHA256  []byte  `json:"sha256"`
	// Pack is set for a pack that the job has made, of files that were in the one with the number
	// in IDs. The catalog gets it as a new one.
	Pack *catalog.Repacked `json:"pack,omitempty"`
}

// Folder is the folder of a job. It is a checking.Taker, except for Save.
type Folder struct {
	Files []*File // in the order in which they came
	Bytes int64   // of all of them
	// Idle means that nothing is kept any more, because there will be no new tape.
	Idle bool

	dir   string
	named map[string]*File // by their names on the tape
	byID  map[int64]*File  // by each of IDs
	last  int64            // the last number of a file
	index *os.File         // nil until something is added
	now   *arriving
}

// arriving is the file that the tape gives at this moment.
type arriving struct {
	tape.File
	number int64
	to     *os.File
	sum    hash.Hash
	size   int64
}

// OpenFolder reads the index of a folder, which may not be there. What a crash has left of the
// last line does not count.
func OpenFolder(dir string) (*Folder, error) {
	s := newFolder(dir)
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
		f := &File{}
		if json.Unmarshal(line, f) != nil {
			return s, nil
		}
		s.add(f)
	}
}

func newFolder(dir string) *Folder {
	return &Folder{dir: dir, named: map[string]*File{}, byID: map[int64]*File{}}
}

// Has says whether the folder has what is on the old tape under a number of the catalog.
func (s *Folder) Has(id int64) bool { return s.byID[id] != nil }

func (s *Folder) add(f *File) {
	s.last = max(s.last, f.File)
	before := s.named[f.Name]
	if before == nil {
		for _, id := range f.IDs {
			s.byID[id] = f
		}
		s.Files, s.named[f.Name] = append(s.Files, f), f
		s.Bytes += f.Size
		return
	}
	// It was read again: after an interruption, or for another entry of the catalog.
	for _, id := range before.IDs {
		if id != f.IDs[0] {
			f.IDs = append(f.IDs, id)
		}
	}
	s.Bytes += f.Size - before.Size
	*before = *f
	for _, id := range f.IDs {
		s.byID[id] = before
	}
}

// KeptFolder is a folder next to the files for what a job needs until its end.
const KeptFolder = "kept"

// Clear deletes everything but what is in KeptFolder.
func (s *Folder) Clear() error {
	err := s.Close()
	*s = *newFolder(s.dir)
	entries, listed := os.ReadDir(s.dir)
	if listed != nil && !errors.Is(listed, os.ErrNotExist) {
		return errors.Join(err, listed)
	}
	for _, e := range entries {
		if e.Name() != KeptFolder {
			err = errors.Join(err, os.RemoveAll(filepath.Join(s.dir, e.Name())))
		}
	}
	_ = os.Remove(s.dir) // it can have the other folder
	return err
}

// Close ends the writing. The folder can be used again.
func (s *Folder) Close() error {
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

func (s *Folder) path(number int64) string {
	return filepath.Join(s.dir, strconv.FormatInt(number, 10))
}

// Whole says whether a file is there, as far as its size tells. It also sets its time again if
// that was lost, because the new tape gets it.
func (s *Folder) Whole(f *File) bool {
	info, err := os.Stat(s.path(f.File))
	if err != nil || !info.Mode().IsRegular() || info.Size() != f.Size {
		return false
	}
	at := time.Unix(0, f.ModTime)
	return info.ModTime().Equal(at) || os.Chtimes(s.path(f.File), time.Time{}, at) == nil
}

// Flush brings the index to the disk. Call it before anything counts as read.
func (s *Folder) Flush() error {
	if s.index == nil {
		return nil
	}
	return s.index.Sync()
}

// To implements checking.Taker.
func (s *Folder) To(f tape.File) (io.Writer, error) {
	if s.Idle {
		return io.Discard, nil
	}
	if s.now == nil || s.now.Path != f.Path { // otherwise the same file comes again
		if err := s.drop(); err != nil {
			return nil, err
		}
		if s.index == nil {
			if err := s.create(); err != nil {
				return nil, FolderError{err}
			}
		}
		to, err := os.OpenFile(s.path(s.last+1), os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o600)
		if err != nil {
			return nil, FolderError{err}
		}
		s.last++
		s.now = &arriving{File: f, number: s.last, to: to}
	}
	if _, err := s.now.to.Seek(0, io.SeekStart); err != nil {
		return nil, FolderError{err}
	}
	if err := s.now.to.Truncate(0); err != nil {
		return nil, FolderError{err}
	}
	s.now.sum, s.now.size = sha256.New(), 0
	return s.now, nil
}

// create makes the folder and opens the index behind its last whole line.
func (s *Folder) create() error {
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
		return n, FolderError{err}
	}
	return n, nil
}

// drop deletes a file that did not arrive as a whole.
func (s *Folder) drop() error {
	if s.now == nil {
		return nil
	}
	a := s.now
	s.now = nil
	if err := errors.Join(a.to.Close(), os.Remove(s.path(a.number))); err != nil {
		return FolderError{err}
	}
	return nil
}

// Taken implements checking.Taker.
func (s *Folder) Taken(id int64, f tape.File, wrong error) error {
	if wrong != nil || s.Idle {
		return s.drop()
	}
	if s.now == nil || s.now.Path != f.Path {
		return fmt.Errorf("the content of %s has not arrived", f.Path)
	}
	return s.Keep(id, f.Path, nil)
}

// Arrived is the hash of what has arrived of the file that To has got last.
func (s *Folder) Arrived() (h catalog.SHA256) {
	if s.now != nil {
		s.now.sum.Sum(h[:0])
	}
	return h
}

// Keep takes what To has got last, under a name for the new tape. made is set for a pack which the
// job has made.
func (s *Folder) Keep(id int64, name string, made *catalog.Repacked) error {
	a := s.now
	if a == nil {
		return fmt.Errorf("nothing has arrived for %s", name)
	}
	s.now = nil
	// The new tape gets the same time as the old one, and not the one of now.
	err := errors.Join(a.to.Close(), os.Chtimes(s.path(a.number), time.Time{}, a.ModTime))
	if err != nil {
		return FolderError{err}
	}
	var old int64
	if before := s.named[name]; before != nil {
		old = before.File
	}
	one := &File{IDs: []int64{id}, File: a.number, Name: name, Size: a.size, ModTime: a.ModTime.UnixNano(), SHA256: a.sum.Sum(nil), Pack: made}
	s.add(one)
	line, err := json.Marshal(s.named[name])
	if err == nil {
		_, err = s.index.Write(append(line, '\n'))
	}
	if err == nil && old != 0 {
		err = os.Remove(s.path(old))
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return FolderError{err}
	}
	return nil
}

// Volume implements checking.Taker.
func (s *Folder) Volume() pack.Volume { return s }

// Stat returns the file that arrives.
func (s *Folder) Stat(name string) (tape.File, error) {
	if s.now == nil || s.now.Path != name {
		return tape.File{}, fmt.Errorf("%s: %w", name, os.ErrNotExist)
	}
	return tape.File{Path: name, Size: s.now.size}, nil
}

// Open reads the file that arrives.
func (s *Folder) Open(_ context.Context, name string, offset, length int64) (io.ReadCloser, error) {
	if _, err := s.Stat(name); err != nil {
		return nil, err
	}
	if length == tape.ToEnd {
		length = s.now.size - offset
	}
	return io.NopCloser(io.NewSectionReader(s.now.to, offset, length)), nil
}

// FolderError is one of the staging folder. The tapes are fine.
type FolderError struct{ Err error }

func (e FolderError) Error() string { return e.Err.Error() }

func (e FolderError) Unwrap() error { return e.Err }

// hash returns the hash of a file as the catalog has it.
func (f *File) hash() (h catalog.SHA256) {
	copy(h[:], f.SHA256)
	return h
}

// Leftovers returns the numbers of the jobs that have a folder.
func (b *Base) Leftovers() (jobs []int64) {
	entries, err := os.ReadDir(b.StagingDir)
	if err != nil {
		return nil // there is none, and whoever needs it says so
	}
	for _, e := range entries {
		number, ok := strings.CutPrefix(e.Name(), b.prefix)
		if id, err := strconv.ParseInt(number, 10, 64); ok && err == nil && e.IsDir() {
			jobs = append(jobs, id)
		}
	}
	return jobs
}

// Sweep deletes what jobs of a kind have left in the staging folder that nobody knows any more. The
// engine lets every job delete its own folder. But the catalog can be a copy from before it.
func (b *Base) Sweep(ctx context.Context, jobs *job.Engine, kind string) error {
	for _, id := range b.Leftovers() {
		j, err := jobs.Get(ctx, id)
		if f, ok := errors.AsType[*fault.Error](err); ok && f.Code == fault.NotFound {
			err = nil
		}
		if err != nil {
			return err
		}
		if j != nil && j.Kind == kind && !j.State.Finished() {
			continue
		}
		if err := os.RemoveAll(b.Folder(id)); err != nil {
			b.Log.WarnContext(ctx, "cannot delete what a job has left in the staging folder", "job", id, "err", err)
		}
	}
	return nil
}

// HasFiles says whether an unfinished job can have files in the staging folder. They are gone before
// the next job of these kinds begins, because only one of them works at a time.
//
// One that uses two drives has none there.
func HasFiles(j job.Job) bool {
	return j.StartedAt != nil && j.Pair == nil && slices.Contains(kinds, j.Kind)
}

// kinds are the names of those that have a Base.
var kinds = []string{"copy", "rebuild", "migrate"}

// Sync brings the files themselves to the disk, so that a power cut takes nothing away any more.
func (s *Folder) Sync() error {
	for _, f := range s.Files {
		to, err := os.Open(s.path(f.File))
		if err == nil {
			err = errors.Join(to.Sync(), to.Close())
		}
		if err != nil {
			return FolderError{err}
		}
	}
	return s.Flush()
}

// Names returns the names for more files, so that they go with those in the folder on one tape.
func (s *Folder) Names(ctx context.Context) (*ontape.Names, error) {
	return ontape.NamesAfter(ctx, onTape{s})
}

// onTape is the tape that gets what is in the folder.
type onTape struct{ *Folder }

func (t onTape) Stat(name string) (tape.File, error) {
	if f := t.named[name]; f != nil {
		return tape.File{Path: name, Size: f.Size}, nil
	}
	return tape.File{}, os.ErrNotExist
}

func (t onTape) List(context.Context) ([]tape.File, error) {
	all := make([]tape.File, len(t.Files))
	for i, f := range t.Files {
		all[i] = tape.File{Path: f.Name, Size: f.Size}
	}
	return all, nil
}

// nextName is the next name for a file on a tape that has files already.
func nextName(names *ontape.Names, name string) string {
	was := ontape.Original(name)
	if pack.IsName(path.Base(was)) {
		return names.Pack(strings.TrimPrefix(path.Dir(was), "."))
	}
	return names.File(was)
}

// rename gives every file the name on a tape that has files already. The folder has either the
// old names or the new ones, whatever happens. Two empty files can get the same name, and then they
// are one.
func (s *Folder) rename(name func(*File) string) error {
	var lines bytes.Buffer
	files := s.Files
	s.Files, s.named = nil, map[string]*File{}
	for _, f := range files {
		f.Name = name(f)
		if one := s.named[f.Name]; one != nil {
			for _, id := range f.IDs {
				s.byID[id] = one
			}
			continue
		}
		s.Files, s.named[f.Name] = append(s.Files, f), f
		line, err := json.Marshal(f)
		if err != nil {
			return err
		}
		lines.Write(append(line, '\n'))
	}
	if err := s.Close(); err != nil {
		return FolderError{err}
	}
	next, err := os.OpenFile(filepath.Join(s.dir, "index.new"), os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err == nil {
		_, err = next.Write(lines.Bytes())
		err = errors.Join(err, next.Sync(), next.Close())
	}
	if err == nil {
		err = os.Rename(next.Name(), filepath.Join(s.dir, "index"))
	}
	if err != nil {
		return FolderError{err}
	}
	return nil
}

// Take takes the content of one file from a source other than a tape that is read as a whole. id is as
// for Keep, at is its time, and want the hash that it must have; otherwise it is dropped, with a
// pipeline.ErrMismatch. name is asked for the name on the new tape when the content was right. from
// writes the content, and returns the time that the source has, for a file without one.
func (s *Folder) Take(id int64, at time.Time, want catalog.SHA256, name func() string, from Source) error {
	if err := s.drop(); err != nil {
		return err
	}
	to, err := s.To(tape.File{Path: strconv.FormatInt(id, 10), ModTime: at})
	if err != nil {
		return err
	}
	has, err := from(to)
	if err == nil && s.Arrived() != want {
		err = pipeline.ErrMismatch
	}
	if err != nil {
		return errors.Join(err, s.drop())
	}
	if at.IsZero() {
		s.now.ModTime = has
	}
	return s.Keep(id, name(), nil)
}

// Source writes the content of a file, and returns the time of its last change.
type Source func(io.Writer) (time.Time, error)

// TakeMember is Take for a file that waits for the others of its pack; see Member.
func (s *Folder) TakeMember(entry, offset int64, at time.Time, want catalog.SHA256, from Source) error {
	file := s.Member(entry, offset)
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return FolderError{err}
	}
	to, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return FolderError{err}
	}
	a := &arriving{to: to, sum: sha256.New()}
	has, err := from(a)
	if err == nil && catalog.SHA256(a.sum.Sum(nil)) != want {
		err = pipeline.ErrMismatch
	}
	if closed := to.Close(); closed != nil {
		err = errors.Join(err, FolderError{closed})
	}
	if err != nil {
		return errors.Join(err, os.Remove(file))
	}
	if at.IsZero() {
		at = has
	}
	if err := os.Chtimes(file, time.Time{}, at); err != nil {
		return FolderError{err}
	}
	return nil
}

// Member returns where a file waits that goes into a pack: the one with that offset in the old pack,
// and entry is the number of that pack in the catalog, as in File.IDs.
func (s *Folder) Member(entry, offset int64) string {
	return filepath.Join(s.members(entry), strconv.FormatInt(offset, 10))
}

func (s *Folder) members(entry int64) string {
	return filepath.Join(s.dir, "members-"+strconv.FormatInt(entry, 10))
}

// DropMembers deletes the files that wait for a pack.
func (s *Folder) DropMembers(entry int64) error {
	if err := os.RemoveAll(s.members(entry)); err != nil {
		return FolderError{err}
	}
	return nil
}
