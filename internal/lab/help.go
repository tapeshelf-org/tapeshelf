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
  4. Run lab powercut verify.

Use --during sync for another test. It syncs after every file, so most cuts hit
an index while it is written.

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
  tapeshelf lab powercut write --erase HA1234567 --until-free 50GB
  tapeshelf lab powercut write --dir /data/trial --for 1m    without a drive
`

const powercutVerifyHelp = `Finds out what a power cut has left on the tape, and compares it with the log of
lab powercut write.

Insert:     nothing else: the tape that was in the drive when the power was cut.
The tape:   is checked and, only if LTFS cannot mount it, repaired: LTFS goes back
            to the last index. What was written after it is lost then. Nothing
            else is changed.
Time:       from a few minutes to some hours on a full tape. How long is one of
            the questions, so let it finish.
Send back:  the report directory of this command and the one of write.

It answers:
  - Is everything there that was synced? Number: "synced_files_lost", which must
    be 0, and "files_damaged", also 0.
  - How much is lost? Numbers: "lost_bytes", "seconds_since_last_sync".
  - Does the tape need a repair, and how long does it take? Numbers:
    "mount_before_repair", "repair".
  - How long does ltfsck take? Numbers: "seconds" of "first_check" and
    "second_check". Repeat it with a nearly full tape.
  - How long does a sync take? Number: "sync_seconds".

It reads back the last 10 synced files. --read all reads every one of them.
--keep-lost-blocks lets the repair save the blocks after the last index as files,
which shows whether they can be rescued and how long that takes.

Files: report.json, summary.txt, files.csv (one line for each file of the log),
ltfs.log.

Examples:
  tapeshelf lab powercut verify
  tapeshelf lab powercut verify --log /data/lab/2026-12-20-201500-powercut-write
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
tape. It does not compare them with anything.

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
`
