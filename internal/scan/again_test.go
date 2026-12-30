package scan

import (
	"io/fs"
	"slices"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/guard"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
)

// share adds a share with a folder of the collection "all", share/z, and one of nobody,
// share/rest, and scans it.
func (r *rig) share() Status {
	r.t.Helper()
	r.mount("share", "server:/share", storage.Network)
	r.source("all", "share/z")
	r.write("a/x=one", "share/rest/deep/er/still/v=1234", "share/z/a=22", "share/z/b/c=333", "share/z/b/t.tmp=55555")
	return r.scan()
}

// onShare calls f with the number of the time whenever somebody lists the folder of the share. In a
// scan, 1 is the first try, 2 the question whether it answers again, and 3 the second try.
func (r *rig) onShare(f func(time int)) {
	n := 0
	r.nas.mu.Lock()
	defer r.nas.mu.Unlock()
	r.nas.lists = map[string]int{}
	r.nas.onList = func(path string) {
		if path == "share" {
			n++
			f(n)
		}
	}
}

func (r *rig) times(path string) int {
	r.nas.mu.Lock()
	defer r.nas.mu.Unlock()
	return r.nas.lists[path]
}

// A share that did not answer is scanned if it answers before the scan ends. Everything counts once.
func TestAShareThatAnswersAgain(t *testing.T) {
	t.Parallel()
	for name, fails := range map[string]struct {
		path string
		err  error
		at   int // the time at which it works again
		read int64
	}{
		"it never answered":            {"share", guard.ErrNoAnswer, 1, 1},
		"it stopped in the middle":     {"share/z/b", guard.ErrNoAnswer, 2, 1},
		"it stopped while it was read": {"share/z/a", guard.ErrNoAnswer, 2, 2}, // the first time in vain
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			test(t, func(r *rig) {
				r.patterns("*.tmp")
				before := r.share()
				r.write("share/z/b/new=4444")
				r.touch("share/z/a", old.Add(time.Hour)) // so it has to be read
				r.fault(fails.path, fails.err)
				r.onShare(func(time int) {
					if time == fails.at {
						r.fault(fails.path, nil)
					}
				})
				s := r.scan()
				r.wantProblems(s)
				r.wantNotRead(s)
				r.want("a/x=present", "share/z/a=present", "share/z/b/c=present", "share/z/b/new=present")
				r.wantChanges(s, catalog.Changes{New: 1})
				if want := (catalog.Amount{Files: before.Found.Files + 1, Bytes: before.Found.Bytes + 4}); s.Found != want {
					t.Errorf("found %+v, want %+v", s.Found, want)
				}
				if s.Read != s.ToRead || s.Read.Files != fails.read {
					t.Errorf("read %+v of %+v, want %d files", s.Read, s.ToRead, fails.read)
				}
				if p := s.Counted.Patterns; p[0].Files != 1 || p[0].Bytes != 5 {
					t.Errorf("the pattern left out %+v", p)
				}
				if got, want := r.totals("", "a", "share")+" "+r.totals("share", "rest", "z"), "a=1/3 share=5/18 rest=1/4 z=4/14"; got != want {
					t.Errorf("the totals are %s, want %s", got, want)
				}
				if a, share := r.times("a"), r.times("share"); a != 1 || share != 3 {
					t.Errorf("the disk was listed %d times and the share %d times", a, share)
				}
			})
		})
	}
}

// Three folders in a row that cannot be read count as a share that is gone. It is tried again too.
func TestAShareWithErrorsAnswersAgain(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.share()
		closed := []string{"share/rest", "share/z", "share/zz"}
		r.mkdir("share/zz")
		for _, path := range closed {
			r.fault(path, unix.EIO)
		}
		r.onShare(func(time int) {
			for _, path := range closed {
				if time == 2 {
					r.fault(path, nil)
				}
			}
		})
		s := r.scan()
		r.wantProblems(s)
		r.wantNotRead(s)
		r.want("a/x=present", "share/z/a=present", "share/z/b/c=present")
	})
}

// A share that stays away has the problem of the first try, once, and is asked once more only.
func TestAShareThatStaysAway(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.share()
		r.fault("share", guard.ErrNoAnswer)
		r.onShare(func(int) {})
		s := r.scan()
		r.wantProblems(s, "/storage/share unreachable")
		r.want("a/x=present", "share/z/a=present", "share/z/b/c=present")
		if at := s.Problems[0].At; at == nil || at.Before(s.StartedAt.Add(-time.Second)) || at.After(s.FinishedAt.Add(time.Second)) {
			t.Errorf("the problem is of %v, and the scan began at %v", at, s.StartedAt)
		}
		if n := r.times("share"); n != 2 {
			t.Errorf("the share was asked %d times, want 2", n)
		}
		if got, want := r.totals("", "share"), "share=4/14"; got != want {
			t.Errorf("the totals are %s, want %s", got, want)
		}
	})
}

