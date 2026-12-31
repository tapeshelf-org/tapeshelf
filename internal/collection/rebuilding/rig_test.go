package rebuilding

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/copying"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/relay"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/library/checking"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/pack"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/pipeline"
	"github.com/tapeshelf-org/tapeshelf/internal/settings"
	"github.com/tapeshelf-org/tapeshelf/internal/setup/setuptest"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/blanktape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

const capacity = 10_000_000

// guard is the drive that the jobs get. It fails the test if a job could change a tape that it only
// has to read.
type guard struct {
	*jobtest.Drive
	r *rig
}

func (g *guard) Mount(ctx context.Context, mode tape.MountMode) (tape.Volume, error) {
	if mode != tape.ReadOnly && slices.Contains(g.r.old, g.r.inside) {
		g.r.t.Error("the job mounts an old tape so that it can change")
	}
	v, err := g.Drive.Mount(ctx, mode)
	if err != nil || g.r.opens == nil {
		return v, err
	}
	return opening{v, g.r}, nil
}

// opening is a volume that calls rig.opens.
type opening struct {
	tape.Volume
	r *rig
}

// Unwrap lets tape.As find what is inside.
func (v opening) Unwrap() tape.Volume { return v.Volume }

func (v opening) Open(ctx context.Context, name string, offset, length int64) (io.ReadCloser, error) {
	v.r.opens(name)
	return v.Volume.Open(ctx, name, offset, length)
}

func (g *guard) Format(ctx context.Context, o tape.FormatOptions) error {
	if slices.Contains(g.r.old, g.r.inside) {
		g.r.t.Error("the job formats an old tape")
	}
	return g.Drive.Format(ctx, o)
}

// rig is the hardware, a NAS with some files, and a server with one drive. The tests write into the
// catalog what a scan would find, and the first tapes of the volume by hand.
type rig struct {
	t       *testing.T
	nas     string // the folder
	staging string
	dir     string // for the files of packs
	shelf   *fake.Shelf
	fake    *fake.Drive
	drive   *guard
	inside  *fake.Tape
	second  *guard       // another drive, or nil; see moving_test.go
	old     []*fake.Tape // those that were written by hand
	made    []*fake.Tape // every tape that was blank when it came into the drive
	entries []int64      // of T001 in the catalog
	extra   []string     // additional single files on every source tape
	hands   int
	boot    int
	free    atomic.Int64
	mounted string                // what is mounted on the NAS folder
	spool   *jobtest.SpooledDrive // around the drive that writes, or nil
	calls   *jobtest.InUse        // looks at the job around every call of Step, if it is not nil
	after   func(step string)     // is called after every call of Step without an error, if it is not nil
	opens   func(name string)     // is called before a file of a tape is opened, if it is not nil at the mount
	*server
}

// Places implements the folders of Config.
func (r *rig) Places(context.Context) ([]storage.Place, error) {
	return []storage.Place{{Identity: r.mounted}}, nil
}

// loaded says which tapes are in the drives, as the registry does.
type loaded struct{ *jobtest.Drives }

func (l loaded) List() []drives.Drive {
	all := l.Drives.List()
	for i, d := range all {
		if one, err := l.Get(d.Serial); err == nil {
			all[i] = one
		}
	}
	return all
}

// seeing knows the numbers of the tapes in the drives too, as the real registry does.
type seeing struct {
	*jobtest.Drives
	library *library.Library
}

func (s seeing) List() []drives.Drive {
	all := loaded{s.Drives}.List()
	for i, d := range all {
		if d.Loaded != nil && d.Loaded.Cartridge.Volume.UUID != "" {
			uuid := d.Loaded.Cartridge.Volume.UUID
			numbers, _ := s.library.Numbers(context.Background(), []string{uuid})
			all[i].Loaded.Tape = numbers[uuid]
		}
	}
	return all
}

type server struct {
	store   *store.Store
	engine  *job.Engine
	catalog *catalog.Catalog
	library *library.Library
	kind    *Kind
	mover   *Mover
	copies  *copying.Kind // for a copy of a tape that a job has made
	drives  *jobtest.Drives
	stop    func()
}

// with runs f in a bubble with a drive that is much faster than a real one, and a collection games
// with two copies of one volume: T001, and T101 at another house. The NAS still has every file.
func with(t *testing.T, f func(*testing.T, *rig)) {
	t.Helper()
	withSpool(t, jobtest.Everywhere, f)
}

