package selftest

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job/jobtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

const serial = "HU1"

// guard is the drive that the job gets. In every test, it checks the promises of
// the package comment at the last moment before something destroys data.
type guard struct {
	*fake.Drive
	t     *testing.T
	shelf *fake.Shelf

	mu sync.Mutex
	// made has the cartridge of every volume that the job has formatted, by UUID.
	made    map[string]string
	formats int
	erases  int
	// answer changes what the drive says, if it is set.
	answer func(*tape.Status)
	// begun has the operations since the last call of reach. reached is closed when
	// there are wanted ones.
	begun   []string
	wanted  int
	reached chan struct{}
	// broken means that the volume needs a repair, which the simulated drive never
	// says after an interrupted ReadOnly mount. The contract allows it.
	broken bool
}

// begin notes an operation, which is everything that takes the drive time.
func (g *guard) begin(operation string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.begun = append(g.begun, operation)
	if len(g.begun) == g.wanted {
		close(g.reached)
	}
}

// reach forgets the operations so far. The result is closed when the nth one from
// now on begins.
func (g *guard) reach(n int) <-chan struct{} {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.begun, g.wanted, g.reached = nil, n, make(chan struct{})
	return g.reached
}

// operations returns those since the last call of reach.
func (g *guard) operations() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return strings.Join(g.begun, " ")
}

// watched is a mounted volume that tells the guard what it does.
type watched struct {
	tape.Volume
	g *guard
	// unmounted means that another Unmount does nothing. The registry of the drives
	// calls it once more when the job is over.
	unmounted bool
}

func (v *watched) Create(ctx context.Context, path string, modTime time.Time) (tape.FileWriter, error) {
	v.g.begin("write")
	return v.Volume.Create(ctx, path, modTime)
}

func (v *watched) Open(ctx context.Context, path string, offset, length int64) (io.ReadCloser, error) {
	v.g.begin("read")
	return v.Volume.Open(ctx, path, offset, length)
}

func (v *watched) Sync() error {
	v.g.begin("sync")
	return v.Volume.Sync()
}

func (v *watched) Unmount() error {
	if !v.unmounted {
		v.g.begin("unmount")
		v.unmounted = true
	}
	return v.Volume.Unmount()
}

func (g *guard) Load(ctx context.Context) error {
	g.begin("load")
	return g.Drive.Load(ctx)
}

func (g *guard) Mount(ctx context.Context, mode tape.MountMode) (tape.Volume, error) {
	g.begin("mount")
	g.mu.Lock()
	broken := g.broken
	g.broken = broken && mode == tape.ReadOnly
	g.mu.Unlock()
	if broken && mode == tape.ReadOnly {
		return nil, tape.ErrNeedsRepair
	}
	v, err := g.Drive.Mount(ctx, mode)
	if err != nil {
		return nil, err
	}
	return &watched{Volume: v, g: g}, nil
}

func (g *guard) Status(ctx context.Context) (tape.Status, error) {
	status, err := g.Drive.Status(ctx)
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.answer != nil && err == nil {
		g.answer(&status)
	}
	return status, err
}

// setAnswer changes what the drive says from now on.
func (g *guard) setAnswer(f func(*tape.Status)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.answer = f
}

// inside is the tape in the drive, or nil.
func (g *guard) inside() *tape.Tape {
	status, err := g.Drive.Status(context.Background())
	if err != nil {
		return nil
	}
	return status.Tape
}

func (g *guard) Format(ctx context.Context, opts tape.FormatOptions) error {
	g.begin("format")
	if in := g.inside(); in != nil && in.Content != tape.ContentBlank {
		g.t.Errorf("the job formats a tape with the content %q", in.Content)
	}
	err := g.Drive.Format(ctx, opts)
	if in := g.inside(); err == nil && in != nil {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.made[in.Volume.UUID] = in.Cartridge
		g.formats++
	}
	return err
}

func (g *guard) Erase(ctx context.Context, cartridge string) error {
	g.begin("erase")
	if in := g.inside(); in != nil {
		g.mu.Lock()
		made := g.made[in.Volume.UUID]
		g.erases++
		g.mu.Unlock()
		if made != cartridge || in.Cartridge != cartridge {
			g.t.Errorf("the job erases a tape that it has not formatted: %+v", in)
		}
		for _, tp := range g.shelf.Tapes() {
			if tp.State().Drive != serial {
				continue
			}
			entries, err := os.ReadDir(tp.FilesDir())
			if err != nil {
				g.t.Error(err)
			}
			for _, e := range entries {
				if e.Name() != fileName {
					g.t.Errorf("the job erases a tape with the file %s", e.Name())
				}
			}
		}
	}
	return g.Drive.Erase(ctx, cartridge)
}

