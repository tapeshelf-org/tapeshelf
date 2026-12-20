package preview_test

import (
	"cmp"
	"context"
	"crypto/sha256"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/ontape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/preview"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
)

// years has photos of the first and the last moment of some years. The name is the content.
var years = map[string]time.Time{
	"2026.jpg":       time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	"2025.jpg":       time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC),
	"2024-late.jpg":  time.Date(2024, 12, 31, 23, 59, 59, 0, time.UTC),
	"2021.jpg":       time.Date(2021, 1, 1, 0, 0, 0, 0, time.UTC),
	"2020-late.jpg":  time.Date(2020, 12, 31, 23, 59, 59, 0, time.UTC),
	"2016.jpg":       time.Date(2016, 1, 1, 0, 0, 0, 0, time.UTC),
	"2015-late.jpg":  time.Date(2015, 12, 31, 23, 59, 59, 0, time.UTC),
	"2030-clock.jpg": time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC), // a camera with a wrong date
}

// album is a rig in June 2026 with these photos, whose previews are made.
func album(t *testing.T, f func(*rig)) {
	t.Helper()
	bubble(t, func(r *rig) {
		time.Sleep(time.Until(time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)))
		r.taken = years
		for name := range years {
			r.write("photos/" + name + "=" + name)
		}
		r.scan()
		r.run()
		r.wantMade("at first", mades(slices.Collect(maps.Keys(years)))...)
		f(r)
	})
}

func mades(names []string) (list []string) {
	for _, name := range names {
		list = append(list, name+" 256 details")
	}
	return list
}

func hashOf(name string) catalog.SHA256 { return sha256.Sum256([]byte(name)) }

// tape puts a tape into the library. All of these names are in its zip file 1.
func (r *rig) tape(id string, names ...string) {
	r.t.Helper()
	r.set(func() {
		r.tapes = append(r.tapes, library.Tape{ID: id, UUID: "uuid of " + id, Condition: library.OK, Collection: "photos"})
	})
	r.zip(id, 1, names...)
}

func (r *rig) zip(id string, number int64, names ...string) {
	r.t.Helper()
	var hashes []catalog.SHA256
	for _, name := range names {
		hashes = append(hashes, hashOf(name))
	}
	must(r.t, r.OnTape(r.t.Context(), "photos", "uuid of "+id, number, hashes))
}

func (r *rig) changeTape(id string, change func(*library.Tape)) {
	r.set(func() {
		for i := range r.tapes {
			if r.tapes[i].ID == id {
				change(&r.tapes[i])
			}
		}
	})
}

// wantPlaces compares where the previews of the album are.
func (r *rig) wantPlaces(when string, place preview.Place, want ...string) {
	r.t.Helper()
	var hashes []catalog.SHA256
	for name := range years {
		hashes = append(hashes, hashOf(name))
	}
	known, err := r.Known(r.t.Context(), r.number("photos"), hashes)
	must(r.t, err)
	var got []string
	for name := range years {
		if cmp.Or(known[hashOf(name)].Place, preview.None) == place {
			got = append(got, name)
		}
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		r.t.Errorf("%s, %s are\n%q, want\n%q", when, place, got, want)
	}
}

// delete deletes the previews, and checks that exactly what was announced has gone.
func (r *rig) delete() {
	r.t.Helper()
	before, err := r.Deletable(r.t.Context(), r.number("photos"))
	must(r.t, err)
	deleted, err := r.Delete(r.t.Context(), r.number("photos"))
	must(r.t, err)
	after, err := r.Deletable(r.t.Context(), r.number("photos"))
	must(r.t, err)
	if deleted != before.Files || after != (preview.Deletable{StayFiles: before.StayFiles, StayBytes: before.StayBytes}) {
		r.t.Errorf("announced %+v, deleted %d, and now there are %+v", before, deleted, after)
	}
}

func (r *rig) keep(setting string) {
	r.t.Helper()
	r.photos("photos", collection.PhotoChanges{KeepLocal: &setting})
	settle()
}

