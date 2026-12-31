package remote

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// Upgrade is the header with which an Agent asks for a connection, with the number of the protocol.
const Upgrade = protocolName + "/1"

const protocolName = "tapeshelf-drive"

// HubOptions are for NewHub.
type HubOptions struct {
	Log *slog.Logger
	// Valid returns a fault.Unauthorized when the token with this id was revoked. Any other error
	// means that it cannot say now, and the connection stays.
	Valid func(ctx context.Context, token string) error
}

// Hub is the side of the main program for every computer with drives. It lives as long as the
// process, and so longer than a round of the server: a connection survives a recovery of the
// catalog, and is there during the setup.
//
// The rules of "Trust" in docs/drive-agent.md are here: one connection for a token, one for a
// drive, and the end of a connection whose token was revoked.
type Hub struct {
	o HubOptions
	timing
	// look is how often the token of a connection is looked at, and answer how long an old
	// connection may take to answer when a new one comes with its token.
	look, answer time.Duration

	ctx    context.Context // ends with Close
	cancel context.CancelFunc
	tasks  sync.WaitGroup

	mu       sync.Mutex
	agents   []*connected    // in the order in which they came
	arriving map[string]bool // the tokens of connections that are being made
	local    map[string]bool // the serial numbers of the drives of this computer
	refused  *Event
	ended    *Event
	off      map[string]time.Time // see HubState.Off
	told     func()               // see Tell
	knocks   []knocking           // see Knock
	fading   *time.Timer          // nil without knocks
	nobody   time.Time            // when the last refusal without a token was told
	crowded  time.Time            // when the last refusal without room for a knock was told
}

// connected is a computer that has connected.
type connected struct {
	Arrival
	since time.Time
	conn  *Connection   // nil until it has said which drives it has
	gone  chan struct{} // closed when it has ended

	mu  sync.Mutex
	why string // why the main program has ended it
	off bool   // its computer switches itself off, because the main program has asked for it
}

// Arrival is what the main program knows of a request for a connection.
type Arrival struct {
	// Token is the id of the token, and Name its name.
	Token, Name string
	// From is the address of the other end of the connection, which can be a proxy.
	From string
	// Upgrade and Program are the headers Upgrade and User-Agent.
	Upgrade, Program string
	// Computer is the header ComputerHeader, and Sender and Proxy are what access.Sender returns. They are
	// only for a Knock: a connection says itself which computer it is.
	Computer, Sender, Proxy string
}

// Event is what has happened last to a computer with drives, for the page Drives.
type Event struct {
	At time.Time
	// Name is that of the token, if one was known, and From the address. Computer is the name of the
	// computer, as in tape.DriveInfo.Computer of its drives, or "" if it never said which it has.
	Name, From, Computer string
	// Code is the code of a refusal.
	Code   fault.Code
	Reason string
	// TokenCode is the Code of a Knock, if it was refused because of its token.
	TokenCode string
	// Silent says that a connection has ended because the computer did not answer any more, which
	// is then the Reason.
	Silent bool
}

// HubState is what the main program knows of the computers with drives.
type HubState struct {
	Agents []AgentState
	// Refused is the last request for a connection that was refused, and Ended the last connection
	// that has ended. They are nil if nothing of that kind has happened since the start.
	Refused, Ended *Event
	// Off has the computers that tapeshelf has switched off and that have not connected since, with
	// the time when the connection has ended. The names are those of tape.DriveInfo.Computer.
	Off map[string]time.Time
	// Knocks are the computers that have tried to connect with a token that is not valid here.
	Knocks []Knock
}

// AgentState is a computer that is connected.
type AgentState struct {
	Name, From, Program string
	Since               time.Time
	// Connecting means that it has not said yet which drives it has.
	Connecting bool
	Computer   Computer
	Drives     []OfferState
	// Sent is how many bytes of files went to it, and Took how long that took; see Connection.Sent.
	Sent int64
	Took time.Duration
}

// OfferState is a drive of a computer.
type OfferState struct {
	Info tape.DriveInfo
	// Spool is how large its spool can become, and Without says why it has none.
	Spool   int64
	Without string
	Disk    *DiskSpeed
	// Work is what still runs there because of an earlier connection.
	Work Work
	// Left says why the jobs do not get this drive, or is "".
	Left string
}

// NewHub returns a Hub without connections. Close it at the end of the process.
func NewHub(o HubOptions) *Hub {
	h := &Hub{o: o, timing: usual, look: 25 * time.Second, answer: 5 * time.Second, arriving: map[string]bool{}, local: map[string]bool{}, off: map[string]time.Time{}}
	h.ctx, h.cancel = context.WithCancel(context.Background())
	return h
}

