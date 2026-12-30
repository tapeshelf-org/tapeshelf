package restoring

import (
	"context"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/tapeshelf-org/tapeshelf/internal/job"
)

// has compares the modes of files and folders.
func (r *rig) has(modes map[string]uint32) {
	r.t.Helper()
	for name, want := range modes {
		var info unix.Stat_t
		r.must(unix.Lstat(r.path(name), &info))
		if got := uint32(info.Mode) & 0o7777; got != want {
			r.t.Errorf("%s has %#o, want %#o", name, got, want)
		}
	}
}

// What comes back into another folder is as open as that folder, also after an interruption,
// and a second restore into it changes no folder that is there.
func TestRightsInAnotherFolder(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.put("g/one/a", 700)
		r.put("g/one/sub/b", 800)
		r.put("g/one/sub/deep/c", 900)
		r.must(os.Chmod(r.path("g/one/a"), 0o600))
		g := r.collect("g")
		r.scan()
		tp, _ := r.tape(g, 0, 1, func(h *hand) { h.files("g/one/a", "g/one/sub/b", "g/one/sub/deep/c") })
		r.insert(tp)
		r.must(os.Mkdir(r.path("back"), 0o755))
		r.must(unix.Chmod(r.path("back"), 0o770))

		happened := make(chan func(), 1)
		r.onReached(func(ctx context.Context, moment string) error {
			if moment != "write" || len(happened) > 0 {
				return nil
			}
			happened <- r.crash()
			<-ctx.Done()
			return ctx.Err()
		})
		first := r.queue(object{"files": r.selected("g/one/a", "g/one/sub/b"), "to": r.path("back")})
		for len(happened) == 0 {
			r.wait(50 * time.Millisecond)
		}
		r.onReached(nil)
		(<-happened)()
		r.until(first, job.Done)
		r.has(map[string]uint32{"back": 0o770, "back/g": 0o2770, "back/g/one": 0o2770, "back/g/one/sub": 0o2770, "back/g/one/a": 0o600})

		r.must(unix.Chmod(r.path("back/g/one/sub"), 0o750))
		r.until(r.queue(object{"files": r.selected("g/one/a", "g/one/sub/deep/c"), "to": r.path("back")}), job.Done)
		r.has(map[string]uint32{"back/g/one/sub": 0o750, "back/g/one/sub/deep": 0o2750, "back/g/one/a.restored": 0o600})
	})
}

// What the system refuses is no reason to fail, and the job says it.
func TestRightsThatTheSystemRefuses(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("nothing is refused to root")
	}
	with(t, func(t *testing.T, r *rig) {
		r.put("g/one/a", 700)
		r.must(os.Chmod(r.path("g/one/a"), 0o600))
		r.owner = 12345
		g := r.collect("g")
		r.scan()
		tp, _ := r.tape(g, 0, 1, func(h *hand) { h.files("g/one/a") })
		r.insert(tp)
		r.must(os.Mkdir(r.path("back"), 0o755))
		r.must(unix.Chmod(r.path("back"), 0o770))
		r.denied = map[string]int64{"group": 2}
		id := r.queue(object{"files": r.selected("g/one/a"), "to": r.path("back")})
		r.until(id, job.Done)
		r.has(map[string]uint32{"back/g/one/a": 0o660})
		r.says(id, "The system did not allow to set this for 1 file: owner. Their permissions follow the folder in which they are.",
			"The system did not allow to set this for 2 new folders: group.")

		// Where it was, it keeps the permissions that it had.
		r.must(os.Remove(r.path("g/one/a")))
		r.until(r.queue(object{"files": r.selected("g/one/a"), "to": r.nas}), job.Done)
		r.has(map[string]uint32{"g/one/a": 0o600})
	})
}
