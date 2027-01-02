// Package worktape is what all jobs share that write a tape of the library: it finds out whether
// the tape in the drive is the one of the job, opens it, compares it with the catalog, and knows
// after a power cut that the user has to be asked.
//
// A number and a name can be on any tape. So a tape is the one of a job only if its volume has the
// UUID and its cartridge the serial number of the registry. Every other one is ejected, and nothing
// is written to it.
//
// A tape can be that of the job and have no end of data, as after a power cut while it was written; see
// tape.EndMissing. Then nothing may be written to it any more, and no repair may begin. A job that can go on
// without its tape sets Job.Power and gets an error that is a tape.ErrNoEnd, from whatever finds that out:
// the drive, the library, or LTFS during the mount. If the drive cannot say it, what the job has stored
// before the power cut decides; see ErrMayHaveNoEnd.
//
// A tape can also have files that exist nowhere else. A job that sets Job.Only asks before it adds to such a tape;
// see only.go.
package worktape

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/pipeline"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// Own says which tape a job writes. It belongs into the checkpoint of the job.
type Own struct {
	// Tape is its number, such as "T008".
	Tape string
	// Cartridge and Barcode are those of the tape. For a new one, they are stored before
	// the format.
	Cartridge, Barcode string
	// UUID is that of the volume. For a new one, it is empty until it is in the registry.
	UUID string
	// Row is the tape in the catalog, together with UUID.
	Row int64
	// Key stands for the job and this tape in the spool of a drive; see Spool. It is empty until
	// the job writes on such a drive.
	Key string `json:",omitempty"`
	// MayAdd means that the job has mounted the tape for writing after it had found that it may add to it; see
	// Job.Only. It does not ask later, because what it has added itself can be only on this tape for a while, and a
	// tape that is half done helps nobody.
	MayAdd bool `json:",omitempty"`
}

// Foreign says why a tape is not the one of the job, or "". A tape without an end of data is known by its label
// alone, and nothing mounts it for writing; see tape.Tape.LabelUUID.
func (o *Own) Foreign(t *tape.Tape) string {
	switch {
	case t.Cartridge == "":
		return "The chip in the cartridge cannot be read, so tapeshelf cannot tell whether this is " + o.Tape + "."
	case t.Content == tape.ContentVolume && t.Volume.UUID == "":
		return "The drive cannot say which volume is on the tape."
	case t.Content != tape.ContentVolume && t.LabelUUID == "" || t.KnownUUID() != o.UUID || o.UUID == "":
		name := "“" + t.KnownAs() + "”"
		if b := t.Volume.Barcode; b != "" && b != t.KnownAs() {
			name += " with the barcode " + b // copies of a volume have the same name
		}
		return fmt.Sprintf("The tape in the drive was %s, and not %s.", name, o.Tape)
	case t.Cartridge != o.Cartridge:
		return "This tape has the same volume as " + o.Tape + ", but it is another cartridge."
	}
	return ""
}

// Session is the last time that a job has mounted its tape to write on it. The job stores it
// before that happens, so the next process knows that the tape can need a repair.
type Session struct {
	Step string
	// Boot stands for the time since the computer with the drive was switched on, see tape.BootOf.
	Boot string
	// Synced is until when everything that was written is on the tape, and Alive is when the
	// job was seen at work for the last time, to the minute.
	Synced, Alive time.Time
}

// Job is a job that looks at its tape.
type Job struct {
	Log     *slog.Logger
	Library *library.Library
	Catalog *catalog.Catalog
	Run     *job.Run
	Own     *Own
	// Adds means that the job adds to a tape that is full, because something is missing there.
	Adds bool
	// Fills is set if the job is going to write its files, and says what the spool of the drive has
	// to know about them.
	Fills *tape.SpoolOptions
	// Power is set if the job goes on without a tape that has no end of data.
	Power *Power
	// Only is set if the job has not formatted the tape itself, so that it asks before it adds to the only copy of
	// files; see only.go.
	Only *Only
}

