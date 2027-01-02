package checking

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// check reads what is left of the tape and stores the result. done is false if the job has to wait.
func (w *work) check(ctx context.Context, number string) (out job.Outcome, done bool, err error) {
	if w.c.Ended {
		return out, true, nil
	}
	t, err := w.Library.Tape(ctx, number)
	if err != nil {
		return out, false, err
	}
	if err := Check(t, nil); err != nil {
		return out, false, err // it was retired meanwhile, for example
	}
	again := false
	if w.c.After.ID != 0 {
		holds, err := w.Catalog.WasRead(ctx, w.c.Row)
		if err != nil {
			return out, false, storeError{err}
		}
		again = !holds
	}
	if again {
		// Another job had trouble with the tape while this one was paused. What was good
		// before says nothing now. A Taker gets every file a second time.
		if err := w.log("Something went wrong with %s since the check has begun, so it is read from the beginning again.", t.ID); err != nil {
			return out, false, err
		}
	}
	if w.c.Tape == "" || again {
		if *w.c, err = w.StateOf(ctx, t); err != nil {
			return out, false, err
		}
		if err := w.save(); err != nil { // Look needs it
			return out, false, err
		}
	}
	if w.tells() {
		w.run.Progress(w.c.Done, w.c.Total)
	}
	if !w.c.Read {
		out, done, err := w.read(ctx, t)
		if !done || err != nil {
			return out, false, err
		}
	}
	if err := w.end(ctx); err != nil {
		return out, false, err
	}
	return out, true, nil
}

// read mounts the tape and reads what is left of it. done is false if the job has to wait.
func (w *work) read(ctx context.Context, t library.Tape) (out job.Outcome, done bool, err error) {
	v, dead, out, err := w.open(ctx, t)
	switch {
	case v != nil:
		out, done, err = w.mounted(ctx, v)
		return out, done, errors.Join(err, v.Unmount())
	case dead && err == nil:
		return out, true, w.nothing(ctx)
	}
	return out, false, err
}

// open mounts the tape. Without a volume, the job has to do what the outcome says, or the tape is
// dead: it is the right one, and nothing on it can be read.
func (w *work) open(ctx context.Context, t library.Tape) (v tape.Volume, dead bool, out job.Outcome, err error) {
	if !w.drive.Info().Generation.Reads(t.Generation) { // nobody has to insert it
		return nil, false, out, stopError{fmt.Sprintf("%s is an %s tape, which this drive cannot read. Nothing on the tape has changed.", t.ID, t.Generation.Printed())}
	}
	if err := w.withoutEnd(t); err != nil {
		return nil, false, out, err
	}
	in, err := tape.Inside(ctx, w.drive)
	switch {
	case err != nil:
		return nil, false, out, err
	case in == nil:
		return nil, false, w.wait(ctx, w.whereIs(ctx, t), nil), nil
	case !w.c.is(in):
		waits := w.wait(ctx, fmt.Sprintf("The tape in the drive was “%s”.", in.KnownAs()), in)
		return nil, false, waits, waits.Eject(w.drive)
	case w.c.Locked && !in.WriteProtected:
		return nil, false, w.wait(ctx, w.locked(), nil), w.drive.Eject()
	}
	w.unmounted = in.Unmounted
	if in.KnownUUID() != "" { // otherwise LTFS says which tape it is
		drives.Uses(w.drive)
	}
	v, learned, err := w.Library.MountToRead(ctx, w.drive, *in, w.c.NoEnd)
	if learned {
		if t, err = w.Library.Tape(ctx, t.ID); err == nil {
			err = Check(t, nil)
		}
		if err != nil {
			return nil, false, out, err
		}
		return w.open(ctx, t)
	}
	if failed, ok := errors.AsType[library.NotRecorded](err); ok {
		return nil, false, out, storeError{failed}
	}
	switch {
	case err == nil && v.Info().UUID != w.c.UUID:
		// The drive could not say which volume it was.
		if err := v.Unmount(); err != nil {
			return nil, false, out, err
		}
		waits := w.wait(ctx, "The tape in the drive has another volume.", in)
		return nil, false, waits, waits.Eject(w.drive)
	case err == nil:
		drives.Uses(w.drive)
		return v, false, out, nil
	case errors.Is(err, tape.ErrNeedsRepair) && !w.c.Locked:
		w.c.Locked = true
		if err := w.save(); err != nil {
			return nil, false, out, err
		}
		if err := w.log("%s was in the drive when the power or tapeshelf went, so it needs a repair, which writes to it. This job only reads it, so it asks for the tape with its write-protect tab closed.", t.ID); err != nil {
			return nil, false, out, err
		}
		return nil, false, w.wait(ctx, w.locked(), nil), w.drive.Eject()
	case errors.Is(err, tape.ErrMedia), errors.Is(err, tape.ErrNoVolume):
		// It is the right tape, and this is what its check is for.
		drives.Uses(w.drive)
		w.Log.WarnContext(ctx, "cannot mount a tape to read it", "job", w.run.ID, "tape", t.ID, "err", err)
		return nil, true, out, w.log("LTFS cannot open %s any more, so nothing on it can be read in this drive.", t.ID)
	case errors.Is(err, tape.ErrNoTape), errors.Is(err, tape.ErrDriveGone), errors.Is(err, tape.ErrBusy), ctx.Err() != nil:
		return nil, false, out, err
	}
	// The tape may be fine, so this says nothing about it.
	w.Log.WarnContext(ctx, "cannot mount a tape to read it", "job", w.run.ID, "tape", t.ID, "err", err)
	return nil, false, out, stopError{"LTFS could not mount " + t.ID + ", and the log of tapeshelf says why. Nothing on the tape has changed. Resume the job to try again."}
}

