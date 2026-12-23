package scan

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
)

// listed returns the folders below some others that were listed since the last call.
func (r *rig) listed(below ...string) (all []string) {
	r.nas.mu.Lock()
	defer r.nas.mu.Unlock()
	for path := range r.nas.lists {
		if slices.ContainsFunc(below, func(b string) bool { return within(b, path) }) {
			all = append(all, path)
		}
	}
	clear(r.nas.lists)
	slices.Sort(all)
	return all
}

func (r *rig) wantListed(want string, below ...string) {
	r.t.Helper()
	if got := strings.Join(r.listed(below...), " "); got != want {
		r.t.Errorf("the scan has looked into %q, want %q", got, want)
	}
}

// skipped returns the patterns that have left out a folder without a look into it.
func skipped(s Status) (all []string) {
	for _, p := range s.Counted.Patterns {
		if p.Skipped {
			all = append(all, p.Pattern)
			if p.Amount != (catalog.Amount{}) {
				all = append(all, "with an amount")
			}
		}
	}
	return all
}

// A folder with the snapshots of a NAS has the whole share many times. No scan looks into
// one that is left out, and the numbers do not have it. The other folders that are left out
// are counted as before.
func TestSnapshotsOfANASAreNotListed(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.write("a/film=1", "a/@Recently-Snapshot/daily.1/film=1", "a/@Recently-Snapshot/daily.2/film=1", "a/deep/er/still/.zfs/snapshot/x/film=1",
			"a/node_modules/m=22", "a/@Recycle/old=333", "a/@Recently-Snapshots/mine=1",
			"free/film=1", "free/#snapshot/daily/film=1", "out/film=1", "out/.zfs/snapshot/x/film=1", "a/file/.zfs=1")
		_, err := r.collections.SetExclusions(r.t.Context(), []string{r.root + "/out"})
		r.must(err)
		// The NAS can show each snapshot as a mount of its own.
		r.mount("a/deep/er/still/.zfs/snapshot/x", "tank/share@x", storage.Local)
		r.listed()
		s := r.scan()
		r.wantProblems(s)
		r.wantListed("", "a/@Recently-Snapshot", "a/deep/er/still/.zfs", "free/#snapshot", "out/.zfs")
		r.want("a/film=present", "a/@Recently-Snapshots/mine=present", "a/file/.zfs=present")
		if got := skipped(s); !slices.Equal(got, []string{"@Recently-Snapshot/", "#snapshot/", ".zfs/"}) {
			t.Errorf("skipped %q", got)
		}
		if got := amounts(s); got["node_modules/"] != (catalog.Amount{Files: 1, Bytes: 2}) || got["@Recycle/"] != (catalog.Amount{Files: 1, Bytes: 3}) {
			t.Errorf("counted %v", got)
		}
		if got := r.totals("", "a", "free", "out"); got != "a=5/8 free=1/1 out=1/1" {
			t.Errorf("the totals are %s", got)
		}

		// A pattern with a * that matches both has no amount, because a part is missing.
		r.patterns("@*/")
		s = r.scan()
		r.wantListed("a/@Recycle", "a/@Recently-Snapshot", "a/@Recycle")
		if got := skipped(s); !slices.Equal(got, []string{"@*/"}) {
			t.Errorf("skipped %q", got)
		}
		// Without such a folder, 0 is what it is.
		r.patterns(".zfs/")
		r.remove("a/deep", "out/.zfs")
		r.unmount("a/deep/er/still/.zfs/snapshot/x")
		if s = r.scan(); len(skipped(s)) != 0 || !maps.Equal(amounts(s), map[string]catalog.Amount{".zfs/": {}}) {
			t.Errorf("counted %+v", s.Counted)
		}
	})
}

// A collection can have a folder in the middle of the snapshots, chosen by its path. The scan
// finds it, and passes by all others.
func TestACollectionInsideTheSnapshotsOfANAS(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.write("a/film=1", "a/.zfs/shares/x=1", "a/.zfs/snapshot/mon/film=1", "a/.zfs/snapshot/tue/film=1", "a/.zfs/snapshot/tue/sub/film=1")
		r.source("tuesday", "a/.zfs/snapshot/tue")
		r.listed()
		s := r.scan()
		r.wantProblems(s)
		r.wantListed("a/.zfs a/.zfs/snapshot a/.zfs/snapshot/tue a/.zfs/snapshot/tue/sub", "a/.zfs")
		r.want("a/film=present")
		if got := r.files("tuesday"); !maps.Equal(got, map[string]string{"a/.zfs/snapshot/tue/film": "present", "a/.zfs/snapshot/tue/sub/film": "present"}) {
			t.Errorf("the collection has %v", got)
		}
		if got := skipped(s); !slices.Equal(got, []string{".zfs/"}) {
			t.Errorf("skipped %q", got)
		}
	})
}

