package e2e

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/api"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/notify/notifytest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/ontape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary/summarytest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

// describe gives a collection an exporter.
func (s *scenario) describe(slug string, exporter object) {
	s.t.Helper()
	send[api.Collection](s, http.MethodPatch, "/api/v1/collections/"+slug, object{"version": s.collection(slug).Version, "exporter": exporter})
}

// described makes a collection of games of which s.exporter knows every one, and returns its
// tape.
func (s *scenario) described(games int) (slug string, tape *fake.Tape) {
	s.t.Helper()
	s.nas.games("games", games)
	s.exporter = summarytest.Start(s.t, gameEntries(games)...)
	slug = s.collect("PS5", collection.Archive, "games")
	s.describe(slug, object{"address": summarytest.Address})
	s.scan()
	return slug, s.blank()
}

func gameEntries(games int) (entries []string) {
	for g := range games {
		entries = append(entries, fmt.Sprintf(`{"path":"games/Game %02d (Europe)","title":"The game %d","description":"It is good."}`, g+1, g+1))
	}
	return entries
}

func (s *scenario) summary(slug string) api.Summary {
	s.t.Helper()
	return get[api.Summary](s, "/api/v1/collections/"+slug+"/summary")
}

// titles returns what the catalog says about the files of a collection.
func (s *scenario) titles(slug string) (titles []string) {
	s.t.Helper()
	entries, err := catalog.New(s.process.store).SummaryEntries(s.t.Context(), s.row(slug), "", 100)
	s.must(err)
	for _, e := range entries {
		titles = append(titles, e.Path+": "+e.Title)
	}
	return titles
}

// row is the key of a collection in the catalog.
func (s *scenario) row(slug string) (id int64) {
	s.t.Helper()
	s.must(s.process.store.ReadTx(s.t.Context(), func(q *gen.Queries) error {
		all, err := catalog.In(s.t.Context(), q).Collections()
		id = all[slices.IndexFunc(all, func(c catalog.Collection) bool { return c.Slug == slug })].ID
		return err
	}))
	return id
}

// asking returns the first step of a write job, which asks the exporter.
func (s *scenario) asking(id int64) api.JobStep {
	s.t.Helper()
	j := s.job(id)
	if j.Steps[0].Name != job.StepSummary {
		s.t.Fatalf("the job begins with %s", j.Steps[0].Name)
	}
	return j.Steps[0]
}

// version is such as " (Europe of g1)", or nothing for an entry that is no version.
func version(group, edition string) string {
	if group+edition == "" {
		return ""
	}
	return " (" + edition + " of " + group + ")"
}

// wantSummary checks the summary that a tape has: the titles of its entries, and which of them
// have a picture, as in "The game 1|small", or "The game 1 (Europe of g1)" for a version. It also
// has to fit the files on the tape.
func (s *scenario) wantSummary(t *fake.Tape, titles ...string) *ontape.Folder {
	s.t.Helper()
	ctx := s.t.Context()
	folder, err := ontape.Open(ctx, onTape{t})
	s.must(err)
	s.must(folder.Check(ctx))
	known, err := catalog.New(s.process.store).TapeSummary(ctx, s.tapeNamed(folder.Tape).Row)
	s.must(err)
	if folder.Summary == nil {
		if files, err := t.Files(); err != nil || len(titles) > 0 || known != nil || slices.ContainsFunc(files, func(f tape.File) bool { return strings.HasPrefix(f.Path, "_tapeshelf/summary") }) {
			s.t.Errorf("%s has no summary, want %q: %v", folder.Tape, titles, err)
		}
		return folder
	}
	packed, err := t.ReadFile("_tapeshelf/summary.jsonl.zst")
	s.must(err)
	in, err := zstd.NewReader(bytes.NewReader(packed))
	s.must(err)
	defer in.Close()
	lines := json.NewDecoder(in)
	var header summary.Header
	s.must(lines.Decode(&header))
	if header.Tape == nil || header.Tape.ID != folder.Tape || header.Collection == nil || header.Collection.ID != folder.Collection.ID {
		s.t.Errorf("the summary of %s is that of %+v", folder.Tape, header)
	}
	var got []string
	for lines.More() {
		var e summary.Entry
		s.must(lines.Decode(&e))
		title := e.Title + version(e.Group, e.Edition)
		if e.Picture != "" {
			file, id, _ := strings.Cut(e.Picture, "#")
			script, err := t.ReadFile("_tapeshelf/" + file)
			s.must(err)
			_, rest, ok := strings.Cut(string(script), fmt.Sprintf(`%q:"data:image/jpeg;base64,`, id))
			jpeg, _, _ := strings.Cut(rest, `"`)
			content, err := base64.StdEncoding.DecodeString(jpeg)
			if !ok || err != nil {
				s.t.Errorf("%s has no picture for %s: %v", folder.Tape, e.Picture, err)
			}
			title += "|" + string(content)
		}
		got = append(got, title)
		there := false
		s.must(folder.Manifest(ctx, func(l ontape.Line) error {
			there = there || l.Path == e.Path || strings.HasPrefix(l.Path, e.Path+"/")
			return nil
		}))
		if !there {
			s.t.Errorf("%s has an entry for %s, but nothing of it", folder.Tape, e.Path)
		}
	}
	if !slices.Equal(got, titles) || known == nil || known.Entries != int64(len(got)) {
		s.t.Errorf("%s has the entries %q, and the catalog knows %+v, want %q", folder.Tape, got, known, titles)
	}
	return folder
}

