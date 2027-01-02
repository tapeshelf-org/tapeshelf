// Package relay is what the jobs share that bring files from some tapes to a new one: the copy of a
// tape (package copying), the rebuild of a volume, and the move of a collection to tapes of a newer
// generation (both package rebuilding). With one drive, such a job first collects everything in a
// Folder in the staging folder, and needs the new tape only then. With two, the files can go straight
// from one to the other; see straight.go. A move does that once for each old tape; see Joining.
//
//	format    a blank tape becomes one of the library
//	write     staging folder → new tape   every file is compared with what came into the folder
//	verify    the new tape is read back   and its files count from then on
//	finalize  the tape describes itself, and the library learns that it is complete
//
// Nothing is written to a tape but to a blank one, or to the one that the job or an earlier one has
// begun; see package worktape. If that tape turns out to be bad or too small, it is given up: it
// does not count any more, and the job asks for the next blank tape. The files are still in the
// folder.
//
// # What is true when the job ends at any moment
//
// The catalog says which files are on the new tape and which were read back, and the Folder says
// which files it has. So each step looks there first and goes on. Files on the new tape that the
// catalog does not know are there when the job has ended between a sync and its transaction. They
// have the names that the folder has for them, so they are recorded if their size is right, and
// read back like the others.
//
// A drive with a spool has files on its disk that the tape gets later; see spooling.go. They are not
// in the catalog until then, and the next mount of the same job writes them.
package relay

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/buffer"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/words"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/library/checking"
	"github.com/tapeshelf-org/tapeshelf/internal/library/worktape"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/pipeline"
	"github.com/tapeshelf-org/tapeshelf/internal/plan"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/blanktape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// Previews learns which previews are on a tape.
type Previews interface {
	OnTape(ctx context.Context, collection, uuid string, zip int64, hashes []catalog.SHA256) error
}

// Config is what the jobs work with.
type Config struct {
	Log     *slog.Logger
	Store   *store.Store
	Catalog *catalog.Catalog
	Library *library.Library
	Drives  interface{ List() []drives.Drive }
	// Checking reads and compares the old tape.
	Checking *checking.Kind
	// Blank finds the tapes that the jobs format.
	Blank *blanktape.Finder
	// Writer describes the tapes. Its backups are also asked for one after each tape.
	Writer *ontape.Writer
	// Previews may be nil.
	Previews Previews
	Settings func(context.Context) (config.Settings, error)
	// Flows is told how steadily the staging folder was read. nil is for tests without it.
	Flows interface {
		Keep(ctx context.Context, job int64, t buffer.Tape, flows map[string]pipeline.Flow)
	}
	// StagingDir is that of the process, and Free returns how much can still be written to the
	// disk of a folder.
	StagingDir string
	Free       func(dir string) (int64, error)
	// Boot is that of archiving.Config.
	Boot string
}

// Base is a part of a kind of job that writes tapes from a staging folder.
type Base struct {
	Config
	prefix string // of its folders

	// These are for tests. Capacity is that of every new tape if it is not 0, and ThisOne that
	// of the one in the drive.
	Tune     func(*pipeline.Options)
	Capacity int64
	ThisOne  int64

	mu        sync.Mutex
	pipelines map[string]*pipeline.Pipeline // by the serial number of the drive
}

// New returns the base of the kind with a name.
func New(c Config, kind string) *Base {
	if c.Boot == "" {
		c.Boot = "process " + rand.Text() // the next process has another one
	}
	return &Base{Config: c, prefix: "tapeshelf-" + kind + "-", pipelines: map[string]*pipeline.Pipeline{}}
}

// Pipeline returns the one for a drive.
func (b *Base) Pipeline(serial string) *pipeline.Pipeline {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.pipelines[serial] == nil {
		b.pipelines[serial] = pipeline.New()
	}
	return b.pipelines[serial]
}

// In changes the registry inside a transaction. committed publishes it afterwards.
func (b *Base) In(ctx context.Context, q *gen.Queries, f func(*library.Tx) error) (committed func(), err error) {
	tx, err := b.Library.In(ctx, q)
	if err != nil {
		return nil, err
	}
	return func() { b.Library.Publish(tx) }, f(tx)
}

