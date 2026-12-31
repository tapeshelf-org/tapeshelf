package drives

import (
	"context"
	"errors"
	"io"
	"slices"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// History is what the catalog knows about the work of a drive.
type History struct {
	// TapesWritten are the tapes of the library that this drive has written files to.
	TapesWritten int
	// Reads is nil if no job had a tape mounted in the drive since the registry counts.
	Reads *Reads
}

// Reads is how well a drive has read in the last days.
type Reads struct {
	// Since is when the first job was counted, also if that is longer ago.
	Since time.Time
	// Uses is how often a job had a tape in the drive. The other numbers mean nothing
	// without one.
	Uses int
	// Corrected are the read errors that the drive has corrected by itself, or nil if it
	// does not count them.
	Corrected *int64
	// Failed is how often a file could not be read, or came back wrong.
	Failed int64
}

// ReadsWithin is the time that Reads looks back.
const ReadsWithin = 90 * 24 * time.Hour

// History returns what is known about a drive, without asking it.
func (r *Registry) History(ctx context.Context, serial string) (History, error) {
	q := r.store.Read()
	written, err := q.CountTapesWritten(ctx, serial)
	if err != nil {
		return History{}, err
	}
	h := History{TapesWritten: int(written)}
	row, err := q.GetDriveReads(ctx, gen.GetDriveReadsParams{Serial: serial, After: time.Now().Add(-ReadsWithin).Unix()})
	if err != nil || row.Since == 0 {
		return h, err
	}
	h.Reads = &Reads{Since: time.Unix(row.Since, 0), Uses: int(row.Uses), Failed: row.Failed}
	if row.Counted > 0 {
		h.Reads.Corrected = &row.Corrected
	}
	return h, nil
}

// TriedAgain says what is known about a tape that could not be read in a drive.
type TriedAgain struct {
	// Cleaned is when that drive was cleaned between two checks of the tape that both had errors,
	// or nil.
	Cleaned *time.Time
	// OthersRead means that the drive has read other tapes without an error after that.
	OthersRead bool
}

// TriedAgain looks whether the errors on a tape can come from a dirty drive. It knows only the
// last cleaning of each drive.
func (r *Registry) TriedAgain(ctx context.Context, tape string) (t TriedAgain, err error) {
	q, quoted := r.store.Read(), strconv.Quote(tape)
	checks, err := q.ListReadsOfChecks(ctx, quoted)
	if err != nil || len(checks) == 0 {
		return t, err
	}
	last := checks[0]
	if last.Failed == 0 || last.CleanedAt == nil || *last.CleanedAt > last.At {
		return t, nil
	}
	if !slices.ContainsFunc(checks, func(c gen.ListReadsOfChecksRow) bool {
		return c.Drive == last.Drive && c.Failed > 0 && c.At < *last.CleanedAt
	}) {
		return t, nil
	}
	t.Cleaned = new(time.Unix(*last.CleanedAt, 0))
	well, err := q.HasReadOthersWell(ctx, gen.HasReadOthersWellParams{Drive: last.Drive, After: *last.CleanedAt, Tape: quoted})
	t.OthersRead = well != 0
	return t, err
}

// ReadWrong tells the registry that a file came back from the drive with another content
// than it was written with. Only the reader can know that. Errors are noticed without it.
// d is the drive from Registry.Use; with any other one, nothing happens.
func ReadWrong(d tape.Drive) {
	if l, ok := d.(interface{ ReadWrong() }); ok {
		l.ReadWrong()
	}
}

// ReadWrong counts a file that the reader did not get as it was written.
func (l *lease) ReadWrong() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.failed++
}

// answerLimit is how long noteReads waits for the drive. It has no tape to identify, so a
// healthy one answers at once.
const answerLimit = 5 * time.Second

