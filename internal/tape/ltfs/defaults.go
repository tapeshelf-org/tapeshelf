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
	// before the drive counts as gone and LTFS is killed. It is right for every
	// generation: longer than the two longest times that LTFS itself gives a SCSI
	// command, one after the other, which are 66 minutes to find a place on an LTO-10
	// tape and 39 to read there. With LTO-5 they are 45 and 32 minutes
	// (tapeshelf-ebk.7).
	callLimit = 2 * time.Hour

	// unmountLimit is callLimit for the unmount, which first writes everything that
	// LTFS still has in memory, then both indexes (tapeshelf-ebk.7).
	unmountLimit = 4 * time.Hour

	// readOver is how many blocks a volume that is read without LTFS reads over to get to the next
	// one that it needs, instead of sending a LOCATE. 300 blocks of 512 KiB take an LTO-5 drive about a
	// second, and a LOCATE stops the tape and starts it again. tapeshelf lab direct shows how long each
	// LOCATE takes (tapeshelf-dti.12).
	readOver = 300

	// readToward is how many blocks are read to get to one that LOCATE does not find. That is 50 GB,
	// which takes an LTO-5 drive about six minutes. A drive tries for four minutes and longer before it
	// gives up, an HP LTO-5 drive once for 988 s, and each file behind a damaged place can cost that
	// (tapeshelf-dti.12).
	readToward = 100_000

	// usageWait is how long a question for the free space may take before the last
	// answer has to do. LTFS does not answer while it writes an index.
	usageWait = 2 * time.Second

	// healthEvery is how old the temperature and the TapeAlert flags must be before Status reads them
	// again while a volume is mounted. Each time costs two log pages, which LTFS reads between two
	// blocks, and the memory of a drive covers more than such a gap. The registry asks once a minute:
	// a drive gets warmer over many minutes, and a failed write is reported by itself.
	healthEvery = 30 * time.Second

	// loadEvery is how often Load looks at the drive, loadLimit how long a tape may
	// take to become ready, and loadGrace how long a drive that has accepted the
	// command to load may say that it has no tape (tapeshelf-ebk.5). IBM recommends to
	// wait for 13 to 17 minutes with every generation.
	loadEvery = time.Second
	loadLimit = 20 * time.Minute
	loadGrace = 15 * time.Second

	// settleLimit is how long an operation waits for the end of a movement of the tape that
	// something else has begun. A whole LTO tape goes by in less than two minutes.
	settleLimit = 3 * time.Minute

	// A new LTO-9 tape is calibrated first; see tape.Status.Calibrating. A drive that does
	// not say so is believed to do it when the tape is not ready after
	// calibrationAssumed: one that was calibrated before takes 30 seconds at most.
	// calibrationLimit is how long it may take. The makers say up to two hours, and
	// IBM recommends to wait for 2 hours and 12 minutes (LTO SCSI Reference,
	// GA32-0928-06, recommended support timeouts for LOAD UNLOAD).
	calibrationAssumed = 5 * time.Minute
	calibrationLimit   = 3 * time.Hour

	// pollEvery is how often the registry asks a drive that nobody uses whether a tape
	// is in it: one TEST UNIT READY. Nobody has measured whether that keeps a drive
	// from saving power, so it is seldom. A drive needs longer than that to thread a
	// tape, and after a job and after an eject the registry asks at once
	// (tapeshelf-7yd.6).
	pollEvery = 10 * time.Second

	// refreshEvery is how often Status reads the counters, the TapeAlert flags, the
	// temperature and the chip of the cartridge. In between it only asks whether the drive is ready.
	// Little changes while nobody uses the drive, and after a job, a new tape and a
	// cleaning they are read at once (tapeshelf-ebk.5).
	refreshEvery = 5 * time.Minute

	// leftoverWait is how long the first look for drives waits for LTFS programs that an earlier
	// tapeshelf has left behind, if nobody knows which drive they belong to.
	leftoverWait = 5 * time.Second

	// probeEvery is how long Discover leaves a device alone that did not let itself be
	// opened or identified. A drive that hangs needs two minutes for that.
	probeEvery = time.Minute
)

// More assumptions about the kernel and the drives, which the first run has to check
// (tapeshelf-7yd.6). devices.go and discover.go rely on them:
//
//   - The file vpd_pg80 in sysfs has the serial number of a tape drive, so that nothing
//     is opened to find it. Without the file, INQUIRY asks for it.
//   - A drive on SAS that is switched off disappears from sysfs, and comes back there when
//     it is switched on, perhaps under another name. One that stays in sysfs is noticed
//     because it does not answer.
//   - The counter of cleanings in log page 14h grows by the time the cleaning cartridge
//     has left the drive, and only if it has cleaned.
//   - While a drive cleans itself, it answers with sense 30h/03h, or a chip of the kind
//     "cleaning" is in it.
//   - Page 03h counts the read errors of the tape that is in the drive, and begins at 0 when
//     a tape is loaded. LTFS does not load it again when it mounts or unmounts.
//   - Page 12h has the flags Clean Now and Clean Periodic, and reading it changes nothing.

// No command is sent through /dev/sg* while a volume is mounted: LTFS opens the device
// for itself alone, and a command of ours could collect an error that is meant for
// LTFS. The rule is in Drive.Status and Drive.begin. What health.go reads comes from LTFS itself,
// so it takes nothing away from it.
