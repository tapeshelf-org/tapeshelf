// Package elsewhere is about a tape drive in another computer, see docs/drive-agent.md: the card
// that asks to switch that computer on, which Overview and Jobs have as a fragment, and what the
// spool of such a drive says about the way of the files, which Jobs and Settings › Drives show.
package elsewhere

import (
	"context"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/buffer"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/remote"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
)

// App is what the card needs.
type App interface {
	Away(ctx context.Context) (app.Away, error)
}

// Add registers the card as a fragment of a page, which is hidden as long as no job waits for such
// a computer. Each page has an id of its own for it, such as "jobs-away". now is time.Now, except in
// tests.
func Add(live *sse.Live, id string, a App, now func() time.Time) {
	live.Add(id, access.Read, func(ctx context.Context) (templ.Component, error) {
		away, err := a.Away(ctx)
		return Card(NewCard(id, away, now())), err
	}, events.DriveUpdated{}, events.JobUpdated{}, events.QueueChanged{})
}

// CardVM is the card. It is hidden without a Title.
type CardVM struct {
	ID          string
	Title, Text string
}

// NewCard makes the card from app.Away.
func NewCard(id string, away app.Away, now time.Time) CardVM {
	vm := CardVM{ID: id}
	if len(away.Jobs) == 0 {
		return vm
	}
	vm.Title = copy.ElsewhereWait(format.CountOf(len(away.Jobs), "job", "jobs"), len(away.Jobs) == 1)
	why, takes := "", ""
	switch {
	case away.Off:
		why = copy.ElsewhereAwayOff(format.At(away.Since, now))
	case !away.Since.IsZero():
		why = copy.ElsewhereAwaySince(format.DateTime(away.Since, now))
	}
	if away.Time > 0 {
		takes = format.About(away.Time)
	}
	vm.Text = copy.ElsewhereWhere(copy.ElsewhereJoin(away.Computers), why, takes)
	return vm
}

// WayVM is what was measured on the way of the files to a drive with a spool, and what it means for
// a full tape. It is empty when something that it needs is not measured.
type WayVM struct {
	Slowest string // which part it is
	Means   string // and what follows from it
	Parts   []PartVM
	Full    string // a full tape with this spool
	Advice  string // what would change that, or ""
	Stopped string // in the job that runs, or ""
}

// PartVM is a row of the table.
type PartVM struct {
	Name, Speed, Note string
	Slowest           bool
}

// Measured is what the way needs from the main program and the computer with the drive.
type Measured struct {
	Computer string
	// Spool is the size of the spool, and Network the speed of the network to the computer; see
	// remote.AgentState.
	Spool, Network int64
	Speed          tape.SpoolSpeed
	Generation     tape.Generation
	// Job is the job that writes, and Stops how often its tape has stopped so far.
	Job   int64
	Stops int
}

// NetworkOf is the speed of the network to a computer, or 0 if nothing has been sent yet.
func NetworkOf(a remote.AgentState) int64 {
	if a.Sent <= 0 || a.Took <= 0 {
		return 0
	}
	return int64(float64(a.Sent) / a.Took.Seconds())
}

// SpoolOf finds what the computer says of the spool of a drive: its size and the speed of its disk,
// from before a job has measured it.
func SpoolOf(s remote.HubState, serial string) (computer remote.AgentState, offer remote.OfferState, ok bool) {
	for _, a := range s.Agents {
		for _, o := range a.Drives {
			if o.Info.Serial == serial {
				return a, o, true
			}
		}
	}
	return remote.AgentState{}, remote.OfferState{}, false
}

// MeasuredOf gathers what was measured for a job that writes to a drive with a spool.
func MeasuredOf(s remote.HubState, d drives.Drive, job int64, spool *tape.SpoolState) (Measured, bool) {
	computer, offer, ok := SpoolOf(s, d.Serial)
	if !ok || spool == nil {
		return Measured{}, false
	}
	m := Measured{
		Computer: computer.Computer.Name, Spool: max(offer.Spool, spool.Room), Network: NetworkOf(computer), Speed: spool.Speed,
		Generation: d.Generation, Job: job, Stops: spool.Stops,
	}
	if m.Speed.Alone == 0 && m.Speed.Both == 0 && offer.Disk != nil {
		m.Speed.Alone, m.Speed.Both = offer.Disk.Alone, offer.Disk.Both
	}
	if d.Loaded != nil && d.Loaded.Cartridge.Generation > 0 {
		m.Generation = d.Loaded.Cartridge.Generation
	}
	return m, true
}

