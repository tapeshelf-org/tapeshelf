package archiving

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// This file is about an error of the drive at the last unmount, when the catalog has the final state of the
// tape already.

// failsLastUnmount lets the first unmount fail after a job has stored that its tape is described. meanwhile is
// called before the job learns of it, and may be nil.
func (r *rig) failsLastUnmount(id *atomic.Int64, meanwhile func()) {
	failed := false
	r.drive.set(func() {
		r.drive.unmountError = func() error {
			if failed || !r.checkpoint(id.Load()).Described {
				return nil
			}
			failed = true
			if meanwhile != nil {
				meanwhile()
			}
			return fmt.Errorf("writing the last index: %w", tape.ErrMedia)
		}
	})
	r.t.Cleanup(func() {
		if !failed {
			r.t.Error("no unmount has failed")
		}
	})
}

// checkpoint returns what a job has stored last. It is empty for 0.
func (r *rig) checkpoint(id int64) (c checkpoint) {
	if id == 0 {
		return c
	}
	record, err := r.engine.Record(context.Background(), id)
	r.must(err)
	r.must(record.Load(&c))
	return c
}

// wantOneSnapshot compares what the catalog says about the only snapshot with the job that wrote it last.
func (r *rig) wantOneSnapshot(id int64, copies int, says string) {
	r.t.Helper()
	all := r.snapshots()
	if len(all) != 1 || len(all[0].Tapes) != copies || all[0].Files != 4 {
		r.t.Fatalf("the catalog has the snapshots %+v", all)
	}
	log := r.lines(id)
	if !strings.Contains(log, says) || strings.Contains(log, "no snapshot") || strings.Contains(log, "is not on") {
		r.t.Errorf("the catalog has the snapshot, and the log is\n%s", log)
	}
	if c := r.checkpoint(id); len(c.Before) != 1 || !c.Snapshot.Done || c.Taken == nil {
		r.t.Errorf("the job has the tapes %+v, and the snapshot %+v", c.Before, c.Taken)
	}
	r.must(r.store.ReadTx(context.Background(), func(q *gen.Queries) error {
		tx := catalog.In(context.Background(), q)
		known, err := tx.Collections()
		if err != nil {
			return err
		}
		if folder, err := tx.FolderAsOf(known[0].ID, "docs/one", catalog.Past{Snapshot: all[0].ID}); err != nil || folder.Files != 4 {
			r.t.Errorf("the folder has %+v in the snapshot, %v", folder, err)
		}
		return nil
	}))
	r.described("docs")
}

// The snapshot was read back and described, so it stays, and the tape is due for a check. The job has nothing
// left to ask: it needs no other tape.
func TestSnapshotStaysAfterTheLastUnmountFails(t *testing.T) {
	t.Parallel()
	for _, copy := range []int{1, 2} {
		t.Run(fmt.Sprint("copy ", copy), func(t *testing.T) {
			t.Parallel()
			with(t, 1000, func(t *testing.T, r *rig) {
				r.item("docs/one")
				r.docs(collection.SnapshotChanges{})
				bad, says := "T001", "Took a snapshot with 4 files on T001"
				first, tp := r.blank(), r.blank()
				r.insert(first)
				queue := r.queueSnapshot
				if copy == 2 {
					r.keeps(2)
					r.takes()
					r.insert(tp)
					bad, says = "T101", "T101 has the snapshot of "
					queue = func() int64 { return r.queueCopy(2) }
				}
				var running atomic.Int64
				r.failsLastUnmount(&running, nil)
				id := queue()
				running.Store(id)
				j := r.follow(id, func(j *job.Job) bool { return j.State.Finished() || j.State == job.Stopped })
				if j.State != job.Done || j.TapeCount != 1 || fmt.Sprint(j.Tapes) != "["+bad+"]" {
					t.Errorf("the job has %d tapes, %v: %s", j.TapeCount, j.Tapes, summary(j))
				}
				if d := current(j).Detail; !strings.Contains(d, "The snapshot is on it") || !strings.Contains(d, "marked as suspect") {
					t.Errorf("the job says %q", d)
				}
				r.wantOneSnapshot(id, copy, says)
				r.wantSuspect(bad)
				if copy == 2 {
					if due := r.due(); len(due) > 0 {
						t.Errorf("%+v is missing", due)
					}
				}
			})
		})
	}
}

