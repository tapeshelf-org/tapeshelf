package ltfs

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"path"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// unfinished is the name of the file that is being written. It gets its own name when it
// is complete. So an LTFS that writes the index by itself, because tapeshelf was killed
// or is too slow to stop, never leaves a part of a file under a name that counts.
// The next ReadWrite mount removes it. docs/tape-format.md tells about it.
const unfinished = "_tapeshelf/unfinished"

// mountedVolume is a mounted tape. It implements tape.Volume.
//
// It keeps the list of files in memory, so List and Stat never ask LTFS, which would let
// them wait while it writes an index.
//
// Every call that LTFS has to answer runs on a goroutine, one after the other: see do.
type mountedVolume struct {
	d    *Drive
	id   identity
	info tape.VolumeInfo
	mode tape.MountMode

	// These belong to the goroutine that runs in do.
	s       session
	t       tree // nil while there is no mount
	folders map[string]bool
	parents []string // the folders that were made for the file that is being written

	// pages are the log pages of the drive, or nil before askDrive needs them. They belong to the
	// goroutine of look.
	pages []byte

	mu      sync.Mutex
	busy    bool          // a file is open, or a method runs
	done    chan struct{} // of the last call in do
	files   map[string]*entry
	inside  map[string]int  // the number of files in and below each folder
	foreign map[string]bool // what is neither a file nor a folder, such as a link
	next    uint64          // the number of the next file
	changed bool            // since the last sync
	full    bool            // LTFS takes no more data
	frozen  error           // why nothing can be changed any more, although all is well
	failed  error           // the final error
	unread  error           // failed, if reading fails too
	label   *string
	usage   tape.Usage
	asking  chan struct{} // closed when the question for the free space is answered
	looking chan struct{} // closed when the question of askDrive is answered
	looked  time.Time     // when askDrive has asked, or the Drive before the mount
	silent  bool          // the drive does not answer askDrive
	leaving bool          // endSession runs, or has run, so nothing is asked any more
	ended   bool
}

var _ tape.Volume = (*mountedVolume)(nil)

// entry is a file. LTFS counts the files of a volume, so a higher number is a newer one.
type entry struct {
	tape.File
	number uint64
	synced bool
}

// newVolume takes over a mount. When it fails, it has ended the mount.
func newVolume(ctx context.Context, d *Drive, s session, id *identity, mode tape.MountMode) (*mountedVolume, error) {
	done := make(chan struct{})
	close(done)
	v := &mountedVolume{d: d, s: s, id: *id, info: id.Volume, mode: mode, done: done, looked: time.Now(), folders: map[string]bool{},
		files: map[string]*entry{}, inside: map[string]int{}, foreign: map[string]bool{}}
	err := v.do(ctx, func() error {
		mounted, err := s.Volume(ctx)
		if err != nil {
			return err
		}
		if mounted.UUID != id.Volume.UUID {
			return fmt.Errorf("LTFS has mounted the volume %s, not %s: %w", mounted.UUID, id.Volume.UUID, tape.ErrWrongTape)
		}
		if v.usage, err = s.Usage(ctx); err != nil {
			return err
		}
		if v.t, err = s.files(); err != nil {
			return err
		}
		return v.readFiles(ctx)
	})
	if err != nil {
		if endErr := v.finish(); endErr != nil {
			d.log.Warn("end the mount that cannot be used", "err", endErr)
		}
		return nil, fmt.Errorf("take over the mounted tape: %w", err)
	}
	return v, nil
}

