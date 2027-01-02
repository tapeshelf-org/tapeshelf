# Hardware runs

Four runs with the real tape drive answer the questions on which the design depends (risks 1 to 4 in `docs/implementation-plan.md`). The commands are in `tapeshelf lab`. Runs 5 and 6 are different: they try tapeshelf itself, with a tape that is not the right one and with snapshots on three tapes. This page says what to prepare, what to type and what to send back. `tapeshelf lab <command> --help` says more about each command.

One more command, `lab previews`, needs no drive; see "Previews, without the drive".

The commands are a tool for these runs only. When the results are in, `internal/lab` and this page can be deleted, except runs 5 and 6, "What the real drive has shown", "What the docs for users wait for" and "What else nobody has tried".

## What you need

- **The NAS** with Docker, the drive switched on, and this repository. At least 4 GB of free memory; 6 GB if you want the `standard` matrix.
- **One LTO-5 tape that may be erased**, for all runs. It can be new or used, but not write-protected. Have a second one ready in case the first is bad. Runs 1 to 4 need no other tape, so keep the tapes with data away from the drive.
- **With a newer drive, a tape of its generation.** The commands work the same, and the sizes and times on this page are for LTO-5. A new LTO-9 tape is calibrated first, which takes up to two hours; see "Generations" in `docs/product.md`. Note when it begins and ends, and what `lab probe` says meanwhile: nobody has seen yet what a real drive reports.
- **A folder with large files on a slow network share**, at least 170 GB, for the run with a real source. It is only read.
- **Time.** About three hours with you nearby, and one night.

| Run | Issue | Time | Tape | You must be there |
| --- | --- | --- | --- | --- |
| 0. Look at the drive | | 5 min | nothing is written | yes |
| 1. LTFS in the container | ebk.5 | 10 to 15 min | erased, 4 GB | at the start |
| 2. Throughput | ebk.6 | 40 min, 25 min with the share, 30 min raw | 310 GB more; erased by raw | at the start of each |
| 3. Reading the drive while it writes | ebk.8 | 25 min | 90 GB more | yes, to press eject once |
| 4. Power cut | ebk.7 | 3 × 20 min, then 3 h and a check of unknown length | erased, up to 1.5 TB | at each cut |

The times are calculated for a drive that writes 140 MB/s. "What the real drive has shown" has what was measured.

Before the real drive, all commands except the previews were tried on a virtual LTO-5 drive, with the real LTFS and tapes of 1.5 GB; see "Virtual drives" in `AGENTS.md`. That found two faults of the commands, which are corrected. It could not answer these questions:

- **Speed, buffers and repositions** (run 2), and every time in the tables above.
- **TapeAlert flags and log page 34h** (run 3): no virtual drive has them.
- **Which way works while LTFS writes** (run 3). With the virtual drive all do: the attributes of LTFS, and `bsg` and `nst` with more rights; `/dev/sg*` is busy, as expected. None disturbed the writing.
- **The end of a tape.** The virtual drives of HP and IBM differ there: without an early warning, LTFS refuses every change of a full tape, also a removal. No run here shows what the real drive does; `make test-hw` does, if it is told to write the whole tape; see the top of `internal/tape/ltfs/hw_drive_test.go`.
- **The power cut** (run 4). There, the programs were killed and the drive stayed on, so nothing in its memory was lost. Everything that was synced was there afterwards. With the real drive it was different; see run 4.

Run 1 comes first: if it fails, the others cannot work. The power cut comes last, because it can leave the tape in a bad state.

## What the real drive has shown

One drive was used, an HP Ultrium 3000 (LTO-5, half height, SAS, firmware Z64D), with LTO-5 tapes and LTFS 2.4.9.0, on a computer with Debian 13. Nothing here says anything about another drive or generation. What is not in these tables has not been done.

### Runs 1 to 3, on 2026-12-30

These were made with the program from before the first release candidate.

| What | Result |
| --- | --- |
| Run 1, 4 GB in 8 files | passed: everything was read back after a new mount and was the same. Format 49 s, mount 48 s, write and sync 35.8 s, unmount 39 s, second mount 68 s, read and compare 57 s, `ltfsck` 129 s |
| Run 2, six cases with generated data | passed. To tape: 129 MB/s without a limit, and 125, 87, 67, 48 and 30 MB/s with a source of 120, 80, 60, 40 and 20 MB/s, of which a part came from the full buffer |
| Does the drive stop with a slow source? | The counter of repositions (log page 34h) stayed at 0 in every case. But in a second run, the drive could be heard stopping and starting at 20 MB/s. So this counter cannot be trusted here, and the slowest speed without stops is not known |
| Temperature | 50 to 56 °C while it wrote, less with a slow source |
| Run 3, reading the drive while it writes | passed. The attributes of LTFS work without more rights, at 96 % of the speed (134 MB/s). `bsg` and `nst` work with more rights, at 92 %, and `/dev/sg*` is busy. No file was damaged. Reading log page 12h or 2Eh does not clear the TapeAlert flags. The bar code stays in the chip, also after the tape was taken out |