// withSpool is with for a drive that has a spool with room for size bytes, if that is not 0.
func withSpool(t *testing.T, size int64, f func(*testing.T, *rig)) {
	t.Helper()
	withFiles(t, size, nil, f)
}

// withFiles adds single files to every source tape, for sources that fail many reads in a row.
func withFiles(t *testing.T, size int64, extra []string, f func(*testing.T, *rig)) {
	t.Helper()
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := &rig{t: t, dir: t.TempDir(), nas: t.TempDir(), staging: t.TempDir(), mounted: "nas", extra: extra}
		r.free.Store(1e15)
		var err error
		r.shelf, err = fake.Open(t.TempDir())
		r.must(err)
		r.fake, err = r.shelf.AddDrive(fake.DriveOptions{Serial: "HU1", Generation: 5, Speed: 1000})
		r.must(err)
		r.drive = &guard{jobtest.Watch(r.fake), r}
		r.spools(size)
		r.start(storetest.New(t))
		defer r.end()
		_, err = r.catalog.AddCollection(t.Context(), catalog.Collection{Slug: "games", Name: "Games", Kind: "archive", LabelName: "Games", Copies: 2, CreatedAt: time.Now()})
		r.must(err)
		r.must(r.catalog.SetScannedMount(t.Context(), "", "nas"))
		for _, name := range slices.Concat(files, extra) {
			r.put(name, content(name))
		}
		r.scan(slices.Concat(files, extra)...)
		_, err = r.library.AddPlace(t.Context(), library.PlaceChanges{Name: new("Family house")})
		r.must(err)
		r.write(1)
		r.write(2)
		f(t, r)
	})
}

// put writes a file to the NAS. The catalog does not learn that.
func (r *rig) put(name string, content []byte) {
	r.t.Helper()
	file := filepath.Join(r.nas, filepath.FromSlash(name))
	r.must(errors.Join(os.MkdirAll(filepath.Dir(file), 0o755), os.WriteFile(file, content, 0o644), os.Chtimes(file, time.Time{}, catalogtest.Now)))
}

// deletes deletes files from the NAS, and a scan finds that.
func (r *rig) deletes(names ...string) {
	r.t.Helper()
	id, err := r.catalog.StartScan(r.t.Context(), time.Now())
	r.must(err)
	b := catalog.Batch{Scan: id, Collection: 1}
	for _, name := range names {
		b.Gone = append(b.Gone, r.known(name).ID)
		r.must(os.Remove(filepath.Join(r.nas, filepath.FromSlash(name))))
	}
	_, err = r.catalog.RecordScan(r.t.Context(), b)
	r.must(err)
}

func (r *rig) must(err error) {
	r.t.Helper()
	if err != nil {
		r.t.Fatal(err)
	}
}

// noBackups stands for the copies of the catalog, which would take most of the time here.
type noBackups struct{}

func (noBackups) StartAfterTape() {}
func (noBackups) Export(_ context.Context, w io.Writer) error {
	_, err := w.Write(make([]byte, 5_000))
	return err
}

// watched is the kind with somebody who looks at the job around every call; see rig.calls.
type watched struct {
	*Kind
	r *rig
}

func (w watched) Step(ctx context.Context, run *job.Run) (job.Outcome, error) {
	if w.r.calls != nil {
		return w.r.calls.Step(ctx, run, w.r.get, w.Kind.Step)
	}
	out, err := w.Kind.Step(ctx, run)
	if w.r.after != nil && err == nil {
		w.r.after(run.Step())
	}
	return out, err
}

type watchedMover struct {
	*Mover
	r *rig
}

func (w watchedMover) Step(ctx context.Context, run *job.Run) (job.Outcome, error) {
	if w.r.calls != nil {
		return w.r.calls.Step(ctx, run, w.r.get, w.Mover.Step)
	}
	out, err := w.Mover.Step(ctx, run)
	if w.r.after != nil && err == nil {
		w.r.after(run.Step())
	}
	return out, err
}

