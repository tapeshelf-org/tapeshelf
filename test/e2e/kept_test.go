package e2e

import (
	"bytes"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/api"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

// An old tape counts beside the tape of a move, because only the old one has a file as far as the catalog
// knows. There are several ways to that. The next move brings that file too, whichever way it was, and
// afterwards no tape is given up that has the only copy of anything.
func TestMoveBringsWhatOnlyAKeptTapeHas(t *testing.T) {
	t.Parallel()
	const only = "games/Game 01 (Europe)/disc.iso"
	for _, tt := range []struct {
		name string
		// The first move cannot read the file, and nobody else has it.
		unread bool
		// These are damaged on the tape of the first move, before the catalog is lost and comes back.
		damaged []string
		// Somebody says that the first move is good enough, and keeps T001 after that. The catalog is not lost.
		byHand bool
		// T001 is checked before the second move, which does not ask for what the last check could not read.
		checked bool
		// want is what the tapes are before the second move, and copies what the two first ones are then.
		want, copies []string
		others       string // from which the job reads
	}{
		{name: "the list of the new tape is damaged", damaged: []string{"_tapeshelf/catalog.db.zst", "_tapeshelf/manifest.csv.zst"},
			want: []string{"T001 lto5 full", "T002 lto5 full", "T003 lto6 full"}, copies: []string{"1 of T003", "1 of T003"}, others: "T001"},
		{name: "a file was not read", unread: true, checked: true,
			want: []string{"T001 lto5 check_due", "T002 lto5 replaced", "T003 lto6 open"}, copies: []string{"1 of T003", ""}, others: "T001"},
		{name: "a file was not read, and the catalog comes from the lists", unread: true, damaged: []string{"_tapeshelf/catalog.db.zst"},
			want: []string{"T001 lto5 full", "T002 lto5 replaced", "T003 lto6 open"}, copies: []string{"1 of T003", ""}, others: "T001"},
		{name: "a file was not read, and nobody checks the tape", unread: true,
			want: []string{"T001 lto5 check_due", "T002 lto5 replaced", "T003 lto6 open"}, copies: []string{"1 of T003", ""}},
		{name: "somebody keeps the tape", unread: true, byHand: true, checked: true,
			want: []string{"T001 lto5 check_due", "T002 lto5 replaced", "T003 lto6 open"}, copies: []string{"2 of T003", ""}, others: "T001"},
	} {
		t.Run(tt.name, func(t *testing.T) {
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
				content := s.nas.read(only)
				s.must(os.Remove(s.nas.path(only)))
				s.scan()

				var before func() // the job is added
				move := func(serial string, made *fake.Tape) (job int64) {
					t.Helper()
					s.must(s.drive.PullOut())
					next := s.connect(serial, made.State().Generation)
					next.adopt()
					s.drive.breaks()
					s.pass(10 * time.Second)
					s.plugging.Lock()
					s.drive, s.drives = next, []*drive{next}
					s.plugging.Unlock()
					if before != nil {
						before()
					}
					job = send[api.Job](s, http.MethodPost, "/api/v1/migration/collections/"+games+"/start", nil).ID
					s.feed(job, tapes, made)
					tapes = append(tapes, made)
					return job
				}
				if tt.unread {
					s.must(tapes[0].MakeUnreadable(only, 100_000))
				}
				first := move("MID", s.tape(fake.TapeOptions{Generation: 6, Capacity: 3 * tapeSize}))
				s.must(tapes[0].ClearFaults()) // such as after the drive was cleaned
				if tt.byHand {
					send[[]api.Tape](s, http.MethodPost, jobPath(first)+"/replace", object{"missing_files": 1})
					send[api.Tape](s, http.MethodPost, "/api/v1/tapes/T001/retire", object{"disposition": "keep"})
				} else {
					for _, name := range tt.damaged {
						s.must(tapes[2].Corrupt(name, 100))
					}
					s.loseData()
					for _, tp := range tapes {
						s.readCatalog(tp)
					}
					send[struct{}](s, http.MethodPost, completeURL, object{"start_first_tape": false})
					s.scan()
				}
				s.want("before the move", s.states(), tt.want...)
				for i, want := range tt.copies {
					tp := get[api.Tape](s, "/api/v1/tapes/"+s.numbered(i))
					if got := fmt.Sprint(tp.CopyNumber, " of ", tp.OlderCopyOf); want != "" && got != want {
						t.Errorf("%s is copy %s, want %s", tp.ID, got, want)
					}
				}

				// Everything is at home, so all of it is at risk, also what only an old tape has.
				atRisk := func(when, newest string, more int64) {
					t.Helper()
					want := get[api.Tape](s, "/api/v1/tapes/"+newest).UsedBytes + more
					e, o := get[api.Exposure](s, "/api/v1/exposure"), get[api.Overview](s, "/api/v1/overview")
					if e.Bytes != want || e.OfBytes != want || len(e.Places) != 1 || e.Places[0].Bytes != want || o.OnePlace.Bytes != want {
						t.Errorf("%s, %+v is at risk, and Overview says %+v, want %d bytes", when, e, o.OnePlace, want)
					}
				}
				onlyOld := int64(len(content))
				if len(tt.damaged) > 1 { // the catalog knows no file on T003
					older, err := s.library().OnOlder(t.Context())
					s.must(err)
					onlyOld = older["T003"]
				}
				atRisk("before the move", "T003", onlyOld)

				if tt.checked {
					s.must(s.drive.PullOut())
					s.insert(tapes[0])
					s.wait(s.check(), "done")
					s.pass(time.Minute)
					for _, j := range s.unfinished() { // T003 would get the file by itself now
						s.tell(j.ID, "cancel")
					}
				}

				if len(tt.damaged) > 1 {
					// The plan counts what comes along.
					older, err := s.library().OnOlder(t.Context())
					s.must(err)
					merged := get[api.Tape](s, "/api/v1/tapes/T003")
					bytes := merged.UsedBytes + older["T003"]
					if older["T003"] < 2_000_000 {
						t.Errorf("beside T003 are %d bytes", older["T003"])
					}
					page, err := s.process.request(http.MethodGet, routes.MigrationPlanChosen(url.Values{"generation": {"7"}}), nil)
					s.must(err)
					if want := "Vol. 2 · T003, " + format.Bytes(bytes); !strings.Contains(string(page), want) {
						t.Errorf("the plan does not say %q: %s", want, regexp.MustCompile(`aria-label="Vol[^"]*"`).FindString(string(page)))
					}
					// Nobody can say what T003 has before a check has read it.
					s.refused("conflict", "/api/v1/migration/collections/"+games+"/start", nil)
					s.must(s.drive.PullOut())
					s.insert(tapes[2])
					s.wait(send[api.Job](s, http.MethodPost, "/api/v1/tapes/T003/check", nil).ID, "done")
					if older, err := s.library().OnOlder(t.Context()); err != nil || older["T003"] != 0 {
						t.Errorf("after the check, %d bytes are only beside T003, %v", older["T003"], err)
					}
				}

				// Whoever looks at the plan learns before the job which tape it will not ask for.
				before = func() {
					s.wantUnread(tt.others == "", routes.MigrationPlan(), "1 file is left only on T001", routes.TapeCheck("T001"))
					s.wantUnread(tt.others == "", routes.TapesWith(routes.TapesView{Tape: "T001"}), "1 file is left only here", routes.TapeCheck("T001"))
				}
				second := move("NEW", s.tape(fake.TapeOptions{Generation: 7, Capacity: 6 * tapeSize}))
				if tt.others == "" {
					// Somebody accepts that, and T001 stays what it is, because the file is only there.
					s.wantLog(second, "is only on T001, and could not be read there the last time")
					s.refused("conflict", jobPath(second)+"/replace", nil)
					send[[]api.Tape](s, http.MethodPost, jobPath(second)+"/replace", object{"missing_files": 1})
					s.want("after the move", s.states(), "T001 lto5 check_due", "T002 lto5 replaced", "T003 lto6 replaced", "T004 lto7 open")
					s.wantPage(routes.TapesWith(routes.TapesView{Tape: "T001"}), "Still counts beside T004")
					atRisk("after the move", "T004", int64(len(content)))
					return
				}
				if len(tt.damaged) < 2 {
					s.wantLog(second, "came from "+tt.others)
				}
				if got := s.lacks("T004"); len(got) > 0 {
					t.Errorf("the new tape lacks %q", got)
				}
				if got, err := tapes[3].ReadFile(only); err != nil || !bytes.Equal(got, content) {
					t.Errorf("the file on the new tape has %d bytes, %v, want %d", len(got), err, len(content))
				}
				send[[]api.Tape](s, http.MethodPost, jobPath(second)+"/replace", object{})
				made, err := s.library().Tape(t.Context(), "T004")
				s.must(err)
				for _, f := range s.files(games) {
					if !slices.ContainsFunc(f.Locations, func(l catalog.Location) bool { return l.Readable && l.Tape == made.Row }) {
						t.Errorf("%s is not on the new tape: %+v", f.Path, f.Locations)
					}
				}
				// Nothing is only on an old tape any more. Copy 2 goes on counting, as every such copy.
				after := []string{"T001 lto5 replaced", "T002 lto5 replaced", "T003 lto6 replaced", "T004 lto7 open"}
				if tt.byHand {
					after[0] = "T001 lto5 full"
				}
				s.want("after the move", s.states(), after...)
				atRisk("after the move", "T004", 0)
				if len(tt.damaged) < 2 {
					s.wantDifferences() // otherwise the catalog does not know what is on T003
				}
				found := get[struct{ Items []api.File }](s, "/api/v1/search?include_deleted=true&q="+url.QueryEscape(s.nas.path(only))).Items
				if len(found) != 1 {
					t.Fatalf("the search finds %+v", found)
				}
				s.restore(object{"files": []object{{"id": found[0].ID}}, "to": s.nas.path("back")})
				if !bytes.Equal(s.nas.read("back/"+only), content) {
					t.Error("the restored file is another one")
				}
			})
		})
	}
}

