package checking

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job/jobtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/pack"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/pipeline"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/problem"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/settings"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/setup/setuptest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/remote/remotetest"
)

const capacity = 20_000_000

// guard is the drive that the job gets. In every test, it checks that nothing changes a tape,
// and it counts what is read.
type guard struct {
	*fake.Drive
	t *testing.T

	mu    sync.Mutex
	read  int64
	opens int
	// mountError is the answer to Mount, if it is set.
	mountError error
	// spots are places that cannot be read, by the name of a file. What is after them can.
	spots map[string]int64
	// opened is called before a file is opened.
	opened func(name string)
	wrong  int // what the history of the drive gets, see drives.ReadWrong
}

func (g *guard) ReadWrong() { g.set(func() { g.wrong++ }) }

func (g *guard) Format(context.Context, tape.FormatOptions) error {
	g.t.Error("the job formats a tape")
	return errors.New("never")
}

func (g *guard) Erase(context.Context, string) error {
	g.t.Error("the job erases a tape")
	return errors.New("never")
}

func (g *guard) Mount(ctx context.Context, mode tape.MountMode) (tape.Volume, error) {
	if mode != tape.ReadOnly {
		g.t.Error("the job mounts a tape so that it can change")
		return nil, errors.New("never")
	}
	g.mu.Lock()
	fails := g.mountError
	g.mu.Unlock()
	if fails != nil {
		return nil, fails
	}
	v, err := g.Drive.Mount(ctx, mode)
	if err != nil {
		return nil, err
	}
	return &counted{v, g}, nil
}

func (g *guard) set(f func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	f()
}

func (g *guard) bytes() int64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.read
}

type counted struct {
	tape.Volume
	g *guard
}

func (v *counted) Open(ctx context.Context, name string, offset, length int64) (io.ReadCloser, error) {
	v.g.mu.Lock()
	opened := v.g.opened
	v.g.opens++
	v.g.mu.Unlock()
	if opened != nil {
		opened(name)
	}
	r, err := v.Volume.Open(ctx, name, offset, length)
	if err != nil {
		return nil, err
	}
	return &countedReader{r, v.g, name, offset}, nil
}

type countedReader struct {
	io.ReadCloser
	g    *guard
	name string
	at   int64
}

func (r *countedReader) Read(p []byte) (int, error) {
	r.g.mu.Lock()
	bad, ok := r.g.spots[r.name]
	r.g.mu.Unlock()
	if ok && r.at <= bad {
		if p = p[:min(int64(len(p)), bad-r.at)]; len(p) == 0 {
			return 0, tape.ErrMedia
		}
	}
	n, err := r.ReadCloser.Read(p)
	r.at += int64(n)
	r.g.set(func() { r.g.read += int64(n) })
	return n, err
}

// farGuard is a guard in another computer. The history of the drive is in the program itself.
type farGuard struct {
	tape.Drive
	g *guard
}

func (f farGuard) ReadWrong() { f.g.ReadWrong() }

// rig is the hardware and a server with one drive. There is no NAS: the tests write into the
// catalog what a scan would find.
type rig struct {
	t     *testing.T
	dir   string // for the files of packs
	shelf *fake.Shelf
	drive *guard
	away  bool              // the drive is in another computer
	cable *remotetest.Cable // to that computer
	hands int
	zips  zips
	*server
}

type server struct {
	store   *store.Store
	bus     *events.Bus
	engine  *job.Engine
	catalog *catalog.Catalog
	library *library.Library
	stop    func()
}

// with runs f in a bubble with a drive that is much faster than a real one, and a collection
// games with the files in contents. It runs twice, because a drive in another computer hashes there.
func with(t *testing.T, f func(*testing.T, *rig)) {
	t.Helper()
	t.Parallel()
	for _, away := range []bool{false, true} {
		t.Run(map[bool]string{false: "beside", true: "away"}[away], func(t *testing.T) {
			t.Parallel()
			withDrive(t, away, f)
		})
	}
}

