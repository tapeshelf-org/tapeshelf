// Package blanktape finds the blank tape that a job is going to format. Every kind of job
// gets its tape from Finder.Find, and this is the only place that erases the tape of
// somebody else.
//
// # What happens with the tape in the drive
//
//	blank, and the drive can write it     the job may format it
//	one that the library counts on        ejected, also if it looks blank
//	not blank, and write-protected        ejected
//	what the drive cannot identify, read  ejected
//	or write
//	anything else that is not blank       the job asks the user: ERASE, or another tape
//
// Blank means that the drive has proved it; see tape.Unfit. A tape that the user has marked
// as destroyed or retired is like one of another program, and the question says which one it
// was. So is one of them without an end of data after a power cut: nothing but ERASE can be done with it
// here, and the question says so. So is a tape of another tapeshelf. Nobody here knows whether somebody counts on that
// one, so the question says that tapeshelf has written it.
//
// # What an answer is worth
//
// The question is a problem of the kind Erase. Its facts have the drive, the cartridge, what
// is on it, and the stay of the tape in the drive; see drives.Loaded. The answer erases
// exactly that tape during exactly that stay:
//
//   - It is refused when the stay is over, when the job does not wait any more, and the
//     second time.
//   - It is in the Wait of the job, so the job gets it once. A job that is interrupted
//     before or while it erases asks again.
//   - The job compares everything once more when it has the drive for itself, and again right
//     before it erases. The drive compares the cartridge too, in the same operation.
//   - It is for what the question has said. If more files would be lost by then, the job asks
//     again; see library.Loss.
//
// In every doubt, the job asks again instead.
package blanktape

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// Erase is the kind of the question whether the tape in the drive may be erased.
const Erase = problem.Erase

const (
	// ActionErase is the only answer to it. Whoever does not want that inserts another tape.
	ActionErase = problem.ActionErase
	// Word is what the user types.
	Word = "ERASE"
)

// Drives is what this package needs from *drives.Registry.
type Drives interface {
	Get(serial string) (drives.Drive, error)
}

// Finder finds blank tapes. It is safe for concurrent use.
type Finder struct {
	store   *store.Store
	library *library.Library
	drives  Drives
}

// New returns a finder.
func New(st *store.Store, l *library.Library, d Drives) *Finder { return &Finder{st, l, d} }

// Question is what the problem stores: what is in the drive, as far as anybody can find out
// without writing to the tape.
type Question struct {
	// These say which tape it is, and since when it has been in the drive.
	Cartridge string `json:"cartridge"`
	Content   string `json:"content"` // of tape.Content
	UUID      string `json:"uuid"`
	Stay      string `json:"stay"`

	Name       string          `json:"name"` // what the user may recognise it by
	Generation tape.Generation `json:"generation"`
	// Found is nil if LTFS cannot read the tape.
	Found *Found `json:"found"`
	// Archive is set if a tapeshelf has written the tape, this one or another one.
	Archive *Archive `json:"archive"`
	// Known is set if the tape was in the library of this one.
	Known *Known `json:"known"`
	// Again means that somebody has answered the last question, but more would have been lost by
	// then than it had said.
	Again bool `json:"again,omitempty"`
	// NoEnd means that the tape has no end of data; see tape.EndMissing.
	NoEnd bool `json:"no_end,omitempty"`
}

// Found says what LTFS finds on a tape.
type Found struct {
	Files int64 `json:"files"`
	Bytes int64 `json:"bytes"`
	// Folders are the first ones at the top of the tape.
	Folders []string `json:"folders"`
}

// Archive is how a tape of tapeshelf describes itself.
type Archive struct {
	Tape       string `json:"tape"`
	Collection string `json:"collection"`
	Volume     int    `json:"volume"`
	Copy       int    `json:"copy"`
}

