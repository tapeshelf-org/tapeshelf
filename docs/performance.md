# Performance

How fast the catalog is at the size that it is made for, five million files (risk 5 in `docs/implementation-plan.md`). The check is outside the 15-minute suite on purpose: `make test-scale` runs it, among the other checks of volume and speed of the tier `scale`. The gating suite keeps fast stand-ins: `TestCatalogQueryPlans` in `internal/store` asserts that the queries use their indexes, `TestBytesPerFile` measures the size with 50,000 files, and `TestHousehold` checks the generator with 20,000.

## What is measured

`TestCatalogOfFiveMillionFiles` in `test/scale/catalog_test.go` fills a catalog with `catalogtest.FillHousehold` and measures it. The catalog has:

- **Four collections**, one for each top folder of `catalogtest.Files`, with 83,698 items in 273,749 folders: games (2.25 million files in 64,406 items: disc images with long names and folders of screenshots), photos (1.25 million in 3,143, a Photos collection: NEF files with a small file next to each), projects (1.1 million source files in 2,612, in deep folders) and docs (0.4 million PDFs in 13,537).
- **23 tapes**: 12 first copies, with a tenth of the files on each and the small files in packs, second copies of the 8 tapes of games and photos, and one more tape each for games, photos and projects with what the second scan found.
- **A second scan a day later**, which found 61,216 files changed, so that they have a past version on tape, 4,188 new, 84,082 deleted, and 66,641 renamed, in about 1,050 folders that have another name now. What changed in docs waits for a tape.
- **At the end, a third scan** (`checkGoneOnTapes` in `test/scale/gone_test.go`) that deletes a quarter of the files still there, so that 1.4 million are gone in 258,000 folders, and then five tapes are marked lost. In between, the migration plan's count of what a move keeps (`Collections.GoneOnTape`) is measured.

It fails the run if:

| Check | Threshold |
| --- | --- |
| any request of a page or of the API (a page of 100 entries, one lookup) | 100 ms; a slower one is tried twice more, and the fastest try counts |
| the compressed copy of the catalog for a tape (`Backups.Export`: `VACUUM INTO`, then zstd) | 5 minutes, and another writer waits for 1 second at most |
| the size of the catalog | 400 bytes for each file |
| the index of the search | 15 bytes for each file; another writer waits for 1 second at most while it is made again |
| the migration `add_moved_tapes` | comes to the same sums as the triggers |
| what a move keeps of what is gone (`Collections.GoneOnTape`), with all tapes and with five lost | the same as `CountGoneOnTapes` and as a count of the test's own, from the places on tape |
| the migration `add_kept_files` | comes to the same sums as the triggers |
| what only older copies have (`Library.OnOlder` and `Library.Exposure`), the first time | 10 seconds |
| the migration page, Overview, Tapes and Places & trips after that | 100 ms |

To run it alone and see the numbers (11 minutes on the computer below, 15 with the third scan):

```bash
go test -tags scale -count=1 -v -run TestCatalogOfFiveMillionFiles ./test/scale
go test -tags scale -count=1 -v -run TestCatalogOfFiveMillionFiles ./test/scale -args -files 200000   # smaller, to try something
```

In `make test-scale` it runs with the other tests of `test/scale` and next to the other packages of the tier. The whole tier took 24 min 43 s of its 30 minutes on the computer below, with a load of 15 to 21 at the start from other programs; `test/scale` took 1,482 s, against 1,378 s with the search test that it replaces. `make test-scale` shows only the output of a test that fails. The catalog needs about 5 GB in the temporary folder while it runs: 1.6 GB for the database, the same for the copy for a tape, and 0.8 GB for the compressed copy.

## Results

Measured on 2026-12-21 with this change on top of commit `1b07b5f8`, on an Apple M5 Pro (18 cores, 64 GB of memory, internal SSD), macOS 27.0.1, Go 1.26.8, with `nice -n 5`, one run after the other and nothing else of this project running. Other programs kept the load average between 1.5 and 3.3 (the log has it every minute). The numbers are the median of three runs, which differed by less than 10 %. Everything came from the cache of the operating system, because the catalog is smaller than the free memory.

Requests, each for one page of 100 entries or one lookup, the slowest of up to 20 pages:

