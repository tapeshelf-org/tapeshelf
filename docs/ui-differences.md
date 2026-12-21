# Differences between the pages and their mockups

`make screenshots` puts every page of demo mode next to its mockup in `test/screenshots/index.html`. The pages differ from the mockups in the ways below, on purpose. `docs/product.md` wins over a mockup, so a page that follows it is right; the mockups are not redrawn for each such change. A difference that is not listed here is a mistake.

`internal/web/demo/screens.go` maps each mockup to its page and scenario, and says why 41, 47, 49, 51 and 52 have no page.

## On every page

- **The box "Demo data"** in the sidebar, or above a wizard, with the links to the other scenarios. Only demo mode has it.
- **The sample data of the fixture**, not that of the mockup, where they differ in what does not matter: made-up file names, the covers of the summaries (plain shapes in the fixture, drawn titles in the mockups), the order of a list. The numbers of the household are the same; `internal/app/fixture/fixture_test.go` compares them with the mockups.
- **Numbers with three digits**, such as "1.30 TB" where a mockup has "1.3 TB": `format.Bytes` gives every size three significant digits.
- **Dates in native fields**, such as the date of the next trip, look as the browser and its language show them.
- **Buttons with an outline are 2 px higher**, because all sizes include their border (`AGENTS.md`, "Styles").
- **Texts.** The words of a page are in `internal/web/copy`. Where they differ from the mockup, they were changed with the rule in `docs/product.md` that they explain.
- **The notes in violet** that begin with "mockup:", the states below a dashed line, and the dashed frames of the summary screens are only in the mockups.

## More than the mockup shows

Behaviour that `docs/product.md` added after the mockup was drawn. The page shows it with the primitives that it has, and nobody redrew the mockup:

| Screen | What the page has |
| --- | --- |
| 01 Setup: drive | the serial number, the line about an optional test that erases only a blank tape |
| 07 Overview after setup | the card "The tape keeps stopping" when a buffer would help (`askbuffer`) |
| 09 Collections | the folders that are left out on purpose, below those without a collection |
| 10 Collection settings | the colour of the labels, the folders as the first box |
| 11 New collection | the colour of the labels, an estimate of what it would archive, "Keep the place where a photo was taken" |
| 12 Tapes | a filter above the list, "Change the place or the note" |
| 13 Jobs | the steps of every job, "Not queued yet" with each reason, the box "Blank tapes" with the number to type |
| 14 What changed | a list by folder and the filter of the files; "Moved and deleted files count from the last tape of each collection", which the mockup now says too |
| 15, 16 Files | a search inside the folder, folders of the tape with what is on the NAS, the whole list of a folder |
| 18, 48, 50 Find and restore | the strip "In summaries", what is selected for a restore, a restore as of a date |
| 19 Projects & docs | the settings as facts with "Change", because they are on the settings page of the collection |
| 21 Places & trips | a field to put a tape on the list of the trip |
| 23 Insert a tape | the title of the page, the jobs after this one, when the reminder comes |
| 24 Problems | the page is called Problems, and each problem has "Show the files" |
| 25–27 Lost, rebuild, recovery | how many files are safe elsewhere, the plan of the spare tapes, the tapes that may be newer than the copy |
| 28 Settings · drives | the drive that is new and waits for a decision (scenario Migration), the generations from LTO-5 on, how to connect a computer with a drive |
| 29–31 Settings | a test message for each channel, the address of tapeshelf, scans and checks, the backups of the catalog with their state |
| 37–42, 46 Summary | the frame shows its first screen in a picture, because it scrolls by itself; the panel of an entry is beside the frame (46) |
| 44, 45 Buffer | the queue and the drive of the fresh install around the card |

## Mockups without a page

They are in the table of `internal/web/demo/screens.go`, which `/dev/screens` shows:

- 41 Summary on a tape: the page on the tape itself, opened without tapeshelf.
- 47 and 49: sheets with several states or windows; golden tests and the test for phones cover them.
- 51 and 52: no scenario of demo mode has a drive on another computer; golden tests render their states.

## Pages that no link leads to

The crawl in `internal/web/demo` starts at Overview and at the setup of each scenario. Three pages of the table are not among those it reaches, and the table says why: 23 (only a notification leads there), 40 (only a collection with an exporter gets a link to its summary) and 43 (the code on the case of the tape leads there).