// readFiles lists the volume.
func (v *mountedVolume) readFiles(ctx context.Context) error {
	leftover := false
	err := v.t.walk(ctx, func(name string, info fs.FileInfo) error {
		switch {
		case info.IsDir():
			v.folders[name] = true
			return nil
		case name == unfinished:
			leftover = true
			return nil
		case !info.Mode().IsRegular():
			v.d.log.Warn("ignoring something on the tape that is no file", "path", name, "mode", info.Mode())
			v.foreign[name] = true
			return nil
		}
		e := &entry{File: tape.File{Path: name, Size: info.Size(), ModTime: info.ModTime()}, number: fileNumber(info), synced: true}
		if e.Size > 0 {
			var err error
			if e.Position, err = v.t.position(name); err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
		}
		v.next = max(v.next, e.number+1)
		v.add(e)
		return nil
	})
	if err != nil || !leftover || v.mode == tape.ReadOnly {
		return err
	}
	v.d.log.Warn("removing a file that was not written to its end", "volume", v.info.Name)
	err = v.t.remove(unfinished)
	if errors.Is(err, syscall.ENOSPC) {
		v.full = true // not even that, so nothing new can have the name either
		return nil
	}
	v.changed = true
	return err
}

func (v *mountedVolume) Info() tape.VolumeInfo { return v.info }

// add and drop need mu, except while newVolume runs.
func (v *mountedVolume) add(e *entry) {
	v.files[e.Path] = e
	for folder := path.Dir(e.Path); folder != "."; folder = path.Dir(folder) {
		v.inside[folder]++
	}
}

func (v *mountedVolume) drop(e *entry) {
	delete(v.files, e.Path)
	for folder := path.Dir(e.Path); folder != "."; folder = path.Dir(folder) {
		if v.inside[folder]--; v.inside[folder] == 0 {
			delete(v.inside, folder)
		}
	}
}

// unused returns fs.ErrExist when a new file cannot have this path.
func (v *mountedVolume) unused(name string) error {
	used := v.files[name] != nil || v.inside[name] > 0 || v.foreign[name] || name == path.Dir(unfinished)
	for folder := path.Dir(name); folder != "."; folder = path.Dir(folder) {
		used = used || v.files[folder] != nil || v.foreign[folder]
	}
	for other := range v.foreign {
		used = used || strings.HasPrefix(other, name+"/")
	}
	if used {
		return fmt.Errorf("%s: %w", name, fs.ErrExist)
	}
	return nil
}

// begin reserves the volume. The caller must give it back with end, or let a writer or
// a reader do that.
func (v *mountedVolume) begin(changes bool) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := v.usable(); err != nil {
		return err
	}
	if v.busy {
		return tape.ErrBusy
	}
	if changes {
		if v.mode == tape.ReadOnly {
			return tape.ErrReadOnly
		}
		if err := cmp.Or(v.failed, v.frozen); err != nil {
			return err
		}
	}
	v.busy = true
	return nil
}

// usable returns why not even reading works. It needs mu.
func (v *mountedVolume) usable() error {
	if v.ended {
		return tape.ErrUnmounted
	}
	return v.unread
}

func (v *mountedVolume) end() {
	v.mu.Lock()
	v.busy = false
	v.mu.Unlock()
}

// failure returns why nothing can be written any more, or nil.
func (v *mountedVolume) failure() error {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.failed
}

// lost returns why not even reading works any more, or nil.
func (v *mountedVolume) lost() error {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.unread
}

// do makes calls that LTFS has to answer. They cannot be interrupted: when ctx ends
// first, do returns, the calls go on, and the next do waits for them. So what f uses
// must not be used by anybody else after an error of ctx.
//
// When LTFS does not answer within callLimit, the volume is lost, and LTFS is killed, so
// that the calls end at last. After such a loss f is not called any more.
func (v *mountedVolume) do(ctx context.Context, f func() error) error {
	return v.within(ctx, callLimit, f)
}

// within is do with another limit.
func (v *mountedVolume) within(ctx context.Context, most time.Duration, f func() error) error {
	done := v.start(f)
	limit := time.NewTimer(most)
	defer limit.Stop()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-limit.C:
		err := fmt.Errorf("LTFS did not answer for %v: %w", most, tape.ErrDriveGone)
		v.fail(err)
		v.mu.Lock()
		s := v.s
		v.mu.Unlock()
		s.kill()
		return err
	}
}

// change is do for calls that change the tape. They must not follow a failure, which can
// also come from a call that nobody waited for.
func (v *mountedVolume) change(ctx context.Context, f func() error) error {
	return v.do(ctx, v.unlessFailed(f))
}

