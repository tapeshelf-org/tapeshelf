// Package storage knows where the data of the user comes from: what is mounted
// under the storage folder, how fast it can be read, and which folders there are.
// It only writes there to bring files back from a tape; see newfile.go. It also measures the
// staging folder, with a file of its own; see diskspeed.go.
//
// # Shares that are gone
//
// A call to the file system of a network share whose server is gone can take for
// ever, and nothing can interrupt it. So every call goes through the package guard, which
// gives up after a moment. At most one goroutine for each mount and each of the
// three uses (its state, its folders, its speed) is left behind, however often
// somebody asks. When the server comes back, they end by themselves. An own folder or a
// mount that does not answer is asked again by Run until it does, and the pages are told then.
//
// # Symbolic links
//
// No link below the storage folder is ever followed, and links are not listed. Even
// one that stays inside would make the same folder exist under two paths, so that
// it could be in two collections.
package storage

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/guard"
)

// Mount is a place under the storage folder where something is mounted. The storage
// folder itself is one too if files are directly in it.
type Mount struct {
	Path       string // such as /storage/games
	Kind       Kind
	Filesystem string // such as nfs4, or "" if it is unknown
	Source     string // such as 192.168.1.20:/Games or /dev/sda1
	// SourcePath is the folder of the source that is mounted. It is "/" for all of
	// it.
	SourcePath string
	Subvolume  string // only for btrfs
	ReadOnly   bool
	// Freeze is the file system that can keep the files as they are while a tape is
	// written, btrfs or zfs, or "" if nothing can.
	Freeze string
	// Disk is that of Place.
	Disk  string
	State State
	Speed Speed
	// BackupsAt is where the mount shows the folder for the backups of the catalog, which has
	// another path of its own, or "". From FindBackups.
	BackupsAt string
	Advice    []Advice // from Advise
}

// State says whether a mount or a folder can be used.
type State string

const (
	Available State = "available"
	// Unreachable means that the file system does not answer or answers with an
	// error, as when the server of a share is gone.
	Unreachable State = "unreachable"
	// Missing and ReadOnly are only for tapeshelf's own folders.
	Missing  State = "missing"
	ReadOnly State = "read_only"
)

// OwnFolder is a folder that tapeshelf uses for itself.
type OwnFolder struct {
	Path       string
	Use        Use
	Kind       Kind
	Filesystem string
	// Disk is that of Place, or "" for a folder that is missing. InContainer means that nothing is
	// mounted there, so the folder goes when the container is made anew.
	Disk        string
	InContainer bool
	State       State
	FreeBytes   int64
	Advice      []Advice // from AdviseOwn
}

// Use is what one of tapeshelf's own folders is for.
type Use string

const (
	DataFolder    Use = "data"
	StagingFolder Use = "staging"
)

const (
	// answerLimit is how long a file system may take to say that it is there. A
	// page waits that long, once, for a share that is gone.
	answerLimit = 2 * time.Second
	// listLimit is for reading a folder. A cloud mount can be slow.
	listLimit = 10 * time.Second
	// speedLimit stops a test whose last read does not return.
	speedLimit = 30 * time.Second
	// lookAgainEvery is how often Run asks an own folder or a mount again that did not answer, so
	// that the pages follow when it does.
	lookAgainEvery = 5 * time.Second
)

// Config has what a Folders needs.
type Config struct {
	Root, Data, Staging string // absolute and clean, as from the package config
	Log                 *slog.Logger
	Bus                 *events.Bus
	// Trial is how many bytes CheckStaging writes at most. 0 is the default, 1 GB.
	Trial int64
	// Power is for tests that cut the power; nil is for real ones. See Power.
	Power *Power
	// Free is for tests whose folders answer late: it returns what FreeSpace does, which it is
	// when nil.
	Free func(path string) (int64, error)
	// NoContainer is for tests, which may run in a container themselves: their folders are then
	// in the files of that container, but count as mounted from the host, as tapeshelf's own are
	// in production.
	NoContainer bool
	// Mountinfo is for tests: it returns what is read in place of /proc/self/mountinfo, which
	// it is when nil.
	Mountinfo func() (io.Reader, error)
}

// Folders is the storage folder and tapeshelf's own folders. It is safe for
// concurrent use.
type Folders struct {
	Config
	system
	guard guard.Guard
	wake  chan struct{}
	// lost wakes the goroutine of Run that looks at unreachable folders and mounts again.
	lost chan struct{}

	mu       sync.Mutex // never held while waiting
	speeds   map[identity]Speed
	queue    []target
	staging  diskTest
	problems map[string]string // the last one of each mount, so that the log has it once
	// unreachable are the own folders that did not answer when somebody looked last, or
	// answered with an error.
	unreachable map[string]bool
	// lostMounts are the mounts under the storage folder that did not answer when somebody
	// looked last.
	lostMounts map[string]bool
}

