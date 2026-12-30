package relay

import (
	"context"
	"errors"
	"io/fs"
	"sync/atomic"

	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/library/worktape"
	"github.com/tapeshelf-org/tapeshelf/internal/pipeline"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// This file is about a drive with a spool: see worktape.Spool. The job is ahead of the tape then, so
// it does not wait for a sync. It sets a mark, goes on, and records the files in front of the mark
// once that is safe. Nobody has to store what the files are, because the folder or the old tape says
// so after an interruption.

// batch is what was written in front of a mark and is not recorded yet.
type batch struct {
	mark  tape.Mark
	files []*File
	last  func() (undo func()) // see record
}

// fills says what the spool has to know of the files that come. left is how much they are.
func fills(s config.Settings, left int64) *tape.SpoolOptions {
	return worktape.SpoolOptions(s.Writing, left)
}

// unrecorded says whether something was written that the catalog does not know.
func (t *writing) unrecorded() bool { return len(t.pending)+len(t.batches) > 0 }

// mark ends the interval. last is for the batch.
func (t *writing) mark(last func() (undo func())) error {
	if len(t.pending) == 0 {
		return nil
	}
	m, err := t.v.Spool.Mark()
	if err != nil {
		return err
	}
	t.batches = append(t.batches, batch{m, t.pending, last})
	t.pending, t.bytes = nil, 0
	return nil
}

// collect records what the tape has got in the meantime.
func (t *writing) collect() error {
	safe := t.v.Spool.Spool().Safe
	for len(t.batches) > 0 && t.batches[0].mark <= safe {
		if err := t.recordBatch(); err != nil {
			return err
		}
	}
	return nil
}

func (t *writing) recordBatch() error {
	if err := t.record(t.batches[0].files, t.batches[0].last); err != nil {
		return err
	}
	t.batches = t.batches[1:]
	return nil
}

// drain waits until everything in front of the last mark is on the tape and recorded. A pause ends
// that with pipeline.ErrStopped. each has to call collect, and is called each second.
func (t *writing) drain(ctx context.Context, each func() error) error {
	if err := t.v.Spool.Drain(ctx, each); err != nil {
		return err
	}
	return each()
}

// leave ends the writing for a pause, for a cancelled job or for a server that stops, and does not
// wait for the spool. What is on the tape is recorded, and the rest comes with the next call.
func (t *writing) leave(ctx context.Context) error {
	gone, err := t.v.Spool.Leave(ctx)
	if gone || err != nil {
		return err
	}
	if len(t.pending) > 0 {
		t.batches = append(t.batches, batch{files: t.pending, last: t.last})
		t.pending, t.bytes = nil, 0
	}
	for len(t.batches) > 0 {
		files, there := t.batches[0].files, 0
		for ; there < len(files); there++ {
			if _, err := t.v.Stat(files[there].Name); errors.Is(err, fs.ErrNotExist) {
				break
			} else if err != nil {
				return &pipeline.TapeError{Name: files[there].Name, Err: err}
			}
		}
		if there < len(files) {
			return t.record(files[:there], nil)
		}
		if err := t.recordBatch(); err != nil {
			return err
		}
	}
	return nil
}

// fill calls write, which writes files until something is in the way. moved is told how much the
// pipeline has done.
func (t *writing) fill(ctx context.Context, moved *atomic.Int64, write func(context.Context) error) error {
	if t.v.Spool == nil {
		defer worktape.Written(t.Run)
		return write(ctx)
	}
	return t.v.Spool.Fill(ctx, moved, write)
}
