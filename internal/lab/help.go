package lab

// The texts of --help. Each says what to insert, what happens to the tape, how
// long it takes and what to send back. docs/hardware-runs.md has the order of the
// runs and what to prepare.

const labHelp = `tapeshelf lab measures on a real tape drive what the design of tapeshelf depends
on. It is a tool for one evening or two, and not part of the application.

Run it in the container:

  docker compose run --rm tapeshelf tapeshelf lab probe

docs/hardware-runs.md has the order of the runs and what to prepare. A command
erases a tape only if you give the serial number of its cartridge with --erase.
Start with probe, which shows that number and changes nothing.

Disks are safe from being filled: a report has at most 200 MB, a directory in
place of a tape at most 2 GB (--limit), and a command stops when the disk has less
than 1 GB free, or less than 5 GB for such a directory.

Commands:
`

const probeHelp = `Shows every tape drive, the tape in it and everything that the drive reports.

Insert:     any tape, or none. It does not matter what is on it.
The tape:   is read at its beginning and rewound. Nothing is written.
Time:       less than a minute.
Send back:  the whole report directory. It has no serial numbers; the terminal
            shows them.

It answers:
  - Does the container reach the drive, and by which device files?
    Numbers: "access" for each device, "problems".
  - Which model, firmware and tape is it?
  - Does the drive count its repositions (log page 34h)? lab throughput needs it.
  - Which log pages and cartridge attributes exist?
  - After a run of lab sgio: is the bar code still in the cartridge memory when
    the tape was taken out and inserted again?

It prints the content of compose.lab.yml, which lab sgio needs.

Files: report.json, summary.txt, log-pages.csv, and scsi-sg*/ with the commands
and answers for the tests of tapeshelf.

Examples:
  tapeshelf lab probe
  tapeshelf lab probe --drive /dev/sg1
`

const roundtripHelp = `Formats a tape with LTFS, writes files, unmounts it, mounts it again and compares
every byte. This is the first test of LTFS in the container.

Insert:     a tape that may be erased, LTO-5 or newer, not write-protected.
The tape:   EVERYTHING ON IT IS LOST. Without --erase the command only shows the
            tape with its serial number and stops.
Time:       about 10 minutes for the default of 4 GB.
Send back:  the whole report directory. It has no serial numbers.

It answers:
  - Do formatting, mounting, writing and reading work in the container, with the
    rights that compose.yml gives? Numbers: "error" of each step,
    "all_files_the_same".
  - How long do a format, a mount, an unmount and ltfsck take on an almost empty
    tape? Number: "seconds" of each step.

Files: report.json, summary.txt, steps.csv, ltfs.log.

Examples:
  tapeshelf lab roundtrip                      shows the tape and stops
  tapeshelf lab roundtrip --erase HA1234567    does it
  tapeshelf lab roundtrip --dir /tmp/trial     tries the command without a drive
`