// NewWay says which part of the way is the slowest, with the calculation of package buffer, as the
// page about the buffer does.
func NewWay(m Measured) WayVM {
	w := buffer.Way{Generation: m.Generation, Spool: m.Spool, Arrive: m.Speed.Source, Network: m.Network, Alone: m.Speed.Alone, Both: m.Speed.Both, Turns: m.Speed.Turns}
	advice, ok := w.Advise()
	if !ok {
		return WayVM{}
	}
	generation, fastest := format.Generation(m.Generation), format.Rate(advice.To)
	vm := WayVM{}
	network := PartVM{Name: copy.ElsewhereNetwork, Speed: format.Rate(m.Network), Note: copy.ElsewhereTo(m.Computer)}
	nas := PartVM{Name: copy.ElsewhereNAS, Speed: format.Rate(m.Speed.Source), Note: copy.ElsewhereNASGaps}
	disk := PartVM{Name: copy.ElsewhereDisk, Speed: format.Rate(m.Speed.Both), Note: copy.ElsewhereDiskBothIs}
	if m.Speed.Turns || m.Speed.Both == 0 {
		disk.Speed, disk.Note = format.Rate(m.Speed.Alone), copy.ElsewhereDiskTurns
	}
	drive := PartVM{Name: copy.ElsewhereDrive, Speed: copy.ElsewhereBetween(format.Rate(advice.From), fastest), Note: copy.ElsewhereDataSheet(generation)}
	switch advice.Slowest {
	case buffer.PartNetwork:
		network.Slowest, network.Note = true, network.Note+", "+copy.ElsewhereIsSlowest
		nas.Speed, nas.Note = copy.ElsewhereAtLeast(format.Rate(m.Speed.Source)), copy.ElsewhereNASAsFast
		vm.Slowest, vm.Means = copy.ElsewhereSlowest(copy.ElsewhereNetwork), copy.ElsewhereArrive(format.Rate(m.Speed.Source), fastest)
	case buffer.PartSource:
		nas.Slowest, nas.Note = true, nas.Note+", "+copy.ElsewhereIsSlowest
		vm.Slowest, vm.Means = copy.ElsewhereSlowest(copy.ElsewhereNAS), copy.ElsewhereArrive(format.Rate(m.Speed.Source), fastest)
	case buffer.PartDisk:
		disk.Slowest, disk.Note = true, disk.Note+", "+copy.ElsewhereIsSlowest
		vm.Slowest, vm.Means = copy.ElsewhereSlowest(copy.ElsewhereDisk), copy.ElsewhereDiskSlow(disk.Speed, fastest)
	case buffer.PartDrive:
		drive.Slowest = true
		vm.Slowest, vm.Means = copy.ElsewhereSlowest(copy.ElsewhereDrive), copy.ElsewhereDriveRuns
	}
	// The network and what is at the computer with the drive first, then the NAS, as on the mockup.
	vm.Parts = []PartVM{network, disk, drive, nas}
	stops := ""
	if advice.Full.Stops > 0 {
		stops = aboutTimes(advice.Full.Stops)
	}
	vm.Full = copy.ElsewhereFull(generation, format.About(advice.Full.Time), stops, format.Bytes(m.Spool))
	switch {
	case advice.Useless:
		vm.Advice = copy.ElsewhereUseless(format.Rate(m.Speed.Alone), format.Rate(advice.From))
	case advice.Size > 0:
		vm.Advice = copy.ElsewhereLarger(format.Bytes(advice.Size), aboutTimes(advice.With.Stops))
	case advice.Full.Stops > 0:
		vm.Advice = copy.ElsewhereLittle
	}
	if m.Job > 0 {
		vm.Stopped = copy.ElsewhereStopped(format.Count(m.Job), format.CountOf(m.Stops, "time", "times"))
	}
	return vm
}

func aboutTimes(n int) string { return format.CountOf(n, "time", "times") }