// Power is what a job knows about a power cut before it opens its tape.
type Power struct {
	// Last is the last session of the job, or nil, and Boot is that of this computer now; see PowerWasGone.
	Last *Session
	Boot string
}

// ErrMayHaveNoEnd is the tape.ErrNoEnd for a tape of which the drive cannot say whether it has its end of data.
// The power was gone while the tape was mounted for writing, and a repair could make it worse, so the job does not
// risk the tape (the decision of the owner of 2027-01-01).
var ErrMayHaveNoEnd = fmt.Errorf("the power was gone while the tape was written, and the drive cannot say whether its end is there: %w", tape.ErrNoEnd)

// Number returns the number of a tape in the library, or "". It is only for a text, so an
// error does not matter.
func (j *Job) Number(t *tape.Tape) string {
	uuid := t.KnownUUID()
	if uuid == "" {
		return ""
	}
	numbers, err := j.Library.Numbers(context.Background(), []string{uuid})
	if err != nil {
		j.Log.Error("cannot find out the number of a tape", "err", err)
	}
	return numbers[uuid]
}

// Wait asks for the tape of the job. other is the one that was in the drive instead, or nil.
func (j *Job) Wait(why string, other *tape.Tape) job.Outcome {
	wait := job.Wait{Reason: job.ReasonTape, Tape: j.Own.Tape}
	if other != nil {
		why = job.Another(j.Run.Drive(), &wait, other, j.Number(other), why)
	}
	return j.insert(wait, why)
}

func (j *Job) insert(wait job.Wait, why string) job.Outcome {
	j.Run.Detail(strings.TrimSpace(fmt.Sprintf("%s Insert the tape %s.", why, j.Own.Tape)))
	return job.WaitFor(wait)
}

// Inside returns the registry's view of the tape of the job if that tape is in the drive and
// may be written. Otherwise the outcome waits for it, and another tape is ejected.
func (j *Job) Inside(ctx context.Context) (*library.Tape, job.Outcome, error) {
	known, err := j.Library.Tape(ctx, j.Own.Tape)
	if err != nil {
		return nil, job.Outcome{}, err
	}
	if j.Power != nil && known.NoEndAt != nil && known.UUID == j.Own.UUID {
		return nil, job.Outcome{}, tape.ErrNoEnd // somebody has found it out since the step began
	}
	if !known.InUse() || known.UUID != j.Own.UUID {
		return nil, job.Outcome{}, failure("%s was marked as %s in the meantime, so the job does not use it any more.", known.ID, known.Condition)
	}
	drive := j.Run.Drive()
	in, err := tape.Inside(ctx, drive)
	if err != nil {
		return nil, job.Outcome{}, err
	}
	if in == nil {
		return nil, j.Wait("", nil), nil
	}
	if why := j.Own.Foreign(in); why != "" {
		out := j.Wait(why, in)
		return nil, out, out.Eject(drive)
	}
	if j.Power != nil {
		// Before the tab: nothing is written to such a tape, so it does not matter.
		if err := j.lookForEnd(ctx, in); err != nil {
			return nil, job.Outcome{}, err
		}
	}
	if in.WriteProtected {
		wait := job.Wait{Reason: job.ReasonTape, Tape: j.Own.Tape}
		why := job.Useless(j.Run.Drive(), &wait, in, j.Own.Tape, "The tape is write-protected. Slide the red tab on the cartridge back.")
		return nil, j.insert(wait, why), drive.Eject()
	}
	return &known, job.Outcome{}, nil
}

// cut says whether the computer with the drive was started anew since the job has mounted its tape for writing in
// this step. That alone does not say that the tape was still mounted then.
func (j *Job) cut(s *Session, boot string) bool {
	return s != nil && s.Step == j.Run.Step() && j.Own.UUID != "" && s.Boot != tape.BootOf(j.Run.Drive(), boot)
}

