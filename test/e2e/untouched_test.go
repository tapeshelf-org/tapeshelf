package e2e

import (
	"io/fs"
	"net/http"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/api"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/filemeta/filemetatest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/problem"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage/storagetest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

// Files are never deleted from the NAS by tapeshelf, and never changed (docs/product.md, "Writing
// and verifying"). Each scenario here takes a picture of the whole NAS before its jobs, and
// compares the NAS with it at the end: names, contents, sizes, permissions, owners, times, links,
// extended attributes and inodes. The jobs run with faults. What a scenario changes itself, as a
// user does, it takes again. Only a restore and the backups of the catalog may write to the NAS,
// and only where they were sent.

// household fills the NAS with games, and with what a careless job could change: extended
// attributes, permissions, an old time, a link and an empty folder, also outside of every
// collection.
func (s *scenario) household(games int) {
	s.t.Helper()
	s.nas.games("games", games)
	for name, mode := range map[string]fs.FileMode{"games/notes/read only.txt": 0o444, "games/notes/private.txt": 0o600, "other/elsewhere.bin": 0o640} {
		s.nas.write(name, noise(name, 3000))
		s.must(os.Chmod(s.nas.path(name), mode))
		s.must(os.Chtimes(s.nas.path(name), before, before))
	}
	filemetatest.Set(s.t, s.nas.path("games/notes/private.txt"), "user.comment", []byte("mine"))
	filemetatest.Set(s.t, s.nas.path("games/Game 01 (Europe)/disc.iso"), "user.origin", []byte("a shop"))
	s.must(os.Symlink("../notes/read only.txt", s.nas.path("games/Game 01 (Europe)/read me")))
	s.must(os.MkdirAll(s.nas.path("games/empty"), 0o700))
	s.must(os.Chmod(s.nas.path("games/notes"), 0o750))
}

// nasNow is a picture of the whole NAS as it is now.
func (s *scenario) nasNow() storagetest.Tree {
	s.t.Helper()
	return storagetest.Take(s.t, s.nas.root)
}

// changeWhileRead is a user who gives a file another content of the same size, with a new time,
// at the moment when a job has begun to read it for the first time.
func changeWhileRead(name string) func(*scenario, string) {
	var once sync.Once
	return func(s *scenario, read string) {
		if read != name {
			return
		}
		once.Do(func() {
			full := s.nas.path(name)
			info, err := os.Stat(full)
			if err == nil {
				err = os.WriteFile(full, noise("changed while read", int(info.Size())), 0)
			}
			if err == nil {
				later := info.ModTime().Add(time.Hour)
				err = os.Chtimes(full, later, later)
			}
			if err != nil {
				s.t.Errorf("change %s: %v", name, err) // the test goes on, and fails at its end
			}
		})
	}
}

// cutPowerOfTheNAS is cutPower for a job that writes to the NAS. The process of the harness goes on
// for a moment after the cut, until it is stopped, and a real one does not. So what it does to the
// NAS meanwhile is undone: a file that it has given its name has its temporary name again, and
// what it has made is gone.
func (s *scenario) cutPowerOfTheNAS() {
	s.t.Helper()
	s.process.losePower()
	atCut := s.nasNow()
	s.dark = func() {
		changes := storagetest.Diff(atCut, s.nasNow())
		renamed := map[uint64]string{}
		for _, c := range changes {
			if c.After == nil && c.Before.Mode.IsRegular() {
				renamed[c.Before.Inode] = c.Path
			}
		}
		for _, c := range slices.Backward(changes) { // what is in a folder before the folder
			switch {
			case c.Before != nil:
				continue
			case renamed[c.After.Inode] != "" && c.After.Mode.IsRegular():
				s.must(os.Rename(s.nas.path(c.Path), s.nas.path(renamed[c.After.Inode])))
			default:
				s.must(os.Remove(s.nas.path(c.Path)))
			}
		}
	}
	s.awaitPowerCut()
}

// Every way in which a write can go wrong leaves the NAS as it was. After the job, the tape is
// read back by a check, and the NAS is scanned.
func TestWritingLeavesTheNASAsItWas(t *testing.T) {
	t.Parallel()
	const changing = "games/Game 02 (Europe)/disc.iso"
	for _, tt := range []struct {
		name  string
		with  setup
		write func(s *scenario, games string) *fake.Tape // returns the first tape
	}{
		{name: "a power cut at a sync", write: func(s *scenario, games string) *fake.Tape {
			tp := s.blank()
			s.drive.PowerOffAtSync(2, fake.AfterIndex)
			s.finish(s.archive(games), []*fake.Tape{tp})
			return tp
		}},
		{name: "a tape that ends early", write: func(s *scenario, games string) *fake.Tape {
			first := s.blank()
			s.must(first.EndAt(2_500_000))
			s.finish(s.archive(games), []*fake.Tape{first, s.blank()})
			return first
		}},
		{name: "a tape that cannot be written", write: func(s *scenario, games string) *fake.Tape {
			first := s.blank()
			s.must(first.FailWritesAt(2_500_000))
			s.insert(first)
			job := s.archive(games)
			s.answer(s.problem(job, problem.WriteError), problem.UseBlankTape)
			s.waitForBlank(job, 2)
			s.insert(s.blank())
			s.wait(job, "done")
			return first
		}},
		{name: "a file that is wrong on the tape", write: func(s *scenario, games string) *fake.Tape {
			tp := s.blank()
			s.must(tp.MakeUnreadable("games/Game 01 (Europe)/disc.iso", 1_000_000))
			s.insert(tp)
			job := s.archive(games)
			s.wait(job, "done")
			s.wantLog(job, "will be written to it once more")
			return tp
		}},
		{name: "a cancel", write: func(s *scenario, games string) *fake.Tape {
			tp := s.blank()
			s.insert(tp)
			job := s.archive(games)
			s.waitUntil(job, "two games", func(j api.Job) bool { return j.Progress != nil && j.Progress.DoneBytes > 2_500_000 })
			s.tell(job, "cancel")
			s.wait(job, "cancelled")
			s.wait(s.archive(games), "done")
			return tp
		}},
		{name: "a file that changes while it is read", with: setup{reading: changeWhileRead(changing)}, write: func(s *scenario, games string) *fake.Tape {
			tp := s.blank()
			s.insert(tp)
			job := s.archive(games)
			s.wait(job, "done")
			return tp
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			play(t, tt.with, func(t *testing.T, s *scenario) {
				s.household(4)
				games := s.collectSmall("PS5", collection.Archive, "games")
				before := s.nasNow()
				s.scan()
				first := tt.write(s, games)
				if tt.with.reading != nil {
					if got := s.nas.read(changing); string(got[:100]) != string(noise("changed while read", 100)) {
						t.Fatalf("%s has not changed while it was read", changing)
					}
					before.Retake(t, s.nas.root, changing) // the user has done that
				}
				s.drive.eject()
				s.insert(first)
				s.wait(s.check(), "done")
				s.scan()
				s.wantWaiting(games, 0)
				storagetest.Same(t, s.nas.root, before)
			})
		})
	}
}

// ownBackup says whether a change is a backup of the catalog that this instance has made or
// deleted in its folder on the NAS.
var ownBackup = regexp.MustCompile(`^backup/tapeshelf/tapeshelf-catalog-[0-9a-f]{8}-\d{8}T\d{6}Z\.db\.zst$`)

// A copy, a check and a rebuild read the tapes and the NAS through the staging folder, and the
// catalog is backed up after every tape into a folder on the NAS, which other people use too.
// Only the backups of this instance come and go there.
func TestCopiesChecksAndRebuildsLeaveTheNASAsItWas(t *testing.T) {
	play(t, setup{backupsOnNAS: true, env: []string{"TAPESHELF_BACKUP_KEEP=1"}}, func(t *testing.T, s *scenario) {
		s.household(5)
		games := s.collect("PS5", collection.Archive, "games")
		place := send[api.Place](s, http.MethodPost, "/api/v1/places", object{"name": "Family house"}).ID
		send[api.Collection](s, http.MethodPatch, "/api/v1/collections/"+games, object{"version": s.collection(games).Version, "copies": 2, "copy_places": []string{place}})
		theirs := []string{
			"backup/tapeshelf/tapeshelf-catalog-0badcafe-20000101T000000Z.db.zst", // of another instance
			"backup/tapeshelf/kept for ever.db.zst",                               // renamed by the user
			"backup/tapeshelf/notes.txt",
		}
		for _, name := range theirs {
			s.nas.write(name, append([]byte("\x28\xb5\x2f\xfd"), noise(name, 100)...)) // as zstd begins
		}
		before := s.nasNow()
		s.scan()
		originals := s.small(2)
		job := s.archive(games)
		for i, tp := range originals {
			s.waitForBlank(job, i+1)
			s.insert(tp)
		}
		s.wait(job, "done")

		// The copy of T001 goes through the staging folder, and tapeshelf is stopped meanwhile.
		queued := s.unfinished()
		copying := queued[0].ID
		for _, j := range queued[1:] {
			s.tell(j.ID, "cancel")
		}
		old, other := originals[0], s.blank()
		s.waitFor(copying, "tape", "T001")
		s.insert(old)
		s.waitFor(copying, "blank_tape", "T101")
		s.restart()
		s.insert(other)
		s.wait(copying, "done")
		s.drive.eject()
		send[api.Tape](s, http.MethodPatch, "/api/v1/tapes/T101", object{"version": get[api.Tape](s, "/api/v1/tapes/T101").Version, "place": place})

		// T001 cannot be read in one place. The check finds that, and the rebuild reads the rest
		// of T001 and the file from the NAS. tapeshelf is stopped again while it waits.
		var damaged string
		for _, name := range s.written(old) {
			if path.Base(name) == "disc.iso" {
				damaged = name
			}
		}
		s.must(old.MakeUnreadable(damaged, 500_000))
		s.insert(old)
		s.wait(s.check(), "done")
		if p := s.failed(); p.Check.Unreadable != 1 {
			t.Errorf("the check says %+v", *p.Check)
		}
		rebuild := send[api.Job](s, http.MethodPost, "/api/v1/tapes/T001/rebuild", nil).ID
		s.waitFor(rebuild, "blank_tape", "T003")
		s.restart()
		made := s.blank()
		s.insert(made)
		s.wait(rebuild, "done")
		if !slices.Contains(s.written(made), damaged) {
			t.Errorf("%s is not on the new tape", damaged)
		}
		s.wantEmptyStaging()
		s.scan()
		s.wantWaiting(games, 0)

		var backups int
		for _, c := range storagetest.Diff(before, s.nasNow()) {
			switch {
			case c.Path == "backup/tapeshelf" && c.After != nil && c.Before != nil:
				// The folder has other backups now.
			case ownBackup.MatchString(c.Path) && !slices.Contains(theirs, c.Path) && (c.Before == nil) != (c.After == nil):
				if c.After != nil {
					backups++
				}
			default:
				t.Errorf("%s has changed", c)
			}
		}
		if backups != 1 {
			t.Errorf("the folder has %d backups of this instance, and keeps 1", backups)
		}
	})
}

// The catalog comes back from a tape after the data folder was lost, and the NAS is compared with
// it. Nothing there is taken for deleted, and nothing is touched.
func TestRecoveryLeavesTheNASAsItWas(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		s.household(2)
		games := s.collectSmall("PS5", collection.Archive, "games")
		s.scan()
		tp := s.first(games)
		s.drive.eject()
		before := s.nasNow()
		s.loseData()
		s.readCatalog(tp)
		send[struct{}](s, http.MethodPost, completeURL, object{"start_first_tape": false})
		s.scan()
		s.wantArchived(games)
		storagetest.Same(t, s.nas.root, before)
	})
}

