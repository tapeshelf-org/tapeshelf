package loading

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
)

var everything = []string{"a1.jpg", "a2.jpg", "a3.jpg", "b1.jpg", "b2.jpg", "c1.jpg", "c2.jpg"}

// What the setting has deleted comes back as it was, from the files that have it, in the
// order of the tape. Neither the tape nor the catalog changes.
func TestLoadBack(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.three()
		r.want("at first", everything...)
		before, files := r.tree(), r.files()
		r.keep("1y")
		r.want("with one year", "b1.jpg", "b2.jpg")

		sub := r.bus.Subscribe()
		defer sub.Close()
		id := r.queue()
		j := r.until(id, job.Done)
		r.want("loaded", everything...)
		r.says(id, "Loaded 5 previews from T001.")
		if got, want := r.zips(), []string{"previews.zip", "previews-3.zip"}; !slices.Equal(got, want) {
			t.Errorf("the job has read %q, want %q", got, want)
		}
		if j.Title != "Load previews of photos from T001" || j.Collection != "photos" || !slices.Equal(j.Tapes, []string{"T001"}) || j.Progress == nil || j.Progress.Done != j.Progress.Total || j.Progress.Total.Files != 5 {
			t.Errorf("the job is %+v with %+v", j, j.Progress)
		}
		told := false
		for len(sub.C) > 0 {
			m := <-sub.C
			told = told || m.Event == events.PreviewsProgress{}
		}
		if !told {
			t.Error("nobody tells the pages")
		}
		if after := r.tree(); after != before {
			t.Errorf("the tape has\n%s\nand had\n%s", after, before)
		}
		if after := r.files(); after != files {
			t.Errorf("the catalog has\n%s\nand had\n%s", after, files)
		}
		r.refuses("All previews on T001 are in tapeshelf already.", "photos", "T001")

		// They stay for a month, and the next job finds all others.
		r.later(29)
		r.want("after 29 days", everything...)
		r.later(2)
		r.want("after 31 days", "b1.jpg", "b2.jpg")
		r.until(r.queue(), job.Done)
		r.want("loaded again", everything...)
	})
}

// files are the rows of the catalog that concern the photos.
func (r *rig) files() string {
	r.t.Helper()
	tapes, err := r.library.Tapes(r.t.Context())
	r.must(err)
	list, err := r.collections.Get(r.t.Context(), "photos")
	r.must(err)
	text := []string{fmt.Sprintf("%+v %+v", list.Statistics, list.Volumes)}
	for _, tp := range tapes {
		text = append(text, tp.ID, tp.UUID, string(tp.State))
	}
	return strings.Join(text, "\n")
}

func (r *rig) refuses(message, collection, tape string) {
	r.t.Helper()
	spec, err := Spec(collection, tape)
	r.must(err)
	_, err = r.engine.Queue(r.t.Context(), spec)
	if f, ok := errors.AsType[*fault.Error](err); !ok || f.Message != message && !strings.Contains(f.Message, message) {
		r.t.Errorf("%s of %s: %v, want %q", tape, collection, err, message)
	}
}

func TestRefused(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.three()
		r.keep("none")
		kind, name := collection.Archive, "games"
		_, err := r.collections.Create(t.Context(), collection.Changes{Name: &name, Kind: &kind}, nil)
		r.must(err)
		kind, name = collection.Photos, "family"
		_, err = r.collections.Create(t.Context(), collection.Changes{Name: &name, Kind: &kind}, nil)
		r.must(err)
		r.refuses("games is not a collection of photos.", "games", "T001")
		r.refuses("must be a tape of this collection.", "family", "T001")
		r.refuses("T009", "photos", "T009")
		r.refuses("tape", "photos", "")
		r.refuses("nobody", "nobody", "T001")
		if _, err := r.engine.Queue(t.Context(), job.Spec{Kind: Name, Params: []byte(`{"tape":"T001","from":"2019"}`)}); err == nil {
			t.Error("the job takes a parameter that it does not know")
		}

		r.insert(nil)
		id := r.queue()
		r.refuses("Job #4 loads the previews from T001 already.", "photos", "T001")
		r.must(must(r.engine.Cancel(t.Context(), id)))
		r.until(id, job.Cancelled)
		r.must(must(r.library.Mark(t.Context(), "T001", library.Lost)))
		r.refuses("T001 is marked as lost, so nothing is read from it.", "photos", "T001")
	})
}

func must[T any](_ T, err error) error { return err }

