package copying

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/buffer"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/relay"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/library/checking"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/pack"
	"github.com/tapeshelf-org/tapeshelf/internal/pipeline"
	"github.com/tapeshelf-org/tapeshelf/internal/settings"
	"github.com/tapeshelf-org/tapeshelf/internal/setup/setuptest"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/blanktape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

const capacity = 10_000_000

// guard is the drive that the jobs get. It fails the test if a job could change an original.
type guard struct {
	*jobtest.Drive
	r      *rig
	serial string
	inside *fake.Tape // of the second drive; that of the first one is in rig
	speed  int64      // at which it reads, in bytes per second, or 0 for that of the drive
}

func (g *guard) original() bool {
	inside := g.inside
	if g == g.r.drive {
		inside = g.r.inside
	}
	return slices.Contains(g.r.originals, inside)
}

func (g *guard) Mount(ctx context.Context, mode tape.MountMode) (tape.Volume, error) {
	if mode == tape.ReadWrite && g.original() {
		g.r.t.Error("the job mounts the original so that it can change")
	}
	v, err := g.Drive.Mount(ctx, mode)
	if err != nil || g.speed == 0 {
		return v, err
	}
	return slowVolume{v, g.speed}, nil
}

type slowVolume struct {
	tape.Volume
	speed int64
}

func (v slowVolume) Open(ctx context.Context, path string, offset, length int64) (io.ReadCloser, error) {
	r, err := v.Volume.Open(ctx, path, offset, length)
	return slowReader{r, v.speed}, err
}

type slowReader struct {
	io.ReadCloser
	speed int64
}

func (r slowReader) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	time.Sleep(time.Duration(int64(n) * int64(time.Second) / r.speed))
	return n, err
}

func (g *guard) Format(ctx context.Context, o tape.FormatOptions) error {
	if g.original() {
		g.r.t.Error("the job formats the original")
	}
	return g.Drive.Format(ctx, o)
}

// Info says the same serial number for every drive, so a new one has the jobs of the old one, as
// after App.AdoptDrive.
func (g *guard) Info() tape.DriveInfo {
	info := g.Drive.Info()
	info.Serial = g.serial
	return info
}

// rig is the hardware and a server with one drive. There is no NAS: the tests write into the
// catalog what a scan would find, and the first tapes of the volumes by hand.
type rig struct {
	t       *testing.T
	staging string
	shelf   *fake.Shelf
	fake    *fake.Drive
	drive   *guard
	// second is another drive that gets jobs, or nil.
	second *guard
	other  *fake.Drive // in it
	inside *fake.Tape
	// sees means that the server knows what is in a drive that is alone. It always does with two.
	sees bool
	// generation is that of the drive and of the blank tapes.
	generation tape.Generation
	originals  []*fake.Tape
	copies     []*fake.Tape // every tape that was blank when it came into the drive
	hands      int
	open       bool           // original leaves its volume open
	target     library.Target // what original writes, if it is not the first copy of the next volume
	boot       int
	free       int64
	busy       time.Duration // how long the kind busy needs
	env        []string
	previews   []string              // what Previews was told
	spool      *jobtest.SpooledDrive // around the drive that writes, or nil
	small      int64                 // the capacity of blank tapes, if it is not the usual one
	during     bool                  // the setup has not ended
	calls      *jobtest.InUse        // looks at the job around every call of Step, if it is not nil
	after      func(step string)     // is called after every call of Step without an error, if it is not nil
	*server
}

type server struct {
	store   *store.Store
	bus     *events.Bus
	engine  *job.Engine
	catalog *catalog.Catalog
	library *library.Library
	kind    *Kind
	flows   *buffer.Records
	drives  interface {
		job.Drives
		blanktape.Drives
		Set(...tape.Drive)
		SetRole(string, drives.Role)
	}
	stop func()
}

// everyFew are the sizes of the spool for a test that interrupts a job at every operation, and the
// steps between these. Most jobs have none.
var everyFew = []struct {
	spool int64
	step  int
}{{jobtest.Everywhere, 1}, {5_000_000, 5}}

// name is that of a subtest.
func name(n any, spool int64) string {
	if spool > 0 {
		return fmt.Sprint(n, " with a spool")
	}
	return fmt.Sprint(n)
}