// ofTape returns the page of a tape in tapeshelf, and what the page in its frame shows: the
// titles, as wantSummary has them.
func (s *scenario) ofTape(slug, tape string) (page string, titles []string) {
	s.t.Helper()
	answer, err := s.process.request(http.MethodGet, routes.CollectionSummaryOfTape(slug, tape), nil)
	s.must(err)
	page = string(answer)
	_, src, _ := strings.Cut(page, `src="`+routes.CollectionSummary(slug)+"/view/")
	key, _, found := strings.Cut(src, "/index.html")
	if !found {
		return page, nil
	}
	load := func(name string) []byte {
		content, err := s.process.request(http.MethodGet, routes.CollectionSummary(slug)+"/view/"+key+"/"+name, nil)
		s.must(err)
		return content
	}
	return page, s.titlesIn(tape, load)
}

// titlesIn reads data.js, as it is on a tape or in the frame, and the pictures that it names.
func (s *scenario) titlesIn(tape string, load func(name string) []byte) (titles []string) {
	s.t.Helper()
	var data struct {
		Tape    *summary.Named
		Entries []summary.ViewEntry
	}
	script := strings.TrimSuffix(strings.TrimPrefix(string(load(summary.ViewData)), "tapeshelfSummary("), ")\n")
	s.must(json.Unmarshal([]byte(script), &data))
	if data.Tape == nil || data.Tape.ID != tape {
		s.t.Errorf("the data of %s is that of %+v", tape, data.Tape)
	}
	for _, e := range data.Entries {
		if !slices.ContainsFunc(e.Tapes, func(t summary.Named) bool { return t.ID == tape }) {
			s.t.Errorf("the page of %s has %s, which is on %+v", tape, e.Title, e.Tapes)
		}
		title := e.Title + version(e.Group, e.Edition)
		if e.Picture != nil {
			_, rest, _ := strings.Cut(string(load(e.Picture.File)), fmt.Sprintf(`%q:"data:image/jpeg;base64,`, e.Picture.ID))
			jpeg, _, _ := strings.Cut(rest, `"`)
			content, err := base64.StdEncoding.DecodeString(jpeg)
			s.must(err)
			title += "|" + string(content)
		}
		titles = append(titles, title)
	}
	return titles
}

// wantPages checks that the page of a tape in tapeshelf has the same entries as the page on the
// tape. It returns the one in tapeshelf.
func (s *scenario) wantPages(slug, tape string, t *fake.Tape) string {
	s.t.Helper()
	page, got := s.ofTape(slug, tape)
	want := s.titlesIn(tape, func(name string) []byte {
		content, err := t.ReadFile("_tapeshelf/summary/" + name)
		s.must(err)
		return content
	})
	if len(got) == 0 || !slices.Equal(got, want) {
		s.t.Errorf("the page of %s has %q, and the one on the tape %q", tape, got, want)
	}
	return page
}

