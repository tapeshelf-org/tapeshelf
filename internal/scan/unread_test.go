package scan

import (
	"fmt"
	"io/fs"
	"log/slog"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/guard"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"golang.org/x/sys/unix"
)

// What the last scan has counted in a share or a folder stays when the next one cannot read it, and
// also counts in the folders above it. The rest is counted anew.
func TestStatisticsOfWhatCannotBeRead(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		fails string
		err   error
		want  string // the folder "media", the shares in it and what is in "media/films"
	}{
		"never answers":          {"media/films", guard.ErrNoAnswer, "media=8/8 | films=4/4 music=4/4 | a=1/1 b=1/1 c=2/2"},
		"stops in the middle":    {"media/films/b", guard.ErrNoAnswer, "media=8/8 | films=4/4 music=4/4 | a=1/1 b=1/1 c=2/2"},
		"a folder with errors":   {"media/films/b", unix.EIO, "media=9/9 | films=5/5 music=4/4 | a=2/2 b=1/1 c=2/2"},
		"a folder without right": {"media/films/c", fs.ErrPermission, "media=9/9 | films=5/5 music=4/4 | a=2/2 b=1/1 c=2/2"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			test(t, func(r *rig) {
				r.mount("media/films", "server:/films", storage.Network)
				r.mount("media/music", "server:/music", storage.Network)
				r.write("a/x=one", "media/films/a/1=1", "media/films/b/1=1", "media/films/c/1=1", "media/films/c/d/1=1", "media/music/1=1", "media/music/2=2", "media/music/3=3")
				r.scan()
				before, err := r.collections.Changes(r.t.Context())
				r.must(err)
				r.write("media/films/a/2=2", "media/music/4=4")
				r.fault(c.fails, c.err)
				totals := func() string {
					return r.totals("", "media") + " | " + r.totals("media", "films", "music") + " | " + r.totals("media/films", "a", "b", "c")
				}
				for range 2 {
					s := r.scan()
					if s.Result != Complete || s.Changes.Gone != 0 || len(s.Problems) != 0 || len(s.NotRead) != 1 || s.NotRead[0].Path != "/storage/"+c.fails {
						r.t.Errorf("the scan ended with %+v", s.Report)
					}
					if got := totals(); got != c.want {
						r.t.Errorf("the folders have\n%s, want\n%s", got, c.want)
					}
					now, err := r.collections.Changes(r.t.Context())
					r.must(err)
					if now.NotInCollection.Files < before.NotInCollection.Files || now.NotInCollection.Loose.Files != 0 || len(now.NotInCollection.Folders) != 1 {
						r.t.Errorf("in no collection are %+v", now.NotInCollection)
					}
				}
				r.fault(c.fails, nil)
				r.scan()
				if got, want := totals(), "media=9/9 | films=5/5 music=4/4 | a=2/2 b=1/1 c=2/2"; got != want {
					r.t.Errorf("after a good scan, the folders have\n%s, want\n%s", got, want)
				}
			})
		})
	}
}

// A share that is suggested as a collection is still suggested when it stops in the middle.
func TestSuggestionsOfAShareThatStops(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.mount("photos", "server:/photos", storage.Network)
		for _, year := range []string{"2024", "2025"} {
			for i := range 6 {
				r.write(fmt.Sprintf("photos/%s/%02d.jpg=%s", year, i, strings.Repeat("x", 600<<10)))
			}
		}
		r.scan()
		suggested := func() string {
			s, err := r.collections.Suggestions(r.t.Context())
			r.must(err)
			var all []string
			for _, one := range s.New {
				all = append(all, fmt.Sprintf("%s %s %v %+v", one.ID, one.Kind, one.Folders, one.Facts))
			}
			return strings.Join(all, "\n")
		}
		before := suggested()
		if !strings.Contains(before, "photos") {
			r.t.Fatalf("suggested are %s", before)
		}
		r.fault("photos/2025", guard.ErrNoAnswer)
		r.scan()
		if got := suggested(); got != before {
			r.t.Errorf("suggested are\n%s, before\n%s", got, before)
		}
	})
}

// After a recovery, a folder in which most files are missing or could not be looked for is not
// found yet. So nothing in it counts as deleted, neither in this scan nor in the next one.
func TestAFolderThatIsPartlyReadAfterARecovery(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		files  []string
		lose   []string
		unseen bool // after the scan that could not read everything
	}{
		"most are missing":         {[]string{"a/1", "a/2", "a/3", "a/4", "a/sub/5"}, []string{"a/1", "a/2", "a/3"}, true},
		"most could not be looked": {[]string{"a/1", "a/2", "a/3", "a/sub/4", "a/sub/5", "a/sub/6"}, []string{"a/1"}, true},
		"most are there":           {[]string{"a/1", "a/2", "a/3", "a/4", "a/sub/5"}, []string{"a/1"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			test(t, func(r *rig) {
				var present []string
				for _, f := range c.files {
					r.write(f + "=" + f)
					present = append(present, f+"=present")
				}
				r.scan()
				r.recovered()
				r.remove(c.lose...)
				r.fault("a/sub", unix.EIO)
				s := r.scan()
				r.wantProblems(s, "/storage/a/sub unreachable")
				r.wantChanges(s, catalog.Changes{})
				r.want(present...)
				if !c.unseen {
					r.wantUnseen()
					return
				}
				r.wantUnseen("a")
				if name == "most are missing" {
					r.fault("a/sub", nil)
					s = r.scan()
					r.wantProblems(s, "/storage/a mostly_gone")
					r.want(present...)
				}
			})
		})
	}
}

// The line in the log about the end of a scan says how many problems it had. A folder in no
// collection has a line of its own, which is no warning.
func TestTheLogCountsProblems(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		var log strings.Builder
		r.Log = slog.New(slog.NewTextHandler(&log, nil))
		r.write("a/x=one", "a/closed/z=three", "rest/y=two")
		r.fault("a/closed", unix.EIO)
		r.fault("rest", unix.EIO)
		r.scan()
		for _, want := range []string{
			"result=incomplete problems=1 files=1 ",
			`level=WARN msg="the scan has a problem" path=/storage/a/closed reason=unreachable`,
			`level=INFO msg="a folder in no collection cannot be read" path=/storage/rest reason=unreachable`,
		} {
			if !strings.Contains(log.String(), want) {
				r.t.Errorf("the log lacks %q:\n%s", want, &log)
			}
		}
	})
}
