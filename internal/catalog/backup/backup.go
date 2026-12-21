// Package backup copies the catalog to the backup folder every night, after every
// tape that was finished, and when the user asks for it.
//
// # What is in a backup
//
// The whole database as it was at one moment, except for the API tokens and the
// answers to requests; store.CopyTo has the reasons. It is one file, compressed with
// zstd. To go back to it by hand: stop tapeshelf, delete catalog.db, catalog.db-wal
// and catalog.db-shm in the data directory, and unpack the backup there as catalog.db.
// Export writes the same to a tape.
//
// # The backup folder
//
// It usually lies on a share, which can be gone, read-only or full, or hang. Every
// call goes through the package guard, so nothing waits for it for ever. A backup is written
// under another name, synced, read back and then renamed. Only after that are old
// ones deleted, so a try that fails costs nothing.
//
// The folder is never created. If it is missing, or has lost all its backups, then
// its share is probably not mounted, and the files would go to the disk below.
//
// Several instances can share the folder. The name of a file says whose it is.
package backup

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"syscall"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/guard"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/schedule"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// Nightly is when the catalog is backed up every day. A scan of the NAS at night
// should begin some hours earlier, so that the backup has its result.
var Nightly = schedule.Daily{Hour: 4}

const (
	// afterStart is how long a backup that is late waits when the server starts. A NAS
	// that was just switched on may not have mounted its shares yet.
	afterStart = 5 * time.Minute
	// tryAgain is the pause after a failure.
	tryAgain = time.Hour
	// silence is how long a single call to the file system may take during a backup. A
	// disk that sleeps or a busy NAS can need most of a minute.
	silence = 2 * time.Minute
	// listLimit is the same for a page that shows the backups.
	listLimit = 2 * time.Second
)

// Config has what Backups needs.
type Config struct {
	Log      *slog.Logger
	Store    *store.Store
	Bus      *events.Bus
	DataDir  string
	Settings func(context.Context) (config.Settings, error)
	// Power and BeforeStep let tests cut the power before a file-system operation.
	// nil means real power and no hook. BeforeStep must not call testing.T.Fatal.
	Power      *storage.Power
	BeforeStep func(use, step string)
}

// Backups makes the backups. It is safe for concurrent use.
type Backups struct {
	Config
	owner   string
	started time.Time
	wake    chan struct{}
	guard   guard.Guard
	// before is called before every step in the backup folder, to "write" a backup or to
	// "list" them. Tests let steps fail or hang with it.
	before  func(use, step string) error
	reserve int64 // dataReserve, except in tests

	mu      sync.Mutex // never held while waiting
	state   state
	running bool
	asked   bool // for a backup that has not begun
	byHand  bool // the user has asked
}

// state is the row in the database.
type state struct {
	dir     string // where the newest backup is
	last    time.Time
	failed  time.Time // zero if the last try did not fail
	problem string
}

// Open returns the backups of a catalog. Nothing is made by itself before Run is
// called. Call it before anything uses Export, because it deletes the copies that a
// process that was killed has left in the data directory.
func Open(ctx context.Context, c Config) (*Backups, error) {
	row, err := c.Store.Read().GetCatalogBackup(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the state of the backups: %w", err)
	}
	b := &Backups{
		Config: c, owner: row.Owner, started: time.Now(), wake: make(chan struct{}, 1),
		before: func(_, _ string) error { return nil }, reserve: dataReserve,
		state: state{dir: row.Dir, last: timeOf(row.LastAt), failed: timeOf(row.FailedAt), problem: row.Problem},
	}
	if err := b.removeCopies(); err != nil {
		c.Log.Warn("cannot delete an old copy of the catalog", "err", err)
	}
	return b, nil
}

// Start makes a backup soon, because the user wants one. If one is running, another
// one follows, because the running one may have begun before the last change.
//
// The folder may have lost its earlier backups then: the user sees that and wants a
// backup there anyway.
func (b *Backups) Start() { b.ask(true) }

// StartAfterTape makes a backup soon, because a tape was finished. It does not wait
// and cannot fail, so a job calls it when its last changes are committed. Without a
// backup folder that works, the nightly backup and the copy on the tape are left.
func (b *Backups) StartAfterTape() { b.ask(false) }

func (b *Backups) ask(byHand bool) {
	b.mu.Lock()
	b.asked = true
	b.byHand = b.byHand || byHand
	b.mu.Unlock()
	select {
	case b.wake <- struct{}{}:
	default: // Run will look anyway
	}
}

// Run makes the backups, one after the other, until ctx ends. It returns soon after
// that, also while the share hangs or a copy is being made.
func (b *Backups) Run(ctx context.Context) {
	for schedule.Wait(ctx, b.wake, b.due) {
		b.backUp(ctx)
	}
}

