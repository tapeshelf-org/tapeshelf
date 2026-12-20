package remote

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"math"
	"net/http"
	"time"
	"unicode/utf8"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// This file has both sides of Digest: the Agent reads and hashes, and only hashes travel. The request
// has all ranges, in as many frames as they need, and then the end. The answer has a digestFrame for
// each range, and others in between that only say how far the tape is. The Agent does not know what
// the hashes should be.

// The limits of one call. Digest makes another one if there are more ranges.
const (
	mostRanges  = 100_000
	mostRequest = 8 << 20 // bytes
	longestPath = 4096    // no volume has a longer one, see tape.ValidatePath
)

// wireRange is a tape.Range. A pack can have very many, so a path that is the one before is left out.
type wireRange struct {
	Path    string `json:"p,omitempty"`
	Offset  int64  `json:"o,omitempty"`
	Length  int64  `json:"l,omitempty"`
	Content bool   `json:"c,omitempty"`
}

// digestArguments is a part of the ranges.
type digestArguments []wireRange

// digestFrame is what came of a range. Content is in a frame of its own in front of it.
type digestFrame struct {
	Size  int64      `json:"b,omitempty"`
	Hash  []byte     `json:"h,omitempty"`
	More  bool       `json:"m,omitempty"` // the range goes on, and Size is how much was read so far
	Error *wireError `json:"e,omitempty"`
}

// digestRequest returns the frames for the first ranges, and how many these are.
func digestRequest(ranges []tape.Range) (frames []byte, n int, err error) {
	payload := func() []byte { return append(make([]byte, frameHead, 1<<10), '[') }
	frame, path := payload(), ""
	for ; n < min(len(ranges), mostRanges) && len(frames) < mostRequest-2*mostArguments; n++ {
		r := ranges[n]
		w := wireRange{r.Path, r.Offset, r.Length, r.Content}
		if n > 0 && r.Path == path {
			w.Path = ""
		}
		path = r.Path
		text, err := json.Marshal(w)
		if err != nil {
			return nil, 0, err
		}
		if len(frame)-frameHead+len(text)+2 > mostArguments { // with a comma and the end
			frames = append(frames, seal(arguments, append(frame, ']'))...)
			frame = payload()
		}
		if frame[len(frame)-1] != '[' {
			frame = append(frame, ',')
		}
		frame = append(frame, text...)
	}
	frames = append(frames, seal(arguments, append(frame, ']'))...)
	return append(frames, seal(whole, make([]byte, frameHead))...), n, nil
}

// ranges reads such a request.
func (c *call) ranges() ([]tape.Range, error) {
	var ranges []tape.Range
	for size, path := 0, ""; ; {
		kind, payload, err := c.in.next(mostArguments)
		switch {
		case errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF):
			return nil, cmp.Or(c.ctx.Err(), fmt.Errorf("%w: ranges without their end", errDamaged))
		case err != nil:
			return nil, err
		case kind == whole:
			return ranges, nil
		case kind != arguments:
			return nil, fmt.Errorf("%w: a frame %q in place of ranges", errDamaged, kind)
		}
		var part digestArguments
		if err := decode(payload, &part); err != nil {
			return nil, err
		}
		if size += len(payload); size > mostRequest || len(ranges)+len(part) > mostRanges {
			return nil, fmt.Errorf("%w: too many ranges", errDamaged)
		}
		for _, w := range part {
			path = cmp.Or(w.Path, path)
			r := tape.Range{Path: path, Offset: w.Offset, Length: w.Length, Content: w.Content}
			if unusable(r) != nil {
				return nil, fmt.Errorf("%w: a range %+v", errDamaged, w)
			}
			ranges = append(ranges, r)
		}
	}
}

