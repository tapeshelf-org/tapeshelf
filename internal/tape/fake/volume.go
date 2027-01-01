package fake

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// volume is a mounted tape. Its changes are in memory and in data/ until a sync
// writes the index.
type volume struct {
	d          *Drive
	t          *Tape
	info       tape.VolumeInfo
	mode       tape.MountMode
	connection *connection

	files     map[string]entry
	folders   map[string]int // number of files in and below each folder
	position  int64
	block     int64
	next      int
	synced    int // files with a lower number are in the index on the tape
	changed   bool
	removed   bool // a file was removed or has another name since the last sync
	unmounted bool
	closing   bool // Unmount runs
	indexed   bool // Unmount has written the last index to the data partition

	inUse   bool  // a file is open or a method runs
	badData bool  // the bad spot was written to, and nobody knows it yet
	failed  error // the final error of writing
}

func newVolume(d *Drive, mode tape.MountMode, idx index) *volume {
	v := &volume{
		d: d, t: d.tape, info: d.tape.meta.Volume, mode: mode, connection: newConnection(),
		files: map[string]entry{}, folders: map[string]int{},
		position: idx.Position, block: idx.Block, next: idx.Next, synced: idx.Next,
	}
	for _, e := range idx.Files {
		v.add(e)
	}
	return v
}

func (v *volume) add(e entry) {
	v.files[e.Path] = e
	for dir := path.Dir(e.Path); dir != "."; dir = path.Dir(dir) {
		v.folders[dir]++
	}
}

func (v *volume) drop(e entry) {
	delete(v.files, e.Path)
	for dir := path.Dir(e.Path); dir != "."; dir = path.Dir(dir) {
		if v.folders[dir]--; v.folders[dir] == 0 {
			delete(v.folders, dir)
		}
	}
}

func (v *volume) Info() tape.VolumeInfo { return v.info }

func (v *volume) Usage() (tape.Usage, error) {
	v.d.shelf.mu.Lock()
	defer v.d.shelf.mu.Unlock()
	if err := v.check(); err != nil {
		return tape.Usage{}, err
	}
	return tape.Usage{Capacity: v.t.capacity(), Free: v.t.free(v.position)}, nil
}

func (v *volume) List(ctx context.Context) ([]tape.File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	v.d.shelf.mu.Lock()
	defer v.d.shelf.mu.Unlock()
	if err := v.check(); err != nil {
		return nil, err
	}
	files := make([]tape.File, 0, len(v.files))
	for _, e := range sortedEntries(v.files) {
		files = append(files, v.file(e))
	}
	return files, nil
}

func (v *volume) Stat(path string) (tape.File, error) {
	v.d.shelf.mu.Lock()
	defer v.d.shelf.mu.Unlock()
	if err := v.check(); err != nil {
		return tape.File{}, err
	}
	e, ok := v.files[path]
	if !ok {
		return tape.File{}, fmt.Errorf("%s: %w", path, fs.ErrNotExist)
	}
	return v.file(e), nil
}

func (v *volume) file(e entry) tape.File {
	f := tape.File{Path: e.Path, Size: e.Size, ModTime: e.ModTime}
	if e.Size > 0 && e.Data < v.synced {
		f.Position = tape.Position{Partition: dataPartition, Block: e.Block}
	}
	return f
}

func (v *volume) Create(ctx context.Context, name string, modTime time.Time) (tape.FileWriter, error) {
	if err := tape.ValidatePath(name); err != nil {
		return nil, err
	}
	v.d.shelf.mu.Lock()
	defer v.d.shelf.mu.Unlock()
	if err := v.begin(true); err != nil {
		return nil, err
	}
	if err := v.checkUnused(name); err != nil {
		return nil, err
	}
	if v.t.free(v.position) == 0 {
		return nil, tape.ErrNoSpace
	}
	if modTime.IsZero() {
		modTime = time.Now()
	}
	if err := v.run(ctx, v.t.travelTime(v.d.head, v.position)); err != nil {
		return nil, err
	}
	v.d.head = v.position
	f, err := os.OpenFile(v.t.dataPath(v.next), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}
	e := entry{Path: name, Data: v.next, ModTime: modTime.Round(0), Start: v.position, Block: v.block}
	v.next++
	v.inUse = true
	return &writer{v: v, ctx: ctx, f: f, e: e}, nil
}

