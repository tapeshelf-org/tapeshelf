package storage

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/guard"
)

// nas is a computer whose mounts answer, hang and have a speed as a test wants.
type nas struct {
	*Folders
	log *logBuffer

	mu       sync.Mutex
	mounts   table
	hangs    map[string]chan struct{} // closed when the server is back
	missing  map[string]bool
	measured []string
	// speed is what a test does. The default takes 20 seconds.
	speed func(ctx context.Context, folder string) (int64, error)
}

type logBuffer struct {
	mu sync.Mutex
	bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.Buffer.Write(p)
}

func newNAS(mounts table) *nas {
	n := &nas{log: &logBuffer{}, mounts: mounts, hangs: map[string]chan struct{}{}, missing: map[string]bool{}}
	n.Folders = New(Config{Root: "/storage", Data: "/data", Staging: "/staging", Log: slog.New(slog.NewTextHandler(n.log, nil)), Bus: events.New()})
	n.speed = func(ctx context.Context, _ string) (int64, error) {
		select {
		case <-time.After(20 * time.Second):
			return 108e6, nil
		case <-ctx.Done():
			return 0, context.Cause(ctx)
		}
	}
	n.system = system{
		table: func() (table, error) {
			n.mu.Lock()
			defer n.mu.Unlock()
			return slices.Clone(n.mounts), nil
		},
		resolve: func(p string) (string, error) { return p, nil },
		free: func(p string) (int64, error) {
			n.mu.Lock()
			hang, missing := n.hangs[p], n.missing[p]
			n.mu.Unlock()
			if hang != nil {
				<-hang
			}
			if missing {
				return 0, &fs.PathError{Op: "statfs", Path: p, Err: fs.ErrNotExist}
			}
			return 210e9, nil
		},
		measure: func(ctx context.Context, folder string, _ func(string) bool) (int64, error) {
			n.mu.Lock()
			n.measured = append(n.measured, folder)
			speed := n.speed
			n.mu.Unlock()
			return speed(ctx, folder)
		},
	}
	return n
}

func (n *nas) hang(path string) (comeBack func()) {
	n.mu.Lock()
	defer n.mu.Unlock()
	c := make(chan struct{})
	n.hangs[path] = c
	return func() {
		n.mu.Lock()
		defer n.mu.Unlock()
		delete(n.hangs, path)
		close(c)
	}
}

// run starts Run. The returned function stops it.
func (n *nas) run(t *testing.T) (stop func()) {
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { n.Run(ctx); close(done) }()
	return func() { cancel(); <-done }
}

// tests returns the mounts that were measured, in the order of the tests.
func (n *nas) tests() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Clone(n.measured)
}

func (n *nas) states(t *testing.T) map[string]State {
	t.Helper()
	mounts, err := n.Mounts(t.Context())
	must(t, err)
	states := map[string]State{}
	for _, m := range mounts {
		states[m.Path] = m.State
	}
	return states
}

func (n *nas) speedsOf(t *testing.T) map[string]SpeedState {
	t.Helper()
	mounts, err := n.Mounts(t.Context())
	must(t, err)
	states := map[string]SpeedState{}
	for _, m := range mounts {
		states[m.Path] = m.Speed.State
	}
	return states
}

var threeShares = table{
	{id: 1, path: "/", root: "/", filesystem: "overlay"},
	{id: 2, parent: 1, path: "/storage/games", root: "/", filesystem: "nfs4", source: "nas:/Games", readOnly: true},
	{id: 3, parent: 1, path: "/storage/photos", root: "/", filesystem: "nfs4", source: "nas:/Photos", readOnly: true},
	{id: 4, parent: 1, path: "/storage/projects", root: "/projects", filesystem: "btrfs", source: "/dev/sda1", subvolume: "/projects", readOnly: true},
	{id: 5, parent: 1, path: "/data", root: "/srv/data", filesystem: "ext4", source: "/dev/sda2"},
	{id: 6, parent: 1, path: "/staging", root: "/srv/staging", filesystem: "ext4", source: "/dev/sda2", readOnly: true},
}