// due returns when the next backup is to be made without anybody asking.
func (b *Backups) due(now time.Time) time.Time {
	b.mu.Lock()
	defer b.mu.Unlock()
	at := Nightly.Due(b.state.last, now)
	// A failure in the future was recorded while the clock was wrong.
	if again := b.state.failed.Add(tryAgain); !b.state.failed.IsZero() && !b.state.failed.After(now) && again.After(at) {
		at = again
	}
	if earliest := now.Add(afterStart - time.Since(b.started)); earliest.After(at) {
		at = earliest
	}
	return at
}

func (b *Backups) backUp(ctx context.Context) {
	b.mu.Lock()
	// Whoever asks from now on gets another one.
	byHand := b.byHand
	b.running, b.asked, b.byHand = true, false, false
	select {
	case <-b.wake:
	default:
	}
	before := b.state
	b.mu.Unlock()

	now := time.Now().Truncate(time.Second) // as it is stored
	after := before
	dir, file, err := b.try(ctx, now, before, byHand)
	stopped := ctx.Err() != nil && err != nil
	switch {
	case stopped:
		// The server stops. The backup is made after the next start.
	case err != nil:
		after.failed, after.problem = now, explain(err)
		// Once, and not every hour until somebody repairs it.
		if after.problem != before.problem {
			b.Log.Warn("the backup of the catalog has failed", "folder", dir, "err", err)
		}
	default:
		after = state{dir: dir, last: now}
		b.Log.Info("the catalog is backed up", "folder", dir, "file", file.Name, "bytes", file.Size, "took", time.Since(now).Round(time.Millisecond))
	}

	if !stopped {
		// Also if the server stops now. The store is open until Run returns.
		ctx := context.WithoutCancel(ctx)
		err := b.Store.WriteTx(ctx, func(q *gen.Queries) error {
			return q.SetCatalogBackup(ctx, gen.SetCatalogBackupParams{
				Dir: after.dir, LastAt: unixOf(after.last), FailedAt: unixOf(after.failed), Problem: after.problem,
			})
		})
		if err != nil {
			b.Log.Error("cannot store the state of the backups", "err", err)
		}
	}
	b.mu.Lock()
	b.state, b.running = after, false
	b.mu.Unlock()
	if !stopped {
		b.Bus.Publish(events.CatalogBackedUp{})
	}
}

// try makes a backup in the folder of the settings, which it returns also after a
// failure.
func (b *Backups) try(ctx context.Context, now time.Time, before state, byHand bool) (dir string, file File, err error) {
	current, err := b.Settings(ctx)
	if err != nil {
		return "", File{}, err
	}
	dir, keep := current.Catalog.BackupDir.Value, current.Catalog.BackupKeep.Value
	expectEarlier := !byHand && !before.last.IsZero() && before.dir == dir
	_, err = inFolder(ctx, b, "write", dir, silence, func(ctx context.Context, f *folder) (struct{}, error) {
		return struct{}{}, f.prepare(now, expectEarlier)
	})
	if err != nil {
		return dir, File{}, err
	}

	path, err := b.copyCatalog(ctx, b.Store.CopyTo)
	if err != nil {
		return dir, File{}, fmt.Errorf("%w: %w", errCopy, err)
	}
	// A call that hangs in the folder may still read it, which does no harm.
	defer os.Remove(path)

	file, err = inFolder(ctx, b, "write", dir, silence, func(ctx context.Context, f *folder) (File, error) {
		file, err := f.save(ctx, path, now)
		if err != nil {
			return file, err
		}
		if err := f.rotate(now, keep, file); err != nil && ctx.Err() == nil {
			// The backup is there. The next one deletes what is left.
			b.Log.Warn("cannot delete the oldest backups of the catalog", "folder", dir, "err", err)
		}
		return file, nil
	})
	return dir, file, err
}

// inFolder runs f on the backup folder through the guard.
func inFolder[T any](ctx context.Context, b *Backups, use, dir string, limit time.Duration, f func(context.Context, *folder) (T, error)) (T, error) {
	before, owner := b.before, b.owner
	return guard.WhileAlive(ctx, &b.guard, use+" "+dir, limit, func(ctx context.Context, alive func()) (result T, err error) {
		in, err := openFolder(dir, owner, func(step string) error {
			alive()
			if err := ctx.Err(); err != nil {
				return err
			}
			if b.BeforeStep != nil {
				b.BeforeStep(use, step)
			}
			release, err := b.Power.Hold()
			if err != nil {
				return err
			}
			release()
			return before(use, step)
		})
		if err != nil {
			return result, err
		}
		defer in.close()
		in.power = b.Power
		return f(ctx, in)
	})
}

// Failing returns why the last try has failed, or "" if it has not, and when the newest backup
// was made. That is zero if there was none yet. Unlike Status, it does not look into the folder.
func (b *Backups) Failing() (why string, last time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.state.problem, b.state.last
}

