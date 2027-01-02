// Package loading is the job kind load_previews: it reads the previews of photos back from a
// tape, for those that are not in tapeshelf any more.
//
// It has one step, read. The list of previews on the tape says which zip files have something
// that is missing here, and only these are read, in the order in which they are on the tape.
// So nothing has to be kept for an interruption: what has come back is not missing any more.
//
// A damaged file costs only what it has. Without the list, the job reads all zip files; and of
// a zip file, every picture counts that is right by its checksum.
//
// The tape is only mounted read-only, as by the package restoring, also if LTFS wants to
// repair it.
package loading

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/words"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/preview"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// Name is the name of the kind in the API.
const Name = "load_previews"

// atOnce is how many previews are stored together. After an interruption, at most so many
// are read again, besides what is in front of them in the zip file.
const atOnce = 200

// reserve is what the job leaves free. The catalog is in the same folder, and it matters more.
const reserve = 1e9

// Params are the parameters of the job.
type Params struct {
	Collection string `json:"collection"` // id
	Tape       string `json:"tape"`
}

// Spec returns the job that loads the previews of a collection from a tape.
func Spec(collection, tape string) (job.Spec, error) {
	raw, err := json.Marshal(Params{collection, tape})
	return job.Spec{Kind: Name, Params: raw}, err
}

// Unfinished returns the number of a job that loads previews of a collection, or 0.
func Unfinished(ctx context.Context, st *store.Store, collection string) (id int64, err error) {
	err = st.ReadTx(ctx, func(q *gen.Queries) error {
		jobs, err := job.OfCollection(ctx, q, collection)
		if i := slices.IndexFunc(jobs, func(j job.Unfinished) bool { return j.Kind == Name }); i >= 0 {
			id = jobs[i].ID
		}
		return err
	})
	return id, err
}

// Config is what the jobs work with.
type Config struct {
	Log         *slog.Logger
	Bus         *events.Bus
	Collections *collection.Collections
	Library     *library.Library
	Previews    *preview.Service
	// Room returns how many bytes are free where the previews are stored.
	Room func() (int64, error)
}

// Kind implements job.Kind.
type Kind struct{ Config }

var _ job.Kind = (*Kind)(nil)

// New returns the kind. Register it as Name.
func New(c Config) *Kind { return &Kind{c} }

func read(raw json.RawMessage) (p Params, err error) {
	if err := job.ReadParams(raw, &p); err != nil {
		return p, fault.New(fault.BadRequest, "Loading previews has the parameters collection and tape, which are texts.")
	}
	return p, nil
}

// find returns the collection and the tape, if the tape can have previews of it.
func (k *Kind) find(ctx context.Context, p Params) (*collection.Collection, library.Tape, error) {
	c, err := k.Collections.Get(ctx, p.Collection)
	if err != nil {
		return nil, library.Tape{}, err
	}
	if c.Kind != collection.Photos {
		return nil, library.Tape{}, fault.New(fault.NotFound, "%s is not a collection of photos.", c.Name)
	}
	if p.Tape == "" {
		return nil, library.Tape{}, fault.Invalid("tape", "must be the number of a tape.")
	}
	t, err := k.Library.Tape(ctx, p.Tape)
	switch {
	case err != nil:
		return nil, t, err
	case t.Collection != c.ID:
		return nil, t, fault.Invalid("tape", "must be a tape of this collection.")
	case t.Condition != library.OK && (t.Condition != library.Damaged || t.NoEndAt == nil):
		return nil, t, fault.New(fault.Conflict, "%s is marked as %s, so nothing is read from it.", t.ID, t.Condition)
	}
	return c, t, nil
}

// Describe implements job.Kind.
func (k *Kind) Describe(ctx context.Context, raw json.RawMessage) (job.Description, error) {
	p, err := read(raw)
	if err != nil {
		return job.Description{}, err
	}
	c, t, err := k.find(ctx, p)
	if err != nil {
		return job.Description{}, err
	}
	// If nobody knows what is on the tape, the job finds out.
	all, missing, err := k.Previews.OnlyThere(ctx, t.UUID)
	if err != nil {
		return job.Description{}, err
	}
	if t.WrittenAt == nil {
		return job.Description{}, fault.New(fault.Conflict, "%s has no previews yet.", t.ID)
	}
	if all > 0 && missing == 0 {
		return job.Description{}, fault.New(fault.Conflict, "All previews on %s are in tapeshelf already.", t.ID)
	}
	return job.Description{
		Title: "Load previews of " + c.Name + " from " + t.ID, Collection: c.ID, Tapes: []string{t.ID}, TapeIndex: 1, TapeCount: 1,
		Access: job.ReadTape, Steps: []string{job.StepRead}, Total: job.Amount{Files: missing},
		Refuse: func(unfinished []job.Job) error {
			for _, j := range unfinished {
				if j.Kind == Name && slices.Contains(j.Tapes, t.ID) {
					return fault.New(fault.Conflict, "Job #%d loads the previews from %s already.", j.ID, t.ID)
				}
			}
			return nil
		},
	}, nil
}

