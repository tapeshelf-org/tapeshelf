// Package selftest is the job kind drive_test: it writes test data to a blank
// tape, reads it back, and erases the tape again. It proves a drive before the
// first real data goes onto a tape, and measures how fast it is.
//
// # What it may erase
//
// The job destroys data in one place only, the step finalize, and only the volume
// that it has made itself. Format refuses every tape that is not blank. Before
// that, the job stores the cartridge and a volume name that it has drawn at
// random. It erases a tape if all of this is true, checked while nobody else can
// use the drive:
//
//   - it is the same cartridge, by the serial number in its chip
//   - it has the volume with that name and with the UUID that Format gave it
//   - the volume has no other file than the test data
//
// So a tape that a person has used for something else during a pause, a wait or a
// restart stays as it is. Where the job cannot tell, it leaves the tape alone and
// says so. The price is that some interruptions leave a tape that is not blank,
// and that only a person can decide to erase it.
//
// # Interruptions
//
// Every step looks at the tape first and can be repeated from its beginning, so
// Resume has nothing to do:
//
//	format    the tape has the volume of this job: the step is over. Otherwise it
//	          needs a blank tape, which may be another one than before.
//	write     the file is replaced, so that the rate belongs to one transfer.
//	verify    the file is read again.
//	finalize  the tape is blank: the step is over. Otherwise the rules above apply.
package selftest

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// Name is the name of the kind in the API.
const Name = "drive_test"

const (
	// maxSize is the size of the test data on every real tape.
	maxSize = 2_000_000_000
	// share makes it smaller on a simulated tape of some megabytes: a part of the
	// capacity. The smallest real tape has room for 1.4 TB.
	share = 500

	fileName = "tapeshelf-drive-test.bin"
	// volumePrefix comes before 16 random digits.
	volumePrefix = "tapeshelf drive test "
)

// Texts for the user. The second one belongs to everything that can leave a tape
// behind.
const (
	toBlank   = "To use it again, insert it when a job asks for a blank tape, and type ERASE."
	leftovers = "The tape holds test data now, so it is not blank. " + toBlank
)

// Drives is what the kind needs from *drives.Registry.
type Drives interface {
	Get(serial string) (drives.Drive, error)
}

// Kind implements job.Kind.
type Kind struct{ drives Drives }

var _ job.Kind = (*Kind)(nil)

// New returns the kind. Register it as Name.
func New(d Drives) *Kind { return &Kind{d} }

type params struct {
	Drive string `json:"drive"` // serial number
}

// Spec describes a test of the drive with a serial number.
func Spec(serial string) job.Spec {
	content, err := json.Marshal(params{serial})
	if err != nil {
		panic(err) // a string is always valid
	}
	return job.Spec{Kind: Name, Params: content}
}

// Describe implements job.Kind. It refuses a drive that would never get the job,
// or not before somebody does something about the drive.
func (k *Kind) Describe(_ context.Context, raw json.RawMessage) (job.Description, error) {
	var p params
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&p); err != nil {
		return job.Description{}, fault.New(fault.BadRequest, "A drive test has only the parameter drive, the serial number of the drive.")
	}
	if p.Drive == "" {
		return job.Description{}, fault.Invalid("drive", "must be the serial number of a drive.")
	}
	d, err := k.drives.Get(p.Drive)
	switch {
	case err != nil:
		return job.Description{}, err
	case d.State == drives.StateGone:
		return job.Description{}, tape.ErrDriveGone
	case d.Role == "":
		return job.Description{}, fault.New(fault.Conflict, "The drive %s is new. Accept it first, then test it.", d.Serial)
	case d.Role == drives.RoleReadOnly:
		return job.Description{}, fault.New(fault.Conflict, "The drive %s is only for reading, and the test writes to a tape. Change its role first.", d.Serial)
	}
	return job.Description{
		Title:  strings.TrimSpace("Test of the drive " + d.Vendor + " " + d.Model),
		Access: job.WriteNewTape,
		Drive:  d.Serial,
		Steps:  []string{job.StepFormat, job.StepWrite, job.StepVerify, job.StepFinalize},
		Refuse: func(unfinished []job.Job) error { return refuse(d.Serial, unfinished) },
	}, nil
}

