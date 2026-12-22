package restoring

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/filemeta/filemetatest"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// Files come back as they were, from single files and from packs, and nothing else changes.
func TestRestore(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.put("g/one/large", 300_000)
		r.put("g/one/a", 700)
		r.put("g/one/b", 3000)
		r.put("g/one/empty", 0)
		r.write("g/one/twin", noise("g/one/a", 700), day)
		r.put("g/two/large", 200_000)
		filemetatest.Set(t, r.path("g/one/a"), "user.colour", []byte("red"))
		g := r.collect("g")
		r.scan()
		tp, _ := r.tape(g, 0, 1, func(h *hand) {
			h.files("g/two/large", "g/one/large")
			h.pack("g/one/pack-0001.tar", "g/one/a", "g/one/b", "g/one/empty", "g/one/twin")
		})
		r.insert(tp)
		same := r.untouched(tp)
		before := r.tree()
		id := r.queue(object{"items": []int64{*r.known("g/one/a").ItemID}, "to": r.path("back")})
		r.until(id, job.Done)
		all := []string{"g/one/large", "g/one/a", "g/one/b", "g/one/empty", "g/one/twin"}
		r.wantNew(before, below("back", all...))
		same()
		value := make([]byte, 10)
		if n, err := unix.Getxattr(r.path("back/g/one/a"), "user.colour", value); err != nil || string(value[:n]) != "red" {
			t.Errorf("the attribute is %q, %v", value[:max(n, 0)], err)
		}
		r.says(id, "5 files were restored to "+r.path("back"))
	})
}

// One file comes out of a pack without reading the others.
func TestOneOfAPack(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.put("g/one/a", 400_000)
		r.put("g/one/b", 3000)
		r.put("g/one/c", 400_000)
		g := r.collect("g")
		r.scan()
		tp, _ := r.tape(g, 0, 1, func(h *hand) { h.pack("g/one/pack-0001.tar", "g/one/a", "g/one/b", "g/one/c") })
		r.insert(tp)
		before := r.tree()
		r.until(r.queue(object{"files": r.selected("g/one/b"), "to": r.path("back")}), job.Done)
		r.wantNew(before, below("back", "g/one/b"))
		if read := r.drive.bytes(); read > 5000 {
			t.Errorf("for 3000 bytes of a pack, the job has read %d", read)
		}
	})
}

// What happens to a file that is there already.
func TestConflicts(t *testing.T) {
	t.Parallel()
	for _, how := range storage.Conflicts {
		t.Run(string(how), func(t *testing.T) {
			with(t, func(t *testing.T, r *rig) {
				names := []string{"g/one/large", "g/one/a", "g/one/b"}
				r.put(names[0], 300_000)
				r.put(names[1], 700)
				r.put(names[2], 800)
				g := r.collect("g")
				r.scan()
				tp, _ := r.tape(g, 0, 1, func(h *hand) {
					h.files(names[0])
					h.pack("g/one/pack-0001.tar", names[1:]...)
				})
				archived := r.tree()
				r.insert(tp)
				// One has another content now, one is the same, and one is gone.
				r.write(names[0], []byte("something new"), time.Now())
				r.must(os.Remove(r.path(names[2])))
				before := r.tree()
				id := r.queue(object{"folders": []object{{"collection": g, "path": r.path("g/one")}}, "to": r.nas, "on_conflict": how})
				r.until(id, job.Done)

				now := r.tree()
				want := maps.Clone(before)
				want[names[2]] = archived[names[2]]
				switch how {
				case storage.Rename:
					want["g/one/large.restored"], want["g/one/a.restored"] = archived[names[0]], archived[names[1]]
					r.says(id, "2 of them got another name")
				case storage.Skip:
					r.says(id, "2 were left out")
				case storage.Overwrite:
					want[names[0]] = archived[names[0]]
				}
				if !maps.Equal(now, want) {
					t.Errorf("there is %v, want %v", now, want)
				}
			})
		})
	}
}

