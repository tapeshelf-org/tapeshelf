package restoring

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// What cannot be read from one tape comes from another one. What is nowhere else is
// reported, and the rest comes back.
func TestUnreadable(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		for _, name := range []string{"large", "broken", "flipped", "a", "b", "c", "d"} {
			r.put("g/one/"+name, map[bool]int{true: 2000, false: 200_000}[len(name) == 1])
		}
		g := r.collect("g")
		r.scan()
		first, _ := r.tape(g, 1, 1, func(h *hand) {
			h.files("g/one/large", "g/one/broken", "g/one/flipped")
			h.pack("g/one/pack-0001.tar", "g/one/a", "g/one/b", "g/one/c", "g/one/d")
			r.drive.Spots = map[string]int64{"g/one/pack-0001.tar": h.entries[3].Pack.Members[1].Offset + 100} // in b
		})
		second, number := r.tape(g, 1, 2, func(h *hand) { h.files("g/one/broken") })
		r.must(first.MakeUnreadable("g/one/broken", 100_000))
		r.must(first.Corrupt("g/one/flipped", 100_000))
		before := r.tree()
		r.insert(first)
		id := r.queue(object{"folders": []object{{"collection": g, "path": r.path("g")}}, "to": r.path("back")})
		r.asks(id, number)
		r.wantSome("back/g/one/large", "back/g/one/a", "back/g/one/c", "back/g/one/d")
		r.insert(second)
		r.until(id, job.Done)
		r.wantNew(before, below("back", "g/one/large", "g/one/broken", "g/one/a", "g/one/c", "g/one/d"))
		r.says(id, "“back/g/one/flipped” could not be restored: T001 does not have what was written to it", "“back/g/one/b” could not be restored: T001 cannot be read there", "2 could not be read")
		if r.drive.Wrong != 1 { // the drive notices the others by itself
			t.Errorf("the history of the drive gets %d files that came back wrong, want 1", r.drive.Wrong)
		}
	})
}

// The log names the first 100 files that could not be read, and only counts the others. Some are
// lost together with their pack and some one by one, and all count together.
func TestManyUnreadable(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		const named = 100 // docs/product.md, "Finding and restoring files"
		var names []string
		for i := range named + 1 {
			name := fmt.Sprintf("g/one/%03d", i)
			r.put(name, 300)
			names = append(names, name)
		}
		r.put("g/fine", 2000)
		g := r.collect("g")
		r.scan()
		packed, single := names[:named-1], names[named-1:]
		tp, _ := r.tape(g, 1, 1, func(h *hand) {
			h.files("g/fine")
			h.pack("g/one/pack-0001.tar", packed...)
			h.files(single...)
		})
		r.must(tp.MakeUnreadable("g/one/pack-0001.tar", 0))
		for _, name := range single {
			r.must(tp.Corrupt(name, 10))
		}
		before := r.tree()
		r.insert(tp)
		id := r.queue(object{"folders": []object{{"collection": g, "path": r.path("g")}}, "to": r.path("back")})
		r.until(id, job.Done)
		r.wantNew(before, below("back", "g/fine"))
		var told []string
		for line := range strings.Lines(r.lines(id)) {
			if strings.Contains(line, "could not be restored") {
				told = append(told, line)
			}
		}
		if len(told) != named || !strings.Contains(told[len(told)-1], "More files like this are only counted.") {
			t.Errorf("the log names %d files, want %d, and then says that the others are counted:\n%s", len(told), named, strings.Join(told, ""))
		}
		// The tape has the pack first, so the 100th is a single file, and the 101st is not named.
		r.says(id, "“back/g/one/000” could not be restored: T001 cannot be read there, and there is no other place to read it from.",
			"“back/g/one/099” could not be restored: T001 does not have what was written to it, and there is no other place to read it from. More files like this are only counted.",
			"1 file was restored", "101 could not be read.")
		if log := r.lines(id); strings.Contains(log, "g/one/100") {
			t.Errorf("the log names the 101st file:\n%s", log)
		}
	})
}

