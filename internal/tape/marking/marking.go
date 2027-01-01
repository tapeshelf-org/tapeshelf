// Package marking writes on old tapes what has become of them, after others have taken their place: in
// the chip of the cartridge and in the file REPLACED.txt. "Old tapes after the replacement" in
// docs/product.md has the rules, and library.Mark what is known about it.
//
// # When
//
// By itself, as soon as such a tape is in a drive that has nothing to do, and that no job needs, also
// none that is scheduled to begin within 15 minutes, with this tape or another one. Nobody is asked to
// insert a tape for that. A drive that only reads by its role writes no note. The drive is reserved first, then everything is looked at once
// more, in one transaction with the record that it begins. A job that is added meanwhile waits for the
// few minutes, as it waits for an eject.
//
// # Nothing gets worse
//
// The note is the only thing that is ever written to such a tape, and no other file of it is touched:
// the file is new, gets its data under another name first, and needs some thousand bytes after the end
// of the data. A tape for which that could be too much gets only the text in the chip, which is not on
// the tape: one that is write-protected, that the drive can only read, that has had errors, that is full,
// that was not unmounted properly some time before, or that has files which exist nowhere else, unless the
// owner has agreed that something is added to it. A tape without an end of data gets neither of them,
// because nothing may write to it. What could not be written is recorded, and tried again when the tape is
// inserted the next time.
//
// After a power cut in the middle, the volume needs the same repair as after any other one. The record
// says that the tape was going to be written, so this package does it as soon as the tape is there, but not
// if the tape has lost its end of data, or if the drive cannot say whether it has. An
// attempt that was interrupted before that is no reason for a repair: the next one looks at the tape
// first, like the first one.
package marking

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/pack"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

const (
	// File is the note on the tape. unfinished is its name until it is complete.
	File       = pack.OwnFolder + "/REPLACED.txt"
	unfinished = File + ".new"

	// margin is how much must be free, or a hundredth of a small tape. The note needs much less, and
	// Usage leaves out what the index needs, but it is only an estimate.
	margin = 64 << 20
	// ahead is how soon a scheduled job must begin, so that the note waits for another time.
	ahead = 15 * time.Minute
	// retryAfter is when it looks again after an error of the database.
	retryAfter = time.Minute
	// idle is how long it rests if nothing happens. Every change that matters is an event.
	idle = 24 * time.Hour
)

// doing is what somebody reads who wants the drive meanwhile.
const doing = "Tapeshelf is writing a note to the old tape in the drive that says which one has replaced it. That takes a few minutes."

// Config is what a Marker needs.
type Config struct {
	Log     *slog.Logger
	Store   *store.Store
	Bus     *events.Bus
	Library *library.Library
	Drives  Drives
	Catalog *catalog.Catalog
	// StorageDir is the folder of the NAS.
	StorageDir string
	// Ready reports whether the setup has ended.
	Ready func(context.Context) (bool, error)
}

// Drives is what it needs from *drives.Registry.
type Drives interface {
	List() []drives.Drive
	UseStay(ctx context.Context, serial, stay, doing string, f func(tape.Drive) error) error
}

// Marker marks old tapes. Run does the work.
type Marker struct {
	Config
	// failed is for Run alone: the notes that were interrupted, by the serial number of the drive. They
	// are not tried again before the tape or the note is another one.
	failed map[string]attempt
}

type attempt struct{ stay, text string }

// New returns a marker.
func New(c Config) *Marker {
	return &Marker{Config: c, failed: map[string]attempt{}}
}

// Run looks whenever something has changed. It returns soon after ctx has ended.
func (m *Marker) Run(ctx context.Context) {
	m.Bus.KeepLooking(ctx, make(chan struct{}, 1), matters, m.look)
}

func matters(e events.Event) bool {
	switch e.(type) {
	case events.DriveUpdated, events.JobUpdated, events.QueueChanged, events.SetupUpdated, events.TapeUpdated:
		return true
	}
	return false
}