// State is a part of the checkpoint of the job: how far it is with the new tape.
type State struct {
	// Own is the new tape. It has only a number until a blank tape is there.
	worktape.Own
	// Files is how many the staging folder has, at least. Named means that they have the names that
	// they get on a tape which was not empty; see Work.Adds.
	Files int
	Named bool `json:",omitempty"`
	// Names are the names on the new tape for the files of the old one that have another one there;
	// see Joining.
	Names map[string]string `json:",omitempty"`
	// Wrong is a file that the tape has or gets, although it is not the right one, because the folder
	// had something else. It has to go before anything else is written.
	Wrong string `json:",omitempty"`
	// Session is the last mount of the tape for writing, or nil.
	Session *worktape.Session
	// DescribedFrom is when the job began to write the description of the tape.
	DescribedFrom time.Time `json:",omitzero"`
	// Direct means that some files came straight from the old tape, so that the folder does not have
	// them. See Work.Straight.
	Direct bool `json:",omitempty"`
	// Closed means that the tape is complete and that the library knows it. Undescribed means
	// that it had no room for its description.
	Closed, Undescribed bool `json:",omitempty"`
	// Unsure is for a tape that the job treats as one without an end of data, although the drive cannot say
	// that; see worktape.ErrMayHaveNoEnd.
	Unsure bool `json:",omitempty"`
	// CutOff is the tape without an end of data that the job has left, until it has another one.
	CutOff *CutOff `json:",omitempty"`
}

// Owner is what the jobs do in their own way. Nothing of it is called twice at the same time.
type Owner interface {
	// Checkpoint is what the job stores. It has the State.
	Checkpoint() any
	// Reserve gives the job the number of another tape, after it has lost its own.
	Reserve(*library.Tx) (library.Tape, error)
	// Steps are those that are left after that.
	Steps() []string
	// Tapes are those of the job in their order, with the new one.
	Tapes() []string
	// Again is called when the folder does not have everything any more. The job has to fill it
	// again, and then comes back to the new tape.
	Again() (job.Outcome, error)
	// Whole returns an error unless everything that has to be on the new tape is there and was read
	// back. Whatever the reason is, such a tape must not count. The error is ErrFolder if Again can
	// bring what is missing, and a failure otherwise.
	Whole(context.Context, *gen.Queries) error
	// Complete is called in the transaction that closes the new tape, at its end.
	Complete(context.Context, *gen.Queries, *library.Tx) error
}

// Work is one call of Step or Resume.
type Work struct {
	*Base
	Owner
	Run   *job.Run
	Drive tape.Drive
	State *State
	// Files is nil until Open.
	Files *Folder
	// From is the number of the old tape. Becomes says in a sentence what the new one is going to
	// be, such as "the copy", and Fine begins one about the files, such as "T001 is fine, and its
	// files are".
	From, Becomes, Fine string
	// Used is how much the new tape has to take.
	Used int64
	// Adds means that the tape is not new: it is full, and gets what it still lacks.
	Adds bool
	// Only is set together with Adds: the job asks before it adds to a tape with files that exist nowhere else; see
	// worktape.Job.
	Only *worktape.Only
	// Joins is set if the tape gets the files of several old ones, one after the other.
	Joins *Joining
}

// OnTape looks at the new tape.
func (w *Work) OnTape() *worktape.Job {
	return &worktape.Job{Log: w.Log, Library: w.Library, Catalog: w.Catalog, Run: w.Run, Own: &w.State.Own, Adds: w.Adds, Only: w.Only,
		Power: &worktape.Power{Last: w.State.Session, Boot: w.Boot}}
}

// oldTapeError is one of the old tape, or of the drive that reads it next to the one that writes.
type oldTapeError struct{ error }

func (e oldTapeError) Unwrap() error { return e.error }

// StoreError is an error of the catalog. The tape is fine, and the job can go on later.
type StoreError struct{ error }

// OfStore makes one of an error, which must not be nil.
func OfStore(err error) error { return StoreError{err} }