// The job asks for its tape, and takes no other one.
func TestTheRightTape(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.three()
		r.keep("none")
		r.insert(nil)
		id := r.queue()
		for j := r.until(id, job.Waiting); j.Wait.Reason != job.ReasonTape || j.Wait.Tape != "T001"; j = r.get(id) {
			r.wait(time.Second)
		}
		r.says(id, "Insert the tape T001.")
		other := r.blank()
		r.insert(other)
		r.wait(10 * time.Minute)
		r.says(id, "It was ejected, and nothing was written to it. Insert the tape T001.")
		if j := r.get(id); j.State != job.Waiting {
			t.Errorf("the job is %s", j.State)
		}
		r.insert(r.first)
		r.until(id, job.Done)
		r.want("loaded", everything...)
	})
}

// What is damaged costs only what it has. Its previews stay here from then on.
func TestDamaged(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		damage func(*rig) error
		lost   []string // of everything
		says   string
		fails  bool
	}{
		"a picture": {func(r *rig) error { return r.first.Corrupt("_tapeshelf/previews.zip", 5000) }, []string{"a2.jpg"},
			"previews.zip on T001 is damaged. The previews in it that can still be read were loaded.", false},
		"a place that cannot be read": {func(r *rig) error { return r.first.MakeUnreadable("_tapeshelf/previews-3.zip", 5000) }, []string{"c1.jpg"},
			"previews-3.zip on T001 is damaged. The previews in it that can still be read were loaded.", false},
		"the beginning": {func(r *rig) error { return r.first.Corrupt("_tapeshelf/previews-2.zip", 0) }, []string{"b1.jpg", "b2.jpg"},
			"Loaded 5 previews from T001. 2 previews could not be read.", false},
		"the list": {func(r *rig) error { return r.first.Corrupt("_tapeshelf/previews.csv.zst", 60) }, nil,
			"The list of the previews on T001 is damaged, so all of them are read.", false},
		"the list cannot be read": {func(r *rig) error { return r.first.MakeUnreadable("_tapeshelf/previews.csv.zst", 0) }, nil,
			"The list of the previews on T001 is damaged, so all of them are read.", false},
		"all": {func(r *rig) error {
			return errors.Join(r.first.MakeUnreadable("_tapeshelf/previews.zip", 0), r.first.MakeUnreadable("_tapeshelf/previews-2.zip", 0), r.first.MakeUnreadable("_tapeshelf/previews-3.zip", 0))
		}, everything, "None of the previews that are missing here can be read from T001.", true},
		"the description": {func(r *rig) error { return r.first.Corrupt("_tapeshelf/tape.json", 0) }, everything,
			"The description of T001 in /_tapeshelf/ is missing or damaged, so tapeshelf cannot find its previews.", true},
	} {
		t.Run(name, func(t *testing.T) {
			with(t, func(t *testing.T, r *rig) {
				r.three()
				r.keep("none")
				r.want("all are gone")
				r.must(test.damage(r))
				id := r.queue()
				end := job.Done
				if test.fails {
					end = job.Failed
				}
				r.until(id, end)
				r.says(id, test.says)
				here := r.here()
				left := slices.DeleteFunc(slices.Clone(everything), func(name string) bool { return slices.Contains(test.lost, name) })
				// Which pictures a place has depends on the order of the hashes, so only their
				// number is certain for a part of a file.
				if len(here) != len(left) {
					t.Errorf("%q came back, want %d", here, len(left))
				}
				r.want("after the job", here...)

				// Nobody relies on a damaged file any more: what it has stays here, or is made
				// again. The others go after a month.
				r.later(31)
				var stay []string
				for _, name := range everything {
					if len(test.lost) == len(everything) || len(test.lost) > 0 && name[0] == test.lost[0][0] {
						stay = append(stay, name)
					}
				}
				r.want("a month later", stay...)
			})
		})
	}
}