// Snapshots read the NAS like a write job, also when the power fails or a job is cancelled. A
// restore of the first one back to where the files were, with "overwrite", replaces the files that
// it had, and deletes nothing that came later.
func TestSnapshotsLeaveTheNASAsItWas(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		s.nas.projects("docs")
		filemetatest.Set(t, s.nas.path("docs/app/LICENSE"), "user.licence", []byte("MIT"))
		s.must(os.Chmod(s.nas.path("docs/dokumenty/umowa najmu – zażółć.pdf"), 0o400))
		s.must(os.Symlink("app/LICENSE", s.nas.path("docs/LICENSE")))
		docs := s.collect("Projects & docs", collection.Snapshot, "docs")
		before := s.nasNow()
		tp := s.blank()
		s.insert(tp)
		s.wait(s.snapshot(docs), "done")
		first := s.nas.content("docs")

		// The user changes something, and the power fails during the next one.
		s.nas.write("docs/dokumenty/nowy.txt", noise("new", 30_000))
		s.must(os.Remove(s.nas.path("docs/app/src/empty.go")))
		s.nas.write("docs/app/src/a/x/module00.go", noise("changed", 400))
		before.Retake(t, s.nas.root, "docs/dokumenty/nowy.txt", "docs/app/src/empty.go", "docs/app/src/a/x/module00.go")
		s.drive.PowerOffAtSync(1, fake.AfterIndex)
		id := s.snapshot(docs)
		s.awaitPowerCut()
		s.finish(id, []*fake.Tape{tp})
		// The third one is cancelled while it writes.
		id = s.snapshot(docs)
		s.wait(id, "write")
		s.tell(id, "cancel")
		s.wait(id, "cancelled")
		s.scan()
		storagetest.Same(t, s.nas.root, before)

		taken := get[[]api.Snapshot](s, "/api/v1/collections/"+docs+"/snapshots")
		oldest := slices.MinFunc(taken, func(a, b api.Snapshot) int { return a.TakenAt.Compare(b.TakenAt) })
		s.restore(object{"folders": []object{{"collection": docs, "path": s.nas.path("docs")}}, "as_of": oldest.TakenAt, "to": s.nas.root, "on_conflict": "overwrite"})
		for _, c := range storagetest.Diff(before, s.nasNow()) {
			_, had := first[c.Path]
			folder := c.Before != nil && c.After != nil && c.After.Mode.IsDir()
			if !had && !folder {
				t.Errorf("%s has changed, and the snapshot does not have it", c)
			}
		}
		for name, content := range first {
			if got := string(s.nas.read(name)); got != content {
				t.Errorf("%s does not have its content of the first snapshot", name)
			}
		}
		if got := s.nas.read("docs/dokumenty/nowy.txt"); string(got) != string(noise("new", 30_000)) {
			t.Error("a file that came after the snapshot was changed")
		}
	})
}

