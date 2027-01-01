package remote

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// unnamed is the name of a computer that has not said its own.
const unnamed = "the computer with the drive"

// Connection is the side of the main program.
type Connection struct {
	log    *slog.Logger
	http   *http.ClientConn
	ctx    context.Context // ends with the connection
	cancel context.CancelFunc

	// heard is the first thing that happened to the network connection itself; see watchedConn.
	// errSilent there means that net/http has closed it because the Agent did not answer a ping. It
	// has a lock of its own, because net/http waits for it.
	hearing sync.Mutex
	heard   error
	// arrived is when something has last arrived, as the time since born, and ping is how long
	// net/http waits before it asks whether the Agent is there.
	born    time.Time
	arrived atomic.Int64
	ping    time.Duration
	// shut is closed when net/http has closed the network connection.
	shut chan struct{}

	mu     sync.Mutex
	err    error // why the connection has ended
	silent bool  // the connection has ended because the Agent did not answer; see heard
	list   driveList
	drives map[int64]*drive // all that were ever in the list
	listed bool             // the call /drives runs, until the connection ends
	lists  chan struct{}    // see Changed
	// bytes of files went to the Agent in took.
	bytes int64
	took  time.Duration
}

// Offer is a drive of the Agent.
type Offer struct {
	Info tape.DriveInfo
	// Spool is how large its spool can become, and Without says why it has none.
	Spool   int64
	Without string
	// Disk is how fast the disk of the spool was the last time, or nil.
	Disk *DiskSpeed
	// Work is what still runs there because of an earlier connection. Drive is nil then.
	Work  Work
	Drive tape.Drive
}

// Connect takes over a connection that an Agent serves, and returns when it has the first list of
// the drives. Afterwards, ctx has no meaning any more. After an error, conn is closed.
func Connect(ctx context.Context, conn net.Conn, log *slog.Logger) (*Connection, error) {
	return connect(ctx, conn, log, usual)
}

func connect(ctx context.Context, conn net.Conn, log *slog.Logger, t timing) (*Connection, error) {
	c := &Connection{log: log, born: time.Now(), ping: t.ping, shut: make(chan struct{}), drives: map[int64]*drive{}, lists: make(chan struct{}, 1)}
	c.ctx, c.cancel = context.WithCancel(context.Background())
	once := make(chan net.Conn, 1)
	hear := c.hear
	if t.closing > 0 {
		var late atomic.Bool
		hear = func(err error) {
			if errors.Is(err, errSilent) && !late.Swap(true) {
				time.Sleep(t.closing)
			}
			c.hear(err)
		}
	}
	once <- watchedConn{arrivals{conn, c}, hear, sync.OnceFunc(func() { close(c.shut) })}
	transport := &http.Transport{
		// The window of the connection is the usual one, because every stream has an end that reads.
		Protocols: protocols(), HTTP2: settings(t), DisableCompression: true, MaxResponseHeaderBytes: mostHeaders,
		// There is only this one connection, so nothing can ever be sent again on another one.
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			select {
			case conn := <-once:
				return conn, nil
			default:
				return nil, errClosed
			}
		},
	}
	var err error
	if c.http, err = transport.NewClientConn(ctx, "http", "agent:80"); err != nil {
		conn.Close()
		c.cancel()
		return nil, fmt.Errorf("the computer with the drive cannot be talked to (%v): %w", err, tape.ErrDriveGone)
	}

	ctx, stop := context.WithTimeout(ctx, t.hello)
	defer stop()
	inTime := context.AfterFunc(ctx, func() { c.fail(fmt.Errorf("it has not said which drives it has: %w", ctx.Err())) })
	listed := make(chan struct{})
	go c.follow(listed)
	select {
	case <-listed:
		if inTime() {
			return c, nil
		}
		<-c.ctx.Done()
	case <-c.ctx.Done():
	}
	return nil, c.Err()
}

// follow keeps the list of the drives. It closes listed after the first one.
func (c *Connection) follow(listed chan<- struct{}) {
	k, err := c.start("/drives", nil, nil)
	if err != nil {
		return
	}
	c.mu.Lock()
	c.listed = true
	c.mu.Unlock()
	for first := true; ; first = false {
		kind, payload, err := k.in.next(largestFrame)
		var list driveList
		switch {
		case err != nil:
		case kind != change:
			err = fmt.Errorf("%w: a frame %q in the list of the drives", errDamaged, kind)
		default:
			if err = decode(payload, &list); err == nil {
				err = list.check()
			}
			for i := range list.Drives {
				list.Drives[i].Info.Computer = cmp.Or(list.Computer.Name, unnamed)
			}
		}
		if err != nil {
			c.fail(err)
			return
		}
		c.mu.Lock()
		c.list = list
		for _, d := range list.Drives {
			if c.drives[d.Number] == nil {
				c.drives[d.Number] = &drive{c: c, number: d.Number, info: d.Info}
			}
		}
		c.mu.Unlock()
		if first {
			close(listed)
		} else {
			select {
			case c.lists <- struct{}{}:
			default: // the one before has not been taken yet
			}
		}
	}
}

