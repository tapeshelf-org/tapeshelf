package scan

import (
	"fmt"
	"io/fs"
	"slices"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/guard"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"golang.org/x/sys/unix"
)

// leaveOut replaces the folders that are left out on purpose.
func (r *rig) leaveOut(paths ...string) {
	r.t.Helper()
	all := []string{}
	for _, path := range paths {
		all = append(all, r.root+"/"+path)
	}
	_, err := r.collections.SetExclusions(r.t.Context(), all)
	r.must(err)
}

// wantNotRead compares the folders in no collection that could not be read, such as
// "/storage/rest forbidden", with the pattern behind it if one leaves the folder out.
func (r *rig) wantNotRead(s Status, want ...string) {
	r.t.Helper()
	got := []string{}
	for _, n := range s.NotRead {
		one := n.Path + " " + string(n.Reason)
		if n.Pattern != "" {
			one += " " + n.Pattern
		}
		got = append(got, one)
		// The catalog keeps the times of a scan in seconds.
		if n.At.Before(s.StartedAt.Truncate(time.Second)) || n.At.After(s.FinishedAt.Add(time.Second)) {
			r.t.Errorf("%s was tried at %v, but the scan ran from %v to %v", n.Path, n.At, s.StartedAt, s.FinishedAt)
		}
	}
	if !slices.Equal(got, want) {
		r.t.Errorf("not read are %q, want %q", got, want)
	}
}

// A folder in no collection that cannot be read is no problem, however often a scan finds it, and
// whether somebody has left it out or not. In a collection it is one, also inside a folder that is
// left out.
func TestAFolderInNoCollectionIsNoProblem(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.patterns("node_modules/", "*.tmp")
		r.leaveOut("backups")
		r.source("inner", "backups/host/mine")
		r.write("a/x=one", "backups/closed/y=two", "backups/host/other/y=two", "backups/host/mine/y=two", "backups/node_modules/y=two",
			"rest/node_modules/deep/z=three", "rest/node_modules/m=1", "open/w=four")
		for _, path := range []string{"backups/closed", "backups/host/other", "backups/node_modules", "rest/node_modules/deep", "open"} {
			r.fault(path, fs.ErrPermission)
		}
		notRead := []string{"/storage/open forbidden", "/storage/backups/closed forbidden", "/storage/backups/host/other forbidden",
			"/storage/backups/node_modules forbidden", "/storage/rest/node_modules/deep forbidden node_modules/"}
		for range 2 {
			s := r.scan()
			r.wantProblems(s)
			r.wantNotRead(s, notRead...)
			if p := s.Counted.Patterns; !p[0].Unread || p[0].Files != 1 || p[1].Unread {
				r.t.Errorf("the patterns are %+v, want one whose amount is not known", p)
			}
		}
		// The next process still knows it.
		r.end()
		r.make()
		r.run()
		r.wantNotRead(r.now(), notRead...)

		r.fault("backups/host/mine", fs.ErrPermission)
		s := r.scan()
		r.wantProblems(s, "/storage/backups/host/mine forbidden")
		r.wantNotRead(s, notRead...)
		if got := r.files("inner"); got["backups/host/mine/y"] != "present" && got["backups/host/mine/y"] != "unread" {
			r.t.Errorf("the collection inner has %v", got)
		}

		// The way to a folder of a collection is a part of it.
		r.fault("backups/host/mine", nil)
		r.fault("backups/host", unix.EIO)
		s = r.scan()
		r.wantProblems(s, "/storage/backups/host unreachable")

		for path := range r.nas.faults {
			r.fault(path, nil)
		}
		s = r.scan()
		r.wantProblems(s)
		r.wantNotRead(s)
		if p := s.Counted.Patterns; p[0].Unread || p[0].Files != 2 {
			r.t.Errorf("the patterns are %+v", p)
		}
	})
}

// A share stops answering in a folder of nobody. If a collection has a folder on it too, that one
// cannot be judged either, so it is a problem.
func TestAShareThatStopsInAFolderOfNobody(t *testing.T) {
	t.Parallel()
	for name, mine := range map[string]bool{"nothing of a collection": false, "a folder of a collection": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			test(t, func(r *rig) {
				r.mount("share", "server:/share", storage.Network)
				if mine {
					r.source("all", "share/z")
				}
				r.write("a/x=one", "share/b/y=two", "share/z/y=two")
				r.scan()
				r.fault("share/b", guard.ErrNoAnswer)
				for range 2 {
					s := r.scan()
					if mine {
						r.wantProblems(s, "/storage/share/b unreachable")
						r.wantNotRead(s)
						r.want("a/x=present", "share/z/y=present")
					} else {
						r.wantProblems(s)
						r.wantNotRead(s, "/storage/share/b unreachable")
					}
				}
			})
		})
	}
}

// The storage folder itself is nothing that somebody could leave out.
func TestTheStorageFolderCannotBeRead(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		sources, err := r.Catalog.Sources(r.t.Context(), r.slugs["all"])
		r.must(err)
		r.must(r.collections.RemoveFolder(r.t.Context(), "all", sources[0].ID))
		r.fault("", fs.ErrPermission)
		s := r.scan()
		if got := fmt.Sprintf("%d %d %s", len(s.Problems), len(s.NotRead), s.Result); got != "1 0 complete" {
			r.t.Errorf("problems, folders in no collection and result are %s", got)
		}
	})
}
