package scan

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/schedule"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
)

// hold makes the scan wait at a folder until release is called.
func (r *rig) hold(folder string) (release func()) {
	reached, free := make(chan struct{}), make(chan struct{})
	first := true
	r.nas.onList = func(path string) {
		if path == folder && first {
			first = false
			close(reached)
			<-free
		}
	}
	return func() { <-reached; close(free) }
}

func TestCancel(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.write("a/1/x=one", "a/2/y=two", "a/3/z=three")
		r.scan()
		r.remove("a/1/x")
		r.write("a/1/new=four")
		release := r.hold("a/3")
		_, err := r.Start(r.t.Context(), Options{})
		r.must(err)
		settle()
		s, err := r.Cancel(r.t.Context())
		r.must(err)
		if s.State != Walking {
			t.Errorf("the state is %s", s.State)
		}
		release()
		settle()
		s = r.now()
		if s.State != Idle || s.Result != Cancelled || s.FinishedAt == nil {
			t.Errorf("the status is %+v", s)
		}
		// Nothing is gone, and the folder was not scanned.
		if got := r.files("all"); got["a/1/x"] != "present" {
			t.Errorf("the files are %v", got)
		}
		sources, err := r.Catalog.Sources(r.t.Context(), r.slugs["all"])
		if err != nil || sources[0].Scan != 1 {
			t.Errorf("the sources are %+v, %v", sources, err)
		}
		r.wantProblems(r.scan())
		r.want("a/1/x=deleted", "a/1/new=present", "a/2/y=present", "a/3/z=present")

		if s, err = r.Cancel(r.t.Context()); err != nil || s.Result != Complete {
			t.Errorf("a cancel without a scan: %+v, %v", s, err)
		}
	})
}

// The user can also cancel while files are read, and that takes no longer than a
// block.
func TestCancelWhileReading(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.write("a/x=one", "a/y=two")
		r.scan()
		r.touch("a/x", old.Add(time.Hour))
		r.remove("a/y")
		r.nas.onOpen = func(string) {
			if s := r.now(); s.State != Reading || s.ToRead.Files != 1 {
				t.Errorf("the status is %+v", s)
			}
			_, err := r.Cancel(r.t.Context())
			r.must(err)
		}
		if s := r.scan(); s.Result != Cancelled || s.Changes != (catalog.Changes{}) {
			t.Errorf("the status is %+v", s)
		}
		r.want("a/x=present", "a/y=present")
	})
}

func TestOneScanAtATime(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.mount("cloud", "onedrive", storage.Cloud)
		r.write("a/x=one", "cloud/y=two")
		release := r.hold("a")
		first, err := r.Start(r.t.Context(), Options{})
		r.must(err)
		settle()
		second, err := r.Start(r.t.Context(), Options{})
		r.must(err)
		if second.State != Walking || !second.StartedAt.Equal(*first.StartedAt) {
			t.Errorf("the second start returns %+v", second)
		}
		// This one wants more, so it follows.
		_, err = r.Start(r.t.Context(), Options{IncludeCloud: true})
		r.must(err)
		release()
		settle()
		if r.nas.lists["a"] != 2 || r.nas.lists["cloud"] != 1 {
			t.Errorf("the folders were listed %v", r.nas.lists)
		}
		scans, err := r.Catalog.LastScans(r.t.Context(), 10)
		if err != nil || len(scans) != 2 {
			t.Errorf("there were %d scans, %v", len(scans), err)
		}
	})
}

