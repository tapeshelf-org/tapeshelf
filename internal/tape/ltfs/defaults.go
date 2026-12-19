package ltfs

import "time"

// The values in this file were chosen without a tape drive. Nothing but a
// measurement can settle them, so they are together here, each with the hardware run
// that does. Change them there and nowhere else.
const (
	// tapeBlock is the size of the blocks on the tape, the default of mkltfs. It is
	// fixed when a tape is formatted, so a new value is for new tapes only. The run
	// for the write speed compares sizes (tapeshelf-ebk.6).
	tapeBlock = 512 << 10

	// syncMode leaves it to the jobs when LTFS writes an index. The run for the write
	// speed shows what one costs, and the one for power cuts what it protects
	// (tapeshelf-ebk.6, tapeshelf-ebk.7). How often a job syncs is the decision of
	// the plan, not of this package.
	syncMode = SyncManually

	// transfer is how much one call reads from or writes to a file on the tape. FUSE
	// divides it into pieces of 128 KiB (tapeshelf-ebk.6).
	transfer = 1 << 20

	// callLimit is how long LTFS may take to answer one call for a file or a sync,
	// before the drive counts as gone and LTFS is killed. It is longer than the
	// longest time that LTFS itself gives a SCSI command, 26 minutes, and covers two
	// of them (tapeshelf-ebk.7).
	callLimit = time.Hour

	// unmountLimit is callLimit for the unmount, which first writes everything that
	// LTFS still has in memory, then both indexes (tapeshelf-ebk.7).
	unmountLimit = 2 * time.Hour

	// usageWait is how long a question for the free space may take before the last
	// answer has to do. LTFS does not answer while it writes an index.
	usageWait = 2 * time.Second

	// loadEvery is how often Load looks at the drive, loadLimit how long a tape may
	// take to become ready, and loadGrace how long a drive that has accepted the
	// command to load may say that it has no tape (tapeshelf-ebk.5).
	loadEvery = time.Second
	loadLimit = 15 * time.Minute
	loadGrace = 15 * time.Second

	// refreshEvery is how often Status reads the counters, the TapeAlert flags and
	// the chip of the cartridge. In between it only asks whether the drive is ready
	// (tapeshelf-ebk.5, tapeshelf-7yd.2).
	refreshEvery = time.Minute
)

// No command is sent through /dev/sg* while a volume is mounted: LTFS opens the device
// for itself alone, and a command of ours could collect an error that is meant for
// LTFS. The run tapeshelf-ebk.8 finds out whether some are safe. The rule is in
// Drive.Status and Drive.begin.
