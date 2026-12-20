package archiving

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/blanktape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

// archived has a collection g with a folder and an empty file on its first tape, and one
// more folder that waits.
func (r *rig) archived() (slug string, tp *fake.Tape) {
	r.t.Helper()
	r.put("g/one/large", 150_000)
	r.put("g/one/a", 700)
	r.put("g/alone", 0)
	slug = r.collect("g")
	r.scan()
	tp = r.blank()
	r.insert(tp)
	r.until(r.queue(slug), "done")
	r.item("g/two")
	r.scan()
	return slug, tp
}

// elsewhere lets another program use a tape on a drive of its own. The tape is on the shelf
// afterwards.
func (r *rig) elsewhere(tp *fake.Tape, use func(ctx context.Context, d *fake.Drive)) {
	r.t.Helper()
	if tp.State().Drive != "" {
		if r.drive.Drive.Eject() != nil {
			r.must(r.drive.PullOut())
		} else {
			r.must(r.drive.TakeOut())
		}
	}
	other, err := r.shelf.AddDrive(fake.DriveOptions{Serial: fmt.Sprint("OTHER-", time.Now().UnixNano()), Generation: 5, Speed: fake.Instant})
	r.must(err)
	ctx := r.t.Context()
	r.must(errors.Join(other.Insert(tp), other.Load(ctx)))
	use(ctx, other)
	r.must(errors.Join(other.Eject(), other.TakeOut()))
}

// change lets another program change the files of a volume.
func (r *rig) change(tp *fake.Tape, f func(tape.Volume) error) {
	r.t.Helper()
	r.elsewhere(tp, func(ctx context.Context, d *fake.Drive) {
		v, err := d.Mount(ctx, tape.ReadWrite)
		r.must(err)
		r.must(errors.Join(f(v), v.Unmount()))
	})
}

func create(v tape.Volume, name, content string) error {
	w, err := v.Create(context.Background(), name, time.Now())
	if err != nil {
		return err
	}
	_, err = w.Write([]byte(content))
	return errors.Join(err, w.Close())
}

// Only the very volume of the registry on its own cartridge gets files. Everything else is
// ejected as it was, and the job waits.
func TestAppendsOnlyToTheRightTape(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		// prepare returns the tape that somebody inserts.
		prepare func(r *rig, own *fake.Tape) *fake.Tape
		says    string
	}{
		{"a blank tape", func(r *rig, _ *fake.Tape) *fake.Tape { return r.blank() }, "and not T001"},
		{"another volume with the same name and number", func(r *rig, own *fake.Tape) *fake.Tape {
			other, volume := r.blank(), own.State().Volume
			r.elsewhere(other, func(ctx context.Context, d *fake.Drive) {
				r.must(d.Format(ctx, tape.FormatOptions{Name: volume.Name, Barcode: volume.Barcode}))
			})
			return other
		}, "and not T001"},
		{"the same cartridge, formatted again", func(r *rig, own *fake.Tape) *fake.Tape {
			volume := own.State().Volume
			r.elsewhere(own, func(ctx context.Context, d *fake.Drive) {
				status, err := d.Status(ctx)
				r.must(err)
				r.must(errors.Join(d.Erase(ctx, status.Tape.Cartridge), d.Format(ctx, tape.FormatOptions{Name: volume.Name, Barcode: volume.Barcode})))
			})
			return own
		}, "and not T001"},
		{"a copy of the volume on another cartridge", func(r *rig, own *fake.Tape) *fake.Tape {
			r.drive.set(func() { r.drive.answer = func(s *tape.Status) { s.Tape.Cartridge = "ANOTHER" } })
			return own
		}, "but it is another cartridge"},
		{"a chip that cannot be read", func(r *rig, own *fake.Tape) *fake.Tape {
			r.drive.set(func() { r.drive.answer = func(s *tape.Status) { s.Tape.Cartridge = "" } })
			return own
		}, "cannot tell whether this is T001"},
		{"a volume without a UUID", func(r *rig, own *fake.Tape) *fake.Tape {
			r.drive.set(func() { r.drive.answer = func(s *tape.Status) { s.Tape.Volume.UUID = "" } })
			return own
		}, "cannot say which volume"},
		{"write-protected", func(r *rig, own *fake.Tape) *fake.Tape {
			r.must(errors.Join(r.drive.Drive.Eject(), r.drive.TakeOut(), own.SetWriteProtected(true)))
			return own
		}, "is write-protected"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			with(t, 1000, func(t *testing.T, r *rig) {
				slug, own := r.archived()
				in := tt.prepare(r, own)
				before := r.print(in)
				r.insert(in)
				formats := r.drive.formats
				id := r.queue(slug)
				j := r.until(id, "waiting")
				r.wait(time.Minute)
				if detail := current(r.get(id)).Detail; !strings.Contains(detail, tt.says) || !strings.Contains(detail, "nothing was written to it. Insert the tape T001.") {
					t.Errorf("the job says %q", detail)
				}
				if j.Wait.Reason != job.ReasonTape || j.Wait.Tape != "T001" || j.Wait.WrongTape == "" {
					t.Errorf("the job waits for %+v", j.Wait)
				}
				if !in.State().Ejected || r.print(in) != before || r.drive.formats != formats {
					t.Error("the tape was changed or not ejected")
				}
			})
		})
	}
}