// A job has the disk for itself, but a scan can still list the folders.
func TestJobsComeFirst(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.write("a/x=one", "a/y=two")
		r.scan()
		r.opened()
		r.use(57)
		r.touch("a/x", old.Add(time.Hour))
		r.write("a/new=four")
		time.Sleep(time.Minute)
		_, err := r.Start(r.t.Context(), Options{})
		r.must(err)
		time.Sleep(time.Hour)
		s := r.now()
		if s.State != Reading || s.WaitsForJob != 57 || s.Changes.New != 1 {
			t.Errorf("the status is %+v", s)
		}
		if got := r.opened(); len(got) != 0 {
			t.Errorf("opened %q", got)
		}

		// "Scan now" begins a new one, which lists everything again.
		r.write("a/newer=five")
		_, err = r.Start(r.t.Context(), Options{})
		r.must(err)
		time.Sleep(time.Minute)
		if s = r.now(); s.State != Reading || s.WaitsForJob != 57 || s.Changes.New != 1 {
			t.Errorf("the status is %+v", s)
		}

		r.use(0)
		time.Sleep(time.Minute)
		if s = r.now(); s.State != Idle || s.Result != Complete || s.WaitsForJob != 0 || s.Unread.Files != 0 {
			t.Errorf("the status is %+v", s)
		}
		r.want("a/x=present", "a/y=present", "a/new=present", "a/newer=present")
	})
}

// A job that begins while a file is read stops the reading.
func TestAJobInterruptsReading(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.write("a/x=one")
		r.nas.onOpen = func(string) {
			r.use(58)
			time.Sleep(lookEvery)
		}
		_, err := r.Start(r.t.Context(), Options{})
		r.must(err)
		time.Sleep(time.Hour)
		if s := r.now(); s.Unread.Files != 1 || s.State != Idle {
			t.Errorf("the status is %+v", s)
		}
		r.nas.mu.Lock()
		r.nas.onOpen = nil
		r.nas.mu.Unlock()
		r.use(0)
		time.Sleep(time.Minute)
		r.want("a/x=present")
		if n := r.nas.opens["a/x"]; n != 2 {
			t.Errorf("the file was opened %d times", n)
		}
	})
}

// The speed of a mount is measured without anybody else reading.
func TestMeasuringComesFirst(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.write("a/x=one")
		r.nas.measuring = true
		_, err := r.Start(r.t.Context(), Options{})
		r.must(err)
		time.Sleep(time.Minute)
		if len(r.nas.lists) != 0 || r.now().State != Walking {
			t.Errorf("listed %v while a speed is measured", r.nas.lists)
		}
		r.nas.mu.Lock()
		r.nas.measuring = false
		r.nas.mu.Unlock()
		time.Sleep(time.Minute)
		r.want("a/x=present")
	})
}

func TestTheNightlyScan(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		scans := func() int {
			list, err := r.Catalog.LastScans(r.t.Context(), 100)
			r.must(err)
			return len(list)
		}
		time.Sleep(48 * time.Hour)
		if n := scans(); n != 0 || r.now().NextAt != nil {
			t.Fatalf("%d scans, although they are switched off", n)
		}
		r.mu.Lock()
		r.nightly = &schedule.Daily{Hour: 3}
		r.mu.Unlock()
		time.Sleep(time.Hour) // the first is late at once
		if n := scans(); n != 1 {
			t.Fatalf("%d scans", n)
		}
		time.Sleep(3 * 24 * time.Hour)
		if n := scans(); n != 4 {
			t.Errorf("%d scans after three more days", n)
		}
		s := r.now()
		if s.NextAt == nil || s.NextAt.Local().Hour() != 3 || !s.NextAt.After(time.Now()) || s.NextAt.After(time.Now().Add(24*time.Hour)) {
			t.Errorf("the next scan is at %v", s.NextAt)
		}
	})
}