// After every kind of interruption, the job goes on with what is missing.
func TestInterrupted(t *testing.T) {
	t.Parallel()
	for name, interrupt := range map[string]func(*rig, int64){
		"a pause": func(r *rig, id int64) {
			r.must(must(r.engine.Pause(r.t.Context(), id)))
			r.until(id, job.Paused)
			r.must(must(r.engine.Resume(r.t.Context(), id)))
		},
		"a restart": func(r *rig, _ int64) { r.restart() },
		"a power cut": func(r *rig, _ int64) {
			r.drive.PowerOff()
			r.stop()
			r.drive.PowerOn()
			r.start(r.store)
		},
		"the drive is gone": func(r *rig, id int64) {
			r.drive.PowerOff()
			r.wait(time.Minute)
			if j := r.get(id); j.State != job.Waiting || j.Steps[0].Detail != "The drive was gone. The job goes on when it is back." {
				r.t.Errorf("without the drive, the job is %s and says %q", j.State, j.Steps[0].Detail)
			}
			r.drive.PowerOn()
		},
	} {
		t.Run(name, func(t *testing.T) {
			with(t, func(t *testing.T, r *rig) {
				r.three()
				r.keep("none")
				before := r.tree()
				reached := make(chan struct{})
				waits := true
				r.drive.set(func() {
					r.drive.onRead = func(name string) {
						if strings.HasSuffix(name, "previews-2.zip") && waits {
							waits = false
							close(reached)
							time.Sleep(time.Second)
						}
					}
				})
				id := r.queue()
				<-reached
				r.drive.set(func() { r.drive.opened = nil })
				interrupt(r, id)
				r.until(id, job.Done)
				r.want("in the end", everything...)
				if got, want := r.zips(), []string{"previews-2.zip", "previews-3.zip"}; !slices.Equal(got, want) {
					t.Errorf("after that, the job has read %q, want %q", got, want)
				}
				if r.tree() != before {
					t.Error("the tape has changed")
				}
			})
		})
	}
}

// The catalog has its room in the same folder.
func TestNoRoom(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.three()
		r.keep("none")
		r.room = 1e9
		id := r.queue()
		r.until(id, job.Stopped)
		r.says(id, "in the data folder, and 1.0 GB must stay free there for the catalog. Only 1.0 GB are free. Make room, and then resume the job.")
		r.want("nothing was loaded")
		r.room = 0
		r.must(must(r.engine.Resume(t.Context(), id)))
		r.until(id, job.Done)
		r.want("with more room", everything...)
	})
}

// After the previews were lost, a tape brings back those of photos that are gone.
func TestTheDatabaseIsLost(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.three()
		r.stop()
		for _, ending := range []string{"", "-wal", "-shm"} {
			if err := os.Remove(filepath.Join(r.data, store.PreviewsFileName+ending)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				t.Fatal(err)
			}
		}
		r.must(os.Rename(filepath.Join(r.nas, "photos"), filepath.Join(r.nas, "elsewhere")))
		r.must(os.Mkdir(filepath.Join(r.nas, "photos"), 0o755))
		r.start(r.store)
		r.scan()
		if here := r.here(); len(here) != 0 {
			t.Errorf("%q are here", here)
		}
		r.until(r.queue(), job.Done)
		r.want("loaded", everything...)
		r.keep("none")
		r.later(31)
		r.want("and now tapeshelf knows that the tape has them")
	})
}

// After a job, tapeshelf knows what the tape has, also if that is nothing. Otherwise the page
// Photos would offer it for ever.
func TestATapeWithoutPreviews(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.shoot(2019, "broken.jpg")
		r.archive()
		known := func() bool {
			volumes, err := r.service.Volumes(t.Context())
			r.must(err)
			tape, err := r.library.Tape(t.Context(), "T001")
			r.must(err)
			return volumes[tape.UUID]
		}
		if known() {
			t.Error("the previews of the tape are known although there are none")
		}
		id := r.queue()
		r.until(id, job.Done)
		r.says(id, "T001 has no preview that is missing in tapeshelf.")
		if !known() {
			t.Error("nobody remembers that the tape has no previews")
		}
	})
}

// The previews on a tape without an end of data can be loaded as from any other, and nothing is written to it. The
// drive can be one that cannot say that the end is missing, because the library knows it.
func TestATapeWithoutAnEnd(t *testing.T) {
	t.Parallel()
	for _, known := range []bool{false, true} {
		t.Run(fmt.Sprintf("known before: %t", known), func(t *testing.T) {
			with(t, func(t *testing.T, r *rig) {
				r.three()
				r.keep("none")
				r.insert(nil)
				jobtest.LoseEnd(t, r.shelf, r.first)
				before := jobtest.Checksum(t, r.first)
				if known {
					r.must(r.library.Change(t.Context(), func(tx *library.Tx) error { return tx.NoEnd("T001") }))
				}
				r.insert(r.first)
				id := r.queue()
				r.until(id, job.Done)
				r.want("loaded", everything...)
				r.says(id, "T001 has no end of data, so it is read without LTFS", "Loaded 7 previews from T001.")
				r.insert(nil)
				if jobtest.Checksum(t, r.first) != before {
					t.Error("the job has changed the tape")
				}
				if tp, err := r.library.Tape(t.Context(), "T001"); err != nil || tp.NoEndAt == nil || tp.Condition != library.Damaged {
					t.Errorf("the library has %+v, %v", tp, err)
				}
			})
		})
	}
}
