package fixture

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// The pages of the setup. In the fresh install they show the household as it was one
// evening earlier, as FirstPlan does: no job has begun, and the drive is free.

// version is that of tapeshelf in the mockups, also on another computer.
const version = "1.0.0"

// Versions are those of the mockups.
func (a *App) Versions() app.Versions { return app.Versions{Tapeshelf: version, LTFS: "2.4.9.0"} }

// duringSetup returns the drives as the setup sees them.
func (a *App) duringSetup() []drives.Drive {
	all := slices.Clone(a.home.drives)
	if a.fresh() {
		for i := range all {
			all[i].State, all[i].Job, all[i].Loaded = drives.StateIdle, 0, nil
		}
	}
	return all
}

// DriveTests returns the drives. Nobody has tested one.
func (a *App) DriveTests(context.Context) ([]app.TestedDrive, error) {
	var all []app.TestedDrive
	for _, d := range a.duringSetup() {
		all = append(all, app.TestedDrive{Drive: d})
	}
	return all, nil
}

func (a *App) TestDrive(context.Context, string) (*job.Job, error) { return nil, Refused() }

// SetupState has no checklist, because Overview gets its own sample.
func (a *App) SetupState(context.Context) (app.SetupState, error) {
	return app.SetupState{Done: !a.fresh()}, nil
}

// CompleteSetup is refused, as every other action. Overview has its sample all the same.
func (a *App) CompleteSetup(context.Context, bool, string) (*job.Job, error) { return nil, Refused() }

// formatting is how long the mockup gives to a step that moves no data of the user.
const formatting = time.Minute

// FirstTape is for the first collection of the plan. In the fresh install, the tape of
// job 1 is still blank, and somebody has just inserted it.
func (a *App) FirstTape(context.Context) (app.FirstTape, error) {
	h, plan := a.home, a.home.firstPlan()
	first := app.FirstTape{Later: len(plan.Later)}
	for _, d := range a.duringSetup() {
		if d.Role == drives.RoleAll || d.Role == drives.RoleNewVolumes {
			first.Drives = append(first.Drives, d)
		}
	}
	if len(plan.Order) == 0 {
		return first, nil
	}
	row := plan.Order[0]
	number := h.copyOf(row.Collection, 1, 1).Tape
	bytes := min(row.Bytes, lto5)
	first.Next = &app.NextTape{
		Tape: number, Barcode: barcode(number, plan.Generation), Collection: h.collection(row.Collection).Collection,
		Volume: 1, Name: h.volumeName(row.Collection, 1), Bytes: bytes, Total: row.Bytes,
		Format: formatting, Write: h.writing(bytes), Read: reading(bytes), Finish: formatting,
	}
	if a.scenario == UsedTape {
		// The evening of the job, which asks about the tape in the drive.
		first.Drives, first.Job, first.Done = slices.Clone(h.drives), &h.jobs[0], true
	}
	if a.scenario == FreshInstall {
		t := h.tape(number)
		first.Drives[0].Loaded = &drives.Loaded{Blank: true, Cartridge: tape.Tape{Cartridge: t.Cartridge, Generation: t.Generation, Content: tape.ContentBlank}}
	}
	return first, nil
}

// The NAS, and the computer with the drive.
const (
	nas       = "192.168.1.20:"
	localDisk = "/dev/nvme0n1p3"
)

// mounts are those of compose.yml in the mockup of the setup. All scenarios have them.
func mounts() []storage.Mount {
	measured := func(m storage.Mount, speed int64) storage.Mount {
		m.SourcePath, m.State = cmp.Or(m.SourcePath, "/"), storage.Available
		m.Speed = storage.Speed{State: storage.Measured, BytesPerSecond: speed, MeasuredAt: on(19, 35)}
		return m
	}
	share := func(name, export string) storage.Mount {
		return measured(storage.Mount{Path: storageDir + "/" + name, Kind: storage.Network, Filesystem: "nfs4", Source: nas + "/" + export, ReadOnly: true}, 108e6)
	}
	disk := func(name string) storage.Mount {
		return measured(storage.Mount{
			Path: storageDir + "/" + name, Kind: storage.Local, Filesystem: "btrfs", Source: localDisk,
			SourcePath: "/" + name, Subvolume: "/" + name, ReadOnly: true, Freeze: "btrfs",
		}, 1850e6)
	}
	return []storage.Mount{
		share("games", "Games"), share("photos", "Photos"), share("movies", "Multimedia"),
		measured(storage.Mount{Path: storageDir + "/home", Kind: storage.Network, Filesystem: "cifs", Source: "//192.168.1.20/homes"}, 96e6),
		disk("projects"), disk("docs"),
		measured(storage.Mount{Path: storageDir + "/cloud", Kind: storage.Cloud, Filesystem: "fuse.rclone", Source: "gdrive:", ReadOnly: true}, 18e6),
	}
}

// Storage returns the mounts with the advice of the package storage.
func (a *App) Storage(ctx context.Context) (app.Storage, error) {
	settings, err := a.Settings(ctx)
	if err != nil {
		return app.Storage{}, err
	}
	s := app.Storage{
		Mounts: mounts(), Drives: a.duringSetup(),
		Own: []storage.OwnFolder{
			{Path: "/data", Use: storage.DataFolder, Kind: storage.Local, Filesystem: "ext4", State: storage.Available, FreeBytes: 210 * gb},
			a.ownStaging(),
		},
		Limits: storage.Limits{BackupDir: settings.Catalog.BackupDir.Value, RestoreDir: "/storage/" + storage.RestoreFolder},
	}
	slowest := int64(0)
	for _, d := range s.Drives {
		capacity, speed := d.Generation.Native()
		s.Limits.TapeBytes, s.Limits.DriveBytesPerSecond = max(s.Limits.TapeBytes, capacity), max(s.Limits.DriveBytesPerSecond, speed)
		slowest = max(slowest, d.Generation.Slowest())
	}
	s.Limits.StageBelow = settings.Writing.StageBelow(slowest)
	storage.Advise(s.Mounts, s.Limits)
	for i, o := range s.Own {
		s.Own[i].Advice = storage.AdviseOwn(o, s.Limits)
	}
	return s, nil
}

// BackupPlaces is empty: the backups are in no collection.
func (a *App) BackupPlaces(context.Context) ([]app.BackupPlace, error) { return nil, nil }

func (a *App) CheckStorage(context.Context) (app.Storage, error) { return app.Storage{}, Refused() }
