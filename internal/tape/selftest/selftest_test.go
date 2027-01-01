package selftest

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

func TestADriveThatWorks(t *testing.T) {
	t.Parallel()
	with(t, 5, 1, func(t *testing.T, r *rig) {
		started := time.Now()
		id := r.queue()
		j := r.until(id, "waiting")
		if j.Title != "Test of the drive HP Ultrium 5-SCSI" || j.Wait.Reason != job.ReasonBlankTape || j.Wait.Generation != 5 {
			t.Errorf("the job is %q and waits for %+v", j.Title, j.Wait)
		}
		r.want(id, "waiting format:running write:pending verify:pending finalize:pending: Insert a blank LTO-5 tape.")
		tp := r.blank("tape")
		r.insert(tp)

		r.until(id, "write")
		seen := map[int64]bool{} // the progress moves
		for j = r.get(id); current(j).Name == "write"; j = r.get(id) {
			if j.Progress != nil && j.Progress.Total.Bytes == 3000 {
				seen[j.Progress.Done.Bytes] = true
			}
			time.Sleep(time.Second)
			jobtest.Settle()
		}
		if len(seen) < 10 {
			t.Errorf("while the drive writes, the progress is only %v", seen)
		}
		r.until(id, "done")
		j = r.want(id, passed)
		r.wantContent(tp, tape.ContentBlank)
		if d, err := r.registry.Get(serial); err != nil || d.Loaded == nil || !d.Loaded.Blank || d.State != drives.StateIdle {
			t.Errorf("the registry shows %+v, %v", d, err)
		}
		// A simulated tape of 1.5 MB takes three hours, which is 140 bytes per second.
		for i, want := range []int64{0, 140, 140, 0} {
			if got := j.Steps[i].Rate; got < want-2 || got > want {
				t.Errorf("the step %s has the rate %d, want %d", j.Steps[i].Name, got, want)
			}
		}
		if took := time.Since(started); took > 12*time.Minute {
			t.Errorf("the test takes %s", took)
		}
		// The tape was loaded while the job waited for it.
		if got := strings.Join(r.watch.Operations(), " "); "load "+got != operations {
			t.Errorf("the drive does %s, want %s without load", got, operations)
		}
		if r.drive.formats != 1 || r.drive.erases != 1 {
			t.Errorf("%d formats and %d erases", r.drive.formats, r.drive.erases)
		}
		t.Logf("%s\n%s", time.Since(started), r.lines(id))
	})
}

// Whatever is not certainly blank and writable is ejected unchanged, or stays unchanged
// while the job asks about it. The job goes on with the next tape.
func TestATapeThatIsNotBlank(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		drive  tape.Generation // default: 5
		tape   fake.TapeOptions
		answer func(*tape.Status)
		wrong  string // Wait.WrongTape; "cartridge" for its number
		asks   bool   // whether the tape may be erased
		detail string
	}{
		{name: "another volume", tape: fake.TapeOptions{Content: tape.ContentVolume}, asks: true, detail: "The tape “BACKUP” is not blank. It is not in the catalog. Type ERASE"},
		{name: "other data", tape: fake.TapeOptions{Content: tape.ContentOther}, asks: true, detail: "is not blank. It is not in the catalog. Type ERASE"},
		{name: "a write-protected volume", tape: fake.TapeOptions{Content: tape.ContentVolume, WriteProtected: true}, wrong: "BACKUP", detail: "The tape “BACKUP” is not blank, and it is write-protected."},
		{name: "write-protected", tape: fake.TapeOptions{WriteProtected: true}, wrong: "cartridge", detail: "The tape is write-protected. Slide the red tab"},
		{name: "too old to write", drive: 7, tape: fake.TapeOptions{Generation: 5}, wrong: "cartridge", detail: "This is an LTO-5 tape. The LTO-7 drive can read it, but not write to it."},
		{name: "too new to read", tape: fake.TapeOptions{Generation: 6}, wrong: "cartridge", detail: "This is an LTO-6 tape, which the LTO-5 drive cannot use. It writes LTO-5 tapes."},
		{name: "unreadable", wrong: "cartridge", detail: "The drive cannot read this tape, so it may hold data.",
			answer: func(s *tape.Status) { s.Tape.Content = tape.ContentUnknown }},
		{name: "unknown generation", wrong: "cartridge", detail: "The drive cannot say which generation",
			answer: func(s *tape.Status) { s.Tape.Generation = 0 }},
		{name: "data that only Format finds", tape: fake.TapeOptions{Content: tape.ContentOther}, wrong: "cartridge", detail: "The drive has found data on the tape.",
			answer: func(s *tape.Status) { s.Tape.Content = tape.ContentBlank }},
		{name: "unreadable chip", detail: "The chip in the cartridge cannot be read",
			answer: func(s *tape.Status) { s.Tape.Cartridge = "" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			with(t, cmp.Or(tt.drive, 5), 60, func(t *testing.T, r *rig) {
				tt.tape.ID = "wrong"
				tt.tape.Generation = cmp.Or(tt.tape.Generation, 5)
				wrong := r.add(tt.tape)
				before := r.print(wrong)
				if tt.answer != nil {
					r.drive.setAnswer(func(s *tape.Status) {
						if s.Tape != nil {
							tt.answer(s)
						}
					})
				}
				r.insert(wrong)
				id := r.queue()
				j := r.until(id, "waiting")
				number := tt.wrong
				if number == "cartridge" {
					number = j.Wait.WrongTape
					if !strings.HasPrefix(number, "FAKE") {
						t.Errorf("the wrong tape is called %q", number)
					}
				}
				reason, ends := job.ReasonBlankTape, "It was ejected, and nothing was written to it. Insert a blank LTO-"
				if tt.asks {
					reason, ends = job.ReasonDecision, "or insert a blank LTO-5 tape instead."
				}
				if j.Wait.Reason != reason || j.Wait.WrongTape != number || (j.Wait.Problem != 0) != tt.asks {
					t.Errorf("the job waits for %+v", j.Wait)
				}
				detail := current(j).Detail
				if !strings.Contains(detail, tt.detail) || !strings.Contains(detail, ends) {
					t.Errorf("the job says %q", detail)
				}
				if s := wrong.State(); s.Ejected == tt.asks || r.print(wrong) != before {
					t.Errorf("the tape is %+v and was changed: %v", s, r.print(wrong) != before)
				}

				// This would tell the user that the data on it does not matter.
				if strings.Contains(r.lines(id), "was interrupted") {
					t.Errorf("the job says that it has formatted the tape:\n%s", r.lines(id))
				}

				r.drive.setAnswer(nil)
				if tt.asks {
					r.must(r.registry.Eject(t.Context(), serial))
				}
				r.insert(r.blank("right"))
				r.until(id, "done")
				if r.print(wrong) != before {
					t.Error("the wrong tape was changed later")
				}
			})
		})
	}
}

