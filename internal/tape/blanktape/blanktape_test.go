package blanktape_test

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/blanktape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

func TestBlankTapeIsUsedAtOnce(t *testing.T) {
	t.Parallel()
	with(t, func(t *testing.T, r *rig) {
		id := r.queue("uses")
		j := r.want(id, "waiting blank_tape")
		if j.Wait.Generation != 5 || j.Steps[0].Detail != "Insert a blank LTO-5 tape. It becomes T900." {
			t.Errorf("the job waits for %+v: %s", j.Wait, j.Steps[0].Detail)
		}
		blank := r.add(fake.TapeOptions{})
		r.insert(blank)
		r.want(id, "done")
		r.used(blank)
	})
}

// Every tape that is not blank and is worth no question comes out as it went in. A tape of the
// catalog stays in the drive until somebody ejects it (the decision of the owner of 2026-12-21);
// every other one is ejected.
func TestTapesThatAreEjected(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		make   func(r *rig) *fake.Tape
		says   string // what the job tells the user
		number string
	}{
		{"write-protected", func(r *rig) *fake.Tape {
			tp := r.foreign("protected", "a")
			r.must(tp.SetWriteProtected(true))
			return tp
		}, "The tape “BACKUP” is not blank, and it is write-protected.", ""},
		{"blank and write-protected", func(r *rig) *fake.Tape { return r.add(fake.TapeOptions{WriteProtected: true}) }, "write-protected", ""},
		{"of a newer generation", func(r *rig) *fake.Tape { return r.add(fake.TapeOptions{Generation: 7, Content: tape.ContentVolume}) }, "LTO-7", ""},
		{"blank of a newer generation", func(r *rig) *fake.Tape { return r.add(fake.TapeOptions{Generation: 7}) }, "LTO-7", ""},
		{"too old to write", func(r *rig) *fake.Tape { return r.add(fake.TapeOptions{Generation: 3, Content: tape.ContentOther}) }, "LTO-3", ""},
		{"of the catalog", func(r *rig) *fake.Tape { tp, _ := r.ours("ours"); return tp }, "This is T001, and the catalog counts on it.", "T001"},
		{"lost", func(r *rig) *fake.Tape { return r.marked((*library.Tx).Lose) }, "This is T001, which is marked as lost. Mark it as found", "T001"},
		{"damaged", func(r *rig) *fake.Tape { return r.marked((*library.Tx).Damage) }, "This is T001, which is marked as damaged.", "T001"},
		{"damaged, without an end of data", func(r *rig) *fake.Tape {
			return r.losesEnd(r.marked(func(tx *library.Tx, number string) error {
				return errors.Join(tx.SetUnlisted(number, true), tx.NoEnd(number)) // something on it has counted
			}))
		}, "This is T001, which is marked as damaged.", "T001"},
		{"damaged, and only its label can be read", func(r *rig) *fake.Tape {
			return r.onlyLabel(r.marked(func(tx *library.Tx, number string) error {
				return errors.Join(tx.SetUnlisted(number, true), tx.NoEnd(number))
			}))
		}, "This is T001, which is marked as damaged.", "T001"},
		{"of the catalog, and only its label can be read", func(r *rig) *fake.Tape {
			tp, _ := r.ours("ours")
			return r.onlyLabel(tp)
		}, "This is T001, and the catalog counts on it.", "T001"},
		{"of the catalog, erased by somebody else", func(r *rig) *fake.Tape {
			tp, _ := r.ours("ours")
			r.eraseElsewhere(tp)
			return tp
		}, "This cartridge is T001, and the catalog still counts on it, although it is blank.", "T001"},
		{"with an unreadable chip", func(r *rig) *fake.Tape {
			r.drive.set(func() {
				r.drive.answer = func(s *tape.Status) {
					if s.Tape != nil {
						s.Tape.Cartridge = ""
					}
				}
			})
			return r.foreign("no-chip", "a")
		}, "", ""},
		{"with unknown content", func(r *rig) *fake.Tape {
			r.drive.set(func() {
				r.drive.answer = func(s *tape.Status) {
					if s.Tape != nil {
						s.Tape.Content, s.Tape.Volume = tape.ContentUnknown, tape.VolumeInfo{}
					}
				}
			})
			return r.foreign("unknown", "a")
		}, "", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			with(t, func(t *testing.T, r *rig) {
				tp := tt.make(r)
				check := r.unchanged(tp)
				r.insert(tp)
				r.wantAsks(tp, false) // before there is a job
				check()
				r.must(r.drive.PullOut())
				r.wait(settled)
				id := r.queue("uses")
				r.insert(tp)
				j := r.want(id, "waiting blank_tape")
				detail := j.Steps[0].Detail
				stays := tt.number != ""
				went := "It was ejected, and nothing was written to it."
				if stays {
					went = "It was left in the drive, and nothing was written to it."
				}
				if !strings.Contains(detail, tt.says) || !strings.Contains(detail, went+" Insert a blank LTO-5 tape.") {
					t.Errorf("the job says %q, want %q", detail, tt.says)
				}
				if j.Wait.WrongTape == "" && tt.name != "with an unreadable chip" || j.Wait.WrongNumber != tt.number {
					t.Errorf("the wrong tape is %q with the number %q, want %q", j.Wait.WrongTape, j.Wait.WrongNumber, tt.number)
				}
				r.wait(time.Minute) // the job does not look at it again and again
				r.wantEjected(tp, !stays)
				check()
				ejectNow := func() {
					if stays {
						r.must(r.drive.Eject())
						r.wait(settled)
					}
				}
				// The same one again changes nothing, and a blank one is taken.
				ejectNow()
				r.insert(tp)
				check()
				ejectNow()
				r.drive.set(func() { r.drive.answer = nil })
				blank := r.add(fake.TapeOptions{})
				r.insert(blank)
				r.want(id, "done")
				r.used(blank)
				check()
			})
		})
	}
}

