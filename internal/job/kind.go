package job

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// Kind is one kind of job, such as writing a collection to tape. The engine
// calls Step for one step after the other, and stores before and after each call
// where the job is. "Jobs" in AGENTS.md shows how to write a kind.
//
// What a kind must keep to:
//
//   - A call of Step or Resume leaves nothing behind in memory or in the drive.
//     It unmounts what it has mounted, and what the next call needs is in the
//     checkpoint (Run.Save) or in the catalog. The next call may come days later,
//     in another process and with another tape in the drive.
//   - When the context ends, the call returns soon, with the tape in a safe state
//     and the error of the context. The user has cancelled the job or the server
//     stops; the engine knows which. Run.Save still works then.
//   - Every method may be called for several jobs at once, one for each drive.
//   - An error, also a panic, fails the job for good. For what the user can solve,
//     return WaitFor or Stop. A *fault.Error is shown to the user as it is. Only
//     tape.ErrDriveGone and tape.ErrInUse are different: the job waits for the drive, and then
//     Resume is called, as after a restart.
//   - A goroutine that a kind starts must not panic: that ends the process.
type Kind interface {
	// Describe checks the parameters of a new job and says what it will do. It
	// changes nothing. The user sees its *fault.Error, such as for a parameter
	// that is wrong.
	Describe(ctx context.Context, params json.RawMessage) (Description, error)

	// Step does the work of run.Step(). The engine calls it again for the same
	// step after the job has waited, was paused or stopped, so it looks at its
	// checkpoint first and goes on from there.
	Step(ctx context.Context, run *Run) (Outcome, error)

	// Resume is called before Step when the last call could not finish, because the
	// process ended or the drive was gone. The step may have done anything between
	// nothing and all of its work since the last checkpoint. Resume finds out, for
	// example by comparing the tape with the catalog, and corrects the checkpoint.
	// Then it returns Continue, or End if the step turns out to be over. It may
	// also wait or stop like Step, such as for the tape; it is then called again
	// later.
	Resume(ctx context.Context, run *Run) (Outcome, error)

	// Look says whether a waiting job can go on. The engine calls it every few
	// seconds, whenever the drive answers. It must be quick and change nothing.
	// status is the last answer of the drive and can be some seconds old, so Step
	// checks again whatever Look has said.
	Look(ctx context.Context, job Record, drive tape.DriveInfo, status tape.Status) (Sight, error)

	// Cleanup frees what a job used outside the catalog and the tape, such as
	// staging space. It is called after every job that has started, whether it is
	// done, cancelled or failed, and it has no drive. After an error or the end of
	// the process it is called again.
	Cleanup(ctx context.Context, job Record) error
}

// ReadParams reads the parameters of a new job. An unknown one is an error.
func ReadParams(raw json.RawMessage, into any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	return decoder.Decode(into)
}

// Description is what is known about a job when it is created.
type Description struct {
	Title      string
	Collection string // slug, or ""
	// Tapes are the numbers of the tapes that the job needs, as far as they are
	// known, in the order in which it uses them. Run.SetTapes changes them.
	Tapes []string
	// TapeIndex and TapeCount are those of Job. Run.SetTapeCount changes them.
	TapeIndex, TapeCount int
	// Access is what the job does with its tapes. It decides with the role of a
	// drive whether the drive gets the job. Run.SetNext changes it.
	Access Access
	// Next are the tapes with which the job begins, if those are not all Tapes. See Run.SetNext.
	Next []string
	// Drive is the serial number of the only drive that may run the job. Usually
	// it is "", for any drive that can use the tapes.
	Drive string
	// Pair is set for a job that goes on faster with two drives. Its kind must be a Pairer then.
	// Access, Next and Drive say what it does with one drive.
	Pair  *Pair
	Steps []string // at least one
	Total Amount   // zero when it is not known yet
	// Refuse is optional. It decides whether the job may be added next to the
	// unfinished ones, which it gets in their order, and returns a *fault.Error if
	// not. The engine calls it in the transaction that adds the job, so two
	// requests at the same time cannot both pass. It must be quick and must not
	// call the engine.
	Refuse func(unfinished []Job) error
	// Added is optional. The engine calls it in the transaction that adds the job, for
	// what must be true or stored together with it, such as the number of a new tape.
	// The tapes that it returns take the place of Tapes, and committed is called after
	// the transaction, if it is not nil. An error means that there is no job. What it
	// stores is the matter of Ender, when the job ends.
	Added func(ctx context.Context, q *gen.Queries, job int64) (tapes []string, committed func(), err error)
	// Items are the items of the catalog that the job would do now, for lists that show what
	// waits in the queue. Run.SetItems replaces them.
	Items []int64
	// Details are optional, and only for DryRun: what the kind knows besides, for whoever
	// shows what the job would do.
	Details any
}

