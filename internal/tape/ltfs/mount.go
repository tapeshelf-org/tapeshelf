package ltfs

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// SyncMode says when LTFS writes the index without being asked. It always writes
// one at the end.
type SyncMode int

const (
	// SyncManually writes the index only for Mount.Sync.
	SyncManually SyncMode = iota
	// SyncPeriodically writes the index at every MountOptions.SyncInterval. When
	// one attempt fails, LTFS stops trying and says so only in its messages
	// (11030I).
	SyncPeriodically
	// SyncOnClose writes the index when a written file is closed.
	SyncOnClose
)

// MountOptions says how to mount a tape.
type MountOptions struct {
	// Dir is the mountpoint, an absolute path. It is created if needed and must be
	// empty.
	Dir  string
	Sync SyncMode
	// SyncInterval is for SyncPeriodically, in whole minutes.
	SyncInterval time.Duration
	// ReadOnly refuses to write files. LTFS may still write to the tape while it
	// mounts: see Mount.Repaired.
	ReadOnly bool
}

// Mount is a mounted tape. Its methods can be called from several goroutines.
//
// Files are used with package os below Dir. If LTFS ends unexpectedly, every
// access fails until Unmount is called. After Unmount, Dir is an ordinary
// directory again, and what is written there does not go to the tape.
//
// LTFS converts file names to the Unicode form NFC. It finds a file by any form
// but lists the converted name.
type Mount struct {
	d        *Device
	p        *process
	dir      string
	readOnly bool
	repaired bool
	uuid     string

	// turn holds one value. Who takes it out may sync or unmount.
	turn chan struct{}
	// Set by the holder of turn when it ends the mount.
	ending  bool
	lastErr error // of the Sync before the end
}

// Volume describes the mounted volume.
type Volume struct {
	UUID   string
	Name   string
	Serial string // the first six characters of the barcode
	// Index is the index that the tape has. Its Time is not known.
	Index Index
}

// Mount starts LTFS and returns when the files can be used. Reads come from the
// tape and not from the memory of the kernel (option direct_io), so a program
// can check what it has written. Files cannot be mapped into memory for that
// reason.
//
// When the volume needs a repair, Mount returns tape.ErrNeedsRepair.
// When a partition has no end of data, it returns tape.ErrNoEnd, which nothing repairs.
// Without ReadOnly it also fails when LTFS can only read the tape, with the
// reason: tape.ErrWriteProtected, tape.ErrNoSpace, tape.ErrMedia after an
// earlier write error, or tape.ErrGeneration.
//
// If something else ends LTFS meanwhile, the error is tape.ErrProgramEnded.
//
// An interruption does no harm.
func (d *Device) Mount(ctx context.Context, opts MountOptions) (*Mount, error) {
	args, err := d.mountArgs(opts)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	lock, err := d.lock()
	if err != nil {
		return nil, err
	}
	if err := errors.Join(d.prepareMountpoint(opts.Dir), os.MkdirAll(d.path(workDir), 0o700)); err != nil {
		lock.Close()
		return nil, err
	}
	// 11005I is "Mounting the volume".
	p, err := d.start(lock, "11005I", "ltfs", append(args, opts.Dir)...)
	if err != nil {
		return nil, err
	}
	m := &Mount{d: d, p: p, dir: opts.Dir, readOnly: opts.ReadOnly, turn: make(chan struct{}, 1)}
	m.turn <- struct{}{}

	select {
	case <-p.ready:
	case <-p.done:
	case <-ctx.Done():
	}
	if err := m.begin(ctx); err != nil {
		p.stop()
		return nil, errors.Join(err, d.dropDeadMount(opts.Dir))
	}
	return m, nil
}

// begin checks that the mount works.
func (m *Mount) begin(ctx context.Context) error {
	if ctx.Err() != nil {
		return m.p.interrupted(ctx)
	}
	if m.p.exited() {
		// The exit status says nothing. It is 0 when the mountpoint is not empty.
		return m.ended()
	}
	messages := m.p.all()
	if reason := whyReadOnly(messages); reason != nil && !m.readOnly {
		return fmt.Errorf("the tape can only be read: %w", reason)
	}
	m.repaired = wroteIndex(messages)
	uuid, err := attribute(ctx, m.d.kernel, m.dir, "volumeUUID")
	if isDead(err) || errors.Is(err, syscall.ENODATA) {
		// The process may need a moment to end after the mount is gone.
		select {
		case <-m.p.done:
			return m.ended()
		case <-time.After(time.Second):
		case <-ctx.Done():
		}
	}
	if err != nil {
		return err
	}
	m.uuid = uuid
	return nil
}

