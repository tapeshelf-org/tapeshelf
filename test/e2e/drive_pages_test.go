package e2e

import (
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/api"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

var planVersion = regexp.MustCompile(`version&#34;:&#34;([^&]+)&#34;`)

// planForm is the form of the plan with some choices, and with the version that the page has with them.
func (s *scenario) planForm(choices url.Values) url.Values {
	s.t.Helper()
	page, err := s.process.request(http.MethodGet, "/migration?"+choices.Encode(), nil)
	s.must(err)
	version := planVersion.FindSubmatch(page)
	if version == nil {
		s.t.Fatalf("the page has no plan:\n%s", words(string(page)))
	}
	form := url.Values{"version": {string(version[1])}}
	for name, values := range choices {
		form[name] = values
	}
	return form
}

// What somebody does on the pages from "a new drive was found" to the first tape of the new
// generation: with a drive that reads the old tapes, and with one that does not.
func TestThePagesAboutANewDrive(t *testing.T) {
	t.Parallel()
	for _, g := range []tape.Generation{7, 8} {
		t.Run(g.Printed(), func(t *testing.T) {
			play(t, setup{}, func(t *testing.T, s *scenario) {
				const plan, changed = "/migration/apply", "migration-changed"
				reads, name := g == 7, g.Printed()
				s.nas.games("games", 1)
				s.nas.games("docs", 1)
				games := s.collectSmall("PS5", collection.Archive, "games")
				s.scan()
				s.insert(s.blank())
				s.wait(s.archive(games), "done")
				with := url.Values{"generation": {fmt.Sprint(int(g))}}
				look := "/migration?" + with.Encode()

				// Somebody thinks about buying one.
				s.wantPage("/settings/drives", "What if I buy another drive")
				s.wantPage(look, "You have none yet, so this page only shows the plan.", "There is nothing to apply before an "+name+" drive is connected.")
				s.press("POST", plan, changed, url.Values{"version": {s.planMove(object{"generation": fmt.Sprintf("lto%d", int(g))}).Version}}, 409, "")

				next := s.connect("NEW", g)
				s.wantPage("/", "New drive", name, "See what changes", "It replaces the old drive")
				s.wantPage("/settings/drives", "Keep both drives", "Use this drive instead")
				s.wantPage(look, "was found next to your LTO-5 drive", "Finish Vol. 1 on LTO-5, then Vol. 2 on "+name)
				only := "An " + name + " drive cannot read T001."
				if page, err := s.process.request(http.MethodGet, look, nil); err != nil || strings.Contains(words(string(page)), only) == reads {
					t.Errorf("what only the old drive reads: %v\n%s", err, words(string(page)))
				}

				// While the page is open, the library changes.
				with.Set("choice-"+games, "close_open")
				form := s.planForm(with)
				docs := s.collectSmall("Docs", collection.Archive, "docs")
				s.press("POST", plan, changed, form, 409, "nothing was applied")
				s.wantDrives("after a refusal", "DRIVE1 idle all", "NEW new")

				// The old drive cannot be replaced while it works.
				instead := url.Values{"generation": with["generation"], "drives": {"replace"}}
				busy := s.drive.test()
				s.wait(busy, "running")
				s.press("POST", plan, changed, s.planForm(instead), 409, "is working on the drive DRIVE1. Pause or cancel it first")
				s.tell(busy, "cancel")
				s.wait(busy, "cancelled")

				s.press("POST", plan, changed, s.planForm(with), 200, "")
				s.wantDrives("after it was applied", "DRIVE1 idle finish_volumes", "NEW idle all")
				s.wantPage(look, "You applied this plan", "works next to your LTO-5 drive since then", "You can still change it.", "This is what you applied")
				s.wantPage("/settings/drives", "What each role means", "Finish open volumes")
				if page, err := s.process.request(http.MethodGet, "/", nil); err != nil || strings.Contains(string(page), "See what changes") {
					t.Errorf("the banner is still there, %v", err)
				}

				// The first tape of the new generation.
				s.nas.games("games", 2)
				s.scan()
				id := s.archive(games)
				j := s.waitForBlank(id, 1)
				if j.Drive != next.id {
					t.Errorf("the next volume:\n%s", describeJob(j))
				}
				s.wantPage("/jobs", "blank "+name+" tape")
				next.insert(s.tape(fake.TapeOptions{Generation: g}))
				s.ranOn("the next volume", id, next)
				s.want("the tapes", s.states(), "T001 lto5 full", fmt.Sprintf("T002 lto%d open", int(g)))

				// A role that leaves nobody for new volumes says so, also for what waits.
				waits := s.archive(docs)
				one := get[api.Drive](s, "/api/v1/drives/NEW")
				s.press("PATCH", "/drives/NEW", "settings-drives-list", url.Values{"version": {fmt.Sprint(one.Version)}, "role": {"read_only"}}, 200, "No drive begins new volumes")
				s.press("PATCH", "/drives/NEW", "settings-drives-list", url.Values{"version": {fmt.Sprint(one.Version)}, "role": {"all"}}, 409, "")
				one = get[api.Drive](s, "/api/v1/drives/NEW")
				s.press("PATCH", "/drives/NEW", "settings-drives-list", url.Values{"version": {fmt.Sprint(one.Version)}, "role": {"all"}}, 200, "")
				s.pass(time.Minute)
				s.wait(waits, "waiting")
			})
		})
	}
}