func (s *scenario) tapeNamed(id string) library.Tape {
	s.t.Helper()
	known, err := s.library().Tapes(s.t.Context())
	s.must(err)
	i := slices.IndexFunc(known, func(t library.Tape) bool { return t.ID == id })
	if i < 0 {
		s.t.Fatalf("there is no tape %s", id)
	}
	return known[i]
}

// A scan, including the scheduled night scan, must not ask for a summary.
func TestScansAndANightDoNotAskExporters(t *testing.T) {
	play(t, setup{begins: time.Date(2026, 12, 18, 2, 59, 0, 0, time.Local), env: []string{"TAPESHELF_SCAN_AT=03:00"}}, func(t *testing.T, s *scenario) {
		games, _ := s.described(1)
		if requests := s.exporter.Requests(); len(requests) != 0 {
			t.Fatalf("the first scan asked the exporter: %+v", requests)
		}
		s.nas.games("games", 2)
		s.scan()
		if requests := s.exporter.Requests(); len(requests) != 0 {
			t.Fatalf("a scan with new files asked the exporter: %+v", requests)
		}
		// Run only the few seconds around the night work, not hours of idle polling.
		before := get[api.ScanStatus](s, "/api/v1/scan")
		s.must(s.process.stop())
		time.Sleep(time.Until(time.Date(2026, 12, 18, 2, 59, 59, 0, time.Local)))
		s.process = newProcess(s, s.process.dir)
		s.process.start()
		s.nas.games("games", 3)
		s.pass(3 * time.Second)
		after := get[api.ScanStatus](s, "/api/v1/scan")
		if after.FinishedAt == nil || before.FinishedAt == nil || !after.FinishedAt.After(*before.FinishedAt) || after.Changes.New == 0 || after.State != "idle" {
			t.Fatalf("the night scan did not finish: before %+v, after %+v", before, after)
		}
		if requests := s.exporter.Requests(); len(requests) != 0 {
			t.Errorf("the night asked the exporter: %+v", requests)
		}
		// A working exporter is wired in; an explicit update does ask it.
		send[api.Summary](s, http.MethodPost, "/api/v1/collections/"+games+"/summary/update", nil)
		s.pass(time.Second)
		if requests := s.exporter.Requests(); len(requests) != 1 || requests[0].Reason != "update" {
			t.Errorf("Update now asked %+v", requests)
		}
	})
}

// The Summary step has begun the job and owns its drive even before a tape is written.
func TestTheSummaryStepKeepsTheDrive(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		games, blank := s.described(1)
		s.nas.write("other/disc.iso", noise("other", 100_000))
		other := s.collect("Other", collection.Archive, "other")
		s.scan()
		s.exporter.Hangs(nil)
		s.insert(blank)
		first := s.archive(games)
		s.wait(first, job.StepSummary)
		s.pass(time.Second)
		second := s.archive(other)
		s.pass(3 * time.Second) // more than one scheduler poll, while the answer stays blocked
		one, two := s.job(first), s.job(second)
		if one.State != job.Running || one.Drive != s.drive.id || s.asking(first).State != "running" || len(s.exporter.Requests()) != 1 || s.exporter.Ended() != 0 {
			t.Fatalf("the first job is not holding the drive while asking:\n%s", describeJob(one))
		}
		if two.State != job.Queued || two.StartedAt != nil {
			t.Fatalf("the second job took the drive during Summary:\n%s", describeJob(two))
		}
		// Once the first job leaves, the very same queued job can take this drive.
		s.tell(first, "cancel")
		s.wait(first, "cancelled")
		s.wait(second, "done")
		s.wantArchived(other)
	})
}