// Follower is an optional part of a Kind, for one whose jobs do what there is to do when
// they begin with it, and not what there was when they were added.
type Follower interface {
	// Follow is Describe for a job that is there already and has not begun with its items.
	// Refuse is not called. If the job has nothing left to do, the error is ErrNothingLeft.
	Follow(ctx context.Context, job Record) (Description, error)
}

// Chooser is an optional part of a Kind, for one that writes what is on other tapes and chooses a drive
// for that when the job is added. Every job of such a kind needs a drive for copies, also while it
// only reads: nothing is read that nobody could write.
type Chooser interface {
	// Choose chooses again, because the roles have changed. The result is nil if the job has begun to
	// write: then it stays as it was planned. ErrNoDrive means that no drive can do it now. It is called
	// in the transaction that changes the roles, so it reads only with q.
	Choose(ctx context.Context, q *gen.Queries, job Record) (*Choice, error)
	// Fits says whether a drive with a role can begin such a job alone, or write in it. It allows
	// drives.Copies at least. A job that has begun goes on in every drive for copies.
	Fits(role drives.Role) bool
}

// Presenter is an optional part of a Kind, for one that does not count its tapes and does not use all of
// them at once, such as a copy.
type Presenter interface {
	// Present returns which of its tapes the job uses in the step that begins or goes on now, the one that it
	// writes last. The engine stores that in the transaction that changes the step, so nobody ever sees
	// a step with the tapes of another one. It goes by the last checkpoint, which a new job does not
	// have. tapes are those of the job, and two means that it has a Pair. It must be quick, and must not
	// call the engine. Run.SetPresent is for a change within a step.
	Present(job Record, tapes []string, two bool) ([]string, error)
}

// Choice is what Description says about the drives.
type Choice struct {
	Drive string
	Pair  *Pair
	// Title and Steps are for a job that has never started. Without them, it keeps its own.
	Title string
	Steps []string
}

// ErrNoDrive says that no drive can do a job. See Chooser.
var ErrNoDrive = errors.New("no drive can do the job")

// ErrNothingLeft says that a job has nothing left to do. See Follower.
var ErrNothingLeft = errors.New("the job has nothing left to do")

// Ender is an optional part of a Kind, for one that keeps something in the catalog for
// each job until it ends, such as the number of a tape that nobody has formatted yet.
type Ender interface {
	// Ended is called in the transaction in which a job ends, whether it is done,
	// cancelled or failed, as ended.State says, and in the one that removes a job from the
	// queue, also if it has never started. A job that is removed counts as cancelled.
	// committed is called after the transaction, if it is not nil.
	//
	// The job cannot end as long as this returns an error. So it must not refuse
	// anything, and only pass on the errors of the database.
	Ended(ctx context.Context, q *gen.Queries, ended Record) (committed func(), err error)
}

// Access is what a job does with its tapes. If it does several things, the last
// one in this order counts.
type Access string

const (
	// ReadTape is for jobs that write nothing.
	ReadTape Access = "read"
	// WriteNewTape is for jobs that write only to tapes that they format.
	WriteNewTape Access = "new"
	// AppendToTape is for jobs that also add to a tape with files on it.
	AppendToTape Access = "append"
	// WriteCopy is for jobs that go on with a tape which becomes a copy of one that is there. The
	// role of a drive can allow that without new volumes.
	WriteCopy Access = "copy"
)