func TestRestart(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.write("a/1/x=one", "a/2/y=two", "a/2/z=three")
		r.scan()
		before := r.now()
		r.end()
		r.make()
		r.run()
		// The last scan is still known.
		if s := r.now(); s.Result != Complete || s.Found != before.Found || s.Changes != before.Changes || !s.FinishedAt.Equal(before.FinishedAt.Truncate(time.Second)) {
			t.Errorf("the status is %+v, want %+v", s, before)
		}

		// The server stops in the middle.
		r.remove("a/1/x")
		release := r.hold("a/2")
		_, err := r.Start(r.t.Context(), Options{})
		r.must(err)
		settle()
		ended, end := make(chan struct{}), r.end
		go func() { end(); close(ended) }()
		settle()
		release()
		<-ended
		if got := r.files("all"); got["a/1/x"] != "present" {
			t.Errorf("the files are %v", got)
		}
		r.make()
		r.nightly = &schedule.Daily{Hour: 3}
		r.run()
		// The scan is repeated at once, and finds what was missing.
		if s := r.now(); s.State != Idle || s.Result != Complete || s.Changes.Gone != 1 {
			t.Errorf("the status is %+v", s)
		}
		r.want("a/1/x=deleted", "a/2/y=present", "a/2/z=present")
	})
}

// Also if no scan begins by itself at night, somebody has asked for the one that was interrupted.
func TestAnInterruptionWithoutANightlyScan(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.write("a/x=one")
		_, err := r.Catalog.StartScan(t.Context(), time.Now())
		r.must(err)
		r.run()
		defer r.end()
		if s := r.now(); s.State != Idle || s.Result != Complete {
			t.Errorf("the status is %+v", s)
		}
		time.Sleep(25 * time.Hour)
		if scans, err := r.Catalog.LastScans(t.Context(), 10); err != nil || len(scans) != 2 {
			t.Errorf("%d scans, %v, want no other one", len(scans), err)
		}
	})
}

// A scan that stops the server each time must not do so forever.
func TestARepeatedInterruption(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.nightly = &schedule.Daily{Hour: 3}
		r.write("a/x=one")
		for range 2 {
			_, err := r.Catalog.StartScan(t.Context(), time.Now())
			r.must(err)
		}
		r.run()
		defer r.end()
		if s := r.now(); s.State != Idle || s.Result != Interrupted || s.StartedAt == nil || s.FinishedAt != nil {
			t.Errorf("the status is %+v", s)
		}
		time.Sleep(25 * time.Hour)
		if s := r.now(); s.Result != Complete {
			t.Errorf("the status is %+v", s)
		}
	})
}

// The user changes the folders of a collection while a scan runs.
func TestCollectionsChangeDuringTheScan(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.write("a/x=one", "b/y=two")
		added := false
		r.nas.onList = func(path string) {
			if path == "b" && !added { // in no collection yet
				added = true
				r.source("all", "b")
			}
		}
		r.scan()
		r.want("a/x=present", "b/y=present")
		scans, err := r.Catalog.LastScans(r.t.Context(), 10)
		if err != nil || len(scans) != 2 {
			t.Errorf("%d scans, %v, want another one at once", len(scans), err)
		}
		sources, err := r.Catalog.Sources(r.t.Context(), r.slugs["all"])
		if err != nil || len(sources) != 2 || sources[0].Scan != 2 || sources[1].Scan != 2 {
			t.Errorf("the sources are %+v, %v", sources, err)
		}
	})
}

// The user leaves out a folder while a scan runs. Its files must not come back.
func TestAFolderThatIsLeftOutDuringTheScan(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.write("a/in/x=one", "a/out/y=two", "a/out/z=three", "a/z last/w=four")
		r.scan()
		r.archive("a/out/y")
		r.write("a/out/y=two more", "a/out/new=five")
		r.remove("a/out/z")
		left := false
		r.nas.onList = func(path string) {
			if path == "a/z last" && !left { // when the changes are found, but not stored
				left = true
				_, err := r.collections.SetExclusions(r.t.Context(), []string{r.root + "/a/out"})
				r.must(err)
			}
		}
		r.wantProblems(r.scan())
		// Only what is on tape is left. The second scan was complete.
		r.want("a/in/x=present", "a/out/y=left", "a/z last/w=present")
		sources, err := r.Catalog.Sources(r.t.Context(), r.slugs["all"])
		if err != nil || sources[0].Scan != 3 {
			t.Errorf("the sources are %+v, %v", sources, err)
		}

		// When the folder belongs to the collection again, its files are found again.
		_, err = r.collections.SetExclusions(r.t.Context(), nil)
		r.must(err)
		r.wantChanges(r.scan(), catalog.Changes{New: 1, Changed: 1})
		r.want("a/in/x=present", "a/out/y=present", "a/out/new=present", "a/z last/w=present")
	})
}

