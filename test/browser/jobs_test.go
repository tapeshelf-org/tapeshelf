package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
	"github.com/tapeshelf-org/tapeshelf/internal/web/demo"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

const (
	runningCard = "#jobs-running-card"
	jobsQueue   = "#jobs-queue"
	jobsDone    = "#jobs-done"
)

// jobsSite is tapeshelf with one drive, and jobs that do what the test says.
type jobsSite struct {
	t    *testing.T
	url  string
	jobs *job.Engine
	// do runs a function in the step of the job that runs.
	do chan func(run *job.Run)
	// end ends that job.
	end chan struct{}
}

func openJobsSite(t *testing.T) *jobsSite {
	t.Helper()
	shelf, err := fake.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	drive, err := shelf.AddDrive(fake.DriveOptions{Serial: "HU1", Generation: 5, Speed: fake.Instant})
	if err != nil {
		t.Fatal(err)
	}
	source := &jobtest.Drives{}
	source.Set(drive)
	pages, jobs := newRoutes(t, source)
	s := &jobsSite{t: t, jobs: jobs, do: make(chan func(*job.Run)), end: make(chan struct{})}
	jobs.Register("test", &jobtest.Kind{OnDescribe: func(params json.RawMessage) (job.Description, error) {
		var title string
		err := json.Unmarshal(params, &title)
		return job.Description{Title: title, Access: job.ReadTape, Steps: []string{job.StepWrite, job.StepVerify}}, err
	}, OnStep: s.step})
	if err := jobs.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(jobs.Stop)
	s.url = serve(t, behindGate(t, pages))
	return s
}

// step is the work of every job. Only the first of the two steps takes time.
func (s *jobsSite) step(ctx context.Context, run *job.Run) (job.Outcome, error) {
	if run.Step() != job.StepWrite {
		return job.End(), nil
	}
	look := time.NewTicker(10 * time.Millisecond)
	defer look.Stop()
	for {
		select {
		case f := <-s.do:
			f(run)
		case <-s.end:
			return job.End(), nil
		case <-ctx.Done():
			return job.Outcome{}, ctx.Err()
		case <-look.C:
			if run.PauseRequested() {
				return job.Pause(), nil
			}
		}
	}
}

// queue adds a job and returns its number.
func (s *jobsSite) queue(title string) int64 {
	s.t.Helper()
	params, err := json.Marshal(title)
	if err != nil {
		s.t.Fatal(err)
	}
	j, err := s.jobs.Queue(s.t.Context(), job.Spec{Kind: "test", Params: params, Automatic: true})
	if err != nil {
		s.t.Fatal(err)
	}
	return j.ID
}

// openJobs opens the page Jobs and waits until it gets updates.
func (s *jobsSite) openJobs() *page {
	s.t.Helper()
	p := open(s.t, s.url+routes.Jobs())
	p.waitUntil("the stream is open", `document.body._htmx?.sse?.status === 200`)
	return p
}

