package scan

import (
	"context"
	"crypto/sha256"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/filemeta"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/schedule"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
)

// nas is a storage folder on the disk of the test. It counts what is used, and
// mounts, faults and changes in the middle of a scan are added to it.
type nas struct {
	*storage.Folders

	mu     sync.Mutex
	mounts map[string]storage.Place // by path
	lists  map[string]int           // how often a folder was listed
	opens  map[string]int           // how often a file was opened
	looks  map[string]int           // how often somebody looked for missing files in a folder
	noSize map[string]bool          // files whose size the file system does not tell
	faults map[string]error         // by the path of a folder or file
	// onList and onOpen are called with every path, onList before the folder is listed
	// and onOpen when the file is open.
	onList, onOpen func(path string)
	measuring      bool
	// hangs is a folder that does not answer before the caller gives up, or "".
	hangs string
	asked map[string]int // how often somebody asked for the extended attributes in a folder
	plain bool           // the file system has none
}

func (n *nas) Attributes(ctx context.Context, at storage.Place, folder string, names []string) ([]*filemeta.Attributes, error) {
	n.mu.Lock()
	n.asked[folder]++
	plain := n.plain
	n.mu.Unlock()
	if plain {
		return nil, storage.ErrNoAttributes
	}
	return n.Folders.Attributes(ctx, at, folder, names)
}

func (n *nas) Places(ctx context.Context) ([]storage.Place, error) {
	real, err := n.Folders.Places(ctx)
	if err != nil {
		return nil, err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	places := real[:1]
	if root, ok := n.mounts[""]; ok {
		places[0].Identity, places[0].ID = root.Identity, root.ID
	}
	for _, path := range slices.Sorted(maps.Keys(n.mounts)) {
		if path != "" {
			p, m := places[0], n.mounts[path]
			p.ID, p.Path, p.Kind, p.Identity, p.Disk = m.ID, m.Path, m.Kind, m.Identity, m.Disk
			places = append(places, p)
		}
	}
	return places, nil
}

func (n *nas) ReadFolder(ctx context.Context, at storage.Place, folder string) ([]storage.Entry, error) {
	n.mu.Lock()
	n.lists[folder]++
	fault, hook, hangs := n.faults[folder], n.onList, n.hangs != "" && n.hangs == folder
	n.mu.Unlock()
	if hook != nil {
		hook(folder)
	}
	if hangs {
		<-ctx.Done()
		return nil, context.Cause(ctx)
	}
	if fault != nil {
		return nil, fault
	}
	entries, err := n.Folders.ReadFolder(ctx, at, folder)
	n.mu.Lock()
	defer n.mu.Unlock()
	for i, e := range entries {
		if n.noSize[join(folder, e.Name)] {
			entries[i] = storage.Entry{Name: e.Name, Type: storage.Unreadable}
		}
	}
	return entries, err
}

func (n *nas) Missing(ctx context.Context, at storage.Place, folder string, names []string) ([]bool, error) {
	n.mu.Lock()
	n.looks[folder]++
	fault := n.faults[folder]
	n.mu.Unlock()
	if fault != nil {
		return nil, fault
	}
	return n.Folders.Missing(ctx, at, folder, names)
}

func (n *nas) OpenFile(ctx context.Context, at storage.Place, file string) (*storage.OpenedFile, error) {
	n.mu.Lock()
	n.opens[file]++
	fault, hook := n.faults[file], n.onOpen
	n.mu.Unlock()
	if fault != nil {
		return nil, fault
	}
	f, err := n.Folders.OpenFile(ctx, at, file)
	if err == nil && hook != nil {
		hook(file)
	}
	return f, err
}

func (n *nas) Measuring() bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.measuring
}

// rig is a scanner with a catalog and a storage folder.
type rig struct {
	*Scanner
	t           *testing.T
	nas         *nas
	collections *collection.Collections
	store       *store.Store
	root        string

	mu      sync.Mutex
	job     int64            // that uses files of the user
	nightly *schedule.Daily  // nil: never
	sent    []catalog.Batch  // everything that was recorded
	onSend  func()           // before a batch is recorded
	slugs   map[string]int64 // of the collections
	tape    int64            // with what archive wrote, 0 before
	block   int64
	end     func()
	keep    filemeta.Keep
}

// newRig has one collection, "all", with the folder "a". Call it in a bubble.
func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{t: t, store: storetest.New(t), root: t.TempDir(), slugs: map[string]int64{}}
	r.nas = &nas{
		Folders: storage.New(storage.Config{Root: r.root, Log: slog.New(slog.DiscardHandler), Bus: events.New()}),
		mounts:  map[string]storage.Place{}, lists: map[string]int{}, opens: map[string]int{}, looks: map[string]int{}, noSize: map[string]bool{}, faults: map[string]error{}, asked: map[string]int{},
	}
	r.collections = collection.New(r.store, events.New(), r.nas.Folders)
	r.make()
	r.mkdir("a")
	r.source("all", "a")
	return r
}

