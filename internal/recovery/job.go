package recovery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/pack"
	"github.com/tapeshelf-org/tapeshelf/internal/settings"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// Name is the name of the kind of job in the API.
const Name = "catalog_rebuild"

// reserve is what stays free in the data folder for the catalog that is in use.
const reserve = 200e6

// Spec returns the job that reads the tape in the drive.
func Spec() job.Spec { return job.Spec{Kind: Name} }

// Kind is the job. It implements job.Kind.
type Kind struct {
	*Recovery
	Library *library.Library
}

var _ job.Kind = (*Kind)(nil)

// Describe implements job.Kind.
func (k *Kind) Describe(ctx context.Context, raw json.RawMessage) (job.Description, error) {
	if given := strings.TrimSpace(string(raw)); given != "" && given != "null" && given != "{}" {
		return job.Description{}, fault.New(fault.BadRequest, "Reading the catalog from a tape has no parameters: it reads the tape in the drive.")
	}
	if err := k.allowed(ctx); err != nil {
		return job.Description{}, err
	}
	return job.Description{
		Title: "Read the catalog from a tape", TapeIndex: 1, TapeCount: 1, Access: job.ReadTape, Steps: []string{job.StepRead},
		Refuse: func(unfinished []job.Job) error {
			for _, j := range unfinished {
				if j.Kind == Name {
					return fault.New(fault.Conflict, "Job #%d reads the catalog from a tape already.", j.ID)
				}
			}
			return nil
		},
	}, nil
}

// allowed returns an error for an instance in the middle of the setup, whose catalog has
// something that the recovery would throw away.
func (k *Kind) allowed(ctx context.Context) error {
	p, _, err := k.phase(ctx)
	if err != nil || p != inUse {
		return err
	}
	if done, err := k.setup.Done(ctx); done || err != nil {
		return err
	}
	return fault.New(fault.Conflict, "The setup has begun with a new catalog. To recover one from tapes, start tapeshelf with an empty data folder.")
}

// checkpoint is what the job remembers.
type checkpoint struct {
	// Locked is the UUID of a volume that must come with the write-protect tab of its tape
	// closed, or "".
	Locked string `json:",omitempty"`
	// Read is the UUID of the volume that was read and is in the folder, or "".
	Read string `json:",omitempty"`
}

// Look implements job.Kind. Any tape will do, as Step says what it is good for.
func (k *Kind) Look(_ context.Context, r job.Record, _ tape.DriveInfo, status tape.Status) (job.Sight, error) {
	if r.Wait.Reason != job.ReasonTape || status.Tape == nil {
		return job.NotYet, nil
	}
	var c checkpoint
	if err := r.Load(&c); err != nil {
		return job.NotYet, err
	}
	if c.open(status.Tape) {
		return job.Wrong, nil // Step ejects it and says why
	}
	return job.Right, nil
}

// open says whether a tape still has to be locked.
func (c *checkpoint) open(t *tape.Tape) bool {
	return c.Locked != "" && t.Volume.UUID == c.Locked && !t.WriteProtected && t.End != tape.EndMissing
}

// Resume implements job.Kind.
func (k *Kind) Resume(context.Context, *job.Run) (job.Outcome, error) { return job.Continue(), nil }

// Cleanup implements job.Kind.
func (k *Kind) Cleanup(context.Context, job.Record) error { return tidy(k.DataDir) }

// Step implements job.Kind.
func (k *Kind) Step(ctx context.Context, run *job.Run) (job.Outcome, error) {
	if err := k.allowed(ctx); err != nil {
		return job.Outcome{}, err
	}
	w := &work{Kind: k, run: run, drive: run.Drive()}
	if err := run.Load(&w.c); err != nil {
		return job.Outcome{}, err
	}
	if w.c.Read == "" {
		out, done, err := w.read(ctx)
		if err != nil || done {
			return w.explain(ctx, out, err)
		}
	}
	out, err := w.use(ctx)
	k.Bus.Publish(events.SetupUpdated{})
	return w.explain(ctx, out, err)
}