// refuse returns an error if a job holds the drive, also one that waits or is
// paused, or if there is a test of this drive already. Jobs in the queue do not
// matter: the test takes its place behind them.
func refuse(serial string, unfinished []job.Job) error {
	for _, j := range unfinished {
		var f *fault.Error
		switch {
		case j.HoldsDrive && j.Drive == serial:
			f = fault.New(fault.DriveBusy, "Job %d is using the drive. Wait until it is done, or cancel it.", j.ID)
		case j.Kind == Name && j.OnlyDrive == serial:
			f = fault.New(fault.DriveBusy, "Job %d tests this drive and is not done yet. Wait until it is, or cancel it.", j.ID)
		default:
			continue
		}
		f.Details = map[string]any{"job": j.ID}
		return f
	}
	return nil
}

// checkpoint belongs to one tape. It is stored before that tape is changed.
type checkpoint struct {
	// Cartridge is the serial number of the tape, never empty.
	Cartridge string
	// Seed makes the test data and the name of the volume.
	Seed [32]byte
	// UUID is the volume. It is empty until the format has ended.
	UUID string
	// Size and SHA256 are those of the test data, once they are on the tape.
	Size   int64
	SHA256 []byte
}

func (c *checkpoint) volumeName() string { return volumePrefix + hex.EncodeToString(c.Seed[:8]) }

// has reports whether the tape has the volume that this job has made.
func (c *checkpoint) has(t *tape.Tape) bool {
	return c.Cartridge != "" && t.Cartridge == c.Cartridge && t.Content == tape.ContentVolume &&
		t.Volume.Name == c.volumeName() && (c.UUID == "" || t.Volume.UUID == c.UUID)
}

// unfit says why the job must not format a tape, or returns "" for a blank tape
// that the drive can write. What the drive does not know for certain counts
// against the tape.
func unfit(t *tape.Tape, drive tape.DriveInfo) string {
	switch {
	case t.Cartridge == "":
		return "The chip in the cartridge cannot be read, so tapeshelf cannot tell this tape from others."
	case t.Generation == 0:
		return "The drive cannot say which generation of tape this is."
	case !drive.Generation.Writes(t.Generation):
		return fmt.Sprintf("This drive cannot write %s tapes.", words(t.Generation))
	case t.Content == tape.ContentUnknown:
		return "The drive cannot read this tape, so it may hold data."
	case t.Content != tape.ContentBlank:
		return fmt.Sprintf("The tape “%s” is not blank.", nameOf(t))
	case t.WriteProtected:
		return "The tape is write-protected. Slide the red tab on the cartridge back and insert it again."
	}
	return ""
}

// nameOf returns what the user may recognise a tape by.
func nameOf(t *tape.Tape) string { return cmp.Or(t.Volume.Name, t.Label, t.Cartridge) }

// words returns a generation as it is printed on a cartridge.
func words(g tape.Generation) string { return fmt.Sprintf("LTO-%d", int(g)) }

// Look implements job.Kind.
func (k *Kind) Look(_ context.Context, r job.Record, drive tape.DriveInfo, status tape.Status) (job.Sight, error) {
	if status.Tape == nil {
		return job.NotYet, nil
	}
	var c checkpoint
	if err := r.Load(&c); err != nil {
		return job.NotYet, err
	}
	fits := unfit(status.Tape, drive) == ""
	if r.Wait.Reason == job.ReasonTape {
		fits = status.Tape.Cartridge == c.Cartridge && !status.Tape.WriteProtected
	}
	if fits {
		return job.Right, nil
	}
	return job.Wrong, nil // Step ejects it and says why
}

// Resume implements job.Kind. Step finds out by itself what has happened.
func (k *Kind) Resume(context.Context, *job.Run) (job.Outcome, error) { return job.Continue(), nil }

// Cleanup implements job.Kind. There is nothing outside the tape.
func (k *Kind) Cleanup(context.Context, job.Record) error { return nil }