// make creates the scanner of a new process.
func (r *rig) make() {
	r.Scanner = New(Config{
		Log: slog.New(slog.DiscardHandler), Bus: events.New(), Catalog: catalog.New(r.store), Layout: r.collections.Layout, Arrange: r.collections.Arrange, LeaveOut: r.collections.LeaveOut, Files: r.nas, Root: "/storage",
		Nightly: func(context.Context) (*schedule.Daily, error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			return r.nightly, nil
		},
		Keep: func(context.Context) (filemeta.Keep, error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			return r.keep, nil
		},
		Busy: func(context.Context) (int64, error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			return r.job, nil
		},
	})
	r.record = func(ctx context.Context, b catalog.Batch) (catalog.Changes, error) {
		r.mu.Lock()
		r.sent = append(r.sent, b)
		hook := r.onSend
		r.mu.Unlock()
		if hook != nil {
			hook()
		}
		return r.Catalog.RecordScan(ctx, b)
	}
}

// run starts Run, which ends with the test.
func (r *rig) run() {
	ctx, cancel := context.WithCancel(r.t.Context())
	done := make(chan struct{})
	go func() { r.Run(ctx); close(done) }()
	r.end = func() { cancel(); <-done }
	settle()
}

// settle waits until nothing happens without time passing. See jobtest.Settle.
func settle() {
	synctest.Wait()
	time.Sleep(10 * time.Millisecond)
	synctest.Wait()
}

func (r *rig) must(err error) {
	if err != nil {
		r.t.Helper()
		r.t.Fatal(err)
	}
}

// source adds a folder to a collection, which is created if it is new.
func (r *rig) source(slug, path string) int64 {
	r.t.Helper()
	ctx := r.t.Context()
	if r.slugs[slug] == 0 {
		id, err := r.Catalog.AddCollection(ctx, catalog.Collection{Slug: slug, Name: slug, Kind: "archive", LabelName: slug, CreatedAt: catalogtest.Now})
		r.must(err)
		r.slugs[slug] = id
	}
	id, err := r.Catalog.AddSource(ctx, r.slugs[slug], path, true)
	r.must(err)
	return id
}

func (r *rig) mkdir(paths ...string) {
	r.t.Helper()
	for _, p := range paths {
		r.must(os.MkdirAll(filepath.Join(r.root, p), 0o755))
	}
}

// old is the time of every file that write makes, a week before the bubble begins.
var old = time.Date(1999, 12, 25, 12, 0, 0, 123456789, time.UTC)

// write makes files that contain their text, such as "a/x=hello".
func (r *rig) write(files ...string) {
	r.t.Helper()
	for _, f := range files {
		path, text, _ := strings.Cut(f, "=")
		r.mkdir(filepath.Dir(path))
		full := filepath.Join(r.root, path)
		r.must(os.WriteFile(full, []byte(text), 0o644))
		r.must(os.Chtimes(full, old, old))
	}
}

func (r *rig) touch(path string, at time.Time) {
	r.t.Helper()
	r.must(os.Chtimes(filepath.Join(r.root, path), at, at))
}

func (r *rig) rename(from, to string) {
	r.t.Helper()
	r.must(os.Rename(filepath.Join(r.root, from), filepath.Join(r.root, to)))
}

func (r *rig) remove(paths ...string) {
	r.t.Helper()
	for _, p := range paths {
		_, err := os.Lstat(filepath.Join(r.root, p))
		r.must(err)
		r.must(os.RemoveAll(filepath.Join(r.root, p)))
	}
}

// mount says that something is mounted at a path. The files come from the disk.
func (r *rig) mount(path, identity string, kind storage.Kind) {
	r.nas.mu.Lock()
	defer r.nas.mu.Unlock()
	id := 1000
	for _, m := range r.nas.mounts {
		id = max(id, m.ID+1)
	}
	r.nas.mounts[path] = storage.Place{ID: id, Path: path, Kind: kind, Identity: identity, Disk: "disk of " + identity}
}

func (r *rig) unmount(path string) {
	r.nas.mu.Lock()
	defer r.nas.mu.Unlock()
	delete(r.nas.mounts, path)
}

// fault makes a folder or file fail, or with nil work again.
func (r *rig) fault(path string, err error) {
	r.nas.mu.Lock()
	defer r.nas.mu.Unlock()
	r.nas.faults[path] = err
}

func (r *rig) use(job int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.job = job
}

// now returns the status.
func (r *rig) now() Status {
	r.t.Helper()
	s, err := r.Status(r.t.Context())
	r.must(err)
	return s
}

// scan scans once and returns what came of it. What is read after the scan is read
// too.
func (r *rig) scan(o ...Options) Status {
	r.t.Helper()
	_, err := r.Start(r.t.Context(), append(o, Options{})[0])
	r.must(err)
	settle()
	s := r.now()
	if s.State != Idle || s.Result == "" {
		r.t.Fatalf("the scan has not ended: %+v", s)
	}
	return s
}

// opened returns the files that were opened since the last call.
func (r *rig) opened() []string {
	r.nas.mu.Lock()
	defer r.nas.mu.Unlock()
	list := slices.Sorted(maps.Keys(r.nas.opens))
	r.nas.opens = map[string]int{}
	return list
}