// system is what the operating system says. Tests replace parts of it.
type system struct {
	table   func() (table, error)
	resolve func(path string) (string, error)
	free    func(path string) (int64, error)
	measure func(ctx context.Context, folder string, skip func(string) bool) (int64, error)
	// trial is the test of the staging folder.
	trial func(ctx context.Context, folder string) (write, read int64, err error)
}

// identity is the same as long as the same thing is mounted at the same place. A
// speed belongs to it.
type identity struct{ path, filesystem, source, root string }

// target is a mount with what is needed to use it.
type target struct {
	Mount
	identity identity
	key      string // for guarded
	real     string // Path without links
	nested   []string
}

// New returns the folders. Nothing is measured before Run is called.
func New(c Config) *Folders {
	disk := defaultDiskMeter
	if c.Trial > 0 {
		disk.part = c.Trial / 2
	}
	free := FreeSpace
	if c.Free != nil {
		free = c.Free
	}
	mounted := readTable
	if c.Mountinfo != nil {
		mounted = func() (table, error) {
			r, err := c.Mountinfo()
			if err != nil {
				return nil, err
			}
			return parseMountinfo(r)
		}
	}
	return &Folders{
		Config: c,
		system: system{table: mounted, resolve: filepath.EvalSymlinks, free: free, measure: defaultMeter.measure, trial: disk.measure},
		wake:   make(chan struct{}, 1), lost: make(chan struct{}, 1), speeds: map[identity]Speed{}, problems: map[string]string{}, unreachable: map[string]bool{}, lostMounts: map[string]bool{},
	}
}

// FreeSpace returns how many bytes tapeshelf can still write to the disk of a path.
func FreeSpace(path string) (int64, error) {
	for {
		var s unix.Statfs_t
		err := unix.Statfs(path, &s)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return 0, &fs.PathError{Op: "statfs", Path: path, Err: err}
		}
		return int64(s.Bavail) * blockSize(&s), nil
	}
}

// Mounts returns everything that is mounted under the storage folder, in the order
// of the paths, with the last known speeds. It asks every mount whether it is
// there, and waits two seconds at most for one that does not answer.
func (f *Folders) Mounts(ctx context.Context) ([]Mount, error) {
	targets, err := f.look(ctx)
	mounts := make([]Mount, len(targets))
	for i, t := range targets {
		mounts[i] = t.Mount
	}
	return mounts, err
}

func (f *Folders) look(ctx context.Context) ([]target, error) {
	v, err := f.view(ctx)
	if err != nil {
		return nil, err
	}
	mounted := v.below(v.root)
	var targets []target
	if len(mounted) == 0 || mounted[0].path != v.root {
		if on, ok := v.at(v.root); ok && f.hasFiles(ctx, v, mounted) {
			// The storage folder is an ordinary one on the file system of something else.
			rest, _ := within(on.path, v.root)
			on.root, on.path = path.Join(on.root, rest), v.root
			targets = append(targets, f.target(v, on, "root"))
		}
	}
	for _, m := range mounted {
		targets = append(targets, f.target(v, m, strconv.Itoa(m.id)))
	}

	var all sync.WaitGroup
	for i := range targets {
		all.Go(func() {
			t := &targets[i]
			_, err := guard.Within(ctx, &f.guard, "state "+t.key, answerLimit, func(context.Context) (int64, error) { return f.free(t.real) })
			t.State = Available
			if err != nil {
				t.State = Unreachable
			}
			f.note(ctx, t.Path, err)
		})
	}
	all.Wait()
	// Otherwise every mount would look as if it were gone.
	if err := ctx.Err(); err != nil {
		return nil, context.Cause(ctx)
	}
	f.followMounts(targets)

	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range targets {
		targets[i].Speed = f.speedOf(targets[i].identity)
	}
	return targets, nil
}

// view is the table with the path of the storage folder in it.
type view struct {
	table
	root string // without links
}

func (f *Folders) view(ctx context.Context) (view, error) {
	t, err := f.table()
	if err != nil {
		return view{}, err
	}
	root, err := f.withoutLinks(ctx, t, f.Root)
	if err != nil {
		root = f.Root // it does not exist or does not answer; what needs it finds out
	}
	return view{t, root}, ctx.Err()
}

// withoutLinks returns a path as it is in the table, where no path has a link.
func (f *Folders) withoutLinks(ctx context.Context, t table, p string) (string, error) {
	// A path in the table is one already. Looking at it could take for ever.
	if slices.ContainsFunc(t, func(m mountPoint) bool { return m.path == p }) {
		return p, nil
	}
	return guard.Within(ctx, &f.guard, "path "+p, answerLimit, func(context.Context) (string, error) { return f.resolve(p) })
}