// Known is a tape of the library that nobody counts on any more.
type Known struct {
	Tape      string            `json:"tape"`
	Condition library.Condition `json:"condition"`
	// OnlyFiles and OnlyBytes are the files on it that exist nowhere else, as far as the
	// catalog knows.
	OnlyFiles int64 `json:"only_files"`
	OnlyBytes int64 `json:"only_bytes"`
	// NotSeenFiles and NotSeenBytes are those that count as on the NAS although no scan has seen
	// them there since the catalog came back from the tapes.
	NotSeenFiles int64 `json:"not_seen_files"`
	NotSeenBytes int64 `json:"not_seen_bytes"`
	// Unknown means that the tape can have files that the catalog does not know.
	Unknown bool `json:"unknown"`
}

// loss is what the question has said about what would be lost.
func (q *Question) loss() library.Loss {
	if q.Known == nil {
		return library.Loss{}
	}
	k := q.Known
	return library.Loss{Nowhere: catalog.Amount{Files: k.OnlyFiles, Bytes: k.OnlyBytes}, NotSeen: catalog.Amount{Files: k.NotSeenFiles, Bytes: k.NotSeenBytes}, Unknown: k.Unknown}
}

// Find returns the tape in the drive of the job if the job may format it now. Otherwise the
// first result is nil, and the outcome says what the job waits for. becomes is the number
// that the tape gets, or "".
//
// Between Find and the format, nothing may happen that takes long: call it again then. If
// the user has allowed it, Find erases the tape, so check first whether the job still needs
// one. See Answered.
func (f *Finder) Find(ctx context.Context, run *job.Run, becomes string) (*tape.Tape, job.Outcome, error) {
	in, out, err := f.find(ctx, run, becomes)
	if errors.Is(err, tape.ErrWrongTape) || errors.Is(err, tape.ErrNoTape) {
		// Somebody has exchanged the tape in the meantime. The engine calls Look for the one
		// that is there now, and then the job.
		return nil, Wait(run, "The tape left the drive.", nil, becomes), nil
	}
	return in, out, err
}

func (f *Finder) find(ctx context.Context, run *job.Run, becomes string) (*tape.Tape, job.Outcome, error) {
	drive := run.Drive()
	again := false
	if Answered(run) {
		id := run.Wait.Problem
		run.Wait = nil // it counts once
		out, err := f.erase(ctx, run, id, becomes)
		if again = errors.Is(err, library.ErrMoreLost); again {
			err = run.Log("More would be lost with the tape now than the question has said, so nothing was erased.")
		}
		if out != nil || err != nil {
			if out == nil {
				out = &job.Outcome{}
			}
			return nil, *out, err
		}
	}
	in, err := tape.Inside(ctx, drive)
	if err != nil {
		return nil, job.Outcome{}, err
	}
	if in == nil {
		return nil, Wait(run, "", nil, becomes), nil
	}
	another := func(why string, number string) (*tape.Tape, job.Outcome, error) {
		out := Another(run, why, in, number, becomes)
		return nil, out, out.Eject(drive)
	}
	if unfit := tape.Unfit(in, drive.Info()); unfit != "" && !worthAsking(in, drive.Info()) {
		numbers, err := f.library.Numbers(ctx, []string{in.KnownUUID()})
		if err != nil {
			return nil, job.Outcome{}, err
		}
		if number := numbers[in.KnownUUID()]; in.KnownUUID() != "" && number != "" {
			return another(unfit, number)
		}
		return nil, Useless(run, unfit, in, "", becomes), drive.Eject()
	}
	known, err := f.library.Cartridge(ctx, *in)
	if err != nil {
		return nil, job.Outcome{}, err
	}
	blank := in.Content == tape.ContentBlank
	switch {
	case blank && known.Keep != "" && known.Tape.Condition != library.Replaced:
		number := known.Tape.ID
		return another(fmt.Sprintf("This cartridge is %s, and the catalog still counts on it, although it is blank. If it was erased, mark %s as destroyed first.", number, number), number)
	case blank:
		return in, job.Outcome{}, nil
	case known.Keep != "":
		return another(known.Keep, known.Tape.ID)
	case in.WriteProtected:
		return nil, Useless(run, fmt.Sprintf("The tape “%s” is not blank, and it is write-protected. If it may be erased, slide the red tab on the cartridge back and insert it again.", in.KnownAs()), in, "", becomes), drive.Eject()
	}
	out, err := f.ask(ctx, run, in, known, again)
	return nil, out, err
}

