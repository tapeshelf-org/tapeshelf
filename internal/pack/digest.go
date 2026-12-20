package pack

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// plan returns what reader is going to read from an offset on, if every header is as expected: the
// headers of each entry, its content, and what lies between them. It ends where reader would open the
// pack again.
func (r *reader) plan(at int64) (ranges []tape.Range) {
	add := func(to int64, content bool) {
		ranges = append(ranges, tape.Range{Path: r.name, Offset: at, Length: to - at, Content: content})
		at = to
	}
	for i, e := range r.entries[r.next:] {
		if r.misplaced(e) != nil {
			continue
		}
		if i > 0 {
			if !near(at, e.Offset-headersSize(e.Name)) {
				break
			}
			if from := e.Offset - mostFront; from > at {
				add(from, false)
			}
		}
		add(e.Offset, true)
		add(e.Offset+e.Size, false)
	}
	return ranges
}

// digested is a pack that the volume reads and hashes by itself. It gets the whole plan at once, so
// that the tape does not wait for the answers.
type digested struct {
	plan    []tape.Range // that nobody has asked for yet
	results chan tape.Digest
	cancel  context.CancelFunc
	err     error // of the whole call, when results is closed
}

// answersAhead is how many answers can wait here. The volume itself holds more.
const answersAhead = 100

func digest(ctx context.Context, v tape.Digester, plan []tape.Range) *digested {
	ctx, cancel := context.WithCancel(ctx)
	d := &digested{plan: plan, results: make(chan tape.Digest, answersAhead), cancel: cancel}
	go func() {
		defer close(d.results)
		d.err = v.Digest(ctx, plan, nil, func(_ tape.Range, one tape.Digest) error {
			select {
			case d.results <- one:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()
	return d
}

// close returns when the volume is free.
func (d *digested) close() {
	d.cancel()
	for range d.results {
	}
}

// take returns the next answer. Its Err can also be that of the whole call.
func (d *digested) take() tape.Digest {
	one, ok := <-d.results
	if !ok {
		if d.err == nil {
			d.err = errors.New("the volume has not read everything")
		}
		return tape.Digest{Err: d.err}
	}
	d.plan = d.plan[1:]
	return one
}

// reaches is false if something is not as it was planned. Then the volume gets another plan.
func (d *digested) reaches(to, front int64) bool {
	for _, r := range d.plan {
		if r.Offset == to && r.Content {
			return r.Offset+r.Length == front
		}
		if r.Offset > to {
			break
		}
	}
	return false
}

func (d *digested) skip(n int64) (passed int64, err error) {
	for passed < n || len(d.plan) > 0 && !d.plan[0].Content {
		one := d.take()
		if passed += one.Size; one.Err != nil {
			return passed, one.Err
		}
	}
	return passed, nil
}

func (d *digested) read(p []byte) (int, error) {
	one := d.take()
	return copy(p, one.Content), one.Err
}

func (d *digested) content(_ io.Writer, _ int64) (n int64, sum [sha256.Size]byte, err error) {
	one := d.take()
	return one.Size, one.SHA256, one.Err
}