func (v *mountedVolume) unlessFailed(f func() error) func() error {
	return func() error {
		if err := v.failure(); err != nil {
			return err
		}
		return f()
	}
}

// later does the same without waiting.
func (v *mountedVolume) later(f func() error) { v.start(f) }

func (v *mountedVolume) start(f func() error) <-chan error {
	result, done := make(chan error, 1), make(chan struct{})
	v.mu.Lock()
	before := v.done
	v.done = done
	v.mu.Unlock()
	go func() {
		defer close(done)
		<-before
		err := v.lost()
		if err == nil {
			mark := v.s.mark()
			if err = f(); err != nil {
				err = v.explain(mark, err)
			}
		}
		result <- err
	}()
	return result
}

// explain turns the error of a system call into one of package tape.
func (v *mountedVolume) explain(mark int, err error) error {
	err = v.s.callFailed(mark, err)
	if errors.Is(err, ErrExited) || errors.Is(err, tape.ErrUnmounted) {
		err = v.programEnded(err)
	}
	if errors.Is(err, tape.ErrDriveGone) || errors.Is(err, tape.ErrNoTape) {
		v.fail(err)
	}
	return err
}

// programEnded is the function of that name, except that LTFS did not end by itself if it was killed
// here, because it did not answer. That was a tape.ErrDriveGone.
func (v *mountedVolume) programEnded(err error) error {
	if before := v.failure(); errors.Is(before, tape.ErrDriveGone) && !errors.Is(before, tape.ErrProgramEnded) {
		return fmt.Errorf("%w: %w", tape.ErrDriveGone, err)
	}
	return programEnded(err)
}

// fail makes an error final. The first one counts.
func (v *mountedVolume) fail(err error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.failed == nil {
		v.d.log.Error("the mounted volume is lost", "volume", v.info.Name, "err", err)
	}
	v.failed = cmp.Or(v.failed, err)
	// After a write error LTFS can still read what is on the tape.
	if !errors.Is(err, tape.ErrMedia) {
		v.unread = cmp.Or(v.unread, err)
	}
}

// changeFailed is for the error of a method that changes the tape. One of the tape is
// final then, and after the end of the space nothing more fits.
func (v *mountedVolume) changeFailed(err error) error {
	switch {
	case errors.Is(err, tape.ErrMedia):
		v.fail(err)
	case errors.Is(err, tape.ErrNoSpace):
		v.mu.Lock()
		v.full = true
		v.mu.Unlock()
	}
	return err
}