var all = slices.Sorted(maps.Keys(years))

func except(names ...string) []string {
	return slices.DeleteFunc(slices.Clone(all), func(name string) bool { return slices.Contains(names, name) })
}

func TestWhatStays(t *testing.T) {
	t.Parallel()
	for setting, goes := range map[string][]string{
		"all":  nil,
		"10y":  {"2015-late.jpg"},
		"5y":   {"2015-late.jpg", "2016.jpg", "2020-late.jpg"},
		"1y":   {"2015-late.jpg", "2016.jpg", "2020-late.jpg", "2021.jpg", "2024-late.jpg"},
		"none": all,
	} {
		t.Run(setting, func(t *testing.T) {
			t.Parallel()
			album(t, func(r *rig) {
				r.keep(setting)
				r.wantPlaces("before any tape has them", preview.Local, all...)

				r.tape("T003", all...)
				r.scan()
				settle()
				r.wantPlaces("on a tape", preview.Local, except(goes...)...)
				r.wantPlaces("on a tape", preview.OnTape, goes...)
				r.wantMade("what is gone is not missing")
				if n, err := r.Service.Missing(r.t.Context(), "photos"); n != 0 || err != nil {
					t.Errorf("a job would wait for %d, %v", n, err)
				}
				size := 0
				for _, name := range except(goes...) {
					size += len("256 of " + name)
				}
				if size > 0 {
					r.wantUsage("the rest", preview.Usage{Collection: "photos", Bytes: int64(size)})
				} else {
					r.wantUsage("nothing is left")
				}

				// A tape learns that another one has it, and the page that it can be loaded.
				for _, name := range goes {
					p, err := r.Of(r.t.Context(), "photos")
					must(t, err)
					known, err := p.Known(r.t.Context(), []catalog.SHA256{hashOf(name)})
					if err != nil || known[hashOf(name)].Missing != ontape.Elsewhere {
						t.Errorf("%s is %+v for a tape, %v", name, known, err)
					}
				}

				r.keep("all")
				r.wantPlaces("nothing comes back by itself", preview.OnTape, goes...)
				r.wantMade("nor is it made again")
			})
		})
	}
}

// The whole years of a setting are those of the clock on the NAS.
func TestAYearEnds(t *testing.T) {
	t.Parallel()
	album(t, func(r *rig) {
		r.keep("1y")
		r.tape("T003", all...)
		pass(time.Until(time.Date(2026, 12, 31, 23, 0, 0, 0, time.Local)))
		r.scan()
		settle()
		r.wantPlaces("in 2026", preview.Local, "2025.jpg", "2026.jpg", "2030-clock.jpg")
		pass(2 * time.Hour)
		r.scan()
		settle()
		r.wantPlaces("in 2027", preview.Local, "2026.jpg", "2030-clock.jpg")
	})
}

// Only what can be loaded back goes.
func TestTheOnlyPreviewStays(t *testing.T) {
	t.Parallel()
	album(t, func(r *rig) {
		r.keep("none")
		r.tape("T003", "2016.jpg", "2021.jpg")
		r.tape("T005", "2025.jpg")
		r.tape("T006", "2026.jpg")
		r.tape("T007", "2020-late.jpg")
		r.tape("T008", "2015-late.jpg")
		r.changeTape("T005", func(t *library.Tape) { t.Condition = library.Lost })
		r.changeTape("T006", func(t *library.Tape) { t.Suspect = true })
		r.changeTape("T007", func(t *library.Tape) { t.Condition = library.Destroyed })
		must(t, r.Damaged(r.t.Context(), "uuid of T008", 1))
		// Two tapes have it, and something is wrong with each of them.
		r.zip("T006", 2, "2024-late.jpg")
		r.zip("T008", 2, "2024-late.jpg")
		must(t, r.Damaged(r.t.Context(), "uuid of T008", 2))
		must(t, r.Damaged(r.t.Context(), "a tape that nobody knows", 1))
		r.scan()
		settle()
		r.wantPlaces("after a scan", preview.OnTape, "2016.jpg", "2021.jpg")
		r.wantPlaces("after a scan", preview.Local, except("2016.jpg", "2021.jpg")...)
		r.delete()
		settle()
		r.wantPlaces("deleted", preview.Local, except("2016.jpg", "2021.jpg")...)

		// Somebody has checked one tape, and the other one has the zip file once more.
		r.changeTape("T006", func(t *library.Tape) { t.Suspect = false })
		r.zip("T008", 1, "2015-late.jpg")
		r.scan()
		settle()
		r.wantPlaces("after the check", preview.OnTape, "2015-late.jpg", "2016.jpg", "2021.jpg", "2024-late.jpg", "2026.jpg")
		r.wantMade("until here")
	})
}