// TestJobsProgress watches a job from its start to its end, without loading the page
// again.
func TestJobsProgress(t *testing.T) {
	t.Parallel()
	s := openJobsSite(t)
	p := s.openJobs()
	p.waitUntil("nothing runs", shows(runningCard, "Nothing is running"))
	p.run(`window.same = true`)
	s.queue("PS5 Vol. 3")
	p.waitUntil("the job runs", shows(runningCard+" [role=status]", "PS5 Vol. 3: Writing."))

	// The numbers change, but nothing that stands below them moves.
	const place = `document.querySelector("#jobs-running-card [aria-current=step]").getBoundingClientRect().y`
	var places []float64
	for _, done := range []int64{3, 60, 96} {
		give(t, "the job", s.do, func(run *job.Run) {
			run.Progress(job.Amount{Bytes: done * 1e9}, job.Amount{Bytes: 96e9})
			run.Detail(fmt.Sprintf("%d GB are on the tape", done))
		})
		p.waitUntil("the progress is there", shows(runningCard+" .job-next b", fmt.Sprintf("%d%% on tape", done*100/96)))
		p.waitUntil("the step says more", shows(runningCard+" [aria-current=step]", fmt.Sprintf("%d GB are on the tape", done)))
		places = append(places, value[float64](p, place))
	}
	if places[0] != places[1] || places[1] != places[2] {
		t.Errorf("the steps move: %v", places)
	}
	if got := value[float64](p, `Number(document.querySelector("#jobs-running-card [role=progressbar]").ariaValueNow)`); got != 100 {
		t.Errorf("the bar is at %v, want 100", got)
	}

	// While files are collected, the job says so, and the mark is where the tape starts. All
	// of it moves without a new page.
	const first = runningCard + " .meter-head span"
	collect := func(gb int64, starts int64) {
		give(t, "the job", s.do, func(run *job.Run) {
			run.Progress(job.Amount{}, job.Amount{Bytes: 96e9})
			run.Buffered(&job.Buffer{Arrived: gb * 1e9, Waiting: gb * 1e9, Room: 200e9, Starts: starts * 1e9})
		})
	}
	collect(1, 0)
	p.waitUntil("the job collects", shows(runningCard+" .job-next", "Files are collected before the tape starts"))
	if value[bool](p, `document.querySelector(".meter-mark") !== null`) {
		t.Error("there is a mark, although nobody knows when the tape starts")
	}
	collect(28, 62)
	p.waitUntil("the numbers move", shows(first, "28 of 96 GB"))
	p.waitUntil("the mark is there", shows(".meter-mark text", "tape starts"))
	const off = `(() => {
		const bar = document.querySelector(".meter-track").getBoundingClientRect(), line = document.querySelector(".meter-mark line").getBoundingClientRect();
		return Math.abs((line.x + line.width / 2 - bar.x) / bar.width - .64);
	})()`
	if by := value[float64](p, off); by > .01 {
		t.Errorf("the mark is off by %.3f of the bar", by)
	}
	give(t, "the job", s.do, func(run *job.Run) {
		run.Buffered(&job.Buffer{Arrived: 80e9, Waiting: 80e9, Room: 200e9, Runs: true})
	})
	p.waitUntil("the tape runs", shows(first, "80 of 96 GB"))
	p.waitUntil("the mark is gone", `document.querySelector(".meter-mark") === null`)

	give(t, "the job", s.end, struct{}{})
	p.waitUntil("nothing runs", shows(runningCard, "Nothing is running"))
	p.waitUntil("the job is in the history", shows(jobsDone, "PS5 Vol. 3"))
	if !value[bool](p, `window.same === true`) {
		t.Error("the page was loaded again")
	}
}

// TestJobsButtons uses the buttons of the card. The last one comes too late.
func TestJobsButtons(t *testing.T) {
	t.Parallel()
	s := openJobsSite(t)
	first := s.queue("PS5 Vol. 3")
	p := s.openJobs()
	p.waitUntil("the job runs", shows(runningCard, "Pause after this file"))
	p.click(button(routes.JobPause(first)))
	p.waitUntil("the job is paused", shows(runningCard+" [role=status]", "PS5 Vol. 3: Paused."))
	p.click(button(routes.JobResume(first)))
	p.waitUntil("the job runs again", shows(runningCard, "Pause after this file"))

	// The job ends, but the page does not know it yet.
	p.run(`document.addEventListener("htmx:sse:before:message", (e) =>
		e.detail.waitUntil(new Promise((done) => { window.update = done })), {once: true})`)
	give(t, "the job", s.end, struct{}{})
	p.waitUntil("the update waits", `window.update`)
	for deadline := time.Now().Add(patience); ; { // until the engine has stored the end
		j, err := s.jobs.Get(t.Context(), first)
		if err != nil {
			t.Fatal(err)
		}
		if j.State == job.Done {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the engine has not stored the end of the job within %s, which is %s", patience, j.State)
		}
	}
	p.expect("/pause: status 409")
	p.click(button(routes.JobPause(first)))
	p.waitUntil("the message is there", shows(runningCard+"-error", fmt.Sprintf("Job %d is done, so it cannot be paused.", first)))
	p.run(`update()`)
	p.waitUntil("the page shows the true state", shows(runningCard, "Nothing is running"))
	if !value[bool](p, shows(runningCard+"-error", "cannot be paused")) {
		t.Error("the update has removed the message")
	}

	// The next action removes it.
	second := s.queue("Photos Vol. 2")
	p.waitUntil("the next job runs", shows(runningCard, "Photos Vol. 2"))
	p.tab.OnDialog(func(string) bool { return true })
	p.click(button(routes.JobCancel(second)))
	p.waitUntil("the job is cancelled", shows(jobsDone, "cancelled"))
	p.waitUntil("the message is gone", `document.querySelector("`+runningCard+`-error").textContent === ""`)
}

