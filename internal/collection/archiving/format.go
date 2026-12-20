package archiving

import (
	"context"
	"errors"
	"strings"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/ontape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/plan"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/blanktape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// tapesHere says what this drive can write, with the tape that is in it.
func (w *work) tapesHere(in *tape.Tape) collection.Tapes {
	info := w.drive.Info()
	role := drives.RoleAll
	for _, d := range w.Drives.List() {
		if d.Serial == info.Serial {
			role = d.Role
		}
	}
	t := collection.Tapes{New: info.Generation, Capacity: w.capacity, Append: func(g tape.Generation) bool {
		return role != drives.RoleNewVolumes && info.Generation.Writes(g)
	}}
	if in != nil && tape.Unfit(in, info) == "" {
		t.New = in.Generation
		if t.Capacity == 0 { // a test says it otherwise
			t.Capacity = plan.CapacityOf(in)
		}
	}
	return t
}

// needless returns an outcome if the job does not need a blank tape any more. It can have
// waited for weeks for this one. Otherwise it returns the plan for it.
func (w *work) needless(ctx context.Context, in *tape.Tape) (*collection.Planned, *job.Outcome, error) {
	if none, err := w.missing(ctx); none.is() || err != nil {
		out, err := w.orUnreachable(ctx, none, err)
		return nil, &out, err
	}
	planned, v, err := w.next(ctx, w.p, &w.c, w.tapesHere(in))
	switch {
	case err != nil:
		return nil, nil, err
	case v == nil && planned.Collection.State != collection.Stopped:
		out, err := w.nothing(planned)
		return nil, &out, err
	case v != nil && !v.New:
		// What is left goes on a volume that has a tape.
		w.c = w.c.again()
		return nil, new(job.End(job.StepPlan)), w.save(nil)
	}
	return planned, nil, nil
}

// ejected ejects a tape that the job must not format after all, and asks for another one.
func (w *work) ejected(why string, in *tape.Tape) (job.Outcome, error) {
	return blanktape.Wait(w.run, why+" It was ejected, and nothing was written to it.", &blanktape.Ejected{Tape: in, Number: w.numberOf(in)}, w.becomes()), w.drive.Eject()
}

func (w *work) format(ctx context.Context) (job.Outcome, error) {
	if w.c.Volume == 0 {
		return job.End(job.StepPlan), nil // the last call has decided to plan again
	}
	if w.c.UUID != "" {
		return w.describeNew(ctx)
	}
	in, err := tape.Inside(ctx, w.drive)
	if err != nil {
		return job.Outcome{}, err
	}
	if in != nil && w.c.Cartridge != "" && in.Cartridge == w.c.Cartridge {
		switch in.Content {
		case tape.ContentVolume:
			if in.Volume.Barcode == w.c.Barcode {
				// The last call has formatted it and could not store that.
				return w.formatted(ctx)
			}
		case tape.ContentOther:
			if blanktape.Answered(w.run) {
				break
			}
			// It looks like the last call, but another program may have used the tape since.
			// Nobody can tell, so it is like every tape that is not blank.
			if err := w.run.Log("Formatting the tape with the cartridge number %s was interrupted, so it is not blank any more.", in.Cartridge); err != nil {
				return job.Outcome{}, err
			}
		}
	}
	if w.c.Without {
		return w.without()
	}
	if blanktape.Answered(w.run) {
		// Nothing is erased for a job that does not need the tape any more.
		if _, out, err := w.needless(ctx, in); out != nil || err != nil {
			return orNone(out), err
		}
	}
	in, out, err := w.Blank.Find(ctx, w.run, w.becomes())
	if in == nil {
		return out, err
	}
	planned, done, err := w.needless(ctx, in)
	if done != nil || err != nil {
		return orNone(done), err // and the tape stays blank
	}
	if w.c.Closing, err = w.closing(ctx, planned); err != nil {
		return job.Outcome{}, err
	}

	// The number is stored before it is on a tape, so no other tape ever gets it.
	var begun library.Tape
	var stopped error
	err = w.save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		if stopped = w.Collections.Writable(ctx, q, w.p.Collection); stopped != nil {
			return nil, stopped
		}
		return w.in(ctx, q, func(tx *library.Tx) (err error) {
			if begun, err = tx.Begin(w.run.ID, *in); err == nil {
				w.c.Tape, w.c.Cartridge, w.c.Barcode = begun.ID, in.Cartridge, begun.Barcode
			}
			return err
		})
	})
	if f, ok := errors.AsType[*fault.Error](err); ok && f.Code == fault.Conflict && stopped == nil {
		// The catalog counts on this cartridge, although it is blank.
		return w.ejected(f.Message, in)
	}
	if err != nil {
		return job.Outcome{}, err
	}
	if err := w.run.SetTapes(append(w.c.written(), begun.ID)...); err != nil {
		return job.Outcome{}, err
	}
	w.run.Detail("Formatting the blank tape as " + begun.ID + ".")
	if err := w.run.Log("Formatting the blank tape with the cartridge number %s as %s.", in.Cartridge, begun.ID); err != nil {
		return job.Outcome{}, err
	}
	// Storing that took a moment, and somebody could have pressed the button of the drive.
	// So this is the check that counts. Format makes one more.
	again, out, err := w.Blank.Find(ctx, w.run, w.becomes())
	if again == nil {
		return out, err
	}
	if again.Cartridge != in.Cartridge {
		return blanktape.Wait(w.run, "The tape was changed at this moment.", nil, w.becomes()), nil
	}
	// This also writes the name into the chip of the cartridge.
	err = w.drive.Format(ctx, tape.FormatOptions{Name: begun.Name, Barcode: begun.Barcode})
	if errors.Is(err, tape.ErrNotBlank) || errors.Is(err, tape.ErrWriteProtected) {
		return w.ejected("The drive has found data on the tape, or it is write-protected.", in)
	}
	if err != nil {
		return job.Outcome{}, err
	}
	return w.formatted(ctx)
}