// worthAsking reports whether a tape has data and is one that the drive can identify and that
// tapeshelf would use. Any other tape is ejected without a question. The label of LTFS is enough for a tape
// without an end of data, because all that can be done with such a tape is to erase it.
func worthAsking(in *tape.Tape, drive tape.DriveInfo) bool {
	return in.Cartridge != "" && tape.Refusal(drive, in) == "" && (in.Content == tape.ContentVolume || in.Content == tape.ContentOther || in.LabelUUID != "")
}

// Asks reports whether a job that needs a blank tape would ask about this one. It is false for a
// blank tape, and for one that the job would eject. Asks gives no consent and changes nothing:
// Find looks at the tape again when the job has the drive.
func (f *Finder) Asks(ctx context.Context, in tape.Tape, drive tape.DriveInfo) (bool, error) {
	if in.WriteProtected || !worthAsking(&in, drive) {
		return false, nil
	}
	known, err := f.library.Cartridge(ctx, in)
	return err == nil && known.Keep == "", err
}

// Answered reports whether the job is called because the user has allowed to erase the tape.
func Answered(run *job.Run) bool {
	w := run.Wait
	return w != nil && w.Reason == job.ReasonDecision && w.Problem != 0 && w.Answer == ActionErase
}

// Ejected is a tape that was not the right one.
type Ejected struct {
	Tape   *tape.Tape
	Number string // in the library, or ""
}

// Wait asks for a blank tape. why says what was wrong with the one in the drive, in whole
// sentences; it can be "", and wrong can be nil.
func Wait(run *job.Run, why string, wrong *Ejected, becomes string) job.Outcome {
	wait := wait(run)
	if wrong != nil {
		wait.WrongTape, wait.WrongNumber = wrong.Tape.KnownAs(), wrong.Number
	}
	return ask(run, wait, why, becomes)
}

// Another is Wait for a tape that the caller ejects because it is another one; see job.Another.
func Another(run *job.Run, why string, in *tape.Tape, number, becomes string) job.Outcome {
	wait := wait(run)
	return ask(run, wait, job.Another(run.Drive(), &wait, in, number, why), becomes)
}

// Useless is Wait for a tape that the caller ejects because nobody can use it as it is; see
// job.Useless.
func Useless(run *job.Run, why string, in *tape.Tape, number, becomes string) job.Outcome {
	wait := wait(run)
	return ask(run, wait, job.Useless(run.Drive(), &wait, in, number, why), becomes)
}

func wait(run *job.Run) job.Wait {
	return job.Wait{Reason: job.ReasonBlankTape, Generation: run.Drive().Info().Generation}
}

func ask(run *job.Run, wait job.Wait, why, becomes string) job.Outcome {
	if becomes != "" {
		becomes = " It becomes " + becomes + "."
	}
	run.Detail(strings.TrimSpace(fmt.Sprintf("%s Insert a blank %s tape.%s", why, wait.Generation.Printed(), becomes)))
	return job.WaitFor(wait)
}

