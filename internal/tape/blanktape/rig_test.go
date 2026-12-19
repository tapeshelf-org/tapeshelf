package blanktape_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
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
	"github.com/mikolajmikolajczyk/tapeshelf/internal/problem"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/settings"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/blanktape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

const serial = "HU1"

// guard is the drive of the server. Nothing that a test does can make it forget a tape: at
// the last moment before something is destroyed, it looks at the tape itself, whatever the
// server believes.
type guard struct {
	*fake.Drive
	t     *testing.T
	shelf *fake.Shelf

	mu sync.Mutex
	// allowed has the tapes, by their names on the shelf, for which somebody has typed the
	// word. Any other erase fails the test.
	allowed map[string]bool
	formats []string // the tapes, in the order
	erased  []string // also those for which the drive has refused it or was interrupted

	// The hooks are called before the operation, without the mutex.
	onStatus func()
	onErase  func() error
	afterGet func(inStep bool)
	inStep   bool
	// answer changes what the drive says.
	answer func(*tape.Status)
	mount  error // the answer of Mount
}

// inside returns the tape that is really in the drive, or nil.
func (g *guard) inside() *fake.Tape {
	for _, tp := range g.shelf.Tapes() {
		if s := tp.State(); s.Drive == serial && !s.Ejected {
			return tp
		}
	}
	return nil
}

func (g *guard) Status(ctx context.Context) (tape.Status, error) {
	g.mu.Lock()
	hook, answer := g.onStatus, g.answer
	g.mu.Unlock()
	if hook != nil {
		hook()
	}
	status, err := g.Drive.Status(ctx)
	if answer != nil && err == nil {
		answer(&status)
	}
	return status, err
}

func (g *guard) Mount(ctx context.Context, mode tape.MountMode) (tape.Volume, error) {
	if mode != tape.ReadOnly {
		g.t.Error("a tape of somebody else is mounted for writing")
	}
	g.mu.Lock()
	err := g.mount
	g.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return g.Drive.Mount(ctx, mode)
}

func (g *guard) Format(ctx context.Context, opts tape.FormatOptions) error {
	if in := g.inside(); in != nil {
		if s := in.State(); s.Content != tape.ContentBlank {
			g.t.Errorf("the job formats the tape %s with the content %q", in.ID(), s.Content)
		}
		g.mu.Lock()
		g.formats = append(g.formats, in.ID())
		g.mu.Unlock()
	}
	return g.Drive.Format(ctx, opts)
}

func (g *guard) Erase(ctx context.Context, cartridge string) error {
	g.mu.Lock()
	hook := g.onErase
	g.mu.Unlock()
	if hook != nil {
		if err := hook(); err != nil {
			return err
		}
	}
	// With another number, the drive refuses it.
	status, err := g.Drive.Status(ctx)
	if in := g.inside(); err == nil && in != nil && status.Tape != nil && status.Tape.Cartridge == cartridge {
		g.mu.Lock()
		if !g.allowed[in.ID()] {
			g.t.Errorf("the job erases the tape %s, which nobody has allowed", in.ID())
		}
		g.erased = append(g.erased, in.ID())
		g.mu.Unlock()
	}
	return g.Drive.Erase(ctx, cartridge)
}

// set changes the guard while the server runs.
func (g *guard) set(f func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	f()
}

// uses is the kind of the jobs: each formats one blank tape, like those that archive.
type uses struct {
	*jobtest.Kind
	finder *blanktape.Finder
	drive  *guard
}

const becomes = "T900"

func (k *uses) Step(ctx context.Context, run *job.Run) (job.Outcome, error) {
	k.drive.set(func() { k.drive.inStep = true })
	defer k.drive.set(func() { k.drive.inStep = false })
	in, out, err := k.finder.Find(ctx, run, becomes)
	if in == nil || err != nil {
		return out, err
	}
	if err := run.Drive().Format(ctx, tape.FormatOptions{Name: "Ours", Barcode: "T00900L5"}); err != nil {
		return job.Outcome{}, err
	}
	return job.End(), nil
}