// Step implements job.Kind. It never asks for a pause: a step is over in a few
// minutes, and the engine pauses between two steps.
func (k *Kind) Step(ctx context.Context, run *job.Run) (job.Outcome, error) {
	t := &test{run: run, drive: run.Drive()}
	if err := run.Load(&t.c); err != nil {
		return job.Outcome{}, err
	}
	step := t.finalize
	switch run.Step() {
	case job.StepFormat:
		step = t.format
	case job.StepWrite:
		step = t.write
	case job.StepVerify:
		step = t.verify
	}
	out, err := step(ctx)
	if err == nil && run.Step() != job.StepFinalize {
		// If the user has cancelled the job at the last moment, the step must say
		// that the tape is not blank. After the last step, the job is done.
		err = ctx.Err()
	}
	return t.explain(ctx, out, err)
}

// test is one call of Step.
type test struct {
	run   *job.Run
	drive tape.Drive
	c     checkpoint
	// changed means that this call may have changed the tape.
	changed bool
}

// explain turns an error into what the user needs to know.
func (t *test) explain(ctx context.Context, out job.Outcome, err error) (job.Outcome, error) {
	formatting := t.run.Step() == job.StepFormat
	_, told := errors.AsType[*fault.Error](err)
	switch {
	case err == nil:
		return out, nil
	case ctx.Err() != nil:
		// The job was cancelled, or the server stops. Then the next call replaces the
		// text.
		if !formatting {
			t.run.Detail(leftovers)
		} else if t.changed {
			t.run.Detail("Formatting was interrupted, so the tape may not be blank any more. " + toBlank)
		}
	case told:
	case errors.Is(err, tape.ErrDriveGone):
		// The job waits for the drive, and the user can cancel it then.
		text := "The drive was gone. The test goes on when it is back."
		if !formatting || t.changed {
			text += " If you cancel it instead, the tape is not blank."
		}
		t.run.Detail(text)
	case errors.Is(err, tape.ErrNoTape), errors.Is(err, tape.ErrWrongTape):
		// The tape left the drive during the step.
		if formatting {
			return t.waitForBlank("The tape left the drive.", nil), nil
		}
		return t.waitForOwn("The tape left the drive."), nil
	case errors.Is(err, tape.ErrMedia), errors.Is(err, tape.ErrNoSpace):
		err = failure(err, "The drive reported an error on the tape. Test the drive with another tape. If that fails too, clean the drive or have it repaired. "+leftovers)
	}
	return out, err
}

// failure ends the job with a message.
func failure(cause error, message string) error {
	f := fault.New(fault.Conflict, "%s", message)
	f.Cause = cause
	return f
}

// loaded returns the tape in the drive, or nil. It waits for a tape that the drive
// is loading, as after a power cut. It does not pull in a tape that was ejected.
func (t *test) loaded(ctx context.Context) (*tape.Tape, error) {
	status, err := t.drive.Status(ctx)
	if err == nil && (status.State == tape.StateMoving || status.State == tape.StateCleaning) {
		if err := t.drive.Load(ctx); err != nil && !errors.Is(err, tape.ErrNoTape) {
			return nil, err
		}
		status, err = t.drive.Status(ctx)
	}
	return status.Tape, err
}

// waitForBlank asks for a blank tape. why says what was wrong with the one in the
// drive, if there was one.
func (t *test) waitForBlank(why string, wrong *tape.Tape) job.Outcome {
	generation := t.drive.Info().Generation
	wait := job.Wait{Reason: job.ReasonBlankTape, Generation: generation}
	if wrong != nil {
		wait.WrongTape = nameOf(wrong)
		why += " It was ejected, and nothing was written to it."
	}
	t.run.Detail(strings.TrimSpace(fmt.Sprintf("%s Insert a blank %s tape.", why, words(generation))))
	return job.WaitFor(wait)
}

// waitForOwn asks for the tape that the job has formatted.
func (t *test) waitForOwn(why string) job.Outcome {
	t.run.Detail(strings.TrimSpace(fmt.Sprintf("%s Insert the tape of this test again; its cartridge has the number %s. "+
		"If you cancel the test instead, that tape is not blank.", why, t.c.Cartridge)))
	return job.WaitFor(job.Wait{Reason: job.ReasonTape})
}

