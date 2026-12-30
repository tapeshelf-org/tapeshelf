package web

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/remote"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

// Messages that were sent and bookmarks have the addresses from the time when the drives were a tab of the settings.
func TestOldAddressesLeadToDrives(t *testing.T) {
	t.Parallel()
	mux := usersRoutes(t)
	for old, want := range map[string]string{
		"/settings/drives":               "/drives",
		"/settings/drives?a=b%20c&d=%2F": "/drives?a=b%20c&d=%2F",
		"/settings/buffer":               "/drives/buffer",
		"/settings/buffer?a=1":           "/drives/buffer?a=1",
	} {
		rec := ask(mux, "GET", old)
		if got := rec.Header().Get("Location"); rec.Code != http.StatusMovedPermanently || got != want {
			t.Errorf("GET %s answers with %d and leads to %q, want %q", old, rec.Code, got, want)
		}
		if code := ask(mux, "GET", want).Code; code != http.StatusOK {
			t.Errorf("GET %s: status %d", want, code)
		}
	}
}

// Drives is between Jobs and Settings, and Settings has nothing of it and begins with the notifications.
func TestDrivesIsInTheMenu(t *testing.T) {
	t.Parallel()
	pages := pagesOf(fixture.Open(fixture.Everyday))
	for url, current := range map[string]string{
		routes.Drives(): "Drives", routes.Buffer(): "Drives", routes.Migration(): "Drives", routes.MigrationPlan(): "Drives",
		routes.Settings(): "Settings", routes.SettingsAccess(): "Settings", routes.Jobs(): "Jobs 1",
	} {
		var menu, here []string
		for _, link := range pageAt(t, pages, url).all(".sidebar-link") {
			menu = append(menu, link.text())
			if link.attr("aria-current") == "page" {
				here = append(here, link.text())
			}
		}
		if want := []string{"Overview", "Collections", "Tapes", "Files", "Jobs 1", "Drives", "Settings"}; !slices.Equal(menu, want) {
			t.Errorf("%s has the menu %q, want %q", url, menu, want)
		}
		if !slices.Equal(here, []string{current}) {
			t.Errorf("%s belongs to %q, want %q", url, here, current)
		}
	}
	settings := pageAt(t, pages, routes.Settings())
	if got, want := settings.first(".tabs").text(), "Notifications Access & API Catalog & previews"; got != want {
		t.Errorf("Settings has the tabs %q, want %q", got, want)
	}
	if first := settings.first(".tabs").first("a"); first.attr("aria-current") != "page" {
		t.Errorf("Settings does not begin with %q", first.text())
	}
}

// The number next to Drives is what somebody counts on the page itself, and every page has the same one.
func TestTheNumberNextToDrives(t *testing.T) {
	t.Parallel()
	now := fixture.Now
	drive := func(serial string, change func(d *drives.Drive)) drives.Drive {
		d := fixture.Open(fixture.Everyday).Drives()[0]
		d.Serial, d.State, d.Job, d.Loaded = serial, drives.StateIdle, 0, nil
		if change != nil {
			change(&d)
		}
		return d
	}
	alerts := func(list ...tape.Alert) func(*drives.Drive) {
		return func(d *drives.Drive) { d.Alerts, d.AlertsKnown = list, true }
	}
	unchosen := func(state drives.State, version int64) func(*drives.Drive) {
		return func(d *drives.Drive) { d.Role, d.State, d.Version = "", state, version }
	}
	knock := func(code string, change func(k *remote.Knock)) remote.Knock {
		k := remote.Knock{ID: "id-" + code, Name: "computer " + code, From: "192.0.2.41", Code: code, First: now.Add(-time.Minute), Last: now}
		if change != nil {
			change(&k)
		}
		return k
	}
	other := fixture.Open(fixture.Migration).Drives()[1].Serial // the sample data knows what it could do
	good := drive("HU1", nil)
	for name, tt := range map[string]struct {
		drives []drives.Drive
		knocks []remote.Knock
		want   int
	}{
		"nothing":                         {drives: []drives.Drive{good}},
		"a computer that can be accepted": {drives: []drives.Drive{good}, knocks: []remote.Knock{knock("AAAA", nil)}, want: 1},
		"one that was revoked and one that was accepted": {drives: []drives.Drive{good}, knocks: []remote.Knock{
			knock("AAAA", func(k *remote.Knock) { k.Revoked, k.Token = now.Add(-time.Hour), "old" }),
			knock("BBBB", func(k *remote.Knock) { k.Accepted, k.Token = now, "new, accepted" }),
		}},
		"a drive that asks for cleaning": {drives: []drives.Drive{drive("HU1", alerts(tape.AlertCleanNow))}, want: 1},
		"a drive with several flags":     {drives: []drives.Drive{drive("HU1", alerts(tape.AlertCleanNow, tape.AlertTemperature))}, want: 1},
		"a new drive":                    {drives: []drives.Drive{good, drive(other, unchosen(drives.StateNew, 1))}, want: 1},
		"all of it": {drives: []drives.Drive{drive("HU1", alerts(tape.AlertTemperature)), drive(other, unchosen(drives.StateNew, 1))},
			knocks: []remote.Knock{knock("AAAA", nil), knock("BBBB", nil)}, want: 4},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			pages := pagesOf(changedApp{App: fixture.Open(fixture.Migration), drives: tt.drives, hub: &remote.HubState{Knocks: tt.knocks}})
			counted := 0
			for _, card := range pageAt(t, pages, routes.Drives()).first("main").all("article") {
				text := card.text()
				if strings.Contains(text, "Accept this computer") || strings.Contains(text, "until you decide what it is for") ||
					strings.Contains(text, "TapeAlert") && !strings.Contains(text, "TapeAlert none") {
					counted++
				}
			}
			if counted != tt.want {
				t.Errorf("the page has %d things that need somebody, want %d", counted, tt.want)
			}
			says := map[int]string{0: "", 1: "1 thing needs you"}
			want, ok := says[tt.want]
			if !ok {
				want = strconv.Itoa(tt.want) + " things need you"
			}
			for _, url := range []string{routes.Drives(), routes.Overview(), routes.Tapes(), routes.SettingsAccess()} {
				badge := pageAt(t, pages, url).first("#shell-drive-badge")
				if got := badge.text(); got != want {
					t.Errorf("%s: the number says %q, want %q", url, got, want)
				}
			}
		})
	}
}