// With skip, a tape that has only files that are there is not read.
func TestSkipReadsNothing(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.put("g/one/large", 300_000)
		g := r.collect("g")
		r.scan()
		tp, _ := r.tape(g, 0, 1, func(h *hand) { h.files("g/one/large") })
		r.insert(tp)
		r.until(r.queue(object{"files": r.selected("g/one/large"), "to": r.nas, "on_conflict": "skip"}), job.Done)
		if n := r.drive.bytes(); n > 0 {
			t.Errorf("the job has read %d bytes", n)
		}
	})
}

// The tape in the drive comes first, then the job waits for the others, and any of them is
// right. A tape that is not needed is ejected.
func TestSeveralTapes(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		for _, n := range []string{"one", "two", "three"} {
			r.put("g/"+n+"/large", 300_000)
			r.put("g/"+n+"/a", 900)
		}
		g := r.collect("g")
		r.scan()
		var tapes []*fake.Tape
		var numbers []string
		for i, n := range []string{"one", "two", "three"} {
			tp, number := r.tape(g, i+1, 1, func(h *hand) { h.files("g/"+n+"/large", "g/"+n+"/a") })
			tapes, numbers = append(tapes, tp), append(numbers, number)
		}
		other, _ := r.shelf.AddTape(fake.TapeOptions{Generation: 5, Capacity: capacity})
		check := r.untouched(tapes...)
		r.insert(tapes[1])
		before := r.tree()
		id := r.queue(object{"folders": []object{{"collection": g, "path": r.path("g")}}, "to": r.path("back")})
		r.asks(id, numbers[0])
		r.wantSome("back/g/two/large", "back/g/two/a")

		if j := r.give(id, other, numbers[0]); j.Wait.WrongTape == "" {
			t.Errorf("the job does not say which tape was wrong: %+v", j.Wait)
		}
		if s := other.State(); s.Content != tape.ContentBlank {
			t.Errorf("the job has written to a blank tape: %v", s.Content)
		}
		r.give(id, tapes[2], numbers[0]) // not the one that it has asked for
		r.wantSome("back/g/three/large")
		r.insert(tapes[0])
		j := r.until(id, job.Done)
		r.wantNew(before, below("back", "g/one/large", "g/one/a", "g/two/large", "g/two/a", "g/three/large", "g/three/a"))
		check()
		if j.TapeIndex != 3 || j.TapeCount != 3 || len(j.Tapes) != 3 {
			t.Errorf("the job says that it is at tape %d of %d, which are %v", j.TapeIndex, j.TapeCount, j.Tapes)
		}
	})
}

// Which of two tapes with the same is read.
func TestWhichCopy(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.put("g/one/large", 300_000)
		g := r.collect("g")
		r.scan()
		write := func(h *hand) { h.files("g/one/large") }
		_, first := r.tape(g, 1, 1, write)
		second, number := r.tape(g, 1, 2, write)
		ask := func(want string) int64 {
			t.Helper()
			id := r.queue(object{"files": r.selected("g/one/large")})
			r.asks(id, want)
			return id
		}
		cancel := func(id int64) {
			t.Helper()
			_, err := r.engine.Cancel(t.Context(), id)
			r.must(err)
			r.wait(time.Second)
		}
		cancel(ask(first))
		r.must(r.library.Change(t.Context(), func(tx *library.Tx) error { return tx.Lose(first) }))
		cancel(ask(number)) // nobody can find the first one
		r.must(r.library.Change(t.Context(), func(tx *library.Tx) error { return tx.Find(first) }))

		// Nobody relies on the first one before it was checked.
		r.must(r.library.Change(t.Context(), func(tx *library.Tx) error { return tx.Suspect(first) }))
		cancel(ask(number))
		r.must(r.library.Change(t.Context(), func(tx *library.Tx) error { return tx.Suspect(number) }))
		cancel(ask(first))
		r.must(r.library.Change(t.Context(), func(tx *library.Tx) error { return tx.Checked(first) }))
		cancel(ask(first))
		r.must(r.library.Change(t.Context(), func(tx *library.Tx) error { return tx.Checked(number) }))

		r.insert(second) // now it needs no change
		r.wait(time.Minute)
		d, err := r.engine.DryRun(t.Context(), r.spec(object{"files": r.selected("g/one/large")}))
		r.must(err)
		p := d.Details.(*Plan)
		if len(p.Tapes) != 1 || p.Tapes[0].Tape.ID != number || !slices.Equal(p.InDrive, []string{number}) {
			t.Errorf("the plan is %+v", p)
		}
		before := r.tree()
		id := r.queue(object{"files": r.selected("g/one/large")})
		r.until(id, job.Done)
		r.wantNew(before, below("restore/"+time.Now().Format(time.DateOnly), "g/one/large"))
	})
}

