// Package drivecheck is the job kind drive_check: it finds out whether a drive can read the tapes
// that other drives have written. Two drives can have heads that are a little different, and the
// day to learn that is not the one on which somebody needs a file.
//
// The job reads the index of each tape and some files from everywhere on it, and compares them
// with the catalog. That takes some minutes for each tape, and not hours like a check, which reads
// everything.
//
// Somebody has to fetch the tapes, so the job makes no demands: it takes whichever of its tapes is
// inserted, other jobs get the drive while it waits, and each result is stored at once. A job that
// is cancelled has lost nothing, and the next one has only the tapes that are left.
//
// A tape that cannot be read stays as it is, with its state and its files. The drive may be what is
// wrong, and only a check can tell.
package drivecheck

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/words"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/library/checking"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// Name is the name of the kind in the API.
const Name = "drive_check"

// Request is the parameters of the job.
type Request struct {
	Drive string `json:"drive"` // its serial number
	// Tapes are the numbers of the tapes, also of some that were checked before. Without any, it
	// is every tape that Left has.
	Tapes []string `json:"tapes,omitempty"`
}

// Config is what the jobs work with.
type Config struct {
	Log      *slog.Logger
	Store    *store.Store
	Bus      *events.Bus
	Catalog  *catalog.Catalog
	Library  *library.Library
	Checking *checking.Kind
	Drives   interface {
		Get(serial string) (drives.Drive, error)
		List() []drives.Drive
	}
}

// Kind implements job.Kind.
type Kind struct{ Config }

var _ job.Kind = (*Kind)(nil)

// New returns the kind. Register it as Name.
func New(c Config) *Kind { return &Kind{c} }

// Result is what came of one tape.
type Result struct {
	Tape              library.Tape
	At                time.Time
	Files, Unreadable int
	// Readable is also false if LTFS could not open the tape.
	Readable bool
}

// Results returns what a drive has checked, the oldest first, and the tapes that are left: those
// that count, that the drive has to be able to read, and that it has neither written nor checked.
func (k *Kind) Results(ctx context.Context, d tape.DriveInfo) (results []Result, left []library.Tape, err error) {
	tapes, err := k.Library.Tapes(ctx)
	if err != nil {
		return nil, nil, err
	}
	rows, err := k.Store.Read().ListDriveChecks(ctx, d.Serial)
	if err != nil {
		return nil, nil, err
	}
	known, err := k.Store.Read().ListDriveWrites(ctx, d.Serial)
	if err != nil {
		return nil, nil, err
	}
	for _, r := range rows {
		known = append(known, r.VolumeUuid)
		if i := slices.IndexFunc(tapes, func(t library.Tape) bool { return t.UUID == r.VolumeUuid }); i >= 0 {
			results = append(results, Result{Tape: tapes[i], At: time.Unix(r.CheckedAt, 0), Files: int(r.Files), Unreadable: int(r.Unreadable), Readable: r.Readable != 0})
		}
	}
	for _, t := range tapes {
		if refuse(t, d) == nil && !slices.Contains(known, t.UUID) {
			left = append(left, t)
		}
	}
	return results, left, nil
}

// refuse says why a drive does not check a tape.
func refuse(t library.Tape, d tape.DriveInfo) error {
	if err := checking.Check(t, nil); err != nil {
		return err
	}
	if t.NoEndAt != nil {
		return fault.New(fault.Conflict, "%s has no end of data, so reading it says little about a drive.", t.ID)
	}
	if !d.Generation.Reads(t.Generation) {
		return fault.New(fault.Conflict, "%s is an %s tape, which this drive cannot read.", t.ID, t.Generation.Printed())
	}
	return nil
}

// Describe implements job.Kind.
func (k *Kind) Describe(ctx context.Context, raw json.RawMessage) (job.Description, error) {
	var none job.Description
	r, err := read(raw)
	if err != nil {
		return none, err
	}
	d, err := k.Drives.Get(r.Drive)
	switch {
	case err != nil:
		return none, err
	case d.State == drives.StateGone:
		return none, tape.ErrDriveGone
	case !d.Chosen():
		return none, fault.New(fault.Conflict, "The drive %s gets no jobs. Choose it first, then let it check the tapes.", d.Serial)
	}
	var tapes []string
	for _, number := range r.Tapes {
		t, err := k.Library.Tape(ctx, number)
		if err != nil {
			return none, err
		}
		if err := refuse(t, d.DriveInfo); err != nil {
			return none, err
		}
		if !slices.Contains(tapes, t.ID) {
			tapes = append(tapes, t.ID)
		}
	}
	if len(tapes) == 0 {
		_, left, err := k.Results(ctx, d.DriveInfo)
		if err != nil {
			return none, err
		}
		if len(left) == 0 {
			return none, fault.New(fault.Conflict, "This drive has written or checked every tape that it can read.")
		}
		for _, t := range left {
			tapes = append(tapes, t.ID)
		}
	}
	return job.Description{
		Title: "Check the tapes in the drive " + drives.Model(d, k.Drives.List()), Access: job.ReadTape, Drive: d.Serial,
		Tapes: tapes, TapeIndex: 1, TapeCount: len(tapes), Steps: []string{job.StepVerify}, Total: total(len(tapes)),
		Refuse: func(unfinished []job.Job) error {
			for _, j := range unfinished {
				if j.Kind == Name && j.OnlyDrive == d.Serial {
					f := fault.New(fault.Conflict, "Job %d checks the tapes in this drive already.", j.ID)
					f.Details = map[string]any{"job": j.ID}
					return f
				}
			}
			return nil
		},
	}, nil
}

