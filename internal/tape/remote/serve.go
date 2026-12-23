package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"runtime/debug"
	"strconv"
	"sync"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// callHeader has the number of a call.
const callHeader = "Call"

// handler has all calls.
func (s *session) handler() http.Handler {
	mux := http.NewServeMux()
	handle := func(path string, f func(*call) error) {
		mux.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) { s.serve(w, r, f) })
	}
	handle("/drives", s.drives)
	handle("/ping", func(*call) error { return nil })
	handle("/poweroff", s.powerOff)
	onDrive := func(method string, f func(*call, *offered) error) {
		handle("/drives/{d}/"+method, func(c *call) error {
			d := s.drive(c.r.PathValue("d"))
			if d == nil {
				return fmt.Errorf("that drive is not connected any more: %w", tape.ErrDriveGone)
			}
			return f(c, d)
		})
	}
	// using is for what nothing else may run next to.
	using := func(w Work, f func(*call, *offered) error) func(*call, *offered) error {
		return func(c *call, d *offered) error {
			u, err := s.a.begin(c.ctx, s, d, w)
			if err != nil {
				return err
			}
			defer s.a.end(u)
			return f(c, d)
		}
	}
	onDrive("status", func(c *call, d *offered) error {
		status, err := d.Status(c.ctx)
		c.value = status
		return err
	})
	onDrive("load", using(Loading, func(c *call, d *offered) error { return d.Load(c.ctx) }))
	onDrive("eject", using(Ejecting, func(c *call, d *offered) error { return d.Eject() }))
	onDrive("format", using(Formatting, func(c *call, d *offered) error {
		var args formatArguments
		return c.agreed(&args, func() error { return d.Format(c.ctx, tape.FormatOptions(args)) })
	}))
	onDrive("erase", using(Erasing, func(c *call, d *offered) error {
		var args eraseArguments
		return c.agreed(&args, func() error { return d.Erase(c.ctx, args.Cartridge) })
	}))
	onDrive("chip", using(Marking, func(c *call, d *offered) error {
		var args chipArguments
		if err := c.arguments(&args); err != nil {
			return err
		}
		return tape.WriteChip(c.ctx, d.Drive, args.Cartridge, args.Text)
	}))
	onDrive("mount", s.mount)
	s.handleVolumes(handle)

	word := func(name string, f func(*call)) {
		mux.HandleFunc("POST /calls/{c}/"+name, func(w http.ResponseWriter, r *http.Request) {
			n, _ := strconv.ParseInt(r.PathValue("c"), 10, 64)
			s.mu.Lock()
			c := s.calls[n]
			s.mu.Unlock()
			if c == nil { // it has ended already
				w.WriteHeader(http.StatusNoContent)
				return
			}
			f(c)
		})
	}
	word("cancel", func(c *call) { c.cancel() })
	word("go", func(c *call) {
		select {
		case c.agreement <- struct{}{}:
		default:
		}
	})
	return mux
}

func (s *session) drive(number string) *offered {
	s.a.mu.Lock()
	defer s.a.mu.Unlock()
	for _, d := range s.a.offered {
		if strconv.FormatInt(d.number, 10) == number {
			return d
		}
	}
	return nil
}

// call is one that runs. Its context ends when the main program cancels it, and at the end of the
// connection.
type call struct {
	s      *session
	number int64
	r      *http.Request
	w      http.ResponseWriter
	in     frames
	ctx    context.Context
	cancel context.CancelFunc

	agreement chan struct{}
	seen      int64
	value     any

	mu       sync.Mutex
	gone     bool // the connection, or the volume
	finishes bool // whatever happens to the connection
}

func (s *session) serve(w http.ResponseWriter, r *http.Request, f func(*call) error) {
	if !s.a.enter() {
		return // the connection ends
	}
	defer s.a.exit()
	c := &call{s: s, number: s.a.number(), r: r, w: w, in: frames{r: r.Body}, agreement: make(chan struct{}, 1)}
	c.ctx, c.cancel = context.WithCancel(s.a.limit)
	defer c.cancel()
	defer context.AfterFunc(r.Context(), c.lose)()
	s.mu.Lock()
	s.calls[c.number] = c
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.calls, c.number)
		s.mu.Unlock()
		if p := recover(); p != nil {
			s.a.o.Log.Error("a call for a tape drive has failed", "call", r.URL.Path, "panic", p, "stack", string(debug.Stack()))
			s.fail(fmt.Errorf("a call has failed: %v", p))
		}
	}()
	w.Header().Set(callHeader, strconv.FormatInt(c.number, 10))
	w.WriteHeader(http.StatusOK)
	if err := http.NewResponseController(w).Flush(); err != nil {
		return
	}
	err := f(c)
	if errors.Is(err, errDamaged) {
		s.a.o.Log.Error("the connection is closed", "call", r.URL.Path, "err", err)
		s.fail(err)
		return
	}
	end := replyFrame{End: true, Error: encodeError(err), Seen: c.seen}
	if err == nil && c.value != nil {
		if end.Value, err = json.Marshal(c.value); err != nil {
			end.Error, end.Value = encodeError(err), nil
		}
	}
	_ = c.send(reply, end) // the main program notices when it gets nothing
}