// checkpoint is what the job remembers.
type checkpoint struct {
	// UUID and Cartridge are those of the tape, for Look. They are empty before the first call
	// of Step.
	UUID, Cartridge string
	// Locked means that the tape must come with its write-protect tab closed.
	Locked bool `json:",omitempty"`
	// NoEnd means that the tape has no end of data. What was asked for before that was known is not needed
	// any more.
	NoEnd  bool `json:",omitempty"`
	Loaded job.Amount
}

// is says whether a tape in a drive is the one of the job. Reading does no harm, so one of
// both proofs is enough: the volume, or the cartridge if the drive cannot say which volume is
// on it. After mounting, the volume must be the right one in any case.
func (c *checkpoint) is(t *tape.Tape) bool {
	if uuid := t.KnownUUID(); uuid != "" {
		return uuid == c.UUID
	}
	return c.Cartridge != "" && t.Cartridge == c.Cartridge && (t.Content == tape.ContentVolume || t.Content == tape.ContentUnknown)
}

// Look implements job.Kind.
func (k *Kind) Look(_ context.Context, r job.Record, _ tape.DriveInfo, status tape.Status) (job.Sight, error) {
	if r.Wait.Reason != job.ReasonTape || status.Tape == nil {
		return job.NotYet, nil
	}
	var c checkpoint
	if err := r.Load(&c); err != nil {
		return job.NotYet, err
	}
	if c.is(status.Tape) && (!c.Locked || status.Tape.WriteProtected) {
		return job.Right, nil
	}
	return job.Wrong, nil // Step ejects it and says why
}

// Resume implements job.Kind.
func (k *Kind) Resume(context.Context, *job.Run) (job.Outcome, error) { return job.Continue(), nil }

// Cleanup implements job.Kind.
func (k *Kind) Cleanup(context.Context, job.Record) error { return nil }

// Step implements job.Kind.
func (k *Kind) Step(ctx context.Context, run *job.Run) (job.Outcome, error) {
	w := &work{Kind: k, run: run, drive: run.Drive()}
	var raw json.RawMessage
	if err := errors.Join(run.Load(&w.c), run.Params(&raw)); err != nil {
		return job.Outcome{}, err
	}
	p, err := read(raw)
	if err != nil {
		return job.Outcome{}, err
	}
	// Both can have changed since the job was added.
	c, t, err := k.find(ctx, p)
	if err != nil {
		return job.Outcome{}, err
	}
	w.tape, w.collection = t, c.ID
	if w.row, err = k.Previews.Row(ctx, c.ID); err != nil {
		return job.Outcome{}, err
	}
	if w.c.UUID != t.UUID {
		w.c.UUID, w.c.Cartridge = t.UUID, t.Cartridge
		if err := run.Save(&w.c, nil); err != nil {
			return job.Outcome{}, err
		}
	}
	out, err := w.read(ctx)
	if err != nil && ctx.Err() == nil {
		return w.explain(ctx, err)
	}
	return out, err
}

// work is one call of Step.
type work struct {
	*Kind
	run        *job.Run
	drive      tape.Drive
	c          checkpoint
	tape       library.Tape
	collection string
	row        int64 // of the collection in the catalog
}

// storeError is an error of one of the databases.
type storeError struct{ error }

func (e storeError) Unwrap() error { return e.error }

// explain turns an error into what the user needs to know.
func (w *work) explain(ctx context.Context, err error) (job.Outcome, error) {
	if _, storing := errors.AsType[storeError](err); storing {
		w.Log.ErrorContext(ctx, "cannot store previews from a tape", "job", w.run.ID, "err", err)
		return job.Stop("tapeshelf could not store the previews. Look whether the data folder is full. Then resume the job, which goes on with those that are missing.", 0), nil
	}
	if errors.Is(err, tape.ErrNoTape) || errors.Is(err, tape.ErrWrongTape) {
		return w.wait(ctx, "The tape left the drive.", nil), nil
	}
	if errors.Is(err, tape.ErrDriveGone) {
		w.run.Detail("The drive was gone. The job goes on when it is back.")
	}
	return job.Outcome{}, err
}