// The tape is the right one, but what is on it is not what the catalog has there.
func TestWritesNothingIfTheTapeDisagrees(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		change func(r *rig, own *fake.Tape)
		says   string
	}{
		{"a file is gone", func(r *rig, own *fake.Tape) {
			r.change(own, func(v tape.Volume) error { return v.Remove("g/one/large") })
		}, "T001 does not have 1 file that the catalog has on it. Nothing was written to it."},
		{"an empty file is gone", func(r *rig, own *fake.Tape) {
			r.must(r.drive.Drive.Eject())
			for _, f := range must(own.Files()) {
				if f.Size == 0 {
					r.change(own, func(v tape.Volume) error { return v.Remove(f.Path) })
				}
			}
		}, "T001 does not have 1 file"},
		{"a file was replaced", func(r *rig, own *fake.Tape) {
			r.change(own, func(v tape.Volume) error {
				return errors.Join(v.Remove("g/one/large"), create(v, "g/one/large", "other"))
			})
		}, "T001 does not have 1 file"},
		{"its description is newer", func(r *rig, own *fake.Tape) {
			r.change(own, func(v tape.Volume) error {
				return errors.Join(v.Remove("_tapeshelf/tape.json"), create(v, "_tapeshelf/tape.json", `{"format":"tapeshelf","format_version":99}`))
			})
		}, "newer"},
		{"it describes itself as another one", func(r *rig, own *fake.Tape) {
			info := string(must(own.ReadFile("_tapeshelf/tape.json")))
			r.change(own, func(v tape.Volume) error {
				return errors.Join(v.Remove("_tapeshelf/tape.json"), create(v, "_tapeshelf/tape.json", strings.Replace(info, own.State().Volume.UUID, "another", 1)))
			})
		}, "The tape describes itself as a copy of another one"},
		{"it cannot be listed", func(r *rig, _ *fake.Tape) { r.drive.set(func() { r.drive.listError = tape.ErrMedia }) }, "The drive reported an error on the tape."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			with(t, 1000, func(t *testing.T, r *rig) {
				slug, own := r.archived()
				tt.change(r, own)
				files := fmt.Sprint(must(own.Files()))
				r.insert(own)
				id := r.queue(slug)
				j := r.until(id, "failed")
				if detail := current(j).Detail; !strings.Contains(detail, tt.says) {
					t.Errorf("the job says %q", detail)
				}
				if got := fmt.Sprint(must(own.Files())); got != files {
					t.Errorf("the tape had %s and has %s", files, got)
				}
			})
		})
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// What somebody has said about the tape counts, also while the job waits for it.
func TestRegistryHasTheLastWord(t *testing.T) {
	t.Parallel()
	for says, act := range map[string]func(*library.Tx) error{
		"T001 is marked as lost": func(tx *library.Tx) error { return tx.Lose("T001") },
		"T001 was closed":        func(tx *library.Tx) error { return tx.Fill("T001") },
	} {
		t.Run(says, func(t *testing.T) {
			t.Parallel()
			with(t, 1000, func(t *testing.T, r *rig) {
				slug, own := r.archived()
				r.must(errors.Join(r.drive.Drive.Eject(), r.drive.TakeOut()))
				id := r.queue(slug)
				r.until(id, "waiting")
				r.must(r.library.Change(t.Context(), act))
				// Nobody has to insert it: the job goes on by itself, with the next tape.
				before := r.print(own)
				j := r.follow(id, asksForBlank)
				if !asksForBlank(j) || slices.Contains(j.Tapes, "T001") || !strings.Contains(r.lines(id), says+", so the job goes on with another tape.") {
					t.Errorf("the job is %s", summary(j))
				}
				r.insert(own)
				r.wait(time.Minute)
				if j := r.get(id); !asksForBlank(j) || r.print(own) != before {
					t.Errorf("with the old tape in the drive, the job is %s", summary(j))
				}
			})
		})
	}
}

