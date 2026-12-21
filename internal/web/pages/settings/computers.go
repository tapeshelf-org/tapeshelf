package settings

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/remote"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/format"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/pages/elsewhere"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
)

// computersID is the fragment with the computers that have drives, see docs/drive-agent.md.
const computersID = "settings-drives-computers"

// ComputersVM is every computer with a drive that tapeshelf knows of now: those that are connected,
// those whose drives are gone, and the last one that was refused.
type ComputersVM struct {
	Cards   []ComputerVM
	Refused *RefusedAgentVM
}

// ComputerVM is one computer, with a full card for each of its drives below it. No other place of the
// page shows these drives.
type ComputerVM struct {
	ID, Name, Sub string
	State         string
	Tone          ui.Tone
	Facts         []FactVM
	Text          []string // of one that is not connected
	// Plain warns that it connects without TLS, or is "".
	Plain  string
	Drives []DriveCardVM
}

// SpoolVM is the spool of a drive in another computer, and the slowest part of the way of the files.
type SpoolVM struct {
	Facts   []FactVM // nil without a spool
	Without string   // why it has none
	Way     *elsewhere.WayVM
}

// RefusedAgentVM is the last computer that was refused.
type RefusedAgentVM struct{ At, Reason string }

func (h *DrivesHandler) computers(ctx context.Context) (templ.Component, error) {
	hub, list := h.app.DriveAgents(), h.app.Drives()
	shown := onComputers(hub, list)
	if len(computersOf(hub, list)) == 0 && hub.Refused == nil {
		return Computers(ComputersVM{}), nil // it is asked at every step of a job, so this costs nothing
	}
	d, err := h.load(ctx, hub, list, func(one drives.Drive) bool { _, ok := shown[one.Serial]; return ok })
	if err != nil {
		return nil, err
	}
	away, err := h.app.Away(ctx)
	if err != nil {
		return nil, err
	}
	s, err := h.app.Settings(ctx)
	if err != nil {
		return nil, err
	}
	return Computers(newComputers(d, away, s.Writing.SpoolStart.Value, h.now())), nil
}

// computer has drives, and its card is on the page.
type computer struct {
	agent *remote.AgentState // nil if it is not connected
	name  string             // as in drives.Drive.Computer
}

// has says whether a drive of the registry belongs to the computer.
func (c computer) has(d drives.Drive) bool {
	if d.Computer == "" {
		return false
	}
	if c.agent == nil {
		return d.Computer == c.name
	}
	return d.Computer == c.agent.Computer.Name || slices.ContainsFunc(c.agent.Drives, func(o remote.OfferState) bool { return o.Info.Computer == d.Computer })
}

// computersOf returns the computers with a card, those that are connected first. A computer whose
// drives are gone is not connected. The registry knows them from earlier, and the Hub the last one
// that has ended, also if it had no drive.
func computersOf(hub remote.HubState, list []drives.Drive) []computer {
	var all []computer
	connected := map[string]bool{}
	for i, a := range hub.Agents {
		connected[a.Computer.Name] = true
		for _, o := range a.Drives {
			connected[o.Info.Computer] = true
		}
		all = append(all, computer{agent: &hub.Agents[i], name: a.Computer.Name})
	}
	off := func(name string) {
		if name != "" && !connected[name] && !slices.ContainsFunc(all, func(c computer) bool { return c.agent == nil && c.name == name }) {
			all = append(all, computer{name: name})
		}
	}
	for _, d := range list {
		if d.State == drives.StateGone {
			off(d.Computer)
		}
	}
	if e := hub.Ended; e != nil {
		off(e.Computer)
	}
	return all
}

// onComputers returns the drives of the registry that are on the card of a computer, with the index of
// that computer in computersOf, by their serial numbers. Each one is on one card at most.
func onComputers(hub remote.HubState, list []drives.Drive) map[string]int {
	on := map[string]int{}
	for i, c := range computersOf(hub, list) {
		for _, d := range list {
			if _, taken := on[d.Serial]; !taken && c.has(d) {
				on[d.Serial] = i
			}
		}
	}
	return on
}

