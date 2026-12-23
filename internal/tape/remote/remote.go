// Package remote is a tape drive in another computer, see docs/drive-agent.md. One connection joins
// the two programs. Agent is the side with the drives, and Connection that of the main program,
// which gets a tape.Drive for each of them. Both start with a net.Conn. Reach is how the command
// drive-agent opens it, and Hub how the main program takes it and decides who may.
//
// # On the connection
//
// It is HTTP/2 with the roles turned round: the Agent is the server, although its computer has
// opened the connection. Each call of a method is one POST, and the main program can never dial
// again, so none is ever sent twice. Request and answer are frames with a sum, see wire.go. The
// headers of an answer come at once, with the number of the call.
//
//	/drives                    stays open and has the list of the drives whenever it changes
//	/drives/{d}/…              status, load, eject, format, erase, chip, mount
//	/volumes/{v}/…             what a volume can do
//	/calls/{c}/cancel, …/go    for a call that runs
//	/poweroff                  switches the computer off, see poweroff.go
//
// A drive and a volume have numbers that the Agent never uses twice, so a late call cannot reach
// another one.
//
// # How a call ends
//
// When a context ends, the main program sends cancel and waits for the answer. So the two never
// disagree about what still runs, and the next call finds the drive free. The end of the connection
// ends every call with tape.ErrDriveGone, and so does anything that breaks the rules of this
// protocol, because then nobody knows what the other side believes.
//
// What the Agent does when the connection ends depends on the call. It cancels what can be
// cancelled, finishes a Format or an Erase that has begun, and unmounts each volume, as Leave says.
// Until that is over, the drive is not offered to the next connection.
//
// # A mounted volume
//
// The call that mounts a volume lasts as long as the mount, so neither side can have a volume that
// the other one has given up. Its answer has every file, then each change. Info, Usage, List, Stat
// and Spool answer from that and never wait for the network. The answer of every other call says up
// to which change it is right, and the main program waits for that one. So a file that was closed is
// in List, and a mark is safe only when Stat has the positions of the files in front of it.
//
// A volume is a tape.Digester: the Agent reads the tape and hashes it, and only the hashes travel, see
// digest.go. Whether they are right is decided by the main program alone.
package remote

import (
	"errors"
	"net"
	"net/http"
	"time"
)

// Protocol is the number of the protocol. It goes up when a change would let an older program do
// something wrong. New fields and new calls do not need that.
const Protocol = 1

// The limits of both sides. A window is how much one side may send before the other one has read it,
// so they are also what a side keeps in memory for the other one.
const (
	// streamWindow must be smaller than connectionWindow. Otherwise a file for which the spool has
	// no room blocks every other call.
	streamWindow     = 1 << 20
	connectionWindow = 4<<20 - 1 // the most that net/http allows
	mostCalls        = 100
	mostHeaders      = 16 << 10
)

// timing has what tests make shorter.
type timing struct {
	// ping is how long nothing may arrive before a side asks whether the other one is there, and how
	// long it then waits for an answer.
	ping time.Duration
	// hello is how long the first list of the drives may take. The Agent looks at the disk of each
	// spool for it.
	hello time.Duration
	// agree is how long the Agent waits for the word to begin an Erase or a Format.
	agree time.Duration
	// scan is how often the Agent looks for drives, watch how often it looks at a spool and says how
	// far Digest is, and usage how often it asks a volume for its room.
	scan, watch, usage time.Duration
	// patience is how long the computer may take to switch itself off. Then the drives work again.
	patience time.Duration
	// closing is how long net/http takes from giving up a connection until it closes it. Only tests
	// make it longer than nothing, to show that the order does not matter; see Connection.fail.
	closing time.Duration
}

var usual = timing{
	ping: 15 * time.Second, hello: 2 * time.Minute, agree: 10 * time.Second,
	scan: 2 * time.Second, watch: time.Second, usage: 5 * time.Second,
	patience: 5 * time.Minute,
}

func settings(t timing) *http.HTTP2Config {
	return &http.HTTP2Config{
		MaxConcurrentStreams:      mostCalls,
		MaxReadFrameSize:          1 << 20,
		MaxReceiveBufferPerStream: streamWindow,
		SendPingTimeout:           t.ping,
		PingTimeout:               t.ping,
	}
}

func protocols() *http.Protocols {
	p := new(http.Protocols)
	p.SetUnencryptedHTTP2(true)
	return p
}

// watchedConn says why the connection has ended, and when it was closed. reason gets every reason, and
// the first one is the real one: what comes after it is only what closing does to the other calls.
type watchedConn struct {
	net.Conn
	reason func(error)
	closed func()
}

func (c watchedConn) Close() error {
	defer c.closed()
	// Before the connection is closed, because that ends a Read, whose error says nothing. Whoever had
	// another reason has said it already.
	c.reason(errSilent)
	return c.Conn.Close()
}

func (c watchedConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.failed(err)
	return n, err
}

func (c watchedConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	c.failed(err)
	return n, err
}

func (c watchedConn) failed(err error) {
	if ne, ok := errors.AsType[net.Error](err); err != nil && (!ok || !ne.Timeout()) {
		c.reason(err)
	}
}

var (
	errClosed = errors.New("it was closed")
	errSilent = errors.New("the other side does not answer")
)