Some earlier tries of run 2 ended because the drive started again by itself. Its enclosure was the probable reason, and after that was repaired, it did not happen again in these runs. The drive agent noticed it and found the drive again.

### tapeshelf itself

| What | Version | Result |
| --- | --- | --- |
| A first tape, with the drive on another computer: 660 files, about 3 GB, over Wi-Fi | before v1.0.0-rc1, 2026-12-30 | format after ERASE, writing and reading back passed |
| Restore of one folder from it | the same | 11 files, 741 MB: every checksum and every time of a file was right. The owner was not restored, because the container did not see the owners on that share |
| 266 GB added to this tape | 8c7815a4, 2026-12-30 | passed. Collected at about 30 MB/s over more than two hours, then written at about 157 MB/s on average, more than the drive writes without compression, and read back at 147 MB/s |
| Recovery of the catalog from this tape, with an empty catalog | 791bc5a0, 2026-12-30 | passed: 2 min 10 s from the connection of the drive agent until the tape was mounted, and 37 s to read the catalog. All 20,079 files were as before, and the scan afterwards queued nothing |
| Reading this tape without tapeshelf, with step 4 of its README | v1.0.0-rc1, 2026-12-31 | all 20,079 files came back with the right checksums. 72 of them, those of the kind "copy", had the date of the reading. The README sets their dates since then |

### A full tape, on 2026-12-31 and 2027-01-01, with v1.0.0-rc1

The data was generated and did not compress.

| What | Result |
| --- | --- |
| Erase after the question, and format | 4 min 13 s, with the time for the answer |
| Write 1,404.1 GB in 11,314 files | 3 h 7 min, with about 8 min for the restart in the next line. LTFS gives such a tape 1,434.3 GB |
| Restart of the container at 447 GB | The job went on by itself, and no data was lost. But the container ended after 5 s and cut LTFS off while it unmounted the tape. The next mount took 4 min 21 s, because LTFS checked the tape. Later versions wait for the unmount; nobody has repeated this with one |
| Mount of the full tape | 2 min 15 s |
| Read back | 2 h 53 min, nothing failed |
| Write the description, and close the tape | 8 min 20 s |
| From the click to the closed tape | 6 h 13 min. Then the job ejected the tape and asked for the next one |
| The check of this tape, as a job of its own | 2 h 51 min, 11,314 files, nothing was wrong. No corrected or failed reads, no TapeAlert flag, 53 °C at the end |
| `ltfsck` on this tape, which was unmounted properly | 4 min 6 s, with the exit status 1, because LTFS brought its note in the chip up to date. Nothing was wrong |

### Run 4: power cuts of the drive, on 2026-12-31 and 2027-01-01

Each time, the power of the drive was cut in the middle of a write, with LTFS 2.4.9.0.

| | First cut, 2026-12-31 | Second cut, 2027-01-01 | Third cut, 2027-01-01 |
| --- | --- | --- | --- |
| The tape | a first session that was never closed | the same, on a tape that had been read without an error the night before | 30 GB in a session that was closed, then 48 GB more |
| Written at the cut | 86 GB, the last sync 50 s before | 507 GB, the last sync 52 s and 6.6 GB before | 78.7 GB, with one sync in the second session |
| The drive was ready again | after about 2 min | after 2 min 33 s | not recorded |
| `ltfsck` without a repair | 37 s: the end of the data is missing | 37 s: the same | not started |
| Mount | refused after 20 s. The option `force_mount_no_eod` failed too, after 17 min | refused after 20 s | not tried |
| Simple repair of `ltfsck` | failed after 19 min, in LOCATE | failed after 17 min, in LOCATE | not tried |
| `ltfsck --deep-recovery` | read 85.9 GB without an error in 14 min, then failed in LOCATE after 18 min | read everything without an error in 64 min, then failed in LOCATE after 16.5 min. 1 h 40 min for everything | not tried |
| A new end, written by hand behind the last index | LTFS still did not open the tape, and block 8044, far in front of the new end, could no longer be read | the same with block 1284, which was read without an error two hours before. Unloading the tape did not help | not tried |
| What can be read without LTFS | everything in order, until the new end was written | everything in order, until the new end was written | everything in order from block 0 to the cut. LOCATE to blocks 1000 to 57000 of the closed session took 4 to 61 s. Two readings were compared with what was written: every block of the closed session was unchanged |