// A job of which nothing came back has failed.
func TestNothingIsReadable(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.put("g/one/large", 200_000)
		g := r.collect("g")
		r.scan()
		tp, _ := r.tape(g, 1, 1, func(h *hand) { h.files("g/one/large") })
		r.must(tp.Corrupt("g/one/large", 100))
		before := r.tree()
		r.insert(tp)
		r.until(r.queue(object{"files": r.selected("g/one/large"), "to": r.path("back")}), job.Failed)
		r.wantNew(before, nil)
	})
}

// A part that cannot be read comes from another tape, and without it nothing is left of the
// file.
func TestUnreadablePart(t *testing.T) {
	t.Parallel()
	for _, copies := range []int{1, 2} {
		t.Run(fmt.Sprint(copies), func(t *testing.T) {
			with(t, func(t *testing.T, r *rig) {
				r.put("g/one/huge", 500_000)
				r.put("g/one/a", 900)
				g := r.collect("g")
				r.scan()
				one, _ := r.tape(g, 1, 1, func(h *hand) { h.files("g/one/a"); h.part("g/one/huge", 0, 250_000) })
				two, second := r.tape(g, 2, 1, func(h *hand) { h.part("g/one/huge", 250_000, 500_000) })
				r.must(two.MakeUnreadable("g/one/huge.part-250000", 100))
				var three *fake.Tape
				var third string
				if copies == 2 {
					three, third = r.tape(g, 2, 2, func(h *hand) { h.part("g/one/huge", 250_000, 500_000) })
				}
				before := r.tree()
				r.insert(one)
				id := r.queue(object{"files": r.selected("g/one/huge", "g/one/a"), "to": r.path("back")})
				r.asks(id, second)
				want := below("back", "g/one/a")
				if copies == 2 {
					r.give(id, two, third)
					r.insert(three)
					want = below("back", "g/one/a", "g/one/huge")
				} else {
					r.insert(two)
				}
				r.until(id, job.Done)
				r.wantNew(before, want)
			})
		})
	}
}

// A tape that does not count any more while the job waits for it is not asked for again.
func TestDamagedWhileTheJobWaits(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.put("g/one/large", 200_000)
		g := r.collect("g")
		r.scan()
		write := func(h *hand) { h.files("g/one/large") }
		_, first := r.tape(g, 1, 1, write)
		second, _ := r.tape(g, 1, 2, write)
		id := r.queue(object{"files": r.selected("g/one/large"), "to": r.path("back")})
		r.asks(id, first)
		r.must(r.library.Change(t.Context(), func(tx *library.Tx) error { return tx.Damage(first) }))
		r.insert(second) // this is the right one now
		r.until(id, job.Done)
		r.wantSome("back/g/one/large")
	})
}

// An interruption at any moment leaves nothing behind, and no file comes back twice.
func TestInterrupted(t *testing.T) {
	t.Parallel()
	for _, moment := range []string{"listed", "hand", "write", "ready", "named", "stored"} {
		for _, crash := range []bool{false, true} {
			for _, to := range []string{"back", ""} {
				t.Run(fmt.Sprintf("%s, crash %v, to %q", moment, crash, to), func(t *testing.T) {
					with(t, func(t *testing.T, r *rig) {
						r.put("g/one/large", 300_000)
						r.put("g/one/a", 700)
						r.put("g/one/b", 800)
						r.put("g/one/empty", 0)
						r.put("g/one/huge", 400_000)
						g := r.collect("g")
						r.scan()
						tp, _ := r.tape(g, 1, 1, func(h *hand) {
							h.files("g/one/large", "g/one/empty")
							h.pack("g/one/pack-0001.tar", "g/one/a", "g/one/b")
							h.part("g/one/huge", 0, 200_000)
							h.part("g/one/huge", 200_000, 400_000)
						})
						check := r.untouched(tp)
						r.insert(tp)
						before := r.tree()
						want := below("back", "g/one/large", "g/one/a", "g/one/b", "g/one/empty", "g/one/huge")
						if to == "" { // where they were, next to those that are there
							want = map[string]string{}
							for _, name := range []string{"g/one/large", "g/one/a", "g/one/b", "g/one/empty", "g/one/huge"} {
								want[name+".restored"] = name
							}
						}
						// At each time that the moment comes, up to the fourth.
						for n := 1; n <= 4; n++ {
							left, happened := n, make(chan func(), 1)
							r.onReached(func(ctx context.Context, m string) error {
								if m != moment {
									return nil
								}
								if left--; left == 0 {
									var restart func()
									if crash {
										restart = r.crash()
									}
									happened <- restart
									// Nothing of the job may happen after the crash.
									<-ctx.Done()
									return ctx.Err()
								}
								return nil
							})
							id := r.queue(object{"folders": []object{{"collection": g, "path": r.path("g")}}, "to": r.nas + "/" + to})
							ended := false
							for !ended && len(happened) == 0 {
								r.wait(50 * time.Millisecond)
								ended = r.get(id).State.Finished()
							}
							r.onReached(nil)
							if !ended {
								if restart := <-happened; restart != nil {
									restart()
								} else {
									r.restart()
								}
							}
							r.until(id, job.Done)
							r.wantNew(before, want)
							check()
							if n == 1 && ended {
								t.Errorf("the job never gets to %q", moment)
							}
							for name := range want {
								r.must(os.Remove(r.path(name)))
							}
							if ended {
								break
							}
						}
					})
				})
			}
		}
	}
}

