package elsewhere

import (
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/remote"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

func TestMain(m *testing.M) { golden.Main(m) }

const mb, gb = 1e6, 1e9

func TestCard(t *testing.T) {
	jobs := []job.Job{{ID: 58}, {ID: 59}, {ID: 60}}
	for name, away := range map[string]app.Away{
		"away-nothing": {},
		// design/screens/JobsAgent.html
		"away": {Jobs: jobs, Computers: []string{"workshop"}, Time: 12 * time.Hour, Since: golden.Now.Add(2*time.Hour + 16*time.Minute)},
		// Nobody knows since when or for how long: it was off when tapeshelf started.
		"away-switched-off": {Jobs: jobs, Computers: []string{"workshop"}, Time: 12 * time.Hour, Since: golden.Now.Add(2*time.Hour + 16*time.Minute), Off: true},
		"away-one":          {Jobs: jobs[:1], Computers: []string{"workshop", "garage"}},
	} {
		golden.Check(t, name, Card(NewCard("jobs-away", away, golden.Now.Add(3*time.Hour))))
	}
}

// usual is the example of design/screens/DrivesAgent.html: the network brings 62 MB/s to a spool
// of 200 GB on a disk that is fast enough.
var usual = Measured{
	Computer: "workshop", Spool: 200 * gb, Network: 64 * mb, Generation: 5, Job: 57, Stops: 2,
	Speed: tape.SpoolSpeed{Alone: 231 * mb, Both: 182 * mb, Source: 62 * mb},
}

func TestWay(t *testing.T) {
	for name, change := range map[string]func(m *Measured){
		"way-network": func(*Measured) {},
		"way-nas":     func(m *Measured) { m.Network = 110 * mb },
		"way-drive":   func(m *Measured) { m.Speed.Source, m.Network = 160*mb, 170*mb },
		// LTO-9 with a disk that takes turns: the spool is too small.
		"way-larger": func(m *Measured) {
			m.Generation, m.Speed.Source, m.Network, m.Speed.Both, m.Speed.Turns, m.Spool, m.Job = 9, 110*mb, 112*mb, 0, true, 100*gb, 0
		},
		"way-useless": func(m *Measured) { m.Speed.Alone, m.Speed.Both = 40*mb, 30*mb },
	} {
		m := usual
		change(&m)
		vm := NewWay(m)
		if vm.Full == "" {
			t.Fatalf("%s: no advice", name)
		}
		golden.Check(t, name, Way(vm))
	}
}

// Only measured numbers count. Without one of them, nothing is said.
func TestWayOnlyMeasured(t *testing.T) {
	for name, change := range map[string]func(m *Measured){
		"the files":   func(m *Measured) { m.Speed.Source = 0 },
		"the network": func(m *Measured) { m.Network = 0 },
		"the disk":    func(m *Measured) { m.Speed.Alone, m.Speed.Both = 0, 0 },
	} {
		m := usual
		change(&m)
		if vm := NewWay(m); vm.Full != "" || len(vm.Parts) > 0 {
			t.Errorf("without %s: %+v", name, vm)
		}
	}
}

func TestMeasuredOf(t *testing.T) {
	d := drives.Drive{DriveInfo: tape.DriveInfo{Serial: "HU10427XJK", Generation: 5, Computer: "workshop"}}
	hub := remote.HubState{Agents: []remote.AgentState{{
		Computer: remote.Computer{Name: "workshop"}, Sent: 620 * gb, Took: 10_000 * time.Second,
		Drives: []remote.OfferState{{Info: d.DriveInfo, Spool: 200 * gb, Disk: &remote.DiskSpeed{Alone: 231 * mb, Both: 182 * mb}}},
	}}}
	// Before the job has measured the disk, the computer has.
	m, ok := MeasuredOf(hub, d, 57, &tape.SpoolState{Room: 150 * gb, Stops: 2, Speed: tape.SpoolSpeed{Source: 62 * mb}})
	if !ok || m.Network != 62*mb || m.Spool != 200*gb || m.Speed.Alone != 231*mb || m.Speed.Both != 182*mb || m.Job != 57 || m.Stops != 2 || m.Computer != "workshop" {
		t.Errorf("%+v", m)
	}
	// A blank LTO-6 tape in an LTO-7 drive is written as LTO-6.
	d.Generation = 7
	d.Loaded = &drives.Loaded{Cartridge: tape.Tape{Generation: 6}}
	if m, _ := MeasuredOf(hub, d, 57, &tape.SpoolState{Speed: tape.SpoolSpeed{Alone: 300 * mb}}); m.Generation != 6 || m.Speed.Alone != 300*mb || m.Speed.Both != 0 {
		t.Errorf("%+v", m)
	}
	if _, ok := MeasuredOf(remote.HubState{}, d, 57, &tape.SpoolState{}); ok {
		t.Error("a drive that is not connected has a way")
	}
	if !strings.Contains(NewWay(usual).Full, "about 4 times with this spool of 200 GB") {
		t.Error(NewWay(usual).Full)
	}
}

func TestKnocks(t *testing.T) {
	at := golden.Now
	knock := remote.Knock{ID: "knock_1", Name: "garage", Program: "tapeshelf/1.0.0", From: "192.0.2.41", Code: "K7QF-3MXA-P2TD", First: at.Add(-6 * time.Minute), Last: at}
	for name, change := range map[string]func(k *remote.Knock){
		"knock":          func(*remote.Knock) {},
		"knock-older":    func(k *remote.Knock) { k.Name = "" },
		"knock-proxy":    func(k *remote.Knock) { k.Proxy = "192.0.2.5" },
		"knock-unknown":  func(k *remote.Knock) { k.Name, k.Program, k.From, k.Proxy = "", "", "", "192.0.2.5" },
		"knock-copied":   func(k *remote.Knock) { k.Before = "192.0.2.42" },
		"knock-revoked":  func(k *remote.Knock) { k.Revoked, k.Token = at.Add(-48*time.Hour), "Garage drive" },
		"knock-accepted": func(k *remote.Knock) { k.Accepted, k.Token = at, "garage, accepted" },
		// What a computer says about itself is text, whatever it is.
		"knock-hostile": func(k *remote.Knock) { k.Name, k.Program = "<script>alert(1)</script>", `"><img src=x>` },
	} {
		k := knock
		change(&k)
		card := Knocks(newKnocks([]remote.Knock{k}, at))
		golden.Check(t, name, card)
		var html strings.Builder
		if err := card.Render(t.Context(), &html); err != nil {
			t.Fatal(err)
		}
		if can := strings.Contains(html.String(), "/drive-agents/knocking/knock_1/accept"); can != (k.Revoked.IsZero() && k.Accepted.IsZero()) {
			t.Errorf("%s: it can be accepted: %t", name, can)
		}
	}
	golden.Check(t, "knock-none", Knocks(newKnocks(nil, at)))
}