// checkUnused returns fs.ErrExist when a new file cannot have this path.
func (v *volume) checkUnused(name string) error {
	_, used := v.files[name]
	used = used || v.folders[name] > 0
	for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
		_, isFile := v.files[dir]
		used = used || isFile
	}
	if used {
		return fmt.Errorf("%s: %w", name, fs.ErrExist)
	}
	return nil
}

func (v *volume) Open(ctx context.Context, name string, offset, length int64) (io.ReadCloser, error) {
	v.d.shelf.mu.Lock()
	defer v.d.shelf.mu.Unlock()
	if err := v.begin(false); err != nil {
		return nil, err
	}
	e, ok := v.files[name]
	if !ok {
		return nil, fmt.Errorf("%s: %w", name, fs.ErrNotExist)
	}
	if length == tape.ToEnd {
		length = e.Size - offset
	}
	if offset < 0 || length < 0 || offset > e.Size || length > e.Size-offset {
		return nil, fmt.Errorf("%s: bytes %d+%d are outside the file of %d bytes", name, offset, length, e.Size)
	}
	if v.failed != nil && e.Data >= v.synced {
		return nil, v.failed
	}
	if err := v.run(ctx, v.t.travelTime(v.d.head, e.Start+offset)); err != nil {
		return nil, err
	}
	v.d.head = e.Start + offset
	f, err := os.Open(v.t.dataPath(e.Data))
	if err != nil {
		return nil, err
	}
	v.inUse = true
	return &reader{v: v, ctx: ctx, f: f, e: e, offset: offset, left: length}, nil
}

func (v *volume) Remove(name string) error {
	v.d.shelf.mu.Lock()
	defer v.d.shelf.mu.Unlock()
	if err := v.begin(true); err != nil {
		return err
	}
	e, ok := v.files[name]
	if !ok {
		return fmt.Errorf("%s: %w", name, fs.ErrNotExist)
	}
	if v.final() {
		return fmt.Errorf("remove %s: %w", name, tape.ErrNoSpace)
	}
	v.drop(e)
	v.changed, v.removed = true, true
	return nil
}

// final says whether the tape refuses every change, as after EndWithoutWarningAt.
func (v *volume) final() bool { return v.t.meta.Final && v.t.free(v.position) == 0 }

func (v *volume) Rename(from, to string) error {
	if err := tape.ValidatePath(to); err != nil {
		return err
	}
	v.d.shelf.mu.Lock()
	defer v.d.shelf.mu.Unlock()
	if err := v.begin(true); err != nil {
		return err
	}
	e, ok := v.files[from]
	if !ok {
		return fmt.Errorf("%s: %w", from, fs.ErrNotExist)
	}
	if from == to {
		return nil
	}
	if v.final() {
		return fmt.Errorf("rename %s: %w", from, tape.ErrNoSpace)
	}
	if replaced, ok := v.files[to]; ok {
		v.drop(replaced)
	} else if err := v.checkUnused(to); err != nil {
		return err
	}
	v.drop(e)
	e.Path = to
	v.add(e)
	v.changed, v.removed = true, true
	return nil
}

func (v *volume) Sync() error {
	v.d.shelf.mu.Lock()
	defer v.d.shelf.mu.Unlock()
	// A volume that cannot change has nothing to sync.
	if err := v.begin(v.mode == tape.ReadWrite); err != nil {
		return err
	}
	return v.sync()
}

