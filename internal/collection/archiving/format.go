package archiving

import (
	"context"
	"errors"
	"strings"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/library/worktape"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/plan"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/blanktape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// tapesHere says what this drive can write, with the tape that is in it, and what others can write
// besides it.
func (w *work) tapesHere(in *tape.Tape) collection.Tapes {
	info, role := w.drive.Info(), w.run.Role()
	t := collection.Tapes{New: info.Generation, Capacity: w.capacity, Append: func(g tape.Generation) bool {
		return role != drives.RoleNewVolumes && info.Generation.Writes(g)
	}}
	begins := true
	if all := drives.ChosenOf(w.Drives.List()); len(all) > 1 {
		// What this drive cannot do is for another one, and the job goes there.
		here := collection.TapesFor(all)
		// A tape that it has begun itself is its own, whatever the roles are now.
		t.Append = func(g tape.Generation) bool {
			return here.Append(g) || w.c.New && w.c.UUID != "" && info.Generation.Writes(g)
		}
		if begins = role.Allows(drives.NewVolumes); !begins {
			t.New = here.New
		}
	}
	if begins && in != nil && tape.Unfit(in, info) == "" {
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
	if w.c.LeftFormatted(in) {
		return w.formatted(ctx)
	}
	if in != nil && w.c.Cartridge != "" && in.Cartridge == w.c.Cartridge && (in.Content == tape.ContentOther || in.LabelUUID != "") && !blanktape.Answered(w.run) {
		// It looks like the last call, but another program may have used the tape since.
		// Nobody can tell, so it is like every tape that is not blank.
		if err := w.run.Log("Formatting the tape with the cartridge number %s was interrupted, so it is not blank any more.", in.Cartridge); err != nil {
			return job.Outcome{}, err
		}
	}
	if w.c.Without {
		return w.without()
	}
	if in == nil {
		if open, err := w.takesOpen(ctx); open || err != nil {
			return job.End(job.StepPlan), err
		}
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
	if w.c.Chain = 0; planned.Snapshot != nil {
		w.c.Chain = planned.Snapshot.Chain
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
		return w.onTape().Eject(f.Message, in, w.becomes())
	}
	if err != nil {
		return job.Outcome{}, err
	}
	if err := w.run.SetTapes(append(w.c.written(), begun.ID)...); err != nil {
		return job.Outcome{}, err
	}
	if out, done, err := w.onTape().Format(ctx, w.Blank, in, begun, w.becomes()); !done {
		return out, err
	}
	return w.formatted(ctx)
}

// formatted puts the tape that the job has formatted into the registry.
func (w *work) formatted(ctx context.Context) (out job.Outcome, err error) {
	v, usage, err := w.onTape().Formatted(ctx)
	if err != nil {
		return job.Outcome{}, err
	}
	defer func() { err = errors.Join(err, v.Unmount()) }()
	var made library.Tape
	err = w.save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		return w.in(ctx, q, func(tx *library.Tx) (err error) {
			if made, err = tx.FormattedAfter(w.run.ID, v.Info(), usage, w.c.Chain); err != nil {
				return err
			}
			w.c.UUID, w.c.Row = made.UUID, made.Row
			if w.p.snapshot && w.c.Chain == 0 {
				w.beginsChain()
			}
			if err := w.Collections.VolumeBegan(ctx, q, w.p.Collection); err != nil {
				return err
			}
			for _, older := range w.c.Closing {
				known, err := tx.Tape(older)
				if err != nil || known.Condition != library.OK {
					continue // it was marked as lost meanwhile
				}
				if err := tx.Fill(older); err != nil {
					return err
				}
				if w.p.snapshot {
					// What a cancelled job has left there belongs to no snapshot.
					if err := catalog.In(ctx, q).ForgetUnread(known.Row); err != nil {
						return err
					}
				}
			}
			return nil
		})
	})
	if err != nil {
		return job.Outcome{}, err
	}
	if len(w.c.Closing) > 0 {
		if err := w.log("Nothing more is written to %s, because %s begins.", strings.Join(w.c.Closing, " and "), made.Name+w.p.onCopy()); err != nil {
			return job.Outcome{}, err
		}
	}
	_, err = w.describe(ctx, &mounted{Mounted: &worktape.Mounted{Volume: v}, known: &made})
	return job.End(), err
}

// describeNew is for a tape that is in the registry already, after an interruption.
func (w *work) describeNew(ctx context.Context) (out job.Outcome, err error) {
	v, out, err := w.mount(ctx, tape.ReadWrite)
	if v == nil {
		return out, err
	}
	defer func() { err = v.End(ctx, err) }()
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
	about := ontape.Collection{ID: c.ID, Name: c.Name, Kind: string(c.Kind)}
	var info ontape.Info
	if c.Settings.Snapshot == nil {
		info, err = w.Writer.Write(ctx, v, *v.known, about)
	} else {
		info, err = w.Writer.WriteInChain(ctx, v, *v.known, about, ontape.ChainState{
			MayTake: c.Settings.Snapshot.ChainTapes, Unfinished: w.p.snapshot && w.c.End == noSpace && w.c.Read != (job.Amount{}),
		})
	}
	if err == nil {
		if err = w.Library.Change(ctx, func(tx *library.Tx) error { return tx.Describes(w.c.Tape, info.OwnBytes()) }); err == nil {
			return info, nil
		}
	}
	if worktape.OfTape(err) || ctx.Err() != nil {
		return info, err
	}
	if _, told := errors.AsType[*fault.Error](err); told {
		return info, err
	}
	return info, storeError{err} // or the copy of the catalog needs room in the data folder
}