// unusable says why a range cannot be asked for, or returns nil.
func unusable(r tape.Range) error {
	switch {
	case r.Path == "", !utf8.ValidString(r.Path), len(r.Path) > longestPath: // it would arrive as another one, or not at all
		return missing(r.Path)
	case r.Offset < 0, r.Length < tape.ToEnd, r.Length > math.MaxInt64-r.Offset, r.Content && (r.Length < 0 || r.Length > tape.MostContent):
		return fmt.Errorf("%s: bytes %d+%d cannot be read", r.Path, r.Offset, r.Length)
	}
	return nil
}

// following returns how many of the ranges behind the first one follow it without a gap.
func following(ranges []tape.Range) int {
	n := 0
	for n+1 < len(ranges) && ranges[n+1].Follows(ranges[n]) {
		n++
	}
	return n
}

// digestAhead is how many blocks of 1 MiB can wait for their hash, so that the tape goes on while the
// hash or the network takes a moment. They are made only when they are needed.
const digestAhead = 64

// block is a part of what the tape has for ranges that follow each other.
type block struct {
	data []byte
	buf  []byte // data is the beginning of it
	// closed means that the file could not even be opened. err ends the ranges in any case, and end says
	// that the file ends here.
	closed, end bool
	err         error
}

// digest is the side of the Agent. One goroutine reads the tape, and this one hashes and answers.
func (v *mounted) digest(c *call) error {
	ranges, err := c.ranges()
	if err != nil {
		return err
	}
	ctx, stop := context.WithCancel(c.ctx)
	a := &ahead{ctx: ctx, v: v, blocks: make(chan block, digestAhead), free: make(chan []byte, digestAhead)}
	go a.run(ranges)
	defer func() { // nobody reads the tape any more when digest returns
		stop()
		for range a.blocks {
		}
	}()
	d := &digesting{c: c, ranges: ranges, hash: sha256.New(), said: time.Now(), sent: time.Now()}
	for len(d.ranges) > 0 {
		var b block
		var ok bool
		select {
		case b, ok = <-a.blocks:
		default:
			if err := d.flush(); err != nil {
				return err
			}
			b, ok = <-a.blocks
		}
		if err := c.ctx.Err(); err != nil {
			return err
		}
		if !ok {
			return errors.New("the ranges have ended too early")
		}
		if err := d.take(b); err != nil {
			return err
		}
		if b.buf != nil {
			a.free <- b.buf // it has room for all
		}
	}
	return nil
}

// ahead reads the ranges from the tape.
type ahead struct {
	ctx    context.Context
	v      *mounted
	blocks chan block
	free   chan []byte
	made   int
}

func (a *ahead) run(ranges []tape.Range) {
	defer close(a.blocks)
	for len(ranges) > 0 {
		n := 1 + following(ranges)
		if err := a.together(ranges[0], ranges[n-1]); a.ctx.Err() != nil || tape.IsFinal(err) {
			return
		}
		ranges = ranges[n:]
	}
}

// room returns a block to fill, or nil at the end of the context.
func (a *ahead) room() []byte {
	select {
	case buf := <-a.free:
		return buf
	default:
	}
	if a.made < digestAhead {
		a.made++
		return make([]byte, largestFrame)
	}
	select {
	case buf := <-a.free:
		return buf
	case <-a.ctx.Done():
		return nil
	}
}

func (a *ahead) give(b block) {
	select {
	case a.blocks <- b:
	case <-a.ctx.Done():
	}
}

// together reads everything from the first range to the last one. It returns the error that it has
// given to the other side.
func (a *ahead) together(first, last tape.Range) error {
	left := last.Length
	if left != tape.ToEnd {
		left += last.Offset - first.Offset
	}
	in, err := a.v.read(a.ctx, first.Path, first.Offset, left)
	if err != nil {
		a.give(block{closed: true, err: err})
		return err
	}
	defer in.Close() // everything was read, or Read has said why not
	for first := true; first || left != 0; first = false {
		buf := a.room()
		if buf == nil {
			return a.ctx.Err()
		}
		part := buf
		if left >= 0 {
			part = buf[:min(left, largestFrame)]
		}
		n, err := fill(in, part)
		b := block{data: part[:n], buf: buf, err: err}
		switch {
		case left >= 0 && n == len(part):
			left -= int64(n)
			b.err = nil // whatever it is, everything is there
		case err == io.EOF && left < 0:
			left, b.end, b.err = 0, true, nil
		case err == io.EOF:
			b.err = io.ErrUnexpectedEOF
		}
		if a.give(b); b.err != nil {
			return b.err
		}
	}
	return nil
}