// The job stops when the disk is full, and goes on when there is room again. The same goes for
// a share that is gone or that is another one.
func TestNoRoom(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.put("g/one/large", 300_000)
		r.put("g/one/other", 200_000)
		g := r.collect("g")
		r.scan()
		tp, _ := r.tape(g, 1, 1, func(h *hand) { h.files("g/one/large", "g/one/other") })
		r.insert(tp)
		before := r.tree()
		writes := 0
		r.onReached(func(ctx context.Context, m string) error {
			if m == "write" {
				if writes++; writes > 32 { // in the second file
					return unix.ENOSPC
				}
			}
			return nil
		})
		id := r.queue(object{"files": r.selected("g/one/large", "g/one/other"), "to": r.path("back")})
		r.until(id, job.Stopped)
		r.says(id, "is full. Make room there")
		now := r.tree()
		maps.DeleteFunc(now, func(name, _ string) bool { return before[name] != "" })
		if len(now) != 1 || now["back/g/one/large"] == "" {
			t.Errorf("on the full disk is %v", now)
		}
		r.onReached(nil)

		free := int64(1000)
		r.free = func() int64 { return free }
		r.resume(id)
		r.until(id, job.Stopped)
		r.says(id, "Only 1 kB are free")
		r.free = nil
		r.resume(id)
		r.until(id, job.Done)
		r.wantNew(before, below("back", "g/one/large", "g/one/other"))
	})
}

func (r *rig) resume(id int64) {
	r.t.Helper()
	_, err := r.engine.Resume(r.t.Context(), id)
	r.must(err)
	r.wait(10 * time.Millisecond)
}

// Nothing is written to the empty folder that a share leaves behind, nor to another share.
func TestShareIsGone(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.put("share/g/one/large", 300_000)
		g := r.collect("share/g")
		identity := "nas:/share"
		r.mounts = func(places []storage.Place) []storage.Place {
			if identity != "" {
				share := places[0]
				share.ID, share.Path, share.Identity = 99, "share", identity
				places = append(places, share)
			}
			return places
		}
		r.scan()
		tp, number := r.tape(g, 1, 1, func(h *hand) { h.files("share/g/one/large") })
		id := r.queue(object{"files": r.selected("share/g/one/large"), "to": r.path("share/back")})
		r.asks(id, number)
		before := r.tree()
		for _, now := range []string{"", "nas:/other"} {
			identity = now
			r.insert(tp)
			r.until(id, job.Stopped)
			r.wantSome("share/g/one/large")
			if now := r.tree(); !maps.Equal(now, before) {
				t.Errorf("there is %v", now)
			}
			r.says(id, "Something else is mounted at "+r.path("share"))
			identity = "nas:/share"
			if now == "" {
				r.insert(nil)
				r.resume(id)
				r.asks(id, number)
			}
		}
		identity = ""
		if _, err := r.engine.Queue(t.Context(), r.spec(object{"files": r.selected("share/g/one/large"), "to": r.path("share/back")})); err == nil || !strings.Contains(err.Error(), "is not there") {
			t.Errorf("a share that is not mounted: %v", err)
		}
		identity = "nas:/share"
		r.resume(id)
		r.until(id, job.Done)
		r.wantNew(before, below("share/back", "share/g/one/large"))

		for what, change := range map[string]func(*storage.Place){
			"read-only": func(p *storage.Place) { p.ReadOnly = true }, "in the container": func(p *storage.Place) { p.InContainer = true },
		} {
			r.mounts = func(places []storage.Place) []storage.Place {
				change(&places[0])
				return places
			}
			for _, to := range []string{"back", ""} {
				if _, err := r.engine.Queue(t.Context(), r.spec(object{"files": r.selected("share/g/one/large"), "to": r.nas + "/" + to})); err == nil || !strings.Contains(err.Error(), what) {
					t.Errorf("%s, to %q: %v", what, to, err)
				}
			}
		}
	})
}