// The names of steps.
const (
	StepSummary  = "summary" // asks the exporter of the collection
	StepPrepare  = "prepare" // runs a command of the user, and scans
	StepPlan     = "plan"
	StepFormat   = "format"
	StepRead     = "read"
	StepWrite    = "write"
	StepVerify   = "verify"
	StepFinalize = "finalize"
	StepClean    = "clean"
)

var stepNames = []string{StepSummary, StepPrepare, StepPlan, StepFormat, StepRead, StepWrite, StepVerify, StepFinalize, StepClean}

// Outcome is how a call of Step or Resume ended. Make it with End, Continue,
// WaitFor, Pause or Stop.
type Outcome struct {
	how     ending
	steps   []string
	wait    Wait
	message string
	warning bool // the step ended, and message says what was wrong
	problem int64
	opens   *problem.New
	retry   *Retry
	// instead means that the steps take the place of this one too.
	instead bool
	// interrupted means that the call could not finish, so Resume comes next.
	interrupted bool
}

// End means that the step is over. The next one follows, or the job is done.
//
// Steps given here take the place of those that are still pending. So planning
// can choose the steps, and the last step of one volume can add those of the
// next.
func End(steps ...string) Outcome { return Outcome{how: ended, steps: steps} }

// EndWithWarning is End for a step that could not do what it should, and that is no reason to
// stop the job. message is for the user, like that of Stop.
func EndWithWarning(message string) Outcome {
	return Outcome{how: ended, warning: true, message: message}
}

// Instead means that the step cannot do its work in this way, and has done nothing. The steps
// given here take its place and that of those after it.
func Instead(steps ...string) Outcome { return Outcome{how: ended, steps: steps, instead: true} }

// Continue is for Resume only: the checkpoint is right again, call Step.
func Continue() Outcome { return Outcome{how: goesOn} }

// WaitFor means that the step cannot go on before something has happened. Set
// the reason and what the user must know. Look decides when the job goes on;
// for ReasonDrive the engine does, see there.
func WaitFor(w Wait) Outcome { return Outcome{how: waits, wait: w, problem: w.Problem} }

// Aside changes WaitFor for a job that must not keep others from running while nobody comes with
// the tape. They get the drive, and the job goes on when its tape is inserted and no other one
// runs. A question about the tape in the drive still keeps it, because then somebody is there.
func (o Outcome) Aside() Outcome {
	o.wait.Aside = o.how == waits && o.wait.Reason.forTape()
	return o
}

// AsksForBlank reports whether the outcome asks for a blank tape, and not about one.
func (o Outcome) AsksForBlank() bool { return o.how == waits && o.wait.Reason == ReasonBlankTape }

// InPlaceOfNoEnd says that the job has asked for a tape in place of one that has no end of data after a power
// cut. name and number are those of Wait.OutTape. If a wrong tape was inserted since, the user has to read about that one.
func (o Outcome) InPlaceOfNoEnd(name, number string) Outcome {
	if w := &o.wait; w.WrongTape == "" {
		w.OutTape, w.OutNumber, w.OutNoEnd = name, number, true
	}
	return o
}

// Eject takes the tape out of the drive for a step that waits for another one, unless Another has
// left it there. Call it after Another, in place of d.Eject.
func (o Outcome) Eject(d tape.Drive) error {
	if o.wait.Kept != "" {
		return nil
	}
	return d.Eject()
}

// WaitsForTape reports whether the outcome asks somebody to insert a tape.
func (o Outcome) WaitsForTape() bool { return o.how == waits && o.wait.Reason.forTape() }

// Ends reports whether the step is over.
func (o Outcome) Ends() bool { return o.how == ended }

// Pause answers Run.PauseRequested. Use it only after that has returned true.
func Pause() Outcome { return Outcome{how: paused} }

// Stop means that something went wrong and the user must decide. The drive is
// free for other jobs, and Step is called again after Engine.Resume. message is
// for the user. problem is the id of the problem, or 0.
func Stop(message string, problem int64) Outcome {
	return Outcome{how: stopped, message: message, problem: problem}
}