func read(raw json.RawMessage) (r Request, err error) {
	if err := job.ReadParams(raw, &r); err != nil {
		return r, fault.New(fault.BadRequest, "The check of a drive has the parameters drive, its serial number, and tapes, a list of numbers.")
	}
	if r.Drive == "" {
		return r, fault.Invalid("drive", "must be the serial number of a drive.")
	}
	return r, nil
}

func total(tapes int) job.Amount { return job.Amount{Files: int64(tapes) * Files} }

// wanted is a tape that the job has still to read.
type wanted struct{ Tape, UUID, Cartridge string }

func (w wanted) is(t *tape.Tape) bool {
	s := checking.State{UUID: w.UUID, Cartridge: w.Cartridge}
	return s.Look(t) == job.Right
}

type checkpoint struct {
	Began bool
	// Left are those that the job still needs, and Done those that it is done with.
	Left []wanted
	Done []string `json:",omitempty"`
	// Ask is the tape that the job reads or asks for. Any other one of Left will do as well.
	Ask checking.State
	// Bad are those that the drive cannot read. Count is how many tapes there were.
	Bad   []string `json:",omitempty"`
	Count int
}

// inside returns which of the tapes is in the drive, or -1.
func (c *checkpoint) inside(t *tape.Tape) int {
	if t == nil {
		return -1
	}
	return slices.IndexFunc(c.Left, func(w wanted) bool { return w.is(t) })
}

// Look implements job.Kind. A tape that the job does not need is for somebody else.
func (k *Kind) Look(_ context.Context, r job.Record, _ tape.DriveInfo, status tape.Status) (job.Sight, error) {
	var c checkpoint
	if err := r.Load(&c); err != nil || r.Wait.Reason != job.ReasonTape {
		return job.NotYet, err
	}
	i := c.inside(status.Tape)
	if i < 0 || c.Left[i].Tape == c.Ask.Tape && c.Ask.Locked && !status.Tape.WriteProtected {
		return job.NotYet, nil
	}
	return job.Right, nil
}

// Resume implements job.Kind. A tape that was not read to the end is read again.
func (k *Kind) Resume(context.Context, *job.Run) (job.Outcome, error) { return job.Continue(), nil }

// Cleanup implements job.Kind.
func (k *Kind) Cleanup(context.Context, job.Record) error { return nil }

// work is one call of Step.
type work struct {
	*Kind
	run *job.Run
	c   checkpoint
}

func (w *work) save(also func(context.Context, *gen.Queries) error) error {
	return w.run.Save(w.c, also)
}

// Step implements job.Kind. One call reads one tape.
func (k *Kind) Step(ctx context.Context, run *job.Run) (job.Outcome, error) {
	w := &work{Kind: k, run: run}
	if err := run.Load(&w.c); err != nil {
		return job.Outcome{}, err
	}
	if err := w.begin(ctx); err != nil {
		return job.Outcome{}, err
	}
	drive := run.Drive()
	in, err := tape.Inside(ctx, drive)
	if err != nil {
		return job.Outcome{}, err
	}
	for len(w.c.Left) > 0 {
		at := max(w.c.inside(in), 0)
		if err := w.name(at); err != nil {
			return job.Outcome{}, err
		}
		t, err := k.Library.Tape(ctx, w.c.Left[at].Tape)
		if err != nil {
			return job.Outcome{}, err
		}
		if why := refuse(t, drive.Info()); why != nil || t.UUID != w.c.Left[at].UUID {
			// It was lost or written anew while the job has waited.
			if err := errors.Join(w.drop(at, nil), run.Log("%s is left out, because it is not the tape any more that it was when the job was added.", t.ID)); err != nil {
				return job.Outcome{}, err
			}
			continue
		}
		run.Progress(job.Amount{Files: int64(w.c.Count-len(w.c.Left)) * Files}, total(w.c.Count))
		var found sampled
		why := ""
		if in != nil && w.c.inside(in) < 0 {
			why = job.Another(run.Drive(), &job.Wait{}, in, "", fmt.Sprintf("The tape in the drive was “%s”.", in.KnownAs()))
		}
		out, done, err := k.Checking.Use(ctx, run, t, &w.c.Ask, w.save, func(v tape.Volume) (out job.Outcome, done bool, err error) {
			found, err = w.sample(ctx, v, t)
			if errors.Is(err, errPause) {
				return job.Pause(), false, nil
			}
			return out, err == nil, err
		})
		if err != nil {
			return out, err
		}
		if !done {
			if w.c.inside(in) < 0 {
				w.ask(why)
			}
			return out.Aside(), nil // whoever fetches the tapes decides when
		}
		if err := w.keep(at, t, found); err != nil {
			return job.Outcome{}, err
		}
		// Also the last one comes out, so that whoever fetched it sees that it is done.
		if err := drive.Eject(); err != nil {
			return job.Outcome{}, err
		}
		if len(w.c.Left) == 0 {
			break
		}
		w.ask(t.ID + " is done.")
		if err := w.name(0); err != nil {
			return job.Outcome{}, err
		}
		return job.WaitFor(job.Wait{Reason: job.ReasonTape, Tape: w.c.Left[0].Tape}).Aside(), nil
	}
	return w.end(), nil
}

