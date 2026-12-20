package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/filemeta"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/guard"
)

// This file is for the scanner. It says what is mounted where, lists folders and
// opens files. No call waits for ever for a share that is gone, see the package guard.

// scanLimit is how long a share may take for the next thousand files of a folder or
// for the next block of a file. A cloud mount can need a minute for the first answer
// about a large folder. Nobody waits for a scan, so it is longer than listLimit.
const scanLimit = 2 * time.Minute

// Place is where something is mounted under the storage folder, and the storage
// folder itself.
type Place struct {
	// ID changes when something is mounted again at the same path.
	ID   int
	Path string // relative to the storage folder, "" for itself
	Kind Kind
	// Identity is the same as long as the same thing is mounted there, also after a
	// restart.
	Identity string
	// Disk is the same for places that share a disk, a server or a line as far as one
	// can tell. Reading from two of them at the same time is slower than one after the
	// other.
	Disk string
	// ReadOnly means that nothing can be written there.
	ReadOnly bool
	// InContainer means that the files are in the container itself, and go when that is made
	// anew: something is mounted inside the storage folder, but not here.
	InContainer bool

	root string // the storage folder without links
}

// Places returns the storage folder and everything that is mounted below it, in the
// order of the paths.
func (f *Folders) Places(ctx context.Context) ([]Place, error) {
	v, err := f.view(ctx)
	if err != nil {
		return nil, err
	}
	mounted := v.below(v.root)
	inContainer := false
	if len(mounted) == 0 || mounted[0].path != v.root {
		if on, ok := v.at(v.root); ok {
			inContainer = on.filesystem == "overlay" && len(mounted) > 0
			rest, _ := within(on.path, v.root)
			on.root, on.path = path.Join(on.root, rest), v.root
			mounted = slices.Insert(mounted, 0, on)
		}
	}
	places := make([]Place, len(mounted))
	for i, m := range mounted {
		rest, _ := within(v.root, m.path)
		places[i] = Place{
			ID: m.id, Path: rest, Kind: kindOf(m.filesystem), Disk: diskOf(m), root: v.root,
			Identity: strings.Join([]string{m.filesystem, m.source, m.root}, "\n"),
			ReadOnly: m.readOnly, InContainer: inContainer && i == 0,
		}
	}
	return places, nil
}

// diskOf returns the server of a share, the pool of ZFS, or the device.
func diskOf(m mountPoint) string {
	switch {
	case kindOf(m.filesystem) == Cloud:
		return "cloud " + m.path
	case strings.HasPrefix(m.source, "//"): // //server/share
		server, _, _ := strings.Cut(m.source[2:], "/")
		return "server " + server
	case kindOf(m.filesystem) == Network:
		server, _, _ := strings.Cut(m.source, ":/")
		return "server " + server
	case m.filesystem == "zfs":
		pool, _, _ := strings.Cut(m.source, "/")
		return "pool " + pool
	}
	return "device " + m.source
}

// Entry is what a name in a folder is.
type Entry struct {
	Name    string
	Type    EntryType
	Size    int64 // only for a File, as the others below
	ModTime time.Time
	Owner   filemeta.Owner
}

// EntryType sorts the entries of a folder.
type EntryType int

const (
	File EntryType = iota
	Folder
	// Other is a link, a pipe, a socket or a device. tapeshelf does not archive them.
	Other
	// Unreadable is a file whose size and time the file system does not tell.
	Unreadable
)

// ReadFolder returns what is in a folder on a place, in the order of the bytes of
// the names. With an error it returns nothing, so a caller never takes a part for
// the whole. The path is relative to the storage folder. No link is followed.
func (f *Folders) ReadFolder(ctx context.Context, at Place, folder string) ([]Entry, error) {
	key := fmt.Sprint("scan ", at.ID)
	var entries []Entry
	list, err := guard.Within(ctx, &f.guard, key, scanLimit, func(context.Context) (*lister, error) {
		dir, err := openFolder(at.root, folder)
		if err != nil {
			return nil, err
		}
		return &lister{dir}, nil
	})
	if err != nil {
		return nil, err
	}
	for {
		// The limit is for each part, because a folder can have a million files.
		part, err := guard.Within(ctx, &f.guard, key, scanLimit, func(context.Context) ([]Entry, error) { return list.next(1000) })
		if err != nil && err != io.EOF {
			f.closeAfter(ctx, key, err, list.dir)
			return nil, err
		}
		entries = append(entries, part...)
		if err == io.EOF {
			break
		}
	}
	list.dir.Close()
	slices.SortFunc(entries, func(a, b Entry) int { return strings.Compare(a.Name, b.Name) })
	return entries, nil
}