// withoutEnd prepares the job for a tape without an end of data, and says so once.
func (w *work) withoutEnd(t library.Tape) error {
	if t.NoEndAt == nil {
		return nil
	}
	if e, ok := w.taker.(Ender); ok {
		if err := e.NoEnd(t); err != nil {
			return err
		}
	}
	if w.c.NoEnd {
		return nil
	}
	w.c.NoEnd, w.c.Locked = true, false
	if err := w.save(); err != nil {
		return err
	}
	return w.log("%s has no end of data, so it is read without LTFS, as it was at its last proper unmount. Nothing is written to it.", t.ID)
}

func (w *work) locked() string {
	return w.c.Tape + " was not ejected properly the last time. Nothing must change on it now: close its write-protect tab, so that the word or the lock shows."
}

// whereIs says where the tape is if it is not at home. The drive cannot read it there.
func (w *work) whereIs(ctx context.Context, t library.Tape) string {
	if name, home := w.place(ctx, t.Place); name != "" && !home {
		return t.ID + " is at " + name + "."
	}
	return ""
}

// place returns the name of a place, or "" if nobody knows it. It is only for a text, so an
// error does not matter.
func (w *work) place(ctx context.Context, id string) (name string, home bool) {
	all, err := w.Library.Places(ctx)
	if err != nil {
		w.Log.ErrorContext(ctx, "cannot read the places", "err", err)
	}
	for _, p := range all {
		if p.ID == id {
			return p.Name, p.HasDrive
		}
	}
	return "", false
}

// entry is a file that the catalog has on the tape, with the one that is there.
type entry struct {
	catalog.ToCheck
	at    tape.File
	there bool
	// unknown is how many files before it on the tape are not in the catalog. names has the
	// first of them.
	unknown int64
	names   []string
}

// places finds the files of a volume in the order in which the catalog has them: first the
// empty ones, which have no place, and then the others from the beginning of the tape to its
// end. So it needs no other list than that of the volume.
type places struct {
	empty map[string]*emptyFile // by ontape.Original
	whole bool                  // everything in empty was looked for since it was made
	files []tape.File           // the others that were not passed yet
	last  tape.File             // the last one that was
	// unknown and names are for the next entry.
	unknown int64
	names   []string
}

type emptyFile struct {
	tape.File
	known bool
}

// newPlaces takes over all, and begins behind a file.
func newPlaces(all []tape.File, after catalog.Recorded) *places {
	p := &places{empty: map[string]*emptyFile{}, whole: after.ID == 0}
	p.files = slices.DeleteFunc(all, func(f tape.File) bool {
		if ontape.Own(f.Path) {
			return true
		}
		if f.Size == 0 {
			p.empty[ontape.Original(f.Path)] = &emptyFile{File: f}
		}
		return f.Size == 0
	})
	slices.SortStableFunc(p.files, func(a, b tape.File) int { return comparePlaces(a.Position, b.Position) })
	for len(p.files) > 0 && after.Partition != "" && comparePlaces(p.files[0].Position, placeOf(after)) <= 0 {
		p.last, p.files = p.files[0], p.files[1:]
	}
	return p
}

func placeOf(r catalog.Recorded) tape.Position {
	return tape.Position{Partition: r.Partition, Block: r.Block}
}

func comparePlaces(a, b tape.Position) int {
	return cmp.Or(cmp.Compare(a.Partition, b.Partition), cmp.Compare(a.Block, b.Block))
}

