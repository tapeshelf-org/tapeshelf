package archiving

import (
	"context"
	"errors"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/ontape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/plan"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// tapes says what this drive can write, with the tape that is in it.
func (w *work) tapes(in *tape.Tape) collection.Tapes {
	info := w.drive.Info()
	role := drives.RoleAll
	for _, d := range w.Drives.List() {
		if d.Serial == info.Serial {
			role = d.Role
		}
	}
	t := collection.Tapes{New: info.Generation, Append: func(g tape.Generation) bool {
		return role != drives.RoleNewVolumes && info.Generation.Writes(g)
	}}
	if in != nil && tape.Unfit(in, info) == "" {
		t.New = in.Generation
	}
	return t
}

func (w *work) plan(ctx context.Context) (job.Outcome, error) {
	if w.c.Volume != 0 {
		// The last call has stored it. The steps depend on whether there is a tape.
		return job.End(steps(w.c.UUID == "")...), nil
	}
	w.run.Detail("Looking at what waits.")
	current, err := w.Collections.ArrangeFor(ctx, w.p.Collection, w.run.ID)
	if err != nil {
		return job.Outcome{}, err
	}
	if !current {
		return job.Stop("Another job works on this collection. Resume this one when that is done.", 0), nil
	}
	if why, err := w.missing(ctx); why != "" || err != nil {
		return job.Stop(why, 0), err
	}
	in, err := tape.Inside(ctx, w.drive)
	if err != nil {
		return job.Outcome{}, err
	}
	planned, v, err := w.next(ctx, w.p, w.tapes(in))
	if err != nil {
		return job.Outcome{}, err
	}
	if v == nil {
		return w.nothing(planned)
	}
	if err := w.run.SetTitle(title(&planned.Collection, v)); err != nil {
		return job.Outcome{}, err
	}
	if err := w.choose(ctx, planned, v); err != nil {
		return job.Outcome{}, err
	}
	if err := w.run.SetTapes(w.c.Tape); err != nil {
		return job.Outcome{}, err
	}
	w.run.Detail(count(len(v.Items), "new item") + ", " + size(v.Bytes))
	return job.End(steps(v.New)...), nil
}

// choose stores the volume and its tape.
func (w *work) choose(ctx context.Context, planned *collection.Planned, v *plan.Volume) error {
	c := checkpoint{Volume: v.Number}
	if !v.New {
		t, err := w.Library.Tape(ctx, tapeOf(planned, v.Number))
		if err != nil {
			return err
		}
		c.Tape, c.Cartridge, c.Barcode, c.UUID, c.Row = t.ID, t.Cartridge, t.Barcode, t.UUID, t.Row
	}
	w.c = c
	return w.save(func(ctx context.Context, q *gen.Queries) (committed func(), err error) {
		if err := w.run.SetItems(ctx, q, v.Items, false); err != nil {
			return nil, err
		}
		if !v.New {
			// It may have been meant for a new volume when it was queued.
			return w.in(ctx, q, func(tx *library.Tx) error { return tx.Release(w.run.ID) })
		}
		t, committed, err := w.reserve(ctx, q, w.run.ID, w.p.Collection)
		w.c.Volume, w.c.Tape = t.Volume, t.ID
		return committed, err
	})
}

// nothing ends a job that has nothing to do any more. The number of its tape is free again
// at once when the job ends.
func (w *work) nothing(planned *collection.Planned) (job.Outcome, error) {
	why := "Nothing is left to write."
	if f, ok := errors.AsType[*fault.Error](whyNot(planned)); ok {
		why += " " + f.Message
	}
	w.run.Detail(why)
	if err := w.run.Log("%s", why); err != nil {
		return job.Outcome{}, err
	}
	w.c = checkpoint{}
	if err := w.save(nil); err != nil {
		return job.Outcome{}, err
	}
	return job.End(job.StepFinalize), w.run.SetTapes()
}

// blank returns the tape in the drive if the job may format it. Otherwise it ejects the
// tape, and the outcome says what the job waits for.
func (w *work) blank(ctx context.Context) (*tape.Tape, job.Outcome, error) {
	in, err := tape.Inside(ctx, w.drive)
	if err != nil {
		return nil, job.Outcome{}, err
	}
	if in == nil {
		return nil, w.waitForBlank("", nil), nil
	}
	if why := tape.Unfit(in, w.drive.Info()); why != "" {
		return nil, w.waitForBlank(why, in), w.drive.Eject()
	}
	return in, job.Outcome{}, nil
}

func (w *work) format(ctx context.Context) (job.Outcome, error) {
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
			// It looks like the last call, but another program may have used the tape since.
			// Nobody can tell, so it is like every tape that is not blank.
			if err := w.run.Log("Formatting the tape with the cartridge number %s was interrupted, so it is not blank any more. To use it again, insert it when a job asks for a blank tape, and type ERASE.", in.Cartridge); err != nil {
				return job.Outcome{}, err
			}
		}
	}
	in, out, err := w.blank(ctx)
	if in == nil {
		return out, err
	}

	// The job can have waited for weeks for this tape.
	if why, err := w.missing(ctx); why != "" || err != nil {
		return job.Stop(why, 0), err
	}
	if planned, v, err := w.next(ctx, w.p, w.tapes(in)); err != nil {
		return job.Outcome{}, err
	} else if v == nil && planned.Collection.State != collection.Stopped {
		return w.nothing(planned) // and the tape stays blank
	}

	// The number is stored before it is on a tape, so no other tape ever gets it.
	var begun library.Tape
	var stopped error
	err = w.save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		if stopped = writable(ctx, q, w.p.Collection); stopped != nil {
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
		return w.waitForBlank(f.Message, in), w.drive.Eject()
	}
	if err != nil {
		return job.Outcome{}, err
	}
	if err := w.run.SetTapes(begun.ID); err != nil {
		return job.Outcome{}, err
	}
	w.run.Detail("Formatting the blank tape as " + begun.ID + ".")
	if err := w.run.Log("Formatting the blank tape with the cartridge number %s as %s.", in.Cartridge, begun.ID); err != nil {
		return job.Outcome{}, err
	}
	// Storing that took a moment, and somebody could have pressed the button of the drive.
	// So this is the check that counts. Format makes one more.
	again, out, err := w.blank(ctx)
	if again == nil {
		return out, err
	}
	if again.Cartridge != in.Cartridge {
		return w.waitForBlank("The tape was changed at this moment.", nil), nil
	}
	// This also writes the name into the chip of the cartridge.
	err = w.drive.Format(ctx, tape.FormatOptions{Name: begun.Name, Barcode: begun.Barcode})
	if errors.Is(err, tape.ErrNotBlank) || errors.Is(err, tape.ErrWriteProtected) {
		return w.waitForBlank("The drive has found data on the tape, or it is write-protected.", in), w.drive.Eject()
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
			if made, err = tx.Formatted(w.run.ID, info, usage); err == nil {
				w.c.UUID, w.c.Row = made.UUID, made.Row
			}
			return err
		})
	})
	if err != nil {
		return job.Outcome{}, err
	}
	return job.End(), w.describe(ctx, &mounted{v, &made})
}

// describeNew is for a tape that is in the registry already, after an interruption.
func (w *work) describeNew(ctx context.Context) (out job.Outcome, err error) {
	v, out, err := w.mount(ctx, tape.ReadWrite)
	if v == nil {
		return out, err
	}
	defer func() { err = errors.Join(err, v.Unmount()) }()
	if _, err := ontape.Open(ctx, v); errors.Is(err, ontape.ErrNone) || errors.Is(err, ontape.ErrDamaged) {
		return job.End(), w.describe(ctx, v)
	}
	return job.End(), nil
}

// describe writes /_tapeshelf/ and syncs the tape.
func (w *work) describe(ctx context.Context, v *mounted) error {
	c, err := w.Collections.Get(ctx, w.p.Collection)
	if err != nil {
		return err
	}
	_, err = w.Writer.Write(ctx, v, *v.known, ontape.Collection{ID: c.ID, Name: c.Name, Kind: string(c.Kind)})
	if err == nil || ofTape(err) || ctx.Err() != nil {
		return err
	}
	if _, told := errors.AsType[*fault.Error](err); told {
		return err
	}
	return storeError{err} // the copy of the catalog needs room in the data folder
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