func withDrive(t *testing.T, away bool, f func(*testing.T, *rig)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		r := &rig{t: t, dir: t.TempDir(), away: away}
		var err error
		r.shelf, err = fake.Open(t.TempDir())
		r.must(err)
		drive, err := r.shelf.AddDrive(fake.DriveOptions{Serial: "HU1", Generation: 5, Speed: 1000})
		r.must(err)
		r.drive = &guard{Drive: drive, t: t}
		r.start(storetest.New(t))
		defer func() { r.stop() }()
		_, err = r.catalog.AddCollection(t.Context(), catalog.Collection{Slug: "games", Name: "Games", Kind: "archive", LabelName: "Games", Copies: 1, CreatedAt: time.Now()})
		r.must(err)
		r.scan(files...)
		f(t, r)
	})
}

func (r *rig) must(err error) {
	r.t.Helper()
	if err != nil {
		r.t.Fatal(err)
	}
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
	s := &server{store: st, bus: bus, catalog: catalog.New(st), library: library.New(st, bus, current)}
	setuptest.Done(r.t, st, bus)
	list := &jobtest.Drives{}
	if r.away {
		var far tape.Drive
		far, r.cable = remotetest.Away(r.t, r.drive)
		list.Set(farGuard{far, r.drive})
	} else {
		list.Set(r.drive)
	}
	kind := New(Config{Log: log, Store: st, Bus: bus, Catalog: s.catalog, Library: s.library, Drives: list, Settings: current.Get, Previews: &r.zips})
	kind.tune = func(o *pipeline.Options) { o.Buffer, o.Block = 1_000_000, 10_000 }
	s.engine = job.New(job.Config{Log: log, Store: st, Bus: bus, Drives: list, Explain: func(err error) *fault.Error {
		if f, ok := errors.AsType[*fault.Error](err); ok {
			return f
		}
		return &fault.Error{Code: fault.Internal, Message: "internal: " + err.Error(), Cause: err}
	}})
	s.engine.Register(Name, kind)
	r.server = s
	r.must(s.engine.Start(ctx))
	s.stop = sync.OnceFunc(func() { s.engine.Stop(); cancel() })
	r.wait(time.Second)
}

// crash ends the server as a power cut does, at this moment. The drive calls it.
func (r *rig) crash() (restart func()) {
	found := storetest.AfterCrash(r.t, r.store)
	return func() {
		r.drive.PowerOff()
		r.stop()
		r.must(r.store.Close())
		r.drive.PowerOn()
		r.start(found)
	}
}

// wait lets time pass on the fake clock, and the server do what is due.
func (r *rig) wait(d time.Duration) {
	time.Sleep(d)
	jobtest.Settle()
}

// files are what the NAS has. A large one is there for a pause in the middle, and for parts.
var files = []string{"a/1", "a/2", "a/3", "b/one", "b/two", "b/three", "b/empty", "c/large"}

// content is that of a file. It follows from the name.
func content(name string) []byte {
	size := 300_000
	switch {
	case path.Base(name) == "empty":
		size = 0
	case path.Base(name) == "large":
		size = 3_000_000
	}
	return noise(name, size)
}

func (r *rig) found(name string) catalog.Found {
	return catalog.Found{Path: name, Item: path.Dir(name), Size: int64(len(content(name))), ModTime: catalogtest.Now, SHA256: new(catalog.SHA256(sha256.Sum256(content(name))))}
}

// scan finds these files and no others.
func (r *rig) scan(names ...string) {
	r.t.Helper()
	ctx := r.t.Context()
	id, err := r.catalog.StartScan(ctx, time.Now())
	r.must(err)
	b := catalog.Batch{Scan: id, Collection: 1}
	for _, name := range names {
		b.Found = append(b.Found, r.found(name))
	}
	_, err = r.catalog.RecordScan(ctx, b)
	r.must(err)
}