// start starts a server on st.
func (r *rig) start(st *store.Store) {
	r.t.Helper()
	ctx, cancel := context.WithCancel(r.t.Context())
	log, bus := slog.New(slog.DiscardHandler), events.New()
	cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + r.t.TempDir()})
	r.must(err)
	current, err := settings.Open(ctx, cfg, st)
	r.must(err)
	s := &server{store: st, catalog: catalog.New(st), library: library.New(st, bus, current), drives: &jobtest.Drives{}}
	setuptest.Done(r.t, st, bus)
	if r.spool != nil {
		r.spool.Free()
	}
	s.drives.Set(r.drive)
	c := Config{StorageDir: r.nas, Folders: r, Config: relay.Config{
		Log: log, Store: st, Catalog: s.catalog, Library: s.library, Drives: loaded{s.drives}, Settings: current.Get,
		Checking:   checking.New(checking.Config{Log: log, Store: st, Bus: bus, Catalog: s.catalog, Library: s.library, Drives: s.drives, Settings: current.Get}),
		Blank:      blanktape.New(st, s.library, s.drives),
		Writer:     &ontape.Writer{Catalog: s.catalog, Backups: noBackups{}, TempDir: r.t.TempDir(), Program: "tapeshelf test"},
		StagingDir: r.staging, Free: func(string) (int64, error) { return r.free.Load(), nil }, Boot: fmt.Sprint("boot ", r.boot),
	}}
	s.kind, s.mover, s.copies = New(c), NewMover(c), copying.New(c.Config)
	for _, base := range []*relay.Base{s.kind.Base, s.mover.Base, s.copies.Base} {
		base.Tune = func(o *pipeline.Options) { o.Buffer, o.Block = 1_000_000, 10_000 }
		base.Capacity = capacity
	}
	if r.second != nil {
		s.drives.Set(r.drive, r.second)
	}
	s.engine = job.New(job.Config{Log: log, Store: st, Bus: bus, Drives: seeing{s.drives, s.library}, Explain: func(err error) *fault.Error {
		if f, ok := errors.AsType[*fault.Error](err); ok {
			return f
		}
		return &fault.Error{Code: fault.Internal, Message: "internal: " + err.Error(), Cause: err}
	}})
	s.engine.Register(Name, watched{s.kind, r})
	s.engine.Register(MoveName, watchedMover{s.mover, r})
	s.engine.Register(copying.Name, s.copies)
	r.server = s
	r.must(s.engine.Start(ctx))
	s.stop = sync.OnceFunc(func() { s.engine.Stop(); cancel() })
	r.wait(time.Second)
}

// end stops the server at the end of a test.
func (r *rig) end() {
	r.stop()
	if r.spool != nil {
		r.spool.Free()
	}
}

// spools puts a spool with room for size bytes between the jobs and the drive that writes, if that is
// not 0.
func (r *rig) spools(size int64) {
	if size == 0 {
		return
	}
	r.spool = jobtest.WithSpool(r.t, r.drive.Drive.Drive, size, slog.New(slog.DiscardHandler))
	r.drive.Drive.Drive = r.spool
}

// crash ends the server as a power cut does, at this moment.
func (r *rig) crash(meanwhile ...func()) (restart func()) {
	found := storetest.AfterCrash(r.t, r.store)
	return func() {
		r.fake.PowerOff()
		r.stop()
		r.must(r.store.Close())
		r.boot++
		if r.spool != nil {
			r.spool.Restart()
		}
		r.fake.PowerOn()
		for _, f := range meanwhile {
			f()
		}
		r.start(found)
	}
}

// wait lets time pass on the fake clock, and the server do what is due.
func (r *rig) wait(d time.Duration) {
	time.Sleep(d)
	jobtest.Settle()
}

// files are what the NAS has.
var files = []string{"a/1", "a/2", "a/3", "b/one", "b/two", "b/three", "b/four", "b/empty", "c/large", "d/more"}

// content is that of a file. It follows from the name.
func content(name string) []byte {
	size := 30_000
	switch path.Base(name) {
	case "empty":
		size = 0
	case "large":
		size = 300_000
	}
	all, seed := make([]byte, 0, size+32), sha256.Sum256([]byte(name))
	for len(all) < size {
		all = append(all, seed[:]...)
		seed = sha256.Sum256(seed[:])
	}
	return all[:size]
}

