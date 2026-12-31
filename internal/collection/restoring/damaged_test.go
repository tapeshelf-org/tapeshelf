package restoring

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

func (r *rig) change(f func(*library.Tx) error) {
	r.t.Helper()
	r.must(r.library.Change(r.t.Context(), f))
}

// damage marks a tape.
func (r *rig) damage(number string) {
	r.t.Helper()
	r.change(func(tx *library.Tx) error { return tx.Damage(number) })
}

// stays fails the test unless a tape is still marked as damaged, and nothing on it counts.
func (r *rig) stays(numbers ...string) {
	r.t.Helper()
	for _, number := range numbers {
		tp, err := r.library.Tape(r.t.Context(), number)
		r.must(err)
		if tp.Condition != library.Damaged {
			r.t.Errorf("%s is %s after the restore, want it to stay damaged", number, tp.Condition)
		}
		var readable int
		r.must(r.store.ReadTx(r.t.Context(), func(q *gen.Queries) error {
			files, err := q.ListTapeFiles(r.t.Context(), gen.ListTapeFilesParams{Tape: tp.Row, Count: 1000})
			for _, f := range files {
				readable += int(f.Readable)
			}
			return err
		}))
		if readable > 0 {
			r.t.Errorf("%d files on %s count as archived after the restore", readable, number)
		}
	}
}

// refused fails the test unless a restore is refused, both as a job and as a plan, with these tapes.
func (r *rig) refused(params object, tapes ...string) {
	r.t.Helper()
	_, asJob := r.engine.Queue(r.t.Context(), r.spec(params))
	_, asPlan := r.engine.DryRun(r.t.Context(), r.spec(params))
	for _, err := range []error{asJob, asPlan} {
		f, ok := errors.AsType[*fault.Error](err)
		if !ok || f.Code != fault.Conflict {
			r.t.Errorf("the restore is answered with %v, want a refusal", err)
			continue
		}
		named, _ := f.Details["tapes"].([]string)
		if !slices.Equal(named, tapes) || strings.Contains(f.Message, "allow_damaged_tapes") != (len(tapes) > 0) {
			r.t.Errorf("the refusal names %v, want %v: %s", named, tapes, f.Message)
		}
	}
}

func allowed(params object) object {
	params["allow_damaged_tapes"] = true
	return params
}

func (r *rig) all(slug, folder, to string) object {
	return object{"folders": []object{{"collection": slug, "path": r.path(folder)}}, "to": r.path(to)}
}

// Without a confirmation, nothing is read from a damaged tape. With it, only what no other tape has is. What
// cannot be read there is named, and the rest comes back.
func TestDamagedTape(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		for _, name := range []string{"both", "fine", "bad", "wrong"} {
			r.put("g/one/"+name, 100_000)
		}
		r.put("g/one/a", 700)
		r.put("g/one/b", 800)
		g := r.collect("g")
		r.scan()
		broken, damaged := r.tape(g, 1, 1, func(h *hand) {
			h.files("g/one/both", "g/one/bad", "g/one/wrong", "g/one/fine")
			h.pack("g/one/pack-0001.tar", "g/one/a", "g/one/b")
		})
		r.must(broken.MakeUnreadable("g/one/bad", 50_000))
		r.must(broken.Corrupt("g/one/wrong", 50_000))
		// If the job read it from here, it would not come back.
		r.must(broken.Corrupt("g/one/both", 10))
		good, second := r.tape(g, 1, 2, func(h *hand) { h.files("g/one/both") })
		r.damage(damaged)
		check, before := r.untouched(broken, good), r.tree()

		// All of it can come back only in part, and that is no reason to refuse.
		p := r.plan(r.all(g, "g", "back"))
		if got := numbers(p.Tapes); got != second+":1" || p.Rest.Files != 5 || !slices.Equal(p.Rest.Damaged(), []string{damaged}) {
			t.Errorf("without a confirmation, the plan reads %s, and leaves %d files on %v", got, p.Rest.Files, p.Rest.Damaged())
		}
		r.insert(good)
		id := r.queue(r.all(g, "g", "first"))
		r.until(id, job.Done)
		r.wantNew(before, below("first", "g/one/both"))
		r.says(id, "5 files cannot come back", "5 of them are on tapes that are marked as damaged")
		r.refused(object{"files": r.selected("g/one/fine", "g/one/a")}, damaged)

		before = r.tree()
		p = r.plan(allowed(r.all(g, "g", "back")))
		if got := numbers(p.Tapes); got != second+":1 "+damaged+":5" || p.Files != 6 || p.Rest.Files != 5 {
			t.Errorf("with a confirmation, the plan reads %s with %d files", got, p.Files)
		}
		// The damaged tape is in the drive, and the good one is asked for all the same.
		r.insert(broken)
		id = r.queue(allowed(r.all(g, "g", "back")))
		r.asks(id, second)
		r.wantSome("back/g/one/fine")
		r.insert(good)
		r.until(id, job.Done)
		r.wantNew(before, below("back", "g/one/both", "g/one/fine", "g/one/a", "g/one/b"))
		r.says(id, "“back/g/one/bad” could not be restored: T001 cannot be read there, and there is no other place to read it from.",
			"“back/g/one/wrong” could not be restored: T001 does not have what was written to it, and there is no other place",
			"4 files were restored", "2 could not be read.", "T001 stays marked as damaged.")
		check()
		r.stays(damaged)
	})
}

