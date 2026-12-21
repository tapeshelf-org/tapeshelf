package e2e

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/api"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/notify"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/notify/notifytest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/format"
)

const baseURL = "https://tapes.example.org"

// wantTold compares the messages since the last time, and opens the page of each link.
func (s *scenario) wantTold(when string, titles ...string) []notifytest.Message {
	s.t.Helper()
	all := s.told.Take()
	var got []string
	for _, m := range all {
		got = append(got, m.Title)
		path, ok := strings.CutPrefix(m.Link, baseURL)
		if !ok {
			s.t.Errorf("%s: the link of %q is %q", when, m.Title, m.Link)
		} else if _, err := s.process.request(http.MethodGet, path, nil); err != nil {
			s.t.Errorf("%s: the link of %q: %v", when, m.Title, err)
		}
	}
	if !slices.Equal(got, titles) {
		s.t.Fatalf("%s: the messages are %q, want %q", when, got, titles)
	}
	return all
}

// The user is told which tape to insert, that the job is done, and on Monday what has happened.
func TestNotifications(t *testing.T) {
	with := setup{told: &notifytest.Recorder{}, generation: 8, env: []string{
		"TAPESHELF_BASE_URL=" + baseURL, "TAPESHELF_CHECK_EVERY_MONTHS=1", "TAPESHELF_QUIET_FROM=00:00", "TAPESHELF_QUIET_TO=00:00",
	}}
	play(t, with, func(t *testing.T, s *scenario) {
		current := get[struct{ Version int64 }](s, "/api/v1/settings")
		send[struct{}](s, http.MethodPatch, "/api/v1/settings", object{"version": current.Version, "notify": object{
			"rules": []config.NotifyRule{{Event: config.EventJobFinished, Phone: true, MinJobSeconds: 3600}},
		}})
		s.nas.games("games", 1)
		games := s.collect("Games", collection.Archive, "games")
		s.scan()
		s.wantTold("before the job")
		job := s.archive(games)
		s.waitUntil(job, "the request for a tape", func(j api.Job) bool { return j.Wait != nil && j.Wait.Reason == "blank_tape" })
		s.pass(5 * time.Second)
		m := s.wantTold("the job waits", "Insert a blank LTO-8 tape")[0]
		if !strings.HasPrefix(m.Text, "It becomes T001.\nJob #1, “Games: ") || m.Priority != notify.Normal {
			t.Errorf("%+v", m)
		}
		page, err := s.process.request(http.MethodGet, strings.TrimPrefix(m.Link, baseURL), nil)
		if s.must(err); !strings.Contains(string(page), "The notification you got") || !strings.Contains(string(page), "It becomes T001.") {
			t.Error("the page about the tape does not show the message")
		}
		s.restart()
		s.pass(10 * time.Second)
		s.wantTold("after a restart")

		// The actual write takes seconds, but the job waits for its tape past the
		// one-hour notification threshold. That wait belongs to its run time.
		s.pass(time.Until(s.job(job).StartedAt.Add(65 * time.Minute)))
		s.wantTold("still waiting for the same tape")
		written := s.blank()
		insertedAt := time.Now()
		s.insert(written)
		s.wait(job, "done")
		s.pass(5 * time.Second)
		finished := s.job(job)
		elapsed := finished.FinishedAt.Sub(*finished.StartedAt)
		if active := finished.FinishedAt.Sub(insertedAt); active >= time.Hour {
			t.Fatalf("the write itself took %s, so the wait did not decide the threshold", active)
		}
		if elapsed < 65*time.Minute {
			t.Fatalf("the job ran only %s, including its wait", elapsed)
		}
		if m := s.wantTold("the job is done", "Finished: Games: 1 new item → Vol. 1")[0]; !strings.HasPrefix(m.Text, "Job #1 took "+format.Duration(elapsed)+".\n") || !strings.HasSuffix(m.Text, ", on T001.\nEverything that was written was read back and compared.") {
			t.Errorf("%+v", m)
		}

		// What is new from now on waits for a choice.
		send[struct{}](s, http.MethodPatch, "/api/v1/collections/"+games, object{"version": s.collection(games).Version, "archive": object{"new_items": "later"}})
		s.nas.write("games/New game/data.bin", noise("new", 50_000))
		s.scan()
		send[struct{}](s, http.MethodPut, "/api/v1/inventory/blank-tapes", object{"count": 3})

		// It begins on a Saturday. While it is switched off, time costs nothing.
		offFor := func(d time.Duration) {
			s.must(s.process.stop())
			time.Sleep(d)
			s.process = newProcess(s, s.process.dir)
			s.process.start()
			s.pass(10 * time.Second)
		}
		wantSummary := func(when string, want ...string) {
			t.Helper()
			m := s.wantTold(when, "Your tape archive this week")[0]
			if got := strings.Split(m.Text, "\n"); !slices.Equal(got, want) || m.Priority != notify.Low || !slices.Equal(m.To, []notify.Channel{notify.Email, notify.Extra}) {
				t.Errorf("%+v\nwant %q", m, want)
			}
		}
		rest := []string{"Nothing waits to be written.", "Games waits for your choice: 1 item, 50 KB.", "3 blank tapes left.", "No problem is open."}
		offFor(3 * 24 * time.Hour)
		wantSummary("after the first Monday", append([]string{"Written since Dec 27, 1999: 1.2 MB on T001."}, rest...)...)
		offFor(14 * 24 * time.Hour)
		wantSummary("two Mondays later", append([]string{"Written since Jan 10: nothing."}, rest...)...)
		s.restart()
		s.pass(10 * time.Second)
		s.wantTold("the same week")

		// A second collection needs a new tape. Nobody has any blank ones left.
		s.nas.games("next", 1)
		next := s.collect("Next", collection.Archive, "next")
		s.scan()
		nextJob := s.archive(next)
		s.waitUntil(nextJob, "the next tape request", func(j api.Job) bool { return j.Wait != nil && j.Wait.Reason == "blank_tape" })
		s.tell(nextJob, "skip")
		s.pass(5 * time.Second)
		s.told.Take() // asking for its tape happened before this summary
		send[struct{}](s, http.MethodPut, "/api/v1/inventory/blank-tapes", object{"count": 0})
		current = get[struct{ Version int64 }](s, "/api/v1/settings")
		send[struct{}](s, http.MethodPatch, "/api/v1/settings", object{"version": current.Version, "notify": object{
			"rules": []config.NotifyRule{{Event: config.EventJobFinished, Phone: true, MinJobSeconds: 3600}, {Event: config.EventCheckOrCopyDue}},
		}})
		wantDue := func(when string, due bool) {
			t.Helper()
			m := s.wantTold(when, "Your tape archive this week")[0]
			lines := strings.Split(m.Text, "\n")
			if slices.Contains(lines, "Due for a check: T001.") != due {
				t.Errorf("due tape in the summary: %q, want due=%v", m.Text, due)
			}
			if !slices.Contains(lines, "0 blank tapes left, 1 needed. Buy 2 more.") {
				t.Errorf("the summary does not say how many tapes to buy: %q", m.Text)
			}
		}
		offFor(20 * 24 * time.Hour)
		wantDue("a tape is due for a check", true)
		offFor(7 * 24 * time.Hour)
		wantDue("still due the next week", true)
		s.insert(written)
		s.wait(s.check(), "done")
		s.pass(5 * time.Second)
		s.wantTold("the short check is done")
		offFor(7 * 24 * time.Hour)
		wantDue("after its check", false)
	})
}