// scan finds these files and no others.
func (r *rig) scan(names ...string) {
	r.t.Helper()
	ctx := r.t.Context()
	id, err := r.catalog.StartScan(ctx, time.Now())
	r.must(err)
	b := catalog.Batch{Scan: id, Collection: 1}
	for _, name := range names {
		b.Found = append(b.Found, catalog.Found{Path: name, Item: path.Dir(name), Size: int64(len(content(name))), ModTime: catalogtest.Now, SHA256: new(catalog.SHA256(sha256.Sum256(content(name))))})
	}
	_, err = r.catalog.RecordScan(ctx, b)
	r.must(err)
}

func (r *rig) known(name string) catalog.File {
	r.t.Helper()
	folder, err := r.catalog.Folder(r.t.Context(), 1, path.Dir(name))
	r.must(err)
	for _, f := range catalogtest.All(r.t, 100, func(p paging.Request) (paging.Page[catalog.File], error) {
		return r.catalog.Files(r.t.Context(), folder.ID, p)
	}) {
		if f.Path == name {
			return f
		}
	}
	r.t.Fatalf("the catalog does not have %s", name)
	return catalog.File{}
}

// write writes a copy of the volume by hand: single files, an empty one, a part, and a pack. The
// second one has the same as the first, and goes to the other house.
func (r *rig) write(n int) {
	r.t.Helper()
	r.hands++
	job, ctx := int64(1000+r.hands), r.t.Context()
	tp, err := r.shelf.AddTape(fake.TapeOptions{Generation: 5, Capacity: capacity})
	r.must(err)
	drive, err := r.shelf.AddDrive(fake.DriveOptions{Serial: fmt.Sprint("HAND", r.hands), Generation: 5, Speed: fake.Instant})
	r.must(err)
	r.must(errors.Join(drive.Insert(tp), drive.Load(ctx)))
	status, err := drive.Status(ctx)
	r.must(err)
	var made library.Tape
	r.must(r.library.Change(ctx, func(t *library.Tx) (err error) {
		if _, err = t.Reserve(job, library.Target{Collection: "games", Volume: 1, Copy: n}); err == nil {
			made, err = t.Begin(job, *status.Tape)
		}
		return err
	}))
	r.must(drive.Format(ctx, tape.FormatOptions{Name: made.Name, Barcode: made.Barcode}))
	v, err := drive.Mount(ctx, tape.ReadWrite)
	r.must(err)
	r.must(r.library.Change(ctx, func(t *library.Tx) (err error) {
		made, err = t.Formatted(job, v.Info(), tape.Usage{Capacity: capacity, Free: capacity})
		return err
	}))

	var names []string
	var entries []catalog.Written
	put := func(name string, content []byte, e catalog.Written) {
		w, err := v.Create(ctx, name, catalogtest.Now)
		r.must(err)
		_, err = w.Write(content)
		r.must(errors.Join(err, w.Close()))
		if n > 1 {
			e = catalog.Written{CopyOf: r.entries[len(names)]}
		}
		e.Size = int64(len(content))
		names, entries = append(names, name), append(entries, e)
	}
	of := func(name string) catalog.WrittenContent {
		f := r.known(name)
		return catalog.WrittenContent{File: f.ID, Size: f.Size, ModTime: f.ModTime, SHA256: sha256.Sum256(content(name))}
	}
	for _, name := range []string{"a/1", "b/empty", "a/2"} {
		put(name, content(name), catalog.Written{Content: new(of(name))})
	}
	tar, members := r.pack(packed...)
	for i := range members {
		members[i].WrittenContent = of(packed[i])
	}
	put("b/pack-0001.tar", tar, catalog.Written{Pack: &catalog.WrittenPack{Item: r.known("b/one").Item, Members: members}})
	part := content("c/large")[:partSize]
	put("c/large.part-0", part, catalog.Written{PartSHA256: new(catalog.SHA256(sha256.Sum256(part))), Content: new(of("c/large"))})
	put("a/3", content("a/3"), catalog.Written{Content: new(of("a/3"))})
	for _, name := range r.extra {
		put(name, content(name), catalog.Written{Content: new(of(name))})
	}

	r.must(v.Sync())
	for i, name := range names {
		on, err := v.Stat(name)
		r.must(err)
		entries[i].Partition, entries[i].Block = on.Position.Partition, on.Position.Block
	}
	usage, err := v.Usage()
	r.must(errors.Join(err, v.Unmount(), drive.Eject(), drive.TakeOut()))
	ids, err := r.catalog.RecordWritten(ctx, made.Row, job, time.Now(), entries)
	r.must(errors.Join(err, r.catalog.Verified(ctx, ids, time.Now())))
	if n == 1 {
		r.entries = ids
	}
	r.must(r.library.Change(ctx, func(t *library.Tx) error { return errors.Join(t.Written(made.ID, usage), t.Fill(made.ID)) }))
	if n > 1 {
		_, err = r.library.Edit(ctx, made.ID, r.tapeOf(made.ID).Version, library.Changes{Place: new("family-house")})
		r.must(err)
	}
	r.old = append(r.old, tp)
}