// The damaged tape is the last one for a file that a good one has but cannot give, and only after a
// confirmation. Without it, the log says where the file may still be.
func TestGoodTapeFails(t *testing.T) {
	t.Parallel()
	for _, allow := range []bool{false, true} {
		t.Run(fmt.Sprint(allow), func(t *testing.T) {
			with(t, func(t *testing.T, r *rig) {
				r.put("g/one/large", 100_000)
				r.put("g/one/other", 100_000)
				g := r.collect("g")
				r.scan()
				write := func(h *hand) { h.files("g/one/large", "g/one/other") }
				old, damaged := r.tape(g, 1, 1, write)
				good, number := r.tape(g, 1, 2, write)
				r.damage(damaged)
				r.must(good.MakeUnreadable("g/one/large", 100))
				before := r.tree()
				r.insert(good)
				params := r.all(g, "g", "back")
				if allow {
					params = allowed(params)
				}
				if got := numbers(r.plan(params).Tapes); got != number+":2" {
					t.Errorf("the plan reads %s", got)
				}
				id := r.queue(params)
				if !allow {
					r.until(id, job.Done)
					r.wantNew(before, below("back", "g/one/other"))
					r.says(id, "“back/g/one/large” could not be restored: T101 cannot be read there. Only a tape that is marked as damaged may still have it.")
					return
				}
				r.asks(id, damaged)
				r.restart() // the tape is still the right one after it
				r.insert(old)
				r.until(id, job.Done)
				r.wantNew(before, below("back", "g/one/large", "g/one/other"))
				r.stays(damaged)
			})
		})
	}
}

// A damaged tape that LTFS cannot open does not hold up a job, whatever the reason is, and does not make it ask
// again and again. If nothing came back, the job has failed.
func TestDamagedTapeCannotBeOpened(t *testing.T) {
	t.Parallel()
	for name, set := range map[string]func(*jobtest.ReadOnly){
		"media":  func(g *jobtest.ReadOnly) { g.MountError = tape.ErrMedia },
		"volume": func(g *jobtest.ReadOnly) { g.MountError = tape.ErrNoVolume },
		"other":  func(g *jobtest.ReadOnly) { g.MountError = errors.New("ltfs: exit status 1") },
		"list":   func(g *jobtest.ReadOnly) { g.ListError = tape.ErrMedia },
	} {
		for _, more := range []bool{false, true} {
			t.Run(fmt.Sprint(name, more), func(t *testing.T) {
				with(t, func(t *testing.T, r *rig) {
					r.put("g/one/large", 100_000)
					r.put("g/one/other", 100_000)
					g := r.collect("g")
					r.scan()
					old, damaged := r.tape(g, 1, 1, func(h *hand) { h.files("g/one/large") })
					good, _ := r.tape(g, 2, 1, func(h *hand) { h.files("g/one/other") })
					r.damage(damaged)
					before := r.tree()
					want, params := map[string]string(nil), object{"files": r.selected("g/one/large"), "to": r.path("back")}
					end := job.Failed
					if more {
						want, params, end = below("back", "g/one/other"), r.all(g, "g", "back"), job.Done
						r.insert(good)
					}
					id := r.queue(allowed(params))
					r.asks(id, damaged)
					r.drive.Lock()
					set(r.drive)
					r.drive.Unlock()
					r.insert(old)
					r.until(id, end)
					r.wantNew(before, want)
					r.says(id, "The drive cannot read T001, which is marked as damaged.", "“back/g/one/large” could not be restored: T001 cannot be read")
					r.stays(damaged)
				})
			})
		}
	}
}