// blank returns the tape in the drive if the job may format it. Otherwise it
// ejects the tape, and the outcome says what the job waits for.
func (t *test) blank(ctx context.Context) (*tape.Tape, job.Outcome, error) {
	in, err := t.loaded(ctx)
	if err != nil {
		return nil, job.Outcome{}, err
	}
	if in == nil {
		return nil, t.waitForBlank("", nil), nil
	}
	if why := unfit(in, t.drive.Info()); why != "" {
		return nil, t.waitForBlank(why, in), t.drive.Eject()
	}
	return in, job.Outcome{}, nil
}

func (t *test) format(ctx context.Context) (job.Outcome, error) {
	in, err := t.loaded(ctx)
	if err != nil {
		return job.Outcome{}, err
	}
	if in != nil && t.c.has(in) {
		// The last call has formatted it and could not store that.
		return t.formatted(in)
	}
	if in != nil && in.Cartridge == t.c.Cartridge && in.Content == tape.ContentOther {
		// It looks like the last call, but another program may have used the tape
		// since. Nobody can tell, so it is like every tape that is not blank.
		if err := t.run.Log("Formatting the tape with the cartridge number %s was interrupted, so it is not blank any more. %s", in.Cartridge, toBlank); err != nil {
			return job.Outcome{}, err
		}
	}
	in, out, err := t.blank(ctx)
	if in == nil {
		return out, err
	}

	t.run.Detail("Formatting the tape.")
	t.c = checkpoint{Cartridge: in.Cartridge}
	rand.Read(t.c.Seed[:]) // never fails
	if err := t.run.Save(t.c, nil); err != nil {
		return job.Outcome{}, err
	}
	if err := t.run.Log("Formatting the blank tape with the cartridge number %s. It is blank again at the end of the test. If the test fails or is cancelled, the test data stays on it. %s", in.Cartridge, toBlank); err != nil {
		return job.Outcome{}, err
	}
	// Storing that took a moment, and somebody could have pressed the button of the
	// drive. So this is the check that counts. Format makes one more.
	again, out, err := t.blank(ctx)
	if again == nil {
		return out, err
	}
	if again.Cartridge != in.Cartridge {
		return t.waitForBlank("The tape was changed at this moment.", nil), nil
	}
	t.changed = true
	err = t.drive.Format(ctx, tape.FormatOptions{Name: t.c.volumeName(), Barcode: fmt.Sprintf("TEST00L%d", int(in.Generation))})
	if errors.Is(err, tape.ErrNotBlank) {
		return t.waitForBlank("The drive has found data on the tape.", in), t.drive.Eject()
	}
	if err != nil {
		return job.Outcome{}, err
	}
	in, err = t.loaded(ctx)
	if err != nil {
		return job.Outcome{}, err
	}
	if in == nil {
		return job.Outcome{}, tape.ErrNoTape
	}
	if !t.c.has(in) {
		return job.Outcome{}, failure(nil, "The tape was formatted, but the drive does not show the new volume. "+leftovers)
	}
	return t.formatted(in)
}

func (t *test) formatted(in *tape.Tape) (job.Outcome, error) {
	t.c.UUID = in.Volume.UUID
	if err := t.run.Save(t.c, nil); err != nil {
		return job.Outcome{}, err
	}
	t.run.Detail("")
	return job.End(), nil
}

// own returns the tape that the job has formatted, whatever is on it now. If it is
// not in the drive, the result is nil and the outcome waits for it. Another tape
// is ejected.
func (t *test) own(ctx context.Context) (*tape.Tape, job.Outcome, error) {
	in, err := t.loaded(ctx)
	switch {
	case err != nil:
		return nil, job.Outcome{}, err
	case in == nil:
		return nil, t.waitForOwn(""), nil
	case in.Cartridge != t.c.Cartridge:
		return nil, t.waitForOwn("Another tape was in the drive. It was ejected, and nothing was written to it."), t.drive.Eject()
	case in.WriteProtected:
		return nil, t.waitForOwn("The tape is write-protected now. Slide the red tab on the cartridge back."), t.drive.Eject()
	}
	return in, job.Outcome{}, nil
}

