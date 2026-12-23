package remote

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"reflect"
	"sync"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// AgentOptions are for NewAgent.
type AgentOptions struct {
	// Computer is what the Agent says of itself. Run fills in Scheme.
	Computer Computer
	// Drives returns the drives that are connected now, as drives.Source says: the same pointer for
	// the same drive as long as it is attached. A drive with a spool is a spool.Drive. Nobody else may
	// use these drives.
	Drives func(context.Context) ([]tape.Drive, error)
	// Power switches the computer off when the main program asks for it and nothing speaks against
	// it. nil does not allow it.
	Power PowerSwitch
	Log   *slog.Logger
}

// Agent is the side with the drives. It lives longer than a connection, because what a connection
// has begun can go on after its end.
type Agent struct {
	o AgentOptions
	timing
	wall func() time.Time // with the time asleep

	// limit ends when nothing may go on any more, see Shutdown.
	limit context.Context
	abort context.CancelFunc

	mu       sync.Mutex
	changed  chan struct{} // closed at the next change below
	stopping bool
	session  *session // that has the connection now, or had the last one
	offered  []*offered
	uses     map[*use]bool
	asking   bool  // measure writes to the disk of a spool
	calls    int   // that run, of all sessions
	numbers  int64 // the last one that a drive, a volume or a call got
	power    power
}

// offered is a drive in the list.
type offered struct {
	tape.Drive
	number int64
	info   tape.DriveInfo
	// mounting is full while the folder of the spool is in use by Mount or Room.
	mounting chan struct{}

	// These need Agent.mu.
	measured bool // the three below are right
	spool    int64
	without  string
	disk     *DiskSpeed
}

// use is something that runs in a drive.
type use struct {
	session *session
	drive   *offered
	work    Work
	spooled tape.Spooled // of a mounted volume, or nil. It needs Agent.mu
}

// now says what runs at this moment. It needs Agent.mu.
func (u *use) now() Work {
	if u.spooled != nil {
		if state := u.spooled.Spool(); state.Writing || state.Waiting > 0 {
			return Writing
		}
	}
	return u.work
}

// NewAgent returns an Agent without a connection.
func NewAgent(o AgentOptions) *Agent {
	a := &Agent{o: o, timing: usual, wall: time.Now, changed: make(chan struct{}), uses: map[*use]bool{}}
	a.limit, a.abort = context.WithCancel(context.Background())
	if o.Power != nil {
		// A request from before this process is over: whoever wanted it wants something else by now.
		_, _ = o.Power.Release()
		if err := o.Power.Usable(); err != nil {
			o.Log.Error("tapeshelf cannot switch this computer off", "reason", err)
		} else {
			o.Log.Info("tapeshelf may switch this computer off when nothing uses its drives")
		}
	}
	return a
}

// ErrStopping is the error of Serve after Shutdown.
var ErrStopping = errors.New("the drive agent stops")

// Serve answers on a connection until that ends, and returns why. A connection from before is closed.
// What that one has left in the drives is asked to hurry: a tape gets only the file that it gets now,
// and the rest stays in the spool.
func (a *Agent) Serve(conn net.Conn) error {
	s := &session{a: a, over: make(chan struct{}), hurry: make(chan struct{}), calls: map[int64]*call{}, volumes: map[int64]*mounted{}}
	s.conn = watchedConn{conn, s.note, sync.OnceFunc(func() { close(s.over) })}
	a.mu.Lock()
	if a.stopping {
		a.mu.Unlock()
		conn.Close()
		return ErrStopping
	}
	before := a.session
	a.session = s
	for _, d := range a.offered {
		d.measured = false
	}
	a.mu.Unlock()
	if before != nil {
		before.fail(errors.New("another connection has taken its place"))
		close(before.hurry)
	}

	o := settings(a.timing)
	o.MaxReceiveBufferPerConnection = connectionWindow
	server := &http.Server{
		Handler: s.handler(), Protocols: protocols(), HTTP2: o,
		ReadHeaderTimeout: 2 * a.ping, // for the first bytes, before there are pings
		MaxHeaderBytes:    mostHeaders,
		ErrorLog:          slog.NewLogLogger(a.o.Log.Handler(), slog.LevelDebug),
	}
	_ = server.Serve(&once{s: s}) // when the connection has ended
	return s.why()
}

// once is a listener with one connection.
type once struct {
	s    *session
	gone bool
}

func (l *once) Accept() (net.Conn, error) {
	if !l.gone {
		l.gone = true
		return l.s.conn, nil
	}
	<-l.s.over
	return nil, net.ErrClosed
}

func (l *once) Close() error   { return nil }
func (l *once) Addr() net.Addr { return l.s.conn.LocalAddr() }

// Shutdown ends the connection and returns when nothing runs in any drive any more: the tapes are
// unmounted, with what they have got, and the rest waits in the spools. A Format or an Erase ends
// first. No call uses a drive any more either, so the process can end. When ctx ends, what runs is
// cancelled, so Shutdown returns soon after that, without an error.
// Only a drive that does not answer can keep it longer.
func (a *Agent) Shutdown(ctx context.Context) {
	a.mu.Lock()
	s := a.session
	first := !a.stopping
	a.stopping = true
	a.mu.Unlock()
	defer context.AfterFunc(ctx, a.abort)()
	if s != nil && first {
		s.fail(ErrStopping)
		close(s.hurry)
	}
	for {
		a.mu.Lock()
		left, changed := a.calls, a.changed
		if left == 0 && a.power.off {
			// The computer has the request long before it stops this process. If it has not taken it,
			// somebody else stops the Agent, and nobody must find it later.
			a.power.waits.Stop()
			a.power.off = false
			_, _ = a.o.Power.Release()
		}
		a.mu.Unlock()
		if left == 0 {
			a.abort()
			return
		}
		<-changed
	}
}

