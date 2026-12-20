package e2e

import (
	"bytes"
	"fmt"
	"net/http"
	"os"
	"path"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/api"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/ontape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

// feed brings a job every tape that it asks for, until it is done. The old tapes have the numbers from
// T001 on, and a blank one becomes the next tape.
func (s *scenario) feed(id int64, old []*fake.Tape, blank *fake.Tape) api.Job {
	s.t.Helper()
	put := func(serial, number string) {
		tp := blank
		for i, one := range old {
			if number == s.numbered(i) {
				tp = one
			}
		}
		at := func(d *drive) bool { return serial == "" && d == s.drives[len(s.drives)-1] || d.id == serial }
		d := s.drives[slices.IndexFunc(s.drives, at)]
		s.must(d.PullOut())
		d.insert(tp)
	}
	for range 50 {
		var since time.Time
		j := s.waitUntil(id, "a tape or the end", func(j api.Job) bool {
			return j.State == job.Done || j.State == job.Waiting && j.Wait != nil && (j.Wait.Reason == job.ReasonTape || j.Wait.Reason == job.ReasonBlankTape)
		})
		if j.State == job.Done {
			return j
		}
		since = j.Wait.Since
		put(j.Wait.Drive, string(j.Wait.Tape))
		if also := j.Wait.Also; also != nil {
			put(also.Drive, string(also.Tape))
		}
		s.waitUntil(id, "that it goes on", func(j api.Job) bool { return j.Wait == nil || !j.Wait.Since.Equal(since) })
	}
	s.t.Fatal("the job asks for tapes again and again")
	return api.Job{}
}

// numbered is the number of the tape that was the nth one, from 0 on.
func (s *scenario) numbered(n int) string { return "T00" + string(rune('1'+n)) }

// Three LTO-5 volumes move to one LTO-7 tape, with one drive that reads the old tapes into the staging
// folder, or with the old one next to it. One file that cannot be read comes from the NAS. Another one
// was changed there in secret, so it is reported and not used. Nothing counts until somebody says so.
func TestMoveACollection(t *testing.T) {
	t.Parallel()
	for name, two := range map[string]bool{"one drive": false, "two drives": true} {
		t.Run(name, func(t *testing.T) {
			play(t, setup{}, func(t *testing.T, s *scenario) {
				s.nas.games("games", 2)
				games := s.collectSmall("PS5", collection.Archive, "games")
				s.change(games, object{"keep_open_above_bytes": tapeSize - 1_000_000}) // full after one job
				var old []*fake.Tape
				for i := range 3 {
					s.nas.games("games", 2*i+2)
					s.scan()
					tp := s.blank()
					s.drive.insert2(tp)
					s.wait(s.archive(games), "done")
					old = append(old, tp)
				}
				s.want("the old tapes", s.states(), "T001 lto5 full", "T002 lto5 full", "T003 lto5 full")
				s.must(s.drive.PullOut())
				next := s.connect("NEW", 7)
				next.adopt()
				if !two {
					s.drive.breaks()
					s.pass(10 * time.Second)
				}

				s.nas.games("games", 7) // the last one waits until the new tape counts
				disc := func(tp *fake.Tape, not string) string {
					names := s.written(tp)
					return names[slices.IndexFunc(names, func(name string) bool { return path.Base(name) == "disc.iso" && name != not })]
				}
				onNAS, changed := disc(old[1], ""), disc(old[2], "")
				s.must(old[1].MakeUnreadable(onNAS, 100_000))
				s.must(old[2].MakeUnreadable(changed, 100_000))
				content, info := s.nas.read(changed), func() os.FileInfo { i, err := os.Stat(s.nas.path(changed)); s.must(err); return i }()
				s.nas.write(changed, noise("something else", len(content)))
				s.must(os.Chtimes(s.nas.path(changed), info.ModTime(), info.ModTime()))
				onlyOnTape := disc(old[0], "")
				s.must(os.Remove(s.nas.path(onlyOnTape)))
				s.must(os.Rename(s.nas.path("games/Game 02 (Europe)"), s.nas.path("games/Game 02 (World)")))
				s.scan()
				before, folders := s.locations(games), s.foldersOn(games, "games")
				if !strings.Contains(folders, "Game 02 (World) T001") {
					t.Errorf("the folders are\n%s", folders)
				}

				j := send[api.Job](s, http.MethodPost, "/api/v1/migration/collections/"+games+"/start", nil)
				if j.Kind != "migrate" || j.Collection != games || j.State.Finished() {
					t.Errorf("the job is %+v", j)
				}
				s.refused("conflict", "/api/v1/migration/collections/"+games+"/start", nil)
				made := s.tape(fake.TapeOptions{Generation: 7, Capacity: 3 * tapeSize})
				s.feed(j.ID, old, made)
				s.wantEmptyStaging()
				s.wantLog(j.ID, "1 file came from the NAS", "“"+changed+"” on the NAS is not the file any more that was archived")

				// Only the old tapes count, for everything that looks at them.
				if after := s.locations(games); after != before {
					t.Errorf("the catalog points to other tapes than before:\n%s\nand before\n%s", after, before)
				}
				if after := s.foldersOn(games, "games"); after != folders {
					t.Errorf("the folders are on other tapes than before:\n%s\nand before\n%s", after, folders)
				}
				s.want("the tapes", s.states(), "T001 lto5 full", "T002 lto5 check_due", "T003 lto5 check_due", "T004 lto7 standby")
				if all := get[[]api.NotQueued](s, "/api/v1/jobs/not-queued"); !slices.ContainsFunc(all, func(n api.NotQueued) bool { return n.Kind == collection.WriteJob && n.Reason == collection.NotMoved }) {
					t.Errorf("what is not queued is %+v", all)
				}
				s.wantPage("/tapes", "T004", "PS5 Vol. 1–3")
				s.wantPage("/jobs", "PS5")
				s.pass(48 * time.Hour)
				if all := s.unfinished(); len(all) != 0 {
					t.Errorf("there are jobs: %+v", all)
				}
				if got := s.lacks("T004"); len(got) != 1 || !strings.HasPrefix(got[0], changed) {
					t.Errorf("the new tape lacks %q, want %q", got, changed)
				}

				// The tape has every other file, also that which is only on tape, and describes itself.
				s.wantDifferences(`^T002: .*disc\.iso" cannot`, `^T003: .*disc\.iso" cannot`)
				got, err := made.ReadFile(onNAS)
				s.must(err)
				if !bytes.Equal(got, s.nas.read(onNAS)) || !slices.Contains(s.written(made), onlyOnTape) || slices.Contains(s.written(made), changed) {
					t.Errorf("on the new tape are %q", s.written(made))
				}
				known, err := s.library().Tape(t.Context(), "T004")
				s.must(err)
				s.checkDescription(known, made)
				folder, err := ontape.Open(t.Context(), onTape{made})
				s.must(err)
				var history []string
				for _, f := range folder.Files {
					if strings.HasPrefix(f.Name, "history/") {
						history = append(history, f.Name)
					}
				}
				if want := []string{"history/T001.csv.zst", "history/T002.csv.zst", "history/T003.csv.zst"}; !slices.Equal(history, want) || folder.FirstVolume != 1 || folder.Volume != 3 {
					t.Errorf("the tape has %q and says %+v", history, folder.Info)
				}

				// What comes next, and what waited goes on the new tape.
				s.must(s.library().Change(t.Context(), func(tx *library.Tx) error { return tx.TakePlace("T004") }))
				s.restart()
				s.want("in the end", s.states(), "T001 lto5 replaced", "T002 lto5 replaced", "T003 lto5 replaced", "T004 lto7 open")
				next.eject()
				s.must(next.PullOut())
				next.insert(made)
				s.wait(s.archive(games), "done")
				s.want("after one more job", s.states(), "T001 lto5 replaced", "T002 lto5 replaced", "T003 lto5 replaced", "T004 lto7 open")
			})
		})
	}
}

// locations says for each file of a collection on which tapes it is.
func (s *scenario) locations(slug string) string {
	s.t.Helper()
	var all []string
	for _, f := range s.files(slug) {
		one := f.Path
		for _, l := range f.Locations {
			one += fmt.Sprint(" ", l.Tape)
		}
		all = append(all, one)
	}
	return strings.Join(all, "\n")
}

// foldersOn says for each folder in one of a collection on which tapes it is.
func (s *scenario) foldersOn(slug, in string) string {
	s.t.Helper()
	var all []string
	for _, f := range get[struct{ Items []api.FolderEntry }](s, "/api/v1/collections/"+slug+"/files?path="+s.nas.path(in)).Items {
		one := f.Folder.Name
		for _, on := range f.Folder.OnTapes {
			one += fmt.Sprint(" ", on.Tape)
		}
		all = append(all, one)
	}
	return strings.Join(all, "\n")
}