// work is one call of Step.
type work struct {
	*Kind
	run   *job.Run
	drive tape.Drive
	c     checkpoint
}

// errNoRoom is for a full disk, whoever has noticed it.
var errNoRoom = errors.New("there is not enough room in the data folder")

func (w *work) explain(ctx context.Context, out job.Outcome, err error) (job.Outcome, error) {
	switch {
	case err == nil || ctx.Err() != nil:
		return out, err
	case errors.Is(err, errNoRoom), errors.Is(err, ontape.ErrTooLarge), store.OutOfRoom(err):
		w.Log.WarnContext(ctx, "cannot keep what a tape says about itself", "job", w.run.ID, "err", err)
		return job.Stop("The data folder has no room for the catalog of this tape: it needs about three times the size of the catalog. Make room, and then resume the job.", 0), nil
	case errors.Is(err, tape.ErrNoTape), errors.Is(err, tape.ErrWrongTape):
		return w.wait("The tape left the drive."), nil
	case errors.Is(err, tape.ErrDriveGone):
		w.run.Detail("The drive was gone. The job goes on when it is back.")
	}
	return out, err
}

func (w *work) wait(why string) job.Outcome {
	insert := "Insert a tape that tapeshelf has written."
	if w.c.Locked != "" {
		insert = "Then insert it again."
	}
	w.run.Detail(strings.TrimSpace(why + " " + insert))
	return job.WaitFor(job.Wait{Reason: job.ReasonTape})
}

const locked = "This tape was not ejected properly the last time. Nothing must change on it now: close its write-protect tab, so that the word or the lock shows."

// read keeps what the tape in the drive says. done means that the job has nothing more to do
// with it now, as out says.
func (w *work) read(ctx context.Context) (out job.Outcome, done bool, err error) {
	in, err := tape.Inside(ctx, w.drive)
	noEnd := false
	if err == nil && in != nil {
		noEnd, err = w.hasNoEnd(ctx, in)
	}
	switch {
	case err != nil:
		return out, true, err
	case in == nil:
		return w.wait(""), true, nil
	case !noEnd && w.c.open(in):
		return w.wait(locked), true, w.drive.Eject()
	case in.Content == tape.ContentBlank:
		return job.EndWithWarning("The tape in the drive is blank."), true, nil
	case in.Content != tape.ContentVolume && in.Content != tape.ContentUnknown:
		return w.notUsable(in, FoundForeign, notOurs), true, nil
	}
	w.run.Detail("Mounting the tape read-only.")
	v, learned, err := w.Library.MountToRead(ctx, w.drive, *in, noEnd)
	if learned { // the catalog in use has the tape
		v, _, err = w.Library.MountToRead(ctx, w.drive, *in, true)
	}
	if failed, ok := errors.AsType[library.NotRecorded](err); ok {
		return out, true, failed
	}
	switch {
	case err == nil:
		out, done, err = w.keepDescription(ctx, v, in)
		return out, done, errors.Join(err, v.Unmount())
	case errors.Is(err, tape.ErrNeedsRepair) && w.c.Locked == "":
		w.c.Locked = in.Volume.UUID
		if w.c.Locked == "" {
			w.c.Locked = "unknown" // it is asked for once, and then LTFS decides
		}
		if err := errors.Join(w.run.Save(&w.c, nil), w.run.Log("The tape needs a repair, which writes to it. A recovery only reads, so it asks for the tape with its write-protect tab closed.")); err != nil {
			return out, true, err
		}
		return w.wait(locked), true, w.drive.Eject()
	case errors.Is(err, tape.ErrNoVolume):
		return w.notUsable(in, FoundForeign, notOurs), true, nil
	case errors.Is(err, tape.ErrMedia), errors.Is(err, tape.ErrGeneration):
		w.Log.WarnContext(ctx, "cannot mount a tape to read the catalog from it", "job", w.run.ID, "err", err)
		out, err := w.damaged(in)
		return out, true, err
	case errors.Is(err, tape.ErrNoTape), errors.Is(err, tape.ErrDriveGone), errors.Is(err, tape.ErrBusy), ctx.Err() != nil:
		return out, true, err
	}
	w.Log.WarnContext(ctx, "cannot mount a tape to read the catalog from it", "job", w.run.ID, "err", err)
	return job.Stop("LTFS could not mount the tape, and the log of tapeshelf says why. Resume the job to try again.", 0), true, nil
}