func (e StoreError) Unwrap() error { return e.error }

// Save stores the checkpoint, and what also does in the same transaction. also may be nil.
func (w *Work) Save(also func(context.Context, *gen.Queries) (committed func(), err error)) error {
	var committed func()
	err := w.Run.Save(w.Checkpoint(), func(ctx context.Context, q *gen.Queries) (err error) {
		if also != nil {
			committed, err = also(ctx, q)
		}
		return err
	})
	if _, told := errors.AsType[*fault.Error](err); told {
		return err
	}
	if err != nil {
		return StoreError{err}
	}
	if committed != nil {
		committed()
	}
	return nil
}

// Tell adds a line to the log of the job.
func (w *Work) Tell(format string, args ...any) error {
	if err := w.Run.Log(format, args...); err != nil {
		return StoreError{err}
	}
	return nil
}

// next is the number that the next blank tape gets, or "" if nobody knows it.
func (w *Work) next() string {
	if c := w.State.CutOff; w.State.Cartridge != "" || c != nil && c.Tape == "" { // the number is used up
		return ""
	}
	return w.State.Tape
}

// Explain turns an error into what the user needs to know.
func (w *Work) Explain(ctx context.Context, out job.Outcome, err error) (job.Outcome, error) {
	if err == nil {
		return out, nil
	}
	if ctx.Err() != nil {
		return job.Outcome{}, ctx.Err()
	}
	if _, told := errors.AsType[*fault.Error](err); told {
		return out, err
	}
	if _, storing := errors.AsType[StoreError](err); storing {
		w.Log.ErrorContext(ctx, "a job cannot store what it has done", "job", w.Run.ID, "err", err)
		return job.Stop("tapeshelf could not store how far the job is, so it has stopped. Look whether the data folder is full. Then resume the job.", 0), nil
	}
	if errors.Is(err, ErrFolder) {
		if w.Files == nil { // the last step does not open the folder, but it counts what is on the tape
			if _, err := w.Open(); err != nil {
				return w.Explain(ctx, out, err)
			}
		}
		if out, err = w.Again(); err == nil {
			return out, nil
		}
		return w.Explain(ctx, out, err)
	}
	if old, ok := errors.AsType[oldTapeError](err); ok {
		return job.Outcome{}, old.error // it says nothing about the new tape
	}
	if _, staging := errors.AsType[FolderError](err); staging {
		w.Log.ErrorContext(ctx, "a job cannot use the staging folder", "job", w.Run.ID, "err", err)
		return job.Stop("The staging folder "+w.StagingDir+" does not take the files of the tape. Look whether it is full and whether tapeshelf may write to it. Then resume the job.", 0), nil
	}
	step := w.Run.Step()
	if step == job.StepRead {
		return out, err // whoever reads has explained what it can
	}
	if errors.Is(err, tape.ErrNoVolume) && step != job.StepFormat {
		// If the tape is still there, LTFS cannot read the beginning of it, and it would be wrong
		// to ask for the tape again and again.
		if in, gone := tape.Inside(ctx, w.Drive); gone == nil && in != nil && w.State.Foreign(in) == "" {
			err = fmt.Errorf("%w: %s", tape.ErrMedia, err)
		}
	}
	number := w.State.Tape
	switch {
	case errors.Is(err, tape.ErrNoEnd) && (w.State.UUID != "" || w.State.Cartridge != ""):
		if out, err = w.goOnWithoutEnd(ctx, err); err != nil {
			return w.Explain(ctx, job.Outcome{}, err)
		}
		return out, nil
	case errors.Is(err, tape.ErrDriveGone):
		w.Run.Detail("The drive was gone. The job goes on when it is back.")
	case errors.Is(err, tape.ErrNoTape), errors.Is(err, tape.ErrWrongTape), errors.Is(err, tape.ErrNoVolume):
		if step == job.StepFormat {
			return blanktape.Wait(w.Run, "The tape left the drive.", nil, w.next()), nil
		}
		return w.OnTape().Wait("The tape left the drive.", nil), nil
	case errors.Is(err, errWrong):
		return w.giveUp(ctx, problem.VerifyFailed, (*library.Tx).Damage, number+" does not have what was written to it.", err)
	case errors.Is(err, tape.ErrNoSpace):
		return w.giveUp(ctx, problem.WriteError, (*library.Tx).Retire, number+" has no room for everything that is on "+w.all()+".", err)
	case errors.Is(err, tape.ErrMedia):
		return w.giveUp(ctx, problem.WriteError, (*library.Tx).Damage, "The drive reported an error on "+number+".", err)
	}
	return out, err
}