So a power cut during a write can leave a tape that LTFS does not open and cannot repair, and a write to such a tape destroys more. "A tape without an end of data" in `docs/product.md` has what follows from that.

### Run 4 with v1.0.0-rc2, on 2027-01-02

The same drive was used, with two cartridges. Only `tapeshelf lab` has read these tapes. The product itself, with its jobs, its restore and the page Problems, has not seen one on the real drive.

**The tape of the third cut above**, to which nothing was written since. It was only read:

| What | Result |
| --- | --- |
| What the drive says | It lists log page 17h, which its manual does not have. The data partition has no end, and the index partition has one |
| The files of the closed session, without LTFS | The list was there after 0.7 s, and after 13 s in a later reading. All 60 files, 30 GB, were read in less than 4 minutes, and every SHA-256 was right. Two LOCATEs, the longer one 5.5 s |
| 12 of these files from the last to the first | All were right. Most LOCATEs backwards took 24 to 30 s, and two took 116 and 135 s |
| The 34 files that were synced in the interrupted session | They cannot be read without the indexes of the data partition, which tapeshelf does not look for, as decided |

**A cut of the drive alone during the unmount**, three times, each with files that were added to a closed session. LTFS first writes the index to the data partition, which took 2.3 s. Then it winds to the index partition for about 60 s, and writes the index there in about 9 s.

| | First cut | Second cut | Third cut |
| --- | --- | --- | --- |
| When | about 13 s after the unmount began, while the tape was winding | about 4.5 s after LTFS began to write to the index partition | about 6 s after LTFS began to write there, with a larger index, for 5,279 added files |
| Which partition has its end | both | both | only the data partition |
| The index partition | has the whole old index | has the whole old index | cannot be read: LOCATE to block 4 failed after 988 s with sense 3/1400h |
| The data partition | has the whole new index | the same | the same |
| The chip | still has the note about this new index | the same | the same |
| The files, without LTFS | all 10 of the closed session were right | both of the closed session were right | all 5,286 were right, also those of the session whose unmount was cut. The list came from the data partition after 72 s |

So the index partition can lose its only index, and then the one of the data partition takes its place. No file that was compared was lost. Whether LTFS repairs the tapes of the first two cuts was not tried.

**The drive keeps its power**, while LTFS adds files to a closed session and writes an index every minute:

| | `kill -9` of `ltfs` | `docker kill` of the container |
| --- | --- | --- |
| When | about 30 s after an index | the same |
| Which partition has its end | both | both |
| The files of the closed session, without LTFS | all 17 were right | all 25 were right |
| `ltfsck` without a repair | needs a repair, 99 s | needs a repair, 128 s |
| Repair of `ltfsck` back to the last index | passed, 273 s | passed, 241 s |
| The files that were synced in the interrupted session, after the repair | all 17 were right | all 16 were right |
| Lost | 3.7 GB that were written after the last index | 4.2 GB, the same |

After the first repair, another `ltfsck` on the good tape took 374 s. None of these tapes was nearly full.

So in these two cases, the drive did not call the end missing on a tape that LTFS can repair.