const (
	notOurs      = "tapeshelf has not archived anything on the tape in the drive, so it has no catalog."
	newerVersion = "A newer version of tapeshelf has written this tape. Update tapeshelf, and then read it again."
)

// hasNoEnd says whether it is known that a tape has no end of data, from the drive or from the catalog in use.
// Then nobody has to close its write-protect tab.
func (w *work) hasNoEnd(ctx context.Context, in *tape.Tape) (bool, error) {
	if in.End == tape.EndMissing {
		return true, nil
	}
	all, err := w.Library.Tapes(ctx)
	return in.Volume.UUID != "" && slices.ContainsFunc(all, func(t library.Tape) bool { return t.UUID == in.Volume.UUID && t.NoEndAt != nil }), err
}

// notUsable ends the job, and remembers why for the page.
func (w *work) notUsable(in *tape.Tape, kind FoundKind, message string) job.Outcome {
	w.remember(Found{Kind: kind, Name: in.Volume.Name, Barcode: in.Volume.Barcode})
	return w.useless(message)
}

// useless ends the job with a message about the tape in the drive.
func (w *work) useless(message string) job.Outcome {
	if !drives.Used(w.drive) { // a test of the drive can have left it there
		message += " Nothing was written to it."
	}
	return job.EndWithWarning(message)
}

// remember keeps what the tape in the drive is good for until it leaves the drive.
func (w *work) remember(f Found) {
	serial := w.drive.Info().Serial
	for _, d := range w.Drives() {
		if d.Serial == serial && d.Loaded != nil && d.Loaded.Stay != "" {
			w.mu.Lock()
			w.seen[d.Loaded.Stay] = f
			w.mu.Unlock()
		}
	}
}

// damaged is for a tape whose description cannot be read. If the catalog asks for it, it goes on
// without it.
func (w *work) damaged(in *tape.Tape) (job.Outcome, error) {
	w.remember(Found{Kind: FoundDamaged, Name: in.Volume.Name, Barcode: in.Volume.Barcode})
	message := "What the tape says about itself cannot be read. Another tape can have the catalog too."
	w.mu.Lock()
	defer w.mu.Unlock()
	p, err := w.prepared()
	if err != nil || p == nil {
		return job.EndWithWarning(message), err
	}
	for _, t := range p.Tapes {
		if in.KnownUUID() != "" && t.UUID == in.KnownUUID() && t.Has == Wanted {
			message = "What " + t.ID + " says about itself cannot be read, so the catalog may lack files that are on it. Nothing more is written to it."
			return job.EndWithWarning(message), w.goWithout(t.UUID, Damaged)
		}
	}
	return job.EndWithWarning(message), nil
}