// Changed gets a value after each list of the drives that comes after the first one, so what the
// Agent offers can be another thing now, such as a drive that has finished the work of an earlier
// connection. Several lists can be one value.
func (c *Connection) Changed() <-chan struct{} { return c.lists }

// Computer says who is on the other side.
func (c *Connection) Computer() Computer {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.list.Computer
}

// Offers returns all drives that the Agent has now. Offer.Drive is the same pointer as long as the
// drive is attached there, as drives.Source needs it.
func (c *Connection) Offers() []Offer {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return nil
	}
	offers := make([]Offer, 0, len(c.list.Drives))
	for _, d := range c.list.Drives {
		o := Offer{Info: d.Info, Spool: d.Spool, Without: d.Without, Work: d.Work, Disk: d.Disk}
		if d.Work == "" {
			o.Drive = c.drives[d.Number]
		}
		offers = append(offers, o)
	}
	return offers
}

// Sent returns how many bytes of files have gone to the Agent, and how long they took from the moment
// at which they were ready until the network had them. A spool that is full makes it longer, as the
// Agent then reads nothing.
func (c *Connection) Sent() (bytes int64, took time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.bytes, c.took
}

func (c *Connection) sent(n int, took time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.bytes += int64(n)
	c.took += took
}

// Ping asks whether the other side answers.
func (c *Connection) Ping(ctx context.Context) error { return c.ask(ctx, "/ping", nil) }

// Done is closed when the connection has ended. Every call fails with tape.ErrDriveGone then.
func (c *Connection) Done() <-chan struct{} { return c.ctx.Done() }

// Err returns why the connection has ended, or nil. It is a tape.ErrDriveGone.
func (c *Connection) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// Close ends the connection.
func (c *Connection) Close() { c.fail(errClosed) }

// hear notes what happens to the network connection, before net/http hears it.
func (c *Connection) hear(err error) {
	if errors.Is(err, errSilent) && time.Since(c.born)-time.Duration(c.arrived.Load()) < c.ping {
		// net/http closes it for a reason of its own, such as a frame that breaks the rules, which the
		// calls hear. Before a ping counts as lost, nothing has arrived for twice as long.
		return
	}
	c.hearing.Lock()
	defer c.hearing.Unlock()
	if c.heard == nil {
		c.heard = err
	}
}

// Silent says whether the connection has ended because the computer with the drive did not answer
// any more: it was switched off, or has lost the network.
func (c *Connection) Silent() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.silent
}

// fail ends the connection. The first reason counts. It returns the error for everybody.
func (c *Connection) fail(why error) error {
	if c.Err() == nil && c.http.Err() != nil {
		// net/http has given the connection up, and ends every call before it closes the network
		// connection. Only then is it known whether the Agent has stopped answering, so the error of a
		// call that comes first must wait. It is not long: nothing in between waits for anything. The
		// bound is for a net/http that would one day keep a connection it has given up.
		select {
		case <-c.shut:
		case <-time.After(c.ping):
		}
	}
	c.hearing.Lock()
	heard := c.heard
	c.hearing.Unlock()
	c.mu.Lock()
	first := c.err == nil
	if first && errors.Is(heard, errSilent) {
		// net/http only says that the connection is lost.
		why, c.silent = errSilent, true
	}
	if first {
		// Without its type: an io.EOF or a context.Canceled of the connection must not look like one of
		// the tape.
		c.err = fmt.Errorf("the connection to the computer with the drive has ended (%v): %w", why, tape.ErrDriveGone)
	}
	err := c.err
	c.mu.Unlock()
	if first {
		c.cancel()
		c.http.Close()
	}
	return err
}

// lost ends the connection after an error of a call that did not get through. If the connection was
// already over, net/http says only that it is "not usable". The call /drives hears the reason then.
func (c *Connection) lost(err error) error {
	c.mu.Lock()
	listed := c.listed
	c.mu.Unlock()
	if !listed || c.http.Err() == nil {
		return c.fail(err)
	}
	c.http.Close() // it ends /drives, if that has not ended yet
	<-c.ctx.Done()
	return c.Err()
}