// wantAsks compares what Asks says about the tape in the drive with what the job does.
func (r *rig) wantAsks(tp *fake.Tape, want bool) {
	r.t.Helper()
	status, err := r.drive.Status(r.t.Context())
	r.must(err)
	got, err := r.finder.Asks(r.t.Context(), *status.Tape, r.drive.Info())
	if err != nil || got != want {
		r.t.Errorf("a job would ask about the tape %s: %t, %v, want %t", tp.ID(), got, err, want)
	}
}

// marked is a tape of the library that somebody has marked.
func (r *rig) marked(as func(t *library.Tx, id string) error) *fake.Tape {
	r.t.Helper()
	tp, made := r.ours("ours")
	r.must(r.library.Change(r.t.Context(), func(t *library.Tx) error { return as(t, made.ID) }))
	return tp
}

func (r *rig) eraseElsewhere(tp *fake.Tape) {
	r.t.Helper()
	ctx := r.t.Context()
	r.must(r.other.Insert(tp))
	r.must(r.other.Load(ctx))
	status, err := r.other.Status(ctx)
	r.must(err)
	r.must(r.other.Erase(ctx, status.Tape.Cartridge))
	r.must(r.other.Eject())
	r.must(r.other.TakeOut())
}

// What the question says, and that only the exact word erases the tape.
func TestTapesThatAreAskedAbout(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name    string
		make    func(r *rig) *fake.Tape
		says    string
		found   *blanktape.Found
		archive *blanktape.Archive
		known   *blanktape.Known
		noEnd   bool
	}{
		{name: "a volume of another program",
			make:  func(r *rig) *fake.Tape { return r.foreign("backups", "2016/a", "2017/b/c", "2016/d", "notes") },
			says:  "The tape “BACKUP” is not blank. It is not in the catalog. Type ERASE to erase it and use it, or insert a blank LTO-5 tape instead.",
			found: &blanktape.Found{Files: 4, Bytes: 52, Folders: []string{"2016", "2017"}}},
		{name: "data without LTFS",
			make: func(r *rig) *fake.Tape { return r.add(fake.TapeOptions{Content: tape.ContentOther}) },
			says: "is not blank. It is not in the catalog."},
		{name: "a volume that cannot be read without a repair",
			make: func(r *rig) *fake.Tape { r.drive.mount = tape.ErrNeedsRepair; return r.foreign("broken", "a") },
			says: "is not blank. It is not in the catalog."},
		{name: "a tape of another tapeshelf",
			make:    func(r *rig) *fake.Tape { return r.foreign("theirs", "Films/a.mkv", "_tapeshelf/tape.json") },
			says:    "It is not in this catalog, but tapeshelf has written it.",
			found:   &blanktape.Found{Files: 1, Bytes: 13, Folders: []string{"Films"}},
			archive: &blanktape.Archive{}},
		{name: "a tape that was marked as destroyed",
			make:  func(r *rig) *fake.Tape { return r.marked((*library.Tx).Destroy) },
			says:  "It was T001, which is marked as destroyed.",
			found: &blanktape.Found{Files: 1, Bytes: 13},
			known: &blanktape.Known{Tape: "T001", Condition: library.Destroyed}},
		{name: "a tape that was retired",
			make:  func(r *rig) *fake.Tape { return r.marked((*library.Tx).Retire) },
			says:  "It was T001, which is marked as retired.",
			found: &blanktape.Found{Files: 1, Bytes: 13},
			known: &blanktape.Known{Tape: "T001", Condition: library.Retired}},
		{name: "a volume of another program without an end of data",
			make:  func(r *rig) *fake.Tape { return r.losesEnd(r.foreign("backups", "2016/a")) },
			says:  "It is not in the catalog. " + blanktape.NoEnd + " Type ERASE to erase it and use it, or insert",
			found: &blanktape.Found{Files: 1, Bytes: 13, Folders: []string{"2016"}}, noEnd: true},
		{name: "one of which the drive does not know it before LTFS has looked",
			make: func(r *rig) *fake.Tape {
				r.drive.mount = tape.ErrNoEnd
				r.drive.answer = func(s *tape.Status) {
					if s.Tape != nil && s.Tape.Content == tape.ContentVolume && s.Tape.End == tape.EndMissing {
						in := *s.Tape
						in.End = tape.EndUnknown
						s.Tape = &in
					}
				}
				return r.losesEnd(r.foreign("backups", "2016/a"))
			},
			says:  "It is not in the catalog. " + blanktape.NoEnd,
			found: &blanktape.Found{Files: 1, Bytes: 13, Folders: []string{"2016"}}, noEnd: true},
		{name: "a tape of another tapeshelf without an end of data",
			make:    func(r *rig) *fake.Tape { return r.losesEnd(r.foreign("theirs", "Films/a.mkv", "_tapeshelf/tape.json")) },
			says:    "tapeshelf has written it. " + blanktape.NoEnd,
			found:   &blanktape.Found{Files: 1, Bytes: 13, Folders: []string{"Films"}},
			archive: &blanktape.Archive{}, noEnd: true},
		{name: "a tape that a job has left without an end of data",
			make: func(r *rig) *fake.Tape {
				return r.losesEnd(r.marked(func(tx *library.Tx, number string) error { return tx.NoEnd(number) }))
			},
			says:  "It was T001, which is marked as retired. " + blanktape.NoEnd,
			found: &blanktape.Found{Files: 1, Bytes: 13},
			known: &blanktape.Known{Tape: "T001", Condition: library.Retired}, noEnd: true},
		{name: "the same one, and only its label can be read",
			make: func(r *rig) *fake.Tape {
				return r.onlyLabel(r.marked(func(tx *library.Tx, number string) error { return tx.NoEnd(number) }))
			},
			says:  "It was T001, which is marked as retired. " + blanktape.NoEnd,
			known: &blanktape.Known{Tape: "T001", Condition: library.Retired}, noEnd: true},
		{name: "a volume of another program, of which only the label can be read",
			make:  func(r *rig) *fake.Tape { return r.onlyLabel(r.foreign("backups", "2016/a")) },
			says:  "It is not in the catalog. " + blanktape.NoEnd,
			noEnd: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			with(t, func(t *testing.T, r *rig) {
				r.must(r.library.SetBlankTapes(t.Context(), 3))
				tp := tt.make(r)
				counted := r.blankTapes()
				check := r.unchanged(tp)
				id := r.queue("uses")
				r.insert(tp)
				q, p := r.question(id)
				j := r.get(id)
				if detail := j.Steps[0].Detail; !strings.Contains(detail, tt.says) {
					t.Errorf("the job says %q, want %q", detail, tt.says)
				}
				if q.NoEnd != tt.noEnd || strings.Contains(j.Steps[0].Detail, blanktape.NoEnd) != tt.noEnd {
					t.Errorf("the question says that the end is missing: %v, want %v", q.NoEnd, tt.noEnd)
				}
				if !reflect.DeepEqual(q.Found, tt.found) || !reflect.DeepEqual(q.Archive, tt.archive) || !reflect.DeepEqual(q.Known, tt.known) {
					t.Errorf("the question has %+v, %+v, %+v", q.Found, q.Archive, q.Known)
				}
				r.wantEjected(tp, false)
				r.wantAsks(tp, true)
				for _, word := range []string{"", "erase", "Erase", "ERASE ", " ERASE", "ERASED", "yes"} {
					r.wantRefused(r.answer(p, word), fault.ConfirmRequired)
				}
				r.wait(time.Hour) // nobody answers
				check()

				r.allow(tp, p)
				r.wait(settled)
				r.want(id, "done")
				r.used(tp)
				if len(r.drive.erased) != 1 {
					t.Errorf("it was erased %d times", len(r.drive.erased))
				}
				if log := r.log(id); !strings.Contains(log, "because the user has typed ERASE") || !strings.Contains(log, q.Cartridge) {
					t.Errorf("the log is\n%s", log)
				}
				if stored := r.problem(p); stored.ResolvedAt == nil || stored.Action != blanktape.ActionErase {
					t.Errorf("the problem is %+v", stored)
				}
				want := counted
				if tt.known != nil {
					want++ // and the job, which is not one that archives, does not take it
				}
				if got := r.blankTapes(); got != want {
					t.Errorf("there are %d blank tapes, want %d", got, want)
				}
				// The answer again, about what is the tape of the job now.
				check = r.unchanged(tp)
				r.wantRefused(r.answer(p, blanktape.Word), fault.Conflict)
				r.wait(settled)
				check()
			})
		})
	}
}