func (k *uses) Look(ctx context.Context, r job.Record, drive tape.DriveInfo, status tape.Status) (job.Sight, error) {
	return k.finder.Look(ctx, *r.Wait, drive, status)
}

// rig is the hardware, and a server with one drive.
type rig struct {
	t     *testing.T
	dir   string
	shelf *fake.Shelf
	drive *guard
	other *fake.Drive // of another computer
	store *store.Store
	*server
}

// server is one process. A test can stop it and start another one.
type server struct {
	engine   *job.Engine
	registry *drives.Registry
	library  *library.Library
	finder   *blanktape.Finder
	events   *events.Subscription
	stop     func()
}

func with(t *testing.T, f func(t *testing.T, r *rig)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		r := &rig{t: t, dir: t.TempDir(), store: storetest.New(t)}
		var err error
		r.shelf, err = fake.Open(r.dir)
		r.must(err)
		drive, err := r.shelf.AddDrive(fake.DriveOptions{Serial: serial, Generation: 5, Speed: 10})
		r.must(err)
		r.other, err = r.shelf.AddDrive(fake.DriveOptions{Serial: "OTHER", Generation: 5, Speed: fake.Instant})
		r.must(err)
		r.drive = &guard{Drive: drive, t: t, shelf: r.shelf, allowed: map[string]bool{}}
		_, err = catalog.New(r.store).AddCollection(t.Context(), catalog.Collection{Slug: "ps5", LabelName: "PS5", Name: "PS5", Kind: "archive", Copies: 2, CreatedAt: catalogtest.Now})
		r.must(err)
		r.start()
		defer func() { r.stop() }()
		f(t, r)
	})
}

func must[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

func (r *rig) must(err error) {
	r.t.Helper()
	if err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) start() {
	r.t.Helper()
	log, bus := slog.New(slog.DiscardHandler), events.New()
	registry, err := drives.Open(r.t.Context(), log, r.store, bus, func(context.Context) ([]tape.Drive, error) { return []tape.Drive{r.drive}, nil })
	r.must(err)
	ctx, cancel := context.WithCancel(r.t.Context())
	done := make(chan struct{})
	cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + r.t.TempDir()})
	r.must(err)
	current, err := settings.Open(ctx, cfg, r.store)
	r.must(err)
	l := library.New(r.store, bus, current)
	registry.Recognize(l.Numbers)
	go func() { defer close(done); registry.Run(ctx) }()
	finder := blanktape.New(r.store, l, &asksRegistry{registry, r})
	engine := job.New(job.Config{Log: log, Store: r.store, Bus: bus, Drives: registry, Explain: explain})
	engine.Register("uses", &uses{&jobtest.Kind{Steps: []string{job.StepFormat}}, finder, r.drive})
	engine.Register("next", &jobtest.Kind{})
	r.must(engine.Start(ctx))
	changes := bus.Subscribe()
	r.server = &server{engine: engine, registry: registry, library: l, finder: finder, events: changes, stop: func() { engine.Stop(); cancel(); <-done; changes.Close() }}
	r.wait(6 * time.Second)
}

// asksRegistry is the registry, with afterGet after every answer to the finder. inStep says
// whether the job has asked while it had the drive.
type asksRegistry struct {
	*drives.Registry
	r *rig
}

func (a *asksRegistry) Get(serial string) (drives.Drive, error) {
	d, err := a.Registry.Get(serial)
	a.r.drive.mu.Lock()
	hook, inStep := a.r.drive.afterGet, a.r.drive.inStep
	a.r.drive.mu.Unlock()
	if hook != nil {
		hook(inStep)
	}
	return d, err
}