// What a page says before anybody restores is what the plan says then.
func TestReads(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		for _, n := range []string{"one", "two"} {
			r.put("g/"+n+"/large", 300_000)
		}
		r.put("g/new/a", 10)
		g := r.collect("g")
		r.scan()
		first, a := r.tape(g, 1, 1, func(h *hand) { h.files("g/one/large") })
		_, b := r.tape(g, 1, 2, func(h *hand) { h.files("g/one/large") })
		_, c := r.tape(g, 2, 1, func(h *hand) { h.files("g/two/large") })
		kind := r.kind
		check := func(when, want string) {
			t.Helper()
			reading, err := kind.Reads(t.Context(), collection.Selection{Folders: []collection.SelectedFolder{{Collection: g, Path: r.path("g")}}})
			r.must(err)
			d, err := r.engine.DryRun(t.Context(), r.spec(object{"folders": []object{{"collection": g, "path": r.path("g")}}}))
			r.must(err)
			p := d.Details.(*Plan)
			numbers := func(tapes []collection.OnTapes) (all []string) {
				for _, t := range tapes {
					all = append(all, t.Tape.ID)
				}
				return all
			}
			got := strings.Join(numbers(reading.Tapes), " ") + " in " + strings.Join(reading.InDrive, " ") + " never " + strings.Join(reading.CannotRead, " ")
			if got != want || !slices.Equal(numbers(p.Tapes), numbers(reading.Tapes)) || !slices.Equal(numbers(reading.Entries[0].Tapes), numbers(p.Tapes)) ||
				!slices.Equal(p.InDrive, reading.InDrive) || !slices.Equal(p.CannotRead, reading.CannotRead) {
				t.Errorf("%s, it reads %s, and the plan is %v; want %s", when, got, numbers(p.Tapes), want)
			}
		}
		change := func(f func(*library.Tx) error) { t.Helper(); r.must(r.library.Change(t.Context(), f)) }
		check("at first", a+" "+c+" in  never ")
		change(func(tx *library.Tx) error { return tx.Suspect(a) })
		check("while somebody doubts the first one", c+" "+b+" in  never ")
		change(func(tx *library.Tx) error { return tx.Suspect(b) })
		check("while both are doubted", c+" "+a+" in  never ")
		change(func(tx *library.Tx) error { return errors.Join(tx.Checked(a), tx.Checked(b)) })
		change(func(tx *library.Tx) error { return tx.Lose(a) })
		check("without the first one", c+" "+b+" in  never ")
		change(func(tx *library.Tx) error { return tx.Find(a) })
		r.insert(first)
		r.wait(time.Minute)
		check("with a tape in the drive", a+" "+c+" in "+a+" never ")
	})
}

// An older version comes back, also next to the current one.
func TestVersions(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.write("g/one/a", []byte("the first"), day)
		g := r.collect("g")
		r.scan()
		one, first := r.tape(g, 1, 1, func(h *hand) { h.files("g/one/a") })
		r.write("g/one/a", []byte("the second"), day.Add(time.Hour))
		r.scan()
		two, _ := r.tape(g, 2, 1, func(h *hand) { h.files("g/one/a") })
		r.write("g/one/a", []byte("the third, which no tape has"), day.Add(2*time.Hour))
		r.scan()
		r.insert(two)
		file := r.known("g/one/a").ID
		id := r.queue(object{"files": []object{{"id": file, "version": 1}, {"id": file, "version": 2}}, "to": r.path("back")})
		r.asks(id, first)
		r.insert(one)
		r.until(id, job.Done)
		for name, want := range map[string]string{"back/g/one/a": "the first", "back/g/one/a.version-2": "the second"} {
			if got := string(r.content(name)); got != want {
				t.Errorf("%s is %q, want %q", name, got, want)
			}
		}
		// The whole folder has the last version that a tape has, and says so.
		r.insert(two)
		id = r.queue(object{"folders": []object{{"collection": g, "path": r.path("g/one")}}, "to": r.path("all")})
		r.until(id, job.Done)
		if got := string(r.content("all/g/one/a")); got != "the second" {
			t.Errorf("the folder has %q", got)
		}
		r.says(id, "1 file comes back in an older version")
		// Nobody gets another version than the one that was asked for.
		if _, err := r.engine.Queue(t.Context(), r.spec(object{"files": []object{{"id": file, "version": 3}}})); err == nil {
			t.Error("a version that no tape has can be restored")
		}
	})
}