// After the catalog was recovered, the NAS of the last scan may be lost. The files come back to the
// new one, which is empty.
func TestToAnotherNASAfterARecovery(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.put("share/g/one/large", 300_000)
		g := r.collect("share/g")
		identity := "nas:/share"
		r.mounts = func(places []storage.Place) []storage.Place {
			share := places[0]
			share.ID, share.Path, share.Identity = 99, "share", identity
			if identity == "" {
				return places
			}
			return append(places, share)
		}
		r.scan()
		before := r.tree()
		tp, number := r.tape(g, 1, 1, func(h *hand) { h.files("share/g/one/large") })
		r.must(os.RemoveAll(r.path("share/g")))
		identity = "new:/share"
		back := r.spec(object{"files": r.selected("share/g/one/large"), "to": r.nas + "/"})
		if _, err := r.engine.Queue(t.Context(), back); err == nil || !strings.Contains(err.Error(), "is not there") {
			t.Errorf("another share: %v", err)
		}
		r.must(r.store.WriteTx(t.Context(), func(q *gen.Queries) error { return q.SetAllFoldersUnseen(t.Context()) }))
		// The old NAS without the share is another matter.
		identity = ""
		if _, err := r.engine.Queue(t.Context(), back); err == nil || !strings.Contains(err.Error(), "is not there") {
			t.Errorf("no share: %v", err)
		}
		identity = "new:/share"
		id := r.queue(object{"files": r.selected("share/g/one/large"), "to": r.nas + "/"})
		r.asks(id, number)
		r.insert(tp)
		r.until(id, job.Done)
		if now := r.tree(); !maps.Equal(now, before) {
			t.Errorf("there is %v, want %v", now, before)
		}
	})
}

// A link that is on the way is not followed, and what stands in the way of a file does not
// stop the others.
func TestLinkOnTheWay(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.put("g/one/a", 700)
		r.put("g/two/b", 800)
		r.put("g/three/c", 900)
		g := r.collect("g")
		r.scan()
		tp, _ := r.tape(g, 1, 1, func(h *hand) { h.files("g/one/a", "g/two/b", "g/three/c") })
		elsewhere := t.TempDir()
		r.must(os.MkdirAll(r.path("back/g"), 0o755))
		r.must(os.Symlink(elsewhere, r.path("back/g/one")))
		r.must(os.WriteFile(r.path("back/g/two"), []byte("a file"), 0o600))
		before := r.tree()
		r.insert(tp)
		id := r.queue(object{"folders": []object{{"collection": g, "path": r.path("g")}}, "to": r.path("back"), "on_conflict": "overwrite"})
		r.until(id, job.Done)
		r.wantNew(before, below("back", "g/three/c"))
		r.says(id, "“back/g/one/a” could not be written, because", "2 could not be written")
		if found, err := os.ReadDir(elsewhere); err != nil || len(found) > 0 {
			t.Errorf("behind the link is %v, %v", found, err)
		}
	})
}