func explain(err error) *fault.Error {
	if f, ok := errors.AsType[*fault.Error](err); ok {
		return f
	}
	return &fault.Error{Code: fault.Internal, Message: "internal: " + err.Error(), Cause: err}
}

// wait lets time pass, and the server do what is due.
func (r *rig) wait(d time.Duration) {
	time.Sleep(d)
	jobtest.Settle()
}

// settled is longer than anything that a job does here.
const settled = 40 * time.Second

func (r *rig) add(opts fake.TapeOptions) *fake.Tape {
	r.t.Helper()
	if opts.Generation == 0 {
		opts.Generation = 5
	}
	tp, err := r.shelf.AddTape(opts)
	r.must(err)
	return tp
}

// foreign is a volume of somebody else with files.
func (r *rig) foreign(id string, files ...string) *fake.Tape {
	r.t.Helper()
	tp := r.add(fake.TapeOptions{ID: id, Content: tape.ContentVolume})
	r.fill(tp, files...)
	return tp
}

// fill writes files on the other computer.
func (r *rig) fill(tp *fake.Tape, files ...string) {
	r.t.Helper()
	ctx := r.t.Context()
	r.must(errors.Join(r.other.Insert(tp), r.other.Load(ctx)))
	v, err := r.other.Mount(ctx, tape.ReadWrite)
	r.must(err)
	for _, name := range files {
		w, err := v.Create(ctx, name, time.Time{})
		r.must(err)
		_, err = w.Write([]byte("the only copy"))
		r.must(errors.Join(err, w.Close()))
	}
	r.must(errors.Join(v.Unmount(), r.other.Eject(), r.other.TakeOut()))
}

// ours is a tape of the library, with the next number.
func (r *rig) ours(id string) (*fake.Tape, library.Tape) {
	r.t.Helper()
	ctx := r.t.Context()
	tp := r.add(fake.TapeOptions{ID: id})
	r.must(errors.Join(r.other.Insert(tp), r.other.Load(ctx), r.other.Format(ctx, tape.FormatOptions{Name: "PS5 Vol. 1", Barcode: "T00001L5"})))
	status, err := r.other.Status(ctx)
	r.must(err)
	r.must(errors.Join(r.other.Eject(), r.other.TakeOut()))
	var made library.Tape
	r.must(r.library.Change(ctx, func(t *library.Tx) error {
		const job = 77
		if _, err := t.Reserve(job, library.Target{Collection: "ps5", Volume: 0, Copy: 1}); err != nil {
			return err
		}
		if _, err := t.Begin(job, *status.Tape); err != nil {
			return err
		}
		made, err = t.Formatted(job, status.Tape.Volume, tape.Usage{Capacity: 1000, Free: 900})
		return err
	}))
	r.fill(tp, "game.pkg")
	return tp, made
}

// insert puts a tape into the empty drive, or in place of an ejected one.
func (r *rig) insert(tp *fake.Tape) {
	r.t.Helper()
	r.must(r.drive.Insert(tp))
	r.wait(settled)
}

// exchange is what a person can do faster than the server looks at the drive.
func (r *rig) exchange(tp *fake.Tape) {
	r.t.Helper()
	if r.drive.inside() != nil {
		r.must(r.drive.PullOut())
	}
	r.must(r.drive.Insert(tp))
}

func (r *rig) queue(kind string) int64 {
	r.t.Helper()
	j, err := r.engine.Queue(r.t.Context(), job.Spec{Kind: kind, Params: json.RawMessage("{}")})
	r.must(err)
	r.wait(time.Second)
	return j.ID
}

func (r *rig) get(id int64) *job.Job {
	r.t.Helper()
	j, err := r.engine.Get(r.t.Context(), id)
	r.must(err)
	return j
}

