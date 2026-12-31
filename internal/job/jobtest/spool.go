package jobtest

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/spool"
)

// Everywhere is the size of a spool for all tests that do not choose one, or 0. It is for somebody
// who changes how a job uses a spool, and wants to see what else that does:
//
//	TAPESHELF_TEST_SPOOL=300000 go test ./internal/collection/...
//
// Some tests fail that way, because they compare the order of the calls or look at the pipeline.
var Everywhere, _ = strconv.ParseInt(os.Getenv("TAPESHELF_TEST_SPOOL"), 10, 64)

// SpooledDrive puts a spool between a job and a drive, as the drive agent does. Give it to Watch.
type SpooledDrive struct {
	tape.Drive
	// Moments counts what happens, if it is set before Restart.
	Moments *Moments
	// Speed is what the spool takes for the fastest speed of the tape, if it is not 0 before Restart.
	// Set it if it matters when the tape begins. Otherwise that is one of a real drive, so the tape
	// seems to be much faster than any source, and begins when the caller waits for it or when the
	// spool knows that it has everything.
	Speed int64
	// Late lets the marks of the job come while the spool ends a run, if it is set before Restart: the
	// job needs a second for each mark, and the tape needs two to say how much room it has, which the
	// spool asks after the index.
	Late bool

	t    testing.TB
	size int64
	log  *slog.Logger

	mu   sync.Mutex
	dir  string
	with tape.Drive
	last *Spooled
}

// WithSpool returns a drive whose volumes have a spool for size bytes.
func WithSpool(t testing.TB, d tape.Drive, size int64, log *slog.Logger) *SpooledDrive {
	s := &SpooledDrive{Drive: d, t: t, size: size, log: log}
	s.Restart()
	return s
}

// Replace puts an empty spool of the same size around another drive, as on another computer.
func (s *SpooledDrive) Replace(d tape.Drive) *SpooledDrive { return WithSpool(s.t, d, s.size, s.log) }

// Restart is the next process of the agent. It finds what the last one had in its folder at this
// moment.
func (s *SpooledDrive) Restart() {
	s.t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	dir := s.t.TempDir()
	if s.dir != "" {
		if err := os.CopyFS(dir, os.DirFS(s.dir)); err != nil {
			s.t.Error(err)
		}
	}
	s.dir, s.last = dir, nil
	o := spool.Options{Dir: dir, Size: s.size, Least: 1000, Reserve: 1, Memory: 25_600, Fastest: 140e6, Slowest: 47e6, DriveMemory: 256e6, Log: s.log}
	if s.Speed > 0 {
		o.Fastest, o.Slowest, o.DriveMemory = s.Speed, s.Speed/3, 1000
	}
	s.with = spool.New(momentary{s.Drive, s.Moments, s.Late}, o)
}

// Mount implements tape.Drive.
func (s *SpooledDrive) Mount(ctx context.Context, mode tape.MountMode) (tape.Volume, error) {
	s.mu.Lock()
	drive := s.with
	s.mu.Unlock()
	v, err := drive.Mount(ctx, mode)
	if sv, ok := tape.As[tape.Spooled](v); ok && err == nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.last = &Spooled{Spooled: sv, moments: s.Moments, late: s.Late}
		s.last.line, s.last.cut = context.WithCancel(context.Background())
		return s.last, nil
	}
	return v, err
}

// Volume returns the last one that was mounted for writing since Restart, or nil.
func (s *SpooledDrive) Volume() *Spooled {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.last
}

// Free waits for the tape that a server has left, as the agent does before the next one gets the
// drive.
func (s *SpooledDrive) Free() {
	if v := s.Volume(); v != nil && v.isLeft() {
		<-v.Done()
	}
}

// Spooled is the volume as the job sees it.
type Spooled struct {
	tape.Spooled
	moments *Moments
	late    bool
	// line ends with the connection to the agent.
	line context.Context
	cut  context.CancelFunc

	mu   sync.Mutex
	left bool
}

func (v *Spooled) isLeft() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.left
}