// A tape that was in the drive when the power went needs a repair, which writes to it. The job
// asks for it with its tab closed instead.
func TestTapeThatNeedsARepair(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.put("g/one/large", 300_000)
		g := r.collect("g")
		r.scan()
		tp, number := r.tape(g, 1, 1, func(h *hand) { h.files("g/one/large") })
		drive, err := r.shelf.AddDrive(fake.DriveOptions{Serial: "OLD", Generation: 5, Speed: fake.Instant})
		r.must(errors.Join(err, drive.Insert(tp), drive.Load(t.Context())))
		_, err = drive.Mount(t.Context(), tape.ReadWrite)
		r.must(err)
		drive.PowerOff()
		r.must(drive.PullOut())

		before, check := r.tree(), r.untouched(tp)
		r.insert(tp)
		id := r.queue(object{"files": r.selected("g/one/large"), "to": r.path("back")})
		r.asks(id, number)
		r.says(id, "close its write-protect tab")
		r.give(id, tp, number) // without doing that
		r.insert(nil)
		r.must(tp.SetWriteProtected(true))
		r.insert(tp)
		r.until(id, job.Done)
		r.wantNew(before, below("back", "g/one/large"))
		check()
	})
}

// A job that is cancelled leaves what has come back, and nothing that is not complete.
func TestCancelAndPause(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.put("g/one/huge", 400_000)
		r.put("g/one/a", 900)
		g := r.collect("g")
		r.scan()
		one, _ := r.tape(g, 1, 1, func(h *hand) { h.files("g/one/a"); h.part("g/one/huge", 0, 200_000) })
		_, second := r.tape(g, 2, 1, func(h *hand) { h.part("g/one/huge", 200_000, 400_000) })
		before := r.tree()
		r.insert(one)
		id := r.queue(object{"files": r.selected("g/one/huge", "g/one/a"), "to": r.path("back")})
		r.asks(id, second)
		if now := r.tree(); len(now) != len(before)+2 {
			t.Errorf("while the job waits, there is %v", slices.Collect(maps.Keys(now)))
		}
		_, err := r.engine.Cancel(t.Context(), id)
		r.must(err)
		r.until(id, job.Cancelled)
		r.wait(time.Minute)
		r.wantNew(before, below("back", "g/one/a"))
	})
}

// A job that is cancelled after a power cut still deletes what it had begun.
func TestCancelAfterACrash(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.put("g/one/large", 300_000)
		g := r.collect("g")
		r.scan()
		tp, _ := r.tape(g, 1, 1, func(h *hand) { h.files("g/one/large") })
		r.insert(tp)
		before := r.tree()
		crashed := make(chan *store.Store, 1)
		r.onReached(func(ctx context.Context, m string) error {
			if m != "write" {
				return nil
			}
			select {
			case crashed <- storetest.AfterCrash(t, r.store):
			default:
			}
			<-ctx.Done()
			return ctx.Err()
		})
		id := r.queue(object{"files": r.selected("g/one/large"), "to": r.path("back")})
		found := <-crashed
		r.onReached(nil)
		r.drive.PowerOff() // it stays off
		r.stop()
		r.must(r.store.Close())
		if now := r.tree(); len(now) != len(before)+1 {
			t.Errorf("after the crash, there is %v", now)
		}
		r.start(found)
		_, err := r.engine.Cancel(t.Context(), id)
		r.must(err)
		r.until(id, job.Cancelled)
		r.wait(time.Minute)
		r.wantNew(before, nil)
	})
}

// Parts that are right one by one can still be those of different files.
func TestPartsThatAreNotTheFile(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.put("g/one/huge", 500_000)
		r.put("g/one/a", 900)
		g := r.collect("g")
		r.scan()
		tp, _ := r.tape(g, 1, 1, func(h *hand) {
			h.part("g/one/huge", 0, 250_000)
			h.part("g/one/huge", 250_000, 500_000)
			other := noise("another file", 250_000)
			h.put("other", other)
			h.names = []string{h.names[0], "other"}
			h.entries[1].PartSHA256 = new(catalog.SHA256(sha256.Sum256(other)))
			h.files("g/one/a")
		})
		r.insert(tp)
		before := r.tree()
		id := r.queue(object{"files": r.selected("g/one/huge", "g/one/a"), "to": r.path("back")})
		r.until(id, job.Done)
		r.wantNew(before, below("back", "g/one/a"))
		r.says(id, "together they are not the file that was archived")
	})
}

