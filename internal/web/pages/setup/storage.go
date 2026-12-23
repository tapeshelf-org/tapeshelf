package setup

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/buffer"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/remote"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/collections"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/settings"
	"github.com/tapeshelf-org/tapeshelf/internal/web/render"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// StorageApp is what the step Storage needs.
type StorageApp interface {
	Storage(ctx context.Context) (app.Storage, error)
	CheckStorage(ctx context.Context) (app.Storage, error)
	Buffer(ctx context.Context) (app.Buffer, error)
	DriveAgents() remote.HubState
}

var _ StorageApp = (*app.App)(nil)

// The fragments of the step Storage. The names are also the ids of their elements.
const (
	mountsID = "setup-storage-mounts"
	notesID  = "setup-storage-notes"
)

// StorageHandler has the second step.
type StorageHandler struct {
	render render.Renderer
	live   *sse.Live
	app    StorageApp
	now    func() time.Time
}

// NewStorage registers the fragments of the step Storage. What they say about a speed
// depends on the drive.
func NewStorage(rd render.Renderer, live *sse.Live, a StorageApp, now func() time.Time) *StorageHandler {
	h := &StorageHandler{render: rd, live: live, app: a, now: now}
	live.Add(mountsID, access.Read, h.mounts, events.SetupUpdated{}, events.DriveUpdated{})
	live.Add(notesID, access.Read, h.notes, events.SetupUpdated{}, events.DriveUpdated{})
	return h
}

func (h *StorageHandler) Page(w http.ResponseWriter, r *http.Request) {
	p := h.live.Page(r)
	vm := StoragePageVM{Mounts: p.Fragment(mountsID), Notes: p.Fragment(notesID)}
	vm.Shell = shell(p, copy.SetupStorage, layout.StepStorage)
	h.render.OK(w, r, StoragePage(vm))
}

// Check measures the mounts again. It returns at once, and the events bring the speeds.
func (h *StorageHandler) Check(w http.ResponseWriter, r *http.Request) {
	_, err := h.app.CheckStorage(r.Context())
	h.live.Answer(w, r, mountsID, err)
}

func (h *StorageHandler) mounts(ctx context.Context) (templ.Component, error) {
	s, err := h.app.Storage(ctx)
	if err != nil {
		return nil, err
	}
	return Mounts(newMounts(s)), nil
}

func (h *StorageHandler) notes(ctx context.Context) (templ.Component, error) {
	s, err := h.app.Storage(ctx)
	if err != nil {
		return nil, err
	}
	b, err := h.app.Buffer(ctx)
	if err != nil {
		return nil, err
	}
	return StorageNotes(newStorageNotes(s, b.Sources, settings.StatesOf(h.app.DriveAgents(), s.Drives, h.now()))), nil
}

// StoragePageVM has the fragments, which load themselves.
type StoragePageVM struct {
	Shell         layout.SetupVM
	Mounts, Notes templ.Component
}

// MountsVM is the table of the mounts.
type MountsVM struct {
	Status string // read out by screen readers
	Found  string // how many of each kind
	Check  ui.Action
	Rows   []MountVM
}

type MountVM struct {
	Path       string
	Kind       string
	KindTone   ui.Tone
	Filesystem string
	Source     string
	// Writable is a problem only if Warn is set: tapeshelf writes its backup somewhere.
	Writable, Warn bool
	Lost           bool // does not answer
	Speed          string
	HasBar         bool
	Pct            int
	Fill           ui.Fill
	BarLabel       string
	Frozen         bool
	Freeze         string
}

// StorageNotesVM says what the mounts mean, and how tapeshelf's own folders are.
type StorageNotesVM struct {
	Plain  string // in place of Advice if there is nothing to say
	Advice []AdviceVM
	Own    []OwnVM
}

// AdviceVM is in a Box with a Dot, or in one that warns.
type AdviceVM struct {
	Box         ui.BoxKind
	Fill        ui.Fill
	Title, Text string
	Link        ui.Link
	Action      *ui.Action // nil for none
}

type OwnVM struct {
	Tone       ui.Tone
	Path, What string // Path is a title in words if Plain is set
	Plain      bool
	Text       string
	Link       ui.Link
}

func newMounts(s app.Storage) MountsVM {
	vm := MountsVM{Check: ui.Action{Label: copy.SetupMountsAgain, URL: routes.StorageCheck(), Target: "#" + mountsID}}
	staging := stagingWorks(s)
	if len(s.Mounts) > 0 {
		vm.Found = copy.SetupMountsFound(format.Count(len(s.Mounts))) + " · " + mountKinds(s.Mounts) + " · " + copy.SetupMountsRead
		if s.Limits.DriveBytesPerSecond > 0 {
			vm.Found += " · " + copy.SetupMountsBar(format.Rate(s.Limits.DriveBytesPerSecond))
		}
		vm.Status = copy.SetupMountsChecked
	}
	if measuring(s.Mounts) {
		vm.Check.Label, vm.Check.Busy, vm.Status = copy.SetupMountsBusy, true, copy.SetupMountsChecking
	}
	for _, m := range s.Mounts {
		vm.Rows = append(vm.Rows, newMount(m, staging, s.Limits.DriveBytesPerSecond))
	}
	return vm
}