// ended returns why LTFS has ended before anybody could use the tape. Once it was ready, the tape is
// good, and the error is the one that every later call gets; see mountedVolume.explain.
func (m *Mount) ended() error {
	select {
	case <-m.p.ready:
		return programEnded(cmp.Or(m.Err(), tape.ErrUnmounted))
	default:
		return m.p.endedByOthers()
	}
}

// programEnded makes a tape.ErrProgramEnded of the error of an LTFS that has ended too early, unless
// LTFS itself has said that the drive is gone.
func programEnded(err error) error {
	if errors.Is(err, tape.ErrDriveGone) {
		return err
	}
	return fmt.Errorf("%w: %w", tape.ErrProgramEnded, err)
}

// whyReadOnly returns why LTFS mounted the tape read-only although it was not
// asked to, or nil. See single_drive_main in main.c.
func whyReadOnly(messages []Message) error {
	switch {
	case has(messages, "11333I"): // the cartridge memory records a write error
		return tape.ErrMedia
	case has(messages, "14019I"):
		return tape.ErrWriteProtected
	case has(messages, "14073I", "14074I"):
		return tape.ErrNoSpace
	case has(messages, "14078I"):
		return tape.ErrGeneration
	}
	return nil
}

func (d *Device) mountArgs(opts MountOptions) ([]string, error) {
	if !filepath.IsAbs(opts.Dir) || !printable(opts.Dir) {
		return nil, fmt.Errorf("mount: invalid mountpoint %q", opts.Dir)
	}
	var sync string
	switch opts.Sync {
	case SyncManually:
		sync = "unmount"
	case SyncPeriodically:
		// The unit of LTFS is the minute, and 0 would turn it off.
		if opts.SyncInterval < time.Minute || opts.SyncInterval%time.Minute != 0 {
			return nil, fmt.Errorf("mount: the sync interval %s is not in whole minutes", opts.SyncInterval)
		}
		sync = "time@" + strconv.Itoa(int(opts.SyncInterval/time.Minute))
	case SyncOnClose:
		sync = "close"
	default:
		return nil, fmt.Errorf("mount: invalid sync mode %d", opts.Sync)
	}
	args := []string{"-f", "-o", "devname=" + d.name}
	if d.backend != "" {
		args = append(args, "-o", "tape_backend="+d.backend)
	}
	args = append(args,
		"-o", "work_directory="+d.path(workDir),
		"-o", "sync_type="+sync,
		"-o", "direct_io")
	if opts.ReadOnly {
		args = append(args, "-o", "ro")
	}
	return args, nil
}