// A preview of which the last tape is lost is made again, as far as the NAS has the photo.
func TestTheTapeIsLostLater(t *testing.T) {
	t.Parallel()
	album(t, func(r *rig) {
		r.tape("T003", all...)
		r.tape("T103", "2016.jpg")
		r.keep("none")
		r.wantPlaces("all on tape", preview.OnTape, all...)
		r.remove("photos/2021.jpg")
		r.changeTape("T003", func(t *library.Tape) { t.Suspect = true })
		r.scan()
		settle()
		r.wantMade("the tape is only suspect")
		r.wantPlaces("the tape is only suspect", preview.OnTape, all...)

		r.changeTape("T003", func(t *library.Tape) { t.Condition = library.Lost })
		r.wantPlaces("lost", preview.OnTape, "2016.jpg")
		r.scan()
		settle()
		var again []string
		for _, name := range except("2016.jpg", "2021.jpg") {
			again = append(again, name+" 256")
		}
		r.wantMade("lost", again...)
		r.wantPlaces("made again", preview.Local, except("2016.jpg", "2021.jpg")...)
		r.wantPlaces("gone from the NAS", preview.None, "2021.jpg")

		r.changeTape("T003", func(t *library.Tape) { t.Condition, t.Suspect = library.OK, false })
		r.wantPlaces("the tape is found", preview.OnTape, "2016.jpg", "2021.jpg")
	})
}

// What somebody has loaded stays for 30 days.
func TestLoadedPreviewsStay(t *testing.T) {
	t.Parallel()
	album(t, func(r *rig) {
		r.tape("T003", all...)
		r.keep("1y")
		old := []string{"2016.jpg", "2021.jpg"}
		var loaded []preview.Loaded
		for _, name := range old {
			one, err := preview.NewLoaded(hashOf(name), picture(t, 256, 100))
			must(t, err)
			loaded = append(loaded, one)
		}
		must(t, r.AddLoaded(r.t.Context(), r.number("photos"), loaded))
		stays := append([]string{"2025.jpg", "2026.jpg", "2030-clock.jpg"}, old...)
		for range 29 {
			pass(24 * time.Hour)
			r.scan()
		}
		settle()
		r.wantPlaces("after 29 days", preview.Local, stays...)
		pass(25 * time.Hour)
		r.scan()
		settle()
		r.wantPlaces("after 30 days", preview.Local, "2025.jpg", "2026.jpg", "2030-clock.jpg")
		r.wantMade("until here")

		must(t, r.AddLoaded(r.t.Context(), r.number("photos"), loaded))
		r.delete()
		r.wantPlaces("the user deletes them", preview.OnTape, all...)
	})
}

// Another size is for what stays. What is only on tape keeps the one that it has.
func TestAnotherSizeAfterSomeAreGone(t *testing.T) {
	t.Parallel()
	album(t, func(r *rig) {
		r.tape("T003", except("2020-late.jpg")...)
		r.keep("1y")
		r.photos("photos", collection.PhotoChanges{PreviewPx: new(400)})
		settle()
		r.wantMade("another size", "2020-late.jpg 400", "2025.jpg 400", "2026.jpg 400", "2030-clock.jpg 400")
		r.wantPlaces("on tape", preview.OnTape, "2015-late.jpg", "2016.jpg", "2021.jpg", "2024-late.jpg")
	})
}