// What a tape has of such a folder leaves the collection and is never deleted or missing,
// although no scan looks into the folder any more, also when the NAS has deleted it. It
// comes back when the pattern is gone.
func TestSnapshotsOfANASThatATapeHas(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		list, err := r.collections.Patterns(r.t.Context())
		r.must(err)
		r.patterns(firstPatterns...)
		r.write("a/film=1", "a/2019/@Recently-Snapshot/daily/written=22", "a/2019/@Recently-Snapshot/daily/waits=333", "a/2019/@Recently-Snapshot/top=4444")
		r.scan()
		r.archive("a/film", "a/2019/@Recently-Snapshot/daily/written", "a/2019/@Recently-Snapshot/top")
		before := r.disk()
		if got := r.totals("a/2019", "@Recently-Snapshot"); got != "@Recently-Snapshot=3/9" {
			t.Errorf("before, the totals are %s", got)
		}

		left := func(when string) {
			t.Helper()
			r.listed()
			s := r.scan()
			r.wantProblems(s)
			r.wantChanges(s, catalog.Changes{})
			r.wantListed("", "a/2019/@Recently-Snapshot")
			r.want("a/film=present", "a/2019/@Recently-Snapshot/daily/written=left", "a/2019/@Recently-Snapshot/top=left")
			if n := r.waiting(); n != 0 {
				t.Errorf("%s: %d files wait", when, n)
			}
			for _, path := range []string{"a/2019/@Recently-Snapshot/daily/written", "a/2019/@Recently-Snapshot/top"} {
				if f := r.file(path); len(f.Versions) != 1 || len(f.Versions[0].Locations) != 1 {
					t.Errorf("%s: %s is not on its tape any more: %+v", when, path, f.Versions)
				}
			}
		}
		r.patterns(list...)
		left("the scan with the new pattern")
		left("the scan after it")
		if got := r.disk(); !maps.Equal(got, before) {
			t.Errorf("the NAS has changed:\n%v\nbefore:\n%v", got, before)
		}
		stats, err := r.Catalog.FolderStats(r.t.Context())
		r.must(err)
		for _, f := range stats {
			if strings.Contains(f.Path, "@Recently") || f.Path == "a" && f.Files != 1 {
				t.Errorf("the numbers of a scan before have stayed: %+v", f)
			}
		}

		r.patterns(firstPatterns...)
		s := r.scan()
		r.wantProblems(s)
		r.wantChanges(s, catalog.Changes{New: 1, Returned: 2})
		if n := r.waiting(); n != 1 {
			t.Errorf("%d files wait, want the one that no tape has", n)
		}

		r.patterns(list...)
		left("left out again")
		r.remove("a/2019")
		left("the folder around it is gone")
	})
}

// A folder that a new pattern matches leaves its collection also if the scan does not go
// into it from the folder around it: a mount of its own, or one on a cloud mount.
func TestAPatternForAFolderOnAMount(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.patterns()
		r.mount("a/share/@Recycle", "nas:/bin", storage.Network)
		r.mount("a/share/#snapshot", "nas:/snapshots", storage.Network)
		r.mount("a/cloud", "rclone", storage.Cloud)
		r.write("a/film=1", "a/share/@Recycle/x=1", "a/share/#snapshot/x=1", "a/cloud/x=1", "a/cloud/@Recycle/x=1", "a/cloud/#snapshot/d/x=1")
		r.scan()
		gone := []string{"a/share/@Recycle/x", "a/share/#snapshot/x", "a/cloud/@Recycle/x", "a/cloud/#snapshot/d/x"}
		r.archive(append(gone, "a/film", "a/cloud/x")...)
		want := []string{"a/film=present", "a/cloud/x=present"}
		for _, path := range gone {
			want = append(want, path+"=left")
		}
		r.patterns("@Recycle/", "#snapshot/")
		for range 2 {
			s := r.scan()
			r.wantProblems(s)
			r.wantChanges(s, catalog.Changes{})
			r.want(want...)
		}
		stats, err := r.Catalog.FolderStats(r.t.Context())
		r.must(err)
		for _, f := range stats {
			if strings.Contains(f.Path, "#snapshot") {
				t.Errorf("the numbers from before the pattern have stayed: %+v", f)
			}
		}
	})
}