// A share that goes away again during the second try deletes nothing, although a file is gone from
// a folder that could be read both times.
func TestAShareThatGoesAwayAgain(t *testing.T) {
	t.Parallel()
	for name, last := range map[string]error{"no answer": guard.ErrNoAnswer, "it does not know its files": unix.ESTALE} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			test(t, func(r *rig) {
				r.share()
				r.remove("share/z/a")
				r.fault("share/z/b", guard.ErrNoAnswer)
				r.onShare(func(time int) {
					if time == 2 {
						r.fault("share/z/b", nil)
					} else if time == 3 {
						r.fault("share/z/b", last)
					}
				})
				s := r.scan()
				if s.Result != Incomplete || len(s.Problems) == 0 || s.Changes.Gone != 0 {
					t.Errorf("the scan says %s, %+v, %+v", s.Result, s.Problems, s.Changes)
				}
				r.want("a/x=present", "share/z/a=present", "share/z/b/c=present")
				if n := r.times("share"); n != 3 {
					t.Errorf("the share was listed %d times, want 3: there is no third try", n)
				}
			})
		})
	}
}

// The share may go away when all of it was listed, and only the last look at the missing files is
// left.
func TestAShareThatGoesAwayBeforeTheLastLook(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.share()
		r.remove("share/z/a")
		r.fault("share/z/b", guard.ErrNoAnswer)
		r.onShare(func(time int) {
			if time == 2 {
				r.fault("share/z/b", nil)
			}
		})
		onShare := r.nas.onList
		r.nas.onList = func(path string) {
			onShare(path)
			if path == "share/z/b" && r.times("share") == 3 {
				r.fault("share/z", guard.ErrNoAnswer)
			}
		}
		s := r.scan()
		r.wantProblems(s, "/storage/share/z unreachable")
		r.want("a/x=present", "share/z/a=present", "share/z/b/c=present")
	})
}

// What is missing on a share that answers again does not count as deleted, whether some files are
// left or none, and whether tapes have them or not. The next scan judges it.
func TestAShareThatComesBackWithLess(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		gone    []string
		archive bool
		next    []string // the problems of the next scan
		files   []string // after the next scan
	}{
		"without a file":  {gone: []string{"share/z/a"}, files: []string{"a/x=present", "share/z/a=deleted", "share/z/b/c=present"}},
		"without a disk":  {gone: []string{"share/z/a", "share/z/b"}, next: []string{"/storage/share/z empty"}, files: []string{"a/x=present", "share/z/a=present", "share/z/b/c=present"}},
		"all are on tape": {gone: []string{"share/z/a", "share/z/b"}, archive: true, files: []string{"a/x=present", "share/z/a=deleted", "share/z/b/c=deleted"}},
		"the folder too":  {gone: []string{"share/z"}, next: []string{"/storage/share/z missing"}, files: []string{"a/x=present", "share/z/a=present", "share/z/b/c=present"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			test(t, func(r *rig) {
				r.share()
				if tt.archive {
					r.archive("share/z/a", "share/z/b/c")
				}
				r.fault("share", guard.ErrNoAnswer)
				r.onShare(func(time int) {
					if time == 1 {
						r.fault("share", nil)
						r.remove(tt.gone...)
					}
				})
				s := r.scan()
				r.wantProblems(s, "/storage/share/z changed")
				r.wantChanges(s, catalog.Changes{})
				if len(s.Emptied) != 0 {
					t.Errorf("emptied are %+v", s.Emptied)
				}
				r.want("a/x=present", "share/z/a=present", "share/z/b/c=present")

				r.onShare(func(int) {})
				r.wantProblems(r.scan(), tt.next...)
				r.want(tt.files...)
			})
		})
	}
}

// A file that has moved away from such a share is moved, because it was found somewhere else.
func TestAFileMovesAwayFromAShareThatAnswersAgain(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.share()
		r.rename("share/z/a", "a/new")
		r.fault("share/z/b", guard.ErrNoAnswer)
		r.onShare(func(time int) {
			if time == 2 {
				r.fault("share/z/b", nil)
			}
		})
		r.wantProblems(r.scan())
		r.want("a/x=present", "a/new=present", "share/z/a=moved to a/new", "share/z/b/c=present")
	})
}

