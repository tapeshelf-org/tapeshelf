package e2e

import (
	"bytes"
	"html"
	"io/fs"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/api"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

// mark presses the button of the page "Mark a tape as lost or damaged".
func (s *scenario) mark(tape string) {
	s.t.Helper()
	version := get[api.Tape](s, "/api/v1/tapes/"+tape).Version
	s.press("POST", routes.TapeLost(tape), "recovery-lost-"+tape, url.Values{"reason": {"damaged"}, "version": {strconv.FormatInt(version, 10)}}, 200, tape+" is marked as damaged")
}

// restoreAll restores the files whose paths have a word, and wants the content of each one in a folder.
// It returns what is there now.
func (s *scenario) restoreAll(word, to string, tapes []*fake.Tape, want map[string][]byte) (back map[string][]byte) {
	s.t.Helper()
	var ids []object
	for _, f := range get[struct{ Items []api.File }](s, "/api/v1/search?include_deleted=true&limit=500&q="+url.QueryEscape(word)).Items {
		ids = append(ids, object{"id": f.ID})
	}
	s.feed(s.queue("restore", object{"files": ids, "to": s.nas.path(to)}), tapes)
	back = map[string][]byte{}
	s.must(filepath.WalkDir(s.nas.path(to), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		name, err := filepath.Rel(s.nas.root, path)
		back[name] = content
		return err
	}))
	for name, content := range want {
		if !slices.ContainsFunc(slices.Collect(maps.Values(back)), func(got []byte) bool { return bytes.Equal(got, content) }) {
			s.t.Errorf("%s did not come back", name)
		}
	}
	return back
}