// mount opens the volume of the job. If the result is nil without an error, the
// outcome says what the job waits for.
func (t *test) mount(ctx context.Context, mode tape.MountMode) (tape.Volume, job.Outcome, error) {
	in, out, err := t.own(ctx)
	if in == nil {
		return nil, out, err
	}
	if !t.c.has(in) {
		return nil, job.Outcome{}, t.foreign("the tape is not the one that tapeshelf has formatted for the test any more")
	}
	v, err := t.drive.Mount(ctx, mode)
	if errors.Is(err, tape.ErrNeedsRepair) {
		// After a power cut. Only a mount for writing repairs the volume, and it is
		// ours.
		if v, err = t.drive.Mount(ctx, tape.ReadWrite); err == nil {
			if err = v.Unmount(); err == nil {
				v, err = t.drive.Mount(ctx, mode)
			}
		}
	}
	if err != nil {
		return nil, job.Outcome{}, err
	}
	files, err := v.List(ctx)
	for _, f := range files {
		if f.Path != fileName {
			err = t.foreign("the tape has files that do not belong to the test")
		}
	}
	if err != nil {
		return nil, job.Outcome{}, errors.Join(err, v.Unmount())
	}
	return v, job.Outcome{}, nil
}

// foreign ends the job because somebody else has used the tape.
func (t *test) foreign(what string) error {
	begin := "The test cannot go on: "
	if t.run.Step() == job.StepFinalize {
		begin = "The drive has passed the test, but tapeshelf does not erase the tape: "
	}
	return failure(nil, begin+what+". Another program must have used it in the meantime, so tapeshelf has left it as it is. "+
		"If nothing on it matters, insert it when a job asks for a blank tape, and type ERASE.")
}

func (t *test) write(ctx context.Context) (out job.Outcome, err error) {
	v, out, err := t.mount(ctx, tape.ReadWrite)
	if v == nil {
		return out, err
	}
	defer func() { err = errors.Join(err, v.Unmount()) }()
	if err := v.Remove(fileName); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return job.Outcome{}, err
	}
	usage, err := v.Usage()
	if err != nil {
		return job.Outcome{}, err
	}
	size := max(1, min(maxSize, usage.Capacity/share))
	t.run.Detail("Writing test data that cannot be compressed.")
	sum, took, err := t.transfer(ctx, v, size)
	if err != nil {
		return job.Outcome{}, err
	}
	start := time.Now()
	if err := errors.Join(v.Sync(), ctx.Err()); err != nil {
		return job.Outcome{}, err
	}
	t.run.Measured(rate(size, took))
	if err := t.run.Log("The test data is on the tape. After the last byte, the drive needed %d more seconds for its buffer and the index.", int(time.Since(start).Seconds())); err != nil {
		return job.Outcome{}, err
	}
	t.c.Size, t.c.SHA256 = size, sum
	if err := t.run.Save(t.c, nil); err != nil {
		return job.Outcome{}, err
	}
	t.run.Detail("")
	return job.End(), nil
}

// transfer writes the test data and returns its checksum, and the time from the
// first byte until the file was closed.
func (t *test) transfer(ctx context.Context, v tape.Volume, size int64) ([]byte, time.Duration, error) {
	total := job.Amount{Bytes: size, Files: 1}
	t.run.Progress(job.Amount{}, total)
	w, err := v.Create(ctx, fileName, time.Time{})
	if err != nil {
		return nil, 0, err
	}
	defer w.Abort()
	source := generate(t.c.Seed, size, chunkFor(size))
	defer source.stop()
	var done int64
	start := time.Now()
	for chunk := range source.full {
		n, err := w.Write(chunk)
		if err != nil {
			return nil, 0, err
		}
		done += int64(n)
		t.run.Progress(job.Amount{Bytes: done}, total)
		source.giveBack(chunk)
	}
	if err := w.Close(); err != nil {
		return nil, 0, err
	}
	took := time.Since(start)
	t.run.Progress(total, total)
	return source.sum(), took, nil
}