// lose ends the context, because nobody waits for the answer any more.
func (c *call) lose() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gone = true
	if !c.finishes {
		c.cancel()
	}
}

// finish lets the call go on after the end of the connection. It is false if that has ended already.
func (c *call) finish() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.finishes = !c.gone
	return c.finishes
}

// arguments reads what came with the call.
func (c *call) arguments(args any) error {
	kind, payload, err := c.in.next(mostArguments)
	if err != nil {
		return err
	}
	if kind != arguments {
		return fmt.Errorf("%w: a frame %q in place of arguments", errDamaged, kind)
	}
	return decode(payload, args)
}

// send sends a message.
func (c *call) send(kind byte, value any) error {
	frame, err := message(kind, value)
	if err != nil {
		return err
	}
	return c.write(frame)
}

func (c *call) write(frame []byte) error {
	if _, err := c.w.Write(frame); err != nil {
		return err
	}
	return http.NewResponseController(c.w).Flush()
}

func (c *call) ready(value any) error {
	r := replyFrame{Ready: true}
	if value != nil {
		text, err := json.Marshal(value)
		if err != nil {
			return err
		}
		r.Value = text
	}
	return c.send(reply, r)
}

// agreed begins what cannot be undone only if the main program still wants it: the call may have
// waited in this computer while it was asleep. After that, f ends by itself, with an answer of the
// drive or because the main program cancels it, and not because of the connection.
func (c *call) agreed(args any, f func() error) error {
	if err := c.arguments(args); err != nil {
		return err
	}
	a := c.s.a
	steady, wall := time.Now(), a.wall().Round(0)
	if err := c.ready(nil); err != nil {
		return err
	}
	tooLate := fmt.Errorf("the main program did not confirm it within %v, so nothing was changed on the tape: %w", a.agree, tape.ErrDriveGone)
	select {
	case <-c.agreement:
	case <-c.ctx.Done():
		return c.ctx.Err()
	case <-time.After(a.agree):
		return tooLate
	}
	// The steady clock stands still while the computer sleeps, and the other one can be set.
	if passed := a.wall().Round(0).Sub(wall); time.Since(steady) > a.agree || passed > a.agree || passed < -time.Second {
		return tooLate
	}
	if !c.finish() {
		return c.ctx.Err()
	}
	if err := c.ctx.Err(); err != nil {
		return err
	}
	return f()
}

// receive reads the content of a file and gives it to w, until it is complete. Then it closes w. After
// an error, w is aborted.
func (c *call) receive(w tape.FileWriter, got func(int)) error {
	defer w.Abort() // without an effect after Close
	// A call that is cancelled must not wait for the next piece.
	defer context.AfterFunc(c.ctx, func() { c.r.Body.Close() })()
	for {
		kind, piece, err := c.in.next(largestFrame)
		switch {
		case c.ctx.Err() != nil:
			return c.ctx.Err()
		case errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF):
			return fmt.Errorf("%w: a file without its end", errDamaged)
		case err != nil:
			return err
		case kind == whole:
			return w.Close()
		case kind != content:
			return fmt.Errorf("%w: a frame %q in a file", errDamaged, kind)
		}
		got(len(piece))
		if _, err := w.Write(piece); err != nil {
			return err
		}
	}
}

// readAhead is how many pieces wait in memory, so that a tape is read while the last piece is sent.
const readAhead = 4

// deliver sends the content of a file. size is how much to expect, for the memory.
func (c *call) deliver(r io.Reader, size int64) error {
	type piece struct {
		frame []byte
		err   error
	}
	pieces, free := make(chan piece, readAhead), make(chan []byte, readAhead)
	ctx, stop := context.WithCancel(c.ctx)
	ended := make(chan struct{})
	defer func() { stop(); <-ended }() // nobody reads r any more when deliver returns
	room := frameHead + int(min(largestFrame, max(0, size)+1))
	go func() {
		defer close(ended)
		for made := 0; ; made++ {
			var frame []byte
			if made < readAhead {
				frame = make([]byte, room)
			} else {
				select {
				case frame = <-free:
				case <-ctx.Done():
					return
				}
			}
			n, err := fill(r, frame[frameHead:])
			select {
			case pieces <- piece{frame[:frameHead+n], err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	for {
		var p piece
		select {
		case p = <-pieces:
		case <-ctx.Done():
			return ctx.Err()
		}
		if len(p.frame) > frameHead {
			if err := c.write(seal(content, p.frame)); err != nil {
				return err
			}
		}
		switch {
		case p.err == io.EOF:
			return c.write(seal(whole, make([]byte, frameHead)))
		case p.err != nil:
			return p.err
		}
		free <- p.frame[:room]
	}
}

// fill reads until p is full, or up to an error, which is io.EOF only at the end of r.
func fill(r io.Reader, p []byte) (n int, err error) {
	for n < len(p) && err == nil {
		var more int
		more, err = r.Read(p[n:])
		n += more
	}
	return n, err
}
