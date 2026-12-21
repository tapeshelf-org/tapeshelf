package rebuilding

import (
	"fmt"
	"slices"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
)

// Both copies are away and neither is in the drive, so only their missing-file counts decide.
func TestMostMissingFilesFirst(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.write(3)
		var forget []int64
		for _, name := range []string{"a/1", "a/2", "a/3"} {
			for _, at := range r.known(name).Locations {
				if at.Tape == r.tapeOf("T101").Row {
					forget = append(forget, at.TapeFile)
				}
			}
		}
		if len(forget) != 3 {
			t.Fatalf("T101 has %v, want three entries to forget", forget)
		}
		r.must(r.catalog.Forget(t.Context(), forget))
		r.deletes(files...)
		r.mark("T001", library.Lost)
		id, err := r.queue(Request{Tape: "T001", WaitForCopy: true})
		r.must(err)
		j := r.until(id, func(j *job.Job) bool { return j.State == job.Waiting && j.Wait.Reason == job.ReasonTape })
		if j.Wait.Tape != "T201" {
			t.Fatalf("the job asks for %s first, want T201 with more missing files", j.Wait.Tape)
		}
		r.insert(r.tape("T201"))
		r.done(id)
		r.wantOn("T002")
		r.wantReplaced("T001", "T002")
	})
}

func TestDeadOldSource(t *testing.T) {
	t.Parallel()
	for _, unmountable := range []bool{true, false} {
		t.Run(fmt.Sprintf("unmountable=%v", unmountable), func(t *testing.T) {
			with(t, func(t *testing.T, r *rig) {
				old := r.tape("T001")
				if unmountable {
					r.must(old.FailMounts())
				} else {
					all, err := old.Files()
					r.must(err)
					for _, f := range all {
						r.must(old.MakeUnreadable(f.Path, 0))
					}
				}
				r.suspect("T001")
				id, err := r.queue(Request{Tape: "T001"})
				r.must(err)
				r.insert(old)
				r.done(id)
				r.wantOn("T002")
				r.wantReplaced("T001", "T002")
				r.wantSays(id, "Nothing is missing.")
			})
		})
	}
}

// A source with more files than the retry limit must be abandoned before it is read to the end.
func TestDeadCopyGivesWayToTheNextSource(t *testing.T) {
	var extra []string
	for i := range 12 {
		extra = append(extra, fmt.Sprintf("e/file-%02d", i))
	}
	withFiles(t, 0, extra, func(t *testing.T, r *rig) {
		r.write(3)
		r.deletes(slices.Concat(files, extra)...)
		r.mark("T001", library.Lost)
		bad := r.tape("T101")
		all, err := bad.Files()
		r.must(err)
		for _, f := range all {
			r.must(bad.MakeUnreadable(f.Path, 0))
		}
		id, err := r.queue(Request{Tape: "T001", WaitForCopy: true})
		r.must(err)
		r.waitsFor(id, "T101")
		r.drive.Begins(1)
		r.insert(bad)
		r.waitsFor(id, "T201")
		reads := 0
		for _, op := range r.drive.Operations() {
			if op == "read" {
				reads++
			}
		}
		// Ten failed files, plus attempts to read their pack as a whole.
		if reads > 12 {
			t.Errorf("the job tried %d reads from the dead copy, want it to give up early", reads)
		}
		r.wantSays(id, "10 files in a row on T101 could not be read, so the job does without the rest of that tape.")
		r.insert(r.tape("T201"))
		r.done(id)
		r.wantOn("T002")
		r.wantReplaced("T001", "T002")
		if !r.tapeOf("T101").Suspect {
			t.Error("the dead copy is not suspect")
		}
	})
}

// An unfinished replacement can contain written files, but the original still owns the volume.
func TestNeverCompletedTapeIsRefused(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.mark("T001", library.Lost)
		id, err := r.queue(Request{Tape: "T001"})
		r.must(err)
		r.waitsFor(id, "")
		held, release := r.drive.HoldAfter(14) // written, before the read-back finishes
		defer release()
		r.insert(r.blank())
		<-held
		made := r.tapeOf("T002")
		if made.WrittenAt == nil || made.Replaces != "T001" {
			t.Fatalf("the unfinished replacement is %+v", made)
		}
		r.wantRefused(Request{Tape: "T002"}, fault.Conflict, "T002 was never completed, so it has nothing that could be rebuilt. Rebuild T001.")
		release()
		r.until(id, func(j *job.Job) bool { return j.State == job.Done })
		r.wantOn("T002")
	})
}