// T001 is an older copy, only it has a game, and its list of files is damaged. No check of it can pass, nothing
// rebuilds it, and no move reads it once it is marked as damaged. So the pages and the API say what to do before
// that, and a person who does it has the game on a new tape. Whoever has marked it already is told what the next move
// leaves behind, and gets the game with a restore that he has confirmed.
func TestAnOlderCopyThatCannotBeChecked(t *testing.T) {
	t.Parallel()
	const only, broken = "games/Game 01 (Europe)", "games/Game 02 (Europe)/disc.iso"
	for _, marked := range []bool{false, true} {
		t.Run(map[bool]string{false: "somebody follows the page", true: "it was marked before"}[marked], func(t *testing.T) {
			play(t, setup{}, func(t *testing.T, s *scenario) {
				s.nas.games("games", 2)
				games := s.collectSmall("PS5", collection.Archive, "games")
				s.change(games, object{"keep_open_above_bytes": tapeSize - 1_000_000}) // full after one job
				var tapes []*fake.Tape
				content := map[string][]byte{}
				for i := range 2 {
					s.nas.games("games", 2+i)
					s.scan()
					tp := s.blank()
					s.drive.insert2(tp)
					s.wait(s.archive(games), "done")
					tapes = append(tapes, tp)
				}
				for _, name := range s.paths(games) {
					if strings.HasPrefix(name, only+"/") {
						content[name] = s.nas.read(name)
					}
				}
				s.must(os.RemoveAll(s.nas.path(only)))
				s.scan()
				change := func(serial string, g tape.Generation) {
					s.must(s.drive.PullOut())
					next := s.connect(serial, g)
					next.adopt()
					s.drive.breaks()
					s.pass(10 * time.Second)
					s.plugging.Lock()
					s.drive, s.drives = next, []*drive{next}
					s.plugging.Unlock()
				}
				start := "/api/v1/migration/collections/" + games + "/start"

				// A file of the game could not be read when the tapes were moved, so T001 stays beside the new tape.
				s.must(tapes[0].MakeUnreadable(only+"/disc.iso", 100_000))
				change("MID", 6)
				made := s.tape(fake.TapeOptions{Generation: 6, Capacity: 3 * tapeSize})
				s.feed(send[api.Job](s, http.MethodPost, start, nil).ID, tapes, made)
				tapes = append(tapes, made)
				s.must(tapes[0].ClearFaults())
				for _, tp := range tapes {
					s.must(tp.Corrupt("_tapeshelf/catalog.db.zst", 100))
				}
				s.must(tapes[0].Corrupt("_tapeshelf/manifest.csv.zst", 100))
				s.loseData()
				for _, tp := range tapes {
					s.readCatalog(tp)
				}
				send[struct{}](s, http.MethodPost, completeURL, object{"start_first_tape": false})
				s.scan()
				if one := get[api.Tape](s, "/api/v1/tapes/T001"); one.OlderCopyOf != "T003" {
					t.Fatalf("T001 is %+v", one)
				}

				change("NEW", 7) // so somebody wants to move all of it again
				s.must(tapes[0].MakeUnreadable(broken, 100_000))
				s.insert(tapes[0])
				s.wait(s.check(), "done")
				details, lost, rebuild := routes.TapesWith(routes.TapesView{Tape: "T001"}), routes.Fragment("recovery-lost-T001"), routes.Fragment("recovery-rebuild-T001")
				const first = "restore what only this tape has now, while it still counts, to a folder of a collection"
				s.wantPage(details, first, "Do that before you mark it as damaged")
				s.wantPage(routes.Problems(), "T001 failed its check", first, "What to do now")
				s.wantPage(rebuild, "T001 is not rebuilt", first)
				s.wantPage(lost, "Only T001 has 1 file.", "before you mark it, while it still counts", "It can also have files that the catalog does not know")
				_, err := s.process.request(http.MethodPost, start, nil)
				if err == nil || !strings.Contains(err.Error(), "restore the files that only T001 has, while it still counts") || strings.Contains(err.Error(), "and rebuild it") {
					t.Errorf("the move is answered with %q", err)
				}

				if !marked {
					back := s.restoreAll("Game 01", "games/back", tapes, content)
					send[struct{}](s, http.MethodPost, "/api/v1/collections/"+games+"/folders", object{"path": s.nas.path("games"), "include_subfolders": true})
					s.scan()
					if page, err := s.process.request(http.MethodGet, lost, nil); err != nil || !strings.Contains(string(page), "Everything on it that the catalog knows exists somewhere else") {
						t.Errorf("only T001 still has something: %v, %s", err, page)
					}
					s.drive.eject()
					s.mark("T001")
					next := s.tape(fake.TapeOptions{Generation: 7, Capacity: 6 * tapeSize})
					s.feed(s.archive(games), tapes, next)
					for name, bytes := range back {
						if !s.sameOn(tapes[2], name, bytes) && !s.sameOn(next, name, bytes) {
							t.Errorf("%s is on no tape that counts", name)
						}
					}
					return
				}
				s.drive.eject()
				s.mark("T001")
				s.wantPage(details, "What to do now", "this tape is not rebuilt, so restore then what only it has")
				s.wantPage(rebuild, "T001 is not rebuilt", "restore what only this tape has, to a folder of a collection")
				s.wantPage(routes.MigrationPlan(), "behind on T001, which is marked as damaged", "Nothing else has what is left there.")
				s.wantPage(routes.Fragment("migration-move-"+games), "behind on T001, which is marked as damaged")
				s.fromDamaged("T001", only, "again", tapes, content)

				// He moves all the same. Nothing takes the place of T001 before somebody has said that its files stay there.
				move := send[api.Job](s, http.MethodPost, start, nil).ID
				s.feed(move, tapes, s.tape(fake.TapeOptions{Generation: 7, Capacity: 6 * tapeSize}))
				replace, files := jobPath(move)+"/replace", get[api.RecoveryPlan](s, "/api/v1/tapes/T001/recovery-plan").Nowhere.Files
				before := s.states()
				s.refused("conflict", replace, nil)
				s.refused("conflict", replace, object{"left_behind_files": files})
				s.refused("conflict", replace, object{"give_up_unknown_files": true})
				if after := s.states(); !slices.Equal(after, before) {
					t.Errorf("a refusal has changed %q to %q", before, after)
				}
				button := routes.JobReplaceLeaving(move, true, files, true)
				page, err := s.process.request(http.MethodGet, routes.Fragment("migration-move-"+games), nil)
				for _, want := range []string{"only on T001 and stay", "Nobody knows everything that is on T001", html.EscapeString(button), routes.TapeLostFiles("T001")} {
					if err != nil || !strings.Contains(string(page), want) {
						t.Errorf("the page does not have %q: %v\n%s", want, err, page)
					}
				}
				if list, err := s.process.request(http.MethodGet, routes.TapeLostFiles("T001"), nil); err != nil || !strings.Contains(string(list), only+"/disc.iso") {
					t.Errorf("the list of these files is %s, %v", list, err)
				}
				s.press("POST", button, "migration-move-"+games, nil, 200, "")
				if one := get[api.Tape](s, "/api/v1/tapes/T001"); one.State != "replaced" {
					t.Errorf("T001 is %+v", one)
				}

				// Whoever keeps T001 has the damaged tape that it was before.
				s.wantPage(lost, "Keep T001 as damaged", "It was marked as damaged then")
				s.press("POST", routes.TapeKeep("T001"), "recovery-lost-T001", nil, 200, "")
				s.wantPage(lost, "T001 is marked as damaged")
				if one := get[api.Tape](s, "/api/v1/tapes/T001"); one.State != "damaged" || one.OlderCopyOf != "T004" {
					t.Errorf("the kept tape is %+v", one)
				}
			})
		})
	}
}