// wantUnread says whether a page names a tape with files that a job would not ask for, with the button that
// checks it.
func (s *scenario) wantUnread(want bool, path, says, check string) {
	s.t.Helper()
	page, err := s.process.request(http.MethodGet, path, nil)
	s.must(err)
	if got := strings.Contains(words(string(page)), says); got != want || want && !strings.Contains(string(page), `"`+check+`"`) {
		s.t.Errorf("%s says %q: %t, want %t with the button %s:\n%s", path, says, got, want, check, words(string(page)))
	}
}

// Somebody has kept an old tape, and the newer one is lost later. The old tape has the only copies then. They
// are at risk, the pages say what is left, and a rebuild and the next move take the files from it.
func TestOnlyAKeptTapeIsLeft(t *testing.T) {
	t.Parallel()
	const only = "games/Game 01 (Europe)/disc.iso"
	for _, moves := range []bool{false, true} {
		t.Run(map[bool]string{false: "rebuild", true: "move"}[moves], func(t *testing.T) {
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
				content := s.nas.read(only)
				s.must(os.Remove(s.nas.path(only)))
				s.scan()
				plug := func(serial string, generation tape.Generation) {
					t.Helper()
					s.must(s.drive.PullOut())
					next := s.connect(serial, generation)
					next.adopt()
					s.drive.breaks()
					s.pass(10 * time.Second)
					s.plugging.Lock()
					s.drive, s.drives = next, []*drive{next}
					s.plugging.Unlock()
				}
				move := func(made *fake.Tape) int64 {
					t.Helper()
					job := send[api.Job](s, http.MethodPost, "/api/v1/migration/collections/"+games+"/start", nil).ID
					s.feed(job, tapes, made)
					tapes = append(tapes, made)
					return job
				}
				s.must(tapes[0].MakeUnreadable(only, 100_000))
				plug("MID", 6)
				first := move(s.tape(fake.TapeOptions{Generation: 6, Capacity: 3 * tapeSize}))
				s.must(tapes[0].ClearFaults())
				send[[]api.Tape](s, http.MethodPost, jobPath(first)+"/replace", object{"missing_files": 1})
				send[api.Tape](s, http.MethodPost, "/api/v1/tapes/T001/retire", object{"disposition": "keep"})
				s.must(os.RemoveAll(s.nas.path("games/Game 01 (Europe)")))
				s.scan()
				s.must(s.drive.PullOut())
				s.pass(time.Minute)
				send[api.Tape](s, http.MethodPost, "/api/v1/tapes/T003/lost", object{"reason": library.Lost})
				// No job asks for what the last reading of T001 could not read, before a check has read it. The pages
				// before the job say so.
				unread := func(want bool) {
					t.Helper()
					for _, page := range []string{routes.Fragment("recovery-lost-T003"), routes.Fragment("recovery-rebuild-T003"), routes.TapesWith(routes.TapesView{Tape: "T003"})} {
						s.wantUnread(want, page, "1 file is left only on T001", routes.TapeCheck("T001"))
					}
					s.wantUnread(want, routes.TapesWith(routes.TapesView{Tape: "T001"}), "1 file is left only here", routes.TapeCheck("T001"))
				}
				unread(true)
				s.insert(tapes[0])
				s.wait(s.check(), "done")
				unread(false)

				left := get[api.Tape](s, "/api/v1/tapes/T001").UsedBytes
				e, o := get[api.Exposure](s, "/api/v1/exposure"), get[api.Overview](s, "/api/v1/overview")
				if e.Volumes != 1 || e.Bytes != left || e.OfVolumes != 1 || e.OfBytes != left || len(e.Places) != 1 || e.Places[0].Bytes != left {
					t.Errorf("%+v is at risk, want the %d bytes of T001", e, left)
				}
				if o.OneCopy.Volumes != 1 || o.OnePlace.Volumes != 1 || o.OnePlace.Bytes != left {
					t.Errorf("Overview says %+v and %+v", o.OneCopy, o.OnePlace)
				}
				s.wantPage(routes.Trips(), format.Bytes(left))
				s.wantPage(routes.Overview(), "left on an old tape")
				s.wantPage(routes.Collections(), "left on an old tape", "copy 1 lost")
				s.wantPage(routes.TapesWith(routes.TapesView{Tape: "T001"}), "Still counts without T003")
				s.wantPage(routes.TapeCopy("T001"), "Rebuild that one: the job takes files from this tape too.")
				s.refused("conflict", "/api/v1/tapes/T001/copy", nil)
				s.refused("conflict", "/api/v1/tapes/T001/rebuild", nil)

				if moves {
					plug("NEW", 7)
					second := move(s.tape(fake.TapeOptions{Generation: 7, Capacity: 6 * tapeSize}))
					send[[]api.Tape](s, http.MethodPost, jobPath(second)+"/replace", object{})
				} else {
					again := s.tape(fake.TapeOptions{Generation: 6, Capacity: 3 * tapeSize})
					s.feed(send[api.Job](s, http.MethodPost, "/api/v1/tapes/T003/rebuild", nil).ID, tapes, again)
					tapes = append(tapes, again)
				}
				if got, err := tapes[3].ReadFile(only); err != nil || !bytes.Equal(got, content) {
					t.Errorf("the file on the new tape has %d bytes, %v, want %d", len(got), err, len(content))
				}
				if got := s.lacks("T004"); len(got) > 0 {
					t.Errorf("the new tape lacks %q", got)
				}
				if moves { // nobody has the files of Vol. 2 but T003, which can be found
					s.want("after the move", s.states(), "T001 lto5 full", "T002 lto5 replaced", "T003 lto6 lost", "T004 lto7 open")
				} else {
					s.want("after the rebuild", s.states(), "T001 lto5 full", "T002 lto5 replaced", "T003 lto6 replaced", "T004 lto6 full")
				}
				want := get[api.Tape](s, "/api/v1/tapes/T004").UsedBytes
				if e := get[api.Exposure](s, "/api/v1/exposure"); e.Volumes != 1 || e.Bytes != want || e.OfBytes != want {
					t.Errorf("%+v is at risk afterwards, want the %d bytes of T004", e, want)
				}
			})
		})
	}
}