func (r *rig) blankTapes() int {
	r.t.Helper()
	n, err := r.library.BlankTapes(r.t.Context())
	r.must(err)
	if n.Count == nil {
		return -1
	}
	return *n.Count
}

// asked is a rig with a job that asks about a tape.
func asked(t *testing.T, f func(t *testing.T, r *rig, id, p int64, tp *fake.Tape)) {
	t.Helper()
	with(t, func(t *testing.T, r *rig) {
		tp := r.foreign("first", "a")
		id := r.queue("uses")
		r.insert(tp)
		_, p := r.question(id)
		f(t, r, id, p, tp)
	})
}

// Whatever happens between the question and the answer, an old answer does nothing.
func TestAnswersThatComeTooLate(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		do   func(r *rig, id int64, tp *fake.Tape)
		then string // the state of the job
	}{
		{"the tape is ejected", func(r *rig, _ int64, _ *fake.Tape) { r.must(r.registry.Eject(r.t.Context(), serial)) }, "waiting blank_tape"},
		{"and is inserted again", func(r *rig, _ int64, tp *fake.Tape) {
			r.must(r.registry.Eject(r.t.Context(), serial))
			r.insert(tp)
		}, "waiting decision"},
		{"another one is inserted", func(r *rig, _ int64, _ *fake.Tape) {
			r.must(r.registry.Eject(r.t.Context(), serial))
			r.insert(r.foreign("second", "b"))
		}, "waiting decision"},
		{"it is exchanged faster than the server looks", func(r *rig, _ int64, _ *fake.Tape) { r.exchange(r.foreign("second", "b")) }, "waiting decision"},
		{"the same one is put back faster than the server looks", func(r *rig, _ int64, tp *fake.Tape) { r.exchange(tp) }, "waiting decision"},
		{"the power is cut", func(r *rig, _ int64, _ *fake.Tape) { r.drive.PowerOff(); r.wait(settled); r.drive.PowerOn() }, "waiting decision"},
		{"the drive is gone", func(r *rig, _ int64, _ *fake.Tape) { r.drive.PowerOff() }, ""},
		{"the server starts again", func(r *rig, _ int64, _ *fake.Tape) { r.stop(); r.start() }, "waiting decision"},
		{"the job is skipped", func(r *rig, id int64, _ *fake.Tape) {
			_, err := r.engine.Skip(r.t.Context(), id)
			r.must(err)
		}, ""},
		{"the job is paused", func(r *rig, id int64, _ *fake.Tape) {
			_, err := r.engine.Pause(r.t.Context(), id)
			r.must(err)
		}, "paused"},
		{"the job is cancelled", func(r *rig, id int64, _ *fake.Tape) {
			_, err := r.engine.Cancel(r.t.Context(), id)
			r.must(err)
		}, "cancelled"},
	} {
		// The answer comes at once, and when the server has noticed everything.
		for _, later := range []time.Duration{0, settled} {
			t.Run(fmt.Sprint(tt.name, " ", later), func(t *testing.T) {
				t.Parallel()
				asked(t, func(t *testing.T, r *rig, id, p int64, tp *fake.Tape) {
					check := r.unchanged(tp)
					tt.do(r, id, tp)
					if later > 0 {
						r.wait(later)
					}
					if err := r.answer(p, blanktape.Word); err == nil {
						// The server could not know it yet. The job finds out, as nothing is allowed here.
						if later > 0 {
							t.Error("the answer was accepted")
						}
					}
					r.wait(settled)
					check()
					if tt.then != "" {
						r.want(id, tt.then)
					}
					if r.problem(p).ResolvedAt == nil && tt.name != "the drive is gone" {
						t.Error("the old question is still open")
					}
					if len(r.drive.erased) > 0 {
						t.Errorf("%v was erased", r.drive.erased)
					}
				})
			})
		}
	}
}