// sync writes the index. Nothing interrupts it except the loss of the tape.
func (v *volume) sync() error {
	if v.failed != nil {
		return v.failed
	}
	if !v.changed {
		return nil
	}
	cut := false
	if v.d.cutAtSync > 0 {
		v.d.cutAtSync--
		cut = v.d.cutAtSync == 0
	}
	if err := v.run(context.Background(), syncTime+v.t.travelTime(v.d.head, v.position)); err != nil {
		return err
	}
	v.d.head = v.position
	if err := v.reportBadData(); err != nil {
		return err
	}
	if cut && v.d.cutPhase == BeforeIndex {
		v.d.cutPower()
		return v.connection.err
	}
	// The index may go beyond the capacity, into the reserve that Usage leaves
	// out.
	position, block := v.position+v.t.indexSize(), v.block+1
	idx := index{Position: position, Block: block, Next: v.next, Files: sortedEntries(v.files)}
	if err := v.t.writeIndex(idx, v.removed); err != nil {
		return err
	}
	v.position, v.block, v.synced, v.d.head = position, block, v.next, position
	v.changed, v.removed = false, false
	v.indexed = v.closing
	if cut {
		v.d.cutPower()
		return v.connection.err
	}
	return nil
}

func (v *volume) SetLabel(text string) error {
	v.d.shelf.mu.Lock()
	defer v.d.shelf.mu.Unlock()
	if err := v.begin(true); err != nil {
		return err
	}
	v.t.meta.Label = tape.FitLabel(text)
	return v.t.save()
}

func (v *volume) Unmount() error {
	v.d.shelf.mu.Lock()
	defer v.d.shelf.mu.Unlock()
	if v.unmounted {
		return nil
	}
	if v.inUse {
		return tape.ErrBusy
	}
	err := v.connection.err
	if err == nil {
		v.closing = true
		err = v.sync()
	}
	if err == nil {
		v.indexed = true // also without a change since the last sync
		err = v.run(context.Background(), unmountTime)
	}
	if err == nil && v.mode == tape.ReadWrite {
		err = v.t.unmounted()
	}
	v.unmounted = true
	// After CrashApp another volume may be mounted.
	if v.d.vol == v {
		v.d.vol = nil
	}
	return err
}

// The methods below need the mutex of the shelf.

// check returns an error when the volume cannot be used at all.
func (v *volume) check() error {
	if v.unmounted {
		return tape.ErrUnmounted
	}
	return v.connection.err
}

// begin returns an error unless the caller may use the tape now, and change it
// if changes is set.
func (v *volume) begin(changes bool) error {
	if err := v.check(); err != nil {
		return err
	}
	if v.inUse {
		return tape.ErrBusy
	}
	if !changes {
		return nil
	}
	if v.mode == tape.ReadOnly {
		return tape.ErrReadOnly
	}
	if v.failed != nil {
		return v.failed
	}
	return v.reportBadData()
}

// reportBadData lets writing fail after the bad spot was written to.
func (v *volume) reportBadData() error {
	if v.badData {
		v.badData = false
		v.failed = tape.ErrMedia
		v.d.raise(tape.AlertWriteFailure)
	}
	return v.failed
}

// run waits for something the drive does. Meanwhile the volume is in use.
func (v *volume) run(ctx context.Context, duration time.Duration) error {
	before := v.inUse
	v.inUse = true
	defer func() { v.inUse = before }()
	return v.d.sleep(ctx, v.connection, v.d.scale(duration))
}

type writer struct {
	v    *volume
	ctx  context.Context
	f    *os.File
	e    entry
	done bool
	err  error // the first error; it stays
}

func (w *writer) Write(p []byte) (int, error) {
	w.v.d.shelf.mu.Lock()
	defer w.v.d.shelf.mu.Unlock()
	if w.done && w.err == nil {
		return 0, fs.ErrClosed
	}
	n, err := 0, w.err
	if err == nil {
		n, err = w.write(p)
		w.err = err
	}
	return n, err
}