// newComputers makes the fragment, with the cards of the drives that d has.
func newComputers(d driveData, away app.Away, start string, now time.Time) ComputersVM {
	vm := ComputersVM{}
	on := onComputers(d.hub, d.list)
	var running []job.Job // for what waits in a spool
	for _, j := range d.jobs {
		if j.State == job.Running {
			running = append(running, j)
		}
	}
	for i, c := range computersOf(d.hub, d.list) {
		cards := d.cards(func(one drives.Drive) bool { at, ok := on[one.Serial]; return ok && at == i }, computersID, now)
		if c.agent != nil {
			vm.Cards = append(vm.Cards, newComputer(i, *c.agent, cards, d, running, start, now))
			continue
		}
		card := ComputerVM{ID: computersID + "-off-" + format.Count(i+1), Name: c.name, Sub: copy.ElsewhereComputer, State: copy.ElsewhereOff, Tone: ui.Bad, Drives: cards}
		since, reason, silent := "", "", false
		if e := d.hub.Ended; e != nil && e.Computer == c.name {
			since, reason, silent = format.DateTime(e.At, now), e.Reason, e.Silent
			card.Sub = copy.ElsewhereToken(e.Name)
		}
		off := copy.ElsewhereOffSince(since, reason)
		if silent {
			off += " " + copy.ElsewhereSilent
		}
		card.Text = append(card.Text, off)
		n := 0
		for _, j := range away.Jobs {
			if waitsFor(j, d.list, c.name) {
				n++
			}
		}
		if n > 0 {
			card.Text = append(card.Text, copy.ElsewhereJobsWait(format.CountOf(n, "job", "jobs"), n == 1))
		} else {
			card.Text = append(card.Text, copy.ElsewhereNoJobs)
		}
		vm.Cards = append(vm.Cards, card)
	}
	// A refusal that a connection with the same token has followed is over, such as one of a proxy
	// that was fixed since.
	if e := d.hub.Refused; e != nil && !slices.ContainsFunc(d.hub.Agents, func(a remote.AgentState) bool { return a.Name == e.Name && a.Since.After(e.At) }) {
		vm.Refused = &RefusedAgentVM{At: copy.ElsewhereRefusedAt(format.DateTime(e.At, now), e.From, e.Name), Reason: e.Reason}
	}
	return vm
}

// waitsFor says whether a job may run on a drive of a computer.
func waitsFor(j job.Job, list []drives.Drive, computer string) bool {
	serials := j.Drives
	if j.HoldsDrive && j.Drive != "" {
		serials = []string{j.Drive}
	}
	return slices.ContainsFunc(list, func(d drives.Drive) bool { return d.Computer == computer && slices.Contains(serials, d.Serial) })
}

// newComputer is a computer that is connected. cards are the drives of the registry that it has, and
// each drive that it offers gets its spool there. One that the registry does not have, because the
// jobs do not get it, has a short card of its own.
func newComputer(i int, a remote.AgentState, cards []DriveCardVM, data driveData, running []job.Job, start string, now time.Time) ComputerVM {
	list := data.list
	name := cmp.Or(a.Computer.Name, a.From)
	c := ComputerVM{ID: computersID + "-" + format.Count(i+1), Name: name, Sub: copy.ElsewhereToken(a.Name), State: copy.ElsewhereConnected, Tone: ui.Ok}
	c.Facts = []FactVM{{Label: copy.ElsewhereAddress, Value: a.From, Code: true}, {Label: copy.ElsewhereSince, Value: format.DateTime(a.Since, now)}}
	if a.Connecting {
		c.State, c.Tone = copy.ElsewhereConnecting, ui.Info
		c.Text = []string{copy.ElsewhereSaysDrives}
		c.Drives = cards
		return c
	}
	c.Facts = append(c.Facts, FactVM{Label: copy.ElsewhereVersion, Value: copy.ElsewhereVersionOf(a.Computer.Version, data.version)})
	if a.Computer.LTFS != "" {
		c.Facts = append(c.Facts, FactVM{Label: copy.ElsewhereLTFS, Value: a.Computer.LTFS})
	}
	sent := copy.ElsewhereNothingSent
	if speed := elsewhere.NetworkOf(a); speed > 0 {
		sent = copy.ElsewhereRate(format.Bytes(a.Sent), format.Rate(speed))
	}
	c.Facts = append(c.Facts, FactVM{Label: copy.ElsewhereSent, Value: sent})
	// Only the computer knows, because TLS can end at a proxy in front of tapeshelf. An older one
	// does not say, and gets no warning.
	if a.Computer.Scheme == "http" {
		c.Plain = copy.ElsewherePlain
	}
	if len(a.Drives) == 0 && len(cards) == 0 {
		c.Text = []string{copy.ElsewhereNoDrive}
	}
	for k, o := range a.Drives {
		at := slices.IndexFunc(cards, func(d DriveCardVM) bool {
			return d.Serial == o.Info.Serial && slices.ContainsFunc(list, func(d drives.Drive) bool { return d.Serial == o.Info.Serial && d.Computer == o.Info.Computer })
		})
		if at < 0 {
			cards = append(cards, DriveCardVM{
				ID: c.ID + "-drive-" + format.Count(k+1), Generation: format.Generation(o.Info.Generation), Name: strings.TrimSpace(o.Info.Vendor + " " + o.Info.Model), Serial: o.Info.Serial,
			})
			at = len(cards) - 1
		}
		card := &cards[at]
		switch {
		case o.Work != "":
			goesOn := ""
			if i := slices.IndexFunc(list, func(d drives.Drive) bool { return d.Serial == o.Info.Serial && d.Job > 0 }); i >= 0 {
				goesOn = format.Count(list[i].Job)
			}
			card.State, card.Tone, card.Note, card.Gone = copy.ElsewhereBusy, ui.Warn, copy.ElsewhereBusyIs(string(o.Work), goesOn), false
		case o.Left != "":
			card.State, card.Tone, card.Note = copy.SettingsDriveRefused, ui.Bad, o.Left
		}
		card.Spool = new(newSpool(a, o, list, running, start))
	}
	c.Drives = cards
	return c
}

