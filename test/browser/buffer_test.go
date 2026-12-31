package browser

import (
	"encoding/json"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/chromedp/chromedp/kb"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/buffer"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/pipeline"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

// TestSetUpABuffer follows the steps on a phone, with the keyboard alone: from the question,
// which appears by itself, to the check of the new folder. To the next question, the answer is "not now".
func TestSetUpABuffer(t *testing.T) {
	t.Parallel()
	s := openWaitingSite(t)
	id := s.queue("Movies Vol. 1", job.Wait{Reason: job.ReasonTape, Tape: "T007"})
	p := s.open(routes.Jobs(), 390, 844)
	const card, steps, box = "#jobs-buffer", "#settings-buffer-steps", "#settings-buffer-folder"
	if value[bool](p, shows(card, "buffer")) {
		t.Error("there is a question before a job has written")
	}
	// The files come fast enough, but not steadily.
	s.flows.Keep(t.Context(), id, buffer.TapeFor(5), map[string]pipeline.Flow{s.movies: {
		Bytes: 200e9, Took: time.Hour, Stops: 150, Read: 200e9, ReadTime: 2000 * time.Second,
	}})
	p.waitUntil("the question appears", shows(card, "the tape has stopped 150 times in 1 h"))

	// tab goes to the next control and returns its text.
	tab := func() string {
		t.Helper()
		p.press("\t")
		return value[string](p, `document.activeElement.textContent.trim()`)
	}
	p.run(`document.querySelector("` + card + `").previousElementSibling.querySelector("a[href], button")?.focus()`)
	var all []string
	for len(all) < 20 && !slices.Contains(all, "Show me how") {
		all = append(all, tab())
	}
	if len(all) == 20 {
		t.Fatalf("the keyboard does not get to the steps: %q", all)
	}
	p.press(kb.Enter)
	p.waitUntil("the page has the steps", at(routes.Buffer(), steps)+` && document.body._htmx?.sse?.status === 200`)
	if got := value[string](p, tooWide) + value[string](p, tooSmall); got != "" {
		t.Errorf("on a phone: %s", got)
	}

	// Every step can be done from here: the lines can be copied, and the setting has a button.
	p.run(`window.copied = []; navigator.clipboard.writeText = async text => { copied.push(text) }`)
	p.run(`document.querySelector("` + steps + ` button").focus()`)
	all = []string{value[string](p, `document.activeElement.textContent.trim()`)}
	for range 5 {
		text := tab()
		all = append(all, text)
		if text == "Copy" {
			p.press(kb.Enter)
		}
	}
	if want := []string{"Not now", "Never ask about this folder", "Copy", "Copy", "Always use it for " + s.movies, "Copy"}; !slices.Equal(all, want) {
		t.Errorf("the keyboard goes to %q, want %q", all, want)
	}
	p.waitUntil("the lines are copied", `copied.length === 3`)
	if got := value[string](p, `copied.join("|")`); got != "sudo mkdir -p /srv/tapeshelf/staging|      - /srv/tapeshelf/staging:"+s.staging+"|docker compose up -d" {
		t.Errorf("copied %q", got)
	}
	p.run(`document.querySelector("` + steps + ` form button").focus()`)
	p.press(kb.Enter)
	p.waitUntil("the setting is saved", shows(steps, "Saved ")+` && !document.querySelector("`+steps+` form")`)
	now, err := s.app.Settings(t.Context())
	s.must(err)
	if got := now.Writing.StageAlways.Value; !slices.Equal(got, []string{s.movies}) {
		t.Errorf("the setting is %q", got)
	}

	if !value[bool](p, shows(box, "nothing is mounted yet")) {
		t.Error("the box does not say that there is no folder")
	}

	// The folder is there. What its disk can do depends on the computer. The event of the setting can
	// come only now, and then the box knows the folder before the check.
	s.must(os.Mkdir(s.staging, 0o700))
	p.run(`document.querySelector("` + box + ` button").focus()`)
	p.press(kb.Enter)
	s.must(p.tab.Settle())
	p.waitUntil("the folder is checked", `!(`+shows(box, "nothing is mounted yet")+`) && `+shows(box+" button", "Check again"))
	if left, err := os.ReadDir(s.staging); err != nil || len(left) > 0 {
		t.Errorf("the check has left %v, %v", left, err)
	}

	// Everything is done for this folder, so there is no question. Another one gets "not now".
	p = s.open(routes.Jobs(), 390, 844)
	if value[bool](p, shows(card, "keeps stopping")) {
		t.Error("the page Jobs asks for what is done")
	}
	s.flows.Keep(t.Context(), id, buffer.TapeFor(5), map[string]pipeline.Flow{"/storage/tv": {
		Bytes: 200e9, Took: time.Hour, Stops: 150, Read: 200e9, ReadTime: 2000 * time.Second,
	}})
	notNow := button(routes.BufferAnswer("/storage/tv", "not_now"))
	p.waitUntil("the next question appears", `document.querySelector('`+notNow+`')`)
	p.run(`document.querySelector('` + notNow + `').focus()`)
	p.press(kb.Enter)
	p.waitUntil("nobody asks any more", `document.querySelector("`+card+`").textContent.trim() === ""`)
}

// TestBufferCardFollowsTheFolder: a staging folder that does not answer for a moment makes the
// card ask for a change, and when the folder answers again, the card follows without a reload.
func TestBufferCardFollowsTheFolder(t *testing.T) {
	t.Parallel()
	s := openWaitingSite(t)
	s.must(os.Mkdir(s.staging, 0o700))
	owner := access.With(t.Context(), accesstest.Owner)
	now, err := s.app.Settings(owner)
	s.must(err)
	always, err := json.Marshal([]string{s.movies})
	s.must(err)
	_, err = s.app.ChangeSettings(owner, now.Version, map[string]json.RawMessage{"writing.stage_always": always})
	s.must(err)
	id := s.queue("Movies Vol. 1", job.Wait{Reason: job.ReasonTape, Tape: "T007"})
	unsteady := pipeline.Flow{Bytes: 200e9, Took: time.Hour, Stops: 150, Read: 200e9, ReadTime: 2000 * time.Second}
	s.flows.Keep(t.Context(), id, buffer.TapeFor(5), map[string]pipeline.Flow{s.movies: unsteady, "/storage/tv": unsteady})

	// The folder is a buffer for the movies already, so the card asks only about the other one.
	const card = "#jobs-buffer"
	p := s.open(routes.Jobs(), 1280, 900)
	notNow := button(routes.BufferAnswer("/storage/tv", "not_now"))
	p.waitUntil("the question appears", `document.querySelector('`+notNow+`')`)
	if value[bool](p, shows(card, "needs a change")) {
		t.Fatal("the card asks for a change of a folder that works")
	}

	answer := s.hangStaging()
	p.click(notNow)
	p.waitUntil("the card asks for a change", shows(card, "needs a change")+` && !document.querySelector('`+notNow+`')`)
	answer()
	p.waitUntil("the card follows the folder", `document.querySelector("`+card+`").textContent.trim() === ""`)
}