func TestAJobAsksTheExporterFirst(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		games, blank := s.described(3)
		s.exporter.Answer(func(w http.ResponseWriter, _ *http.Request) {
			<-time.After(42 * time.Second)
			w.Write(summarytest.Bundle(t, append(gameEntries(2), `{"path":"games/Nobody has this"}`)))
		})
		s.insert(blank)
		before := blank.State()
		id := s.archive(games)
		s.pass(21*time.Second + time.Second/2)
		if got := s.asking(id).Detail; got != "Asking the exporter at http://films:8080, 0:21 of 10:00" {
			t.Errorf("meanwhile, the step says %q", got)
		}
		if now := blank.State(); now.Volume != before.Volume {
			t.Errorf("the tape is %+v already", now)
		}
		// Everything is in the catalog before the first byte is on tape.
		s.wait(id, "plan")
		if got, want := s.titles(games), []string{"games/Game 01 (Europe): The game 1", "games/Game 02 (Europe): The game 2"}; !slices.Equal(got, want) {
			t.Errorf("when the job makes its plan, the catalog has %q", got)
		}
		s.wait(id, "done")
		if step := s.asking(id); step.State != "done" || step.Warning || step.Detail != "2 films from the exporter films" {
			t.Errorf("the step is %+v", step)
		}
		if got := s.exporter.Requests(); len(got) != 1 || len(got[0].Items) != 3 || got[0].Items[0].Path != "games/Game 01 (Europe)" || got[0].Reason != "write" {
			t.Errorf("the exporter got %+v", got)
		}
		state := s.summary(games)
		if state.Running != nil || state.Failure != nil || state.Last.Entries != 2 || state.Last.WithoutPath != 1 || state.Last.ItemsWithout != 1 || state.Last.Reason != "write" {
			t.Errorf("the summary is %+v, %+v", state, state.Last)
		}
		s.wantArchived(games)
	})
}

// Whatever an exporter does, the job writes everything, the last good entries stay, and the
// user is told.
func TestAnExporterNeverStopsAWrite(t *testing.T) {
	t.Parallel()
	for _, bad := range []struct {
		name   string
		does   func(t *testing.T, e *summarytest.Exporter)
		warns  string
		within time.Duration
	}{
		{"nobody", func(_ *testing.T, e *summarytest.Exporter) { e.Gone() }, "nothing answers", time.Second},
		{"silence", func(_ *testing.T, e *summarytest.Exporter) { e.Hangs(nil) }, "No answer from the exporter films after 2 minutes.", 2*time.Minute + time.Second},
		{"half", func(t *testing.T, e *summarytest.Exporter) { e.Hangs(summarytest.Bundle(t, gameEntries(3))[:1024]) },
			"after 2 minutes", 2*time.Minute + time.Second},
		{"drops", func(t *testing.T, e *summarytest.Exporter) {
			bundle := summarytest.Bundle(t, gameEntries(3))
			e.Answer(func(w http.ResponseWriter, r *http.Request) {
				for i := 0; r.Context().Err() == nil; i = (i + 1) % len(bundle) {
					w.Write(bundle[i : i+1])
					w.(http.Flusher).Flush()
					select {
					case <-r.Context().Done():
					case <-time.After(time.Minute):
					}
				}
			})
		}, "after 2 minutes", 2*time.Minute + time.Second},
		{"error", func(_ *testing.T, e *summarytest.Exporter) {
			e.Answer(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(500)
				io.WriteString(w, `{"error":"the database is away"}`)
			})
		}, "the database is away", time.Second},
	} {
		t.Run(bad.name, func(t *testing.T) {
			with := setup{told: &notifytest.Recorder{}, env: []string{"TAPESHELF_BASE_URL=" + baseURL, "TAPESHELF_QUIET_FROM=00:00", "TAPESHELF_QUIET_TO=00:00"}}
			play(t, with, func(t *testing.T, s *scenario) {
				games, blank := s.described(2)
				s.describe(games, object{"time_limit_minutes": 2})
				send[api.Summary](s, http.MethodPost, "/api/v1/collections/"+games+"/summary/update", nil)
				s.pass(time.Second)
				good := s.titles(games)
				if len(good) != 2 {
					t.Fatalf("at first, the catalog has %q", good)
				}
				bad.does(t, s.exporter)
				s.insert(blank)
				id := s.archive(games)
				began := time.Now()
				s.wait(id, "plan")
				if took := time.Since(began); took > bad.within {
					t.Errorf("the job waited %s", took)
				}
				step := s.asking(id)
				if !step.Warning || step.State != "done" || !strings.Contains(step.Detail, bad.warns) ||
					!strings.HasSuffix(step.Detail, "The job goes on with the summary from Jan 1.") {
					t.Errorf("the step is %+v", step)
				}
				s.wait(id, "done")
				s.wantLog(id, "Warning: ")
				s.wantArchived(games)
				if got := s.titles(games); !slices.Equal(got, good) {
					t.Errorf("the catalog has %q, and had %q", got, good)
				}
				s.wantSummary(blank, "The game 1", "The game 2")
				if state := s.summary(games); state.Failure == nil || state.Failure.Reason != "write" || state.Last.Entries != 2 {
					t.Errorf("the summary is %+v", state)
				}
				s.pass(10 * time.Second)
				if m := s.wantTold("the job is done", "The exporter of PS5 has failed")[0]; !strings.Contains(m.Text, bad.warns) || !strings.Contains(m.Text, "the last good summary, from Jan 1") {
					t.Errorf("the message is %+v", m)
				}
			})
		})
	}
}