// mountKinds counts the mounts of each kind: "4 network, 2 local".
func mountKinds(mounts []storage.Mount) string {
	var kinds []string
	for _, kind := range []storage.Kind{storage.Network, storage.Local, storage.Cloud} {
		n := 0
		for _, m := range mounts {
			if m.Kind == kind {
				n++
			}
		}
		if n > 0 {
			kinds = append(kinds, copy.SetupMountsOf(format.Count(n), kind))
		}
	}
	return strings.Join(kinds, ", ")
}

func measuring(mounts []storage.Mount) bool {
	return slices.ContainsFunc(mounts, func(m storage.Mount) bool {
		return m.Speed.State == storage.Waiting || m.Speed.State == storage.Measuring
	})
}

// newMount compares the speed with that of the drive, which is a full bar. Without a drive there is
// nothing to compare it with, and no bar.
func newMount(m storage.Mount, staging bool, drive int64) MountVM {
	vm := MountVM{
		Path: m.Path, Kind: copy.SetupMountKind(m.Kind), Filesystem: m.Filesystem, Source: m.Source,
		Writable: !m.ReadOnly, Warn: slices.Contains(m.Advice, storage.Writable), Lost: m.State == storage.Unreachable,
	}
	switch m.Kind {
	case storage.Network:
		vm.KindTone = ui.Info
	case storage.Cloud:
		vm.KindTone = ui.Violet
	default:
		vm.KindTone = ui.Ok
	}
	switch {
	case m.Subvolume != "":
		vm.Source = joined(vm.Source, copy.SetupMountSubvolume(m.Subvolume))
	case m.SourcePath != "" && m.SourcePath != "/":
		vm.Source = joined(vm.Source, m.SourcePath)
	}

	throughStaging := slices.Contains(m.Advice, storage.ThroughStaging)
	switch m.Speed.State {
	case storage.Measured:
		vm.Speed, vm.HasBar = format.Rate(m.Speed.BytesPerSecond), drive > 0
		vm.Pct, vm.BarLabel = format.Percent(m.Speed.BytesPerSecond, drive), copy.SetupMountSpeedOf(m.Path)
		switch {
		case throughStaging:
			vm.Fill = ui.FillRed
		case slices.Contains(m.Advice, storage.SlowerThanDrive):
			vm.Fill = ui.FillAccent
		default:
			vm.Fill = ui.FillGreen
		}
	case storage.Waiting:
		vm.Speed = copy.SetupMountWaiting
	case storage.Measuring:
		vm.Speed = copy.SetupMountMeasuring
	case storage.TooLittleData:
		vm.Speed = copy.SetupMountTooLittle
	case storage.Failed:
		vm.Speed = copy.SetupMountFailed
	default:
		vm.Speed = copy.SetupMountNotMeasured
	}
	switch {
	case m.Freeze != "":
		vm.Frozen, vm.Freeze = true, copy.SetupMountSnapshot(m.Freeze)
	case throughStaging && staging:
		vm.Freeze = copy.SetupMountStaged
	default:
		vm.Freeze = copy.SetupMountChecked
	}
	if vm.Lost {
		vm.Speed, vm.HasBar, vm.Frozen, vm.Freeze = copy.SetupMountUnknown, false, false, copy.SetupMountUnknown
	}
	return vm
}

// stagingWorks reports whether files can go through the staging folder.
func stagingWorks(s app.Storage) bool {
	return slices.ContainsFunc(s.Own, func(o storage.OwnFolder) bool {
		return o.Use == storage.StagingFolder && o.State == storage.Available
	})
}

func newStorageNotes(s app.Storage, sources []buffer.Source, there settings.ComputerStates) StorageNotesVM {
	vm := StorageNotesVM{Advice: append(needBuffer(sources), newAdvice(s, sources)...), Own: newOwn(s, there)}
	if len(vm.Advice) > 0 {
		return vm
	}
	switch {
	case len(s.Mounts) == 0:
		vm.Plain = copy.SetupAdviceNone
	case slices.ContainsFunc(s.Mounts, func(m storage.Mount) bool { return m.Speed.BytesPerSecond == 0 }):
		vm.Plain = copy.SetupAdviceWait
	default:
		vm.Plain = copy.SetupAdviceFine
	}
	return vm
}

