// Package noend records in the library that a tape has no end of data, as soon as a drive says so; see
// tape.EndMissing. library.Tx.NoEnd has what becomes of the tape then, and "A tape without an end of data" in
// docs/product.md the rules.
//
// It only reads the last answer of each drive, and never uses a drive itself. While a job has the drive, there
// is no such answer: the job finds out by itself, and the watcher looks again when it gives the drive back. So
// a tape that a job is just adding to the catalog is not judged by the files that are there so far.
//
// A drive that cannot say whether the end is there says nothing here. What a job knows about a power cut is its
// own matter.
package noend

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

const (
	// retryAfter is when it looks again after an error of the database.
	retryAfter = time.Minute
	// idle is how long it rests if nothing happens. Every change that matters is an event.
	idle = 24 * time.Hour
)

// Watcher looks at the tapes in the drives. Run does the work.
type Watcher struct {
	Log     *slog.Logger
	Bus     *events.Bus
	Library *library.Library
	Drives  Drives
}

// Drives is what it needs from *drives.Registry.
type Drives interface {
	List() []drives.Drive
	Status(serial string) (tape.Status, error)
}

// Run looks at once, so also at what has happened while tapeshelf did not run, and then whenever something has
// changed. It returns soon after ctx has ended.
func (w *Watcher) Run(ctx context.Context) {
	w.Bus.KeepLooking(ctx, make(chan struct{}, 1), matters, w.look)
}

func matters(e events.Event) bool {
	switch e.(type) {
	case events.DriveUpdated, events.TapeUpdated: // a tape can come into the library while it is in a drive
		return true
	}
	return false
}

// look records what the drives say, and returns when to look again.
func (w *Watcher) look(ctx context.Context) time.Duration {
	var failed error
	for _, d := range w.Drives.List() {
		status, err := w.Drives.Status(d.Serial)
		if err != nil || status.Tape == nil || status.Tape.End != tape.EndMissing {
			continue // without an answer, an event says when there is one
		}
		id, err := w.Library.FoundNoEnd(ctx, *status.Tape)
		if id != "" {
			w.Log.WarnContext(ctx, "a tape has no end of data, as after a power cut while it was written; nothing is written to it any more, and it does not count", "tape", id, "serial", d.Serial)
		}
		failed = errors.Join(failed, err)
	}
	if failed != nil && ctx.Err() == nil {
		w.Log.ErrorContext(ctx, "cannot record that a tape has no end of data", "err", failed)
		return retryAfter
	}
	return idle
}
