package e2e

import (
	"bytes"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/api"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// feed brings a job every tape that it asks for, until it is done. The old tapes have the numbers from
// T001 on, and the blank ones become the next tapes, in their order.
func (s *scenario) feed(id int64, old []*fake.Tape, blanks ...*fake.Tape) api.Job {
	s.t.Helper()
	put := func(serial, number string) {
		var tp *fake.Tape
		for i, one := range old {
			if number == s.numbered(i) {
				tp = one
			}
		}
		for _, one := range blanks {
			// A barcode such as T00004L7 has the number T004.
			got := one.State()
			if barcode := got.Volume.Barcode; tp == nil && (number == "" && got.Content == tape.ContentBlank ||
				number != "" && len(barcode) > 3 && strings.TrimLeft(barcode[1:len(barcode)-2], "0") == strings.TrimLeft(number[1:], "0")) {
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
				s.wantPage("/migration/collections/"+games, "PS5 → LTO-7: checked, ready to replace", "Copied", "from 3 tapes", "T001 → T002 → T003 read in order",
					"1 file is missing on T004", "T002 PS5 Vol. 2 · LTO-5", "→ T004", "is not needed after that", "Replace in library")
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

				s.replaced(games, j.ID, old, made, next, two, onlyOnTape)
			})
		})
	}
}

// Two volumes move to two new tapes in one job, because the volume between them is lost, and both new
// tapes take the place of their old ones with one press. Each old tape says which new one has its files.
func TestMoveToTwoNewTapes(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		s.nas.games("games", 1)
		games := s.collectSmall("PS5", collection.Archive, "games")
		s.change(games, object{"keep_open_above_bytes": tapeSize - 1_000_000}) // full after one job
		var old []*fake.Tape
		for i := range 3 {
			s.nas.games("games", i+2)
			s.scan()
			tp := s.blank()
			s.drive.insert2(tp)
			s.wait(s.archive(games), "done")
			old = append(old, tp)
		}
		send[api.Tape](s, http.MethodPost, "/api/v1/tapes/T002/lost", object{"reason": library.Lost})
		s.must(s.drive.PullOut())
		s.connect("NEW", 7).adopt()

		j := send[api.Job](s, http.MethodPost, "/api/v1/migration/collections/"+games+"/start", nil)
		s.feed(j.ID, old, s.tape(fake.TapeOptions{Generation: 7}), s.tape(fake.TapeOptions{Generation: 7}))
		s.want("before", s.states(), "T001 lto5 full", "T002 lto5 lost", "T003 lto5 full", "T004 lto7 standby", "T005 lto7 standby")
		s.wantPage("/migration/collections/"+games, "T001 PS5 Vol. 1 · LTO-5", "→ T004", "T003 PS5 Vol. 3 · LTO-5", "→ T005")

		send[[]api.Tape](s, http.MethodPost, jobPath(j.ID)+"/replace", object{})
		s.want("afterwards", s.states(), "T001 lto5 replaced", "T002 lto5 lost", "T003 lto5 replaced", "T004 lto7 full", "T005 lto7 open")
		kept := send[api.Tape](s, http.MethodPost, "/api/v1/tapes/T003/retire", object{"disposition": "keep"})
		if kept.CopyNumber != 2 || kept.OlderCopyOf != "T005" {
			t.Errorf("the kept tape is %+v", kept)
		}
		s.wantPage("/tapes/T001", "T004 has taken the place of this tape.")
		s.wantPage("/tapes/T003", "T005 has taken the place of this tape. It still counts, as copy 2 of T005.")
		s.wantPage("/labels?select=tapes&tapes=T001&tapes=T003&tapes=T005", "PDF for 1 pair", "PDF for 2 old tape stickers", "Stickers for old tapes")
	})
}