// Between the first look and the format, the tape changes.
func TestTheTapeChangesRightBeforeTheFormat(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		change func(*tape.Tape)
		wrong  string
		detail string
	}{
		{"it cannot be read any more", func(tp *tape.Tape) { tp.Content = tape.ContentUnknown }, "ejected",
			"The drive cannot read this tape, so it may hold data. It was ejected, and nothing was written to it."},
		// It would ask about the volume, but at the next look the tape is blank again.
		{"a volume for a moment", func(tp *tape.Tape) { tp.Content, tp.Volume.Name = tape.ContentVolume, "T008" }, "", "The tape left the drive."},
		// The job has stored the number of the first tape, so it must begin again.
		{"another blank tape", func(tp *tape.Tape) { tp.Cartridge = "ANOTHER" }, "", "The tape was changed at this moment."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			with(t, 5, 1, func(t *testing.T, r *rig) {
				tp := r.blank("tape")
				id := r.queue()
				r.until(id, "waiting")
				var looks atomic.Int64
				r.drive.setAnswer(func(s *tape.Status) {
					if s.Tape == nil || r.get(id).State != job.Running {
						return
					}
					// format asks twice before it stores its checkpoint and once after that.
					if looks.Add(1) == 3 {
						tt.change(s.Tape)
					}
				})
				before := r.print(tp)
				r.insert(tp)
				r.follow(id, func(j *job.Job) bool { return looks.Load() >= 3 && j.State != job.Running })
				j := r.want(id, "waiting format:running write:pending verify:pending finalize:pending: "+tt.detail+" Insert a blank LTO-5 tape.")
				if r.drive.formats != 0 || r.print(tp) != before || (j.Wait.WrongTape != "") != (tt.wrong != "") {
					t.Errorf("after %d looks and %d formats, the job waits for %+v", looks.Load(), r.drive.formats, j.Wait)
				}
			})
		})
	}
}