// The same share can be mounted anew before the second try. Another one is not looked at.
func TestAShareThatIsMountedAnew(t *testing.T) {
	t.Parallel()
	for identity, want := range map[string][]string{"server:/share": nil, "server:/other": {"/storage/share unreachable"}} {
		t.Run(identity, func(t *testing.T) {
			t.Parallel()
			test(t, func(r *rig) {
				r.share()
				r.fault("share", guard.ErrNoAnswer)
				r.onShare(func(time int) {
					if time == 1 {
						r.fault("share", nil)
						r.mount("share", identity, storage.Network)
						if want != nil {
							r.remove("share/z/a")
						}
					}
				})
				r.wantProblems(r.scan(), want...)
				r.want("a/x=present", "share/z/a=present", "share/z/b/c=present")
			})
		})
	}
}

// A share that is new here is compared with the catalog first. If it did not answer then, that
// comes with the second try.
func TestANewShareThatAnswersAgain(t *testing.T) {
	t.Parallel()
	for name, less := range map[string]bool{"with the files": false, "without them": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			test(t, func(r *rig) {
				r.share()
				r.mount("share", "new-server:/share", storage.Network)
				r.fault("share", guard.ErrNoAnswer)
				r.onShare(func(time int) {
					if time == 1 {
						r.fault("share", nil)
						if less {
							r.remove("share/z/a", "share/z/b")
						}
					}
				})
				s := r.scan()
				if less {
					r.wantProblems(s, "/storage/share other_mount")
				} else {
					r.wantProblems(s)
				}
				r.want("a/x=present", "share/z/a=present", "share/z/b/c=present")
			})
		})
	}
}

// A share of nobody leaves no note if it answers in the end.
func TestAShareOfNobodyThatAnswersAgain(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.mount("share", "server:/share", storage.Network)
		r.write("a/x=one", "share/b/y=two")
		r.fault("share/b", guard.ErrNoAnswer)
		r.onShare(func(time int) {
			if time == 2 {
				r.fault("share/b", nil)
			}
		})
		s := r.scan()
		r.wantProblems(s)
		r.wantNotRead(s)
		if s.Found.Files != 2 {
			t.Errorf("found %d files, want 2", s.Found.Files)
		}
		// Missing rights are no reason for a second try.
		r.fault("share/b", fs.ErrPermission)
		r.onShare(func(int) {})
		r.wantNotRead(r.scan(), "/storage/share/b forbidden")
		if n := r.times("share"); n != 1 {
			t.Errorf("the share was listed %d times, want 1", n)
		}
	})
}

// Files that could not be read on another disk are not tried again with the share, and are one
// problem.
func TestTheSecondTryIsOnlyForTheShare(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.share()
		r.archive("a/x")
		r.rename("a/x", "a/y")
		r.fault("a/y", unix.EIO)
		r.fault("share/z/b", guard.ErrNoAnswer)
		r.onShare(func(time int) {
			if time == 2 {
				r.fault("share/z/b", nil)
			}
		})
		r.opened()
		s := r.scan()
		r.wantProblems(s, "/storage/a/y unreachable")
		if got := r.opened(); !slices.Contains(got, "a/y") {
			t.Errorf("opened were %q", got)
		}
		if s.Read != s.ToRead {
			t.Errorf("read %+v of %+v", s.Read, s.ToRead)
		}
	})
}

// A scan can be cancelled in the second try, and deletes nothing.
func TestCancelInTheSecondTry(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.share()
		r.fault("share", guard.ErrNoAnswer)
		r.onShare(func(time int) {
			if time == 1 {
				r.fault("share", nil)
				r.remove("share/z/a")
			}
			if time == 3 {
				_, err := r.Cancel(r.t.Context())
				r.must(err)
			}
		})
		if s := r.scan(); s.Result != Cancelled {
			t.Errorf("the result is %s", s.Result)
		}
		r.want("a/x=present", "share/z/a=present", "share/z/b/c=present")
	})
}

// After a recovery, a folder on such a share is still not found if something is missing in it, so
// the next scan asks as well.
func TestAShareThatComesBackAfterARecovery(t *testing.T) {
	t.Parallel()
	for name, less := range map[string]bool{"with the files": false, "without one": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			test(t, func(r *rig) {
				r.share()
				r.recovered()
				r.fault("share/z/b", guard.ErrNoAnswer)
				r.onShare(func(time int) {
					if time == 2 {
						r.fault("share/z/b", nil)
						if less {
							r.remove("share/z/a")
						}
					}
				})
				s := r.scan()
				r.want("a/x=present", "share/z/a=present", "share/z/b/c=present")
				if less {
					r.wantProblems(s, "/storage/share/z changed")
					r.wantUnseen("share/z")
				} else {
					r.wantProblems(s)
					r.wantUnseen()
				}
			})
		})
	}
}