// replaced is what comes after the move: the new tape takes the place of the old ones. onlyOnTape is a file
// that the NAS does not have.
func (s *scenario) replaced(games string, moved int64, old []*fake.Tape, made *fake.Tape, next *drive, two bool, onlyOnTape string) {
	s.t.Helper()
	replace := jobPath(moved) + "/replace"
	s.refused("conflict", replace, nil) // a file is missing
	s.refused("conflict", replace, object{"missing_files": 2})
	s.want("after a refusal", s.states(), "T001 lto5 full", "T002 lto5 check_due", "T003 lto5 check_due", "T004 lto7 standby")
	send[[]api.Tape](s, http.MethodPost, replace, object{"missing_files": 1})
	s.want("afterwards", s.states(), "T001 lto5 replaced", "T002 lto5 replaced", "T003 lto5 replaced", "T004 lto7 open")
	s.wantPage("/migration/collections/"+games, "PS5 → LTO-7: moved", "Replaced in the library", "is not needed any more", "PS5 Vol. 1 · insert it in the")
	for _, f := range strings.Split(s.foldersOn(games, "games"), "\n") {
		if strings.Contains(f, "T001") || strings.Contains(f, "T002") || strings.Contains(f, "T003") {
			s.t.Errorf("a folder is still on an old tape: %s", f)
		}
	}
	if f := s.foldersOn(games, "games"); !strings.Contains(f, "Game 02 (World) T004") {
		s.t.Errorf("the folders are\n%s", f)
	}
	s.restart()

	// The notes come when the tapes are in a drive again. The new drive reads the old tapes and cannot
	// write to them. The second one is protected, and the third one has a file that nobody could read.
	s.must(old[1].SetWriteProtected(true))
	reader := next
	if two {
		reader = s.drives[0]
		// A drive that only reads by its role writes no note, so the page does not promise it.
		reader.setRole("read_only")
		s.must(reader.PullOut())
		reader.insert(old[0])
		s.pass(time.Hour)
		s.wantPage("/migration/collections/"+games, "PS5 Vol. 1 · in a drive that only reads: eject it and insert it in the other one")
		if m := get[api.Tape](s, "/api/v1/tapes/T001").Mark; m == nil || m.State != library.MarkWaiting {
			s.t.Errorf("in a drive that only reads, the note on T001 is %+v", m)
		}
		reader.setRole("all")
	}
	for i, tp := range old {
		s.must(reader.PullOut())
		reader.insert(tp)
		s.pass(time.Hour)
		want, text := "partly [file]", fmt.Sprintf("PS5 Vol. %d · replaced by T004", i+1)
		if two && i == 0 {
			want = "done []"
		}
		m := get[api.Tape](s, "/api/v1/tapes/"+s.numbered(i)).Mark
		if m == nil || fmt.Sprint(m.State, " ", m.Missing) != want || m.Text != text {
			s.t.Errorf("the note on %s is %+v, want %s", s.numbered(i), m, want)
		}
		if status, err := reader.Drive.Status(s.t.Context()); err != nil || status.Tape == nil || status.Tape.Label != text {
			s.t.Errorf("the chip of %s says %+v, want %q", s.numbered(i), status.Tape, text)
		}
		if text, err := tp.ReadFile("_tapeshelf/REPLACED.txt"); (err == nil) != (want == "done []") {
			s.t.Errorf("the file on %s is %q, %v", s.numbered(i), text, err)
		}
	}
	s.wantPage("/migration/collections/"+games, "PS5 Vol. 2 · Jan 3, ", "marked")
	kept := send[api.Tape](s, http.MethodPost, "/api/v1/tapes/T001/retire", object{"disposition": "keep"})
	if kept.CopyNumber != 2 || kept.OlderCopyOf != "T004" {
		s.t.Errorf("the kept tape is %+v", kept)
	}

	// What waited goes on the new tape with the next ordinary job, and not by itself before that.
	if all := get[[]api.NotQueued](s, "/api/v1/jobs/not-queued"); !slices.ContainsFunc(all, func(n api.NotQueued) bool {
		return n.Kind == collection.WriteJob && n.Reason != collection.NotMoved && n.CanForce
	}) {
		s.t.Errorf("what is not queued is %+v", all)
	}
	s.must(next.PullOut())
	next.insert(made)
	id := s.archive(games)
	if j := s.job(id); !strings.HasSuffix(j.Title, "→ Vol. 1–3") {
		s.t.Errorf("the job is %q", j.Title)
	}
	s.addsToOnlyCopy(id, "T004") // the old tape that has the file too was kept, and its check is due
	s.wait(id, "done")

	// The file that only the first old tape had comes from the new one.
	found := get[struct{ Items []api.File }](s, "/api/v1/search?include_deleted=true&q="+url.QueryEscape(s.nas.path(onlyOnTape))).Items
	if len(found) != 1 {
		s.t.Fatalf("the search finds %+v", found)
	}
	gone := found[0].ID
	plan := send[api.RestorePlan](s, http.MethodPost, "/api/v1/jobs?dry_run=true", object{"kind": "restore", "files": []object{{"id": gone}}, "to": s.nas.path("back")})
	if len(plan.Tapes) != 1 || plan.Tapes[0].ID != "T004" {
		s.t.Errorf("the restore reads %+v", plan.Tapes)
	}
	s.restore(object{"files": []object{{"id": gone}}, "to": s.nas.path("back")})
	if len(s.nas.read("back/"+onlyOnTape)) == 0 {
		s.t.Error("nothing was restored")
	}
	if todo := s.toCheck(); slices.Contains(todo, "T002") || slices.Contains(todo, "T003") {
		s.t.Errorf("the checks that are due are %q", todo)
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

// foldersOn says for each folder in one of a collection on which tapes it is, without replaced ones.
func (s *scenario) foldersOn(slug, in string) string {
	s.t.Helper()
	var all []string
	for _, f := range get[struct{ Items []api.FolderEntry }](s, "/api/v1/collections/"+slug+"/files?path="+s.nas.path(in)).Items {
		one := f.Folder.Name
		for _, on := range f.Folder.OnTapes {
			if on.Condition != library.Replaced {
				one += fmt.Sprint(" ", on.Tape)
			}
		}
		all = append(all, one)
	}
	return strings.Join(all, "\n")
}