const throughputHelp = `Measures how fast the tape is written, and whether it keeps moving, when the files
come from a slow source. Between the source and the tape is a buffer in memory,
and a file starts only when the buffer is full, as the application will do it.

A drive that gets its data too slowly stops, goes back and starts again. Such a
reposition costs time and wears the tape. An LTO-5 drive can slow down to about a
third of its speed before it has to; this run finds out where that limit is.

Insert:     a tape that may be erased, LTO-5 or newer, not write-protected.
The tape:   EVERYTHING ON IT IS LOST. Without --erase the command only shows the
            tape with its serial number and stops. With --append it writes after
            what an earlier lab command has written.
Time:       --matrix quick     about 40 minutes, 140 GB (the default)
            --matrix standard  about 2 1/2 hours, 480 GB
            --matrix source    about 25 minutes, 170 GB (the default with --source)
            --matrix raw       about 30 minutes (the default with --raw)
            --plan shows the cases with their times, and writes nothing.
            The drive is loud when it repositions. That is what we look for.
Send back:  the whole report directory. It has no serial numbers, and no names
            of your files.

It answers:
  - How fast can the tape be written? Number: "to_tape_mb_s" of the unlimited
    cases. It includes the final sync, so it is the speed to the tape;
    "accepted_mb_s" is the speed into LTFS and the memory of the drive.
  - How slow may a source be before the tape stops? Numbers: "repositions" and
    "mb_s_after_buffer_was_empty" of the cases with 120 to 20 MB/s.
  - Does a larger buffer help, or waiting until it is full again (--refill)?
    Compare the cases with the same source.
  - Does the size of one write matter, or small files? Compare the unlimited cases.
  - Is LTFS the limit, or the processor? Numbers: "ltfs_cores" (1 is one full
    core), "pipeline_cores", and the same cases with --raw.
  - Is your network share fast enough? Run it with --source.

Repositions come from a counter of the drive (log page 34h) if it has one,
otherwise only from pauses; the report says which. The generated data cannot be
compressed, so it does not matter that LTFS switches compression on; the report
has both the setting and the ratio that the drive measured.

--source reads real files and writes nothing there. Choose a folder with more
than 170 GB of large files, so that they come from the share and not from a cache.

--raw writes to /dev/nst* without LTFS, to see what LTFS costs. Every case starts
at the beginning of the tape again. The tape needs a new format afterwards, which
the next command with --erase does.

Memory: a case with a buffer of 2 GB needs about 3 GB of free memory. Cases that
do not fit are left out, and the report says so.

Files: report.json, summary.txt, cases.csv (one line for each case), samples.csv
(one line for each second), stalls.csv, ltfs.log. The last column of samples.csv
is the temperature of the drive in degrees Celsius, if the drive says it.

Examples:
  tapeshelf lab throughput --plan --matrix standard
  tapeshelf lab throughput --erase HA1234567
  tapeshelf lab throughput --append --source /storage/photos
  tapeshelf lab throughput --raw --erase HA1234567
  tapeshelf lab throughput --append --rates 50,45,35 --buffers 2GB
  tapeshelf lab throughput --dir /tmp/trial    tries the command without a drive
`

const powercutWriteHelp = `Writes files and syncs the index from time to time, until you cut the power. Then
lab powercut verify finds out what is still on the tape.

Insert:     a tape that may be erased, LTO-5 or newer, not write-protected.
The tape:   EVERYTHING ON IT IS LOST. Without --erase the command only shows the
            tape with its serial number and stops. With --append it writes after
            what an earlier lab command has written, which must be in order.
Time:       until you cut the power. Wait at least 12 minutes, so that the index
            was synced twice. The terminal says when the first sync is done.
Send back:  the report directory of this command and the one of verify.

What to do:
  1. Start the command, and wait for "You can cut the power at any time".
  2. Cut the power. THE NAS LOSES POWER TOO, if you switch off both, so stop
     everything else on it first. It is enough to switch off only the drive: that
     shows the same on the tape, and the NAS is safe. One test with the NAS too
     shows that the log survives.
  3. Switch the drive on again, leave the tape in it and wait until it is ready.
     Start the NAS if it was off.
  4. Run lab end, and then lab powercut verify. Both only read.

Use --during sync for another test. It syncs after every file, so most cuts hit
an index while it is written. With --during idle, nothing is written any more after
the first sync, and the tape stays mounted.

To cut the power during the unmount, use --for 3m. The terminal says THE UNMOUNT
BEGINS NOW at the moment when it does, and the unmount can be over after some
seconds, so it takes luck. The log goes on during the unmount, and verify says how
long after its beginning the last line came. That is the moment of the cut only if
the NAS lost its power too.

Use --until-free 50GB for the test of the longest check: it fills the tape first,
which takes about 3 hours, and then asks you to cut the power.

The log powercut.jsonl must be on a disk of the NAS, as /data/lab is. Every line
is on the disk before the step that it announces begins, so the log is never
behind the tape. The lines are in order of "seq"; the clock of the NAS may be
wrong after a restart, and nothing is calculated from it.

Files: powercut.jsonl, report.json, summary.txt, ltfs.log. After a power cut,
report.json says "running".

Examples:
  tapeshelf lab powercut write --erase HA1234567
  tapeshelf lab powercut write --append --during sync
  tapeshelf lab powercut write --append --during idle --sync 1m
  tapeshelf lab powercut write --append --for 3m      cut during the unmount
  tapeshelf lab powercut write --erase HA1234567 --until-free 50GB
  tapeshelf lab powercut write --dir /data/trial --for 1m    without a drive
`

