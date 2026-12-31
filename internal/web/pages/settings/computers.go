package settings

import (
	"cmp"
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/remote"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/switchoff"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/elsewhere"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/fetch"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/jobs"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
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
	Power  *PowerVM // of one that is connected
	Drives []DriveCardVM
}

// PowerVM is what the card of a computer says about switching it off. After is nil if the settings
// of the computer do not allow it.
type PowerVM struct {
	Off     ui.Action // without a Label while it cannot be used
	Text    []string
	Bad     []string // what is wrong
	After   *SelectVM
	Lock    LockVM
	All     bool // another computer has the same choice
	SaveURL string
	Version string
	Saved   string
	Value   string // the choice in words, for somebody who may not change it
}

// SpoolVM is the spool of a drive in another computer, and the slowest part of the way of the files.
type SpoolVM struct {
	Facts   []FactVM // nil without a spool
	Without string   // why it has none
	Way     *elsewhere.WayVM
}

// RefusedAgentVM is the last computer that was refused.
type RefusedAgentVM struct{ At, Reason string }

func (h *DrivesHandler) computers(ctx context.Context, e entry) (templ.Component, error) {
	hub, list := h.app.DriveAgents(), h.app.Drives()
	shown := onComputers(hub, list)
	if len(computersOf(hub, list)) == 0 && hub.Refused == nil {
		return Computers(ComputersVM{}), nil // it is asked at every step of a job, so this costs nothing
	}
	d, err := h.load(ctx, hub, list, func(one drives.Drive) bool { _, ok := shown[one.Serial]; return ok })
	if err != nil {
		return nil, err
	}
	away := fetch.Get(ctx, &err, h.app.Away)
	s := fetch.Get(ctx, &err, h.app.Settings)
	if err != nil {
		return nil, err
	}
	vm := newComputers(d, away, s.Writing.SpoolStart.Value, h.now())
	h.withPower(&vm, hub, d, s, e)
	return Computers(vm), nil
}

// withPower adds to the cards of the computers that are connected what is about switching them off.
func (h *DrivesHandler) withPower(vm *ComputersVM, hub remote.HubState, d driveData, s config.Settings, e entry) {
	allow := 0
	for _, a := range hub.Agents {
		if a.Computer.Power != nil {
			allow++
		}
	}
	for i, a := range hub.Agents { // they have the first cards, in this order
		if a.Connecting {
			continue
		}
		c := &vm.Cards[i]
		c.Power = new(newPower(c.ID, c.Name, a, h.app.ComputerStatus(a.Name), d, s, e, h.now()))
		c.Power.All = allow > 1
		if p := a.Computer.Power; p != nil && p.Off {
			c.State, c.Tone = copy.PowerSwitching, ui.Info
		}
	}
}

// powerAfter are the minutes that the page offers. The API and the variable take others too.
var powerAfter = []int{0, 15, 30, 60, 120, 240}