// lookForEnd returns a tape.ErrNoEnd if the tape of the job, which is in the drive, has no end of data. If the drive
// cannot say that, and the power was gone since the last session, a mount for reading shows whether the tape was
// still mounted. Such a mount repairs nothing. If the tape was unmounted, all is well: the computer can also have
// been shut down.
func (j *Job) lookForEnd(ctx context.Context, in *tape.Tape) error {
	switch {
	case in.End == tape.EndMissing:
		return tape.ErrNoEnd
	case in.End != tape.EndUnknown || !j.cut(j.Power.Last, j.Power.Boot):
		return nil
	}
	j.Run.Detail("Looking whether " + j.Own.Tape + " was unmounted.")
	v, err := j.Run.Drive().Mount(ctx, tape.ReadOnly)
	if errors.Is(err, tape.ErrNeedsRepair) {
		return ErrMayHaveNoEnd
	}
	if err != nil {
		return err
	}
	return v.Unmount()
}

// failure ends the job with a message.
func failure(message string, args ...any) error { return fault.New(fault.Conflict, message, args...) }

// Mounted is the volume of the job with what the registry knows about it.
type Mounted struct {
	tape.Volume
	Known *library.Tape
	// Unknown is what a volume that is mounted for writing has and the catalog has not, in
	// the order of the tape.
	Unknown []tape.File
	// Lost are the files in the catalog that were never read back and are not on a volume that
	// is mounted for writing: a job had removed them and could not store that. Forget them.
	Lost []int64
	// Spool is that of the drive, or nil without one. It is only set with Job.Fills.
	Spool *Spool
}

// Unwrap lets tape.As find the spool of a drive.
func (m *Mounted) Unwrap() tape.Volume { return m.Volume }

// Mount opens the volume of the job. If the result is nil without an error, the outcome
// says what the job waits for. A volume that is mounted for writing has everything that
// counts in the catalog, and a description that this version may replace. begins is called
// before it is mounted for writing, to store a Session and Own. Unmount a volume that is mounted for
// writing with Mounted.End. With Job.Power, the error is a tape.ErrNoEnd if the tape has no end of data, and
// then nothing was written to it. With Job.Only, the job stops with a question before it mounts a tape for writing that
// has files which exist nowhere else, also if the tape is not in the drive yet: nobody has to bring it for the
// question. See Answered.
func (j *Job) Mount(ctx context.Context, mode tape.MountMode, begins func() error) (*Mounted, job.Outcome, error) {
	known, out, err := j.Inside(ctx)
	if err == nil && known != nil { // before the question, because no answer would help
		if err := j.mayRepair(ctx, known); err != nil {
			return nil, job.Outcome{}, err
		}
	}
	asks := mode == tape.ReadWrite && j.Only != nil && !j.Own.MayAdd
	if err == nil && asks && (known == nil || !known.Full || j.Adds) {
		if question, err := j.mayAdd(ctx); question != nil || err != nil {
			if err != nil {
				return nil, job.Outcome{}, err
			}
			return nil, *question, nil
		}
	}
	if known == nil {
		return nil, out, err
	}
	if known.Full && mode == tape.ReadWrite && !j.Adds {
		return nil, job.Outcome{}, failure("%s was closed in the meantime, so nothing more is written to it.", known.ID)
	}
	if mode == tape.ReadWrite {
		j.Own.MayAdd = asks || j.Own.MayAdd
		if j.Fills != nil && j.Own.Key == "" {
			j.Own.Key = rand.Text()
		}
		if err := begins(); err != nil {
			return nil, job.Outcome{}, err
		}
	}
	drive := j.Run.Drive()
	v, err := drive.Mount(ctx, mode)
	if errors.Is(err, tape.ErrNeedsRepair) {
		// After a power cut. Only a mount for writing repairs the volume, and it is ours.
		j.Run.Detail("Checking the end of " + j.Own.Tape + ", because it was not unmounted. That can take long on a full tape.")
		if v, err = drive.Mount(ctx, tape.ReadWrite); err == nil {
			err = v.Unmount()
		}
		if err == nil || mode == tape.ReadOnly && errors.Is(err, tape.ErrNoSpace) {
			v, err = drive.Mount(ctx, mode)
		}
	}
	if mode == tape.ReadWrite && errors.Is(err, tape.ErrNoSpace) {
		// The job still has to find out what is whole on the tape, and to close it.
		if v, err = drive.Mount(ctx, tape.ReadOnly); err == nil {
			v = fullVolume{v}
		}
	}
	if err != nil {
		return nil, job.Outcome{}, err
	}
	m := &Mounted{Volume: v, Known: known}
	// The tape could have been changed since Inside has looked at it.
	if v.Info().UUID != j.Own.UUID {
		err = tape.ErrWrongTape
	} else if mode == tape.ReadWrite {
		// First the tape gets what an earlier mount has left in the spool.
		if err = j.beginSpool(ctx, m); err == nil {
			err = j.compare(ctx, m)
		}
	}
	if errors.Is(err, pipeline.ErrStopped) {
		return nil, job.Pause(), m.End(ctx, nil)
	}
	if err != nil {
		return nil, job.Outcome{}, m.End(ctx, err)
	}
	return m, job.Outcome{}, nil
}

