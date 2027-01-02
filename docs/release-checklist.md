# Checklist for the real drive

What a release candidate has to show on a real NAS with a real LTO drive before it becomes version 1.0.0. [release.md](release.md) says when. The simulated and virtual drives of the tests cannot answer these.

- Use the published image of the release candidate, exactly this version from the first line to the last, and tapes that may be erased.
- Write into **Result**: "passed" or "failed", the date, and the number if one is asked for. A fault gets an issue, and its link stands here. Write "not tried" with the reason if something is missing, such as a second drive. An empty field means that nobody has done it.
- No serial numbers, host names or paths of your own: this page is public.
- A number that a page for users names goes there too. `make hardware-comments` lists those sentences.
- What an earlier version has shown stands here with that version. It does not count for the release: the line has to be done once more. [What the real drive has shown](hardware-runs.md#what-the-real-drive-has-shown) has the details.

| | |
| --- | --- |
| Version | |
| Drive, firmware and generation of the tapes | HP Ultrium 3000, Z64D, LTO-5 |
| NAS: system, processor, memory | |
| From, until | |
| Signed by the owner | |

## Measurements

The runs of [hardware-runs.md](hardware-runs.md), which has the steps and what must be seen in each.

| Do | Must be seen | Result |
| --- | --- | --- |
| Runs 0 and 1: the drive, and LTFS in the container | "read back after a new mount and the same as written" | passed on 2026-12-30 with an earlier version |
| Run 2: throughput | the speed through LTFS, and how slow a source may be before the tape stops | done on 2026-12-30 with an earlier version: 129 MB/s. How slow a source may be is not known, because the counter of the drive does not show its stops |
| Run 3: reading the drive while it writes | the drive answers, and the writing does not become slower | done on 2026-12-30 with an earlier version: it answers, and the speed is 96 % |
| Run 4: power cuts | nothing is lost from the sessions that were closed; the time of `ltfsck` on a nearly full tape that LTFS was killed on | failed with v1.0.0-rc1 on 2026-12-31 and 2027-01-01: after three cuts during a write, the tapes had no end of data, and `ltfsck` repaired neither of the two on which it was tried. The files of a closed session could still be read. tapeshelf treats such tapes in another way since then; see "After a power cut" below. With `tapeshelf lab` of v1.0.0-rc2 on 2027-01-02: nothing was lost from the closed sessions, also after three cuts during the unmount, and `ltfsck` repaired the tape after LTFS was killed and after the container was killed. The cuts while a tape is only read and while nothing is written, and a nearly full tape: not tried |
| Run 5: the wrong tape, ERASE and cleaning | what its table says. No tape of the library is ever offered for erasing | |
| Run 6: snapshots on three tapes | what its table says | |
| Previews, without the drive | files in a second, and memory | |
| `make test-hw`, on a computer with Go, LTFS and the drive, with `TAPESHELF_HW_FILL` | all tests pass | |
| `make test-scale` on the NAS | it passes; the numbers go into [performance.md](performance.md) | |
| `TAPESHELF_TEST_IMAGE=<the image> make test-image` on the NAS | it passes | |

## Install and the first tape

| Do | Must be seen | Result |
| --- | --- | --- |
| Follow [Install](install.md) on the NAS, step by step | each step shows what the page says | |
| Follow [First setup](user/first-setup.md), with **Run test** | the drive with its model, firmware and hours; the test passes | |
| Archive a collection of real files, among them small ones, names with accents and one very large file | the job ends with every file verified; note the time | |
| Restart the container while it writes | the job goes on by itself, and every file is verified | passed with v1.0.0-rc1 on 2026-12-31, at 447 GB. But LTFS was cut off during the unmount, which later versions wait for; so do it once more |
| Restore a file from the end of the tape, and a folder | the content is the same, with owner and times; note the time | a folder with 11 files on 2026-12-30 with an earlier version: content and times were right, the owner was not restored. A file from the end of a full tape: not tried |
| Leave a tape in the drive for some days, and let the next job begin at night | it begins without anybody there | |
| Let the drive give a tape out by itself | the tape comes out, and the page says so | |

## A full tape

| Do | Must be seen | Result |
| --- | --- | --- |
| Let a collection fill a tape to its end | the job closes the tape and asks for the next one; note how much fits, and the time to write and to read back | passed with v1.0.0-rc1 on 2027-01-01: 1,404.1 GB, written in 3 h 7 min and read back in 2 h 53 min |
| Check this tape, as in the yearly check | every file is read; note the time | passed with v1.0.0-rc1 on 2027-01-01: 11,314 files in 2 h 51 min |
| Copy it with one drive through `/staging` | the copy is verified; note the time and the room on the disk | |
| Declare the tape lost, and rebuild it from its copy | the new tape has every file, and the old one is replaced | |

## Without tapeshelf, and without the catalog

| Do | Must be seen | Result |
| --- | --- | --- |
| Follow [Reading a tape without tapeshelf](user/without-tapeshelf.md) on another computer, from the first to the last command | the files have the right checksums | only step 4 of the README, with v1.0.0-rc1 on 2026-12-31: all 20,079 files had the right checksums, and 72 had a wrong date, which is corrected |
| Start with an empty data folder and recover the catalog from the newest tape | collections, tapes and files are back; note the time | passed on 2026-12-30 with an earlier version: 20,079 files, and 37 s to read the catalog |
| Go back to a nightly backup, and read a tape that was written after it | the catalog knows its files | |
| Archive a collection with an [exporter](exporters.md), such as the one for RomM, and open `/_tapeshelf/summary/index.html` from the mounted tape in a browser | the titles and pictures are there without a network | |
| Open the page with the photos from a tape | the pictures show; note how long that takes | |

## After a power cut

Use tapes that may be lost. Run 4 of [hardware-runs.md](hardware-runs.md#run-4-power-cut) has the commands to look at a tape between the steps. Nothing may repair a tape without an end of data, and nothing may write to it.

| Do | Must be seen | Result |
| --- | --- | --- |
| Load a tape that lost its power while files were added to a closed session | the drive says that the end is missing; no program of LTFS starts; every file of the closed session has the right checksum | only with `tapeshelf lab` of v1.0.0-rc2, on 2027-01-02: the data partition has no end, and all 60 files had the right checksums, read without LTFS in less than 4 minutes. In the product: not tried |
| Add files to an open tape, of whose files some are gone from the NAS, and cut the power of the drive and the NAS during the write | the card "has no end of data"; no repair; the job goes on with a blank tape; the files that only the old tape has come back with the right checksums; note the time | |
| The same with the power of the drive alone | the same | |
| The same with the drive in another computer | the same | |
| Cut the power on the first tape of a collection, before anything on it has counted | the tape is retired; after ERASE, the cartridge takes a whole job | |
| Cut the power while the tape is unmounted, several times | note which partition has no end, and whether the files can be read | only with `tapeshelf lab` of v1.0.0-rc2, on 2027-01-02, three cuts of the drive alone: after two, both partitions had their end. After the third, the index partition had none, and the list came from the data partition. Every file that was compared was right each time: 10, 2 and 5,286. In the product: not tried |
| Cut the power while a tape is only read, and while one is mounted and nothing is written | note what the drive says about the end | |
| Kill LTFS, restart the container, and pull the cable, each during a write | the drive says that the end is there, and the job goes on with the same tape; note the time of the repair, also on a nearly full tape | only with `tapeshelf lab` of v1.0.0-rc2, on 2027-01-02: after `kill -9` of LTFS and after `docker kill` of the container, the end was there, and the repair took 273 and 241 s. The cable, a nearly full tape, and a job that goes on: not tried |
| Follow [If LTFS refuses a tape after a power cut](user/without-tapeshelf.md#if-ltfs-refuses-a-tape-after-a-power-cut) on such a tape, with the write-protect switch closed | the manifest and a file come back with the right checksums | |

## Around the drive

| Do | Must be seen | Result |
| --- | --- | --- |
| Print a sheet of cartridge labels and measure one with a ruler | the size is that of the page, and the label fits into the recess of the cartridge | |
| Put a labelled cartridge into the drive and take it out again | it loads and comes out without catching | |
| Scan the code on the label of a case with a phone | the page of this tape opens | |
| Let a job ask for a tape while you are away from the computer | the message arrives on the phone and names the tape | |
| Use tapeshelf through the reverse proxy with sign-in | only who has signed in sees a page, and pages change by themselves while a job runs | |
| Pull the cable of the drive, or switch it off, while it writes | the job waits, and goes on when the drive is back | |
| Install the next version over this one, as in [Upgrade, and go back](install.md#upgrade-and-go-back), and go back once | the catalog is as before each time. Try it with a second release candidate, or with an image of your own | |

## If you have the hardware

| Do | Must be seen | Result |
| --- | --- | --- |
| A second drive: connect it while tapeshelf runs, copy a tape from drive to drive, and let each read a tape of the other | it is found without a restart; the copy is verified; note the time | |
| A drive of a newer generation: read an old tape, and [move a collection](user/new-drive.md) to new tapes | every file is on the new tapes | |
| [A drive in another computer](user/another-computer.md): write a tape over the real network and through the proxy | the speed, and how often the tape stops | |
| The same, and pull the network cable while it writes | the computer finishes what it has, and the job goes on afterwards | |
| The same, and switch off each of the two computers once | the job goes on, or asks what to do; no file is wrong | |
| The same, with sleep, and with the switching off after the last job | note whether the drive and LTFS survive sleep | |
