package browser

import (
	"log/slog"
	"strings"
	"testing"

	"github.com/chromedp/chromedp/kb"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/remote"
	"github.com/tapeshelf-org/tapeshelf/internal/web/demo"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

// TestDriveBadge has another page open while a computer comes that can be accepted. The number next to
// Drives is there by itself, and goes when somebody has accepted the computer.
func TestDriveBadge(t *testing.T) {
	t.Parallel()
	s := openWaitingSite(t)
	p, drives := s.open(routes.Tapes(), 1440, 900), s.open(routes.Drives(), 390, 844)
	const badge = `document.querySelector("#shell-drive-badge")`
	for _, one := range []*page{p, drives} {
		if value[bool](one, badge+".checkVisibility()") {
			t.Errorf("there is a number, and nothing needs anybody: %s", value[string](one, badge+".textContent"))
		}
		one.run(`window.samepage = true`)
	}
	_ = s.hub.Knock(remote.Arrival{Sender: "192.0.2.41", Computer: "garage"}, remote.Stranger{Hash: access.HashOf("ts_a")})
	for _, one := range []*page{p, drives} {
		one.waitUntil("the number is there", badge+`.checkVisibility() && `+badge+`.closest("a").textContent.trim().replace(/\s+/g, " ") === "Drives 1 thing needs you"`)
	}
	accept := button(routes.KnockAccept(s.hub.State().Knocks[0].ID))
	drives.waitUntil("the computer is there", `document.querySelector('`+accept+`')`)
	drives.run(`document.querySelector('` + accept + `').focus()`)
	drives.press(kb.Enter)
	for _, one := range []*page{p, drives} {
		one.waitUntil("the number is gone", "!"+badge+".checkVisibility()")
		if !value[bool](one, `window.samepage === true`) {
			t.Error("the page was loaded again")
		}
	}
}

// TestTheColumnsOfDrives looks at the page in windows on both sides of the width where it changes. With
// two columns, the configuration begins at the top. With one, a link leads there, also with the keyboard.
func TestTheColumnsOfDrives(t *testing.T) {
	t.Parallel()
	server := serve(t, behindGate(t, demo.New(slog.New(slog.DiscardHandler), false)))
	const (
		link  = `document.querySelector(".settings-drives-jump a")`
		title = `document.querySelector("#settings-drives-configuration")`
		// where the titles of the columns are, and which cards do not have the width of their column
		wrong = `(two => {
			const [list, config] = [...document.querySelectorAll(".settings-drives-columns > section")].map(e => e.getBoundingClientRect());
			const problems = [];
			if (` + link + `.checkVisibility() === two) problems.push("the link is " + (two ? "there" : "missing"));
			if (two && (config.top !== list.top || config.left <= list.right)) problems.push("the configuration is not beside the list");
			if (!two && config.top < list.bottom) problems.push("the configuration is not below the list");
			for (const card of document.querySelectorAll(".settings-drives-columns article, #settings-writing, #settings-drives-tapes")) {
				const box = card.getBoundingClientRect(), column = card.closest(".settings-drives-columns > section").getBoundingClientRect();
				if (Math.abs(box.width - column.width) > 1) problems.push(card.id + " is " + box.width + " px wide in " + column.width);
			}
			return problems.join(", ");
		})`
	)
	for _, scenario := range []fixture.Scenario{fixture.Everyday, fixture.Migration, fixture.AnotherComputer} {
		p := openSized(t, server+demo.URL(scenario, routes.Drives()), 1440, 844)
		for _, width := range []int{1440, 1100, 1099, 780, 390} {
			p.widen(width)
			two := "false"
			if width >= 1100 {
				two = "true"
			}
			if got := value[string](p, wrong+"("+two+")") + value[string](p, tooWide); got != "" {
				t.Errorf("%s in a window of %d px: %s", scenario, width, got)
			}
		}
		p.run(link + `.focus()`)
		p.press(kb.Enter)
		p.waitUntil("the configuration is in sight", `document.activeElement === `+title+` && `+title+`.getBoundingClientRect().top >= 0 && `+title+`.getBoundingClientRect().bottom < innerHeight / 2`)
		p.press("\t")
		if got := value[string](p, `document.activeElement.closest("#settings-drives-eject") ? "" : document.activeElement.outerHTML`); got != "" {
			t.Errorf("%s: after the title comes %s", scenario, strings.TrimSpace(got))
		}
	}
}
