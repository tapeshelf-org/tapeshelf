package storage

// Advice is something that the user should know about a mount or a folder. The
// package web/copy has the words.
type Advice string

const (
	// SlowerThanDrive means that a tape drive can write faster than the mount can be
	// read, but not so much that the tape has to stop.
	SlowerThanDrive Advice = "slower_than_drive"
	// ThroughStaging means that the mount is so slow that the tape would stop again
	// and again. Its files are collected in the staging folder first.
	ThroughStaging Advice = "through_staging"
	// CannotFreeze means that files can change while they are written to a tape. They
	// are checked for that instead.
	CannotFreeze Advice = "cannot_freeze"
	// Writable means that the mount should be read-only.
	Writable Advice = "writable"
	// HasBackups means that the mount shows the folder for the backups of the catalog too, at
	// Mount.BackupsAt, and that this place is not left out. A collection with it would archive
	// every backup.
	HasBackups Advice = "has_backups"

	// TooSmallForTape means that a whole tape does not fit into the free space of the
	// staging folder, so a tape cannot be copied with one drive.
	TooSmallForTape Advice = "too_small_for_tape"
)

// AllAdvice has every Advice.
var AllAdvice = []Advice{SlowerThanDrive, ThroughStaging, CannotFreeze, Writable, HasBackups, TooSmallForTape}

// Limits are what the advice depends on besides the mounts.
type Limits struct {
	// DriveBytesPerSecond is the speed of the fastest drive, or 0 without a drive.
	DriveBytesPerSecond int64
	// StageBelow is the speed below which files go through staging, or 0 if they
	// never do, or if nobody knows without a drive.
	StageBelow int64
	// TapeBytes is the capacity of the largest tape that a drive can write, or 0
	// without a drive.
	TapeBytes int64
	// BackupDir is the folder for the backups of the catalog. They are written by
	// tapeshelf, so a mount with this folder has to be writable.
	BackupDir string
	// RestoreDir is the folder for files that come back from a tape. A mount only for them
	// has to be writable.
	RestoreDir string
}

// Advise fills in the Advice of every mount.
func Advise(mounts []Mount, l Limits) {
	backup := -1
	for i, m := range mounts {
		_, inside := within(m.Path, l.BackupDir)
		if inside && (backup < 0 || len(m.Path) > len(mounts[backup].Path)) {
			backup = i
		}
	}
	for i := range mounts {
		mounts[i].Advice = advise(mounts[i], l, i == backup)
	}
}

func advise(m Mount, l Limits, hasBackup bool) []Advice {
	var list []Advice
	switch speed := m.Speed.BytesPerSecond; {
	case speed == 0: // unknown
	case speed < l.StageBelow:
		list = append(list, ThroughStaging)
	case speed < l.DriveBytesPerSecond:
		list = append(list, SlowerThanDrive)
	}
	if m.Freeze == "" {
		list = append(list, CannotFreeze)
	}
	_, forRestores := within(l.RestoreDir, m.Path)
	if !m.ReadOnly && !hasBackup && (l.RestoreDir == "" || !forRestores) {
		list = append(list, Writable)
	}
	if m.BackupsAt != "" {
		list = append(list, HasBackups)
	}
	return list
}

// AdviseOwn returns the advice about one of tapeshelf's own folders.
func AdviseOwn(o OwnFolder, l Limits) []Advice {
	if o.Use == StagingFolder && o.State == Available && o.FreeBytes < l.TapeBytes {
		return []Advice{TooSmallForTape}
	}
	return nil
}