// look marks each old tape that is in a drive, and returns when to look again.
func (m *Marker) look(ctx context.Context) time.Duration {
	ready, err := m.Ready(ctx)
	if ready && err == nil {
		for _, d := range m.Drives.List() {
			err = errors.Join(err, m.follow(ctx, d))
		}
	}
	if err != nil && ctx.Err() == nil {
		m.Log.ErrorContext(ctx, "cannot find out whether an old tape needs its note", "err", err)
		return retryAfter
	}
	return idle
}

// follow looks at one drive. The error is one of the database.
func (m *Marker) follow(ctx context.Context, d drives.Drive) error {
	in := d.Loaded
	if d.State != drives.StateIdle || d.Role == drives.RoleReadOnly || in == nil || in.Stay == "" || !in.LTFS {
		return nil
	}
	one, err := m.Library.WantsMark(ctx, in.Cartridge.Volume.UUID, in.Stay)
	if err != nil || one == nil || m.failed[d.Serial] == (attempt{in.Stay, one.MarkText()}) {
		return err
	}
	if needed, err := job.NeedsDrive(ctx, m.Store.Read(), m.Drives.List(), d, time.Now().Add(ahead)); needed != 0 || err != nil {
		return err
	}
	err = m.Drives.UseStay(ctx, d.Serial, in.Stay, doing, func(drive tape.Drive) error { return m.mark(ctx, d, drive) })
	if _, refused := errors.AsType[*fault.Error](err); refused || ctx.Err() != nil || errors.Is(err, tape.ErrDriveGone) {
		return nil // somebody was faster, or the drive is away, and an event says when there is something new
	}
	return err
}

// mark writes the note to the tape in a drive that nobody else can use now.
func (m *Marker) mark(ctx context.Context, d drives.Drive, drive tape.Drive) error {
	var of *library.Tape
	var again bool
	err := m.change(ctx, func(q *gen.Queries, tx *library.Tx) (err error) {
		of = nil
		if needed, err := job.NeedsDrive(ctx, q, m.Drives.List(), d, time.Now().Add(ahead)); needed != 0 || err != nil {
			return err
		}
		of, again, err = tx.BeginMark(d.Loaded.Cartridge.Volume.UUID, d.Loaded.Stay)
		return err
	})
	if err != nil || of == nil {
		return err
	}
	log := m.Log.With("tape", of.ID, "serial", d.Serial)
	begins := func() error {
		return m.change(ctx, func(_ *gen.Queries, tx *library.Tx) error { return tx.MarkFileBegins(*of, d.Loaded.Stay) })
	}
	only, err := m.onlyCopy(ctx, *of)
	if err != nil {
		return err
	}
	missing, err := write(ctx, log, drive, *of, only, again, begins)
	if err != nil {
		// Nobody knows what is on the tape, and the record says so.
		m.failed[d.Serial] = attempt{d.Loaded.Stay, of.MarkText()}
		log.WarnContext(ctx, "the note on an old tape was interrupted; it is written when the tape is inserted again", "err", err)
		return nil
	}
	if len(missing) > 0 {
		log.WarnContext(ctx, "the note on an old tape is not complete", "missing", missing)
	} else {
		log.InfoContext(ctx, "an old tape has the note that another one counts instead", "note", of.MarkText())
	}
	// It is done, so it is recorded also while the server stops.
	return m.change(context.WithoutCancel(ctx), func(_ *gen.Queries, tx *library.Tx) error { return tx.EndMark(*of, missing, d.Loaded.Stay) })
}

// onlyCopy says whether the tape can have files that exist nowhere else and the owner has not agreed that something is
// added to it. Nobody is asked for a note.
func (m *Marker) onlyCopy(ctx context.Context, of library.Tape) (bool, error) {
	if of.AddingAgreedAt != nil || of.Unlisted {
		return of.AddingAgreedAt == nil, nil
	}
	only, err := scan.OnlyOn(ctx, m.Catalog, m.StorageDir, of.Row)
	return only.Files > 0, err
}