// Two tabs send the answer at the same moment, and somebody sends it again.
func TestOnlyOneAnswerCounts(t *testing.T) {
	t.Parallel()
	asked(t, func(t *testing.T, r *rig, id, p int64, tp *fake.Tape) {
		r.drive.set(func() { r.drive.allowed[tp.ID()] = true })
		errs := make([]error, 8)
		var all sync.WaitGroup
		for i := range errs {
			all.Go(func() { errs[i] = r.answer(p, blanktape.Word) })
		}
		all.Wait()
		accepted := 0
		for _, err := range errs {
			if err == nil {
				accepted++
				continue
			}
			r.wantRefused(err, fault.Conflict)
		}
		r.wait(settled)
		r.want(id, "done")
		if accepted != 1 || len(r.drive.erased) != 1 || len(r.drive.formats) != 1 {
			t.Errorf("%d answers were accepted, and the tape was erased %d times and formatted %d times", accepted, len(r.drive.erased), len(r.drive.formats))
		}
	})
}

// counts changes the tape of the library, also in a way that nobody can do today.
func (r *rig) counts(as library.Condition) error {
	ctx := r.t.Context()
	return r.store.WriteTx(ctx, func(q *gen.Queries) error {
		rows, err := q.ListTapes(ctx)
		if err != nil {
			return err
		}
		row := rows[0]
		return q.SetTape(ctx, gen.SetTapeParams{ID: row.ID, Copy: row.Copy, Condition: string(as), Place: row.Place, Version: row.Version + 1})
	})
}