// The list of a tape of snapshots is damaged, so no check of it can pass. What only it has comes back as long as
// nobody has marked it.
func TestATapeOfSnapshotsThatCannotBeChecked(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		s.nas.projects("docs")
		docs := s.collect("Projects & docs", collection.Snapshot, "docs")
		tp := s.blank()
		s.insert(tp)
		s.wait(s.snapshot(docs), "done")
		const word = "LICENSE"
		content := map[string][]byte{}
		for _, name := range s.paths(docs) {
			if strings.HasPrefix(name, "docs/library/") && strings.HasSuffix(name, word) {
				content[name] = s.nas.read(name)
			}
		}
		if len(content) == 0 {
			t.Fatal("no such file")
		}
		s.must(os.RemoveAll(s.nas.path("docs/library")))
		s.scan()
		s.drive.eject()
		s.must(tp.Corrupt("_tapeshelf/catalog.db.zst", 100))
		s.must(tp.Corrupt("_tapeshelf/manifest.csv.zst", 100))
		s.loseData()
		s.readCatalog(tp)
		send[struct{}](s, http.MethodPost, completeURL, object{"start_first_tape": false})
		s.scan()
		s.insert(tp)
		s.wait(s.check(), "done")

		lost := routes.Fragment("recovery-lost-T001")
		s.wantPage(lost, "Only T001 has", "restore what only it has before you mark it, while it still counts")
		s.wantPage(routes.Problems(), "T001 failed its check", "What to do now")
		s.restoreAll(word, "back", []*fake.Tape{tp}, content)
		s.drive.eject()
		s.mark("T001")
		s.wantPage(lost, "A restore asks before it reads it")

		for _, f := range get[struct{ Items []api.File }](s, "/api/v1/search?include_deleted=true&q="+word).Items {
			if slices.ContainsFunc(f.Versions, func(v api.FileVersion) bool { return len(v.Locations) > 0 }) {
				ask := object{"files": []object{{"id": f.ID}}, "to": s.nas.path("again")}
				s.refused("conflict", "/api/v1/jobs?dry_run=true", object{"kind": "restore", "files": ask["files"], "to": ask["to"]})
				ask["allow_damaged_tapes"] = true
				s.feed(s.queue("restore", ask), []*fake.Tape{tp})
				if got, err := os.ReadFile(s.nas.path("again") + strings.TrimPrefix(f.Path, s.nas.root)); err != nil || !slices.ContainsFunc(slices.Collect(maps.Values(content)), func(want []byte) bool { return bytes.Equal(got, want) }) {
					t.Errorf("%s has not come back from the damaged tape: %v", f.Path, err)
				}
				return
			}
		}
		t.Error("the catalog has no such file on the tape")
	})
}

// The only tape of a collection of snapshots is marked as damaged. A folder still comes back as it was on a day,
// after the question on the page of the collection.
func TestAFolderAsItWasFromADamagedTape(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		s.nas.projects("docs")
		docs := s.collect("Projects & docs", collection.Snapshot, "docs")
		tp := s.blank()
		s.insert(tp)
		s.wait(s.snapshot(docs), "done")
		content := map[string][]byte{}
		for _, name := range s.paths(docs) {
			if strings.HasPrefix(name, "docs/app/src/") {
				content[name] = s.nas.read(name)
			}
		}
		s.must(os.RemoveAll(s.nas.path("docs/app")))
		s.pass(time.Hour)
		id := s.snapshot(docs)
		s.addsToOnlyCopy(id, "T001") // what was deleted
		s.wait(id, "done")
		s.drive.eject()
		s.mark("T001")

		snapshots := get[[]api.Snapshot](s, "/api/v1/collections/"+docs+"/snapshots")
		if len(snapshots) != 2 {
			t.Fatalf("the snapshots are %+v", snapshots)
		}
		first, folder := snapshots[1].TakenAt.Format(time.RFC3339), s.nas.path("docs/app/src")
		s.wantPage(routes.SnapshotsRestoreOf(docs, first, folder), "only on T001, which is marked as damaged", "Some of these files may not be readable")
		ask := object{"kind": "restore", "as_of": first, "folders": []object{{"collection": docs, "path": folder}}}
		s.refused("conflict", "/api/v1/jobs", ask)
		ask["allow_damaged_tapes"] = true
		plan := send[api.RestorePlan](s, http.MethodPost, "/api/v1/jobs?dry_run=true", ask)
		if !slices.Equal(plan.OnlyDamaged.Tapes, []string{"T001"}) || plan.OnlyDamaged.Files != int64(len(content)) {
			t.Errorf("the plan has %+v, want %d files", plan, len(content))
		}
		s.press("POST", routes.QueueJob(), "snapshots-plan", url.Values{"as_of": {first}, "folder": {docs + ":" + folder}, "allow_damaged_tapes": {"true"}}, 200, "")
		s.feed(s.lastJob(), []*fake.Tape{tp})
		for name, want := range content {
			if got, err := os.ReadFile(filepath.Join(plan.To, name)); err != nil || !bytes.Equal(got, want) {
				t.Errorf("%s has not come back as it was: %v", name, err)
			}
		}
		if one := get[api.Tape](s, "/api/v1/tapes/T001"); one.State != "damaged" {
			t.Errorf("T001 is %+v", one)
		}
	})
}