func TestMounts(t *testing.T) {
	mounts, err := newNAS(recorded(t)).Mounts(t.Context())
	must(t, err)
	byPath := map[string]Mount{}
	for _, m := range mounts {
		byPath[m.Path] = m
	}
	unmeasured := Speed{State: NotMeasured}
	for _, want := range []Mount{
		{Path: "/storage/home", Kind: Network, Filesystem: "cifs", Source: "//192.168.1.20/homes share", SourcePath: "/", Disk: "server 192.168.1.20", State: Available, Speed: unmeasured},
		{Path: "/storage/year", Kind: Local, Filesystem: "btrfs", Source: "/dev/nvme0n1p3", SourcePath: "/projects/2026", Subvolume: "/projects", ReadOnly: true, Freeze: "btrfs", Disk: "device /dev/nvme0n1p3", State: Available, Speed: unmeasured},
		{Path: "/storage/cloud", Kind: Cloud, Filesystem: "fuse.rclone", Source: "gdrive:", SourcePath: "/", ReadOnly: true, Disk: "cloud /storage/cloud", State: Available, Speed: unmeasured},
	} {
		if got := byPath[want.Path]; !reflect.DeepEqual(got, want) {
			t.Errorf("%s is %+v\nwant %+v", want.Path, got, want)
		}
	}
	if len(mounts) != 13 {
		t.Errorf("there are %d mounts, want 13", len(mounts))
	}
}

