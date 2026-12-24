package e2e

import (
	"bytes"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/api"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/notify/notifytest"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// file returns the number of a file on the NAS.
func (s *scenario) file(slug, name string) int64 {
	s.t.Helper()
	for _, f := range s.files(slug) {
		if f.Path == name {
			return f.ID
		}
	}
	s.t.Fatalf("the catalog does not have %s", name)
	return 0
}

// wantSame checks that a file is bit by bit what noise gave it, with the time of its source.
func (s *scenario) wantSame(name string, content []byte, changed time.Time) {
	s.t.Helper()
	if !bytes.Equal(s.nas.read(name), content) {
		s.t.Errorf("%s has not the content that was archived", name)
	}
	if info, err := os.Stat(s.nas.path(name)); err != nil || !info.ModTime().Equal(changed) {
		s.t.Errorf("%s has the time %v, want %v", name, info.ModTime(), changed)
	}
}

// restore queues a job and waits for its end.
func (s *scenario) restore(params object, others ...*fake.Tape) int64 {
	s.t.Helper()
	id := s.queue("restore", params)
	for _, tp := range others {
		s.waitFor(id, "tape", "")
		s.swap(tp)
	}
	s.wait(id, "done")
	return id
}

func TestRestore(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		s.nas.games("games", 2)
		games := s.collectSmall("PS5", collection.Archive, "games")
		s.scan()
		tp := s.first(games)
		const one, two = "games/Game 01 (Europe)", "games/Game 02 (Europe)"
		disc := s.nas.read(one + "/disc.iso")
		shot := s.nas.read(one + "/media/screenshot-03.png")
		discID, shotID := s.file(games, one+"/disc.iso"), s.file(games, one+"/media/screenshot-03.png")
		to := s.nas.path("restore/mine")

		plan := send[api.RestorePlan](s, http.MethodPost, "/api/v1/jobs?dry_run=true", object{
			"kind": "restore", "files": []object{{"id": discID}, {"id": shotID}}, "to": to,
		})
		if plan.Files != 2 || plan.Bytes != int64(len(disc)+len(shot)) || plan.To != to || plan.Original != s.nas.root || plan.FreeBytes == nil || plan.Seconds < 120 ||
			!slices.Equal(plan.Tapes, []api.RestoreTape{{ID: "T001", Place: "home", InDrive: true, Files: 2, Bytes: plan.Bytes}}) {
			t.Errorf("the plan is %+v", plan)
		}
		s.refused("bad_request", "/api/v1/jobs?dry_run=true", object{"kind": "clean"})
		for _, outside := range []string{"/etc", s.nas.root + "/../else", "restore", s.nas.path("games/x")} {
			s.refused("bad_request", "/api/v1/jobs", object{"kind": "restore", "files": []object{{"id": discID}}, "to": outside})
		}

		// A large file, and a small one from a pack: nothing after it is read.
		s.restore(object{"files": []object{{"id": discID}}, "to": to})
		s.wantSame("restore/mine/"+one+"/disc.iso", disc, before)
		pack := slices.IndexFunc(s.written(tp), func(name string) bool { return strings.HasPrefix(name, one+"/pack-") })
		content, err := tp.ReadFile(s.written(tp)[pack])
		s.must(err)
		end := bytes.Index(content, shot) + len(shot)
		s.drive.eject()
		s.must(tp.MakeUnreadable(s.written(tp)[pack], int64(end)))
		s.insert(tp)
		s.restore(object{"files": []object{{"id": shotID}}, "to": to})
		s.wantSame("restore/mine/"+one+"/media/screenshot-03.png", shot, before)
		s.drive.eject()
		s.must(tp.ClearFaults())
		s.insert(tp)

		// A whole game that somebody has deleted comes back to where it was.
		item := s.item(games, two)
		gone := map[string][]byte{}
		for _, f := range s.files(games) {
			if strings.HasPrefix(f.Path, two+"/") {
				gone[f.Path] = s.nas.read(f.Path)
			}
		}
		s.must(os.RemoveAll(s.nas.path(two)))
		s.scan()
		s.restore(object{"items": []int64{item}, "to": s.nas.root})
		for name, content := range gone {
			s.wantSame(name, content, before)
		}
		if len(gone) != 21 {
			t.Errorf("the game had %d files", len(gone))
		}

		// What is there stays, unless somebody wants it otherwise.
		s.nas.write(one+"/disc.iso", []byte("mine"))
		large := object{"files": []object{{"id": discID, "version": 1}}, "to": s.nas.root}
		s.restore(large)
		s.wantSame(one+"/disc.iso.restored", disc, before)
		large["on_conflict"] = "skip"
		s.restore(large)
		if got := string(s.nas.read(one + "/disc.iso")); got != "mine" {
			t.Errorf("the file that was there is %q", got)
		}
		large["on_conflict"] = "overwrite"
		s.restore(large)
		s.wantSame(one+"/disc.iso", disc, before)

		// The next scan finds nothing that has to go on tape, also not in the file that got
		// another name.
		s.scan()
		s.pass(time.Minute)
		s.wantArchived(games)
		if jobs := s.unfinished(); len(jobs) > 0 {
			t.Errorf("after the restore, there are the jobs %+v", jobs)
		}
	})
}

