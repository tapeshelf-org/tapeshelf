package backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"regexp"
	"slices"
	"syscall"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
)

var (
	errMissing  = errors.New("the backup folder does not exist")
	errNoFolder = errors.New("the backup folder is not a folder")
	errEmptied  = errors.New("none of the earlier backups is in the backup folder")
	errAltered  = errors.New("the backup is not the same when it is read back")
)

const (
	namePrefix = "tapeshelf-catalog-"
	nameEnd    = ".db.zst"
	// timeInName sorts like the times, and has no character that a share could refuse.
	timeInName = "20060102T150405Z"
	// unfinished is behind the name of a file that is being written.
	unfinished = ".part"

	// syncEvery is how many bytes are written before they are synced. Otherwise the
	// sync at the end could take so long that the share seems to hang.
	syncEvery = 32 << 20
)

// backupName matches the names of backups and of unfinished ones, whoever made them.
var backupName = regexp.MustCompile(`^tapeshelf-catalog-([0-9a-f]{8})-(\d{8}T\d{6}Z)\.db\.zst(\.part)?$`)

// File is a backup in the backup folder.
type File struct {
	Name string
	Size int64
	// MadeAt is the time of the state of the catalog that is in it. It is in the name,
	// because copying a file can change its own times.
	MadeAt time.Time
}

// folder is the backup folder for one call. It holds the directory open, so a share
// that is mounted or unmounted meanwhile cannot put a part of the work elsewhere.
type folder struct {
	root  *os.Root
	owner string
	// step is called before every call to the file system that can fail or hang.
	step  func(name string) error
	power *storage.Power
}

func openFolder(dir, owner string, step func(string) error) (*folder, error) {
	if err := step("open"); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: %w", errMissing, err)
	}
	if err != nil {
		if info, statErr := os.Stat(dir); statErr == nil && !info.IsDir() {
			err = errNoFolder
		}
		return nil, err
	}
	return &folder{root: root, owner: owner, step: step}, nil
}

func (f *folder) close() { f.root.Close() }

// list returns the finished and the unfinished backups of this owner, the newest
// first. Only a regular file with a name that this package has made is one. So
// nothing here ever touches a link, a file of somebody else, or a backup that the user
// has renamed to keep it.
func (f *folder) list(now time.Time) (finished []File, parts []string, err error) {
	if err := f.step("list"); err != nil {
		return nil, nil, err
	}
	dir, err := f.root.Open(".")
	if err != nil {
		return nil, nil, err
	}
	defer dir.Close()
	for {
		entries, err := dir.ReadDir(1000)
		if stepErr := f.step("list"); stepErr != nil {
			return nil, nil, stepErr
		}
		for _, e := range entries {
			m := backupName.FindStringSubmatch(e.Name())
			if m == nil || m[1] != f.owner || !e.Type().IsRegular() {
				continue
			}
			made, err := time.Parse(timeInName, m[2])
			if err != nil {
				continue
			}
			if m[3] != "" {
				parts = append(parts, e.Name())
				continue
			}
			info, err := e.Info()
			if errors.Is(err, fs.ErrNotExist) {
				continue // deleted in this moment
			}
			if err != nil {
				return nil, nil, err
			}
			finished = append(finished, File{e.Name(), info.Size(), made})
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, nil, err
		}
	}
	// A time in the future was made while the clock was wrong. If such a backup counted
	// as the newest, it would stay for ever, and good ones would be deleted for it.
	slices.SortFunc(finished, func(a, b File) int {
		if x, y := a.MadeAt.After(now), b.MadeAt.After(now); x != y {
			if x {
				return 1
			}
			return -1
		}
		return b.MadeAt.Compare(a.MadeAt)
	})
	return finished, parts, nil
}

// prepare finds out whether a backup can be written, before the work of copying the
// catalog, and removes what a process that was killed has left behind. With
// expectEarlier, it fails if the folder has no backup yet: the share is then
// probably not mounted, and the folder is the empty one below it.
func (f *folder) prepare(now time.Time, expectEarlier bool) error {
	finished, parts, err := f.list(now)
	if err != nil {
		return err
	}
	if expectEarlier && len(finished) == 0 {
		return errEmptied
	}
	for _, name := range parts {
		if err := f.remove(name); err != nil {
			return err
		}
	}
	probe := f.name(now) + unfinished
	file, err := f.create(probe)
	if err != nil {
		return err
	}
	// Also if the context has ended in the meantime, so without a step.
	return errors.Join(file.Close(), f.discard(probe))
}

func (f *folder) name(made time.Time) string {
	return namePrefix + f.owner + "-" + made.UTC().Format(timeInName) + nameEnd
}

func (f *folder) create(name string) (*os.File, error) {
	if err := f.step("create"); err != nil {
		return nil, err
	}
	release, err := f.power.Hold()
	if err != nil {
		return nil, err
	}
	defer release()
	// Only the owner may read it: the names of all files say a lot about a person.
	// O_EXCL also refuses a link with this name.
	return f.root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
}

func (f *folder) remove(name string) error {
	if err := f.step("remove"); err != nil {
		return err
	}
	return f.discard(name)
}