// giveUp ends the work on the new tape, which is of no use. What is on it does not count, and the
// next blank tape gets a number of its own. The job does not use that up by itself: the drive may
// be what is wrong.
func (w *Work) giveUp(ctx context.Context, kind problem.Kind, mark func(*library.Tx, string) error, why string, cause error) (job.Outcome, error) {
	w.Log.WarnContext(ctx, "a tape cannot become what a job makes", "job", w.Run.ID, "tape", w.State.Tape, "err", cause)
	if w.State.Closed {
		// Everything on it was read back by then, so it counts. But somebody has to look at it.
		if err := w.suspect(); err != nil {
			return job.Outcome{}, err
		}
		return job.Outcome{}, Failure(cause, "%s All files on it were read back, so it counts. But it should be checked as a whole.", why)
	}
	if w.Adds {
		return w.leaveAlone(kind, why, cause)
	}
	bad, cartridge, rest := w.State.Tape, w.State.Cartridge, w.rest()
	facts := problem.WrittenFacts{}
	err := w.Save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		return w.In(ctx, q, func(tx *library.Tx) error {
			from, err := tx.Tape(w.From)
			if err != nil {
				return err
			}
			facts.Volume = from.Volume
			if w.State.UUID == "" {
				// Formatting has failed. Another cartridge gets another number; see library.Begin.
				w.State.Cartridge, w.State.Barcode = "", ""
				return nil
			}
			if err := mark(tx, w.State.Tape); err != nil {
				return err
			}
			return w.another(tx)
		})
	})
	if err == nil {
		err = w.setTapes()
	}
	if err != nil {
		return job.Outcome{}, err
	}
	if err := w.Drive.Eject(); err != nil && !errors.Is(err, tape.ErrNoTape) {
		w.Log.WarnContext(ctx, "cannot eject a tape that is of no use", "job", w.Run.ID, "err", err)
	}
	p := problem.New{
		Kind: kind, Tape: bad, Drive: w.Drive.Info().Serial, Facts: facts,
		Message: fmt.Sprintf("%s So it does not become %s, and nothing on it counts. %s", why, w.Becomes, rest),
	}
	if bad == w.State.Tape {
		p.Tape = ""
		p.Message = fmt.Sprintf("The drive could not format the blank tape with the cartridge number %s. Do not use that tape any more. %s", cartridge, rest)
	}
	return job.Stop(p.Message, 0).Opening(p), nil
}

// rest says what becomes of the files after the job has lost its new tape.
func (w *Work) rest() string {
	switch {
	case w.Joins != nil:
		return w.Joins.Rest
	case w.State.Direct || w.Run.Pair() != nil:
		return w.From + " is fine. The job reads it again, and writes everything on the next blank tape."
	}
	return w.Fine + " still in the staging folder. They go on the next blank tape."
}

// leaveAlone is giveUp for a tape that counted before. What was on it was not touched.
func (w *Work) leaveAlone(kind problem.Kind, why string, cause error) (job.Outcome, error) {
	if kind == problem.WriteError && errors.Is(cause, tape.ErrNoSpace) {
		return job.Outcome{}, Failure(cause, "%s has no room for the files that it lacks. What was on it before still counts.", w.State.Tape)
	}
	if err := w.suspect(); err != nil {
		return job.Outcome{}, err
	}
	return job.Outcome{}, Failure(cause, "%s So it still lacks the files. What was on it before was not touched, but the tape should be checked as a whole.", why)
}

