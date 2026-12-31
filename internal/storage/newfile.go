package storage

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/unix"

	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/filemeta"
	"github.com/tapeshelf-org/tapeshelf/internal/guard"
)

// This file is the only place where tapeshelf writes below the storage folder: it makes
// files that come back from a tape.
//
// A file gets its content under another name in the folder where it goes. Only when all of
// it is there and on the disk does it get its final name, in one step that fails if somebody
// has that name by now. So a half file never looks like a whole one, and nothing that was
// there before is replaced, unless the caller asks for that. No link is followed, as
// everywhere in this package.

// syncLimit is how long a disk may take to store what it has got of one file.
const syncLimit = 10 * time.Minute

// temporary is how the names begin of files that are not complete. ReadFolder leaves them
// out, so a scan never takes one for a file of the user.
const temporary = ".tapeshelf-restore-"

// RestoreFolder is the folder in the storage folder for files that come back, unless
// somebody chooses another one.
const RestoreFolder = "restore"

// Temporary returns the path under which a file gets its content. The number of the job and
// that of the file in it make it unique.
func Temporary(file string, job, n int64) string {
	return path.Join(path.Dir(file), fmt.Sprintf("%s%d-%d", temporary, job, n))
}

// FreeBytes returns how much can be written to a place.
func (f *Folders) FreeBytes(ctx context.Context, at Place) (int64, error) {
	return guard.Within(ctx, &f.guard, fmt.Sprint("free ", at.ID), answerLimit, func(context.Context) (int64, error) {
		return f.free(path.Join(at.root, at.Path))
	})
}

// Destination returns the path of a folder into which files shall come back, relative to the
// storage folder and "" for that itself, and the place where it is. It need not exist. Its
// *fault.Error has the field "to".
func (f *Folders) Destination(ctx context.Context, folder string) (string, Place, error) {
	rel, err := f.relative(folder)
	if err != nil || folder == "" {
		return "", Place{}, fault.Invalid("to", "must be a folder in "+f.Root+", without \"..\".")
	}
	if err := CheckName(rel); rel != "" && err != nil {
		return "", Place{}, fault.Invalid("to", "has a name that is too long or not allowed.")
	}
	for _, own := range []string{f.Data, f.Staging} {
		if _, inside := within(own, path.Join(f.Root, rel)); inside && own != "" {
			return "", Place{}, fault.Invalid("to", "must not be in "+own+", which tapeshelf uses itself.")
		}
	}
	places, err := f.Places(ctx)
	if err != nil {
		return "", Place{}, err
	}
	at, ok := PlaceOf(places, rel)
	if !ok {
		return "", Place{}, fault.New(fault.SourceUnreachable, "%s does not exist.", f.Root)
	}
	// A link would lead somewhere else, so it is better to say it at once. Creating a file
	// looks again.
	_, err = guard.Within(ctx, &f.guard, fmt.Sprint("new ", at.ID), listLimit, func(context.Context) (struct{}, error) {
		folder, err := openFolder(at.root, rel)
		if err != nil {
			return struct{}{}, err
		}
		return struct{}{}, folder.Close()
	})
	switch {
	case err == nil, errors.Is(err, fs.ErrNotExist):
	case errors.Is(err, errLink):
		return "", Place{}, fault.Invalid("to", "goes through a symbolic link. Links are not followed, so give the folder that it points to.")
	case errors.Is(err, unix.ENOTDIR):
		return "", Place{}, fault.Invalid("to", "is a file, or is below one.")
	default:
		return "", Place{}, explain(path.Join(f.Root, rel), err)
	}
	return rel, at, nil
}

// PlaceOf returns the place in which a path below the storage folder lies.
func PlaceOf(places []Place, file string) (at Place, ok bool) {
	for _, p := range places {
		if (p.Path == "" || file == p.Path || strings.HasPrefix(file, p.Path+"/")) && (!ok || len(p.Path) > len(at.Path)) {
			at, ok = p, true
		}
	}
	return at, ok
}

