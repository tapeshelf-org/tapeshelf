package remote

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// volume is a mounted volume for the main program.
type volume struct {
	c      *Connection
	number int64
	info   tape.VolumeInfo
	*mirror
	done chan struct{} // closed when the Agent has unmounted it, or the connection has ended

	state sync.Mutex
	busy  bool // a file is open, or a method runs
	over  bool // after Unmount or Leave
	left  bool // after Leave
}

var _ tape.Volume = (*volume)(nil)

func newVolume(c *Connection, m mountedVolume) *volume {
	return &volume{c: c, number: m.Number, info: m.Info, mirror: newMirror(), done: make(chan struct{})}
}

// follow takes over the changes until the call that has mounted the volume ends.
func (v *volume) follow(k *running) {
	defer close(v.done)
	for {
		kind, payload, err := k.in.next(largestFrame)
		if err == nil && kind == change {
			var next volumeChange
			if err = decode(payload, &next); err == nil {
				err = v.apply(next)
			}
			if err == nil {
				continue
			}
		}
		if err == nil {
			var end replyFrame
			if end, err = k.asReply(kind, payload); err == nil && end.Error != nil {
				err = said(context.Background(), end.Error)
			} else if err == nil {
				err = fmt.Errorf("the computer with the drive has unmounted the tape: %w", tape.ErrDriveGone)
			}
		} else {
			err = v.c.fail(err)
		}
		v.end(err)
		return
	}
}

// complete waits for the first list of the files.
func (v *volume) complete() error { return v.wait(func() bool { return v.ready }) }

// await waits for the changes that a call has made.
func (v *volume) await(seen int64) error { return v.wait(func() bool { return v.seen >= seen }) }

// reserve gives the volume to a method that uses the tape. The caller gives it back with release.
func (v *volume) reserve() error {
	v.state.Lock()
	defer v.state.Unlock()
	switch {
	case v.over:
		return tape.ErrUnmounted
	case v.c.Err() != nil:
		return v.c.Err()
	case v.busy:
		return tape.ErrBusy
	}
	v.busy = true
	return nil
}

func (v *volume) release() {
	v.state.Lock()
	defer v.state.Unlock()
	v.busy = false
}

func (v *volume) finish() {
	v.state.Lock()
	defer v.state.Unlock()
	v.over = true
}