func small(_ context.Context, file *os.File) ([]byte, string, error) {
	content, err := io.ReadAll(file)
	return []byte("small " + strings.TrimPrefix(string(content), summarytest.PNG)), "", err
}

// Each tape gets the entries of what is on it, and an open one more of them later. A copy has
// the same as its original.
func TestTheSummariesOfTwoTapes(t *testing.T) {
	play(t, setup{maker: camera{}, picture: small}, func(t *testing.T, s *scenario) {
		games, _ := s.described(5)
		s.change(games, object{"keep_open_above_bytes": 0})
		says := func(games int, files ...summarytest.File) {
			var entries []string
			for g := 1; g <= games; g++ {
				entries = append(entries, fmt.Sprintf(`{"path":"games/Game %02d (Europe)","title":"%d","picture":"pictures/%d","group":"g%d","edition":"E%d"}`, g, g, g, g/2, g))
				files = append(files, summarytest.File{Name: fmt.Sprint("pictures/", g), Content: fmt.Sprint(summarytest.PNG, g)})
			}
			entries = append(entries, `{"path":"games","title":"all"}`) // each tape has a part of it
			s.exporter.Sends(summarytest.Bundle(t, entries, files...))
		}
		says(5)
		tapes := s.small(2)
		s.insert(tapes[0])
		id := s.archive(games)
		s.waitForBlank(id, 2)
		s.restart() // the step is done, also for the next process
		s.waitForBlank(id, 2)
		s.insert(tapes[1])
		s.wait(id, "done")
		if got := len(s.exporter.Requests()); got != 1 {
			t.Errorf("the exporter was asked %d times", got)
		}
		s.wantArchived(games)
		one, two := []string{"all", "1 (E1 of g0)|small 1", "2 (E2 of g1)|small 2", "3 (E3 of g1)|small 3"}, []string{"all", "4 (E4 of g2)|small 4", "5 (E5 of g2)|small 5"}
		first := s.wantSummary(tapes[0], one...)
		s.wantSummary(tapes[1], two...)
		s.wantPages(games, "T001", tapes[0])
		s.wantPages(games, "T002", tapes[1])

		// The open one gets one more game, and the page that the exporter brings now. Its first
		// picture is not written again.
		const picture = "_tapeshelf/summary/pictures-001.js"
		before, err := onTape{tapes[1]}.Stat(picture)
		s.must(err)
		s.nas.games("games", 6)
		says(6, summarytest.File{Name: "view/index.html", Content: "my own"}, summarytest.File{Name: "view/js/my.js", Content: "1"})
		s.scan()
		s.wait(s.archive(games), "done")
		s.wantArchived(games)
		second := s.wantSummary(tapes[1], append(two, "6 (E6 of g3)|small 6")...)
		if after, err := (onTape{tapes[1]}).Stat(picture); err != nil || after != before {
			t.Errorf("the first picture is at %+v, and was at %+v: %v", after, before, err)
		}
		if page, err := tapes[1].ReadFile("_tapeshelf/" + ontape.SummaryPage); err != nil || string(page) != "my own" || !second.Summary.OwnView {
			t.Errorf("the page is %q, %v", page, err)
		}
		if again := s.wantSummary(tapes[0], one...); again.Summary.OwnView || !again.WrittenAt.Equal(first.WrittenAt) {
			t.Errorf("the full tape has %+v now", again.Summary)
		}

		// tapeshelf has the pages of both, also without a drive, and makes no job for them.
		jobs := len(get[struct{ Items []api.Job }](s, "/api/v1/jobs").Items)
		s.must(errors.Join(s.drive.Eject(), s.drive.TakeOut()))
		s.plugging.Lock() // the server looks for drives meanwhile
		s.drives = nil
		s.plugging.Unlock()
		s.restart()
		send[api.Tape](s, http.MethodPost, "/api/v1/tapes/T001/lost", object{"reason": library.Lost})
		if page := s.wantPages(games, "T001", tapes[0]); !strings.Contains(page, "is lost") {
			t.Errorf("the page of the lost tape is %s", page)
		}
		if page := s.wantPages(games, "T002", tapes[1]); !strings.Contains(page, "is at Home") || strings.Contains(page, "The tape itself") {
			t.Errorf("the page of the open tape is %s", page)
		}
		for _, address := range []string{routes.Tape("T002"), routes.TapeFiles("T002"), routes.TapeFiles("T001")} {
			if page, err := s.process.request(http.MethodGet, address, nil); err != nil || !strings.Contains(string(page), "/summary?tape=") {
				t.Errorf("%s has no link to the summary: %v", address, err)
			}
		}
		if _, err := s.process.request(http.MethodGet, routes.CollectionSummaryOfTape(games, "T003"), nil); err == nil || !strings.Contains(err.Error(), "404") {
			t.Errorf("for a tape that does not exist the answer is %v", err)
		}
		if now := len(get[struct{ Items []api.Job }](s, "/api/v1/jobs").Items); now != jobs {
			t.Errorf("there are %d jobs, and there were %d", now, jobs)
		}
	})
}