func (m *Marker) change(ctx context.Context, f func(*gen.Queries, *library.Tx) error) error {
	var tx *library.Tx
	err := m.Store.WriteTx(ctx, func(q *gen.Queries) (err error) {
		if tx, err = m.Library.In(ctx, q); err != nil {
			return err
		}
		return f(q, tx)
	})
	if err == nil {
		m.Library.Publish(tx)
	}
	return err
}

// write returns the parts of the note that could not be written. An error means that it was
// interrupted, so that nobody knows what is there. begins is called before the tape is changed for the
// first time, unless again says that it was already. only is what onlyCopy says.
func write(ctx context.Context, log *slog.Logger, drive tape.Drive, of library.Tape, only, again bool, begins func() error) (missing []string, err error) {
	status, err := drive.Status(ctx)
	if err != nil {
		return nil, err
	}
	in := status.Tape
	if in == nil {
		return nil, tape.ErrNoTape
	}
	if in.Volume.UUID != of.UUID {
		return nil, tape.ErrWrongTape
	}
	none := []string{library.MarkChip, library.MarkFile}
	if why, err := untouchable(ctx, drive, in, of, again); why != "" || err != nil {
		if err == nil {
			log.InfoContext(ctx, "an old tape gets no note", "because", why)
		}
		return none, err
	}
	why := spare(drive.Info(), in, of)
	if why == "" && only {
		why = "it has files that exist nowhere else, and nobody has agreed that something is added to it"
	}
	if why != "" {
		log.InfoContext(ctx, "an old tape gets no file with a note", "because", why)
		missing = append(missing, library.MarkFile)
	} else if err := writeFile(ctx, drive, of, again, begins, []byte(Text(of))); interrupted(ctx, err) {
		return nil, err
	} else if errors.Is(err, tape.ErrNoEnd) { // LTFS has found it out, and the watcher of internal/tape/noend records it
		log.WarnContext(ctx, "an old tape gets no note", "err", err)
		return none, nil
	} else if err != nil {
		log.WarnContext(ctx, "the file with the note is not on the old tape", "err", err)
		missing = append(missing, library.MarkFile)
	}
	if err := tape.WriteChip(ctx, drive, in.Cartridge, of.MarkText()); interrupted(ctx, err) {
		return nil, err
	} else if err != nil {
		log.WarnContext(ctx, "the note is not in the chip of the old tape", "err", err)
		missing = append([]string{library.MarkChip}, missing...)
	}
	return missing, nil
}

// untouchable returns why nothing is written to the tape, not even to its chip, or "". again is as in write:
// then the tape was mounted for writing before, and if the drive cannot say whether it still has its end of data,
// a repair could make it worse. The note is not worth that.
func untouchable(ctx context.Context, drive tape.Drive, in *tape.Tape, of library.Tape, again bool) (string, error) {
	switch {
	case in.End == tape.EndMissing || of.NoEndAt != nil:
		return "it has no end of data", nil
	case !again || in.End != tape.EndUnknown:
		return "", nil
	}
	switch err := with(ctx, drive, tape.ReadOnly, of, func(tape.Volume) error { return nil }); {
	case errors.Is(err, tape.ErrNeedsRepair):
		return "the last try was interrupted, and the drive cannot say whether the tape still has its end of data", nil
	case errors.Is(err, tape.ErrNoEnd):
		return "it has no end of data", nil
	case interrupted(ctx, err):
		return "", err
	}
	return "", nil // whatever else is wrong, the attempt finds it out
}

// spare returns why nothing is written to the tape itself, or "".
func spare(d tape.DriveInfo, in *tape.Tape, of library.Tape) string {
	switch {
	case in.WriteProtected:
		return "it is write-protected"
	case of.Suspect:
		return "a check has found errors on it"
	}
	return tape.Refusal(d, in)
}

func interrupted(ctx context.Context, err error) bool {
	return err != nil && (ctx.Err() != nil || errors.Is(err, errNotRepaired) || errors.Is(err, errNotRecorded) || errors.Is(err, tape.ErrDriveGone) || errors.Is(err, tape.ErrNoTape) || errors.Is(err, tape.ErrWrongTape) || errors.Is(err, tape.ErrBusy))
}

