package archiving

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/problem"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/remote"
)

// far is a drive with a spool in another computer. The job has the real protocol between them.
type far struct {
	info  tape.DriveInfo
	log   *slog.Logger
	agent *remote.Agent

	mu    sync.Mutex
	conn  *remote.Connection
	calls int
	cut   int           // the call of a connection that breaks it, counted from 1, or 0
	gone  chan struct{} // closed then
}

// breaking is a connection that ends at a moment.
type breaking struct {
	net.Conn
	f *far
}

func (c breaking) Read(p []byte) (int, error) {
	c.f.count(c.Conn)
	return c.Conn.Read(p)
}

func (c breaking) Write(p []byte) (int, error) {
	c.f.count(c.Conn)
	return c.Conn.Write(p)
}

func (f *far) count(conn net.Conn) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.calls++; f.calls == f.cut {
		conn.Close()
		close(f.gone)
	}
}

// connect ends the connection, if there is one, and makes the next one.
func (f *far) connect(t *testing.T) {
	t.Helper()
	f.mu.Lock()
	before := f.conn
	f.conn = nil
	f.mu.Unlock()
	if before != nil {
		before.Close()
	}
	agent, server := net.Pipe()
	go func() { _ = f.agent.Serve(agent) }()
	conn, err := remote.Connect(t.Context(), breaking{server, f}, f.log)
	if err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.conn = conn
}

// drive returns what the agent offers now. While the tape still gets what a connection has left, that
// is nothing.
func (f *far) drive() (tape.Drive, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.conn != nil {
		for _, offer := range f.conn.Offers() {
			if offer.Drive != nil {
				return offer.Drive, nil
			}
		}
	}
	return nil, tape.ErrDriveGone
}

func (f *far) do(call func(tape.Drive) error) error {
	d, err := f.drive()
	if err != nil {
		return err
	}
	return call(d)
}

func (f *far) Info() tape.DriveInfo { return f.info }

func (f *far) Status(ctx context.Context) (s tape.Status, err error) {
	err = f.do(func(d tape.Drive) error { s, err = d.Status(ctx); return err })
	return s, err
}

func (f *far) Mount(ctx context.Context, mode tape.MountMode) (v tape.Volume, err error) {
	err = f.do(func(d tape.Drive) error { v, err = d.Mount(ctx, mode); return err })
	return v, err
}

func (f *far) Load(ctx context.Context) error {
	return f.do(func(d tape.Drive) error { return d.Load(ctx) })
}

func (f *far) Eject() error { return f.do(tape.Drive.Eject) }

func (f *far) Format(ctx context.Context, o tape.FormatOptions) error {
	return f.do(func(d tape.Drive) error { return d.Format(ctx, o) })
}

func (f *far) Erase(ctx context.Context, cartridge string) error {
	return f.do(func(d tape.Drive) error { return d.Erase(ctx, cartridge) })
}

// A job writes to a drive with a spool in another computer. The connection breaks anywhere, or the
// server dies, and the tape goes on without it up to the last mark. The job goes on with the next
// connection, writes nothing twice and loses nothing.
func TestConnectionBreaks(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"never", "connection breaks", "server killed"} {
		parts := cases([]int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18}, 7, 8, 9, 10, 11, 12)
		if how == "never" {
			parts = []int{0}
		}
		for _, part := range parts {
			t.Run(fmt.Sprint(how, " ", part), func(t *testing.T) {
				t.Parallel()
				withSpool(t, 1000, 5_000_000, func(t *testing.T, r *rig) { r.breakConnection(how, part) })
			})
		}
	}
}

// breakConnection does it after so many twentieths of what is sent in all.
func (r *rig) breakConnection(how string, part int) {
	t := r.t
	const files, calls = 12, 780 // more or less
	log := slog.New(slog.NewTextHandler(&r.log, nil))
	f := &far{info: r.drive.Info(), log: log, gone: make(chan struct{}), cut: part * calls / 20}
	f.agent = remote.NewAgent(remote.AgentOptions{
		Computer: remote.Computer{Name: "pc", Version: "1", Start: "one"}, Log: log,
		Drives: func(context.Context) ([]tape.Drive, error) { return []tape.Drive{r.spool}, nil },
	})
	defer func() {
		r.stop()
		f.conn.Close()
		f.agent.Shutdown(context.Background())
	}()
	g, reads := r.files(files), r.countReads()
	r.insert(r.blank())
	f.connect(t)
	r.stop()
	r.far = f
	r.start(r.store)
	id := r.queue(g)
	if how != "never" {
		select {
		case <-f.gone:
		case <-time.After(time.Hour):
			t.Fatalf("there were only %d calls: %s", f.calls, summary(r.get(id)))
		}
		if how == "server killed" {
			found := storetest.AfterCrash(t, r.store)
			r.stop()
			r.look(found)
			r.compare(g)
			f.connect(t)
			r.start(found)
		} else {
			r.wait(20 * time.Second)
			r.compare(g)
			f.connect(t)
		}
	}
	asked := false
	j := r.follow(id, func(j *job.Job) bool {
		if j.State == job.Stopped && !asked && j.Problem != nil && r.problem(id).Kind == problem.PowerCut {
			asked = true
			r.answer(id, problem.Continue)
			return false
		}
		return j.State.Finished() || j.State == job.Stopped
	})
	if j.State != job.Done {
		t.Fatalf("the job is %s\n%s\n%s", summary(j), r.lines(id), r.log.String())
	}
	if on := r.wantAll(g)["T001"]; on.claimed != files || len(on.unknown) > 0 {
		t.Errorf("the tape has %+v\n%s", on, r.lines(id))
	}
	for name, n := range reads() {
		if how == "never" && n > 1 {
			t.Errorf("%s was read %d times", name, n)
		}
	}
}