// Retry says how a job tries again by itself.
type Retry struct {
	// Every is the time until the next try, and For how long the job goes on trying since the
	// problem began.
	Every, For time.Duration
	// Waiting is what the user reads meanwhile, and GivenUp after the last try.
	Waiting, GivenUp string
}

// TryAgain means that something from outside that comes back by itself is gone, such as a
// share. The job waits with ReasonSource and calls the step again after Retry.Every, also
// if the server was restarted meanwhile, and stops after Retry.For. Add the problem with
// Opening. It stays the same one until the step ends in another way or calls Run.Solved. So
// for how long the job has tried already is in the database.
func TryAgain(r Retry) Outcome {
	return Outcome{how: waits, wait: Wait{Reason: ReasonSource}, retry: &r}
}

// Opening adds a new problem to WaitFor, TryAgain or Stop. It is stored together with the
// state of the job, and is open as long as the job is in that state. The answer of the user
// comes in Wait.Answer of the next call; see Engine.Answer. Without a message, the problem
// gets the one of the step.
func (o Outcome) Opening(p problem.New) Outcome {
	o.opens = &p
	return o
}

// check returns an error for an outcome that the kind must not return.
func (o Outcome) check(resuming, pauseRequested bool) error {
	switch o.how {
	case noEnding:
		return fmt.Errorf("the kind returned neither an outcome nor an error")
	case goesOn:
		if !resuming {
			return fmt.Errorf("the kind returned Continue from Step")
		}
	case paused:
		if !pauseRequested {
			return fmt.Errorf("the kind returned Pause without a request")
		}
	case waits:
		if !o.wait.Reason.valid() {
			return fmt.Errorf("the kind waits for the unknown reason %q", o.wait.Reason)
		}
	case ended:
		return checkSteps(o.steps)
	}
	return nil
}

func checkSteps(names []string) error {
	for _, name := range names {
		if !slices.Contains(stepNames, name) {
			return fmt.Errorf("%q is not the name of a step", name)
		}
	}
	return nil
}

// Wait is what a job waits for.
type Wait struct {
	Reason Reason `json:"reason"`
	// Tape is the number of the tape that the user shall insert, if it has one.
	Tape       string          `json:"tape,omitempty"`
	Generation tape.Generation `json:"generation,omitempty"`
	// WrongTape is the tape that was inserted instead, as the user knows it. WrongNumber is
	// its number, if it is one of the library.
	WrongTape   string `json:"wrong_tape,omitempty"`
	WrongNumber string `json:"wrong_number,omitempty"`
	// OutTape and OutNumber are the same for a tape that the job has ejected although nobody
	// has made a mistake, because a job had used it before. See Another.
	OutTape   string `json:"out_tape,omitempty"`
	OutNumber string `json:"out_number,omitempty"`
	// OutNoEnd means that it has no end of data after a power cut; see tape.EndMissing.
	OutNoEnd bool `json:"out_no_end,omitempty"`
	// Kept is the wrong tape if it is one of the catalog, which the job has left in the drive: its
	// cartridge and the UUID of its volume, see Another. As long as that tape is in the drive, the
	// engine does not ask Look, so nothing looks at it again and again.
	Kept string `json:"kept,omitempty"`
	// Problem is the id of the problem that the user must answer, or 0.
	Problem int64 `json:"problem,omitempty"`
	// Otherwise is for ReasonDecision, if the question is about the tape in the drive: the
	// reason that takes its place when the user skips the job, because the tape is the
	// matter of the next job then.
	Otherwise Reason `json:"otherwise,omitempty"`
	// Aside means that the job waits without keeping the drive, like one that the user has
	// skipped. See Outcome.Aside.
	Aside bool `json:"aside,omitempty"`

	// Drive is the serial number of the drive in which the tape belongs, for a job that uses two,
	// and Also is what belongs in the other one, if that is missing too. See Outcome.InBoth. For
	// ReasonDrive, Drive is the one that is gone, if it is not that of the job.
	Drive string  `json:"drive,omitempty"`
	Also  *Wanted `json:"also,omitempty"`

	// The engine sets the rest.

	// Answer is the action that the user has chosen for the problem of the job. The kind
	// gets it once, in the first call after the wait or the stop. A call that is interrupted
	// has to ask again.
	Answer string    `json:"answer,omitempty"`
	Since  time.Time `json:"since"`
	// SnoozedUntil is when the user wants to be reminded. It changes nothing
	// else: the job goes on as soon as it can. It becomes nil at that time.
	SnoozedUntil *time.Time `json:"snoozed_until,omitempty"`
	// Outage is for ReasonDrive.
	Outage *outage `json:"outage,omitempty"`
	// RetryAt is for TryAgain: when the step is called again without an answer.
	RetryAt *time.Time `json:"retry_at,omitempty"`
}