// writeFile puts the file on the tape, if it is not there already.
func writeFile(ctx context.Context, drive tape.Drive, of library.Tape, again bool, begins func() error, text []byte) error {
	if !again {
		// Mounting for writing would repair the volume, and this package does not begin with that on a
		// tape of which it does not know why it needs it.
		done := false
		err := with(ctx, drive, tape.ReadOnly, of, func(v tape.Volume) (err error) {
			if done, err = isThere(ctx, v, text); done || err != nil {
				return err
			}
			usage, err := v.Usage()
			if err == nil && usage.Free < min(margin, usage.Capacity/100) {
				err = tape.ErrNoSpace
			}
			return err
		})
		if done || err != nil {
			return err
		}
		if err := begins(); err != nil {
			return fmt.Errorf("%w: %w", errNotRecorded, err)
		}
	}
	err := with(ctx, drive, tape.ReadWrite, of, func(v tape.Volume) error {
		if done, err := isThere(ctx, v, text); done || err != nil {
			return err
		}
		if _, err := v.Stat(unfinished); err == nil { // from a time that was interrupted
			if err := v.Remove(unfinished); err != nil {
				return err
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		w, err := v.Create(ctx, unfinished, time.Time{})
		if err != nil {
			return err
		}
		defer w.Abort()
		if _, err := w.Write(text); err != nil {
			return err
		}
		if err := w.Close(); err != nil {
			return err
		}
		return errors.Join(v.Rename(unfinished, File), v.Sync())
	})
	if err == nil || interrupted(ctx, err) || errors.Is(err, tape.ErrNoEnd) {
		return err
	}
	// Nothing that was there is lost, but maybe the volume cannot be read as it is now. Another mount
	// takes it back to its last good state.
	if repair := with(ctx, drive, tape.ReadWrite, of, func(tape.Volume) error { return nil }); repair != nil && !errors.Is(repair, tape.ErrNoSpace) {
		return fmt.Errorf("%w: %w: %w", errNotRepaired, repair, err)
	}
	return err
}

// errNotRepaired means that the next one who has the tape has to repair it.
var errNotRepaired = errors.New("the old tape is not as it was before")

// errNotRecorded means that the catalog does not know that the tape is going to be written, so it is not.
var errNotRecorded = errors.New("the catalog cannot be written")

// with mounts the volume of the old tape.
func with(ctx context.Context, drive tape.Drive, mode tape.MountMode, of library.Tape, f func(tape.Volume) error) error {
	v, err := drive.Mount(ctx, mode)
	if err != nil {
		return err
	}
	if v.Info().UUID != of.UUID {
		return errors.Join(tape.ErrWrongTape, v.Unmount())
	}
	return errors.Join(f(v), v.Unmount())
}

func isThere(ctx context.Context, v tape.Volume, text []byte) (bool, error) {
	there, err := v.Stat(File)
	if errors.Is(err, fs.ErrNotExist) || err == nil && there.Size != int64(len(text)) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	r, err := v.Open(ctx, File, 0, tape.ToEnd)
	if err != nil {
		return false, err
	}
	defer r.Close()
	is, err := io.ReadAll(r)
	return string(is) == string(text), err
}

// Text is the content of the file. It has no date, so that a note that is right already is not written
// again. The time of the file is when it was written.
func Text(of library.Tape) string {
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	line("%s - %s", of.ID, strings.ToUpper(of.Role()))
	line("")
	line("This is an old tape of the program tapeshelf. Another one has taken its place:")
	line("%s, %s.", of.Mark.Main, of.Mark.MainName)
	line("")
	switch {
	case of.Condition == library.OK && of.Kept():
		line("This tape is still good, and it is still needed: tapeshelf does not know of every")
		line("file of it on the new one.")
	case of.Condition == library.OK:
		line("This tape is still good. It is an older copy: the new one has everything that is")
		line("on it, and maybe more.")
	case of.Condition == library.Retired:
		line("Nobody needs this tape any more, and its cartridge can be used again.")
	default:
		line("This tape does not count any more. Its files are still on it.")
	}
	line("Nothing else on it was changed, and README.txt says how to read it.")
	return b.String()
}