// discard also guards cleanup, which deliberately does not call step after cancellation.
func (f *folder) discard(name string) error {
	release, err := f.power.Hold()
	if err != nil {
		return err
	}
	defer release()
	if err := f.root.Remove(name); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// save compresses the copy of the catalog at path into a new backup. The file gets
// its name only when it is complete, on the disk, and was read back.
func (f *folder) save(ctx context.Context, path string, made time.Time) (file File, err error) {
	made = made.UTC().Truncate(time.Second)
	for { // two backups within a second are possible with a small catalog
		if err := f.step("look"); err != nil {
			return File{}, err
		}
		_, err := f.root.Lstat(f.name(made))
		if errors.Is(err, fs.ErrNotExist) {
			break
		}
		if err != nil {
			return File{}, err
		}
		made = made.Add(time.Second)
	}
	name := f.name(made)
	part := name + unfinished
	w, err := f.create(part)
	if err != nil {
		return File{}, err
	}
	defer func() {
		if err != nil {
			w.Close()       // again, if it was closed
			f.discard(part) // without a step, as in prepare
		}
	}()

	size, err := pack(ctx, &steady{w: w, step: f.step, power: f.power}, path)
	if err == nil {
		err = f.step("sync")
	}
	if err == nil {
		err = w.Sync()
	}
	// A network share can report only here that something was not written.
	if closeErr := w.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return File{}, err
	}
	stored, err := f.readBack(ctx, part, size)
	if err != nil {
		return File{}, err
	}

	if err := f.step("rename"); err != nil {
		return File{}, err
	}
	if err := f.rename(part, name); err != nil {
		return File{}, err
	}
	return File{name, stored, made}, f.syncFolder()
}

func (f *folder) rename(from, to string) error {
	release, err := f.power.Hold()
	if err != nil {
		return err
	}
	defer release()
	return f.root.Rename(from, to)
}

// readBack checks that the file has a database of this size in it. zstd compares the
// checksum. It returns the size of the file.
func (f *folder) readBack(ctx context.Context, name string, size int64) (int64, error) {
	if err := f.step("read"); err != nil {
		return 0, err
	}
	r, err := f.root.Open(name)
	if err != nil {
		return 0, err
	}
	defer r.Close()
	info, err := r.Stat()
	if err != nil {
		return 0, err
	}
	var n counter
	from := &steadyReader{r: r, step: f.step}
	if err := Unpack(ctx, &n, from); err != nil {
		if from.failed || ctx.Err() != nil {
			return 0, err
		}
		return 0, fmt.Errorf("%w: %w", errAltered, err)
	}
	if int64(n) != size {
		return 0, fmt.Errorf("%w: %d bytes, not %d", errAltered, n, size)
	}
	return info.Size(), nil
}

// syncFolder makes the new name safe. Some network shares cannot do that, and then
// the server of the share decides.
func (f *folder) syncFolder() error {
	if err := f.step("sync folder"); err != nil {
		return err
	}
	dir, err := f.root.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	if err := dir.Sync(); !errors.Is(err, syscall.EINVAL) && !errors.Is(err, errors.ErrUnsupported) {
		return err
	}
	return nil
}

// rotate deletes the oldest backups until keep are left. The one that was just made
// always stays.
func (f *folder) rotate(now time.Time, keep int, made File) error {
	finished, _, err := f.list(now)
	if err != nil {
		return err
	}
	finished = slices.DeleteFunc(finished, func(b File) bool { return b.Name == made.Name })
	for _, old := range finished[min(max(keep-1, 0), len(finished)):] {
		if compressed, err := f.isCompressed(old.Name); err != nil {
			return err
		} else if !compressed {
			continue // whatever it is, it is not what save has written
		}
		if err := f.remove(old.Name); err != nil {
			return err
		}
	}
	return nil
}

func (f *folder) isCompressed(name string) (bool, error) {
	if err := f.step("read"); err != nil {
		return false, err
	}
	r, err := f.root.Open(name)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil // deleted in this moment
	}
	if err != nil {
		return false, err
	}
	defer r.Close()
	var begin [4]byte
	_, err = io.ReadFull(r, begin[:])
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		return false, nil
	}
	return string(begin[:]) == "\x28\xb5\x2f\xfd", err
}

// steady writes a file and syncs it now and then.
type steady struct {
	w        *os.File
	step     func(string) error
	unsynced int
	power    *storage.Power
}

func (s *steady) Write(p []byte) (int, error) {
	if err := s.step("write"); err != nil {
		return 0, err
	}
	n, err := s.write(p)
	if s.unsynced += n; err == nil && s.unsynced >= syncEvery {
		s.unsynced = 0
		if err := s.step("sync"); err != nil {
			return n, err
		}
		err = s.w.Sync()
	}
	return n, err
}

func (s *steady) write(p []byte) (int, error) {
	release, err := s.power.Hold()
	if err != nil {
		return 0, err
	}
	defer release()
	return s.w.Write(p)
}

// steadyReader remembers whether reading has failed, because a decoder does not say
// whether an error came from the file or from what is in it.
type steadyReader struct {
	r      io.Reader
	step   func(string) error
	failed bool
}

func (s *steadyReader) Read(p []byte) (int, error) {
	err := s.step("read")
	n := 0
	if err == nil {
		n, err = s.r.Read(p)
	}
	s.failed = s.failed || err != nil && err != io.EOF
	return n, err
}

type counter int64

func (c *counter) Write(p []byte) (int, error) {
	*c += counter(len(p))
	return len(p), nil
}