// The drive opens another volume than it has said before.
func TestVolumeIsComparedAfterTheMount(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		slug, own := r.archived()
		before := fmt.Sprint(must(own.Files()))
		r.drive.set(func() { r.drive.uuid = "another" })
		id := r.queue(slug)
		r.until(id, "waiting")
		if got := fmt.Sprint(must(own.Files())); got != before {
			t.Errorf("the tape had %s and has %s", before, got)
		}
	})
}

// The chip says that the right volume is there, and LTFS cannot read it, as after some power
// cuts. To ask for the same tape again and again would help nobody.
func TestVolumeCannotBeReadAnyMore(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		slug, _ := r.archived()
		r.drive.set(func() { r.drive.mountError = tape.ErrNoVolume })
		j := r.until(r.queue(slug), "failed")
		if detail := current(j).Detail; !strings.Contains(detail, "The drive reported an error on the tape.") {
			t.Errorf("the job says %q", detail)
		}
		if tp := r.tapes()[0]; !tp.Suspect {
			t.Errorf("%s is not suspect", tp.ID)
		}
	})
}

// Somebody changes the tape while the job stores the number for the first one. The registry
// must not have the number on the wrong cartridge.
func TestBlankTapeIsChangedBeforeTheFormat(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.item("g/one")
		g := r.collect("g")
		r.scan()
		first, second := r.blank(), r.blank()
		r.insert(first)
		id := r.queue(g)
		r.until(id, "plan")
		changed := false
		r.beforeSave = func() error {
			if !changed && current(r.get(id)).Name == "format" {
				changed = true
				return errors.Join(r.drive.Drive.Eject(), r.drive.TakeOut(), r.drive.Insert(second))
			}
			return nil
		}
		r.until(id, "done")
		r.compare(g)
		if !changed || first.State().Content != tape.ContentBlank || len(r.waiting(g)) > 0 {
			t.Errorf("the first tape is %+v, and %v wait", first.State(), r.waiting(g))
		}
		if known := r.tapes(); len(known) != 1 || known[0].UUID != second.State().Volume.UUID || known[0].Cartridge == "" {
			t.Errorf("the registry has %+v", known)
		}
	})
}

// The power is cut right after the format, and before the job is back, another program uses
// the new volume.
func TestNewVolumeIsUsedBySomebodyElse(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.item("g/one")
		g := r.collect("g")
		r.scan()
		own := r.blank()
		r.insert(own)
		held, release := r.watch.HoldAfter(2) // load, format
		id := r.queue(g)
		<-held
		var found *store.Store
		r.drive.OnPowerOff(func() { found = storetest.AfterCrash(t, r.store) })
		r.drive.PowerOff()
		release()
		r.stop()
		r.drive.OnPowerOff(nil)
		r.look(found)
		r.drive.PowerOn()
		r.change(own, func(v tape.Volume) error { return create(v, "holidays.jpg", "data") })
		r.insert(own)
		r.start(found)
		j := r.until(id, "failed")
		if files := must(own.Files()); len(files) != 1 || !strings.Contains(current(j).Detail, "also files that this job has not written") {
			t.Errorf("the job is %s, and the tape has %v", summary(j), files)
		}
	})
}