// A file that comes back unchanged is found, and needs no tape.
func TestFilesThatLeftComeBack(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.write("a/in/x=one", "a/out/y=two", "a/out/touched=three")
		r.scan()
		r.archive("a/in/x", "a/out/y", "a/out/touched")
		_, err := r.collections.SetExclusions(r.t.Context(), []string{r.root + "/a/out"})
		r.must(err)
		r.wantChanges(r.scan(), catalog.Changes{})
		r.want("a/in/x=present", "a/out/y=left", "a/out/touched=left")
		r.touch("a/out/touched", old.Add(time.Hour))
		_, err = r.collections.SetExclusions(r.t.Context(), nil)
		r.must(err)
		r.wantChanges(r.scan(), catalog.Changes{Returned: 2})
		r.want("a/in/x=present", "a/out/y=present", "a/out/touched=present")
		if n := r.waiting(); n != 0 {
			t.Errorf("%d files wait for a tape, want none", n)
		}
	})
}

// A file goes out of the collection after the scan has found where it was moved to.
func TestAMoveIntoAFolderThatIsLeftOut(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.write("a/in/x=one", "a/in/stays=three", "a/out/y=two")
		r.scan()
		r.archive("a/in/x", "a/out/y")
		r.rename("a/in/x", "a/out/x")
		r.nas.onOpen = func(string) { // before the move is recorded
			_, err := r.collections.SetExclusions(r.t.Context(), []string{r.root + "/a/out"})
			r.must(err)
		}
		r.wantProblems(r.scan())
		r.want("a/in/x=deleted", "a/in/stays=present", "a/out/y=left")
	})
}

func TestAFailedScan(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.write("a/x=one")
		r.scan()
		r.remove("a/x")
		r.write("a/y=two")
		real := r.record
		r.record = func(context.Context, catalog.Batch) (catalog.Changes, error) {
			return catalog.Changes{}, errors.New("the disk is full")
		}
		if s := r.scan(); s.Result != Failed {
			t.Errorf("the status is %+v", s)
		}
		r.want("a/x=present")
		r.record = real
		r.scan()
		r.want("a/x=deleted", "a/y=present")
	})
}

func TestEvents(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.write("a/1/x=one", "a/2/y=two")
		r.scan()
		var got []string
		sub := r.Bus.Subscribe()
		defer sub.Close()
		r.nas.onList = func(path string) {
			if path != "" {
				time.Sleep(3 * time.Second)
			}
		}
		_, err := r.Start(r.t.Context(), Options{})
		r.must(err)
		for range 100 {
			settle()
			for more := true; more; {
				select {
				case e := <-sub.C:
					switch e.Event.(type) {
					case events.ScanProgress:
						got = append(got, "progress")
					case events.ScanDone:
						got = append(got, "done")
						if s := r.now(); s.State != Idle || s.Result != Complete {
							t.Errorf("at the end, the status is %+v", s)
						}
					default:
						t.Errorf("event %T", e.Event)
					}
				default:
					more = false
				}
			}
			time.Sleep(100 * time.Millisecond)
		}
		// One at the start, some while the folders are listed, and one at the end.
		if len(got) < 3 || len(got) > 12 || got[len(got)-1] != "done" {
			t.Errorf("the events are %q", got)
		}
		for _, e := range got[:len(got)-1] {
			if e != "progress" {
				t.Errorf("the events are %q", got)
			}
		}
	})
}