func newSpool(a remote.AgentState, o remote.OfferState, list []drives.Drive, running []job.Job, start string) SpoolVM {
	var vm SpoolVM
	if o.Spool <= 0 {
		vm.Without = cmp.Or(o.Without, copy.ElsewhereNoSpoolIs)
		return vm
	}
	startsWhen := copy.WritingSpoolInTime
	if start == config.SpoolComplete {
		startsWhen = copy.WritingSpoolComplete
	}
	vm.Facts = []FactVM{{Label: copy.ElsewhereSpoolSize, Value: format.Bytes(o.Spool)}}
	i := slices.IndexFunc(running, func(j job.Job) bool { return j.Drive == o.Info.Serial && j.Spool != nil })
	if i >= 0 {
		j := running[i]
		vm.Facts = append(vm.Facts, FactVM{Label: copy.ElsewhereSpoolWaiting, Value: copy.ElsewhereWaitingFor(format.Bytes(j.Spool.Waiting), tapeOf(j))})
	}
	vm.Facts = append(vm.Facts, FactVM{Label: copy.ElsewhereSpoolStarts, Value: strings.ToLower(startsWhen[:1]) + startsWhen[1:]})
	// What the job measures is newer than what the computer has measured at its start.
	var alone, both int64
	if o.Disk != nil {
		alone, both = o.Disk.Alone, o.Disk.Both
	}
	if i >= 0 && running[i].Spool.Speed.Alone > 0 {
		alone, both = running[i].Spool.Speed.Alone, running[i].Spool.Speed.Both
	}
	if alone > 0 {
		vm.Facts = append(vm.Facts, FactVM{Label: copy.ElsewhereDiskAlone, Value: format.Rate(alone)})
	}
	if both > 0 {
		vm.Facts = append(vm.Facts, FactVM{Label: copy.ElsewhereDiskBoth, Value: format.Rate(both)})
	}
	if i < 0 {
		return vm
	}
	d := drives.Drive{DriveInfo: o.Info}
	if k := slices.IndexFunc(list, func(d drives.Drive) bool { return d.Serial == o.Info.Serial }); k >= 0 {
		d = list[k]
	}
	hub := remote.HubState{Agents: []remote.AgentState{a}}
	if m, ok := elsewhere.MeasuredOf(hub, d, running[i].ID, running[i].Spool); ok {
		if way := elsewhere.NewWay(m); way.Full != "" {
			vm.Way = &way
		}
	}
	return vm
}

// tapeOf is the tape that a job writes now, or "".
func tapeOf(j job.Job) string {
	if j.TapeIndex < 1 || j.TapeIndex > len(j.Tapes) {
		return ""
	}
	return j.Tapes[j.TapeIndex-1]
}