// The storage folder itself is listed when files are in it, and not when it only
// has the folders where something is mounted.
func TestStorageFolderItself(t *testing.T) {
	root := tree(t, "storage/backup/tapeshelf/", "storage/.hidden", "empty/.hidden", "full/games/x", "full/mounted/", "link-target/a")
	must(t, os.Symlink(root+"/link-target", root+"/link"))
	computer := mountPoint{id: 1, path: "/", root: "/", filesystem: "ext4", source: "/dev/sda1"}
	share := func(path string) mountPoint {
		return mountPoint{id: 2, parent: 1, path: path, root: "/", filesystem: "nfs4", source: "nas:/x"}
	}
	// The paths in the table have no links, unlike those of some temporary folders.
	real, err := New(Config{}).resolve(root)
	must(t, err)
	for _, tt := range []struct {
		name    string
		storage string
		table   table
		want    []string // the path and the folder of the source
	}{
		{"nothing mounted, empty", "/empty", table{computer}, nil},
		{"nothing mounted, with files", "/full", table{computer}, []string{"/full", real + "/full"}},
		{"only folders that lead to mounts", "/storage", table{computer, share(real + "/storage/backup/tapeshelf")}, []string{"/storage/backup/tapeshelf", "/"}},
		{"files next to a mount", "/full", table{computer, share(real + "/full/mounted")}, []string{"/full", real + "/full", "/full/mounted", "/"}},
		{"it is a mount", "/storage", table{computer, share(real + "/storage")}, []string{"/storage", "/"}},
		{"it is a link", "/link", table{computer}, []string{"/link", real + "/link-target"}},
		{"it does not exist", "/none", table{computer}, nil},
		{"an unknown table", "/full", nil, nil},
	} {
		f := New(Config{Root: root + tt.storage, Log: slog.New(slog.DiscardHandler)})
		f.table = func() (table, error) { return tt.table, nil }
		mounts, err := f.Mounts(t.Context())
		must(t, err)
		var got []string
		for _, m := range mounts {
			got = append(got, strings.TrimPrefix(m.Path, root), m.SourcePath)
			if m.State != Available {
				t.Errorf("%s: %s is %s", tt.name, m.Path, m.State)
			}
		}
		if !slices.Equal(got, tt.want) {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestDeadMountStopsNothingElse(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNAS(threeShares)
		comeBack := n.hang("/storage/games")
		dead := map[string]State{"/storage/games": Unreachable, "/storage/photos": Available, "/storage/projects": Available}
		start := time.Now()
		if got := n.states(t); !reflect.DeepEqual(got, dead) || time.Since(start) != answerLimit {
			t.Errorf("%v after %v", got, time.Since(start))
		}

		// However often somebody asks, it takes no more time and no more goroutines.
		start = time.Now()
		for range 50 {
			if _, err := n.Check(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		if got := n.states(t); !reflect.DeepEqual(got, dead) || time.Since(start) != 0 {
			t.Errorf("later: %v after %v", got, time.Since(start))
		}
		if calls := n.guard.Running(); calls != 1 {
			t.Errorf("%d calls hang, want 1", calls)
		}
		if c := strings.Count(n.log.String(), "a mount cannot be used"); c != 1 {
			t.Errorf("the log has it %d times, want once:\n%s", c, n.log)
		}

		comeBack()
		synctest.Wait()
		if got := n.states(t)["/storage/games"]; got != Available || !strings.Contains(n.log.String(), "can be used again") {
			t.Errorf("after the server came back, the mount is %s", got)
		}
	})
}

// The tree of a dead mount fails after a moment, and that of the others works.
func TestTreeOfADeadMount(t *testing.T) {
	root := tree(t, "games/ps5/", "photos/2010/")
	synctest.Test(t, func(t *testing.T) {
		comeBack := make(chan struct{})
		f := New(Config{Root: root, Log: slog.New(slog.DiscardHandler)})
		f.resolve = func(p string) (string, error) { return p, nil }
		f.table = func() (table, error) {
			return table{{id: 1, path: "/"}, {id: 2, parent: 1, path: root + "/games"}, {id: 3, parent: 1, path: root + "/photos"}}, nil
		}
		// Nothing real can hang here, so the place of the mount is taken.
		go guard.Within(t.Context(), &f.guard, "folder 2", listLimit, func(context.Context) (int, error) { <-comeBack; return 0, nil })
		synctest.Wait()
		start := time.Now()
		_, err := f.Tree(t.Context(), root+"/games/ps5", nil)
		if err == nil || !strings.Contains(err.Error(), "does not answer") || time.Since(start) > listLimit {
			t.Errorf("Tree of the dead mount = %v after %v", err, time.Since(start))
		}
		for _, folder := range []string{"", root + "/photos"} {
			if nodes, err := f.Tree(t.Context(), folder, nil); err != nil || len(nodes) == 0 {
				t.Errorf("Tree(%q) = %v, %v", folder, nodes, err)
			}
		}
		close(comeBack)
		synctest.Wait()
		if _, err := f.Tree(t.Context(), root+"/games", nil); err != nil {
			t.Errorf("Tree after it came back = %v", err)
		}
	})
}

func TestCheckMeasuresOneAfterTheOther(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNAS(threeShares)
		sub := n.Bus.Subscribe()
		defer sub.Close()
		comeBack := n.hang("/storage/photos")
		defer comeBack()
		stop := n.run(t)
		defer stop()
		const games, photos, projects = "/storage/games", "/storage/photos", "/storage/projects"

		wantSpeeds := func(when string, a, b, c SpeedState) {
			t.Helper()
			if got, want := n.speedsOf(t), (map[string]SpeedState{games: a, photos: b, projects: c}); !reflect.DeepEqual(got, want) {
				t.Errorf("%s: %v, want %v", when, got, want)
			}
		}
		wantSpeeds("before the first check", NotMeasured, NotMeasured, NotMeasured)
		start := time.Now()
		mounts, err := n.Check(t.Context())
		must(t, err)
		if time.Since(start) > answerLimit || mounts[0].Speed.State != Waiting || mounts[1].Speed.State != NotMeasured || mounts[2].Speed.State != Waiting {
			t.Errorf("Check = %+v after %v", mounts, time.Since(start))
		}
		for range 5 {
			_, err := n.Check(t.Context())
			must(t, err)
		}
		time.Sleep(10 * time.Second)
		wantSpeeds("after 10 seconds", Measuring, NotMeasured, Waiting)
		time.Sleep(20 * time.Second)
		wantSpeeds("after 30 seconds", Measured, NotMeasured, Measuring)
		time.Sleep(time.Minute)
		wantSpeeds("at the end", Measured, NotMeasured, Measured)
		if got := n.tests(); !slices.Equal(got, []string{games, projects}) {
			t.Errorf("measured: %q, want each mount that answers once", got)
		}
		if len(sub.C) < 4 {
			t.Errorf("%d events, want one for every change", len(sub.C))
		}

		mounts, err = n.Mounts(t.Context())
		must(t, err)
		first := mounts[0].Speed
		if first.BytesPerSecond != 108e6 || first.MeasuredAt.IsZero() {
			t.Errorf("the speed is %+v", first)
		}

		// The old result stays until there is a new one.
		_, err = n.Check(t.Context())
		must(t, err)
		time.Sleep(time.Second)
		mounts, err = n.Mounts(t.Context())
		must(t, err)
		if got := mounts[0].Speed; got.State != Measuring || got.BytesPerSecond != first.BytesPerSecond || got.MeasuredAt != first.MeasuredAt {
			t.Errorf("during the second test, the speed is %+v", got)
		}
		time.Sleep(time.Minute)

		// Something else at the same place has another speed.
		other := slices.Clone(threeShares)
		other[1].source = "nas:/Other"
		n.mu.Lock()
		n.mounts = other
		n.mu.Unlock()
		wantSpeeds("another share", NotMeasured, NotMeasured, Measured)
		_, err = n.Check(t.Context())
		must(t, err)
		n.Folders.mu.Lock()
		if len(n.speeds) != 2 {
			t.Errorf("%d speeds are remembered, want only those of mounts that exist", len(n.speeds))
		}
		n.Folders.mu.Unlock()
	})
}

func TestResultsOfATest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNAS(threeShares)
		forever := make(chan struct{})
		defer close(forever)
		n.speed = func(_ context.Context, folder string) (int64, error) {
			switch folder {
			case "/storage/games":
				<-forever // the server goes away in the middle of the test
			case "/storage/photos":
				return 0, errTooLittleData
			}
			return 0, errors.New("input/output error")
		}
		stop := n.run(t)
		_, err := n.Check(t.Context())
		must(t, err)
		time.Sleep(speedLimit + time.Second)
		if got, want := n.speedsOf(t), (map[string]SpeedState{"/storage/games": Failed, "/storage/photos": TooLittleData, "/storage/projects": Failed}); !reflect.DeepEqual(got, want) {
			t.Errorf("the results are %v, want %v", got, want)
		}
		stop()
	})
}

