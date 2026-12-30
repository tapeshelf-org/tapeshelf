package recovery

import (
	"crypto/sha256"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/archiving"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/copying"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/rebuilding"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// wantDone checks a job that has made the copy of the catalog from which the recovery comes: it is done, at
// the time of that copy, and says what is certain and what is not. result is the beginning of what it has done.
func (r *rig) wantDone(id int64, tape, result string) {
	r.Helper()
	told := r.until(id, job.Done)
	r.says(told, "The data folder was lost, and the catalog comes from "+tape+".")
	r.says(told, "Its files were on tape by then and had been read back, so it counts as done.")
	r.says(told, "The copy cannot say whether the job read the description of "+tape+" back too, or did anything after that.")
	r.says(told, "To be certain, add a check of "+tape+" to the queue.")
	j, err := r.engine.Get(r.Context(), id)
	r.must(err)
	last := j.Steps[len(j.Steps)-1]
	if last.Name != job.StepFinalize || last.State != job.StepDone || last.Warning || !strings.HasPrefix(last.Detail, result) {
		r.Errorf("the last step of job %d is %+v, want %q", id, last, result)
	}
	t, err := r.library.Tape(r.Context(), tape)
	r.must(err)
	if t.WrittenAt == nil || j.FinishedAt.Sub(*t.WrittenAt).Abs() > time.Minute {
		r.Errorf("job %d was finished at %s, and %s was written at %v", id, j.FinishedAt, tape, t.WrittenAt)
	}
	if t.CheckedAt != nil || t.Suspect {
		r.Errorf("%s counts as checked at %v, and as suspect: %t", tape, t.CheckedAt, t.Suspect)
	}
}

func (r *rig) wantCancelled(id int64) {
	r.Helper()
	r.says(r.until(id, job.Cancelled), "This job was not done when that copy was made, so it ends here.")
}

// readOnly reads one tape and goes on without the others that the recovery asks for.
func (r *rig) readOnly(t *fake.Tape) {
	r.Helper()
	r.read(t)
	s, err := r.recovery.State(r.Context())
	r.must(err)
	for _, one := range s.Tapes {
		if one.Has == Wanted {
			r.must(r.recovery.Skip(r.Context(), one.ID))
			r.wait(time.Second)
		}
	}
}

// small is a blank tape that is written faster.
func (r *rig) small() *fake.Tape {
	r.Helper()
	t, err := r.shelf.AddTape(fake.TapeOptions{Generation: 5, Capacity: 4e6})
	r.must(err)
	return t
}

// large makes a game of about half a tape.
func large(name string) map[string]string {
	return map[string]string{"games/" + name + "/large.bin": strings.Repeat(name+" ", 2_200_000/(len(name)+1))}
}

// A job that writes two tapes was in the middle when it made the copy on the first one, and was finished
// with that on the second one. The copy of a job that wrote another tape meanwhile proves nothing about it.
func TestTheCopyOfAJobWithTwoTapes(t *testing.T) {
	t.Parallel()
	for _, from := range []string{"the first", "the second", "another job"} {
		t.Run(from, func(t *testing.T) {
			with(t, func(r *rig) {
				tapes := []*fake.Tape{r.small(), r.small(), r.small()}
				r.put(large("One"))
				r.put(large("Two"))
				r.put(things("docs"))
				r.insert(tapes[0])
				_, err := r.engine.Queue(r.Context(), archiving.Spec("games", true))
				r.must(err)
				r.until(1, job.Waiting)
				if j, err := r.engine.Get(r.Context(), 1); err != nil || j.TapeIndex != 2 || j.TapeCount != 2 {
					t.Fatalf("the job is %+v, %v", j, err)
				}
				read := tapes[0]
				switch from {
				case "the second":
					r.insert(tapes[1])
					r.until(1, job.Done)
					read = tapes[1]
				case "another job":
					r.insert(nil)
					_, err := r.engine.Skip(r.Context(), 1)
					r.must(err)
					_, err = r.engine.Queue(r.Context(), archiving.Spec("docs", false))
					r.must(err)
					r.wait(time.Minute)
					r.insert(tapes[2])
					r.until(2, job.Done)
					read = tapes[2]
				}
				r.lose()
				r.readOnly(read)
				switch from {
				case "the first":
					r.wantCancelled(1)
				case "the second":
					r.wantDone(1, "T002", "Archived 1 file, ")
				case "another job":
					r.wantCancelled(1)
					all, err := r.library.Tapes(r.Context())
					r.must(err)
					r.wantDone(2, all[len(all)-1].ID, "Archived 5 files, ")
				}
			})
		})
	}
}

// A tape that ends earlier than planned can have no room for a new description, and keeps the one that it
// got when it was formatted. The job had written nothing then.
func TestTheCopyOnATapeThatEndedEarly(t *testing.T) {
	with(t, func(r *rig) {
		first := r.small()
		r.must(first.EndAt(3e6))
		r.put(map[string]string{"games/One/large.bin": strings.Repeat("one ", 400_000), "games/Two/large.bin": strings.Repeat("two ", 400_000)})
		r.insert(first)
		_, err := r.engine.Queue(r.Context(), archiving.Spec("games", true))
		r.must(err)
		r.until(1, job.Waiting)
		r.lose()
		r.read(first)
		r.wantCancelled(1)
	})
}

// A snapshot, another copy of a tape and a rebuild end like a write job.
func TestTheCopyOfOtherJobs(t *testing.T) {
	t.Parallel()
	t.Run("snapshot", func(t *testing.T) {
		with(t, func(r *rig) {
			first := r.blank()
			r.papers()
			r.put(map[string]string{"docs/One/a.txt": "a"})
			r.snapshot(first)
			r.lose()
			r.read(first)
			r.wantDone(1, "T001", "Took a snapshot with 1 file on T001: ")
		})
	})
	for _, name := range []string{"copy", "rebuild"} {
		t.Run(name, func(t *testing.T) {
			with(t, func(r *rig) {
				first, second := r.blank(), r.blank()
				r.put(things("games"))
				r.archive("games", first)
				made, spec, result := "T002", rebuilding.Request{Tape: "T001"}.Spec(), "T002 has everything that could be found of T001."
				if name == "copy" {
					two := 2
					c, err := r.collections.Get(r.Context(), "games")
					r.must(err)
					_, err = r.collections.Update(r.Context(), "games", c.Version, collection.Changes{Copies: &two})
					r.must(err)
					r.must(r.library.Change(r.Context(), func(tx *library.Tx) error { return tx.Fill("T001") }))
					made, spec, result = "T101", copying.Request{Tape: "T001", Copy: 2}.Spec(), "T101 has everything that is on T001."
				} else {
					r.insert(nil)
					_, err := r.library.Mark(r.Context(), "T001", library.Lost)
					r.must(err)
				}
				_, err := r.engine.Queue(r.Context(), spec)
				r.must(err)
				if name == "copy" {
					r.wait(time.Minute)
				}
				r.insert(second)
				r.until(2, job.Done)
				r.lose()
				r.read(second)
				r.wantDone(2, made, result)
			})
		})
	}
}

// A catalog with something on the tape that nobody has read back does not let any job count as done.
func TestTheCopyWithSomethingThatWasNotReadBack(t *testing.T) {
	with(t, func(r *rig) {
		first := r.blank()
		r.put(things("games"))
		r.archive("games", first)
		one, err := r.library.Tape(r.Context(), "T001")
		r.must(err)
		base := &collected{Info: ontape.Info{Tape: one.ID, VolumeUUID: one.UUID}}
		for _, want := range []bool{true, false} {
			finished, err := r.recovery.finishedOn(r.Context(), r.store, r.library, base)
			if err != nil || (finished != nil) != want {
				t.Errorf("a job can have been finished: %t, %v, want %t", finished != nil, err, want)
			}
			r.must(catalog.New(r.store).RecordDescribed(r.Context(), one.Row, 1, []catalog.Described{{
				Path: "games/Three/new.txt", Item: "games/Three", Version: 1, WrittenContent: catalog.WrittenContent{ModTime: time.Now(), SHA256: sha256.Sum256([]byte("new")), Size: 3},
				Partition: "b", Block: 1_000_000, Name: "games/Three/new.txt", Length: 3, WrittenAt: time.Now(),
			}}))
		}
	})
}