// verify reads the data from the tape. write has unmounted the volume, so nothing
// comes from a cache.
func (t *test) verify(ctx context.Context) (out job.Outcome, err error) {
	v, out, err := t.mount(ctx, tape.ReadOnly)
	if v == nil {
		return out, err
	}
	defer func() { err = errors.Join(err, v.Unmount()) }()
	t.run.Detail("Reading the test data back.")
	sum, took, err := t.readBack(ctx, v)
	if errors.Is(err, fs.ErrNotExist) || err == nil && !bytes.Equal(sum, t.c.SHA256) {
		return job.Outcome{}, failure(err, "The drive test failed: what was read back from the tape is not what was written. "+
			"Test the drive with another tape. If that fails too, do not trust this drive with your data. "+leftovers)
	}
	if err != nil {
		return job.Outcome{}, err
	}
	t.run.Measured(rate(t.c.Size, took))
	if err := t.run.Log("The data was read back from the tape and is the same."); err != nil {
		return job.Outcome{}, err
	}
	t.run.Detail("")
	return job.End(), nil
}

// readBack returns the checksum of the file on the tape, and the time from the
// first to the last byte.
func (t *test) readBack(ctx context.Context, v tape.Volume) ([]byte, time.Duration, error) {
	total := job.Amount{Bytes: t.c.Size, Files: 1}
	t.run.Progress(job.Amount{}, total)
	r, err := v.Open(ctx, fileName, 0, tape.ToEnd)
	if err != nil {
		return nil, 0, err
	}
	defer r.Close()
	sink := consume(chunkFor(t.c.Size))
	defer sink.stop()
	var done int64
	start := time.Now()
	for {
		chunk := <-sink.empty
		n, err := io.ReadFull(r, chunk)
		sink.full <- chunk[:n]
		done += int64(n)
		t.run.Progress(job.Amount{Bytes: done}, total)
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			break
		}
		if err != nil {
			return nil, 0, err
		}
	}
	took := time.Since(start)
	t.run.Progress(total, total)
	return sink.sum(), took, nil
}

// finalize erases the tape. See the package comment for the rules.
func (t *test) finalize(ctx context.Context) (job.Outcome, error) {
	in, out, err := t.own(ctx)
	if in == nil {
		return out, err
	}
	if in.Content == tape.ContentBlank {
		return t.passed() // the last call has erased it and could not store that
	}
	if in.Content != tape.ContentVolume {
		return job.Outcome{}, failure(nil, "The drive has passed the test, but the tape is not blank: erasing it was interrupted, or another program has used it. "+
			"tapeshelf cannot tell which, so it leaves the tape as it is. "+toBlank)
	}
	t.run.Detail("Erasing the tape.")
	// Somebody could have added files to our volume while the job was paused.
	v, out, err := t.mount(ctx, tape.ReadOnly)
	if v == nil {
		return out, err
	}
	if err := v.Unmount(); err != nil {
		return job.Outcome{}, err
	}
	if in, out, err = t.own(ctx); in == nil {
		return out, err
	}
	if !t.c.has(in) {
		return job.Outcome{}, t.foreign("it has changed at the last moment")
	}
	if err := t.drive.Erase(ctx, t.c.Cartridge); err != nil {
		return job.Outcome{}, err
	}
	if in, out, err = t.own(ctx); in == nil {
		return out, err
	}
	if in.Content != tape.ContentBlank {
		return job.Outcome{}, failure(nil, "The drive has passed the test, but the tape is not blank after it was erased. Do not use this tape.")
	}
	return t.passed()
}

func (t *test) passed() (job.Outcome, error) {
	if err := t.run.Log("The drive has passed the test, and the tape is blank again."); err != nil {
		return job.Outcome{}, err
	}
	t.run.Detail("")
	return job.End(), nil
}

// rate returns 0 for a simulated drive that needs no time.
func rate(size int64, took time.Duration) int64 {
	if took <= 0 {
		return 0
	}
	return int64(float64(size) / took.Seconds())
}