const powercutVerifyHelp = `Finds out what a power cut has left on the tape, and compares it with the logs of
lab powercut write.

Insert:     nothing else: the tape that was in the drive when the power was cut.
The tape:   is only read, without a program of LTFS. Nothing is repaired. Only with
            --repair, LTFS checks the tape and repairs it if it does not mount.
Time:       as long as it takes to read the files: about 2 minutes for each 15 GB on
            LTO-5. With --repair, from a few minutes to some hours.
Send back:  the report directory of this command and the ones of write.

First it asks the drive whether the data of each partition has its end. Then it
reads the list of the files as the last proper unmount has left it, and compares
the files byte by byte. It uses every log about this tape that is beside the one of
--log, so it knows all sessions.

It answers:
  - Does a partition have no end of data? "end_of_data": marked, missing or unknown.
  - Is everything there from the sessions that ended with an unmount? Numbers in
    "without_ltfs": "files_of_closed_sessions_lost" and "files_damaged" must be 0.
    If no file was compared, these numbers are left out.
  - Which files were synced in the interrupted session? The list of the last unmount
    does not have them, so they are "not readable without the indexes of the data
    partition". That does not mean that they are lost.
  - How long does each LOCATE take? locates.csv, and "longest_locate_seconds".
  - How much was not synced, and how long does a sync take? Numbers:
    "accepted_bytes_since_last_sync", "seconds_since_last_sync", "sync_seconds".
  - When did the cut come? "moment_of_the_cut", and for an unmount
    "seconds_from_unmount_to_last_record".

--repair IS ONLY FOR A TAPE THAT MAY BE LOST. It starts ltfsck. If a partition has
no end of data, that is ltfsck --deep-recovery. On an HP LTO-5 drive, it was tried
on two tapes after a power cut and repaired neither, and one try took 1 hour and
40 minutes. Every attempt of ours to write an end mark on these tapes, with the
short erase that also ends a successful deep recovery, made data unreadable that was
far in front of it. Run lab end first. If every partition has its end, as after a
program was killed, ltfsck without options goes back to the last index, and what was
written after it is lost. Then the report also has "first_check",
"mount_before_repair", "repair", "second_check", "synced_files_lost" and
"lost_bytes". --keep-lost-blocks lets the repair save the blocks after the last
index as files, which can take long.

--read limits how many files are compared. With --repair, the default is 10.

Files: report.json, summary.txt, files.csv (one line for each file of the logs),
locates.csv (one line for each LOCATE, only without --repair), ltfs.log.

Examples:
  tapeshelf lab powercut verify
  tapeshelf lab powercut verify --log /data/lab/2026-12-20-201500-powercut-write
  tapeshelf lab powercut verify --repair --read all
`

const endHelp = `Says what the drive and the chip know about the end of the data, and what is on the
tape where LTFS keeps its indexes. Run it after a power cut, before anything else.

Insert:     the tape that was cut, or any other LTFS tape.
The tape:   is only read. No program of LTFS is started, and nothing is repaired.
Time:       a minute. On a tape that was cut, some minutes: the drive can look for
            a block that it does not find for four minutes and longer. If the
            index partition has no end, one drive took more than 16 minutes.
Send back:  the whole report directory. It has no serial numbers; the terminal
            shows them.

It answers:
  - Does the drive have log page 17h, and what does the page say? It prints every
    parameter as the drive sends it. The report has the numbers about the tape.
  - What does tapeshelf make of it? "end_of_data" for each partition: marked,
    missing or unknown.
  - Which index does the chip name for each partition? "chip" has the generation,
    the block and the volume change reference (attribute 080Ch), beside the
    reference of the tape itself (0009h).
  - What is in partition 0 from block 4 on: a whole index, half of one, or an error?
    "blocks" has the kind, the number and the time of neighbours that are alike.
  - Does the drive find the index in partition 1 that the chip names, how long does
    LOCATE take, and does a file mark follow the index? Also in "blocks".

It reads at most 2000 blocks of each partition (--blocks). With --blocks 0 it reads
only the log page, the chip and the beginning of the tape.

Files: report.json, summary.txt, ltfs.log, and scsi-sg*/ with the commands and
answers for the tests of tapeshelf, also the one with log page 17h.

Examples:
  tapeshelf lab end
  tapeshelf lab end --drive /dev/sg1 --blocks 0
`