// CheckName refuses what cannot be the path of a file below the storage folder. A catalog
// can come from a tape that somebody else has written.
func CheckName(file string) error {
	for name := range strings.SplitSeq(file, "/") {
		if name == "" || name == "." || name == ".." || strings.ContainsRune(name, 0) {
			return &fs.PathError{Op: "create", Path: file, Err: fs.ErrInvalid}
		}
		if len(name) > maxName {
			return &fs.PathError{Op: "create", Path: file, Err: unix.ENAMETOOLONG}
		}
	}
	return nil
}

// maxName is the longest name in the usual file systems, in bytes.
const maxName = 255

// NewFile is a file under its temporary name.
type NewFile struct {
	folders *Folders
	at      Place
	path    string
	file    *os.File
	buffer  []byte
	// stuck means that a call may still use file and buffer.
	stuck bool
	// Refused counts what the system did not allow for the folders that Create has made: the
	// "owner", the "group" or the "permissions". It is set also if Create fails.
	Refused map[string]int64
}

// Creation says how Create makes a file.
type Creation struct {
	// Private means that only the owner can read the file, until Finish gives it its
	// permissions.
	Private bool
	// Follow is for files that come to another folder than the one where they were. The folders
	// that are made then get their permissions from the folder above them, and not only its
	// owner and group; see rightsBelow. Details has the same for the file.
	Follow bool
}

// Create makes an empty file, and the folders above it that are missing. They get the owner
// and the group of the folder in which they are made. A folder that exists stays as it is. It
// is an error if the file exists.
func (f *Folders) Create(ctx context.Context, at Place, temporary string, how Creation) (*NewFile, error) {
	mode := uint32(0o666)
	if how.Private {
		mode = 0o600
	}
	return f.newFile(ctx, at, temporary, &maker{follow: how.Follow}, unix.O_RDWR|unix.O_CREAT|unix.O_EXCL, mode)
}

// Reopen opens a file that Create has made, to go on with it.
func (f *Folders) Reopen(ctx context.Context, at Place, temporary string) (*NewFile, error) {
	return f.newFile(ctx, at, temporary, nil, unix.O_RDWR, 0)
}

func (f *Folders) newFile(ctx context.Context, at Place, file string, folders *maker, flags int, mode uint32) (*NewFile, error) {
	if err := CheckName(file); err != nil {
		return nil, err
	}
	n := &NewFile{folders: f, at: at, path: file}
	refused := make(chan map[string]int64, 1) // the call can go on after nobody waits for it any more
	opened, err := writing(ctx, f, at, scanLimit, func(ctx context.Context) (*os.File, error) {
		if folders != nil {
			defer func() { refused <- folders.refused }()
		}
		dir, err := folderOf(at.root, file, folders)
		if err != nil {
			return nil, err
		}
		defer dir.Close()
		for {
			fd, err := unix.Openat(int(dir.Fd()), path.Base(file), flags|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, mode)
			switch {
			case err == unix.EINTR:
				continue
			case err != nil:
				return nil, &fs.PathError{Op: "create", Path: file, Err: err}
			case ctx.Err() != nil: // nobody waits for it any more
				unix.Close(fd)
				return nil, ctx.Err()
			}
			return os.NewFile(uintptr(fd), file), nil
		}
	})
	n.file = opened
	select {
	case n.Refused = <-refused:
	default:
	}
	return n, err
}

// writing makes a call that changes something. Those for one place take turns.
func writing[T any](ctx context.Context, f *Folders, at Place, limit time.Duration, do func(context.Context) (T, error)) (T, error) {
	return guard.Within(ctx, &f.guard, writingKey(at), limit, func(ctx context.Context) (T, error) {
		release, err := f.Power.Hold()
		if err != nil {
			var nothing T
			return nothing, err
		}
		defer release()
		return do(ctx)
	})
}

// Power is for tests that cut the power of a server whose process goes on for a moment, as
// those of test/e2e do. After Cut, the Folders and catalog backups that have it change nothing
// below the storage folder any more, as after a real power cut. Its zero value is on.
type Power struct {
	mu  sync.RWMutex
	off bool
}

// ErrPowerOff is the error of every change after Power.Cut.
var ErrPowerOff = errors.New("the power is off")