// rig is the hardware and a server with one drive.
type rig struct {
	t     *testing.T
	dir   string
	shelf *fake.Shelf
	drive *guard
	*server
}

// server is one process. A test can stop it and start another one.
type server struct {
	engine   *job.Engine
	bus      *events.Bus
	registry *drives.Registry
	store    *store.Store
	stop     func()
}

// with runs f in a bubble with a drive that is speed times as fast as a real one.
// The server looks at the drive every two seconds, so a faster drive means less to
// do for a test that does not measure time.
func with(t *testing.T, generation tape.Generation, speed float64, f func(*testing.T, *rig)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		r := &rig{t: t, dir: t.TempDir()}
		var err error
		r.shelf, err = fake.Open(r.dir)
		r.must(err)
		drive, err := r.shelf.AddDrive(fake.DriveOptions{Serial: serial, Generation: generation, Speed: speed})
		r.must(err)
		r.drive = &guard{Drive: drive, t: t, shelf: r.shelf, made: map[string]string{}}
		r.start(storetest.New(t))
		defer func() { r.stop() }()
		f(t, r)
	})
}

func (r *rig) must(err error) {
	r.t.Helper()
	if err != nil {
		r.t.Fatal(err)
	}
}

// start starts a server on st and waits until it knows the drive.
func (r *rig) start(st *store.Store) {
	r.t.Helper()
	if r.server != nil && r.store != st { // after a crash
		r.must(r.store.Close())
	}
	log, bus := slog.New(slog.DiscardHandler), events.New()
	registry, err := drives.Open(r.t.Context(), log, st, bus, func(context.Context) ([]tape.Drive, error) { return []tape.Drive{r.drive}, nil })
	r.must(err)
	ctx, cancel := context.WithCancel(r.t.Context())
	done := make(chan struct{})
	go func() { defer close(done); registry.Run(ctx) }()
	engine := job.New(job.Config{Log: log, Store: st, Bus: bus, Drives: registry, Explain: explain})
	engine.Register(Name, New(registry))
	r.must(engine.Start(ctx))
	r.server = &server{engine: engine, bus: bus, registry: registry, store: st, stop: func() { engine.Stop(); cancel(); <-done }}
	r.wait(5 * time.Second)
}

// wait lets time pass on the fake clock, and the server do what is due.
func (r *rig) wait(d time.Duration) {
	time.Sleep(d)
	jobtest.Settle()
}

// explain stands for app.Explain, which this package cannot import.
func explain(err error) *fault.Error {
	if f, ok := errors.AsType[*fault.Error](err); ok {
		return f
	}
	return &fault.Error{Code: fault.Internal, Message: "internal: " + err.Error(), Cause: err}
}

// add puts a new tape on the shelf.
func (r *rig) add(opts fake.TapeOptions) *fake.Tape {
	r.t.Helper()
	tp, err := r.shelf.AddTape(opts)
	r.must(err)
	return tp
}

func (r *rig) blank(id string) *fake.Tape {
	r.t.Helper()
	return r.add(fake.TapeOptions{ID: id, Generation: r.drive.Info().Generation})
}

// insert puts a tape into the drive, in place of one that was ejected.
func (r *rig) insert(tp *fake.Tape) {
	r.t.Helper()
	r.must(r.drive.Insert(tp))
}

// swap does what a person can do while no job runs on the drive.
func (r *rig) swap(tp *fake.Tape) {
	r.t.Helper()
	r.must(r.registry.Eject(r.t.Context(), serial))
	r.insert(tp)
}

// queue adds a test of the drive.
func (r *rig) queue() int64 {
	r.t.Helper()
	j, err := r.engine.Queue(r.t.Context(), Spec(serial))
	r.must(err)
	return j.ID
}

func (r *rig) get(id int64) *job.Job {
	r.t.Helper()
	j, err := r.engine.Get(r.t.Context(), id)
	r.must(err)
	return j
}