// noteReads stores how well the drive has read during this lease, in which a tape was
// mounted. The registry asks the drive once more, because it does not tell that while a
// volume is mounted.
func (l *lease) noteReads() {
	if l.user.job == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), answerLimit)
	defer cancel()
	status, err := l.Status(ctx)

	l.mu.Lock()
	row := gen.AddDriveReadsParams{Drive: l.drive.serial, Job: l.user.job, At: time.Now().Unix(), Failed: l.failed}
	if now := status.CorrectedReads; err == nil && now != nil {
		row.Corrected = new(*now)
		if l.corrected != nil {
			*row.Corrected -= *l.corrected
		}
	}
	l.mu.Unlock()
	l.store("how well a tape drive has read", func(q *gen.Queries) error { return q.AddDriveReads(context.Background(), row) })
}

// store writes to the history. A failure is only logged, because no job needs it.
func (l *lease) store(what string, f func(*gen.Queries) error) {
	if err := l.registry.store.WriteTx(context.Background(), f); err != nil {
		l.registry.log.Error("cannot store "+what, "serial", l.drive.serial, "err", err)
	}
}

// watched is a volume that tells the lease what matters for the history.
type watched struct {
	tape.Volume
	lease *lease
	// changed means that a file was completed since the last sync.
	changed atomic.Bool
	// listening ends the questions of lease.listen.
	listening func()
}

// Unwrap lets tape.As find the spool of a drive.
func (w *watched) Unwrap() tape.Volume { return w.Volume }

func (w *watched) Open(ctx context.Context, path string, offset, length int64) (io.ReadCloser, error) {
	r, err := w.Volume.Open(ctx, path, offset, length)
	if err != nil {
		w.noteError(err)
		return nil, err
	}
	return &watchedReader{ReadCloser: r, volume: w}, nil
}

// watchedDigester is watched for a volume that is a tape.Digester.
type watchedDigester struct {
	*watched
	digester tape.Digester
}

func (w watchedDigester) Digest(ctx context.Context, ranges []tape.Range, read func(int64), done func(tape.Range, tape.Digest) error) error {
	ended := false // by done, so the error says nothing about the drive
	err := w.digester.Digest(ctx, ranges, read, func(r tape.Range, d tape.Digest) error {
		w.noteError(d.Err)
		err := done(r, d)
		ended = err != nil
		return err
	})
	if !ended {
		w.noteError(err)
	}
	return err
}

// noteError reports whether err is a failure of the tape or the drive. ErrDriveGone and
// ErrNoTape say nothing about how well the drive reads.
func (w *watched) noteError(err error) bool {
	if !errors.Is(err, tape.ErrMedia) {
		return false
	}
	w.lease.ReadWrong()
	return true
}

type watchedReader struct {
	io.ReadCloser
	volume *watched
	noted  bool // one file counts once
}

func (r *watchedReader) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	if err != nil && !r.noted {
		r.noted = r.volume.noteError(err)
	}
	return n, err
}

func (w *watched) Create(ctx context.Context, path string, modTime time.Time) (tape.FileWriter, error) {
	f, err := w.Volume.Create(ctx, path, modTime)
	if err != nil {
		return nil, err
	}
	return &watchedWriter{f, w}, nil
}

type watchedWriter struct {
	tape.FileWriter
	volume *watched
}

func (f *watchedWriter) Close() error {
	err := f.FileWriter.Close()
	if err == nil {
		f.volume.changed.Store(true)
	}
	return err
}

func (w *watched) Sync() error { return w.synced(w.Volume.Sync()) }

func (w *watched) Unmount() error {
	w.listening()
	err := w.Volume.Unmount()
	if !errors.Is(err, tape.ErrBusy) {
		w.lease.tapeInUse(false)
	}
	return w.synced(err)
}

// synced notes that the drive has written to this volume, once its files are on the tape.
func (w *watched) synced(err error) error {
	if err == nil && w.changed.Swap(false) {
		w.lease.store("what a tape drive has written", func(q *gen.Queries) error {
			return q.AddDriveWrite(context.Background(), gen.AddDriveWriteParams{Drive: w.lease.drive.serial, VolumeUuid: w.Info().UUID})
		})
	}
	return err
}