// packed are the files in the pack, and partSize is how much of c/large is on the tapes. d/more is
// only on the NAS.
var packed = []string{"b/one", "b/two", "b/three", "b/four"}

const partSize = 100_000

func (r *rig) pack(names ...string) (tar []byte, members []catalog.PackMember) {
	r.t.Helper()
	all := make([]onOld, len(names))
	for i, name := range names {
		all[i] = packOf(name)
	}
	return r.packAll(all)
}

func (r *rig) packAll(files []onOld) (tar []byte, members []catalog.PackMember) {
	r.t.Helper()
	var all []pack.Member
	for _, f := range files {
		file := filepath.Join(r.dir, filepath.FromSlash(f.path))
		r.must(errors.Join(os.MkdirAll(filepath.Dir(file), 0o755), os.WriteFile(file, f.content, 0o644)))
		all = append(all, pack.Member{Name: f.path, Size: int64(len(f.content)), Source: pipeline.Disk{Path: file}})
	}
	p, err := pack.New(all)
	r.must(err)
	source, err := p.Open()
	r.must(err)
	tar, err = io.ReadAll(source)
	r.must(errors.Join(err, source.Check(), source.Close()))
	for _, one := range p.Results(pipeline.Result{}) {
		members = append(members, catalog.PackMember{Offset: one.Offset})
	}
	return tar, members
}

// insert puts a tape into the drive, in place of one that is there.
func (r *rig) insert(tp *fake.Tape) {
	r.t.Helper()
	r.must(errors.Join(r.fake.Eject(), r.fake.TakeOut()))
	r.inside = tp
	r.must(r.fake.Insert(tp))
}

func (r *rig) blank() *fake.Tape {
	r.t.Helper()
	tp, err := r.shelf.AddTape(fake.TapeOptions{Generation: 5, Capacity: capacity})
	r.must(err)
	r.made = append(r.made, tp)
	return tp
}

func (r *rig) queue(request Request) (int64, error) {
	r.t.Helper()
	j, err := r.engine.Queue(r.t.Context(), request.Spec())
	if err != nil {
		return 0, err
	}
	return j.ID, nil
}

func (r *rig) get(id int64) *job.Job {
	r.t.Helper()
	j, err := r.engine.Get(r.t.Context(), id)
	r.must(err)
	return j
}

func (r *rig) tapeOf(number string) library.Tape {
	r.t.Helper()
	t, err := r.library.Tape(r.t.Context(), number)
	r.must(err)
	return t
}

// until waits until f says that the job is there.
func (r *rig) until(id int64, f func(*job.Job) bool) *job.Job {
	r.t.Helper()
	for range 3_000 {
		j := r.get(id)
		if f(j) {
			return j
		}
		if j.State.Finished() {
			break
		}
		r.wait(50 * time.Millisecond)
	}
	r.t.Fatalf("the job does not get there: %s", r.says(id))
	return nil
}

// waitsFor waits until the job wants a tape: a number, or "" for a blank one.
func (r *rig) waitsFor(id int64, number string) {
	r.t.Helper()
	r.until(id, func(j *job.Job) bool {
		return j.State == job.Waiting && j.Wait != nil && j.Wait.Tape == number && (number != "" || j.Wait.Reason == job.ReasonBlankTape)
	})
}