// enter counts a call. It is false after Shutdown.
func (a *Agent) enter() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.stopping {
		return false
	}
	a.calls++
	return true
}

func (a *Agent) exit() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.calls--; a.stopping {
		a.touch()
	}
}

// touch says that something has changed. It needs mu.
func (a *Agent) touch() {
	close(a.changed)
	a.changed = make(chan struct{})
}

func (a *Agent) number() int64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.numbers++
	return a.numbers
}

// begin notes that a call uses a drive. It fails while something of an earlier connection does, and
// when the computer is being switched off.
func (a *Agent) begin(ctx context.Context, s *session, d *offered, w Work) (*use, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.decided(ctx); err != nil {
		return nil, err
	}
	if a.stopping || a.session != s {
		return nil, tape.ErrDriveGone
	}
	if left := a.left(s, d.info.Serial); left != "" {
		return nil, fmt.Errorf("the drive still works for an earlier connection (%s): %w", left, tape.ErrBusy)
	}
	u := &use{session: s, drive: d, work: w}
	a.uses[u] = true
	return u, nil
}

// left says what still runs in a drive that a session has not begun. It needs mu.
func (a *Agent) left(s *session, serial string) Work {
	for u := range a.uses {
		if u.session != s && u.drive.info.Serial == serial {
			return u.now()
		}
	}
	return ""
}

func (a *Agent) end(u *use) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.uses, u)
	u.drive.measured = false // what waits in the spool takes room
	a.touch()
}

// drives is the call /drives.
func (s *session) drives(c *call) error {
	a := s.a
	var sent *driveList
	var asked time.Time
	for {
		a.mu.Lock()
		changed := a.changed
		a.mu.Unlock()
		if time.Since(asked) >= a.scan {
			a.look(c.ctx)
			asked = time.Now()
		}
		measured := a.measure()
		if list := a.list(s); measured && (sent == nil || !reflect.DeepEqual(*sent, list)) {
			if err := c.send(change, list); err != nil {
				return err
			}
			sent = &list
		}
		select {
		case <-c.ctx.Done():
			return c.ctx.Err()
		case <-changed:
		case <-time.After(a.scan - time.Since(asked)):
		}
	}
}

// look finds out which drives there are.
func (a *Agent) look(ctx context.Context) {
	found, err := a.o.Drives(ctx)
	if err != nil {
		if ctx.Err() == nil {
			a.o.Log.Warn("cannot find out which drives are connected", "err", err)
		}
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	var now []*offered
	serials := map[string]bool{}
	for _, d := range found {
		info := d.Info()
		if info.Serial == "" || len(info.Serial) > longestText || serials[info.Serial] || len(now) == mostDrives {
			a.o.Log.Debug("a drive is left out, because its serial number is missing or is there twice", "serial", info.Serial, "device", info.Device)
			continue
		}
		serials[info.Serial] = true
		at := -1
		for i, o := range a.offered {
			if o.Drive == d {
				at = i
			}
		}
		if at >= 0 {
			now = append(now, a.offered[at])
			continue
		}
		a.numbers++
		now = append(now, &offered{Drive: d, number: a.numbers, info: info, mounting: make(chan struct{}, 1)})
	}
	a.offered = now
}

// measure finds out how large the spools can become. It writes to their disks for that, so it asks
// only after a new connection and after a drive was used. It is false while the call of another
// connection does it.
func (a *Agent) measure() bool {
	a.mu.Lock()
	if a.stopping || a.asking {
		a.mu.Unlock()
		return false
	}
	var ask []*offered
	for _, d := range a.offered {
		busy := false
		for u := range a.uses {
			busy = busy || u.drive.info.Serial == d.info.Serial
		}
		if !d.measured && !busy {
			ask = append(ask, d)
		}
	}
	if len(ask) == 0 {
		a.mu.Unlock()
		return true
	}
	a.asking = true
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.asking = false
		a.touch()
	}()
	for _, d := range ask {
		var room int64
		var err error
		if r, ok := d.Drive.(interface{ Room() (int64, error) }); ok {
			d.mounting <- struct{}{}
			room, err = r.Room()
			<-d.mounting
		}
		var disk *DiskSpeed
		if r, ok := d.Drive.(interface{ Speeds() (alone, both int64) }); ok {
			if alone, both := r.Speeds(); alone > 0 || both > 0 {
				disk = &DiskSpeed{alone, both}
			}
		}
		a.mu.Lock()
		d.measured, d.spool, d.without, d.disk = true, room, "", disk
		if err != nil {
			d.without = err.Error()
		}
		a.mu.Unlock()
	}
	return true
}

func (a *Agent) list(s *session) driveList {
	a.mu.Lock()
	defer a.mu.Unlock()
	list := driveList{Computer: a.o.Computer, Drives: []listedDrive{}}
	list.Computer.Power = a.powerState()
	for _, d := range a.offered {
		work := a.left(s, d.info.Serial)
		if a.power.off {
			work = PoweringOff
		}
		list.Drives = append(list.Drives, listedDrive{d.number, d.info, d.spool, d.without, work, d.disk})
	}
	return list
}

// session is one connection of an Agent.
type session struct {
	a    *Agent
	conn watchedConn
	// over is closed when the connection has ended, and hurry when what it has left must end soon.
	over, hurry chan struct{}

	mu      sync.Mutex
	err     error // why it has ended
	calls   map[int64]*call
	volumes map[int64]*mounted
}

// note keeps why the connection has ended. The first reason counts.
func (s *session) note(why error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.err = cmp.Or(s.err, why)
}

func (s *session) why() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// fail closes the connection.
func (s *session) fail(why error) {
	s.note(why)
	s.conn.Close()
}