// Days can lie between the question and the answer. If more would be lost by then than the question has said, the
// answer erases nothing, and the job asks again with what is so now.
func TestMoreIsLostThanTheQuestionHasSaid(t *testing.T) {
	t.Parallel()
	with(t, func(t *testing.T, r *rig) {
		tp := r.marked((*library.Tx).Destroy)
		check := r.unchanged(tp)
		id := r.queue("uses")
		r.insert(tp)
		q, first := r.question(id)
		if q.Known == nil || q.Known.Unknown || q.Again {
			t.Fatalf("the first question is %+v with %+v", q, q.Known)
		}
		r.must(r.library.Change(t.Context(), func(t *library.Tx) error { return t.SetUnlisted("T001", true) }))
		r.must(r.answer(first, blanktape.Word))
		r.wait(settled)
		check()
		q, second := r.question(id)
		if second == first || !q.Known.Unknown || !q.Again || !strings.Contains(q.Text(), blanktape.MoreLost) || len(r.drive.erased) > 0 {
			t.Errorf("the second question is %+v with %+v, after %v was erased", q, q.Known, r.drive.erased)
		}
		if log := r.log(id); !strings.Contains(log, "More would be lost with the tape now than the question has said, so nothing was erased.") {
			t.Errorf("the log is\n%s", log)
		}
		r.allow(tp, second)
		r.wait(settled)
		r.want(id, "done")
	})
}

// The library is asked again with the answer: somebody can need the tape after all.
func TestTapeThatCountsAgain(t *testing.T) {
	t.Parallel()
	with(t, func(t *testing.T, r *rig) {
		tp := r.marked((*library.Tx).Destroy)
		check := r.unchanged(tp)
		id := r.queue("uses")
		r.insert(tp)
		_, p := r.question(id)
		r.must(r.counts(library.OK))
		r.wantRefused(r.answer(p, blanktape.Word), fault.Conflict)
		check()

		// And once more by the job, if it happens after the answer.
		r.must(r.counts(library.Destroyed))
		var once sync.Once
		r.drive.set(func() {
			r.drive.onStatus = func() {
				// The first look of the job at the drive comes before it asks the library.
				working := false
				r.drive.set(func() { working = r.drive.inStep })
				if working {
					once.Do(func() {
						if err := r.counts(library.OK); err != nil {
							t.Error(err)
						}
					})
				}
			}
		})
		r.must(r.answer(p, blanktape.Word))
		r.wait(settled)
		r.want(id, "waiting blank_tape")
		r.wantEjected(tp, false) // it counts again, so it stays as a tape of the catalog does
		check()
	})
}

