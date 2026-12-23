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
// rebuilds it, and no restore reads it once it is marked as damaged. So the pages and the API say what to do before
// that, and a person who does it has the game on a new tape. Whoever has marked it already is told what the next move
// leaves behind, and gets the game by hand.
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
				s.wantPage(details, first, "Do not mark it as damaged before that")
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
				s.wantPage(details, "What to do now", "this tape is not rebuilt, so copy what only it has yourself")
				s.wantPage(rebuild, "T001 is not rebuilt", "copy what only this tape has yourself")
				s.wantPage(routes.MigrationPlan(), "behind on T001, which is marked as damaged", "Nothing else has what is left there.")
				s.wantPage(routes.Fragment("migration-move-"+games), "behind on T001, which is marked as damaged")
				for name, want := range content {
					if got, err := tapes[0].ReadFile(name); len(want) > 1_000_000 && (err != nil || !bytes.Equal(got, want)) {
						t.Errorf("nobody can copy %s from the tape: %v", name, err)
					}
				}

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
		for _, f := range get[struct{ Items []api.File }](s, "/api/v1/search?include_deleted=true&q="+word).Items {
			if slices.ContainsFunc(f.Versions, func(v api.FileVersion) bool { return len(v.Locations) > 0 }) {
				s.refused("conflict", "/api/v1/jobs?dry_run=true", object{"kind": "restore", "files": []object{{"id": f.ID}}, "to": s.nas.path("again")})
				break
			}
		}
	})
}