func TestADriveThatDoesNotWork(t *testing.T) {
	t.Parallel()
	const another = "Test the drive with another tape. If that fails too, "
	const damaged = "The drive reported an error on the tape. " + another + "clean the drive or have it repaired. " + leftovers
	tests := []struct {
		name   string
		fault  func(*fake.Tape) error
		step   string
		detail string
	}{
		{"wrong content", func(tp *fake.Tape) error { return tp.Corrupt(fileName, 1234) }, "verify",
			"The drive test failed: what was read back from the tape is not what was written. " + another + "do not trust this drive with your data. " + leftovers},
		{"unreadable", func(tp *fake.Tape) error { return tp.MakeUnreadable(fileName, 1234) }, "verify", damaged},
		{"unwritable", func(tp *fake.Tape) error { return tp.FailWritesAt(1234) }, "write", damaged},
		{"no space", func(tp *fake.Tape) error { return tp.EndAt(1234) }, "write", damaged},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			with(t, 5, 60, func(t *testing.T, r *rig) {
				tp := r.blank("tape")
				r.must(tt.fault(tp))
				r.insert(tp)
				id := r.queue()
				r.until(id, "failed")
				states := "format:done write:done verify:failed finalize:pending"
				if tt.step == "write" {
					states = "format:done write:failed verify:pending finalize:pending"
				}
				r.want(id, "failed "+states+": "+tt.detail)
				r.wantContent(tp, tape.ContentVolume)
				if r.drive.erases != 0 {
					t.Error("the tape was erased")
				}
				failed := int64(0) // reads
				if tt.step == "verify" {
					failed = 1
				}
				if h, err := r.registry.History(t.Context(), serial); err != nil || h.Reads == nil || h.Reads.Failed != failed {
					t.Errorf("the history of the drive has %+v, %v, want %d failed", h.Reads, err, failed)
				}
			})
		})
	}
}

// After a cancel the tape is not blank, the user learns it, and the next test does
// not erase it.
func TestCancel(t *testing.T) {
	t.Parallel()
	const before = "format:done write:done verify:done finalize:done"
	for i, step := range []string{"format", "write", "verify", "finalize"} {
		t.Run(step, func(t *testing.T) {
			t.Parallel()
			with(t, 5, 10, func(t *testing.T, r *rig) {
				tp := r.blank("tape")
				r.insert(tp)
				id := r.queue()
				r.until(id, step)
				// Into the middle: of the format, the transfer, or the erasing.
				time.Sleep([]time.Duration{6 * time.Second, 4 * time.Second, 4500 * time.Millisecond, 12 * time.Second}[i])
				_, err := r.engine.Cancel(t.Context(), id)
				r.must(err)
				r.until(id, "cancelled")

				states := strings.Fields(before)
				states[i] = step + ":cancelled"
				for k := i + 1; k < len(states); k++ {
					states[k] = strings.Replace(states[k], "done", "pending", 1)
				}
				want, content := leftovers, tape.ContentVolume
				if step == "format" {
					want = "Formatting was interrupted, so the tape may not be blank any more. " + toBlank
				}
				if step == "format" || step == "finalize" {
					content = tape.ContentOther
				}
				r.want(id, "cancelled "+strings.Join(states, " ")+": "+want)
				r.wantContent(tp, content)
				if log := r.lines(id); !strings.Contains(log, "If the test fails or is cancelled, the test data stays on it. "+toBlank) {
					t.Errorf("the log does not say what happens to the tape:\n%s", log)
				}
				time.Sleep(5 * time.Second)
				d, err := r.registry.Get(serial)
				if err != nil || d.Loaded == nil || d.Loaded.Blank || d.State != drives.StateIdle {
					t.Fatalf("the registry shows %+v, %v", d, err)
				}

				left, erases := r.print(tp), r.drive.erases
				id = r.queue()
				if j := r.until(id, "waiting"); j.Wait.Reason != job.ReasonDecision || !strings.Contains(current(j).Detail, "is not blank. It is not in the catalog. Type ERASE") {
					t.Errorf("the next test says %q", current(j).Detail)
				}
				r.swap(r.blank("another"))
				r.until(id, "done")
				if r.print(tp) != left || r.drive.erases != erases+1 {
					t.Error("the next test has changed the tape of the first one")
				}
			})
		})
	}
}

// pauseAfter lets the job pause when a step is over.
func (r *rig) pauseAfter(id int64, step string) {
	r.t.Helper()
	r.until(id, step)
	_, err := r.engine.Pause(r.t.Context(), id)
	r.must(err)
	if j := r.until(id, "paused"); r.drive.inside() == nil {
		r.t.Fatalf("the tape is not in the drive: %s", summary(j))
	}
	r.wait(5 * time.Second)
}

func (r *rig) resume(id int64) {
	r.t.Helper()
	_, err := r.engine.Resume(r.t.Context(), id)
	r.must(err)
}

