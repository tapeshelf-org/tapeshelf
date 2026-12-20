package e2e

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/api"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary/summarytest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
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

// Whatever an exporter does, the job writes everything, and the last good entries stay.
func TestAnExporterNeverStopsAWrite(t *testing.T) {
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
			play(t, setup{}, func(t *testing.T, s *scenario) {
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
				if state := s.summary(games); state.Failure == nil || state.Failure.Reason != "write" || state.Last.Entries != 2 {
					t.Errorf("the summary is %+v", state)
				}
			})
		})
	}
}

func TestAJobWithTwoTapesAsksOnce(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		games, _ := s.described(6)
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
		s.insert(s.blank())
		last := s.archive(films)
		s.wait(last, "done")
		if begins(last) != "plan" || len(s.exporter.Requests()) != asked {
			t.Errorf("without an exporter, the job begins with %s", begins(last))
		}
		s.wantArchived(films)
	})
}

// The sample exporter is the one that users copy.
func TestWithTheSampleExporter(t *testing.T) {
	t.Parallel()
	sample := summarytest.Python(t, "../../exporters/sample/exporter.py")
	playNow(t, setup{}, func(t *testing.T, s *scenario) {
		for _, name := range []string{"Metropolis (1927)/film.mkv", "Nosferatu (1922).mkv", "Podróż na Księżyc (1902).mkv", "The General (1926).mkv", "Other.mkv"} {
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
		if step := s.asking(id); step.Warning || step.Detail != "4 films from the exporter sample" {
			t.Errorf("the step is %+v", step)
		}
		last := s.summary(films).Last
		if last.Entries != 4 || last.WithoutPath != 1 || last.ItemsWithout != 1 || last.Pictures != 3 || len(last.Problems) > 0 {
			t.Errorf("the summary is %+v", last)
		}
		if got := s.titles(films); !slices.Contains(got, "films/Podróż na Księżyc (1902).mkv: Podróż na Księżyc") {
			t.Errorf("the catalog has %q", got)
		}
		s.wantArchived(films)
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
				// Nothing can make this much shorter. All of it is an eighth of a tape.
				entries = append(entries, fmt.Sprintf(`{"path":%q,"description":%q}`, name, base64.StdEncoding.EncodeToString(noise(name, 5_900))))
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
		s.exporter.Sends(summarytest.Bundle(t, []string{`{"path":"games/Game 01 (Europe)","picture":"pictures/1"}`}, summarytest.File{Name: "pictures/1", Content: summarytest.PNG}))
		s.insert(blank)
		s.wait(s.archive(games), "done")
		s.wantArchived(games)
		if p := s.summary(games).Last.PictureFiles; p == nil || p.Waiting != 1 || p.Ready != 0 {
			t.Errorf("after the job, the pictures are %+v", p)
		}
		s.pass(time.Hour)
		if p := s.summary(games).Last.PictureFiles; p.Waiting != 0 || p.Ready != 1 {
			t.Errorf("in the end, the pictures are %+v", p)
		}
	})
}