// follow calls done with the job now and after every change of its state or step,
// until done returns true or 40 minutes are over. It returns the last job. It waits
// for events and does not ask every second, because each query takes about a
// millisecond under the race detector.
func (r *rig) follow(id int64, done func(*job.Job) bool) *job.Job {
	r.t.Helper()
	changes := r.bus.Subscribe() // before the first look, so that nothing is missed
	defer changes.Close()
	limit := time.After(40 * time.Minute)
	for {
		jobtest.Settle()
		if j := r.get(id); done(j) {
			return j
		}
		for changed := false; !changed; {
			select {
			case m, ok := <-changes.C:
				if !ok {
					r.t.Fatal("events were lost")
				}
				changed = m.Event == events.JobUpdated{Job: id}
			case <-limit:
				return r.get(id)
			}
		}
	}
}

// until waits for a state, or for the step that is called by that name to run.
func (r *rig) until(id int64, what string) *job.Job {
	r.t.Helper()
	there := func(j *job.Job) bool {
		return string(j.State) == what || j.State == job.Running && current(j).Name == what
	}
	j := r.follow(id, func(j *job.Job) bool { return there(j) || j.State.Finished() })
	if !there(j) {
		r.t.Fatalf("the job does not reach %q: %s\n%s", what, summary(j), r.lines(id))
	}
	return j
}

// current is the first step that is not done, or the last one.
func current(j *job.Job) job.Step {
	for _, s := range j.Steps {
		if s.State != job.StepDone {
			return s
		}
	}
	return j.Steps[len(j.Steps)-1]
}

// summary is the state of a job with those of its steps.
func summary(j *job.Job) string {
	text := string(j.State)
	for _, s := range j.Steps {
		text += fmt.Sprintf(" %s:%s", s.Name, s.State)
	}
	if detail := current(j).Detail; detail != "" {
		text += ": " + detail
	}
	return text
}

func (r *rig) want(id int64, want string) *job.Job {
	r.t.Helper()
	jobtest.Settle()
	j := r.get(id)
	if got := summary(j); got != want {
		r.t.Errorf("the job is\n%s\nwant\n%s", got, want)
	}
	return j
}

const passed = "done format:done write:done verify:done finalize:done"

// lines is the log of a job.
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

// wantContent checks the tape itself, not what the drive says about it.
func (r *rig) wantContent(tp *fake.Tape, want tape.Content) {
	r.t.Helper()
	if got := tp.State().Content; got != want {
		r.t.Errorf("the tape %s has the content %q, want %q", tp.ID(), got, want)
	}
}

// print returns a checksum of everything that is on a tape and in its chip.
func (r *rig) print(tp *fake.Tape) string {
	r.t.Helper()
	sum := sha256.New()
	dir := filepath.Join(r.dir, "tapes", tp.ID())
	r.must(filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		content, err := os.ReadFile(path)
		fmt.Fprintf(sum, "%s %d %s", path, len(content), content)
		return err
	}))
	return fmt.Sprintf("%x", sum.Sum(nil))
}

// useElsewhere takes a tape by force and lets another program write a file to it
// on another drive, as a volume of its own or, if add is set, into the volume that
// is there. It returns what the tape looks like then. The tape is on the shelf
// afterwards.
func (r *rig) useElsewhere(tp *fake.Tape, add bool) string {
	r.t.Helper()
	if tp.State().Drive != "" {
		r.must(r.drive.PullOut())
	}
	ctx := r.t.Context()
	other, err := r.shelf.AddDrive(fake.DriveOptions{Serial: fmt.Sprint("OTHER-", time.Now().UnixNano()), Generation: r.drive.Info().Generation, Speed: fake.Instant})
	r.must(err)
	r.must(errors.Join(other.Insert(tp), other.Load(ctx)))
	if !add {
		status, err := other.Status(ctx)
		r.must(err)
		r.must(errors.Join(other.Erase(ctx, status.Tape.Cartridge), other.Format(ctx, tape.FormatOptions{Name: "HOLIDAYS", Barcode: "HOLI00L5"})))
	}
	v, err := other.Mount(ctx, tape.ReadWrite)
	r.must(err)
	w, err := v.Create(ctx, "holidays.jpg", time.Time{})
	r.must(err)
	_, err = w.Write([]byte("the only copy"))
	r.must(errors.Join(err, w.Close(), v.Unmount(), other.Eject(), other.TakeOut()))
	return r.print(tp)
}