// readable returns why nothing can be read any more, or nil.
func (v *volume) readable() error {
	v.state.Lock()
	over := v.over
	v.state.Unlock()
	if over {
		return tape.ErrUnmounted
	}
	if err := v.c.Err(); err != nil {
		return err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.lost != nil {
		return v.lost
	}
	return v.ended
}

func (v *volume) path(method string) string {
	return fmt.Sprintf("/volumes/%d/%s", v.number, method)
}

// call makes a call and waits for what it has changed. What cannot be seen counts as not done.
func (v *volume) call(ctx context.Context, method string, args, value any) error {
	seen, err := v.c.run(ctx, v.path(method), args, value, nil)
	if lost := v.await(seen); err == nil {
		err = lost
	}
	return err
}

// do is call for a method that needs the volume for itself.
func (v *volume) do(ctx context.Context, method string, args, value any) error {
	if err := v.reserve(); err != nil {
		return err
	}
	defer v.release()
	return v.call(ctx, method, args, value)
}

func (v *volume) Info() tape.VolumeInfo { return v.info }

func (v *volume) Usage() (tape.Usage, error) {
	if err := v.readable(); err != nil {
		return tape.Usage{}, err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.unknown != nil {
		return tape.Usage{}, v.unknown
	}
	return v.usage, nil
}

func (v *volume) List(ctx context.Context) ([]tape.File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := v.readable(); err != nil {
		return nil, err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.files.all(), nil
}

func (v *volume) Stat(path string) (tape.File, error) {
	if err := v.readable(); err != nil {
		return tape.File{}, err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if i, ok := v.files.at[path]; ok {
		return v.files.files[i], nil
	}
	return tape.File{}, missing(path)
}

func missing(path string) error { return fmt.Errorf("%s: %w", path, fs.ErrNotExist) }

func (v *volume) Open(ctx context.Context, path string, offset, length int64) (io.ReadCloser, error) {
	if err := v.reserve(); err != nil {
		return nil, err
	}
	r, err := v.open(ctx, path, offset, length)
	if err != nil {
		v.release()
		return nil, err
	}
	return r, nil
}

func (v *volume) open(ctx context.Context, path string, offset, length int64) (*reader, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !utf8.ValidString(path) { // it would arrive as another one
		return nil, missing(path)
	}
	k, err := v.c.start(v.path("open"), openArguments{path, offset, length}, nil)
	if err != nil {
		return nil, err
	}
	r := &reader{v: v, k: k, ctx: ctx, unwatch: context.AfterFunc(ctx, k.cancel)}
	first, err := k.reply()
	if err == nil && first.End {
		err = said(ctx, first.Error)
		if first.Error == nil {
			err = v.c.fail(fmt.Errorf("%w: a file that is not open", errDamaged))
		}
	}
	if err != nil {
		r.unwatch()
		return nil, err
	}
	return r, nil
}

func (v *volume) Remove(path string) error {
	if !utf8.ValidString(path) {
		return missing(path)
	}
	return v.do(context.Background(), "remove", pathArguments{path}, nil)
}

func (v *volume) Rename(from, to string) error {
	if err := tape.ValidatePath(to); err != nil {
		return err
	}
	if !utf8.ValidString(from) {
		return missing(from)
	}
	return v.do(context.Background(), "rename", renameArguments{from, to}, nil)
}

func (v *volume) Sync() error { return v.do(context.Background(), "sync", nil, nil) }

func (v *volume) SetLabel(text string) error {
	return v.do(context.Background(), "label", labelArguments{tape.FitLabel(text)}, nil)
}

func (v *volume) Unmount() error {
	switch err := v.reserve(); {
	case errors.Is(err, tape.ErrUnmounted):
		return nil
	case errors.Is(err, tape.ErrDriveGone):
		v.finish()
		return err
	case err != nil:
		return err
	}
	defer v.release()
	err := v.call(context.Background(), "unmount", nil, nil)
	if !errors.Is(err, tape.ErrBusy) {
		v.finish()
	}
	return err
}

// spooledVolume is a volume with a spool.
type spooledVolume struct{ *volume }

var _ tape.Spooled = spooledVolume{}

func (v spooledVolume) Begin(ctx context.Context, key string, o tape.SpoolOptions) error {
	return v.do(ctx, "begin", beginArguments{key, o}, nil)
}

func (v spooledVolume) Mark() (m tape.Mark, err error) {
	err = v.do(context.Background(), "mark", nil, &m)
	return m, err
}

func (v spooledVolume) Drain(ctx context.Context) error { return v.do(ctx, "drain", nil, nil) }

func (v spooledVolume) Spool() tape.SpoolState {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.spool
}

// Stop implements tape.Spooled. After Leave, the Agent still has the volume until it is unmounted.
func (v spooledVolume) Stop(ctx context.Context) error {
	v.state.Lock()
	left := v.left
	v.state.Unlock()
	if left {
		return v.call(ctx, "stop", nil, nil)
	}
	return v.do(ctx, "stop", nil, nil)
}

func (v spooledVolume) Leave() error {
	switch err := v.reserve(); {
	case errors.Is(err, tape.ErrUnmounted):
		return nil
	case errors.Is(err, tape.ErrDriveGone): // the Agent does the same by itself
		v.finish()
		return nil
	case err != nil:
		return err
	}
	defer v.release()
	if err := v.call(context.Background(), "leave", nil, nil); err != nil {
		return err
	}
	v.state.Lock()
	defer v.state.Unlock()
	v.over, v.left = true, true
	return nil
}

func (v spooledVolume) Done() <-chan struct{} { return v.done }

// upload is the body of the request for a new file. Write waits until everything is on its way,
// which takes as long as the Agent needs to make room.
type upload struct {
	first []byte // the arguments

	mu     sync.Mutex
	moved  *sync.Cond
	data   []byte
	taken  bool // all of data
	end    bool
	failed error // of Write
	closed bool  // nobody reads any more
}

func newUpload() *upload {
	u := &upload{}
	u.moved = sync.NewCond(&u.mu)
	return u
}

// Read is for net/http.
func (u *upload) Read(p []byte) (int, error) {
	if len(u.first) > 0 {
		n := copy(p, u.first)
		u.first = u.first[n:]
		return n, nil
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	for len(u.data) == 0 && !u.end && !u.closed {
		u.moved.Wait()
	}
	switch {
	case u.closed:
		return 0, fs.ErrClosed
	case len(u.data) == 0:
		return 0, io.EOF
	}
	n := copy(p, u.data)
	if u.data = u.data[n:]; len(u.data) == 0 {
		u.taken = true
		u.moved.Broadcast()
	}
	return n, nil
}

// Close is for net/http, when the answer is complete or the connection has ended.
func (u *upload) Close() error {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.closed, u.data = true, nil
	u.moved.Broadcast()
	return nil
}

// send returns when net/http has taken p. After that, the Agent may have answered already, and the
// answer says more than this error could, so there is none.
func (u *upload) send(p []byte) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.taken = false
	if u.failed == nil && !u.closed {
		u.data = p
		u.moved.Broadcast()
	}
	for u.failed == nil && !u.closed && !u.taken {
		u.moved.Wait()
	}
	switch {
	case u.taken:
		return nil
	case u.failed == nil:
		return errClosed
	}
	return u.failed
}

// giveUp lets send return. The request stays, because the Agent has to answer.
func (u *upload) giveUp(err error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.failed == nil {
		u.failed, u.data = err, nil
	}
	u.moved.Broadcast()
}

func (u *upload) complete() {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.end = true
	u.moved.Broadcast()
}

// writer is a new file. It collects pieces and sends them.
type writer struct {
	v       *volume
	k       *running
	ctx     context.Context
	unwatch func() bool
	up      *upload
	piece   []byte // with room for its head

	answered chan struct{} // closed when the two below are set
	answer   replyFrame
	broken   error // the connection

	done bool
	err  error // the first one; it stays
}

func (v *volume) Create(ctx context.Context, path string, modTime time.Time) (tape.FileWriter, error) {
	if err := tape.ValidatePath(path); err != nil {
		return nil, err
	}
	if err := v.reserve(); err != nil {
		return nil, err
	}
	w, err := v.create(ctx, path, modTime)
	if err != nil {
		v.release()
		return nil, err
	}
	return w, nil
}

func (v *volume) create(ctx context.Context, path string, modTime time.Time) (*writer, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	w := &writer{v: v, ctx: ctx, up: newUpload(), answered: make(chan struct{})}
	var err error
	if w.k, err = v.c.start(v.path("create"), createArguments{path, stampOf(modTime)}, w.up); err != nil {
		w.up.Close()
		return nil, err
	}
	w.unwatch = context.AfterFunc(ctx, w.cancel)
	first, err := w.k.reply()
	if err == nil && first.End {
		if err = said(ctx, first.Error); first.Error == nil {
			err = v.c.fail(fmt.Errorf("%w: a file that nobody has begun", errDamaged))
		} else if lost := v.await(first.Seen); lost != nil {
			err = errors.Join(err, lost)
		}
	}
	if err != nil {
		w.unwatch()
		return nil, err
	}
	go w.receive()
	return w, nil
}

// receive waits for the answer, which comes before the end of the file if something is wrong.
func (w *writer) receive() {
	defer close(w.answered)
	if w.answer, w.broken = w.k.reply(); w.broken == nil && !w.answer.End {
		w.broken = w.v.c.fail(fmt.Errorf("%w: a file is open twice", errDamaged))
	}
	w.up.giveUp(errClosed)
}

// cancel lets the Agent drop the file.
func (w *writer) cancel() {
	w.up.giveUp(errClosed)
	w.k.cancel()
}

func (w *writer) Write(p []byte) (int, error) {
	if w.done {
		if w.err == nil {
			return 0, fs.ErrClosed
		}
		return 0, w.err
	}
	n := 0
	for n < len(p) {
		if w.piece == nil {
			w.piece = make([]byte, frameHead, frameHead+min(largestFrame, max(64<<10, len(p))))
		}
		if len(w.piece) == cap(w.piece) && cap(w.piece) < frameHead+largestFrame { // a large file after all
			w.piece = append(make([]byte, 0, frameHead+largestFrame), w.piece...)
		}
		part := p[n:min(len(p), n+cap(w.piece)-len(w.piece))]
		w.piece = append(w.piece, part...)
		n += len(part)
		if len(w.piece) == frameHead+largestFrame {
			if !w.send() {
				return n, w.drop(nil)
			}
		}
	}
	// What went wrong meanwhile ends the file now, and not only when the next piece is full.
	select {
	case <-w.answered:
		return n, w.drop(nil)
	default:
	}
	if err := w.v.readable(); err != nil || w.ctx.Err() != nil {
		return n, w.drop(err)
	}
	return n, nil
}

// send sends the piece, and reports whether the file goes on.
func (w *writer) send() bool {
	if len(w.piece) > frameHead {
		began := time.Now()
		if w.up.send(seal(content, w.piece)) != nil {
			return false
		}
		w.v.c.sent(len(w.piece)-frameHead, time.Since(began))
	}
	w.piece = w.piece[:min(frameHead, len(w.piece))]
	return true
}

func (w *writer) Close() error {
	if w.done {
		return w.err
	}
	if w.ctx.Err() != nil || !w.send() || w.up.send(seal(whole, make([]byte, frameHead))) != nil {
		return w.drop(nil)
	}
	w.up.complete()
	return w.end(nil)
}

func (w *writer) Abort() {
	if !w.done {
		_ = w.drop(errors.New("the file was aborted"))
	}
}

// drop lets the Agent drop the file, if it has not done so, and returns why.
func (w *writer) drop(why error) error {
	w.cancel()
	if err := w.end(why); err != nil {
		return err
	}
	// The Agent says that the file is complete, and it never got the end of it.
	w.err = w.v.c.fail(fmt.Errorf("%w: a file is complete that was not sent", errDamaged))
	return w.err
}

// end waits for the answer. why is what the caller hears if the file was dropped because of that.
func (w *writer) end(why error) error {
	<-w.answered
	w.unwatch()
	w.done, w.piece = true, nil
	switch {
	case w.broken != nil:
		w.err = w.broken
	default:
		lost := w.v.await(w.answer.Seen)
		if w.answer.Error != nil {
			w.err = said(w.ctx, w.answer.Error)
			if why != nil && w.ctx.Err() == nil && errors.Is(w.answer.Error.decode(), context.Canceled) {
				w.err = why
			}
		} else {
			w.err = lost
		}
	}
	w.v.release()
	return w.err
}

// reader reads a range of a file.
type reader struct {
	v       *volume
	k       *running
	ctx     context.Context
	unwatch func() bool
	rest    []byte // of the last piece
	err     error  // the end of the file, or the first error
	over    bool   // the Agent has answered
	closed  bool
	failure error // of Close, after the end of the file
}

func (r *reader) Read(p []byte) (int, error) {
	if r.closed {
		return 0, fs.ErrClosed
	}
	if r.err == nil || r.err == io.EOF {
		if err := r.ctx.Err(); err != nil {
			r.err = err
		}
	}
	if len(p) == 0 {
		return 0, nil
	}
	for len(r.rest) == 0 && r.err == nil {
		r.next()
	}
	if r.err != nil && (len(r.rest) == 0 || r.err != io.EOF) {
		return 0, r.err
	}
	n := copy(p, r.rest)
	r.rest = r.rest[n:]
	return n, nil
}

// next takes the next frame.
func (r *reader) next() {
	kind, payload, err := r.k.in.next(largestFrame)
	switch {
	case err != nil:
		r.over, r.err = true, r.v.c.fail(err)
	case kind == content:
		r.rest = payload
	case kind == whole:
		r.err = io.EOF
	default:
		end, err := r.k.asReply(kind, payload)
		if r.over = true; err == nil {
			err = said(r.ctx, end.Error)
			if end.Error == nil && r.err != io.EOF {
				err = r.v.c.fail(fmt.Errorf("%w: a file without its end", errDamaged))
			}
			if r.err == io.EOF {
				r.failure = err
				return
			}
		}
		r.err = err
	}
}

func (r *reader) Close() error {
	if r.closed {
		return nil
	}
	r.closed = true
	complete := r.err == io.EOF
	if !complete && !r.over {
		r.k.cancel()
	}
	for !r.over {
		r.next()
	}
	r.unwatch()
	r.v.release()
	if !complete {
		return nil // Read has said why
	}
	return r.failure
}