func (d *Device) prepareMountpoint(dir string) error {
	if err := d.dropDeadMount(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if _, err := d.kernel.getxattr(dir, attributePrefix+"volumeUUID"); err == nil {
		return fmt.Errorf("another tape is mounted at %s: %w", dir, tape.ErrBusy)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	if len(entries) > 0 {
		return fmt.Errorf("mount: the mountpoint %s is not empty", dir)
	}
	return nil
}

// Dir returns the mountpoint.
func (m *Mount) Dir() string { return m.dir }

// Repaired reports whether LTFS changed the tape while it mounted. It does that
// when the last session ended after the index on the data partition, also with
// MountOptions.ReadOnly.
func (m *Mount) Repaired() bool { return m.repaired }

// Done is closed when LTFS has ended, after Unmount or Stop or by itself.
func (m *Mount) Done() <-chan struct{} { return m.p.done }

// Err returns nil while LTFS runs and after it has written the index and ended.
// Otherwise it says what went wrong. Without Unmount or Stop before, that is
// ErrExited.
func (m *Mount) Err() error {
	if !m.p.exited() {
		return nil
	}
	messages := m.p.all()
	if indexWritten(messages) && m.p.status() == 0 {
		return nil
	}
	cause := classify(messages)
	if has(messages, "11033E") {
		cause = join(ErrIndexNotWritten, cause)
	} else {
		cause = join(ErrExited, ErrIndexNotWritten, cause)
	}
	return m.p.failure(cause)
}

// Volume reads what LTFS knows about the volume.
func (m *Mount) Volume(ctx context.Context) (Volume, error) {
	v := Volume{UUID: m.uuid}
	for name, field := range map[string]*string{"volumeName": &v.Name, "volumeSerial": &v.Serial} {
		value, err := attribute(ctx, m.d.kernel, m.dir, name)
		// A volume without a name has no such attribute.
		if err != nil && !errors.Is(err, syscall.ENODATA) {
			return Volume{}, m.explain(err, nil)
		}
		*field = value
	}
	var err error
	v.Index, err = m.index(ctx)
	return v, err
}

// index returns the last index that LTFS has written.
func (m *Mount) index(ctx context.Context) (Index, error) {
	generation, err := attribute(ctx, m.d.kernel, m.dir, "indexGeneration")
	if err != nil {
		return Index{}, m.explain(err, nil)
	}
	location, err := attribute(ctx, m.d.kernel, m.dir, "indexLocation") // such as "b:1234"
	if err != nil {
		return Index{}, m.explain(err, nil)
	}
	partition, block, _ := strings.Cut(location, ":")
	g, err1 := strconv.ParseUint(generation, 10, 64)
	b, err2 := strconv.ParseInt(block, 10, 64)
	if err := join(err1, err2); err != nil {
		return Index{}, fmt.Errorf("LTFS reported an index that cannot be read: %q at %q: %w", generation, location, err)
	}
	return Index{Generation: g, Position: tape.Position{Partition: partition, Block: b}}, nil
}

// Usage asks the drive for the space on the tape. Free leaves out what LTFS
// reserves for the index, and is 0 from shortly before the end of the tape on.
func (m *Mount) Usage(ctx context.Context) (tape.Usage, error) {
	if err := m.check(ctx); err != nil {
		return tape.Usage{}, err
	}
	usage, err := call(ctx, func() (tape.Usage, error) { return m.d.kernel.statfs(m.dir) })
	if err != nil {
		return tape.Usage{}, m.explain(err, nil)
	}
	return usage, nil
}

// check makes sure that the tape is still mounted at Dir. Without it, a call for
// the tape would reach the directory below and succeed there.
func (m *Mount) check(ctx context.Context) error {
	uuid, err := attribute(ctx, m.d.kernel, m.dir, "volumeUUID")
	if err != nil {
		return m.explain(err, nil)
	}
	if uuid != m.uuid {
		return fmt.Errorf("%s has another volume: %w", m.dir, tape.ErrUnmounted)
	}
	return nil
}

// Sync writes all data and then the index to the tape. When it returns without
// an error, the drive has confirmed that everything up to the file mark after
// the index is on the tape, and the returned Index says where. Without changes
// since the last one, LTFS writes no new index and Sync returns the last one.
//
// fsync on a file is no replacement: it writes data without an index.
//
// Near the end of the tape LTFS refuses with tape.ErrNoSpace. The files are safe
// only after Unmount then, which writes the index to the other partition. After
// a write error every Sync fails with tape.ErrMedia.
//
// When ctx ends, Sync returns, and LTFS finishes the index anyway.
func (m *Mount) Sync(ctx context.Context) (Index, error) {
	if m.readOnly {
		return Index{}, tape.ErrReadOnly
	}
	if err := m.take(ctx); err != nil {
		return Index{}, err
	}
	if m.ending {
		m.release()
		return Index{}, tape.ErrUnmounted
	}
	if err := m.sync(ctx); err != nil {
		return Index{}, err
	}
	index, err := m.index(ctx)
	if err != nil {
		return Index{}, fmt.Errorf("the index is written, but LTFS does not say where: %w", err)
	}
	return index, nil
}

func (m *Mount) take(ctx context.Context) error {
	select {
	case <-m.turn:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (m *Mount) release() { m.turn <- struct{}{} }

// sync needs the turn and gives it back when LTFS has finished.
func (m *Mount) sync(ctx context.Context) error {
	if err := m.check(ctx); err != nil {
		m.release()
		return err
	}
	mark := m.p.mark()
	// Setting this attribute makes LTFS write its buffers and the index, and wait
	// for the drive: ltfs_fsops_setxattr in libltfs/ltfs_fsops.c, and the file mark
	// without the "immediate" bit in xml_writer_libltfs.c. Reading it would write
	// the index without the buffers.
	_, err := call(ctx, func() (struct{}, error) {
		defer m.release()
		return struct{}{}, m.d.kernel.setxattr(m.dir, syncAttribute, "1")
	})
	if err != nil {
		return m.explain(err, m.p.since(mark))
	}
	return nil
}

// explain turns the error of a system call into one of this package. messages
// are the ones that LTFS printed during the call.
// See libltfs/arch/errormap.c for the error numbers.
func (m *Mount) explain(err error, messages []Message) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if isDead(err) || errors.Is(err, syscall.ENODATA) {
		// The process may need a moment to end after the mount is gone.
		select {
		case <-m.p.done:
		case <-time.After(time.Second):
		}
		if err := m.Err(); err != nil {
			return err
		}
		return tape.ErrUnmounted
	}
	cause := classify(messages)
	switch {
	case cause != nil:
	case errors.Is(err, tape.ErrNoTape):
		return err
	case errors.Is(err, syscall.ENOSPC):
		cause = tape.ErrNoSpace
	case errors.Is(err, syscall.EROFS), errors.Is(err, syscall.EIO):
		// LTFS stops writing after a write error. A protected tape does not get here.
		cause = tape.ErrMedia
	case errors.Is(err, syscall.EFAULT):
		// LTFS cannot confirm that the same tape is still in the drive.
		cause = tape.ErrNoTape
	default:
		return err
	}
	if len(messages) == 0 {
		return fmt.Errorf("%w: %w", cause, err)
	}
	return &Error{Program: "ltfs", Status: unknownStatus, Messages: worthReporting(messages), Err: fmt.Errorf("%w: %w", cause, err)}
}

// mark returns a moment for callFailed.
func (m *Mount) mark() int { return m.p.mark() }

// callFailed turns the error of a system call for a file on the tape into one of
// package tape, with the help of what LTFS has printed since mark.
func (m *Mount) callFailed(mark int, err error) error { return m.explain(err, m.p.since(mark)) }

// kill ends an LTFS that does not answer any more. Everything since the last Sync is
// lost. A command that the drive is carrying out holds it up until Linux gives up on
// that.
func (m *Mount) kill() { m.p.signal(syscall.SIGKILL) }

// Unmount syncs, unmounts the tape and waits until LTFS has written the index and
// ended. It returns nil only if the index is on the tape. If LTFS has ended
// before by itself, Unmount returns what Err does and makes Dir usable again.
//
// It returns tape.ErrBusy while a program has files on the tape open. The tape
// stays mounted then. After an interruption LTFS goes on, and another Unmount
// waits for it again.
func (m *Mount) Unmount(ctx context.Context) error { return m.end(ctx, false) }

// Stop does the same as Unmount for a shutdown: open files do not keep it from
// ending the mount. Programs that still use them get errors.
func (m *Mount) Stop(ctx context.Context) error { return m.end(ctx, true) }

func (m *Mount) end(ctx context.Context, force bool) error {
	if err := m.take(ctx); err != nil {
		return err
	}
	if !m.ending && !m.p.exited() {
		if err := m.beginEnd(ctx, force); err != nil {
			return err
		}
		if err := m.take(ctx); err != nil {
			return err
		}
	}
	defer m.release()

	select {
	case <-m.p.done:
	case <-ctx.Done():
		return fmt.Errorf("LTFS still writes the index: %w", ctx.Err())
	}
	m.ending = true
	return errors.Join(m.lastErr, m.Err(), m.d.dropDeadMount(m.dir))
}

// beginEnd makes LTFS end. It needs the turn and gives it back.
func (m *Mount) beginEnd(ctx context.Context, force bool) error {
	var lastErr error
	if m.readOnly {
		m.release()
	} else {
		// LTFS ignores errors when it writes its buffers during the unmount, so this
		// is the only way to learn about them.
		mark := m.p.mark()
		lastErr = m.sync(ctx)
		if lastErr != nil && ctx.Err() != nil {
			return lastErr
		}
		if errors.Is(lastErr, tape.ErrNoSpace) && !has(m.p.since(mark), "11325E") {
			// The buffers are on the tape (no 11325E). LTFS only refused to write an
			// index to the full partition, and the unmount uses the other one.
			lastErr = nil
		}
	}
	if err := m.take(ctx); err != nil {
		return err
	}
	defer m.release()
	if m.ending || m.p.exited() {
		return nil
	}
	if force {
		m.p.signal(syscall.SIGTERM)
	} else if err := m.d.kernel.unmount(m.dir); err != nil {
		return unmountError(m.dir, err)
	}
	m.ending, m.lastErr = true, lastErr
	return nil
}