// files describes every file of a collection: "present", "unread", "deleted" or
// "moved to a/b".
func (r *rig) files(slug string) map[string]string {
	r.t.Helper()
	ctx, all := r.t.Context(), map[string]string{}
	var walk func(folder int64)
	walk = func(folder int64) {
		for _, f := range catalogtest.All(r.t, 100, func(p paging.Request) (paging.Page[catalog.File], error) { return r.Catalog.Files(ctx, folder, p) }) {
			all[f.Path] = string(f.NAS)
			if f.NAS == catalog.Present && f.SHA256 == nil {
				all[f.Path] = "unread"
			}
			if f.MovedTo != 0 {
				to, err := r.Catalog.File(ctx, f.MovedTo)
				r.must(err)
				all[f.Path] = "moved to " + to.Path
			}
		}
		folders, err := r.Catalog.KnownFolders(ctx, folder)
		r.must(err)
		for _, f := range folders {
			walk(f.ID)
		}
	}
	root, err := r.Catalog.Folder(ctx, r.slugs[slug], "")
	r.must(err)
	walk(root.ID)
	return all
}

// file returns a file of the collection "all".
func (r *rig) file(path string) catalog.File {
	r.t.Helper()
	ctx := r.t.Context()
	folder, err := r.Catalog.Folder(ctx, r.slugs["all"], parent(path))
	r.must(err)
	for _, f := range catalogtest.All(r.t, 100, func(p paging.Request) (paging.Page[catalog.File], error) { return r.Catalog.Files(ctx, folder.ID, p) }) {
		if f.Path == path {
			return f
		}
	}
	r.t.Fatalf("the catalog has no file %s", path)
	return catalog.File{}
}

// want compares the files of the collection "all", such as "a/x=present".
func (r *rig) want(files ...string) {
	r.t.Helper()
	want := map[string]string{}
	for _, f := range files {
		path, status, _ := strings.Cut(f, "=")
		want[path] = status
	}
	if got := r.files("all"); !reflect.DeepEqual(got, want) {
		r.t.Errorf("the files are\n%v, want\n%v", got, want)
	}
}

// wantChanges compares what a scan changed.
func (r *rig) wantChanges(s Status, want catalog.Changes) {
	r.t.Helper()
	if s.Changes != want {
		r.t.Errorf("the scan changed %+v, want %+v", s.Changes, want)
	}
}

// wantProblems compares the problems, such as "/storage/a empty".
func (r *rig) wantProblems(s Status, want ...string) {
	r.t.Helper()
	got := []string{}
	for _, p := range s.Problems {
		got = append(got, p.Path+" "+string(p.Reason))
		if !strings.Contains(p.Message, p.Path) || !strings.HasSuffix(p.Message, ".") {
			r.t.Errorf("the message of %s is %q", p.Path, p.Message)
		}
	}
	if len(want) == 0 {
		want = []string{}
	}
	if !slices.Equal(got, want) {
		r.t.Errorf("the problems are %q, want %q", got, want)
	}
	result := Incomplete
	if len(want) == 0 {
		result = Complete
	}
	if s.Result != result {
		r.t.Errorf("the result is %s, want %s", s.Result, result)
	}
}

// totals returns what the tree of folders shows, such as "a=2/8" for 2 files with 8
// bytes, and "a=?" if no scan has seen the folder.
func (r *rig) totals(folder string, names ...string) string {
	r.t.Helper()
	known, err := r.collections.Known(r.t.Context(), folder, names)
	r.must(err)
	var all []string
	for _, name := range names {
		if t := known[name].Totals; t != nil {
			all = append(all, fmt.Sprintf("%s=%d/%d", name, t.Files, t.Bytes))
		} else {
			all = append(all, name+"=?")
		}
	}
	return strings.Join(all, " ")
}

// archive puts the files on a tape, as they are in the catalog.
func (r *rig) archive(paths ...string) {
	r.t.Helper()
	if r.tape == 0 {
		r.tape = catalogtest.Tape(r.t, r.store, r.slugs["all"])
	}
	for _, path := range paths {
		f := r.file(path)
		content, err := os.ReadFile(filepath.Join(r.root, path))
		r.must(err)
		r.block++
		ids, err := r.Catalog.RecordWritten(r.t.Context(), r.tape, 31, catalogtest.Now, []catalog.Written{{
			Partition: "b", Block: r.block, Size: f.Size,
			Content: &catalog.WrittenContent{File: f.ID, Size: f.Size, ModTime: f.ModTime, SHA256: sha256.Sum256(content)},
		}})
		r.must(err)
		r.must(r.Catalog.Verified(r.t.Context(), ids, catalogtest.Now))
	}
}

// waiting returns how many files of a collection have to go to a tape.
func (r *rig) waiting() int64 {
	r.t.Helper()
	s, err := r.Catalog.Statistics(r.t.Context(), r.slugs["all"])
	r.must(err)
	return s.WaitingFiles
}

// test runs f in a bubble with a rig whose scanner runs.
func test(t *testing.T, f func(r *rig)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.run()
		defer func() { r.end() }() // of the last process
		f(r)
	})
}