// closeAfter closes a file or a folder after the last call for it has ended with err. A call
// for which nobody waits any more may still use its number, which another file could get. So
// it is closed after that call, and the caller does not wait for it.
func (f *Folders) closeAfter(ctx context.Context, key string, err error, file io.Closer) {
	if !errors.Is(err, guard.ErrNoAnswer) && ctx.Err() == nil {
		file.Close()
		return
	}
	returned := f.guard.Returned(key)
	go func() {
		if returned != nil {
			<-returned
		}
		file.Close() // this can hang too
	}()
}

type lister struct {
	dir interface {
		ReadDir(int) ([]fs.DirEntry, error)
		Fd() uintptr
		Close() error
	}
}

// next returns the next entries, and io.EOF with the last ones.
func (l *lister) next(count int) ([]Entry, error) {
	found, err := l.dir.ReadDir(count)
	entries := make([]Entry, 0, len(found))
	for _, e := range found {
		if strings.HasPrefix(e.Name(), temporary) {
			continue // a job brings it back at this moment
		}
		entry := Entry{Name: e.Name(), Type: Other}
		switch {
		case e.IsDir():
			entry.Type = Folder
		case e.Type().IsRegular():
			var info unix.Stat_t
			switch statErr := lstat(int(l.dir.Fd()), e.Name(), &info); {
			case statErr == unix.ENOENT:
				continue // removed since the folder was read
			case statErr != nil:
				entry.Type = Unreadable
			case info.Mode&unix.S_IFMT == unix.S_IFREG:
				entry.Type, entry.Size, entry.ModTime, entry.Owner = File, info.Size, modTime(&info), filemeta.OwnerOf(&info)
			}
		}
		entries = append(entries, entry)
	}
	return entries, err
}

func lstat(folder int, name string, info *unix.Stat_t) error {
	for {
		if err := unix.Fstatat(folder, name, info, unix.AT_SYMLINK_NOFOLLOW); err != unix.EINTR {
			return err
		}
	}
}

func modTime(info *unix.Stat_t) time.Time {
	seconds, nanoseconds := info.Mtim.Unix()
	return time.Unix(seconds, nanoseconds)
}

// Missing says for each name whether there is certainly no regular file with it in a
// folder. With an error nothing is certain.
func (f *Folders) Missing(ctx context.Context, at Place, folder string, names []string) ([]bool, error) {
	names = slices.Clone(names)
	return guard.Within(ctx, &f.guard, fmt.Sprint("scan ", at.ID), scanLimit, func(ctx context.Context) ([]bool, error) {
		missing := make([]bool, len(names))
		dir, err := openFolder(at.root, folder)
		if why := Why(err); why == NotThere {
			for i := range missing {
				missing[i] = true
			}
			return missing, nil
		}
		if err != nil {
			return nil, err
		}
		defer dir.Close()
		for i, name := range names {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			var info unix.Stat_t
			switch err := lstat(int(dir.Fd()), name, &info); err {
			case nil:
				missing[i] = info.Mode&unix.S_IFMT != unix.S_IFREG
			case unix.ENOENT:
				missing[i] = true
			default:
				return nil, err
			}
		}
		return missing, nil
	})
}

// ErrNoAttributes means that the file system has no extended attributes. That goes for the
// whole place.
var ErrNoAttributes = errors.New("the file system has no extended attributes")

// Attributes returns the extended attributes of files in a folder, for each name. It is nil
// for a file whose attributes cannot be read; that can be for lack of a permission, or
// because the file is gone. Each file takes a question of its own to the server of a share.
func (f *Folders) Attributes(ctx context.Context, at Place, folder string, names []string) ([]*filemeta.Attributes, error) {
	var all []*filemeta.Attributes
	// The limit is for each part, as in ReadFolder.
	for part := range slices.Chunk(slices.Clone(names), 1000) {
		found, err := guard.Within(ctx, &f.guard, fmt.Sprint("scan ", at.ID), scanLimit, func(ctx context.Context) ([]*filemeta.Attributes, error) {
			dir, err := openFolder(at.root, folder)
			if err != nil {
				return nil, err
			}
			defer dir.Close()
			var reader filemeta.Reader
			found := make([]*filemeta.Attributes, len(part))
			for i, name := range part {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				a, err := reader.Read(int(dir.Fd()), name)
				switch {
				case err == nil:
					found[i] = &a
				case errors.Is(err, errors.ErrUnsupported):
					return nil, ErrNoAttributes
				case Why(err) == NoAnswer:
					return nil, err
				}
			}
			return found, nil
		})
		if err != nil {
			return nil, err
		}
		all = append(all, found...)
	}
	return all, nil
}

