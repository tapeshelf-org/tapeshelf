package browser

import (
	"context"
	"log/slog"
	"net"
	"testing"

	"github.com/chromedp/chromedp/kb"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/remote"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

// elsewhere is a drive of the shelf in another computer, as one of a drive agent is.
type elsewhere struct{ tape.Drive }

func (d elsewhere) Info() tape.DriveInfo {
	i := d.Drive.Info()
	i.Simulated, i.Computer = false, "workshop"
	return i
}

// TestSwitchOnTheComputer turns off the computer with the only drive that may write. The open
// pages say by themselves that a job waits for it, also on a phone, and stop when it is back.
func TestSwitchOnTheComputer(t *testing.T) {
	t.Parallel()
	s := openWaitingSite(t)
	hu2, err := s.shelf.AddDrive(fake.DriveOptions{Serial: "HU2", Generation: 5, Speed: fake.Instant})
	s.must(err)
	workshop := &elsewhere{hu2}
	s.elsewhere.Store(workshop)
	settingsPage, jobs, overview := s.open(routes.SettingsDrives(), 1440, 900), s.open(routes.Jobs(), 390, 844), s.open(routes.Overview(), 1440, 900)
	const (
		list, computers, away, home = "#settings-drives-list", "#settings-drives-computers", "#jobs-away", "#overview-away"
		waits                       = "1 job waits. Switch on the computer with the drive."
	)
	settingsPage.waitUntil("the drive of the other computer is there", shows(list, "workshop"))
	// It is the first drive that is no simulated one, so it gets every job by itself. The one of the
	// NAS may only read, so a job that writes has to wait for the other computer.
	for _, d := range s.app.Drives() {
		if d.Serial == "HU1" {
			_, err := s.app.SetDriveRole(t.Context(), d.Serial, d.Version, drives.RoleReadOnly)
			s.must(err)
		}
	}

	s.elsewhere.Store(nil)
	settingsPage.waitUntil("the computer is off", shows(computers, "Not connected"))
	if got := value[string](jobs, `document.querySelector("`+away+`").innerText`); got != "" {
		t.Errorf("no job waits, but the page says %q", got)
	}
	s.add(map[string]any{"Title": "Movies Vol. 1", "Access": job.WriteNewTape})
	jobs.waitUntil("the page Jobs says what to do", shows(away, waits)+" && "+shows(away, "The drive is in workshop."))
	overview.waitUntil("Overview says so too", shows(home, waits))
	settingsPage.waitUntil("the computer has the job", shows(computers, "1 job waits for its drive. Switch the computer on."))
	if got := value[string](jobs, tooWide) + value[string](jobs, tooSmall); got != "" {
		t.Errorf("on a phone: %s", got)
	}

	s.elsewhere.Store(workshop)
	jobs.waitUntil("the message goes when the computer is back", `!`+shows(away, "The drive is in"))
	overview.waitUntil("on Overview too", `!`+shows(home, "The drive is in"))
}

// agents takes the computers with a drive agent, and tells the pages about them.
func (s *waitingSite) agents(bus *events.Bus) *remote.Hub {
	s.hub = remote.NewHub(remote.HubOptions{Log: slog.New(slog.NewTextHandler(s.t.Output(), nil)), Valid: func(context.Context, string) error { return nil }})
	s.hub.Tell(func() { bus.Publish(events.DriveUpdated{}) })
	s.t.Cleanup(s.hub.Close)
	return s.hub
}

// powerSwitch is that of a computer. Nothing is switched off.
type powerSwitch struct{ pressed chan struct{} }

func (powerSwitch) Usable() error          { return nil }
func (p powerSwitch) Press() error         { p.pressed <- struct{}{}; return nil }
func (powerSwitch) Release() (bool, error) { return true, nil }

// TestSwitchAComputerOff chooses when a computer is switched off by itself, and switches it off, on a
// phone and with the keyboard alone.
func TestSwitchAComputerOff(t *testing.T) {
	t.Parallel()
	s := openWaitingSite(t)
	power := powerSwitch{make(chan struct{}, 9)}
	agent := remote.NewAgent(remote.AgentOptions{
		Log: slog.New(slog.DiscardHandler), Computer: remote.Computer{Name: "workshop"}, Power: power,
		Drives: func(context.Context) ([]tape.Drive, error) { return nil, nil },
	})
	main, other := net.Pipe()
	go func() { _ = agent.Serve(other) }()
	t.Cleanup(func() { agent.Shutdown(context.Background()) })
	s.must(s.hub.Accept(t.Context(), remote.Arrival{Token: "1", Name: "Workshop drive", Upgrade: remote.Upgrade}, func() (net.Conn, error) { return main, nil }))

	p, wide := s.open(routes.SettingsDrives(), 390, 844), s.open(routes.SettingsDrives(), 1440, 900)
	const (
		computers = "#settings-drives-computers"
		choice    = computers + ` select`
	)
	off := button(routes.DriveAgentPowerOff("Workshop drive"))
	p.waitUntil("the computer can be switched off", `document.querySelector('`+off+`') && document.querySelector('`+choice+`')`)
	if got := value[string](p, tooWide) + value[string](p, tooSmall); got != "" {
		t.Errorf("on a phone: %s", got)
	}

	p.run(`document.querySelector('` + choice + `').focus()`)
	p.press("3") // the first one that begins so is 30 minutes
	p.press("\t")
	if got := value[string](p, `document.activeElement.textContent.trim()`); got != "Save" {
		t.Errorf("after the choice comes %q", got)
	}
	p.press(kb.Enter)
	p.waitUntil("it is saved", shows(computers, "Saved ")+` && document.querySelector('`+choice+`').value === "30"`)
	wide.waitUntil("the other page has it", `document.querySelector('`+choice+`').value === "30"`)

	// The question is one of the browser itself, which would keep the test from going on.
	p.run(`window.confirm = text => { window.asked = text; return window.yes === true }`)
	p.run(`document.querySelector('` + off + `').focus()`)
	p.press(kb.Enter)
	p.waitUntil("the page asks first", `window.asked?.startsWith("Switch workshop off?") && window.asked.includes("Tapeshelf cannot switch it on again")`)
	if len(power.pressed) > 0 {
		t.Fatal("it was switched off without a yes")
	}
	p.run(`window.yes = true`)
	p.press(kb.Enter)
	receive(t, "the request to switch off", power.pressed)
	for _, one := range []*page{p, wide} {
		one.waitUntil("the page says what happens", shows(computers, "Switching off")+` && !document.querySelector('`+off+`')`)
	}
	agent.Shutdown(t.Context())
	for _, one := range []*page{p, wide} {
		one.waitUntil("it is off", shows(computers, "Switched off by tapeshelf at ")+" && !"+shows(computers, "Not connected"))
	}
}

// TestAcceptAComputerThatKnocks has the page open while a computer comes with a token that nobody knows. The
// page shows it by itself, one press accepts it, and it goes from every page when it has connected.
func TestAcceptAComputerThatKnocks(t *testing.T) {
	t.Parallel()
	s := openWaitingSite(t)
	p, wide := s.open(routes.SettingsDrives(), 390, 844), s.open(routes.SettingsDrives(), 1440, 900)
	const knocks, computers = "#elsewhere-knocks", "#settings-drives-computers"
	hash := access.HashOf("ts_a")
	_ = s.hub.Knock(remote.Arrival{Sender: "192.0.2.41", Computer: "garage"}, remote.Stranger{Hash: hash})
	for _, one := range []*page{p, wide} {
		one.waitUntil("the computer is there", shows(knocks, "garage")+" && "+shows(knocks, hash.Code()))
	}
	if got := value[string](p, tooWide) + value[string](p, tooSmall); got != "" {
		t.Errorf("on a phone: %s", got)
	}
	accept := button(routes.KnockAccept(s.hub.State().Knocks[0].ID))
	p.run(`document.querySelector('` + accept + `').focus()`)
	p.press(kb.Enter)
	for _, one := range []*page{p, wide} {
		one.waitUntil("it is accepted", shows(knocks, "It connects by itself")+` && !document.querySelector('`+accept+`')`)
	}

	tokens, err := s.app.Tokens(t.Context())
	s.must(err)
	if len(tokens) != 1 || tokens[0].Name != "garage, accepted" || tokens[0].Scope != access.Drive {
		t.Fatalf("the tokens are %+v", tokens)
	}
	agent := remote.NewAgent(remote.AgentOptions{
		Log: slog.New(slog.DiscardHandler), Computer: remote.Computer{Name: "garage"},
		Drives: func(context.Context) ([]tape.Drive, error) { return nil, nil },
	})
	main, other := net.Pipe()
	go func() { _ = agent.Serve(other) }()
	t.Cleanup(func() { agent.Shutdown(context.Background()) })
	s.must(s.hub.Accept(t.Context(), remote.Arrival{Token: tokens[0].ID, Name: tokens[0].Name, Upgrade: remote.Upgrade}, func() (net.Conn, error) { return main, nil }))
	for _, one := range []*page{p, wide} {
		one.waitUntil("it is connected", `!`+shows(knocks, "garage")+" && "+shows(computers, "garage")+" && !"+shows(computers, "A computer was refused"))
	}
}
