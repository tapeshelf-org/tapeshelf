package setup

import (
	"context"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
)

const mb = int64(1_000_000)

func TestStoragePage(t *testing.T) {
	for _, s := range fixture.Scenarios {
		a := fixture.Open(s)
		rd, live := newLive(a)
		rec := ask(NewStorage(rd, live, a).Page, "GET", "/setup/storage")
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
		"fine": func(s *app.Storage) {
			s.Mounts = s.Mounts[4:5]
			s.Own[1].FreeBytes = 900 * gb
		},
	} {
		s := sampleStorage(t, change)
		check(t, "storage-mounts-"+name, Mounts(newMounts(s)))
		check(t, "storage-notes-"+name, StorageNotes(newStorageNotes(s)))
	}
}

// An advice is there once, with the names or the number of the folders.
func TestAdvice(t *testing.T) {
	titles := func(s app.Storage) []string {
		var all []string
		for _, a := range newAdvice(s) {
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

// Without a staging folder, nothing can be copied there.
func TestNoStaging(t *testing.T) {
	s := sampleStorage(t, func(s *app.Storage) { s.Mounts, s.Own[1].State = s.Mounts[6:], storage.Missing })
	if vm := newMounts(s).Rows[0]; vm.Freeze != copy.SetupMountChecked {
		t.Errorf("the table says %q", vm.Freeze)
	}
	advice := newAdvice(s)
	if last := advice[len(advice)-1]; !strings.Contains(last.Text, "written directly") {
		t.Errorf("the advice is %+v", last)
	}
}

func TestFasterThanTheDrive(t *testing.T) {
	s := sampleStorage(t, func(s *app.Storage) {
		s.Drives = []drives.Drive{drive(func(d *drives.Drive) { d.Generation = 9 })}
		s.Limits.TapeBytes, s.Limits.DriveBytesPerSecond = s.Drives[0].Generation.Native()
		s.Mounts = s.Mounts[:1]
		s.Mounts[0].Speed.BytesPerSecond = s.Limits.DriveBytesPerSecond - mb
	})
	if text := newAdvice(s)[0].Text; strings.Contains(text, "A full tape takes") {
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
	h := NewStorage(rd, live, a)
	if rec := ask(h.Check, "POST", "/storage/mounts/check"); rec.Code != 200 || !strings.HasPrefix(rec.Body.String(), `<section id="`+mountsID+`"`) || a.checks != 1 {
		t.Errorf("%d after %d checks: %s", rec.Code, a.checks, rec.Body)
	}
	a.err = fault.New(fault.Conflict, "Job 57 is using the drive and your files now.")
	if rec := ask(h.Check, "POST", "/storage/mounts/check"); rec.Code != 409 || !strings.Contains(rec.Body.String(), "Job 57 is using") {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}

// The example works as it is, so it needs everything that compose.yml has, except the
// folder of the backup, which must exist before.
func TestComposeExample(t *testing.T) {
	file, err := os.ReadFile("../../../../compose.yml")
	if err != nil {
		t.Fatal(err)
	}
	parse := func(text []byte) map[string]any {
		var content struct{ Services map[string]map[string]any }
		if err := yaml.Unmarshal(text, &content); err != nil {
			t.Fatal(err)
		}
		return content.Services["tapeshelf"]
	}
	shown, real := parse([]byte(copy.SetupCompose)), parse(file)
	var volumes []any
	for _, v := range real["volumes"].([]any) {
		if !strings.Contains(v.(string), "backup") {
			volumes = append(volumes, v)
		}
	}
	real["volumes"] = volumes
	if !reflect.DeepEqual(shown, real) {
		t.Errorf("the page shows\n%v\nand compose.yml has\n%v", shown, real)
	}
}