// begin fills the checkpoint of a new job.
func (w *work) begin(ctx context.Context) error {
	if w.c.Began {
		return nil
	}
	var raw json.RawMessage
	if err := w.run.Params(&raw); err != nil {
		return err
	}
	r, err := read(raw)
	if err != nil {
		return err
	}
	// Others can have been written since the job was added.
	_, tapes, err := w.Results(ctx, w.run.Drive().Info())
	if err != nil {
		return err
	}
	if len(r.Tapes) > 0 {
		tapes = nil
		for _, number := range r.Tapes {
			t, err := w.Library.Tape(ctx, number)
			if err != nil {
				return err
			}
			if !slices.ContainsFunc(tapes, func(other library.Tape) bool { return other.ID == t.ID }) {
				tapes = append(tapes, t)
			}
		}
	}
	var numbers []string
	for _, t := range tapes {
		numbers = append(numbers, t.ID)
		w.c.Left = append(w.c.Left, wanted{t.ID, t.UUID, t.Cartridge})
	}
	w.c.Began, w.c.Count = true, len(tapes)
	return errors.Join(w.save(nil), w.run.CountTapes(nil, numbers))
}

// drop takes a tape off the list.
func (w *work) drop(at int, also func(context.Context, *gen.Queries) error) error {
	w.c.Done = append(w.c.Done, w.c.Left[at].Tape)
	w.c.Left = slices.Delete(w.c.Left, at, at+1)
	if err := w.save(also); err != nil || len(w.c.Left) == 0 {
		return err
	}
	var left []string
	for _, one := range w.c.Left {
		left = append(left, one.Tape)
	}
	// So that nothing ejects one of them, or keeps one for this job that is done.
	return w.run.SetNext(job.ReadTape, left...)
}

// name says on the pages and in the API which tape the job reads or asks for now.
func (w *work) name(at int) error {
	left := []string{w.c.Left[at].Tape}
	for i, one := range w.c.Left {
		if i != at {
			left = append(left, one.Tape)
		}
	}
	return w.run.CountTapes(w.c.Done, left)
}

// keep stores the result for a tape.
func (w *work) keep(at int, t library.Tape, found sampled) error {
	serial := w.run.Drive().Info().Serial
	row := gen.SetDriveCheckParams{Drive: serial, VolumeUuid: t.UUID, CheckedAt: time.Now().Unix(), Files: int64(found.files), Unreadable: int64(found.unreadable)}
	line := fmt.Sprintf("%s can be read: its index and %s.", t.ID, words.Count(found.files, "file"))
	switch {
	case !found.opened:
		line = fmt.Sprintf("LTFS cannot open %s in this drive.", t.ID)
	case found.unreadable > 0:
		line = fmt.Sprintf("%s cannot be read well: %d of %s did not come back as written.", t.ID, found.unreadable, words.Count(found.files, "file"))
	default:
		row.Readable = 1
	}
	if row.Readable == 0 {
		w.c.Bad = append(w.c.Bad, t.ID)
	}
	if err := w.drop(at, func(ctx context.Context, q *gen.Queries) error { return q.SetDriveCheck(ctx, row) }); err != nil {
		return err
	}
	w.Bus.Publish(events.DriveUpdated{Drive: serial})
	return w.run.Log("%s", line)
}

// shown is how many of the tapes that are left have a place in the text next to the job.
const shown = 8

// ask says which tapes can be inserted.
func (w *work) ask(why string) {
	var left []string
	for _, one := range w.c.Left {
		left = append(left, one.Tape)
	}
	text := "Insert " + left[0] + "."
	if len(left) > 1 {
		more := ""
		if n := len(left) - shown; n > 0 {
			left, more = left[:shown], fmt.Sprintf(" and %d more", n)
		}
		text = "Insert any of these tapes: " + strings.Join(left, ", ") + more + "."
	}
	w.run.Detail(strings.TrimSpace(why + " " + text))
}

func (w *work) end() job.Outcome {
	w.run.Progress(total(w.c.Count), total(w.c.Count))
	if len(w.c.Bad) == 0 {
		w.run.Detail("This drive can read all of them.")
		return job.End()
	}
	return job.EndWithWarning(fmt.Sprintf("This drive cannot read %s well. Clean it and try them again. If another drive still reads them, copy them while it does.", strings.Join(w.c.Bad, ", ")))
}
