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
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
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

// ComputerVM is one computer.
type ComputerVM struct {
	ID, Name, Sub string
	State         string
	Tone          ui.Tone
	Facts         []FactVM
	Text          []string // of one that is not connected
	// Plain warns that it connects without TLS, or is "".
	Plain  string
	Drives []OfferVM
}

// OfferVM is a drive of a connected computer.
type OfferVM struct {
	Generation, Name, Serial string
	State                    string // "" if it works
	Tone                     ui.Tone
	Note                     string
	Spool                    []FactVM // its spool, or nil without one
	NoSpool                  string   // why it has none
	Way                      *elsewhere.WayVM
}

// RefusedAgentVM is the last computer that was refused.
type RefusedAgentVM struct{ At, Reason string }

func (h *DrivesHandler) computers(ctx context.Context) (templ.Component, error) {
	away, err := h.app.Away(ctx)
	if err != nil {
		return nil, err
	}
	page, err := h.app.Jobs(ctx, []job.State{job.Running}, paging.Request{Limit: paging.MaxLimit})
	if err != nil {
		return nil, err
	}
	s, err := h.app.Settings(ctx)
	if err != nil {
		return nil, err
	}
	return Computers(newComputers(h.app.DriveAgents(), h.app.Drives(), away, page.Items, s.Writing.SpoolStart.Value, h.now())), nil
}

// newComputers makes the fragment. running are the jobs that run now, for what waits in a spool.
func newComputers(hub remote.HubState, list []drives.Drive, away app.Away, running []job.Job, start string, now time.Time) ComputersVM {
	vm := ComputersVM{}
	connected := map[string]bool{}
	for i, a := range hub.Agents {
		connected[a.Computer.Name] = true
		vm.Cards = append(vm.Cards, newComputer(i, a, list, running, start, now))
	}
	// A computer whose drives are gone is not connected. The registry knows them from earlier, and
	// the Hub the last one that has ended, also if it had no drive.
	var off []string
	for _, d := range list {
		if d.Computer != "" && d.State == drives.StateGone && !connected[d.Computer] && !slices.Contains(off, d.Computer) {
			off = append(off, d.Computer)
		}
	}
	if e := hub.Ended; e != nil && e.Computer != "" && !connected[e.Computer] && !slices.Contains(off, e.Computer) {
		off = append(off, e.Computer)
	}
	for i, name := range off {
		c := ComputerVM{ID: computersID + "-off-" + format.Count(i+1), Name: name, Sub: copy.ElsewhereComputer, State: copy.ElsewhereOff, Tone: ui.Bad}
		since, reason := "", ""
		if e := hub.Ended; e != nil && e.Computer == name {
			since, reason = format.DateTime(e.At, now), e.Reason
			c.Sub = copy.ElsewhereToken(e.Name)
		}
		c.Text = append(c.Text, copy.ElsewhereOffSince(since, reason))
		n := 0
		for _, j := range away.Jobs {
			if waitsFor(j, list, name) {
				n++
			}
		}
		if n > 0 {
			c.Text = append(c.Text, copy.ElsewhereJobsWait(format.CountOf(n, "job", "jobs"), n == 1))
		} else {
			c.Text = append(c.Text, copy.ElsewhereNoJobs)
		}
		vm.Cards = append(vm.Cards, c)
	}
	// A refusal that a connection with the same token has followed is over, such as one of a proxy
	// that was fixed since.
	if e := hub.Refused; e != nil && !slices.ContainsFunc(hub.Agents, func(a remote.AgentState) bool { return a.Name == e.Name && a.Since.After(e.At) }) {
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

func newComputer(i int, a remote.AgentState, list []drives.Drive, running []job.Job, start string, now time.Time) ComputerVM {
	name := cmp.Or(a.Computer.Name, a.From)
	c := ComputerVM{ID: computersID + "-" + format.Count(i+1), Name: name, Sub: copy.ElsewhereToken(a.Name), State: copy.ElsewhereConnected, Tone: ui.Ok}
	c.Facts = []FactVM{{Label: copy.ElsewhereAddress, Value: a.From, Code: true}, {Label: copy.ElsewhereSince, Value: format.DateTime(a.Since, now)}}
	if a.Connecting {
		c.State, c.Tone = copy.ElsewhereConnecting, ui.Info
		c.Text = []string{copy.ElsewhereSaysDrives}
		return c
	}
	c.Facts = append(c.Facts, FactVM{Label: copy.ElsewhereVersion, Value: a.Computer.Version})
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
	if len(a.Drives) == 0 {
		c.Text = []string{copy.ElsewhereNoDrive}
	}
	for _, o := range a.Drives {
		c.Drives = append(c.Drives, newOffer(a, o, list, running, start))
	}
	return c
}

func newOffer(a remote.AgentState, o remote.OfferState, list []drives.Drive, running []job.Job, start string) OfferVM {
	vm := OfferVM{Generation: format.Generation(o.Info.Generation), Name: strings.TrimSpace(o.Info.Vendor + " " + o.Info.Model), Serial: o.Info.Serial}
	switch {
	case o.Work != "":
		vm.State, vm.Tone, vm.Note = copy.ElsewhereBusy, ui.Warn, copy.ElsewhereBusyIs(copy.ElsewhereWork(string(o.Work)))
	case o.Left != "":
		vm.State, vm.Tone, vm.Note = copy.SettingsDriveRefused, ui.Bad, o.Left
	}
	if o.Spool <= 0 {
		vm.NoSpool = cmp.Or(o.Without, copy.ElsewhereNoSpoolIs)
		return vm
	}
	startsWhen := copy.WritingSpoolInTime
	if start == config.SpoolComplete {
		startsWhen = copy.WritingSpoolComplete
	}
	vm.Spool = []FactVM{{Label: copy.ElsewhereSpoolSize, Value: format.Bytes(o.Spool)}}
	i := slices.IndexFunc(running, func(j job.Job) bool { return j.Drive == o.Info.Serial && j.Spool != nil })
	if i >= 0 {
		j := running[i]
		vm.Spool = append(vm.Spool, FactVM{Label: copy.ElsewhereSpoolWaiting, Value: copy.ElsewhereWaitingFor(format.Bytes(j.Spool.Waiting), tapeOf(j))})
	}
	vm.Spool = append(vm.Spool, FactVM{Label: copy.ElsewhereSpoolStarts, Value: strings.ToLower(startsWhen[:1]) + startsWhen[1:]})
	// What the job measures is newer than what the computer has measured at its start.
	var alone, both int64
	if o.Disk != nil {
		alone, both = o.Disk.Alone, o.Disk.Both
	}
	if i >= 0 && running[i].Spool.Speed.Alone > 0 {
		alone, both = running[i].Spool.Speed.Alone, running[i].Spool.Speed.Both
	}
	if alone > 0 {
		vm.Spool = append(vm.Spool, FactVM{Label: copy.ElsewhereDiskAlone, Value: format.Rate(alone)})
	}
	if both > 0 {
		vm.Spool = append(vm.Spool, FactVM{Label: copy.ElsewhereDiskBoth, Value: format.Rate(both)})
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