// serve does what the job asks for until it ends, or until held is closed: it brings the tapes
// and lets it go on.
func (r *rig) serve(id int64, held <-chan struct{}) *job.Job {
	r.t.Helper()
	for range 3_000 {
		j := r.get(id)
		select {
		case <-held:
			return j
		default:
		}
		switch {
		case j.State.Finished():
			return j
		case j.State == job.Stopped:
			_, err := r.engine.Resume(r.t.Context(), id)
			r.must(err)
		case j.State != job.Waiting || j.Wait == nil:
		case j.Wait.Reason == job.ReasonBlankTape, j.Wait.Reason == job.ReasonDecision && j.Wait.Otherwise == job.ReasonBlankTape:
			if tp := r.inside; tp == nil || tp.State().Content != tape.ContentBlank {
				r.insert(r.blank())
			}
		case j.Wait.Reason == job.ReasonTape:
			tp := r.tape(j.Wait.Tape)
			if r.inside != tp || tp.State().Ejected {
				r.insert(tp)
			}
		}
		r.wait(50 * time.Millisecond)
	}
	r.t.Fatalf("the job does not end: %s", r.says(id))
	return nil
}

// says returns everything that a job tells the user.
func (r *rig) says(id int64) string {
	r.t.Helper()
	j := r.get(id)
	text := string(j.State) + ":"
	for _, s := range j.Steps {
		text += fmt.Sprintf(" %s:%s %q", s.Name, s.State, s.Detail)
	}
	log, err := r.engine.Log(r.t.Context(), id)
	r.must(err)
	for _, l := range log {
		text += "\n" + l.Text
	}
	return fmt.Sprintf("%s\nwaits for %+v", text, j.Wait)
}

func (r *rig) wantSays(id int64, parts ...string) {
	r.t.Helper()
	text := r.says(id)
	for _, part := range parts {
		if !strings.Contains(text, part) {
			r.t.Errorf("the job does not say %q:\n%s", part, text)
		}
	}
}

// wantEmpty says that nothing is left in the staging folder.
func (r *rig) wantEmpty() {
	r.t.Helper()
	r.wait(time.Second)
	left, err := os.ReadDir(r.staging)
	r.must(err)
	if len(left) > 0 {
		r.t.Errorf("the staging folder still has %v", left)
	}
}

// tape returns the tape with a number.
func (r *rig) tape(number string) *fake.Tape {
	r.t.Helper()
	uuid := r.tapeOf(number).UUID
	for _, tp := range slices.Concat(r.old, r.made) {
		if uuid != "" && tp.State().Volume.UUID == uuid {
			return tp
		}
	}
	r.t.Fatalf("there is no tape %s", number)
	return nil
}

// wantOn compares a tape with what the volume should have: every file without those in lacks, with
// the right content in the place that the catalog has, and nothing else that the catalog does not
// know.
func (r *rig) wantOn(number string, lacks ...string) {
	r.t.Helper()
	t, tp := r.tapeOf(number), r.tape(number)
	if !t.Full || t.Condition != library.OK || t.Suspect || t.Replaces != "" || t.Missing != int64(len(lacks)) {
		r.t.Errorf("the library has %+v", t)
	}
	list, err := tp.Files()
	r.must(err)
	at := map[tape.Position]string{}
	for _, f := range list {
		if f.Size > 0 && !ontape.Own(f.Path) {
			at[f.Position] = f.Path
		}
	}
	used := map[string]bool{}
	for _, name := range slices.Concat(files, r.extra) {
		want := content(name)
		if name == "c/large" {
			want = want[:partSize]
		}
		there := false
		for _, l := range r.known(name).Locations {
			if l.Tape != t.Row {
				continue
			}
			there = true
			if l.VerifiedAt == nil || !l.Readable {
				r.t.Errorf("%s on %s does not count: %+v", name, number, l)
			}
			if len(want) == 0 {
				continue
			}
			file := at[tape.Position{Partition: l.Partition, Block: l.Block}]
			used[file] = true
			has, err := tp.ReadFile(file)
			r.must(err)
			if l.Pack != 0 {
				has = has[l.Offset : l.Offset+int64(len(want))]
			}
			if !bytes.Equal(has, want) {
				r.t.Errorf("%s on %s has something else in %s", name, number, file)
			}
		}
		if missing := slices.Contains(lacks, name); there == (missing || name == "d/more") {
			r.t.Errorf("%s on %s: %v", name, number, there)
		}
	}
	if len(used) != len(at) {
		r.t.Errorf("%s has %v, and the catalog knows only %v", number, at, used)
	}
	page, err := r.catalog.MissingFiles(r.t.Context(), t.Row, paging.Request{Limit: 100})
	r.must(err)
	var listed []string
	for _, f := range page.Items {
		listed = append(listed, f.Path)
	}
	slices.Sort(listed)
	if !slices.Equal(listed, lacks) {
		r.t.Errorf("the list of what %s lacks is %v, want %v", number, listed, lacks)
	}
	if info := r.describes(tp); info.Tape != number || !info.Full || info.Volume != 1 || info.VolumeUUID != t.UUID {
		r.t.Errorf("%s says %+v", number, info)
	}
}