// Wanted is a tape that belongs in a drive.
type Wanted struct {
	Reason     Reason          `json:"reason"` // ReasonTape or ReasonBlankTape
	Tape       string          `json:"tape,omitempty"`
	Generation tape.Generation `json:"generation,omitempty"`
	Drive      string          `json:"drive"` // serial number
}

// outage counts how often the drive was gone at the same place of a job.
type outage struct {
	Times int   `json:"times"`
	Ended int   `json:"ended,omitempty"` // how often of these only LTFS had ended
	Step  int64 `json:"step"`
	Bytes int64 `json:"bytes"` // that were done
}

// maxOutages is how often the drive may be gone at one place. After a power cut or a loose
// cable the job goes on, and the next time it gets further. If LTFS ends each time it is
// started, or the drive resets at the same block, trying again would go on for ever.
const maxOutages = 3

// message says what has happened when the job stops because of it. The drive and its LTFS can be in
// another computer.
func (o outage) message() string {
	const (
		cable = "Look at the cable and the power of the drive, and at the log of the server."
		ended = "Something may have stopped it, for example the system because the memory was full, or it has crashed. " +
			"Look at the memory of the computer with the drive, and at the log of tapeshelf there."
		then = " Then continue with the job."
	)
	switch gone := o.Times - o.Ended; {
	case o.Ended == 0:
		return fmt.Sprintf("The drive was gone %d times at the same place of the job, and came back each time. Nothing that counts is lost. ", o.Times) + cable + then
	case gone == 0:
		return fmt.Sprintf("LTFS, the program that works with the tape, ended %d times at the same place of the job, before it was done. Nothing that counts is lost. ", o.Times) + ended + then
	default:
		return fmt.Sprintf("The job was interrupted %d times at the same place. Nothing that counts is lost. The drive was gone %s. %s "+
			"LTFS, the program that works with the tape, ended %s before it was done. ", o.Times, often(gone), cable, often(o.Ended)) + ended + then
	}
}

func often(n int) string {
	if n == 1 {
		return "once"
	}
	return fmt.Sprintf("%d times", n)
}

// Reason says what kind of thing a job waits for.
type Reason string

const (
	ReasonTape      Reason = "tape"
	ReasonBlankTape Reason = "blank_tape"
	// ReasonDrive ends as soon as the drive answers; the engine does not ask Look.
	// After a restart every interrupted job begins with it.
	ReasonDrive    Reason = "drive"
	ReasonSource   Reason = "source"
	ReasonCleaning Reason = "cleaning"
	ReasonDecision Reason = "decision"
)

func (r Reason) valid() bool {
	switch r {
	case ReasonTape, ReasonBlankTape, ReasonDrive, ReasonSource, ReasonCleaning, ReasonDecision:
		return true
	}
	return false
}

// forTape reports whether the job needs a certain tape in the drive.
func (r Reason) forTape() bool { return r == ReasonTape || r == ReasonBlankTape }

// Sight is the answer of Kind.Look.
type Sight int

const (
	// NotYet means that there is nothing new: the job goes on waiting.
	NotYet Sight = iota
	// Right means that what the job waits for is there, so it goes on.
	Right
	// Wrong means that the step must deal with what is there, such as eject a
	// wrong tape, and then probably wait again. The engine calls Step, but only if
	// the job holds the drive: the tape may belong to another job otherwise.
	Wrong
)