// While the job is paused, a person puts another tape into the drive, and then the
// right one again.
func TestAnotherTapeDuringAPause(t *testing.T) {
	t.Parallel()
	for _, step := range []string{"format", "write", "verify"} {
		for _, content := range []tape.Content{tape.ContentBlank, tape.ContentVolume} {
			t.Run(fmt.Sprint(step, " ", content), func(t *testing.T) {
				t.Parallel()
				with(t, 5, 60, func(t *testing.T, r *rig) {
					own := r.blank("own")
					other := r.add(fake.TapeOptions{ID: "other", Generation: 5, Content: content})
					before := r.print(other)
					r.insert(own)
					id := r.queue()
					r.pauseAfter(id, step)
					r.swap(other)
					time.Sleep(10 * time.Second)
					r.resume(id)
					j := r.until(id, "waiting")
					if j.Wait.Reason != job.ReasonTape || !strings.HasPrefix(current(j).Detail,
						"Another tape was in the drive. It was ejected, and nothing was written to it. Insert the tape of this test again; its cartridge has the number FAKE") {
						t.Errorf("the job waits for %+v: %s", j.Wait, current(j).Detail)
					}
					// It is ejected also when the job waits already.
					r.insert(other)
					time.Sleep(30 * time.Second)
					if !other.State().Ejected || r.get(id).State != job.Waiting {
						t.Errorf("the tape is %+v, and the job is %s", other.State(), summary(r.get(id)))
					}
					// The own tape cannot be used while it is write-protected.
					r.must(r.drive.TakeOut())
					r.must(own.SetWriteProtected(true))
					r.insert(own)
					time.Sleep(30 * time.Second)
					if j := r.get(id); j.State != job.Waiting || !strings.Contains(current(j).Detail, "The tape is write-protected now.") {
						t.Errorf("with a write-protected tape, the job is %s", summary(j))
					}
					r.must(r.drive.TakeOut())
					r.must(own.SetWriteProtected(false))
					r.insert(own)
					r.until(id, "done")
					r.want(id, passed)
					r.wantContent(own, tape.ContentBlank)
					if r.print(other) != before {
						t.Error("the other tape was changed")
					}
				})
			})
		}
	}
}

// While the job is paused, somebody uses the very same cartridge for something
// else. It has the right number, but its data is foreign.
func TestTheTapeIsUsedElsewhereDuringAPause(t *testing.T) {
	t.Parallel()
	for _, step := range []string{"format", "write", "verify"} {
		for _, add := range []bool{false, true} {
			name := step + ", a new volume"
			if add {
				name = step + ", a file more"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				with(t, 5, 60, func(t *testing.T, r *rig) {
					tp := r.blank("tape")
					r.insert(tp)
					id := r.queue()
					r.pauseAfter(id, step)
					volume := "HOLIDAYS"
					if add {
						volume = ""
					}
					foreign := r.useElsewhere(tp, volume, "holidays.jpg")
					r.insert(tp)
					time.Sleep(10 * time.Second)
					r.resume(id)
					j := r.until(id, "failed")
					if detail := current(j).Detail; !strings.Contains(detail, "so tapeshelf has left it as it is.") {
						t.Errorf("the job says %q", detail)
					}
					if r.print(tp) != foreign {
						t.Error("the job has changed the tape")
					}
				})
			})
		}
	}
}

// operations is what the drive does for a job that nothing interrupts.
const operations = "load format mount write sync unmount mount read unmount mount unmount erase"

// The job is called again after an interruption of each operation of the drive: the
// drive loses its power, the server stops, or both at once, or something else ends LTFS. In the second half of
// the tests, somebody uses the tape for something else before the job goes on.
func TestInterruptedAtEveryMoment(t *testing.T) {
	t.Parallel()
	run := func(how string, foreign bool, moments []int) {
		t.Run(fmt.Sprintf("%s, foreign %v, from %d", how, foreign, moments[0]), func(t *testing.T) {
			t.Parallel()
			speed := 60.0
			if strings.HasPrefix(how, "server") {
				// Now an interrupted write takes longer to end than the engine waits for
				// it when it stops.
				speed = 10
			}
			results := map[string]int{}
			// The interruptions share a database, because opening one takes as long as a
			// whole job. Each has a job and a tape of its own.
			with(t, 5, speed, func(t *testing.T, r *rig) {
				// While an operation of the simulated drive runs, only the time that is
				// left changes, so one moment in each is enough. The shortest takes a real
				// drive more than 10 seconds.
				after := time.Duration(8 / speed * float64(time.Second))
				for _, i := range moments {
					if results[r.interrupt(i, after, how, foreign)]++; results["wrong"] > 0 {
						return
					}
				}
			})
			if len(results) < 2 {
				t.Errorf("the interruptions had only the results %v", results)
			}
			t.Log(results)
		})
	}
	var all, some []int
	for i, operation := range strings.Fields(operations) {
		all = append(all, i)
		// With a foreign tape in the drive, only the step and the checkpoint matter. In a
		// mount and a sync, they are the same as in the operation next to it.
		if operation != "mount" && operation != "sync" {
			some = append(some, i)
		}
	}
	for _, how := range []string{"drive gone", "server stops", "server killed", "power cut"} {
		// In two halves, because the tests of this package take as long as the longest one.
		run(how, false, all[:6])
		run(how, false, all[6:])
		// What the old server still does to the tape is overwritten. So if it is killed,
		// that is the same as a power cut.
		if how != "server killed" {
			run(how, true, some)
		}
	}
	// Loading a tape does not need LTFS.
	run("LTFS ended", false, all[1:6])
	run("LTFS ended", false, all[6:])
}