// item returns the number of the item in a folder.
func (s *scenario) item(slug, folder string) int64 {
	s.t.Helper()
	list := get[struct{ Items []api.FolderEntry }](s, "/api/v1/collections/"+slug+"/files?path="+strings.ReplaceAll(s.nas.path("games"), " ", "%20"))
	for _, e := range list.Items {
		if e.Folder != nil && e.Folder.Path == s.nas.path(folder) && e.Folder.ItemID != nil {
			return *e.Folder.ItemID
		}
	}
	s.t.Fatalf("there is no item in %s", folder)
	return 0
}

// Files come back from two tapes, with one that is in parts on both. The power fails
// meanwhile, and one file cannot be read.
func TestRestoreFromTwoTapes(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		wedding := noise("video", 6_000_000)
		s.nas.write("video/Wedding.mkv", wedding)
		for _, name := range []string{"one", "two"} {
			s.nas.write("video/Extras/"+name+".mkv", noise(name, 1_100_000))
		}
		changed, err := os.Stat(s.nas.path("video/Wedding.mkv"))
		s.must(err)
		video := s.collect("Video", collection.Archive, "video")
		s.change(video, object{"keep_open_above_bytes": 0})
		s.scan()
		tapes := s.small(2)
		job := s.archive(video)
		s.waitForBlank(job, 1)
		s.insert(tapes[0])
		s.waitForBlank(job, 2)
		s.insert(tapes[1])
		s.wait(job, "done")
		s.wantWaiting(video, 0)
		s.must(os.RemoveAll(s.nas.path("video")))
		s.must(os.MkdirAll(s.nas.path("video"), 0o755))

		s.drive.eject()
		before := int64(0) // what is read on the tape of two.mkv before it
		for _, tp := range tapes {
			if name := "video/Extras/two.mkv"; slices.Contains(s.written(tp), name) {
				s.must(tp.MakeUnreadable(name, 300_000))
				files, err := tp.Files()
				s.must(err)
				for _, f := range files {
					if !ontape.Own(f.Path) && f.Path != name {
						before += f.Size
					}
				}
			}
		}
		same := []func(){s.untouched(tapes[0]), s.untouched(tapes[1])}
		s.insert(tapes[1])
		id := s.queue("restore", object{"folders": []object{{"collection": video, "path": s.nas.path("video")}}, "to": s.nas.path("back")})
		// The power fails while the drive tries to read the file that cannot be read, after the
		// others on its tape. Those are complete, but have no name yet.
		s.waitUntil(id, "two.mkv", func(j api.Job) bool { return j.Progress != nil && j.Progress.DoneBytes >= before })
		s.pass(2 * time.Second)
		s.cutPower()
		s.waitFor(id, "tape", "Insert the tape T001")
		s.insert(tapes[0])
		s.wait(id, "done")
		// Each file came once: the old process gave none its name after the power cut, which
		// the next one would have restored again, as x.restored. No temporary file is left.
		var restored []string
		s.must(filepath.WalkDir(s.nas.path("back"), func(name string, e fs.DirEntry, err error) error {
			if err == nil && !e.IsDir() {
				restored = append(restored, strings.TrimPrefix(name, s.nas.root+"/"))
			}
			return err
		}))
		if want := []string{"back/video/Extras/one.mkv", "back/video/Wedding.mkv"}; !slices.Equal(restored, want) {
			t.Errorf("the restore has made %q, want %q", restored, want)
		}
		s.wantSame("back/video/Wedding.mkv", wedding, changed.ModTime())
		s.wantSame("back/video/Extras/one.mkv", noise("one", 1_100_000), changed.ModTime())
		if _, err := os.Stat(s.nas.path("back/video/Extras/two.mkv")); err == nil {
			t.Error("a file is there that could not be read")
		}
		s.wantLog(id, "“back/video/Extras/two.mkv” could not be restored", "2 files were restored", "1 could not be read")
		s.drive.eject()
		for _, check := range same {
			check()
		}
	})
}