// A user who does not want to wait does not have to, and neither does the end of tapeshelf.
func TestAJobStopsAsking(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		games, blank := s.described(2)
		s.exporter.Hangs(nil)
		s.insert(blank)
		id := s.archive(games)
		isAsking := func(n int) {
			t.Helper()
			s.pass(5 * time.Second)
			if got := len(s.exporter.Requests()); got != n || s.exporter.Ended() != n-1 {
				t.Fatalf("the exporter was asked %d times, and %d are over, want %d and one less", got, s.exporter.Ended(), n)
			}
		}
		isAsking(1)
		began := time.Now()
		s.restart()
		if took := time.Since(began); took > 5*time.Second {
			t.Errorf("tapeshelf needed %s to stop", took)
		}
		isAsking(2)

		s.tell(id, "pause")
		s.pass(5 * time.Second)
		if j := s.job(id); j.State != job.Paused || s.exporter.Ended() != 2 {
			t.Errorf("after the pause, the job is %s, and %d requests are over", j.State, s.exporter.Ended())
		}
		s.tell(id, "resume")
		isAsking(3)

		s.tell(id, "cancel")
		s.pass(5 * time.Second)
		if j := s.job(id); j.State != job.Cancelled || s.exporter.Ended() != 3 {
			t.Errorf("after the end, the job is %s, and %d requests are over", j.State, s.exporter.Ended())
		}
		// The end of a question by the user is no failure of the exporter.
		if state := s.summary(games); state.Failure != nil || state.Running != nil {
			t.Errorf("the summary is %+v", state)
		}
		s.exporter.Says(gameEntries(2)...)
		s.wait(s.archive(games), "done")
		s.wantArchived(games)
	})
}