// keepDescription reads what a mounted tape says about itself, and keeps it in the folder.
func (w *work) keepDescription(ctx context.Context, v tape.Volume, in *tape.Tape) (out job.Outcome, done bool, err error) {
	began := time.Now()
	in = new(*in)
	in.Volume = v.Info() // the drive may not have known it
	folder, err := ontape.Open(ctx, v)
	switch {
	case errors.Is(err, ontape.ErrNone):
		return w.notUsable(in, FoundForeign, notOurs), true, nil
	case errors.Is(err, ontape.ErrNewer):
		return w.notUsable(in, FoundNewer, newerVersion), true, nil
	case errors.Is(err, ontape.ErrDamaged) && !tape.IsFinal(err):
		out, err := w.damaged(in)
		return out, true, err
	case err != nil:
		return out, true, err
	}
	if why := implausible(&folder.Info, in); why != "" {
		w.Log.WarnContext(ctx, "a tape says something about itself that cannot be true", "job", w.run.ID, "why", why)
		out, err := w.damaged(in)
		return out, true, err
	}
	i := &folder.Info
	if err := errors.Join(w.run.SetTitle("Read the catalog from "+i.Tape), w.run.SetTapes(i.Tape)); err != nil {
		return out, true, err
	}
	c := &collected{dir: w.path(tapesFolder, nameOf(i.VolumeUUID)+unfinished), Info: *i, Cartridge: in.Cartridge, Files: len(i.Files) + 1, Bytes: i.OwnBytes()}
	c.Info.Files, c.Info.Photos = nil, nil
	if c.Usage, err = v.Usage(); err != nil {
		return out, true, err
	}
	now, err := w.drive.Status(ctx) // the mount can have found out more than the drive could say before it
	if err != nil {
		return out, true, err
	}
	c.Interrupted = !in.Unmounted
	if c.NoEnd = now.Tape != nil && now.Tape.End == tape.EndMissing; c.NoEnd {
		if err := w.run.Log("%s has no end of data, so it is read without LTFS, as it was at its last proper unmount. It comes into the catalog as damaged. Nothing on it counts, and a restore can bring its files back after a confirmation.", i.Tape); err != nil {
			return out, true, err
		}
	}
	if err := errors.Join(os.RemoveAll(c.dir), os.MkdirAll(c.dir, 0o700)); err != nil {
		return out, true, err
	}
	defer func() {
		if err != nil || done {
			err = errors.Join(err, os.RemoveAll(c.dir))
		}
	}()
	w.run.Detail("Reading the catalog on " + i.Tape + ".")
	err = w.copyCatalog(ctx, folder, c)
	switch {
	case errors.Is(err, store.ErrNewerDatabase):
		return w.notUsable(in, FoundNewer, newerVersion), true, nil
	case err != nil:
		return out, true, err
	}
	switch is, err := w.belongs(ctx, c); {
	case err != nil:
		return out, true, err
	case is != ours:
		no, err := w.whyNot(ctx, c, is)
		if err != nil {
			return out, true, err
		}
		return w.refuse(Found{Name: in.Volume.Name, Barcode: in.Volume.Barcode}, no), true, nil
	}
	drives.Uses(w.drive)
	w.run.Detail("Reading the list of files on " + i.Tape + ".")
	limit, err := w.room()
	if err != nil {
		return out, true, err
	}
	err = folder.Keep(ctx, c.dir, limit)
	if errors.Is(err, ontape.ErrDamaged) && !tape.IsFinal(err) && ctx.Err() == nil {
		c.Partly = true
		w.Log.WarnContext(ctx, "the list of the files on a tape is damaged", "job", w.run.ID, "tape", i.Tape, "err", err)
		err = w.run.Log("The list of the files on %s is damaged, so only a part of it can be used.", i.Tape)
	}
	if err == nil && !c.Partly {
		err = c.lookForUnlisted(ctx, v)
	}
	if err != nil {
		return out, true, err
	}
	if c.Copy != nil {
		c.Copy.Took = time.Since(began)
	}
	if err := w.keep(c); err != nil {
		return out, true, err
	}
	w.c.Read = i.VolumeUUID
	return out, false, w.run.Save(&w.c, nil)
}

// implausible says why a description cannot be of this tape, or "". What it has is stored and
// shown, so it must be what tapeshelf would write.
func implausible(i *ontape.Info, in *tape.Tape) string {
	switch {
	case i.VolumeUUID == "" || i.VolumeUUID != in.Volume.UUID:
		return "the description is of another volume"
	case !library.ValidLabel(i.Tape, i.Barcode):
		return "the number or the barcode is none"
	case !printable(i.Collection.ID) || !printable(i.Collection.Name) || !printable(i.VolumeName):
		return "the name of the collection or of the volume is none"
	case i.Volume < 1 || i.Copy < 1 || i.Copy > library.MaxCopies:
		return "the number of the volume or of the copy is none"
	case i.WrittenAt.Before(i.FormattedAt) || i.FormattedAt.Unix() <= 0:
		return "it was written before it was formatted"
	case in.Generation != 0 && i.Generation != in.Generation:
		return "the generation is another one"
	}
	return ""
}