func (w *Work) suspect() error {
	return w.Save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		return w.In(ctx, q, func(tx *library.Tx) error { return tx.Suspect(w.State.Tape) })
	})
}

// another gives the job the number of another tape, after it has lost its own.
func (w *Work) another(tx *library.Tx) error {
	next, err := w.Reserve(tx)
	w.State.Own, w.State.Session, w.State.DescribedFrom, w.State.Direct = worktape.Own{Tape: next.ID}, nil, time.Time{}, false
	w.State.Named, w.State.Names, w.State.Wrong = w.State.Named && w.Joins == nil, nil, ""
	w.State.Closed, w.State.Undescribed, w.State.Unsure = false, false, false
	return err
}

func (w *Work) setTapes() error {
	if err := w.Run.SetTapes(w.Tapes()...); err != nil {
		return StoreError{err}
	}
	return nil
}

// Uses says which tapes the job works with now, the one that it writes last.
func (w *Work) Uses(numbers ...string) error {
	if err := w.Run.SetPresent(numbers...); err != nil {
		return StoreError{err}
	}
	return nil
}

// Leave lets the job go on with the next blank tape. Nobody ever completes the tape that it leaves,
// so that one is retired, unless somebody has marked it already. The volume would have two tapes
// for one copy otherwise. One without an end of data is ejected too.
func (w *Work) Leave(why string) error {
	left, unsure := w.State.Own, w.State.Unsure
	known, err := w.Library.Tape(context.Background(), left.Tape)
	if err != nil {
		return StoreError{err}
	}
	rest := ""
	if known.NoEndAt != nil && w.Run.Step() != job.StepRead {
		rest = " " + w.rest()
	}
	if err := w.Tell("%s, so the job goes on with another tape. What is on %s does not count.%s", why, left.Tape, rest); err != nil {
		return err
	}
	err = w.Save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		return w.In(ctx, q, func(tx *library.Tx) (err error) {
			if known, err = tx.Tape(left.Tape); err != nil {
				return err
			}
			if known.InUse() {
				if err := tx.Retire(left.Tape); err != nil {
					return err
				}
			}
			if known.NoEndAt != nil {
				w.State.CutOff = &CutOff{Tape: known.ID, Name: known.Name, Cartridge: left.Cartridge, Unsure: unsure}
			}
			return errors.Join(forgetUnread(ctx, q, known), w.another(tx))
		})
	})
	if err != nil {
		return err
	}
	if known.NoEndAt != nil {
		w.putAside(context.Background(), left.Cartridge)
	}
	return w.setTapes()
}

// Unusable says why a job cannot go on with its new tape, or is "". One that is complete only has to
// be read once more. It is asked before each step, and while the job waits for the tape, so that
// nobody has to bring one that is of no use: somebody has marked it as lost or damaged, for example
// because it is stuck in a broken drive, or another drive has the jobs now, or it has no end of data.
func (b *Base) Unusable(ctx context.Context, s *State, drive tape.DriveInfo) (string, error) {
	if s.UUID == "" {
		return "", nil
	}
	if why, err := b.WithoutEnd(ctx, s); why != "" || err != nil {
		return why, err
	}
	known, err := b.Library.Tape(ctx, s.Tape)
	if err != nil {
		return "", err
	}
	if !s.Closed && known.InUse() && !drive.Generation.Writes(known.Generation) {
		return notBy(known, drive, "write"), nil
	}
	return Unreadable(known, drive), nil
}

// Unreadable says why a drive cannot read a tape, or is "".
func Unreadable(t library.Tape, drive tape.DriveInfo) string {
	switch {
	case !t.InUse():
		return fmt.Sprintf("%s is marked as %s", t.ID, t.Condition)
	case !drive.Generation.Reads(t.Generation):
		return notBy(t, drive, "read")
	}
	return ""
}

func notBy(t library.Tape, drive tape.DriveInfo, what string) string {
	return fmt.Sprintf("%s is an %s tape, which the %s drive cannot %s", t.ID, t.Generation.Printed(), drive.Generation.Printed(), what)
}