// Cut waits for the changes that have begun, and refuses all later ones.
func (p *Power) Cut() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.off = true
}

// Hold begins a change and returns the function that ends it, or ErrPowerOff. Call the
// returned function before Cut. A nil Power is always on. Catalog backups use it too.
func (p *Power) Hold() (release func(), err error) {
	if p == nil {
		return func() {}, nil
	}
	p.mu.RLock()
	if p.off {
		p.mu.RUnlock()
		return nil, ErrPowerOff
	}
	return p.mu.RUnlock, nil
}

func writingKey(at Place) string { return fmt.Sprint("new ", at.ID) }

// maker makes folders for files that come back.
type maker struct {
	follow  bool             // see Creation
	refused map[string]int64 // see NewFile
}

// folderOf opens the folder of a file, and lets create make it first if that is not nil.
func folderOf(root, file string, create *maker) (*os.File, error) {
	rel := path.Dir(file)
	if rel == "." {
		rel = ""
	}
	dir, err := openFolder(root, rel)
	if create == nil || !errors.Is(err, fs.ErrNotExist) || rel == "" {
		return dir, err
	}
	above, err := folderOf(root, rel, create)
	if err != nil {
		return nil, err
	}
	defer above.Close()
	var info unix.Stat_t
	if err := unix.Fstat(int(above.Fd()), &info); err != nil {
		return nil, &fs.PathError{Op: "stat", Path: path.Dir(rel), Err: err}
	}
	name, mode, made := path.Base(rel), uint32(0o777), false
	if create.follow {
		mode = rightsBelow(uint32(info.Mode))
		made = info.Mode&unix.S_ISGID != 0 && !inGroup(int(info.Gid)) && makeExactly(above, name, mode)
	}
	err = nil
	if !made {
		err = unix.Mkdirat(int(above.Fd()), name, mode)
	}
	if err != nil && err != unix.EEXIST {
		return nil, &fs.PathError{Op: "mkdir", Path: rel, Err: err}
	}
	dir, failed := openFolder(root, rel)
	if err == nil && failed == nil {
		create.arrange(int(dir.Fd()), &info, mode)
	}
	return dir, failed
}

// rightsBelow returns the mode of a folder for files that come back, from that of the folder
// above it. Its group can write if that of the folder above can, so that whoever may use that
// one can also tidy up. Others can never write, and see only what they see above. With setgid,
// what is made in the folder later gets its group too.
func rightsBelow(above uint32) uint32 { return unix.S_ISGID | 0o700 | above&0o075 }

// inGroup says whether this process is in a group.
func inGroup(gid int) bool {
	groups, _ := os.Getgroups()
	return gid == os.Getegid() || slices.Contains(groups, gid)
}

// arrange gives a new folder the owner and the group of the one above it, and with follow the
// mode. In a container, tapeshelf is root. Without this, the user could not delete what has come
// back. What the system does not allow is only counted.
//
// chmod takes setgid away without an error if the process is not in the group, unless it has the
// capability FSETID, which the container does not have. So the mode comes before the group. If
// the folder has the group from the one above it already, makeExactly has made it, and only
// an access control list can have changed its permissions.
func (m *maker) arrange(fd int, above *unix.Stat_t, mode uint32) {
	var info unix.Stat_t
	if unix.Fstat(fd, &info) != nil {
		return
	}
	if m.follow && uint32(info.Mode)&0o7777 != mode && (info.Mode&unix.S_ISGID == 0 || inGroup(int(info.Gid))) {
		if unix.Fchmod(fd, mode) != nil {
			_ = unix.Fchmod(fd, mode&0o777) // a Mac refuses setgid for the group of somebody else
		}
	}
	if info.Uid != above.Uid || info.Gid != above.Gid {
		// Only root can give a folder away, but others can give it one of their groups.
		if filemeta.Chown(fd, int(above.Uid), int(above.Gid)) != nil && info.Gid != above.Gid {
			_ = filemeta.Chown(fd, -1, int(above.Gid))
		}
	}
	if unix.Fstat(fd, &info) != nil {
		return
	}
	for what, refused := range map[string]bool{
		"owner":       info.Uid != above.Uid,
		"group":       info.Gid != above.Gid,
		"permissions": m.follow && mode&0o777&^uint32(info.Mode) != 0,
	} {
		if refused {
			if m.refused == nil {
				m.refused = map[string]int64{}
			}
			m.refused[what]++
		}
	}
}

