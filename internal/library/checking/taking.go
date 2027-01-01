package checking

import (
	"context"
	"errors"
	"io"

	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/pack"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// This file is for a job that copies a tape. It has to read all of it and to compare every file
// with the catalog, which is what a check does. So it is one, and gets the content besides.

// Taker is another kind of job that keeps what a check reads. Nothing of it is called twice at
// the same time.
type Taker interface {
	// Save stores the checkpoint of the job, which has the State, and what also does in the same
	// transaction. Files that it counts as read were taken before.
	Save(also func(context.Context, *gen.Queries) error) error
	// To returns where the content of a file goes. A file can come a second time, from its
	// beginning, also after an error.
	To(tape.File) (io.Writer, error)
	// Taken is called after the last byte of a file, also for one that To was not asked for. With
	// an error, the file is not the one that was written, or it did not come as a whole.
	Taken(id int64, f tape.File, err error) error
	// Volume reads the file that To has got last, so that the files in a pack can be compared
	// there. It is nil if nobody can read that any more. Then they are compared on the way.
	Volume() pack.Volume
}

// Ender is a Taker that may do without a tape that has no end of data. NoEnd is called before anything is read
// from such a tape, also if that turns out only when it is in the drive. Its error ends Take.
type Ender interface {
	NoEnd(t library.Tape) error
}

// Beside is a Taker for TakeBeside.
type Beside interface {
	Taker
	// Opened gets the files on the tape before the first of them comes.
	Opened(ctx context.Context, files []tape.File) error
	// Tells reports whether the job itself says how far it is. Otherwise the check does.
	Tells() bool
}

// Take reads and compares a tape as a check does, and gives its content to t. done is true if
// that is complete, and then s has the result, which the library has too: a tape with something
// that cannot be read is suspect from now on, and the problem is open. Otherwise the job has to
// do what the outcome says.
//
// Only what was read back once is taken, and only what the catalog knows.
func (k *Kind) Take(ctx context.Context, run *job.Run, number string, s *State, t Taker) (out job.Outcome, done bool, err error) {
	w := &work{Kind: k, run: run, drive: run.Drive(), c: s, taker: t}
	out, done, err = w.check(ctx, number)
	out, err = w.explain(ctx, out, err)
	return out, done && err == nil, err
}

// TakeBeside is Take in another drive than that of the job, at the same time as the job writes what
// comes to a tape in its own one. t must be safe for that. Half of the memory of the settings is
// left to the job.
func (k *Kind) TakeBeside(ctx context.Context, run *job.Run, drive tape.Drive, number string, s *State, t Beside) (out job.Outcome, done bool, err error) {
	w := &work{Kind: k, run: run, drive: drive, c: s, taker: t, beside: t}
	out, done, err = w.check(ctx, number)
	out, err = w.explain(ctx, out, err)
	return out, done && err == nil, err
}

// Use is UseIn for the drive of the job.
func (k *Kind) Use(ctx context.Context, run *job.Run, t library.Tape, s *State, save func(also func(context.Context, *gen.Queries) error) error, read func(tape.Volume) (job.Outcome, bool, error)) (out job.Outcome, done bool, err error) {
	return k.UseIn(ctx, run, run.Drive(), t, s, save, read)
}

// UseIn mounts a tape read-only for a job that needs only some of its files, and asks for it if it is
// not in the drive. s is a State for this tape only, which Look needs, and save stores it. read gets
// the volume, and says whether it is done. done is also true if the tape is the right one, but nothing
// on it can be read in this drive. Otherwise the job has to do what the outcome says.
func (k *Kind) UseIn(ctx context.Context, run *job.Run, drive tape.Drive, t library.Tape, s *State, save func(also func(context.Context, *gen.Queries) error) error, read func(tape.Volume) (job.Outcome, bool, error)) (out job.Outcome, done bool, err error) {
	w := &work{Kind: k, run: run, drive: drive, c: s, taker: saver{save: save}}
	if s.Tape != t.ID {
		*s = State{Tape: t.ID, Row: t.Row, UUID: t.UUID, Cartridge: t.Cartridge, Collection: t.Collection}
		err = w.save()
	}
	if err == nil {
		var v tape.Volume
		if v, done, out, err = w.open(ctx, t); v != nil {
			out, done, err = read(v)
			err = errors.Join(err, v.Unmount())
		}
	}
	out, err = w.explain(ctx, out, err)
	return out, done && err == nil, err
}

// saver is a Taker that gets nothing.
type saver struct {
	Taker
	save func(also func(context.Context, *gen.Queries) error) error
}

func (s saver) Save(also func(context.Context, *gen.Queries) error) error { return s.save(also) }

// tells reports whether the check says how far the job is.
func (w *work) tells() bool { return w.beside == nil || !w.beside.Tells() }

// errPack means that a pack did not come as a whole, although each file in it can be read.
var errPack = errors.New("the pack cannot be read in one piece")

func (r *reading) taken(e entry, err error) error {
	if r.taker == nil {
		return nil
	}
	return r.taker.Taken(e.ID, e.at, err)
}

// takePack takes a pack as it is, and compares the files in what has arrived. So the tape reads it
// only once. right is false if something is wrong, and then only the tape itself can say what.
func (r *reading) takePack(ctx context.Context, e entry, entries []pack.Entry) (right bool, err error) {
	to, err := r.taker.To(e.at)
	if err != nil {
		return false, err
	}
	var onTheWay *pack.Comparer
	if r.taker.Volume() == nil {
		onTheWay = pack.NewComparer(e.at.Path, entries)
		to = io.MultiWriter(to, onTheWay)
	}
	switch size, err := r.whole(ctx, to, e); {
	case err != nil && (ctx.Err() != nil || tape.IsFinal(err)):
		return false, err
	case errors.Is(err, errTo):
		return false, err
	case err != nil || size != e.Size:
		r.Log.WarnContext(ctx, "a pack does not come in one piece", "job", r.run.ID, "tape", r.c.Tape, "block", e.Block, "err", err)
		return false, nil
	}
	right = len(entries) > 0
	if onTheWay != nil {
		if err := onTheWay.Wrong(); err != nil || !right {
			r.Log.WarnContext(ctx, "a pack is not what was written", "job", r.run.ID, "tape", r.c.Tape, "block", e.Block, "err", err)
			return false, nil
		}
		return true, r.taken(e, nil)
	}
	err = pack.Read(ctx, r.taker.Volume(), e.at.Path, entries, nil, func(_ pack.Entry, err error) error {
		right = right && err == nil
		return nil
	})
	if err != nil || !right {
		return false, err
	}
	return true, r.taken(e, nil)
}

// errTo marks an error of the one who gets the content.
var errTo = errors.New("the content cannot be kept")

// whole copies a file on the tape, and returns how much that was.
func (r *reading) whole(ctx context.Context, to io.Writer, e entry) (size int64, err error) {
	in, err := r.v.Open(ctx, e.at.Path, 0, tape.ToEnd)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	for buffer := make([]byte, 1<<20); ; {
		n, err := io.ReadFull(in, buffer)
		if _, wrong := to.Write(buffer[:n]); wrong != nil {
			return size, errors.Join(errTo, wrong)
		}
		size += int64(n)
		r.show(r.before + size)
		switch {
		case err == io.EOF || err == io.ErrUnexpectedEOF:
			return size, nil
		case err != nil:
			return size, err
		case ctx.Err() != nil:
			return size, ctx.Err()
		}
	}
}
