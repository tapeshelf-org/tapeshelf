package archiving

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/ontape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// This file decides whether the tape in the drive is the right one.

// becomes is the number that the next blank tape gets, or "" if nobody knows it.
func (w *work) becomes() string {
	if w.c.Cartridge != "" { // the number is used up
		return ""
	}
	return w.c.Tape
}

// numberOf returns the number of a tape in the library, or "". It is only for a text, so an
// error does not matter.
func (w *work) numberOf(t *tape.Tape) string {
	if t.Volume.UUID == "" {
		return ""
	}
	numbers, err := w.Library.Numbers(context.Background(), []string{t.Volume.UUID})
	if err != nil {
		w.Log.Error("cannot find out the number of a tape", "err", err)
	}
	return numbers[t.Volume.UUID]
}

// waitForOwn asks for the tape of the job.
func (w *work) waitForOwn(why string, wrong *tape.Tape) job.Outcome {
	wait := job.Wait{Reason: job.ReasonTape, Tape: w.c.Tape}
	if wrong != nil {
		wait.WrongTape, wait.WrongNumber = wrong.KnownAs(), w.numberOf(wrong)
		why += " It was ejected, and nothing was written to it."
	}
	w.run.Detail(strings.TrimSpace(fmt.Sprintf("%s Insert the tape %s.", why, w.c.Tape)))
	return job.WaitFor(wait)
}

// foreign says why a tape is not the one of the job, or "". Only the UUID of the volume and
// the serial number of the cartridge together prove it. A number and a name can be on any
// tape.
func (c *checkpoint) foreign(t *tape.Tape) string {
	switch {
	case t.Cartridge == "":
		return "The chip in the cartridge cannot be read, so tapeshelf cannot tell whether this is " + c.Tape + "."
	case t.Content == tape.ContentVolume && t.Volume.UUID == "":
		return "The drive cannot say which volume is on the tape."
	case t.Content != tape.ContentVolume || t.Volume.UUID != c.UUID || c.UUID == "":
		return fmt.Sprintf("The tape in the drive was “%s”, and not %s.", t.KnownAs(), c.Tape)
	case t.Cartridge != c.Cartridge:
		return "This tape has the same volume as " + c.Tape + ", but it is another cartridge."
	}
	return ""
}

// own returns the registry's view of the tape of the job if that tape is in the drive and
// may be written. Otherwise the outcome waits for it, and another tape is ejected.
func (w *work) own(ctx context.Context) (*library.Tape, job.Outcome, error) {
	known, err := w.Library.Tape(ctx, w.c.Tape)
	if err != nil {
		return nil, job.Outcome{}, err
	}
	if known.Condition != library.OK || known.UUID != w.c.UUID {
		return nil, job.Outcome{}, failure(nil, "%s was marked as %s in the meantime, so the job does not use it any more.", known.ID, known.Condition)
	}
	in, err := tape.Inside(ctx, w.drive)
	if err != nil {
		return nil, job.Outcome{}, err
	}
	if in == nil {
		return nil, w.waitForOwn("", nil), nil
	}
	if why := w.c.foreign(in); why != "" {
		return nil, w.waitForOwn(why, in), w.drive.Eject()
	}
	if in.WriteProtected {
		return nil, w.waitForOwn("The tape is write-protected. Slide the red tab on the cartridge back.", in), w.drive.Eject()
	}
	return &known, job.Outcome{}, nil
}

// mounted is the volume of the job with what the registry knows about it.
type mounted struct {
	tape.Volume
	known *library.Tape
	// unknown is what a volume that is mounted for writing has and the catalog has not, in
	// the order of the tape.
	unknown []tape.File
}

// mount opens the volume of the job. If the result is nil without an error, the outcome
// says what the job waits for. A volume that is mounted for writing has everything that
// counts in the catalog.
func (w *work) mount(ctx context.Context, mode tape.MountMode) (*mounted, job.Outcome, error) {
	known, out, err := w.own(ctx)
	if known == nil {
		return nil, out, err
	}
	if known.Full && mode == tape.ReadWrite {
		return nil, job.Outcome{}, failure(nil, "%s was closed in the meantime, so nothing more is written to it.", known.ID)
	}
	if mode == tape.ReadWrite {
		if err := w.begins(); err != nil {
			return nil, job.Outcome{}, err
		}
	}
	v, err := w.drive.Mount(ctx, mode)
	if errors.Is(err, tape.ErrNeedsRepair) {
		// After a power cut. Only a mount for writing repairs the volume, and it is ours.
		w.run.Detail("Checking the end of " + w.c.Tape + ", because it was not unmounted. That can take long on a full tape.")
		if v, err = w.drive.Mount(ctx, tape.ReadWrite); err == nil {
			err = v.Unmount()
		}
		if err == nil || mode == tape.ReadOnly && errors.Is(err, tape.ErrNoSpace) {
			v, err = w.drive.Mount(ctx, mode)
		}
	}
	if mode == tape.ReadWrite && errors.Is(err, tape.ErrNoSpace) {
		// The job still has to find out what is whole on the tape, and to close it.
		if v, err = w.drive.Mount(ctx, tape.ReadOnly); err == nil {
			v = fullVolume{v}
		}
	}
	if err != nil {
		return nil, job.Outcome{}, err
	}
	m := &mounted{Volume: v, known: known}
	// The tape could have been changed since own has looked at it.
	if v.Info().UUID != w.c.UUID {
		err = tape.ErrWrongTape
	} else if mode == tape.ReadWrite {
		err = w.compare(ctx, m)
	}
	if err != nil {
		return nil, job.Outcome{}, errors.Join(err, v.Unmount())
	}
	return m, job.Outcome{}, nil
}