// After the answer, the tape is exchanged right before every single look of the server at
// the drive. Nobody has allowed to erase the second tape, so the guard fails the test if
// that happens.
func TestTapeIsExchangedAfterTheAnswer(t *testing.T) {
	t.Parallel()
	for n := 1; ; n++ {
		reached := false
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			asked(t, func(t *testing.T, r *rig, id, p int64, tp *fake.Tape) {
				second := r.foreign("second", "b")
				check := r.unchanged(second)
				looks := 0
				r.drive.set(func() {
					r.drive.allowed[tp.ID()] = true
					r.drive.onStatus = func() {
						if looks++; looks == n {
							reached = true
							r.exchange(second)
						}
					}
				})
				r.must(r.answer(p, blanktape.Word))
				r.wait(settled)
				check()
				r.drive.set(func() { r.drive.onStatus = nil })
				r.wait(settled)
				check()
				// The question is about the second one now, unless the job was done before.
				if j := r.get(id); j.State != job.Done {
					if q, _ := r.question(id); q.Cartridge == "" || q.Found == nil {
						t.Errorf("the question is %+v", q)
					}
				}
			})
		})
		if !reached || t.Failed() {
			if n < 5 {
				t.Errorf("the server looks at the drive only %d times", n-1)
			}
			return
		}
		if n > 30 {
			return // the job is over long before that
		}
	}
}

// The registry knows that the tape was out, but the job has not noticed it yet.
func TestAnswerAfterTheStay(t *testing.T) {
	t.Parallel()
	asked(t, func(t *testing.T, r *rig, id, p int64, tp *fake.Tape) {
		check, q := r.unchanged(tp), must(r.registry.Get(serial)).Loaded.Stay
		var answered bool
		var err error
		r.drive.set(func() {
			r.drive.afterGet = func(inStep bool) {
				if d := must(r.registry.Get(serial)); !answered && !inStep && d.Loaded != nil && d.Loaded.Stay != "" && d.Loaded.Stay != q {
					answered = true
					err = r.answer(p, blanktape.Word)
				}
			}
		})
		r.exchange(tp)
		// The registry sees the tape only when it is ready again.
		r.must(r.registry.Use(t.Context(), serial, 0, func(d tape.Drive) error { return d.Load(t.Context()) }))
		r.wait(settled)
		r.wantRefused(err, fault.WrongTape)
		check()
		if _, again := r.question(id); again == p {
			t.Error("the old question is still open")
		}
	})
}

// After the answer, the tape itself is taken out and put back at once, between the two looks
// of the job. Its stay is over then, so the answer is not worth anything any more.
func TestTapeIsPutBackAfterTheAnswer(t *testing.T) {
	t.Parallel()
	for _, out := range []bool{false, true} {
		t.Run(fmt.Sprintf("out %v", out), func(t *testing.T) {
			t.Parallel()
			asked(t, func(t *testing.T, r *rig, id, p int64, tp *fake.Tape) {
				check, looks := r.unchanged(tp), 0
				r.drive.set(func() {
					r.drive.allowed[tp.ID()] = !out
					r.drive.afterGet = func(inStep bool) {
						if inStep && len(r.drive.erased) == 0 {
							if looks++; looks == 1 && out {
								r.exchange(tp)
							}
						}
					}
				})
				r.must(r.answer(p, blanktape.Word))
				r.wait(settled)
				if out {
					check()
					if _, again := r.question(id); again == p {
						t.Error("the old question is still open")
					}
					return
				}
				r.used(tp)
				if log := r.log(id); looks != 2 || strings.Contains(log, "nothing was erased") {
					t.Errorf("the job has looked %d times: %s", looks, log)
				}
			})
		})
	}
}