// ask looks at what is on the tape and asks the user whether it may be erased. again is as in Question.
func (f *Finder) ask(ctx context.Context, run *job.Run, in *tape.Tape, known library.Cartridge, again bool) (job.Outcome, error) {
	drive := run.Drive()
	info := drive.Info()
	q := Question{Cartridge: in.Cartridge, Content: in.Content.String(), UUID: in.KnownUUID(), Name: in.KnownAs(), Generation: in.Generation, Again: again}
	if t := known.Tape; t != nil {
		q.NoEnd = t.NoEndAt != nil && t.UUID == in.KnownUUID()
		q.Known = &Known{
			Tape: t.ID, Condition: t.Condition, OnlyFiles: known.Nowhere.Files, OnlyBytes: known.Nowhere.Bytes,
			NotSeenFiles: known.NotSeen.Files, NotSeenBytes: known.NotSeen.Bytes, Unknown: known.Unknown,
		}
	}
	if in.Content == tape.ContentVolume {
		run.Detail(fmt.Sprintf("Looking at what is on the tape “%s”.", in.KnownAs()))
		if err := q.look(ctx, drive); err != nil {
			return job.Outcome{}, err
		}
	}
	// The question is about the tape that is there after all that.
	now, stay, err := f.inside(ctx, run)
	if err != nil {
		return job.Outcome{}, err
	}
	if now == nil || stay == "" || !q.about(now) {
		return job.Outcome{}, tape.ErrWrongTape
	}
	q.Stay, q.NoEnd = stay, q.NoEnd || now.End == tape.EndMissing

	run.Detail(fmt.Sprintf("%s Type %s to erase it and use it, or insert a blank %s tape instead.", q.Text(), Word, info.Generation.Printed()))
	question := problem.New{Kind: Erase, Drive: info.Serial, Message: q.Text(), Facts: q}
	if q.Known != nil {
		question.Tape = q.Known.Tape
	}
	return job.WaitFor(job.Wait{Reason: job.ReasonDecision, Generation: info.Generation, Otherwise: job.ReasonBlankTape}).Opening(question), nil
}

// Text says which tape it is. It does not say that nothing was written to it, because an
// interrupted job may have done that.
func (q *Question) Text() string {
	is := "It is not in the catalog."
	switch {
	case q.Known != nil:
		is = fmt.Sprintf("It was %s, which is marked as %s.", q.Known.Tape, q.Known.Condition)
	case q.Archive != nil:
		is = "It is not in this catalog, but tapeshelf has written it."
	}
	if q.NoEnd {
		is += " " + NoEnd
	}
	if q.Again {
		is += " " + MoreLost
	}
	return fmt.Sprintf("The tape “%s” is not blank. %s", q.Name, is)
}

// MoreLost says why the job asks again; see Question.Again.
const MoreLost = "More may be lost with it now than the last question said, so nothing was erased."

// NoEnd is a sentence about a tape that has lost its end of data; see Question.NoEnd.
const NoEnd = "It has no end of data after a power cut, so all that can be done with it here is to erase it."

// maxFolders is how many folders the question names.
const maxFolders = 8

// look reads what is on a volume. It never writes: a mount for writing would repair the
// volume of somebody else.
func (q *Question) look(ctx context.Context, drive tape.Drive) (err error) {
	mode := tape.ReadOnly
	if q.NoEnd {
		mode = tape.ReadNoEnd
	}
	v, err := drive.Mount(ctx, mode)
	if errors.Is(err, tape.ErrNoEnd) { // LTFS has found it out just now
		v, err = drive.Mount(ctx, tape.ReadNoEnd)
	}
	if err != nil {
		return interrupted(ctx, err)
	}
	defer func() { err = errors.Join(err, interrupted(ctx, v.Unmount())) }()
	files, err := v.List(ctx)
	if err != nil {
		return interrupted(ctx, err)
	}
	found := &Found{}
	for _, file := range files {
		if ontape.Own(file.Path) {
			continue
		}
		found.Files++
		found.Bytes += file.Size
		if top, _, deeper := strings.Cut(path.Clean(file.Path), "/"); deeper && len(found.Folders) < maxFolders && !slices.Contains(found.Folders, top) {
			found.Folders = append(found.Folders, top)
		}
	}
	q.Found = found
	switch described, err := ontape.Open(ctx, v); {
	case err == nil:
		q.Archive = &Archive{Tape: described.Tape, Collection: described.Collection.Name, Volume: described.Volume, Copy: described.Copy}
	case errors.Is(err, ontape.ErrNewer), errors.Is(err, ontape.ErrDamaged):
		q.Archive = &Archive{}
	default:
		return interrupted(ctx, err)
	}
	return nil
}