// insertNext puts a new blank tape into the drive, in place of the one before.
func (r *rig) insertNext() *fake.Tape {
	r.t.Helper()
	tp := r.blank("")
	if r.drive.inside() == nil {
		r.insert(tp)
	} else {
		r.swap(tp)
	}
	return tp
}

// interrupt runs a job that is interrupted some time after the operation with the
// index i has begun, and returns how it has ended.
func (r *rig) interrupt(i int, after time.Duration, how string, foreign bool) string {
	t := r.t
	tp := r.insertNext()
	begun := r.watch.Begins(i + 1)
	id := r.queue()
	r.await(id, begun)
	r.wait(after)
	at := strings.Join(strings.Fields(operations)[:i+1], " ")
	if got := strings.Join(r.watch.Operations(), " "); got != at {
		t.Fatalf("the drive has done %s, want %s", got, at)
	}
	where := current(r.get(id)).Name

	found := r.store
	switch how {
	case "drive gone":
		r.drive.PowerOff()
	case "LTFS ended":
		r.drive.EndLTFS()
	case "server stops":
		r.stop()
	case "server killed":
		// What the old server does after this moment is like LTFS, which goes on
		// for a moment when tapeshelf is killed.
		found = storetest.AfterCrash(t, r.store)
		r.stop()
	case "power cut":
		r.drive.OnPowerOff(func() { found = storetest.AfterCrash(t, r.store) })
		r.drive.PowerOff()
		r.stop()
		r.drive.OnPowerOff(nil)
	}
	r.wait(15 * time.Second)
	left := ""
	if foreign {
		left = r.useElsewhere(tp, "HOLIDAYS", "holidays.jpg")
	}
	r.drive.PowerOn()
	if foreign {
		r.insert(tp)
	}
	if how != "drive gone" && how != "LTFS ended" {
		r.start(found)
	}

	// Help until the job has ended.
	second := (*fake.Tape)(nil)
	j := r.follow(id, func(j *job.Job) bool {
		if j.State == job.Waiting && j.Wait.Reason == job.ReasonDecision && second == nil {
			second = r.blank("")
			r.swap(second)
		}
		return j.State.Finished()
	})
	detail := current(j).Detail
	content := tp.State().Content
	switch {
	case foreign && r.print(tp) != left:
		t.Errorf("%s after %s in %s: the job has changed a foreign tape: %s", how, at, where, summary(j))
	case foreign && j.State == job.Failed && where != "format" && strings.Contains(detail, "so tapeshelf has left it as it is"):
		return "left alone"
	case foreign && j.State == job.Done && second != nil && where == "format":
		return "left alone, another tape"
	case !foreign && j.State == job.Done && second == nil && content == tape.ContentBlank:
		return "done"
	case !foreign && j.State == job.Done && second != nil && where == "format" && content == tape.ContentOther:
		if !strings.Contains(r.lines(id), "was interrupted, so it is not blank any more.") {
			t.Errorf("the log does not say that the first tape is not blank:\n%s", r.lines(id))
		}
		return "done with another tape"
	case !foreign && j.State == job.Failed && where == "finalize" && content == tape.ContentOther &&
		strings.HasPrefix(detail, "The drive has passed the test, but the tape is not blank: erasing it was interrupted"):
		return "passed, not blank"
	}
	t.Errorf("%s after %s in %s: the tape has %q, a second tape was needed: %v, and the job is %s\n%s", how, at, where, content, second != nil, summary(j), r.lines(id))
	return "wrong"
}

// What is in the drive when a job goes on after an interruption. The volumes of the
// others have the name of the volume of the job, so only the number of the cartridge
// or the UUID tells them apart.
const (
	itsTape      = "its tape"
	itsCartridge = "its cartridge with a volume of somebody else"
	anotherTape  = "another tape"
)