// Files that are on the tape and not in the catalog do no harm, and stay.
func TestUnknownFilesStay(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		slug, own := r.archived()
		r.change(own, func(v tape.Volume) error { return create(v, "g/two/large", "somebody else's") })
		r.insert(own)
		r.until(r.queue(slug), "done")
		if found := r.compare(slug)["T001"]; len(found.unknown) != 1 || found.unknown[0] != "g/two/large" || len(r.waiting(slug)) > 0 {
			t.Errorf("the tape has %+v, and %v wait", found, r.waiting(slug))
		}
		r.described(slug)
	})
}

// A new volume gets only a tape that is blank in every respect and that the catalog does
// not count on.
func TestFormatsOnlyABlankTape(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name    string
		prepare func(r *rig, own, blank *fake.Tape) *fake.Tape
		says    string
	}{
		{"the catalog counts on it", func(_ *rig, own, _ *fake.Tape) *fake.Tape { return own }, "This is T001, and the catalog counts on it"},
		{"it has something else, and the red tab is set", func(r *rig, _, _ *fake.Tape) *fake.Tape {
			return must(r.shelf.AddTape(fake.TapeOptions{Generation: 5, Capacity: capacity, Content: tape.ContentOther, WriteProtected: true}))
		}, "is not blank, and it is write-protected"},
		{"it cannot be read", func(r *rig, _, blank *fake.Tape) *fake.Tape {
			r.drive.answer = func(s *tape.Status) { s.Tape.Content = tape.ContentUnknown }
			return blank
		}, "may hold data"},
		{"its chip cannot be read", func(r *rig, _, blank *fake.Tape) *fake.Tape {
			r.drive.answer = func(s *tape.Status) { s.Tape.Cartridge = "" }
			return blank
		}, "cannot tell this tape from others"},
		{"it looks blank, but the catalog counts on the cartridge", func(r *rig, own, blank *fake.Tape) *fake.Tape {
			cartridge := r.tapes()[0].Cartridge
			r.drive.answer = func(s *tape.Status) { s.Tape.Cartridge = cartridge }
			return blank
		}, "T001"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			with(t, 1000, func(t *testing.T, r *rig) {
				_, own := r.archived()
				r.item("other/one")
				other := r.collect("other")
				r.scan()
				blank := r.blank()
				var in *fake.Tape
				r.must(r.drive.Drive.Eject())
				r.drive.set(func() { in = tt.prepare(r, own, blank) })
				before := r.print(in)
				formats := r.drive.formats
				r.insert(in)
				id := r.queue(other)
				j := r.until(id, "waiting")
				r.wait(time.Minute)
				if detail := current(r.get(id)).Detail; !strings.Contains(detail, tt.says) || !strings.HasSuffix(detail, "nothing was written to it. Insert a blank LTO-5 tape. It becomes T002.") {
					t.Errorf("the job says %q", detail)
				}
				if j.Wait.Reason != job.ReasonBlankTape || !in.State().Ejected || r.print(in) != before || r.drive.formats != formats {
					t.Errorf("the job waits for %+v, and the tape is %+v", j.Wait, in.State())
				}
				// The right one, and everything goes on.
				r.drive.set(func() { r.drive.answer = nil })
				r.insert(r.blank())
				r.until(id, "done")
				if w := r.waiting(other); len(w) > 0 || len(r.numbers(other)) != 1 || r.numbers(other)[0] != "T002" {
					t.Errorf("%v wait, the tapes are %v", w, r.numbers(other))
				}
			})
		})
	}
}

