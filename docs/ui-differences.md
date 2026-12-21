# Differences between the pages and their mockups

`make screenshots` puts every page of demo mode next to its mockup in `test/screenshots/index.html`. The pages differ from the mockups in the ways below, on purpose. `docs/product.md` wins over a mockup, so a page that follows it is right; the mockups are not redrawn for each such change. A difference that is not listed here is a mistake.

`internal/web/demo/screens.go` maps each mockup to its page and scenario, and says why 41, 47, 49, 51 and 52 have no page.

## On every page

- **The box "Demo data"** in the sidebar, or above a wizard, with the links to the other scenarios. Only demo mode has it.
- **The sample data of the fixture**, not that of the mockup, where they differ in what does not matter: made-up file names, the covers of the summaries (plain shapes in the fixture, drawn titles in the mockups), the order of a list. The numbers of the household are the same; `internal/app/fixture/fixture_test.go` compares them with the mockups.
- **Numbers with three digits**, such as "1.30 TB" where a mockup has "1.3 TB": `format.Bytes` gives every size three significant digits, and below 1 TB in GB, so the drive on 13 has "350 GB free before this job, 254 GB after" where the mockup has "0.35 TB" and "0.25 TB", and the plan on 34 has "630 GB" where it has "0.63 TB". Only the box of a tape on 01 is quoted as the maker prints it, "1.5 TB" and "3 TB", as in the mockup.
- **Dates in native fields**, such as the date of the next trip, look as the browser and its language show them.
- **Buttons with an outline are 2 px higher**, because all sizes include their border (`AGENTS.md`, "Styles").
- **Texts.** The words of a page are in `internal/web/copy`. Where they differ from the mockup, they were changed with the rule in `docs/product.md` that they explain.
- **Dates and times as `internal/web/format` writes them** (`AGENTS.md`, "URLs, words and formats"): a date of this year has no year ("Dec 12" where a mockup has "Dec 12, 2026"); a time that may stay on the page for hours is a date and a time ("catalog synced Dec 18, 21:21" where a mockup has "3 min ago"); a time near now is relative ("19 min ago" where a mockup has "today 21:05"); an estimate is rounded by `format.About` ("about 23 h" where a mockup has "about a day").
- **Copies and previews as `docs/product.md` has them** (the decision of the owner of 2026-12-19): pages offer 1 or 2 copies, 3 only through the API; there is no choice of how copy 2 is made, because it follows from the kind; previews and their settings are only in Photos collections (03, 10, 11, 31).
- **A button "Copy"** below each block of text that is meant to be pasted into compose.yml or a terminal.
- **The warning that tapeshelf has never used a real tape drive** (01, 28), until the first test on one; `internal/web/copy/settings.go` says when it goes.
- **Notes that only demo mode has**: the box "Demo data", "An example from some weeks later" above the pages about one collection in the scenario Migration (35, `docs/product.md`, "Demo mode"), and "This is an example. Nothing has happened to the catalog of this household." on Recovery (27).
- **The notes in violet** that begin with "mockup:", the states below a dashed line, and the dashed frames of the summary screens are only in the mockups.

## More than the mockup shows

Behaviour that `docs/product.md` added after the mockup was drawn. The page shows it with the primitives that it has, and nobody redrew the mockup:

| Screen | What the page has |
| --- | --- |
| 01 Setup: drive | the serial number, the line about an optional test that erases only a blank tape; the hours switched on instead of head hours, and no card of the controller, because the kernel and the drive say only these ("Tape drives"); only the generations that LTFS can use ("Generations"); the lowest speed of the drive next to a network of one gigabit |
| 02 Setup: storage | without /staging in the fresh install (the scenario of 44 and 45), so the slow cloud mount is named first with "Show me how", and /staging is marked as missing; the whole compose.yml of `docs/install.md`, in two equal columns; the notes count the mounts that the table has |
| 03 Setup: your data | the tapes of each collection in its box of items, and no total of tapes ("Your data": the number in the dialog is an estimate); packs on every card; each "Why" from the rules of "Suggestions"; the folders left out on purpose below the others; the schedule and the command of a snapshot as facts; in the box "Always left out", when the scan that counted began, which patterns no scan has counted yet, and a line about how a pattern matches, but no link "See the files", because the catalog keeps nothing of what a pattern leaves out ("Names that are always left out") |
| 04 Setup: add folder | one folder at a time; what each folder belongs to before it is chosen; every collection as a choice: the one of the dialog, the guess and a new one as cards, the others as a short list of names below them, where the mockup has Projects & docs as a card ("Your data", the decision of the owner of 2026-12-21); the subfolders as a choice ("Folders") |
| 05 Setup: plan | the hours for what is waiting, not for full tapes; the reminders as facts when compose.yml sets them; "Reset to our order" only after a change |
| 06 Setup: first tape | what Skip does, and the time of the first tape as `format.About` estimates it |
| 07 Overview after setup | the card "The tape keeps stopping" when a buffer would help (`askbuffer`); the folders without a collection as on 08; "Nothing yet" on tape and no copy before the first tape was read back ("The first day"); the hours as on the plan |
| 08, 32 Overview | how much has every copy in one place ("Data with every copy in one place") |
| 09 Collections | the folders that are left out on purpose, below those without a collection; the reasons from the rules of "Suggestions"; the limit of an open volume of each collection; "Suggested: 2 copies." on the card of an archive or photos with 1 copy, and nothing of the kind for snapshots ("Settings and their defaults") |
| 10 Collection settings | the colour of the labels, the folders as the first box; the name on the labels instead of a pattern; why the kind is fixed; what stopping and deleting do; the warning about exporters; "Suggested: 2 copies." in place of "A second copy in another place protects against fire or theft.", only for an archive or photos with 1 copy |
| 11 New collection | the colour of the labels, an estimate of what it would archive, "Keep the place where a photo was taken"; the size of a preview for each file; the settings behind "Show these settings"; the folders to tick; "Suggested: 2 copies." below the defaults of Archive and Photos, while 1 copy stays the default |
| 12 Tapes | a filter above the list, "Change the place or the note" |
| 13 Jobs | the steps of every job, "Not queued yet" with each reason, the box "Blank tapes" with the number to type; the line about problems with a link to Problems; each job in the queue with its size, who added it, when which tape is inserted and how long it takes ("The page Jobs"); the names in Done lead to the log, and a late job says from when until when; "Add to queue" for copy 2 of PS4 Vol. 2, which needs a blank tape, with "queued now, it comes after the jobs for T010, T011 and T106, which get the blank tapes first" ("Copying a tape", the decision of the owner of 2026-12-21) |
| 14 What changed | a list by folder and the filter of the files; "Moved and deleted files count from the last tape of each collection", which the mockup now says too; moves count files, and a moved folder stands at its old path with where it is now ("What changed") |
| 15, 16 Files | a search inside the folder, folders of the tape with what is on the NAS, the whole list of a folder; in the details of a file, the owner as numbers with the mode ("1000:100 0644" where the mockup has "mikolaj:users 0644") and the whole sha256 where the mockup has "9f2c…41ab" ("Owner, type and extended attributes", the decision of the owner of 2026-12-21); the block where the file or its pack begins, after "Version 1 of 1"; the files of a folder on a tape next to its items, also where some of them wait |
| 17 Photos | "Select whole" above the grid and "Select all" next to a month, how many photos only a tape has, the previews as facts with "Change", because they are set in the settings of the collection; nothing selected, because a selection lives in the tab of the browser ("Selecting photos") |
| 18, 48, 50 Find and restore | the strip "In summaries", what is selected for a restore, a restore as of a date; the folder `/storage/restore/<date>` and the room there ("Where it goes"); "Select all shown" and "Select nothing"; "about" before a size that is an estimate, with the line that says why; the box "Snapshot collections" and the note about ".restored" on all three, as one template has them; in the past, every row of a part up to 200, and the trail of folders that starts with "All folders" ("Looking at the past") |
| 19 Projects & docs | the settings as facts with "Change", because they are on the settings page of the collection; the form "Restore as of" shows what comes back before its button, and restores only into a folder of its own ("Restoring a snapshot") |
| 20 Copy a tape | the box "One blank tape": how many blank tapes the queue needs with this copy, and that the original is only read ("Tapes") |
| 21 Places & trips | a field to put a tape on the list of the trip; a copy that no job makes yet has no number and no tick, but "Make this copy" ("Tape numbers"); "Mark as packed" is off while nothing on the list is ready ("Trips"); each place opens to change its name and distance, to move the drive there, or to delete it |
| 22 Print labels | a shift for each sheet in place of one for the printer, no field for the resolution, no sheet larger than a cartridge label, and when a label counts as printed ("Labels") |
| 23 Insert a tape | the title of the page, the jobs after this one, when the reminder comes, the blank tapes on the shelf, since when the job waits; the caption below the notification quotes the second one when a wrong tape of the catalog is in the drive or was ejected, and says "A wrong tape sends a second one." otherwise |
| 24 Problems | the page is called Problems, and each problem has "Show the files"; an emptied folder counts files and bytes, not items ("Scans") |
| 25–27 Lost, rebuild, recovery | how many files are safe elsewhere, the plan of the spare tapes, the tapes that may be newer than the copy; a link to plan the trip for a copy that is away; the time of every step of a rebuild, also of reading the sources, which 26 now says too ("Rebuilding a volume") |
| 28 Settings · drives | the drive that is new and waits for a decision (scenario Migration), the generations from LTO-5 on, how to connect a computer with a drive; ejecting by itself is off at first ("A tape that no job needs"); when the tape starts in a drive on another computer, under "Writing to a tape" |
| 29–31 Settings | a test message for each channel, the address of tapeshelf, scans and checks, the backups of the catalog with their state; the events of exporters and of a tape that keeps stopping; how the port of the mail server chooses the encryption; a button "Save"; the sign-in as fields with the lock of compose.yml, and when each token was created; deleting the previews of a collection; the box "Always left out" of 03 below the settings of the catalog, outside their form ("Names that are always left out") |
| 33 Moving to LTO-7 | texts that fit every pair of generations ("The drive can slow down that far", "room for 5.73 TB"); every newer generation in "New drive"; the link to the new tapes as designed |
| 34, 35 Move collections, Verify and replace | the sizes of the old tapes only, because what waits goes on the last new tape after the replacement, and the texts say so; snapshots are never moved, without a box to tick ("Drive changes and migration"); the state before Replace: "in catalog" not struck through, "is not needed after that" for an old tape, and "Mark later" and "Print stickers" only after the replacement |
| 36 Choose items | the list in pages of 50, not "Show the other 9" ("Choosing what goes on tape") |
| 37–42, 46 Summary | the frame shows its first screen in a picture, because it scrolls by itself, and starts without a search or a filter; the panel of an entry is beside the frame (38, 39, 42, 46) and has the path, so the line with the path and "Find and restore" above the frame is gone; on 42 the panel also lists the version that T007 does not have, below "Not on T007" ("Summaries", "The panel of an entry") |
| 38 Summary · the exporter failed | the reason in the words in which tapeshelf records it, as a sentence of its own after "The exporter failed on Dec 18." |
| 40 Summary · no exporter | "The file docs/exporters.md of tapeshelf says how exporters work." instead of the link, because tapeshelf serves no documentation |
| 44, 45 Buffer | the queue and the drive of the fresh install around the card; the drive says how much room T001 had before job #1 and keeps after it, as on 13 |