// read loads everything as soon as the tape is in the drive.
func (w *work) read(ctx context.Context) (job.Outcome, error) {
	if w.tape.NoEndAt != nil && !w.c.NoEnd {
		w.c.NoEnd, w.c.Locked = true, false
		if err := errors.Join(w.run.Save(&w.c, nil), w.run.Log("%s has no end of data, so it is read without LTFS, as it was at its last proper unmount. Nothing is written to it.", w.tape.ID)); err != nil {
			return job.Outcome{}, storeError{err}
		}
	}
	in, err := tape.Inside(ctx, w.drive)
	if err != nil {
		return job.Outcome{}, err
	}
	switch {
	case in == nil:
		return w.wait(ctx, "", nil), nil
	case !w.c.is(in):
		out := w.wait(ctx, fmt.Sprintf("The tape in the drive was “%s”.", in.KnownAs()), in)
		return out, out.Eject(w.drive)
	case w.c.Locked && !in.WriteProtected:
		return w.wait(ctx, locked(w.tape.ID), nil), w.drive.Eject()
	}
	if in.KnownUUID() != "" { // otherwise LTFS says which tape it is
		drives.Uses(w.drive)
	}
	v, learned, err := w.Library.MountToRead(ctx, w.drive, *in, w.c.NoEnd)
	if learned {
		t, err := w.Library.Tape(ctx, w.tape.ID)
		if err != nil {
			return job.Outcome{}, storeError{err}
		}
		w.tape = t
		return w.read(ctx)
	}
	if failed, ok := errors.AsType[library.NotRecorded](err); ok {
		return job.Outcome{}, storeError{failed}
	}
	switch {
	case err == nil && v.Info().UUID != w.tape.UUID:
		// The drive could not say which volume it was.
		if err := v.Unmount(); err != nil {
			return job.Outcome{}, err
		}
		out := w.wait(ctx, "The tape in the drive has another volume.", in)
		return out, out.Eject(w.drive)
	case err == nil:
		drives.Uses(w.drive)
		out, err := w.load(ctx, v)
		return out, errors.Join(err, v.Unmount())
	case errors.Is(err, tape.ErrNeedsRepair) && !w.c.Locked:
		w.c.Locked = true
		if err := errors.Join(w.run.Save(&w.c, nil), w.run.Log("%s was in the drive when the power or tapeshelf went, so it needs a repair, which writes to it. This job only reads, so it asks for the tape with its write-protect tab closed.", w.tape.ID)); err != nil {
			return job.Outcome{}, storeError{err}
		}
		return w.wait(ctx, locked(w.tape.ID), nil), w.drive.Eject()
	case errors.Is(err, tape.ErrNoTape), errors.Is(err, tape.ErrDriveGone), errors.Is(err, tape.ErrBusy), ctx.Err() != nil:
		return job.Outcome{}, err
	}
	w.Log.WarnContext(ctx, "cannot mount a tape to load previews from it", "job", w.run.ID, "tape", w.tape.ID, "err", err)
	if errors.Is(err, tape.ErrMedia) || errors.Is(err, tape.ErrNoVolume) || errors.Is(err, tape.ErrGeneration) {
		failed := fault.New(fault.Conflict, "The drive cannot read %s. The job has only tried to read it, so nothing on it has changed.", w.tape.ID)
		failed.Cause = err
		return job.Outcome{}, failed
	}
	return job.Stop("LTFS could not mount "+w.tape.ID+", and the log of tapeshelf says why. Resume the job to try again.", 0), nil
}

func locked(id string) string {
	return id + " was not ejected properly the last time. Nothing must change on it now: close its write-protect tab, so that the word or the lock shows."
}

// wait asks for the tape. other is the one that was in the drive instead, or nil.
func (w *work) wait(ctx context.Context, why string, other *tape.Tape) job.Outcome {
	wait := job.Wait{Reason: job.ReasonTape, Tape: w.tape.ID}
	if other != nil {
		number := ""
		if uuid := other.KnownUUID(); uuid != "" {
			// It is only for a text, so an error does not matter.
			numbers, err := w.Library.Numbers(ctx, []string{uuid})
			if err != nil {
				w.Log.ErrorContext(ctx, "cannot find out the number of a tape", "err", err)
			}
			number = numbers[uuid]
		}
		why = job.Another(w.drive, &wait, other, number, why)
	}
	insert := "Insert the tape " + w.tape.ID + "."
	if w.c.Locked {
		insert = "Then insert " + w.tape.ID + " again."
	}
	w.run.Detail(strings.TrimSpace(why + " " + insert))
	return job.WaitFor(wait)
}