// A mount inside another one is measured by itself, so the test of the outer one
// leaves it out.
func TestNestedMountsAreMeasuredSeparately(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNAS(append(slices.Clone(threeShares), mountPoint{id: 7, parent: 2, path: "/storage/games/old/ps2", root: "/", filesystem: "nfs4", source: "nas:/PS2"}))
		var mu sync.Mutex
		skipped := map[string]bool{}
		n.measure = func(_ context.Context, folder string, skip func(string) bool) (int64, error) {
			mu.Lock()
			defer mu.Unlock()
			skipped[folder] = skip("old/ps2")
			if skip("old") {
				t.Errorf("the test of %s leaves out a folder that is no mount", folder)
			}
			return 1e8, nil
		}
		stop := n.run(t)
		defer stop()
		_, err := n.Check(t.Context())
		must(t, err)
		synctest.Wait()
		mu.Lock()
		defer mu.Unlock()
		want := map[string]bool{"/storage/games": true, "/storage/games/old/ps2": false, "/storage/photos": false, "/storage/projects": false}
		if !reflect.DeepEqual(skipped, want) {
			t.Errorf("left out: %v, want %v", skipped, want)
		}
	})
}

// The server must be able to stop while a share hangs.
func TestRunEndsWhileATestHangs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNAS(threeShares)
		forever := make(chan struct{})
		defer close(forever)
		n.speed = func(context.Context, string) (int64, error) { <-forever; return 0, nil }
		stop := n.run(t)
		_, err := n.Check(t.Context())
		must(t, err)
		time.Sleep(time.Second)
		start := time.Now()
		stop()
		if time.Since(start) != 0 || len(n.tests()) != 1 {
			t.Errorf("Run ended after %v and %d tests", time.Since(start), len(n.tests()))
		}
		if got := n.speedsOf(t)["/storage/games"]; got == Failed || strings.Contains(n.log.String(), "cannot measure") {
			t.Errorf("the end of the server looks like a failed test: %s\n%s", got, n.log)
		}
	})
}