// A damaged tape that needs a repair is asked for with its tab closed, once. If LTFS still wants to repair it, the
// job goes on without it.
func TestDamagedTapeThatNeedsARepair(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.put("g/one/large", 100_000)
		g := r.collect("g")
		r.scan()
		old, damaged := r.tape(g, 1, 1, func(h *hand) { h.files("g/one/large") })
		r.damage(damaged)
		r.drive.MountError = tape.ErrNeedsRepair
		r.insert(old)
		id := r.queue(allowed(object{"files": r.selected("g/one/large"), "to": r.path("back")}))
		r.asks(id, damaged)
		r.says(id, "close its write-protect tab")
		r.insert(nil)
		r.must(old.SetWriteProtected(true))
		r.insert(old)
		r.until(id, job.Failed)
	})
}

// A tape that is marked while the job waits gives everything to a good one that the good one has, and is still read
// for the rest. Without the confirmation, the rest is lost.
func TestMarkedWhileTheJobWaits(t *testing.T) {
	t.Parallel()
	for _, allow := range []bool{false, true} {
		t.Run(fmt.Sprint(allow), func(t *testing.T) {
			with(t, func(t *testing.T, r *rig) {
				r.put("g/one/both", 100_000)
				r.put("g/one/only", 100_000)
				g := r.collect("g")
				r.scan()
				old, first := r.tape(g, 1, 1, func(h *hand) { h.files("g/one/both", "g/one/only") })
				good, _ := r.tape(g, 1, 2, func(h *hand) { h.files("g/one/both") })
				r.must(old.Corrupt("g/one/both", 10)) // nobody may notice
				before := r.tree()
				params := r.all(g, "g", "back")
				if allow {
					params = allowed(params)
				}
				id := r.queue(params)
				r.asks(id, first)
				r.damage(first)
				r.wait(time.Minute)
				r.insert(good)
				if !allow {
					r.until(id, job.Done)
					r.wantNew(before, below("back", "g/one/both"))
					return
				}
				r.asks(id, first)
				if strings.Contains(r.lines(id), "could not be restored") {
					t.Errorf("a file is lost although a tape has it:\n%s", r.lines(id))
				}
				r.insert(old)
				r.until(id, job.Done)
				r.wantNew(before, below("back", "g/one/both", "g/one/only"))
				if r.drive.Wrong != 0 {
					t.Errorf("%d files were read from the damaged tape that a good one has", r.drive.Wrong)
				}
				r.stays(first)
			})
		})
	}
}

// If the last version is only on a damaged tape and cannot be read there, the one comes back that would have
// come back without this tape. Somebody who has chosen a version gets no other one.
func TestOlderVersionInPlaceOfADamagedOne(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.write("g/one/a", noise("first", 50_000), day)
		r.write("g/one/b", nil, day)
		g := r.collect("g")
		r.scan()
		good, number := r.tape(g, 1, 1, func(h *hand) { h.files("g/one/a", "g/one/b") })
		r.write("g/one/a", noise("second", 60_000), day.Add(48*time.Hour))
		r.write("g/one/b", noise("not empty any more", 40_000), day.Add(48*time.Hour))
		r.scan()
		old, damaged := r.tape(g, 2, 1, func(h *hand) { h.files("g/one/a", "g/one/b") })
		r.must(old.Corrupt("g/one/a", 30_000))
		r.must(old.MakeUnreadable("g/one/b", 10))
		r.damage(damaged)

		r.insert(old)
		id := r.queue(allowed(r.all(g, "g", "back")))
		r.asks(id, number)
		r.insert(good)
		r.until(id, job.Done)
		if got := r.content("back/g/one/a"); string(got) != string(noise("first", 50_000)) {
			t.Error("the version of the good tape has not come back")
		}
		if got := r.content("back/g/one/b"); len(got) != 0 {
			t.Error("the empty version has not come back")
		}
		r.says(id, "“back/g/one/a” comes back in an older version, of 2019-05-04, because T002 does not have what was written to it.",
			"2 of them came back in an older version, because the last one could not be read.")
		if p := r.get(id).Progress; p.Done != p.Total || p.Total.Bytes != 50_000 {
			t.Errorf("the job ends with %+v of %+v", p.Done, p.Total)
		}

		r.insert(old)
		id = r.queue(allowed(object{"files": r.selected("g/one/a"), "to": r.path("chosen")}))
		r.until(id, job.Failed)
		if _, there := r.tree()["chosen/g/one/a"]; there {
			t.Error("another version came back than the one that was chosen")
		}
	})
}