// formatted puts the tape that the job has formatted into the registry.
func (w *work) formatted(ctx context.Context) (out job.Outcome, err error) {
	in, err := tape.Inside(ctx, w.drive)
	if err != nil {
		return job.Outcome{}, err
	}
	if in == nil || in.Cartridge != w.c.Cartridge {
		return job.Outcome{}, tape.ErrWrongTape
	}
	v, err := w.drive.Mount(ctx, tape.ReadWrite)
	if err != nil {
		return job.Outcome{}, err
	}
	defer func() { err = errors.Join(err, v.Unmount()) }()
	info := v.Info()
	if info.UUID == "" || info.Barcode != w.c.Barcode {
		return job.Outcome{}, tape.ErrWrongTape
	}
	files, err := v.List(ctx)
	if err != nil {
		return job.Outcome{}, err
	}
	if len(files) > 0 {
		// The last call has formatted a tape with this number, but this is not that tape
		// any more. It is not in the registry, so nobody misses it there.
		return job.Outcome{}, failure(nil, "The tape has the number %s, but also files that this job has not written. tapeshelf has left it as it is.", w.c.Tape)
	}
	usage, err := v.Usage()
	if err != nil {
		return job.Outcome{}, err
	}
	var made library.Tape
	err = w.save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		return w.in(ctx, q, func(tx *library.Tx) (err error) {
			if made, err = tx.Formatted(w.run.ID, info, usage); err != nil {
				return err
			}
			w.c.UUID, w.c.Row = made.UUID, made.Row
			for _, older := range w.c.Closing {
				if known, err := tx.Tape(older); err != nil || known.Condition != library.OK {
					continue // it was marked as lost meanwhile
				}
				if err := tx.Fill(older); err != nil {
					return err
				}
			}
			return nil
		})
	})
	if err != nil {
		return job.Outcome{}, err
	}
	if len(w.c.Closing) > 0 {
		if err := w.log("Nothing more is written to %s, because %s begins.", strings.Join(w.c.Closing, " and "), made.Name); err != nil {
			return job.Outcome{}, err
		}
	}
	_, err = w.describe(ctx, &mounted{Volume: v, known: &made})
	return job.End(), err
}

// describeNew is for a tape that is in the registry already, after an interruption.
func (w *work) describeNew(ctx context.Context) (out job.Outcome, err error) {
	v, out, err := w.mount(ctx, tape.ReadWrite)
	if v == nil {
		return out, err
	}
	defer func() { err = errors.Join(err, v.Unmount()) }()
	if _, err := ontape.Open(ctx, v); errors.Is(err, ontape.ErrNone) || errors.Is(err, ontape.ErrDamaged) {
		_, err := w.describe(ctx, v)
		return job.End(), err
	}
	return job.End(), nil
}

// describe writes /_tapeshelf/ and syncs the tape.
func (w *work) describe(ctx context.Context, v *mounted) (ontape.Info, error) {
	c, err := w.Collections.Get(ctx, w.p.Collection)
	if err != nil {
		return ontape.Info{}, err
	}
	info, err := w.Writer.Write(ctx, v, *v.known, ontape.Collection{ID: c.ID, Name: c.Name, Kind: string(c.Kind)})
	if err == nil || ofTape(err) || ctx.Err() != nil {
		return info, err
	}
	if _, told := errors.AsType[*fault.Error](err); told {
		return info, err
	}
	return info, storeError{err} // the copy of the catalog needs room in the data folder
}

// ofTape says whether an error is one of the drive or of the tape.
func ofTape(err error) bool {
	for _, known := range []error{
		tape.ErrDriveGone, tape.ErrNoTape, tape.ErrBusy, tape.ErrWrongTape, tape.ErrMedia, tape.ErrNoSpace, tape.ErrReadOnly,
		tape.ErrUnmounted, tape.ErrWriteProtected,
	} {
		if errors.Is(err, known) {
			return true
		}
	}
	return false
}
