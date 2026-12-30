package scan

import (
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/guard"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
)

// A scan says where it is. When nothing comes from there for a minute, it says since when, and
// tells the open pages, which hear nothing else then.
func TestWhereAScanIs(t *testing.T) {
	test(t, func(r *rig) {
		r.write("a/one/x=1", "a/two/y=2", "a/z=3")
		var began time.Time
		r.nas.onList = func(path string) {
			if path == "a/two" {
				began = time.Now()
				time.Sleep(3 * time.Minute)
			}
		}
		_, err := r.Start(t.Context(), Options{})
		r.must(err)
		settle()
		s, err := r.Status(t.Context())
		r.must(err)
		if s.State != Walking || s.Folder != "/storage/a/two" || s.QuietSince != nil || s.Found.Files != 2 {
			t.Errorf("at first: %q, quiet %v, %+v", s.Folder, s.QuietSince, s.Found)
		}
		time.Sleep(QuietAfter - time.Second)
		if s, err = r.Status(t.Context()); err != nil || s.QuietSince != nil {
			t.Errorf("within the first minute: %+v, %v", s.QuietSince, err)
		}
		time.Sleep(15 * time.Second)
		if s, err = r.Status(t.Context()); err != nil || s.QuietSince == nil || s.QuietSince.Sub(began).Abs() > time.Second || s.Folder != "/storage/a/two" {
			t.Errorf("after a minute: %q, %v, %v", s.Folder, s.QuietSince, err)
		}
		time.Sleep(3 * time.Minute)
		settle()
		if s, err = r.Status(t.Context()); err != nil || s.State != Idle || s.Folder != "" || s.QuietSince != nil || s.Found.Files != 3 {
			t.Errorf("at the end: %+v, %v", s, err)
		}
	})
}

// The pages hear once about a scan that hangs, and not all the time.
func TestAQuietScanTellsThePages(t *testing.T) {
	test(t, func(r *rig) {
		r.write("a/two/y=2")
		r.nas.hangs = "a/two"
		_, err := r.Start(t.Context(), Options{})
		r.must(err)
		time.Sleep(5 * time.Second)
		before := r.Bus.LastID()
		time.Sleep(QuietAfter + 10*time.Second)
		settle()
		if got := r.Bus.LastID() - before; got != 1 {
			t.Errorf("%d events about a scan from which nothing comes, want 1", got)
		}
		_, err = r.Cancel(t.Context())
		r.must(err)
		settle()
		if s, err := r.Status(t.Context()); err != nil || s.State != Idle || s.Folder != "" {
			t.Errorf("after the end: %+v, %v", s, err)
		}
	})
}

// A disk that hangs is not hidden by another one, on which the scan goes on.
func TestTheDiskThatIsSilentCounts(t *testing.T) {
	test(t, func(r *rig) {
		r.write("a/x=1", "share/y=2")
		r.mount("share", "nas:/share", storage.Network)
		r.nas.onList = func(path string) {
			switch {
			case path == "share":
				time.Sleep(2 * time.Minute)
			case strings.HasPrefix(path, "a"):
				time.Sleep(90 * time.Second)
			}
		}
		_, err := r.Start(t.Context(), Options{})
		r.must(err)
		time.Sleep(100 * time.Second) // the other disk has brought something 10 seconds ago
		if s, err := r.Status(t.Context()); err != nil || s.Folder != "/storage/share" || s.QuietSince == nil {
			t.Errorf("%q, %v, %v", s.Folder, s.QuietSince, err)
		}
		time.Sleep(2 * time.Minute)
		settle()
	})
}

// While a job needs the disk, the scan waits on purpose, and is in no folder.
func TestAScanThatWaitsIsNotQuiet(t *testing.T) {
	test(t, func(r *rig) {
		s := Status{State: Reading, WaitsForJob: 57}
		r.spots = map[string]spot{"disk": {"a", time.Now().Add(-time.Hour)}}
		if r.where(&s); s.Folder != "" || s.QuietSince != nil {
			t.Errorf("%q, %v", s.Folder, s.QuietSince)
		}
		s.WaitsForJob = 0
		if r.where(&s); s.Folder != "/storage/a" || s.QuietSince == nil {
			t.Errorf("%q, %v", s.Folder, s.QuietSince)
		}
	})
}

// While a scan tries a share once more, it says so. The numbers never count a file twice, and nobody
// reads that the share has been silent since before it was asked again.
func TestWhereASecondTryIs(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		first := r.share()
		r.write("a/later=1")
		onDisk := catalog.Amount{Files: 2, Bytes: 4}
		r.fault("share/z/b", guard.ErrNoAnswer) // so it stops after share/rest and share/z
		var asked time.Time
		var second Status
		look := func(when string, found catalog.Amount, quiet bool) {
			s, err := r.Status(t.Context())
			r.must(err)
			if !s.Again || s.State != Walking || s.Folder != "/storage/share" || s.Found != found || (s.QuietSince != nil) != quiet {
				t.Errorf("%s: again %t, %s, %q, found %+v, quiet since %v", when, s.Again, s.State, s.Folder, s.Found, s.QuietSince)
			}
			if quiet && s.QuietSince != nil && s.QuietSince.Sub(asked).Abs() > time.Second {
				t.Errorf("%s: quiet since %v, and it was asked at %v", when, s.QuietSince, asked)
			}
			second = s
		}
		r.onShare(func(try int) {
			switch asked = time.Now(); try {
			case 1:
				if s, err := r.Status(t.Context()); err != nil || s.Again {
					t.Errorf("the first try is called the second one, %v", err)
				}
			case 2:
				// What the first try has found of the share still counts.
				before, err := r.Status(t.Context())
				r.must(err)
				if before.Found.Files <= onDisk.Files {
					t.Errorf("found %+v before the share answers", before.Found)
				}
				look("just asked", before.Found, false)
				time.Sleep(QuietAfter + time.Second)
				look("asked for a minute", before.Found, true)
				r.fault("share/z/b", nil)
			case 3:
				look("the second try begins", onDisk, false)
				time.Sleep(QuietAfter - time.Second)
				look("within the first minute", onDisk, false)
			}
		})
		_, err := r.Start(t.Context(), Options{})
		r.must(err)
		time.Sleep(5 * time.Minute)
		settle()
		s, err := r.Status(t.Context())
		r.must(err)
		if second.State == "" || s.State != Idle || s.Again || s.Folder != "" || s.QuietSince != nil {
			t.Errorf("at the end: %+v", s)
		}
		if want := (catalog.Amount{Files: first.Found.Files + 1, Bytes: first.Found.Bytes + 1}); s.Found != want {
			t.Errorf("found %+v, want %+v", s.Found, want)
		}
	})
}

// If the share stays away, the scan goes on as after the first try.
func TestASecondTryInVain(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.share()
		r.fault("share", guard.ErrNoAnswer)
		tried := false
		r.onShare(func(try int) {
			if try == 2 {
				s, err := r.Status(t.Context())
				r.must(err)
				tried = s.Again && s.Folder == "/storage/share"
			}
		})
		if s := r.scan(); !tried || s.Again || s.Folder != "" || s.Found.Files != 1 {
			t.Errorf("tried %t, %+v", tried, s)
		}
	})
}
