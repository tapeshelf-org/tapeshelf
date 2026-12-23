package settings

import (
	"slices"
	"strings"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// MountsVM is the table of the mounts.
type MountsVM struct {
	ID     string // of the fragment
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

// NewMounts describes what is mounted. fragment is the one that shows it.
func NewMounts(s app.Storage, fragment string) MountsVM {
	vm := MountsVM{ID: fragment, Check: ui.Action{Label: copy.SetupMountsAgain, URL: routes.StorageCheck(), Target: "#" + fragment}}
	staging := StagingWorks(s)
	if len(s.Mounts) > 0 {
		vm.Found = copy.SetupMountsFound(format.Count(len(s.Mounts))) + " · " + MountKinds(s.Mounts) + " · " + copy.SetupMountsRead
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

// MountKinds counts the mounts of each kind: "4 network, 2 local".
func MountKinds(mounts []storage.Mount) string {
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
		vm.Source = strings.TrimPrefix(vm.Source+" · "+copy.SetupMountSubvolume(m.Subvolume), " · ")
	case m.SourcePath != "" && m.SourcePath != "/":
		vm.Source = strings.TrimPrefix(vm.Source+" · "+m.SourcePath, " · ")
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

// StagingWorks reports whether files can go through the staging folder.
func StagingWorks(s app.Storage) bool {
	return slices.ContainsFunc(s.Own, func(o storage.OwnFolder) bool {
		return o.Use == storage.StagingFolder && o.State == storage.Available
	})
}
