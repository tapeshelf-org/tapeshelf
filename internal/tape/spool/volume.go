package spool

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"path"
	"slices"
	"sync"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/pipeline"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// volume is a mounted volume with a spool. What the caller does is in this file and, for the files
// that it writes, in fill.go. pour.go has the other side, which writes to the tape.
//
// The volume behind is used by one of them at a time: by the goroutine of pour as long as run is
// not nil, and otherwise by the method that has set busy.
type volume struct {
	d           *Drive
	behind      tape.Volume
	store       *store
	log         *slog.Logger
	speeds      speeds
	piece, part int64 // the sizes of both on the disk; see store
	blocks      int   // pieces in memory between the disk and the tape
	done        chan struct{}

	mu      sync.Mutex
	changed *sync.Cond // something below

	busy     bool // a file is open, or a method runs
	ended    bool // for the caller: after Unmount or Leave
	gone     bool // the volume behind is unmounted
	goneErr  error
	stopped  bool
	prepared bool // the folder belongs to this mount
	names    names
	o        tape.SpoolOptions

	// waiting are the files that are for the tape, in their order. The first one may be there in
	// part. All but the last one are complete, and so is that one unless it passes through. unread
	// is the first of them that was not read from the disk to its end.
	waiting []*entry
	unread  int
	written []*entry // they are on the tape, and no index has them yet
	last    int64    // the number of the last file that was created
	closed  int64    // and of the last one that is complete
	spare   []byte   // memory for a piece

	room      int64 // how large the spool can become
	used      int64 // what it takes on the disk
	frees     int   // how often it has become less
	removing  int   // calls that make it less
	indexless int64 // what written takes of that
	kept      int   // files on the disk
	unwritten int64 // bytes that the caller has written and the tape has not got
	ready     int64 // those of them that are in complete files
	inHand    int64 // and those that are not on the disk yet

	run       *run // the goroutine of pour, or nil
	pouring   bool // it may take files from the spool
	flushing  bool // the caller waits until the spool is empty
	stopping  bool // nothing is written after the file that the tape gets now
	aborting  bool // not even that one
	restoring bool // Begin runs
	dirty     bool // the tape has changes that no index has

	// free is what the tape has said about its room, when given was 0. given is what it got since.
	free, given int64
	full        bool // no more files fit
	news        bool // files were dropped for that, and the caller does not know it yet
	ending      error
	failed      error // the final error. ending becomes it when the tape has an index

	marks      []mark // that are not safe
	mark, safe tape.Mark
	fresh      bool  // something has changed since the last mark
	void       bool  // files in front of a mark to come are lost
	marked     int64 // the number of the last file in front of a mark
	keeps      bool  // the spool still has files for Begin

	inTurns   bool // the disk does one thing at a time
	early     bool // the guess that the rest comes in time was used
	since     time.Time
	collected int64 // that came since then, while the tape waits
	got       int64 // of SpoolOptions.Total
	largest   int64
	source    int64 // bytes per second

	dryAt time.Time // since when the tape has waited for files, or zero
	stops int
	idle  time.Duration
}

var _ tape.Spooled = (*volume)(nil)

// entry is a file in the spool.
type entry struct {
	n       int64
	path    string
	modTime time.Time
	size    int64   // bytes of the file that are on the disk
	parts   []int64 // how much each part takes there
	removed int     // parts that are not there any more

	complete bool
	passes   bool // through
	dead     bool // nobody wants it any more
	gone     bool // it is not in waiting any more, and takes no room

	part int   // that is read next
	off  int64 // in it
	done int64 // bytes that the tape has got
}

// mark is a Mark that comes after the file with a number.
type mark struct {
	mark  tape.Mark
	after int64
}

func newVolume(d *Drive, behind tape.Volume, s speeds, room int64) *volume {
	v := &volume{
		d: d, behind: behind, speeds: s, room: room,
		store: &store{files: d.files, guard: &d.guard, log: d.o.Log},
		log:   d.o.Log.With("volume", behind.Info().Name),
		piece: d.piece, done: make(chan struct{}),
	}
	v.part = max(smallestPart*v.piece, d.o.Size/32)
	v.blocks = int(max(4, d.o.Memory/v.piece))
	v.inTurns = d.disks.Turns(theDisk, s.slowest)
	v.changed = sync.NewCond(&v.mu)
	return v
}

func (v *volume) Info() tape.VolumeInfo { return v.behind.Info() }