// digesting makes the answer.
type digesting struct {
	c      *call
	ranges []tape.Range // that have no answer yet
	got    int64        // of the first one
	hash   hash.Hash
	bytes  []byte    // if it wants them
	said   time.Time // when the last frame was made
	// waits means that some were not sent yet, and sent is when the others were.
	waits bool
	sent  time.Time
}

// take adds a block to the first ranges.
func (d *digesting) take(b block) error {
	data := b.data
	for !b.closed {
		r := d.ranges[0]
		part := data
		if r.Length >= 0 {
			part = data[:min(int64(len(data)), r.Length-d.got)]
		}
		data = data[len(part):]
		d.got += int64(len(part))
		if r.Content {
			d.bytes = append(d.bytes, part...)
		} else {
			d.hash.Write(part)
		}
		if r.Length >= 0 && d.got < r.Length || r.Length < 0 && !b.end {
			break
		}
		goesOn := len(d.ranges) > 1 && d.ranges[1].Follows(r)
		if err := d.answer(nil); err != nil {
			return err
		}
		if !goesOn {
			return nil
		}
	}
	switch {
	case b.err == nil:
		if time.Since(d.said) < d.c.s.a.watch {
			return nil
		}
		return d.write(digestFrame{Size: d.got, More: true})
	case d.c.ctx.Err() != nil:
		return d.c.ctx.Err()
	case tape.IsFinal(b.err):
		return b.err
	}
	behind := following(d.ranges)
	if err := d.answer(b.err); err != nil {
		return err
	}
	d.ranges = d.ranges[behind:]
	return nil
}

// answer says what came of the first range.
func (d *digesting) answer(err error) error {
	f := digestFrame{Size: d.got, Error: encodeError(err)}
	switch {
	case d.ranges[0].Content:
		if len(d.bytes) > 0 {
			if _, err := d.c.w.Write(seal(content, append(make([]byte, frameHead, frameHead+len(d.bytes)), d.bytes...))); err != nil {
				return err
			}
		}
	case err == nil:
		f.Hash = d.hash.Sum(nil)
	}
	d.ranges, d.got, d.bytes = d.ranges[1:], 0, d.bytes[:0]
	d.hash.Reset()
	return d.write(f)
}

// write makes a frame. It is sent together with the next ones, but soon.
func (d *digesting) write(f digestFrame) error {
	frame, err := message(digested, f)
	if err != nil {
		return err
	}
	if _, err := d.c.w.Write(frame); err != nil {
		return err
	}
	d.said, d.waits = time.Now(), true
	if time.Since(d.sent) < d.c.s.a.watch {
		return nil
	}
	return d.flush()
}

func (d *digesting) flush() error {
	if !d.waits {
		return nil
	}
	d.waits, d.sent = false, time.Now()
	return http.NewResponseController(d.c.w).Flush()
}

var _ tape.Digester = (*volume)(nil)

// Digest implements tape.Digester.
func (v *volume) Digest(ctx context.Context, ranges []tape.Range, read func(int64), done func(tape.Range, tape.Digest) error) error {
	if err := v.reserve(); err != nil {
		return err
	}
	defer v.release()
	for len(ranges) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		usable := 0
		for usable < len(ranges) && unusable(ranges[usable]) == nil {
			usable++
		}
		if usable == 0 {
			if err := done(ranges[0], tape.Digest{Err: unusable(ranges[0])}); err != nil {
				return err
			}
			ranges = ranges[1+following(ranges):]
			continue
		}
		rest, err := v.digest(ctx, ranges[:usable], ranges, read, done)
		if err != nil {
			return err
		}
		ranges = rest
	}
	return ctx.Err()
}