// A restore needs two tapes, and somebody goes by what the pages, the message and the API say. All of
// them name the same tape: the one that is missing now, also after a wrong one, in any order.
func TestRestoreNamesTheTapeThatItNeeds(t *testing.T) {
	play(t, setup{told: &notifytest.Recorder{}, env: []string{"TAPESHELF_BASE_URL=" + baseURL, "TAPESHELF_QUIET_FROM=00:00", "TAPESHELF_QUIET_TO=00:00"}}, func(t *testing.T, s *scenario) {
		var tapes []*fake.Tape
		var files []object
		for _, name := range []string{"one", "two"} {
			s.nas.games(name, 1)
			slug := s.collectSmall(name, collection.Archive, name)
			s.scan()
			tapes = append(tapes, s.blank())
			s.drive.insert2(tapes[len(tapes)-1])
			s.wait(s.archive(slug), "done")
			files = append(files, object{"id": s.file(slug, name+"/Game 01 (Europe)/disc.iso")})
		}
		s.drive.eject()
		s.must(s.drive.TakeOut())

		s.pass(10 * time.Second)
		s.told.Take() // about the write jobs
		told := 0
		asks := func(when string, id int64, number string, index int) {
			t.Helper()
			j := s.waitUntil(id, "a tape "+when, func(j api.Job) bool { return j.State == job.Waiting && j.Wait.Tape == number && j.TapeIndex == index })
			s.pass(3 * time.Second)
			if j.TapeIndex != index || j.TapeCount != 2 || len(j.Tapes) != 2 || j.Tapes[index-1] != number {
				t.Errorf("%s, the API has tape %d of %d of %v, want %s", when, j.TapeIndex, j.TapeCount, j.Tapes, number)
			}
			card := fmt.Sprintf("job #%d · %s · tape %d of 2", id, number, index)
			s.wantText("/jobs", card)
			s.wantText(fmt.Sprintf("/jobs/%d/insert-tape", id), "Insert "+number)
			for _, m := range s.told.Take() {
				if !strings.Contains(m.Title, number) {
					t.Errorf("%s, the message is %q, want %s", when, m.Title, number)
				}
				told++
			}
		}
		restore := func(to string) int64 {
			return s.queue("restore", object{"files": files, "to": s.nas.path(to)})
		}

		id := restore("back/1")
		asks("at the beginning", id, "T001", 1)
		s.insert(s.blank())
		s.waitUntil(id, "a wrong tape", func(j api.Job) bool { return j.State == job.Waiting && j.Wait.WrongTape != "" })
		asks("after a wrong tape", id, "T001", 1)
		s.insert(tapes[0])
		asks("after the first one", id, "T002", 2)
		s.insert(tapes[1])
		if j := s.wait(id, "done"); !slices.Equal(j.Tapes, []string{"T001", "T002"}) || j.TapeIndex != 2 {
			t.Errorf("in the history:\n%s", describeJob(j))
		}
		s.drive.eject()
		s.must(s.drive.TakeOut())

		s.pass(10 * time.Second)
		s.told.Take() // the job is done
		id = restore("back/2")
		asks("once more", id, "T001", 1)
		s.insert(tapes[1]) // it needs that one too
		asks("after the second one", id, "T001", 2)
		s.restart()
		asks("after a restart", id, "T001", 2)
		s.insert(tapes[0])
		if j := s.wait(id, "done"); !slices.Equal(j.Tapes, []string{"T002", "T001"}) {
			t.Errorf("in the history:\n%s", describeJob(j))
		}
		if told == 0 {
			t.Error("nobody was told which tape to insert")
		}
	})
}