## Less than the mockup shows, or other words

| Screen | What the page has, and why |
| --- | --- |
| 32 Overview | "New" for a drive that is not set up yet is violet, as on Jobs and Settings, where the mockup has the blue of Info: on 32 the drive next to it says "Writing" in that blue, and a new drive that does nothing should not look like one at work |
| 15 Files by collection | "inside a pack of 1.0 GB" where the mockup has "inside pack-0412.tar, 1.0 GB": the catalog does not keep the name of a pack, because a restore finds the pack by its place on the tape |
| 16 Files by tape | no column "Where on tape" in a list of folders, and no size of `/_tapeshelf/`: the catalog keeps no blocks for a folder, and nothing of what tapeshelf writes into its own folder. A folder counts its items only if no other volume has files of it, because the catalog knows only how many items are on some tape; it has no number of packs, and says "120 new" where the mockup has "120 newer ones wait for T011", because a folder that is not an item has no job of its own. "Written" has no number of jobs, because the catalog does not count them for a tape |
| 17 Photos | no pill "Photos" next to the title: `ui.Header` has no place for one, and a new variant of a primitive is a change of its own (AGENTS.md, "Primitives") |
| 30 Settings · access & API | the example calls `POST /api/v1/scan`, "look for new files now", where the mockup queues what waits in PS5: a test runs the example as it is, so it has to work on every instance, also on a fresh install without collections |
| 48 Find and restore · summaries | the panel is as wide as on 18 and 50, where the mockup has 280 to 320 px: one template has all three, and the panel keeps its width while the strip "In summaries" comes and goes |
| 09 Collections | "48,211 files" for Photos where the mockup has "48,211 photos and videos": the catalog counts every file of a collection, also sidecars and other files in its folders, and the page Photos counts its photos and videos; no "+ 3 marked" after "items 2 levels deep" for Retro Games, because the catalog keeps no count of the items marked by hand, and counting them would read the table of files each time the list is loaded, which is every second while a job runs |

## Mockups without a page

They are in the table of `internal/web/demo/screens.go`, which `/dev/screens` shows:

- 41 Summary on a tape: the page on the tape itself, opened without tapeshelf.
- 47 and 49: sheets with several states or windows; golden tests and the test for phones cover them.
- 51 and 52: no scenario of demo mode has a drive on another computer; golden tests render their states. The way of the files there says "when enough has come" where the mockup has "when the spool is full", because the tape starts as soon as it can run without stopping ("Tape drives"). In 51, the drive that is still busy has a full card below its computer, as the drive that writes has, instead of a short one inside the card of the computer, and the card of a computer that is off is followed by the cards of its drives, which are gone; the computer of a drive is a fact of its own, "Computer workshop", not "· in workshop" after the serial number (the decision of the owner of 2026-12-21, "Tape drives").

## Pages that no link leads to

The crawl in `internal/web/demo` starts at Overview and at the setup of each scenario. Three pages of the table are not among those it reaches, and the table says why: 23 (only a notification leads there), 40 (only a collection with an exporter gets a link to its summary) and 43 (the code on the case of the tape leads there).

## Differences still to fix

The review of all pages against their mockups in December 2026 found small mistakes; all of them are fixed, and the ones that stay are in the tables above. Questions for the owner are tapeshelf-cqg.22 to tapeshelf-cqg.32. What the catalog would need for the rest of 15, 16 and 17 is tapeshelf-cqg.82.
