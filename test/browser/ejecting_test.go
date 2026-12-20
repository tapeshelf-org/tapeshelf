package browser

import (
	"testing"

	"github.com/chromedp/chromedp/kb"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

// TestKeepATapeIn switches the setting on and keeps the tape in the drive, both without a mouse.
// A phone with another page follows.
func TestKeepATapeIn(t *testing.T) {
	t.Parallel()
	s := openWaitingSite(t)
	s.insert()
	p, phone := s.open(routes.SettingsDrives(), 1440, 900), s.open(routes.Jobs(), 390, 844)
	const (
		form, tick, after = "#settings-drives-eject", `#settings-drives-eject [type="checkbox"]`, "#settings-drives-eject-eject-after-minutes"
		leaves, stays     = "because no job needs it.", "Stays in until you eject it."
		card, box         = "#settings-drives-list", "#jobs-drives"
	)
	keep := button(routes.DriveKeep("HU1"))
	phone.waitUntil("the tape is in the drive", shows(box, "A tape that is not in the catalog"))
	if value[bool](phone, shows(box, "Comes out")) || value[bool](p, `document.querySelector("`+after+`").checkVisibility()`) {
		t.Error("the setting is off, but a page speaks of it")
	}

	p.run(`document.querySelector('` + tick + `').focus()`)
	p.press(" ")
	p.waitUntil("the time can be set", `document.querySelector("`+after+`").checkVisibility()`)
	p.press("\t")
	if got := value[string](p, `document.activeElement.id + " " + document.activeElement.value`); got != after[1:]+" 30" {
		t.Errorf("after the tick comes %q", got)
	}
	p.press(kb.Enter)
	p.waitUntil("it is saved", shows(form, "Saved "))
	p.waitUntil("the card of the drive says when", shows(card, leaves))
	phone.waitUntil("the page Jobs says when", shows(box, leaves))
	if got := value[string](phone, tooWide) + value[string](phone, tooSmall); got != "" {
		t.Errorf("on a phone: %s", got)
	}

	phone.run(`document.querySelector('` + keep + `').focus()`)
	phone.press(kb.Enter)
	phone.waitUntil("the tape stays in", shows(box, stays)+` && !document.querySelector('`+keep+`')`)
	p.waitUntil("the other page says so", shows(card, stays)+` && !document.querySelector('`+keep+`')`)
}