// A copy that nobody has read back is the last resort.
func TestUnverifiedCopy(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.put("g/one/both", 100_000)
		r.put("g/one/only", 100_000)
		g := r.collect("g")
		r.scan()
		first, _ := r.tape(g, 1, 1, func(h *hand) { h.unverified = true; h.files("g/one/both", "g/one/only") })
		second, number := r.tape(g, 1, 2, func(h *hand) { h.files("g/one/both") })
		before := r.tree()
		id := r.queue(object{"files": r.selected("g/one/both"), "to": r.path("back")})
		r.asks(id, number)
		r.insert(second)
		r.until(id, job.Done)
		r.insert(first)
		r.until(r.queue(object{"files": r.selected("g/one/only"), "to": r.path("back")}), job.Done)
		r.wantNew(before, below("back", "g/one/both", "g/one/only"))
	})
}

// A tape without a volume that can be read is like one whose files cannot be read. Any other
// trouble with a mount stops the job, and says nothing about the tape.
func TestTapeCannotBeMounted(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.put("g/one/large", 200_000)
		g := r.collect("g")
		r.scan()
		write := func(h *hand) { h.files("g/one/large") }
		first, _ := r.tape(g, 1, 1, write)
		second, number := r.tape(g, 1, 2, write)
		before := r.tree()
		r.insert(first)
		fail := func(err error) {
			r.drive.Lock()
			defer r.drive.Unlock()
			r.drive.MountError = err
		}
		fail(errors.New("ltfs: exit status 1"))
		id := r.queue(object{"files": r.selected("g/one/large"), "to": r.path("back")})
		r.until(id, job.Stopped)
		r.says(id, "LTFS could not mount T001")
		fail(tape.ErrMedia)
		r.resume(id)
		r.asks(id, number)
		fail(nil)
		r.insert(second)
		r.until(id, job.Done)
		r.wantNew(before, below("back", "g/one/large"))
	})
}

// Somebody deletes the part of a file that is there already. Then its tapes are read again.
func TestPartIsDeleted(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.put("g/one/huge", 500_000)
		g := r.collect("g")
		r.scan()
		one, first := r.tape(g, 1, 1, func(h *hand) { h.part("g/one/huge", 0, 250_000) })
		two, second := r.tape(g, 2, 1, func(h *hand) { h.part("g/one/huge", 250_000, 500_000) })
		before := r.tree()
		r.insert(one)
		id := r.queue(object{"files": r.selected("g/one/huge"), "to": r.path("back")})
		r.asks(id, second)
		r.must(os.RemoveAll(r.path("back")))
		r.give(id, two, first)
		r.insert(one)
		r.until(id, job.Done)
		r.wantNew(before, below("back", "g/one/huge"))
	})
}

// After another drive was chosen, the job goes on with what that one can read, and nobody has
// to bring a tape only to hear that it is of no use.
func TestAnotherDriveCannotReadTheTape(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.put("g/one/large", 200_000)
		g := r.collect("g")
		r.scan()
		_, first := r.tape(g, 1, 1, func(h *hand) { h.files("g/one/large") })
		id := r.queue(object{"files": r.selected("g/one/large"), "to": r.path("back")})
		r.asks(id, first)
		newer, err := r.shelf.AddDrive(fake.DriveOptions{Serial: "HU1-NEWER", Generation: 8, Speed: 1000})
		r.must(err)
		r.drive = &jobtest.ReadOnly{Drive: newer, T: t}
		r.restart()
		_, err = r.engine.Skip(t.Context(), id) // so that any drive can have it
		r.must(err)
		r.wait(time.Minute)
		if j := r.get(id); !j.State.Finished() && j.State != job.Stopped {
			t.Errorf("the job is %s", r.get(id).State)
		}
		r.says(id, "T001 is an LTO-5 tape, which this drive cannot read")
	})
}