// A file in parts comes back from its tapes in any order.
func TestParts(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.put("g/one/huge", 700_000)
		r.put("g/one/a", 900)
		g := r.collect("g")
		r.scan()
		var tapes []*fake.Tape
		var numbers []string
		for i := range int64(3) {
			tp, number := r.tape(g, int(i+1), 1, func(h *hand) {
				h.part("g/one/huge", i*250_000, min((i+1)*250_000, 700_000))
				if i == 1 {
					h.files("g/one/a")
				}
			})
			tapes, numbers = append(tapes, tp), append(numbers, number)
		}
		before := r.tree()
		r.insert(tapes[1])
		id := r.queue(object{"items": []int64{*r.known("g/one/huge").ItemID, *r.known("g/one/a").ItemID}, "to": r.path("back")})
		r.asks(id, numbers[0])
		r.wantSome("back/g/one/a")
		if _, err := os.Stat(r.path("back/g/one/huge")); err == nil {
			t.Error("a file has its name before it is complete")
		}
		r.give(id, tapes[2], numbers[0])
		r.restart() // the parts are there after it
		r.insert(tapes[0])
		r.until(id, job.Done)
		r.wantNew(before, below("back", "g/one/huge", "g/one/a"))
	})
}

// wantSome fails the test if a file has not come back.
func (r *rig) wantSome(names ...string) {
	r.t.Helper()
	for _, name := range names {
		if _, err := os.Stat(r.path(name)); err != nil {
			r.t.Error(err)
		}
	}
}