// interrupted keeps the errors after which nobody knows what is in the drive. Any other one
// only means that the tape cannot be read, which the question says.
func interrupted(ctx context.Context, err error) error {
	for _, gone := range []error{tape.ErrDriveGone, tape.ErrNoTape, tape.ErrWrongTape, tape.ErrBusy} {
		if errors.Is(err, gone) {
			return err
		}
	}
	return ctx.Err()
}

// inside returns the tape in the drive and its stay, or nil.
func (f *Finder) inside(ctx context.Context, run *job.Run) (*tape.Tape, string, error) {
	in, err := tape.Inside(ctx, run.Drive())
	if in == nil || err != nil {
		return nil, "", err
	}
	d, err := f.drives.Get(run.Drive().Info().Serial)
	if err != nil {
		return nil, "", err
	}
	if d.Loaded == nil || !same(in, &d.Loaded.Cartridge) {
		return nil, "", nil
	}
	return in, d.Loaded.Stay, nil
}

func same(a, b *tape.Tape) bool {
	return a.Cartridge == b.Cartridge && a.Content == b.Content && a.KnownUUID() == b.KnownUUID() && a.WriteProtected == b.WriteProtected
}

// about reports whether the question is about a tape. Whether it is the same stay is for the
// caller.
func (q *Question) about(in *tape.Tape) bool {
	return q.Cartridge != "" && in.Cartridge == q.Cartridge && in.Content.String() == q.Content && in.KnownUUID() == q.UUID && !in.WriteProtected
}

// erase erases the tape about which the user has answered a question, if that tape is still
// there. The error is library.ErrMoreLost if the question has not said enough. Without an
// outcome and an error, Find goes on with whatever is in the drive: with a tape that is blank
// now, or with one that the answer was not about.
func (f *Finder) erase(ctx context.Context, run *job.Run, id int64, becomes string) (*job.Outcome, error) {
	p, err := problem.Get(ctx, f.store.Read(), id)
	if err != nil {
		return nil, err
	}
	var q Question
	if err := p.Facts(&q); err != nil {
		return nil, err
	}
	there := func() (bool, error) {
		in, stay, err := f.inside(ctx, run)
		if err != nil {
			return false, err
		}
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if p.Kind == Erase && p.Job == run.ID && p.Drive == run.Drive().Info().Serial && in != nil && stay != "" && stay == q.Stay && q.about(in) {
			return true, nil
		}
		return false, run.Log("The tape in the drive is not the one any more that was going to be erased, so nothing was erased.")
	}
	if ok, err := there(); !ok {
		return nil, err
	}
	in := tape.Tape{Cartridge: q.Cartridge, Volume: tape.VolumeInfo{UUID: q.UUID}}
	err = f.library.Change(ctx, func(t *library.Tx) error { return t.Erase(in, q.loss()) })
	if refused, ok := errors.AsType[*fault.Error](err); ok && refused.Code == fault.Conflict {
		return nil, nil // the library counts on it again, so Find ejects it
	}
	if err != nil {
		return nil, err
	}
	run.Detail(fmt.Sprintf("Erasing the tape “%s”.", q.Name))
	if err := run.Log("Erasing the tape “%s” with the cartridge number %s, because the user has typed %s.", q.Name, q.Cartridge, Word); err != nil {
		return nil, err
	}
	// Storing that took a moment, and somebody could have pressed the button of the drive. So
	// this is the check that counts. Erase makes one more.
	if ok, err := there(); !ok {
		return nil, err
	}
	wrong := &Ejected{Tape: &tape.Tape{Cartridge: q.Cartridge, Label: q.Name}}
	switch err := run.Drive().Erase(ctx, q.Cartridge); {
	case errors.Is(err, tape.ErrMedia), errors.Is(err, tape.ErrWriteProtected):
		return new(Wait(run, "The drive could not erase the tape “"+q.Name+"”, and has ejected it. Do not use that tape any more.", wrong, becomes)), run.Drive().Eject()
	case err != nil:
		if ctx.Err() != nil {
			run.Detail("Erasing was interrupted, so nobody knows what is on the tape now. To use it, insert it when a job asks for a blank tape, and type " + Word + ".")
		}
		return nil, err
	}
	after, err := tape.Inside(ctx, run.Drive())
	if err != nil {
		return nil, err
	}
	if after == nil || after.Cartridge != q.Cartridge {
		return nil, tape.ErrWrongTape
	}
	if after.Content != tape.ContentBlank {
		return new(Wait(run, "The tape “"+q.Name+"” is not blank after it was erased, so it was ejected. Do not use it any more.", wrong, becomes)), run.Drive().Eject()
	}
	return nil, run.Log("The tape is blank now.")
}