// The same at the last moment, when the server has checked everything. The drive itself
// compares the cartridge then.
func TestTapeIsExchangedRightBeforeTheErase(t *testing.T) {
	t.Parallel()
	asked(t, func(t *testing.T, r *rig, id, p int64, tp *fake.Tape) {
		second := r.foreign("second", "b")
		check := r.unchanged(tp, second)
		r.drive.set(func() {
			r.drive.onErase = func() error { r.exchange(second); return r.drive.Load(t.Context()) }
		})
		r.allow(tp, p)
		r.wait(settled)
		check()
		r.question(id)
		if len(r.drive.erased) > 0 {
			t.Errorf("%v was erased", r.drive.erased)
		}
	})
}

// An erase that does not end leaves a tape that is neither blank nor a volume. The job does
// not go on with it by itself: the answer has counted.
func TestInterruptedErase(t *testing.T) {
	t.Parallel()
	for name, interrupt := range map[string]func(r *rig){
		"a power cut":              func(r *rig) { r.drive.PowerOff(); r.wait(settled); r.drive.PowerOn() },
		"something else ends LTFS": func(r *rig) { r.drive.EndLTFS() },
		"the server stops": func(r *rig) {
			r.stop()
			r.drive.CrashApp()
			r.start()
		},
	} {
		t.Run(name, func(t *testing.T) {
			asked(t, func(t *testing.T, r *rig, id, p int64, tp *fake.Tape) {
				begun := make(chan struct{})
				r.drive.set(func() {
					r.drive.onErase = sync.OnceValue(func() error { close(begun); return nil })
				})
				r.allow(tp, p)
				<-begun
				r.wait(time.Second)
				interrupt(r)
				r.wait(settled)
				if got := tp.State().Content; got != tape.ContentOther {
					t.Errorf("the tape has the content %s", got)
				}
				q, again := r.question(id)
				if again == p || q.Found != nil || len(r.drive.erased) != 1 {
					t.Errorf("the question %d is %+v, and the tape was erased %d times", again, q, len(r.drive.erased))
				}
				r.wantRefused(r.answer(p, blanktape.Word), fault.Conflict)
				r.allow(tp, again)
				r.wait(settled)
				r.want(id, "done")
				r.used(tp)
			})
		})
	}
}

// What the user does with the job in the moment of the answer.
func TestJobChangesWithTheAnswer(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		do   func(r *rig, id int64) error
	}{
		{"cancel", func(r *rig, id int64) error { _, err := r.engine.Cancel(r.t.Context(), id); return err }},
		{"pause", func(r *rig, id int64) error { _, err := r.engine.Pause(r.t.Context(), id); return err }},
		{"skip", func(r *rig, id int64) error { _, err := r.engine.Skip(r.t.Context(), id); return err }},
		{"snooze", func(r *rig, id int64) error { _, err := r.engine.Snooze(r.t.Context(), id, time.Hour); return err }},
		{"eject", func(r *rig, _ int64) error { return r.registry.Eject(r.t.Context(), serial) }},
	} {
		for _, first := range []string{"answer", tt.name, "both"} {
			t.Run(tt.name+" "+first+" first", func(t *testing.T) {
				t.Parallel()
				asked(t, func(t *testing.T, r *rig, id, p int64, tp *fake.Tape) {
					check := r.unchanged(tp)
					r.drive.set(func() { r.drive.allowed[tp.ID()] = true })
					var answered, did error
					switch first {
					case "answer":
						answered = r.answer(p, blanktape.Word)
						did = tt.do(r, id)
					case "both":
						var all sync.WaitGroup
						all.Go(func() { answered = r.answer(p, blanktape.Word) })
						all.Go(func() { did = tt.do(r, id) })
						all.Wait()
					default:
						did = tt.do(r, id)
						answered = r.answer(p, blanktape.Word)
					}
					r.wait(settled)
					j := r.get(id)
					if len(r.drive.erased) == 0 {
						check()
					}
					if answered != nil && len(r.drive.erased) > 0 {
						t.Errorf("the answer was refused with %v, and the tape is erased", answered)
					}
					if r.problem(p).ResolvedAt == nil && !(tt.name == "snooze" && answered != nil) {
						t.Errorf("the question is still open, and the job is %s", j.State)
					}
					if answered == nil && did != nil && j.State != job.Done {
						t.Errorf("the answer counts, but the job is %s: %s", j.State, r.log(id))
					}
					switch {
					case did != nil:
					case tt.name == "cancel" && j.State != job.Cancelled, tt.name == "pause" && j.State != job.Paused && j.State != job.Done:
						t.Errorf("after %s, the job is %s", tt.name, j.State)
					}
				})
			})
		}
	}
}