// Needs returns how much room the staging folder must have for a tape on which that much is used.
// A write job collects files there too, at most 100 GB, and has to find some room meanwhile. But
// it can do without, so a small tape is not refused because of that.
func Needs(used int64) int64 { return used + min(used/10, 100e9) + 1e9 }

// ChooseDrive returns the best drive that writes copies and can do what a job needs besides, or nil.
// One that only finishes old tapes comes first, so that a copy stays on the same generation and the
// other drive is free. One that is switched off counts only if there is no other. What is in a drive
// at the moment does not matter, because the job can have it ejected. only means that some of the
// drives cannot do it, or not as well, so that the job has to have this one.
func (b *Base) ChooseDrive(can func(tape.Generation) bool) (best *drives.Drive, only bool) {
	var able []drives.Drive
	writers := 0
	for _, gone := range []bool{false, true} {
		for _, d := range b.Drives.List() {
			if !d.Role.Allows(drives.Copies) || (d.State == drives.StateGone) != gone {
				continue
			}
			if writers++; can(d.Generation) {
				able = append(able, d)
			}
		}
		if len(able) > 0 {
			break
		}
	}
	if len(able) == 0 {
		return nil, false
	}
	found := slices.MaxFunc(able, func(a, b drives.Drive) int {
		if first := a.Role == drives.RoleFinishVolumes; first != (b.Role == drives.RoleFinishVolumes) {
			if first {
				return 1
			}
			return -1
		}
		return cmp.Compare(a.Generation, b.Generation)
	})
	other := slices.ContainsFunc(able, func(d drives.Drive) bool {
		return d.Generation != found.Generation || found.Role == drives.RoleFinishVolumes && d.Role != found.Role
	})
	// Without a word from the kind, a drive that begins no volumes gets no new tape.
	return &found, len(able) < writers || other || found.Role == drives.RoleFinishVolumes
}

// writer returns the drive that a new tape would be for, if not that of the job: one that can write
// a tape of this generation, or the own one without any.
func (b *Base) writer(own tape.DriveInfo, g tape.Generation) tape.DriveInfo {
	if own.Generation.Writes(g) {
		return own
	}
	for _, d := range b.Drives.List() {
		if d.Role.Allows(drives.NewVolumes) && d.Generation.Writes(g) {
			return d.DriveInfo
		}
	}
	return own
}

// UnusableLater is Unusable for a job that does not need the new tape yet, and that may write it in
// another drive than the one in which it reads.
func (b *Base) UnusableLater(ctx context.Context, s *State, drive tape.DriveInfo) (string, error) {
	if s.UUID == "" {
		return "", nil
	}
	known, err := b.Library.Tape(ctx, s.Tape)
	if err != nil {
		return "", err
	}
	return b.Unusable(ctx, s, b.writer(drive, known.Generation))
}

// FreeRoom returns the room in the staging folder. The first job that needs the folder makes it.
func (b *Base) FreeRoom() (int64, error) {
	dir := b.StagingDir
	for {
		free, err := b.Free(dir)
		if up := filepath.Dir(dir); errors.Is(err, fs.ErrNotExist) && up != dir {
			dir = up
			continue
		}
		return free, err
	}
}

// Room looks whether the staging folder takes the rest of what the new tape gets, which is w.Used.
// what says that in a sentence. If there is no room, the job has to do what the outcome says.
func (w *Work) Room(what string) (job.Outcome, bool, error) {
	free, err := w.FreeRoom()
	if err != nil {
		return job.Outcome{}, false, FolderError{err}
	}
	if needed := Needs(max(w.Used-w.Files.Bytes, 0)); free < needed {
		return job.Stop("The staging folder "+w.StagingDir+" must have "+words.Size(needed)+" free to take "+what+", and it has "+words.Size(free)+". Make room there. Then resume the job.", 0), false, nil
	}
	return job.Outcome{}, true, nil
}

// RoomOn returns how much a new tape of a generation has room for.
func (b *Base) RoomOn(g tape.Generation) int64 {
	if b.Capacity != 0 {
		return b.Capacity
	}
	return plan.Capacity(g)
}