// Status is what is known about the backups.
type Status struct {
	Dir  string
	Keep int
	// Running is true from the moment when somebody asks for a backup.
	Running bool
	// NextAt is when the next one begins by itself.
	NextAt time.Time
	// LastAt is the time of the state that the newest backup has, or nil if there was
	// none yet. The user may have deleted it since.
	LastAt *time.Time
	// FailedAt is when the last try failed, and Problem says why. They are nil and
	// empty if it did not.
	FailedAt *time.Time
	Problem  string
	// Files are the backups of this instance in the folder, the newest first. It is
	// nil if the folder cannot be read now.
	Files []File
	// SameDisk means that the folder is on the disk with the catalog, so both would be
	// lost together.
	SameDisk bool
}

// Status returns the state of the backups. It waits two seconds at most for a folder
// that does not answer.
func (b *Backups) Status(ctx context.Context) (Status, error) {
	current, err := b.Settings(ctx)
	if err != nil {
		return Status{}, err
	}
	s := Status{Dir: current.Catalog.BackupDir.Value, Keep: current.Catalog.BackupKeep.Value}
	type content struct {
		files    []File
		sameDisk bool
	}
	dataDir := b.DataDir
	found, err := inFolder(ctx, b, "list", s.Dir, listLimit, func(_ context.Context, f *folder) (content, error) {
		files, _, err := f.list(time.Now())
		if err != nil {
			return content{}, err
		}
		if files == nil {
			files = []File{} // nil means unknown
		}
		return content{files, sameDisk(f.root, dataDir)}, nil
	})
	if ctx.Err() != nil {
		return Status{}, ctx.Err()
	}
	if err == nil {
		s.Files, s.SameDisk = found.files, found.sameDisk
	}

	now := time.Now().Truncate(time.Second)
	if s.NextAt = b.due(now); s.NextAt.Before(now) {
		s.NextAt = now
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	s.Running = b.running || b.asked
	s.LastAt, s.FailedAt, s.Problem = orNil(b.state.last), orNil(b.state.failed), b.state.problem
	return s, nil
}

func sameDisk(root *os.Root, dataDir string) bool {
	a, errA := root.Stat(".")
	b, errB := os.Stat(dataDir)
	if errA != nil || errB != nil {
		return false
	}
	x, okX := a.Sys().(*syscall.Stat_t)
	y, okY := b.Sys().(*syscall.Stat_t)
	return okX && okY && x.Dev == y.Dev
}

// explain returns what the user can do about an error. Its text is only for the log.
func explain(err error) string {
	for _, p := range problems {
		for _, known := range p.errs {
			if errors.Is(err, known) {
				return p.message
			}
		}
	}
	return "The backup has failed. The server log says why."
}

// errCopy is in every error from the data directory.
var errCopy = errors.New("cannot copy the catalog")

// problems has the errors of this package first, because they can contain one of the
// system.
var problems = []struct {
	errs    []error
	message string
}{
	{[]error{errNoRoomForCopy}, "The data directory does not have enough free space. For a backup, it needs as much as the catalog takes, and 200 MB more, for some minutes."},
	{[]error{store.ErrDamaged}, "The catalog is damaged and cannot be copied. The earlier backups are kept: go back to one of them."},
	{[]error{errCopy}, "The catalog could not be copied. The server log says why."},
	{[]error{errMissing}, "The backup folder does not exist. Mount a share there, or create it. tapeshelf does not do that, because the backups would land on the wrong disk when a share is not mounted."},
	{[]error{errEmptied}, "The backup folder has lost its earlier backups, so its share is probably not mounted. Mount it. If you have deleted them yourself, start a backup by hand once."},
	{[]error{errAltered}, "The backup was written, but reading it back gave something else. It was deleted, and the earlier ones are kept. Check the NAS and its disks."},
	{[]error{guard.ErrNoAnswer}, "The backup folder does not answer. Check whether the NAS is switched on and whether its share is mounted."},
	{[]error{syscall.EROFS, syscall.EACCES, syscall.EPERM}, "The backup folder is read-only for tapeshelf. Mount it writable, without \":ro\", and check its permissions."},
	{[]error{syscall.ENOSPC, syscall.EDQUOT}, "The backup folder is full. The earlier backups are kept. Make room, or keep fewer backups."},
	{[]error{errNoFolder, syscall.ENOTDIR}, "The backup folder is not a folder."},
	{[]error{syscall.EIO, syscall.ESTALE, syscall.ENOTCONN, syscall.EHOSTDOWN, syscall.EHOSTUNREACH, syscall.ETIMEDOUT, syscall.ENODEV},
		"The backup folder reports an error, as when the connection to the NAS is lost. Check the NAS, and mount its share again."},
}

func timeOf(seconds *int64) time.Time {
	if seconds == nil {
		return time.Time{}
	}
	return time.Unix(*seconds, 0)
}

func unixOf(t time.Time) *int64 {
	if t.IsZero() {
		return nil
	}
	seconds := t.Unix()
	return &seconds
}

func orNil(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}