| Request | Time | |
| --- | --- | --- |
| a folder with its subfolders and their counts (`catalog.Tx.List`): `games/retro/psx`, about 13,000 subfolders | 1.3 ms | |
| the same, only what the first tape has of it | 3.0 ms | |
| a filter: only on tape, in `projects` | 12 ms | 24 found in 20 pages |
| the page Files (`Collections.Files`) of `games/retro/psx` | 3.8 ms | |
| the same with the filter only on tape, in `photos` | 37 ms | the slowest request; 53 found in 7 pages |
| where is this SHA-256 (`FindSHA256`), 1,001 hashes | 0.06 ms in the middle, 0.34 ms at most | |
| a tape in the order of its places (`TapeEntries`) | 1.0 to 4.5 ms | |
| all 505,708 paths of a tape, for its manifest (`TapePaths`) | 4.8 s | not a request of a page |
| a search by a part of a name (`catalog.Tx.Search`), 25 texts | 0.2 to 15 ms; 3 ms for most | `d.ts 16 stream` is the slowest |
| the same in Find and restore (`Collections.Search`): `castlevania 12` | 14 ms | |
| Find and restore: 100 selected entries (`Collections.Selected`), 80 files, 10 items and 10 folders with 2.5 million files | 4.4 ms | |
| What changed: the sums (`Collections.Changes`) | 0.4 ms | |
| What changed: the files (`ChangedFiles`, as `GET /changes`), new, moved or deleted, in all or in one folder | 0.3 to 3.5 ms | |

Writing, the size and the copy for a tape:

| What | Result |
| --- | --- |
| filling the whole catalog | 10 min 20 s |
| the first scan, 5 million new files without hashes (`RecordScan`) | 80 s, 62,800 files/s; the last tenth 66,700 files/s; the longest transaction of 2,000 files 292 ms |
| writing them to tapes (`RecordWritten`), with the hashes | 5 min 24 s, 15,470 files/s; the longest transaction 441 ms |
| reading them back (`Verified`) | 54 s |
| the second copies of the 3.5 million files of games and photos, on 8 tapes | 73 s |
| the second scan: changed and new files | 20,100 files/s |
| the second scan: deleted files | 30,600 files/s |
| the second scan: renamed files (`Found.MovedFrom`) | 10,900 files/s, so 66,641 take 6.1 s, in transactions of 2,000 that take 0.2 s each |
| the size | 1,612 MB, 322 bytes for each file, of which 5.9 for the search |
| the copy for a tape (`Backups.Export`) | 7.8 s, 773 MB; another writer waited for 5 ms at most |
| the index of the search made again for all files (`IndexFiles`) | 16 s; another writer waited for 103 ms at most |
| the migration `202612202200_add_moved_tapes` on an older catalog with these files | 9.4 s, for 10,978 sums, at the start of the server, before it answers |

What a move keeps of what is gone, measured on 2026-12-21 on the same computer with tapeshelf-cqg.89 on top of commit `2bea55e1`, one run, with a load of about 4 from other programs. The third scan deleted half of the files then, so that 2.6 million were gone in 273,000 folders. The whole test took 15 min 27 s, and filling the catalog 11 min 42 s. With half of them, the tier `scale` went over its 30 minutes once while another `make ci` ran, so the check deletes a quarter now; on a computer with a load of 20, that took 1.4 million files 91 s, and the count of what a move keeps 2.7 ms:

| What | Result |
| --- | --- |
| what a move keeps, for all collections (`Collections.GoneOnTape`, for the migration plan and the move page), 2.6 million files gone | 1.9 ms the first time, 0.07 ms after five tapes were lost. It reads `dirs.kept_files` of each root |
| the same, counted from the files (`CountGoneOnTapes`, what the plan asked before) | 5.4 s |
| the third scan: 2,460,059 deleted files | 23,000 files/s. On a catalog of a million files, the same step took 31,200 files/s with the triggers of `add_kept_files` and 38,200 without them, in one run each on a busy computer |
| marking a tape lost (`Library.Mark`) | 1.3 to 11.7 s, for tapes with up to 500,000 files; on a million files as fast as without the triggers |
| the migration `202612212330_add_kept_files` on an older catalog with these files | 9.4 s, for 415,165 folders, at the start of the server, before it answers |