// newAdvice says everything once, however many mounts it is about. What is wrong comes
// first.
func newAdvice(s app.Storage, sources []buffer.Source) []AdviceVM {
	var all []AdviceVM
	which := func(is func(storage.Mount) bool) []storage.Mount {
		return slices.DeleteFunc(slices.Clone(s.Mounts), func(m storage.Mount) bool { return !is(m) })
	}
	if lost := which(func(m storage.Mount) bool { return m.State == storage.Unreachable }); len(lost) > 0 {
		what := copy.SetupAdviceLost
		if len(lost) > 1 {
			what = copy.SetupAdviceLostAll
		}
		all = append(all, AdviceVM{Box: ui.BoxBad, Title: nameFolders(lost) + " " + what, Text: copy.SetupAdviceLostHow})
	}
	// A folder that is lost has one problem, and the advice below would only hide it.
	here := func(is func(storage.Mount) bool) []storage.Mount {
		return which(func(m storage.Mount) bool { return m.State != storage.Unreachable && is(m) })
	}
	if broken := here(func(m storage.Mount) bool { return m.Speed.State == storage.Failed }); len(broken) > 0 {
		all = append(all, AdviceVM{Box: ui.BoxBad, Title: nameFolders(broken) + " " + copy.SetupAdviceBroken, Text: copy.SetupAdviceBrokenH})
	}
	for _, m := range here(func(m storage.Mount) bool { return slices.Contains(m.Advice, storage.HasBackups) }) {
		facts := factsOf(s)
		facts.Folder, facts.Backups = m.BackupsAt, s.Limits.BackupDir
		title, text := copy.StorageAdvice(storage.HasBackups, facts)
		all = append(all, AdviceVM{Box: ui.BoxWarn, Title: title, Text: text, Action: collections.LeaveOutBtn(m.BackupsAt, notesID)})
	}
	for _, a := range []struct {
		advice storage.Advice
		box    ui.BoxKind
		fill   ui.Fill
	}{
		{storage.SlowerThanDrive, "", ui.FillAccent},
		{storage.CannotFreeze, "", ui.FillBlue},
		{storage.ThroughStaging, "", ui.FillViolet},
		{storage.Writable, ui.BoxWarn, ""},
	} {
		about := here(func(m storage.Mount) bool {
			return slices.Contains(m.Advice, a.advice) && !(a.advice == storage.ThroughStaging && needsBuffer(m.Path, sources))
		})
		if len(about) == 0 {
			continue
		}
		least, most := speeds(about)
		facts := factsOf(s)
		facts.Folder, facts.Several, facts.Speed = nameFolders(about), len(about) > 1, format.Rate(least)
		if fast := format.Rate(most); fast != facts.Speed {
			facts.Speed = copy.SetupSpeedBetween(facts.Speed, fast)
		}
		vm := AdviceVM{Box: a.box, Fill: a.fill}
		vm.Title, vm.Text = copy.StorageAdvice(a.advice, facts)
		switch {
		case a.advice == storage.SlowerThanDrive && s.Limits.TapeBytes > 0:
			slow, fast := format.About(atSpeed(s.Limits.TapeBytes, least)), format.About(atSpeed(s.Limits.TapeBytes, s.Limits.DriveBytesPerSecond))
			if slow != fast {
				vm.Text += " " + copy.SetupAdviceTape(slow, fast)
			}
		case a.advice == storage.ThroughStaging && !stagingWorks(s):
			vm.Text = copy.SetupOwnNoStaging
		}
		all = append(all, vm)
	}
	return all
}

// needsBuffer says whether needBuffer has something about a mount.
func needsBuffer(path string, sources []buffer.Source) bool {
	return slices.ContainsFunc(sources, func(s buffer.Source) bool { return s.Path == path && s.State == buffer.Expected && s.Proposal.Worth })
}

// needBuffer names every mount that would stop the tape, before the first one is written.
func needBuffer(sources []buffer.Source) (all []AdviceVM) {
	for _, s := range sources {
		if !needsBuffer(s.Path, sources) {
			continue
		}
		p := s.Proposal
		all = append(all, AdviceVM{
			Box: ui.BoxWarn, Title: copy.SetupAdviceBuffer(s.Path),
			Text: copy.SetupAdviceBufferIs(format.Rate(s.Speed), format.Rate(p.DiskSpeed), format.Generation(p.Tape.Generation), format.CountOf(p.Without.Stops, "time", "times")),
			Link: ui.Link{Label: copy.SetupAdviceBufferDo, Href: routes.SettingsBuffer()},
		})
	}
	return all
}

func speeds(mounts []storage.Mount) (least, most int64) {
	least = mounts[0].Speed.BytesPerSecond
	for _, m := range mounts {
		least, most = min(least, m.Speed.BytesPerSecond), max(most, m.Speed.BytesPerSecond)
	}
	return least, most
}