// wantReplaced says that a tape has taken the place of another one.
func (r *rig) wantReplaced(old, by string) {
	r.t.Helper()
	if t := r.tapeOf(old); t.ReplacedBy != by || t.Condition != library.Replaced && t.Condition != library.Destroyed {
		r.t.Errorf("the old tape is %+v", t)
	}
	if a, b := r.tapeOf(old), r.tapeOf(by); a.Copy != b.Copy || a.Volume != b.Volume || a.Collection != b.Collection {
		r.t.Errorf("%+v has replaced %+v", b, a)
	}
}

// describes returns what a tape says about itself.
func (r *rig) describes(tp *fake.Tape) ontape.Info {
	r.t.Helper()
	r.hands++
	drive, err := r.shelf.AddDrive(fake.DriveOptions{Serial: fmt.Sprint("HAND", r.hands), Generation: 5, Speed: fake.Instant})
	r.must(err)
	if r.inside == tp {
		r.must(errors.Join(r.fake.Eject(), r.fake.TakeOut()))
		r.inside = nil
	}
	r.must(errors.Join(drive.Insert(tp), drive.Load(r.t.Context())))
	v, err := drive.Mount(r.t.Context(), tape.ReadOnly)
	r.must(err)
	folder, err := ontape.Open(r.t.Context(), v)
	r.must(err)
	r.must(folder.Check(r.t.Context()))
	r.must(errors.Join(v.Unmount(), drive.Eject(), drive.TakeOut()))
	return folder.Info
}

// allMissing asks for the whole list of T001, also for what a job has put there.
var allMissing = gen.ListMissingFilesParams{Tape: 1, State: -1, Own: 1, Count: 10}

// allow says that a job may write to a tape that counts.
func (r *rig) allow(number string) {
	r.t.Helper()
	tp := r.tape(number)
	r.old = slices.DeleteFunc(r.old, func(o *fake.Tape) bool { return o == tp })
	if !slices.Contains(r.made, tp) {
		r.made = append(r.made, tp)
	}
}

// scanAs finds a file with a content of its own.
func (r *rig) scanAs(name string, content []byte) {
	r.t.Helper()
	id, err := r.catalog.StartScan(r.t.Context(), time.Now())
	r.must(err)
	_, err = r.catalog.RecordScan(r.t.Context(), catalog.Batch{Scan: id, Collection: 1, Found: []catalog.Found{
		{Path: name, Item: path.Dir(name), Size: int64(len(content)), ModTime: catalogtest.Now, SHA256: new(catalog.SHA256(sha256.Sum256(content)))},
	}})
	r.must(err)
}

// mark marks a tape as lost, for example.
func (r *rig) mark(number string, is library.Condition) {
	r.t.Helper()
	_, err := r.library.Mark(r.t.Context(), number, is)
	r.must(err)
}

// suspect marks a tape as one that has to be checked.
func (r *rig) suspect(number string) {
	r.t.Helper()
	r.must(r.library.Change(r.t.Context(), func(t *library.Tx) error { return t.Suspect(number) }))
}

// wantRefused asks for a job that there must not be.
func (r *rig) wantRefused(request Request, code fault.Code, says string) {
	r.t.Helper()
	_, err := r.queue(request)
	if f, ok := errors.AsType[*fault.Error](err); !ok || f.Code != code || !strings.Contains(f.Message, says) {
		r.t.Errorf("%+v gets %v, want %s with %q", request, err, code, says)
	}
}

// untouched remembers what is on a tape. check fails the test if that has changed.
func (r *rig) untouched(tp *fake.Tape) (check func()) {
	r.t.Helper()
	print := func() []byte {
		all, err := tp.Files()
		r.must(err)
		return fmt.Appendf(nil, "%+v %+v", tp.State().Volume, all)
	}
	before := print()
	return func() {
		r.t.Helper()
		if now := print(); !bytes.Equal(now, before) {
			r.t.Errorf("the tape has changed from\n%s\nto\n%s", before, now)
		}
	}
}