// The user cancels the job, or the server ends, after the unmount has failed and before the job has stored that.
func TestLastUnmountFailsAndTheJobEnds(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"cancel", "restart"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			with(t, 1000, func(t *testing.T, r *rig) {
				r.item("docs/one")
				r.docs(collection.SnapshotChanges{})
				r.insert(r.blank())
				held, release := make(chan struct{}), make(chan struct{})
				var running atomic.Int64
				r.failsLastUnmount(&running, func() { close(held); <-release })
				id := r.queueSnapshot()
				running.Store(id)
				<-held
				if how == "cancel" {
					must(r.engine.Cancel(t.Context(), id))
					close(release)
					r.follow(id, func(j *job.Job) bool { return j.State.Finished() })
					r.wantSuspect("T001")
				} else {
					found := storetest.AfterCrash(t, r.store)
					close(release)
					r.stop()
					r.look(found)
					r.start(found)
					r.until(id, "done")
				}
				r.wait(0)
				if all := r.snapshots(); len(all) != 1 || all[0].Files != 4 {
					t.Errorf("the catalog has the snapshots %+v", all)
				}
				if log := r.lines(id); strings.Contains(log, "no snapshot") || !strings.Contains(log, "Took a snapshot") {
					t.Errorf("the log is\n%s", log)
				}
			})
		})
	}
}

// An archive has no such second state, but the job counts the tape once too, and goes on after the answer.
func TestArchiveAfterTheLastUnmountFails(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.item("g/one")
		g := r.collect("g")
		r.scan()
		r.insert(r.blank())
		var running atomic.Int64
		r.failsLastUnmount(&running, nil)
		id := r.queue(g)
		running.Store(id)
		if j := r.until(id, "done"); j.TapeCount != 1 {
			t.Errorf("the job has %d tapes", j.TapeCount)
		}
		if log := r.lines(id); strings.Contains(log, "did not take a new manifest") || !strings.Contains(log, "it needs a check") {
			t.Errorf("the log is\n%s", log)
		}
		r.wantSuspect("T001")
		r.nothingLeft(g)
		r.described(g)
	})
}

// The answer after a power cut is none to the question what to do with a tape that is suspect.
func TestSnapshotIsNotTakenAgain(t *testing.T) {
	t.Parallel()
	run := &job.Run{Record: job.Record{Wait: &job.Wait{Reason: job.ReasonDecision, Problem: 7}}}
	w := &work{run: run, c: checkpoint{Described: true, End: damaged}}
	if !w.dealt() {
		t.Error("the job does not go on after the answer")
	}
	if w.c.Snapshot.Done = true; w.dealt() {
		t.Error("the job takes the snapshot again, although it is on the tape")
	}
}

// If the catalog fails while the job notes that a blank tape cannot be formatted, the job says that, and
// nothing about a tape that cannot be read.
func TestTheCatalogFailsAfterTheFormat(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.item("g/one")
		g := r.collect("g")
		r.scan()
		refused, failed := false, false
		r.drive.set(func() { r.drive.formatError = tape.ErrMedia })
		r.beforeSave = func() error {
			r.drive.set(func() { refused = r.drive.formats > 0 && r.drive.formatError == nil })
			if refused && !failed {
				failed = true
				return errors.New("the disk is full")
			}
			return nil
		}
		r.insert(r.blank())
		id := r.queue(g)
		if j := r.until(id, "stopped"); j.Problem != nil || !strings.Contains(current(j).Detail, "could not store") {
			t.Errorf("the job has the problem %v and says %q", j.Problem, current(j).Detail)
		}
	})
}