// Close ends every connection and returns when nothing of the Hub runs any more. net/http does not
// close a connection after its upgrade, so this does.
func (h *Hub) Close() {
	h.cancel()
	h.mu.Lock()
	if h.fading != nil {
		h.fading.Stop()
	}
	all := slices.Clone(h.agents)
	h.mu.Unlock()
	for _, a := range all {
		a.end("tapeshelf stops")
	}
	h.tasks.Wait()
}

// Accept takes a request for a connection. It returns a *fault.Error if the request is refused, and
// otherwise calls upgrade, which answers with 101 and returns the connection. Everything else happens
// in the background, so Accept returns soon.
func (h *Hub) Accept(ctx context.Context, a Arrival, upgrade func() (net.Conn, error)) error {
	h.mu.Lock()
	h.arrivedWith(a.Name) // also if it is refused now, for another reason
	h.mu.Unlock()
	if err := speaks(a); err != nil {
		h.Refuse(a.Name, a.From, err)
		return err
	}
	old, err := h.arrive(a)
	if err != nil {
		h.Refuse(a.Name, a.From, err)
		return err
	}
	defer h.arrived(a.Token)
	if old != nil {
		if old.answers(ctx, h.answer) {
			err := fault.New(fault.Conflict, "Another computer is connected with this token, from %s since %s. A token is for one computer; make another one for this one.",
				old.From, old.since.UTC().Format(time.RFC3339))
			h.Refuse(a.Name, a.From, err)
			return err
		}
		old.end("another connection with the same token has taken its place, from " + a.From + ", and this one did not answer")
		select {
		case <-old.gone:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	conn, err := upgrade()
	if err != nil {
		return err
	}
	c := &connected{Arrival: a, since: time.Now(), gone: make(chan struct{})}
	h.mu.Lock()
	h.agents = append(h.agents, c)
	h.arrivedWith(a.Name) // if it was accepted since the beginning
	h.mu.Unlock()
	h.changed()
	h.tasks.Go(func() { h.serve(c, conn) })
	return nil
}

// speaks refuses a request without the upgrade, or with another protocol.
func speaks(a Arrival) error {
	var number string
	for word := range strings.SplitSeq(a.Upgrade, ",") {
		if name, n, ok := strings.Cut(strings.TrimSpace(word), "/"); ok && strings.EqualFold(name, protocolName) {
			number = n
		}
	}
	program := cmp.Or(a.Program, "an unknown version")
	switch n, err := strconv.Atoi(number); {
	case number == "":
		f := fault.New(fault.UpgradeRequired, "The request has no upgrade to %s. If it comes through a reverse proxy, the proxy has to pass on the headers Upgrade and Connection; see docs/install.md, \"A drive in another computer\".", Upgrade)
		f.Details = map[string]any{"protocol": Protocol}
		return f
	case err != nil || n != Protocol:
		older := "this tapeshelf"
		if err == nil && n < Protocol {
			older = "the computer with the drive"
		}
		f := fault.New(fault.UpgradeRequired, "The computer with the drive speaks version %s of the protocol (%s), and this tapeshelf version %d. The older one is %s: install the same version on both.",
			number, program, Protocol, older)
		f.Details = map[string]any{"protocol": Protocol}
		return f
	}
	return nil
}

// arrive notes that a connection with a token is being made. It returns the one that has the token
// already.
func (h *Hub) arrive(a Arrival) (*connected, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ctx.Err() != nil {
		return nil, fault.New(fault.Conflict, "tapeshelf stops.")
	}
	if h.arriving[a.Token] {
		return nil, fault.New(fault.Conflict, "Another computer connects with this token at this moment. A token is for one computer.")
	}
	h.arriving[a.Token] = true
	for _, c := range h.agents {
		if c.Token == a.Token {
			return c, nil
		}
	}
	return nil, nil
}

func (h *Hub) arrived(token string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.arriving, token)
}

// answers says whether the connection still works.
func (c *connected) answers(ctx context.Context, within time.Duration) bool {
	conn := c.connection()
	if conn == nil {
		select {
		case <-c.gone:
			return false
		default:
			return true // it is being made
		}
	}
	ctx, cancel := context.WithTimeout(ctx, within)
	defer cancel()
	return conn.Ping(ctx) == nil
}

func (c *connected) connection() *Connection {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.conn
}

// end closes the connection. why is for the log and Settings.
func (c *connected) end(why string) {
	c.mu.Lock()
	c.why = cmp.Or(c.why, why)
	conn := c.conn
	c.mu.Unlock()
	if conn != nil {
		conn.Close()
	}
}

// serve runs a connection until it ends.
func (h *Hub) serve(c *connected, conn net.Conn) {
	defer close(c.gone)
	ctx, stop := context.WithCancel(h.ctx)
	defer stop()
	// While the first list comes, only the end of the Hub ends it.
	made, err := connect(ctx, conn, h.o.Log, h.timing)
	computer := ""
	if err == nil {
		c.mu.Lock()
		c.conn = made
		why := c.why
		c.mu.Unlock()
		if why != "" { // it was ended meanwhile
			made.Close()
		}
		said := made.Computer()
		computer = cmp.Or(said.Name, unnamed)
		h.mu.Lock()
		delete(h.off, computer)
		h.mu.Unlock()
		h.changed()
		h.o.Log.Info("a computer with tape drives has connected", "token", c.Name, "from", c.From, "computer", said.Name,
			"version", said.Version, "drives", len(made.Offers()))
		err = h.watch(c, made)
	}
	c.mu.Lock()
	reason, off := c.why, c.off
	c.mu.Unlock()
	silent := !off && reason == "" && made != nil && made.Silent()
	switch {
	case off: // however it has ended
		reason = switchedOff
	case silent:
		reason = errSilent.Error()
	case reason == "":
		reason = err.Error()
	}
	h.mu.Lock()
	h.agents = slices.DeleteFunc(h.agents, func(other *connected) bool { return other == c })
	h.ended = &Event{At: time.Now(), Name: c.Name, From: c.From, Computer: computer, Reason: reason, Silent: silent}
	if off {
		h.off[computer] = h.ended.At
	}
	h.mu.Unlock()
	h.changed()
	switch {
	case h.ctx.Err() != nil:
	case off:
		h.o.Log.Info("the computer with tape drives is switched off, as tapeshelf has asked", "token", c.Name, "computer", computer)
	default:
		h.o.Log.Warn("the connection to a computer with tape drives has ended", "token", c.Name, "from", c.From, "reason", reason)
	}
}

// switchedOff is the Event.Reason of a computer in HubState.Off.
const switchedOff = "tapeshelf has switched the computer off"

// PowerOff asks the computer that is connected with a token of this name to switch itself off. The
// error is that of Connection.PowerOff, or a fault.NotFound if no such computer is connected. After
// nil, the computer is in HubState.Off as soon as its connection has ended.
func (h *Hub) PowerOff(ctx context.Context, token string) error {
	h.mu.Lock()
	i := slices.IndexFunc(h.agents, func(c *connected) bool { return c.Name == token })
	var c *connected
	if i >= 0 {
		c = h.agents[i]
	}
	h.mu.Unlock()
	if c == nil || c.connection() == nil {
		return fault.New(fault.NotFound, "No computer with drives is connected with a token of this name. Look at GET /drive-agents.")
	}
	if err := c.connection().PowerOff(ctx); err != nil {
		return err
	}
	c.mu.Lock()
	c.off = true
	c.mu.Unlock()
	h.changed()
	return nil
}

// listed notes what a computer says about switching itself off. One that is still on after it was
// asked says that it has failed, and later ends its connection for another reason.
func (c *connected) listed(conn *Connection) {
	p := conn.Computer().Power
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case p == nil:
	case p.Off:
		c.off = true // also if the answer to PowerOff was lost
	case p.Failed != "":
		c.off = false
	}
}