// The job is interrupted when the drive has done an operation but the job has not
// stored that yet. Either the power is cut, or the tape leaves the drive at this
// moment.
func TestInterruptedBeforeTheResultIsStored(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ how, inside string }{
		{"power cut", itsTape}, {"power cut", itsCartridge}, {"power cut", anotherTape},
		{"tape pulled out", itsCartridge}, {"tape pulled out", anotherTape},
	} {
		t.Run(tt.how+", then "+tt.inside, func(t *testing.T) {
			t.Parallel()
			// The moment does not depend on the speed.
			with(t, 5, 1000, func(t *testing.T, r *rig) {
				for i, operation := range strings.Fields(operations) {
					// After the other operations, the job stores nothing. So the test above finds
					// the same tape and the same checkpoint in the middle of the next one.
					if slices.Contains([]string{"format", "sync", "unmount", "erase"}, operation) {
						r.interruptAfter(i, tt.how, tt.inside)
					}
				}
			})
		})
	}
}

// interruptAfter runs a job that is interrupted right after the operation with the
// index i, and checks that it does the right thing with the tape that it finds then.
func (r *rig) interruptAfter(i int, how, inside string) {
	t := r.t
	own := r.insertNext()
	held, release := r.watch.HoldAfter(i + 1)
	defer release()
	id := r.queue()
	r.await(id, held)
	jobtest.Settle()
	at := strings.Join(r.watch.Operations(), " ")
	last := r.watch.Operations()[i]

	found := r.store
	if how == "power cut" {
		found = storetest.AfterCrash(t, r.store)
		r.drive.PowerOff()
		release()
		r.stop()
	}
	foreign, left := (*fake.Tape)(nil), ""
	if inside != itsTape {
		// After the erase, there is no volume with a name any more.
		name, file := cmp.Or(own.State().Volume.Name, "HOLIDAYS"), fileName
		if foreign = own; inside == anotherTape {
			foreign = r.blank("")
			r.must(r.drive.PullOut())
		} else if last == "format" {
			// The job does not know the UUID yet. So only the file can show that this is
			// not its volume, or the name, which the job looks at right after Format.
			file = "holidays.jpg"
			if how != "power cut" {
				name = "HOLIDAYS"
			}
		}
		left = r.useElsewhere(foreign, name, file)
		r.insert(foreign)
	}
	if how == "power cut" {
		r.drive.PowerOn()
		r.start(found)
	} else {
		r.must(r.drive.Load(t.Context())) // the job looks only when the tape is ready
		release()
	}

	told := "" // when the job has ejected the other tape
	j := r.follow(id, func(j *job.Job) bool {
		switch {
		case j.State != job.Waiting || inside != anotherTape || told != "":
		case foreign.State().Ejected:
			told = current(j).Detail
			r.insert(own)
		case j.Wait.Reason == job.ReasonDecision:
			told = current(j).Detail
			r.swap(own)
		}
		return j.State.Finished()
	})
	detail := current(j).Detail
	fine := false
	switch {
	case foreign != nil && r.print(foreign) != left:
		t.Error("the job has changed a foreign tape")
	case inside == itsTape:
		fine = j.State == job.Done && own.State().Content == tape.ContentBlank
	case how == "tape pulled out" && last == "erase" && inside == itsCartridge:
		fine = j.State == job.Failed && strings.Contains(detail, "the tape is not blank after it was erased")
	case how == "tape pulled out" && last == "format" && inside == itsCartridge:
		fine = j.State == job.Failed && strings.Contains(detail, "the drive does not show the new volume")
	case inside == itsCartridge:
		fine = j.State == job.Failed && strings.Contains(detail, "so tapeshelf has left it as it is")
	default:
		fine = j.State == job.Done && (strings.Contains(told, "ejected, and nothing was written to it. Insert ") || strings.Contains(told, "Type ERASE"))
	}
	if !fine {
		t.Errorf("%s after %s, then %s: the job says %q, and is %s\n%s", how, at, inside, told, summary(j), r.lines(id))
	}
}

// The tape changes after the last look, so only the number that the job gives to
// Erase protects the other one.
func TestTheTapeChangesRightBeforeTheErase(t *testing.T) {
	t.Parallel()
	with(t, 5, 60, func(t *testing.T, r *rig) {
		own, other := r.blank("own"), r.blank("other")
		before := r.useElsewhere(other, "HOLIDAYS", "holidays.jpg")
		r.insert(own)
		held, release := r.watch.HoldAfter(len(strings.Fields(operations)) - 1) // before erase
		defer release()
		id := r.queue()
		r.await(id, held)
		ours := r.drive.inside()
		r.must(r.drive.PullOut())
		r.insert(other)
		r.must(r.drive.Load(t.Context()))
		looked := false
		r.drive.setAnswer(func(s *tape.Status) {
			if !looked {
				s.Tape, looked = ours, true
			}
		})
		release()
		j := r.until(id, "waiting")
		if detail := current(j).Detail; !strings.HasPrefix(detail, "The tape left the drive. Insert the tape of this test again;") {
			t.Errorf("the job says %q", detail)
		}
		time.Sleep(30 * time.Second)
		if r.print(other) != before || !other.State().Ejected {
			t.Errorf("the other tape is %+v", other.State())
		}
		r.insert(own)
		r.until(id, "done")
		r.wantContent(own, tape.ContentBlank)
	})
}

