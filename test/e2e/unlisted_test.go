package e2e

import (
	"bytes"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/api"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

// The list of files on T001 is damaged when the catalog comes back from the tapes, and T002 has no copy of
// the catalog either. So nobody knows what is on T001, and one of its files exists nowhere else. Nothing may
// say that a new tape has everything before a check has read what is there. If the check cannot read all of
// it, somebody has to decide.
func TestMoveATapeWithoutAList(t *testing.T) {
	t.Parallel()
	const only, broken = "games/Game 01 (Europe)/disc.iso", "games/Game 02 (Europe)/disc.iso"
	for _, readable := range []bool{true, false} {
		t.Run(map[bool]string{true: "the check reads everything", false: "a file cannot be read"}[readable], func(t *testing.T) {
			play(t, setup{}, func(t *testing.T, s *scenario) {
				s.nas.games("games", 2)
				games := s.collectSmall("PS5", collection.Archive, "games")
				s.change(games, object{"keep_open_above_bytes": tapeSize - 1_000_000}) // full after one job
				var tapes []*fake.Tape
				write := func() {
					s.scan()
					tp := s.blank()
					s.drive.insert2(tp)
					s.wait(s.archive(games), "done")
					tapes = append(tapes, tp)
				}
				write()
				// The tape has an empty file only once, and only its list knew the second one.
				wasOn1 := slices.DeleteFunc(s.paths(games), func(name string) bool { return name == "games/Game 02 (Europe)/.nomedia" })
				all := s.paths(games)
				s.nas.games("games", 3)
				write()
				for _, name := range s.paths(games) {
					if !slices.Contains(all, name) {
						all = append(all, name)
					}
				}
				content := map[string][]byte{}
				for _, name := range all {
					content[name] = s.nas.read(name)
				}
				s.must(os.RemoveAll(s.nas.path("games/Game 01 (Europe)")))
				s.scan()
				for tp, names := range map[int][]string{0: {"catalog.db.zst", "manifest.csv.zst"}, 1: {"catalog.db.zst"}} {
					for _, name := range names {
						s.must(tapes[tp].Corrupt("_tapeshelf/"+name, 100))
					}
				}
				s.loseData()
				for _, tp := range tapes {
					s.readCatalog(tp)
				}
				send[struct{}](s, http.MethodPost, completeURL, object{"start_first_tape": false})
				s.scan()
				s.want("after the recovery", s.states(), "T001 lto5 full", "T002 lto5 full")

				s.must(s.drive.PullOut())
				next := s.connect("NEW", 7)
				next.adopt()
				s.drive.breaks()
				s.pass(10 * time.Second)
				s.plugging.Lock()
				s.drive, s.drives = next, []*drive{next}
				s.plugging.Unlock()
				start := "/api/v1/migration/collections/" + games + "/start"

				// Nobody says that everything is somewhere else, and nothing is done as if it was.
				nobodyKnows := func(when string) {
					t.Helper()
					for path, body := range map[string]any{start: nil, "/api/v1/tapes/T001/copy": object{}, "/api/v1/tapes/T001/rebuild": nil} {
						_, err := s.process.request(http.MethodPost, path, body)
						if err == nil || !strings.Contains(err.Error(), `"code":"conflict"`) || !strings.Contains(err.Error(), "T001 can have files that the catalog does not know") || !strings.Contains(err.Error(), "Check T001 first") {
							t.Errorf("%s, %s is answered with %v", when, path, err)
						}
					}
					const says = "Nobody knows everything that is on T001"
					s.wantPage(routes.MigrationPlan(), says)
					s.wantPage(routes.Fragment("recovery-lost-T001"), "T001 can have files that the catalog does not know")
					s.wantPage(routes.Fragment("recovery-rebuild-T001"), "Check T001 first")
					s.wantPage(routes.TapeCopy("T001"), "Check T001 first")
				}
				nobodyKnows("after the recovery")

				if !readable {
					s.must(tapes[0].MakeUnreadable(broken, 100_000))
				}
				next.insert2(tapes[0])
				check := s.check()
				s.wait(check, "done")
				var known []string
				row, err := s.library().Tape(t.Context(), "T001")
				s.must(err)
				files, err := catalog.New(s.process.store).FilesAt(t.Context(), games, all)
				s.must(err)
				for _, f := range files {
					if slices.ContainsFunc(f.Locations, func(l catalog.Location) bool { return l.Readable && l.Tape == row.Row }) {
						known = append(known, f.Path)
					}
					// The collection has no folder any more, so nobody can know what the NAS still has.
					if on1 := slices.Contains(wasOn1, f.Path); on1 != (f.NAS == catalog.Left) {
						t.Errorf("%s is %s on the NAS", f.Path, f.NAS)
					}
					if folder := strings.Join(strings.Split(f.Path, "/")[:2], "/"); f.Item == 0 && folder != "" {
						t.Errorf("%s belongs to no item", f.Path)
					}
				}
				if !readable {
					s.wantLog(check, "“"+broken+"” on T001 cannot be read, and the catalog knows nothing about it.", "not all of them can be read")
					wasOn1 = slices.DeleteFunc(wasOn1, func(name string) bool { return name == broken })
					nobodyKnows("after the check")
				}
				if slices.Sort(known); !slices.Equal(known, wasOn1) {
					t.Errorf("after the check, the catalog knows on T001 %q, want %q", known, wasOn1)
				}

				if !readable { // somebody decides
					send[api.Tape](s, http.MethodPost, "/api/v1/tapes/T001/lost", object{"reason": "damaged"})
					s.wantPage(routes.Fragment("recovery-rebuild-T001"), "T001 can have files that the catalog does not know")
					made := s.tape(fake.TapeOptions{Generation: 7, Capacity: 6 * tapeSize})
					job := send[api.Job](s, http.MethodPost, "/api/v1/tapes/T001/rebuild", nil).ID
					s.feed(job, tapes, made)
					s.wantLog(job, "It has every file of T001 that the catalog knows. T001 can have had more that nobody has a list of.")
					for _, name := range wasOn1 {
						if !s.sameOn(made, name, content[name]) {
							t.Errorf("%s is not on the rebuilt tape", name)
						}
					}
					return
				}
				s.wantLog(check, "The catalog has the content of every file now that is on T001.")
				s.must(next.PullOut())
				made := s.tape(fake.TapeOptions{Generation: 7, Capacity: 6 * tapeSize})
				job := send[api.Job](s, http.MethodPost, start, nil).ID
				s.feed(job, tapes, made)
				s.wantLog(job, "T003 has everything that is on T001 and T002")
				if got := s.lacks("T003"); len(got) > 0 {
					t.Errorf("the new tape lacks %q", got)
				}
				for _, name := range all {
					if !s.sameOn(made, name, content[name]) {
						t.Errorf("%s is not on the new tape", name)
					}
				}
				send[[]api.Tape](s, http.MethodPost, jobPath(job)+"/replace", object{})
				s.want("after the move", s.states(), "T001 lto5 replaced", "T002 lto5 replaced", "T003 lto7 open")
			})
		})
	}
}

// paths returns the files of a collection by their paths.
func (s *scenario) paths(slug string) (all []string) {
	s.t.Helper()
	for _, f := range s.files(slug) {
		all = append(all, f.Path)
	}
	slices.Sort(all)
	return all
}

// sameOn says whether a tape has a file with this content, on its own or in a pack.
func (s *scenario) sameOn(tp *fake.Tape, name string, content []byte) bool {
	s.t.Helper()
	if len(content) == 0 {
		return true // the tape has nothing of it but the name, in a list
	}
	if got, err := tp.ReadFile(name); err == nil {
		return bytes.Equal(got, content)
	}
	files, err := tp.Files()
	s.must(err)
	for _, f := range files {
		if strings.HasSuffix(f.Path, ".tar") {
			got, err := tp.ReadFile(f.Path)
			s.must(err)
			if bytes.Contains(got, content) {
				return true
			}
		}
	}
	return false
}

// After a recovery, the page Tapes names each tape of which the catalog may not know everything. What it says about
// a tape helps, whatever has become of the tape, and "Nobody needs it" does not say that everything is safe.
func TestThePageTapesNamesTapesWithoutAList(t *testing.T) {
	t.Parallel()
	const (
		only   = "games/Game 01 (Europe)/disc.iso"
		title  = "Nobody knows everything that is on T001"
		marked = "May have more files"
	)
	page, panel := routes.TapesWith(routes.TapesView{Tape: "T001"}), "tapes-panel-T001"
	for name, tt := range map[string]struct {
		// becomes says what happens to T001 after the recovery, and helps does what the page says then, up to a
		// check that adds the files.
		becomes, helps func(s *scenario, tapes []*fake.Tape)
	}{
		"it counts": {helps: func(s *scenario, _ []*fake.Tape) {
			s.wantPage(page, title, "A check reads these files and adds them to the catalog.")
		}},
		"it is lost": {
			becomes: func(s *scenario, _ []*fake.Tape) {
				send[api.Tape](s, http.MethodPost, "/api/v1/tapes/T001/lost", object{"reason": "lost"})
			},
			helps: func(s *scenario, _ []*fake.Tape) {
				s.wantPage(page, title, "If you find the tape, mark it as found, and then check it.", "Mark it as found")
				s.press("POST", routes.TapeFound("T001"), "recovery-lost-T001", nil, 200, "")
			},
		},
		"it is damaged": {
			becomes: func(s *scenario, _ []*fake.Tape) {
				send[api.Tape](s, http.MethodPost, "/api/v1/tapes/T001/lost", object{"reason": "damaged"})
			},
			helps: func(s *scenario, tapes []*fake.Tape) {
				s.wantPage(page, title, "if nothing at all is wrong with it, it counts again, and the check after that adds the other files")
				if content, err := tapes[0].ReadFile(only); err != nil || len(content) == 0 { // somebody without tapeshelf
					s.t.Errorf("%s has %d bytes, %v", only, len(content), err)
				}
				s.must(tapes[0].ClearFaults()) // such as in another drive
				s.press("POST", routes.TapeCheck("T001"), panel, nil, 200, "T001")
				s.insert(tapes[0])
				s.wait(s.unfinished()[0].ID, "done")
				s.want("after the first check", s.states()[:1], "T001 lto5 full")
				s.wantPage(page, title)
				s.drive.eject()
			},
		},
		"it was replaced": {
			becomes: func(s *scenario, tapes []*fake.Tape) {
				s.must(tapes[0].MakeUnreadable(only, 100_000))
				s.insert(tapes[0])
				s.wait(s.check(), "done")
				s.wantPage(page, title, "not all of them can be read", "mark it as damaged and rebuild it")
				s.drive.eject()
				send[api.Tape](s, http.MethodPost, "/api/v1/tapes/T001/lost", object{"reason": "damaged"})
				s.feed(send[api.Job](s, http.MethodPost, "/api/v1/tapes/T001/rebuild", nil).ID, tapes, s.blank())
				s.want("after the rebuild", s.states(), "T001 lto5 replaced", "T002 lto5 full", "T003 lto5 full")
				s.must(tapes[0].ClearFaults())
				s.drive.eject()
			},
			helps: func(s *scenario, _ []*fake.Tape) {
				s.wantPage(page, title, "choose “I still have this tape”", "Nobody needs it")
				s.wantPage(routes.Fragment("tapes-question-T001"), title, "I still have this tape")
				s.press("POST", routes.TapeKeep("T001"), "recovery-lost-T001", nil, 200, "")
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			play(t, setup{}, func(t *testing.T, s *scenario) {
				s.nas.games("games", 1)
				games := s.collectSmall("PS5", collection.Archive, "games")
				s.change(games, object{"keep_open_above_bytes": tapeSize - 1_000_000}) // full after one job
				var tapes []*fake.Tape
				for i := range 2 {
					s.nas.games("games", i+1)
					s.scan()
					tp := s.blank()
					s.drive.insert2(tp)
					s.wait(s.archive(games), "done")
					tapes = append(tapes, tp)
				}
				old := tapes[0]
				s.must(os.RemoveAll(s.nas.path("games/Game 01 (Europe)")))
				s.scan()
				for _, tp := range tapes {
					s.must(tp.Corrupt("_tapeshelf/catalog.db.zst", 100))
				}
				s.must(old.Corrupt("_tapeshelf/manifest.csv.zst", 100))
				s.loseData()
				for _, tp := range tapes {
					s.readCatalog(tp)
				}
				send[struct{}](s, http.MethodPost, completeURL, object{"start_first_tape": false})
				s.scan()
				s.drive.eject()
				if tt.becomes != nil {
					tt.becomes(s, tapes)
				}
				s.wantPage("/tapes", marked)
				tt.helps(s, tapes)
				s.press("POST", routes.TapeCheck("T001"), panel, nil, 200, "T001")
				s.insert(old)
				s.wait(s.unfinished()[0].ID, "done")
				all := s.library()
				row, err := all.Tape(t.Context(), "T001")
				s.must(err)
				files, err := catalog.New(s.process.store).FilesAt(t.Context(), games, []string{only})
				s.must(err)
				if row.Unlisted || len(files) != 1 || !slices.ContainsFunc(files[only].Locations, func(l catalog.Location) bool { return l.Tape == row.Row }) {
					t.Errorf("after the check, T001 is %+v, and the catalog has of %s %+v", row, only, files[only])
				}
				list, err := s.process.request(http.MethodGet, page, nil)
				if s.must(err); strings.Contains(words(string(list)), marked) || strings.Contains(words(string(list)), title) {
					t.Error("the page still says that T001 may have more files")
				}
			})
		})
	}
}
