package storage

import (
	"slices"
	"testing"
)

func TestAdvise(t *testing.T) {
	limits := Limits{DriveBytesPerSecond: 140e6, StageBelow: 47e6, BackupDir: "/storage/backup/tapeshelf"}
	with := func(change func(*Limits)) Limits { l := limits; change(&l); return l }
	mount := func(speed int64, freeze string, readOnly bool) Mount {
		return Mount{Path: "/storage/a", Speed: Speed{BytesPerSecond: speed}, Freeze: freeze, ReadOnly: readOnly}
	}
	for _, tt := range []struct {
		name  string
		mount Mount
		l     Limits
		want  []Advice
	}{
		{"as fast as the drive", mount(140e6, "btrfs", true), limits, nil},
		{"slower than the drive", mount(139e6, "btrfs", true), limits, []Advice{SlowerThanDrive}},
		{"just fast enough", mount(47e6, "btrfs", true), limits, []Advice{SlowerThanDrive}},
		{"too slow", mount(47e6-1, "btrfs", true), limits, []Advice{ThroughStaging}},
		{"unknown speed", mount(0, "btrfs", true), limits, nil},
		{"no drive", mount(60e6, "btrfs", true), with(func(l *Limits) { l.DriveBytesPerSecond = 0 }), nil},
		{"too slow without a drive", mount(18e6, "btrfs", true), with(func(l *Limits) { l.DriveBytesPerSecond = 0 }), []Advice{ThroughStaging}},
		{"nothing goes through staging", mount(18e6, "btrfs", true), with(func(l *Limits) { l.StageBelow = 0 }), []Advice{SlowerThanDrive}},
		{"another limit", mount(60e6, "btrfs", true), with(func(l *Limits) { l.StageBelow = 80e6 }), []Advice{ThroughStaging}},
		{"cannot be frozen", mount(0, "", true), limits, []Advice{CannotFreeze}},
		{"writable", mount(0, "zfs", false), limits, []Advice{Writable}},
		{"for restored files", mount(0, "zfs", false), with(func(l *Limits) { l.RestoreDir = "/storage/a" }), nil},
		{"around the folder for restored files", mount(0, "zfs", false), with(func(l *Limits) { l.RestoreDir = "/storage/a/restore" }), []Advice{Writable}},
		{"everything", mount(18e6, "", false), limits, []Advice{ThroughStaging, CannotFreeze, Writable}},
	} {
		mounts := []Mount{tt.mount}
		Advise(mounts, tt.l)
		if !slices.Equal(mounts[0].Advice, tt.want) {
			t.Errorf("%s: %v, want %v", tt.name, mounts[0].Advice, tt.want)
		}
	}
}

// The backups of the catalog need one writable mount: the innermost one around
// their folder.
func TestNoWarningForTheMountOfTheBackups(t *testing.T) {
	for _, tt := range []struct {
		backup string
		warned []string
	}{
		{"/storage/backup/tapeshelf", []string{"/storage", "/storage/backups"}},
		{"/storage/backups/a", []string{"/storage", "/storage/backup"}},
		{"/storage/other", []string{"/storage/backup", "/storage/backups"}},
		{"/elsewhere", []string{"/storage", "/storage/backup", "/storage/backups"}},
	} {
		mounts := []Mount{{Path: "/storage"}, {Path: "/storage/backup"}, {Path: "/storage/backups"}}
		Advise(mounts, Limits{BackupDir: tt.backup})
		var warned []string
		for _, m := range mounts {
			if slices.Contains(m.Advice, Writable) {
				warned = append(warned, m.Path)
			}
		}
		if !slices.Equal(warned, tt.warned) {
			t.Errorf("backups in %s: a warning for %q, want %q", tt.backup, warned, tt.warned)
		}
	}
}

func TestAdviseOwn(t *testing.T) {
	for _, tt := range []struct {
		folder OwnFolder
		tape   int64
		want   []Advice
	}{
		{OwnFolder{Use: StagingFolder, State: Available, FreeBytes: 1.5e12}, 1.5e12, nil},
		{OwnFolder{Use: StagingFolder, State: Available, FreeBytes: 1.4e12}, 1.5e12, []Advice{TooSmallForTape}},
		{OwnFolder{Use: StagingFolder, State: Available}, 0, nil}, // no drive
		{OwnFolder{Use: StagingFolder, State: Missing}, 1.5e12, nil},
		{OwnFolder{Use: DataFolder, State: Available, FreeBytes: 1e9}, 1.5e12, nil},
	} {
		if got := AdviseOwn(tt.folder, Limits{TapeBytes: tt.tape}); !slices.Equal(got, tt.want) {
			t.Errorf("AdviseOwn(%+v, %d) = %v, want %v", tt.folder, tt.tape, got, tt.want)
		}
	}
}