// Usage implements tape.Volume. LTFS asks the drive for it, and does not answer while it
// writes an index. The last answer is returned then, and also while the tape is being unmounted: a
// question would find no mount any more, as after a loss, long before LTFS has written its last index.
func (v *mountedVolume) Usage() (tape.Usage, error) {
	v.mu.Lock()
	if err := v.usable(); err != nil {
		v.mu.Unlock()
		return tape.Usage{}, err
	}
	asking := v.asking
	if asking == nil && !v.leaving {
		asking = make(chan struct{})
		v.asking = asking
		go v.askUsage(v.s)
	}
	v.mu.Unlock()

	if asking != nil {
		select {
		case <-asking:
		case <-time.After(usageWait):
		}
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := v.usable(); err != nil {
		return tape.Usage{}, err
	}
	u := v.usage
	if v.full {
		u.Free = 0
	}
	return u, nil
}

func (v *mountedVolume) askUsage(s session) {
	mark := s.mark()
	u, err := s.Usage(context.Background())
	if err != nil {
		v.explain(mark, err)
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if err == nil {
		v.usage = u
	}
	close(v.asking)
	v.asking = nil
}

// List implements tape.Volume.
func (v *mountedVolume) List(ctx context.Context) ([]tape.File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := v.usable(); err != nil {
		return nil, err
	}
	// By number first. Then each file without a place on the tape goes before the next
	// one that has a place.
	type placed struct {
		*entry
		at tape.Position
	}
	list := make([]placed, 0, len(v.files))
	for _, e := range v.files {
		list = append(list, placed{e, e.Position})
	}
	slices.SortFunc(list, func(a, b placed) int {
		return cmp.Or(cmp.Compare(a.number, b.number), strings.Compare(a.Path, b.Path))
	})
	at := tape.Position{Partition: "~", Block: math.MaxInt64}
	for i := len(list) - 1; i >= 0; i-- {
		if list[i].at == (tape.Position{}) {
			list[i].at = at
		}
		at = list[i].at
	}
	slices.SortStableFunc(list, func(a, b placed) int {
		return cmp.Or(strings.Compare(a.at.Partition, b.at.Partition), cmp.Compare(a.at.Block, b.at.Block))
	})
	files := make([]tape.File, len(list))
	for i, e := range list {
		files[i] = e.File
	}
	return files, nil
}

// Stat implements tape.Volume.
func (v *mountedVolume) Stat(name string) (tape.File, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := v.usable(); err != nil {
		return tape.File{}, err
	}
	e, err := v.find(name)
	if err != nil {
		return tape.File{}, err
	}
	return e.File, nil
}

// find needs mu.
func (v *mountedVolume) find(name string) (*entry, error) {
	if e := v.files[name]; e != nil {
		return e, nil
	}
	return nil, fmt.Errorf("%s: %w", name, fs.ErrNotExist)
}

// Create implements tape.Volume.
func (v *mountedVolume) Create(ctx context.Context, name string, modTime time.Time) (tape.FileWriter, error) {
	if err := validate(name); err != nil {
		return nil, err
	}
	if err := v.begin(true); err != nil {
		return nil, err
	}
	v.mu.Lock()
	err := v.unused(name)
	if err == nil && v.full {
		err = tape.ErrNoSpace
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		v.busy = false
		v.mu.Unlock()
		return nil, err
	}
	v.changed = true // also without the file, LTFS may have an index to write
	v.mu.Unlock()
	if modTime.IsZero() {
		modTime = time.Now()
	}

	w := &writer{v: v, ctx: ctx, path: name, modTime: modTime.Round(0)}
	err = v.change(ctx, func() (err error) {
		v.parents = nil
		for _, name := range []string{unfinished, name} {
			if err := v.makeFolders(name); err != nil {
				return err
			}
		}
		w.f, err = v.t.create(unfinished)
		return err
	})
	if err != nil {
		w.err = v.changeFailed(err)
		w.finish()
		return nil, w.err
	}
	return w, nil
}

func validate(name string) error {
	if name == unfinished {
		return fmt.Errorf("%w %q: the name is for files that are being written", tape.ErrInvalidPath, name)
	}
	return tape.ValidatePath(name)
}

// The methods from here to dropParents run in do.

// makeFolders makes the folders above a file.
func (v *mountedVolume) makeFolders(name string) error {
	for i, c := range name {
		folder := name[:i]
		if c != '/' || v.folders[folder] {
			continue
		}
		if err := v.t.mkdir(folder); err != nil {
			return err
		}
		v.folders[folder] = true
		v.parents = append(v.parents, folder)
	}
	return nil
}

// clearFolder removes the empty folders at a path that a file is to have.
func (v *mountedVolume) clearFolder(name string) error {
	var below []string
	for folder := range v.folders {
		if folder == name || strings.HasPrefix(folder, name+"/") {
			below = append(below, folder)
		}
	}
	slices.Sort(below)
	for _, folder := range slices.Backward(below) {
		if err := v.t.remove(folder); err != nil {
			return err
		}
		delete(v.folders, folder)
	}
	return nil
}

// dropFolders removes the folders above a file that is gone, as far as they are empty.
// One that stays does no harm, because clearFolder would remove it.
func (v *mountedVolume) dropFolders(name string) {
	for folder := path.Dir(name); folder != "."; folder = path.Dir(folder) {
		v.mu.Lock()
		used := v.inside[folder] > 0
		v.mu.Unlock()
		if used || folder == path.Dir(unfinished) || v.t.remove(folder) != nil {
			return
		}
		delete(v.folders, folder)
	}
}

// Open implements tape.Volume.
func (v *mountedVolume) Open(ctx context.Context, name string, offset, length int64) (io.ReadCloser, error) {
	if err := v.begin(false); err != nil {
		return nil, err
	}
	v.mu.Lock()
	e, err := v.find(name)
	switch {
	case err != nil:
	case v.failed != nil && !e.synced:
		err = v.failed
	default:
		if length == tape.ToEnd {
			length = e.Size - offset
		}
		if offset < 0 || length < 0 || offset > e.Size || length > e.Size-offset {
			err = fmt.Errorf("%s: bytes %d+%d are outside the file of %d bytes", name, offset, length, e.Size)
		}
	}
	v.mu.Unlock()
	r := &reader{v: v, ctx: ctx, path: name, offset: offset, left: length}
	if err = cmp.Or(err, ctx.Err()); err == nil {
		err = v.do(ctx, func() (err error) {
			r.f, err = v.t.open(name)
			return err
		})
	}
	if err != nil {
		r.Close()
		return nil, err
	}
	return r, nil
}

// Remove implements tape.Volume.
func (v *mountedVolume) Remove(name string) error {
	if err := v.begin(true); err != nil {
		return err
	}
	defer v.end()
	v.mu.Lock()
	e, err := v.find(name)
	v.mu.Unlock()
	if err != nil {
		return err
	}
	err = v.change(context.Background(), func() error { return v.t.remove(name) })
	if err != nil {
		return v.changeFailed(fmt.Errorf("remove %s: %w", name, err))
	}
	v.mu.Lock()
	v.drop(e)
	v.changed = true
	v.mu.Unlock()
	v.later(func() error { v.dropFolders(name); return nil })
	return nil
}

// Rename implements tape.Volume.
func (v *mountedVolume) Rename(from, to string) error {
	if err := validate(to); err != nil {
		return err
	}
	if err := v.begin(true); err != nil {
		return err
	}
	defer v.end()
	v.mu.Lock()
	e, err := v.find(from)
	replaced := v.files[to]
	if err == nil && replaced == nil {
		err = v.unused(to)
	}
	v.mu.Unlock()
	if err != nil || from == to {
		return err
	}
	if err := v.change(context.Background(), func() error { return v.move(from, to) }); err != nil {
		return v.changeFailed(fmt.Errorf("rename %s: %w", from, err))
	}
	v.mu.Lock()
	if replaced != nil {
		v.drop(replaced)
	}
	v.drop(e)
	renamed := *e
	renamed.Path = to
	v.add(&renamed)
	v.changed = true
	v.mu.Unlock()
	v.later(func() error { v.dropFolders(from); return nil })
	return nil
}

// move runs in do.
func (v *mountedVolume) move(from, to string) error {
	if err := v.makeFolders(to); err != nil {
		return err
	}
	if err := v.clearFolder(to); err != nil {
		return err
	}
	return v.t.rename(from, to)
}

// Sync implements tape.Volume.
func (v *mountedVolume) Sync() error {
	// A volume that cannot change has nothing to sync.
	if err := v.begin(v.mode == tape.ReadWrite); err == errFrozen {
		return nil
	} else if err != nil {
		return err
	}
	defer v.end()
	v.mu.Lock()
	changed := v.changed
	v.mu.Unlock()
	if !changed {
		return nil
	}
	noRoom := false // for an index next to the data
	err := v.change(context.Background(), func() error {
		_, err := v.s.Sync(context.Background())
		if noRoom = errors.Is(err, tape.ErrNoSpace); noRoom {
			return nil
		}
		return err
	})
	if err == nil && noRoom {
		// syncByRemount keeps to unmountLimit by itself, and may need callLimit after that to end LTFS.
		err = v.within(context.Background(), unmountLimit+callLimit, v.unlessFailed(v.syncByRemount))
	}
	var positions map[*entry]tape.Position
	if err == nil {
		err = v.change(context.Background(), func() (err error) {
			positions, err = v.newPositions()
			return err
		})
	}
	if err != nil {
		// Whatever it was: nobody knows what is on the tape now.
		v.fail(asFinal(err))
		return v.failure()
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	for e, at := range positions {
		e.Position = at
	}
	for _, e := range v.files {
		e.synced = true
	}
	v.changed = false
	return nil
}

// errFrozen is the error of every change after syncByRemount. Nothing is lost.
var errFrozen = fmt.Errorf("the tape is full and can only be read now: %w", tape.ErrNoSpace)

// asFinal makes any error one of the three that are final for a volume.
func asFinal(err error) error {
	if errors.Is(err, tape.ErrDriveGone) || errors.Is(err, tape.ErrNoTape) || errors.Is(err, tape.ErrMedia) {
		return err
	}
	return fmt.Errorf("%w: %w", tape.ErrMedia, err)
}

// newPositions asks where the files are that were written since the last sync.
func (v *mountedVolume) newPositions() (map[*entry]tape.Position, error) {
	v.mu.Lock()
	var written []*entry
	for _, e := range v.files {
		if !e.synced && e.Size > 0 {
			written = append(written, e)
		}
	}
	v.mu.Unlock()
	positions := make(map[*entry]tape.Position, len(written))
	for _, e := range written {
		at, err := v.t.position(e.Path)
		if err != nil {
			return nil, fmt.Errorf("where is %s: %w", e.Path, err)
		}
		if at == (tape.Position{}) { // it was written, so it must be somewhere
			return nil, fmt.Errorf("LTFS has nothing of %s on the tape", e.Path)
		}
		positions[e] = at
	}
	return positions, nil
}

// syncByRemount is for the last part of a tape, where LTFS writes no index any more next
// to the data. It writes one to the other partition when it unmounts the tape. The tape
// can only be read after that, as far as LTFS is concerned.
func (v *mountedVolume) syncByRemount() error {
	v.d.log.Info("the tape is full; unmounting it to write the index", "volume", v.info.Name)
	limited, cancel := context.WithTimeout(context.Background(), unmountLimit)
	defer cancel()
	if err := v.endSession(limited); err != nil {
		return err
	}
	opts := MountOptions{Dir: v.d.mountpoint, Sync: syncMode}
	mount := func() (s session, err error) {
		err = v.d.whenFree(limited, func() error {
			s, err = v.d.programs.mount(limited, opts)
			return err
		})
		return s, err
	}
	s, err := mount()
	if errors.Is(err, tape.ErrNoSpace) {
		v.mu.Lock()
		v.frozen = errFrozen
		v.mu.Unlock()
		opts.ReadOnly = true
		s, err = mount()
	}
	if err != nil {
		// The index is on the tape, but nobody can go on from here.
		return fmt.Errorf("mount the full tape again: %w: %w", tape.ErrDriveGone, err)
	}
	v.mu.Lock()
	v.s, v.leaving = s, false
	v.mu.Unlock()
	v.t, err = s.files()
	return err
}

// SetLabel implements tape.Volume. The chip can be written only when LTFS has left the
// drive, so Unmount does that. A tape that is too full for another change of the index still
// takes it, because the chip is no part of the tape.
func (v *mountedVolume) SetLabel(text string) error {
	switch err := v.begin(true); {
	case err == nil:
		defer v.end()
	case err != errFrozen:
		return err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.label = new(text)
	return nil
}

// Unmount implements tape.Volume.
func (v *mountedVolume) Unmount() error {
	v.mu.Lock()
	if v.ended {
		v.mu.Unlock()
		return nil
	}
	if v.busy {
		v.mu.Unlock()
		return tape.ErrBusy
	}
	v.busy = true
	v.mu.Unlock()

	v.d.log.Info("unmounting the tape", "volume", v.info.Name)
	err := v.finish()
	clean := err == nil
	v.mu.Lock()
	failed, changed, label := v.failed, v.changed, v.label
	v.mu.Unlock()
	if failed != nil && changed {
		err = failed
	} else if err != nil && v.mode == tape.ReadOnly {
		// Nothing can be lost, but the drive may be.
		v.d.log.Warn("LTFS did not end properly", "volume", v.info.Name, "err", err)
		if !errors.Is(err, tape.ErrDriveGone) {
			err = nil
		}
	}
	var id *identity
	if clean {
		id = new(v.id)
		id.Unmounted = true
	}
	err = errors.Join(err, v.d.unmounted(id, v.mode, label))

	v.mu.Lock()
	defer v.mu.Unlock()
	v.ended = true
	return err
}

// finish waits for calls that nobody waits for any more, and unmounts the tape.
func (v *mountedVolume) finish() error {
	limited, cancel := context.WithTimeout(context.Background(), unmountLimit)
	defer cancel()
	v.mu.Lock()
	before, s := v.done, v.s
	v.mu.Unlock()
	select {
	case <-before:
	case <-limited.Done():
		s.kill()
		<-before
	}
	return v.endSession(limited)
}

// endSession unmounts the tape. LTFS has ended after it, whatever it returns. It runs in
// do, or after the last call there.
func (v *mountedVolume) endSession(ctx context.Context) error {
	// Usage and askDrive do not run in do. An open question would keep the tape mounted, or take the
	// unmount for a loss. So what a question finds before this is a real one.
	v.mu.Lock()
	v.leaving = true
	questions := []chan struct{}{v.asking, v.looking}
	v.mu.Unlock()
	for _, answered := range questions {
		if answered != nil {
			select {
			case <-answered:
			case <-ctx.Done():
			}
		}
	}
	if v.t != nil {
		// An open folder would keep the tape mounted.
		if err := v.t.close(); err != nil {
			v.d.log.Warn("close the root folder of the tape", "err", err)
		}
		v.t = nil
	}
	ended := func() bool {
		select {
		case <-v.s.Done():
			return true
		default:
			return false
		}
	}
	err := v.s.Unmount(ctx)
	if !ended() && ctx.Err() == nil {
		// Such as tape.ErrBusy, when somebody looks at the files in a shell.
		v.d.log.Warn("the tape cannot be unmounted; ending LTFS instead", "volume", v.info.Name, "err", err)
		err = v.s.Stop(ctx)
	}
	if !ended() {
		err = fmt.Errorf("LTFS did not unmount the tape: %w: %w", tape.ErrDriveGone, err)
		v.s.kill()
		last, cancel := context.WithTimeout(context.Background(), callLimit)
		defer cancel()
		v.s.Stop(last) // frees the mountpoint
	}
	// Somebody else can have unmounted the tape first; see explain. To a job, tape.ErrUnmounted would
	// be a mistake of its own.
	if errors.Is(err, ErrExited) || errors.Is(err, tape.ErrUnmounted) {
		err = v.programEnded(err)
	}
	return err
}

// writer is a file that is being written.
type writer struct {
	v       *mountedVolume
	ctx     context.Context
	path    string
	modTime time.Time
	f       file
	size    int64
	buffer  []byte
	done    bool
	err     error // the first error; it stays
}

func (w *writer) Write(p []byte) (int, error) {
	if w.done {
		return 0, cmp.Or(w.err, fs.ErrClosed)
	}
	written := 0
	for len(p) > 0 {
		// LTFS may still read the buffer after ctx has ended, and p belongs to the
		// caller then.
		w.buffer = append(w.buffer[:0], p[:min(len(p), transfer)]...)
		n := 0
		err := w.ctx.Err()
		if err == nil {
			count := 0
			err = w.v.change(w.ctx, func() (err error) {
				count, err = w.f.Write(w.buffer)
				return err
			})
			if err == nil {
				n = count
			}
		}
		written += n
		w.size += int64(n)
		p = p[n:]
		if err != nil {
			w.err = w.v.changeFailed(err)
			w.finish()
			return written, w.err
		}
	}
	return written, nil
}

// Close gives the file its name. That is not interrupted, because nobody would know then
// which one the file has.
func (w *writer) Close() error {
	if w.done {
		return w.err
	}
	v := w.v
	w.err = w.ctx.Err()
	if w.err == nil {
		w.err = v.changeFailed(v.change(context.Background(), func() error {
			err := w.f.Close()
			w.f = nil
			if err != nil {
				return err // LTFS reports here that the last blocks did not fit
			}
			if err := v.t.setTime(unfinished, w.modTime); err != nil {
				return err
			}
			return v.move(unfinished, w.path)
		}))
	}
	if w.err == nil {
		v.mu.Lock()
		v.add(&entry{File: tape.File{Path: w.path, Size: w.size, ModTime: w.modTime}, number: v.next})
		v.next++
		v.mu.Unlock()
	}
	w.finish()
	return w.err
}

func (w *writer) Abort() {
	if !w.done {
		w.err = errors.New("the file was aborted")
		w.finish()
	}
}

// finish gives the volume back. After an error it drops the file, without waiting for
// that: the next call for the tape does.
func (w *writer) finish() {
	w.done = true
	v := w.v
	if w.err != nil {
		v.later(func() error {
			mark := v.s.mark()
			err := w.drop()
			if err == nil {
				return nil
			}
			// On a tape that is full to the last block, LTFS removes nothing. The rest of
			// the file stays under the name that does not count.
			if err = v.explain(mark, err); !errors.Is(err, tape.ErrNoSpace) {
				v.fail(fmt.Errorf("drop an incomplete file: %w", asFinal(err)))
			}
			return nil
		})
	}
	v.end()
}

// drop runs in do.
func (w *writer) drop() error {
	if w.f != nil {
		w.f.Close() // it may repeat the error of the file
	}
	err := w.v.t.remove(unfinished)
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	for _, folder := range slices.Backward(w.v.parents) {
		if folder != path.Dir(unfinished) && w.v.t.remove(folder) == nil {
			delete(w.v.folders, folder)
		}
	}
	return err
}

// reader reads a range of a file.
type reader struct {
	v      *mountedVolume
	ctx    context.Context
	path   string
	f      file
	offset int64 // of the next byte to ask LTFS for
	left   int64
	buffer []byte
	rest   []byte // the part of buffer that nobody has read yet
	closed bool
}

func (r *reader) Read(p []byte) (int, error) {
	if r.closed {
		return 0, fs.ErrClosed
	}
	r.v.mu.Lock()
	err := r.v.usable()
	r.v.mu.Unlock()
	if err = cmp.Or(err, r.ctx.Err()); err != nil {
		return 0, err
	}
	if len(p) == 0 {
		return 0, nil
	}
	if len(r.rest) == 0 {
		if r.left == 0 {
			return 0, io.EOF
		}
		if err := r.fill(); err != nil {
			return 0, err
		}
	}
	n := copy(p, r.rest)
	r.rest = r.rest[n:]
	return n, nil
}

// fill reads ahead, into a buffer that belongs to the reader: see writer.Write.
func (r *reader) fill() error {
	size := min(r.left, transfer)
	if int64(cap(r.buffer)) < size {
		r.buffer = make([]byte, size)
	}
	buffer := r.buffer[:size]
	err := r.v.do(r.ctx, func() error {
		if n, err := r.f.ReadAt(buffer, r.offset); n < len(buffer) {
			return cmp.Or(notEOF(err), io.ErrUnexpectedEOF)
		}
		return nil
	})
	if errors.Is(err, io.ErrUnexpectedEOF) {
		err = fmt.Errorf("the file on the tape is too short: %w", tape.ErrMedia)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", r.path, err)
	}
	r.rest = buffer
	r.offset += size
	r.left -= size
	return nil
}

func notEOF(err error) error {
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

func (r *reader) Close() error {
	if r.closed {
		return nil
	}
	r.closed = true
	r.v.later(func() error {
		if r.f != nil {
			r.f.Close()
		}
		return nil
	})
	r.v.end()
	return nil
}