// Without the list of files, nobody knows whether all of them belong to the test.
func TestTheFilesCannotBeListed(t *testing.T) {
	t.Parallel()
	for _, step := range []string{"format", "verify"} { // so before the write and the erase
		t.Run(step, func(t *testing.T) {
			t.Parallel()
			with(t, 5, 60, func(t *testing.T, r *rig) {
				tp := r.blank("tape")
				r.insert(tp)
				id := r.queue()
				r.pauseAfter(id, step)
				left := r.print(tp)
				r.drive.mu.Lock()
				r.drive.listError = tape.ErrMedia
				r.drive.mu.Unlock()
				r.resume(id)
				j := r.until(id, "failed")
				if detail := current(j).Detail; !strings.HasPrefix(detail, "The drive reported an error on the tape.") {
					t.Errorf("the job says %q", detail)
				}
				if r.print(tp) != left {
					t.Error("the job has changed the tape")
				}
			})
		})
	}
}

// The other tests use tapes that could exist. Here, each answer of the drive differs
// in one thing from the volume of the job.
func TestOnlyItsVolumeBelongsToAJob(t *testing.T) {
	t.Parallel()
	c := checkpoint{Cartridge: "A", Seed: [32]byte{1}, UUID: "U"}
	own := tape.Tape{Cartridge: "A", Content: tape.ContentVolume, Volume: tape.VolumeInfo{Name: c.volumeName(), UUID: "U"}}
	if !c.has(&own) {
		t.Error("the job does not know its volume")
	}
	for name, change := range map[string]func(*tape.Tape){
		"cartridge": func(t *tape.Tape) { t.Cartridge = "B" },
		"content":   func(t *tape.Tape) { t.Content = tape.ContentOther },
		"name":      func(t *tape.Tape) { t.Volume.Name = "T008" },
		"UUID":      func(t *tape.Tape) { t.Volume.UUID = "V" },
	} {
		other := own
		change(&other)
		if c.has(&other) {
			t.Errorf("with another %s, the volume belongs to the job", name)
		}
	}
	// Before the first format, the job has no tape, also if the chip cannot be read.
	var empty checkpoint
	if empty.has(&tape.Tape{Content: tape.ContentVolume, Volume: tape.VolumeInfo{Name: empty.volumeName()}}) {
		t.Error("a volume belongs to a job that has made none")
	}
}

func TestTheVolumeNeedsARepair(t *testing.T) {
	t.Parallel()
	for _, step := range []string{"write", "verify"} { // so that the next one finds it
		t.Run(step, func(t *testing.T) {
			t.Parallel()
			with(t, 5, 60, func(t *testing.T, r *rig) {
				tp := r.blank("tape")
				r.insert(tp)
				id := r.queue()
				r.pauseAfter(id, step)
				r.drive.mu.Lock()
				r.drive.broken = true
				r.drive.mu.Unlock()
				r.resume(id)
				r.until(id, "done")
				r.wantContent(tp, tape.ContentBlank)
			})
		})
	}
}

// Someone pulls the tape out of the drive during a step.
func TestTheTapeLeavesTheDrive(t *testing.T) {
	t.Parallel()
	for _, step := range []string{"format", "write", "verify", "finalize"} {
		t.Run(step, func(t *testing.T) {
			t.Parallel()
			with(t, 5, 10, func(t *testing.T, r *rig) {
				tp := r.blank("tape")
				r.insert(tp)
				id := r.queue()
				r.until(id, step)
				time.Sleep(4 * time.Second)
				r.must(r.drive.PullOut())
				j := r.until(id, "waiting")
				if !strings.HasPrefix(current(j).Detail, "The tape left the drive. Insert ") {
					t.Errorf("the job says %q", current(j).Detail)
				}
				r.insert(tp)
				if step == "format" {
					time.Sleep(time.Minute)
					r.swap(r.blank("another"))
				}
				r.until(id, "done")
			})
		})
	}
}

