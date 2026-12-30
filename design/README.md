# Design mockups

56 static screens, the UI reference for tapeshelf. Open `screens/index.html` in a browser to click through them (sidebar and links work), or look at the PNGs in `screenshots/` (full-page, 1440 px wide; setup and recovery wizards 1280 px).

The screens are plain HTML with inline styles, exported from the design canvas. Each file repeats the sidebar and the shared `<style>` block, so a change to the sidebar has to be made in every file. When the app is built, these files are the reference for the templ components, not code to reuse.

All data shown is sample data: an install that has run for a year, on Dec 18, 2026 (except the setup row, which is a fresh install). PS5 and PS4 keep 2 copies only to show the feature; see `docs/product.md`.

## Setup: a fresh install (separate scenario)

Starting or skipping the first tape both end setup on Overview; if skipped, the drive card says "Insert a blank tape to start".

| # | File | Screen | Shows |
| --- | --- | --- | --- |
| 1 | `SetupDrive.html` | Setup: drive | drive found, self-test, LTFS version |
| 2 | `SetupStorage.html` | Setup: storage | `/storage` and `/data` mounts, compose snippet with env vars |
| 3 | `SetupSources.html` | Setup: your data | scan of `/storage`, suggested collections, folders left out |
| 4 | `SetupAddFolder.html` | Setup: add folder | folder browser dialog, which collection a folder joins |
| 5 | `SetupPlan.html` | Setup: plan | order of writing (drag, arrows, "Later"), tapes needed, reminders |
| 6 | `SetupFirstTape.html` | Setup: first tape | blank tape found → T001, steps, Start or Skip |
| 7 | `FirstDay.html` | Overview · after setup | "Setup is done" checklist, plan as dashed volumes, tape 1 writing |

## Everyday (one year in)

| # | File | Screen | Shows |
| --- | --- | --- | --- |
| 8 | `Home.html` | Overview | tiles, one row per collection with its volumes, drive, next up |
| 9 | `Collections.html` | Collections | every collection, volumes and copies, items kept for later (PS4), folders not in a collection; the link “Summary” where there is an exporter |
| 10 | `CollectionEdit.html` | Collection settings | items depth, packs, new items by themselves or by choice, fill thresholds, copies, previews, the exporter, label name |
| 11 | `NewCollection.html` | New collection | kind (Archive / Snapshot / Photos), folders, preview size, "Let me choose the items first" |
| 12 | `TapesSimple.html` | Tapes | all tapes, copies, place, status; side panel for one tape, with the link “Summary” |
| 44 | `JobsBuffer.html` | Jobs · a buffer would help | the first job stops the tape again and again: how often, what that does, what a buffer changes and how long it takes; below the line, the note after the next job |
| 45 | `Buffer.html` | A buffer for slow folders | what happens now and what would, the steps for this case with the lines for compose.yml, and what is known about the folder; below the line, the folder after the new start |
| 13 | `JobsSimple.html` | Jobs | running job with steps, queue with reorder, not queued yet, done; below, two states of the step “Summary” |
| 14 | `Changes.html` | What changed | new / moved / deleted compared with the tapes, per collection |

## Browse files, photos, restore, copies and places

| # | File | Screen | Shows |
| --- | --- | --- | --- |
| 15 | `CollectionFiles.html` | Files by collection | folder tree, which tape each file is on, file metadata |
| 16 | `TapeFiles.html` | Files by tape | everything on one tape, where on the tape; the link “Summary” if the exporter knows something on it |
| 17 | `PhotosBrowse.html` | Photos | month grid of previews, selection across tapes, preview settings |
| 18 | `Restore.html` | Find and restore | catalog search, restore destination, tape needed |
| 19 | `Snapshots.html` | Projects & docs | snapshot chain on one tape, restore as of a date; the numbers lead to `RestoreAsOf.html` |
| 20 | `CopyTape.html` | Copy a tape | tape-to-tape copy steps |
| 21 | `Transfers.html` | Places & trips | next trip, packed / arrived, places, history |
| 22 | `LabelsCol.html` | Print labels | A4 sheet layout, label sizes, a sticker or a paper insert for the case, what to buy, printer offset |

## When something goes wrong

| # | File | Screen | Shows |
| --- | --- | --- | --- |
| 23 | `InsertTape.html` | Jobs · insert a tape | waiting for a blank tape, wrong tape inserted, what each kind of tape does |
| 24 | `Problems.html` | Jobs · problems | power cut, unreachable folder, write error, failed yearly check |
| 25 | `TapeLost.html` | Mark a tape lost | lost / damaged / destroyed, where the files still are |
| 26 | `Rebuild.html` | Rebuild a damaged tape | sources for every file, new tape |
| 27 | `RebuildCatalog.html` | Recovery: catalog | rebuilding `/data` from the tapes |

## Settings, and a new drive

| # | File | Screen | Shows |
| --- | --- | --- | --- |
| 28 | `Drives.html` | Settings · drives | drive health, roles, generation compatibility, a tape that comes out by itself (drawn switched on; it is off at first), how files get to a tape and what goes through the buffer, compose rules |
| 29 | `SettingsNotify.html` | Settings · notifications | ntfy / email / env-locked values, what to send, quiet hours |
| 30 | `SettingsAccess.html` | Settings · access & API | sign-in via proxy, API tokens |
| 31 | `SettingsCatalog.html` | Settings · catalog | per-file metadata, tape numbers, catalog backup, previews |
| 32 | `HomeDrive.html` | Overview · new drive | banner when a second drive appears |
| 33 | `DriveChange.html` | Moving to LTO-7 | what changes per collection, keep both or replace |
| 34 | `MigratePlan.html` | Move collections | copying collections onto new-generation tapes |
| 35 | `MigrateVerify.html` | Verify and replace | verification, replacing tapes, marking old ones |