These are still open: a cut while a tape is only read, and one while it is mounted and nothing is written; a cut in a first session that was never closed, with the new version; the SAS cable; a nearly full tape, also the time of `ltfsck` after an interruption; and the whole path in the product. [The checklist](release-checklist.md#after-a-power-cut) has them.

## What can go wrong

- **"beginning of the tape"** in `lab probe` says "nothing, because the tape is blank" only if the drive finds the end of the data at the beginning of every partition. "not read, so there may be data on it" is an error, with the sense data of the drive.
- **A command erases a tape only if you type its serial number** after `--erase`. Without it, the command shows what is on the tape and stops. Read that before you copy the number.
- The commands write to tape drives only. The kernel says which devices these are, and a disk is refused.
- The commands cannot fill the disks of the NAS. With a tape, only the reports go to a disk: a command writes at most 200 MB of them, and it stops when the disk has less than 1 GB free. It then unmounts the tape in order and says why. Generated data is never stored on a disk first.
- The reports and the log of the power cut go to `/data/lab`, which is in the folder for `/data` on the NAS.
- If tapeshelf or its drive agent runs at the same time, it looks at each tape that is inserted, and keeps the drive for some seconds. A command says "Another program uses the drive" then, and tries again for 20 seconds.
- Ctrl-C stops a command in order: it writes the index and unmounts the tape, which can take some minutes. Wait for it.
- If a command is cut off, its report has everything that was measured until then. Send it too.

## Prepare

On the NAS, in the directory of the repository:

```bash
sudo modprobe -a sg st          # the drivers for tape drives
ls /dev/sg* /dev/nst*           # both must show something
docker compose pull             # gets the image with LTFS
```

Set the folders in `compose.yml`, as in steps 3 and 4 of [install.md](install.md). Only `/data` and one folder with files matter here.

Start long commands inside `tmux` or `screen`, so that they go on when your connection ends.

This shortens the commands below:

```bash
lab() { docker compose run --rm tapeshelf tapeshelf lab "$@"; }
```

## Run 0: look at the drive

Insert the tape that may be erased.

```bash
lab probe
```

1. Compare what it shows with the tape in your hand, and note the **cartridge serial**. Below it is `HA1234567`.
2. The end of the output has the content of a small file. Save it as `compose.lab.yml` next to `compose.yml`. Run 3 needs it.

## Run 1: LTFS in the container

```bash
lab roundtrip --erase HA1234567
```

It must end with "read back after a new mount and the same as written". If it does not, stop here and send the report.

## Run 2: throughput

```bash
lab throughput --append
lab throughput --append --source /storage/photos
```

The first line uses a generated source with different speeds. The second one reads real files; replace `/storage/photos` by your folder on the share. If the share is not in `compose.yml`, add it for this command:

```bash
docker compose run --rm -v /mnt/nas/games:/source:ro tapeshelf \
  tapeshelf lab throughput --append --source /source
```

For finer steps around the slowest speed that still works, choose your own, for example `lab throughput --append --rates 50,45,35 --buffers 2GB`. If you have 2 1/2 hours, `--matrix standard` also compares buffers, write sizes and small files. `--plan` shows the cases and their times without writing.

Do the comparison without LTFS **after run 3**, because the tape is no LTFS tape afterwards:

```bash
lab throughput --raw --erase HA1234567
```

## Run 3: reading the drive while it writes

This one needs the file from run 0, which gives the container two more rights:

```bash
docker compose -f compose.yml -f compose.lab.yml run --rm tapeshelf \
  tapeshelf lab sgio --append --press-eject
```

After about 15 minutes it asks you to press the eject button. Press it once and briefly. Holding it can force the tape out.

When it has finished, eject the tape, insert it again, and run `lab probe`. It shows whether the bar code `LAB003L5` is still in the cartridge memory.

Delete `compose.lab.yml` afterwards. The application must work without these rights, or we have to decide about them.

Now is the time for `lab throughput --raw` from run 2.

## Run 4: power cut

**Switching off the NAS is bad for everything else that runs on it.** Stop other programs first, or switch off only the drive: for the tape it is the same. Do at least one cut of the drive alone, and one with the NAS if you dare. The second one shows that the log survives.

The same steps each time:

1. Start the command for writing. Wait until it says "You can cut the power at any time", and then at least five more minutes.
2. Switch the power off. Do not touch the tape.
3. Switch it on again, the drive first. The HP LTO-5 drive needs about two minutes to start, and then loads the tape. The next command waits for both, for up to 10 minutes.
4. If the command is still running, wait for it to end with an error. Press Ctrl-C if it takes more than 10 minutes.
5. Run `lab end`. It says what the drive and the chip know about the end of the data, and what is where LTFS keeps its indexes. It reads only. If the index partition has no end, it can take 16 minutes longer, because the drive searches there.
6. Run `lab powercut verify`. It compares the files without LTFS and reads only. Let it finish, also if it takes long: that time is one of the results.

**Nothing repairs the tape unless you type `--repair`.** After a power cut during a write, an HP LTO-5 drive had no end of data on the data partition. `ltfsck` has repaired neither of the two tapes on which it was tried, and one try took 1 hour and 40 minutes. Every attempt to write an end mark made data unreadable far in front of it. So use `lab powercut verify --repair` only if `lab end` says "marked" for every partition, or if the tape may be lost.

| Cut | Command for writing | When to cut | What it shows |
| --- | --- | --- | --- |
| A | `lab powercut write --erase HA1234567` | while it writes | the first session of a tape. No session was closed, so there is no file to compare. Does the drive say that the end is missing, and does LOCATE work? |
| A2 | `lab powercut write --erase HA1234567 --for 10m`, then `lab powercut write --append` | during the second command | files are added to a closed session: are the old files all there? |
| B | `lab powercut write --append --during sync` | while it writes | a cut while an index is written |
| U | `lab powercut write --erase HA1234567 --for 10m`, then `lab powercut write --append --for 3m` | when the second command says THE UNMOUNT BEGINS NOW | a cut during the unmount: which partition has no end, and is the index of partition 0 whole, half written or gone? Try it several times |
| I | `lab powercut write --append --during idle --sync 1m` | a minute or more after "Nothing more is written". If only the drive lost its power, the command does not notice; press Ctrl-C | a tape that is mounted for writing while nothing is written |
| R | `lab direct --files 0 --most 50GB`, or `lab powercut verify --repair --read all` for a tape that LTFS has mounted read-only | while it reads | a cut during reading, on a tape that was unmounted in order |
| C | `lab powercut write --erase HA1234567 --until-free 50GB`. Do not cut the power: kill the process `ltfs`, with `sudo pkill -9 -x ltfs` on the NAS | when it asks for the cut | a nearly full tape with its end: how long `ltfsck` takes, with `verify --repair` |

`--append` needs a tape that LTFS can mount. After a cut that took the end of the data, the next row needs `--erase`.

Cut U takes luck. With the HP LTO-5 drive, LTFS wrote to the data partition for about 2 s, wound for about 60 s, and then wrote to the index partition for about 9 s. A cut while it wound took nothing. Of two cuts in those 9 s, one took the old index, so cut a little more than a minute after the message. During the unmount, the log gets a line five times a second. `verify` says how long after its beginning the last one came, which is the moment of the cut if the NAS lost its power too. If only the drive lost it, note the time yourself.

Cut C writes for about 3 hours. Start it in the evening, and let `verify --repair` run during the night.

The same commands show what happens when the drive keeps its power: kill the process `ltfs` during a write, stop the container, or pull the SAS cable. Run `lab end` before anything else each time. It must say "marked" for every partition. If it says "missing", stop and report it, and do not use `--repair`.

`lab direct` reads any LTFS tape without LTFS: it lists the files, reads some of them and prints the time of each LOCATE. Unlike `verify` it needs no log and compares nothing, so it also works for a tape that tapeshelf itself has written.

To make a fixture of log page 17h, take the file `scsi-sg*/*-log-sense.json` of a report of `lab end` whose `cdb` begins with `4d 00 57`. The report has it without serial numbers already, as `go run ./tools/scsiredact` would leave it. Set its `source`, read it, and copy it to `internal/tape/scsi/testdata`.

Every line of the log is on the disk of the NAS before the step that it describes begins. So after a cut the log can say more than the tape has, but never less. The order of the lines comes from their numbers, not from the clock, which may be wrong after a restart.

## Run 5: the wrong tape, ERASE and cleaning

**This run uses tapeshelf itself, not `lab`, and it erases tapes.** On a real drive, only the erase with the right answer was done; see "What the real drive has shown". Use only tapes that may be erased, and a tapeshelf with a data folder of its own, so that its catalog has nothing that matters. Put every other tape away before you begin.

Besides the tape of the other runs you need a blank tape, a cleaning cartridge, a tape that LTFS or another program has written, and if possible a tape of another generation.

Add a small collection, and start its first tape in Jobs. The job asks for a blank tape. Note for each row what the page says, and what the log of the job says.

| Do this | It must do this |
| --- | --- |
| Insert a tape that LTFS has written with a few files on it. | The page shows the name, the number of files and the folders, and asks for the word. The tape still has its files on another computer, or with `ltfs -o ro`, and no new index. |
| Insert one that another program has written, such as `tar`, and one that was written from beginning to end. | The page asks too, without a number of files. |
| Type ERASE, eject the tape by hand with the button on the drive, insert it again, and only then press the button of the page. | The answer is refused, or the job asks again. Nothing is erased. |
| The same, but insert another tape within ten seconds. | The same. tapeshelf looks at an idle drive every 10 seconds only, so this shows whether the load counter of the drive gives the change away, and whether the last check, which reads the chip again right before erasing, works. |
| Type ERASE for real. | `unformat` and the format work, the job goes on, and the tape is in the library. Note how long the erase takes, and whether the drive reports the tape as blank after it. |
| Type ERASE, and cut the power of the drive while it erases or formats. | After the drive is back, the job asks again. It does not go on by itself. |
| Set the red tab of a tape with data and insert it. | It is ejected with a note about the red tab. |
| Insert a tape of another generation: one that the drive can only read, and a newer one. | It is ejected. Note what the drive says about a newer one; some drives eject it themselves. |
| Take a blank tape straight out of its wrapper. | It is used without a question. Note whether the drive can tell that it is blank; some report an error instead, and then the tape would be ejected as "may hold data". |
| Insert a cartridge whose chip cannot be read, if you have one. | It is ejected. |
| Insert the cleaning cartridge while the job waits. | The drive cleans itself, the date appears on the page Drives, and the job asks again. Note what the drive reports while it cleans, how long it takes, and whether it ejects the cartridge itself. |
| Press "Clean the drive first" and insert the cartridge. | The job ends when the cleaning is over. |
| Insert a cleaning cartridge that is used up (50 uses). | The drive raises the TapeAlert flag "Expired Cleaning Media" or an additional sense code of its own. The job must ask for another cartridge. |
| Fill a tape to the end, and let the job close it. | The state in the chip changes, also on the full tape (`SetLabel`). |
| Kill the process `ltfs` during a write, three times at the same place. | The job goes on twice, and stops the third time. The message says that LTFS ended, and not that the drive was gone. |
| Kill the process `mkltfs` while a blank tape is formatted. | The job looks at the tape again. If the tape is still blank, it formats it; otherwise it asks for ERASE. |

In between, look at the tapes of the library: none of them may ever be offered for erasing.

## Run 6: snapshots on three tapes

**This run uses tapeshelf itself, and it erases three tapes.** Nobody has tried it on a real drive. Use a data folder of its own, as in run 5. You need three blank LTO-5 tapes, a computer with LTFS and without tapeshelf, and a folder with about 1.3 TB that you can change, with small files and names that are not only plain letters. It writes about 3 TB, so plan several days.

On virtual drives with tapes of 393 MB, `make test-vtl` does the same: six snapshots of a folder with about 335 files, on three tapes. The program was killed while the job waited for the second tape, and again while it wrote to it. Two snapshots filled their tape to about 7 MB before its end, and LTFS had room for them and for the description of the tape. Three snapshots came back with the commands of a README and nothing else, one of them from two tapes and two from three. Without the first tape, just the files came back that the other two have. No file was wrong. That says nothing about the time, the wear, or the end of a real tape. No virtual tape ended earlier than LTFS had said, so what a job does then was only seen with the simulated drive.

| Do this | It must do this |
| --- | --- |
| Make a snapshot collection of the folder, choose 3 tapes for a chain in its settings, and take a snapshot. | It is a full copy on the first tape. Note how long it takes. |
| Change about 80 GB and take a snapshot. Repeat it until the job asks for a blank tape. | The job says that the chain goes on on a new tape with the changes (2 of 3). Note how much room was left on the first tape. |
| Kill the program with `SIGKILL` while the job waits, and again while it writes to the second tape. | Docker starts it again, and the job goes on by itself both times. |
| Change so much that the second tape gets full, and go on until the third one has two snapshots. | The third tape gets only the changes. |
| Keep the list of checksums of the folder as it was at the last snapshot. Set the write protection of all three tapes. On the other computer, mount the third tape and follow steps 1 to 4 of its README as they are printed. | It asks for the first two tapes. All files are there with the right checksums. Note how long each tape takes, how long `umount` takes, and whether the drive gives the tape out only after LTFS has ended. |
| Do step 4 once more in another folder, and leave the drive empty where the README asks for the first tape. | It says that there is no tape. In the end, it names the files that only the first tape has, and all others are right. |

## Previews, without the drive

This is risk 6 in `docs/implementation-plan.md` and the issue 2el.2. It needs the NAS, a folder with about 1,000 RAW files and 100 videos, and no drive. The folder is only read. Run it while nothing else uses the disk:

```bash
lab previews --source /storage/photos --sizes 256 --workers 1,2,4
lab previews --source /storage/photos --sizes 96,400 --workers 2
```

| Question | Number |
| --- | --- |
| How long does the library take? | `files_per_second` of each `type`, and `found` |
| What is the best number for `TAPESHELF_PREVIEW_WORKERS`? | the same type with another `workers`; stop where it hardly gets faster |
| How much memory does it take? | `largest_program_bytes`, times the number of workers |
| How large are the previews? | `preview_bytes`, for the estimates in `internal/collection` |

## Send back

All directories in `lab` below your folder for `/data`:

```bash
tar czf lab-reports.tar.gz -C /srv/tapeshelf/data lab
```

The reports contain no serial numbers, no bar codes and no names of tapes or source files: the commands replace them by `XXXX`. The terminal does show them, so do not send screenshots. To be sure, look for your serial number; this must print nothing:

```bash
grep -rl HA1234567 /srv/tapeshelf/data/lab
```

If you find anything private, delete that file and say which one it was. `rm -r /srv/tapeshelf/data/lab` removes everything when the results are in.

## Questions and answers

For the one who reads the reports. "Number" is a field of `report.json`; the CSV files have the details.

### Run 1 (risk 4, ebk.5)

| Question | Number |
| --- | --- |
| Does LTFS format, mount, write and read in the container? | `roundtrip`: `error` of each step, `all_files_the_same` |
| With which rights, kernel, LTFS and firmware? | `environment`, `target.firmware` |
| Does the drive need special treatment? | `ltfs.log`: warnings |
| How long do a format, a mount and an unmount take? (for `stop_grace_period`) | `seconds` of each step |

### Run 2 (risk 1, ebk.6)

| Question | Number |
| --- | --- |
| How fast is the tape through LTFS? | `to_tape_mb_s` of the unlimited cases. It includes the final sync. `accepted_mb_s` does not, so it counts what is still in LTFS and in the 256 MB memory of the drive |
| How slow may a source be? (the limit for staging) | the lowest `source_limit_mb_s` with `repositions.mean_per_100mb` near 0 after the buffer was empty |
| Did the buffer run empty, and what was the speed then? | `buffer_empty_after_seconds`, `mb_s_after_buffer_was_empty`. If it never did, the case says nothing about a slow source |
| Which buffer, and should the writer wait for a full one again? | cases with the same source and another `buffer_bytes`, or `refill` |
| Which size of one write? | unlimited cases with another `write_bytes` |
| What do small files cost? | cases with `file_bytes` below `case_bytes`. Each file waits for a full buffer, as the plan says; `priming_seconds` is the time that this takes |
| Is LTFS or the processor the limit? | `ltfs_cores` near 1, `pipeline_cores`, and the same case with `path` `raw` |
| Is the network share fast enough? | `source_alone`: mean, slowest second, longest pause; then the cases with `source` `directory` |
| Does reading the counters disturb? | the case `quiet` of the `standard` matrix against case 1 |

`repositions_from` says whether the repositions come from the drive (log page 34h) or only from pauses. Pauses show a drive that is fed too fast; a drive that is fed too slowly repositions without one. The case with 20 MB/s is the check: an LTO-5 drive must reposition there. If its counter stays at 0, do not trust the counter.

The manual does not say whether the counter is about the last 100 MB or an average since the tape was loaded. `samples.csv` has every value: if it falls quickly when a fast case follows a slow one, it is about the last 100 MB.

The column `drive_temperature_c` of `samples.csv` is the temperature that the drive says itself (log page 0Dh). It is empty where the counters were not read, and in the case `quiet`, and always with a drive that does not say one. It shows whether the drive is still getting warmer at the end of a run, and what the drive reaches with the cooling that it has.

The generated data cannot be compressed. LTFS switches compression on (`ltfs_compression`), and `compression_ratio` in the counters must be about 1.

### Run 3 (risk 3, ebk.8)

| Question | Number |
| --- | --- |
| Which route works while LTFS has the drive? | `ok` of `attempts` for each `route` and `state`; `errors` |
| Does a route disturb the writing? | `speed_compared_to_quiet_percent`, `longest_write_ms`, `ltfs_problems`, `files_damaged` |
| Does reading TapeAlert clear the flags? | `tape_alert_clearing.verdict`, and the flags before and after. "Inconclusive" means that no flag was set |
| Which messages of LTFS are problems? | `ltfs_problems`. The warning that the timeout table is not configured (39805W) is not among them: LTFS prints it for each command without a time of its own, and uses the usual one. It is in `ltfs.log` |
| When can the cartridge memory be written, and does it stay? | `write_attribute`, and `lab_barcode` of the `probe` afterwards |

`scsi-phase-*` has the answers of the drive as files that `internal/tape/scsi` can use for its tests.

### Run 4 (risk 2, ebk.7)

| Question | Number |
| --- | --- |
| Does a partition have no end of data? | `end_of_data` of `end` and of `powercut verify`: marked, missing or unknown, for partitions 0 and 1 |
| Does the drive have log page 17h, and what does it send? | `end`: `log_page_17h_listed`, `log_page_17h`. If the drive does not list the page, tapeshelf says unknown |
| Is everything there from the sessions that ended with an unmount? | `without_ltfs`: `files_of_closed_sessions_lost` and `files_damaged` must be 0. They are left out if no file was compared |
| How much would the interrupted session lose? | `synced_files_of_interrupted_sessions`, which are not readable without the indexes of the data partition; `accepted_bytes_since_last_sync`, `seconds_since_last_sync` |
| How long does a LOCATE take, and where does it fail? (for `readOver` and `readToward` in `internal/tape/ltfs/defaults.go`) | `locates.csv` of `powercut verify` and of `direct` |
| How long does a sync take? (for the interval) | `sync_seconds` |
| What does a cut during the unmount leave? (cut U) | `end`: `blocks` for partition 0 from block 4 on, and for the place in partition 1 that the chip names, with the file mark behind the index |
| Did the last note in the chip survive? | `end`: `chip`, with the generation, the block and the volume change reference of each partition, and `volume_change_reference` of the tape. After a cut during the unmount, the generation of partition 1 can be the higher one |
| Which index did tapeshelf take? | `ltfs.log` of `powercut verify`: "the index partition has no index that can be used", "taking the index of the data partition", or why it was refused |
| Did the cut hit an index or the unmount? | `moment_of_the_cut`, `seconds_from_unmount_to_last_record` |
| With `--repair`: does the tape need a repair, and how long does it take? | `mount_before_repair`, `repair` |
| With `--repair`: is everything safe that was synced? | `synced_files_lost` and `files_damaged` must be 0; `lost_bytes` |
| With `--repair`: how long does `ltfsck` take? | `seconds` of `first_check` and `second_check`, with cut C for a nearly full tape |

## What the docs for users wait for

`make hardware-comments` lists the sentences of `docs/user` that a run with the drive has to confirm, each with what has to be seen or measured. Readers never see these comments. These two are about more than one sentence:

- **[Reading a tape without tapeshelf](user/without-tapeshelf.md), from its first to its last command:** mount a tape of tapeshelf with LTFS on a computer without tapeshelf, and follow the page. Until now, step 4 of a README has brought a whole real tape back, and the other commands of the page ran only on the folder that a simulated drive leaves for a tape. Those for a tape that LTFS refuses ran on a virtual drive, whose tape had its end.
- **Step 7 of [Install](install.md#7-connect-the-tape-drive), and the commands with `sg` in its step 1,** with a drive. Without one, it was only seen that the container starts with these lines and says that there is no drive.

`make test-hw` has not run with a real drive either; see the top of `internal/tape/ltfs/hw_drive_test.go`.

## What else nobody has tried

These need other things than the runs above, and most of them no drive. The pages for users say nothing about it. Take a line out when somebody has done it.

| What | What is known without it |
| --- | --- |
| **Computers** | |
| the image on an x86-64 processor | it ran on an ARM computer, which translates it |
| the product of a NAS maker, such as the Linux of Synology, QNAP or TrueNAS | the commands of Install ran on a fresh Linux with Docker 29 |
| sending the image to the NAS with `ssh` | it went from one Docker to another without `ssh` |
| a Linux computer that does not see its drive | the commands come from Install |
| Windows, for reading a tape | the README of a tape names programs for it |
| **Folders and files** | |
| network shares, also one whose server is gone, and the owner of files that are restored to one | only local folders were used. What Install says about a share that hangs comes from how Linux works |
| a cloud mount | demo mode shows what the pages say about one |
| a scan that takes hours, and many thousands of photos, RAW files and photos of phones | the files were few and small |
| a slow folder with a buffer on a real disk | the tests do it with simulated tapes |
| **A drive in another computer** | |
| a cable network between the two computers, and TLS through a proxy | a job ran over Wi-Fi; the proxy was tried on one computer, nginx 1.29 without TLS |
| sleep, and a real shutdown of that computer. Do the drive and LTFS survive sleep? | only the program was stopped and killed |
| **Sign-in, messages and scripts** | |
| Authentik and oauth2-proxy | Authelia 4.39 was tried, with nginx 1.29, Traefik 3.8 and a certificate of our own |
| the rule of Traefik for the page Summary | it follows from that of nginx, which was tried, and from what Traefik says about its rules |
| a real mail server, and ntfy on a phone | the tests send mail to a server of their own, and a small program took the place of an ntfy server |
| Home Assistant, and a script through a reverse proxy | the names in the page are those of the answers of the API |
| **Labels and phones** | |
| a printed label on a cartridge and on a case | the sizes come from `docs/product.md` |
| scanning the code of a case with a phone | the page behind it was opened by its address |
| **Tapes and time** | |
| generations other than LTO-5 in a real drive | the tests use simulated drives |
| a tape that is stuck in the drive | a simulated drive always gives its tape back |
| a collection at its real size: a tape that begins by itself at 50 GB, an item and a file larger than a tape, a snapshot schedule over months | the tests do it with small simulated tapes and a simulated clock |
| tapeshelf and an exporter as two services of one `compose.yml` | the exporter ran in Docker, and tapeshelf beside it without a container |

## Try it without a drive

Every command also works in a directory. `--ltfs-dir` uses the LTFS programs with a directory in place of the tape, and `--dir` uses no LTFS at all:

```bash
lab roundtrip --ltfs-dir /data/trial --total 100MB --file-size 50MB
```

The directory must be new, empty or from an earlier trial. It never gets larger than 2 GB (`--limit` changes that), and the command stops earlier if the disk has less than 5 GB free. Delete the directory afterwards.

The numbers mean nothing then, but you see how a command behaves.