// With a drive that cannot read every tape, a restore takes what it can read, also if that is not
// at home, and the plan names the tapes whose files do not come back.
func TestPlanWithoutTheOldDrive(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.put("g/one/large", 200_000)
		r.put("g/two/large", 300_000)
		g := r.collect("g")
		r.scan()
		write := func(h *hand) { h.files("g/one/large") }
		_, old := r.tape(g, 1, 1, write)
		_, only := r.tape(g, 2, 1, func(h *hand) { h.files("g/two/large") })
		r.makes = 8
		copied, number := r.tape(g, 1, 2, write)
		r.must(r.library.Change(t.Context(), func(tx *library.Tx) error { return tx.Suspect(number) }))
		folder := object{"folders": []object{{"collection": g, "path": r.path("g")}}, "to": r.path("back")}
		files := object{"files": r.selected("g/one/large", "g/two/large"), "to": r.path("back")}
		wants := func(what string, params object, cannotRead []string, tapes string) (p *Plan) {
			t.Helper()
			p = r.plan(params)
			if numbers(p.Tapes) != tapes || !slices.Equal(p.CannotRead, cannotRead) {
				t.Errorf("%s: it needs %s and cannot read %q, want %s and %q", what, numbers(p.Tapes), p.CannotRead, tapes, cannotRead)
			}
			return p
		}
		wants("files with the old drive", files, nil, old+":1 "+only+":1")
		wants("a folder with the old drive", folder, nil, old+":1 "+only+":1")

		newer, err := r.shelf.AddDrive(fake.DriveOptions{Serial: "HU1-NEWER", Generation: 8, Speed: 1000})
		r.must(err)
		r.drive = &jobtest.ReadOnly{Drive: newer, T: t}
		r.restart()
		wants("files", files, []string{only}, number+":1 "+only+":1")
		if p := wants("a folder", folder, []string{only}, number+":1 "+only+":1"); p.Takes < changeTape || p.Takes >= 2*changeTape {
			t.Errorf("it takes %v, with the time for a tape that nobody reads", p.Takes)
		}
		// A selection that only such a tape has is refused. The plan still says which tape it is.
		lost := object{"files": r.selected("g/two/large"), "to": r.path("back")}
		if p := wants("a file of that tape", lost, []string{only}, only+":1"); !p.Unreadable() {
			t.Error("the plan does not say that nothing comes back")
		}
		var f *fault.Error
		if _, err := r.engine.Queue(t.Context(), r.spec(lost)); !errors.As(err, &f) || f.Code != fault.Conflict || f.Message != "What is selected is only on tapes that no drive here can read: "+only+"." {
			t.Errorf("the restore is refused with %v", err)
		}

		before := r.tree()
		id := r.queue(folder)
		r.asks(id, number)
		r.insert(copied)
		r.until(id, job.Done)
		r.says(id, only+" is an LTO-5 tape, which this drive cannot read")
		r.wantNew(before, below("back", "g/one/large"))
	})
}

// Nobody inserts a tape that was lost, so the job does not wait for that.
func TestLostWhileTheJobWaits(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.put("g/one/large", 200_000)
		g := r.collect("g")
		r.scan()
		write := func(h *hand) { h.files("g/one/large") }
		_, first := r.tape(g, 1, 1, write)
		_, second := r.tape(g, 1, 2, write)
		id := r.queue(object{"files": r.selected("g/one/large"), "to": r.path("back")})
		r.asks(id, first)
		_, err := r.library.Mark(t.Context(), first, library.Lost)
		r.must(err)
		r.asks(id, second)
	})
}