// mayRepair returns an error if the tape of the job is closed, a mount could repair it, and a check has learned
// files from it since the last session of the job. A power cut during the repair could take these files; see
// library.Tx.CloseForGood. What the session of the job itself has left is no reason: none of that counts yet.
func (j *Job) mayRepair(ctx context.Context, known *library.Tape) error {
	if !known.Full {
		return nil
	}
	in, err := tape.Inside(ctx, j.Run.Drive())
	if err != nil || in == nil || in.Unmounted || in.End == tape.EndMissing {
		return err // without a tape or an end of data, the mount says so
	}
	var since time.Time
	if j.Power != nil && j.Power.Last != nil {
		since = j.Power.Last.Alive
	}
	learned, err := j.Catalog.LearnedSince(ctx, known.Row, since)
	if err != nil || !learned {
		return err
	}
	return failure("%s has files that a check has added to the catalog, and nothing shows that the tape was unmounted properly after they were written. A repair could cost them, so nothing more is written to %s.", known.ID, known.ID)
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

// compare returns an error unless the tape has everything that the catalog has on it.
func (j *Job) compare(ctx context.Context, v *Mounted) error {
	folder, err := ontape.Open(ctx, v)
	if err != nil && !errors.Is(err, ontape.ErrNone) && !errors.Is(err, ontape.ErrDamaged) {
		return err
	}
	if folder != nil && folder.VolumeUUID != j.Own.UUID {
		return failure("The tape describes itself as a copy of another one, with the number %s, so nothing more is written to it.", folder.Tape)
	}
	at, err := PlacesOf(ctx, v)
	if err != nil {
		return err
	}
	missing, empty, empties := 0, 0, 0
	err = j.Catalog.Recorded(ctx, j.Own.Row, func(r catalog.Recorded) error {
		switch f, there := at.Files[PlaceOf(r)]; {
		case r.Partition == "": // only its name says where it is
			if empties++; r.Verified {
				empty++
			}
		case there && f.Size == r.Size:
			delete(at.Files, PlaceOf(r))
		case r.Verified:
			missing++
		default:
			v.Lost = append(v.Lost, r.ID)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if missing += max(0, empty-len(at.Empty)); missing > 0 {
		files := "1 file"
		if missing != 1 {
			files = fmt.Sprintf("%d files", missing)
		}
		return failure("%s does not have %s that the catalog has on it, so nothing more is written to it. Check the tape before you use it again.", j.Own.Tape, files)
	}
	v.Unknown = slices.SortedFunc(maps.Values(at.Files), func(a, b tape.File) int {
		return cmp.Or(cmp.Compare(a.Position.Partition, b.Position.Partition), cmp.Compare(a.Position.Block, b.Position.Block))
	})
	if len(at.Empty) > empties {
		v.Unknown = append(v.Unknown, slices.Collect(maps.Values(at.Empty))...)
	}
	return nil
}

// Places are the files on a volume, except for its description.
type Places struct {
	Files map[tape.Position]tape.File
	// Empty has the files without a place, by their original path.
	Empty map[string]tape.File
}

// PlacesOf lists a volume.
func PlacesOf(ctx context.Context, v tape.Volume) (*Places, error) {
	files, err := v.List(ctx)
	if err != nil {
		return nil, err
	}
	p := &Places{Files: map[tape.Position]tape.File{}, Empty: map[string]tape.File{}}
	for _, f := range files {
		switch {
		case ontape.Own(f.Path):
		case f.Size == 0:
			p.Empty[ontape.Original(f.Path)] = f
		default:
			p.Files[f.Position] = f
		}
	}
	return p, nil
}

// PlaceOf returns where the catalog has a file.
func PlaceOf(r catalog.Recorded) tape.Position {
	return tape.Position{Partition: r.Partition, Block: r.Block}
}

// Find returns the file in which the catalog has r. path is that of an empty file.
func (p *Places) Find(r catalog.Recorded, path string) (tape.File, bool) {
	if r.Partition == "" {
		f, ok := p.Empty[path]
		return f, ok
	}
	f, ok := p.Files[PlaceOf(r)]
	return f, ok && f.Size == r.Size
}

// PowerWasGone says whether a power cut has ended the job while its tape was mounted for
// writing, and nobody has answered that yet: answered is true if somebody has. A restart of
// tapeshelf or of its container is none, whatever it leaves on the tape, and neither is a drive
// that was gone for a while. s is the last session of the job, or nil, and boot that of this
// computer now. For a drive in another computer, that one counts; see tape.BootOf. With Job.Power, the error is
// a tape.ErrNoEnd if the tape is in the drive and has no end of data: then there is nothing to ask.
func (j *Job) PowerWasGone(ctx context.Context, s *Session, boot string) (gone, answered bool, err error) {
	if !j.cut(s, boot) {
		return false, false, nil // the tape was not mounted, or nothing was on it yet
	}
	if a := j.Run.Wait; a == nil || a.Reason != job.ReasonDrive {
		// The user has answered, or has resumed the job after "Later".
		return false, true, nil
	}
	drive := j.Run.Drive()
	in, err := tape.Inside(ctx, drive)
	if err != nil {
		return false, false, err
	}
	if in != nil && j.Power != nil && j.Own.Foreign(in) == "" {
		if err := j.lookForEnd(ctx, in); err != nil {
			return false, false, err
		}
		if in.End == tape.EndUnknown {
			return false, false, nil // it was unmounted
		}
	}
	if in == nil || in.WriteProtected || j.Own.Foreign(in) != "" {
		return true, false, nil // nobody can look at the end of the tape
	}
	j.Run.Detail("Looking whether " + j.Own.Tape + " was unmounted.")
	v, err := drive.Mount(ctx, tape.ReadOnly)
	if errors.Is(err, tape.ErrNeedsRepair) {
		return true, false, nil
	}
	if err != nil {
		return false, false, err
	}
	// It was, so the power has failed right before or after it, or the computer was shut down.
	return false, false, v.Unmount()
}

// PowerCut is the question after that.
func (j *Job) PowerCut(s *Session) problem.New {
	return problem.New{
		Kind: problem.PowerCut, Tape: j.Own.Tape, Drive: j.Run.Drive().Info().Serial,
		Facts: problem.PowerCutFacts{StoppedAt: s.Alive, SafeUntil: s.Synced},
		Message: "The power was gone while tapeshelf wrote on " + j.Own.Tape + ". If the drive kept its power, everything up to the last index on the tape is safe. " +
			"To go on, tapeshelf checks the end of the tape and writes what is missing.",
	}
}

// Beginning is what the user reads while the tape is mounted for writing.
func (o *Own) Beginning() string {
	// An interrupted job can have left the tape to another one, so nobody knows before the mount.
	return "Mounting " + o.Tape + ". If it was not unmounted the last time, its end is checked first. On a full tape that can take long."
}