func newPower(id, name string, a remote.AgentState, status switchoff.Status, d driveData, s config.Settings, e entry, now time.Time) PowerVM {
	var vm PowerVM
	p := a.Computer.Power
	if p == nil {
		return vm
	}
	after := s.Drives.PowerOffAfterMinutes
	vm.After, vm.Lock = newPowerAfter(id, after, e), LockVM{after.EnvVar}
	vm.Value = copy.PowerAfter + ": " + powerLabel(after.Value)
	vm.SaveURL, vm.Version, vm.Saved = routes.SettingsChange(), versionOf(s, powerPlaces), e.saved
	if p.Off {
		vm.Text = []string{copy.PowerSwitchingIs}
		return vm
	}
	if p.Failed != "" {
		vm.Bad = append(vm.Bad, copy.PowerFailed(format.At(p.FailedAt, now), p.Failed))
	}
	if p.Broken != "" {
		vm.Bad = append(vm.Bad, copy.PowerBroken(p.Broken))
		return vm
	}
	n, works := 0, int64(0)
	for _, j := range d.jobs {
		if slices.ContainsFunc(a.Drives, func(o remote.OfferState) bool { return j.Holds(o.Info.Serial) }) {
			n++
			if j.State == job.Running || j.State == job.Pausing {
				works = j.ID
			}
		}
	}
	if works != 0 { // PowerOffComputer would refuse
		vm.Text = append(vm.Text, copy.PowerJob(format.Count(works)))
		return vm
	}
	jobs := ""
	if n > 0 {
		jobs = format.CountOf(n, "job", "jobs")
	}
	vm.Off = ui.Action{Label: copy.PowerOff, Of: name, URL: routes.DriveAgentPowerOff(a.Name), Target: "#" + computersID, Confirm: copy.PowerConfirm(name, jobs, n == 1), Size: ui.Size40}
	switch {
	case status.Job != 0:
		vm.Text = append(vm.Text, copy.PowerJob(format.Count(status.Job)))
	case status.Scan:
		vm.Text = append(vm.Text, copy.PowerScan)
	case status.Busy:
		vm.Text = append(vm.Text, copy.PowerBusy)
	case !status.At.IsZero():
		vm.Text = append(vm.Text, copy.PowerLeaves(format.At(status.At, now)))
	}
	if status.Refused != "" {
		vm.Text = append(vm.Text, copy.PowerRefused(format.At(status.RefusedAt, now), status.Refused))
	}
	return vm
}

func powerLabel(minutes int) string {
	if minutes == 0 {
		return copy.PowerNever
	}
	return format.Duration(time.Duration(minutes) * time.Minute)
}

// newPowerAfter also offers a value that somebody has set elsewhere.
func newPowerAfter(id string, setting config.Setting[int], e entry) *SelectVM {
	offered := powerAfter
	if !slices.Contains(offered, setting.Value) {
		offered = slices.Sorted(slices.Values(append(slices.Clone(offered), setting.Value)))
	}
	vm := &SelectVM{ID: id + "-after", Name: fieldPowerAfter, Label: copy.PowerAfter, Error: e.wrong[fieldPowerAfter], Locked: setting.Source == config.FromEnv}
	for _, minutes := range offered {
		vm.Options = append(vm.Options, OptionVM{Value: strconv.Itoa(minutes), Label: powerLabel(minutes), Selected: minutes == setting.Value})
	}
	return vm
}

const fieldPowerAfter = "drives.poweroff_after_minutes"

var powerPlaces = map[string]place{fieldPowerAfter: {fieldPowerAfter, copy.PowerAfter}}

// Power returns the form with the choice on the cards of the computers. Its fragment is all of them.
func (h *DrivesHandler) Power() Form { return powerForm{h} }

type powerForm struct{ h *DrivesHandler }

func (powerForm) formID() string           { return computersID }
func (powerForm) places() map[string]place { return powerPlaces }

func (powerForm) changes(before config.Settings, sent url.Values) changes {
	set := changes{}
	set.number(sent, fieldPowerAfter, before.Drives.PowerOffAfterMinutes)
	return set
}

func (f powerForm) answer(ctx context.Context, _ config.Settings, e entry) (templ.Component, error) {
	return f.h.computers(ctx, e)
}

// PowerOff switches a computer off, after a question on the page.
func (h *DrivesHandler) PowerOff(w http.ResponseWriter, r *http.Request) {
	h.live.Answer(w, r, computersID, h.app.PowerOffComputer(r.Context(), r.PathValue("token")))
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
		if e := d.hub.Ended; e != nil && e.Computer == c.name {
			card.Sub = copy.ElsewhereToken(e.Name)
		}
		why, off := whyAway(d.hub, c.name, now)
		if off { // nothing is wrong
			card.State, card.Tone = copy.PowerSwitchedOff, ui.Muted
		}
		card.Text = []string{why}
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
	vm.Refused = newRefusedAgent(d.hub, now)
	return vm
}