// capacityOf returns how much a blank tape in the drive has room for.
func (b *Base) capacityOf(in *tape.Tape) int64 {
	if one := cmp.Or(b.ThisOne, b.Capacity); one != 0 {
		return one
	}
	return plan.CapacityOf(in)
}

// Failure ends the job with a message.
func Failure(cause error, message string, args ...any) error {
	f := fault.New(fault.Conflict, message, args...)
	f.Cause = cause
	return f
}

// NoEnd is the failure of a job that copies a tape without an end of data.
func NoEnd(from library.Tape) error {
	return Failure(nil, "%s has no end of data, so it does not count any more and cannot be copied. Rebuild it instead.", from.ID)
}

// Lacking says that a new tape has not everything, for a failure: "T002 does not have everything that is on
// T001: 2 files are missing, such as …". what is "that is on T001". files is how many are missing, and
// some are the paths of a few of them. If the numbers of the catalog do not say that anything is
// missing, files is 0 or less.
func Lacking(made, what string, files int64, some []string) string {
	if files <= 0 {
		return "The catalog does not have on " + made + " what it should."
	}
	text := fmt.Sprintf("%s does not have everything %s: %s missing", made, what, map[bool]string{true: "1 file is", false: fmt.Sprint(files, " files are")}[files == 1])
	if len(some) == 0 {
		return text + "."
	}
	such := ", such as "
	if files == int64(len(some)) {
		such = ", namely "
	}
	named := make([]string, len(some))
	for i, name := range some {
		named[i] = "“" + strings.ToValidUTF8(name, "�") + "”"
	}
	return text + such + words.Listed(named) + "."
}

// Open reads what the folder has. whole is false if a file that was there is not there any more.
func (w *Work) Open() (whole bool, err error) {
	if w.Files, err = OpenFolder(w.Folder(w.Run.ID)); err != nil {
		return false, FolderError{err}
	}
	whole = len(w.Files.Files) >= w.State.Files
	for _, f := range w.Files.Files {
		whole = whole && w.Files.Whole(f)
	}
	return whole, nil
}

// AfterPowerCut is Resume of the job. Every step finds out by itself where it was. Only after a
// power cut the user has to know of it, but not if the tape has lost its end of data: Step leaves it then.
func (w *Work) AfterPowerCut(ctx context.Context) (job.Outcome, error) {
	// A tape that the job leaves needs no repair, so there is nothing to ask.
	if why, err := w.Unusable(ctx, w.State, w.Drive.Info()); why != "" || err != nil {
		return w.Explain(ctx, job.Continue(), err)
	}
	gone, answered, err := w.OnTape().PowerWasGone(ctx, w.State.Session, w.Boot)
	if errors.Is(err, tape.ErrNoEnd) {
		return w.Explain(ctx, job.Continue(), w.noteNoEnd(err))
	}
	if answered {
		err = w.Tell("The end of %s is checked after the power cut.", w.State.Tape)
	}
	if err != nil || !gone {
		return w.Explain(ctx, job.Continue(), err)
	}
	p := w.OnTape().PowerCut(w.State.Session)
	return job.Stop(p.Message, 0).Opening(p), nil
}

// Close ends a call of Step, and explains its error.
func (w *Work) Close(ctx context.Context, out job.Outcome, err error) (job.Outcome, error) {
	if w.Files != nil {
		err = errors.Join(err, w.Files.Close())
	}
	out, err = w.Explain(ctx, out, err)
	return w.asksInPlaceOf(out), err
}

// Eject ejects the tape with a UUID if it is in the drive, so that nobody has to ask which tape
// that is.
func (w *Work) Eject(uuid string) error { return EjectFrom(w.Drive, uuid) }

// EjectFrom is Eject for any drive of a job.
func EjectFrom(drive tape.Drive, uuid string) error {
	in, err := tape.Inside(context.Background(), drive)
	if err != nil || in == nil || in.KnownUUID() != uuid {
		return nil // the next step looks by itself
	}
	if err := drive.Eject(); err != nil && !errors.Is(err, tape.ErrNoTape) {
		return err
	}
	return nil
}
