package setup

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/settings"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

func clock() time.Time { return fixture.Now }

const mb = int64(1_000_000)

func TestStoragePage(t *testing.T) {
	for _, s := range fixture.Scenarios {
		a := fixture.Open(s)
		rd, live := newLive(a)
		rec := ask(NewStorage(rd, live, a, clock).Page, "GET", "/setup/storage")
		checkPage(t, "storage-page-"+string(s), rec, mountsID, notesID)
	}
}

// sampleStorage is the storage of the mockup after a change, with the advice that fits.
func sampleStorage(t *testing.T, change func(*app.Storage)) app.Storage {
	t.Helper()
	s, err := fixture.Open(fixture.FreshInstall).Storage(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// This scenario has no staging folder, which is a case of its own.
	s.Own[1].State, s.Own[1].Filesystem, s.Own[1].FreeBytes = storage.Available, "ext4", 1800*gb
	change(&s)
	storage.Advise(s.Mounts, s.Limits)
	for i, o := range s.Own {
		s.Own[i].Advice = storage.AdviseOwn(o, s.Limits)
	}
	return s
}

// What no scenario has.
func TestStorageStates(t *testing.T) {
	for name, change := range map[string]func(*app.Storage){
		"nothing": func(s *app.Storage) {
			s.Mounts, s.Drives = nil, nil
			s.Limits.TapeBytes, s.Limits.DriveBytesPerSecond = 0, 0
		},
		// Every mount is at another point of the check.
		"checking": func(s *app.Storage) {
			for i, state := range []storage.SpeedState{storage.Measured, storage.Measuring, storage.Waiting, storage.NotMeasured, storage.TooLittleData, storage.Failed, storage.Measured} {
				s.Mounts[i].Speed.State = state
				if state != storage.Measured {
					s.Mounts[i].Speed.BytesPerSecond = 0
				}
			}
		},
		"lost": func(s *app.Storage) {
			s.Mounts[0].State, s.Mounts[1].State = storage.Unreachable, storage.Unreachable
			s.Mounts[2].SourcePath = "/films"
			s.Own[0].State, s.Own[1].State = storage.ReadOnly, storage.Missing
		},
		// The share of the films is mounted once more for the backups.
		"backups": func(s *app.Storage) {
			s.Mounts = s.Mounts[2:3]
			s.Backups = []app.BackupPlace{
				{Folder: "/storage/movies/tapeshelf", Another: true},
				{Folder: "/storage/backup/tapeshelf", Collection: "home", Name: "Home"},
				{Folder: "/storage/photos/tapeshelf", Another: true, Collection: "photos", Name: "Photos", Chosen: true},
			}
		},
		"fine": func(s *app.Storage) {
			s.Mounts = s.Mounts[4:5]
			s.Own[1].FreeBytes = 900 * gb
		},
	} {
		s := sampleStorage(t, change)
		check(t, "storage-mounts-"+name, settings.Mounts(settings.NewMounts(s, mountsID)))
		check(t, "storage-notes-"+name, StorageNotes(newStorageNotes(s, nil, settings.ComputerStates{})))
	}
}

// An advice is there once, with the names or the number of the folders.
func TestAdvice(t *testing.T) {
	titles := func(s app.Storage) []string {
		var all []string
		for _, a := range newAdvice(s, nil) {
			all = append(all, a.Title)
		}
		return all
	}
	for name, tt := range map[string]struct {
		change func(*app.Storage)
		want   []string
	}{
		"as in the mockup": {func(*app.Storage) {}, []string{
			"4 network folders read at 96 to 108 MB/s, the drive writes up to 140 MB/s", "5 folders can't be frozen",
			"/storage/cloud reads at 18 MB/s", "/storage/home is writable",
		}},
		"two": {func(s *app.Storage) { s.Mounts = s.Mounts[:2] }, []string{
			"/storage/games and /storage/photos read at 108 MB/s, the drive writes up to 140 MB/s", "/storage/games and /storage/photos can't be frozen",
		}},
		"lost": {func(s *app.Storage) { s.Mounts = s.Mounts[6:]; s.Mounts[0].State = storage.Unreachable }, []string{"/storage/cloud does not answer"}},
		"all lost": {func(s *app.Storage) {
			for i := range s.Mounts {
				s.Mounts[i].State = storage.Unreachable
			}
		}, []string{"7 folders do not answer"}},
		"broken": {func(s *app.Storage) {
			s.Mounts = s.Mounts[4:5]
			s.Mounts[0].Speed = storage.Speed{State: storage.Failed}
		}, []string{"/storage/projects could not be read"}},
		"no drive": {func(s *app.Storage) { s.Mounts, s.Limits.DriveBytesPerSecond = s.Mounts[:1], 0 }, []string{"/storage/games can't be frozen"}},
	} {
		if got := titles(sampleStorage(t, tt.change)); !slices.Equal(got, tt.want) {
			t.Errorf("%s: %q, want %q", name, got, tt.want)
		}
	}
}

// A full bar is the speed of the drive, so the bar of a network of one gigabit is not empty. Without
// a drive there is nothing to compare a speed with.
func TestBarsComparedWithTheDrive(t *testing.T) {
	s := sampleStorage(t, func(s *app.Storage) {
		s.Mounts = s.Mounts[:3]
		for i, speed := range []int64{113, 140, 1850} {
			s.Mounts[i].Speed.BytesPerSecond = speed * mb
		}
	})
	vm := settings.NewMounts(s, mountsID)
	for i, want := range []int{80, 100, 100} {
		if m := vm.Rows[i]; m.Pct != want || !m.HasBar {
			t.Errorf("%s has a bar of %d %%, want %d", m.Speed, m.Pct, want)
		}
	}
	if !strings.Contains(vm.Found, "a full bar is the 140 MB/s of the drive") {
		t.Errorf("the page does not say what a full bar is: %q", vm.Found)
	}
	s.Limits.DriveBytesPerSecond = 0
	vm = settings.NewMounts(s, mountsID)
	if m := vm.Rows[0]; m.HasBar || m.Speed != "113 MB/s" || strings.Contains(vm.Found, "bar") {
		t.Errorf("without a drive: %+v, %q", m, vm.Found)
	}
}

// Without a staging folder, nothing can be copied there.
func TestNoStaging(t *testing.T) {
	s := sampleStorage(t, func(s *app.Storage) { s.Mounts, s.Own[1].State = s.Mounts[6:], storage.Missing })
	if vm := settings.NewMounts(s, mountsID).Rows[0]; vm.Freeze != copy.SetupMountChecked {
		t.Errorf("the table says %q", vm.Freeze)
	}
	advice := newAdvice(s, nil)
	if last := advice[len(advice)-1]; !strings.Contains(last.Text, "written directly") {
		t.Errorf("the advice is %+v", last)
	}
}

// A folder that would stop the tape is named before the first one is written, with the way to
// the steps, and the advice for folders that go through the buffer does not say the opposite.
func TestNeedsBuffer(t *testing.T) {
	a := fixture.Open(fixture.FreshInstall)
	b, err := a.Buffer(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	vm := newStorageNotes(sampleStorage(t, func(*app.Storage) {}), b.Sources, settings.ComputerStates{})
	first := vm.Advice[0]
	if first.Title != "/storage/cloud is too slow for the drive" || first.Link.Href != routes.SettingsBuffer() ||
		!strings.Contains(first.Text, "at 18 MB/s, and the drive needs at least 47 MB/s. A full LTO-5 tape would stop about 3,615 times") {
		t.Errorf("%+v", first)
	}
	for _, a := range vm.Advice[1:] {
		if strings.Contains(a.Title, "/storage/cloud") {
			t.Errorf("the folder is there twice: %+v", a)
		}
	}
	// What happens now is for the pages with the job.
	for _, a := range vm.Advice {
		if strings.Contains(a.Title, "/storage/projects is too slow") {
			t.Errorf("%+v", a)
		}
	}
}

func TestFasterThanTheDrive(t *testing.T) {
	s := sampleStorage(t, func(s *app.Storage) {
		s.Drives = []drives.Drive{drive(func(d *drives.Drive) { d.Generation = 9 })}
		s.Limits.TapeBytes, s.Limits.DriveBytesPerSecond = s.Drives[0].Generation.Native()
		s.Mounts = s.Mounts[:1]
		s.Mounts[0].Speed.BytesPerSecond = s.Limits.DriveBytesPerSecond - mb
	})
	if text := newAdvice(s, nil)[0].Text; strings.Contains(text, "A full tape takes") {
		t.Errorf("it compares two times that are the same: %s", text)
	}
}

type checker struct {
	*fixture.App
	err    error
	checks int
}

func (a *checker) CheckStorage(context.Context) (app.Storage, error) {
	a.checks++
	return app.Storage{}, a.err
}

func TestCheckAgain(t *testing.T) {
	a := &checker{App: fixture.Open(fixture.FreshInstall)}
	rd, live := newLive(a.App)
	h := NewStorage(rd, live, a, clock)
	if rec := ask(h.Check, "POST", "/storage/mounts/check"); rec.Code != 200 || !strings.HasPrefix(rec.Body.String(), `<section id="`+mountsID+`"`) || a.checks != 1 {
		t.Errorf("%d after %d checks: %s", rec.Code, a.checks, rec.Body)
	}
	a.err = fault.New(fault.Conflict, "Job 57 is using the drive and your files now.")
	if rec := ask(h.Check, "POST", "/storage/mounts/check"); rec.Code != 409 || !strings.Contains(rec.Body.String(), "Job 57 is using") {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}