// The exporter can come and go while a job is in the queue, and afterwards.
func TestTheStepFollowsTheSettings(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		films, blank := s.described(2)
		s.nas.games("other", 1)
		other := s.collect("Other", collection.Archive, "other")
		s.scan()
		begins := func(id int64) string { return s.job(id).Steps[0].Name }
		s.insert(blank)
		s.exporter.Hangs(nil)
		first := s.archive(films)
		s.wait(first, job.StepSummary)
		second := s.archive(other)
		for _, change := range []struct {
			exporter object
			want     string
		}{{nil, "plan"}, {object{"address": summarytest.Address}, job.StepSummary}, {nil, "plan"}} {
			s.describe(other, change.exporter)
			if got := begins(second); got != change.want {
				t.Errorf("with the exporter %v, the job begins with %s", change.exporter, got)
			}
		}
		s.tell(second, "cancel")

		// The question is about an exporter that is gone. The job does not wait for it in vain.
		s.describe(films, nil)
		s.exporter.Says(gameEntries(2)...)
		s.wait(first, "done")
		if got := s.titles(films); len(got) > 0 {
			t.Errorf("nobody has an exporter, and the catalog has %q", got)
		}
		s.wantSummary(blank)

		s.describe(films, object{"address": summarytest.Address})
		send[api.Summary](s, http.MethodPost, "/api/v1/collections/"+films+"/summary/update", nil)
		s.pass(time.Second)
		// The files are on tape, so the entries stay when the exporter goes.
		s.describe(films, nil)
		if got := s.titles(films); len(got) != 2 {
			t.Errorf("without an exporter, the catalog has %q", got)
		}
		asked := len(s.exporter.Requests())
		s.nas.games("games", 3)
		s.scan()
		s.must(errors.Join(s.drive.Eject(), s.drive.TakeOut()))
		next := s.blank()
		s.insert(next)
		last := s.archive(films)
		s.wait(last, "done")
		if begins(last) != "plan" || len(s.exporter.Requests()) != asked {
			t.Errorf("without an exporter, the job begins with %s", begins(last))
		}
		s.wantSummary(blank)
		s.wantSummary(next)
		s.wantArchived(films)
	})
}

// The sample exporter is the one that users copy, and the one for RomM is the first that asks
// another server. A server with invented games plays RomM. All three are copies of those in
// tapeshelf-org/exporters, which runs this test with its own.
func TestWithTheExportersOfTheRepository(t *testing.T) {
	t.Parallel()
	sample := summarytest.Python(t, summarytest.Exporters(t, "sample", "exporter.py"))
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte("rmm_madeup\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	romm := summarytest.Python(t, summarytest.Exporters(t, "romm", "exporter.py"), "ROMM_TOKEN_FILE="+token, "ROMM_LIBRARY_PREFIX=games/retro",
		"ROMM_URL="+summarytest.Python(t, summarytest.Exporters(t, "romm", "madeup.py")).Address)
	playNow(t, setup{}, func(t *testing.T, s *scenario) {
		for _, name := range []string{"Metropolis (1927)/film.mkv", "Nosferatu (1922).mkv", "Nosferatu (1922) 1995.mkv", "Podróż na Księżyc (1902).mkv", "The General (1926).mkv", "Other.mkv"} {
			s.nas.write("films/"+name, noise(name, 200_000))
		}
		films := s.collect("Films", collection.Archive, "films")
		s.describe(films, object{"address": sample.Address})
		s.scan()
		test := send[api.ExporterTest](s, http.MethodPost, "/api/v1/collections/"+films+"/summary/test", nil)
		if !test.OK || test.Exporter != "sample" {
			t.Errorf("the test says %+v", test)
		}
		s.insert(s.blank())
		id := s.archive(films)
		s.wait(id, "done")
		if step := s.asking(id); step.Warning || step.Detail != "5 versions of films from the exporter sample" {
			t.Errorf("the step is %+v", step)
		}
		last := s.summary(films).Last
		if last.Entries != 5 || last.Things != 4 || last.WithoutPath != 1 || last.ItemsWithout != 1 || last.Pictures != 4 || len(last.Problems) > 0 {
			t.Errorf("the summary is %+v", last)
		}
		if got := s.titles(films); !slices.Contains(got, "films/Podróż na Księżyc (1902).mkv: Podróż na Księżyc") {
			t.Errorf("the catalog has %q", got)
		}
		s.wantArchived(films)
		s.must(errors.Join(s.drive.Eject(), s.drive.TakeOut()))

		for _, name := range []string{"gba/Lantern Road (Europe).gba", "psx/Tin Orchestra/disc 1.bin", "psx/Tin Orchestra/disc 2.bin", "psx/Other.bin"} {
			s.nas.write("games/retro/roms/"+name, noise(name, 200_000))
		}
		games := s.collect("Retro Games", collection.Archive, "games/retro")
		s.describe(games, object{"address": romm.Address})
		s.scan()
		blank := s.blank()
		s.insert(blank)
		id = s.archive(games)
		s.wait(id, "done")
		if step := s.asking(id); step.Warning || step.Detail != "2 games from the exporter romm" {
			t.Errorf("the step is %+v", step)
		}
		if last := s.summary(games).Last; last.Entries != 2 || last.Pictures != 2 || last.WithoutPath != 6 || len(last.Problems) > 0 {
			t.Errorf("the summary is %+v", last)
		}
		s.wantArchived(games)
		s.wantSummary(blank, "Lantern Road (Europe, English, French of 1 title lantern road)", "Tin Orchestra ( of 2 title tin orchestra)")
	})
}