// Nothing is deleted while a job runs, and everything after it.
func TestNothingGoesDuringAJob(t *testing.T) {
	t.Parallel()
	album(t, func(r *rig) {
		r.tape("T003", all...)
		r.set(func() { r.job = 57 })
		r.keep("none")
		later()
		r.wantPlaces("during the job", preview.Local, all...)
		r.set(func() { r.job = 0 })
		later()
		r.wantPlaces("after the job", preview.OnTape, all...)
	})
	album(t, func(r *rig) {
		r.tape("T003", all...)
		r.set(func() { r.begins = 57 })
		r.keep("none")
		later()
		r.wantPlaces("the job has begun after the work", preview.Local, all...)
		r.set(func() { r.job = 0 })
		later()
		r.wantPlaces("after the second job", preview.OnTape, all...)
	})
}

// The page learns that something is gone, and the file gets smaller.
func TestDeleteGivesRoomBack(t *testing.T) {
	t.Parallel()
	album(t, func(r *rig) {
		r.create("family", collection.Photos)
		r.write("family/2016.jpg=2016.jpg")
		r.scan()
		settle()
		r.wantMade("the same picture", "2016.jpg 0 details")
		large, err := preview.NewLoaded(hashOf("2016.jpg"), picture(t, 256, 5_000_000))
		must(t, err)
		must(t, r.AddLoaded(r.t.Context(), r.number("photos"), []preview.Loaded{large}))
		r.tape("T003", all...)
		sub := r.bus.Subscribe()
		defer sub.Close()
		r.delete()
		if m := <-sub.C; m.Event != (events.PreviewsProgress{}) {
			t.Errorf("the event is %T", m.Event)
		}
		r.wantPlaces("deleted", preview.OnTape, all...)
		r.want("another collection", "family", "2016.jpg: 256 of 2016.jpg, details")
		settle()
		r.wantMade("nothing is made again")
		r.end()
		if size := fileSize(t, filepath.Join(r.data, store.PreviewsFileName)); size > 1_000_000 {
			t.Errorf("the file still has %d bytes", size)
		}
	})
}

// With an empty picture or something else that is none, the tape has nothing to load.
func TestNotEveryFileIsAPreview(t *testing.T) {
	t.Parallel()
	for name, content := range map[string][]byte{
		"empty": nil, "text": []byte(strings.Repeat("no picture", 100)), "too large": picture(t, 500, 0), "cut": picture(t, 256, 0)[:40],
	} {
		if _, err := preview.NewLoaded(catalog.SHA256{}, content); err == nil {
			t.Errorf("%s is a preview", name)
		}
	}
}

func TestToLoad(t *testing.T) {
	t.Parallel()
	album(t, func(r *rig) {
		r.tape("T003", "2016.jpg", "2021.jpg")
		r.keep("none")
		got, err := r.ToLoad(context.Background(), r.number("photos"), []catalog.SHA256{hashOf("2016.jpg"), hashOf("2025.jpg"), hashOf("a photo that the catalog does not know")})
		if err != nil || !slices.Equal(got, []catalog.SHA256{hashOf("2016.jpg")}) {
			t.Errorf("%d are to be loaded, %v", len(got), err)
		}
		if all, missing, err := r.OnlyThere(r.t.Context(), "uuid of T003"); all != 2 || missing != 2 || err != nil {
			t.Errorf("the tape has %d, %d of them alone, %v", all, missing, err)
		}
		if all, missing, err := r.OnlyThere(r.t.Context(), "another"); all != 0 || missing != 0 || err != nil {
			t.Errorf("another tape has %d, %d of them alone, %v", all, missing, err)
		}
	})
}