// whyAway says why a computer is not connected, and whether tapeshelf has switched it off.
func whyAway(hub remote.HubState, name string, now time.Time) (why string, off bool) {
	if at, ok := hub.Off[name]; ok {
		return copy.PowerOffAt(format.At(at, now)), true
	}
	e := hub.Ended
	if e == nil || e.Computer != name {
		return copy.ElsewhereOffSince("", ""), false
	}
	why = copy.ElsewhereOffSince(format.DateTime(e.At, now), e.Reason)
	if e.Silent {
		why += " " + copy.ElsewhereSilent
	}
	return why, false
}

// newRefusedAgent is nil if no computer was refused. A refusal that a connection with the same token
// has followed is over, such as one of a proxy that was fixed since. One because of a token has a card of its
// own as long as the computer knocks; see elsewhere.Knocks.
func newRefusedAgent(hub remote.HubState, now time.Time) *RefusedAgentVM {
	e := hub.Refused
	if e == nil || slices.ContainsFunc(hub.Knocks, func(k remote.Knock) bool { return k.Code == e.TokenCode }) || slices.ContainsFunc(hub.Agents, func(a remote.AgentState) bool { return a.Name == e.Name && a.Since.After(e.At) }) {
		return nil
	}
	return &RefusedAgentVM{At: copy.ElsewhereRefusedAt(format.DateTime(e.At, now), e.From, e.Name), Reason: e.Reason}
}

// ComputerStates is what this page knows of the other computers, for the setup, which says it in a
// few words.
type ComputerStates struct {
	All     []ComputerState
	Refused *RefusedAgentVM
}

// ComputerState is one computer.
type ComputerState struct {
	Name string
	// Agent is nil if the computer is not connected. Then Away says why, and Off that tapeshelf has
	// switched it off.
	Agent *remote.AgentState
	Away  string
	Off   bool
}

// StatesOf returns the computers that have a card on this page, in the same order. list is that of the
// registry.
func StatesOf(hub remote.HubState, list []drives.Drive, now time.Time) ComputerStates {
	s := ComputerStates{Refused: newRefusedAgent(hub, now)}
	for _, c := range computersOf(hub, list) {
		if c.agent != nil {
			s.All = append(s.All, ComputerState{Name: cmp.Or(c.name, c.agent.From), Agent: c.agent})
			continue
		}
		why, off := whyAway(hub, c.name, now)
		s.All = append(s.All, ComputerState{Name: c.name, Away: why, Off: off})
	}
	return s
}

// WithoutDrive returns the names of the computers that are connected and offer no drive.
func (s ComputerStates) WithoutDrive() (names []string) {
	for _, c := range s.All {
		if c.Agent != nil && !c.Agent.Connecting && len(c.Agent.Drives) == 0 {
			names = append(names, c.Name)
		}
	}
	return names
}

// Offered says whether a computer that is connected has a drive, also one that the jobs do not get yet.
func (s ComputerStates) Offered() bool {
	return slices.ContainsFunc(s.All, func(c ComputerState) bool { return c.Agent != nil && len(c.Agent.Drives) > 0 })
}

// IsAway says whether a computer is known and not connected.
func (s ComputerStates) IsAway(name string) bool {
	return slices.ContainsFunc(s.All, func(c ComputerState) bool { return c.Agent == nil && c.Name == name })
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
				DriveVM: jobs.DriveVM{Name: format.DriveName(drives.Drive{DriveInfo: o.Info}, nil)}, ID: c.ID + "-drive-" + format.Count(k+1), Serial: o.Info.Serial,
			})
			at = len(cards) - 1
		}
		card := &cards[at]
		switch {
		case o.Work == remote.PoweringOff:
			card.State, card.Tone, card.Note, card.Gone = copy.PowerSwitching, ui.Info, "", false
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