// nameFolders is for the beginning of a sentence. It counts three folders or more.
func nameFolders(mounts []storage.Mount) string {
	if len(mounts) <= 2 {
		var paths []string
		for _, m := range mounts {
			paths = append(paths, m.Path)
		}
		return strings.Join(paths, " and ")
	}
	kind := mounts[0].Kind
	if slices.ContainsFunc(mounts, func(m storage.Mount) bool { return m.Kind != kind }) {
		kind = ""
	}
	return copy.SetupFoldersOf(format.Count(len(mounts)), kind)
}

// factsOf has what is the same in every advice.
func factsOf(s app.Storage) copy.StorageFacts {
	facts := copy.StorageFacts{Drive: format.Rate(s.Limits.DriveBytesPerSecond), Tape: format.Bytes(s.Limits.TapeBytes)}
	if s.Limits.StageBelow > 0 {
		facts.Least = format.Rate(s.Limits.StageBelow)
	}
	for _, o := range s.Own {
		if o.Use == storage.StagingFolder {
			facts.Staging, facts.Free = o.Path, format.Bytes(o.FreeBytes)
		}
	}
	return facts
}

func newOwn(s app.Storage, there settings.ComputerStates) []OwnVM {
	var all []OwnVM
	for _, o := range s.Own {
		all = append(all, newOwnFolder(o, s))
	}
	drivesHere := slices.DeleteFunc(slices.Clone(s.Drives), func(d drives.Drive) bool { return d.State == drives.StateGone })
	for _, d := range drivesHere {
		vm := OwnVM{Tone: ui.Ok, Path: d.Device, What: copy.SetupOwnDrive, Text: modelOf(d) + " " + copy.SetupOwnPassed}
		if d.Computer != "" {
			vm.Text = modelOf(d) + " " + copy.SetupOwnIn + " " + d.Computer + "."
		}
		if d.Simulated {
			vm.Text = modelOf(d) + ", " + copy.SetupOwnSimulated
		}
		all = append(all, vm)
	}
	if len(drivesHere) == 0 {
		vm := OwnVM{
			Tone: ui.Warn, Path: copy.SetupOwnNoDrive, Plain: true, Text: copy.SetupOwnNoDriveIs,
			Link: ui.Link{Label: copy.SetupOwnCheck, Href: routes.Setup()},
		}
		if names := there.WithoutDrive(); len(names) > 0 {
			vm.Text = copy.SetupDriveNoneIn(copy.ElsewhereJoin(names), len(names) > 1)
		} else if i := slices.IndexFunc(s.Drives, func(d drives.Drive) bool { return there.IsAway(d.Computer) }); i >= 0 {
			vm.Text = copy.SetupDriveGoneWith(s.Drives[i].Computer)
		}
		all = append(all, vm)
	}
	return all
}

func newOwnFolder(o storage.OwnFolder, s app.Storage) OwnVM {
	vm := OwnVM{Tone: ui.Ok, Path: o.Path, What: copy.SetupOwnData}
	if o.Use == storage.StagingFolder {
		vm.What = copy.SetupOwnStaging
	}
	switch o.State {
	case storage.Available:
	case storage.Missing:
		vm.Text = copy.SetupOwnMissing + " " + copy.SetupOwnAddLine
	case storage.ReadOnly:
		vm.Text = copy.SetupOwnReadOnly
	default:
		vm.Text = copy.SetupOwnLost
	}
	if o.State != storage.Available {
		vm.Tone = ui.Bad
		if o.Use == storage.StagingFolder {
			vm.Tone = ui.Warn // everything else works without it
			vm.Text += " " + copy.SetupOwnNoStaging
		}
		return vm
	}
	vm.Text = copy.SetupOwnFree(o.Kind, format.Bytes(o.FreeBytes))
	switch {
	case slices.Contains(o.Advice, storage.TooSmallForTape):
		_, text := copy.StorageAdvice(storage.TooSmallForTape, factsOf(s))
		vm.Tone = ui.Warn
		vm.Text += " " + text
	case o.Use == storage.StagingFolder && s.Limits.TapeBytes > 0:
		vm.Text += " " + copy.SetupOwnEnough(format.Generation(largest(s.Drives)), format.Bytes(s.Limits.TapeBytes))
	case o.Use == storage.DataFolder:
		vm.Text += " " + copy.SetupOwnDataBack
	}
	return vm
}

// largest is the generation whose tapes have the most room, as in storage.Limits.
func largest(list []drives.Drive) tape.Generation {
	var g tape.Generation
	for _, d := range list {
		if d.State != drives.StateGone {
			g = max(g, d.Generation)
		}
	}
	return g
}