// errPause goes through the reading of a zip file when the user wants a pause.
var errPause = errors.New("the user wants a pause")

// load reads every zip file with something that is missing here.
func (w *work) load(ctx context.Context, v tape.Volume) (job.Outcome, error) {
	folder, err := ontape.Open(ctx, v)
	if errors.Is(err, ontape.ErrNone) || errors.Is(err, ontape.ErrDamaged) {
		if err := w.Previews.Damaged(ctx, w.tape.UUID, 0); err != nil {
			return job.Outcome{}, storeError{err}
		}
		failed := fault.New(fault.Conflict, "The description of %s in /_tapeshelf/ is missing or damaged, so tapeshelf cannot find its previews.", w.tape.ID)
		failed.Cause = err
		return job.Outcome{}, failed
	}
	if err != nil {
		return job.Outcome{}, err
	}
	l := &loader{work: w, progress: events.NewProgress(w.Bus, events.PreviewsProgress{})}
	defer func() { l.progress.Done(events.PreviewsProgress{}) }()
	zips, need, err := l.plan(ctx, folder)
	if err != nil {
		return job.Outcome{}, err
	}
	room, err := w.Room()
	if err != nil {
		return job.Outcome{}, err
	}
	if need > 0 && room < need+reserve {
		return job.Stop(fmt.Sprintf("The previews need about %s in the data folder, and %s must stay free there for the catalog. Only %s are free. Make room, and then resume the job.",
			size(need), size(reserve), size(room)), 0), nil
	}
	for _, zip := range zips {
		err := l.zip(ctx, folder, zip)
		if errors.Is(err, errPause) {
			return job.Pause(), l.save()
		}
		if err := errors.Join(err, l.save()); err != nil {
			return job.Outcome{}, err
		}
	}
	if !l.damaged {
		// From now on, it is known what the tape has, also if that is nothing.
		if err := w.Previews.OnTape(ctx, l.collection, l.tape.UUID, 0, nil); err != nil {
			return job.Outcome{}, storeError{err}
		}
	}
	return l.end()
}

// loader loads the previews from a mounted tape.
type loader struct {
	*work
	progress *events.Progress
	// missing are the previews that the tape has and that are not here. It is nil if the list
	// on the tape is damaged.
	missing     map[catalog.SHA256]bool
	total, done job.Amount
	batch       []preview.Loaded
	damaged     bool
}

// plan returns the zip files that have something that is missing here, in the order of the
// tape, and about how much room that needs.
func (l *loader) plan(ctx context.Context, folder *ontape.Folder) (zips []ontape.PreviewZip, need int64, err error) {
	type one struct {
		content catalog.SHA256
		zip     int64
	}
	var all []one
	has := map[int64]int64{}
	err = folder.ListPreviews(ctx, func(content catalog.SHA256, zip int64) {
		all = append(all, one{content, zip})
		has[zip]++
	})
	zips = folder.PreviewZips()
	if errors.Is(err, ontape.ErrDamaged) && !tape.IsFinal(err) && ctx.Err() == nil {
		l.Log.WarnContext(ctx, "the list of the previews on a tape is damaged", "job", l.run.ID, "tape", l.tape.ID, "err", err)
		if len(zips) > 0 {
			if err := l.run.Log("The list of the previews on %s is damaged, so all of them are read.", l.tape.ID); err != nil {
				return nil, 0, storeError{err}
			}
		}
		for _, zip := range zips {
			l.total.Bytes += zip.Bytes
		}
		return zips, l.total.Bytes, nil
	}
	if err != nil {
		return nil, 0, err
	}
	l.missing = map[catalog.SHA256]bool{}
	missing := map[int64]int64{}
	for part := range slices.Chunk(all, 1000) {
		contents, at := make([]catalog.SHA256, len(part)), make(map[catalog.SHA256]int64, len(part))
		for i, p := range part {
			contents[i], at[p.content] = p.content, p.zip
		}
		list, err := l.Previews.ToLoad(ctx, l.row, contents)
		if err != nil {
			return nil, 0, storeError{err}
		}
		for _, content := range list {
			l.missing[content] = true
			missing[at[content]]++
		}
	}
	zips = slices.DeleteFunc(zips, func(zip ontape.PreviewZip) bool { return missing[zip.Number] == 0 })
	l.total.Files = int64(len(l.missing))
	for _, zip := range zips {
		l.total.Bytes += zip.Bytes
		need += int64(float64(zip.Bytes) * float64(missing[zip.Number]) / float64(has[zip.Number]))
	}
	return zips, need, nil
}