// A restore adds files where it was sent, and changes nothing that is there, unless it is asked to
// replace a file. What a cancel or a power cut leaves are only whole files.
func TestRestoreAddsOnlyWhereItIsSent(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		s.household(2)
		games := s.collectSmall("PS5", collection.Archive, "games")
		s.scan()
		s.first(games)
		before := s.nasNow()
		everything := []object{{"collection": games, "path": s.nas.path("games")}}
		files := 0
		for _, f := range s.files(games) {
			if !strings.Contains(f.Path, "/empty") {
				files++
			}
		}
		// wantRestored checks what a restore has added below a folder. Unless some is true, that is
		// everything.
		wantRestored := func(when string, added []string, below string, some bool) {
			t.Helper()
			n := 0
			for _, name := range added {
				if below != "." && !strings.HasPrefix(name, below+"/") {
					continue
				}
				if strings.HasPrefix(path.Base(name), ".tapeshelf-restore-") {
					t.Errorf("%s: a temporary file is left: %s", when, name)
				}
				e := s.nasNow()[name]
				if !e.Mode.IsRegular() {
					continue
				}
				n++
				was, ok := before[strings.TrimSuffix(strings.TrimPrefix(name, below+"/"), ".restored")]
				if !ok || was.SHA256 != e.SHA256 || !was.ModTime.Equal(e.ModTime) {
					t.Errorf("%s: %s is not what was archived", when, name)
				}
			}
			if !some && n != files {
				t.Errorf("%s: %d files have come back, want %d", when, n, files)
			}
		}

		// Into a folder of its own.
		s.restore(object{"folders": everything, "to": s.nas.path("back")})
		wantRestored("into a folder of its own", storagetest.OnlyNew(t, s.nas.root, before, "back"), "back", false)
		s.must(os.RemoveAll(s.nas.path("back")))
		before.Retake(t, s.nas.root, "back")
		// Without a folder, into one of its own below restore.
		s.restore(object{"folders": everything})
		added := storagetest.OnlyNew(t, s.nas.root, before, "restore")
		if len(added) < 3 {
			t.Fatalf("a restore without a folder has added %q", added)
		}
		wantRestored("without a folder", added, added[1], false) // restore/<date>
		s.must(os.RemoveAll(s.nas.path("restore")))
		before.Retake(t, s.nas.root, "restore")

		// Back to where the files were, which are all there: each one gets a second name.
		s.restore(object{"folders": everything, "to": s.nas.root})
		added = storagetest.OnlyNew(t, s.nas.root, before, "games")
		wantRestored("where the files are", added, ".", false)
		for _, name := range added {
			if !strings.HasSuffix(name, ".restored") {
				t.Errorf("%s is new", name)
			}
			s.must(os.Remove(s.nas.path(name)))
			before.Retake(t, s.nas.root, name)
		}
		s.restore(object{"folders": everything, "to": s.nas.root, "on_conflict": "skip"})
		storagetest.Same(t, s.nas.root, before)

		// What the user has deleted comes back to its place.
		const game = "games/Game 02 (Europe)"
		s.must(os.RemoveAll(s.nas.path(game)))
		old := before
		before = s.nasNow()
		s.restore(object{"folders": []object{{"collection": games, "path": s.nas.path(game)}}, "to": s.nas.root})
		for _, name := range storagetest.OnlyNew(t, s.nas.root, before, game) {
			if e, was := s.nasNow()[name], old[name]; e.Mode.IsRegular() && (e.SHA256 != was.SHA256 || !e.ModTime.Equal(was.ModTime)) {
				t.Errorf("%s is not what was there", name)
			}
		}
		before.Retake(t, s.nas.root, game)

		// The user has changed a file, and wants it back as it was: only that one is replaced.
		const shot = "games/Game 01 (Europe)/media/screenshot-03.png"
		s.nas.write(shot, []byte("mine"))
		before.Retake(t, s.nas.root, shot)
		s.restore(object{"files": []object{{"id": s.file(games, shot)}}, "to": s.nas.root, "on_conflict": "overwrite"})
		for _, c := range storagetest.Diff(before, s.nasNow()) {
			if c.Path != shot && (c.After == nil || !c.After.Mode.IsDir() || slices.Contains(c.Fields(), "mode")) {
				t.Errorf("%s has changed with the file that was replaced", c)
			}
		}
		if s.nasNow()[shot].SHA256 != old[shot].SHA256 {
			t.Errorf("%s is not as it was", shot)
		}
		before.Retake(t, s.nas.root, shot)

		// A cancel, and a power cut. Neither leaves a file that is not whole.
		id := s.queue("restore", object{"folders": everything, "to": s.nas.path("cancelled")})
		s.wait(id, "running")
		s.pass(5 * time.Second)
		s.tell(id, "cancel")
		s.wait(id, "cancelled")
		id = s.queue("restore", object{"folders": everything, "to": s.nas.path("cut")})
		s.wait(id, "running")
		s.pass(5 * time.Second)
		s.cutPowerOfTheNAS()
		s.wait(id, "done")
		added = storagetest.OnlyNew(t, s.nas.root, before, "cancelled", "cut")
		wantRestored("after a cancel", added, "cancelled", true)
		wantRestored("after a power cut", added, "cut", false)
	})
}