// Lose is what the agent does when the server is gone. The job gets errors from now on.
func (v *Spooled) Lose(release func()) {
	v.cut()
	release()
	for errors.Is(v.Spooled.Leave(), tape.ErrBusy) {
		time.Sleep(time.Millisecond)
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.left = true
}

// call runs f, as long as there is a connection.
func (v *Spooled) call(ctx context.Context, f func(context.Context) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(v.line, cancel)()
	if v.line.Err() != nil {
		return tape.ErrDriveGone
	}
	err := f(ctx)
	if v.line.Err() != nil {
		return tape.ErrDriveGone
	}
	return err
}

func (v *Spooled) do(f func() error) error {
	return v.call(context.Background(), func(context.Context) error { return f() })
}

// Leave implements tape.Spooled, as do the methods below.
func (v *Spooled) Leave() error {
	v.mu.Lock()
	v.left = true
	v.mu.Unlock()
	return v.do(v.Spooled.Leave)
}

func (v *Spooled) Begin(ctx context.Context, key string, o tape.SpoolOptions) error {
	v.moments.Pass("begin")
	defer v.moments.Pass("begun")
	return v.call(ctx, func(ctx context.Context) error { return v.Spooled.Begin(ctx, key, o) })
}

func (v *Spooled) Mark() (m tape.Mark, err error) {
	if v.late {
		time.Sleep(time.Second)
	}
	v.moments.Pass("mark")
	defer v.moments.Pass("marked")
	err = v.do(func() error { m, err = v.Spooled.Mark(); return err })
	return m, err
}

func (v *Spooled) Create(ctx context.Context, name string, modTime time.Time) (w tape.FileWriter, err error) {
	err = v.do(func() error { w, err = v.Spooled.Create(ctx, name, modTime); return err })
	return w, err
}

func (v *Spooled) Stat(name string) (f tape.File, err error) {
	err = v.do(func() error { f, err = v.Spooled.Stat(name); return err })
	return f, err
}

func (v *Spooled) Drain(ctx context.Context) error { return v.call(ctx, v.Spooled.Drain) }
func (v *Spooled) Stop(ctx context.Context) error  { return v.call(ctx, v.Spooled.Stop) }
func (v *Spooled) Unmount() error                  { return v.do(v.Spooled.Unmount) }

// Moments counts everything that the job or the tape does from the call of Begin on, and stops both at one of these moments.
type Moments struct {
	mu   sync.Mutex
	seen []string
	at   int
	// There is closed at the moment.
	There    chan struct{}
	released chan struct{}
}

// StopAt returns moments that stop everything at the nth one, counted from 1, or never if n is 0.
// Call Release then.
func StopAt(n int) *Moments {
	return &Moments{at: n, There: make(chan struct{}), released: make(chan struct{})}
}

// Pass is a moment. Tests can add their own.
func (m *Moments) Pass(what string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	if len(m.seen) == 0 && what != "begin" {
		m.mu.Unlock()
		return
	}
	m.seen = append(m.seen, what)
	stop, over := len(m.seen) == m.at, m.at > 0 && len(m.seen) > m.at
	if stop {
		close(m.There)
	}
	m.mu.Unlock()
	if stop || over {
		<-m.released
	}
}

// Seen returns their names.
func (m *Moments) Seen() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.seen)
}

// Release lets everything go on.
func (m *Moments) Release() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.at = 0
	close(m.released)
}

// momentary notes what the tape does.
type momentary struct {
	tape.Drive
	m    *Moments
	late bool
}

func (d momentary) Mount(ctx context.Context, mode tape.MountMode) (tape.Volume, error) {
	v, err := d.Drive.Mount(ctx, mode)
	if err != nil || mode != tape.ReadWrite {
		return v, err
	}
	return &momentaryVolume{v, d.m, d.late}, nil
}

type momentaryVolume struct {
	tape.Volume
	m    *Moments
	late bool
}

func (v *momentaryVolume) Usage() (tape.Usage, error) {
	if v.late {
		time.Sleep(2 * time.Second)
	}
	return v.Volume.Usage()
}

func (v *momentaryVolume) Create(ctx context.Context, name string, modTime time.Time) (tape.FileWriter, error) {
	v.m.Pass("tape " + name)
	return v.Volume.Create(ctx, name, modTime)
}

func (v *momentaryVolume) Sync() error {
	v.m.Pass("index")
	defer v.m.Pass("indexed")
	return v.Volume.Sync()
}