// A client that leaves must not make the mounts look as if they were gone.
func TestMountsWithoutAClient(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNAS(threeShares)
		defer n.hang("/storage/games")()
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(time.Second, cancel)
		if mounts, err := n.Mounts(ctx); !errors.Is(err, context.Canceled) {
			t.Errorf("Mounts = %+v, %v", mounts, err)
		}
		if strings.Contains(n.log.String(), "cannot be used") {
			t.Errorf("the log:\n%s", n.log)
		}
	})
}

func TestOwnFolders(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNAS(threeShares)
		data := OwnFolder{Path: "/data", Use: DataFolder, Kind: Local, Filesystem: "ext4", Disk: "device /dev/sda2", State: Available, FreeBytes: 210e9}
		staging := OwnFolder{Path: "/staging", Use: StagingFolder, Kind: Local, Filesystem: "ext4", Disk: "device /dev/sda2", State: ReadOnly, FreeBytes: 210e9}
		want := func(when string, want ...OwnFolder) {
			t.Helper()
			if got, err := n.Own(t.Context()); err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("%s: %+v, %v\nwant %+v", when, got, err, want)
			}
		}
		want("both there", data, staging)
		n.missing["/staging"] = true
		defer n.hang("/data")()
		data.State, data.FreeBytes = Unreachable, 0
		want("one is gone and one is missing", data, OwnFolder{Path: "/staging", Use: StagingFolder, Kind: Local, State: Missing})
	})
}

// A page that has shown an own folder that did not answer is told when it answers again,
// although nobody looks at it in the meantime.
func TestOwnFolderAnswersAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNAS(threeShares)
		sub := n.Bus.Subscribe()
		defer sub.Close()
		stop := n.run(t)
		defer stop()
		told := func(when string, want ...events.Event) {
			t.Helper()
			synctest.Wait()
			var got []events.Event
			for len(sub.C) > 0 {
				got = append(got, (<-sub.C).Event)
			}
			if !slices.Equal(got, want) {
				t.Errorf("%s: the events are %v, want %v", when, got, want)
			}
		}
		state := func() State {
			t.Helper()
			own, err := n.OwnStaging(t.Context())
			must(t, err)
			return own.State
		}

		comeBack := n.hang("/staging")
		start := time.Now()
		if got := state(); got != Unreachable || time.Since(start) != answerLimit {
			t.Errorf("a folder that does not answer is %s after %v", got, time.Since(start))
		}
		// It is asked again and again, by one call at a time, and nothing changes for the pages.
		time.Sleep(time.Minute)
		told("while it does not answer")
		if calls := n.guard.Running(); calls != 1 {
			t.Errorf("%d calls hang, want 1", calls)
		}

		comeBack()
		time.Sleep(lookAgainEvery)
		told("when it answers again", events.SetupUpdated{}, events.BufferUpdated{})
		time.Sleep(time.Minute)
		told("afterwards")
		if got := state(); got != ReadOnly {
			t.Errorf("then it is %s", got)
		}

		// A folder that is missing is no reason to ask again.
		n.mu.Lock()
		n.missing["/staging"] = true
		n.mu.Unlock()
		if got := state(); got != Missing {
			t.Errorf("a missing folder is %s", got)
		}
		time.Sleep(time.Minute)
		told("while it is missing")

		// The server can stop while the folder hangs.
		defer n.hang("/staging")()
		if got := state(); got != Unreachable {
			t.Errorf("the second time, it is %s", got)
		}
		time.Sleep(lookAgainEvery + time.Second)
		start = time.Now()
		stop()
		if time.Since(start) != 0 {
			t.Errorf("Run ended after %v", time.Since(start))
		}
	})
}