// digest makes one call for the first of some ranges, and returns which of all are left.
func (v *volume) digest(ctx context.Context, some, all []tape.Range, read func(int64), done func(tape.Range, tape.Digest) error) ([]tape.Range, error) {
	request, n, err := digestRequest(some)
	if err != nil {
		return nil, err
	}
	k, err := v.c.start(v.path("digest"), request, nil)
	if err != nil {
		return nil, err
	}
	defer context.AfterFunc(ctx, k.cancel)()
	g := &digests{left: all, asked: n, read: read, done: done}
	for {
		kind, payload, err := k.in.next(largestFrame)
		if err != nil {
			return nil, cmp.Or(g.refused, v.c.fail(err))
		}
		if kind != content && kind != digested {
			end, err := k.asReply(kind, payload)
			switch {
			case g.refused != nil:
				return nil, g.refused
			case err != nil:
				return nil, err
			case ctx.Err() != nil:
				return nil, ctx.Err()
			case end.Error != nil:
				return nil, said(ctx, end.Error)
			case !end.End || g.asked > 0 || g.bytes != nil:
				return nil, v.c.fail(fmt.Errorf("%w: a check without its end", errDamaged))
			}
			return g.left, nil
		}
		if g.refused != nil || ctx.Err() != nil {
			continue // nobody wants it any more, and the Agent knows
		}
		if err := g.take(kind, payload); err != nil {
			return nil, v.c.fail(err)
		}
		if g.refused != nil {
			k.cancel()
		}
	}
}

// digests gets the answers of one call.
type digests struct {
	left  []tape.Range // without an answer
	asked int          // how many of them belong to the call
	read  func(int64)
	done  func(tape.Range, tape.Digest) error

	so      int64 // how much was read of the first one
	bytes   []byte
	refused error // of done
}

// take gets one frame. Its error means that the Agent does not say what it was asked.
func (g *digests) take(kind byte, payload []byte) error {
	if g.asked == 0 {
		return fmt.Errorf("%w: an answer that nobody has asked for", errDamaged)
	}
	r := g.left[0]
	if kind == content {
		if !r.Content || g.bytes != nil || len(payload) == 0 {
			return fmt.Errorf("%w: content of %s that nobody has asked for", errDamaged, r.Path)
		}
		g.bytes = append([]byte(nil), payload...) // next uses payload again
		return nil
	}
	var f digestFrame
	if err := decode(payload, &f); err != nil {
		return err
	}
	complete := f.Error == nil && !f.More
	switch {
	case f.Size < g.so,
		r.Length >= 0 && (f.Size > r.Length || complete && f.Size != r.Length),
		f.More && (f.Error != nil || g.bytes != nil),
		!f.More && r.Content && int64(len(g.bytes)) != f.Size,
		complete && !r.Content && len(f.Hash) != sha256.Size:
		return fmt.Errorf("%w: %d bytes of %s from %d on, where %d were asked for", errDamaged, f.Size, r.Path, r.Offset, r.Length)
	}
	if f.More {
		if g.so = f.Size; g.read != nil {
			g.read(f.Size)
		}
		return nil
	}
	d := tape.Digest{Size: f.Size, Content: g.bytes, Err: f.Error.decode()}
	if complete && !r.Content {
		d.SHA256 = [sha256.Size]byte(f.Hash)
	}
	n := 1
	if f.Error != nil {
		n += following(g.left)
	}
	g.left, g.asked, g.so, g.bytes = g.left[n:], max(0, g.asked-n), 0, nil
	g.refused = g.done(r, d)
	return nil
}