func (p *places) skip(f tape.File) {
	if p.unknown++; len(p.names) < maxTold {
		p.names = append(p.names, f.Path)
	}
}

// skipEmpty counts the empty files for which the catalog has not asked, when it is past them.
func (p *places) skipEmpty() {
	if p.whole {
		for _, f := range p.empty {
			if !f.known {
				p.skip(f.File)
			}
		}
	}
	p.whole = false
}

// next finds a file. Each call must have one that is behind the one before.
func (p *places) next(f catalog.ToCheck) entry {
	e := entry{ToCheck: f}
	if f.Partition == "" {
		if one := p.empty[f.Path]; one != nil {
			one.known = true
			e.at, e.there = one.File, true
		}
		return e
	}
	p.skipEmpty()
	at := placeOf(f.Recorded)
	for len(p.files) > 0 && comparePlaces(p.files[0].Position, at) < 0 {
		p.skip(p.files[0])
		p.files = p.files[1:]
	}
	if len(p.files) > 0 && p.files[0].Position == at {
		p.last, p.files = p.files[0], p.files[1:]
	}
	// It can be the one before: the catalog can have the same place for several files.
	e.at, e.there = p.last, p.last.Path != "" && p.last.Position == at && p.last.Size == f.Size
	e.unknown, e.names, p.unknown, p.names = p.unknown, p.names, 0, nil
	return e
}

// rest counts what is behind the last file of the catalog.
func (p *places) rest() (unknown int64, names []string) {
	p.skipEmpty()
	for _, f := range p.files {
		p.skip(f)
	}
	p.files = nil
	return p.unknown, p.names
}

// description compares the files in /_tapeshelf/ with what they must be.
func (w *work) description(ctx context.Context, v tape.Volume) error {
	if w.tells() {
		w.run.Detail("The description of the tape is read")
	}
	f, err := ontape.Open(ctx, v)
	if err == nil && f.VolumeUUID != w.c.UUID {
		err = fmt.Errorf("%w: it is that of another volume", ontape.ErrDamaged)
	}
	if err == nil {
		// A tape from before the catalog had this gets it here.
		err := w.Library.Change(ctx, func(tx *library.Tx) error { return tx.Describes(w.c.Tape, f.OwnBytes()) })
		if err != nil {
			return err
		}
	}
	var zips ontape.ZipsRead
	switch {
	case err == nil:
		zips, err = f.CheckAll(ctx)
	case errors.Is(err, ontape.ErrNone), errors.Is(err, ontape.ErrDamaged), errors.Is(err, tape.ErrMedia):
		zips.Wrong = []int64{0} // all
	}
	w.previews(ctx, zips)
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil || tape.IsFinal(err):
		return err
	case errors.Is(err, ontape.ErrNone):
		// A job that writes ends with it, but it can have been interrupted before that.
		if w.c.Closed {
			return w.log("%s does not describe itself, and nothing is written to it any more that could change that.", w.c.Tape)
		}
		return w.log("%s does not describe itself yet. The next job that writes to it adds that.", w.c.Tape)
	case errors.Is(err, ontape.ErrNewer):
		newer, _ := errors.AsType[*fault.Error](err)
		return w.log("The files are compared with the catalog, but not the description of the tape. %s", newer.Message)
	case errors.Is(err, ontape.ErrDamaged), errors.Is(err, tape.ErrMedia):
		w.Log.WarnContext(ctx, "the description of a tape is not what was written", "job", w.run.ID, "tape", w.c.Tape, "err", err)
		w.c.Description = true
		return w.log("The description of %s in the folder _tapeshelf is not what was written. tapeshelf does not need it, but a rescue without tapeshelf does.", w.c.Tape)
	}
	return err
}

// previews says which previews of photos are on the tape for certain, so that tapeshelf deletes
// no others here. An error only means that it knows what it knew before, so it ends nothing.
func (w *work) previews(ctx context.Context, zips ontape.ZipsRead) {
	if w.Previews == nil {
		return
	}
	var err error
	for _, zip := range zips.Wrong {
		err = errors.Join(err, w.Previews.Damaged(ctx, w.c.UUID, zip))
	}
	for _, zip := range slices.Sorted(maps.Keys(zips.Right)) {
		err = errors.Join(err, w.Previews.OnTape(ctx, w.c.Collection, w.c.UUID, zip, zips.Right[zip]))
	}
	if err != nil && ctx.Err() == nil {
		w.Log.WarnContext(ctx, "cannot store which previews are on a tape", "job", w.run.ID, "tape", w.c.Tape, "err", err)
	}
}