// gone says that files are not on the NAS any more.
func (r *rig) gone(names ...string) {
	r.t.Helper()
	ctx := r.t.Context()
	id, err := r.catalog.StartScan(ctx, time.Now())
	r.must(err)
	b := catalog.Batch{Scan: id, Collection: 1}
	for _, name := range names {
		b.Gone = append(b.Gone, r.known(name).ID)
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

// waiting returns which files wait for a tape.
func (r *rig) waiting() string {
	r.t.Helper()
	var all []string
	for _, name := range files {
		if f := r.known(name); f.TapeStatus(false) == catalog.Waiting {
			all = append(all, name)
		}
	}
	return strings.Join(all, " ")
}

// hand writes tapes in place of a job.
type hand struct {
	r       *rig
	volume  tape.Volume
	entries []catalog.Written
	names   []string
	// unverified are the numbers of entries that nobody reads back.
	unverified map[int]bool
}

// tape makes a tape of volume 1 with what f puts on it, and takes it out of the drive.
func (r *rig) tape(copy int, f func(*hand)) (*fake.Tape, string) {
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
		if _, err = t.Reserve(job, library.Target{Collection: "games", Volume: 1, Copy: copy}); err == nil {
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
	h := &hand{r: r, volume: v, unverified: map[int]bool{}}
	f(h)
	r.must(v.Sync())
	for i, name := range h.names {
		at, err := v.Stat(name)
		r.must(err)
		h.entries[i].Partition, h.entries[i].Block = at.Position.Partition, at.Position.Block
	}
	usage, err := v.Usage()
	r.must(errors.Join(err, v.Unmount(), drive.Eject(), drive.TakeOut()))
	ids, err := r.catalog.RecordWritten(ctx, made.Row, job, time.Now(), h.entries)
	r.must(err)
	var verified []int64
	for i, id := range ids {
		if !h.unverified[i] {
			verified = append(verified, id)
		}
	}
	r.must(r.catalog.Verified(ctx, verified, time.Now()))
	r.must(r.library.Change(ctx, func(t *library.Tx) error { return t.Written(made.ID, usage) }))
	return tp, made.ID
}

// put writes a file of which the catalog does not know yet.
func (h *hand) put(name string, content []byte) {
	h.r.t.Helper()
	w, err := h.volume.Create(h.r.t.Context(), name, time.Time{})
	h.r.must(err)
	_, err = w.Write(content)
	h.r.must(errors.Join(err, w.Close()))
}

func (h *hand) record(name string, w catalog.Written) {
	h.names, h.entries = append(h.names, name), append(h.entries, w)
}

func (h *hand) content(name string) catalog.WrittenContent {
	h.r.t.Helper()
	f := h.r.known(name)
	return catalog.WrittenContent{File: f.ID, Size: f.Size, ModTime: f.ModTime, SHA256: sha256.Sum256(content(name))}
}

func (h *hand) files(names ...string) {
	h.r.t.Helper()
	for _, name := range names {
		c := h.content(name)
		h.put(name, content(name))
		h.record(name, catalog.Written{Size: c.Size, Content: &c})
	}
}

func (h *hand) part(name string, from, to int64) string {
	h.r.t.Helper()
	c, part := h.content(name), content(name)[from:to]
	as := fmt.Sprintf("%s.part-%d", name, from)
	h.put(as, part)
	h.record(as, catalog.Written{Size: to - from, PartOffset: from, PartSHA256: new(catalog.SHA256(sha256.Sum256(part))), Content: &c})
	return as
}

// pack writes a pack and returns where each file is in it.
func (h *hand) pack(name string, paths ...string) map[string]int64 {
	h.r.t.Helper()
	var all []pack.Member
	for _, p := range paths {
		file := filepath.Join(h.r.dir, filepath.FromSlash(p))
		h.r.must(errors.Join(os.MkdirAll(filepath.Dir(file), 0o755), os.WriteFile(file, content(p), 0o644)))
		all = append(all, pack.Member{Name: p, Size: int64(len(content(p))), Source: pipeline.Disk{Path: file}})
	}
	p, err := pack.New(all)
	h.r.must(err)
	source, err := p.Open()
	h.r.must(err)
	tar, err := io.ReadAll(source)
	h.r.must(errors.Join(err, source.Check(), source.Close()))
	at := map[string]int64{}
	var members []catalog.PackMember
	for _, one := range p.Results(pipeline.Result{}) {
		h.r.must(one.Err)
		members = append(members, catalog.PackMember{WrittenContent: h.content(one.Name), Offset: one.Offset})
		at[one.Name] = one.Offset
	}
	h.put(name, tar)
	h.record(name, catalog.Written{Size: int64(len(tar)), Pack: &catalog.WrittenPack{Item: h.r.known(paths[0]).Item, Members: members}})
	return at
}

// insert puts a tape into the drive, in place of one that is there. nil leaves it empty.
func (r *rig) insert(tp *fake.Tape) {
	r.t.Helper()
	r.must(errors.Join(r.drive.Drive.Eject(), r.drive.Drive.TakeOut()))
	if tp != nil {
		r.must(r.drive.Insert(tp))
	}
}

func (r *rig) queueRaw(params string) (int64, error) {
	r.t.Helper()
	j, err := r.engine.Queue(r.t.Context(), job.Spec{Kind: Name, Params: json.RawMessage(params)})
	if err != nil {
		return 0, err
	}
	return j.ID, nil
}

func (r *rig) queue(number string) int64 {
	r.t.Helper()
	id, err := r.queueRaw(`{"tape":"` + number + `"}`)
	r.must(err)
	return id
}

// check puts a tape into the drive and checks it to the end.
func (r *rig) check(tp *fake.Tape, number string) int64 {
	r.t.Helper()
	r.insert(tp)
	id := r.queue(number)
	r.until(id, job.Done)
	return id
}

func (r *rig) get(id int64) *job.Job {
	r.t.Helper()
	j, err := r.engine.Get(r.t.Context(), id)
	r.must(err)
	return j
}

// until waits for a state.
func (r *rig) until(id int64, state job.State) *job.Job {
	r.t.Helper()
	for range 5_000 {
		j := r.get(id)
		if j.State == state {
			return j
		}
		if j.State.Finished() || j.State == job.Stopped {
			break
		}
		r.wait(50 * time.Millisecond)
	}
	r.t.Fatalf("the job does not become %s: %s\n%s", state, r.summary(id), r.lines(id))
	return nil
}

func (r *rig) summary(id int64) string {
	j := r.get(id)
	text := string(j.State)
	for _, s := range j.Steps {
		text += fmt.Sprintf(" %s:%s %q", s.Name, s.State, s.Detail)
	}
	return fmt.Sprintf("%s, waits for %+v", text, j.Wait)
}

func (r *rig) lines(id int64) string {
	r.t.Helper()
	log, err := r.engine.Log(r.t.Context(), id)
	r.must(err)
	var lines []string
	for _, l := range log {
		lines = append(lines, l.Text)
	}
	return strings.Join(lines, "\n")
}

func (r *rig) says(id int64, parts ...string) {
	r.t.Helper()
	log := r.lines(id) + "\n" + r.summary(id)
	for _, part := range parts {
		if !strings.Contains(log, part) {
			r.t.Errorf("the job does not say %q:\n%s", part, log)
		}
	}
}

// problem returns the open problem of a tape with its facts, or nil.
func (r *rig) problem(number string) (*problem.Problem, problem.CheckFacts) {
	r.t.Helper()
	p, err := problem.OfTape(r.t.Context(), r.store.Read(), problem.TapeCheck, number)
	r.must(err)
	var f problem.CheckFacts
	if p != nil {
		r.must(p.Facts(&f))
	}
	return p, f
}

// wantFailed compares the facts of the open problem and the list of what cannot be read, which
// is such as "b/one:nas a/1:T2,T3 a/2:lost".
func (r *rig) wantFailed(number string, want problem.CheckFacts, list string) {
	r.t.Helper()
	p, f := r.problem(number)
	if p == nil || f != want || p.Message == "" {
		r.t.Errorf("the problem is %+v with %+v, want %+v", p, f, want)
	}
	if got := r.unreadable(number); got != list {
		r.t.Errorf("the list has %q, want %q", got, list)
	}
	if t := r.tapeOf(number); !t.Suspect || !t.Full || t.State != library.StateCheckDue || t.CheckedAt != nil {
		r.t.Errorf("the tape is %+v", t)
	}
}

// wantPassed says that nothing is wrong with a tape.
func (r *rig) wantPassed(number string) {
	r.t.Helper()
	if p, _ := r.problem(number); p != nil {
		r.t.Errorf("there is the problem %+v", p)
	}
	if got := r.unreadable(number); got != "" {
		r.t.Errorf("the list has %q", got)
	}
	if n := storetest.Rows(r.t, r.store, "unreadable_files"); n != 0 {
		r.t.Errorf("there are %d unreadable files", n)
	}
	if t := r.tapeOf(number); t.Suspect || t.Condition != library.OK || t.CheckedAt == nil || time.Since(*t.CheckedAt) > time.Minute {
		r.t.Errorf("the tape is %+v", t)
	}
}

// left says what the plan for a new tape knows about a tape, such as "2 read, 1 wrong, 1 not
// read: 1 NAS, 0 tapes, 1 only here, 0 nowhere", or "" if it knows nothing. at is when the check
// began that has read it.
func (r *rig) left(number string) (text string, at time.Time) {
	r.t.Helper()
	p, err := r.library.Recovery(r.t.Context(), number)
	r.must(err)
	if p.Damage == nil {
		return "", at
	}
	l := p.Damage
	if all := l.Readable.Files + l.Unreadable.Files + l.NotRead.Files; all != p.Files.Files {
		r.t.Errorf("the plan has %d files, and %d in its parts", p.Files.Files, all)
	}
	return fmt.Sprintf("%d read, %d wrong, %d not read: %d NAS, %d tapes, %d only here, %d nowhere", l.Readable.Files, l.Unreadable.Files, l.NotRead.Files,
		l.OnNAS.Files, l.OnTapes.Files, l.OnlyHere.Files, l.Nowhere.Files), l.At
}

func (r *rig) wantLeft(number, want string) {
	r.t.Helper()
	if got, _ := r.left(number); got != want {
		r.t.Errorf("of %s is left %q, want %q", number, got, want)
	}
}

// zips is what the service for previews was told: "1:2" for a zip file with two that was right,
// and "1:no" for one that was not. A 0 is for all.
type zips struct {
	told []string
	fail error
}

func (z *zips) OnTape(_ context.Context, collection, volume string, zip int64, previews []catalog.SHA256) error {
	z.told = append(z.told, fmt.Sprintf("%s %d:%d", collection, zip, len(previews)))
	return z.fail
}

func (z *zips) Damaged(_ context.Context, volume string, zip int64) error {
	z.told = append(z.told, fmt.Sprintf("%d:no", zip))
	return z.fail
}

func (r *rig) tapeOf(number string) library.Tape {
	r.t.Helper()
	t, err := r.library.Tape(r.t.Context(), number)
	r.must(err)
	return t
}

func (r *rig) unreadable(number string) string {
	r.t.Helper()
	var all []string
	for _, u := range catalogtest.All(r.t, 2, func(p paging.Request) (paging.Page[catalog.Unreadable], error) {
		return r.catalog.Unreadable(r.t.Context(), r.tapeOf(number).Row, false, p)
	}) {
		where := "lost"
		if u.OnNAS {
			where = "nas"
		} else if !u.Lost() {
			var on []string
			for _, l := range u.Others {
				on = append(on, fmt.Sprintf("T%d", l.Tape))
			}
			where = strings.Join(on, ",")
		}
		all = append(all, u.Path+":"+where)
	}
	return strings.Join(all, " ")
}

// untouched remembers what is on a tape. check fails the test if that has changed.
func (r *rig) untouched(tp *fake.Tape) (check func()) {
	r.t.Helper()
	print := func() string {
		all, err := tp.Files()
		r.must(err)
		return fmt.Sprintf("%+v %+v", tp.State().Volume, all)
	}
	before := print()
	return func() {
		r.t.Helper()
		if now := print(); now != before {
			r.t.Errorf("the tape has changed from\n%s\nto\n%s", before, now)
		}
	}
}