// watch returns when the connection has ended, and ends it when its token was revoked. It tells
// when the computer offers something else, such as a drive that is not busy any more.
func (h *Hub) watch(c *connected, conn *Connection) error {
	tick := time.NewTicker(h.look)
	defer tick.Stop()
	stopping := h.ctx.Done()
	for {
		select {
		case <-conn.Done():
			return conn.Err()
		case <-conn.Changed():
			c.listed(conn)
			h.changed()
		case <-stopping:
			stopping = nil
			c.end("tapeshelf stops")
		case <-tick.C:
			err := h.o.Valid(h.ctx, c.Token)
			if f, ok := errors.AsType[*fault.Error](err); ok && f.Code == fault.Unauthorized {
				c.end("its token was revoked")
			} else if err != nil && h.ctx.Err() == nil {
				h.o.Log.Warn("cannot look at the token of a computer with tape drives", "token", c.Name, "err", err)
			}
		}
	}
}

// Refuse notes a request for a connection that was refused, here or because of its token. name is
// that of the token, or "". Everybody can ask without a token, also many times a second, so that is told
// at most once a minute. State always has the last one.
func (h *Hub) Refuse(name, from string, err error) {
	e := Event{Name: name, From: from, Code: fault.Internal, Reason: err.Error()}
	if f, ok := errors.AsType[*fault.Error](err); ok {
		e.Code, e.Reason = f.Code, f.Message
	}
	if name == "" {
		h.mu.Lock()
		now := time.Now()
		quiet := now.Sub(h.nobody) < time.Minute
		if e.At = now; quiet {
			h.refused = &e
		} else {
			h.nobody = now
		}
		h.mu.Unlock()
		if quiet {
			return
		}
	}
	h.refuse(e, err)
}