// What cannot be a restore is refused before there is a job.
func TestRefused(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.put("g/one/large", 300_000)
		r.put("g/one/new", 10)
		r.put("other/file", 10)
		r.must(os.Symlink(r.path("other"), r.path("link")))
		g := r.collect("g")
		r.scan()
		r.tape(g, 1, 1, func(h *hand) { h.files("g/one/large") })
		large, fresh := r.selected("g/one/large"), r.selected("g/one/new")
		for name, c := range map[string]struct {
			params object
			code   fault.Code
			says   string
		}{
			"nothing":                    {object{}, fault.BadRequest, "must have something"},
			"an unknown parameter":       {object{"files": large, "dest": "/x"}, fault.BadRequest, "parameters"},
			"numbers":                    {object{"files": []int{1}}, fault.BadRequest, "parameters"},
			"another conflict":           {object{"files": large, "on_conflict": "ask"}, fault.BadRequest, "rename, skip or overwrite"},
			"photos of no photos":        {object{"photos": []object{{"collection": g}}}, fault.BadRequest, "does not have 1 entry"},
			"photos of no month":         {object{"photos": []object{{"collection": g, "first_month": "May"}}}, fault.BadRequest, "months such as"},
			"too many exceptions":        {object{"photos": []object{{"collection": g, "except": make([]int64, maxSelected)}}}, fault.BadRequest, "must not have more than"},
			"a time":                     {object{"files": large, "as_of": "2026-01-01T00:00:00Z"}, fault.BadRequest, "as_of works only for a collection of the kind Snapshot, and g is"},
			"an unknown file":            {object{"files": []object{{"id": 4711}}}, fault.BadRequest, "does not have 1 entry"},
			"an unknown version":         {object{"files": []object{{"id": large[0]["id"], "version": 9}}}, fault.BadRequest, "does not have 1 entry"},
			"an unknown folder":          {object{"folders": []object{{"collection": g, "path": r.path("h")}}}, fault.BadRequest, "does not have 1 entry"},
			"a file on no tape":          {object{"files": fresh}, fault.Conflict, "No tape"},
			"outside":                    {object{"files": large, "to": "/etc"}, fault.BadRequest, "must be a folder in"},
			"outside with dots":          {object{"files": large, "to": r.nas + "/../x"}, fault.BadRequest, "must be a folder in"},
			"through a link":             {object{"files": large, "to": r.path("link/x")}, fault.BadRequest, "link"},
			"a file":                     {object{"files": large, "to": r.path("other/file")}, fault.BadRequest, ""},
			"in a collection":            {object{"files": large, "to": r.path("g/back")}, fault.BadRequest, "folder of a collection"},
			"the folder of a collection": {object{"files": large, "to": r.path("g")}, fault.BadRequest, "folder of a collection"},
			"the folder of the backups":  {object{"files": large, "to": r.path("backup/tapeshelf")}, fault.BadRequest, "where the backups of the catalog are"},
			"in the folder of backups":   {object{"files": large, "to": r.path("backup/tapeshelf/back")}, fault.BadRequest, "where the backups of the catalog are"},
		} {
			_, err := r.engine.Queue(t.Context(), r.spec(c.params))
			f, ok := errors.AsType[*fault.Error](err)
			if !ok || f.Code != c.code || !strings.Contains(f.Message, c.says) {
				t.Errorf("%s: %v, want %s with %q", name, err, c.code, c.says)
			}
			// The page shows it next to the folder.
			if ok && c.params["to"] != nil && f.Details["field"] != "to" {
				t.Errorf("%s: the fault has the details %v", name, f.Details)
			}
		}
		// Beside the backups is no place of theirs.
		if _, err := r.engine.DryRun(t.Context(), r.spec(object{"files": large, "to": r.path("backup/other")})); err != nil {
			t.Errorf("beside the folder of the backups: %v", err)
		}
		r.put("a/b/c", 1)
		r.collect("a/b")
		if _, err := r.engine.Queue(t.Context(), r.spec(object{"files": large, "to": r.path("a")})); err == nil || !strings.Contains(err.Error(), "in it") {
			t.Errorf("a destination around a collection: %v", err)
		}
		r.free = func() int64 { return 299_999 }
		_, err := r.engine.Queue(t.Context(), r.spec(object{"files": large}))
		if f, ok := errors.AsType[*fault.Error](err); !ok || f.Code != fault.Conflict || f.Details["needed_bytes"] != int64(300_000) || f.Details["field"] != "to" {
			t.Errorf("without room: %v", err)
		}
	})
}

// Whole months of the page Photos come back, without the photos that were taken out.
func TestPhotos(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		for name, at := range map[string]time.Time{
			"g/a/1.jpg": day.AddDate(-1, 0, 0), "g/a/2.jpg": day, "g/b/3.jpg": day, "g/b/4.jpg": day.AddDate(0, 1, 0), "g/b/5.jpg": day.AddDate(1, 0, 0),
			"g/b/waits.jpg": day, "g/b/4.xmp": day,
		} {
			r.write(name, []byte(name), at)
		}
		g := r.collectAs("g", collection.Photos)
		r.scan()
		tp, number := r.tape(g, 1, 1, func(h *hand) {
			h.pack("g/pack-0001.tar", "g/a/1.jpg", "g/a/2.jpg", "g/b/3.jpg", "g/b/4.jpg", "g/b/5.jpg", "g/b/4.xmp")
		})
		r.insert(tp)
		before := r.tree()
		params := object{"photos": []object{{"collection": g, "first_month": "2019-05", "last_month": "2019-12", "tape": number, "except": []int64{r.known("g/b/3.jpg").ID}}}, "to": r.path("back")}
		d, err := r.engine.DryRun(t.Context(), r.spec(params))
		r.must(err)
		if p := d.Details.(*Plan); p.Title != "Restore 2 files" || p.Files != 2 || p.About || p.Missing != 0 || len(p.Tapes) != 1 || d.Collection != g {
			t.Errorf("the plan is %+v of %s", p, d.Collection)
		}
		id := r.queue(params)
		r.until(id, job.Done)
		r.wantNew(before, below("back", "g/a/2.jpg", "g/b/4.jpg"))
		r.says(id, "2 files were restored")
	})
}