// eitherWay runs a test without a spool and with one.
func eitherWay(t *testing.T, test string, f func(t *testing.T, spool int64)) {
	for _, with := range everyFew {
		t.Run(name(test, with.spool), func(t *testing.T) { f(t, with.spool) })
	}
}

// silent is for the env of with: the drive cannot say whether a tape has its end of data.
const silent = "silent"

// with runs f in a bubble with a drive that is much faster than a real one, and a collection
// games that keeps two copies of everything.
func with(t *testing.T, f func(*testing.T, *rig), env ...string) {
	t.Helper()
	t.Parallel()
	synctest.Test(t, func(t *testing.T) { inBubble(t, jobtest.Everywhere, f, env, false) })
}

// duringSetup is with for an instance whose setup has not ended, although its library has tapes,
// as after a recovery of the catalog.
func duringSetup(t *testing.T, f func(*testing.T, *rig)) {
	t.Helper()
	t.Parallel()
	synctest.Test(t, func(t *testing.T) { inBubble(t, jobtest.Everywhere, f, nil, true) })
}

// withSpool is with for a drive that has a spool with room for size bytes, if that is not 0.
func withSpool(t *testing.T, size int64, f func(*testing.T, *rig), env ...string) {
	t.Helper()
	t.Parallel()
	synctest.Test(t, func(t *testing.T) { inBubble(t, size, f, env, false) })
}

// inBubble is the body of all three. The rules of tools/testbudget see a bubble only in a function
// that calls synctest.Test itself.
func inBubble(t *testing.T, size int64, f func(*testing.T, *rig), env []string, during bool) {

	r := &rig{t: t, staging: t.TempDir(), free: 1e15, env: env, generation: 5, during: during}
	var err error
	r.shelf, err = fake.Open(t.TempDir())
	r.must(err)
	r.fake, err = r.shelf.AddDrive(fake.DriveOptions{Serial: "HU1", Generation: 5, Speed: 1000, EndUnknown: slices.Contains(env, silent)})
	r.must(err)
	r.drive = &guard{Drive: jobtest.Watch(r.fake), r: r, serial: "HU1"}
	if size > 0 {
		r.spools(size)
	}
	r.start(storetest.New(t))
	defer func() {
		r.stop()
		if r.spool != nil {
			r.spool.Free()
		}
	}()
	_, err = r.catalog.AddCollection(t.Context(), catalog.Collection{Slug: "games", Name: "Games", Kind: "photos", LabelName: "Games", Copies: 2, CreatedAt: time.Now()})
	r.must(err)
	r.scan(files...)
	f(t, r)
}

func (r *rig) must(err error) {
	r.t.Helper()
	if err != nil {
		r.t.Fatal(err)
	}
}