// room returns how many bytes may be used in the data folder.
func (w *work) room() (int64, error) {
	free, err := w.Free(w.DataDir)
	if err != nil {
		return 0, err
	}
	if free -= reserve; free <= 0 {
		return 0, errNoRoom
	}
	return free, nil
}

// copyCatalog unpacks the copy of the catalog, checks it and says in c what it has. If it cannot
// be used, c.Copy stays nil, and that is no error: the list of files takes its place.
func (w *work) copyCatalog(ctx context.Context, folder *ontape.Folder, c *collected) error {
	limit, err := w.room()
	if err != nil {
		return err
	}
	path := filepath.Join(c.dir, store.FileName)
	out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	// Later there are two more of them: the one that is prepared, and the one in use.
	err = folder.Catalog(ctx, out, limit/3)
	if err := errors.Join(err, out.Sync(), out.Close()); err != nil {
		return w.withoutCopy(ctx, c, path, err)
	}
	st, err := store.OpenCopy(ctx, c.dir)
	if err != nil {
		return w.withoutCopy(ctx, c, path, err)
	}
	err = w.describe(ctx, st, c)
	if err := errors.Join(err, st.Close()); err != nil {
		return w.withoutCopy(ctx, c, path, err)
	}
	return nil
}

// errUseless is for a copy of the catalog that is whole, and that this instance cannot use.
var errUseless = errors.New("the copy of the catalog is of no use")

// withoutCopy decides whether an error is only about the copy of the catalog.
func (w *work) withoutCopy(ctx context.Context, c *collected, path string, err error) error {
	about := errors.Is(err, ontape.ErrDamaged) || errors.Is(err, store.ErrDamaged) || errors.Is(err, store.ErrForeign) || errors.Is(err, errUseless)
	if ctx.Err() != nil || tape.IsFinal(err) || !about {
		return err
	}
	w.Log.WarnContext(ctx, "the copy of the catalog on a tape cannot be used", "job", w.run.ID, "tape", c.Info.Tape, "err", err)
	c.Copy, c.Library, c.Names, c.Knows, c.Open, c.Incomplete = nil, "", nil, nil, nil, nil
	for _, end := range []string{"", "-wal", "-shm"} {
		if err := ignoreMissing(os.Remove(path + end)); err != nil {
			return err
		}
	}
	return w.run.Log("The copy of the catalog on %s is damaged, so only the list of its own files is used.", c.Info.Tape)
}

// describe fills in what c says about the copy of the catalog.
func (w *work) describe(ctx context.Context, st *store.Store, c *collected) error {
	if err := w.ownSignIn(ctx, st); err != nil {
		return err
	}
	// What is stored on the tape must be acceptable here, or the instance could not start.
	current, err := settings.Open(ctx, w.Env, st)
	if err != nil {
		return fmt.Errorf("%w: %w", errUseless, err)
	}
	q := st.Read()
	totals, err := q.GetCatalogTotals(ctx)
	if err != nil {
		return err
	}
	owner, err := q.GetCatalogBackup(ctx)
	if err != nil {
		return err
	}
	names, err := q.ListLibraryNames(ctx)
	if err != nil {
		return err
	}
	rows, err := q.ListRecoveryTapes(ctx)
	if err != nil {
		return err
	}
	tapes, err := library.New(st, events.New(), current).Tapes(ctx)
	if err != nil {
		return fmt.Errorf("%w: %w", errUseless, err)
	}
	if !slices.ContainsFunc(tapes, func(t library.Tape) bool { return t.UUID == c.Info.VolumeUUID && t.ID == c.Info.Tape }) {
		return fmt.Errorf("%w: it does not know its own tape", errUseless)
	}
	c.Knows = map[string]string{}
	for _, t := range tapes {
		c.Knows[t.UUID] = t.ID
		if t.UUID != "" && t.InUse() && !t.Full {
			c.Open = append(c.Open, t.UUID)
		}
	}
	for _, row := range rows {
		c.Incomplete = append(c.Incomplete, row.VolumeUuid)
	}
	c.Library, c.Names = owner.Owner, names
	c.Copy = &Copy{
		UUID: c.Info.VolumeUUID, Tape: c.Info.Tape, Name: c.Info.VolumeName, At: c.Info.WrittenAt,
		Tapes: len(tapes), Files: totals.Files, Collections: int(totals.Collections),
	}
	return nil
}

