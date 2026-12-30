// Package scsi sends the few SCSI commands that tapeshelf needs to a tape
// drive through the Linux SCSI generic driver (/dev/sg*): who the drive is,
// what the chip in the cartridge says (MAM, medium auxiliary memory), which
// TapeAlert flags are set, how much the drive has worked, and what is at the
// beginning of the tape.
//
// Every method sends commands when it is called and never retries one. Four
// facts decide when it is safe to call them:
//
//   - TapeAlerts reads log page 12h, which leaves the flags set.
//     TapeAlertsAndClear reads page 2Eh, and an HP drive then clears all flags
//     for everybody, LTFS included ([HP5] p. 84).
//   - A drive reports two kinds of news with the next command of the same host,
//     whichever program sends it: a write that failed after it was reported as
//     good (ErrDeferred) and a changed tape or a reset (ErrUnitAttention). Only
//     Inquiry does not collect them ([HP5] pre-execution checks). During a job,
//     such an error returned here is one that LTFS never sees, so the caller
//     must act on it.
//   - LTFS opens /dev/sg* with O_EXCL ([LTFS] linux/sg/sg_tape.c), and so does Open.
//     While LTFS or another Device has it, Open returns ErrBusy, and InUse is true for
//     the error; while a Device is open, LTFS cannot start. Open a Device only for as
//     long as it is needed.
//   - A command cannot be cancelled. If it times out, Linux aborts it and may
//     reset the drive, so the timeouts are generous.
//
// WriteLabel is the only method that writes. Locate, ReadBlock, Load and Unload
// move the tape, so nothing else may use it meanwhile.
//
// The sources that the comments cite:
//
//	[HP5]  HP LTO Ultrium 5 drives technical reference manual, volume 3: host
//	       interface guide, LTO5_Vol3_E2
//	       https://docs.oracle.com/cd/E19190-01/LTO5_Vol3_E2_not_restricted/LTO5_Vol3_E2_not_restricted.pdf
//	[HP6]  The same volume for Ultrium 6, LTO6_Vol3_E1_D20
//	       https://docs.oracle.com/cd/E38452_01/en/LTO6_Vol3_E1_D20/LTO6_Vol3_E1_D20.pdf
//	[IBM]  IBM LTO SCSI Reference, GA32-0928-06, 30 April 2024
//	       https://www.ibm.com/support/pages/system/files/inline-files/%5BAPPROVED%5D%20LTO%20SCSI%20Reference%20GA32-0928-06.pdf
//	[LTFS] The reference implementation, src/tape_drivers in
//	       https://github.com/LinearTapeFileSystem/ltfs at 41b843f; what the comments say
//	       is the same at efc9e3a, which the Dockerfile builds
//	[SG]   Linux 6.12, include/scsi/sg.h and drivers/scsi/sg.c
//	[MHVTL] The virtual tape library, https://github.com/markh794/mhvtl at 6b22cc8
package scsi