// ErrChanged means that a file is not what it was when it was opened, so what was
// read of it may be a mixture.
var ErrChanged = errors.New("the file changed while it was read")

// ErrNotRegular means that a name is not a regular file any more.
var ErrNotRegular = errors.New("not a regular file")

// OpenedFile is a file that is read from the beginning to the end.
type OpenedFile struct {
	Size    int64
	ModTime time.Time

	folders *Folders
	key     string
	fd      int
	root    string
	path    string // relative
	read    int64
	kept    int64 // up to where the memory was given back
	stuck   bool  // a call still uses fd
}

// OpenFile opens a file on a place. It neither follows a link nor waits for a pipe,
// and does not change the time of the last access if it can avoid that.
func (f *Folders) OpenFile(ctx context.Context, at Place, file string) (*OpenedFile, error) {
	key := fmt.Sprint("read ", at.ID)
	o, err := guard.Within(ctx, &f.guard, key, scanLimit, func(ctx context.Context) (*OpenedFile, error) {
		fd, info, err := openRegular(at.root, file)
		if err == nil && ctx.Err() != nil {
			unix.Close(fd) // nobody waits for it any more
			err = ctx.Err()
		}
		if err != nil {
			return nil, err
		}
		return &OpenedFile{Size: info.Size, ModTime: modTime(&info), fd: fd}, nil
	})
	if err != nil {
		return nil, err
	}
	o.folders, o.key, o.root, o.path = f, key, at.root, file
	return o, nil
}

func openRegular(root, file string) (int, unix.Stat_t, error) {
	var info unix.Stat_t
	folder, name := path.Split(file)
	dir, err := openFolder(root, strings.TrimSuffix(folder, "/"))
	if err != nil {
		return 0, info, err
	}
	defer dir.Close()
	fd, err := openForTest(int(dir.Fd()), name)
	if err == unix.ELOOP {
		err = ErrNotRegular // a link
	}
	if err != nil {
		return 0, info, &fs.PathError{Op: "open", Path: file, Err: err}
	}
	if err = unix.Fstat(fd, &info); err == nil && info.Mode&unix.S_IFMT != unix.S_IFREG {
		err = ErrNotRegular
	}
	if err != nil {
		unix.Close(fd)
		return 0, info, &fs.PathError{Op: "stat", Path: file, Err: err}
	}
	return fd, info, nil
}

// Read fills p as far as one call of the system does. After an error, p must not be
// used for anything else, because a call that hangs may still write to it.
func (o *OpenedFile) Read(ctx context.Context, p []byte) (int, error) {
	if o.stuck {
		return 0, guard.ErrNoAnswer
	}
	fd, at, kept := o.fd, o.read, o.kept
	n, err := guard.Within(ctx, &o.folders.guard, o.key, scanLimit, func(context.Context) (int, error) {
		for {
			n, err := unix.Read(fd, p)
			if err == unix.EINTR {
				continue
			}
			// A scan of terabytes must not push everything else out of the memory.
			if at-kept >= 64<<20 || n == 0 {
				forget(fd, kept, at-kept)
			}
			return n, err
		}
	})
	if err != nil {
		o.stuck = errors.Is(err, guard.ErrNoAnswer) || ctx.Err() != nil
		return 0, err
	}
	if at-kept >= 64<<20 || n == 0 {
		o.kept = at
	}
	if n <= 0 {
		return 0, io.EOF
	}
	o.read += int64(n)
	return n, nil
}

// Check returns ErrChanged unless everything that was read is one version of the
// file. It compares the open file, which shows a change in place, and opens the path
// again, which shows that the file was replaced and makes NFS ask the server. The
// pipeline does the same for files that go to a tape.
func (o *OpenedFile) Check(ctx context.Context) error {
	if !o.stuck && o.read != o.Size {
		return ErrChanged
	}
	return o.Unchanged(ctx)
}