// want compares the state of a job, such as "waiting decision".
func (r *rig) want(id int64, want string) *job.Job {
	r.t.Helper()
	j := r.get(id)
	got := string(j.State)
	if j.Wait != nil {
		got += " " + string(j.Wait.Reason)
	}
	if got != want {
		r.t.Fatalf("the job is %s, want %s: %s\n%s", got, want, j.Steps[0].Detail, r.log(id))
	}
	if open := j.Problem != nil; open != strings.HasSuffix(got, "decision") {
		r.t.Errorf("the job is %s with the problem %v", got, j.Problem)
	}
	return j
}

func (r *rig) log(id int64) string {
	r.t.Helper()
	lines, err := r.engine.Log(r.t.Context(), id)
	r.must(err)
	var text []string
	for _, l := range lines {
		text = append(text, l.Text)
	}
	return strings.Join(text, "\n")
}

// question returns what the job asks, and the number of the problem.
func (r *rig) question(id int64) (blanktape.Question, int64) {
	r.t.Helper()
	j := r.want(id, "waiting decision")
	p := r.problem(*j.Problem)
	if p.Kind != blanktape.Erase || p.Job != id || p.Drive != serial || p.ResolvedAt != nil || j.Wait.Problem != p.ID {
		r.t.Errorf("the problem is %+v for the wait %+v", p, j.Wait)
	}
	var q blanktape.Question
	r.must(p.Facts(&q))
	return q, p.ID
}

func (r *rig) problem(id int64) *problem.Problem {
	r.t.Helper()
	p, err := problem.Get(r.t.Context(), r.store.Read(), id)
	r.must(err)
	return p
}

// answer is what the user types about a problem.
func (r *rig) answer(id int64, word string) error {
	_, err := r.finder.Answer(r.t.Context(), r.engine, id, word)
	return err
}

// allow types the word for a tape, so it may be erased.
func (r *rig) allow(tp *fake.Tape, id int64) {
	r.t.Helper()
	r.drive.set(func() { r.drive.allowed[tp.ID()] = true })
	r.must(r.answer(id, blanktape.Word))
}

func (r *rig) wantRefused(err error, code fault.Code) {
	r.t.Helper()
	if f, ok := errors.AsType[*fault.Error](err); !ok || f.Code != code {
		r.t.Errorf("the answer is %v, want a refusal with %s", err, code)
	}
}

// print returns a checksum of everything that is on a tape and in its chip.
func (r *rig) print(tp *fake.Tape) string {
	r.t.Helper()
	sum := sha256.New()
	r.must(filepath.WalkDir(filepath.Join(r.dir, "tapes", tp.ID()), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		content, err := os.ReadFile(path)
		fmt.Fprintf(sum, "%s %d %s", path, len(content), content)
		return err
	}))
	return fmt.Sprintf("%x", sum.Sum(nil))
}

// unchanged returns a check that nothing was written to the tapes since now.
func (r *rig) unchanged(tapes ...*fake.Tape) (check func()) {
	before := map[*fake.Tape]string{}
	for _, tp := range tapes {
		before[tp] = r.print(tp)
	}
	return func() {
		r.t.Helper()
		for tp, was := range before {
			if r.print(tp) != was {
				r.t.Errorf("something was written to the tape %s", tp.ID())
			}
		}
	}
}

func (r *rig) wantEjected(tp *fake.Tape, ejected bool) {
	r.t.Helper()
	if s := tp.State(); s.Drive != serial || s.Ejected != ejected {
		r.t.Errorf("the tape %s is in the drive %q, ejected: %t, want ejected: %t", tp.ID(), s.Drive, s.Ejected, ejected)
	}
}

// used checks which tape the job has formatted.
func (r *rig) used(tp *fake.Tape) {
	r.t.Helper()
	if s := tp.State(); len(r.drive.formats) == 0 || r.drive.formats[len(r.drive.formats)-1] != tp.ID() || s.Volume.Name != "Ours" {
		r.t.Errorf("the job has formatted %v, want %s, which is %+v", r.drive.formats, tp.ID(), s)
	}
}