// begin reserves the volume for a method that uses the tape, or changes something. The caller must
// give it back with end.
func (v *volume) begin(changes bool) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := v.usable(); err != nil {
		return err
	}
	if v.busy {
		return tape.ErrBusy
	}
	if changes {
		if v.stopped {
			return tape.ErrReadOnly
		}
		if v.failed != nil {
			return v.failed
		}
	}
	v.busy = true
	return nil
}

func (v *volume) end() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.busy = false
	v.changed.Broadcast()
}

// usable returns why not even reading works. It needs mu.
func (v *volume) usable() error {
	switch {
	case v.ended:
		return tape.ErrUnmounted
	case v.ending != nil:
		return v.ending
	case v.failed != nil && !errors.Is(v.failed, tape.ErrMedia):
		return v.failed
	}
	return nil
}

func (v *volume) Usage() (tape.Usage, error) {
	v.mu.Lock()
	err := v.usable()
	v.mu.Unlock()
	if err != nil {
		return tape.Usage{}, err
	}
	u, err := v.behind.Usage()
	v.mu.Lock()
	defer v.mu.Unlock()
	if u.Free = max(0, u.Free-v.unwritten); v.full {
		u.Free = 0
	}
	return u, cmp.Or(v.usable(), err)
}

// List has what is on the tape, and then what waits. The tape can get a file between the two
// questions, so what waits is looked up first.
func (v *volume) List(ctx context.Context) ([]tape.File, error) {
	v.mu.Lock()
	err := v.usable()
	waiting := make(map[string]bool, len(v.waiting))
	later := make([]tape.File, 0, len(v.waiting))
	for _, e := range v.waiting {
		if e.complete && !e.dead {
			waiting[e.path] = true
			later = append(later, e.file())
		}
	}
	v.mu.Unlock()
	if err != nil {
		return nil, err
	}
	files, err := v.behind.List(ctx)
	if err != nil {
		return nil, err
	}
	if len(later) == 0 {
		return files, nil
	}
	for _, f := range files {
		delete(waiting, f.Path)
	}
	return append(files, slices.DeleteFunc(later, func(f tape.File) bool { return !waiting[f.Path] })...), nil
}

func (v *volume) Stat(name string) (tape.File, error) {
	v.mu.Lock()
	if err := v.usable(); err != nil {
		v.mu.Unlock()
		return tape.File{}, err
	}
	if e := v.names.files[name]; e != nil {
		defer v.mu.Unlock()
		return e.file(), nil
	}
	v.mu.Unlock()
	return v.behind.Stat(name)
}

func (e *entry) file() tape.File { return tape.File{Path: e.path, Size: e.size, ModTime: e.modTime} }

func (v *volume) Open(ctx context.Context, name string, offset, length int64) (io.ReadCloser, error) {
	if err := v.begin(false); err != nil {
		return nil, err
	}
	if err := v.flush(context.Background(), false); err != nil && !errors.Is(err, tape.ErrNoSpace) && !errors.Is(err, tape.ErrMedia) {
		v.end()
		return nil, err
	}
	r, err := v.behind.Open(ctx, name, offset, length)
	if err != nil {
		v.end()
		return nil, err
	}
	return &reader{r, sync.OnceFunc(v.end)}, nil
}

// reader gives the volume back when it is closed.
type reader struct {
	io.ReadCloser
	end func()
}

func (r *reader) Close() error {
	defer r.end()
	return r.ReadCloser.Close()
}

func (v *volume) Remove(name string) error {
	return v.change(func() error {
		if _, err := v.behind.Stat(name); err != nil {
			return err
		}
		v.store.note(line{Changed: true})
		if err := v.behind.Remove(name); err != nil {
			return err
		}
		v.mu.Lock()
		defer v.mu.Unlock()
		v.names.drop(name)
		return nil
	})
}

func (v *volume) Rename(from, to string) error {
	return v.change(func() error {
		if _, err := v.behind.Stat(from); err != nil {
			return cmp.Or(tape.ValidatePath(to), err)
		}
		v.store.note(line{Changed: true})
		if err := v.behind.Rename(from, to); err != nil || from == to {
			return err
		}
		v.mu.Lock()
		defer v.mu.Unlock()
		v.names.drop(from)
		v.names.drop(to)
		v.names.add(to, nil)
		return nil
	})
}