func (w *writer) write(p []byte) (int, error) {
	v, d, t := w.v, w.v.d, w.v.t
	if err := cmp.Or(v.check(), w.ctx.Err(), v.reportBadData()); err != nil {
		return 0, err
	}
	n, full := int64(len(p)), false
	end := t.capacity()
	if t.meta.End > 0 {
		end = min(end, t.meta.End)
	}
	if room := max(0, end-v.position); n > room {
		n, full = room, true
	}
	cut := d.cutArmed && n >= d.cutAfter && len(p) > 0
	if cut {
		n, full = d.cutAfter, false
	}
	if d.cutArmed {
		d.cutAfter -= n
	}

	if _, err := w.f.Write(p[:n]); err != nil {
		return 0, err
	}
	if t.meta.BadSpot > 0 && v.position+n > t.meta.BadSpot {
		v.badData = true
	}
	w.e.Size += n
	v.position += n
	d.head = v.position
	if err := v.run(w.ctx, time.Duration(float64(t.transferTime(n))*d.slow)); err != nil {
		return 0, err
	}
	if cut {
		d.cutPower()
		return int(n), v.connection.err
	}
	if full {
		return int(n), tape.ErrNoSpace
	}
	return int(n), nil
}

func (w *writer) Close() error {
	w.v.d.shelf.mu.Lock()
	defer w.v.d.shelf.mu.Unlock()
	if w.done {
		return w.err
	}
	if w.err == nil {
		w.err = cmp.Or(w.v.check(), w.ctx.Err(), w.v.failed)
	}
	w.finish()
	if w.err != nil {
		return w.err
	}
	for i, damage := range w.v.t.meta.Damage {
		if damage.Data == 0 && damage.Path == w.e.Path {
			w.v.t.meta.Damage[i].Data = w.e.Data
			w.err = w.v.t.save()
		}
	}
	w.v.add(w.e)
	return w.err
}

func (w *writer) Abort() {
	w.v.d.shelf.mu.Lock()
	defer w.v.d.shelf.mu.Unlock()
	if !w.done {
		w.err = errors.New("the file was aborted")
		w.finish()
	}
}

// finish releases the volume. The data stays in data/ until the next sync, which
// is needed even if the file was dropped: the index says where the tape ends.
func (w *writer) finish() {
	w.done = true
	w.v.changed = true
	if err := w.f.Close(); err != nil && w.err == nil {
		w.err = err
	}
	w.v.block += blocks(w.e.Size)
	if w.err != nil {
		// The next index must know that this space is used.
		w.v.changed = true
	}
	w.v.inUse = false
}

type reader struct {
	v      *volume
	ctx    context.Context
	f      *os.File
	e      entry
	offset int64 // of the next byte in the file
	left   int64
	closed bool
}

func (r *reader) Read(p []byte) (int, error) {
	v, d := r.v, r.v.d
	d.shelf.mu.Lock()
	defer d.shelf.mu.Unlock()
	if r.closed {
		return 0, fs.ErrClosed
	}
	if err := cmp.Or(v.check(), r.ctx.Err()); err != nil {
		return 0, err
	}
	if len(p) == 0 {
		return 0, nil
	}
	if r.left == 0 {
		return 0, io.EOF
	}
	n := min(int64(len(p)), r.left)
	for _, damage := range v.t.meta.Damage {
		if damage.Data != r.e.Data || damage.Flip {
			continue
		}
		if r.offset >= damage.Offset {
			d.raise(tape.AlertReadFailure)
			return 0, fmt.Errorf("%s: %w", r.e.Path, tape.ErrMedia)
		}
		n = min(n, damage.Offset-r.offset)
	}
	if err := v.run(r.ctx, v.t.transferTime(n)); err != nil {
		return 0, err
	}
	if read, err := r.f.ReadAt(p[:n], r.offset); int64(read) < n {
		return 0, fmt.Errorf("%s: %w", r.e.Path, errors.Join(err, io.ErrUnexpectedEOF))
	}
	for _, damage := range v.t.meta.Damage {
		if at := damage.Offset - r.offset; damage.Data == r.e.Data && damage.Flip && at >= 0 && at < n {
			p[at] ^= 0xff
		}
	}
	r.offset += n
	r.left -= n
	d.head += n
	return int(n), nil
}

func (r *reader) Close() error {
	r.v.d.shelf.mu.Lock()
	defer r.v.d.shelf.mu.Unlock()
	if r.closed {
		return nil
	}
	r.closed = true
	r.v.inUse = false
	return r.f.Close()
}