// OnTape is that of Previews.
func (r *rig) OnTape(_ context.Context, collection, uuid string, zip int64, _ []catalog.SHA256) error {
	r.previews = append(r.previews, fmt.Sprint(collection, " ", uuid, " ", zip))
	return nil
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

// start starts a server on st.
func (r *rig) start(st *store.Store) {
	r.t.Helper()
	ctx, cancel := context.WithCancel(r.t.Context())
	log, bus := slog.New(slog.DiscardHandler), events.New()
	env := slices.DeleteFunc(slices.Clone(r.env), func(one string) bool { return one == silent })
	cfg, err := config.Load(append([]string{"TAPESHELF_DATA_DIR=" + r.t.TempDir()}, env...))
	r.must(err)
	current, err := settings.Open(ctx, cfg, st)
	r.must(err)
	s := &server{store: st, bus: bus, catalog: catalog.New(st), library: library.New(st, bus, current), drives: &jobtest.Drives{}}
	if r.second != nil || r.sees {
		s.drives = jobtest.Seeing{Drives: &jobtest.Drives{}, Library: s.library}
	}
	if !r.during {
		setuptest.Done(r.t, st, bus)
	}
	if r.spool != nil {
		r.spool.Free()
	}
	s.drives.Set(r.drive)
	if r.second != nil {
		s.drives.Set(r.drive, r.second)
	}
	s.flows = buffer.New(log, st, bus, func(context.Context) string { return "device sdb" })
	s.kind = New(relay.Config{
		Log: log, Store: st, Catalog: s.catalog, Library: s.library, Drives: s.drives, Settings: current.Get, Flows: s.flows,
		Checking:   checking.New(checking.Config{Log: log, Store: st, Bus: bus, Catalog: s.catalog, Library: s.library, Drives: s.drives, Settings: current.Get}),
		Blank:      blanktape.New(st, s.library, s.drives),
		Writer:     &ontape.Writer{Catalog: s.catalog, Backups: jobtest.NoBackups{}, TempDir: r.t.TempDir(), Program: "tapeshelf test"},
		Previews:   r,
		StagingDir: r.staging, Free: func(string) (int64, error) { return r.free, nil }, Boot: fmt.Sprint("boot ", r.boot),
	})
	s.kind.Tune = func(o *pipeline.Options) { o.Buffer, o.Block = 1_000_000, 10_000 }
	s.kind.Capacity = capacity
	s.engine = job.New(job.Config{Log: log, Store: st, Bus: bus, Drives: s.drives, Explain: jobtest.Explain})
	s.engine.Register(Name, watched{s.kind, r})
	s.engine.Register("busy", &jobtest.Kind{OnStep: func(ctx context.Context, run *job.Run) (job.Outcome, error) {
		select { // some other job that needs a drive
		case <-ctx.Done():
			return job.Outcome{}, ctx.Err()
		case <-time.After(r.busy):
			return job.End(), nil
		}
	}})
	r.server = s
	r.must(s.engine.Start(ctx))
	s.stop = sync.OnceFunc(func() { s.engine.Stop(); cancel() })
	r.wait(time.Second)
}

// spools puts a spool with room for size bytes between the jobs and the drive that writes.
func (r *rig) spools(size int64) {
	r.spool = jobtest.WithSpool(r.t, r.drive.Drive.Drive, size, slog.New(slog.DiscardHandler))
	r.drive.Drive.Drive = r.spool
}

// serverDies ends only the server. The drive has lost the connection then, and gives the tape what is
// in the spool up to the last mark.
func (r *rig) serverDies(release func()) (restart func()) {
	found := storetest.AfterCrash(r.t, r.store)
	if v := r.spool.Volume(); v != nil {
		v.Lose(release)
	} else {
		release()
	}
	return func() {
		r.stop()
		r.must(r.store.Close())
		r.start(found)
	}
}

// crash ends the server as a power cut does, at this moment.
func (r *rig) crash(meanwhile ...func()) (restart func()) {
	found := storetest.AfterCrash(r.t, r.store)
	return func() {
		r.fake.PowerOff()
		if r.other != nil {
			r.other.PowerOff()
		}
		r.stop()
		r.must(r.store.Close())
		r.boot++
		if r.spool != nil {
			r.spool.Restart()
		}
		r.fake.PowerOn()
		if r.other != nil {
			r.other.PowerOn()
		}
		for _, f := range meanwhile {
			f()
		}
		r.start(found)
	}
}

// another gives the jobs to another drive. The tape in the old one stays there.
func (r *rig) another(g tape.Generation) {
	r.t.Helper()
	d, err := r.shelf.AddDrive(fake.DriveOptions{Serial: fmt.Sprint("NEW", g), Generation: g, Speed: 1000})
	r.must(err)
	r.fake, r.inside, r.generation = d, nil, g
	r.drive = &guard{Drive: jobtest.Watch(d), r: r, serial: "HU1"}
	r.drives.Set(r.drive)
}

// wait lets time pass on the fake clock, and the server do what is due.
func (r *rig) wait(d time.Duration) {
	time.Sleep(d)
	jobtest.Settle()
}

// files are what the NAS has.
var files = []string{"a/1", "a/2", "a/3", "b/one", "b/two", "b/empty", "c/large", "d/new"}

// content is that of a file. It follows from the name.
func content(name string) []byte {
	size := 30_000
	switch path.Base(name) {
	case "empty":
		size = 0
	case "large":
		size = 300_000
	}
	return jobtest.Noise(name, size)
}

// scan finds these files and no others.
func (r *rig) scan(names ...string) {
	r.t.Helper()
	b := catalog.Batch{Collection: 1}
	for _, name := range names {
		b.Found = append(b.Found, catalogtest.Found(name, content(name)))
	}
	catalogtest.Scan(r.t, r.catalog, b)
}

func (r *rig) known(name string) catalog.File {
	r.t.Helper()
	return catalogtest.FileAt(r.t, r.catalog, 1, name)
}

// original writes the next volume by hand: single files, an empty one, a part, a pack, one that
// nobody has read back, and one that the catalog does not know. Then the volume is closed.
func (r *rig) original() (*fake.Tape, string) {
	r.t.Helper()
	r.hands++
	job, ctx := int64(1000+r.hands), r.t.Context()
	tp, err := r.shelf.AddTape(fake.TapeOptions{Generation: 5, Capacity: capacity})
	r.must(err)
	h := jobtest.NewTape(r.t, r.shelf, tp, r.library, job, cmp.Or(r.target, library.Target{Collection: "games", Copy: 1}), 0)

	var names []string
	var entries []catalog.Written
	at := catalogtest.Now.Add(time.Duration(r.hands) * time.Hour)
	put := func(name string, content []byte, e catalog.Written) {
		h.Put(name, at, content)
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
	tar, members := r.pack("b/one", "b/two")
	for i := range members {
		members[i].WrittenContent = of([]string{"b/one", "b/two"}[i])
	}
	put("b/pack-0001.tar", tar, catalog.Written{Pack: &catalog.WrittenPack{Item: r.known("b/one").Item, Members: members}})
	part := content("c/large")[:100_000]
	put("c/large.part-0", part, catalog.Written{PartSHA256: new(catalog.SHA256(sha256.Sum256(part))), Content: new(of("c/large"))})
	put("a/3", content("a/3"), catalog.Written{Content: new(of("a/3"))})
	put("d/new", content("d/new"), catalog.Written{Content: new(of("d/new"))}) // nobody reads it back
	h.Put("x/unknown", at, []byte("unknown"))

	h.Place(names, entries)
	usage := h.End()
	ids, err := r.catalog.RecordWritten(ctx, h.Made.Row, job, time.Now(), entries)
	r.must(err)
	r.must(r.catalog.Verified(ctx, ids[:len(ids)-1], time.Now()))
	r.must(r.catalog.Forget(ctx, ids[len(ids)-1:])) // as the write job does when it closes a tape
	r.must(r.library.Change(ctx, func(t *library.Tx) error { return t.Written(h.Made.ID, usage) }))
	if !r.open {
		r.must(r.library.Change(ctx, func(t *library.Tx) error { return t.Fill(h.Made.ID) }))
	}
	r.originals = append(r.originals, tp)
	return tp, h.Made.ID
}

func (r *rig) pack(names ...string) (tar []byte, members []catalog.PackMember) {
	r.t.Helper()
	var all []pack.Member
	for _, name := range names {
		all = append(all, pack.Member{Name: name, Size: int64(len(content(name))), Source: jobtest.Content(content(name))})
	}
	tar, on := jobtest.Pack(r.t, all)
	for _, one := range on {
		members = append(members, catalog.PackMember{Offset: one.Offset})
	}
	return tar, members
}

// insert puts a tape into the drive, in place of one that is there.
func (r *rig) insert(tp *fake.Tape) {
	r.t.Helper()
	r.fake.AwaitStart()
	r.must(errors.Join(r.fake.Eject(), r.fake.TakeOut()))
	r.inside = tp
	r.must(r.fake.Insert(tp))
}

func (r *rig) blank() *fake.Tape {
	r.t.Helper()
	tp, err := r.shelf.AddTape(fake.TapeOptions{Generation: r.generation, Capacity: cmp.Or(r.small, capacity)})
	r.must(err)
	r.copies = append(r.copies, tp)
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

func (r *rig) get(id int64) *job.Job { r.t.Helper(); return jobtest.Get(r.t, r.engine, id) }

func (r *rig) tapeOf(number string) library.Tape {
	r.t.Helper()
	t, err := r.library.Tape(r.t.Context(), number)
	r.must(err)
	return t
}

// until waits until f says that the job is there.
func (r *rig) until(id int64, there func(*job.Job) bool) *job.Job {
	r.t.Helper()
	return jobtest.Until(r.t, r.engine, id, there)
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
func (r *rig) serve(id int64, original *fake.Tape, held <-chan struct{}) *job.Job {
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
			tp := original
			if j.Wait.Tape != j.Tapes[0] {
				tp = r.copies[len(r.copies)-1]
			}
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
func (r *rig) says(id int64) string { r.t.Helper(); return jobtest.Says(r.t, r.engine, id) }

func (r *rig) wantSays(id int64, parts ...string) {
	r.t.Helper()
	jobtest.WantSays(r.t, r.engine, id, parts...)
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

// onTape is everything on a tape that counts, with content and time.
func (r *rig) onTape(tp *fake.Tape) (all []string) {
	r.t.Helper()
	list, err := tp.Files()
	r.must(err)
	for _, f := range list {
		if ontape.Own(f.Path) || f.Path == "d/new" || f.Path == "x/unknown" {
			continue
		}
		content, err := tp.ReadFile(f.Path)
		r.must(err)
		all = append(all, fmt.Sprintf("%s %s %x", f.Path, f.ModTime.UTC(), sha256.Sum256(content)))
	}
	slices.Sort(all)
	return all
}

// recorded returns what the catalog has on a tape, by the place there.
func (r *rig) recorded(number string) (all []catalog.Recorded) {
	r.t.Helper()
	r.must(r.catalog.Recorded(r.t.Context(), r.tapeOf(number).Row, func(one catalog.Recorded) error {
		all = append(all, one)
		return nil
	}))
	return all
}

// wantCopy says that a tape is a complete copy of another one, for the tape itself, for the
// catalog and for the library.
func (r *rig) wantCopy(original *fake.Tape, from string, tp *fake.Tape, number string, n int) {
	r.t.Helper()
	if a, b := r.onTape(original), r.onTape(tp); !slices.Equal(a, b) || len(a) != 6 {
		r.t.Errorf("the copy has\n%s\nand not\n%s", strings.Join(b, "\n"), strings.Join(a, "\n"))
	}
	a, b := r.recorded(from), r.recorded(number)
	if len(a) != len(b) {
		r.t.Fatalf("the catalog has %d entries for the copy, and %d for the original", len(b), len(a))
	}
	for i := range b {
		if !b[i].Verified || b[i].Size != a[i].Size || b[i].Pack != a[i].Pack {
			r.t.Errorf("the entry %d of the copy is %+v, and that of the original %+v", i, b[i], a[i])
		}
	}
	t := r.tapeOf(number)
	if t.Copy != n || !t.Full || t.Condition != library.OK || t.Suspect || t.Replaces != "" || t.UUID != tp.State().Volume.UUID {
		r.t.Errorf("the library has %+v", t)
	}
	info := r.describes(tp)
	if t.OwnBytes == nil || *t.OwnBytes != info.OwnBytes() || info.OwnBytes() == 0 {
		r.t.Errorf("the library does not have the %d bytes of the description of %s", info.OwnBytes(), number)
	}
	if info.Tape != number || info.Copy != n || !info.Full || info.Volume != r.tapeOf(from).Volume || info.VolumeUUID != t.UUID {
		r.t.Errorf("the copy says %+v", info)
	}
}

// wantCopyOf is wantCopy for copy 2.
func (r *rig) wantCopyOf(original *fake.Tape, from string, tp *fake.Tape, number string) {
	r.t.Helper()
	r.wantCopy(original, from, tp, number, 2)
}

// describes returns what a tape says about itself.
func (r *rig) describes(tp *fake.Tape) ontape.Info {
	r.t.Helper()
	if r.inside == tp {
		r.must(errors.Join(r.fake.Eject(), r.fake.TakeOut()))
		r.inside = nil
	}
	h := jobtest.Mount(r.t, r.shelf, tp, tape.ReadOnly)
	folder, err := ontape.Open(r.t.Context(), h.Volume)
	r.must(err)
	r.must(folder.Check(r.t.Context()))
	h.End()
	return folder.Info
}

// untouched remembers what is on a tape. check fails the test if that has changed.
func (r *rig) untouched(tapes ...*fake.Tape) (check func()) {
	r.t.Helper()
	return jobtest.Untouched(r.t, tapes...)
}