// arrivals notes when something has arrived on the connection.
type arrivals struct {
	net.Conn
	c *Connection
}

func (a arrivals) Read(p []byte) (int, error) {
	n, err := a.Conn.Read(p)
	if n > 0 {
		a.c.arrived.Store(int64(time.Since(a.c.born)))
	}
	return n, err
}

// running is a call that the Agent has got.
type running struct {
	c      *Connection
	number string
	body   io.Closer
	in     frames
	once   sync.Once
}

// start sends a call and returns when the Agent has it. args can also be frames that are ready, as a
// []byte. upload is the content of a file, or nil.
func (c *Connection) start(path string, args any, upload *upload) (*running, error) {
	return c.startWith(c.ctx, path, args, upload)
}

func (c *Connection) startWith(ctx context.Context, path string, args any, upload *upload) (*running, error) {
	if err := c.Err(); err != nil {
		return nil, err
	}
	first, made := args.([]byte)
	if !made {
		var err error
		if first, err = message(arguments, args); err != nil {
			return nil, err
		}
	}
	var body io.Reader = bytes.NewReader(first)
	if upload != nil {
		upload.first = first
		body = upload
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://agent"+path, body)
	if err != nil {
		return nil, err
	}
	res, err := c.http.RoundTrip(req)
	if err != nil {
		if ctx.Err() != nil && c.ctx.Err() == nil {
			return nil, ctx.Err()
		}
		return nil, c.lost(err)
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		if res.StatusCode == http.StatusNotFound {
			return nil, fmt.Errorf("the computer with the drive does not know %s, so its version of tapeshelf is another one", path)
		}
		return nil, c.fail(fmt.Errorf("it has answered %s to %s", res.Status, path))
	}
	return &running{c: c, number: res.Header.Get(callHeader), body: res.Body, in: frames{r: res.Body}}, nil
}

// tell sends a word to a call that runs. If it does not arrive, the connection has ended, which the
// call itself notices.
func (k *running) tell(word string) {
	req, err := http.NewRequestWithContext(k.c.ctx, http.MethodPost, "http://agent/calls/"+k.number+"/"+word, nil)
	if err != nil {
		return
	}
	if res, err := k.c.http.RoundTrip(req); err == nil {
		res.Body.Close()
	}
}

// cancel lets the Agent end the call. It still answers.
func (k *running) cancel() { k.once.Do(func() { k.tell("cancel") }) }

// reply waits for the next reply.
func (k *running) reply() (r replyFrame, err error) {
	kind, payload, err := k.in.next(largestFrame)
	if err != nil {
		return r, k.c.fail(err)
	}
	return k.asReply(kind, payload)
}

func (k *running) asReply(kind byte, payload []byte) (r replyFrame, err error) {
	if kind != reply {
		return r, k.c.fail(fmt.Errorf("%w: a frame %q in place of an answer", errDamaged, kind))
	}
	if err := decode(payload, &r); err != nil {
		return r, k.c.fail(err)
	}
	if r.End {
		k.body.Close()
	}
	return r, nil
}

// run makes a call from its beginning to its end. When ctx ends, it cancels the call and waits for
// the answer. ready is called when the Agent asks for a word, and may be nil. seen is the last
// change that the call has made on a volume.
func (c *Connection) run(ctx context.Context, path string, args, value any, ready func(*running)) (seen int64, err error) {
	k, err := c.start(path, args, nil)
	if err != nil {
		return 0, err
	}
	defer context.AfterFunc(ctx, k.cancel)()
	for {
		r, err := k.reply()
		switch {
		case err != nil:
			return 0, err
		case r.End && r.Error != nil:
			return r.Seen, said(ctx, r.Error)
		case r.End && value != nil:
			if err := decode(r.Value, value); err != nil {
				return r.Seen, c.fail(err)
			}
			return r.Seen, nil
		case r.End:
			return r.Seen, nil
		case ready != nil:
			ready(k)
		}
	}
}

// PowerOff asks the Agent to switch its computer off. The error is errors.ErrUnsupported if its
// settings do not allow that, and a tape.ErrBusy with the reason, as a sentence, if the Agent does not
// do it now. After nil the drives are gone, and the connection ends soon; Computer().Power says it if
// the computer stays on all the same.
func (c *Connection) PowerOff(ctx context.Context) error {
	if c.Computer().Power == nil {
		return fmt.Errorf("the settings of the computer with the drive do not allow it: %w", errors.ErrUnsupported)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	_, err := c.run(ctx, "/poweroff", struct{}{}, nil, func(k *running) {
		if ctx.Err() == nil {
			k.tell("go")
		}
	})
	return err
}

// ask is for a question that changes nothing, so nobody has to wait for the Agent when ctx ends.
func (c *Connection) ask(ctx context.Context, path string, value any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	defer context.AfterFunc(c.ctx, stop)()
	k, err := c.startWith(ctx, path, nil, nil)
	if err != nil {
		return err
	}
	defer k.body.Close()
	kind, payload, err := k.in.next(largestFrame)
	if err != nil {
		if c.ctx.Err() == nil && ctx.Err() != nil {
			return ctx.Err()
		}
		return c.fail(err)
	}
	r, err := k.asReply(kind, payload)
	switch {
	case err != nil:
		return err
	case r.Error != nil:
		return said(ctx, r.Error)
	case value != nil:
		if err := decode(r.Value, value); err != nil {
			return c.fail(err)
		}
	}
	return nil
}

// said is the error of a call for its caller. The Agent knows only that a call was cancelled, and not
// why. If the caller did not want that, the Agent did it because it ends.
func said(ctx context.Context, e *wireError) error {
	err := e.decode()
	if errors.Is(err, context.Canceled) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("the computer with the drive has ended the call: %w", tape.ErrDriveGone)
	}
	return err
}

// drive is a drive of the Agent.
type drive struct {
	c      *Connection
	number int64
	info   tape.DriveInfo
}

var (
	_ tape.ChipWriter = (*drive)(nil)
	_ tape.Booted     = (*drive)(nil)
)

func (d *drive) path(method string) string { return fmt.Sprintf("/drives/%d/%s", d.number, method) }

func (d *drive) Info() tape.DriveInfo { return d.info }

func (d *drive) Status(ctx context.Context) (s tape.Status, err error) {
	err = d.c.ask(ctx, d.path("status"), &s)
	return s, err
}

func (d *drive) Load(ctx context.Context) error { return d.run(ctx, "load", nil, nil) }

func (d *drive) Eject() error { return d.run(context.Background(), "eject", nil, nil) }

func (d *drive) run(ctx context.Context, method string, args any, ready func(*running)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	_, err := d.c.run(ctx, d.path(method), args, nil, ready)
	return err
}

// Format implements tape.Drive.
func (d *drive) Format(ctx context.Context, o tape.FormatOptions) error {
	// A name that is no valid text would arrive as another one.
	if err := o.Validate(); err != nil {
		return err
	}
	return d.agreed(ctx, "format", formatArguments(o))
}

// WriteChip implements tape.ChipWriter. The error is errors.ErrUnsupported if the drive of the Agent
// cannot do it.
func (d *drive) WriteChip(ctx context.Context, cartridge, text string) error {
	return d.run(ctx, "chip", chipArguments{cartridge, text}, nil)
}

// Boot implements tape.Booted.
func (d *drive) Boot() string {
	if start := d.c.Computer().Start; start != "" {
		return "the computer with the drive, " + start
	}
	return ""
}

// Erase implements tape.Drive.
func (d *drive) Erase(ctx context.Context, cartridge string) error {
	return d.agreed(ctx, "erase", eraseArguments{cartridge})
}

// agreed is for what cannot be undone. The Agent begins only if the main program still wants it when
// the Agent is ready.
func (d *drive) agreed(ctx context.Context, method string, args any) error {
	return d.run(ctx, method, args, func(k *running) {
		if ctx.Err() == nil {
			k.tell("go")
		}
	})
}

// Mount implements tape.Drive.
func (d *drive) Mount(ctx context.Context, mode tape.MountMode) (tape.Volume, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	k, err := d.c.start(d.path("mount"), mountArguments{Write: mode == tape.ReadWrite, NoEnd: mode == tape.ReadNoEnd}, nil)
	if err != nil {
		return nil, err
	}
	wanted := context.AfterFunc(ctx, k.cancel)
	r, err := k.reply()
	if err != nil {
		wanted()
		return nil, err
	}
	if r.End {
		wanted()
		if r.Error == nil {
			return nil, d.c.fail(fmt.Errorf("%w: a mount without a volume", errDamaged))
		}
		return nil, said(ctx, r.Error)
	}
	var m mountedVolume
	if err := decode(r.Value, &m); err != nil {
		wanted()
		return nil, d.c.fail(err)
	}
	v := newVolume(d.c, m)
	go v.follow(k)
	err = v.complete()
	if !wanted() { // the Agent unmounts it
		<-v.done
		return nil, ctx.Err()
	}
	switch {
	case err != nil:
		return nil, err
	case m.Spooled:
		return spooledVolume{v}, nil
	}
	return v, nil
}