// lastJob returns the job that was added last.
func (s *scenario) lastJob() (id int64) {
	s.t.Helper()
	for _, j := range get[struct{ Items []api.Job }](s, "/api/v1/jobs?limit=500").Items {
		id = max(id, j.ID)
	}
	return id
}

// fromDamaged restores a folder of the NAS from a tape that is marked as damaged, as a person does on Find and
// restore, and wants these files back. It returns the job.
func (s *scenario) fromDamaged(number, folder, to string, tapes []*fake.Tape, want map[string][]byte) api.Job {
	s.t.Helper()
	of := get[[]api.Collection](s, "/api/v1/collections")[0].ID + ":" + s.nas.path(folder)
	s.wantPage(routes.RestorePlan(routes.RestoreView{Folders: []string{of}}), "only on "+number+", which is marked as damaged")
	s.press("POST", routes.QueueJob(), "restore-form", url.Values{"folder": {of}, "to": {s.nas.path(to)}, "allow_damaged_tapes": {"true"}}, 200, "")
	j := s.feed(s.lastJob(), tapes)
	for name, content := range want {
		if got, err := os.ReadFile(s.nas.path(to + "/" + name)); err != nil || !bytes.Equal(got, content) {
			s.t.Errorf("%s has not come back as it was: %v", name, err)
		}
	}
	return j
}

// T001 has a bad spot, and somebody has marked it as damaged. The games are gone from the NAS and on no other tape.
// He gets back all but the file on that spot, and they are safe again only when they are on a new tape.
func TestRestoreFromATapeWithABadSpot(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		s.nas.games("games", 3)
		games := s.collectSmall("PS5", collection.Archive, "games")
		s.scan()
		tp := s.blank()
		s.insert(tp)
		s.wait(s.archive(games), "done")
		const bad = "games/Game 02 (Europe)/disc.iso"
		content := map[string][]byte{}
		for _, name := range s.paths(games) {
			if name != bad {
				content[name] = s.nas.read(name)
			}
		}
		s.must(os.RemoveAll(s.nas.path("games")))
		s.must(os.Mkdir(s.nas.path("games"), 0o755))
		s.scan()
		s.must(tp.MakeUnreadable(bad, 100_000))
		s.drive.eject()
		s.mark("T001")

		ask := object{"kind": "restore", "folders": []object{{"collection": games, "path": s.nas.path("games")}}, "to": s.nas.path("back")}
		_, err := s.process.request(http.MethodPost, "/api/v1/jobs", ask)
		for _, want := range []string{`"code":"conflict"`, `"tapes":["T001"]`, "allow_damaged_tapes"} {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("without the confirmation, the answer is %v, want %s", err, want)
			}
		}
		only := func() int64 { return get[api.RecoveryPlan](s, "/api/v1/tapes/T001/recovery-plan").Nowhere.Files }
		all := only()
		before, err := tp.Files()
		s.must(err)
		j := s.fromDamaged("T001", "games", "back", []*fake.Tape{tp}, content)
		if _, err := os.Stat(s.nas.path("back/" + bad)); !os.IsNotExist(err) {
			t.Errorf("the file on the bad spot has its name: %v", err)
		}
		s.wantPage(routes.JobLog(j.ID), "Game 02 (Europe)/disc.iso", "T001 stays marked as damaged")
		if after, err := tp.Files(); err != nil || !slices.Equal(after, before) {
			t.Errorf("the restore has written to the tape: %v", err)
		}
		s.scan()
		if one := get[api.Tape](s, "/api/v1/tapes/T001"); one.State != "damaged" || only() != all {
			t.Errorf("after the restore, T001 is %s and %d files are nowhere else, want %d", one.State, only(), all)
		}

		for name := range content {
			s.must(os.MkdirAll(filepath.Dir(s.nas.path(name)), 0o755))
			s.must(os.Rename(s.nas.path("back/"+name), s.nas.path(name)))
		}
		s.scan()
		next := s.blank()
		s.feed(s.archive(games), nil, next)
		if got := only(); got != 1 {
			t.Errorf("%d files are still only on T001, want the one on the bad spot", got)
		}
	})
}