// Unchanged is Check for a file that another program has read, with Handle or Path.
func (o *OpenedFile) Unchanged(ctx context.Context) error {
	if o.stuck {
		return guard.ErrNoAnswer
	}
	fd, root, file, size, modified := o.fd, o.root, o.path, o.Size, o.ModTime
	same := func(info *unix.Stat_t) bool { return info.Size == size && modTime(info).Equal(modified) }
	_, err := guard.Within(ctx, &o.folders.guard, o.key, scanLimit, func(context.Context) (struct{}, error) {
		var info unix.Stat_t
		if err := unix.Fstat(fd, &info); err != nil {
			return struct{}{}, err
		}
		if !same(&info) {
			return struct{}{}, ErrChanged
		}
		again, info, err := openRegular(root, file)
		if err != nil {
			return struct{}{}, err
		}
		unix.Close(again)
		if !same(&info) {
			return struct{}{}, ErrChanged
		}
		return struct{}{}, nil
	})
	o.stuck = err != nil && (errors.Is(err, guard.ErrNoAnswer) || ctx.Err() != nil)
	return err
}

// Path returns the absolute path of the file, for a program that cannot use Handle.
func (o *OpenedFile) Path() string { return path.Join(o.root, o.path) }

// Handle returns another handle of the open file for a program that tapeshelf starts.
// Both have the same position, so do not use Read as well. Only that program may read
// from it, because a share that is gone would hold up tapeshelf for ever. Close it
// before the file.
func (o *OpenedFile) Handle() (*os.File, error) {
	fd, err := unix.FcntlInt(uintptr(o.fd), unix.F_DUPFD_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), o.path), nil
}

// Close closes the file. It never waits.
func (o *OpenedFile) Close() {
	if returned := o.folders.guard.Returned(o.key); o.stuck && returned != nil { // as in closeAfter
		go func() {
			<-returned
			unix.Close(o.fd)
		}()
		return
	}
	unix.Close(o.fd)
}

// Trouble says why something could not be read.
type Trouble string

const (
	NoTrouble Trouble = ""
	NotThere  Trouble = "missing"
	Forbidden Trouble = "forbidden"
	// NoAnswer means that the share is gone or hangs. Everything else on it would too.
	NoAnswer Trouble = "no_answer"
	Broken   Trouble = "unreadable"
)

// Why sorts the errors of ReadFolder, Missing and OpenFile.
func Why(err error) Trouble {
	switch {
	case err == nil:
		return NoTrouble
	// The others come from a share that gives up by itself, and from FUSE without its
	// process.
	case errors.Is(err, guard.ErrNoAnswer), errors.Is(err, unix.ETIMEDOUT), errors.Is(err, unix.EHOSTDOWN), errors.Is(err, unix.EHOSTUNREACH), errors.Is(err, unix.ENOTCONN):
		return NoAnswer
	case errors.Is(err, fs.ErrPermission):
		return Forbidden
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, unix.ENOTDIR), errors.Is(err, errLink), errors.Is(err, ErrNotRegular):
		return NotThere
	}
	return Broken
}

// Measuring says whether the speed of a mount is measured now or soon. Reading
// something else meanwhile would make the result too low.
func (f *Folders) Measuring() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.speeds {
		if s.State == Waiting || s.State == Measuring {
			return true
		}
	}
	return false
}

// Unmounted says why the files at a path below the storage folder cannot be those that the last scan
// has seen, or returns "" twice. scanned is what was mounted where then, by the path. A share that is
// not mounted leaves an empty folder behind, and another one may be in its place. Both must not look
// like files that somebody has deleted or changed. mount is the path, as Place has it.
func Unmounted(places []Place, scanned map[string]string, root, file string) (mount, why string) {
	known := false
	for at := range scanned {
		if _, inside := within(at, file); (inside || at == "") && (!known || len(at) > len(mount)) {
			mount, known = at, true
		}
	}
	if !known {
		return "", "" // nothing was scanned, so there is nothing to compare
	}
	shown := path.Join(root, mount)
	for _, p := range places {
		if p.Path == mount && p.Identity == scanned[mount] {
			return "", ""
		}
		if p.Path == mount {
			return mount, "Something else than at the last scan is mounted at " + shown + ". If that is right, scan the storage folder."
		}
	}
	return mount, "The share that was mounted at " + shown + " is not there. Mount it again."
}