// Each tape gets the summaries with the copy of the catalog. The plan keeps room for them.
func TestLongSummariesFitOnAFullTape(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		games, first := s.described(8)
		var entries []string
		for g := range 8 {
			for i := range 19 {
				name := fmt.Sprintf("games/Game %02d (Europe)/media/screenshot-%02d.png", g+1, i+1)
				// Nothing can make this much shorter. All of it is a twentieth of a tape, which has it
				// four times: in the catalog, in the index for the search, in the list and for the page.
				entries = append(entries, fmt.Sprintf(`{"path":%q,"description":%q}`, name, base64.StdEncoding.EncodeToString(noise(name, 2_000))))
			}
		}
		s.exporter.Says(entries...)
		s.insert(first)
		id := s.archive(games)
		s.waitForBlank(id, 2)
		s.insert(s.blank())
		s.wait(id, "done")
		if got := len(s.written(first)); got != 10 {
			t.Errorf("the first tape has %d files of five games", got)
		}
		if got := len(s.titles(games)); got != 100 { // it asks for no more
			t.Errorf("the catalog has %d entries", got)
		}
		s.wantArchived(games)
	})
}

// A job does not wait for the pictures of the entries, however long they take.
func TestAJobDoesNotWaitForPictures(t *testing.T) {
	slow := func(ctx context.Context, _ *os.File) ([]byte, string, error) {
		select {
		case <-ctx.Done():
		case <-time.After(time.Hour):
		}
		return []byte("small"), "", ctx.Err()
	}
	play(t, setup{maker: camera{}, picture: slow}, func(t *testing.T, s *scenario) {
		games, blank := s.described(2)
		s.change(games, object{"keep_open_above_bytes": 0})
		s.exporter.Sends(summarytest.Bundle(t, []string{`{"path":"games/Game 01 (Europe)","picture":"pictures/1"}`}, summarytest.File{Name: "pictures/1", Content: summarytest.PNG}))
		s.insert(blank)
		s.wait(s.archive(games), "done")
		s.wantArchived(games)
		if p := s.summary(games).Last.PictureFiles; p == nil || p.Waiting != 1 || p.Ready != 0 {
			t.Errorf("after the job, the pictures are %+v", p)
		}
		s.wantSummary(blank, "Game 01 (Europe)")
		s.pass(time.Hour)
		if p := s.summary(games).Last.PictureFiles; p.Waiting != 0 || p.Ready != 1 {
			t.Errorf("in the end, the pictures are %+v", p)
		}
		s.nas.games("games", 3) // the next job that writes to the tape has it
		s.scan()
		s.wait(s.archive(games), "done")
		s.wantSummary(blank, "Game 01 (Europe)|small")
	})
}