// use makes a catalog of what was read, or adds it to the one in use.
func (w *work) use(ctx context.Context) (job.Outcome, error) {
	p, _, err := w.phase(ctx)
	if err != nil {
		return job.Outcome{}, err
	}
	w.mu.Lock()
	all, err := w.collected()
	w.mu.Unlock()
	if err != nil {
		return job.Outcome{}, err
	}
	i := slices.IndexFunc(all, func(c *collected) bool { return c.Info.VolumeUUID == w.c.Read })
	if i < 0 {
		return job.Outcome{}, fmt.Errorf("the folder for the volume %q is gone", w.c.Read)
	}
	one := all[i]
	if p == inUse {
		return w.useNow(ctx, one)
	}
	if p == fresh { // whoever reads a tape has changed their mind
		if err := w.Store.WriteTx(ctx, func(q *gen.Queries) error { return q.DeleteRecoveryState(ctx) }); err != nil {
			return job.Outcome{}, err
		}
	}
	if err := w.enough(all); err != nil {
		return job.Outcome{}, err
	}
	if err := w.prepare(ctx, w.run.Detail); err != nil {
		return job.Outcome{}, err
	}
	w.mu.Lock()
	made, err := w.prepared()
	w.mu.Unlock()
	if err != nil || made == nil {
		return job.Outcome{}, errors.Join(err, errors.New("no catalog was prepared"))
	}
	i = slices.IndexFunc(made.Tapes, func(t Tape) bool { return t.UUID == w.c.Read })
	if i < 0 {
		// It does not fit to the catalog, or is older than that, which does not know it.
		is := unclear
		if slices.Contains(planOf(all).ours, one) {
			is = ours
		} else if one.Library != "" {
			is = theirs
		}
		return w.other(ctx, one, is)
	}
	if err := w.run.Log("%s was written the last time on %s.", one.Info.Tape, one.Info.WrittenAt.UTC().Format(time.DateTime+" MST")); err != nil {
		return job.Outcome{}, err
	}
	if i := one.Info.Chain; i != nil && i.Unfinished && all[0] == one {
		if err := w.run.Log("%s", one.goesOn()); err != nil {
			return job.Outcome{}, err
		}
	}
	if t := made.Tapes[i]; t.Has == Skipped && !t.InUse() {
		return job.EndWithWarning(notAdded(t.Tape)), nil
	} else if t.Has == Damaged && one.Unlisted > 0 && !one.Partly {
		return job.EndWithWarning(one.incomplete()), nil
	} else if t.Has == Damaged || one.Partly || one.Copy == nil {
		return job.EndWithWarning("The description of " + one.Info.Tape + " is damaged, so the catalog has of it only what could be read."), nil
	}
	return job.End(), nil
}

// other is the end for a tape that turned out not to fit to the catalog. is says whether it belongs to this
// library all the same.
func (w *work) other(ctx context.Context, c *collected, is bond) (job.Outcome, error) {
	no, err := w.whyNot(ctx, c, is)
	if err != nil {
		return job.Outcome{}, err
	}
	w.mu.Lock()
	err = os.RemoveAll(c.dir)
	w.mu.Unlock()
	f := c.found()
	f.Copy = nil
	return w.refuse(f, no), err
}