// A list that is longer than a page comes back without gaps, and no file twice.
func TestManyFiles(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		var names []string
		for i := range 1100 {
			name := fmt.Sprintf("g/%02d/%04d", i%7, i)
			r.write(name, []byte(name), day)
			names = append(names, name)
		}
		g := r.collect("g")
		r.scan()
		tp, _ := r.tape(g, 1, 1, func(h *hand) { h.pack("g/pack-0001.tar", names...) })
		r.insert(tp)
		before := r.tree()
		id := r.queue(object{"folders": []object{{"collection": g, "path": r.path("g")}}, "files": r.selected(names[3]), "to": r.path("back")})
		r.until(id, job.Done)
		r.wantNew(before, below("back", names...))
		r.says(id, "1100 files were restored")
	})
}

// At every moment, the job names the tape that it reads or asks for, in whatever order they come:
// somebody puts a tape into the drive because of that.
func TestNamesTheTapeThatItNeeds(t *testing.T) {
	t.Parallel()
	for name, order := range map[string][]int{"in the order of the job": {0, 1, 2}, "the last one first": {2, 0, 1}, "backwards": {2, 1, 0}} {
		t.Run(name, func(t *testing.T) {
			with(t, func(t *testing.T, r *rig) {
				var tapes []*fake.Tape
				var numbers []string
				for _, n := range []string{"one", "two", "three"} {
					r.put("g/"+n+"/large", 300_000)
				}
				g := r.collect("g")
				r.scan()
				for i, n := range []string{"one", "two", "three"} {
					tp, number := r.tape(g, i+1, 1, func(h *hand) { h.files("g/" + n + "/large") })
					tapes, numbers = append(tapes, tp), append(numbers, number)
				}
				other, _ := r.shelf.AddTape(fake.TapeOptions{Generation: 5, Capacity: capacity})
				id := r.queue(object{"folders": []object{{"collection": g, "path": r.path("g")}}, "to": r.path("back")})

				left, read := slices.Clone(numbers), []string(nil)
				says := func(when string, j *job.Job, now string) {
					t.Helper()
					want := append(slices.Clone(read), now)
					for _, number := range left {
						if number != now {
							want = append(want, number)
						}
					}
					if !slices.Equal(j.Tapes, want) || j.TapeIndex != len(read)+1 || j.TapeCount != len(numbers) || !slices.Equal(j.PresentTapes(), []string{now}) {
						t.Errorf("%s, the job names %v, tape %d of %d of %v, want %s of %v", when, j.PresentTapes(), j.TapeIndex, j.TapeCount, j.Tapes, now, want)
					}
				}
				for i, at := range order {
					says("while it waits", r.asks(id, left[0]), left[0])
					says("after a wrong tape", r.give(id, other, left[0]), left[0])
					reads := 0
					r.onReached(func(ctx context.Context, _ string) error {
						if reads++; t.Failed() {
							return nil // one of them is enough
						}
						j, err := r.engine.Get(ctx, id)
						r.must(err)
						says("while it reads", j, numbers[at])
						return nil
					})
					if i+1 == len(order) {
						r.insert(tapes[at])
						r.until(id, job.Done)
					} else {
						next := slices.DeleteFunc(slices.Clone(left), func(n string) bool { return n == numbers[at] })
						r.give(id, tapes[at], next[0])
						left = next
					}
					if reads == 0 {
						t.Errorf("nobody has looked at the job while it read %s", numbers[at])
					}
					r.onReached(nil)
					read = append(read, numbers[at])
				}
				if j := r.get(id); !slices.Equal(j.Tapes, read) || j.TapeIndex != 3 || j.TapeCount != 3 {
					t.Errorf("in the history, it is at tape %d of %d of %v, want %v", j.TapeIndex, j.TapeCount, j.Tapes, read)
				}
			})
		})
	}
}