func TestAJobThatIsNotPossible(t *testing.T) {
	t.Parallel()
	with(t, 5, 1, func(t *testing.T, r *rig) {
		wantCode := func(spec job.Spec, want fault.Code) {
			t.Helper()
			_, err := r.engine.Queue(t.Context(), spec)
			if f, ok := errors.AsType[*fault.Error](err); !ok || f.Code != want {
				t.Errorf("Queue(%s) = %v, want %s", spec.Params, err, want)
			}
		}
		for _, params := range []string{"", "{}", `{"drive": ""}`, `{"drive": 1}`, `{"drive": "HU1", "erase": true}`} {
			wantCode(job.Spec{Kind: Name, Params: json.RawMessage(params)}, fault.BadRequest)
		}
		wantCode(Spec("HU2"), fault.NotFound)
		r.drive.PowerOff()
		time.Sleep(5 * time.Second)
		if _, err := r.engine.Queue(t.Context(), Spec(serial)); !errors.Is(err, tape.ErrDriveGone) {
			t.Errorf("a test of a drive that is gone: %v", err)
		}
	})
	for role, want := range map[drives.Role]string{
		"":                    "The drive HU1 gets no jobs. Choose it first, then test it.",
		drives.RoleReadOnly:   "The drive HU1 is only for reading, and the test writes to a tape. Change its role first.",
		drives.RoleNewVolumes: "",
	} {
		k := New(oneDrive{tape.DriveInfo{Serial: "HU1"}, role}, nil, "")
		_, err := k.Describe(t.Context(), Spec("HU1").Params)
		if got := fmt.Sprint(err); err != nil && got != want || err == nil && want != "" {
			t.Errorf("with the role %q: %v, want %q", role, err, want)
		}
	}
}

type oneDrive struct {
	info tape.DriveInfo
	role drives.Role
}

func (d oneDrive) Get(string) (drives.Drive, error) {
	return drives.Drive{DriveInfo: d.info, Role: d.role}, nil
}

func (d oneDrive) List() []drives.Drive { return []drives.Drive{{DriveInfo: d.info, Role: d.role}} }

func TestRefuse(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		jobs []job.Job
		want string
	}{
		{"nothing", nil, ""},
		{"the queue", []job.Job{{ID: 3, Kind: "write", State: job.Queued}}, ""},
		{"skipped", []job.Job{{ID: 3, Kind: "write", State: job.Waiting, Drive: "HU1"}}, ""},
		{"another drive", []job.Job{{ID: 3, Drive: "HU2", HoldsDrive: true}, {ID: 4, Kind: Name, OnlyDrive: "HU2"}}, ""},
		{"running", []job.Job{{ID: 2}, {ID: 3, Drive: "HU1", HoldsDrive: true}}, "Job 3 is using the drive. Wait until it is done, or cancel it."},
		{"a test in the queue", []job.Job{{ID: 4, Kind: Name, OnlyDrive: "HU1"}}, "Job 4 tests this drive and is not done yet. Wait until it is, or cancel it."},
	}
	for _, tt := range tests {
		err := refuse("HU1", tt.jobs)
		if f, ok := errors.AsType[*fault.Error](err); tt.want != "" && (!ok || f.Code != fault.DriveBusy || f.Message != tt.want || f.Details["job"] == nil) || tt.want == "" && err != nil {
			t.Errorf("%s: %v, want %q", tt.name, err, tt.want)
		}
	}
}

// The data depends only on the seed, and nothing can compress it.
func TestTestData(t *testing.T) {
	t.Parallel()
	read := func(seed byte, size, chunk int64) []byte {
		g := generate([32]byte{seed}, size, chunk)
		defer g.stop()
		var all []byte
		for c := range g.full {
			all = append(all, c...)
			g.giveBack(c)
		}
		sum := sha256.Sum256(all)
		c := consume(chunk)
		defer c.stop()
		for part := range slices.Chunk(all, int(chunk)) {
			c.full <- append((<-c.empty)[:0], part...)
		}
		if !bytes.Equal(g.sum(), sum[:]) || !bytes.Equal(c.sum(), sum[:]) {
			t.Errorf("%d bytes in pieces of %d have a wrong checksum", size, chunk)
		}
		return all
	}
	data := read(1, 1_000_003, 4096)
	if len(data) != 1_000_003 || !bytes.Equal(data, read(1, 1_000_003, 777)) {
		t.Errorf("the data has %d bytes, or depends on the size of the pieces", len(data))
	}
	if bytes.Equal(data, read(2, 1_000_003, 4096)) {
		t.Error("the data does not depend on the seed")
	}
	var packed bytes.Buffer
	w := gzip.NewWriter(&packed)
	_, err := w.Write(data)
	if err := errors.Join(err, w.Close()); err != nil || packed.Len() < len(data) {
		t.Errorf("gzip makes %d bytes of %d, %v", packed.Len(), len(data), err)
	}
}

// Run it by hand: go test -bench . ./internal/tape/selftest. An LTO-9 drive takes
// 400 MB/s.
func BenchmarkTestData(b *testing.B) {
	const size = 256 << 20
	b.SetBytes(size)
	for b.Loop() {
		g := generate([32]byte{}, size, maxChunk)
		for c := range g.full {
			g.giveBack(c)
		}
		g.stop()
	}
}