// zip loads what is missing from one zip file.
func (l *loader) zip(ctx context.Context, folder *ontape.Folder, zip ontape.PreviewZip) error {
	l.run.Detail("Reading " + zip.Name + ".")
	began, broken := l.done.Bytes, 0
	var all []catalog.SHA256
	err := folder.ReadPreviews(ctx, zip, func(content catalog.SHA256, jpeg []byte) error {
		all = append(all, content)
		l.done.Bytes += int64(len(jpeg))
		if l.missing == nil || l.missing[content] {
			one, err := preview.NewLoaded(content, slices.Clone(jpeg))
			if err != nil {
				broken++
				return nil
			}
			l.batch = append(l.batch, one)
		}
		if len(l.batch) >= atOnce {
			if err := l.store(ctx); err != nil {
				return err
			}
		}
		if l.run.PauseRequested() {
			return errPause
		}
		l.run.Progress(l.done, l.total)
		return nil
	})
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err := l.store(ctx); err != nil {
		return err
	}
	if broken > 0 && err == nil {
		err = fmt.Errorf("%w: %s: %d pictures are no previews", ontape.ErrDamaged, zip.Name, broken)
	}
	l.done.Bytes = began + zip.Bytes
	l.run.Progress(l.done, l.total)
	switch {
	case err == nil:
		err = l.Previews.OnTape(ctx, l.collection, l.tape.UUID, zip.Number, all)
	case errors.Is(err, ontape.ErrDamaged) && !tape.IsFinal(err):
		l.damaged = true
		l.Log.WarnContext(ctx, "a file with previews on a tape is damaged", "job", l.run.ID, "tape", l.tape.ID, "err", err)
		err = errors.Join(l.Previews.Damaged(ctx, l.tape.UUID, zip.Number),
			l.run.Log("%s on %s is damaged. The previews in it that can still be read were loaded.", zip.Name, l.tape.ID))
	default:
		return err
	}
	if err != nil {
		return storeError{err}
	}
	return nil
}

// store stores the pictures that were read.
func (l *loader) store(ctx context.Context) error {
	batch := l.batch
	l.batch = nil
	if l.missing == nil {
		contents := make([]catalog.SHA256, len(batch))
		for i := range batch {
			contents[i] = batch[i].Content
		}
		missing, err := l.Previews.ToLoad(ctx, l.row, contents)
		if err != nil {
			return storeError{err}
		}
		batch = slices.DeleteFunc(batch, func(one preview.Loaded) bool { return !slices.Contains(missing, one.Content) })
	}
	if len(batch) == 0 {
		return nil
	}
	if err := l.Previews.AddLoaded(ctx, l.row, batch); err != nil {
		return storeError{err}
	}
	for _, one := range batch {
		delete(l.missing, one.Content)
		l.c.Loaded.Bytes += int64(len(one.JPEG))
	}
	l.c.Loaded.Files += int64(len(batch))
	l.done.Files += int64(len(batch))
	l.progress.Report()
	return nil
}

func (l *loader) save() error {
	if err := l.run.Save(&l.c, nil); err != nil {
		return storeError{err}
	}
	return nil
}

// end says what came of it.
func (l *loader) end() (job.Outcome, error) {
	n := l.c.Loaded.Files
	if n == 0 && l.damaged {
		return job.Outcome{}, fault.New(fault.Conflict, "None of the previews that are missing here can be read from %s.", l.tape.ID)
	}
	text := fmt.Sprintf("Loaded %s from %s.", words.Count(n, "preview"), l.tape.ID)
	switch {
	case n == 0:
		text = fmt.Sprintf("%s has no preview that is missing in tapeshelf.", l.tape.ID)
	case len(l.missing) > 0:
		text += fmt.Sprintf(" %s could not be read.", words.Count(int64(len(l.missing)), "preview"))
	}
	l.run.Detail(text)
	if err := l.run.Log("%s", text); err != nil {
		return job.Outcome{}, storeError{err}
	}
	return job.End(), nil
}

// size is such as "3.6 GB".
func size(bytes int64) string {
	if bytes < 1e9 {
		return fmt.Sprintf("%.0f MB", float64(bytes)/1e6)
	}
	return fmt.Sprintf("%.1f GB", float64(bytes)/1e9)
}