// TestJobsQueue moves jobs with the keyboard, while a second tab watches.
func TestJobsQueue(t *testing.T) {
	t.Parallel()
	s := openJobsSite(t)
	for _, title := range []string{"Running", "Ann", "Bob", "Cleo"} {
		s.queue(title)
	}
	p, other := s.openJobs(), s.openJobs()
	const order = `[...document.querySelectorAll("#jobs-queue li b")].map(e => e.textContent).join(", ")`
	wait := func(want string) {
		t.Helper()
		for _, tab := range []*page{p, other} {
			tab.waitUntil("the queue is "+want, fmt.Sprintf(`%s === %q`, order, want))
		}
	}
	wait("1 · Ann, 2 · Bob, 3 · Cleo")
	const up = `[aria-label="Move up, Cleo"]`
	p.do("focus an arrow", chromedp.Focus(chromedp.CSS(up)))
	p.press(kb.Enter)
	wait("1 · Ann, 2 · Cleo, 3 · Bob")
	p.press(kb.Enter)
	wait("1 · Cleo, 2 · Ann, 3 · Bob")
	// At the top, the key does nothing, and the focus is still there.
	p.press(kb.Enter)
	if got := value[string](p, `document.activeElement.ariaLabel + " " + document.activeElement.ariaDisabled`); got != "Move up, Cleo true" {
		t.Errorf("the focus is on %q", got)
	}
	p.click(`[aria-label="Remove, Ann"]`)
	wait("1 · Cleo, 2 · Bob")
}

// TestLongPathOfAFinishedJob looks at a desktop, where the folder of a restore must not push the
// result of a finished job out of the box. The pages on the data of TestAYear showed it.
func TestLongPathOfAFinishedJob(t *testing.T) {
	t.Parallel()
	base := serve(t, behindGate(t, demo.New(slog.New(slog.DiscardHandler), false)))
	p := openSized(t, base+demo.URL(fixture.Everyday, routes.Jobs()), 1440, 900)
	p.run(`document.querySelector("` + jobsDone + ` td.jobs-what").textContent = "2 files were restored to /storage/restore/` + strings.Repeat("a", 120) + `."`)
	if !value[bool](p, `[...document.querySelectorAll("`+jobsDone+` table")].every(t => t.scrollWidth <= t.parentElement.clientWidth)`) {
		t.Error("a long path makes the table of finished jobs wider than its box")
	}
}

// The card of a job that collects files, as somebody sees it: also on a phone, and with a text at the end of
// a bar. Only a bar without a sum moves, and not for people who ask for less motion.
func TestBarsOfAJob(t *testing.T) {
	t.Parallel()
	p := openSized(t, serve(t, behindGate(t, demo.New(slog.New(slog.DiscardHandler), true)))+demo.URL(fixture.LongChain, routes.Jobs()), 390, 844)
	for _, text := range []string{"The tape starts in about 9 min", "The drive stands still on purpose.", "Collected in /staging", "28 of 96 GB · 62 MB/s from the NAS", "▲ tape starts, about 21:33", "0 of 96 GB · done about 21:45"} {
		p.waitUntil("the card says "+text, shows(runningCard, text))
	}
	if wide := value[string](p, tooWide); wide != "" {
		t.Error(wide)
	}
	const inside = `(() => {
		const bar = document.querySelector(".meter-track").getBoundingClientRect(), text = document.querySelector(".meter-mark text").getBoundingClientRect();
		return text.x >= bar.x - 1 && text.right <= bar.right + 1;
	})()`
	if !value[bool](p, inside) {
		t.Error("the text of the mark is not below the bar")
	}
	if says := value[string](p, `document.querySelector("[role=progressbar]").getAttribute("aria-valuetext")`); !strings.Contains(says, "28 of 96 GB") || !strings.Contains(says, "tape starts, about 21:33") {
		t.Errorf("a screen reader says %q", says)
	}

	p = open(t, serve(t, behindGate(t, demo.New(slog.New(slog.DiscardHandler), true)))+demo.URL(fixture.Everyday, routes.DevUI()))
	const moves = `getComputedStyle(document.querySelector(".meter-moves")).animationName`
	for _, tt := range []struct{ motion, want string }{{"no-preference", "meter-moves"}, {"reduce", "none"}} {
		p.do("ask for "+tt.motion, chromedp.Func(func(ctx context.Context, target *chromedp.Target) error {
			_, err := cdp.Call(ctx, target, emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{Features: []*emulation.MediaFeature{{Name: "prefers-reduced-motion", Value: tt.motion}}})
			return err
		}))
		if got := value[string](p, moves); got != tt.want {
			t.Errorf("with %s: the animation is %q, want %q", tt.motion, got, tt.want)
		}
	}
}