// hasFiles reports whether there is anything directly in the storage folder besides
// the mounts and the folders that lead to them.
func (f *Folders) hasFiles(ctx context.Context, v view, mounted []mountPoint) bool {
	leads := map[string]bool{}
	for _, m := range mounted {
		rest, _ := within(v.root, m.path)
		name, _, _ := strings.Cut(rest, "/")
		leads[name] = true
	}
	found, err := guard.Within(ctx, &f.guard, "folder root", answerLimit, func(ctx context.Context) ([]string, error) {
		return names(ctx, v.root, "", func(e fs.DirEntry) bool { return !leads[e.Name()] && !strings.HasPrefix(e.Name(), ".") })
	})
	return err == nil && len(found) > 0
}

func (f *Folders) target(v view, m mountPoint, key string) target {
	rest, _ := within(v.root, m.path)
	t := target{
		Mount: Mount{
			Path: path.Join(f.Root, rest), Kind: kindOf(m.filesystem), Filesystem: m.filesystem, Source: m.source,
			SourcePath: m.root, Subvolume: m.subvolume, ReadOnly: m.readOnly, Freeze: freezeOf(m.filesystem), Disk: diskOf(m),
		},
		identity: identity{m.path, m.filesystem, m.source, m.root}, key: key, real: m.path,
	}
	for _, other := range v.below(m.path) {
		if inside, _ := within(m.path, other.path); inside != "" {
			t.nested = append(t.nested, inside)
		}
	}
	return t
}

// note writes a problem with a mount to the log when it begins and when it ends.
func (f *Folders) note(ctx context.Context, path string, err error) {
	if ctx.Err() != nil {
		return
	}
	text := ""
	if err != nil {
		text = err.Error()
	}
	f.mu.Lock()
	changed := f.problems[path] != text
	f.problems[path] = text
	f.mu.Unlock()
	switch {
	case changed && err != nil:
		f.Log.Warn("a mount cannot be used", "path", path, "err", err)
	case changed:
		f.Log.Info("the mount can be used again", "path", path)
	}
}

// speedOf needs f.mu.
func (f *Folders) speedOf(id identity) Speed {
	if s, ok := f.speeds[id]; ok {
		return s
	}
	return Speed{State: NotMeasured}
}

// Check looks at the mounts as Mounts does, and has Run measure their speed again.
// It returns before that begins. A mount that waits for its test or is in it stays
// so, and one that does not answer is not measured.
func (f *Folders) Check(ctx context.Context) ([]Mount, error) {
	targets, err := f.look(ctx)
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	known := map[identity]bool{}
	mounts := make([]Mount, len(targets))
	for i, t := range targets {
		known[t.identity] = true
		speed := f.speedOf(t.identity)
		if t.State == Available && speed.State != Waiting && speed.State != Measuring {
			speed.State = Waiting
			f.speeds[t.identity] = speed
			f.queue = append(f.queue, t)
		}
		t.Speed = speed
		mounts[i] = t.Mount
	}
	for id, speed := range f.speeds {
		if !known[id] && speed.State != Waiting && speed.State != Measuring {
			delete(f.speeds, id)
		}
	}
	f.mu.Unlock()
	f.Bus.Publish(events.SetupUpdated{})
	select {
	case f.wake <- struct{}{}:
	default: // Run will look anyway
	}
	return mounts, nil
}

// Run measures the mounts that Check has found, one after the other, because they
// often share a network, and the folder of CheckStaging. Meanwhile it asks an own folder
// or mount that did not answer again until it does. It returns soon after ctx ends, also
// while a share hangs.
func (f *Folders) Run(ctx context.Context) {
	var again sync.WaitGroup
	again.Go(func() { f.lookAgain(ctx) })
	defer again.Wait()
	for ctx.Err() == nil {
		f.measureStaging(ctx)
		t, ok := f.next()
		if !ok {
			select {
			case <-ctx.Done():
			case <-f.wake:
			}
			continue
		}
		f.Bus.Publish(events.SetupUpdated{})
		speed, err := guard.Within(ctx, &f.guard, "speed "+t.key, speedLimit, func(ctx context.Context) (int64, error) {
			return f.measure(ctx, t.real, func(p string) bool { return slices.Contains(t.nested, p) })
		})
		if ctx.Err() != nil {
			return
		}
		result := Speed{State: Measured, BytesPerSecond: speed, MeasuredAt: time.Now()}
		switch {
		case errors.Is(err, errTooLittleData):
			result.State = TooLittleData
		case err != nil:
			result.State = Failed
			f.Log.Warn("cannot measure how fast a mount can be read", "path", t.Path, "err", err)
		}
		f.mu.Lock()
		f.speeds[t.identity] = result
		f.mu.Unlock()
		f.Bus.Publish(events.SetupUpdated{})
	}
}