// With the word, a tape of somebody else becomes the next volume. Without it, or if nothing
// is left to write after the answer, it stays as it is.
func TestErasesOnlyWithTheWord(t *testing.T) {
	t.Parallel()
	for _, needless := range []bool{false, true} {
		t.Run(fmt.Sprintf("needless %v", needless), func(t *testing.T) {
			t.Parallel()
			with(t, 1000, func(t *testing.T, r *rig) {
				r.item("g/one")
				g := r.collect("g")
				r.scan()
				foreign := must(r.shelf.AddTape(fake.TapeOptions{Generation: 5, Capacity: capacity, Content: tape.ContentOther}))
				before := r.print(foreign)
				r.insert(foreign)
				id := r.queue(g)
				j := r.until(id, "waiting")
				for j.Wait.Reason != job.ReasonDecision {
					r.wait(time.Second)
					j = r.get(id)
				}
				r.wait(time.Hour)
				if _, err := r.finder.Answer(t.Context(), r.engine, j.Wait.Problem, "erase"); err == nil || r.print(foreign) != before {
					t.Fatalf("without the word: %v", err)
				}
				if needless {
					r.chooseOnly(g, collection.ItemsLater, "g")
				} else {
					status := must(r.drive.Status(t.Context()))
					r.drive.set(func() { r.drive.allowed = status.Tape.Cartridge })
				}
				must(r.finder.Answer(t.Context(), r.engine, j.Wait.Problem, blanktape.Word))
				r.until(id, "done")
				if needless {
					if r.print(foreign) != before || !strings.Contains(r.lines(id), "Nothing is left to write.") {
						t.Errorf("the tape is %+v, and the job says %s", foreign.State(), r.lines(id))
					}
					return
				}
				r.wantStatuses(g, "one:on_tape")
				r.compare(g)
				// The job looks for its tape twice, but the answer counts once.
				if log := r.lines(id); strings.Contains(log, "nothing was erased") {
					t.Errorf("the job says %s", log)
				}
			})
		})
	}
}

// While the job is paused between two steps, somebody puts another tape in, or uses the
// same cartridge for something else.
func TestTapeIsChangedBetweenSteps(t *testing.T) {
	t.Parallel()
	for _, step := range []string{"write", "verify", "finalize"} {
		for _, what := range []string{"another tape", "the same cartridge"} {
			t.Run(step+", "+what, func(t *testing.T) {
				t.Parallel()
				with(t, 100, func(t *testing.T, r *rig) {
					r.item("g/one")
					g := r.collect("g")
					r.scan()
					own := r.blank()
					r.insert(own)
					id := r.queue(g)
					// The engine pauses before the step, and the job is asked in it.
					r.until(id, map[string]string{"write": "format", "verify": "write", "finalize": "verify"}[step])
					must(r.engine.Pause(t.Context(), id))
					r.until(id, "paused")
					foreign := r.blank()
					if what == "the same cartridge" {
						foreign = own
					}
					r.elsewhere(foreign, func(ctx context.Context, d *fake.Drive) {
						status := must(d.Status(ctx))
						if foreign == own {
							r.must(d.Erase(ctx, status.Tape.Cartridge))
						}
						r.must(d.Format(ctx, tape.FormatOptions{Name: "HOLIDAYS", Barcode: "T00001L5"}))
						v := must(d.Mount(ctx, tape.ReadWrite))
						r.must(errors.Join(create(v, "holidays.jpg", "data"), v.Unmount()))
					})
					before := r.print(foreign)
					r.insert(foreign)
					must(r.engine.Resume(t.Context(), id))
					j := r.until(id, "waiting")
					if j.Wait.WrongTape != "HOLIDAYS" || r.print(foreign) != before {
						t.Errorf("the job waits for %+v, and the tape is %+v", j.Wait, foreign.State())
					}
					if w := len(r.waiting(g)); w != 4 && step != "finalize" {
						t.Errorf("%d files wait", w)
					}
					if foreign != own {
						r.insert(own)
						r.until(id, "done")
						r.compare(g)
					}
				})
			})
		}
	}
}

// The collection is stopped while the job waits for a blank tape.
func TestStoppedWhileItWaits(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.item("g/one")
		g := r.collect("g")
		r.scan()
		id := r.queue(g)
		r.until(id, "waiting")
		c := must(r.collections.Get(t.Context(), g))
		stopped := collection.Stopped
		must(r.collections.Update(t.Context(), g, c.Version, collection.Changes{State: &stopped}))
		blank := r.blank()
		r.insert(blank)
		j := r.until(id, "failed")
		if blank.State().Content != tape.ContentBlank || !strings.Contains(current(j).Detail, "g is stopped") {
			t.Errorf("the tape is %+v, and the job %s", blank.State(), summary(j))
		}
		if got := must(r.library.NextNumbers(t.Context(), 1)); got[0] != "T001" {
			t.Errorf("the next number is %v", got)
		}
	})
}