// change lets a method change the index, when everything that the caller has written is on the tape.
func (v *volume) change(f func() error) error {
	if err := v.begin(true); err != nil {
		return err
	}
	defer v.end()
	if err := v.prepare(); err != nil {
		return err
	}
	if err := v.flush(context.Background(), false); err != nil {
		return err
	}
	if err := f(); err != nil {
		v.checkFinal(err)
		return err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.dirty, v.fresh = true, true
	return nil
}

func (v *volume) SetLabel(text string) error {
	if err := v.begin(true); err != nil {
		return err
	}
	defer v.end()
	if err := v.prepare(); err != nil {
		return err
	}
	if err := v.flush(context.Background(), false); err != nil {
		return err
	}
	err := v.behind.SetLabel(text)
	v.checkFinal(err)
	return err
}

// checkFinal notes an error of the volume behind if it is final.
func (v *volume) checkFinal(err error) {
	if final(err) {
		v.lose(err)
	}
}

// final reports whether an error of a method that changes something concerns the whole volume.
func final(err error) bool {
	return errors.Is(err, tape.ErrDriveGone) || errors.Is(err, tape.ErrNoTape) || errors.Is(err, tape.ErrMedia) || errors.Is(err, tape.ErrUnmounted)
}

func (v *volume) Sync() error { return v.Drain(context.Background()) }

// Drain implements tape.Spooled.
func (v *volume) Drain(ctx context.Context) error {
	switch err := v.begin(true); {
	case errors.Is(err, tape.ErrReadOnly):
		return nil // Stop has done it
	case err != nil:
		return err
	}
	defer v.end()
	if err := v.sync(ctx); err != nil {
		return err
	}
	err := v.behind.Sync() // it has nothing to do, but knows whether the drive is there
	v.checkFinal(err)
	return err
}

// sync is flush for a caller who is told once that files were dropped.
func (v *volume) sync(ctx context.Context) error {
	err := v.flush(ctx, true)
	v.mu.Lock()
	defer v.mu.Unlock()
	if errors.Is(err, tape.ErrNoSpace) {
		v.news = false
	}
	return err
}

// flush waits until the spool is empty and the tape has an index of every file. all means that other
// changes, such as a Remove, need an index too. When the context ends, only the waiting does.
func (v *volume) flush(ctx context.Context, all bool) error {
	defer context.AfterFunc(ctx, v.wake)()
	v.mu.Lock()
	defer v.mu.Unlock()
	v.flushing = true
	defer func() { v.flushing = false }()
	for v.run != nil || v.failed == nil && !v.stopping && (len(v.waiting)+len(v.written) > 0 || all && v.dirty) {
		if v.run == nil || len(v.waiting) > 0 {
			v.startPouring()
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		v.changed.Wait()
	}
	v.dryAt = time.Time{} // the caller has waited, and not the tape
	switch {
	case v.failed != nil:
		return v.failed
	case v.news:
		return errShort
	}
	return nil
}

func (v *volume) wake() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.changed.Broadcast()
}

var errShort = fmt.Errorf("the tape was shorter than it had said, and the last files are not on it: %w", tape.ErrNoSpace)

func (v *volume) Unmount() error {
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
	err := v.sync(context.Background())
	if behind := v.unmount(); err == nil {
		err = behind
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.ended, v.busy = true, false
	return err
}

// unmount gives the tape back. Nothing runs any more.
func (v *volume) unmount() error {
	err := v.behind.Unmount()
	v.mu.Lock()
	prepared := v.prepared
	// Nobody writes the rest to a tape that is damaged.
	useless := errors.Is(v.failed, tape.ErrMedia) || errors.Is(err, tape.ErrMedia) || v.failed == nil && !v.keeps && err == nil
	v.mu.Unlock()
	if prepared && useless {
		if err := v.store.clear(); err != nil {
			v.log.Warn("the spool cannot be emptied", "err", err)
		}
	}
	v.store.release()
	v.mu.Lock()
	defer v.mu.Unlock()
	v.gone, v.goneErr = true, err
	close(v.done)
	v.changed.Broadcast()
	return err
}

// prepare makes the spool ready for this mount, without a key if Begin was not called. What an
// earlier mount has left is dropped.
func (v *volume) prepare() error {
	v.mu.Lock()
	prepared := v.prepared
	v.mu.Unlock()
	if prepared {
		return nil
	}
	return v.start("")
}

func (v *volume) start(key string) error {
	if err := v.learn(context.Background()); err != nil {
		return err
	}
	if err := v.store.begin(v.Info().UUID, key); err != nil {
		return v.diskFailed(err)
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.prepared = true
	return nil
}

// learn asks the volume behind what it has.
func (v *volume) learn(ctx context.Context) error {
	if v.names.files != nil {
		return nil
	}
	files, err := v.behind.List(ctx)
	if err != nil {
		v.checkFinal(err)
		return err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.names = names{files: make(map[string]*entry, len(files)), inside: map[string]int{}}
	for _, f := range files {
		v.names.add(f.Path, nil)
	}
	return nil
}

// problem returns why nothing can be written any more, or nil.
func (v *volume) problem() error {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.problemLocked()
}

func (v *volume) problemLocked() error {
	switch {
	case v.failed != nil || v.ending != nil:
		return cmp.Or(v.failed, v.ending)
	case v.full:
		return tape.ErrNoSpace
	}
	return nil
}

// Begin implements tape.Spooled.
func (v *volume) Begin(ctx context.Context, key string, o tape.SpoolOptions) error {
	if key == "" {
		return errors.New("a spool needs a key that is not empty")
	}
	if err := v.begin(true); err != nil {
		return err
	}
	defer v.end()
	if v.prepared {
		return errors.New("a spool can only be prepared before something changes on the volume")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := v.learn(ctx); err != nil {
		return err
	}
	if err := v.restore(ctx, v.store.load(v.Info().UUID, key)); err != nil {
		return err
	}
	if err := v.start(key); err != nil {
		return err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.o = o
	return nil
}

// restore writes what is left of an earlier mount, and waits for that.
func (v *volume) restore(ctx context.Context, entries []*entry) error {
	v.mu.Lock()
	for _, e := range entries {
		// No file had this name when the caller created it, and none was removed since the index
		// before that, see line.Changed. So if there is one, it is this one.
		if _, there := v.names.files[e.path]; there {
			continue
		}
		if v.names.used(e.path) {
			break
		}
		v.names.add(e.path, e)
		v.waiting = append(v.waiting, e)
		v.last, v.closed = e.n, e.n
		v.ready, v.unwritten, v.kept = v.ready+e.size, v.unwritten+e.size, v.kept+1
		for _, size := range e.parts {
			v.used += size
		}
	}
	n, bytes := len(v.waiting), v.ready
	v.restoring = n > 0
	v.mu.Unlock()
	if n == 0 {
		return nil
	}
	v.log.Info("writing what an earlier mount has left in the spool", "files", n, "bytes", bytes)

	unwatch := context.AfterFunc(ctx, v.stopWriting)
	err := v.flush(context.Background(), true)
	unwatch()

	v.mu.Lock()
	defer v.mu.Unlock()
	if len(v.waiting) > 0 { // the context has ended
		err = cmp.Or(err, ctx.Err())
		v.dropWaiting(0)
	}
	v.restoring, v.stopping, v.kept, v.used = false, false, 0, 0
	return err
}

// stopWriting lets pour end after the file that the tape gets now.
func (v *volume) stopWriting() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.stopping = true
	v.changed.Broadcast()
}

// Mark implements tape.Spooled.
func (v *volume) Mark() (tape.Mark, error) {
	if err := v.begin(true); err != nil {
		return 0, err
	}
	defer v.end()
	v.mu.Lock()
	if v.void || v.news {
		v.mu.Unlock()
		return 0, tape.ErrNoSpace
	}
	if !v.fresh {
		defer v.mu.Unlock()
		return v.mark, nil
	}
	after := v.closed
	v.mu.Unlock()
	if after > 0 {
		v.store.note(line{Mark: after})
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := v.problemLocked(); err != nil && !v.full {
		return 0, err
	}
	if v.void { // just now
		return 0, tape.ErrNoSpace
	}
	v.mark++
	v.fresh, v.marked = false, after
	switch {
	case len(v.waiting) > 0:
		v.marks = append(v.marks, mark{v.mark, after})
	case v.dirty: // the tape has nothing else to do
		v.marks = append(v.marks, mark{v.mark, after})
		v.startPouring()
	default: // the last index has everything, also if the run that wrote it has not ended yet
		v.safe = v.mark
	}
	return v.mark, nil
}

// Spool implements tape.Spooled.
func (v *volume) Spool() tape.SpoolState {
	v.mu.Lock()
	defer v.mu.Unlock()
	s := tape.SpoolState{
		Safe: v.safe, Waiting: v.ready, Room: v.room, Writing: v.run != nil && (v.pouring || v.run.entry == nil),
		Stops: v.stops, Idle: v.idle,
		Speed: tape.SpoolSpeed{Turns: v.inTurns, Source: v.source, Slowest: v.speeds.slowest, Fastest: v.speeds.fastest},
	}
	if v.run == nil && v.prepared && !v.ended && !v.stopping && v.failed == nil {
		s.Starts = v.startsAt()
	}
	s.Speed.Alone, s.Speed.Both = v.d.disks.Speeds(theDisk)
	return s
}

// startsAt says when the tape starts, by the rules of makeRoom and enough. It needs mu.
func (v *volume) startsAt() int64 {
	f := pipeline.Filling{
		Waiting: v.unwritten, Room: v.room - max(0, v.used-v.unwritten), Left: -1, Files: v.kept, MostFiles: v.d.most,
		Guess: !v.early && !v.inTurns && !v.o.Everything, Late: v.largest, Collected: v.collected, Took: time.Since(v.since), Fastest: v.speeds.fastest,
	}
	if v.o.Total > 0 && v.got <= v.o.Total {
		f.Left = max(0, v.o.Total-v.got-v.inHand)
	}
	if v.since.IsZero() {
		f.Took = 0
	}
	return f.StartsAt()
}

// Stop implements tape.Spooled.
func (v *volume) Stop(ctx context.Context) error {
	v.mu.Lock()
	left := v.ended && !v.gone
	v.mu.Unlock()
	if !left {
		if err := v.begin(true); errors.Is(err, tape.ErrReadOnly) {
			return nil
		} else if err != nil {
			return err
		}
		defer v.end()
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.stopping = true
	if v.run != nil {
		v.pouring = true // a file that the tape has in part must not wait until the spool is full
	} else if v.dirty {
		v.startPouring()
	}
	v.changed.Broadcast()
	unwatch := context.AfterFunc(ctx, v.abortWriting)
	defer unwatch()
	for v.run != nil || left && !v.gone {
		v.changed.Wait()
	}
	if left {
		return v.goneErr
	}
	news := v.news
	v.stopped, v.news = true, false
	v.dropWaiting(0)
	if v.failed == nil && news {
		return errShort
	}
	return v.failed
}

// abortWriting does not let pour finish the file that the tape gets now.
func (v *volume) abortWriting() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.aborting = true
	if v.run != nil {
		v.run.cancel()
	}
	v.changed.Broadcast()
}

// Leave implements tape.Spooled.
func (v *volume) Leave() error {
	// What was lost already must be unmounted too, so this is not begin.
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.ended {
		return nil
	}
	if v.busy {
		return tape.ErrBusy
	}
	v.ended = true
	i := 0
	for i < len(v.waiting) && (v.waiting[i].n <= v.marked || v.run != nil && v.waiting[i] == v.run.entry) {
		i++
	}
	v.dropWaiting(i)
	if v.run == nil {
		v.stopping = true // what waits is dropped after the index, which would count it as written otherwise
		if v.dirty && v.failed == nil {
			v.startPouring()
		}
	}
	go func() {
		if err := v.flush(context.Background(), true); err != nil {
			v.log.Warn("the tape did not get everything that was left for it", "err", err)
		}
		v.mu.Lock()
		v.dropWaiting(0) // after Stop
		v.mu.Unlock()
		if err := v.unmount(); err != nil {
			v.log.Warn("the tape was not unmounted properly", "err", err)
		}
	}()
	return nil
}

// Done implements tape.Spooled.
func (v *volume) Done() <-chan struct{} { return v.done }

// dropWaiting forgets the files from the one with an index on. They stay on the disk. It needs mu.
func (v *volume) dropWaiting(i int) {
	for _, e := range v.waiting[i:] {
		e.gone = true
		v.unwritten -= e.size - e.done
		v.keeps = v.keeps || e.n <= v.marked && !v.restoring
		if e.complete {
			v.ready -= e.size - e.done
			v.names.drop(e.path)
		}
	}
	v.waiting = v.waiting[:i:i]
	if i == 0 {
		v.waiting = nil
	}
	v.unread = min(v.unread, i)
}

// names are the paths that are in use on the volume and in the spool.
type names struct {
	files  map[string]*entry // nil for a file that the tape has
	inside map[string]int    // the number of files in and below each folder
}

func (n *names) add(name string, e *entry) {
	n.files[name] = e
	for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
		n.inside[dir]++
	}
}

func (n *names) drop(name string) {
	if _, there := n.files[name]; !there {
		return
	}
	delete(n.files, name)
	for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
		if n.inside[dir]--; n.inside[dir] == 0 {
			delete(n.inside, dir)
		}
	}
}

// used says that no new file can have a path.
func (n *names) used(name string) bool {
	if _, there := n.files[name]; there || n.inside[name] > 0 {
		return true
	}
	for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
		if _, there := n.files[dir]; there {
			return true
		}
	}
	return false
}

func exists(name string) error { return fmt.Errorf("%s: %w", name, fs.ErrExist) }
