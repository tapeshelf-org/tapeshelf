package pipeline

import (
	"context"
	"errors"
	"iter"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// digestReader takes the place of tapeReader if the volume reads and hashes by itself. Its pieces have
// no data, and everything behind it works as with data. A piece still takes a block: that limits how
// many are on the way, and costs no memory, because nobody writes to it.
type digestReader struct {
	reader
	ctx    context.Context
	volume tape.Digester
}

// errNoAnswer means that a volume does not keep to the contract of tape.Digester. Nobody may take a file
// for checked then.
var errNoAnswer = errors.New("the volume does not say what it has read of the file")

// digestAtOnce is how many files the volume gets in one call. Between two calls, the tape has only
// what the drive itself reads ahead.
const digestAtOnce = 1000

func (r *digestReader) run(files iter.Seq[Expected]) {
	defer func() { r.f.release(r.block) }()
	var some []Expected
	for e := range files {
		if some = append(some, e); len(some) == digestAtOnce {
			if err := r.files(some); err != nil {
				return
			}
			some = nil
		}
	}
	if len(some) > 0 {
		_ = r.files(some) // errGone is for this goroutine only
	}
}

func (r *digestReader) files(files []Expected) error {
	ranges := make([]tape.Range, len(files))
	for i, e := range files {
		ranges[i] = tape.Range{Path: e.Name, Length: r.length(e)}
	}
	next, i, so := 0, expectedItem(files[0]), int64(0)
	// push passes on that a file was read up to size.
	push := func(size int64, last bool) {
		if r.push(piece{item: i, size: size - so, first: so == 0, last: last}) {
			so = size
		}
	}
	err := r.volume.Digest(r.ctx, ranges, func(size int64) {
		if r.need() == nil {
			push(size, false)
		}
	}, func(of tape.Range, d tape.Digest) error {
		if err := r.need(); err != nil {
			return err
		}
		if next == len(files) || of.Path != files[next].Name {
			return errNoAnswer
		}
		e := files[next]
		switch {
		case d.Err != nil:
			_ = r.fail(i, d.Err)
		case d.Size != e.Size:
			_ = r.fail(i, wrongSize(e))
		default:
			i.sum, i.hashed = d.SHA256, true
			push(d.Size, true)
		}
		if next++; next < len(files) {
			i, so = expectedItem(files[next]), 0
		}
		return nil
	})
	if err == nil && next < len(files) {
		err = errNoAnswer
	}
	if err != nil {
		r.f.endWith(&TapeError{Name: i.Name, Err: err})
		return errGone
	}
	return nil
}

// length says how much of a file must be read. Of one that is too long, it is what tapeReader reads
// until it knows that, so both find the same places that cannot be read.
func (r *digestReader) length(e Expected) int64 {
	block := int64(r.f.o.Block)
	enough := (e.Size/block + 1) * block
	if f, err := r.volume.Stat(e.Name); err == nil && f.Size > enough {
		return enough
	}
	return tape.ToEnd
}