const sgioHelp = `Reads the state of the drive (log pages, TapeAlert, cartridge memory) by several
routes while LTFS writes a tape, to find one that works and does not disturb.

Insert:     a tape that may be erased, LTO-5 or newer, not write-protected.
The tape:   EVERYTHING ON IT IS LOST. Without --erase the command only shows the
            tape with its serial number and stops. With --append it writes after
            what an earlier lab command has written. In both cases it writes a bar
            code (LAB001L5 to LAB003L5) into the cartridge memory.
Time:       about 25 minutes, and about 90 GB of the tape.
Send back:  the whole report directory. It has no serial numbers.

The routes:
  attributes  LTFS itself asks the drive, through extended attributes of the
              mounted tape
  sg          /dev/sg*, which LTFS opens for itself alone; we expect "busy"
  bsg         /dev/bsg/*, another door to the same drive
  nst         /dev/nst*, the tape driver of Linux. It comes last, because opening
              it sends commands of its own
bsg and nst need more rights than compose.yml gives. lab probe prints a file
compose.lab.yml for them. Without it they fail, and the report says so.

It answers, for each route and for a tape that is not mounted, idle and written:
  - Does it work? Numbers: "ok" of "attempts", "errors".
  - Does it disturb the writing? Numbers: "speed_compared_to_quiet_percent",
    "longest_write_ms", "ltfs_problems", "files_damaged".
  - Does reading the TapeAlert flags clear them? Answer: "verdict" in
    "tape_alert_clearing". It needs a flag that is set, so use --press-eject and
    press the eject button when the command asks for it. If that sets no flag
    either, the answer is "inconclusive".
  - When can tapeshelf write the cartridge memory? Answer: "write_attribute". Take
    the tape out afterwards, insert it again and run lab probe, which shows
    whether the bar code is still there.

Files: report.json, summary.txt, reads.csv (one line for each reading),
samples.csv (the speed four times a second), ltfs.log, and scsi-phase-*/ with the
commands and answers for the tests of tapeshelf.

Examples:
  docker compose -f compose.yml -f compose.lab.yml run --rm tapeshelf \
    tapeshelf lab sgio --erase HA1234567 --press-eject
  tapeshelf lab sgio --append --routes attributes
  tapeshelf lab sgio --dir /tmp/trial          tries the command without a drive
`

const directHelp = `Reads an LTFS tape with SCSI commands alone, without a program of LTFS. tapeshelf
reads a tape without an end of data like this, which a power cut during a write can
leave behind and which LTFS does not mount. This command also reads any other tape.

Insert:     an LTFS tape.
The tape:   is only read. No command that writes is sent, and nothing is repaired.
Time:       a few minutes for the default of 10 files with at most 1 GB of each.
Send back:  the whole report directory. It has no serial numbers, and no names of
            your files; the terminal shows them. Only an error about the list of
            the files can have one.

It shows the files as the last proper unmount has left them. What was written after
it is missing, also if it was synced. Only if the power failed during an unmount, it
may show the files of that one. Then it reads files that are spread over the
tape. It does not compare them with anything, but the terminal shows the SHA-256
of each file that was read as a whole.

It answers:
  - Can the list of the files be read, and how long does it take? Number:
    "mount_seconds".
  - How long does each LOCATE take? locates.csv, and "longest_locate_seconds".
  - Which files cannot be read, and how long does the drive try? Numbers: "seconds"
    and "error" of each file.

Files: report.json, summary.txt, locates.csv (one line for each LOCATE), ltfs.log.

Examples:
  tapeshelf lab direct
  tapeshelf lab direct --files 0 --most 1MB    the beginning of every file
  tapeshelf lab direct --files 2 --most 50GB
  tapeshelf lab direct --files 50 --backwards  the drive goes back for each file
`