// A part that a good tape has comes from there, and the damaged one gives only the other.
func TestPartsOnADamagedTape(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.put("g/one/huge", 500_000)
		g := r.collect("g")
		r.scan()
		old, damaged := r.tape(g, 1, 1, func(h *hand) {
			h.part("g/one/huge", 0, 250_000)
			h.part("g/one/huge", 250_000, 500_000)
		})
		r.must(old.Corrupt("g/one/huge.part-0", 10))
		good, number := r.tape(g, 1, 2, func(h *hand) { h.part("g/one/huge", 0, 250_000) })
		r.damage(damaged)
		before := r.tree()
		r.refused(object{"files": r.selected("g/one/huge")}, damaged)
		for _, params := range []object{{"files": r.selected("g/one/huge")}, r.all(g, "g", "back")} {
			if got := numbers(r.plan(allowed(params)).Tapes); got != number+":1 "+damaged+":1" {
				t.Errorf("the plan reads %s", got)
			}
		}
		r.insert(old)
		id := r.queue(allowed(object{"files": r.selected("g/one/huge"), "to": r.path("back")}))
		r.asks(id, number)
		r.insert(good)
		r.until(id, job.Done)
		r.wantNew(before, below("back", "g/one/huge"))
	})
}

// A confirmation is only about damaged tapes. A tape that is lost, destroyed, replaced or retired is not read.
func TestOtherTapesStayOut(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.put("g/one/large", 100_000)
		g := r.collect("g")
		r.scan()
		write := func(h *hand) { h.files("g/one/large") }
		_, a := r.tape(g, 1, 1, write)
		params := allowed(object{"files": r.selected("g/one/large"), "to": r.path("back")})
		r.change(func(tx *library.Tx) error { return tx.Lose(a) })
		r.refused(params)
		r.change(func(tx *library.Tx) error { return errors.Join(tx.Find(a), tx.Damage(a)) })
		id := r.queue(params)
		r.asks(id, a)
		// It is gone while the job waits for it.
		r.change(func(tx *library.Tx) error { return tx.Destroy(a) })
		r.until(id, job.Failed)
		r.says(id, "its tape does not count any more")
		r.refused(params)
	})
}

// A folder as it was on a date comes back from a damaged tape of snapshots, with a confirmation.
func TestAsOfFromADamagedTape(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		c, all := r.versions()
		check := r.untouched(c.tape)
		r.damage(c.made.ID)
		first := all[0]
		r.refused(r.folderOf("d", first.at), c.made.ID)
		p := r.plan(allowed(r.folderOf("d", first.at)))
		if p.Files != int64(len(first.tree)) || p.OnNoTape != 0 || numbers(p.Tapes) != fmt.Sprintf("%s:%d", c.made.ID, len(first.tree)) {
			t.Errorf("the plan has %d of %d files, %d on no tape, from %s", p.Files, len(first.tree), p.OnNoTape, numbers(p.Tapes))
		}
		r.insert(c.tape)
		for _, s := range all {
			params := allowed(r.folderOf("d", s.at))
			params["to"] = r.path("back")
			r.until(r.queue(params), job.Done)
			r.wantBack(s.name, "back", s.tree)
		}
		check()

		// One bad spot costs one file, and no other version of it comes in.
		r.must(c.tape.MakeUnreadable("d/notes/plan.txt.1", 100))
		params := allowed(r.folderOf("d", first.at))
		params["to"] = r.path("back")
		id := r.queue(params)
		r.until(id, job.Done)
		delete(first.tree, "d/notes/plan.txt")
		r.wantBack("after the damage", "back", first.tree)
		r.says(id, "“back/d/notes/plan.txt” could not be restored: T001 cannot be read there")
		r.stays(c.made.ID)
	})
}

// A crash at any moment of a restore from a damaged tape does not lose what is allowed.
func TestInterruptedWithADamagedTape(t *testing.T) {
	t.Parallel()
	for _, moment := range []string{"listed", "hand", "ready", "named"} {
		t.Run(moment, func(t *testing.T) {
			with(t, func(t *testing.T, r *rig) {
				r.put("g/one/large", 100_000)
				r.put("g/one/bad", 100_000)
				g := r.collect("g")
				r.scan()
				var old *fake.Tape
				old, damaged := r.tape(g, 1, 1, func(h *hand) { h.files("g/one/large", "g/one/bad") })
				r.must(old.MakeUnreadable("g/one/bad", 10))
				r.damage(damaged)
				before := r.tree()
				r.insert(old)
				happened := make(chan func(), 1)
				r.onReached(func(ctx context.Context, m string) error {
					if m != moment {
						return nil
					}
					r.onReached(nil)
					happened <- r.crash()
					<-ctx.Done()
					return ctx.Err()
				})
				id := r.queue(allowed(r.all(g, "g", "back")))
				(<-happened)()
				r.until(id, job.Done)
				r.wantNew(before, below("back", "g/one/large"))
				r.stays(damaged)
			})
		})
	}
}