## Added later

| # | File | Screen | Shows |
| --- | --- | --- | --- |
| 36 | `ChooseItems.html` | Collection · choose items | which items go on tape and which are kept for later, by folder or one by one; what the choice needs before it is saved; what happens to new items |
| 37 | `CollectionSummary.html` | Summary of a collection | what the exporter knows about each game: covers, search, filters, one entry opened; the menu for one tape; a tile without a picture, one whose files are gone from the NAS, one not on tape yet |
| 38 | `CollectionSummaryFailed.html` | Summary · the exporter failed | the warning with “Try again” above the last good summary; two filters in use; an entry that is gone from the NAS, opened |
| 39 | `CollectionSummaryList.html` | Summary · a list | documents without pictures through the same mechanism, with columns from their fields; nothing is on tape yet |
| 40 | `CollectionSummaryNone.html` | Summary · no exporter | what an exporter is, and where to add one |
| 41 | `TapeSummary.html` | Summary on a tape | the page `/_tapeshelf/summary/index.html` of T007, opened from the tape without tapeshelf; a search |
| 42 | `CollectionSummaryTape.html` | Summary · one tape | T007 chosen in the menu above the frame: the entries that the tape has, where it is, and which summary is on the tape itself; no drive is needed |
| 43 | `TapeCase.html` | The code on a case | what a phone shows after scanning the code of T007: where the tape is and belongs, and the link “Summary” |
| 46 | `CollectionSummaryPanel.html` | Summary · the panel of an entry | tapeshelf shows the chosen game beside the frame, with its versions, its tape and “Restore”; the frame only marks it |
| 47 | `SummaryPanelStates.html` | Summary · the states of the panel | the panel for one tape, two copies, a lost tape, no tape yet, a game that is gone from the NAS, a folder on two tapes, and several selected; a sheet, not a page |
| 48 | `RestoreSummaries.html` | Find and restore · summaries | the strip “In summaries” above the files, with a game ticked; below, an opened stack, hits in two collections, and entries without pictures |
| 49 | `SummaryPhone.html` | Find and restore on a phone | three windows of 390 px, from “tomba” to the last button, and the panel over the page Summary; a sheet, not a page |
| 50 | `RestoreAsOf.html` | Files → Search, in the past | Projects & docs as it was on Jun 30: what was deleted by Sep 30, by folder, selected and restored without knowing a name |
| 51 | `DrivesAgent.html` | Settings · a drive on another computer | the computer with the drive (address, since when, versions, what was sent), its spool and when the tape starts, the slowest part of the way and what it means for a full tape, how to connect one; below the line, the computer off, back while its drive still finishes, and a computer that was refused, with the other reasons |
| 52 | `JobsAgent.html` | Jobs · the computer with the drive is off | “3 jobs wait. Switch on the computer with the drive.” with the time they take; the same card is on Overview; below the line, a job with what the tape has and what waits in the spool, and the job after the connection has ended |
| 53 | `CollectionEditSnapshot.html` | Collection settings · tapes for a chain | how many tapes a chain of snapshots may take: for 1, 2 and 3 tapes, how often a full copy comes and how many snapshots one lost tape damages; what the next snapshot writes; below the line, a lower number than the chain has, and how the numbers are counted |
| 54 | `SnapshotsChain.html` | Projects & docs · a chain on three tapes | one chain on T009, T010 and T011: a bar for each tape, which other tapes a snapshot needs, a restore from two tapes, and what each lost tape would damage |
| 55 | `TapeLostChain.html` | Mark a tape lost · in the middle of a chain | T010 of that chain: which snapshots stay whole, which lack files and which are gone; what tapeshelf does next |
| 56 | `JobsBars.html` | Jobs · the buffer and the tape | five states of the card of a job: files are collected while the drive waits on purpose, with a mark where the tape starts; writing, with what waits; reading back; a job that is larger than the buffer; nothing arrives. And the card of the drive |

47 and 49 are sheets with several states and windows, and 41 is the page on the tape itself, so no address of tapeshelf shows them. The upper parts of 51 and 52 are in the demo scenarios Another computer and Computer off. `internal/web/demo/screens.go` has the reason for each, and the page of every other mockup. With `TAPESHELF_DEMO=1 make run`, http://localhost:8420/dev/screens lists them with links.

53 to 55 show chains of snapshots on several tapes. The data of all three are other states of Projects & docs, not the everyday one, in which T009 is a chain on one tape and T010 and T011 belong to other collections:

- 53 has 1,300 GB on LTO-5, and about 30 GB of changes every 3 months. A tape holds 1,425 GB for files, of which 0.5 % is never planned, so n tapes have room for n × 1,418 − 1,300 GB of changes: about 120 GB, 1.5 TB and 3 TB. Divided by 30 GB, that is 4, 51 and 98 snapshots in a chain, each 3 months after the one before: a full copy every 1, 12 and 24 whole years.
- 54 and 55 have a full copy of 900 GB, and about 240 GB of changes every month. With the 1,300 GB of 53, a chain would need twelve years for its third tape.

The summary screens have notes in violet that begin with “mockup:”, and a dashed line of the same colour around what is inside the frame. Both are only in the mockups. The covers are drawn from plain shapes; no real cover art is used.