func (f *Folders) next() (target, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.queue) == 0 {
		return target{}, false
	}
	t := f.queue[0]
	f.queue = f.queue[1:]
	speed := f.speeds[t.identity]
	speed.State = Measuring
	f.speeds[t.identity] = speed
	return t, true
}

// lookAgain looks at the own folders while one of them does not answer, and at the mounts
// while one of them does not. Otherwise a page that has shown such a folder would stay so,
// because nothing else changes when it answers again.
func (f *Folders) lookAgain(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-f.lost:
		}
		for {
			own, mounts := f.anyUnreachable()
			if !own && !mounts {
				break
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(lookAgainEvery):
			}
			// lookAt and followMounts say what has changed.
			if own {
				_, _ = f.Own(ctx)
			}
			if mounts {
				_, _ = f.look(ctx)
			}
		}
	}
}

// anyUnreachable says whether an own folder and whether a mount did not answer.
func (f *Folders) anyUnreachable() (own, mounts bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.unreachable) > 0, len(f.lostMounts) > 0
}

// followMounts notes which of the mounts that look has found are unreachable, as follow does
// for an own folder. Only the setup shows the state of a mount. One that is no longer mounted
// counts as one that answers, because a page may still show it.
func (f *Folders) followMounts(targets []target) {
	lost := map[string]bool{}
	for _, t := range targets {
		if t.State == Unreachable {
			lost[t.Path] = true
		}
	}
	f.mu.Lock()
	var back, newly bool
	for p := range f.lostMounts {
		if !lost[p] {
			delete(f.lostMounts, p)
			back = true
		}
	}
	for p := range lost {
		if !f.lostMounts[p] {
			f.lostMounts[p] = true
			newly = true
		}
	}
	f.mu.Unlock()
	if newly {
		f.wakeLookAgain()
	}
	if back {
		f.Bus.Publish(events.SetupUpdated{})
	}
}

// wakeLookAgain has Run look again at what does not answer.
func (f *Folders) wakeLookAgain() {
	select {
	case f.lost <- struct{}{}:
	default: // Run will look anyway
	}
}

// follow notes whether an own folder is unreachable. While it is, Run looks at it again; when
// it answers again, the pages are told, whatever the answer is.
func (f *Folders) follow(path string, unreachable bool) {
	f.mu.Lock()
	was := f.unreachable[path]
	if unreachable {
		f.unreachable[path] = true
	} else {
		delete(f.unreachable, path)
	}
	f.mu.Unlock()
	switch {
	case unreachable && !was:
		f.wakeLookAgain()
	case was && !unreachable:
		f.Bus.Publish(events.SetupUpdated{})
		f.Bus.Publish(events.BufferUpdated{})
	}
}

// Own returns the state of tapeshelf's own folders.
func (f *Folders) Own(ctx context.Context) ([]OwnFolder, error) {
	t, err := f.table()
	if err != nil {
		return nil, err
	}
	own := []OwnFolder{{Path: f.Data, Use: DataFolder}, {Path: f.Staging, Use: StagingFolder}}
	var all sync.WaitGroup
	for i := range own {
		all.Go(func() { f.lookAt(ctx, t, &own[i]) })
	}
	all.Wait()
	if err := ctx.Err(); err != nil {
		return nil, context.Cause(ctx)
	}
	return own, nil
}

// OwnStaging returns only the staging folder of Own.
func (f *Folders) OwnStaging(ctx context.Context) (OwnFolder, error) {
	own, err := f.Own(ctx)
	if err != nil {
		return OwnFolder{}, err
	}
	return own[1], nil
}

// inContainer says whether what is on a mount goes when the container is made anew.
func (f *Folders) inContainer(m mountPoint) bool {
	return m.filesystem == "overlay" && !f.NoContainer
}

func (f *Folders) lookAt(ctx context.Context, t table, o *OwnFolder) {
	real, err := f.withoutLinks(ctx, t, o.Path)
	if err != nil {
		real = o.Path
	} else {
		o.FreeBytes, err = guard.Within(ctx, &f.guard, "own "+real, answerLimit, func(context.Context) (int64, error) { return f.free(real) })
	}
	m, _ := t.at(real)
	o.Kind, o.Filesystem, o.Disk, o.InContainer = kindOf(m.filesystem), m.filesystem, diskOf(m), f.inContainer(m)
	if ctx.Err() == nil { // a client that leaves says nothing about the folder
		f.follow(o.Path, err != nil && !errors.Is(err, fs.ErrNotExist))
	}
	switch {
	case errors.Is(err, fs.ErrNotExist):
		*o = OwnFolder{Path: o.Path, Use: o.Use, Kind: Local, State: Missing}
		return
	case err != nil:
		o.State = Unreachable
	case m.readOnly:
		o.State = ReadOnly
	default:
		o.State = Available
	}
	f.note(ctx, o.Path, err)
}