// The reminder changes nothing about the question. A skipped job leaves the tape to the
// others: it does not ask about it again, and goes on when there is a blank one.
func TestSnoozeAndSkip(t *testing.T) {
	t.Parallel()
	asked(t, func(t *testing.T, r *rig, id, p int64, tp *fake.Tape) {
		check := r.unchanged(tp)
		_, err := r.engine.Snooze(t.Context(), id, time.Hour)
		r.must(err)
		// A moment may have passed since then.
		if j := r.want(id, "waiting decision"); j.Wait.SnoozedUntil == nil || time.Until(*j.Wait.SnoozedUntil).Round(time.Second) != time.Hour || *j.Problem != p {
			t.Errorf("the job waits with %+v", j.Wait)
		}
		r.wait(time.Hour + time.Minute)
		if j := r.want(id, "waiting decision"); j.Wait.SnoozedUntil != nil || *j.Problem != p {
			t.Errorf("after an hour, the job waits with %+v", j.Wait)
		}

		next := r.queue("next")
		_, err = r.engine.Skip(t.Context(), id)
		r.must(err)
		r.wait(time.Second)
		r.want(next, "done")
		r.wantRefused(r.answer(p, blanktape.Word), fault.Conflict)
		r.wait(settled)
		check()
		r.want(id, "waiting blank_tape")
		r.wantEjected(tp, false)
		r.must(r.registry.Eject(t.Context(), serial))
		blank := r.add(fake.TapeOptions{})
		r.insert(blank)
		r.want(id, "done")
		r.used(blank)
		check()
	})
}

// A cleaning cartridge cleans, and the job asks for its tape again.
func TestCleaningCartridgeInsteadOfATape(t *testing.T) {
	t.Parallel()
	with(t, func(t *testing.T, r *rig) {
		id := r.queue("uses")
		r.drive.RaiseAlert(tape.AlertCleanNow)
		r.wait(settled)
		cleaner := r.add(fake.TapeOptions{Cleaning: true})
		before := time.Now().Truncate(time.Second)
		r.insert(cleaner)
		r.wait(settled)
		r.want(id, "waiting blank_tape")
		d, err := r.registry.Get(serial)
		r.must(err)
		if d.CleanedAt.Before(before) || len(d.Alerts) != 0 {
			t.Errorf("the drive was cleaned at %v and has the alerts %v", d.CleanedAt, d.Alerts)
		}
		blank := r.add(fake.TapeOptions{})
		r.insert(blank)
		r.want(id, "done")
		r.used(blank)
	})
}

// A drive that cannot erase the tape gives it back.
func TestEraseFails(t *testing.T) {
	t.Parallel()
	asked(t, func(t *testing.T, r *rig, id, p int64, tp *fake.Tape) {
		r.drive.set(func() { r.drive.onErase = func() error { return tape.ErrMedia } })
		r.allow(tp, p)
		r.wait(settled)
		j := r.want(id, "waiting blank_tape")
		if detail := j.Steps[0].Detail; !strings.Contains(detail, "The drive could not erase the tape “BACKUP”") || j.Wait.WrongTape != "BACKUP" {
			t.Errorf("the job says %q and %+v", detail, j.Wait)
		}
		r.wantEjected(tp, true)
	})
}

// What the drive says after the erase counts, and not that it has not complained.
func TestTapeIsNotBlankAfterTheErase(t *testing.T) {
	t.Parallel()
	asked(t, func(t *testing.T, r *rig, id, p int64, tp *fake.Tape) {
		r.drive.set(func() {
			r.drive.onErase = func() error {
				r.drive.set(func() {
					r.drive.answer = func(s *tape.Status) {
						if s.Tape != nil {
							s.Tape.Content = tape.ContentOther
						}
					}
				})
				return nil
			}
		})
		r.allow(tp, p)
		r.wait(settled)
		if detail := r.want(id, "waiting blank_tape").Steps[0].Detail; !strings.Contains(detail, "is not blank after it was erased") {
			t.Errorf("the job says %q", detail)
		}
		if len(r.drive.formats) > 0 {
			t.Error("the tape was formatted")
		}
	})
}

// An answer is about its own job and its own drive.
func TestAnswerToSomethingElse(t *testing.T) {
	t.Parallel()
	with(t, func(t *testing.T, r *rig) {
		r.wantRefused(r.answer(1, blanktape.Word), fault.NotFound)
	})
}