// refuse ends the job for a tape whose files are not added, and remembers why for the page.
func (w *work) refuse(f Found, no refusal) job.Outcome {
	f.Kind, f.Why, f.Another = FoundOther, no.why, no.another
	w.remember(f)
	return w.useless(no.why)
}

// useNow adds the files on a tape to the catalog in use.
func (w *work) useNow(ctx context.Context, c *collected) (job.Outcome, error) {
	w.run.Detail("Adding the files on " + c.Info.Tape + " to the catalog.")
	before, err := w.onTape(ctx, c)
	if err != nil {
		return job.Outcome{}, err
	}
	has, err := w.add(ctx, w.Store, w.Library, c)
	if errors.Is(err, library.ErrNotOurs) {
		return w.other(ctx, c, ours) // only such a tape comes here
	}
	if err != nil {
		return job.Outcome{}, err
	}
	err = w.Store.WriteTx(ctx, func(q *gen.Queries) error { return addNames(ctx, q, c) })
	if err != nil {
		return job.Outcome{}, err
	}
	w.Bus.Publish(events.TapeUpdated{Tape: c.Info.Tape})
	w.Bus.Publish(events.CollectionUpdated{Collection: c.Info.Collection.ID})
	after, err := w.onTape(ctx, c)
	if err != nil {
		return job.Outcome{}, err
	}
	f := c.found()
	f.Added = catalog.Amount{Files: after.Files - before.Files, Bytes: after.Bytes - before.Bytes}
	if c.Partly {
		f.Why = "The list of the files on " + c.Info.Tape + " is damaged, so the catalog has of it only what could be read."
	} else if has == Damaged {
		f.Why = c.incomplete()
	} else if has == Skipped {
		t, err := w.Library.Tape(ctx, c.Info.Tape)
		if err != nil {
			return job.Outcome{}, err
		}
		f.Why = notAdded(t)
	}
	w.remember(f)
	if f.Why != "" {
		return job.EndWithWarning(f.Why), w.removeAll()
	}
	return job.End(), w.removeAll()
}

// onTape counts the files that the catalog in use has on a tape. It is 0 for one that it does not know.
func (w *work) onTape(ctx context.Context, c *collected) (a catalog.Amount, err error) {
	return a, w.Store.ReadTx(ctx, func(q *gen.Queries) error {
		tapes, err := library.Tapes(ctx, q)
		if err != nil {
			return err
		}
		for _, t := range tapes {
			if t.UUID == c.Info.VolumeUUID {
				on, err := q.SumOnTape(ctx, t.Row)
				a = catalog.Amount{Files: on.Files, Bytes: on.Bytes}
				return err
			}
		}
		return nil
	})
}

// notAdded is the message about a tape with files that the catalog does not know, and that does not count.
func notAdded(t library.Tape) string {
	text := t.ID + " is " + string(t.Condition) + " in the catalog, so the files that were found on it were not added."
	switch t.Condition {
	case library.Lost:
		text += " If this is the tape, mark it as found, and then read it again."
	case library.Damaged:
		text += " Check it: the check adds them."
	case library.Replaced:
		text += " If you want to have them, keep the tape as a copy, and then read it again."
	}
	return text
}

// enough says whether there is room for the catalog that is made, and for the log of the one in
// use while it is replaced.
func (w *work) enough(all []*collected) error {
	var size int64
	for _, c := range all {
		for _, name := range []string{store.FileName, filepath.Join(pack.OwnFolder, "manifest.csv.zst")} {
			if info, err := os.Stat(filepath.Join(c.dir, name)); err == nil {
				size += info.Size()
			}
		}
	}
	free, err := w.Free(w.DataDir)
	if err == nil && free < 3*size+reserve {
		err = errNoRoom
	}
	return err
}