// WriteAt writes a part of the content.
func (n *NewFile) WriteAt(ctx context.Context, p []byte, offset int64) error {
	if n.stuck {
		return guard.ErrNoAnswer
	}
	// The caller uses p again, also if this call never returns from the disk.
	n.buffer = append(n.buffer[:0], p...)
	file, content := n.file, n.buffer
	return n.do(ctx, scanLimit, func() error {
		_, err := file.WriteAt(content, offset)
		return err
	})
}

func (n *NewFile) do(ctx context.Context, limit time.Duration, f func() error) error {
	if n.stuck {
		return guard.ErrNoAnswer
	}
	_, err := writing(ctx, n.folders, n.at, limit, func(context.Context) (struct{}, error) { return struct{}{}, f() })
	n.stuck = err != nil && (errors.Is(err, guard.ErrNoAnswer) || ctx.Err() != nil)
	return err
}

// Writer returns a writer that begins at an offset.
func (n *NewFile) Writer(ctx context.Context, offset int64) io.Writer {
	return writerFunc(func(p []byte) (int, error) {
		if err := n.WriteAt(ctx, p, offset); err != nil {
			return 0, err
		}
		offset += int64(len(p))
		return len(p), nil
	})
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// ReadAt reads a part of the content, as io.ReaderAt does.
func (n *NewFile) ReadAt(ctx context.Context, p []byte, offset int64) (int, error) {
	content := make([]byte, len(p))
	var count int
	var end error
	file := n.file
	err := n.do(ctx, scanLimit, func() error {
		read, err := file.ReadAt(content, offset)
		if err == io.EOF {
			count, end = read, io.EOF
			return nil
		}
		count = read
		return err
	})
	if err != nil {
		return 0, err
	}
	return copy(p, content[:count]), end
}

// Details is what a file gets besides its content.
type Details struct {
	ModTime    time.Time
	Owner      *filemeta.Owner // nil if it is not known
	Attributes filemeta.Attributes
	// Follow is for a file that comes to another folder than the one where it was; see
	// filemeta.Follow.
	Follow bool
}

// Finish gives a file that has all of its content the rest. refused is what the system does
// not allow; see filemeta.Apply. The file is safe only after Store.
func (n *NewFile) Finish(ctx context.Context, d Details) (refused []string, err error) {
	file, at, name := n.file, n.at, n.path
	var found []string
	err = n.do(ctx, scanLimit, func() error {
		var err error
		if found, err = filemeta.Apply(file, d.Owner, d.Attributes); err != nil {
			return err
		}
		dir, err := folderOf(at.root, name, nil)
		if err != nil {
			return err
		}
		defer dir.Close()
		if d.Follow {
			var folder unix.Stat_t
			if err := unix.Fstat(int(dir.Fd()), &folder); err != nil {
				return &fs.PathError{Op: "stat", Path: path.Dir(name), Err: err}
			}
			more, err := filemeta.Follow(file, d.Owner, filemeta.OwnerOf(&folder))
			if err != nil {
				return err
			}
			for _, what := range more {
				if !slices.Contains(found, what) {
					found = append(found, what)
				}
			}
		}
		stamp := unix.NsecToTimespec(d.ModTime.UnixNano())
		err = unix.UtimesNanoAt(int(dir.Fd()), path.Base(name), []unix.Timespec{stamp, stamp}, unix.AT_SYMLINK_NOFOLLOW)
		if errors.Is(err, unix.EPERM) || errors.Is(err, unix.EINVAL) {
			found = append(found, "time") // such as a year that the file system cannot store
		} else if err != nil {
			return &fs.PathError{Op: "set the time of", Path: name, Err: err}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return found, nil
}

// Store waits until some files are on the disk, and closes them, also after an error. A disk
// stores many files at once nearly as fast as one, so do not call it for each.
func (f *Folders) Store(ctx context.Context, files []*NewFile) (err error) {
	for len(files) > 0 {
		at := files[0].at
		var here, others []*NewFile
		for _, n := range files {
			if n.at.ID == at.ID {
				here = append(here, n)
			} else {
				others = append(others, n)
			}
		}
		files = others
		_, failed := writing(ctx, f, at, syncLimit, func(context.Context) (struct{}, error) {
			errs := make([]error, len(here))
			turns := make(chan struct{}, syncsAtOnce)
			var all sync.WaitGroup
			for i, n := range here {
				turns <- struct{}{}
				all.Go(func() {
					errs[i] = syncFile(n.file)
					<-turns
				})
			}
			all.Wait()
			return struct{}{}, errors.Join(errs...)
		})
		for _, n := range here {
			n.stuck = n.stuck || failed != nil && (errors.Is(failed, guard.ErrNoAnswer) || ctx.Err() != nil)
			failed = errors.Join(failed, n.Close())
		}
		err = errors.Join(err, failed)
	}
	return err
}

const syncsAtOnce = 16

// syncFile is not os.File.Sync, which takes much longer on a Mac.
func syncFile(f *os.File) error {
	for {
		if err := unix.Fsync(int(f.Fd())); err != unix.EINTR {
			if err != nil {
				return &fs.PathError{Op: "sync", Path: f.Name(), Err: err}
			}
			return nil
		}
	}
}

// Close closes the file and leaves it where it is. It never waits for a call that hangs. A
// share can say only now that it could not store something.
func (n *NewFile) Close() error {
	if n.stuck {
		n.folders.closeAfter(context.Background(), writingKey(n.at), guard.ErrNoAnswer, n.file)
		return guard.ErrNoAnswer
	}
	err := n.do(context.Background(), scanLimit, n.file.Close)
	if errors.Is(err, ErrPowerOff) {
		// Only in a test, whose process would keep the file open otherwise. Its disk is local,
		// so closing changes nothing there.
		return n.file.Close()
	}
	return err
}

// Remove deletes a file under its temporary name, if it is there.
func (f *Folders) Remove(ctx context.Context, at Place, file string) error {
	if !strings.HasPrefix(path.Base(file), temporary) {
		return fmt.Errorf("%s is not a temporary file", file)
	}
	_, err := writing(ctx, f, at, scanLimit, func(context.Context) (struct{}, error) {
		dir, err := folderOf(at.root, file, nil)
		if err == nil {
			defer dir.Close()
			err = unix.Unlinkat(int(dir.Fd()), path.Base(file), 0)
		}
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, unix.ENOTDIR) || errors.Is(err, errLink) {
			err = nil
		}
		return struct{}{}, err
	})
	return err
}

// Exists says whether a name is in use, by whatever it is.
func (f *Folders) Exists(ctx context.Context, at Place, file string) (bool, error) {
	return writing(ctx, f, at, scanLimit, func(context.Context) (bool, error) {
		dir, err := folderOf(at.root, file, nil)
		if err == nil {
			defer dir.Close()
			var info unix.Stat_t
			err = lstat(int(dir.Fd()), path.Base(file), &info)
		}
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return err == nil, err
	})
}

// Conflict says what happens to a file that comes to a place where one is already.
type Conflict string

const (
	// Rename gives the new file another name.
	Rename Conflict = "rename"
	// Skip leaves the new file out.
	Skip Conflict = "skip"
	// Overwrite replaces the old file. Only a regular file is ever replaced: for a folder,
	// a link or anything else it is the same as Rename.
	Overwrite Conflict = "overwrite"
)

// Conflicts has every Conflict.
var Conflicts = []Conflict{Rename, Skip, Overwrite}

// Settle gives a file that was finished its final name, in the same folder. It returns the
// name that it has got, or "" if it was left out. If it is called again after an
// interruption, it is an error that matches fs.ErrNotExist when the file has its name
// already.
func (f *Folders) Settle(ctx context.Context, at Place, temporary, name string, how Conflict) (string, error) {
	if err := CheckName(name); err != nil {
		return "", err
	}
	return writing(ctx, f, at, scanLimit, func(context.Context) (string, error) {
		folder, err := folderOf(at.root, name, nil)
		if err != nil {
			return "", err
		}
		defer folder.Close()
		dir, from := int(folder.Fd()), path.Base(temporary)
		var mine unix.Stat_t
		if err := lstat(dir, from, &mine); err != nil {
			return "", &fs.PathError{Op: "stat", Path: temporary, Err: err}
		}
		for i := range maxTries {
			base := numbered(path.Base(name), i)
			as := path.Join(path.Dir(name), base)
			err := renameNew(dir, from, base)
			if err == nil {
				return as, nil
			}
			if !errors.Is(err, fs.ErrExist) {
				return "", &fs.PathError{Op: "rename", Path: temporary, Err: err}
			}
			var other unix.Stat_t
			if err := lstat(dir, base, &other); err == unix.ENOENT {
				continue // it has just gone, so the next name is as good
			} else if err != nil {
				return "", &fs.PathError{Op: "stat", Path: as, Err: err}
			}
			switch {
			case other.Dev == mine.Dev && other.Ino == mine.Ino:
				// An interruption between the two halves of linkNew.
				return as, unix.Unlinkat(dir, from, 0)
			case how == Skip:
				return "", unix.Unlinkat(dir, from, 0)
			case how == Overwrite && other.Mode&unix.S_IFMT == unix.S_IFREG:
				if err := unix.Renameat(dir, from, dir, base); err != nil {
					return "", &fs.PathError{Op: "rename", Path: temporary, Err: err}
				}
				return as, nil
			}
		}
		return "", &fs.PathError{Op: "rename", Path: temporary, Err: fs.ErrExist}
	})
}

// Settled returns the name that Settle has given a file before an interruption: the first one of
// those that it tries under which a file has this content. The error matches fs.ErrNotExist if there
// is none, because somebody has deleted the file, or it was left out.
func (f *Folders) Settled(ctx context.Context, at Place, name string, size int64, content [32]byte, how Conflict) (string, error) {
	for i := range maxTries {
		as := path.Join(path.Dir(name), numbered(path.Base(name), i))
		same, err := f.has(ctx, at, as, size, content)
		if same || err != nil {
			return as, err
		}
		if how == Skip {
			break
		}
	}
	return "", &fs.PathError{Op: "find", Path: name, Err: fs.ErrNotExist}
}

// has says whether a file has a content. One that cannot be read counts as another one.
func (f *Folders) has(ctx context.Context, at Place, file string, size int64, content [32]byte) (bool, error) {
	n, err := f.newFile(ctx, at, file, nil, unix.O_RDONLY, 0)
	if errors.Is(err, fs.ErrPermission) || errors.Is(err, unix.ELOOP) || errors.Is(err, unix.ENXIO) || errors.Is(err, unix.EOPNOTSUPP) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer n.Close()
	var info fs.FileInfo
	err = n.do(ctx, scanLimit, func() (err error) { info, err = n.file.Stat(); return err })
	if err != nil || !info.Mode().IsRegular() || info.Size() != size {
		return false, err
	}
	hash, block := sha256.New(), make([]byte, 1<<20)
	for read := int64(0); read < size; {
		got, err := n.ReadAt(ctx, block, read)
		if got == 0 && err != io.EOF {
			return false, err
		}
		if got == 0 {
			return false, nil // it has become shorter
		}
		hash.Write(block[:got])
		read += int64(got)
	}
	return [32]byte(hash.Sum(nil)) == content, nil
}

// maxTries is how many names are tried for one file.
const maxTries = 10000

// numbered returns the name that a file gets if the ones before are in use: "a.jpg",
// "a.jpg.restored", "a.jpg.restored-2", and so on.
func numbered(name string, i int) string {
	if i == 0 {
		return name
	}
	end := ".restored"
	if i > 1 {
		end += fmt.Sprint("-", i)
	}
	if cut := maxName - len(end); len(name) > cut {
		for cut > 0 && !utf8.RuneStart(name[cut]) {
			cut--
		}
		name = name[:cut]
	}
	return name + end
}

// renameNew gives a file in a folder another name there, and fails with EEXIST if something
// has that name.
func renameNew(dir int, from, to string) error {
	err := noReplace(dir, from, to)
	if cannot(err) { // such as NFS and SMB
		return linkNew(dir, from, to)
	}
	return err
}

// link and rename are variables for tests, as noReplace is.
var (
	link   = unix.Linkat
	rename = unix.Renameat
)

// linkNew is renameNew for a file system that cannot do that in one step. A name that is in
// use is safe here too.
func linkNew(dir int, from, to string) error {
	err := link(dir, from, dir, to, 0)
	if err == nil {
		return unix.Unlinkat(dir, from, 0)
	}
	if err == unix.EEXIST {
		return err
	}
	// There are no hard links either, as on many shares. So take the name with an empty file
	// that only this call can have made, and replace that one.
	fd, err := unix.Openat(dir, to, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return err
	}
	var mine, now unix.Stat_t
	err = unix.Fstat(fd, &mine)
	unix.Close(fd)
	if err != nil {
		return err
	}
	if err := lstat(dir, to, &now); err != nil {
		return err
	}
	if now.Dev != mine.Dev || now.Ino != mine.Ino || now.Size != 0 {
		return unix.EEXIST // somebody else has taken it since
	}
	err = rename(dir, from, dir, to)
	// The empty file must not stay. It is still the one from above if nobody has touched it since.
	if err != nil && lstat(dir, to, &now) == nil && now.Dev == mine.Dev && now.Ino == mine.Ino && now.Size == 0 {
		err = errors.Join(err, unix.Unlinkat(dir, to, 0))
	}
	return err
}

// cannot says whether an error means that the file system does not know the call.
func cannot(err error) bool {
	for _, one := range []error{unix.EINVAL, unix.ENOSYS, unix.ENOTSUP, unix.EOPNOTSUPP} {
		if errors.Is(err, one) {
			return true
		}
	}
	return false
}

// SyncFolder makes the names in the folder of a file survive a power cut.
func (f *Folders) SyncFolder(ctx context.Context, at Place, file string) error {
	_, err := writing(ctx, f, at, syncLimit, func(context.Context) (struct{}, error) {
		dir, err := folderOf(at.root, file, nil)
		if err != nil {
			return struct{}{}, err
		}
		defer dir.Close()
		if err := syncFile(dir); err != nil && !cannot(err) { // some shares cannot
			return struct{}{}, err
		}
		return struct{}{}, nil
	})
	return err
}

// Refusal says why a file could not be written.
type Refusal string

const (
	NoRefusal Refusal = ""
	// DiskFull, Hangs and CannotWrite concern everything that goes to the same place.
	DiskFull    Refusal = "full"
	Hangs       Refusal = "no_answer"
	CannotWrite Refusal = "cannot_write"
	// The others concern one file: BadName means that the file system cannot have the name,
	// InTheWay that a file or a link is where a folder must be, TooLarge that no file can be
	// so large there, and NotAllowed that the folder does not belong to tapeshelf.
	BadName    Refusal = "name"
	InTheWay   Refusal = "in_the_way"
	TooLarge   Refusal = "too_large"
	NotAllowed Refusal = "forbidden"
)

// WhyNot sorts the errors of Create, NewFile and Settle.
func WhyNot(err error) Refusal {
	is := func(codes ...error) bool {
		for _, code := range codes {
			if errors.Is(err, code) {
				return true
			}
		}
		return false
	}
	switch {
	case err == nil:
		return NoRefusal
	case is(unix.ENOSPC, unix.EDQUOT):
		return DiskFull
	case Why(err) == NoAnswer:
		return Hangs
	case is(unix.ENAMETOOLONG, unix.EILSEQ, unix.EINVAL, fs.ErrInvalid):
		return BadName
	case is(unix.ENOTDIR, errLink, unix.ELOOP):
		return InTheWay
	case is(unix.EFBIG):
		return TooLarge
	case is(fs.ErrPermission):
		return NotAllowed
	}
	return CannotWrite
}