// A page that has shown a mount under the storage folder that did not answer is told when it
// answers again, or when it is no longer mounted, although nobody looks at it in the meantime.
func TestMountAnswersAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNAS(threeShares)
		sub := n.Bus.Subscribe()
		defer sub.Close()
		stop := n.run(t)
		defer stop()
		told := func(when string, want ...events.Event) {
			t.Helper()
			synctest.Wait()
			var got []events.Event
			for len(sub.C) > 0 {
				got = append(got, (<-sub.C).Event)
			}
			if !slices.Equal(got, want) {
				t.Errorf("%s: the events are %v, want %v", when, got, want)
			}
		}

		comeBack := n.hang("/storage/games")
		start := time.Now()
		if got := n.states(t)["/storage/games"]; got != Unreachable || time.Since(start) != answerLimit {
			t.Errorf("a mount that does not answer is %s after %v", got, time.Since(start))
		}
		// It is asked again and again, by one call at a time, and nothing changes for the pages.
		time.Sleep(time.Minute)
		told("while it does not answer")
		if calls := n.guard.Running(); calls != 1 {
			t.Errorf("%d calls hang, want 1", calls)
		}

		comeBack()
		time.Sleep(lookAgainEvery)
		told("when it answers again", events.SetupUpdated{})
		time.Sleep(time.Minute)
		told("afterwards")
		if got := n.states(t)["/storage/games"]; got != Available {
			t.Errorf("then it is %s", got)
		}

		// One that is taken away while it does not answer is no longer asked.
		defer n.hang("/storage/photos")()
		if got := n.states(t)["/storage/photos"]; got != Unreachable {
			t.Errorf("the second mount is %s", got)
		}
		n.mu.Lock()
		n.mounts = slices.DeleteFunc(slices.Clone(n.mounts), func(m mountPoint) bool { return m.path == "/storage/photos" })
		n.mu.Unlock()
		time.Sleep(lookAgainEvery)
		told("when it is no longer mounted", events.SetupUpdated{})
		time.Sleep(time.Minute)
		told("after it was taken away")

		// The server can stop while a mount hangs.
		defer n.hang("/storage/projects")()
		if got := n.states(t)["/storage/projects"]; got != Unreachable {
			t.Errorf("the third mount is %s", got)
		}
		time.Sleep(lookAgainEvery + time.Second)
		start = time.Now()
		stop()
		if time.Since(start) != 0 {
			t.Errorf("Run ended after %v", time.Since(start))
		}
	})
}

// The real calls, on a folder of this computer.
func TestRealFolders(t *testing.T) {
	root := tree(t, "storage/games/x", "data/")
	f := New(Config{Root: root + "/storage", Data: root + "/data", Staging: root + "/staging", Log: slog.New(slog.DiscardHandler), Bus: events.New()})
	mounts, err := f.Mounts(t.Context())
	if err != nil || len(mounts) != 1 || mounts[0].Path != root+"/storage" || mounts[0].State != Available {
		t.Errorf("Mounts = %+v, %v", mounts, err)
	}
	own, err := f.Own(t.Context())
	if err != nil || own[0].State != Available || own[0].FreeBytes <= 0 || own[1].State != Missing {
		t.Errorf("Own = %+v, %v", own, err)
	}
}