func (h *Hub) refuse(e Event, err error) {
	e.At = time.Now()
	h.mu.Lock()
	h.refused = &e
	h.mu.Unlock()
	h.changed()
	h.o.Log.Warn("a computer with tape drives was refused", "token", e.Name, "from", e.From, "code", e.Code, "reason", err)
}

// Tell sets what is called after State has changed: a computer has connected, has said which drives
// it has or what they do, a connection has ended, one was refused, or a computer does not knock any more. f
// must not wait. The Hub lives longer than a round of the server, so each round tells it its own.
func (h *Hub) Tell(f func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.told = f
}

func (h *Hub) changed() {
	h.mu.Lock()
	f := h.told
	h.mu.Unlock()
	if f != nil {
		f()
	}
}

// Beside returns local, a source of the drives of this computer, and remembers their serial
// numbers. A computer with drives that offers one of them does not get it into the registry.
func (h *Hub) Beside(local func(context.Context) ([]tape.Drive, error)) func(context.Context) ([]tape.Drive, error) {
	return func(ctx context.Context) ([]tape.Drive, error) {
		if local == nil {
			return nil, nil
		}
		found, err := local(ctx)
		if err != nil {
			return nil, err
		}
		serials := map[string]bool{}
		for _, d := range found {
			serials[d.Info().Serial] = true
		}
		h.mu.Lock()
		h.local = serials
		h.mu.Unlock()
		return found, nil
	}
}

// Drives returns the drives of all computers, as a source for the registry: those that this computer
// does not have itself, that no computer has offered before, and in which nothing of an earlier
// connection runs.
func (h *Hub) Drives(context.Context) ([]tape.Drive, error) {
	var found []tape.Drive
	h.mu.Lock()
	defer h.mu.Unlock()
	h.offers(func(_ *connected, o Offer, left string) {
		if left == "" {
			found = append(found, o.Drive)
		}
	})
	return found, nil
}

// offers calls f for every drive of every computer, with why it is left out. It needs mu.
func (h *Hub) offers(f func(*connected, Offer, string)) {
	taken := map[string]string{}
	for _, c := range h.agents {
		conn := c.connection()
		if conn == nil {
			continue
		}
		for _, o := range conn.Offers() {
			left := ""
			switch by, there := taken[o.Info.Serial]; {
			case h.local[o.Info.Serial]:
				left = "This computer has a drive with the same serial number itself, and uses that one."
			case there:
				left = "Another computer has a drive with the same serial number, and is connected since earlier: " + by + "."
			case o.Work == PoweringOff:
				left = "Tapeshelf switches the computer off, so the drive begins nothing new."
			case o.Drive == nil:
				left = fmt.Sprintf("The drive still finishes what it began for an earlier connection (%s). Then it comes by itself.", o.Work)
			default:
				taken[o.Info.Serial] = c.From
			}
			f(c, o, left)
		}
	}
}

// State says which computers are connected, and what happened last.
func (h *Hub) State() HubState {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := HubState{Agents: []AgentState{}, Refused: h.refused, Ended: h.ended, Off: maps.Clone(h.off), Knocks: h.listKnocks()}
	at := map[*connected]int{}
	for _, c := range h.agents {
		at[c] = len(s.Agents)
		a := AgentState{Name: c.Name, From: c.From, Program: c.Program, Since: c.since, Drives: []OfferState{}}
		if conn := c.connection(); conn != nil {
			a.Computer = conn.Computer()
			a.Sent, a.Took = conn.Sent()
		} else {
			a.Connecting = true
		}
		s.Agents = append(s.Agents, a)
	}
	h.offers(func(c *connected, o Offer, left string) {
		a := &s.Agents[at[c]]
		a.Drives = append(a.Drives, OfferState{Info: o.Info, Spool: o.Spool, Without: o.Without, Disk: o.Disk, Work: o.Work, Left: left})
	})
	return s
}