// fullVolume is a tape that is full to its last block. LTFS does not mount it for writing any
// more. It behaves like one that became full while it was mounted.
type fullVolume struct{ tape.Volume }

func (v fullVolume) Usage() (tape.Usage, error) {
	u, err := v.Volume.Usage()
	u.Free = 0
	return u, err
}

func (v fullVolume) Create(context.Context, string, time.Time) (tape.FileWriter, error) {
	return nil, tape.ErrNoSpace
}

func (v fullVolume) Remove(name string) error { return v.refuse(name) }

func (v fullVolume) Rename(from, _ string) error { return v.refuse(from) }

func (v fullVolume) refuse(name string) error {
	if _, err := v.Stat(name); err != nil {
		return err
	}
	return tape.ErrNoSpace
}

func (v fullVolume) Sync() error { return nil }

// compare returns an error unless the tape has everything that the catalog has on it, and
// a description that this version may replace. It forgets files that were never read back
// and are not on the tape: a job had removed them and could not store that. What the tape has
// besides is in v.unknown afterwards.
func (w *work) compare(ctx context.Context, v *mounted) error {
	folder, err := ontape.Open(ctx, v)
	if err != nil && !errors.Is(err, ontape.ErrNone) && !errors.Is(err, ontape.ErrDamaged) {
		return err
	}
	if folder != nil && folder.VolumeUUID != w.c.UUID {
		return failure(nil, "The tape describes itself as a copy of another one, with the number %s. Nothing was written to it.", folder.Tape)
	}
	at, err := placesOf(ctx, v)
	if err != nil {
		return err
	}
	var lost []int64
	missing, empty, empties := 0, 0, 0
	err = w.Catalog.Recorded(ctx, w.c.Row, func(r catalog.Recorded) error {
		switch f, there := at.files[placeOf(r)]; {
		case r.Partition == "": // only its name says where it is
			if empties++; r.Verified {
				empty++
			}
		case there && f.Size == r.Size:
			delete(at.files, placeOf(r))
		case r.Verified:
			missing++
		default:
			lost = append(lost, r.ID)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if missing += max(0, empty-len(at.empty)); missing > 0 {
		return failure(nil, "%s does not have %s that the catalog has on it. Nothing was written to it. Check the tape before you use it again.", w.c.Tape, count(missing, "file"))
	}
	v.unknown = slices.SortedFunc(maps.Values(at.files), func(a, b tape.File) int {
		return cmp.Or(cmp.Compare(a.Position.Partition, b.Position.Partition), cmp.Compare(a.Position.Block, b.Position.Block))
	})
	if len(at.empty) > empties {
		v.unknown = append(v.unknown, slices.Collect(maps.Values(at.empty))...)
	}
	return w.forget(lost)
}

// forget takes files out of the catalog that were not read back.
func (w *work) forget(ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	return w.save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		return nil, catalog.In(ctx, q).Forget(ids)
	})
}

// places are the files on a volume, except for its description.
type places struct {
	files map[tape.Position]tape.File
	// empty has the files without a place, by their original path.
	empty map[string]tape.File
}

func placesOf(ctx context.Context, v tape.Volume) (*places, error) {
	files, err := v.List(ctx)
	if err != nil {
		return nil, err
	}
	p := &places{files: map[tape.Position]tape.File{}, empty: map[string]tape.File{}}
	for _, f := range files {
		switch {
		case ontape.Own(f.Path):
		case f.Size == 0:
			p.empty[ontape.Original(f.Path)] = f
		default:
			p.files[f.Position] = f
		}
	}
	return p, nil
}

func placeOf(r catalog.Recorded) tape.Position {
	return tape.Position{Partition: r.Partition, Block: r.Block}
}

// find returns the file in which the catalog has r. path is that of an empty file.
func (p *places) find(r catalog.Recorded, path string) (tape.File, bool) {
	if r.Partition == "" {
		f, ok := p.empty[path]
		return f, ok
	}
	f, ok := p.files[placeOf(r)]
	return f, ok && f.Size == r.Size
}