// Look is job.Kind.Look for a job that waits for Find.
func (f *Finder) Look(ctx context.Context, w job.Wait, drive tape.DriveInfo, status tape.Status) (job.Sight, error) {
	if w.Reason != job.ReasonDecision {
		switch {
		case status.Tape == nil:
			return job.NotYet, nil
		case tape.Unfit(status.Tape, drive) == "":
			return job.Right, nil
		}
		return job.Wrong, nil // Find says why, or asks
	}
	p, err := problem.Get(ctx, f.store.Read(), w.Problem)
	if err != nil {
		return job.NotYet, err
	}
	var q Question
	if err := p.Facts(&q); err != nil {
		return job.NotYet, err
	}
	d, err := f.drives.Get(drive.Serial)
	switch {
	case err != nil:
		return job.NotYet, err
	case d.Loaded != nil && d.Loaded.Stay == "":
		return job.NotYet, nil // the drive does not answer
	case d.Loaded == nil || d.Loaded.Stay != q.Stay:
		return job.Wrong, nil // the question is over
	case w.Answer != "":
		return job.Right, nil
	}
	return job.NotYet, nil
}

// Answer lets a job erase the tape about which it has asked. confirm must be Word, and the
// tape must still be in the drive.
func (f *Finder) Answer(ctx context.Context, jobs *job.Engine, id int64, confirm string) (*job.Job, error) {
	if confirm != Word {
		return nil, fault.New(fault.ConfirmRequired, "Everything on the tape is lost when it is erased. To confirm that, send {\"action\": %q, \"confirm\": %q}.", ActionErase, Word)
	}
	return jobs.Answer(ctx, id, ActionErase, func(q *gen.Queries, p *problem.Problem, serial string) error {
		return f.check(ctx, q, p, serial)
	})
}

// check is called in the transaction of the answer, so that the tape cannot count in the
// library again, and the job cannot do anything else, before the answer is stored.
func (f *Finder) check(ctx context.Context, q *gen.Queries, p *problem.Problem, serial string) error {
	var question Question
	if err := p.Facts(&question); err != nil {
		return err
	}
	if p.Kind != Erase || p.Drive != serial {
		return problem.Over(p.ID)
	}
	d, err := f.drives.Get(serial)
	switch {
	case err != nil:
		return err
	case d.State == drives.StateGone:
		return tape.ErrDriveGone
	case d.State == drives.StateBusy:
		return fault.New(fault.DriveBusy, "The drive is busy. Try again in a moment.")
	case d.Loaded == nil || d.Loaded.Stay == "" || d.Loaded.Stay != question.Stay || !question.about(&d.Loaded.Cartridge):
		return fault.New(fault.WrongTape, "The tape about which tapeshelf has asked is not in the drive any more, or somebody has taken it out in the meantime. Nothing was erased.")
	}
	t, err := f.library.In(ctx, q)
	if err != nil {
		return err
	}
	if c := t.Cartridge(d.Loaded.Cartridge); c.Keep != "" {
		return fault.New(fault.Conflict, "%s Nothing was erased.", c.Keep)
	}
	return nil
}