What only older copies have, measured on 2026-12-23 on the same computer with tapeshelf-cqg.118, one run for each row and a load of 2 to 6. The 8 second copies, with 3.5 million files on them, were older copies, and each had a file that the newer tape lacks (`checkOlderCopies` in `test/scale/older_test.go`; in the whole test, some of these tapes are lost by then):

| What | Result |
| --- | --- |
| the migration page before, every time (`SumOnOlder` for each tape) | 2.5 s; 6.2 to 6.8 s for the first time |
| the first answer now (`SumOnlyBeside`) for all 8 tapes; Overview, Places & trips and the migration page share it | 1.1 s, and 2.9 s if no pack is the same on two tapes, as after a recovery of the catalog. 2.8 and 7.5 s if the system has nothing of the catalog in memory |
| the migration page after that | 1 to 4 ms |
| Overview, Tapes, Places & trips after that | 1 to 3 ms |

The answer is kept in memory until something changes on these tapes, so somebody waits for the first one after each start of the server. A catalog without older copies has nothing to compare.

Which files are left only where the last check could not read them (`CountLeftUnreadable`), measured on 2026-12-23 on the same computer with tapeshelf-cqg.122, one run on a catalog of a million files and a load of about 3 (`checkLeftUnreadable` in `test/scale/unread_test.go`). The pages before a rebuild and a move ask it each time:

| What | Result |
| --- | --- |
| no tape has a file that a check could not read, as nearly always | 0.4 ms |
| a lost tape, and 1,000 files that cannot be read on its second copy | 2.6 ms |
| the same with 10,000 files | 25 ms |

It begins with what is unreadable, so it grows with that and not with the catalog.

A nightly backup makes the same copy as the one for a tape, without removing what must not leave the house, so it takes about as long.

## What was changed, and what is open

- **No threshold was missed**, and nothing needed another index, so the schema has no new migration. The slowest request takes 37 ms. It is the filter "only on tape" in a folder where most files are on the NAS: the list looks into the folders with `gone_files` until it finds a file ("Lists and search" in `AGENTS.md`), so it grows with the folders that have nothing to show.
- **The page cache.** The writer has 64 MB (`openPool` in `internal/store/store.go`). With 256 MB, filling the catalog took the same time (5 min 21 s to write instead of 5 min 24 s, the scan 80 s as before), so the 64 MB stay. Writing is limited by the processor, by the triggers that keep the totals, and not by reading pages. The readers keep the default of 2 MB each, which was enough here, because the operating system had the whole file in its cache; on a NAS with less memory than the catalog that is not so, see below.
- **Prepared statements** were already kept for each connection (`statements.go`), so a loop of the same query in a transaction compiles it once. With `synchronous = FULL`, a commit waits for the disk; the transactions of 2,000 files of the scan and of the writing took 0.3 and 0.44 s at most here. That includes the moments when SQLite moves the log of 40 MB into the database, which a commit does.
- **Renamed files** cost more than new ones: 10,900 files/s against 20,100 for changed ones, because the triggers of `add_moved_tapes` look for the tapes that have its content under the old path. That is fine for a scan, which spends more time on the NAS.
- **`TestItemsOfManyFiles`** takes 13 s alone on this computer, against 67 s on a busy one; the difference was the load.
- **`make test-scale` fails on `main`** for reasons that have nothing to do with the catalog: some cases of the archiving job in the thorough mode, and `TestPlanOfAMillionItems`. That is tapeshelf-v0j.

## Not measured here

- **The NAS.** Its processor is slower, it may have less memory than the catalog has bytes, and its disk syncs slower. Run the test once on the NAS itself before the first release and add the numbers here: above all the longest write transaction, which grows with the time of a sync, and the first request after a start, when the operating system has nothing of the catalog in memory.
- **A choice for five million items** (`catalog.Tx.Choose`). The household has about 90,000 items; `TestChoiceOfAMillionItems` measures a million.
- **The memory of the scanner** for a large rename of different files: the catalog side is above, the walk through the NAS is in `internal/scan`.
- **The pages as HTML.** The requests above go to `internal/collection` and `internal/catalog`, without templates. `TestRestoreFromALargeCollection` measures the page Find and restore through HTTP with 300,000 files.