// After an interruption, a file that somebody else has under the name does not count as the one that
// comes back.
func TestAnotherFileAfterAnInterruption(t *testing.T) {
	t.Parallel()
	const name = "back/g/one/a"
	for _, tt := range []struct {
		moment  string
		how     storage.Conflict
		deletes bool // somebody deletes the temporary file before the next start
		want    map[string]string
		says    string
	}{
		{"ready", storage.Rename, true, map[string]string{name: "old", name + ".restored": "new"}, "1 of them got another name"},
		{"ready", storage.Overwrite, true, map[string]string{name: "new"}, "1 file was restored"},
		{"ready", storage.Skip, true, map[string]string{name: "old"}, "1 was left out"},
		{"ready", storage.Skip, false, map[string]string{name: "old"}, "1 was left out"},
		{"named", storage.Rename, false, map[string]string{name: "old", name + ".restored": "new"}, "1 of them got another name"},
		{"named", storage.Overwrite, false, map[string]string{name: "new"}, "1 file was restored"},
	} {
		t.Run(fmt.Sprintf("%s, %s, deleted %v", tt.moment, tt.how, tt.deletes), func(t *testing.T) {
			with(t, func(t *testing.T, r *rig) {
				r.put("g/one/a", 700)
				g := r.collect("g")
				r.scan()
				tp, _ := r.tape(g, 1, 1, func(h *hand) { h.files("g/one/a") })
				r.insert(tp)
				held := make(chan func(), 1)
				r.onReached(func(ctx context.Context, moment string) error {
					if moment == "ready" { // it comes while the job reads
						r.write(name, noise("another one", 700), day)
					}
					if moment == tt.moment {
						held <- r.crash()
						<-ctx.Done()
						return ctx.Err()
					}
					return nil
				})
				id := r.queue(object{"files": r.selected("g/one/a"), "to": r.path("back"), "on_conflict": tt.how})
				for len(held) == 0 {
					r.wait(50 * time.Millisecond)
				}
				r.onReached(nil)
				if tt.deletes {
					r.must(os.Remove(r.path(storage.Temporary(name, id, 1))))
				}
				(<-held)()
				r.until(id, job.Done)
				r.says(id, tt.says)
				want := map[string]string{}
				for file, is := range tt.want {
					want[file] = map[string]string{"old": string(noise("another one", 700)), "new": string(r.content("g/one/a"))}[is]
				}
				got := map[string]string{}
				entries, err := os.ReadDir(r.path("back/g/one"))
				r.must(err)
				for _, e := range entries {
					content, err := os.ReadFile(r.path("back/g/one/" + e.Name()))
					r.must(err)
					got["back/g/one/"+e.Name()] = string(content)
				}
				if !maps.Equal(got, want) {
					t.Errorf("there are %q, want %q", slices.Sorted(maps.Keys(got)), slices.Sorted(maps.Keys(want)))
				}
			})
		})
	}
}

// A catalog from a tape can have names that no file can have. The log says which files these are.
func TestNamesThatNoFileCanHave(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.put("g/one/a", 700)
		g := r.collect("g")
		r.scan()
		long, content := strings.Repeat("x", 300), noise("long", 800)
		scan, err := r.catalog.StartScan(t.Context(), time.Now())
		r.must(err)
		_, err = r.catalog.RecordScan(t.Context(), catalog.Batch{Scan: scan, Collection: 1, Found: []catalog.Found{
			{Path: "g/one/" + long, Item: "g/one", Size: 800, ModTime: day, SHA256: new(catalog.SHA256(sha256.Sum256(content)))},
		}})
		r.must(err)
		tp, _ := r.tape(g, 1, 1, func(h *hand) {
			h.files("g/one/a")
			h.put("g/one/long", content)
			h.entries = append(h.entries, catalog.Written{Size: 800, Content: &catalog.WrittenContent{
				File: r.known("g/one/" + long).ID, Size: 800, ModTime: day, SHA256: sha256.Sum256(content),
			}})
		})
		r.insert(tp)
		before := r.tree()
		refused := "/" + long + "” could not be written, because no file can have this name there."

		id := r.queue(object{"folders": []object{{"collection": g, "path": r.path("g")}}, "to": r.path("back")})
		r.until(id, job.Done)
		r.wantNew(before, below("back", "g/one/a"))
		r.says(id, refused, "1 could not be written.")

		id = r.queue(object{"files": r.selected("g/one/" + long), "to": r.path("alone")})
		r.until(id, job.Failed)
		r.says(id, refused, "None of the files could be restored. The log of the job says why.")
	})
}
