# Product decisions and the tests that prove them

Each decision of `docs/product.md` is here, section by section, in a line of its own, with the test that proves it. Run one with `go test ./<package> -run '^<TestName>$'`; a test of `test/scale`, `test/image`, `test/vm` or one with the tag `hw` runs only in its tier (`AGENTS.md`, "Extended tiers"). A golden file under `test/golden` proves what a page shows, through the test that renders it.

Where no test proves a decision, the line names the issue that adds the test, or that makes the program follow the decision. "Not testable here" is a fact about hardware or an intention, and says why; `docs/hardware-runs.md` has what only the real drive can show.

When `docs/product.md` changes, change this file with it. When an issue named here is done, put its tests in its place.

As of January 2, 2027: 1664 decisions; 1639 with a test, 0 with an issue, 25 not testable here.

## Who it is for

| Decision | Proved by |
| --- | --- |
| One household per instance: no user accounts, roles or passwords. | Not testable here: the absence of a feature. |
| `Remote-User` is trusted only from `TAPESHELF_TRUSTED_PROXY`; forwarded addresses do not count. | `internal/access` `TestAddressOfTheProxy`, `TestForwardedAddressesDoNotCount` |
| Scripts and home automation use API tokens with scopes. | `internal/access` `TestScopesAreNested`; `cmd/tapeshelf` `TestLifeOfATokenThroughTheAPI` |
| Without a trusted proxy everybody can do everything; the log warns at every start and Settings › Access & API says so. | `internal/access` `TestAnnounce`; `cmd/tapeshelf` `TestRunWarnsWithoutSignIn`; `internal/web/pages/settings` `TestWhoLooks` (case "no proxy") |
| Websites the owner visits are kept out, also without sign-in. | `internal/access` `TestRequestsFromOtherWebsites`; `cmd/tapeshelf` `TestOtherWebsitesCanDoNothing` |
| A change of the sign-in that would lock out whoever makes it is refused. | `cmd/tapeshelf` `TestNobodyLocksThemselvesOut` |
| A second library is a second instance with its own tape-number prefix. | `internal/library` `TestBarcode` (prefix "AB"); `internal/settings` `TestUpdateStoresValuesAndResetsThem` |
| The tool is generic and never assumes what the files are. | Not testable here: a statement of intent. |

## Hardware assumptions

| Decision | Proved by |
| --- | --- |
| One or two LTO drives on SAS; the reference is an HP Ultrium 3000 (LTO-5). | Not testable here: reference hardware; `docs/hardware-runs.md` covers the HP LTO-5. |
| Any generation that LTFS can use works, not only LTO-5. | `test/e2e` `TestSetupUntilTheFirstTape` (every supported generation) |
| No tape libraries or autoloaders in v1; a human inserts every tape. | Not testable here: the absence of a feature. |
| Tapes are LTFS, so any LTFS drive reads them without tapeshelf. | `test/vm` `TestVirtualDrives` (make test-vtl); `internal/ontape` `TestReadme` |

### Generations

| Decision | Proved by |
| --- | --- |
| What LTFS leaves for files per generation, as in the table (1,425 GB on LTO-5). | `internal/plan` `TestCapacity` |
| Which tapes each drive generation reads and writes, as in the table. | `internal/tape` `TestGenerationCompatibility`, `TestRefusal` |
| Barcodes end with L5 to L9, LA or PA. | `internal/library` `TestBarcode`; `internal/tape` `TestWhatAGenerationIs` |
| The setup quotes the box of a tape as the maker prints it, "1.5 TB" and "3 TB" with compression (owner, 2026-12-21). | `internal/web/format` `TestBoxed`; `internal/web/pages/setup` `TestTheBoxOfATape` |
| Capacities and speeds come from data sheets and are not measurements. | Not testable here: data-sheet facts; `docs/hardware-runs.md` run 2 measures the LTO-5 speed. |
| A refusal is the same sentence with its reason everywhere; a refused tape is never formatted, erased or written. | `internal/tape` `TestRefusal`; `test/e2e` `TestRefusedTapes` |
| LTO-4 and older drives and tapes are refused, because they have no partitions. | `internal/tape` `TestRefusedDrives`, `TestRefusal` ("-" columns) |
| A tape the drive can only read is not written, but its files can be read. | `internal/tape` `TestRefusal` ("r" cases) |
| WORM and M8 tapes are never written. | `internal/tape` `TestRefusal` (WORM and M8 cases) |
| LTO-10 drives not from IBM, non-LTO drives and newer generations are refused. | `internal/tape` `TestRefusedDrives` |
| A refused drive is listed on the page Drives, in the setup and in the API, and nothing is sent to it. | `internal/tape/drives` `TestRefusedDrives`; `internal/web/pages/settings` `TestRefusedAndCalibrating`; `internal/api` `TestDriveThatCannotBeUsed` |
| A calibrating LTO-9 tape is shown wherever the drive is, with the time since it began. | `internal/tape/drives` `TestCalibration`; `internal/api` `TestCalibration`; `internal/web/pages/settings` `TestRefusedAndCalibrating` |
| During a calibration tapeshelf only asks whether it is ready and refuses to eject; a power cut starts it again. | `internal/tape/drives` `TestCalibration` (Eject refused); `test/e2e` `TestPowerCutDuringACalibration` |
| A job waiting for the tape goes on by itself; cancelling or restarting leaves the drive calibrating. | `internal/tape/drives` `TestJobWaitsForACalibration`; `test/e2e` `TestCalibrationOfAWantedTape`, `TestJobDuringACalibration` |
| Plans count 40 minutes per new LTO-9 tape; a silent drive counts as calibrating after 5 minutes. | `internal/app` `TestCalibratingTakesTime`; `internal/tape/ltfs` `TestCalibrationUnsaid` |
| A source slower than the drive's lowest speed goes through `/staging`, if that disk is fast enough. | `internal/pipeline` `TestSlowSourcesGoThroughStaging`, `TestStagingIsNotPossible` (case "slow itself") |

## Collections

| Decision | Proved by |
| --- | --- |
| A tape never holds two collections. | `internal/library` `TestDescribe` (case "another collection") |
| The kind is fixed once anything is on tape, also unverified or on a lost tape. | `internal/collection` `TestKind` |
| Archive keeps every file; new files go to the open volume until it is full, then Vol. N+1. | `test/e2e` `TestAppendToAnOpenVolume`, `TestThreeVolumes` |
| Snapshot: a full copy, then only changes, on as many tapes as the settings allow, at first one; then a new chain on a new tape. | `internal/collection/archiving` `TestSnapshots`, `TestNextChain`, `TestAChainOnThreeTapes` |
| Photos keeps a preview of every image and video in tapeshelf and on each tape. | `test/e2e` `TestPreviewsOnTheTape` |
| Two collections never share a name; case, spaces and accent encoding do not make another name, other letters do. | `internal/collection` `TestNamesAreUnique`, `TestNamesAtTheSameTime` |
| A stopped collection keeps its name; a deleted one frees it. | `internal/collection` `TestNamesAreUnique` |
| The message about a taken name is next to the field, and what was typed stays. | `internal/web/pages/collections` `TestCreateFails` |
| A catalog from before the rule may have equal names; everything works, only a new name must be free. | `internal/collection` `TestEqualNamesOfAnOldCatalog` |
| The name on the labels is a setting of its own and is not checked. | `internal/collection` `TestLabelNamesAreNotChecked` |

### Folders

| Decision | Proved by |
| --- | --- |
| The nearest folder above a file decides which collection it belongs to. | `internal/collection` `TestWhichFoldersCanBeAdded` (case "B is nearer than games"), `TestOwns` |
| A folder without its subfolders stands only for the files directly in it. | `internal/collection` `TestUnassigned` (case "without its subfolders"), `TestWhichFoldersCanBeAdded` (case "plain/sub") |
| A collection cannot have a folder that another of its folders contains. | `internal/collection` `TestWhichFoldersCanBeAdded` (case "as a part of") |
| Exclusions follow the nearest-folder rule both ways; a folder cannot be both. | `internal/collection` `TestExclusions`; `TestUnassigned` (cases "left out inside a collection", "in a collection inside what is left out") |
| A folder that leaves stops waiting in the old collection, its tape files stay there, and the new one writes its own tapes. | `internal/collection` `TestFilesFollowTheirFolder` |
| Folder changes are refused while a job of a collection that would lose files runs. | `internal/collection` `TestAFolderStaysWhileAJobRuns` |
| Nothing of this changes a file on the NAS. | `internal/collection` `TestTheStorageStaysAsItIs` |
| Some names are left out wherever they are, by patterns. | `internal/collection` `TestPatternsInTheLayout` |

### Names that are always left out

| Decision | Proved by |
| --- | --- |
| One list for all collections, on Your data and on Settings › Catalog, as chips that can be removed and a field to add one. | `internal/web/pages/setup` `TestDataPage`; `internal/web/pages/settings` `TestCatalogPage` (golden files `data-page-*.html`, `catalog*.html`); `internal/web/pages/collections` `TestFolderActions`, `TestPatternsBox` |
| A new catalog has the names of the table, and leaves out the folders of NAS systems, Windows and macOS, but nothing with a similar name. | `internal/catalog` `TestPatternsAreKept`; `internal/api` `TestExclusions`; `internal/scan` `TestSystemFoldersInANewCatalog` |
| An older catalog gets the longer list only if its own is exactly the first six names; a list that somebody has changed stays. | `internal/store` `TestOldCatalogsLeaveOutSystemFolders` |
| What such a catalog has of a bin on a tape stays, can be restored, and is not deleted or missing. | `internal/scan` `TestSystemFoldersThatTheCatalogHas`; `test/e2e` `TestPatternsChangeNothingOnTheNASOrOnATape` |
| The list keeps its order, has at most 100 patterns, and can be empty. | `internal/catalog` `TestPatternsAreKept`; `internal/collection` `TestCheckPatterns`; `internal/api` `TestExclusions` |
| No environment variable sets the list. | Not testable here: the absence of a feature. |
| A pattern is a name at any depth; `/` at its end for folders; `*` and `?`; everything else literal; capital letters differ. | `internal/collection` `TestPatternsInTheLayout` |
| No `/` except at the end, not `.` or `..`, at most 255 bytes, a character besides `*` and `?`; spaces at the ends go, duplicates are not added. | `internal/collection` `TestCheckPatterns`; `internal/api` `TestExclusions` |
| A matched folder is left out with everything in it; a folder of a collection inside it, or chosen by its path, is archived; the marker `.tapeshelf-item` never is left out. | `internal/collection` `TestPatternsInTheLayout`, `TestUnassigned` (cases "a folder that a pattern leaves out", "a pattern above a collection") |
| A scan does not record what a pattern matches, but lists it to count it, and folders in no collection keep its files in their totals. | `internal/scan` `TestPatternsInAScan`; `internal/collection` `TestUnassigned` (case "a pattern inside a folder of nobody") |
| No scan looks into a folder with the snapshots of a NAS that is left out, except on the way to a folder of a collection; other folders are counted. Its pattern has no amount, on the page and in the API. | `internal/collection` `TestSkippedFolders`; `internal/scan` `TestSnapshotsOfANASAreNotListed`, `TestACollectionInsideTheSnapshotsOfANAS`; `internal/api` `TestLeftOutCount`; `internal/web/pages/collections` `TestPatternsBox` |
| What a tape has of such a folder is "left", never deleted or missing, also when the folder is gone; it can be restored, and comes back without the pattern. | `internal/scan` `TestSnapshotsOfANASThatATapeHas`; `test/e2e` `TestSnapshotsOfTheNASAreLeftOutAfterATapeHasThem` |
| A change counts from the next scan and starts none; until then the catalog stays, and the box says that the next scan counts the new pattern. | `internal/collection` `TestLeaveOut`; `internal/scan` `TestPatternsInAScan`; `internal/api` `TestLeftOutCount`; `internal/web/pages/collections` `TestPatternsBox` |
| A change of the patterns during a scan leads to another scan. | `internal/collection` `TestPatternsInTheLayout` (`SameIn`); `internal/scan` `TestAPatternThatChangesDuringTheScan` |
| What a new pattern matches leaves its collection: what a tape has stays as its version on tape and is "left", the rest is forgotten, nothing counts as deleted, also a matched folder that is gone or on a mount. | `internal/catalog` `TestLeaveFiles`; `internal/collection` `TestLeaveOut`; `internal/scan` `TestPatternsInAScan`, `TestAPatternForAFolderThatIsGone`, `TestAPatternForAFolderOnAMount` |
| The next snapshot does not have these files, and the snapshots before keep them. | `internal/catalog` `TestPastOfAFolderThatHasLeft` (the same state as a folder that leaves) |
| While a job of the collection runs, nothing leaves it, and a later scan tries again. | `internal/collection` `TestLeaveOut` |
| What a removed pattern matched comes back: new without a tape, with nothing to write if a tape has it. | `internal/catalog` `TestLeaveFiles`; `internal/scan` `TestPatternsInAScan`; `test/e2e` `TestPatternsChangeNothingOnTheNASOrOnATape` |
| Nothing on the NAS or on a tape changes because of a pattern. | `test/e2e` `TestPatternsChangeNothingOnTheNASOrOnATape`; `internal/scan` `TestPatternsInAScan` |
| A restore does not ask the patterns. | `test/e2e` `TestPatternsChangeNothingOnTheNASOrOnATape` |
| Every complete or incomplete scan counts, in the whole storage folder but not in folders left out on purpose; a file counts once, for the nearest matched folder or the first pattern. | `internal/scan` `TestPatternsInAScan` |
| If a folder that a pattern leaves out could not be read, the scan notes the pattern, and that is no problem. | `internal/scan` `TestAFolderInNoCollectionIsNoProblem`; `internal/api` `TestFoldersThatCannotBeReadInNoCollection` |
| The box has the bytes of all patterns and when that scan began; a new pattern is "counted at the next scan", a removed one does not count; the API has each pattern. | `internal/web/pages/collections` `TestPatternsBox`; `internal/api` `TestLeftOutCount` |
| A cancelled or interrupted scan keeps the numbers of the one before, also after a restart. | `internal/scan` `TestTheCountStays` |

### Settings and their defaults

| Decision | Proved by |
| --- | --- |
| Copies: pages offer 1 and 2, 3 only through the API; default 1. | `internal/collection` `TestCreateWithDefaults`, `TestSettingsAreChecked` (0 and 4 refused); `internal/web/pages/collections` `TestThreeCopies` |
| A new collection has 1 copy; New collection, the settings, the card on Collections and the one of the setup suggest 2 for Archive and Photos as long as they keep 1, and nothing for Snapshot (owner, 2026-12-21). | `internal/collection` `TestTwoCopiesAreOnlySuggested`; `internal/web/pages/collections` `TestSuggestsTwoCopies`, `TestChooserDialog` (golden `test/golden/pages/collections/chooser-new.html`), `TestPage` (golden `test/golden/pages/collections/page.html`) |
| Label colour is one of eight; a new collection gets the first unused, then the least used in table order. | `internal/collection` `TestColour`, `TestColoursAtTheSameTime` |
| A stopped collection's colour counts; the colour changes only when the user changes it. | `internal/collection` `TestColour` (another kind keeps the colour), `TestAStoppedCollectionKeepsItsColour` |
| Item depth 1 to 3, default 1. | `internal/collection` `TestSettingsAreChecked`, `TestCreateWithDefaults` |
| Packs: files below up to 16 MB or off, default 1 MB; pack size 256 MB to 4 GB, default 1 GB. | `internal/collection` `TestSettingsAreChecked` (pack cases), `TestCreateWithDefaults` |
| New items go on tape by themselves by default. | `internal/collection` `TestCreateWithDefaults` |
| A new volume starts at 50 GB by default; any amount is allowed. | `internal/collection` `TestCreateWithDefaults`, `TestSettingsAreChecked` (start at 0 accepted) |
| A volume stays open above 50 GB free by default. | `internal/collection` `TestCreateWithDefaults` |
| Fill gaps is on by default. | `internal/collection` `TestCreateWithDefaults` |
| A setting has the same words in the dialog for a new collection, on the settings page and on the card in the setup, and the dialog lacks only the name on the labels and the exporter. | `internal/web` `TestSettingsOfACollectionHaveTheSameWords` |
| The places of the copies can be chosen for a new collection, and "Add a place" is there for whoever may add one. | `internal/web/pages/collections` `TestPlaceOfANewCollection`, `TestLinkToAddAPlace` |
| A place that is added in another tab is on the list at once, and what is typed and chosen stays. | `test/browser` `TestPlaceFromAnotherTab` |
| Snapshots every 1, 3 or 6 months, changes or everything; default 3 months, only changes. | `internal/collection` `TestSettingsAreChecked`, `TestKind`; `internal/web/pages/collections` `TestOptions` |
| Tapes of a snapshot chain: 1 to 32, default 1, on the settings page and in the dialog for a new collection. | `internal/collection` `TestSettingsAreChecked`, `TestChainTapesOfStoredSettings`; `internal/api` `TestChainTapesInJSON`; `internal/web/pages/collections` `TestSettingsWithTheRealApplication`; `test/browser` `TestCollectionSettings` |
| Previews only in Photos: 96 to 400 px, kept all, 10, 5, 1 years or none; default 256 px, all. | `internal/collection` `TestSettingsAreChecked`; `internal/web/pages/collections` `TestOptions` |
| GPS positions of photos are not saved by default. | `internal/preview` `TestSettingsChange` |
| Exporter not for Snapshot; 1 to 60 minutes; defaults none, 10 minutes, 8 GiB. | `internal/api` `TestExporterSettings` |
| "Stop archiving" writes nothing new, lets a running job end, and can be undone. | `internal/collection` `TestStopLeavesTapesAndJobs`; `internal/collection/archiving` `TestLaterAndStoppedCollections` |
| A collection can be deleted only while it has no tape, not even a lost or empty one. | `internal/collection` `TestKind` (delete refused), `TestDelete` |

### Items

| Decision | Proved by |
| --- | --- |
| An item is a file or folder at depth 1 to 3, or a folder with `.tapeshelf-item`, and is never split. | `internal/collection` `TestItemOfAFile` |
| Changing the depth re-plans only what is not on tape. | `internal/collection` `TestTheDepthChanges` |
| Small files go into packs; a pack never mixes items; 0 turns packs off. | `internal/collection` `TestSplit` (cases "packs are off", "a file is the item") |
| Restoring one small file reads only its bytes inside the pack. | `internal/pack` `TestRoundTrip` |
| Only a single file larger than a tape is split, and both tapes say so. | `internal/plan` `TestRules` (case "a folder is never split..."); `internal/ontape` `TestReadme`; `test/e2e` `TestFileLargerThanATape` |
| Depth counts from the collection folder; files above that level are items of their own. | `internal/collection` `TestItemOfAFile` |
| A marker always wins; at the top it makes one item; the marker is archived. | `internal/collection` `TestItemOfAFile`, `TestMarkersComeAndGo` |
| With nested folders the nearer one counts; another collection or exclusion in between is not part of the item. | `internal/collection` `TestItemsOfFoldersInsideEachOther` |
| Snapshot collections have depth 1 and default packs, with no setting. | `internal/collection` `TestSnapshotsHaveTheDefaultItems`, `TestSettingsAreChecked` (case "snapshot" with archive) |
| What a snapshot writes is planned for one tape as a whole. | `internal/collection/archiving` `TestNextChain`, `TestAChainOnThreeTapes`, `TestAChainDoesNotUseUpTapes` |
| An item with nothing on tape is made anew by the current rules. | `internal/collection` `TestTheDepthChanges`, `TestAnItemThatIsForgotten` |
| An item partly written keeps all its files; the rest goes to the same tape if it fits, else together to the next. | `internal/collection` `TestTheDepthChanges`; `internal/plan` `TestRules` (cases "an addition goes to the tape of its item", "an addition without room goes to the next tape as a whole") |
| A new file follows the current rules; nothing on tape is written again. | `internal/collection` `TestTheDepthChanges` |
| A moved or renamed file belongs to the item of its new place and does not wait. | `internal/collection` `TestMovedFilesChangeTheirItem` |
| Nothing is re-arranged while a job of the collection writes; it is done right after. | `internal/collection` `TestItemsStayWhileAJobRuns` |
| Only waiting files are grouped, in folder order; the same files always give the same packs. | `internal/collection` `TestSplit` (case "files before folders"), `TestSplitProperties` |
| A pack has at most 20,000 files. | `internal/collection` `TestAPackHasAtMost20000Files` |
| A file that is an item of its own is never packed. | `internal/collection` `TestSplit` (case "a file is the item") |
| A name a tape cannot hold goes into a pack, whatever its size and also with packs off; 16 MiB or more is alone. | `internal/collection` `TestSplit` (cases "a name that LTFS does not take", "a large one is alone", "the same with packs off"); `test/e2e` `TestOddNames` |
| A pack is a plain tar with full paths that `tar -xf` unpacks. | `internal/pack` `TestTarUnpacksAPack` |
| Packs are `pack-0001.tar` and on per volume; a user file with such a name is packed itself. | `internal/ontape` `TestNames`; `internal/collection` `TestSplit` (case "a user's file with the name of a pack") |
| A file that changes, is gone or unreadable is left out of its pack; a grown file is written again later. | `internal/pack` `TestFilesThatChange`; `test/e2e` `TestSourceChangesDuringTheJob` |
| The preview of settings comes from the last scan, changes nothing, and estimates unknown folders. | `internal/collection` `TestPreviewOfFolders`, `TestPreviewOfAnotherDepth`, `TestTapesInThePreview` |

### Choosing what goes on tape

| Decision | Proved by |
| --- | --- |
| Ticked items wait for a tape; Later items stay scanned and shown, but nothing is written. | `internal/collection` `TestChoose`, `TestTheChoiceOfACollectionThatWaits` |
| Later counts for size, not for the threshold, tapes to buy, What changed or Overview's waiting amount. | `internal/collection` `TestEverythingAgreesOnWhatWaits`, `TestNotQueuedForLater`, `TestTapesForWaitingAfterChoices` |
| The later amount stands beside the waiting one; "new since" only if all is new and at most 200 files. | `internal/collection` `TestLaterSince`, `TestLaterSinceOfManyFiles`; `internal/web/pages/collections` `TestCardWithLaterItems` |
| "New items" setting; a new collection whose items wait leads to Choose items, which waits for the first scan. | `internal/collection` `TestNewItems`; `internal/web/pages/collections` `TestCreateAndChoose`; `internal/web/pages/itemchoice` `TestFirst` |
| For an item partly on tape, Later holds back only what is new; a fully written item has no choice. | `internal/collection` `TestAnItemThatIsPartlyOnTape` |
| The choice applies to queued jobs not begun, also waiting for a blank tape; a writing job keeps its items. | `internal/collection` `TestJobsFollowAChoice`, `TestAChoiceLeavesAloneWhatAJobWrites`; `internal/collection/archiving` `TestChoiceWhileTheJobWaitsForItsTape`, `TestChoiceWhileTheJobWrites` |
| "Start now anyway" writes only what is ticked. | `internal/collection` `TestTheChoiceOfACollectionThatWaits` (by hand) |
| A job left with nothing leaves the queue, frees its number, shows cancelled if waiting; a job with something stays. | `internal/collection/archiving` `TestChoiceWhileTheJobIsInTheQueue`, `TestChoiceWhileTheJobWaitsForItsTape`; `test/e2e` `TestNumberOfARemovedJobIsFree` |
| After ticking a folder as a whole, its items hold the choice, so a new item follows the collection setting. | `internal/collection` `TestANewItemInAFolderThatWasChosenAsAWhole` |
| A choice saved by somebody else is never overwritten; a scan is no conflict, and finds in a ticked folder follow it. | `internal/collection` `TestTheVersionOfAChoice`; `internal/web/pages/itemchoice` `TestSomebodyElseHasSaved` |
| Nothing changes before Save; the page shows the amount, the amount before, tapes, and that the job follows. | `internal/web/pages/itemchoice` `TestSave`, `TestSummary` |
| The choice survives rename, move and return; an item made anew is later if any item it replaces was. | `internal/catalog` `TestAMovedItemKeepsItsChoice`, `TestAnItemThatComesBackKeepsItsChoice`; `internal/collection` `TestTheChoiceAfterOtherRules` |
| Files that move into an existing item take its choice. | `internal/catalog` `TestAMovedItemKeepsItsChoice` ("a file from elsewhere") |
| A later item deleted before it was written is gone; an emptied folder asks first and counts later files. | `internal/collection` `TestAnItemThatIsPartlyOnTape` ("the rest is gone"); `internal/scan` `TestAnEmptiedFolderThatIsKeptForLater` |
| A collection that is Later or stopped plans no tape, and keeps its choice. | `internal/collection` `TestTheChoiceOfACollectionThatWaits` |
| A Snapshot collection has no item choice; becoming one loses it. | `internal/collection` `TestASnapshotHasNoChoice`, `TestChoose` (snapshot refused) |
| The setup offers no item choice, only Later for a whole collection. | `internal/web/pages/setup` `TestPlan` (golden `plan-some-later`), `TestLaterIsNotCounted` |
| The page says what happens with nothing ticked, nothing waiting, during a scan and while a job writes. | `internal/web/pages/itemchoice` `TestSummary` (case "nothing ticked"), `TestEmptyList`, `TestNow`, `TestPage` (golden `page-being-written`) |
| Unsaved changes live only in the page and survive folders, paging and filters. | `internal/web/pages/itemchoice` `TestTheChoiceStays` |
| After somebody else saved, the page shows the new state with one's changes on top; save both or discard. | `internal/web/pages/itemchoice` `TestSomebodyElseHasSaved` |
| At most 1,000 single changes; a folder or a filter counts as one. | `internal/web/pages/itemchoice` `TestTooManyChanges`; `internal/collection` `TestChoose` (case "too many") |

### Filling tapes

| Decision | Proved by |
| --- | --- |
| A new volume starts when the threshold waits or with "Start now anyway"; later items do not count. | `internal/plan` `TestRules` (cases "too little for a new volume", "exactly the threshold", "started by hand"); `internal/collection` `TestNotQueuedForLater` |
| A volume stays open above the free threshold; below it is closed for good. | `internal/plan` `TestRules` (case "a volume without enough space is closed"); `test/e2e` `TestVolumeClosesAtTheThreshold` |
| Smaller items fill a gap first, configurably. | `internal/plan` `TestRules` (cases "gaps are filled with the next items that fit", "gaps are not filled") |
| Duplicates are skipped only inside a collection. | `internal/catalog` `TestADuplicateIsOnTapeOnlyInItsCollection` |
| If the file that is read for several with the same content fails, the job reads another one. | `internal/collection/archiving` `TestAnotherFileStandsInForAnArchive`, `TestTapeOfAnArchiveEndsBeforeAnotherFileStandsIn` |
| The oldest item comes first; a gap gets the next items that fit, not the largest. | `internal/plan` `TestRules` (case "gaps are filled with the next items that fit") |
| An item that did not fit comes first next time, so it never waits for ever. | `internal/plan` `TestNothingWaitsForEver` |
| The open volume with the smallest number fills first; the rest of an item there goes first. | `internal/plan` `TestRules` (cases "the oldest open volume is filled first", "an addition goes to the tape of its item") |
| Without gap filling, a volume ends at the first misfit and closes when the next begins. | `internal/plan` `TestRules` (cases "gaps are not filled", "without a successor, a volume with a gap stays open"); `internal/collection/archiving` `TestGaps` |
| The threshold must wait before tapeshelf adds to an open volume by itself. | `internal/plan` `TestRules` (case "too little for an open volume") |
| Each new volume needs the threshold for itself. | `internal/plan` `TestRules` (case "a new volume is judged by what is left"), `TestCanonicalSample`; `internal/collection/archiving` `TestEnoughForTheNextVolume` |
| tapeshelf looks again after a scan, a save, a job end, a tape or drive, and every start. | `internal/collection/archiving` `TestAJobBeginsByItself`, `TestAutomaticMissesEvents` |
| It never asks every few minutes. | `internal/collection/archiving` `TestNeverAsksEveryFewMinutes` |
| One write job per collection at most; the next is added when enough is left. | `internal/collection/archiving` `TestNeverTwoJobs`, `TestAJobBeginsByItself`, `TestDescribe` (second job refused) |
| A job that has not begun follows later scans. | `internal/collection/archiving` `TestAJobBeginsByItself`, `TestChoiceWhileTheJobIsInTheQueue` |
| The first tape of the library is for the user to start. | `internal/collection` `TestNotQueued` ("a fresh installation"); `test/e2e` `TestSkipTheFirstTape` |
| Nothing starts by itself before the setup has ended, also with recovered tapes. | `internal/collection` `TestNothingIsDueDuringTheSetup` |
| Nothing starts during a scan or after a cancelled or failed one. | `internal/collection/archiving` `TestNothingBeginsDuringAScan`; `internal/collection` `TestNotQueued` ("during a scan") |
| A scan that could not read some folders has come to its end. | `internal/collection/archiving` `TestNothingBeginsDuringAScan` (the scan with the result "incomplete") |
| Nothing starts after a recovery until a scan has found the collection's files. | `internal/collection` `TestNotQueued` ("not_seen") |
| No job without a blank tape; uncounted tapes do not stop it; one in the drive counts. | `internal/collection/archiving` `TestBlankTapesAndTheOrder`, `TestUnknownBlankTapes` |
| A job ended without its work returns only after Add, a change, or the threshold again. | `internal/collection/archiving` `TestAJobDoesNotComeBack`, `TestARemovedJobDoesNotComeBack`; `internal/collection` `TestNotQueued` |
| By hand only a stopped collection, no writing drive or items too large are refused; Later becomes active. | `internal/collection/archiving` `TestDescribe`, `TestLaterAndStoppedCollections`; `internal/plan` `TestRules` (case "only a folder that is too large") |
| Jobs follow the plan order; a plan change does not move jobs that have a number. | `internal/collection/archiving` `TestBlankTapesAndTheOrder`; `internal/collection` `TestThePlanKeepsNumbers`, `TestNotQueued` (order) |
| Jobs lists what is not queued with its reason, as Overview, Collections and What changed say. | `internal/web/pages/jobs` `TestNewNotQueued`, `TestWhyChainsAreNotQueued`, `TestCollectionState`; `internal/web` `TestEveryPageSaysTheSameAboutACollection` |
| A dry run is the job's calculation and refusals, and changes nothing. | `internal/collection/archiving` `TestDryRun` |
| A file larger than a tape begins a new tape and goes on at once; other items follow its last part. | `internal/plan` `TestRules` (cases "a large file begins on a new tape, and others follow its last part", "the last part does not wait for the threshold") |
| Its pieces limit a loss to the last piece; what was written is read back first. | `internal/collection/archiving` `TestTapeEndsInALargeFile`, `TestLargeFile`; `internal/plan` `TestRules` (case "what nobody has read back of a large file...") |
| An item larger than an empty tape is not written, is reported, does not count as waiting. | `internal/plan` `TestRules` (cases "a folder that is larger than a tape does not hold up the others", "also without gap filling..."); `internal/collection` `TestNotQueued` ("too_large") |
| A file with a name a tape cannot hold that is larger than a tape is reported the same way. | `internal/collection/archiving` `TestUnstorableNameLargerThanATape`; `internal/collection` `TestPlan` (case "what is too large") |
| A tape holds what LTFS leaves, 1,425 GB on LTO-5. | `internal/plan` `TestCapacity`, `TestCanonicalSample` ("on real tapes") |
| LTO-10 is planned at 30 TB, and at 40 TB once such a tape is in the drive. | `internal/plan` `TestCapacity` |
| 0.5 % is never planned; indexes, `/_tapeshelf/` and pack headers are counted; compression is not. | `internal/plan` `TestExactFit`, `TestCapacity`; `internal/collection` `TestPlanCountsWhatTapeshelfWrites` |
| A job plans again before each volume. | `internal/collection/archiving` `TestEnoughForTheNextVolume`, `TestChoiceBetweenTwoVolumes` |

### Taking a snapshot

| Decision | Proved by |
| --- | --- |
| The command runs first, then a scan, and its result is frozen; nothing later gets in. | `internal/collection/archiving` `TestCommandBeforeSnapshot`, `TestScanDuringSnapshot` |
| The time of a snapshot is when its scan began. | `internal/collection/archiving` `TestSnapshotTimeIsScanStart` |
| Deletions come from the scan alone, never from a file the job cannot find. | `internal/collection/archiving` `TestSnapshotOfAShareThatIsGone`, `TestSnapshotWithoutOneFolder` |
| It waits for a missing or emptied folder, retrying for 6 hours; "Finish without a snapshot" ends it. | `internal/collection/archiving` `TestSnapshotWithoutOneFolder`, `TestSnapshotOfAShareThatIsGone`, `TestShareGoesAwayDuringTheWrite` (6 hours) |
| After a catalog recovery it waits until a scan found half of each folder's files. | `internal/collection/archiving` `TestSnapshotAfterARecovery` |
| A file changed since the scan or unreadable is not in the snapshot; the next one has it. | `internal/collection/archiving` `TestFileChangesDuringSnapshot`, `TestFilesThatChange` |
| The log names the first 20 files that are not in the snapshot, each once and with its reason, also those that a scan has found changed, moved or deleted before the job came to them, but not one that the next tape has got. | `internal/collection/archiving` `TestLogNamesWhatAScanHasFound`, `TestFilesThatChange`; `internal/catalog` `TestVersionThatOnlyADuplicateHas` |
| If a duplicate of a changed file is on the chain, the snapshot has the file as it was; the list of the tape, its README and the catalog agree, also after a recovery. | `internal/collection/archiving` `TestFilesThatChange`; `internal/catalog` `TestVersionThatOnlyADuplicateHas`; `internal/recovery` `TestRecoverAVersionThatOnlyADuplicateHas` |
| If the file that is read for several with the same content fails, the job reads the next one; only when all fail are they left out, each with its reason in the log, also in copy 2. | `internal/collection/archiving` `TestAnotherFileStandsIn`, `TestInterruptedWhileAnotherFileStandsIn`, `TestTapeEndsWhileAnotherFileStandsIn`, `TestContentChangesUnseenAndAnotherFileStandsIn` |
| A job that waits for its tape freezes what a later scan found. | `internal/collection/archiving` `TestSnapshotWaitsForATape` |
| The first snapshot of a chain is full; later ones add only new content; with no change there is a snapshot all the same. | `internal/collection/archiving` `TestSnapshots` |
| With "everything", each snapshot writes all files again. | `internal/collection/archiving` `TestFullSnapshots`; `test/e2e` `TestSnapshotsOfEverything` |
| With one tape for a chain, a new tape begins with a full copy. | `internal/collection/archiving` `TestNextChain`; `test/e2e` `TestSnapshotsGoOnANewTape` |
| With several, a new tape gets only what the chain lacks, until the chain has its tapes. | `internal/collection` `TestAChainGoesOnOnANewTape`; `internal/collection/archiving` `TestAChainOnThreeTapes`; `test/e2e` `TestSnapshotsOnAChainOfTwoTapes` |
| A chain ends with a lost, damaged, suspect or failed tape, another generation, the choice of the user, or a lower number. | `internal/collection` `TestAChainEndsWithItsTapes`, `TestTheSettingOfAChainChanges`; `internal/collection/archiving` `TestFewerTapesWhileTheJobWaits` |
| What a check could not read on an earlier tape is written again. | `internal/collection` `TestAChainLacksWhatCannotBeRead`; `internal/collection/archiving` `TestAChainWritesAgainWhatCannotBeRead` |
| No new tape begins if nothing has changed; for a deletion alone it does. | `internal/collection/archiving` `TestNoNewTapeForNothing` |
| If the tape ends early, the whole snapshot goes on a new tape and the old keeps whole ones. | `internal/collection/archiving` `TestTapeEndsDuringSnapshot` |
| If the chain may go on then, the old tape keeps what was written and the next one gets the rest. | `internal/collection/archiving` `TestTapeEndsInAChain`, `TestLessRoomAfterAPauseInAChain`, `TestInterruptedBetweenTwoTapes` |
| An earlier tape that is lost while the job writes ends the chain: a full copy on a new tape. | `internal/collection/archiving` `TestAChainEndsWhileTheJobWrites` |
| What a number of tapes means: the room for changes, whole snapshots tape by tape, how many one lost tape can damage, how often a full copy and a new tape. | `internal/collection` `TestChainOutlook`, `TestChainOutlookOfALowerNumber`, `TestChainOutlookWithoutChanges` |
| What a snapshot adds comes from the last ones; before that nobody knows it, except from what changed in a long enough time. | `internal/collection` `TestChainOutlook`, `TestChainOutlookBeforeTheChanges` |
| The numbers follow from the drive, or from LTO-5 as an assumption; a collection larger than a tape gets no snapshot. | `internal/collection` `TestChainOutlook`, `TestChainOutlookOfOtherSizes`, `TestPreviewOfAChain`; `internal/api` `TestChainInAPreview` |
| The plan of the setup says on how many tapes the changes of a chain go. | `internal/web/pages/setup` `TestPlanOfSnapshots` |
| The settings say what a number of tapes means before it is saved, and what the next snapshot does with it. | `internal/web/pages/collections` `TestSettingsOfAChain`; `test/browser` `TestCollectionSettings` |
| New collection, the settings and the dialog that adds folders warn of a full copy that fits on no tape or fills most of one, and say what helps. | `internal/collection` `TestChainOutlookBeforehand`; `internal/web/pages/collections` `TestChainOfANewCollection`, `TestChainOfMoreFolders`, `TestChainOfOtherKinds` |
| If even a new tape has no room, the job fails and says so. | `internal/collection/archiving` `TestSnapshotLargerThanATape`, `TestAChainDoesNotUseUpTapes` |
| A snapshot exists once read back and described; after a restart the job goes on with the same one. | `internal/collection/archiving` `TestInterruptedSnapshot`; `internal/catalog` `TestSnapshotCountsWhenItIsDone` |
| A cancelled job leaves no snapshot. | `internal/collection/archiving` `TestInterruptedSnapshot` (case "cancel"), `TestEverythingIsThereAlready` |
| The command is one line, killed after an hour with all it started; a failure stops before any tape. | `internal/collection/archiving` `TestCommandEndsWithItsGroup`, `TestCommandBeforeSnapshot`; `internal/collection` `TestSettingsAreChecked` |
| The log keeps the last 20 output lines; neither command nor log is ever on a tape. | `internal/collection/archiving` `TestOutputOfCommandIsLimited`; `internal/store` `TestCopyForTape` |
| The command comes only from the collection's settings, never from a scan or a tape. | `internal/store` `TestCopyForTape`, `TestOpenCopy` |
| The next snapshot is on the same day 1, 3 or 6 months on at 02:00, last day of short months, 03:00 on DST. | `internal/schedule` `TestMonthly`; `internal/collection/snapshotting` `TestEndOfTheMonth` |
| The last complete snapshot counts, however it began; nothing is made up. | `internal/collection/snapshotting` `TestByHand`, `TestOneAfterTheOther` |
| The scheduled job is queued from the start, follows scans and settings, and is promised no tape. | `internal/collection/snapshotting` `TestTheJobFollows`, `TestWithoutATape` |
| One snapshot job per collection; another interval moves it; a past date runs the next night. | `internal/collection/snapshotting` `TestNeverTwoJobs`, `TestAnotherSchedule` |
| "Snapshot now" begins the scheduled job early. | `internal/collection/snapshotting` `TestByHand` |
| After the server was off, one snapshot joins the queue, however long it was. | `internal/collection/snapshotting` `TestServerWasOff` |
| A skipped snapshot sets the next an interval later; an early one that was cancelled keeps the date. | `internal/collection/snapshotting` `TestWithoutASnapshot`, `TestRemovedAgainAndAgain` |
| The schedule rests while stopped, Later or empty, and resumes at the old date or the next night. | `internal/collection/snapshotting` `TestTheScheduleRests` |
| The first snapshot has no date; it is added once there are files, a scan, a blank tape and a started library. | `internal/collection/snapshotting` `TestFirstSnapshot`, `TestNotDuringTheSetup` |
| The user is asked for the tape in the morning, also without quiet hours. | `internal/app` `TestTellingInTheMorning` |
| A snapshot dated more than a day ahead does not count for the schedule. | `internal/collection/snapshotting` `TestWrongClock` |
| The page shows each chain with its tapes, how full they are and how many more snapshots fit, newest first; old chains stay. | `internal/web/pages/snapshots` `TestOneChain`, `TestTapeOfAChain`, `TestChains` |
| A chain on several tapes is one chain with a bar for each tape, and its table says which other tapes the snapshots need. | `internal/web/pages/snapshots` `TestChainOnThreeTapes`, `TestCopyWithOtherTapes`, `TestNeedsOf` |
| The page says how many tapes a chain has and may have, and whether the next one goes on with it or begins a new one. | `internal/web/pages/snapshots` `TestChainOnThreeTapes`, `TestAfterTheLastTape`; `internal/collection` `TestChainOutlook` |
| "If one tape is lost" counts for each tape what would be gone and what would lack files. | `internal/web/pages/snapshots` `TestChainOnThreeTapes`, `TestCopyWithOtherTapes` |
| The form for a restore names the tapes in their order, and those of the chain that it does not need. | `internal/web/pages/snapshots` `TestRestoreFromAChain`; `test/browser` `TestRestoreFromAChain` |
| Collections and Tapes name the chain of a tape, and Tapes the tapes that need each other. | `internal/web/pages/collections` `TestVolumeOfALongChain`; `internal/web/pages/tapes` `TestTapeOfALongChain`; `internal/library` `TestLostTapeOfAChain`; `internal/api` `TestSnapshotsOnSeveralTapesInJSON` |
| A chain on a lost, damaged, suspect or away tape says so, without "more fit". | `internal/web/pages/snapshots` `TestTapeOfAChain` |
| Above the chains stands why there is no next snapshot. | `internal/web/pages/snapshots` `TestStatus` |
| The second chain has its own place with "copy 2" and its missing files. | `internal/web/pages/snapshots` `TestChains`, `TestOtherChains` |
| "Take a snapshot now" rests while a snapshot job is queued, on Snapshots, Overview and Collections. | `internal/web/pages/snapshots` `TestStatus`; `internal/web/pages/jobs` `TestCollectionState` (case "a snapshot in the queue") |
| An open page shows each new snapshot, and the restore form keeps its choice. | `test/browser` `TestSnapshots` |
| Every number links to its files; a full copy is compared with the one before. | `internal/web/pages/snapshots` `TestNumbers` |

### The second copy of snapshots

| Decision | Proved by |
| --- | --- |
| With 2 copies each snapshot is written twice from the NAS, each tape in its own chain. | `internal/collection/archiving` `TestTwoChains`; `test/e2e` `TestTwoChainsOfSnapshots` |
| The first chain decides: a snapshot counts once the first chain has it. | `internal/collection/archiving` `TestSecondWriteWaits`; `test/e2e` `TestTwoChainsOfSnapshots` |
| The second chain gets the same frozen snapshot; the command does not run again and nothing is scanned. | `internal/collection/archiving` `TestCommandRunsOnceForBothChains`, `TestFilesChangeBetweenTheWrites` |
| A file changed or deleted since the first write is missing on the second tape; page, API and tape count them. | `internal/collection/archiving` `TestFilesChangeBetweenTheWrites`, `TestFileChangesInSecondWrite`; `test/e2e` `TestTwoChainsOfSnapshots` |
| The log names the first 20 missing files. | `internal/collection/archiving` `TestAMovedFolderIsLeftOut` (shared limit), `TestFilesChangeBetweenTheWrites`, `TestFilesThatChange` (case "between two copies") |
| A later snapshot that brings such content to the second tape ends it being missing. | `internal/collection/archiving` `TestFilesChangeBetweenTheWrites` |
| The second job is added by itself and waits for its tape without holding up others; the first tape stays in. | `internal/collection/archiving` `TestSecondWriteWaits` |
| With automatic ejecting, the first-chain tape comes out unless the next snapshot is within a day. | `test/e2e` `TestSecondChainAndATapeThatNoJobNeeds`; `internal/tape/ejecting` `TestJobsThatComeAndGo` |
| Only the newest snapshot goes on the second chain; a begun write finishes its own first. | `internal/collection/archiving` `TestSecondWriteWaits`, `TestNextSnapshotDuringSecondWrite` |
| A second write stopped halfway holds nothing up, unless the first chain has lost its tape. | `internal/collection/archiving` `TestItemsChangeWhileSecondWriteRests`; `internal/collection` `TestItemsMoveWhileAJobRests` |
| Switching to 2 copies later begins the second chain with a full copy of the next snapshot. | `internal/collection/archiving` `TestSecondChainLater` |
| Back to 1 copy, the second tape keeps what it has and gets no more. | `internal/collection/archiving` `TestBackToOneCopy` |
| Why there is no second-copy job is under "Not queued yet"; the job is added when the reason is gone. | `internal/collection/archiving` `TestWhyTheSecondCopyIsMissing`; `internal/web/pages/jobs` `TestWhyChainsAreNotQueued` |
| Snapshots leads to "Insert a tape" if a job waits for a tape, or asks whether it may erase the one in the drive. | `internal/web/pages/snapshots` `TestStatus` (cases "needs a tape", "asks about a tape"), `TestOtherChains` |
| The user gets one message for each reason why the second copy waits. | `internal/app` `TestTellingWhyTheSecondChainWaits` |
| A cancelled or failed second write does not come back for this snapshot; "Add to queue" restarts it. | `internal/collection/archiving` `TestSecondWriteIsCancelled` |
| After a night snapshot, the message asking for the second tape waits for the morning. | `internal/app` `TestTellingAboutTheSecondChainInTheMorning` |
| Each chain moves to a new tape by itself; the other goes on with changes. | `internal/collection/archiving` `TestChainsRollOverAlone`, `TestChainsOfOtherLengths` |
| Every snapshot needs only tapes of one chain, so either chain is enough. | `internal/collection/archiving` `TestTwoChains`; `test/e2e` `TestTwoChainsOfSnapshots` |
| If the second-chain tape is lost, nothing is written at once. | `internal/collection/archiving` `TestWhyTheSecondCopyIsMissing` ("after the loss"), `TestSecondTapeIsLost` |
| Tape numbers follow the copy rule: copy 2 of T009 is T109. | `internal/library` `TestCopyNumbers`, `TestChains` |
| The second tape travels once it has the newest snapshot and belongs home when there is a newer one. | `internal/library` `TestChains` |
| A tape is protected if another chain has its newest snapshot whole; Copies and one-place data count that. | `internal/library` `TestChains`, `TestExposureOfChains`, `TestCopiesOfALongChain` |
| A chain on several tapes is one copy, whole only if every tape it needs counts, and at a place only with all of them. | `internal/library` `TestCopiesOfALongChain` |
| A restore takes either chain by the usual order, and switches chain if a tape is unreadable or lost. | `internal/collection/restoring` `TestWhichCopy`, `TestAsOfWithTwoChains`; `test/e2e` `TestTwoChainsOfSnapshots` |
| A check is for one tape; unreadable files on one chain are still on the other. | `internal/collection/archiving` `TestUnreadableSecondChain`, `TestNextSnapshotEndsTheCard` |
| Each tape has the catalog with both chains, so a recovery can begin with either. | `test/e2e` `TestTwoChainsOfSnapshots` |
| "Copy just this tape" and "Rebuild now" refuse a tape with snapshots, and say so. | `internal/web/pages/tapecopy` `TestBlocked`; `internal/web/pages/recovery` `TestSnapshotsInsteadOfARebuild`; domain: `internal/collection/copying` `TestATapeOfSnapshots`, `internal/collection/rebuilding` `TestATapeOfSnapshots` |

### Copies, places, trips

| Decision | Proved by |
| --- | --- |
| A collection keeps 1 or 2 copies on the pages; 3 only through the API, and the pages then show 3. | `internal/web/pages/collections` `TestThreeCopies`; `internal/collection` `TestSettingsAreChecked` (case copies 0 and 4) |
| Full volumes are copied tape to tape, an open volume only when it closes; snapshots keep a second chain instead. | `internal/collection/copying` `TestAutomatic`; `internal/web/pages/tapecopy` `TestBlocked` (CopyWhenFull, CopyOwnChain) |
| Places are names only; trips move tapes by plan, "Mark as packed" and "Confirm arrival", also from the case code. | `internal/library` `TestPlaces`, `TestATripFromProposalToArrival`; `internal/web/pages/tapecase` `TestArrive` |
| Copy numbers are original + 100 or "next free", as set in Settings › Catalog. | `internal/library` `TestCopyNumbers` |
| Overview and Places & trips show how much data has every copy in one place. | `internal/web/pages/trips` `TestExposure`; `internal/web/pages/overview` `TestTiles` |

### Copying a tape

| Decision | Proved by |
| --- | --- |
| A copy has every counting file with the same name, content and time, says which copy it is, and has its own description. | `internal/collection/copying` `TestCopy` (via `wantCopy`) |
| Both labels of a copy say which copy it is. | `internal/label` `TestTextOnLabels` (cases "cartridge of a copy", "case of a copy") |
| A file counts once read back; the tape counts as a copy when all of them are. | `internal/library` `TestGoodCopies`, `TestAnIncompleteCopyProtectsNothing` |
| The job reads the original into `/staging`, then writes and reads back; one drive can do both, two drives skip `/staging`. | `internal/collection/copying` `TestCopy`, `TestCopyWithTwoDrives` |
| The original is only read, and reading it counts as its check. | `internal/collection/copying` `TestCopy` (untouched, `CheckedAt` set), `TestTheDriveOfACopyMayOnlyRead` |
| An unreadable file on the original means no copy: the job fails before a blank tape, the original is suspect until a clean check. | `internal/collection/copying` `TestUnreadableOriginal` |
| `/staging` must hold the whole tape unless two drives copy; otherwise refused with both numbers, and checked again at start. | `internal/collection/copying` `TestNoRoomInStaging`; `internal/app` `TestTellingWhatIsDue` (message with needed and free) |
| The room needed is the tape's data plus about 10 %, at most 100 GB. | `internal/collection/relay` `TestRoomInStaging` |
| `/staging` is emptied when the job ends, however it ends; a paused or interrupted job keeps its files. | `internal/collection/copying` `TestCancel`, `TestPowerCutAnywhere` |
| Staging files lost after a power cut make the job ask for the original again, twice at most. | `internal/collection/copying` `TestStagingLosesFiles`, `TestStagingIsBroken` |
| A copy can be on another generation; refused at once if it cannot fit; a blank tape too small is ejected unwritten. | `internal/collection/copying` `TestRefused` ("A copy is always on one tape."), `TestWrongTapes` |
| A bad new tape stops counting and the job asks for the next blank tape, without the original. | `internal/collection/copying` `TestBadCopyTape` |
| If a copy lacks something at the end, the job tries once more on the same tape, then fails and names some of the files; it uses no other blank tape. | `internal/collection/copying` `TestBlankTapesOfACopy` |
| If the copy's tape does not come back, marking it lost lets the job go on with a new blank; that tape is retired. | `internal/collection/copying` `TestLeavesItsTape` |
| Once all is in `/staging` the original is not needed; before that the job fails; it fails if the new drive's tapes are too small. | `internal/collection/copying` `TestLosesTheOriginal`, `TestNewDriveWithSmallTapes` |
| A cancelled or failed copy never counts; the next job for that copy goes on with its tape. | `internal/collection/copying` `TestCancel` |
| Every page says the same about the copies of a volume, and none counts an unfinished one; Files by tape has the lines of Tapes; the API says `complete: false`, and lists it as missing if no job goes on with it. | `internal/web` `TestEveryPageCountsTheSameCopies`, `TestADueCheckIsOnBothPages`; `internal/web/pages/collections` `TestWorkOfCopies`; `internal/web/pages/tapes` `TestSummary`; `internal/app` `TestUnfinishedCopiesDoNotCount`; `internal/api` `TestOverviewAgrees`, `TestChanges` |
| When a volume closes, each missing copy gets one job, lower number first; also lost copies and newly kept copies. | `internal/collection/copying` `TestAutomatic`, `TestAutomaticNeedsBlankTapes`, `TestHold` (keep 2 again) |
| A lost first copy is a rebuild, not a copy; a copy of a tape that lacks files lacks the same. | `internal/collection/copying` `TestALostFirstCopy`; `internal/collection/rebuilding` `TestACopyLacksWhatItsOriginalLacks` |
| Missing copies without a job are under "Not queued yet" with their reason (blank tape, drive, staging, too large, suspect). | `internal/collection/copying` `TestRefused`, `TestNoRoomInStaging`, `TestUnreadableOriginal`, `TestAutomaticNeedsBlankTapes`; `internal/web/pages/jobs` `TestNewMissingCopies` |
| "Add to queue" stays for a copy that needs a blank tape; its line names the jobs that get the blank tapes first, for whoever may add it. | `internal/web/pages/jobs` `TestCopyThatNeedsABlankTape`, `TestPage` (golden `page`) |
| What waits to be written gets the blank tapes before the copies do. | `test/e2e` `TestWritesComeBeforeCopies` |
| A cancelled or failed copy job does not come back by itself; "Add to queue", a collection change or a clean check restart it. | `internal/collection/copying` `TestHold`, `TestUnreadableOriginal` (CheckPassed makes it "soon") |
| Nothing is copied by itself for a stopped collection or before the setup has ended. | `internal/collection/copying` `TestStoppedCollection`, `TestNoCopyDuringSetup` |
| "Copy just this tape" makes the first missing copy or one more, up to 3. | `internal/collection/copying` `TestRefused` (copy 1 and 4 refused, plan gives copy 2) |
| "Copy just this tape" also works for a stopped collection. | `internal/collection/copying` `TestStoppedCollection` |
| A hand-made copy can have its own place; a job that has begun a tape goes on with it and keeps its place. | `internal/collection/copying` `TestCancel` (place of the begun tape); `internal/web/pages/tapecopy` `TestPlanThatGoesOn` |
| The page shows the plan first: number, place, what is ahead, step times, and no times nobody knows. | `internal/web/pages/tapecopy` `TestPlan`, `TestPlanWithoutNumbers` |

### Where a tape is and where it belongs

| Decision | Proved by |
| --- | --- |
| A new installation has one place, "Home", with the drive; exactly one place has it, and new tapes begin there. | `internal/library` `TestPlaces`, `TestTheDriveMoves` |
| A tape's place changes only when somebody says so; time, jobs and planned trips never change it. | `internal/library` `TestATripFromProposalToArrival` ("stays on the way"), `TestArriveWithoutATrip` |
| A change by hand is an arrival or takes the tape off its trip; a tape in the drive is only where the drive is; lost or destroyed tapes cannot move. | `internal/library` `TestAccidentsOnTheWay`, `TestArriveWithoutATrip` |
| A tape that a job needs may be moved by hand, and the job waits for it. | `test/e2e` `TestMoveATapeNeededByAJob` |
| A tape belongs at the drive if an unfinished job needs it; a job scheduled for later does not count. | `internal/library` `TestTapesComeBack` ("home job"), `TestWhatCanTravel` (scheduled job, T103 may go) |
| A tape belongs at the drive while something is missing, not read back, or it still gets files; chain copies until they have the newest snapshot, and only the last tape of a chain. | `internal/library` `TestWhereTapesBelong` ("home more"), `TestChains`, `TestCopiesOfALongChain` |
| A tape belongs at the drive when its check is due within 30 days. | `internal/library` `TestTapesComeBack` ("home check") |
| With checks more often than every 4 months, that window is a quarter of the interval. | `internal/library` `TestFrequentChecksShortenTheReturnWindow` |
| Otherwise copies 2 and 3 belong at their chosen place or the collection's place; a full first copy stays where it is. | `internal/library` `TestWhereTapesBelong`, `TestChosenPlaceOfACopy` |
| A collection can name places for copies 2 and 3 in advance, and two copies may share a place. | `internal/library` `TestSetCopyPlaces` |
| A tape made in place of a lost one belongs where that one did, once complete. | `internal/library` `TestWhereTapesBelong` ("when it is complete"), `TestChosenPlaceOfACopy` |
| A place keeps its id when renamed; it cannot be deleted while the drive, a tape, a trip or copies are there; planned trips are given up. | `internal/library` `TestPlaces`, `TestDeletePlace` |

### Trips

| Decision | Proved by |
| --- | --- |
| There is always one next trip, and any number of places. | `internal/library` `TestThreePlaces` |
| The next trip is a computed proposal from one place to one other, without a date, until somebody changes or packs it. | `internal/library` `TestATripFromProposalToArrival`, `TestThreePlaces` |
| A changed trip keeps its list; new candidates are only suggested, and tapes that should come back are listed apart. | `internal/library` `TestAStoredTripChangesOnlyByHand`, `TestTapesComeBack` |
| Only a complete, read-back tape that is not in the drive and not needed by a job can leave the drive's place. | `internal/library` `TestWhatCanTravel` |
| The page says when a copy on the list will be ready, only with a trip date and known job times. | `internal/web/pages/trips` `TestWhenItIsReady` |
| "Mark as packed" takes the ready tapes, and the trip's date becomes the day of packing. | `internal/library` `TestWhatCanTravel`, `TestATripKeepsTheDayOfPacking` |
| A tape stays on the way until its arrival is confirmed; tapes arrive one by one; a trip without tapes was not packed. | `internal/library` `TestATripFromProposalToArrival`, `TestUndoPacking` |
| Changes are saved at once; a change or "Mark as packed" on a stale page does nothing; swapping ends turns the trip around. | `internal/library` `TestPackWhatSomebodyHasSeen`, `TestTurnATripAround`; `test/browser` `TestAStaleListIsRefused` |
| A tape lost or destroyed on the way is not waited for; if found, it is on the way again. | `internal/library` `TestAccidentsOnTheWay` |

### Data with every copy in one place

| Decision | Proved by |
| --- | --- |
| A volume counts if one place has all its counting copies; damaged, lost, replaced or unread copies do not count. | `internal/library` `TestExposureFollowsThePlaces`, `TestAnIncompleteCopyProtectsNothing` |
| A tape on the way counts in both places, so only its arrival makes things look safer. | `internal/library` `TestExposureFollowsThePlaces` |
| Each volume counts once, with its size. | `internal/library` `TestExposureOfTheOverview` (bytes checked per volume in `exposed`) |
| A file that only an old tape has is at risk if all tapes that have it are in one place; it adds to the size, and the volume counts once. | `internal/library` `TestExposureOfAKeptTape`, `TestExposureOfTwoKeptTapes`, `TestExposureOfAFileOnTwoKeptTapes`, `TestExposureAfterKeepIt`; `internal/web/pages/trips` `TestExposure` ("some-files") |
| If only old tapes of a volume count, it is in the sum with what they have, once, and has a single copy. | `internal/library` `TestExposureWithoutTheNewerTape`, `TestExposureWithACopyThatWasBegun`; `internal/app` `TestVolumesWithOnlyOldTapesCount`; `test/e2e` `TestOnlyAKeptTapeIsLeft` |
| For snapshots, the chains that have the newest snapshot whole are the copies. | `internal/library` `TestExposureOfChains`, `TestCopiesOfALongChain` |
| "After the next trip" assumes everything on the way, on the next trip and still being copied has arrived. | `internal/library` `TestExposureOfTheOverview` ("after 6" once T106 is queued) |
| "Keep 2 copies" asks first and says place, volumes, blank tapes, what to buy and drive time; no button for snapshots. | `internal/web/pages/collections` `TestWhatFollowsFromTwoCopies`, `TestCanKeepTwo`; `internal/web/pages/trips` `TestWhoCouldKeepTwo` |

### What Overview says

| Decision | Proved by |
| --- | --- |
| "On tape" counts every content once, also files deleted from the NAS since. | `internal/api` `TestOverviewAgrees` (case "moved and deleted") |
| "Waiting to be written" has active collections; items kept for later and stopped collections "stay off tape for now". | `internal/web/pages/overview` `TestTiles`; `internal/api` `TestOverviewAgrees` (cases "with an item for later", "stopped") |
| While a folder of a collection that is not stopped was not scanned, no page and no notice says that everything is on tape or that nothing waits; a known amount is "at least". | `internal/app` `TestUnscannedFolders`, `TestWeeklyWaiting`; `internal/web/pages/overview` `TestTiles`, `TestNothingToDo`; `internal/web/pages/collections` `TestNumbers`, `TestSettingsWithTheRealApplication`; `internal/web/pages/itemchoice` `TestSummary`, `TestEmptyList` |
| If all tapes with something on them are lost, the tiles say so, and not that the first tape is still to come. | `internal/web/pages/overview` `TestTiles` (case "all tapes are lost"); `internal/api` `TestTheFirstDayDoesNotComeBack` |
| "Only one copy" counts read-back copies; a volume with all tapes lost is in no number and its files wait; replaced volumes do not count. | `internal/api` `TestOverviewAgrees` (cases "both are gone", "replaced"); `internal/app` `TestReplacedVolumesDoNotCount` |
| Blank tapes needed: promised, waiting and missing copies; to buy is what is missing plus one spare, nothing if none is needed. | `internal/app` `TestBuyingAdvice`; `internal/api` `TestOverviewAgrees` |
| Uncounted blank tapes are not 0 and get no advice; blank tapes in drives are certain. | `internal/app` `TestBuyingAdvice` (cases "nobody has counted", "more than somebody has counted") |
| Overview, Collections and What changed say the same about a collection, its volumes and its copies, and the first two have the same buttons. | `internal/web` `TestEveryPageSaysTheSameAboutACollection`, `TestEveryPageCountsTheSameCopies`; `internal/web/pages/jobs` `TestCollectionState`, `TestVolumeState`, `TestCopyNotes` |
| The months of the page Photos that are on no tape say when they go on one, as What changed does. | `internal/web` `TestEveryPageSaysTheSameAboutACollection` (cases "fresh-install", "photos on the way") |
| Copy 3 and a copy that was cancelled halfway have their reason on all three pages. | `internal/web` `TestEveryPageSaysTheSameAboutACollection` (cases "copy 3 is missing", "cancelled halfway"); `internal/web/pages/jobs` `TestVolumeState`, `TestCopyNotes` |
| What changed leads to the card of the collection and to "Not queued yet". | `internal/web/pages/collections` `TestWhereARowLeads` |
| "Next up" lists jobs that need a tape, with earliest times for one drive; no times with several drives or a waiting job. | `internal/app` `TestTapeChanges` |
| A Photos collection that waits shows how far its own previews are ("being made now, 31%", or "the rest after job #57"), and nothing once they are made or could not be read, or while its own job writes. | `internal/preview` `TestEachCollectionHasItsOwnProgress`; `internal/web/pages/overview` `TestPreviewsOfAWaitingCollection`, `TestFirstCollections`, `TestEventsUpdateThePage` (`PreviewsProgress`) |
| The page follows jobs, scans and drives by itself. | `internal/web/pages/overview` `TestEventsUpdateThePage` |
| During a scan the number to buy can be stale, at most 50 times as long as computing it takes. | `internal/collection` `TestFirstPlanDuringScan` |

### The page behind the code on a case

| Decision | Proved by |
| --- | --- |
| It says what the cartridge holds, where the tape is and should be; "It is here now" uses the trip's end or where it belongs. | `internal/web/pages/tapecase` `TestNewPage` |
| Opening the page changes nothing; only the button does. | `internal/web/pages/tapecase` `TestPageChangesNothing` |
| It works without scripts. | `internal/web/pages/tapecase` `TestPageChangesNothing` ("the page has a script") |
| Somebody who may only look sees no button. | `internal/web/pages/tapecase` `TestReadOnlyCaseHasNoActions` |
| A label without a tape says why: printed in advance, reserved by a job, format failed, or unknown. | `internal/web/pages/tapecase` `TestStatesOfThePage`; `internal/library` `TestCase` |
| A tape that no longer counts names its successor; an old tape that still counts says so as a copy. | `internal/web/pages/tapecase` `TestReasonsAndNotices` |

## Tapes

| Decision | Proved by |
| --- | --- |
| Tape numbers are prefix plus digits, default `T` + 3, given when first written and never reused. | `internal/library` `TestFromReservationToTape`, `TestANumberIsUsedFromBeginOn` |
| Every tape is checked once a year by default, counted from its last whole check or its format. | `internal/library` `TestCheckDue`; `internal/app` `TestChecksDue` |
| Marking a tape shows where each of its files still is: NAS, another copy, or nowhere. | `internal/library` `TestRecovery` |
| The list keeps its filter and chosen tape in the address; `/tapes/T007` is the case page. | `test/browser` `TestTapesStayChosen`; `internal/web/pages/tapes` `TestFilter`; `internal/label/printing` `TestLabelsInAdvance` (URL) |
| The list shows file counts, snapshot counts and photo years per tape. | `internal/web/pages/tapes` `TestRows` |
| A library of 200 tapes opens as quickly as a small one. | `test/scale` `TestPagesOfManyTapes` (make test-scale) |
| A copy that a volume lacks is in the list with what happens to it. | `internal/web/pages/tapes` `TestMissingCopies` |
| "Blank tapes you have" is one component on Tapes, Jobs and the plan of the setup, with − and +, what the tapes are for and what to buy; "–" means nobody has counted; other pages link to Tapes. | `internal/web/pages/jobs` `TestNumberOfBlankTapes`; `internal/web/pages/tapes` `TestBlank`; `tools/lint` `TestRulesOnFixtures` (rule `one-component`); `internal/web/pages/recovery` `TestRebuildSays` (case "nobody has counted") |
| A copy page says the original is only read and which blank tape is used; a tape with data is never chosen. | `internal/web/pages/tapecopy` `TestPlan`; `internal/collection/copying` `TestWrongTapes` |
| Blank tapes are one hand-kept number; formatting takes one off; at 0 it stays 0. | `internal/library` `TestBlankTapes` |
| A drive test leaves its tape blank; an erased library tape counts as blank again; a foreign tape does not. | `internal/tape/selftest` `TestADriveThatWorks`; `internal/library` `TestErasedTapesAreBlankAgain` |

### Tape numbers

| Decision | Proved by |
| --- | --- |
| A job gets its number when queued; cancelled before touching a tape, the number goes to the next job. | `internal/library` `TestANumberIsUsedFromBeginOn` |
| The number is used for ever right before the format; the same job reuses it only on the same cartridge. | `internal/library` `TestANumberIsUsedFromBeginOn` |
| "Next blank numbers" are those of the next new tapes, with those of queued jobs. | `internal/library` `TestNextNumbers`, `TestUpcoming` |
| Copies have their own blocks (101–300 for copies of 001–100, then 301 for new tapes), also with "next free". | `internal/library` `TestNumbersInALargeLibrary`, `TestCopiesAndNewTapesNeverMeet`, `TestCopyNumbers` |
| What cannot be original + 100 gets the next number for new tapes. | `internal/library` `TestCopyNumbers` ("a second copy 2") |
| A copy has the prefix and digits of its original, whatever the settings say now. | `internal/library` `TestCopyNumbers` ("a copy of an old tape") |
| When digits run out the number gets one more; each prefix counts from 1, so T007 and T0007 cannot both exist. | `internal/library` `TestNumbersInALargeLibrary`, `TestANumberIsUsedFromBeginOn` |
| The barcode is prefix, number padded to six, and L5 to L9, LA or PA; an unknown variant gets LA. | `internal/library` `TestBarcode`, `TestBarcodeOfVariants` |
| An M8 tape is read but never made. | `internal/tape` `TestRefusal`; `internal/tape/ltfs` `TestGenerationOfTape` |

### States of a tape

| Decision | Proved by |
| --- | --- |
| Changes of state follow the table; every other change is refused and changes nothing. | `internal/library` `TestConditions` |
| "Found" undoes "lost", and the tape is what it was. | `internal/library` `TestAFoundTapeIsWhatItWas`, `TestFoundIsAsBefore` |
| A tape whose check is due still gets files unless it is suspect. | `internal/library` `TestCheckDue`, `TestSuspect` |
| A check without errors undoes "damaged"; "destroyed" is final. | `internal/library` `TestResultsOfChecks`, `TestMark` |
| A tape without an end of data is damaged if a file on it ever counted or the catalog may not know all of it, and retired otherwise; nothing makes it count again. | `internal/library` `TestNoEnd`, `TestNoEndIsForGood`; `internal/tape/noend` `TestATapeOfTheLibrary`, `TestAfterAStart` |
| "Keep it" brings a replaced tape back as one more copy. | `internal/library` `TestKeepReplaced` |
| Only an open or full tape counts as a copy, also when its check is due. | `internal/library` `TestGoodCopies`, `TestCheckDue` |
| A replacement counts only when complete; until then the old tape keeps its place and can be found. | `internal/library` `TestRebuild`, `TestRecovery` |
| A volume is open while its first counting copy is open. | `internal/library` `TestRebuild` (volume state after repair and completion) |
| A tape is known by its LTFS volume UUID; a reformatted cartridge is another tape. | `internal/library` `TestFromReservationToTape` (Numbers by UUID), `TestBeginAndFormattedCheckTheTape`, `TestErasedTapesAreBlankAgain` |
| That a tape has no end of data stays with it for good, in every state; a lost or replaced one is damaged when somebody finds or keeps it. | `internal/library` `TestNoEnd`, `TestNoEndIsForGood`, `TestFoundNoEnd`; `internal/api` `TestATapeWithoutAnEndOfData` |

### Lost and damaged tapes

| Decision | Proved by |
| --- | --- |
| The page first says what is safe, in three groups (NAS, other tape, nowhere), with folders and files of the third. | `internal/library` `TestRecovery`; `internal/web/pages/recovery` `TestLostDoubts` |
| It is green only if nothing speaks against it, and each doubt has its sentence. | `internal/web/pages/recovery` `TestLostDoubts` |
| The numbers are current and change on the open page when a scan ends or a tape changes. | `internal/web/pages/recovery` `TestEvents`; `internal/api` `TestWhatSpeaksAgainstThePlan` |
| Marking deletes nothing: files stay in the catalog, restores skip the tape, NAS-only files wait again. | `internal/library` `TestFoundIsAsBefore`; `internal/collection/restoring` `TestLostWhileTheJobWaits`; `internal/api` `TestOverviewAgrees` ("both are gone") |
| "Lost" can be undone until a replacement is complete; "damaged" only by a clean full check; "destroyed" never. | `internal/library` `TestRecovery`, `TestMark`, `TestResultsOfChecks` |
| A stale page marks nothing; a script may leave the version out. | `internal/library` `TestMarkAnOldVersion`; `internal/api` `TestRecoveryPlan` |
| A lost tape that turns up during its rebuild counts again at once; the page says the job can be cancelled. | `internal/library` `TestRebuild` ("with the old tape again"); `internal/web/pages/recovery` `TestLostDoubts` |
| A replaced tape found again can count as copy 2 or 3, check due at once, no more files; refusals give the reason. | `internal/library` `TestKeepReplaced`, `TestKeepReplacedBesideACopyThatIsMissing`, `TestKeepReplacedIsRefused` |
| A replaced tape that was marked as damaged is damaged again if somebody keeps it, and only a check makes it count. A catalog from before the rule treats every tape that may have been damaged this way. | `internal/library` `TestKeepATapeThatWasDamaged`; `internal/store` `TestOldCatalogsAreCarefulAboutReplacedTapes`; `internal/web/pages/recovery` `TestLost`; `test/e2e` `TestAnOlderCopyThatCannotBeChecked` |
| A packed tape can be marked and the trip does not wait; an open tape gets no more files. | `internal/library` `TestAccidentsOnTheWay`, `TestRebuild` (volume closed after damage); `internal/web/pages/recovery` `TestLostDoubts` (packed) |
| No mark while a queued or running job needs the tape; a waiting, paused or stopped job goes on without it. | `internal/library` `TestMarkWhileAJobNeedsTheTape` |
| A tape in the drive is neither lost nor destroyed. | `internal/library` `TestMark` |
| "Mark lost and rebuild" only marks and shows the plan; nothing is written before "Rebuild now". | `internal/web/pages/recovery` `TestActions` (case "and rebuild") |
| Files come from the closest source: old tape, NAS, another tape; an away copy can be skipped or waited for. | `internal/collection/rebuilding` `TestRebuild`, `TestCopyComesLater` |
| What a damaged tape still has comes from its last check: only files read with their sha256; "gone" versus "not read yet". | `internal/library` `TestWhatADamagedTapeStillHas`; `internal/api` `TestDamageInARecoveryPlan`; `internal/library/checking` `TestFilesNearAnUnreadablePlace` |
| The plan forgets a check after later damage, a lost tape found damaged, or write trouble. | `internal/library` `TestWhatADamagedTapeStillHas` (cases "damaged after a check", "damaged when it was found", "a write error after the check") |
| A cancelled second check changes only what it has read; the older result still holds. | `internal/library/checking` `TestCancel` |
| The plan trusts the last scan; the job compares sha256 and takes a secretly changed file from the next source. | `internal/collection/rebuilding` `TestChangedOnTheNAS` |
| Before a rebuild or a move, the pages name a tape for which the job would not ask although only it has some files, count them, and offer "Add a check to the queue" or lead to the job that needs the tape; nothing is shown if a source has the files. | `internal/collection/rebuilding` `TestUnreadForRebuild`, `TestUnreadForWhatIsMissing`, `TestUnreadForMove`, `TestUnreadWhileAJobNeedsIt`, `TestUnreadWhereThePlaceIsTaken`, `TestUnreadOnATapeNoDriveReads`; `internal/web/pages/recovery` `TestUnread`; `internal/web/pages/tapes` `TestUnread`; `internal/web/pages/migration` `TestUnread`, `TestUnreadUnderWay`; `test/e2e` `TestOnlyAKeptTapeIsLeft`, `TestMoveBringsWhatOnlyAKeptTapeHas` |
| The plan says number, time, blank tapes and what to buy, and what each button leaves out; a running job replaces the buttons. | `internal/web/pages/recovery` `TestRebuildSays`, `TestJobRebuilding` |
| If no new tape can be made now, the plan says why and has no button. | `internal/web/pages/recovery` `TestRebuildSays` (case "refused") |
| The old tape is kept until the new one was read back; nothing offers to erase it before. | `internal/library` `TestWhichTapesMayBeErased` |

### Rebuilding a volume

| Decision | Proved by |
| --- | --- |
| "Rebuild now" makes a tape with the old name and copy number and the next free number, for lost, damaged, destroyed or failed tapes. | `internal/collection/rebuilding` `TestRebuild`, `TestNothingLeft`; `internal/library` `TestRebuild` |
| Only files with the right sha256 go on the new tape; a wrong one comes from the next source and its tape must be checked. | `internal/collection/rebuilding` `TestChangedOnTheNAS`, `TestCopyIsBadToo` |
| With one drive every source is read once, in order, and the job says which tape it needs next. | `internal/collection/rebuilding` `TestRebuild` (four operations on T101) |
| An old tape without an end of data comes after the NAS and the other tapes, is asked for only for what nothing else has, and never counts again in place of the new one. | `internal/collection/rebuilding` `TestRebuildATapeWithoutAnEnd`; `internal/app` `TestTimeReads`; `internal/web/pages/recovery` `TestRebuildReadsATapeWithoutAnEndLast` |
| The time of the plan has every step: reading the old tape, the NAS and the other tapes into `/staging`, writing, and reading back; a tape at the speed of the drive or of its older generation, the NAS at that of its slowest measured mount or 110 MB/s; a copy that is away only in what waiting for it adds (owner, 2026-12-21). | `internal/app` `TestTimeReads`, `TestReadingSpeed`, `TestSlowestOf`; `internal/web/pages/recovery` `TestTimes` (golden `rebuild-mockup`); `internal/api` `TestRecoveryPlan` (`rebuild_reads`) |
| Two drives change nothing in the time of a rebuild: it reads everything into `/staging` first. | `internal/app` `TestTimeReads` (the estimate has no case for two drives); the job: `internal/collection/rebuilding` `TestRebuild` |
| The other tape with the most missing files is asked for first. | `internal/collection/rebuilding` `TestMostMissingFilesFirst` |
| The old tape is asked for unless lost or destroyed; reading it is a check; if nothing is wrong it counts and no tape is written. | `internal/collection/rebuilding` `TestWithoutTheOldTape`, `TestNothingWrong` |
| A source that cannot be read at all, or gives only errors, is given up and the job goes on. | `internal/collection/rebuilding` `TestDeadOldSource`, `TestDeadCopyGivesWayToTheNextSource` |
| A pack damaged in one place comes from another tape's pack, or its files are gathered into a new pack. | `internal/collection/rebuilding` `TestPackAnew`, `TestTheNASCompletesTheSecondPack` |
| The new tape counts when fully read back, and only then replaces the old; a cancel or failure leaves the old as it was. | `internal/collection/rebuilding` `TestRebuild`, `TestCancel`, `TestNewTapeIsNotWhole` |
| What no source has is missing on the new tape; the job counts it and the page lists each file's places. | `internal/collection/rebuilding` `TestCopyComesLater`; `internal/web/pages/recovery` `TestMissing` |
| An away copy does not stop the job; a later job adds its files, does not come back if cancelled; "Wait for T101" waits instead. | `internal/collection/rebuilding` `TestCopyComesLater`, `TestLaterIsCancelled`, `TestRebuild` (WaitForCopy) |
| `/staging` must hold the whole tape and the new tape must be large enough, or the job is refused. | `internal/collection/rebuilding` `TestRefused`, `TestNoRoom` |
| A bad new tape makes the job ask for the next blank tape without the sources. | `internal/collection/rebuilding` `TestBadNewTape` |
| If the staging folder has lost files, a rebuild collects all again, and takes another blank tape only if it had begun to write. | `internal/collection/rebuilding` `TestStagingLosesFiles`, `TestBlankTapesOfARebuild` |
| If a rebuilt tape lacks something that the job has not reported as missing, the job fails after this tape, names some of the files, and uses no other blank tape; the old tape stays as it was. | `internal/collection/rebuilding` `TestNewTapeIsNotWhole`, `TestBlankTapesOfARebuild`, `TestALaterFileIsNotWhole` |
| A rebuilt tape gets no more files of the collection, also if the old one was open. | `test/e2e` `TestRebuiltOpenVolumeGetsNoMoreFiles` |
| Copies 2 and 3 are rebuilt the same way; a lost copy is usually remade from another complete copy by itself. | `internal/collection/rebuilding` `TestSecondCopy`; `internal/collection/copying` `TestAutomatic` |
| Tapes with snapshots and never-completed tapes are not rebuilt; the page says what there is instead. | `internal/web/pages/recovery` `TestRebuildSays` (cases "snapshots", "unfinished new tape"); `internal/collection/rebuilding` `TestATapeOfSnapshots`, `TestNeverCompletedTapeIsRefused` |

### When a tape of snapshots is lost or damaged

| Decision | Proved by |
| --- | --- |
| After a loss, the next snapshot puts everything from the NAS on a new tape, in each chain. | `internal/collection/archiving` `TestSecondTapeIsLost` |
| Why no rebuild: cost, gaps in old states, advice to restore old states to the NAS. | Not testable here: reasoning and advice, not behaviour |
| The page says per case what is safe and offers only what helps, such as "Take a snapshot now" or a check. | `internal/web/pages/recovery` `TestSnapshotsInsteadOfARebuild` |
| For a tape of snapshots without an end of data, it says that a restore brings back what the last proper unmount had and that no check makes it count; it offers "Take a snapshot now". | `internal/web/pages/recovery` `TestNothingHelpsATapeWithoutAnEnd` |
| The page counts snapshots, not files; it is not green while a snapshot is on no other tape. | `internal/web/pages/recovery` `TestLostSnapshots`, `TestSnapshotsInsteadOfARebuild` |
| Without a tape of a chain on several tapes, the plan says how many snapshots are whole, lack files or are gone, and what another chain has. | `internal/library` `TestLostTapeOfAChain`; `internal/collection/archiving` `TestAChainOnThreeTapes`; `internal/api` `TestATapeInTheMiddleOfAChain` |
| The page shows these snapshots in groups, and is not green while one lacks a file that no other chain has; the first tape is a case of its own. | `internal/web/pages/recovery` `TestLostTapeOfAChain`, `TestTapeOfAChainInOtherStates`, `TestWhenSnapshotsWereTaken`, `TestLostSnapshots` |
| It says that marking ends the chain, what the next snapshot is, and why the other tapes stay; the page Snapshots says so afterwards. | `internal/web/pages/recovery` `TestLostTapeOfAChain`, `TestTapeOfAChainInOtherStates`; `test/browser` `TestLostAndFoundInAChain` |
| A found tape brings everything back. | `internal/library` `TestLostTapeOfAChain`; `internal/collection/archiving` `TestAChainOnThreeTapes` |
| Files that a check cannot read are missing only from the snapshots that need them, also on later tapes, until a check reads them. | `internal/catalog` `TestAChainOnThreeTapes`; `internal/library` `TestFailedCheckInAChain` |
| A tape lacking files of a snapshot does not count as having it; the page says how many lack and names tapes to check. | `internal/web/pages/recovery` `TestSnapshotsInsteadOfARebuild` ("copy lacks files", "copy is suspect"); `internal/library` `TestRecoveryOfAChain` |
| Nothing writes an old snapshot to a second tape again, and the page says so. | `internal/collection/archiving` `TestSecondWriteWaits`; `internal/web/pages/recovery` `TestSnapshotsInsteadOfARebuild` ("copy has everything") |
| "Take a snapshot now" is absent while a job takes one or it would be refused, and the page says why. | `internal/web/pages/recovery` `TestSnapshotsInsteadOfARebuild` ("is taken", "refused") |
| The card of a failed check ends when the next snapshot is on a tape of another chain, not on a later one of the same; the tape stays suspect. | `internal/library` `TestChainGoesOn`, `TestProblemOfAnEarlierTape` |

### Checking a tape

| Decision | Proved by |
| --- | --- |
| A check reads everything once and compares each file, pack member, part and the tape's description with the catalog. | `internal/library/checking` `TestACleanCheck`, `TestAnUnreadablePart`; `test/e2e` `TestCheckFindsADamagedDescription` |
| A check never writes; if LTFS would repair the tape, the job asks to close the write-protect tab. | `internal/library/checking` `TestATapeThatNeedsARepair`; `test/e2e` `TestCheckOfATape` |
| A check reads a tape without an end of data without LTFS and with an open tab, records what it could read, never makes the tape count again, and opens no problem. | `internal/library/checking` `TestACheckWithoutAnEnd`, `TestACheckFindsNoEnd`, `TestATapeWithoutAnEndOfData` |
| Due checks are listed with suspect tapes first; lost, destroyed, replaced and retired tapes are never due. | `internal/app` `TestChecksDue`, `TestDueChecks` |
| No check begins by itself. | `test/e2e` `TestDueCheckWaitsForTheUser` |
| A tape in another place is due like any other, and its row says where it is. | `internal/app` `TestDueChecks` ("T101 Office") |
| A check can be paused, skipped and cancelled, and goes on where it was, also after a power cut. | `internal/library/checking` `TestTheCheckGoesOn` |
| The result is for the whole tape; per file only the unreadable ones and the progress are kept. | `internal/library/checking` `TestCancel`, `TestUnreadableFiles` |
| Unreadable files stop counting at once: NAS files wait again, the tape is suspect and gets nothing, a pack with one is not whole. | `internal/library/checking` `TestUnreadableFiles`; `test/e2e` `TestCheckFindsUnreadableFiles`; `internal/library` `TestResultsOfChecks` |
| A check that could not read everything is a problem whose card says how many files and where each is now. | `internal/api` `TestWhatSpeaksAgainstThePlan`; `internal/web/pages/jobs` `TestProblemCards`; `internal/web/pages/recovery` `TestUnreadable` |
| With more than 20,000 such files, the card says what the check found and that it may have changed. | `internal/app` `TestLargeFailedCheckKeepsStoredFacts`; `internal/web/pages/jobs` `TestLargeCheckCardUsesStoredFacts` |
| "Check again" may take findings back; a full clean read makes the tape normal, also a damaged one; a closed tape stays closed. | `internal/library/checking` `TestUnreadableFiles`, `TestADamagedTape`; `internal/library` `TestResultsOfChecks` |
| The card ends after a clean check, a replacement, or a mark as lost or destroyed; it stays for a damaged tape. | `internal/library` `TestResultsOfChecks`, `TestChainGoesOn` |
| A cancelled check leaves no open problem, but the tape stays suspect and due. | `internal/library/checking` `TestCancel` |
| If LTFS cannot open the right tape nothing reads; errors of the drive or computer fail the job and leave the tape as it was. | `internal/library/checking` `TestATapeThatCannotBeMounted` |
| An unreadable description alone is a problem too. | `test/e2e` `TestCheckFindsADamagedDescription` |
| The day on which a check began that failed after the last one that passed is beside "Last check", and on Files by tape and in the API; it stays after the card has ended, and goes after a check without an error or anything that happens to the tape. | `internal/library` `TestTheDateOfAFailedCheck`; `internal/catalog` `TestReading`; `internal/web/pages/tapes` `TestTheLastCheckAndOneThatFailed` (golden `facts-*`); `internal/web/pages/files` `TestTapePanel`; `test/e2e` `TestCheckFindsUnreadableFiles`, `TestCheckFindsADamagedDescription`, `TestCheckOfATape` |
| Files on the tape that the catalog does not know do no harm if an interrupted job has left them, and the log names some. | `internal/library/checking` `TestACleanCheck` |
| A tape written after the last time that the catalog knows, or whose list was damaged or not read, can have unknown files, and the pages for a copy, a move, a rebuild and a lost tape say so. | `internal/library/checking` `TestATapeThatIsNewerThanTheCatalog`; `internal/library` `TestATapeCanBeUnlisted`; `test/e2e` `TestMoveATapeWithoutAList` |
| A check adds such files to the catalog, from the list on the tape or from the files and packs themselves, with their sha256; a path that the catalog has gets an older version. | `internal/library/checking` `TestACheckLearnsWhatIsOnATape`, `TestATapeThatIsNewerThanTheCatalog`; `internal/pack` `TestContents` |
| A learned file counts as only on tape until a scan has seen it. | `internal/library/checking` `TestACheckLearnsWhatIsOnATape`; `test/e2e` `TestMoveATapeWithoutAList` |
| The log says that paths of files with the same content are lost with the list. | `internal/library/checking` `TestACheckLearnsWhatIsOnATape` |
| If nothing shows that the tape was unmounted properly, a check that adds files closes the tape first, and the log and the result say why; a drive or an older drive agent that cannot tell counts as not unmounted. | `internal/library/checking` `TestACheckClosesATapeThatWasNotUnmounted`, `TestACheckLearnsWhatIsOnATape` (an unmounted tape stays open); `test/e2e` `TestACheckClosesATapeThatWasNotUnmounted`; `internal/tape/remote` `TestUnmountedOfAnOlderAgent` |
| Nothing writes to such a tape again: no files, no description, no note on the tape, and not what a rebuilt tape lacked; to read the catalog from it again does not open it. | `test/e2e` `TestACheckClosesATapeThatWasNotUnmounted`; `internal/tape/marking` `TestNoRepairForTheNoteAfterACheck`; `internal/collection/rebuilding` `TestNothingIsAddedToATapeThatACheckHasClosed`; `internal/recovery` `TestATapeThatACheckHasClosedStaysClosed` |
| If some of these files cannot be read, the check adds the others and fails, the tape is suspect, and the next check tries again. | `internal/library/checking` `TestACheckCannotLearnEverything`, `TestADeadTapeWithoutAList` |
| A check adds the files of a tape that is marked as damaged too; the tape does not count because of it, and a rebuild brings the files to the new tape. | `internal/library/checking` `TestACheckLearnsWhatIsOnADamagedTape`; `internal/library` `TestLearned`; `internal/store` `TestFilesOfADamagedTape`; `test/e2e` `TestRebuildADamagedTapeWithoutAList` |
| If the catalog knows no file of a damaged tape, the page of the rebuild offers the check in place of the plan. | `internal/web/pages/recovery` `TestRebuild` (golden `rebuild-no-file-is-known`), `TestRebuildSays`; `test/e2e` `TestRebuildADamagedTapeWithoutAList` |
| Until then such a tape is neither copied, moved nor rebuilt; marked as damaged, it is rebuilt, and the job says that there can have been more. | `internal/collection/copying` `TestNoCopyOfATapeWithoutAList`; `internal/collection/rebuilding` `TestMoveRefusesATapeWithoutAList`, `TestRebuildATapeWithoutAList`; `internal/library/checking` `TestOthersDoNotTakeATapeWithoutAList` |
| No text tells anybody to mark an older copy or a tape of snapshots as damaged and rebuild it; while it counts, the texts and the refused move say to restore first what only it has, and whoever does it has the files on another tape. | `internal/library` `TestATapeCanBeUnlisted`; `internal/web/pages/tapes` `TestUnlisted`; `internal/web/pages/recovery` `TestATapeThatNothingRebuilds`; `internal/web/pages/jobs` `TestProblemCards`; `internal/web/pages/tapecopy` `TestADamagedOlderCopy`; `test/e2e` `TestAnOlderCopyThatCannotBeChecked`, `TestATapeOfSnapshotsThatCannotBeChecked` |
| Before such a tape is marked as damaged, the question says how many files only it has, that they count as safe nowhere after that and come back only after a question, and whether the catalog may not know all of them. | `internal/web/pages/recovery` `TestATapeThatNothingRebuilds` (golden `lost-older`), `TestLost` (golden `lost-snapshots`) |
| Tapes names each such tape that is not destroyed, in the list and in the details, and what it says helps for one that counts, is lost, damaged or replaced; where files can be left, it also says how to read the tape without tapeshelf. | `internal/web/pages/tapes` `TestUnlisted`; `test/browser` `TestNobodyNeedsATape`; `test/e2e` `TestThePageTapesNamesTapesWithoutAList` |

### What is on every tape

| Decision | Proved by |
| --- | --- |
| `README.txt` says how to get files back without tapeshelf, with commands for this tape. | `internal/ontape` `TestReadme` |
| `manifest.csv.zst` has one line per file with path, size, date, sha256, item and place. | `internal/ontape` `TestManifest`, `TestTheSpecificationIsComplete` |
| `catalog.db.zst` is the whole catalog without tokens, notification addresses, the settings of the sign-in and snapshot commands with their output. | `internal/store` `TestCopyForTape`; `internal/ontape` `TestCatalog` |
| The catalog has the size of the folder from the job that wrote it, from a recovery, or from a check; Files by tape shows it. | `internal/collection/archiving` and `internal/collection/copying`: `described` and `wantCopy` in `rig_test.go`, for every tape; `internal/recovery` `TestRecoverInAnyOrder`; `internal/library/checking` `TestTheSizeOfTheDescription`; `internal/web/pages/files` `TestSizeOfTheOwnFolder` |
| `tape.json` says which tape this is and the format version. | `internal/ontape` `TestManifest` (tape.json fields), `TestANewerFormatIsRefused` |
| A tape with snapshots names the tapes of its chain up to itself and what each snapshot needs, and never one of another copy. | `internal/ontape` `TestATapeNamesItsChain`, `TestReadmeNamesTheOtherTapes`, `TestAChainOfOthers`, `TestTheCatalogOnATapeHasTheChain` |
| The list of one tape is enough for its snapshots: the README puts each together from all tapes that it needs. | `internal/ontape` `TestReadmeOfAChain`; `internal/collection/archiving` `TestAChainOnThreeTapes`, `TestTapeEndsInAChain`, `TestInterruptedBetweenTwoTapes`; `test/vm` `TestVirtualDrives` (make test-vtl) |
| Files of a snapshot on earlier tapes do not count as files of this tape, for a check, a copy or a recovery. | `internal/ontape` `TestATapeNamesItsChain`; `internal/library/checking` `TestATapeThatIsNewerThanTheCatalog` (case "a list with files of another tape") |
| A chain with a tape whose names the catalog does not know does not go on on another tape. | `internal/collection` `TestAChainWithoutNamesDoesNotGoOn` |
| The insert of a tape says which volumes its snapshots need too. | `internal/label/printing` `TestWhatInsertsSay` (cases "a full second tape", "an open sixth tape") |
| Only tapes with Photos get `previews.zip` and a standalone `index.html`. | `internal/ontape` `TestPhotos`, `TestNoPageForAnotherKind`; `test/browser` `TestThePageOnATapeWithPhotos` |
| Tapes of a collection with an exporter get `summary.jsonl.zst` and `summary/index.html`. | `internal/ontape` `TestSummary` |
| The cartridge memory gets the volume name. | `internal/tape/ltfs` `TestDriveFormat` (label is the name) |
| tapeshelf does not touch a tape that a newer version has written. | `internal/ontape` `TestANewerFormatIsRefused`; `internal/collection/archiving` `TestWritesNothingIfTheTapeDisagrees` |
| The description is rewritten by every job, and the tape has a whole one at every moment, also after a power cut. | `internal/ontape` `TestAnInterruptedWriteLeavesAWholeDescription`, `TestAPowerCutDuringWrite` |
| On a tape without an end of data, the description is the one from the last proper unmount. | `internal/tape/fake` and `internal/tape/ltfs` `TestConformance` (case "no end of data": a file that the interrupted session has replaced is the old one again) |
| User files keep their folders; a later version goes to `/_tapeshelf/versions/2/` and so on, and the manifest says which one is the current one. | `internal/ontape` `TestNames`, `TestReadmeOfAFileThatWasChangedBack`; `internal/collection/rebuilding` `TestMoveKeepsTheOrderOfVersions`, `TestRebuildKeepsTheOrderOfVersions`; `internal/collection/archiving` `TestVersionsKeepTheirOrder` |
| A user's folder `_tapeshelf` at the top of the storage folder is archived in packs. | `internal/pack` `TestNames` (Storable cases) |
| A file with duplicate content is not written again but has its manifest line. | `internal/ontape` `TestManifest` ("copy B/twin") |

## Writing and verifying

| Decision | Proved by |
| --- | --- |
| One job runs per drive at a time. | `internal/job` `TestTwoDrives` |
| A job that needs another tape waits, and a notification names the tape. | `internal/app` `TestTellingWhichTape` |
| A file whose size or date changes while written does not count, is tried once more at the end, then waits; the log says so. | `internal/collection/archiving` `TestFileThatNeverWorks`; `test/e2e` `TestSourceChangesDuringTheJob` |
| A content change with the same size and date: the tape has the file as it is now, and the catalog learns that. | `internal/catalog` `TestAChangeThatNoScanSees` |
| A file changed since the scan is written as it is now, once, and counts after the next scan. | `internal/collection/archiving` `TestChangedSinceTheScan`; `test/e2e` `TestSourceChangesDuringTheJob` |
| A missing share, or many unreadable files in a row, makes the job wait and retry every 15 minutes for 6 hours. | `internal/collection/archiving` `TestShareGoesAwayDuringTheWrite`; `internal/job` `TestTryAgainUntilItWorks`, `TestTryAgainGivesUp` |
| "Try now" retries at once; "Finish without them" ends the job, the rest waits and starts no job by itself. | `internal/job` `TestAnswerAJobThatTriesAgain`; `internal/collection/archiving` `TestFinishWithout` |
| Files never look deleted because their share is gone. | `test/e2e` `TestShareIsGone`; `internal/collection/archiving` `TestShareGoesAwayDuringTheWrite` |
| A source too slow for the drive goes through `/staging`; if that cannot be used, the file goes direct and this is counted. | `internal/pipeline` `TestSlowSourcesGoThroughStaging`, `TestObstacles` |
| The sidebar number counts jobs begun and not ended, also waiting or paused, not queued ones. | `internal/app` `TestJobs` |
| Every write is read back and compared by sha256 after an unmount and a new mount, before it counts. | `internal/collection/archiving` `TestInterruptedAtEveryMoment` (the sequence of drive operations) |
| An item counts as read back only as a whole. | `internal/collection/archiving` `TestCancelWhileAnItemIsReadBack` |
| A wrong file is written once more to the same tape; wrong again, the tape is closed and suspect and the job asks first. | `internal/collection/archiving` `TestWriteAgainWhatIsWrong`; `test/e2e` `TestTapeDoesNotKeepAFile` |
| After a cancel, what was written stays; unread files wait, stay planned for that tape, and the next job reads them back. | `internal/collection/archiving` `TestCancelOnTheSecondTape`, `TestCancelOnATapeThatHasEnded`; `test/e2e` `TestPauseCancelAndRestart` |
| A cancel in the last step waits until the tape has its new description. | `internal/collection/archiving` `TestCancelOnTheSecondTape` |
| A tape that ends early is closed with what is whole; the item that did not fit goes whole on the next tape. | `test/e2e` `TestTapeEndsEarly`; `internal/collection/archiving` `TestTapeEndsInAnItem` |
| After a drive error the tape is suspect and the job stops before another blank tape, also across a pause. | `internal/collection/archiving` `TestWriteErrorAsks`, `TestWriteErrorDuringAPause` |
| A tape that refuses to let go of a file is handled like a write error. | `internal/collection/archiving` `TestTapeThatLetsGoOfNothing` |
| After an error of the last unmount, everything on the tape counts, also a snapshot; the tape takes nothing more and is suspect. | `internal/collection/archiving` `TestSnapshotStaysAfterTheLastUnmountFails`, `TestLastUnmountFailsAndTheJobEnds`, `TestArchiveAfterTheLastUnmountFails`; `internal/collection/rebuilding` `TestLastUnmountFailsAfterCopyComesLater` |
| A suspect tape still counts, its check is due at once, and only a clean check makes it normal. | `internal/library` `TestSuspect` |
| A restore reads another copy before a suspect tape. | `internal/collection/restoring` `TestWhichCopy` |
| An open suspect tape gets nothing, not even a snapshot, until a check. | `internal/collection/archiving` `TestGoesOnWithoutTheTape`, `TestUnreadableChain` |
| A tape LTFS cannot open: the job stops, asks, and changes nothing yet; "Try again" mounts once more. | `internal/collection/archiving` `TestUnreadableTape` |
| "Go on without" marks it suspect, not closed; a clean check gives it files again, a failed one closes it; a cancel does the same. | `internal/collection/archiving` `TestGoesOnWithoutTheTape`, `TestCancelInsteadOfAnAnswer` |
| No blank tape is used up without that answer. | `internal/collection/archiving` `TestNewVolumeCannotBeRead`, `TestNothingOnTheSecondTape` |
| If nothing waiting fits on an empty short tape, the job asks before the next blank; the answer counts for that tape only. | `internal/collection/archiving` `TestNothingFits`, `TestNothingFitsIsAskedOnce` |
| A snapshot never goes back to an older tape, so the short empty tape stays empty. | `internal/collection/archiving` `TestSnapshotOnATapeThatIsTooSmall`, `TestSecondChainOnATapeThatIsTooSmall` |
| A tape that ends without warning keeps what it has but that does not count; the old manifest stays; the log says both. | `internal/collection/archiving` `TestWrongFileOnAFullTape` |
| A restart, a kill, a cable or a power cut that leaves the end of data on the tape loses at most what came after the last index sync; nothing synced is written again. | `test/e2e` `TestPowerCutAnywhere`, `TestPowerCutKeepsWhatWasCommitted`; `internal/job` `TestAPowerCutAtEverySync` |
| A power cut that leaves the tape without an end of data costs the whole interrupted session, which is written again on another tape. | `internal/collection/archiving` `TestANewTapeLosesItsEnd`, `TestAnOpenTapeLosesItsEnd` |
| Through staging, a power cut loses at most the last batch. | `internal/collection/archiving` `TestTheBufferIsFilledWhileItIsEmptied` |
| A restart or kill is no power cut and the job goes on; after a reboot it asks only if the tape was mounted for writing. | `internal/collection/archiving` `TestAsksOnlyIfTheTapeWasMounted`; `test/e2e` `TestJobGoesOnAfterARestart` |
| After a power cut, the job does not ask if its tape is in the drive and has no end of data. | `internal/collection/archiving` `TestANewTapeLosesItsEnd`, `TestTheLastStepLosesTheEnd` |
| After a kill, or a power cut that leaves the end of data on the tape, the job says LTFS looks for the end of the tape, and can be cancelled meanwhile. | `test/e2e` `TestPowerCutDuringTheRepair` |
| Unrecorded files are removed if the NAS has the same ones; anything else unknown stays and does not count. | `internal/collection/archiving` `TestTapeIsAheadOfTheCatalog`, `TestUnknownFilesStay`; `test/e2e` `TestPowerCutAndChangedFiles` |
| A tape whose index partition has lost its index in an unmount that was cut off is known by its label and the index of the data partition that the chip names, and the next job that writes repairs it. | `internal/tape/ltfs` `TestKilledDuringTheUnmount`, `TestLostIndex`; `test/vm` `TestVirtualDrives` (case "killed in the middle of an unmount") |
| Without that proof, it cannot be read and the log says why; it is other data only if the data partition ends behind its first index. | `internal/tape/ltfs` `TestLostIndex` |
| A job writes volume after volume; each is read back and described before the next blank tape is asked for. | `internal/collection/archiving` `TestSeveralVolumes`; `test/e2e` `TestThreeVolumes` |
| Between volumes the job looks again: what was kept for later is not written, and the rest must reach the threshold. | `internal/collection/archiving` `TestChoiceBetweenTwoVolumes`, `TestEnoughForTheNextVolume` |
| The job says which tape of how many; only tapes in hand have numbers. | `internal/collection/archiving` `TestSeveralVolumes` |
| A job ends if nothing on a new tape was right; an item that failed is not retried by the same job. | `internal/collection/archiving` `TestNothingOnTheSecondTape`, `TestFileThatNeverWorks` |
| One collection has one write job at a time. | `internal/collection/archiving` `TestNeverTwoJobs` |
| An item stays on its tape; later additions go there while it is open, else to another tape. | `internal/plan` `TestRules` (cases "an addition goes to the tape of its item", "an addition without room goes to the next tape as a whole"); `test/e2e` `TestAppendToAnOpenVolume` |
| Nothing is ever added to a closed volume; it closes at the threshold, without gap filling, at the tape end or a split file. | `test/e2e` `TestVolumeClosesAtTheThreshold`, `TestGapsAreFilled`; `internal/collection/archiving` `TestClosing`, `TestGaps` |
| A file larger than a tape is hashed first if unknown, read once while written, and begins again if its parts differ. | `internal/collection/archiving` `TestLargeFile`, `TestHashOfALargeFile`, `TestWrongPiece` |
| If it changes before the last part, earlier parts are worthless; if it only cannot be read, its parts stay. | `internal/collection/archiving` `TestLargeFileChanges`, `TestLargeFileThatCannotBeRead` |
| A tape with data is never overwritten unless the user types ERASE. | `internal/collection/archiving` `TestErasesOnlyWithTheWord`; `internal/tape/blanktape` `TestTapesThatAreAskedAbout` |
| tapeshelf never deletes files from the NAS. | `test/e2e` `TestWritingLeavesTheNASAsItWas` (power cut, tape ends early, write error, read-back error, cancel, a file that changes while it is read), `TestCopiesChecksAndRebuildsLeaveTheNASAsItWas` (with the backups of the catalog on the NAS), `TestRecoveryLeavesTheNASAsItWas`, `TestSnapshotsLeaveTheNASAsItWas`, `TestRestoreAddsOnlyWhereItIsSent`; `internal/collection` `TestTheStorageStaysAsItIs` |

### A tape without an end of data

| Decision | Proved by |
| --- | --- |
| The drive is asked when a tape is loaded, before any program of LTFS starts. | `internal/tape/scsi` `TestEndOfData`; `internal/tape/ltfs` `TestWhenTheEndIsAsked` |
| For a tape without an end of data, tapeshelf starts no program of LTFS and writes nothing, also not to the chip; only erasing after ERASE is possible. | `internal/tape/ltfs` `TestNoEndOfData`; the word: `internal/collection/archiving` `TestErasesOnlyWithTheWord` |
| Why it is never repaired: what was measured with an HP LTO-5 drive. | Not testable here: measured by hand on a real drive, and true only for that one |
| If the drive cannot say it and the record of the job shows a power cut while the tape was mounted for writing, the tape is treated as one without an end of data; without such a record, nothing changes (owner, 2027-01-01). | `internal/collection/archiving` `TestTheDriveCannotSayIt`, `TestTheTapeIsOutsideAfterThePowerCut` |
| In a drive that cannot say that the end is missing, what the catalog knows is enough for a job that reads; otherwise a tape that was not unmounted properly is asked for once with its tab closed. | `internal/collection/restoring` `TestRestoreFromATapeWithoutAnEnd`, `TestARestoreFindsNoEnd`; `internal/recovery` `TestRecoverInADriveThatCannotSayIt`; `internal/tape/fake` `TestReadNoEnd` |
| What the last proper unmount has left comes back without LTFS and with an open tab, each file compared with its checksum; every file that ever counted is among it. | a file that a check has learned from an interrupted session: `internal/library/checking` `TestACheckClosesATapeThatWasNotUnmounted`; what the last proper unmount has left comes back: `internal/tape/ltfs` `TestDriveReadsTheLastUnmount`; the comparison: `internal/collection/restoring` `TestRestoreFromATapeWithoutAnEnd` |
| If a power cut during an unmount has taken the index of the index partition, the one of the data partition that the chip names is read. | `internal/tape/ltfs` `TestPowerCutDuringTheUnmount`, `TestIndexOfTheDataPartition`; `internal/tape/fake` `TestNoEndAfterACutInUnmount` |
| Without a complete index, or if the chip does not show that the one of the data partition is at least as new as the last proper unmount, the tape cannot be read, and the error says why. | `internal/tape/ltfs` `TestWhichIndexIsRead`, `TestIndexOfTheDataPartition`, `TestNoIndexAtAll` |
| Such a tape is no foreign data: its label says which volume it has, and if the catalog knows that, the pages and the jobs name the tape. Nothing on it is read, written or counted. | `internal/tape/ltfs` `TestOnlyTheLabel`; `internal/tape/noend` `TestATapeKnownByItsLabel`; `internal/collection/archiving` `TestOnlyTheLabelIsLeft`; `internal/library/checking` `TestACheckKnowsTheLabel`; an older agent: `internal/tape/remote` `TestLabelOfAnOlderAgent`; `test/e2e` `TestOnlyTheLabelSaysWhichTapeItIs` |
| What the interrupted session has written does not count, also if it was synced, and waits again. | `internal/collection/archiving` `TestANewTapeLosesItsEnd`, `TestAnOpenTapeLosesItsEnd` |
| A job that writes leaves the tape and goes on with a blank one without a question, also if only the drive was without power. | `internal/collection/archiving` `TestANewTapeLosesItsEnd`, `TestAnOpenTapeLosesItsEnd`, `TestTheLastStepLosesTheEnd` |
| It writes again what had counted on the old tape and only the NAS still has, whatever the threshold says, and the log names what only the old tape has. | `internal/collection/archiving` `TestAnOpenTapeLosesItsEnd`, `TestWhatHadCountedNeedsNoThreshold` |
| If the tape is not in the drive, the job asks as after any power cut. | `internal/collection/archiving` `TestTheTapeIsOutsideAfterThePowerCut` |
| A snapshot, and the second copy of one, is written again as a full copy on a new tape, and the chain ends. | `internal/collection/archiving` `TestTheTapeOfAChainLosesItsEnd` |
| A copy, a rebuild and a move ask for the next blank tape and never touch the tapes that they read; a job that adds to a rebuilt tape ends and says so. | `internal/collection/copying` `TestTheCopyLosesItsEnd`, `TestACompleteCopyLosesItsEnd`; `internal/collection/rebuilding` `TestTheNewTapeLosesItsEnd`, `TestTheTapeOfAMoveLosesItsEnd`, `TestTheTapeLosesItsEndAsItGetsWhatItLacked` |
| A drive test says that the power was gone, and not that the drive has failed. | `internal/tape/selftest` `TestTheTapeLosesItsEnd` |
| The page "Insert a tape" says that the tape goes back into its case and that nobody should repair it. | `internal/web/pages/jobs` `TestWrongTapes`; that the job says so: `internal/collection/archiving` `TestAnOpenTapeLosesItsEnd` |

### Before something is added to the only copy

| Decision | Proved by |
| --- | --- |
| A write job on an open volume, a snapshot and its second copy on a tape of their chain, and a later addition to a rebuilt tape ask before they mount a tape with files that exist nowhere else; a job never asks about a tape that it has formatted itself. | `internal/library/worktape` `TestAsksOnceForEachTape`; `internal/collection/archiving` `TestTheOnlyCopyIsAddedTo`, `TestTheChainIsTheOnlyCopy`, `TestTheSecondChainIsTheOnlyCopy`; `internal/collection/rebuilding` `TestAddsToTheOnlyCopy` |
| The job stops and does not keep its drive, also one that has begun by itself. | `internal/collection/archiving` `TestTheOnlyCopyIsAddedTo` |
| "Nowhere else" is the third group of a lost tape, with older versions and old snapshots, and every doubt counts as "only here". | `internal/catalog` `TestOnlyOn`, `TestOnlyOnWithDoubts`, `TestElsewhereOfPacksAndParts`; `internal/scan` `TestDoubts`; `internal/library/worktape` `TestAsksWhenInDoubt`, `TestAsksNobodyIfAnotherTapeHasTheFiles` |
| The question has the number and the size of these files, what a power cut would do, and what each answer costs, also that a chain ends. | `internal/web/pages/jobs` `TestTheOnlyCopy` |
| "Add to this tape" is kept with the tape, and no job asks about it again (owner, 2027-01-01). | `internal/library` `TestAgreeToAdd`; `internal/library/worktape` `TestAsksOnceForEachTape`; `internal/collection/archiving` `TestTheOnlyCopyIsAddedTo` |
| "Use a blank tape" closes the tape and goes on with the next volume, and for snapshots with a full copy; a cancel changes nothing. | `internal/collection/archiving` `TestABlankTapeInPlaceOfTheOnlyCopy`, `TestABlankTapeInPlaceOfTheChain`, `TestTheQuestionAboutTheOnlyCopyIsCancelled` |
| A job asks without its tape in the drive, and does not ask in the middle once it has begun to add. | `internal/library/worktape` `TestAsksOnlyBeforeItBegins`; `internal/collection/rebuilding` `TestAddsToTheOnlyCopy` |
| The job that adds what a rebuilt tape has lacked offers no blank tape; who does not want it cancels the job. | `internal/collection/rebuilding` `TestAddsToTheOnlyCopy`; `internal/problem` `TestTheOnlyCopyOnAFullTape`; `internal/web/pages/jobs` `TestTheOnlyCopy` |

### Which tape a job takes

| Decision | Proved by |
| --- | --- |
| A job that needs its own tape takes only that cartridge with that volume; nothing is written to any other one. | `internal/collection/archiving` `TestAppendsOnlyToTheRightTape`, `TestVolumeIsComparedAfterTheMount`; `test/e2e` `TestInsertedWhenAnotherTapeIsWanted` |
| A wrong tape of the catalog stays in the drive with "Eject now" on the page "Insert a tape", and the job does not look at it again until it has left; any other tape is ejected (owner, 2026-12-21). | `internal/job` `TestAWrongTapeOfTheCatalogStays`; `internal/library/checking` `TestWhichTape`; `internal/collection/copying` `TestWrongTapes`; `internal/web/pages/jobs` `TestInsertPage` (golden `test/golden/pages/jobs/insert-page.html`); `test/e2e` `TestInsertedWhenAnotherTapeIsWanted` |
| A blank tape the drive can write is used; any doubt counts as not blank. | `internal/tape/blanktape` `TestBlankTapeIsUsedAtOnce`; `internal/collection/archiving` `TestFormatsOnlyABlankTape` |
| A library tape, or a blank cartridge the catalog counts on, stays in the drive untouched and is named. | `internal/tape/blanktape` `TestTapesThatAreEjected` (cases "of the catalog", "of the catalog, erased by somebody else") |
| Unknown data: the job asks for ERASE or another tape. | `internal/tape/blanktape` `TestTapesThatAreAskedAbout` (case "a volume of another program") |
| A write-protected tape is ejected with a note about the red tab. | `internal/tape/blanktape` `TestTapesThatAreEjected` (case "write-protected") |
| A tape with an unreadable chip, unknown content or an unusable generation is ejected without a question. | `internal/tape/blanktape` `TestTapesThatAreEjected` (cases "with an unreadable chip", "with unknown content", "too old to write") |
| A cleaning cartridge cleans, and the job asks for its tape again. | `internal/tape/blanktape` `TestCleaningCartridgeInsteadOfATape`; `test/e2e` `TestCleanTheDrive` |
| Only destroyed or retired tapes may be erased, with the files that exist nowhere else; also a copy of that volume. | `internal/library` `TestWhichTapesMayBeErased`, `TestFilesThatExistNowhereElse`; `test/e2e` `TestEraseATapeThatWasGivenUp` |
| A retired or foreign tape without an end of data gets the question with ERASE, which says what is wrong with it; a damaged one is never offered. | `internal/tape/blanktape` `TestTapesThatAreAskedAbout` (the cases "without an end of data"), `TestTapesThatAreEjected` (case "damaged, without an end of data"); `internal/web/pages/jobs` `TestInsertFragments` (golden `insert-erase-no-end.html`) |
| The same holds if only the label of such a tape can be read. | `internal/tape/blanktape` `TestTapesThatAreAskedAbout`, `TestTapesThatAreEjected` (the cases "only its label can be read") |
| The question also says how many files count as on the NAS although no scan has found their folder since a recovery, and whether the catalog may lack files of the tape. | `internal/catalog` `TestElsewhereNotSeen`; `internal/library` `TestWhatIsLostWithATape`; `internal/recovery` `TestTheQuestionBeforeAnEraseAfterARecovery`; `internal/web/pages/jobs` `TestInsertFragments` (golden `insert-in-doubt.html`) |
| A tape of another tapeshelf is asked about, named, with a warning that a lost catalog can come from it. | `internal/tape/blanktape` `TestTapesThatAreAskedAbout` (case "a tape of another tapeshelf"); `test/e2e` `TestTapeOfAnotherTapeshelf` |
| A tape that still moves is not judged; a first look that fails gets a second one, and a tape whose beginning was unreadable once is not blank until it is erased or inserted again. | `internal/tape/ltfs` `TestTapeThatIsStillMoving`, `TestLocateThatDidNotHappen`, `TestSecondLookAtATape`, `TestIdentify`; `internal/tape/scsi` `TestErrors`; `internal/lab` `TestBeginningOfATape` |
| Interrupted formatting or erasing, or data of a failed drive test, is not blank and is asked about. | `test/e2e` `TestTapeOfACancelledTest`, `TestPowerCutDuringErase`; `internal/tape/blanktape` `TestInterruptedErase` |
| A format that was interrupted uses up its tape number. | `internal/library` `TestANumberIsUsedFromBeginOn` |
| ERASE is exactly that word, checked by the server. | `internal/tape/blanktape` `TestTapesThatAreAskedAbout` |
| ERASE holds for the tape in the drive until it leaves, or the server or drive restarts. | `internal/tape/blanktape` `TestAnswersThatComeTooLate`, `TestTapeIsPutBackAfterTheAnswer`; `test/e2e` `TestQuestionAfterARestart` |
| ERASE counts once; the job compares cartridge and contents again before erasing. | `internal/tape/blanktape` `TestOnlyOneAnswerCounts`, `TestTapeIsExchangedRightBeforeTheErase` |
| ERASE is for what the question has said: if more files can be lost by then, nothing is erased, and the job asks again. | `internal/tape/blanktape` `TestMoreIsLostThanTheQuestionHasSaid`; `internal/library` `TestWhatIsLostWithATape` |
| An answer after a skip, pause or cancel is refused; a job that needs no tape any more erases nothing. | `internal/tape/blanktape` `TestJobChangesWithTheAnswer`; `internal/collection/archiving` `TestErasesOnlyWithTheWord` |
| An interrupted erase asks again; a failed erase or a tape not blank afterwards is ejected with a warning. | `internal/tape/blanktape` `TestInterruptedErase`, `TestEraseFails`, `TestTapeIsNotBlankAfterTheErase` |
| The previous job's tape still in the drive is ejected silently, with no word about a wrong tape anywhere. | `test/e2e` `TestTheTapeOfTheJobBeforeIsNoWrongOne` |
| A used tape stays "done with" until it leaves the drive, per drive, stored across restarts. | `test/e2e` `TestTheTapeOfTheJobBeforeIsNoWrongOne` (cases "a check after a restart", "a check after a power cut") |
| Any other tape, or the same one reinserted, is named as inserted by somebody, with nothing written to it. | `test/e2e` `TestTheTapeOfTheJobBeforeIsNoWrongOne`, `TestInsertedWhenABlankTapeIsWanted` |
| A tape swapped for itself while tapeshelf or the drive is off counts as done with. | Not testable here: nobody can see a cartridge change while the drive is off |
| A reason that matters, such as the red tab, is always said. | `internal/tape/blanktape` `TestTapesThatAreEjected` (case "write-protected") |

### The page Jobs

| Decision | Proved by |
| --- | --- |
| Times come from the median of the last five steps of at least a minute, per kind and step. | `internal/job` `TestRates` |
| Without measurements, the best speed of the drive; with several drives, no times. | `internal/app` `TestJobTime` (cases "nothing measured", "two drives") |
| A queued job says what it moves, when to insert which tapes, and how long, reading back included. | `internal/app` `TestTapeChanges` |
| "Blank tapes you have" shows the counted number, what they are planned for and what to buy; typing corrects it; each format takes one. | `internal/web/pages/jobs` `TestBlank`; `internal/library` `TestBlankTapes` |
| "Notifications" says what each channel tells and links to the settings. | `internal/web/pages/jobs` `TestPage` (golden `test/golden/pages/jobs/page.html`) |
| The card of a job names the tape that it uses now: a copy, a rebuild and a move the one that they read, then the new one, or both with two drives; while it waits, only the tape to insert. | `internal/collection/copying` and `internal/collection/rebuilding` `TestTheTapesInUse`, `TestTheTapesInUseAroundEveryCall`; `internal/job` `TestPresenter`; `internal/web/pages/jobs` `TestNamesTheTapeToInsert` |
| "Done" says verified, healthy or not healthy, not all readable for the check of a drive, finished late with the reason, and how far a cancelled job came. | `internal/web/pages/jobs` `TestDone`, `TestHowFarACancelledJobCame`; `internal/app` `TestWhatAJobHasProved` |
| A button acts only on what its card shows; if things changed, nothing happens and the card shows the new state. | `internal/web/pages/jobs` `TestActions`; `internal/tape/blanktape` `TestAnswersThatComeTooLate` |

### A job that waits for a tape

| Decision | Proved by |
| --- | --- |
| The page says which tape, where it is, which drive, and what happens to every other tape. | `internal/web/pages/jobs` `TestInsertStates`, `TestInsertPage` |
| A tape elsewhere or on the way is said, and skipping is proposed. | `internal/web/pages/jobs` `TestInsertStates` (cases "elsewhere", "on-the-way") |
| A tape a job has used only goes back into its case; catalog tapes are never offered for erasing. | `internal/web/pages/jobs` `TestWrongTapes`, `TestKindsOfTapes` |
| The question about a tape with data is the same on the page of the job and on Jobs; Overview has a box with one button that leads to it. | `internal/web/pages/jobs` `TestQuestionOnTheCard`; `internal/web/pages/overview` `TestTheFirstJobAsks`; `test/browser` `TestTheQuestionIsFoundFromOverview` |
| The page of the job and the links to it say "Insert" only while the job needs a tape, and "Decide about this tape" with a question. | `internal/web/pages/jobs` `TestInsertHead`; `internal/web/pages/overview` `TestTheNextThingIsADecision`; `internal/web` `TestEveryPageHasTheSameWordsForAJob` |
| A job that waits and has moved nothing has no bar and no percentage. | `internal/web/pages/jobs` `TestQuestionOnTheCard` |
| A foreign tape needs ERASE typed; field and button name the tape; the page shows its file count and first folders. | `internal/web/pages/jobs` `TestErasingNeedsAWord` (golden `insert-foreign.html`); `test/browser` `TestEraseIsTyped` |
| The second copy of a snapshot waits without the drive, and the user is still asked for its tape. | `internal/collection/archiving` `TestSecondWriteWaits`; `test/e2e` `TestSecondChainAndATapeThatNoJobNeeds` |
| For copy 2 or 3 the page says which copy the tape is, and where it belongs. | `internal/web/pages/jobs` `TestInsertPage` (golden `insert-elsewhere.html`) |
| For a blank tape that becomes copy 2 or 3, the page says which copy it becomes. | `internal/web/pages/jobs` `TestInsertStates` (cases "blank-copy-2" and "blank-copy-3") |
| Skip frees the drive; the skipped job goes on when its tape comes while the drive is idle, and drops its question. | `internal/job` `TestSkip`, `TestASkippedJobStartsWhenTheDriveIsFree`; `internal/tape/blanktape` `TestSnoozeAndSkip` |
| "Remind me in 1 h" changes nothing; the job goes on with its tape and a question stays open. | `internal/tape/blanktape` `TestSnoozeAndSkip`; `internal/job` `TestSnoozeEndsByItself` |
| "Eject now" works while no job uses the tape, and takes a question about it back. | `internal/web/pages/jobs` `TestEject`; `internal/tape/blanktape` `TestAnswersThatComeTooLate` (case "the tape is ejected") |

### Problems

| Decision | Proved by |
| --- | --- |
| Problems are what waits for a decision beyond a tape; a failed job is history, not a problem. | `internal/app` `TestProblemsOfJobs`; `internal/web/pages/jobs` `TestProblemsPage` |
| Each card says what happened, what is safe and what to do. | `internal/web/pages/jobs` `TestProblemCards` |
| Jobs shows the number of problems with a link; the sidebar keeps counting jobs. | `internal/web/pages/jobs` `TestProblemCount`; `test/browser` `TestProblemIsSolvedInAnotherTab` |
| A problem solved in one tab disappears from all tabs. | `test/browser` `TestProblemIsSolvedInAnotherTab` |
| Each kind takes only its own answers. | `internal/problem` `TestEveryKindTakesItsAnswersOnly`; `internal/api` `TestEveryKindTakesItsActionsOnly` |
| Foreign data in the drive: the job waits, keeps the drive, takes ERASE or another tape. | `internal/tape/blanktape` `TestTapesThatAreAskedAbout`; `test/e2e` `TestEraseATapeOfAnotherProgram` |
| A folder that cannot be reached: retries every 15 minutes, stops after 6 hours; Try now or Finish without. | `internal/job` `TestTryAgainUntilItWorks`, `TestTryAgainGivesUp`; `test/e2e` `TestFinishWithoutAShare` |
| A failed or timed-out command before a snapshot stops the job before any tape; Run it again. | `internal/collection/archiving` `TestCommandBeforeSnapshot`, `TestCommandEndsWithItsGroup` |
| A write error closes the tape as suspect; answers are a blank tape or cleaning first. | `internal/collection/archiving` `TestWriteErrorAsks`; `internal/job` `TestTheCleaningStaysFirst` |
| A tape that does not keep a file twice is handled the same way. | `internal/collection/archiving` `TestWriteAgainWhatIsWrong`; `test/e2e` `TestTapeDoesNotKeepAFile` |
| LTFS cannot read the tape: stopped, tape unchanged, suspect if the job goes on without it. | `internal/collection/archiving` `TestUnreadableTape`, `TestGoesOnWithoutTheTape` |
| Nothing fits an empty tape: stopped before the next blank tape. | `internal/collection/archiving` `TestNothingFits` |
| A drive gone three times at the same place stops the job; Continue. | `internal/job` `TestTheDriveIsGoneAgainAndAgain`, `TestTheSecondDriveFailsAgainAndAgain` |
| A power cut stops the job without its drive; Continue, or Later until somebody resumes it. | `test/e2e` `TestPowerCutQuestion` |
| A tape without an end of data has a card that takes no answer, with the files that the NAS, another tape or only this one has; it ends when nothing is only there, or when the tape is retired, replaced or destroyed. | `internal/library` `TestProblemOfATapeWithoutAnEnd`; `internal/web/pages/jobs` `TestTapeWithoutAnEnd`; `internal/problem` `TestEveryKindTakesItsAnswersOnly` |
| The numbers of that card follow each scan and each job, there is a new card if something is only on the tape again, and Overview has it too. | `internal/tape/noend` `TestTheProblemFollowsTheScans`; `internal/library` `TestProblemOfATapeWithoutAnEnd`; `internal/web/pages/overview` `TestATapeWithoutAnEnd` |
| A tape with files that exist nowhere else stops the job before the mount; Add to this tape, or Use a blank tape. | `internal/collection/archiving` `TestTheOnlyCopyIsAddedTo`, `TestABlankTapeInPlaceOfTheOnlyCopy`; `internal/web/pages/jobs` `TestTheOnlyCopy`; `internal/problem` `TestEveryKindTakesItsAnswersOnly` |
| A failed check closes the tape as suspect; Rebuild or Check again. | `internal/library` `TestResultsOfChecks`; `internal/library/checking` `TestUnreadableFiles` |
| A drive that asks for cleaning: the job goes on, and the problem ends when the drive stops asking. | `test/e2e` `TestDirtyDriveIsAProblem` |
| An answer counts once and only while the problem is open; a second answer changes nothing. | `internal/job` `TestAnAnswerCountsOnce`; `internal/api` `TestEveryKindTakesItsActionsOnly` |
| A waiting job can be cancelled; what is on tape stays. | `internal/collection/archiving` `TestCancelInsteadOfAnAnswer`; `test/e2e` `TestTapeDoesNotKeepAFile` |
| What needs no answer (no room for a manifest, unreadable files) is only in the log. | `internal/problem` `TestEveryKindTakesItsAnswersOnly` (the closed list of kinds); `internal/collection/archiving` `TestWrongFileOnAFullTape` |

### A buffer for slow sources

| Decision | Proved by |
| --- | --- |
| Stops are counted per job and source; syncs, tape changes, pauses, missing shares and refills are not stops. | `internal/pipeline` `TestWhatIsNoStop`, `TestASyncFillsTheMemoryOfTheDrive`, `TestRefillsAreCounted`; `internal/collection/archiving` `TestTheJobSaysWhyTheTapeStops` |
| Too often: over 100 per full tape, at least 10 in the job, and at least a thirtieth of a tape written. | `internal/buffer` `TestNoReason`, `TestTheLimitIsForAFullTape` |
| The newest such job decides. | `internal/buffer` `TestWhetherItHelped` |
| Only records of the last 180 days count. | `internal/app` `TestBufferAdviceExpiresAfter180Days` |
| Before the first tape, the storage check names a source that would stop the tape too often. | `internal/buffer` `TestBeforeTheFirstTape` |
| Each reason why staging does not help is found and named. | `internal/buffer` `TestReasons`; `internal/pipeline` `TestObstacles` |
| The proposal is 100 GB, 150 for LTO-8, 200 for LTO-9, 300 for LTO-10, or less if that is enough. | `internal/buffer` `TestModel`, `TestProposal` |
| The buffer is filled, then emptied and refilled together; the tape starts early if the rest comes in time; order is kept. | `internal/pipeline` `TestTheSpoolInCircles`, `TestTheLastRunBeginsInTime`, `TestAFileLargerThanTheSpool`; `internal/collection/archiving` `TestASmallJobDoesNotWaitForAFullBuffer` |
| The buffer never takes more than its size. | `internal/pipeline` `TestStagingIsFilledToTheLimit`, `TestACrampedStagingFolder` |
| The buffer always leaves 1 GB of the disk free. | `internal/pipeline` `TestStagingLeavesOneGBFree` |
| A disk too slow for both at once switches to turns within seconds; too slow even then, files go direct. | `internal/pipeline` `TestTheDiskDoesWhatItCan`, `TestTheDiskIsTooSlow` |
| Nothing counts as written because it is in the buffer; after a cut, pause or error it is read from the source again. | `internal/pipeline` `TestAnEndInTheMiddleOfBoth`; `internal/collection/archiving` `TestTheBufferIsFilledWhileItIsEmptied` |
| Up to 100,000 small files wait in the buffer. | `internal/pipeline` `TestSmallFilesFillTheSpool` |
| 100 GB at 38 MB/s gives 10 stops on a full LTO-5 tape, 14 at most, without a longer job. | `internal/buffer` `TestModel` |
| A buffer that does not at least halve the stops is not proposed. | `internal/buffer` `TestNotWorthIt` |
| A source found slow in the middle of a large file goes through the buffer from there on. | `internal/pipeline` `TestFoundLate`, `TestSlowSourceIsFoundOut` |
| A calm card on Overview and Jobs, only for a source that stopped the tape; one message per source. | `internal/web/pages/askbuffer` `TestCard`, `TestStory`; `internal/app` `TestTellingAboutTheBuffer`; `internal/buffer` `TestNews` |
| `/drives/buffer` has only the steps for this case, with buttons or compose lines. | `internal/web/pages/settings` `TestBufferSteps`, `TestBufferButtons`; `test/e2e` `TestABufferForASlowShare` |
| A running job takes a new setting with its next tape, a pause or a restart. | `internal/collection/archiving` `TestWritingSettingsChangeAtTheNextSession` |
| The page checks the folder: mounted, free room, speed; a folder in the container or on the source disk is no buffer. | `internal/web/pages/settings` `TestBufferFolder`, `TestCheckBuffer` |
| The disk is measured only when it matters, never while a job runs, and stops when one begins. | `internal/app` `TestCheckBuffer`; `internal/storage` `TestCheckStaging`; `internal/buffer` `TestNeeded` |
| The measurement leaves no file behind if the process dies. | `internal/storage` `TestDiskSpeedAfterACrash` |
| The measurement writes at most 1 GB and takes at most 10 seconds. | `internal/storage` `TestDiskSpeedLimits` |
| Whether it helped is said once after the next job: a card for three days and one message. | `internal/buffer` `TestWhetherItHelped`, `TestNews`; `internal/web/pages/settings` `TestBufferWorks` |
| Copies and rebuilt tapes come from `/staging`, so only its own disk can be too slow. | `internal/buffer` `TestTheStagingFolderItself` |
| A copy with two drives counts nothing for the advice. | `internal/collection/copying` `TestTwoDriveCopyKeepsNoBufferRecords` |
| "Not now" lasts 30 days, "never" is per source, and the answers can be taken back. | `internal/buffer` `TestAnswers`; `internal/web/pages/settings` `TestBufferAnswers` |
| None of this ever stops or fails a job. | `internal/buffer` `TestKeepCannotStore` |

### What a job says while files wait for the tape

| Decision | Proved by |
| --- | --- |
| The card of a job that writes a tape says first what happens next and when, then why, then the bars. | `internal/web/pages/jobs` `TestTheWayOfTheFiles`; `test/browser` `TestJobsProgress`, `TestBarsOfAJob` |
| While files are collected, the job says "Collecting files" and the drive "Waits on purpose", with the time from when it writes; Overview and Collections say it in a few words. | `internal/web/pages/jobs` `TestTheWayOfTheFiles`, `TestCollectingInAFewWords`, `TestTheDriveFollowsTheJob`; `internal/web/pages/overview` `TestPage` |
| What is collected and what is on the tape have a bar each; progress counts only the tape. | `internal/web/pages/jobs` `TestTheWayOfTheFiles`; `internal/library/worktape` `TestGotten`, `TestBuffer` |
| The mark comes from the rules by which the tape starts, and moves with the speed of the files. | `internal/pipeline` `TestStartsAt`, `TestProgressSaysWhenTheTapeStarts`; `internal/tape/spool` `TestWhenTheTapeStarts`; `internal/collection/archiving` `TestWhenTheTapeBegins` |
| With "Collect everything first" the mark is at the end. | `internal/tape/spool` `TestWhenTheTapeStarts`; `internal/collection/archiving` `TestWhenTheTapeBegins`; `internal/web/pages/jobs` `TestWhatIsNotKnownYet` |
| The mark is never before the end of the file that arrives now. | `internal/library/worktape` `TestBuffer` |
| In the first minute, or with an older program on the other computer, there is no mark and no time, and the text says so. | `internal/library/worktape` `TestBuffer`; `internal/web/pages/jobs` `TestWhatIsNotKnownYet` |
| If the job is larger than the buffer, the bar is the buffer. | `internal/web/pages/jobs` `TestTheWayOfTheFiles`; `internal/collection/archiving` `TestTheBufferIsFilledWhileItIsEmptied` |
| While the tape runs, the bar shows what waits, the text whether it is enough to the end, and below the steps is how often the tape has stopped. | `internal/web/pages/jobs` `TestTheWayOfTheFiles`, `TestWhatIsNotKnownYet` |
| "Nothing has arrived" comes after a minute without an answer of the NAS, never while hashing, winding or waiting for room; after two minutes the job waits for the folder. | `internal/pipeline` `TestQuietSource`, `TestProgressSaysWhenTheTapeStarts`; `internal/collection/copying` `TestCopyWithTwoDrives`; `internal/web/pages/jobs` `TestCardsWithoutABuffer` |
| When the job is done counts the wait for the start and the time until everything has come. | `internal/app` `TestJobTimeWithABuffer` |
| The numbers move without a new page; each bar has them as text and for screen readers. | `internal/job` `TestBuffered`; `test/browser` `TestJobsProgress`, `TestBarsOfAJob` |
| A job without a buffer has the same card with the bar of the tape alone. | `internal/web/pages/jobs` `TestCardsWithoutABuffer` |

### The settings of writing

| Decision | Proved by |
| --- | --- |
| The page Drives has the five writing values, each with a sentence and its default. | `internal/web/pages/settings` `TestWritingForm`, `TestWritingTexts` |
| Which folders use the buffer is a choice of three, not the numbers -1 and 0. | `internal/web/pages/settings` `TestWritingForm` |
| A value from compose.yml is locked. | `internal/web/pages/settings` `TestWritingFromCompose` |
| A settings page and the token list follow changes from elsewhere, and never lose what is typed. | `test/browser` `TestSettingsFollow`, `TestTypedAfterAConflict` |
| Save is refused only if one of the form's own settings changed meanwhile. | `internal/web/pages/settings` `TestTwoPagesAtOnce`, `TestMarks` |

## Catalog and metadata

| Decision | Proved by |
| --- | --- |
| The catalog takes about 300 bytes per file. | `test/scale` `TestCatalogOfFiveMillionFiles` (make test-scale; asserts at most 400 bytes) |
| Each file has path, item, size, time, sha256, places on tape, versions and NAS state; photo details only in Photos. | `internal/catalog` `TestDetailsOfFiles`; `internal/preview` `TestOnlyPhotosGetPreviews` |
| The catalog is backed up every night and copied to every tape. | `internal/catalog/backup` `TestEveryNight`; `internal/ontape` `TestCatalog` |
| Changes are found by size and time, then sha256; moves with the same content are recorded, not written again. | `internal/scan` `TestAnUnchangedTreeIsNeitherReadNorWritten`, `TestMoves`; `test/e2e` `TestAppendToAnOpenVolume` |

### Owner, type and extended attributes

| Decision | Proved by |
| --- | --- |
| Each switch alone decides what goes into catalog, manifest and packs. | `internal/collection/archiving` `TestEachSwitch`; `internal/ontape` `TestManifestWithAndWithoutDetails` |
| Owner and mode, and the type, are on at first; extended attributes are off. | `internal/config` `TestPrecedenceOfEverySetting` (cases "catalog.keep_owner", "catalog.keep_mime", "catalog.keep_xattrs") |
| The type comes from the first bytes, not the name. | `internal/scan` `TestTypesComeWithTheHash`; `internal/filemeta` `TestTypeOf` |
| chmod or chown is no change: no version, nothing in "What changed", nothing written again. | `internal/scan` `TestOwnersAreNoChange`; `internal/catalog` `TestDetailsAreNoVersion`; `internal/collection/archiving` `TestAnotherModeIsNotWritten` |
| After switching on, the next scan brings owners and attributes; types come only when a file is read anyway. | `internal/scan` `TestOwnersAreNoChange`, `TestTypesComeWithTheHash`, `TestAttributesOfFiles` |
| After switching off nothing more is collected or written; attributes are deleted from the catalog at once. | `internal/collection/archiving` `TestSwitchedOffAfterTheScan`; `internal/scan` `TestAttributesSwitchedOffDuringTheScan`; `internal/catalog` `TestDetailsOfVersions` |
| Owners are kept as numbers. | `internal/api` `TestFiles` (`"owner":{"uid":…,"gid":…}`) |
| The details of a file show the owner as numbers with the mode, and the whole sha256 (owner, 2026-12-21). | `internal/web/pages/files` `TestTheDetailsOfAFile` (golden `test/golden/pages/files/collection.html`) |
| Only `user.` attributes; never `security.*`, `trusted.*`, `system.*`, nor `user.DOSATTRIB`. | `internal/filemeta` `TestWanted`, `TestRead` |
| `user.org.netatalk.Metadata` is left out too. | `internal/filemeta` `TestWanted` (case `user.org.netatalk.Metadata`) |
| Of a file with an ACL the mode is kept, its group digit being the mask. | Not testable here: Linux reports the ACL mask in the mode; tapeshelf stores the mode as it is |
| At most 32 attributes and 4096 bytes, by name order; one that does not fit is left out whole and counted. | `internal/filemeta` `TestCollect` |
| Attribute values are never shown on Files or in the API, only names and sizes. | `internal/api` `TestFiles`; `internal/web/pages/files` `TestPages` (golden `test/golden/pages/files/details.html`) |
| Files on a cloud mount are not asked for attributes. | `internal/scan` `TestACloudIsNotAskedForAttributes` |
| A restored file gets owner, mode and attributes back if allowed, never setuid or setgid. | `internal/filemeta` `TestApply`, `TestApplyTakesSetuidAway`, `TestApplyAnotherOwner` |

### Rebuilding the catalog from tapes

| Decision | Proved by |
| --- | --- |
| Any tape can come first, the others in any order. | `internal/recovery` `TestRecoverInAnyOrder` |
| The newest copy of the catalog counts; an older one never replaces it. | `internal/recovery` `TestRecoverInAnyOrder`, `TestAsksForNewerTapes` |
| Tapes that may be newer are asked for; they can be skipped, and the page says what is missing and since when. | `internal/recovery` `TestAsksForNewerTapes`, `TestSkip`; `internal/web/pages/recovery` `TestSteps` (case "skipped") |
| A tape of another tapeshelf with the same number is recognised by its id, and nothing is read from it into the catalog. | `internal/recovery` `TestAnotherLibrary` |
| A tape that is not added gets the reason, on the page and in the job; only one whose own catalog says so is called one of another tapeshelf. | `internal/recovery` `TestTheNumberIsTaken`, `TestOnlyItsList`, `TestRefusals`, `TestAnotherLibrary`; `internal/web/pages/recovery` `TestDrive` (goldens `drive-other`, `drive-not-added`) |
| The job names the tape that has the number and says whether the refused one is of this library; for a tape with only its list, nothing says where it belongs, and another tape can speak for it only before the end of the setup; its files can be read without tapeshelf. | `internal/recovery` `TestTheNumberIsTaken`, `TestOnlyItsList`; `test/e2e` `TestATapeWhoseNumberIsTaken` |
| After the setup, the page `/recovery` reads the tape in the drive with the job and the evidence of the API, says what is new or why nothing was added, and names a job that keeps the drive or the number. The question with ERASE leads there for a tape of tapeshelf. | `internal/web/pages/recovery` `TestAdd`, `TestAddOnThePage`; `internal/web/pages/jobs` `TestWrongTapes`; `internal/recovery` `TestAJobKeepsTheNumber`, `TestOnlyItsList`; `test/e2e` `TestReadATapeInsteadOfErasingIt`; `test/browser` `TestTheWholeRecovery` |
| Reading never changes a tape; an empty catalog instead needs FRESH typed. | `internal/recovery` `TestRecoverInAnyOrder`, `TestStartFresh` |
| Notification addresses, the settings of the sign-in, snapshot commands and API tokens are on no tape. | `internal/store` `TestCopyForTape`, `TestOpenCopy` (case "with the sign-in of its instance"); `internal/ontape` `TestCatalog` |

### Looking at the catalog

| Decision | Proved by |
| --- | --- |
| "Not on tape yet" has files no counting tape has, waiting or later; a file returns here when its only tape is lost. | `internal/catalog` `TestList`, `TestLostAndFoundTapes` |
| "Later" is the part of those kept for later. | `internal/catalog` `TestList` (filter `KeptForLater`) |
| "Only on tape": content gone from the NAS but on a counting tape; moves and duplicates are not there. | `internal/catalog` `TestList` (filter `OnlyOnTape`) |
| "Deleted from the NAS": not found by the last scan at any path, on tape or not. | `internal/catalog` `TestList` (filter `DeletedFiles`) |
| A folder with something waiting is "not on tape yet"; it is "later" if all it lacks is kept for later. | `internal/catalog` `TestStatusOfAFolder` |
| A file gone from the NAS whose tapes are all gone is "lost", and stays in the catalog. | `internal/catalog` `TestList` (case "only lost"), `TestLostAndFoundTapes` |
| A moved folder stays under its old name as "moved on the NAS", names the new path, counts partial moves and losses. | `internal/catalog` `TestAFolderSaysWhatWasMoved`; `test/e2e` `TestARenamedFolderComesBack` |
| A tape's contents stay visible after it was lost or replaced, at the paths of that time. | `internal/catalog` `TestList` |
| Search finds a file when every word is somewhere in its path, in any order, also mid-name. | `internal/catalog` `TestSearch` |
| Case, accents, ß, curly quotes and long dashes make no difference. | `internal/catalog` `TestSearch` (cases "zdjecia", "strasse", "it's", "- done") |
| No character is special; `/` works inside a word. | `internal/catalog` `TestSearch` (cases `"*"`, `"a* b^2"`, `"not and or"`, `"07/dsc"`) |
| One or two letters work, also in Chinese or Japanese; a name with spaces is several words. | `internal/catalog` `TestSearch` (cases "写", "z", "with spaces", "ones") |
| Files gone from the NAS are found only on request. | `internal/catalog` `TestSearchWhileAScanRuns` (search with `Gone`) |
| Results come in the order found on the NAS; there is no ranking. | `internal/catalog` `TestSearch` |

### Finding and restoring files

| Decision | Proved by |
| --- | --- |
| Search, filter, folder and page are in the address; a link, reload and Back keep them. | `test/browser` `TestSelectForRestore`, `TestRestoreFromFolders` |
| A large catalog is read in parts; the page never says "nothing found" while more remains, goes on for a while, then asks. | `internal/web/pages/files` `TestEmptyPagesAreNotTheEnd` |
| Files, older versions, items and folders can be selected; the selection stays while searching and paging. | `internal/web/pages/files` `TestSelectionStays`; `test/browser` `TestSelectForRestore` |
| The address holds at most 100 entries; a folder or a run of months is one. | `internal/web/pages/files` `TestTooMany`, `TestPhotosOfMonths` |
| More than 40 single photos are one entry; beyond its room the page says so and restores nothing. | `internal/web/pages/files` `TestManyPicks`, `TestTooManyPicks`, `TestTooManyPhotos` |
| The API takes up to 10,000 entries. | `internal/collection/restoring` `TestRefused` (case "too many exceptions") |
| Below the selection: tapes in order with places or "in the drive", time and room; asked again only on change. | `internal/web/pages/files` `TestPlan`; `internal/collection/restoring` `TestReads` |
| A photo with a preview has its small picture. | `internal/web/pages/files` `TestPicturesOfHits` |
| "Search" is orange until "Restore · add to queue" is there, then grey; whoever may not restore keeps it orange. | `internal/web/pages/files` `TestSearchIsTheMainButtonUntilRestore` |
| A refusal stands next to what it concerns and keeps what was typed. | `internal/web/pages/files` `TestRefused`, `TestRefusedOnAnotherPage` |
| A path link selects a file or folder, also gone; absolute or below storage; newest version on tape; unknown paths are searched. | `internal/web/pages/files` `TestPathLink`; `internal/collection` `TestAtPath`; `test/browser` `TestRestoreByPath` |
| Of several collections with the path, the one whose tapes have it wins, then the current owner. | `internal/collection` `TestAtPath` |
| What overlaps is restored once; an older version is separate. | `internal/collection` `TestSelected` (cases "the same three times", "an old version is not in its folder") |
| A folder, item or collection brings back what is in it now and every gone path a tape has. | `internal/collection` `TestARenamedGameIsSelectedOnce`, `TestARenamedFolderCanBeSelected` |
| Moved before writing: only the new path; after: both; several times: the written one and the last. | `internal/catalog` `TestMovedBeforeATapeHadIt`; `test/e2e` `TestRenamedBeforeAndAfterItWasWritten` |
| A folder moved to another collection waits there, and its old path still brings it back. | `internal/collection` `TestAtPath` |
| A path with nothing written under it is in nothing restorable, but search and lists still show it and where the file is now. | `internal/catalog` `TestEntriesOfAPathThatWasLeftEarly`, `TestNothingOnATapeIsHidden`; `test/e2e` `TestRenamedBeforeAndAfterItWasWritten` |
| Two unmoved files with the same content are two files, and both come back. | `internal/catalog` `TestADuplicateIsOnTapeOnlyInItsCollection`; `internal/collection/restoring` `TestAsOfAContentThatTheFileNeverHadOnTape` |
| Only a version with every part on a counting tape can be selected, or on a damaged one after a question; otherwise the page says why. | `internal/collection` `TestSelected`; `internal/web/pages/files` `TestWhatCannotBeRestored` |
| A file that only a damaged tape has can be selected; the page says which tape it is, asks with what it means, and without that brings back only the rest. | `internal/web/pages/files` `TestPlanWithADamagedTape`, `TestRealCatalog`; `internal/web/pages/snapshots` `TestRestore` (golden `restore-damaged`); `test/browser` `TestRestoreFromADamagedTape` |
| In the API `allow_damaged_tapes` confirms it; without it, a restore of which only damaged tapes have something is refused and the answer names them. | `internal/collection/restoring` `TestDamagedTape`; `test/e2e` `TestRestoreFromATapeWithABadSpot` |
| A file that a counting tape has is read from the damaged one only if all others fail and the restore has the confirmation; otherwise the log says that the damaged tape may have it. | `internal/collection/restoring` `TestDamagedTape`, `TestGoodTapeFails` |
| The job goes on over what a damaged tape cannot give and lists it; if the newest version cannot be read there, the last older one on a counting tape comes back, but never for a chosen version or a date. | `internal/collection/restoring` `TestDamagedTape`, `TestOlderVersionInPlaceOfADamagedOne`, `TestPartsOnADamagedTape`; `test/e2e` `TestRestoreFromATapeWithABadSpot` |
| A damaged tape that cannot be opened is given up and the job ends; one that needs a repair is asked for once with its tab closed. | `internal/collection/restoring` `TestDamagedTapeCannotBeOpened`, `TestDamagedTapeThatNeedsARepair` |
| A tape without an end of data is read without LTFS; a file that its index does not have cannot be read from it, and the job goes on. | `internal/collection/restoring` `TestRestoreFromATapeWithoutAnEnd` |
| The tape stays damaged and nothing is written to it; what comes back counts only when it is on another tape, and no list or number of what is safe counts a damaged tape. | `internal/collection` `TestRest`; `internal/collection/restoring` `TestDamagedTape`; `test/e2e` `TestRestoreFromATapeWithABadSpot` |
| A lost, destroyed, replaced or retired tape is never read, with or without the confirmation. | `internal/collection` `TestRest`; `internal/collection/restoring` `TestOtherTapesStayOut` |
| A folder as it was on a date comes back from a damaged tape too, after the same question. | `internal/collection/restoring` `TestAsOfFromADamagedTape`; `test/e2e` `TestAFolderAsItWasFromADamagedTape` |
| Copy order: in the drive, at home, lowest number; a suspect tape only if nothing else has the file. | `internal/collection/restoring` `TestWhichCopy`; `internal/library` `TestWhichTapesAreAway` |
| A copy never read back is the last resort: the page does not offer it, the job uses it. | `internal/catalog` `TestWhatIsNotReadBackDoesNotCount`; `internal/collection/restoring` `TestUnverifiedCopy` |
| By default files go to `/storage/restore/<date>`; or back where they were; or another folder. | `internal/collection/restoring` `TestWhichCopy`, `TestConflicts` |
| Never overwritten: a file in the way makes `x.restored`, also if equal; the API can skip or overwrite. | `internal/collection/restoring` `TestConflicts` |
| In another folder, a new folder gets the owner and group of the one above, can be written by the group if that one can, never by others, and has setgid; one that exists stays as it is. | `internal/storage` `TestFoldersFollowTheOneAbove`, `TestAFolderThatExistsKeepsItsRights`, `TestRightsAsRoot` (as root); `internal/collection/restoring` `TestRightsInAnotherFolder` |
| A file that gets its owner back has its old permissions, also if these close it to who restores it. | `internal/filemeta` `TestFollowAnotherGroup`; `internal/storage` `TestRightsAsRoot` (as root) |
| A file without its owner gets the group of its folder, which may do what its owner could, never more than the folder lets it. | `internal/filemeta` `TestFollow`, `TestFollowAnotherGroup`; `internal/storage` `TestRightsWithoutPower` (as root) |
| Nothing that is restored is made writable for everybody to let somebody in. | `internal/filemeta` `TestFollow` (case "nobody else ever writes"); `internal/storage` `TestFoldersFollowTheOneAbove` |
| If the system refuses an owner, a group or permissions, the restore succeeds and its log counts the files and folders; the number for unknown users is never set. | `internal/collection/restoring` `TestRightsThatTheSystemRefuses`; `internal/filemeta` `TestStranger`; `internal/storage` `TestRightsWithoutPower` (as root) |
| Where the files were, a missing folder has the usual permissions, and a file its old ones. | `internal/storage` `TestFoldersAtTheOriginalPlace`; `internal/collection/restoring` `TestRightsThatTheSystemRefuses` |
| Folders have the time of the restore, because nothing knows their old one. | Not testable here: neither the catalog nor a tape has a field for it |
| Never into or around a collection folder, outside storage, through a link, or to an unmounted or read-only share. | `internal/collection/restoring` `TestRefused`, `TestShareIsGone`, `TestLinkOnTheWay` |
| Never into the folder of the catalog backups. | `internal/collection/restoring` `TestRefused` (cases "the folder of the backups", "in the folder of backups") |
| A file gets its name only when complete; temporary names are invisible to scans; a cancel deletes partial files. | `internal/collection/restoring` `TestInterrupted`, `TestAnotherFileAfterAnInterruption`, `TestCancelAndPause`, `TestCancelAfterACrash`; `internal/storage` `TestTemporaryFilesAreNotListed`; `test/e2e` `TestRestoreFromTwoTapes` (a power cut, after which each file comes once) |
| What one tape cannot give comes from another; the rest comes back; the job fails only if nothing came back. | `internal/collection/restoring` `TestUnreadable`, `TestUnreadablePart`, `TestNothingIsReadable` |
| The log names at most the first 100 unreadable files. | `internal/collection/restoring` `TestManyUnreadable` |
| Tapes are only read: a tape that needs a repair is ejected and asked for with its tab closed. | `internal/collection/restoring` `TestTapeThatNeedsARepair` |
| Nobody has to close the tab of a tape without an end of data for a restore. | `internal/collection/restoring` `TestRestoreFromATapeWithoutAnEnd` |
| A restore that certainly does not fit is refused; a full disk stops the job, which resumes later. | `internal/collection/restoring` `TestRefused`, `TestNoRoom` |
| Several versions come back side by side as `x.version-2`. | `internal/collection/restoring` `TestVersions` |
| A folder size with deleted files or old versions is an estimate, and says "about". | `internal/collection` `TestSelected` (case "a folder with an old version") |
| Bad UTF-8 and direction marks show as `�`, a line break as `␊`; the file comes back with its real name. | `internal/web/format` `TestPath`; `test/browser` `TestRestoreByPath`; `internal/catalog` `TestNamesAreKeptExactly` |
| A file that a pattern matches now comes back like any other that a tape has. | `test/e2e` `TestPatternsChangeNothingOnTheNASOrOnATape` |

### Looking at the past

| Decision | Proved by |
| --- | --- |
| Find and restore shows a Snapshot collection as it was, with the same search, folders, selection and restore. | `internal/web/pages/files` `TestPastLists`; `internal/catalog` `TestPastSnapshots` |
| "As of" and "Show" choose the time and the part, each with its count; numbers on Snapshots lead here. | `internal/web/pages/snapshots` `TestNumbers`; `internal/web/pages/files` `TestLinkToTheSnapshots` |
| What was deleted is shown as of the snapshot before. | `internal/web/pages/files` `TestWhatWasDeleted`; `internal/web/pages/snapshots` `TestNumbers` |
| The same number everywhere; a move is deleted and new; left out is neither; a folder that leaves is deleted next time. | `internal/catalog` `TestPastSnapshots`, `TestPastOfAFolderThatHasLeft` |
| Up to 200 files of a part in one list; more gives folders with counts; select-all takes only the part shown. | `internal/web/pages/files` `TestPastLists` (cases "changed", "a folder of it"), `TestPartsOfOneFolder` |
| The past is marked above the list, in "As of", above the selection and on the button. | `internal/web/pages/files` `TestPastLists` (case "only a folder") |
| A selection belongs to one time; changing time or collection clears it and says so. | `internal/web/pages/files` `TestAnotherTime`, `TestAnyTime` |
| A line says what differs now; nothing is said for a file as expected. | `internal/web/pages/files` `TestOddPast` |
| A snapshot still being written is not there. | `internal/catalog` `TestPastOfAnUnfinishedSnapshot`, `TestSnapshotCountsWhenItIsDone` |
| The search looks only at files of the snapshot or of the part shown. | `internal/web/pages/files` `TestPastLists` (case "a search") |

### Restoring a snapshot

| Decision | Proved by |
| --- | --- |
| `as_of` restores a Snapshot collection as it was; without it, the last versions. | `internal/collection/restoring` `TestAsOf` |
| The last whole snapshot at or before the time counts; a future time means the newest. | `internal/collection/restoring` `TestAsOf`, `TestAsOfStaysWithItsSnapshot`, `TestAsOfRefused` |
| The plan and the log say when the snapshot was taken. | `internal/collection/restoring` `TestAsOf` |
| Before the first snapshot, no snapshot, another kind, or two collections: refused. | `internal/collection/restoring` `TestAsOfRefused`, `TestRefused` (case "a time") |
| With a wrong clock, the exact time of a snapshot gets that snapshot. | `internal/collection/restoring` `TestAsOfWithAWrongClock` |
| The job fixes its snapshot when it begins; a later snapshot changes nothing. | `internal/collection/restoring` `TestAsOfStaysWithItsSnapshot` |
| The Snapshots page has no time field; same-day snapshots show times, the doubled autumn hour shows zones. | `internal/web/pages/snapshots` `TestLabels` |
| The plan is shown before the button, which names the tape and restores exactly what is shown. | `internal/web/pages/snapshots` `TestRestore`; `test/browser` `TestSnapshots` |
| The page always restores into its own folder, and leads to Find and restore for anything else. | `internal/web/pages/snapshots` `TestRestore` (golden `test/golden/pages/snapshots/restore.html`) |
| Restoring brings what was there then; deleted is absent, moved is at the old path, a duplicate comes twice. | `internal/collection/restoring` `TestAsOf`, `TestAsOfHasADuplicateThatWasMoved` |
| A folder that has left the collection comes back; the storage folder means everything. | `internal/collection/restoring` `TestAsOf`; `internal/catalog` `TestPastOfAFolderThatHasLeft` |
| One part of a folder can be chosen; two parts give each file once, and the plan says "about". | `internal/collection/restoring` `TestAPartOfASnapshot` |
| What the snapshot left out does not come back, and no other version replaces it; plan and log name it. | `internal/collection/restoring` `TestAsOfNamesWhatIsLeftOut`; `internal/web/pages/files` `TestPlanAsOf` |
| Plan and log name at most 100 left-out files. | `internal/collection/restoring` `TestAsOfNamesAtMost100LeftOut` |
| No empty folders or links; a touched file gets the time of its content; owner and mode are the last with that content. | `internal/collection/restoring` `TestAsOfWhatDoesNotComeBack` |
| The tape with most of the selection is read, then the one with most of the rest; ties use the usual order; suspect last; no tape is asked for whose files the others have. | `internal/collection` `TestFewestTapes`; `internal/collection/restoring` `TestAsOfWithTwoChains`, `TestAsOfWithAsFewTapesAsPossible` |
| The plan names every tape before anything begins, and counts again which ones are needed. | `internal/collection/restoring` `TestAsOfOnThreeTapes`; `internal/api` `TestSnapshotsOnSeveralTapesInJSON` (`needs`) |
| If a tape is lost while the job waits, its files come from tapes that it needs anyway, then from as few others as possible. | `internal/collection/restoring` `TestAsOfTakesTheTapesThatItNeedsAnyway`, `TestAsOfOnThreeTapes` |
| With a chain tape lost, the rest still comes back, the plan counts what no tape has, and the log names it with the reason. | `internal/collection/restoring` `TestAsOfWithLostTapes`, `TestAsOfOnThreeTapes` |
| By default into `/storage/restore/<collection>-<date>-<time>`. | `internal/collection/restoring` `TestAsOf` |
| `/staging` is not used for a restore. | `test/e2e` `TestSnapshotsOfAFolder` (the staging folder is gone while it restores) |
| Back where files were, existing files stay and the restored one is `x.restored`; even with overwrite, newer files stay. | `internal/collection/restoring` `TestAsOfToWhereTheFilesWere` |

### Backups of the catalog

| Decision | Proved by |
| --- | --- |
| A backup every day at 04:00 local time, also when nothing changed, and with "Back up now". | `internal/catalog/backup` `TestEveryNight`, `TestAsking` |
| A backup after every finished tape. | `test/e2e` `TestABackupAfterEveryTape` (a write job, and a rebuild, which ends its tape in `internal/collection/relay` as a copy and a move do), `TestFirstWriteToABlankTape` |
| Off at 04:00: one backup soon after the start; after a failure, a retry every hour. | `internal/catalog/backup` `TestMissedNights`, `TestTriesAgain` |
| One consistent file with the instance id and UTC time in its name, which `zstd -d` unpacks to SQLite. | `internal/catalog/backup` `TestConsistentDuringWrites`, `TestExportAndUnpack`, `TestTwoInstancesShareTheFolder`; `test/e2e` `TestPowerCutDuringACatalogBackup` (unpack into a fresh data folder, start and read the restored catalog through the API) |
| Tokens and kept idempotency answers are not in a backup; addresses and snapshot commands are. | `internal/store` `TestCopyForTape`, `TestCopyDecidesAboutEveryTable` |
| A backup is readable only by its owner. | `internal/catalog/backup` `TestEveryNight` (file mode) |
| Secrets from `*_FILE` are never stored. | `internal/settings` `TestSecretsCannotBeStoredOrReturned` |
| A new backup is read back before counting; then the oldest beyond the keep count are deleted; a failure deletes nothing. | `internal/catalog/backup` `TestReadsBack`, `TestFailures`; `test/e2e` `TestPowerCutDuringACatalogBackup` (power cut during writing and before rename on the NAS; the earlier backup stays, the next backup removes the unfinished file and rotates) |
| Only files with its own names and instance number are deleted; a renamed backup stays. | `internal/catalog/backup` `TestDeletesOnlyItsOwn`, `TestTwoInstancesShareTheFolder` |
| The default keep count is 30. | `internal/config` `TestPrecedenceOfEverySetting` (case "catalog.backup_keep") |
| Settings lists backups with "Download", only for `admin`. | `internal/web/pages/settings` `TestDownload`, `TestCatalogPageForReaders` |
| A download can resume, still arrives if deleted meanwhile, and fails visibly if the folder fails. | `internal/api` `TestCatalogBackup`; `internal/catalog/backup` `TestDownloadOfADeletedBackup`, `TestDownloadFromAFolderThatFails` |
| The folder must exist and be writable; one that suddenly lost all backups is not used, except by "Back up now". | `internal/catalog/backup` `TestFoldersThatCannotBeUsed`, `TestShareNotMounted` |
| Settings shows the last backup and why the last try failed. | `internal/web/pages/settings` `TestBackupStates` |
| Settings warns when the folder is on the disk of the catalog. | `internal/catalog/backup` `TestFolderOnTheDiskOfTheCatalog` (another device is `/dev`, so a second disk or subvolume is not tried); `internal/web/pages/settings` `TestBackupStates` |
| `/data` needs the catalog's size plus 200 MB free while a backup is made. | `internal/catalog/backup` `TestFoldersThatCannotBeUsed` (case "without room in the data directory") |
| A backup of 300,000 files takes 43 MB, five million about 720 MB. | Not testable here: measured and estimated sizes, see `docs/performance.md` |

### Recovering the catalog

| Decision | Proved by |
| --- | --- |
| Recovery is offered with an empty `/data`, no setup begun, and a tape that looks like tapeshelf's. | `internal/recovery` `TestPossible`, `TestNotInTheMiddleOfTheSetup`, `TestTapesOfNoUse` |
| Other pages lead to Recovery; an open setup step says so with a link. | `test/browser` `TestTheWholeRecovery`; `internal/web/pages/setup` `TestTheSetupLeadsToTheRecovery` |
| FRESH or ejecting the tape gives the normal setup back. | `internal/recovery` `TestStartFresh`; `test/e2e` `TestStartFreshWithAUsedTape` |
| Tapes are only read; a tape that needs a repair is ejected and asked for write-protected. | `internal/recovery` `TestNeedsRepair`, `TestRecoverInAnyOrder` |
| A tape without an end of data is read as it is and comes into the catalog as damaged and without an end of data. | `internal/recovery` `TestRecoverFromATapeWithoutAnEnd`, `TestReadATapeWithoutAnEnd`; `internal/library` `TestTheOrderOfRecoveredTapes` |
| Any order: the newest copy counts by the times on the tapes. | `internal/recovery` `TestRecoverInAnyOrder`, `TestAddsTheOldestFirst`; `internal/library` `TestTheOrderOfRecoveredTapes` |
| A chain on several tapes comes back as one in every order, with its snapshots, and the next snapshot goes on on its last tape. | `internal/recovery` `TestRecoverAChain`, `TestRecoverTheBeginningOfAChain`; `test/e2e` `TestAYear` |
| What the tapes are after a recovery depends only on which ones were read; every file on them counts, and no replaced tape has the only copy of one. | `internal/library` `TestTheOrderOfRecoveredTapes` (copies of several volumes, second moves, tapes that are missing, damaged lists), `TestRecoveredBesideWhatTheCatalogKnows`; `internal/recovery` `TestRecoverAfterAMove` (also after the setup) |
| An old first copy that goes on counting beside the new tape says why on the page Tapes, and when somebody wants to copy or rebuild it. | `internal/web/pages/tapes` `TestAnOlderCopy`; `internal/web/pages/tapecopy` `TestAnOlderCopy`; `internal/collection/copying` `TestRefusesAnOlderCopy`; `internal/collection/rebuilding` `TestRefusesAnOlderCopy` |
| Every unread tape of an open volume is asked for; the page says to read tapes not in the list. | `internal/recovery` `TestAsksForNewerTapes`; `internal/web/pages/recovery` `TestSteps` (golden `tapes-another-tape.html`) |
| Skip, or an unreadable tape: the catalog says files may be missing, and nothing more is written to it. | `internal/recovery` `TestSkip`, `TestDamagedTape`; `test/e2e` `TestRecoverWithoutATape` |
| Without a usable copy, a tape adds files from its list; a damaged list gives what it can, with a warning. | `internal/recovery` `TestRecoverWithoutCopies`, `TestDamagedList` |
| A tape of a chain that is known only from its list joins the chain, and the lines about earlier tapes add no files to it. | `internal/recovery` `TestRecoverATapeOfAChainFromItsList` |
| A list that is older than the last files of its tape is noticed: the job warns, the catalog says that it may lack files, and a tape that was written later brings them. | `internal/recovery` `TestAListFromBeforeTheTapeWasFull`, `TestAnOldListAfterTheSetup`, `TestAnOldListOfATapeThatIsAskedFor`; `internal/web/pages/recovery` `TestSteps` (case "old list") |
| Older versions of a file keep their numbers when only lists say them, in every order of reading; between two catalogs the time of the change decides, and one tape keeps its order. | `internal/catalog` `TestVersionsFromLists`, `TestTheSameAgainFromLists`, `TestTheOrderOnATapeIsKept`, `TestVersionsBesideWhatIsKnown`; `internal/ontape` `TestDescribedVersions`; `internal/library/checking` `TestACheckLearnsTheOrderOfVersions`; `test/e2e` `TestVersionsAfterARecoveryFromLists` |
| A tape from a newer tapeshelf asks for an update. | `internal/recovery` `TestTapesOfNoUse` (case "of a newer version") |
| Tapes of other programs, other libraries or blank ones change nothing, and the page says what they are. | `internal/recovery` `TestTapesOfNoUse`, `TestAnotherLibrary` |
| A tape without a copy counts as this library unless its number or volume belongs to another tape. | `internal/recovery` `TestAnotherLibrary` |
| Two tapes are of the same library if their copies share a name or one knows the other tape; after the setup, nothing else is accepted, and a tape without evidence is told which one to read first. | `internal/recovery` `TestWhetherTwoTapesBelongTogether`, `TestALibraryWithTwoNames`; `test/e2e` `TestTheCopiesCanBeReadLater` |
| The recovered catalog is put in place in one step, survives a power cut anywhere, and a newer tape can repeat it. | `internal/recovery` `TestSettleAgain`, `TestGoesOnAfterAPowerCut`; `test/e2e` `TestRecoverTheCatalog` |
| If it cannot be put in place, the page says to make room only if there is none, and otherwise to read a tape again, which then helps without a restart. | `internal/recovery` `TestSettleFails`, `TestAfterSettleHasFailed`; `internal/web/pages/recovery` `TestSteps` |
| FRESH works after such a failure. | `internal/recovery` `TestStartFreshAfterSettleHasFailed` |
| Jobs unfinished at the copy are cancelled, and their files wait again. | `internal/recovery` `TestUnfinishedJobsEnd`, `TestTheCopyOfAJobWithTwoTapes` (case "another job") |
| The job that made the copy counts as done and verified, at the time of the copy, if nothing was left to write: a write job, a snapshot, a copy or a rebuild. | `internal/recovery` `TestUnfinishedJobsEnd`, `TestTheCopyOfAJobWithTwoTapes` (case "the second"), `TestTheCopyOfOtherJobs`; `test/e2e` `TestRecoverTheCatalog` |
| Its log says that nobody knows whether the description was read back or what came after, and names the check; the tape does not count as checked as a whole. | `internal/recovery` `TestUnfinishedJobsEnd`, `TestTheCopyOfOtherJobs` |
| It is cancelled if another tape was to come, the tape had ended early or was suspect, somebody had cancelled it, or something on the tape was not read back. | `internal/recovery` `TestTheCopyOfAJobWithTwoTapes`, `TestTheCopyOnATapeThatEndedEarly`, `TestTheCopyWithSomethingThatWasNotReadBack`; `internal/collection/archiving` `TestFinishedWhenItMadeTheCopy`; `internal/job` `TestEndAllAsksWhatWasFinished` |
| A move is always cancelled then, and the recovery replaces the old tapes by itself if the new one has everything. | `internal/recovery` `TestRecoverAfterAMove` |
| A scan compares the NAS by itself; known files are not opened; what is on tape is never queued again. | `internal/recovery` `TestComparesWithTheNAS`, `TestRecoverAMillionFiles` (make test-scale); `internal/scan` `TestTheNASIsThereAfterARecovery` |
| A folder counts as not seen until a scan finds at least half its files with the same names and sizes; those in a part that could not be read are not found. | `internal/scan` `TestTheNASIsNotThereAfterARecovery`, `TestTheNASIsThereAfterARecovery`, `TestAFolderThatIsPartlyReadAfterARecovery` |
| Meanwhile nothing counts as deleted without "I deleted them". | `internal/scan` `TestTheNASIsNotThereAfterARecovery`; `internal/web/pages/jobs` `TestIDeletedThem` |
| Meanwhile nothing goes on tape by itself; Jobs says "waits for the NAS"; by hand it goes. | `internal/collection/archiving` `TestSnapshotAfterARecovery`; `internal/web/pages/jobs` `TestNewNotQueued`; `test/e2e` `TestRecoverTheCatalog` |
| Another share or NAS at the same place is accepted per folder, and restores go there. | `internal/scan` `TestAnotherNASAfterARecovery`, `TestSomeFoldersAreNotThereAfterARecovery`; `internal/collection/restoring` `TestToAnotherNASAfterARecovery` |
| A folder now at another path is recognised as moved once that path is added. | `internal/scan` `TestAnotherPathAfterARecovery` |
| The page lists what to set again, also a missing sign-in; addresses, the sign-in, tokens and drive roles set meanwhile stay. | `internal/recovery` `TestNotificationsStay`, `TestTheSignInStays`, `TestTokensAndDrives`; `internal/web/pages/recovery` `TestSteps` (case "not there") |
| "Finish" works once the catalog is in place, also during the comparison; nothing starts by itself before. | `test/browser` `TestTheWholeRecovery`; `internal/collection` `TestNothingIsDueDuringTheSetup` |
| After a restart the page is at the same step, and an interrupted comparison begins again. | `internal/recovery` `TestComparesAfterARestart`, `TestGoesOnAfterAPowerCut` |
| Tokens, addresses and snapshot commands do not come back. | `internal/store` `TestCopyForTape`; `internal/recovery` `TestTokensAndDrives` |
| None of them is taken from a tape that has them all the same; a backup keeps addresses and commands. | `internal/store` `TestOpenCopy`, `TestCopyForTape` |
| After a recovery or FRESH, the sign-in is as this instance had it, also if it had none, whatever the tape says. | `internal/recovery` `TestTheSignInStays` |
| Previews are made again from the NAS or loaded from a tape. | `test/e2e` `TestPreviewsAfterARecovery` |
| From a list alone come files, tapes and the collection with its kind, nothing more; the page names collections without folders. | `internal/recovery` `TestRecoverWithoutCopies`, `TestRecoverPartsAndVersions`; `internal/web/pages/recovery` `TestSteps` (case "lists") |
| After the setup there is no FRESH; a left-out or unknown tape still adds its own files. | `internal/recovery` `TestStartFresh`, `TestUnknownTapesAfterTheSetup` |
| FRESH gives an empty catalog also after tapes were read, and changes no tape. | `internal/recovery` `TestStartFresh` |
| A recovery without room in `/data` stops and goes on later. | `internal/recovery` `TestNoRoom` |
| Room needed is about three times the catalog; measured 830 MB for a million files in half a minute. | Not testable here: measured, logged but not asserted by `internal/recovery` `TestRecoverAMillionFiles` (make test-scale) |

## Photos and previews

| Decision | Proved by |
| --- | --- |
| Preview size per collection is 96, 160, 256 or 400 px; other sizes are refused. | `internal/collection` `TestSettingsAreChecked` (case "photos.preview_px") |
| How long previews stay is all, last 10, 5 or 1 years, or none; other values are refused. | `internal/collection` `TestSettingsAreChecked` (case "photos.keep_local"); `internal/preview` `TestWhatStays` |
| Previews live in their own `previews.db` and on tapes; deleting them in tapeshelf never changes a tape or the catalog. | `internal/preview/loading` `TestLoadBack`; `test/e2e` `TestPruneAndLoadPreviews` |
| RAW files give their embedded JPEG, and a video gives one frame that is not black. | `internal/preview` `TestMake` |
| Saving GPS positions is off by default. | `internal/api` `TestKindsInJSON` (`"save_gps":false`) |
| Switching GPS off deletes stored positions at once, also for a photo being read at that moment. | `internal/preview` `TestSettingsChange`; `internal/preview` `TestGPSIsSwitchedOffMeanwhile` |
| Previews are made after each scan, only for photos and videos of Photos collections, never for other kinds. | `internal/preview` `TestOnlyPhotosGetPreviews` |
| A collection that becomes another kind loses its previews and details. | `internal/preview` `TestSettingsChange` (part "an archive") |
| A job that uses NAS files, and the scanner, come first: previews stop at once, also mid-file, and resume afterwards. | `internal/preview` `TestAJobComesFirst` |
| After a restart, making previews goes on where it stopped. | `internal/preview` `TestARestart` |
| Without `TAPESHELF_PREVIEW_WORKERS` two previews are made at once; the variable sets the shared limit with summary pictures. | `internal/preview` `TestWorkers`; `internal/preview` `TestAtOnce`; `internal/preview` `TestSlots` |
| The programs that make previews run with the lowest priority. | `internal/preview` `TestProgramsRunAtLowestPriority` (Linux: nice 19 and idle I/O class, through the shared program launcher) |
| The type of a file comes from its name; files beginning with `._` are none. | `internal/preview` `TestKindOf` |
| The newest photos of a collection get their previews first, by the date of the page Photos, which is the time of the file until the preview is made; the work goes on in that order after a restart. | `internal/preview` `TestTheOrderOfThePreviews`, `TestTheOrderWithRealDates` |
| Files on a cloud mount get no previews. | `internal/preview` `TestTroubleThatPasses` (file `4.jpg` on the cloud place) |
| Previews leave the size of the catalog plus 2 GB free on its disk; the page Photos says when they wait for that, and the work goes on when there is room. | `internal/preview` `TestTheDiskOfTheCatalogStaysFree`; `internal/web/pages/photos` `TestProgress` |
| A file that cannot be read costs only its own preview; the reason is noted and it is retried only after a change of content, size or version. | `internal/preview` `TestAFailureIsNotedOnce`; `internal/preview` `TestAnotherVersion`; `internal/preview` `TestBrokenFiles` |
| A file whose program crashed, was killed or was too slow has three tries, one after each scan, before that is noted. | `internal/preview` `TestAProgramThatIsKilled`, `TestProgramsThatMisbehave`, `TestExifToolThatMisbehaves` |
| A share that does not answer is not the file's fault; the next scan tries again. | `internal/preview` `TestTroubleThatPasses` |
| The same photo twice is read once, and another Photos collection with the same size gets a copy. | `internal/preview` `TestNothingIsMadeTwice` |
| Another size remakes kept previews, the old stays until the new is there, and photos gone from the NAS or only on tape keep their size. | `internal/preview` `TestSettingsChange`; `internal/preview` `TestAFailureIsNotedOnce` ("A picture from before is better than none"); `internal/preview` `TestAnotherSizeAfterSomeAreGone` |
| Deleting `previews.db` while stopped makes everything again from the NAS. | `internal/preview` `TestThePreviewsAreDeleted` |
| After `previews.db` is lost, previews of gone photos load from tapes, and the page offers every volume that may have them. | `internal/preview/loading` `TestTheDatabaseIsLost`; `internal/api` `TestWhereToLoadPreviewsFrom` (case "nobody knows what the tapes have") |
| After `previews.db` is lost, summary pictures come with the next answer of the exporter. | `internal/collection/describing` `TestPicturesAfterAPowerCut` |
| A damaged `previews.db` is replaced by itself. | `internal/store` `TestPreviewsThatAreDamagedAreReplaced` |
| `previews.db` is in no backup of the catalog. | `internal/catalog/backup` `TestCatalogCopiesContainNoPreviews` (backup and tape export: no preview bytes or tables) |
| A tape with photos gets `previews.zip` by hash and an `index.html` that shows them by month without tapeshelf or internet. | `internal/ontape` `TestPhotos`; `internal/web/pages/phototape` `TestThePageNeedsNothingElse`; `test/browser` `TestThePageOnATapeWithPhotos` |
| Before writing, a job waits for previews that can still come, says how many, and they are made before other collections. | `internal/collection/archiving` `TestWaitingForPreviews`; `internal/preview` `TestAJobWaitsForPreviews` |
| While a job waits, the photos of its volume come first, those that it writes and those that the tape has, then the rest of the collection; each volume has its own turn, and the usual order comes back afterwards. | `internal/preview` `TestTheVolumeOfAJobComesFirst`, `TestTheOrderAfterAJobWasCancelled`; `internal/collection/archiving` `TestThePhotosOfAVolume` |
| The wait is one hour at most, and none when nothing can be made (programs missing). | `internal/collection/archiving` `TestWaitingForPreviews` (case "they take for ever"); `internal/preview` `TestAJobWaitsForPreviews` ("The programs are gone") |
| While the drive writes, no previews are made. | `internal/preview` `TestAJobWaitsForPreviews` ("makers run while the job writes") |
| A missing preview never stops a job; the log counts them and the next job adds what exists by then. | `internal/collection/archiving` `TestWaitingForPreviews`; `internal/collection/archiving` `TestNoWaitingForPreviews`; `internal/ontape` `TestPhotosThatComeLater` |
| On a tape fuller than planned, the newest photos get previews first and the others are marked as missing for lack of room. | `internal/ontape` `TestNoRoomForPreviews` |
| A preview on a tape is never written again, also after tapeshelf deleted its own copy. | `internal/ontape` `TestPhotosThatComeLater` |
| After writing, the job records which previews it read back, so they may be pruned. | `test/e2e` `TestPruneAndLoadPreviews` |
| Preview files on a tape hold no position; the catalog copy has positions only if the collection keeps them. | `internal/ontape` `TestPhotos`; `internal/ontape` `TestManifestWithAndWithoutDetails`; `test/e2e` `TestPreviewsOnTheTape` |
| "Kept here" goes by the photo's date in whole calendar years of the NAS clock. | `internal/preview` `TestWhatStays`; `internal/preview` `TestAYearEnds` |
| A photo without a known date keeps its preview unless the setting is "none". | `internal/preview` `TestWhatStaysWithoutADate` (all retention settings) |
| A preview goes only if read back from a tape that is not lost, damaged, destroyed, replaced or suspect. | `internal/preview` `TestTheOnlyPreviewStays` |
| A check reads the previews too; those in a damaged file are not safe any more and stay or are made again. | `test/e2e` `TestPruneAndLoadPreviews` (part "A check finds"); `internal/preview/loading` `TestDamaged` |
| Pruning runs after scans and setting changes, never while a job needs the disk, and the file shrinks. | `internal/preview` `TestNothingGoesDuringAJob`; `internal/preview` `TestDeleteGivesRoomBack`; `internal/store` `TestPreviewsGiveRoomBack` |
| A preview that only a tape has is not made again, and no job waits for it. | `internal/preview` `TestWhatStays` ("what is gone is not missing") |
| Keeping more again brings nothing back by itself; the page offers loading from the copy a restore would take. | `internal/preview` `TestWhatStays` ("nothing comes back by itself"); `internal/api` `TestWhereToLoadPreviewsFrom` |
| "Load from T003" reads only what is missing, in tape order, never writes, and resumes after any interruption. | `internal/preview/loading` `TestLoadBack`; `internal/preview/loading` `TestInterrupted`; `internal/preview/loading` `TestTheRightTape` |
| A damaged file in a load costs only the previews in it. | `internal/preview/loading` `TestDamaged` |
| Loading leaves 1 GB free in the data folder and stops with a message otherwise. | `internal/preview/loading` `TestNoRoom` |
| Loaded previews stay for at least 30 days whatever the setting. | `internal/preview` `TestLoadedPreviewsStay`; `internal/preview/loading` `TestLoadBack` |
| "Delete these previews" removes all safe ones, also loaded ones, says first how many go and stay, and is refused during a load. | `internal/api` `TestLoadAndDeletePreviews`; `internal/preview` `TestLoadedPreviewsStay`; `test/browser` `TestManyPhotos` (part "delete the previews"); `internal/web/demo` `TestOneDialogDeletesPreviews` |
| If the last tape with a preview is lost, it is made again if the photo is on the NAS, and returns when the tape is found. | `internal/preview` `TestTheTapeIsLostLater` |
| A suspect tape still counts as having its previews, but nothing is deleted because of it. | `internal/preview` `TestTheTapeIsLostLater` ("the tape is only suspect"); `internal/preview` `TestTheOnlyPreviewStays` |
| The date of a photo or video comes from the listed tags in order, then the file time. | `internal/preview` `TestWhenAPhotoWasTaken` |
| The date is wall-clock time where it was taken, with the zone kept, not converted. | `internal/preview` `TestWhenAPhotoWasTaken` (cases "with its zone", "a phone") |
| Only UTC times and file times are converted to the container's zone. | `internal/preview` `TestWhenAPhotoWasTaken` (cases "a video in UTC", "nothing"); `internal/preview` `TestMake` |
| Impossible dates are ignored: zeros, nonexistent days, over a day ahead, before 1826, and unset-clock starts. | `internal/preview` `TestWhenAPhotoWasTaken` (zeros, no such day, future, before 1826, 1904, 1970, 1980, 2000; valid dates at the 1826 boundary and one second after the 1980 clock start) |
| A date taken from the file time is marked as such. | `internal/preview` `TestWhenAPhotoWasTaken` (suffix "file") |
| Photos collections keep the camera and video length; positions are not even read unless allowed. | `internal/preview` `TestCamera`; `internal/preview` `TestMake`; `internal/preview` `TestPosition` |
| Each photo on the NAS appears once, current version, with the first copy that counts, or the next if lost. | `internal/catalog` `TestWhichPhotosAreShown` (cases "on two tapes", "on two tapes, and the first is lost") |
| The same photo at two paths appears twice. | `internal/catalog` `TestWhichPhotosAreShown` (case "the same photo at two paths") |
| A gone photo stays while a tape has it, leaves when a NAS file has its content, and only the newest of equal gone files shows. | `internal/catalog` `TestWhichPhotosAreShown` (cases "two paths, and one is gone", "both are gone", "its folder was taken out") |
| A gone photo whose tape has only an earlier version shows that version. | `internal/catalog` `TestWhichPhotosAreShown` (case "gone, and a tape has only the old version") |
| An unread photo sits in its file-time month without preview and moves when its date is known. | `internal/catalog` `TestWhichPhotosAreShown` (case "nobody has read it"); `test/browser` `TestPhotoGridChanges` |
| Other files such as `.xmp` are neither shown nor counted. | `internal/catalog` `TestWhichPhotosAreShown` (case "what is no photo") |
| Counts follow by themselves; the grid waits for a quiet second and keeps what is looked at or selected. | `internal/web/pages/photos` `TestFragments`; `test/browser` `TestPhotoGridChanges`; `test/browser` `TestPhotos` |
| While previews are missing, the page says how many are made or what they wait for, for all Photos collections. | `internal/web/pages/photos` `TestProgress` |
| A month without previews, or with shown photos that have none, says "previews still to come" while its collection gets more; the page fills from the top. | `internal/app/fixture` `TestPreviewsWhileTheyAreMade`; `internal/web/pages/photos` `TestPreviewsToCome`; `test/browser` `TestPreviewsStillToCome` |
| The API has the same list of photos by month. | `internal/api` `TestPhotos`; `internal/web/pages/photos` `TestJSON` |
| Click or Space selects one photo; "Select all" a month; "Select whole" a year or everything shown. | `test/browser` `TestPhotos`; `test/browser` `TestManyPhotos` (part "select and restore") |
| A selected month is a range, not a list, so 50,000 photos cost nothing; only photos on a tape count. | `internal/collection` `TestSelectedPhotos`; `internal/web/pages/files` `TestPhotosOfMonths`; `test/browser` `TestPhotosFilter` |
| With a filter text, "Select all" takes only what was found. | `test/browser` `TestWholeMonthsChange` |
| The selection stays in the tab across months, tapes, Find and restore and reload, with count, size and tapes. | `test/browser` `TestManyPhotos`; `internal/web/pages/files` `TestPhotosOfMonths` |
| If a tape is lost meanwhile, its selected months go to the copy. | `test/browser` `TestWholeMonthsChange`; `internal/collection` `TestSelectedPhotosOnACopy` |

## Summaries

| Decision | Proved by |
| --- | --- |
| Only Archive and Photos collections can have an exporter; a Snapshot cannot. | `internal/api` `TestExporterSettings` (case "docs"); `internal/web/pages/summaries` `TestPage` (golden `test/golden/pages/summaries/snapshot.html`) |
| tapeshelf itself knows nothing about films or games. | Not testable here: a statement of intent |
| A write job asks first, in a step before the plan, once however many tapes it writes. | `test/e2e` `TestAJobAsksTheExporterFirst`; `test/e2e` `TestTheSummariesOfTwoTapes` (asked once) |
| "Update now" on the Summary page and in settings asks too. | `internal/collection/describing` `TestUpdate`; `internal/web/pages/collections` `TestTestAndUpdate` |
| Nothing is asked at night or after a scan. | `test/e2e` `TestScansAndANightDoNotAskExporters` |
| A write never depends on an exporter: silence, nonsense or a break end the step with a warning and the last good summary. | `internal/collection/describing` `TestNothingIsLostWhenAnExporterFails`; `test/e2e` `TestAnExporterNeverStopsAWrite` |
| The time limit covers the whole answer, so a trickling exporter is stopped too. | `internal/collection/describing` `TestNothingIsLostWhenAnExporterFails` (case "a byte each minute") |
| The drive stays with the job while the exporter is asked. | `test/e2e` `TestTheSummaryStepKeepsTheDrive` |
| An exporter changed in settings while asked counts as no answer. | `internal/collection/describing` `TestTheSettingsChange`; `internal/collection/describing` `TestTheSettingsChangeInTheLastMoment` |
| A job that starts during "Update now" waits for that answer and does not ask again; a second update is refused. | `internal/collection/describing` `TestUpdate` |
| "Update now" is refused while a job asks. | `internal/collection/describing` `TestUpdateIsRefusedWhileAWriteAsks` |
| Cancel, pause or server stop end the question at once; a resumed job asks again if it had no answer. | `internal/collection/describing` `TestAJobIsCancelled`; `internal/collection/describing` `TestTheServerStops`; `test/e2e` `TestAJobStopsAsking` |
| The last good summary stays until a new one is complete, also across a power cut; nobody sees half of one. | `internal/collection/describing` `TestAfterACrash`; `internal/catalog` `TestAnInterruptedSummary`; `internal/catalog` `TestSummaryState` |
| Entries go into the catalog; pictures and the exporter page go into the data directory. | `internal/collection/describing` `TestAnExporterIsAsked` |
| An entry matches a path byte for byte; another Unicode form counts only if exactly one path has it. | `internal/catalog` `TestSummaryEntriesFindTheirPaths` |
| Entries for unknown paths, and items without an entry, are counted and not kept. | `test/e2e` `TestAJobAsksTheExporterFirst` (`WithoutPath`, `ItemsWithout`); `internal/collection/describing` `TestItemsWithoutAnEntry` |
| An entry whose files are only on tape stays when the exporter drops it; for files on the NAS the exporter decides. | `internal/catalog` `TestASummaryIsReplaced`; `internal/collection/describing` `TestWhatOnlyATapeHas` |
| A moved file is a new path; the old entry stays with what the tape has, unless nothing was written under it. | `internal/catalog` `TestEntriesOfMovedFiles` |
| Another exporter takes over at its first good answer; "Remove" deletes entries at once except those a tape has. | `internal/catalog` `TestTheExporterIsRemoved`; `test/e2e` `TestTheStepFollowsTheSettings` |
| Pictures become JPEGs of at most 400 px, transparency white, with no metadata kept. | `internal/preview` `TestEntryPicture` |
| Pictures are made in the background, nothing waits for them, and what the page shows first (by title) is made first. | `internal/collection/describing` `TestNobodyWaitsForPictures`; `internal/collection/describing` `TestTheOrderOfThePictures`; `test/e2e` `TestAJobDoesNotWaitForPictures` |
| Summary pictures run at the lowest priority. | `internal/preview` `TestProgramsRunAtLowestPriority` (Linux: nice 19 and idle I/O class, through the launcher shared with previews) |
| One picture per processor, 8 at most; `TAPESHELF_PREVIEW_WORKERS` overrides, and photo previews share the limit. | `internal/preview` `TestAtOnce`; `internal/preview` `TestSlots` |
| While a job uses NAS files, pictures are made one at a time and do not stop. | `internal/collection/describing` `TestPicturesDuringAJob` |
| An unchanged picture is not made again, and a shared one is made once. | `internal/collection/describing` `TestPicturesAreMade` |
| An entry's picture lives as long as the entry, also when only a tape has its files. | `internal/collection/describing` `TestThePictureOfAKeptEntry`; `internal/catalog` `TestPicturesOfKeptEntries` |
| An unusable picture costs only itself and is retried with the next two answers. | `internal/collection/describing` `TestPicturesThatFail`; `internal/preview` `TestTriesOfAnEntryPicture`; `internal/collection/describing` `TestNoPictureCostsAnother` |
| Without the picture program, entries have no pictures and the settings say why. | `internal/collection/describing` `TestPicturesWithoutTheProgram`; `internal/web/pages/collections` `TestWhatTheExporterSaid` (golden `exporter-no-program.html`) |
| Settings show last question, cause, counts, pictures left, what was left out and why, and a failure. | `internal/web/pages/collections` `TestWhatTheExporterSaid` (golden `exporter-problems.html`, `exporter-pictures.html`, `exporter-failed.html`) |
| "Test" only asks who answers and stores nothing. | `internal/collection/describing` `TestTheQuestionWhoItIs`; `internal/web/pages/collections` `TestTestAndUpdate` |
| Collections, Files and settings link to the Summary only if the collection has an exporter. | `internal/web/pages/collections` `TestPage` (golden `test/golden/pages/collections/page.html`) |
| The Summary page shows exporter, time, items without entry and "Update now". | `internal/web/pages/summaries` `TestPage` (golden `grid.html`) |
| If nothing is on tape yet, the page says so and names the first tape. | `internal/web/pages/summaries` `TestSummaryBeforeTheFirstTape` |
| After a failure the page says why, the date of the shown summary, that writing goes on, and offers "Try again". | `internal/web/pages/summaries` `TestPage` (golden `failed.html`, `first-failed.html`) |
| Without an exporter, kept entries still show with a note; with none at all, the page explains exporters. | `internal/web/pages/summaries` `TestPage` (golden `removed.html`, `none.html`) |
| The frame holds named and kept entries, in tapeshelf's page or the exporter's own. | `internal/collection/describing` `TestTheDataOfAView`; `internal/web/pages/summaries` `TestFilesOfTheFrame` |
| An open page gets a new summary as a whole and restarts the frame; pictures appear meanwhile and the search stays. | `test/browser` `TestAnOpenSummaryIsReplaced`; `test/browser` `TestPicturesThatComeLater`; `internal/collection/describing` `TestAViewBeforeItsPictures` |
| A tape menu lists tapes with an entry; the frame then shows what the next write puts on that tape, with no drive or job. | `internal/collection/describing` `TestTheViewOfATape`; `internal/collection/describing` `TestTapesWithEntries`; `test/e2e` `TestTheSummariesOfTwoTapes` |
| The chosen tape is in the address, so reload, Back and links keep it. | `test/browser` `TestTheSummaryOfATape` |
| Above the frame: the tape's place or state and entry count; a copy has its original's entries. | `internal/web/pages/summaries` `TestPageOfATape` |
| If the tape's own summary differs, the page says from when and whether it gets a new one; old tapes say "only in tapeshelf". | `internal/web/pages/summaries` `TestPageOfATape` (cases "written before", "open and older") |
| Tape details, tape files and the case page link to the summary only if the tape has an entry. | `internal/web/pages/files` `TestLinkToTheSummary`; `internal/collection/describing` `TestTapesWithEntries` |
| A missing tape or one of another collection is not found; a tape without entries is not in the menu. | `internal/collection/describing` `TestTheViewOfATape`; `internal/web/pages/summaries` `TestPageOfATape` |
| The frame restarts only when its data changes: a new summary or more entries on the tape. | `internal/collection/describing` `TestTheKeyOfATape`; `test/browser` `TestTheSummaryOfATape` |
| Entries sort by title without a leading "The"; grid, or a list when under half have a picture. | `internal/catalog` `TestOrderOfTitles`; `internal/web/pages/summaries` `TestPage` (golden `grid.html`, `list.html`) |
| The search covers all text fields and ignores case, accents and letters such as "ł". | `internal/catalog` `TestTheViewOfASummaryFoldsTheSame`; `test/browser` `TestTheViewFindsWhatTheCatalogFinds` |
| Versions are stacked into one tile with counts; without groups nothing is stacked. | `test/browser` `TestVersionsAreStacked`; `test/browser` `TestWithoutGroupsNothingIsStacked`; `internal/catalog` `TestVersionsOfOneThing` |
| A stack shows its first version: one with a picture, then by title and path, the same on a tape. | `test/browser` `TestTheFirstVersionOfAStack` |
| Search and filters show a stack if one version fits, fitting ones first; the tape menu keeps only that tape's versions. | `test/browser` `TestTheSearchInStacks` |
| "Stack versions" can be switched off, so each version is its own tile. | `test/browser` `TestVersionsAreStacked` ("Without stacks") |
| Filter menus come from the exporter's marked fields; list columns from non-detail fields. | `test/browser` `TestTheOwnViewWithTheKeyboard`; `internal/summary` `TestViewData` |
| An entry names the tapes that have it, but never lost, replaced, retired or destroyed ones. | `internal/collection/describing` `TestTheDataOfAView` ("A tape that nobody has any more is not named") |
| The view works fully with the keyboard. | `test/browser` `TestTheOwnViewWithTheKeyboard` |
| The panel is made from the catalog; a path without an entry changes nothing. | `internal/web/pages/summaries` `TestThePathOfAView`; `test/browser` `TestHostileMessagesOfAView` |
| Nothing is shown twice: the frame keeps search and list, the panel has the rest. | `test/browser` `TestThePanelOfAnEntry`; `test/browser` `TestAStackWithAPanel`; `test/browser` `TestTheOwnViewWithAPanel` |
| The panel lists tapes with volume, copy and place, and which one a restore asks for, from the restore planner. | `internal/web/pages/summaries` `TestPanel` (golden `panel-two-copies.html`); `internal/web/pages/summaries` `TestPanelInOtherStates` (case "the order of the restore") |
| "Restore" leads to Find and restore with this entry selected, and stands out only if the files are gone. | `internal/web/pages/summaries` `TestPanel` (golden `panel-deleted.html`); `test/browser` `TestRestoringSeveralEntries` |
| Versions in the panel: chosen one marked, "Restore this version", others of the chosen tape last, first N only. | `test/browser` `TestTheVersionsInThePanel`; `internal/web/pages/summaries` `TestPanelInOtherStates`; `internal/app` `TestFirstVersions` |
| The open entry is in the address; closing or Back keeps the frame, and many choices are one Back step. | `test/browser` `TestThePanelOfAnEntry`; `internal/web/pages/summaries` `TestALinkToAnEntry` |
| The panel follows lost tapes, the drive and new summaries, and closes when the entry is gone. | `test/browser` `TestAnOpenEntryFollowsTheSummary`; `internal/web/pages/summaries` `TestPanelInOtherStates` (case "in the drive") |
| The panel's text and restore button follow the state table (one tape, copies, lost, unreadable, not on tape, moved, deleted, in parts). | `internal/web/pages/summaries` `TestPanel`; `internal/web/pages/summaries` `TestPanelInOtherStates` |
| Folder sizes are estimates, and new NAS files not on tape are counted. | `internal/web/pages/summaries` `TestPanelInOtherStates` (case "something new") |
| Below 1,100 px the panel covers the page as a dialog; Back, Escape and the link close it. | `test/browser` `TestThePanelOnAPhone` |
| A view opens the panel over the page only right after a user's click or key. | `test/browser` `TestAViewThatTalksByItself` |
| Keyboard: Enter chooses, focus stays in the frame, panel is next, Escape returns. | `test/browser` `TestThePanelOfAnEntry` |
| Ticks and "Select all" pick restorable versions; unreadable ones have no tick. | `test/browser` `TestRestoringSeveralEntries`; `internal/web/pages/summaries` `TestSelection` |
| The selection box shows count, size and tapes in restore order, and sits at the bottom in a narrow window. | `test/browser` `TestSelectingEntries`; `internal/web/pages/summaries` `TestSelection` |
| The selection survives other entries, searches, closing, tape choice, reload and links; Back never removes a tick. | `test/browser` `TestSelectingEntries` |
| A selection is a file or folder: it outlives the entry, drops files the catalog lost, and warns when no tape is left. | `internal/web/pages/summaries` `TestASelectionThatChanges` |
| Selections obey the limits of Find and restore; too much adds nothing and says so. | `internal/web/pages/files` `TestTooManyPicks`; `internal/web/pages/files` `TestManyPicks` |
| A tick the server refuses goes back, and the page says why. | `test/browser` `TestATickThatFails` |
| The frame can only show itself: no access to tapeshelf, sign-in, the outer page or other servers; links open only on click. | `test/browser` `TestAHostileView`; `test/browser` `TestAWindowThatAViewOpens`; `internal/web/pages/summaries` `TestFilesOfTheFrame` |
| Frame files use a secret key that changes with the next summary and with a restart. | `internal/collection/describing` `TestTheKeyOfAView` |
| A frame address opened as a page leads to the Summary page. | `internal/web/pages/summaries` `TestFilesOfTheFrame` ("as a page") |
| An exporter address is http or https; redirects are not followed and a foreign answer shows only little. | `internal/collection/describing` `TestNothingIsLostWhenAnExporterFails` (case "a redirect"); `internal/summary` `TestNothingOfAnotherServiceIsShown`; `internal/collection/describing` `TestTheQuestionWhoItIs` |
| Only the `manage` scope can set or test an exporter address. | `internal/api` `TestScopesMatchTheDocument`; `internal/api` `TestExporterSettings` |
| There is no password: an address with credentials is refused. | `internal/api` `TestExporterSettings` (case "http://me:secret@films"); `internal/collection/describing` `TestTheQuestionWhoItIs` |
| Settings warn next to the address to trust the exporter. | `internal/web/pages/collections` `TestSettingsPage` (golden `test/golden/pages/collections/settings.html`) |
| The catalog disk keeps its size plus 2 GB free; an answer that would need it is refused, also mid-transfer. | `internal/collection/describing` `TestNothingIsLostWhenAnExporterFails` (case "the disk becomes full"); `internal/collection/describing` `TestTheDiskIsWatchedWhileReading` |
| What the exporter sent is deleted once its small pictures are made. | `internal/collection/describing` `TestPicturesOfManyEntries` |
| Settings › Catalog shows the summary pictures' size per collection. | `internal/web/pages/settings` `TestPreviewsOfCollections` |
| Each tape gets its own entries as a list and a page that opens without tapeshelf. | `internal/ontape` `TestSummary`; `test/browser` `TestTheExampleViewFromAFile`; `test/e2e` `TestTheSummariesOfTwoTapes` |
| A tape gets only entries it has content of; a folder on two tapes is on both; an empty file alone does not count. | `internal/catalog` `TestTheEntriesOfATape` |
| The catalog copy has all entries, and the README shows how to search this tape and all. | `internal/ontape` `TestTheReadmeOfATapeWithASummary` |
| The exporter's page goes on the tape as it came; otherwise tapeshelf's; the README says whose. | `internal/ontape` `TestThePageOfAnotherExporter`; `internal/ontape` `TestTheReadmeOfATapeWithASummary`; `internal/collection/describing` `TestWhatATapeGets` |
| A tape keeps its summary until any job writes to it again, then gets the last good answer. | `internal/ontape` `TestSummary`; `test/e2e` `TestTheSummariesOfTwoTapes` |
| No job waits for a picture; a missing one comes with the next write to that tape. | `test/e2e` `TestAJobDoesNotWaitForPictures` |
| A picture already on a tape is never written again. | `internal/ontape` `TestSummary`; `test/e2e` `TestTheSummariesOfTwoTapes` |
| Without room, the last pictures by title are missing, and a summary problem never costs files, description or job. | `internal/ontape` `TestNoRoomForASummary`; `internal/ontape` `TestASummaryThatCannotBeRead` |
| On a Photos tape, previews get the room the summary leaves. | `internal/ontape` `TestPhotosPreviewsUseWhatTheSummaryLeaves` |
| No entries means nothing on tapes; after removal tapes keep theirs, and new tapes get kept entries with tapeshelf's page. | `internal/collection/describing` `TestWhatATapeGets`; `internal/ontape` `TestSummary` |
| The photo page on a Photos tape links to the summary. | `test/browser` `TestThePageOnATapeWithPhotos` |
| Planning keeps room on each tape for the entries and pictures of the whole collection. | `test/e2e` `TestLongSummariesFitOnAFullTape`; `internal/plan` `TestExactFit` |
| An exporter page over 100 kB has its room in the end reserve. | `internal/ontape` `TestALargeExporterPageFitsTheEndReserve` |
| tapeshelf knows which tapes have a summary; a tape full before the exporter came gets none. | `internal/catalog` `TestWhetherATapeHasASummary`; `internal/web/pages/summaries` `TestPageOfATape` (case "written before") |

### From a summary to a restore

| Decision | Proved by |
| --- | --- |
| The mockups `SummaryPanelStates.html` and `SummaryPhone.html` show all states. | Not testable here: a note about the mockups |
| Shortest way: type part of a title in Find and restore, tick it, and restore with tape and place shown. | `test/browser` `TestFromAWordToARestore` |
| "In summaries" shows up to six entries with picture, title, subtitle, year, tape and place. | `internal/web/pages/files` `TestStrip`; `internal/web/pages/files` `TestStateOfHits` |
| The strip searches like the frame and honours the collection, gone-files and tape filters. | `internal/web/pages/files` `TestStrip`; `internal/catalog` `TestSearchSummariesByPlace`; `test/browser` `TestTheViewFindsWhatTheCatalogFinds` |
| Title matches come first, then others, each by title; mixed collections name their collection. | `internal/catalog` `TestSearchSummaries` (case "cloud"); `internal/catalog` `TestSearchSummariesByPlace` |
| Versions are one card; "N versions" opens one list at a time with ticks and "Select all". | `internal/web/pages/files` `TestVersionsInTheStrip` |
| A strip tick equals the list tick; the list row says "selected above", so nothing is ticked twice. | `internal/web/pages/files` `TestNoBoxTwice` |
| An entry on no readable tape has no tick and says why. | `internal/web/pages/files` `TestStateOfHits` |
| A link per collection with the count as the frame counts, over 100 "more than 100", opens the same search. | `internal/web/pages/files` `TestLinksToAllHits`; `internal/web/pages/summaries` `TestSearchOfTheFrame`; `test/browser` `TestTheViewFindsWhatTheCatalogFinds` |
| "Details" opens the Summary with that entry's panel. | `internal/web/pages/summaries` `TestALinkToAnEntry`; `test/browser` `TestFromAWordToARestore` |
| Without a picture a card shows the title's first letter; if none of six has one, there is no place. | `internal/web/pages/files` `TestStateOfHits`; `internal/web/pages/files` `TestStrip` |
| No fitting entry means no strip, and the strip does not wait for the file search. | `internal/web/pages/files` `TestStrip`; `internal/web/pages/files` `TestStripDoesNotWaitForFiles` |
| If only the strip has hits, the list still says no file matches, and says "Still looking" while it searches. | `internal/web/pages/files` `TestSummaryHitsWithoutFileMatches` |
| After the update, summaries are indexed without asking exporters; meanwhile the strip warns and links have no numbers. | `internal/web/pages/files` `TestStripOfAnUnfinishedIndex`; `internal/catalog` `TestTheIndexOfSummariesIsRight` |
| The API has the same search, `GET /summaries`, answering with entries. | `internal/api` `TestSearchInSummaries` |
| On a phone, the selection box sits at the bottom with tape, place and "Restore", which leads to the plan. | `test/browser` `TestHitsInANarrowWindow` |
| On a phone, Find and restore drops its introduction and puts the menus side by side; "Search" exists only without scripts. | `test/browser` `TestFindAndRestoreOnAPhone` |
| Keyboard: Tab goes from search to cards, Space ticks, and a focus-only "Go to the restore" link skips the files. | `test/browser` `TestFromAWordToARestore` |

## Labels

| Decision | Proved by |
| --- | --- |
| The human-readable number on cartridge and case must match; barcodes are optional, for autoloaders. | Not testable here: a statement of purpose |
| Labels print as exact-scale PDF on A4 sheets, with sizes, margins, gaps, columns, rows, offset and "start at label N". | `internal/label` `TestCells`; `internal/label` `TestShiftMovesEverything`; `internal/label` `TestStartAt`; `test/browser` `TestThePDFHasThePreview` |
| A cartridge label is never larger than 79 × 17 mm; the default stock is 70 × 16.9 mm, 51 per sheet. | `internal/label` `TestValidate` (cases "too wide", "too high"); `internal/label` `TestCells` |
| Barcode: Code 39 at 600 dpi, 9 and 25 dots, about 65.7 mm, label at least 68 × 15.9 mm, no check character. | `internal/label` `TestBarcodeFollowsTheSpecification`; `internal/label` `TestCode39Pattern`; `internal/label` `TestValidate` (barcode cases) |
| Bars are at least 11.1 mm high on the hub side, with the number above them. | `internal/label` `TestBarcodeFollowsTheSpecification` |
| Case labels default to 99.1 × 67.7 mm, 8 per sheet, with number, collection, volume, contents and QR, and no location. | `internal/label` `TestCells`; `internal/label` `TestTextOnLabels` |
| Both labels show the collection colour (4 mm strip, top band); a blank tape has none. | `internal/label` `TestColourOnLabels` |
| Numbers, barcode and QR are black on white, the collection name is on every label, and white text has contrast at least 4.5. | `internal/label` `TestEverythingFits`; `internal/label` `TestTextOnLabels`; `internal/label` `TestWhiteTextIsReadable` |
| With a barcode, the colour strip is only as high as the text row and stays 1 mm from the bars. | `internal/label` `TestBarcodeFollowsTheSpecification` |
| Copies say "T101 · copy 2 of T001" on both labels; this and the number are never cut, only smaller. | `internal/label` `TestCopiesAreNeverCut`; `internal/label` `TestTextOnLabels` |
| A long collection name shrinks to 75 %, then is cut with "…". | `internal/label` `TestFit` |
| Latin, Greek and Cyrillic print; other characters become "□", in the preview too. | `internal/label` `TestClean`; `internal/label` `TestSVGAndPDFDrawTheSameShapes` |
| Nothing is printed within 4.3 mm of the paper edge; edge labels move their content inward. | `internal/label` `TestEverythingFits` |
| "Not printed yet" and "All" skip lost, damaged, destroyed, replaced and retired tapes; chosen ones print, except destroyed. | `internal/label/printing` `TestWhichTapes` |
| One print has at most 200 tapes. | `internal/label/printing` `TestWhichTapes` (case "tapes   " with `MaxTapes`+1) |
| A label counts as printed once its PDF exists; cartridge and case count separately, and "Label printed" means the cartridge. | `internal/label/printing` `TestKindsArePrintedByThemselves`; `internal/label/printing` `TestNothingIsRecordedWithoutADocument` |
| Labels in advance have only the number (case also QR), count for the future tapes, repeat until used, and refuse barcodes. | `internal/label/printing` `TestLabelsInAdvance` |
| The next free label per kind is kept, can be set by hand, never reused by two prints, and a lost PDF can be reprinted. | `internal/label/printing` `TestSecondPrintContinuesOnTheSheet`; `internal/label/printing` `TestLayouts`; `internal/label/printing` `TestTwoPrintsAtTheSameTime`; `internal/label/printing` `TestTheSamePrintAgain` |
| Contents such as "168 items · 1.45 TB · 2025–2026", the line of the insert, appear on the case label only for a full tape (owner, 2026-12-21). | `internal/label/printing` `TestWhatLabelsSay`; `internal/app/fixture` `TestLabelSheets` |
| The QR code holds `/tapes/T007` under `TAPESHELF_BASE_URL`, or a safe own address, otherwise none. | `internal/label/printing` `TestAddressInTheQRCode`; `internal/access` `TestAddress` |
| The test print has outlines, millimetre marks, a 100 mm line, and a page for each sheet form in use. | `internal/label` `TestTestSheet`; `internal/api` `TestReplaceTapesAndRetireThem` (pages of the test print) |
| An old tape's sticker says "T003 · COPY 2", "REPLACED" or "RETIRED", with the main tape and its volumes. | `internal/api` `TestReplaceTapesAndRetireThem` |
| The sticker is its own kind, counts as printed by itself, and is offered again when the tape changes role. | `internal/library` `TestMarksOfOldTapes` |
| The sticker never has a barcode. | `internal/label` `TestValidate` (case "barcode on an old tape sticker") |
| Stickers are only for old tapes, never in advance; chosen old tapes get only stickers, others their labels. | `internal/api` `TestReplaceTapesAndRetireThem`; `internal/web/pages/labels` `TestButtons`; `test/browser` `TestMoveAndReplace` |
| The sticker sheet has its own form while the library has an old tape. | `internal/web/pages/labels` `TestButtons`; `internal/api` `TestReplaceTapesAndRetireThem` |
| Stickers have no QR code and never bring the no-QR warning. | `internal/web/pages/labels` `TestPreviews` |
| A case gets a sticker or an insert; the choice is remembered, sizes are kept per form, and stickers are the default. | `internal/label/printing` `TestChoiceBetweenStickerAndInsert`; `internal/api` `TestInsertsForCases` |
| Insert default 225 × 108 mm with a 22 mm spine; sides equal and at least 70 mm, spine 18–60, height at least 80, at most 278.4 × 191.4. | `internal/label/printing` `TestChoiceBetweenStickerAndInsert`; `internal/label` `TestSizesOfInserts`; `internal/label` `TestMeasuresOfAnInsert` |
| The insert sheet is A4 on its side, one insert centred, with cut and fold marks outside it. | `internal/label` `TestMeasuresOfAnInsert`; `internal/label` `TestEverythingFits` |
| The insert test print has millimetre scales along edges and folds. | `internal/label` `TestScalesOfATestInsert` |
| Nothing crosses a fold: text and colour bands keep their distance from folds and cuts. | `internal/label` `TestNothingIsPrintedAcrossAFold` |
| The front has the collection on its colour, number, volume, generation and contents. | `internal/label` `TestNameOfThePictureOfAnInsert`; `internal/label` `TestColourOnLabels` |
| The spine has a large number, collection, volume and years, read downwards unless "Spine reads upwards". | `internal/label` `TestTextOnTheSpine` |
| The back lists items (summary titles, part size, "and N more"), photo months or years, or snapshots with the full copy. | `internal/label/printing` `TestWhatInsertsSay`; `internal/label` `TestListOnTheBack`; `internal/catalog` `TestItemsOnATape` |
| A Photos copy lists its original's numbers. | `internal/label/printing` `TestInsertOfACopyWithPhotos` |
| The back ends naming the drives that can read the tape, LTFS and the README. | `internal/label` `TestDrivesForATape` |
| Smallest text 2.75 mm, short lists 3.4 mm; a long list never shrinks further but says how many are missing. | `internal/label` `TestListOnTheBack`; `internal/label` `TestNothingIsPrintedAcrossAFold` |
| A copy says "copy 2 of T001" on the insert. | `internal/label` `TestTextOnTheSpine` |
| An open tape's insert has no sums or years on front and spine, and its back is dated "More can follow". | `internal/label/printing` `TestWhatInsertsSay` (cases "an open tape", "an open chain") |
| An insert is offered once more when its tape becomes full; a sticker is not. | `internal/label/printing` `TestInsertsOfATapeThatBecomesFull` |
| An insert in advance has only number and QR, and counts until the tape is full. | `internal/label/printing` `TestInsertsInAdvance` |
| Each case form counts by itself: switching to inserts offers every tape once more, switching back offers no printed sticker. | `internal/label/printing` `TestCaseFormsCountByThemselves` |

## Notifications

| Decision | Proved by |
| --- | --- |
| Channels are ntfy, email over SMTP, and any service named by a shoutrrr URL. | `internal/notify` `TestEveryChannelGetsTheMessage` |
| A notification variable set in the environment wins over the UI and shows locked there. | `internal/config` `TestPrecedenceOfEverySetting`; `internal/web/pages/settings` `TestLockedValues` |
| Secrets come only from `*_FILE` variables; a plain secret variable stops start-up. | `internal/config` `TestSecretsAreReadFromFiles`, `TestLoadReportsAllProblemsAtOnce` |
| In quiet hours problems are sent at once, and everything else waits for the morning. | `internal/notify/notices` `TestQuietHours` |
| Quiet hours may cross midnight, follow the wall clock on days the clock changes, and the same time twice switches them off. | `internal/notify/notices` `TestClock`, `TestQuietHours` (case "the same time twice") |
| A reminder the user asked for ("Remind me in 1 h") is sent also in quiet hours. | `internal/notify/notices` `TestReminder` |
| The morning is the end of the quiet hours, or 07:00 without them; what waited is sent only if still so. | `internal/notify/notices` `TestClock`, `TestQuietHours` (notice "over in the night") |
| One message for each tape a job asks for, and another when a wrong tape was inserted. | `internal/app` `TestTellingWhichTape` (case "another tape was inserted") |
| The tape of the job before is not a wrong tape. | `test/e2e` `TestTheTapeOfTheJobBeforeIsNoWrongOne` |
| A blank tape of another generation is a new message; the same tape in another drive is not. | `internal/app` `TestTapeMessagesFollowTheGenerationButNotTheDrive` |
| A job that was skipped asks for no tape. | `internal/app` `TestTellingWhichTape` (case "it was skipped") |
| The text names the tape, or the generation of the blank one with the number it gets, and the job. | `internal/app` `TestTellingWhichTape`, `TestTellingAboutBothTapes` |
| If the tape is at another place, the text says where. | `internal/app` `TestTellingThatATapeIsAway` |
| If the tape is on the way to a place, the text says where it goes. | `internal/app` `TestTellingThatATapeIsAway` (case "on a trip=true") |
| A scheduled job that begins at night asks for its tape in the morning, even without quiet hours; one run by hand asks at once. | `internal/app` `TestTellingInTheMorning` |
| The second copy of a night-time snapshot also asks for its tape in the morning. | `internal/app` `TestTellingAboutTheSecondChainInTheMorning` |
| Jobs waiting for a drive on a computer that is off give one "Switch on workshop" message after ten minutes. | `test/e2e` `TestTheComputerWithTheDriveIsOff`; `internal/app` `TestAwayFor` |
| That message is not repeated for one more job, and comes again only after the computer was back. | `test/e2e` `TestTheComputerWithTheDriveIsOff` |
| Sent together with tape messages, the title counts only tapes: "2 tapes to insert, and switch on workshop". | `internal/app` `TestSwitchOnIsNoTape`; `internal/notify/notices` `TestANoticeApart` |
| A job waiting for its drive or a cleaning cartridge becomes a problem after five minutes. | `internal/app` `TestTellingProblems` (case "after a while") |
| A failed job is told once and never repeated. | `internal/app` `TestTellingProblems` (case "a job has failed"); `internal/notify/notices` `TestAProblemIsRepeatedEveryMorning` |
| A tape without an end of data is told once, as soon as it is known what is only on it, and not at all if that is nothing. | `internal/app` `TestTellsOnceAboutATapeWithoutAnEnd`; `internal/library` `TestProblemOfATapeWithoutAnEnd` (the problem ends with the first count) |
| A catalog without a new backup for two days is a problem; one night is not. | `internal/app` `TestTellingProblems` (backup cases 47 h and 48 h) |
| Each morning all open problems go in one message; one told less than an hour before waits a day. | `internal/notify/notices` `TestAProblemIsRepeatedEveryMorning` |
| A finished job is told only if it ran longer than the rule's limit, with what it did on each tape and files left out. | `internal/app` `TestTellingThatAJobIsDone` |
| The message says that everything was read back only about a job that did it, and about a restore that each file was compared while it was read from the tape. | `internal/app` `TestTellingThatAJobIsDone`, `TestWhatAJobHasProved` |
| The run time of a finished job counts from start to end, including the time it waited for tapes. | `test/e2e` `TestNotifications` (a short write after waiting 65 minutes for its tape) |
| Nothing is told about a cancelled job, or one that ended more than a day ago. | `internal/app` `TestTellingThatAJobIsDone` (case "a cancelled one"), `TestTellingThatAJobWasDoneLongAgo` |
| Checks due: at most one message a day, with the tapes that became due since the last one. | `internal/notify/notices` `TestOnceADay`; `internal/app` `TestTellingWhatIsDue` |
| A tape whose check has just failed is a problem, not due for another check. | `internal/app` `TestTellingWhatIsDue` (case "after a check that has failed") |
| The weekly summary names a due tape until it is checked. | `test/e2e` `TestNotifications` (two summaries before the check, one after it) |
| A missing copy is told once for each reason only the user can change. | `internal/app` `TestTellingWhatIsDue` (keys `no_drive` and `staging`) |
| A failed exporter is told once per collection with the reason, waits for the morning, and stays silent until a good answer. | `internal/app` `TestTellingThatAnExporterHasFailed` |
| "Update now" and "Test" of an exporter send no message. | `internal/app` `TestTellingThatAnExporterHasFailed` (case "whoever asks by hand sees it on the page") |
| The weekly summary comes on Monday morning with what was written, what waits, choices, blank tapes and problems. | `test/e2e` `TestNotifications` |
| An instance that was off on Monday sends the summary when it runs, and only the last one. | `test/e2e` `TestNotifications` (case "two Mondays later") |
| The weekly summary needs both `notify.weekly_summary` and a tick in its rule. | `internal/notify/notices` `TestChannels` |
| The extra services get every event that has at least one tick. | `internal/notify/notices` `TestChannels`, `TestANoticeIsToldOnce` |
| Nothing is told twice, also after a restart. | `internal/notify/notices` `TestANoticeIsToldOnce` |
| Several messages of one kind at once are one message; a week off sends a few, not a hundred. | `internal/notify/notices` `TestOneMessageForSeveral`, `TestOffForAWeek` |
| Nothing is told about the time before the end of the setup. | `internal/notify/notices` `TestWhatIsNotTold` (case "before the end of the setup") |
| A failed channel is retried after 1 min, 5 min, 30 min, 2 h and 6 h, then given up; others do not get it again. | `internal/notify/notices` `TestAChannelThatFails` |
| A message that only some extra services accepted is not retried. | `internal/notify/notices` `TestAChannelThatFails` (Extra answers `PartlySent`) |
| A crash while a message is on its way counts it as sent; an open problem comes again in the morning. | `internal/notify/notices` `TestACrashBeforeTheResultIsStored` |
| A changed rule takes effect, and a tick added later brings no old messages. | `internal/notify/notices` `TestWhatIsNotTold` (case "old ones do not follow") |
| The link begins with `TAPESHELF_BASE_URL`; without it there is no link. | `internal/notify/notices` `TestANoticeIsToldOnce`; `internal/app` `TestTellingWhichTape` (`n.Link != ""`) |
| A tape that came out by itself is told once with its case and the place where it belongs; an unknown tape by its name. | `internal/app` `TestTellingWhatIsOut` |
| Such a message is dropped if another tape is in the drive by then; nothing is told about a tape a person ejected. | `internal/tape/ejecting` `TestATapeThatNobodyNeeds` |
| A drive that does not give the tape out is told once. | `internal/app` `TestTellingWhatIsOut` (state "stuck"); `internal/tape/ejecting` `TestATapeThatTheDriveDoesNotGiveOut` |
| The page Notifications shows the event for ejected tapes only while automatic ejecting is on. | `internal/web/pages/settings` `TestRuleForEjectedTapes` |
| A folder that stops the tape is told once, again after the 30 days of "Not now", and once when a buffer helped. | `internal/app` `TestTellingAboutTheBuffer` |
| Settings › Notifications stores only what was changed, so untouched values stay defaults. | `internal/web/pages/settings` `TestSave` (case "every default stays one") |
| A test message goes to the saved addresses. | `internal/api` `TestNotificationTest`; `internal/web/pages/settings` `TestTest` |
| The setup's page Plan has "Send a test" for the phone. | `internal/web/pages/setup` `TestPlanPage` (golden `test/golden/pages/setup/plan-page-fresh-install.html`), `TestPhone` |
| Below each channel is the result of its last message, also after a reload, and a test counts. | `internal/web/pages/settings` `TestLastMessages`; `internal/notify/notices` `TestTheLastMessageOfAChannel` |
| Ticking the weekly summary switches it on again after the API switched it off. | `internal/web/pages/settings` `TestSwitchedOffSummary` |
| If `TAPESHELF_WEEKLY_SUMMARY` switched it off, its boxes are locked. | `internal/web/pages/settings` `TestNotifyPage` (golden `test/golden/pages/settings/notify-locked.html`) |
| An empty variable counts as unset. | `internal/config` `TestProcessSettings` (`TAPESHELF_LISTEN=`) |
| An unknown `TAPESHELF_*` variable or a malformed value stops start-up, listing every problem and no value. | `internal/config` `TestLoadReportsAllProblemsAtOnce`, `TestMalformedValuesNameTheVariableAndHideTheValue` |
| Folders, listen address, hosts, drive device, dev and demo variables belong to the process and are not settings. | `internal/config` `TestProcessSettings` |
| Other settings can be changed in the UI, except secret files and extra URLs. | `internal/config` `TestPrecedenceOfEverySetting` (cases with `ui` empty) |
| A value changed in the UI is kept while a variable overrides it, and returns without it. | `internal/settings` `TestUpdateOfALockedSettingChangesNothing` |
| shoutrrr URLs are secrets: never stored in the catalog, shown only as the service, such as `gotify://…`. | `internal/config` `TestServiceURLs`, `TestSecretsAreReadFromFiles`; `internal/settings` `TestSecretsCannotBeStoredOrReturned` |
| The addresses for messages are whole only for `admin`; everybody else sees where they go, such as `https://ntfy.sh/…`, on the pages as in the API. | `internal/config` `TestForReaders`; `internal/api` `TestAddressesBelowAdmin`, `TestSettingsEvents`; `internal/web/pages/settings` `TestNotifyPageForReaders`; `internal/web/pages/setup` `TestPlanHasTheTopicOnlyForAdministrators`; `cmd/tapeshelf` `TestAddressesForTokensBelowAdmin` |
| Every channel and service is sent to by itself within 15 seconds; one that hangs holds up no other. | `internal/notify` `TestEveryMessageHasATimeLimit`, `TestOneDeadServiceDoesNotStopTheOthers` |
| `smtps://` encrypts from the start; `smtp://` uses STARTTLS if offered; a password is never sent unencrypted. | `internal/notify` `TestMailServers` (cases "TLS from the start", "STARTTLS", "password without TLS") |
| `smtps://` defaults to port 465 and `smtp://` to 587. | `internal/notify` `TestDefaultSMTPPorts` |
| Mail comes from the SMTP user if it is an email address, else from `TAPESHELF_MAIL_TO`. | `internal/notify` `TestMailServers` (cases "STARTTLS" and "TLS from the start") |
| An ntfy token goes unencrypted over an `http://` address. | Not testable here: a property of plain HTTP, stated as advice |
| Redirects are not followed, for ntfy and for every shoutrrr service. | `internal/notify` `TestRedirectsAreNotFollowed`, `TestEveryServiceOfShoutrrr` |
| An unknown certificate authority fails with advice to use `SSL_CERT_DIR`. | `internal/notify` `TestFailuresOfNtfy` (case "unknown authority"), `TestMailServers` (case "unknown authority") |
| shoutrrr URL parameters that turn off certificate checks have no effect for HTTP services. | `internal/notify` `TestShoutrrrCannotDisableCertificateChecks` |
| `TAPESHELF_TRUSTED_PROXY` must name the proxy alone, never a whole network; a network is accepted, but the log at every start and Settings › Access & API warn about it. | `internal/config` `TestAProxyNetworkIsAcceptedButNamed`; `internal/access` `TestAnnounce` (the log at every start); `internal/web/pages/settings` `TestAProxyNetworkIsNamed` and `test/golden/pages/settings/access-network.html` (Settings › Access & API) |
| The event streams send `X-Accel-Buffering: no`. | `internal/eventstream` `TestContinuing` |
| The event streams send something every 25 seconds. | `internal/eventstream` `TestHeartbeats`, `TestHeartbeatsWhileItLoads` |
| Compression, HTTP/2 and timeouts of nginx and Traefik, and the example for Caddy. | Not testable here: configuration of the reverse proxy, tried by hand for `docs/install.md` |
| If updates are held back, the page says after a minute that it may be out of date. | `test/browser` `TestSilentConnection` |
| When the sign-in expires and the stream ends, the page keeps its content and continues after the next sign-in. | `test/browser` `TestRefused` |

### Tape drives

| Decision | Proved by |
| --- | --- |
| With `TAPESHELF_DRIVE_DEVICE=auto`, tapeshelf looks for drives every five seconds, so a drive connected later is found. | `internal/tape/drives` `TestLaterDriveIsNew` |
| The title of a job about a drive has its serial number if there are two of the model. | `internal/tape/cleaning` `TestTitleNamesTheDrive` |
| A drive has one name on every page, and Overview, Jobs and Drives say the same about its state, its tape and its job, with the same buttons. | `internal/web` `TestEveryPageSaysTheSameAboutADrive`, `TestEveryPageHasTheSameWordsForAJob` |
| The page Drives shows each computer with a drive: address, connected since, versions, and how much was sent at which speed. | `internal/web/pages/settings` `TestComputers` (golden `computers-writing`) |
| The version of tapeshelf on the computer stands next to the one of this tapeshelf. | `internal/web/pages/settings` `TestComputerTexts` |
| Each drive of such a computer has one full card below the card of its computer, with its state and spool, and the list of the drives has only the others (owner, 2026-12-21). | `internal/web/pages/settings` `TestEveryDriveOnce`, `TestComputers` (golden `computers-writing`, `computers-off`, `computers-back`) |
| The warning about `http://` comes only when the computer itself says it uses http, never from the address tapeshelf sees. | `internal/web/pages/settings` `TestPlainHTTP` |
| Each drive of such a computer shows its spool: size, what waits, when the tape starts, disk speed alone and while files arrive. | `internal/web/pages/settings` `TestSpoolOfADrive` |
| A drive that still finishes work from before the connection ended says "Still busy", what it finishes and which job goes on afterwards. | `internal/web/pages/settings` `TestComputers` (golden `computers-back`), `TestComputerTexts` |
| While a job writes there, the slowest part of the way is named, with hours and stops for a full tape of the generation. | `internal/buffer` `TestTheSlowestPartOfTheWay`; `internal/web/pages/elsewhere` `TestWay` |
| A larger spool is advised only when it would keep the tape from stopping more than 100 times. | `internal/buffer` `TestTheSlowestPartOfTheWay` (case "a disk that takes turns, with a spool that is too small for LTO-9") |
| Only measured speeds count; without one of them, no part is named and no advice is given. | `internal/web/pages/elsewhere` `TestWayOnlyMeasured`; `internal/buffer` `TestTheSlowestPartOfTheWay` (cases "without ...") |
| A computer that is off shows "Not connected" with the time and reason of the end, and how many jobs wait for its drive. | `internal/web/pages/settings` `TestComputers` (golden `computers-off`, `computers-ended`) |
| A computer that stopped answering was switched off or has lost the network, and its card says so. | `internal/tape/remote` `TestAComputerThatSleeps`, `TestHang`, `TestSilentWhicheverComesFirst`, `TestABrokenFrameIsNoSilence`; `internal/web/pages/settings` `TestComputerTexts` |
| The drives of a computer that is off stay in the list as gone, with its name, also after a restart. | `internal/tape/drives` `TestDriveOnAnotherComputer` |
| Overview and Jobs say "N jobs wait. Switch on the computer with the drive." with about how long they take. | `internal/web/pages/elsewhere` `TestCard` (golden `away`, `away-one`) |
| A refused computer is shown with its reason in plain words: token, older version, dropped upgrade, same token, same serial number. | `internal/tape/remote` `TestTheHubRefusesWhatItDoesNotSpeak`, `TestEachDriveOnce` |
| A computer with a token that nobody knows here can be accepted, on the first page of the setup, on Drives and on Recovery; then its token counts, only for a drive. | `test/e2e` `TestAcceptAComputerAndRecover`; `internal/api` `TestAcceptAComputer`; `internal/token` `TestAcceptAToken` |
| The page shows the code of the token, which the log of the computer has too, the address, and the first and the last try, and says that the name is a claim. | `internal/web/pages/elsewhere` `TestKnocks`; `internal/tape/remote` `TestTheAgentSaysItsCode`; `internal/access` `TestSecrets`, `TestSender` |
| Nothing is accepted by itself, and only what the page has shown; a computer that has changed since is refused. | `internal/tape/remote` `TestAComputerKnocks`; `test/e2e` `TestAcceptAComputerAndRecover` |
| The page changes by itself when a computer knocks and when it is connected, and says that this can take a minute. | `test/browser` `TestAcceptAComputerThatKnocks` |
| A computer whose token was revoked here says so with the time, cannot be accepted, and the page leads to a new token. | `test/e2e` `TestARevokedComputerKnocks`; `internal/tape/remote` `TestARevokedKnock`; `internal/recovery` `TestTokensAndDrives` |
| Settings › Access & API lists the accepted token with a name that says so. | `test/e2e` `TestAcceptAComputerAndRecover` |
| At most eight computers are shown, three from one address, until five minutes after the last try; a new one never takes the place of another. | `internal/tape/remote` `TestAFloodOfKnocks` |
| When the tape starts in such a drive is a setting: as soon as it can run without stopping, or when all files are there. | `internal/tape/spool` `TestWhenTheTapeStarts` (case "everything first"); `internal/config` `TestPrecedenceOfEverySetting` (case "writing.spool_start") |
| tapeshelf opens only devices that `/sys` calls a usable tape drive, never a disk or a library robot, and first sends only INQUIRY. | `internal/tape/ltfs` `TestOnlyTapeDrivesAreOpened` |
| A drive is its serial number: it keeps its role and history under another device name, also when two drives swap names. | `internal/tape/drives` `TestDriveComesBackUnderAnotherName`; `internal/tape/ltfs` `TestSwappedNames` |
| A job keeps the device it began with; if the drive is gone, the job notices that itself. | `internal/tape/ltfs` `TestDriveInUseKeepsItsDevice`, `TestDriveVanishesDuringAJob` |
| The first drive gets all jobs by itself; any other one, or two at the start, get jobs only after a click. | `internal/tape/drives` `TestLaterDriveIsNew`, `TestTheFirstScanChoosesOnlyASingleDrive` |
| A drive without a serial number is not used; of two with the same number, only the known one, or else the first. | `internal/tape/ltfs` `TestSerialNumbers`; `internal/tape/drives` `TestUselessDrivesAreIgnored` |
| A drive that nobody uses is asked every 10 seconds whether a tape is in it. | `internal/tape/ltfs` `TestIdleDriveIsAskedEveryTenSeconds` |
| Every 5 minutes, and after each job, new tape and cleaning, the counters, the temperature and the TapeAlert flags are read again. | `internal/tape/ltfs` `TestCleaned` (part "a cleaning while another program had the drive"), `TestCorrectedReads`, `TestTemperature`; `internal/tape/drives` `TestCalmDrive` |
| While a job uses a drive, tapeshelf sends no command to it beside those of LTFS. | `internal/tape/ltfs` `TestNoCommandsWhileMounted`; `internal/tape/drives` `TestCalmDrive` |
| While a tape is mounted, LTFS is asked once a minute for the temperature and the TapeAlert flags, and for nothing else, such as the cartridge memory. | `internal/tape/drives` `TestTemperatureDuringAJob`; `internal/tape/ltfs` `TestHealthWhileMounted`, `TestLogPageThroughAMount` |
| If the drive or LTFS does not answer that, it is not asked again before the next mount, and the job does not notice. | `internal/tape/ltfs` `TestHealthThatFails`, `TestHealthWhileLTFSIsBusy`, `TestPagesThatTheDriveLacks` |
| The temperature of a drive in another computer comes the same way; with an older version on one side it is only missing. | `internal/tape/remote` `TestTemperatureOverTheConnection`, `TestNamesOnTheConnection` |
| The temperature is on the card with the time at which it was read, only if the drive says it. | `internal/web/pages/settings` `TestHeatOfADrive`; `internal/tape/drives` `TestTemperatureDuringAJob` (part "a drive that is gone") |
| There is no warning for heat; only the limit and the TapeAlert flag of the drive itself are told. | `internal/web/pages/settings` `TestHeatOfADrive` |
| What the drive does not say is unknown, never 0 and never "healthy". | `internal/tape/ltfs` `TestUnknownHealth`; `internal/tape/drives` `TestSilentDrive`; `internal/web/pages/settings` `TestUsedDrive` (case "unknown") |
| Corrected read errors come from the drive's log page, counted per tape, so they are read before each eject and after each job. | `internal/tape/ltfs` `TestCorrectedReads` |
| Failed reads are files tapeshelf could not read or got wrong, over 90 days, counted from the first job, with "since" on the page. | `internal/tape/drives` `TestHistory`; `internal/web/pages/settings` `TestReadErrors` |
| No number of corrected read errors is called good or bad. | `internal/web/pages/settings` `TestReadErrors` (1,204 corrected, no failed reads) |
| "Tapes it wrote" counts library tapes with files this drive wrote; formatting alone does not count. | `internal/tape/drives` `TestTapesWritten` |
| A drive that asks for cleaning is on Problems until it stops asking, except while it is switched off. | `internal/app` `TestProblemsOfDrives`; `internal/tape/cleaning` `TestADirtyDriveIsStored` |
| The last cleaning date is when tapeshelf saw a cleaning end that the drive counted; a used-up cartridge gives no date. | `internal/tape/ltfs` `TestCleaned`; `internal/tape/drives` `TestCleaning` |
| A cleaning from before tapeshelf knew the drive has no date. | `internal/tape/ltfs` `TestEarlierCleaningsHaveNoDate` |
| A cleaning cartridge can be inserted whenever no job uses the drive, also while a job waits for a tape. | `internal/tape/cleaning` `TestDirtyDriveGetsJobs`; `internal/tape/drives` `TestCleaningDuringAJob` |
| "Clean the drive first" goes before all other jobs, ejects the tape in the drive and asks for the cartridge. | `internal/api` `TestCleaningGoesFirst`; `internal/tape/cleaning` `TestCleaning` |
| The cleaning button is refused while another job keeps the drive, and says to insert the cartridge directly. | `internal/tape/cleaning` `TestRefusedCleanings` |
| A used-up cartridge is ejected and the job asks for another one. | `internal/tape/cleaning` `TestUsedUpCartridge` |
| A drive that asks for cleaning still gets jobs. | `internal/tape/cleaning` `TestDirtyDriveGetsJobs` |
| A job whose drive goes away waits for it and goes on when it is back. | `internal/tape/cleaning` `TestCleaningIsInterrupted`; `internal/tape/drives` `TestDriveIsSwitchedOff` |
| A drive gone three times at the same place stops the job with a problem; "Continue" tries again. | `internal/job` `TestTheDriveIsGoneAgainAndAgain` |
| A drive that another program uses is not gone: an operation tries again for 20 seconds and looks at the tape before each attempt, and then the job waits until the drive is free. | `internal/tape/ltfs` `TestAnotherProgramHasTheDrive`, `TestAnotherProgramChangesTheTape`, `TestDeviceThatCannotBeOpened`; `internal/tape/scsi` `TestPatience`, `TestOpenFlags`; `internal/job` `TestAnotherProgramUsesTheDrive`; `internal/app` `TestExplain`; `internal/lab` `TestAnotherProgramUsesTheDrive`, `TestAnotherTapeWhileTheDriveIsInUse` |
| After something else has ended LTFS during a format, a tape is formatted without a question only if it is blank, and otherwise only after ERASE. | `test/e2e` `TestLTFSEndsDuringTheFormat`; `internal/tape/ltfs` `TestFormatThatWasCutOff`, `TestEraseThatWasCutOff` |
| After LTFS ended three times, the job says that, and not that the drive was gone, also for a drive in another computer. | `internal/job` `TestLTFSEndsAgainAndAgain`; `test/e2e` `TestLTFSEndsThreeTimes` |
| What keeps tapeshelf from using a drive is in the log once, with what to do. | `internal/tape/ltfs` `TestContainerWithoutTheDevice`, `TestOnlyTapeDrivesAreOpened` |
| The Docker lines on the page Drive of the setup and the page Drives match `compose.yml` and `docs/install.md`. | `internal/web/copy` `TestComposeExamples` |
| With `/dev` as a volume and the two rules, the container still cannot read the disks of the host. | `test/image` `TestImage` (subtest "disks of the host are out of reach", make test-image) |
| The SCSI generic rule also covers disks, so only tapeshelf itself leaves them alone. | `internal/tape/ltfs` `TestOnlyTapeDrivesAreOpened` |
| One device under `devices:` loses a drive that gets another name until the container restarts. | Not testable here: Docker behaviour; neither `docs/hardware-runs.md` nor `make test-hw` covers it |
| The host needs the module `sg` before start; without it tapeshelf says `modprobe sg`. | `internal/tape/ltfs` `TestContainerWithoutTheDevice` (case "no module") |
| A host that does not notice a drive switched on later is asked to rescan with `echo "- - -"`. | Not testable here: host kernel advice; not covered by `docs/hardware-runs.md` or `make test-hw` |

### The page Drives

| Decision | Proved by |
| --- | --- |
| Drives is an entry of the menu between Jobs and Settings; Settings has nothing of it and begins with Notifications (owner, 2026-12-30). | `internal/web` `TestDrivesIsInTheMenu` |
| Two columns, "Drives and computers" and "Configuration", which begins at the top; in a narrow window it is below, with a link that leads to it (owner, 2026-12-31). | `test/browser` `TestTheColumnsOfDrives`; `internal/web/pages/settings` `TestDrivesPage` |
| The number next to Drives counts computers that can be accepted, drives with an active TapeAlert flag and new drives without a decision; a drive counts once. | `internal/web` `TestTheNumberNextToDrives`; `internal/tape/drives` `TestWhichDriveNeedsSomebody` |
| A revoked token, a computer that was accepted, a cleaning at work, "Later", and a drive that is gone and gets no jobs do not count. | `internal/web` `TestTheNumberNextToDrives`; `internal/tape/drives` `TestWhichDriveNeedsSomebody` |
| The number is on every page, changes by itself, follows what the page shows, and a screen reader hears what it means. | `test/browser` `TestDriveBadge`; `internal/web` `TestTheNumberNextToDrives`, `TestPagesStayCurrent` |
| The old addresses lead to the new ones, with the same query. | `internal/web` `TestOldAddressesLeadToDrives` |

### A tape that no job needs

| Decision | Proved by |
| --- | --- |
| It is off at first: then no tape comes out by itself and no page, not even Notifications, speaks of it. | `internal/tape/ejecting` `TestNothingComesOutWithoutTheSetting`; `internal/web/pages/settings` `TestRuleForEjectedTapes` |
| When on, a tape that no job needed for the set time is ejected, and tapeshelf says which one is out. | `internal/tape/ejecting` `TestATapeThatNobodyNeeds`; `test/e2e` `TestATapeThatNoJobNeeds` |
| The time is 30 minutes when switched on, 5 minutes to a day; `TAPESHELF_EJECT_AFTER_MINUTES`, 0 is off. | `internal/web/pages/settings` `TestEjectForm`, `TestEjectFormFromCompose`; `internal/config` `TestMalformedValuesNameTheVariableAndHideTheValue` |
| The time starts anew at insert, after each job, a restart of tapeshelf or the drive, and a change of the setting. | `internal/tape/ejecting` `TestARestart`, `TestJobsThatComeAndGo`, `TestADriveThatWasAwayOrGetsNoJobs`, `TestKeeping` |
| A tape is needed by a job that runs, keeps or waits in the drive, names the tape, could start there, or wants a blank one. | `internal/job` `TestWhoNeedsTheTapeInADrive` |
| A scheduled job counts only if it begins within 24 hours after the tape would come out. | `internal/job` `TestWhoNeedsTheTapeInADrive` (cases "soon", "later"); `internal/tape/ejecting` `TestJobsThatComeAndGo` |
| The second copy of a snapshot does not keep the tape of the first in; each tape gets its own message. | `test/e2e` `TestSecondChainAndATapeThatNoJobNeeds` |
| A check or copy that is only due, and not queued, does not keep the tape in. | `internal/tape/ejecting` `TestDueWorkDoesNotKeepATape` (cases "check", "copy") |
| Right before ejecting, jobs and setting are read again; a job added then keeps the tape or asks for it. | `internal/tape/ejecting` `TestAJobIsAddedBeforeTheDecision`, `TestAJobIsAddedAfterTheDecision`, `TestTheSettingChangesInTheLastMoment` |
| Overview, Jobs, "Insert a tape" and Drives say when the tape comes out, with "Keep it in". | `internal/web/pages/jobs` `TestLeaves` (golden `drives-leaving`), `TestInsertTapeLeaves`; `internal/web/pages/overview` `TestTapeLeaves`; `internal/web/pages/settings` `TestTapeLeaves` |
| "Keep it in" lasts until a person or a job ejects it, also after jobs and a restart; switching the setting off forgets it. | `internal/tape/ejecting` `TestKeeping` |
| A tape the drive does not give out is told once, shown on the pages, and never tried again with that tape. | `internal/tape/ejecting` `TestATapeThatTheDriveDoesNotGiveOut`; `internal/app` `TestTellingWhatIsOut` |
| A drive that is switched off or has no role is left alone. | `internal/tape/ejecting` `TestADriveThatWasAwayOrGetsNoJobs` |
| Nothing is ejected before the setup has ended. | `internal/tape/ejecting` `TestNothingComesOutDuringTheSetup` |

### A computer that nothing needs

| Decision | Proved by |
| --- | --- |
| Only a setting of the computer itself allows it; without it, the card has one line with a link, and nothing asks the computer. | `internal/web/pages/settings` `TestSwitchingAComputerOff`; `internal/tape/switchoff` `TestNeverSwitchedOff` (case "it does not allow it"); `internal/tape/remote` `TestPowerOff` |
| "Switch off" asks first and says how many jobs then wait; it works while jobs only wait, and not while one works there. | `internal/web/pages/settings` `TestSwitchingAComputerOff`; `internal/api` `TestPowerOffComputer`; `test/browser` `TestSwitchAComputerOff` |
| By itself it is never switched off at first; the time is 0 or from 10 minutes to a day. | `internal/tape/switchoff` `TestNeverSwitchedOff` (case "by default"); `internal/config` `TestMalformedValuesNameTheVariableAndHideTheValue` |
| A job that keeps a drive there or could begin in one keeps it on, whatever it waits for; one for another drive only does not. | `internal/job` `TestWhoNeedsAComputer`; `internal/tape/switchoff` `TestReasonsToStayOn`, `TestNoReasonsToStayOn` |
| A job with a time counts from 12 hours before, a scan while it runs and from one hour before. | `internal/tape/switchoff` `TestReasonsToStayOn`, `TestNoReasonsToStayOn` |
| The minutes begin when it connects, and again after a job, a change of the tape, a use of the drive or its page, and a change of the setting. | `internal/tape/switchoff` `TestReasonsToStayOn`, `TestAPersonHasTime` |
| A tape in the drive that is not mounted is no reason to stay on. | `internal/tape/switchoff` `TestNoReasonsToStayOn`; `test/e2e` `TestAComputerIsSwitchedOff` |
| The computer refuses while something uses a drive or its spool has files that are not on tape; the page says why, and the minutes begin again. | `internal/tape/remote` `TestPowerOff`, `TestSpoolKeepsTheComputerOn`; `internal/tape/switchoff` `TestTheComputerRefuses` |
| If it is still on after five minutes, it works as before and the card says why; by itself it is not tried again until something has used it. | `internal/tape/remote` `TestPowerOff`; `internal/tape/switchoff` `TestStillOnAfterwards` |
| Pages and messages say "switched off by tapeshelf" with the time, no message comes because of that, and a later job asks to switch it on. | `test/e2e` `TestAComputerIsSwitchedOff`; `internal/tape/remote` `TestTheHubSwitchesOff` |
| Nothing happens by itself before the setup has ended. | `internal/tape/switchoff` `TestNeverSwitchedOff` (case "during the setup") |

### Two drives at work

| Decision | Proved by |
| --- | --- |
| A second drive gets jobs only after somebody keeps both; until then it is new and has no role. | `internal/tape/drives` `TestLaterDriveIsNew`; `internal/tape/drives` `TestAddSetRoleAndDismiss` (case "Later, and then yes after all") |
| Any generation from LTO-5 on can be the first or the second drive; an older one is no choice. | `internal/tape/drives` `TestTheFirstScanChoosesOnlyASingleDrive` (LTO-4 next to HU1); `test/e2e` `TestTwoGenerations` (LTO-5 next to LTO-8) |
| Nothing about two drives changes anything for a household with one drive. | Not testable here: a statement of intent; the single-drive tests of `internal/job` run unchanged |
| An added newer drive gets all jobs and the older one finishes volumes; an added older drive only finishes. | `internal/tape/drives` `TestAddSetRoleAndDismiss` (cases "a newer drive", "an older drive") |
| Two drives of the same generation both get everything. | `test/e2e` `TestTheNextTapeIsInTheOtherDrive` (`wantDrives` "DRIVE1 idle all", "NEW idle all") |
| A role that somebody has chosen stays when a drive is added, and every role can be changed. | `internal/tape/drives` `TestAddSetRoleAndDismiss` (case "a role of the user") |
| The four roles allow exactly the work in the table: all, new_volumes, finish_volumes, read_only. | `internal/tape/drives` `TestWhatTheRolesAllow`; `internal/job` `TestRoleOfADrive` |
| new_volumes adds to open volumes only on tapes that no other adding drive can write. | `internal/tape/drives` `TestWhoAddsToOpenVolumes` |
| Copies of old tapes go to the drive that finishes open volumes, before the others. | `internal/job` `TestWhichDrivesGetAJobForBoth` (case "the old one writes"); `internal/collection/copying` `TestTheDriveOfACopyMayOnlyRead` (case "in the queue") |
| A new role counts for the next job; a job that has begun to write keeps its drive and ends by the old role. | `test/e2e` `TestTheNextTapeIsInTheOtherDrive`; `internal/job` `TestJobsAfterAChangeOfRoles` (case "it has begun") |
| A waiting job that has written nothing follows new roles at once: a role change, an added drive, a plan for a newer generation. | `internal/job` `TestJobsAfterAChangeOfRoles`; `test/e2e` `TestNewRolesMoveAWaitingJob`; `test/e2e` `TestThePlanMovesAWaitingJob` |
| If its drive may no longer do it, the job gives the drive back and asks for its tape in the new drive, with that generation. | `test/e2e` `TestNewRolesMoveAWaitingJob` (`wantBlankIn` checks drive and generation); `internal/job` `TestJobsAfterAChangeOfRoles` (case "a blank tape") |
| A job that gives its drive back returns to its old place in the queue. | `internal/job` `TestAJobKeepsItsPlaceInTheQueue` |
| If no role allows the job any more, it stays in the queue. | `internal/job` `TestChooseAgain` (case "no drive"); `internal/collection/copying` `TestNoDriveMayMakeTheCopy` |
| If its drive still may do it, the job keeps the drive; if an open volume can take its files, it asks for that tape instead of a blank one. | `internal/job` `TestJobsAfterAChangeOfRoles` (case "something else"); open volume: `test/e2e` `TestNewRolesOpenAVolumeForAWaitingJob` |
| The same goes for a skipped job, a job that waits without a drive, and a two-drive copy whose pair no longer works. | `internal/job` `TestJobsAfterAChangeOfRoles` (case "it was skipped"); `test/e2e` `TestNewRolesMoveAWaitingJob` (the snapshot chain); pair: `internal/job` `TestAPairWaitsAndTheRolesChange` |
| A copy or rebuild stays in a drive that makes copies, even without new volumes, and moves only if that drive may only read. | `internal/job` `TestAJobLeavesItsDrive` (cases "a copy stays with the generation of the original", "unless the drive only reads"); `internal/collection/copying` `TestTheDriveOfACopyMayOnlyRead` |
| Copies, rebuilds and moves choose a drive when added and again on a role change; nothing is read for a tape no drive may write. | `internal/job` `TestChooseAgain`; `internal/collection/copying` `TestNoDriveMayMakeTheCopy` (`StartedAt` stays nil) |
| A paused job follows the new roles when resumed; one at work when its step ends, unless it has begun to write. | `internal/job` `TestTheRoleOfAJobThatStays`; `internal/collection/copying` `TestTheDriveOfACopyMayOnlyRead` (cases "it is paused", "it is at work", "it has begun to write") |
| If no role allows a job, or its only drive is not connected, Jobs says so next to the job and what would help. | `test/e2e` `TestARoleMovesACopy` (`Blocked` on `/jobs`); `internal/job` `TestAnotherDriveForACopy` ("HU1, which is not connected") |
| A drive that is not connected changes nothing by itself; the job waits until a role or "Use this drive instead" changes. | `internal/job` `TestAnotherDriveForACopy` |
| Overview has a banner for a new drive, linking to the plan of its generation and to its card on the page Drives, with "Later". No drive is replaced there. | `internal/web/pages/overview` `TestNewDrives`; `internal/web` `TestADriveIsReplacedOnlyWhereItsTapesAreNamed`; `internal/app` `TestNewDrives`; `test/e2e` `TestThePagesAboutANewDrive` |
| The page Drives offers both choices and says before the click which tapes the drive can write, only read, or not read. | `internal/web/pages/settings` `TestWhatAnotherDriveCanDo`; `internal/web/pages/settings` `TestDriveButtons` |
| The role menu appears once a second drive has jobs, or when the only drive has a role other than all. | `internal/web/pages/settings` `TestRoles` |
| Below the drives each role is explained, and each drive says which queued jobs it can run. | `internal/web/pages/settings` `TestRoles`; `internal/app` `TestDriveWork` |
| The page warns if no drive begins new volumes, an open tape gets nothing though a drive could write it, or no drive may run a queued job. | `internal/web/pages/settings` `TestWarningsAboutRoles`; `internal/app` `TestDriveWork` |
| The pages for a second drive are shown by the real program from the start; nothing hides them (owner, 2026-12-21). | `test/e2e` `TestThePagesAboutANewDrive` (banner on `/`, "Keep both drives" on `/drives`) |
| There is one queue with one order, and a free drive gets jobs in that order. | `internal/job` `TestNextJobOfADrive`; `internal/job` `TestWhichDriveGetsWhichJob` |
| A job only gets a drive whose role allows it and that can write, or for reading read, the generation of its tape. | `internal/job` `TestNoDriveGetsATapeThatItCannotUse` |
| A job waits for the drive that can use its tape, also if that is switched off, and the jobs behind it go on. | `internal/job` `TestWhichDriveGetsWhichJob` (cases "a newer tape waits for the new one", "and the jobs behind it go on", "also if that is switched off") |
| The API says for each job which drives can run it. | `internal/job` `TestWhichDrivesCanRunAJob`; `test/e2e` `TestARoleMovesACopy` (`Drives` of the job) |
| Of free drives, a job gets the one with its tape or a blank; a blank in the old drive is used only while it begins new volumes. | `internal/job` `TestWhichDriveGetsWhichJob` (cases "the tape is in the other one", "a blank one is in the other one", "also with an old blank tape", "which is used if the old drive writes everything") |
| Otherwise it gets an empty drive, then one whose tape no other job wants, then any. | `internal/job` `TestWhichDriveGetsWhichJob` (cases "the tape of the next job stays in", "a tape that a job wants is left alone") |
| With a choice left, a reading job takes the drive that begins no new volumes, then the older one; a new volume takes the newest. | `internal/job` `TestWhichDriveGetsWhichJob` (cases "the old one reads", "the reader reads", "the newest one writes") |
| A job whose only tape another job holds is passed over, so two jobs never ask for the same tape. | `internal/job` `TestWhichDriveGetsWhichJob` (cases "two jobs for one tape", "somebody has to bring the tape first") |
| Two jobs that write to the same collection cannot be in the queue at the same time. | `internal/collection/archiving` `TestDescribe` ("a second job for the collection") |
| If no drive with a fitting role can use the tape, the role alone decides and the job gets the drive. | `internal/job` `TestWhichDriveGetsWhichJob` (case "a tape that nobody can read"); `internal/job` `TestWhichDrivesCanRunAJob` |
| If no role allows a job, it stays in the queue until somebody changes one. | `internal/job` `TestWhichDriveGetsWhichJob` (case "nobody may add"); `test/e2e` `TestARoleMovesACopy` |
| A job that waits for a tape keeps its drive, and the other drive goes on with the queue. | `internal/job` `TestWhichDriveGetsWhichJob` (case "it waits, and the other drive works") |
| If its tape or a blank goes into the other drive, which is free and can use it, the job goes on there. | `internal/job` `TestWhichDriveGetsWhichJob` (cases "its tape is in the other drive", "not if the other one cannot use it", "nor if the other one is at work"); `test/e2e` `TestTheNextTapeIsInTheOtherDrive` |
| A job over several tapes keeps its drive while that can use the next; the next blank can go into either drive. | `test/e2e` `TestTheNextTapeIsInTheOtherDrive`; `internal/job` `TestAJobLeavesItsDrive` (case "it goes on with its volume") |
| A job that needs another drive for its next part leaves its drive and goes back into the queue. | `internal/job` `TestAJobLeavesItsDrive` (cases "a new volume begins", "a tape for the other one comes next"); `internal/job` `TestWhichDriveGetsWhichJob` (case "a restore from two generations"); queue place: `internal/job` `TestAJobKeepsItsPlaceInTheQueue` (case "the next part needs the other drive") |
| A restore reads everything that one drive can read before it goes to the other one. | `internal/job` `TestAJobLeavesItsDrive` (case "there is still one that it can read"); `test/e2e` `TestTwoGenerations` (the restore) |
| A job whose drive is gone waits for it, and goes on in the other drive with its tape or a replacement, as after a power cut. | `internal/job` `TestWhichDriveGetsWhichJob` (cases "its drive is gone", "and the tape is in the other one"); `test/e2e` `TestTheNextTapeIsInTheOtherDrive`; `internal/job` `TestAnotherDriveForACopy` |
| A drive check reads the index and 20 files spread over a tape and compares them with the catalog. | `internal/library/checking/drivecheck` `TestSpread`; `test/e2e` `TestCanTheNewDriveReadTheOldTapes` ("T002 20/0") |
| A drive check is for all tapes that count, that the drive did not write and whose generation it reads, or for named ones. | `test/e2e` `TestCanTheNewDriveReadTheOldTapes` (named and all); which tapes: `internal/library/checking/drivecheck` `TestWhichTapesADriveChecks` |
| The check takes its tapes in any order, other jobs use the drive while it waits, it can be cancelled, and the next one has only what is left. | `test/e2e` `TestCanTheNewDriveReadTheOldTapes` |
| The check ejects each tape when it is done with it. | `test/e2e` `TestCanTheNewDriveReadTheOldTapes` (`wantEmpty`, also after the last tape) |
| Of a file over 1 GB only the first gigabyte is read, and nothing is compared. | `internal/library/checking/drivecheck` `TestALargeFileIsReadInPart` |
| After three files that cannot be read, the check goes on with the next tape. | `test/e2e` `TestCanTheNewDriveReadTheOldTapes` ("T001 3/3") |
| A tape that the drive cannot read keeps its state; the job ends with a warning that names such tapes. | `test/e2e` `TestCanTheNewDriveReadTheOldTapes` ("This drive cannot read T001, T004 well.", no tape `check_due` or `damaged`, "not all readable" in the list "Done") |

### A copy with two drives

| Decision | Proved by |
| --- | --- |
| One drive reads the original while the other writes the copy: no change of tapes and nothing in `/staging`. | `internal/collection/copying` `TestCopyWithTwoDrives` |
| The same files, the same check of the original and the same reading back as a copy with one drive. | `internal/collection/copying` `TestCopyWithTwoDrives` |
| The reader may have any role, also `read_only`; the writer needs a role for copies and must write the copy's tape (blank with room, or begun). | `internal/tape/drives` `TestWhichDrivesCanCopyTogether` |
| With a choice, the tapes already inside decide, then the drive that finishes open volumes writes. | `internal/job` `TestWhichDrivesGetAJobForBoth` (cases "the original is inside", "a blank tape is inside", "the old one writes") |
| After that, the newest drive writes the copy. | `internal/collection/relay` `TestWhichDriveWritesTheCopy`; `internal/job` `TestWhichDrivesGetAJobForBoth` (cases "the newer one writes", "of two that can write") |
| A copy is planned for two drives whenever such a pair exists, and is then not refused for too little room in `/staging`. | `internal/collection/copying` `TestAutomaticWithTwoDrives` |
| Both drives free: the job takes both at once and copies straight from tape to tape. | `internal/job` `TestWhichDrivesGetAJobForBoth` (case "both are free"); `internal/collection/copying` `TestCopyWithTwoDrives` |
| One drive busy or switched off: the job does not wait, and goes through `/staging` with the free drive if it can and there is room. | `internal/collection/copying` `TestTheOtherDriveWorks` (room 1e15); `internal/job` `TestWhichDrivesGetAJobForBoth` (cases "one is busy", "one is switched off") |
| A copy that has gone through `/staging` stays on that way to its end, also when the other drive is free later. | `internal/collection/copying` `TestTheOtherDriveWorks` (room 1e15) |
| Without a second drive and without room in `/staging`, the copy is passed over, keeps its place and starts when both drives are free. | `internal/collection/copying` `TestTheOtherDriveWorks` (room 0); `internal/job` `TestWhichDrivesGetAJobForBoth` (case "one is busy, and it cannot go on alone") |
| A copy that was added before the second drive goes through `/staging`. | `internal/collection/copying` `TestACopyFromBeforeTheSecondDrive` |
| A job gets two drives in one step or none, and nobody who has a drive waits for another one. | `internal/job` `TestNoTwoJobsWaitForEachOther` |
| When one drive disappears, the job keeps the other one for at most five minutes. | `internal/job` `TestOneOfTwoDrivesIsGone`, `TestOneOfTwoDrivesIsGoneMeanwhile` |
| The job asks for both tapes at once, names the drive for each, keeps no drive meanwhile, and the queue goes on. | `internal/collection/copying` `TestAsksForBothTapes`; `internal/app` `TestTellingAboutBothTapes` |
| It starts when both tapes are in and both drives are free, also with the tapes the other way round. | `internal/job` `TestWhichDrivesGetAJobForBoth` (cases "both are there", "also the other way round") |
| A wrong tape is ejected, and only the missing tape is asked for again; the blank one is not touched before. | `internal/collection/copying` `TestAsksForBothTapes`, `TestAWrongOriginal` |
| A blank tape that is not blank gets the usual erase question, and the job keeps both drives until the answer. | `internal/job` `TestWhichDrivesGetAJobForBoth` (case "it has asked something"), `TestOneOfTwoDrivesIsGoneMeanwhile` (case "asks") |
| Pause stops after the current file and keeps both drives with their tapes. | `internal/job` `TestTheUserActsOnAJobWithTwoDrives` (case "pause"); `internal/collection/copying` `TestPauseAndCancelWithTwoDrives` |
| Skip gives both drives back; the job goes on when both are free and the tapes are there. | `internal/job` `TestTheUserActsOnAJobWithTwoDrives` (case "skip") |
| Cancel gives both drives back; nothing on the copy counts, and the next job for that copy goes on with its tape. | `internal/job` `TestTheUserActsOnAJobWithTwoDrives` (case "cancel"); `internal/collection/copying` `TestCancel` (one drive) |
| Each file is compared on arrival, enters the catalog after the next sync, and counts only after it was read back. | `internal/collection/copying` `TestPowerCutWithTwoDrives`, `TestUnreadableOriginalWithTwoDrives` |
| After a power cut, the job finds what is on the copy and reads the original from the first missing file; nothing is written twice. | `internal/collection/copying` `TestPowerCutWithTwoDrives`, `TestTwoPowerCuts` |
| If the copy has no end of data, the job begins another one and reads the original from its beginning. | `internal/collection/copying` `TestTheCopyLosesItsEndWithTwoDrives` |
| An unreadable file on the original ends the writing and fails the job; the begun copy does not count, keeps its number, and the next job continues it. | `internal/collection/copying` `TestUnreadableOriginalWithTwoDrives` |
| The original is still read to its end, so that the problem lists every unreadable file. | `internal/collection/copying` `TestEverythingUnreadableIsListedWithTwoDrives` |
| A reader slower than the writer sends the files through the buffer in `/staging`, as for a slow folder. | `internal/collection/copying` `TestSlowSecondDrive` |
| Files are copied in their order on the original, so it is read from beginning to end. | `internal/collection/copying` `TestCopyWithTwoDrives` |
| A drive that is back within five minutes lets the job go on by itself. | `internal/collection/copying` `TestADriveIsGoneForAMoment`; `internal/job` `TestOneOfTwoDrivesIsGone` (case "for 1m0s") |
| A drive that stays away: the job gives the other one back, waits for both and names the missing drive; also while asking or just resumed. | `internal/job` `TestOneOfTwoDrivesIsGone`, `TestOneOfTwoDrivesIsGoneMeanwhile`; `internal/collection/copying` `TestTheSecondDriveStaysAway` |
| With the original in the remaining capable drive, the job reads what the copy lacks after five minutes, through `/staging` if there is room, and keeps what is on the copy. | `internal/collection/copying` `TestTheSecondDriveStaysAway`, `TestTheFirstDriveStaysAway` |
| Another drive can take the place of a broken one of the pair. | `internal/job` `TestAnotherDriveTakesThePlaceOfTwo` |
| A new tape of no use is given up, and everything is read again from the original, with both tapes. | `internal/collection/copying` `TestBadCopyTapeWithTwoDrives` |
| When everything is on the copy, the reading drive is free for other jobs, and the copy is read back in the writing drive. | `internal/collection/copying` `TestCopyWithTwoDrives`; `internal/job` `TestAJobUsesTwoDrives` |
| The original stays in its drive until the job ends; after that the rule for idle tapes decides about both tapes. | `internal/collection/copying` `TestCopyWithTwoDrives` (the original is not ejected); `internal/job` `TestWhoNeedsTheTapeInADrive` (cases "the original of a copy that is read back", "while the copy is paused", "while it reads both") |

### Another drive takes over

| Decision | Proved by |
| --- | --- |
| The page Drives and the setup's Drive page offer "Use this drive instead", and Overview leads to it, in the real program from the start. | `test/e2e` `TestAnotherDriveTakesOver`; `internal/web/pages/setup` `TestWhereToLookForADrive`; `internal/app` `TestNewDrives`; `internal/web/pages/overview` `TestNewDrives` |
| Before the click, the page says which tapes the new drive writes, only reads, cannot read, and which are closed. | `internal/web/pages/settings` `TestWhatAnotherDriveCanDo`; `internal/api` `TestAnotherDrive` (dry run) |
| A click is always needed: a drive that is gone is not replaced by itself, and its jobs wait without loss. | `test/e2e` `TestAnotherDriveTakesOver` ("before anybody has chosen") |
| A new instance gives the jobs to its first drive if it is the only one; with two from the start, none gets jobs. | `internal/tape/drives` `TestFirstDriveIsIdleAfterStartUp`, `TestTheFirstScanChoosesOnlyASingleDrive` |
| The replaced drive stays in the list with its history and gets no jobs, also when back, until it is chosen again. | `internal/tape/drives` `TestChoose`; `test/e2e` `TestAnotherDriveTakesOver` |
| A drive that is not connected, or that tapeshelf cannot use, cannot be chosen. | `internal/tape/drives` `TestChoose`, `TestTheFirstScanChoosesOnlyASingleDrive` |
| The serial number decides: the same drive under another port or device name goes on by itself. | `internal/tape/drives` `TestDriveComesBackUnderAnotherName`, `TestChoose` |
| The change happens all at once or not at all, and the same click again changes nothing. | `internal/tape/drives` `TestChoose`; `internal/api` `TestAnotherDrive` |
| A job in the queue or planned for later runs on the new drive when it is its turn. | `internal/job` `TestAnotherDriveTakesOver` (jobs "queued", "last") |
| While a job works on the old drive, the click is refused and names the job. | `internal/job` `TestAnotherDriveTakesOver` (case "works"); `internal/api` `TestAnotherDrive` |
| A job waiting for a tape, a blank tape or the drive moves over and looks anew at what it needs. | `internal/job` `TestAnotherDriveTakesOver` (case "tape", and the skipped job waiting for a blank tape) |
| A job in the middle of writing continues as after a power cut, on its tape or on another if the new drive cannot write it. | `internal/collection/archiving` `TestTheDriveBreaks`; `test/e2e` `TestAnotherDriveTakesOver` |
| A question about the tape in the old drive is withdrawn. | `internal/job` `TestAnotherDriveTakesOver` (case "asks") |
| A question about cleaning the old drive is withdrawn too. | `internal/tape/cleaning` `TestAnotherDriveTakesOverACleaning` |
| A job stopped because the old drive was gone again and again goes on by itself. | `internal/job` `TestAnotherDriveTakesOver` (job "gone") |
| A job stopped for another reason keeps its question, and the answer is carried out with the new drive. | `internal/job` `TestAnotherDriveTakesOver` (job "full") |
| A paused job stays paused and goes on with the new drive. | `internal/job` `TestAnotherDriveTakesOver` (case "paused") |
| A job waiting for files on the NAS keeps waiting and trying as before. | `internal/job` `TestAnotherDriveTakesOver` (case "source") |
| A job that tests, cleans or checks tapes in the old drive is cancelled. | `internal/job` `TestAnotherDriveTakesOver` (job "only HU1") |
| A tape stuck in the old drive can be marked damaged or lost; its job goes on with another tape. | `internal/collection/archiving` `TestTheDriveBreaks` (case "the tape does not come out") |
| A restore of a lost tape reads its files from another copy. | `internal/collection/restoring` `TestLostWhileTheJobWaits` |
| "Lost" can be undone, and "damaged" ends with a good check. | `internal/library` `TestConditions` (action "find"), `TestResultsOfChecks` |
| Open tapes that the new drive can only read are closed for good; files not read back wait for a new tape. | `internal/library` `TestAnotherDriveTakesOver` (LTO-7); `internal/collection/archiving` `TestTheDriveBreaks` (case "a newer one that only reads it") |
| Open tapes that the new drive cannot read stay open, and the page says only another drive can read them. | `internal/library` `TestAnotherDriveTakesOver` (LTO-8); `internal/web/pages/settings` `TestWhatAnotherDriveCanDo` (case "newer") |
| If the old drive is chosen again, it adds to those unreadable open tapes as before. | `test/e2e` `TestTheOldDriveIsChosenAgain` |
| New tapes are of the new drive's generation, plans use its capacity, and queued jobs get new plans at once. | `internal/collection/archiving` `TestTheDriveBreaks`; `internal/collection/copying` `TestNewDriveWithSmallTapes`, `TestPlansForTheNewDrive` |
| The count of blank tapes is forgotten if the new drive cannot write the old generation. | `internal/library` `TestAnotherDriveTakesOver`, `TestTheFirstDriveKeepsTheBlankTapes` |
| A check of a tape that only the old drive reads stays due but cannot be added; pages and the message say so. | `internal/api` `TestCheckWithoutTheOldDrive`; `internal/web/pages/files` `TestNoDriveCanCheck`; `internal/app` `TestTellingWhatIsDue` |
| A restore reads a tape the new drive can read, even a farther one; the page warns, and a selection only on unreadable tapes is refused. | `internal/collection/restoring` `TestPlanWithoutTheOldDrive`; `internal/web/pages/files` `TestPlan` |
| An unfinished copy is not closed by the change. | `internal/library` `TestAnotherDriveTakesOver` (LTO-7 closes T002, not the copy T101) |

## Demo mode

| Decision | Proved by |
| --- | --- |
| `TAPESHELF_DEMO=1` serves every screen with sample data; each mockup has its page or a reason. | `internal/web/demo` `TestEveryScreenHasItsPage`, `TestScreensFollowTheDesign` |
| The time of the demo is always Dec 18, 2026, 21:24. | `internal/web/demo` `TestJobs` (golden `test/golden/demo/jobs.html`) |
| Everyday at `/demo/everyday/` is a library after one year, with job #57 writing to T008. | `internal/web/demo` `TestJobs`; `internal/app/fixture` `TestTotals` |
| Fresh install: the setup is done and job #1 writes the first tape, which stops too often without `/staging`. | `internal/web/pages/overview` `TestPage` (golden `test/golden/pages/overview/page-fresh-install.html`); `internal/app/fixture` `TestTheFirstDayEnds` |
| Migration is Everyday with a second LTO-7 drive and the plan to move collections to T012 to T015. | `internal/app/fixture` `TestMigrationPlan`, `TestTotals` |
| In Migration, the pages about one moved collection are an example from weeks later, and say so. | `internal/web/pages/migration` `TestPages` (golden `test/golden/pages/migration/page-move.html`) |
| Another computer and Computer off are Everyday with its drive in workshop, connected or switched off, with the same numbers. | `internal/app/fixture` `TestDriveOnAnotherComputer`, `TestTotals` |
| Chain on 3 tapes is Everyday with a chain on T009, T010 and T011. | `internal/app/fixture` `TestSnapshots` |
| Every page says "Demo data" and that everything is made up, and links to the other scenarios. | `internal/web/demo` `TestEveryLinkStaysInItsScenario`, `TestJobs` (golden `test/golden/demo/jobs.html`) |
| The scenario is part of the address; an address without one leads to Everyday. | `internal/web/demo` `TestOtherAddresses` (case "GET /") |
| Nothing real is touched: no catalog, drive, file or share; the data directory is neither read nor written. | `cmd/tapeshelf` `TestDemoModeTouchesNothing` |
| Pressing the buttons and sending the forms, also with a large file, starts no program and leaves no file anywhere. | `cmd/tapeshelf` `TestDemoModeLeavesNoTrace`; `test/image` `TestDemoImage` |
| Demo mode takes no large or slow form and no long address, and limits what it sends. | `internal/web/demo` `TestLimitedReadsNoLargeRequest`, `TestLimitedDoesNotWaitForASlowForm`, `TestLimitedStopsWhenTheTrafficIsUsedUp` |
| One address may send 1,200 requests at once to the public demo and then 600 an hour, which is enough for a whole visit. | `internal/web/demo` `TestOneAddressMayNotAskWithoutEnd`, `TestWhatOneAddressIs`, `TestAFloodOfAddresses`; `cmd/tapeshelf` `TestTheConfigurationForFly`; `test/browser` `TestNoPageHasAProblemOnLoad` |
| Demo mode compresses its texts and counts what a visitor gets, never less; a stream of events arrives at once. | `internal/web/demo` `TestTextsAreCompressed`, `TestTheCountIsWhatLeaves`, `TestAStreamArrivesAtOnce` |
| `/robots.txt` of demo mode asks all robots to stay away, under every host name. | `internal/web/demo` `TestRobotsAreAskedToStayAway`; `cmd/tapeshelf` `TestTheConfigurationForFly` |
| The public demo closes after 100 GB in a calendar month and says when it is back; the count survives a stop and a crash, and without a count it is closed. | `internal/web/demo` `TestTheDemoClosesUntilTheMonthEnds`, `TestTheCountSurvivesAStop`, `TestACrashLosesNothing`, `TestADamagedFileCountsAsUsedUp`, `TestTheDemoIsClosedWhileTheCountCannotBeWritten`; `test/image` `TestDemoImage` |
| The pages of the demo have no event stream, except with `TAPESHELF_DEV`. | `internal/web/demo` `TestNoPageStaysConnected` |
| `fly.toml` starts the public demo, which opens only under its own names. | `cmd/tapeshelf` `TestTheConfigurationForFly` |
| Demo mode sends no notification. | `cmd/tapeshelf` `TestDemoModeSendsNoNotification` |
| A button answers "This is demo data, so nothing happens." | `cmd/tapeshelf` `TestDemoModeTouchesNothing`; `internal/web/demo` `TestEveryLinkStaysInItsScenario` |
| The previews of photos are real photos under CC0, small, without metadata, each in the season of its month, and named in a list of credits; the covers of the summaries are drawn. | `internal/app/fixture` `TestEveryPreviewHasCredits`, `TestPreviewPictures`, `TestPreview` |
| The API is off and says so; `/healthz` works. | `internal/web/demo` `TestOtherAddresses`; `cmd/tapeshelf` `TestDemoModeTouchesNothing` |
| Sign-in and the check of host names work as always, but only from environment variables; there are no API tokens. | `cmd/tapeshelf` `TestDemoModeHasTheSameGate`; `internal/web/demo` `TestNobodyGetsInWithoutAccess` |
| Only the variable turns demo mode on, and a process serves either demo or real data, never both. | `cmd/tapeshelf` `TestDemoModeNeedsTheVariable`, `TestDemoModeTouchesNothing` |

## Setup and first day

| Decision | Proved by |
| --- | --- |
| The setup has the steps Drive, Storage, Your data, Plan and First tape, and each step follows from what the user has done. | `internal/setup` `TestStepOf`; `internal/api` `TestTheStepsOfTheSetup` |
| The drive test is optional: it writes up to 2 GB to a blank tape, reads it back, reports both speeds and erases the tape. | `internal/tape/selftest` `TestADriveThatWorks` |
| No step of the setup erases a tape; only a job does, after somebody has typed ERASE. | `internal/web/pages/setup` `TestNothingErases`; `test/browser` `TestTheFirstTapeIsAUsedOne` |
| The page Drive shows no drive (with lines for `compose.yml` and a link for a drive in another computer), a gone one, a read-only one and a new one without a role; the user can go on without a drive. | `internal/web/pages/setup` `TestDriveChecks` (golden `drive-checks-none`, `drive-checks-gone`, `drive-checks-read-only`, `drive-checks-two`); `internal/web/pages/setup` `TestWhereToLookForADrive` |
| The test of each drive says which tape it takes and what it would do with the tape in the drive now. | `internal/web/pages/setup` `TestInspect`, `TestDriveTests` |
| "Start writing tape 1" works only with a blank tape in a drive; any other tape is named as the problem and left unchanged. | `internal/api` `TestTheSetupEndsWithTheFirstTape` (cases "without a tape", "with a write-protected tape of somebody else"); `internal/web/pages/setup` `TestNothingErases`, `TestFirstTape` |
| A used tape leads on: "Decide about this tape" starts the job, which asks on the same page, for exactly the tape in the drive; a tape that counts, a protected or an unusable one has no such button. | `internal/web/pages/setup` `TestFirstTapeWithData`; `internal/tape/blanktape` `TestTapesThatAreAskedAbout`, `TestTapesThatAreEjected` (`wantAsks`); `internal/api` `TestTheFirstTapeHasData`; `test/e2e` and `test/browser` `TestTheFirstTapeIsAUsedOne` |
| Once there is a job for tape 1, the page First tape says whether it looks, waits or writes. | `internal/web/pages/setup` `TestFirstTapeFollowsItsJob` |
| Both buttons end the setup and open Overview in its first-day state with a checklist (notifications, labels, blank tapes). | `test/e2e` `TestSetupUntilTheFirstTape`, `TestSkipTheFirstTape`; `internal/api` `TestTheStepsOfTheSetup` |
| Until the setup has ended, every other page leads to the step where it goes on; two tabs can be at different steps. | `internal/web` `TestRoutesDuringTheSetup`; `test/e2e` `TestSetupUntilTheFirstTape` (`wantStep`) |
| What the steps lead to already works; nothing on a setup page leads to a closed page. | `internal/web` `TestNothingInTheSetupIsClosed`; `internal/api` `TestWhatWorksDuringTheSetup` |
| During the setup the drive test is the only job that can write a tape; other jobs are refused with `setup_incomplete`. | `internal/api` `TestTheFirstTapeAfterTheSetup`; `test/e2e` `TestSetupUntilTheFirstTape` |
| While the catalog comes back from tapes, every setup step leads to the page Recovery. | `internal/web/pages/setup` `TestTheSetupLeadsToTheRecovery` |
| "Skip" always ends the setup: without a drive, a blank tape or a collection, with everything kept for later. | `internal/api` `TestTheStepsOfTheSetup`, `TestNothingToStart` |
| "Start writing tape 1" ends the setup only together with its job; a missing tape or a changed plan ends nothing; two clicks make one job. | `internal/api` `TestTheSetupEndsWithTheFirstTape`; `internal/setup` `TestEndWithAJob`, `TestEndIsRolledBack` |
| Tape 1 is for the first collection of the plan that gets a tape, else the first that has anything; one too large for a tape is refused with the reason. | `internal/api` `TestTheFirstTapeAfterTheSetup`, `TestNothingToStart` (case "with a snapshot that is larger than a tape"); `internal/web/pages/setup` `TestFirstTapeThatCannotBeWritten` |
| A collection whose folders no scan has seen is named on the page First tape with "Scan now". | `internal/web/pages/setup` `TestFirstTapeBeforeTheScan` |
| The setup ends once; afterwards its pages still work, and First tape offers its button only until a job for it exists. | `internal/web/pages/setup` `TestFirstTapeAfterTheSetup`; `internal/api` `TestTheFirstTapeAfterTheSetup` |
| An installation from before this rule has its setup behind it if it has a collection or a tape. | `internal/store` `TestOldCatalogsHaveTheSetupBehindThem` |
| The page Your data works while the first scan runs; sizes grow and say "so far". | `internal/web/pages/setup` `TestCollectionsDuringAScan`, `TestDataScan` |
| "Scan now" starts the first scan; a scan can include cloud mounts when asked. | `internal/web/pages/setup` `TestDataActions` |
| A collection card names the 100 largest folders and says how many more there are. | `internal/web/pages/collections` `TestQuickOfManyFolders` |
| Each collection card saves every change at once; a change of another field is kept, the same field is refused, showing what is stored and what was typed. | `internal/web/pages/collections` `TestQuickAfterSomebodyElse`; `internal/collection` `TestUpdatesAtTheSameTime` |
| One dialog chooses the folders of a collection, wherever somebody opens it, and no other page has a field for them. | `internal/web` `TestOneWayToChooseFolders`; `internal/web/pages/collections` `TestChooserDialog`; `internal/web/pages/setup` `TestDialogOverTheStep`, `TestGuessesLeadToTheDialog` |
| Each folder in the dialog's tree says to whom it belongs, or that it is left out or not scanned, and why it cannot be ticked. | `internal/web/pages/collections` `TestTreeNotes`; `test/browser` `TestTreeChoosesSeveral` |
| If the last scan could not read a folder, its line says when that was, and tells a share that did not answer or was not mounted from a missing right. | `internal/web/pages/collections` `TestUnreadFolders` |
| Then the dialog has "Scan now", which leaves it open with what is chosen. | `internal/web/pages/collections` `TestUnreadFolders`; `test/browser` `TestScanFromTheDialog` |
| Any number of folders can be ticked, with the mouse and with the keyboard. What is ticked stays in sight when its folder is closed or filtered away, and when a scan changes the page. | `test/browser` `TestChooseFourOfMany` |
| A ticked folder has everything in it; the folders inside cannot be unticked one by one, and pressing one says why. | `test/browser` `TestTreeChoosesSeveral`; `internal/collection` `TestFoldersInfoTogether` |
| All ticked folders are added, or none, and the dialog names the one that is refused. | `internal/collection` `TestAddFolders`; `internal/web/pages/collections` `TestAdd`, `TestCreateFails`; `test/browser` `TestAddFoldersToACollection` |
| The filter searches the open folders, "Tick all" ticks what is left, and a path leads to its folder. | `internal/web/pages/collections` `TestFindInTheTree`; `test/browser` `TestAddFoldersToACollection`, `TestYourData` |
| Name and kind of a new collection are suggested until somebody sets them. | `internal/collection` `TestFoldersInfoProposesAFreeName`; `internal/web/pages/collections` `TestNewCollectionKeepsWhatWasChosen` |
| A dialog without a collection has the guess and a new collection on top as cards, and the others as a short list of names. | `internal/web/pages/collections` `TestOnlyTheLikelyOnesAreOnTop`, `TestChosen` (goldens `chosen-*`) |
| Beside the tree the dialog says what is in the chosen folders and why a collection cannot have them. | `internal/web/pages/collections` `TestChosen` |
| A folder belongs to one collection: a folder of another must be removed there first, folders inside move, those inside a new outer one stay, none twice. | `internal/collection` `TestWhichFoldersCanBeAdded`, `TestFoldersAtTheSameTime`; `internal/web/pages/collections` `TestChosen` (cases "one-refused", "around") |
| What is left out stays out until put back, but a folder inside it can be added. | `internal/collection` `TestExclusions`; `internal/web/pages/collections` `TestTreeNotes` |
| The box "Always left out" has the patterns, a field to add one, and how much they left out at the last scan. | `internal/web/pages/setup` `TestDataPage` (golden files `data-page-*.html`); `internal/web/pages/collections` `TestPatternsBox` |
| The dialog says that a file on a cloud mount must be downloaded to go on tape. | `internal/web/pages/collections` `TestChosen` (case "cloud") |
| The number of tapes in the dialog is an estimate from sizes. | `internal/web/pages/collections` `TestAddsTo` |
| "Add" creates a suggested collection as shown, and "Undo" removes it again. | `internal/collection` `TestAcceptAndUndo`; `internal/web/pages/setup` `TestSuggestionsOnThePage` |
| "Add" and "Undo" need the scope `manage`, as a new collection does. | `internal/api` `TestSuggestions`, `TestScopesMatchTheDocument`; `cmd/tapeshelf` `TestRoutes` |
| Nobody has to decide about every folder; "Next" says how many are left. | `internal/web/pages/setup` `TestLeftOver` |
| Nothing is created, added or left out before somebody says so; where numbers say little, the page says that it is a guess. | `internal/collection` `TestSuggestions` (case "the numbers say little"); `internal/web/pages/collections` `TestSuggestionCard`; `test/browser` `TestSuggestions` |
| Suggestions come only from folder totals of the first three levels; the folder name never decides. | `internal/collection` `TestRulesIgnoreNames`, `TestFactsFarDown` |
| A suggested name that is taken gets another one, such as "Games 2". | `internal/collection` `TestSuggestionWithATakenName`, `TestSuggestions` (case "names that are taken") |
| Before the first scan has ended there are no suggestions, and the page says whether none ran or it was interrupted. | `internal/collection` `TestSuggestions` (case "nothing scanned"); `internal/web/pages/setup` `TestSuggestNote` |
| A later scan that does not end keeps the suggestions of the scan before. | `internal/scan` `TestUnfinishedScanKeepsSuggestions` |
| The first matching rule of the table decides about a folder; the covers of a database are no photos; everything else is an Archive with its reason. | `internal/collection` `TestRules` |
| Each folder directly in `/storage` is one suggestion with its name; for a folder that only wraps others, the folders in it are. | `internal/collection` `TestHomes`, `TestWhatOnlyWraps` |
| Backups of which new ones replace old ones are marked "Check this first". | `internal/collection` `TestRules`, `TestHomes`; `internal/web/pages/collections` `TestSuggestionCard` |
| A folder inside with 200 GB or more that clearly calls for another kind is a suggestion of its own, in any order; one to leave out has the button for it. | `internal/collection` `TestAFolderApart`, `TestAcceptEverything`; `internal/web/pages/collections` `TestSuggestionCard`; `internal/web/pages/setup` `TestSuggestionsOnThePage` |
| What is in a collection or left out does not count for the folder around it. | `internal/collection` `TestAFolderApart` |
| Suggestions that were accepted before the rules of 2026-12-23 are shown and can be undone. | `internal/collection` `TestAcceptedBefore` |
| Small folders of one kind share a collection or join an existing small one; nothing is hidden by a limit, and a Snapshot has at most 1 TB. | `internal/collection` `TestSuggestions`, `TestManyFolders`, `TestSnapshotsFitOnATape` |
| A path has one line, whole on hover and for screen readers, also on a phone; characters that no font has are shown as typed, and the stored path keeps them. | `internal/web/format` `TestPath`; `internal/web/pages/collections` `TestSuggestionCard`; `test/browser` `TestSuggestions` |
| Suggested settings fit the numbers (item depth, packs, volume start); everything else is default with one copy. | `internal/collection` `TestSuggestedSettings` |
| Nothing on a cloud mount is suggested. | `internal/collection` `TestNothingFromTheCloudIsSuggested` |
| Accepting creates exactly what was shown; if anything changed or a folder is gone nothing is created; two tabs make one collection. | `internal/collection` `TestAcceptAfterAChange`, `TestAcceptWhatIsNotThere`, `TestAcceptAndUndoAtOnce` |
| Undo is possible only while the collection has no tape and nobody changed settings, folders or the item choice; a scan does not count. | `internal/collection` `TestWhatStopsUndo` |
| The plan has collections with nothing on tape; those kept for later are listed apart and counted nowhere; one taken back goes last. | `internal/collection` `TestFirstArchive`; `internal/web/pages/setup` `TestLaterIsNotCounted` |
| The suggested order: Snapshots, Photos and Archives up to 1 TB smallest first, then other Archives largest first, empty ones last. | `internal/collection` `TestSuggest`; `internal/web/pages/setup` `TestTheApplicationSuggestsTheOrderOfTheMockup` |
| The suggested order follows sizes until the user moves a collection; then the user's order stays and new collections go last. | `internal/collection` `TestTheSuggestedOrderFollowsTheSizes`, `TestFirstChosen`, `TestFirstArchive` |
| A collection with a promised tape number has a fixed place first, and cannot be kept for later while its job runs. | `internal/collection` `TestThePlanKeepsNumbers`, `TestATapeBegins` |
| Tapes count from 1, each collection on a new tape, with 1,425 GB per LTO-5 tape. | `internal/web/pages/setup` `TestTheApplicationSuggestsTheOrderOfTheMockup`; `internal/web/pages/setup` `TestLaterIsNotCounted` |
| If two tabs change the plan at once, the second is refused and gets the new plan. | `internal/collection` `TestPlansAtTheSameTime`; `internal/web/pages/setup` `TestPlanActions` |
| Hours are at full drive speed for writing and reading back, plus calibration of new LTO-9 tapes. | `internal/app` `TestCalibratingTakesTime`, `TestPassed` |
| A collection below its threshold gets no tape and says how much more it needs; too-large items are named. | `internal/web/pages/setup` `TestPlanWaits`, `TestPlanItems`; `internal/collection` `TestPlanWithAFileLargerThanATape` |
| Without a drive that writes, the plan shows "–" for times. | `internal/web/pages/setup` `TestPlan` (golden `plan-no-drive`), `TestFirstTapeWithoutTimes` |
| To buy is what the whole plan lacks plus one spare; a plan that needs no tape needs no spare. | `internal/app` `TestTapesToBuy`; `internal/web/pages/setup` `TestTiles` |
| Every plan change counts at once; "Reset to our order" restores the suggested order with nothing kept for later. | `internal/collection` `TestFirstArchive` (after a reset) |
| The first day ends when the first tape is read back; a library with something on tape has no first day. | `internal/api` `TestOverviewAgrees`; `internal/api` `TestFirstDay` |
| The first day does not come back when that tape is lost, also after a recovery. | `internal/api` `TestTheFirstDayDoesNotComeBack`; `internal/recovery` `TestReadBackBeforeTheRecovery` |
| The first day shows the plan in order with tape numbers, and collections kept for later last with a button. | `internal/web/pages/overview` `TestFirstCollections` |
| "Hide this" closes only the card, for good, also after a restart. | `test/e2e` `TestSkipTheFirstTape`; `internal/api` `TestFirstDay`; `internal/web/pages/overview` `TestTextOfTheCard` |
| The card asks for what is missing (collection, drive, blank tape), leads to First tape after Skip, and to Jobs if tape 1 has begun but nothing writes. | `internal/web/pages/overview` `TestTextOfTheCard` |
| Tape 1 stays in the drive until ejected and the page says so, unless automatic ejecting is on. | `internal/web/pages/overview` `TestFirstNext` (case "nobody has counted the tapes"); `internal/tape/ejecting` `TestATapeThatNobodyNeeds` |
| Uncounted blank tapes are not 0: the plan shows an empty field and asks to count them. | `internal/web/pages/setup` `TestNobodyHasCounted`; `internal/web/pages/overview` `TestFirstNext` |
| Nobody can tick a checklist item; only a test message, printed labels and counted tapes do. | `internal/api` `TestTheStepsOfTheSetup` |

### Storage check

| Decision | Proved by |
| --- | --- |
| Every mount under `/storage` is listed with kind, source and whether it can be frozen. | `internal/storage` `TestMounts`, `TestKinds` |
| `/storage` itself is listed only if files lie directly in it or in a folder that is not a mount. | `internal/storage` `TestStorageFolderItself` |
| Speed is measured with "Check again", but not while a job reads files of the user. | `internal/app` `TestStorage`; `internal/web/pages/setup` `TestCheckAgain` |
| Speed is measured once when the server starts, unless a job waits or runs, and results are not kept over a restart. | `test/e2e` `TestStorageIsCheckedOncePerServerStart` |
| After the setup, the table of the mounts is on the page about the buffer, from the same template. | `internal/web` `TestTheSameTableOfMounts` |
| The test reads real files of 1 MB or more, at most 20 seconds or 4 GB per mount, one mount after another. | `internal/storage` `TestSpeedTest`, `TestSearchIsLimited`, `TestCheckMeasuresOneAfterTheOther` |
| The speed test never writes and changes no file, name or time. | `internal/storage` `TestSpeedTestChangesNothing` |
| On Linux the test first drops its own files from the page cache. | Not testable here: the effect on a measured speed is not observable in a test; `docs/hardware-runs.md` does not cover it |
| Advice: too slow goes through `/staging`; not freezable is checked before and after; the backup and restore mounts must be writable. | `internal/storage` `TestAdvise`, `TestNoWarningForTheMountOfTheBackups`; `internal/app` `TestStorage` |
| The bar of a speed is full at the speed of the fastest drive, the page says so, and without a drive there is no bar. | `internal/web/pages/setup` `TestBarsComparedWithTheDrive` |
| A mount that shows the folder for the backups by another path is named with a button to leave that place out, only when it is certain, and not after it is left out. | `internal/storage` `TestFindBackups`, `TestFindBackupsAtTheirOwnPath`; `internal/app` `TestBackupsInAShare`; `internal/web/pages/setup` `TestStorageStates` (golden `storage-notes-backups.html`); `test/browser` `TestStorageStep` |
| Settings › Catalog says the same, with the same button. | `internal/web/pages/settings` `TestBackupsThatWouldGoOnTape`; `test/browser` `TestStorageStep` |
| Both pages say when a collection has the folder for the backups by its own path, unless it is stopped; a folder that the collection has by just this path has a link to its settings and no button. | `internal/app` `TestBackupsInACollection`; `internal/web/pages/setup` `TestStorageStates` (golden `storage-notes-backups.html`); `internal/web/pages/settings` `TestBackupsThatWouldGoOnTape` |
| A mount that would stop the tape too often is named first with a link, and does not block the first tape. | `internal/web/pages/setup` `TestNeedsBuffer` |
| A share that does not answer is shown as unreachable and holds up nothing else. | `internal/storage` `TestDeadMountStopsNothingElse`, `TestTreeOfADeadMount` |
| Symbolic links under `/storage` are neither listed nor followed. | `internal/storage` `TestTreeStaysInside`, `TestExchangedLinkNeverLeadsOutside`, `TestSpeedTestReadsOnlyItsOwnFiles` |
| `/data` and `/staging` are apart from `/storage`, also through links and other paths to the same folder; tapeshelf does not start otherwise, except in demo mode. | `internal/storage` `TestApartOnTheDisk`, `TestApartInAContainer`; `cmd/tapeshelf` `TestRunRefusesFoldersInsideTheStorageFolder`, `TestDemoModeTouchesNothing` |
| `/data` and `/staging` are apart from each other in the same way; tapeshelf does not start otherwise. | `internal/storage` `TestApartOnTheDisk`, `TestApartInAContainer` (the cases of the data and the staging folder); `cmd/tapeshelf` `TestRunRefusesOwnFoldersInsideEachOther` |
| The backup folder is apart from `/data` and `/staging`, also through links and mounts, but may be in `/storage`; the start and Settings refuse it otherwise, the answer of Settings without the typed value, and only a change of the folder is checked. | `internal/storage` `TestBackupApart`; `internal/app` `TestABackupFolderApart`; `cmd/tapeshelf` `TestRunRefusesOwnFoldersInsideEachOther` (also one chosen in Settings and moved by a link) |

### Scans

| Decision | Proved by |
| --- | --- |
| A scan runs every night at 03:00 by default, soon after the start if it was missed. | `internal/scan` `TestTheNightlyScan`, `TestRestart`; `internal/config` `TestPrecedenceOfEverySetting` (case `scan.at`) |
| A scan that a restart has interrupted is repeated once at the start, also if no scan runs at night. | `internal/scan` `TestAnInterruptionWithoutANightlyScan`, `TestARepeatedInterruption` |
| One scan at a time, and it can be cancelled. | `internal/scan` `TestOneScanAtATime`, `TestCancel`, `TestCancelWhileReading` |
| A new folder starts no scan; pages name the collections that no scan has seen, with "Scan now", also cloud folders. | `internal/web/pages/collections` `TestUnscanned`; `internal/web/pages/setup` `TestDataScanWithoutAFolder` |
| A scan that runs says since when, how many files and bytes it has found, and in which folder it is, on every page with its numbers. | `internal/scan` `TestWhereAScanIs`; `internal/web/pages/collections` `TestRunningScan`; `test/browser` `TestARunningScan`, `TestARunningScanInTheDemo` |
| When a scan ends, the pages fill in by themselves. | `test/browser` `TestARunningScan` |
| A first scan shows no share, a later one "of about" the number of the last scan, and one that has found more says so. | `internal/web/pages/collections` `TestRunningScan` (cases "first", "later", "more than before") |
| After 1 minute without news, the box says so and names the folder, that of the disk which has been silent for longest. | `internal/scan` `TestAQuietScanTellsThePages`, `TestTheDiskThatIsSilentCounts`; `internal/web/pages/collections` `TestRunningScan` (case "quiet") |
| While a share is tried once more, the box says so and its bar does not go back; no file counts twice, and the silence begins when it is asked again. | `internal/scan` `TestWhereASecondTryIs`, `TestASecondTryInVain`; `internal/web/pages/collections` `TestRunningScan` (case "once more") |
| During a scan, "Not in a collection" does not say that the last one found nothing. | `internal/web/pages/collections` `TestNotRead` |
| A scan that waits for a job says that, and is not called silent. | `internal/scan` `TestAScanThatWaitsIsNotQuiet`; `internal/web/pages/collections` `TestRunningScan` (case "waits") |
| During a scan a card says "Being scanned" with numbers "so far", never "Nothing new"; a job that runs or asks keeps its words. | `internal/web/pages/collections` `TestTheCardDuringAScan`; `test/browser` `TestARunningScan`, `TestARunningScanInTheDemo` |
| Before a scan has ended, the plan says "Counting…" or "so far", never "0 B" or "None". | `internal/web/pages/setup` `TestPlanBeforeTheScanHasEnded`; `test/browser` `TestARunningScan` |
| Without a scan that runs, a collection says "Not scanned yet", or "Not all scanned yet" if only a new folder is missing. | `internal/web/pages/collections` `TestTheCardDuringAScan` |
| A file with known size and time is not opened; a touched file is read and needs no tape again. | `internal/scan` `TestAnUnchangedTreeIsNeitherReadNorWritten`; `internal/scan` `TestWhatChanged` (case "touched") |
| A new file as large as a missing one is read; same content means moved; equal files follow name and renamed folder. | `internal/scan` `TestMoves`, `TestEqualFilesFollowTheirFolder`, `TestARenamedFolder` |
| Deleted files stay marked in the catalog, and never on a share that is unmounted, silent or changed during the scan; then the scan is incomplete. Overview and the log count the problems. | `internal/scan` `TestAVanishedMount`, `TestAMountThatVanishesDuringTheScan`, `TestChangesSayWhatIsOutOfDate`, `TestTheLogCountsProblems`; `internal/web/pages/overview` `TestStatus` |
| An emptied folder whose files are all on a counting, verified tape counts them as deleted; otherwise it is a problem and nothing is deleted. | `internal/scan` `TestAnEmptiedFolder`, `TestAnEmptiedFolderThatIsNotOnTape`, `TestAnEmptiedFolderThatNobodyHasRead` |
| A vanished collection folder is judged the same; a link in its place or a folder never seen stays a problem. | `internal/scan` `TestAShareThatIsNotThereIsNeverEmptied` (case "a link is in its place"), `TestAFolderThatWasNeverSeen` |
| The emptied folder stays in its collection; removing a folder marks nothing deleted, files become "left". | `internal/scan` `TestAnEmptiedFolder`; `internal/catalog` `TestLeave` |
| Moved files are found first; a duplicate that existed before is no copy on tape and is asked about. | `internal/scan` `TestAnEmptiedFolderWhoseFilesWereMoved`, `TestEqualFilesInTwoCollections` |
| A confirmation covers exactly the files seen; it is refused if a file is back, a tape lost or the share gone, and otherwise starts a scan. | `internal/scan` `TestAConfirmationThatIsTooLate`, `TestAConfirmationWithFilesThatAreLeftOut`, `TestWhatCannotBeConfirmed`, `TestAConfirmationWaitsForAJob` |
| A share that lost its disk: files count as deleted, then present again when back, with nothing read or written twice. | `internal/scan` `TestAnEmptiedFolder` |
| A snapshot waits while a folder that had files is empty. | `internal/collection/archiving` `TestSnapshotOfAShareThatIsGone` |
| A snapshot after files counted as deleted lacks them, the next has them without writing; no copy is deleted because a file is gone. | `internal/collection/archiving` `TestSnapshotsAfterAnEmptiedFolderReturns` |
| After a catalog recovery, missing files are asked about even if tapes have them all. | `internal/scan` `TestTheNASIsNotThereAfterARecovery`, `TestSomeFoldersAreNotThereAfterARecovery` |
| Another share at the same place is accepted if at least half the known files are there. | `internal/scan` `TestAMountThatIsReplaced`, `TestAnEmptiedShareWithOtherFiles` |
| New files are read in the background, and not while a job uses files of the user. | `internal/scan` `TestJobsComeFirst`, `TestAJobInterruptsReading` |
| The background reading takes one file at a time from each disk or server. | `internal/scan` `TestBackgroundReadsOneFilePerDisk` |
| Cloud mounts outside collections are not listed unless asked; inside a collection they are listed but not read. | `internal/scan` `TestACloudMount`; `internal/scan` `TestChangesSayWhatIsOutOfDate` |
| Folders in no collection keep only totals by age, size and kind, down to three levels. | `internal/scan` `TestFolderStatistics`; `internal/collection` `TestUnassignedFarDown` |
| A disk missing from a pool looks like deleted files, and they count as back when it returns. | `internal/scan` `TestAPoolThatHasLostADisk` |
| Before a scan ends, it tries each share or disk once more that did not answer, and scans it from its beginning if it answers; everything counts once. | `internal/scan` `TestAShareThatAnswersAgain`, `TestAShareWithErrorsAnswersAgain`, `TestANewShareThatAnswersAgain`, `TestAShareOfNobodyThatAnswersAgain`, `TestTheSecondTryIsOnlyForTheShare` |
| If it still does not answer, everything stays as after the first try, and there is no third one; the same goes for another share at the same place. | `internal/scan` `TestAShareThatStaysAway`, `TestAShareThatIsMountedAnew` |
| Nothing counts as deleted on a share that answers only at the second try, also if tapes have all of it; the next scan decides. | `internal/scan` `TestAShareThatComesBackWithLess`, `TestAShareThatComesBackAfterARecovery` |
| A file that has moved away from such a share counts as moved. | `internal/scan` `TestAFileMovesAwayFromAShareThatAnswersAgain` |
| If the share goes away again during the second try, or the scan is cancelled then, nothing counts as deleted. | `internal/scan` `TestAShareThatGoesAwayAgain`, `TestAShareThatGoesAwayBeforeTheLastLook`, `TestCancelInTheSecondTry` |
| A folder in no collection that cannot be read is no problem and leaves the scan complete, however often a scan finds it; the log names it without a warning. | `internal/scan` `TestAFolderInNoCollectionIsNoProblem`, `TestTheLogCountsProblems` |
| "Not in a collection" lists these folders with reason and time, "Leave out" takes one off at once, and one with a line of its own has the note there. | `internal/web/pages/collections` `TestNotRead`, `TestNotReadOnThePage`; `internal/web/pages/setup` `TestNotReadInTheSetup`; `test/browser` `TestLeaveOutAFolderThatCannotBeRead` |
| A folder that is left out and could not be read, or a part of it, says that its size is not known; for a pattern the box says it. | `internal/web/pages/collections` `TestNotRead`, `TestPatternsBox` (case "a part could not be read") |
| A folder of a collection inside a folder that is left out stays a problem, and so do the folders above it. | `internal/scan` `TestAFolderInNoCollectionIsNoProblem` |
| A share that stops in a folder of nobody is a problem if a collection has files elsewhere on it, and the storage folder itself always is. | `internal/scan` `TestAShareThatStopsInAFolderOfNobody`, `TestTheStorageFolderCannotBeRead` |
| The API has at most 100 folders about which nobody has decided and at most 100 that are left out. | `internal/scan` `TestManyProblems`; `internal/api` `TestFoldersThatCannotBeReadInNoCollection`, `TestScanInJSON` |
| Names that are always left out are not recorded; the scan counts them, and a new pattern takes its files out at the next scan. | `internal/scan` `TestPatternsInAScan` |

### What changed

| Decision | Proved by |
| --- | --- |
| Changes count from the last tape of the collection, not from the last scan. | `internal/scan` `TestWhatChanged` (cases "later scans hide nothing", "a tape hides what was known before") |
| "New or changed" is what no tape has as a copy, the same as "waiting"; items count if one file is in it. | `internal/scan` `TestWhatChanged`; `internal/collection` `TestEverythingAgreesOnWhatWaits` |
| "Deleted from the NAS" counts again apart those that no tape has in their last version. | `internal/scan` `TestWhatChanged` (case "deleted", and the sums in `changes`) |
| "Not in a collection" lists ownerless folders not left out, with files directly in `/storage` apart. | `internal/scan` `TestChangesSayWhatIsOutOfDate`; `internal/collection` `TestUnassigned` (case "files directly in the storage folder"); `internal/web/pages/collections` `TestUndecidedTile` |
| A scan that had not ended when the last tape was written still counts; without a tape everything counts. | `internal/scan` `TestWhatChanged` (case "a tape written during a scan hides nothing of it") |
| Of a volume with several copies, the first copy that counts decides "since a tape was written". | `internal/scan` `TestWhatChangedSinceTheFirstCountingCopy` |
| Numbers count files: a moved folder is as many moves as files. | `internal/scan` `TestWhatChanged` (case "a moved folder") |
| A duplicate that waits counts each time. | `internal/scan` `TestWhatChangedCountsWaitingDuplicates` |
| The table of file histories (changed back, moved twice, deleted and back, and so on) counts as listed. | `internal/scan` `TestWhatChanged` (all cases) |
| A file written but not read back is "Unverified"; one whose only tape was lost is new again with "Lost". | `internal/collection` `TestTapeState`; `internal/web/pages/collections` `TestChangedRow` |
| A file moved into another collection is moved in the old one and new in the other. | `internal/scan` `TestCollectionsInsideEachOther` |
| A share that did not answer or a suddenly empty folder deletes nothing; each collection shows when all its folders were last seen. | `internal/scan` `TestWhatChanged` (cases "a share that does not answer", "a folder that is suddenly empty"), `TestChangesSayWhatIsOutOfDate` |
| For folders in no collection: a cloud number is missing until listed, a silent share or unreadable folder keeps an old dated number that also counts above, deep folders count above. | `internal/collection` `TestUnassigned` (cases "a share that was not there", "a mount that nobody has listed"), `TestUnassignedFarDown`, `TestAFolderThatWasNotSeen`; `internal/scan` `TestStatisticsOfWhatCannotBeRead`, `TestSuggestionsOfAShareThatStops` |
| After a confirmed deletion, files no tape has are "never written", or "an older version". | `internal/scan` `TestAnEmptiedFolderThatIsNotOnTape`; `internal/web/pages/collections` `TestChangedRow` |
| A stopped collection still has its line. | `internal/web/pages/jobs` `TestCollectionState` (case "stopped") |
| A file that a pattern added since matches counts nowhere, also not as "not in a collection"; what a tape has of it is "left". | `internal/scan` `TestPatternsInAScan`; `internal/collection` `TestUnassigned` (case "a folder that a pattern leaves out") |
| A file that a removed pattern matched counts as one that comes back. | `internal/scan` `TestPatternsInAScan` |

### Drive test

| Decision | Proved by |
| --- | --- |
| The drive test uses only a certainly blank tape; others are ejected unchanged or need ERASE. | `internal/tape/selftest` `TestATapeThatIsNotBlank`, `TestTheTapeChangesRightBeforeTheFormat` |
| At the end it erases only its own volume, and leaves a tape alone that was used for something else meanwhile. | `internal/tape/selftest` `TestOnlyItsVolumeBelongsToAJob`, `TestTheTapeIsUsedElsewhereDuringAPause`, `TestTheTapeChangesRightBeforeTheErase` |
| After failure, cancel or interruption the tape is not blank, and no later test erases it by itself. | `internal/tape/selftest` `TestCancel`, `TestInterruptedAtEveryMoment`; `test/e2e` `TestTapeOfACancelledTest` |
| One test per drive at a time, and only while no job holds the drive. | `internal/tape/selftest` `TestRefuse` |

## Drive changes and migration

| Decision | Proved by |
| --- | --- |
| A new drive is found by itself; the user chooses "keep both drives" or "the new drive replaces it", and both work without a plan. | `test/e2e` `TestThePagesAboutANewDrive`, `TestAnotherDriveTakesOver`; `internal/app` `TestNewDrives` |
| Per collection the plan says what changes, such as "Finish Vol. 1 on LTO-5, then Vol. 2 on LTO-7". | `test/e2e` `TestThePagesAboutANewDrive`; `internal/app` `TestPlanOfAnyGeneration` |
| Migration copies whole collections to new tapes, verifies every file, replaces the old tapes and marks them. | `test/e2e` `TestMoveACollection`; `test/browser` `TestMoveAndReplace` |
| The plan is shown for every newer generation even without such a drive, linked from the page Drives; the choices are in the address. | `test/e2e` `TestThePagesAboutANewDrive`; `internal/web/pages/migration` `TestAddress`, `TestDriveFooter` |
| Without any tape, the oldest drive that has jobs counts in place of the oldest tape. | `internal/app` `TestPlanWithoutTapes`; `internal/web/pages/migration` `TestWithoutTapes` |
| Without a drive of that generation nothing can be applied or started. | `internal/web/pages/migration` `TestDriveFooter`; `internal/api` `TestApplyNeedsADriveOfThatGeneration`; `internal/collection/rebuilding` `TestMoveIsRefused` |
| A drive that cannot read the old tapes gets a box with those tapes and the consequences, and offers no move alone. | `internal/web/pages/migration` `TestUnreadableOldTapes`, `TestEveryPairOfGenerations`; `internal/collection/rebuilding` `TestMoveNeedsTheOldDrive` |
| Merging is offered only if it needs fewer tapes; a volume is never divided; what waits is not part of the move. | `internal/app/fixture` `TestMigrationCounts`; `internal/library` `TestMerge`; `internal/web/pages/migration` `TestTapes` |
| Snapshot collections are never moved; the plan shows their chain without a box. | `internal/collection/rebuilding` `TestMoveIsRefused`; `internal/web/pages/migration` `TestReplaceAndMarks` (snapshots) |
| One collection moves at a time; its page shows not started, queued, copying, waiting, checking, checked, replaced or ended early. | `internal/collection/rebuilding` `TestCancelAMove` ("moves a collection already"); `internal/web/pages/migration` `TestMove`, `TestTapesUnderWay` |
| Before the check and Replace, old tapes count and no page calls one unneeded; afterwards one becomes copy 2 where needed. | `internal/web/pages/migration` `TestMove`; `internal/library` `TestOldTapesAfterTheReplacement` |
| The migration pages are part of the real program from version 1.0; nothing hides them. | `test/e2e` `TestThePagesAboutANewDrive`; `internal/web` `TestRoutesDuringTheSetup` (routes registered) |
| The page of a collection follows its newest move job, also after the replacement, and says before what each old tape becomes. | `internal/web/pages/migration` `TestMove` (case "replaced long ago"); `internal/library` `TestOldTapesAfterTheReplacement` |
| Files that no new tape has are listed with a link; Replace asks first and sends their number. | `internal/web/pages/migration` `TestReplaceAndMarks` |
| "change" switches to a replacement that keeps no old tape as a copy, in the address and in what the button sends. | `internal/web/pages/migration` `TestReplaceAndMarks` |
| After the replacement every old tape has a row with its note, also while it is being written; "Mark later" and "Print stickers" exist only then. | `internal/web/pages/migration` `TestReplaceAndMarks`, `TestMove` (case "marking"); `internal/app` `TestTheNoteOfAnOldTape`; `test/browser` `TestMoveAndReplace`; `test/e2e` `TestMoveToTwoNewTapes` (labels) |
| The row of an old tape promises only what happens: it says to use the other drive if this one only reads by its role, and what is missing for good. | `internal/web/pages/migration` `TestReplaceAndMarks`; `internal/app` `TestTheRestOfANote` |
| The tape panel shows the note of an old tape and whether it is written. | `internal/web/pages/tapes` `TestTheNoteOnAnOldTape` |

### The plan and its choices

| Decision | Proved by |
| --- | --- |
| The plan depends only on library, drives and choices; any generation from LTO-5 can be old and any later one new. | `internal/app` `TestPlanOfAnyGeneration`; `internal/web/pages/migration` `TestEveryPairOfGenerations` |
| A choice never gives a drive a job that its role does not allow. | `internal/app` `TestPlanWithRoles` |
| "Close now" and "New chain" mark open tapes, which get nothing new until the next volume begins, and can be taken back. | `test/e2e` `TestChoicesForANewGeneration`; `internal/collection` `TestTapesForWaitingAfterChoices` |
| Of a chain on several tapes, the choice is about the last one: "New chain" begins a new one, "Keep adding" goes on there until it is full, and no chain is on tapes of two generations. | `internal/collection` `TestAChainOnTwoTapesAndANewGeneration`; `internal/app` `TestChoicesForAChainOnTwoTapes` |
| "Start Vol. now" counts once and only for that generation; the next volume waits for the threshold again. | `test/e2e` `TestStartNow`; `internal/collection` `TestTapesForWaitingAfterChoices` |
| If the collection's last job was cancelled or failed, "Start now" brings a new job. | `internal/collection/archiving` `TestStartNowAfterAnEndedJob` (cases "cancelled", "failed") |
| There is a choice only where the drives leave one. | `internal/app` `TestLimitedByTheDrive`; `internal/app/fixture` `TestMigrationChoices` |
| "Apply plan" is all or nothing; with "replaces it" open tapes the new drive only reads are closed, unreadable ones stay open. | `test/e2e` `TestReplacingTheDrive`; `internal/collection` `TestChoicesAreForOneState` |
| Apply is refused if drives, tapes, collections or choices changed since shown, but not for waiting sizes; the new plan is shown. | `internal/collection` `TestChoicesAreForOneState`; `internal/app` `TestPlanChanges`; `test/e2e` `TestThePagesAboutANewDrive` |
| A choice that became impossible is named and not forgotten. | `internal/web/pages/migration` `TestChoiceThatIsNotPossible` |
| Apply is refused if the drive's role does not begin volumes, and for "replaces it" while a job works on the old drive. | `internal/api` `TestMigration`; `test/e2e` `TestThePagesAboutANewDrive` |
| The page follows drives, jobs and library while open, and keeps what was just chosen. | `internal/web/pages/migration` `TestChoicesStay`; `test/browser` `TestMigrationFollowsTheChoices` |
| The plan can be applied again; the page says when, and offers a button only for a different choice. | `internal/web/pages/migration` `TestAppliedPlan`; `internal/app` `TestPlanAfterApplying` |
| After Apply, queued jobs follow the choices, a waiting job plans again, a writing job ends as planned, copies go on. | `test/e2e` `TestThePlanMovesAWaitingJob`, `TestChoicesWhileAJobRuns`, `TestThePlanMovesAWaitingSnapshotCopy` |
| Tapes are counted with the real usable space; old-drive copies and unwritable blank tapes are counted apart. | `internal/app/fixture` `TestMigrationCounts`; `internal/web/pages/migration` `TestCapacity` |

### Moving a collection to new tapes

| Decision | Proved by |
| --- | --- |
| One job copies a collection's old tapes to as few new tapes as possible and reads them back; old tapes are only read. | `internal/collection/rebuilding` `TestMove`; `test/e2e` `TestMoveACollection` |
| The new generation is that of the newest connected drive that begins volumes; no pair of generations is special. | `internal/collection/rebuilding` `TestMoveIsRefused` (roles), `TestMoveNeedsTheOldDrive` |
| Volumes keep their order, as many as fit share a tape, a volume is never divided, and one larger than a new tape is refused. | `internal/library` `TestMerge`; `internal/collection/rebuilding` `TestMoveIsRefused` ("A volume is always on one tape"), `TestSeveralNewTapes` |
| A new tape is named after its volumes ("PS5 Vol. 1–3"); a lost volume in the middle starts another tape. | `test/e2e` `TestMoveACollection`, `TestMoveToTwoNewTapes`; `internal/library` `TestMerge` |
| Each volume comes from its first copy, or from another if that one is lost, damaged or incomplete. | `internal/collection/rebuilding` `TestMoveFromTheSecondCopy`; `internal/library` `TestMerge` (case "from another copy") |
| A move does not start from a tape of which nobody knows everything, nor beside such an older copy; the page names the tape and offers the check, and after it the files come along. | `internal/collection/rebuilding` `TestMoveRefusesATapeWithoutAList`, `TestTheEndOfAMoveRefusesATapeWithoutAList`; `internal/web/pages/migration` `TestUnlisted`; `test/e2e` `TestMoveATapeWithoutAList` |
| The pages about a move name each damaged older copy with files that nothing else has, or of which nobody knows everything, how many files stay there, and what helps. | `internal/collection/rebuilding` `TestLeftByMove`, `TestLeftByMoveWithoutAList`; `internal/web/pages/migration` `TestLeftBehind`; `test/e2e` `TestAnOlderCopyThatCannotBeChecked` |
| What only another copy has comes along in a move; without that tape, the file is missing on the new one and the old one goes on counting. | `test/e2e` `TestMoveBringsWhatOnlyAKeptTapeHas`; `internal/collection/rebuilding` `TestMoveWithAKeptTape`, `TestMoveWithoutTheKeptTape`, `TestPowerCutWithAKeptTape`, `TestMoveFromTheCopyOfAMergedTape`, `TestMoveBesideAnOlderCopyWithTheNAS` |
| A file that belongs to a tape of the newer generation is not moved there; the refusal names the tape that has it. | `internal/collection/rebuilding` `TestNothingToMoveBesideAKeptTape` |
| Everything that counts goes along, also files no longer on the NAS; the plan counts those only if a tape that counts has a version of them. | `test/e2e` `TestMoveACollection` (`onlyOnTape`); `internal/catalog` `TestGoneOnTape`; `internal/store` `TestKeptFilesFollowEveryChange` (the number that triggers keep); `internal/collection` `TestGoneOnTape` (a lost tape, a file never written); `internal/app` `TestMoveKeepsWhatTheTapesHave` |
| The last new tape stays open; the ones before are full. | `test/e2e` `TestMoveToTwoNewTapes`; `internal/collection/rebuilding` `TestSeveralNewTapes` |
| What waits on the NAS is not added; it goes on the last new tape with the next ordinary job after the replacement. | `test/e2e` `TestMoveACollection` (`replaced`) |
| Old tapes are read in volume order; with two drives straight, with one through `/staging`, which needs room for the largest. | `test/e2e` `TestMoveACollection` (both ways); `internal/collection/rebuilding` `TestMoveIsRefused` (staging room) |
| An unreadable file comes from the rest of the tape, the NAS only with the catalog's sha256, then other tapes; a lost tape does not stop it. | `internal/collection/rebuilding` `TestMoveWithUnreadableFiles`, `TestAnOldTapeIsLostMeanwhile`; `test/e2e` `TestMoveACollection` |
| The job reports per old tape where files came from, which NAS files differed, and what is missing; a file that two sources gave counts once. | `test/e2e` `TestMoveACollection` (`wantLog`); `internal/collection/rebuilding` `TestMoveBesideAnOlderCopyWithTheNAS` |
| Files nobody has are missing on the new tape without stopping the job, and the new tape lists them. | `test/e2e` `TestMoveACollection` (`lacks`); `internal/collection/rebuilding` `TestMoveWithUnreadableFiles` |
| A blank tape is formatted only when something can be written: with one drive, an old tape that gave nothing needs none, and the new tape lacks its files when it is formatted. | `internal/collection/rebuilding` `TestMoveBeginsWithNothing`, `TestNothingToMove` |
| With two drives, the old tape is read until its first file is right; if that cannot be read, the old tape goes through `/staging` before a blank tape is formatted. | `internal/collection/rebuilding` `TestMoveWithoutTheFirstFile`, `TestNothingToMove`, `TestPowerCutDuringAMove` |
| If nothing at all could be read, the move fails without a new tape, says where the files are, and no blank tape was used. | `internal/collection/rebuilding` `TestNothingToMove` |
| Until they replace the old ones, new tapes count for nothing in restores, checks, copies, the plan and sizes. | `internal/library` `TestAMovedTapeWaits`; `test/e2e` `TestMoveACollection` |
| The page of such a tape says "Not in use yet". | `internal/web/pages/tapes` `TestANewTapeOfAMove` (golden `test/golden/pages/tapes/panel-standby.html`) |
| A new tape marked damaged or destroyed is out for good. | `internal/library` `TestADamagedMovedTape` |
| Meanwhile nothing is written to the collection, and Jobs says so; second copies of old tapes are still made. | `internal/collection` `TestNothingIsWrittenDuringAMove`; `test/e2e` `TestMoveACollection` (not queued) |
| Only one collection moves at a time, and not while a job writes to it or rebuilds one of its tapes. | `internal/collection/rebuilding` `TestCancelAMove` ("moves a collection already") |
| After a power cut, pause or drive loss the job goes on where it was, and nothing is written twice. | `internal/collection/rebuilding` `TestPowerCutDuringAMove`, `TestTheOldDriveStaysAway` |
| A new tape of no use is replaced by another blank tape, and its old tapes are read again. | `internal/collection/rebuilding` `TestMoveToABadTape` |
| If the staging folder has lost files, a move reads the present old tape again, and takes another blank tape only if it had begun to write them. | `internal/collection/rebuilding` `TestStagingLosesFilesOfAMove`, `TestAMoveLosesItsFolder` |
| An old tape marked lost while the job waits for it is skipped, using the NAS and other copies. | `internal/collection/rebuilding` `TestAnOldTapeIsLostMeanwhile` |
| On cancel or failure the incomplete new tape is retired, complete ones wait, and the next move does only the rest. | `internal/collection/rebuilding` `TestCancelAMove`, `TestSeveralNewTapes`, `TestAMoveIsNotWhole` |
| If a new tape lacks something that the job has not reported as missing, the move fails after this tape, names some of the files, and uses no other blank tape. | `internal/collection/rebuilding` `TestAMoveIsNotWhole` |
| Photos whose previews are only on the old tapes are refused, naming the tape to load them from. | `internal/collection/rebuilding` `TestMoveIsRefused` (previews) |
| A new tape has a manifest, a catalog copy and the manifests of its old tapes in `history`. | `test/e2e` `TestMoveACollection` (`history/`) |
| After a catalog recovery, a complete new tape replaces its old tapes at once, nothing counts twice, an incomplete one never does. | `internal/library` `TestDescribeAMovedTape`; `internal/recovery` `TestRecoverAfterAMove` |

### Replacing the old tapes

| Decision | Proved by |
| --- | --- |
| Nothing changes until "Replace in library"; then all new tapes take their place in one step, also across a power cut, without writing or erasing a tape. | `internal/collection/rebuilding` `TestReplaceLooksAtEverythingOnceMore`; `test/e2e` `TestMoveACollection` |
| Replace is refused while the job is not done, also after a cancel with one of several new tapes. | `internal/collection/rebuilding` `TestCancelAMove`, `TestSeveralNewTapes` |
| Replace is refused while an unfinished job needs the collection or one of its tapes. | `internal/collection/rebuilding` `TestReplaceLooksAtEverythingOnceMore` |
| Replace is refused if a volume is on no good new tape, naming the tapes. | `internal/collection/rebuilding` `TestReplaceLooksAtEverythingOnceMore` |
| Replace is refused if an old tape has a file the new one lacks and nobody reported as missing. | `internal/collection/rebuilding` `TestReplaceWithMoreOnTheOldTape` |
| Replace is refused if nobody knows everything that is on an old first or older copy. | `internal/collection/rebuilding` `TestReplaceRefusesATapeWithoutAList` |
| With files missing, the request must give their number; a changed number is refused again. | `internal/collection/rebuilding` `TestMoveWithUnreadableFiles`; `test/e2e` `TestMoveACollection` (`replaced`) |
| Replace is refused as long as the request does not say how many files stay behind on damaged older copies, or that nobody knows; the page asks the same, with links to the lists. A rebuild leaves such a tape as it is. | `internal/collection/rebuilding` `TestReplaceWithFilesLeftBehind`, `TestReplaceAllTheSame`, `TestRebuildBesideADamagedOlderCopy`; `internal/api` `TestReplaceSaysWhatIsLeftBehind`; `internal/web/pages/migration` `TestReplaceAsksAboutWhatIsLeft`, `TestLeftBehind`; `test/e2e` `TestAnOlderCopyThatCannotBeChecked` |
| Afterwards restores, checks, copies and labels use the new tapes; a renamed folder is found; the last new tape is the open volume. | `test/e2e` `TestMoveACollection` (`replaced`), `TestRenamedBeforeAndAfterItWasWritten` |

### Old tapes after the replacement

| Decision | Proved by |
| --- | --- |
| Copies 2 and 3 that count go on counting. | `internal/library` `TestOldTapesAfterTheReplacement` (case "copy 2 is there") |
| A complete, error-free first copy becomes copy 2 or 3 if more copies are wanted; the request can switch this off. | `internal/library` `TestOldTapesAfterTheReplacement` (cases "merged", "merged, and not wanted", "a tape with errors") |
| Every other old tape is replaced and waits for a decision; a destroyed one stays destroyed, a damaged one is replaced. | `internal/library` `TestOldTapesAfterTheReplacement` (cases "a first copy that is destroyed", "a tape that is damaged") |
| An older copy counts for its files in restores, exposure and trips, but gets no files and is not copied or rebuilt. | `internal/library` `TestOlderCopiesAreSomewhereElse`, `TestOldTapesAfterTheReplacement` ("can still get files") |
| What is left on old tapes without the new one is never called whole; a rebuild of the new tape and a move take the files from them. | `internal/library` `TestVolumesWithOnlyOldTapes`; `internal/web/pages/jobs` `TestVolumeState` (case "left on an old tape"); `internal/web/pages/collections` `TestAVolumeWithOnlyAnOldTape`; `internal/web/pages/tapes` `TestAnOlderCopy`; `test/e2e` `TestOnlyAKeptTapeIsLeft` |
| Older copies with every volume of the new tape are a whole copy until it gets more files; then a copy is made when it is full. | `internal/library` `TestOlderCopiesAreNoWholeCopyForever` |
| When that copy is complete, the older ones go on counting beside it. | `internal/collection/copying` `TestACopyBesideAnOlderOne` |
| If the new tape has only the same volume and is full, the old one is an ordinary copy. | `internal/library` `TestOldTapesAfterTheReplacement` (case "the same volume on a full tape") |
| After a catalog recovery older copies are no whole copy, and a copy is made when the tape is full. | `internal/library` `TestOlderCopiesAfterARecovery` (also "after a rebuild") |
| "Keep it" makes a replaced tape the missing first copy, with its check due at once. | `internal/library` `TestDecideAboutAnOldTape`, `TestKeepReplaced`; `internal/tape/marking` `TestMark` |
| A tape of which nobody knows everything goes on counting after a replacement, whatever copy it is, until it was checked or marked. | `internal/library` `TestAnUnlistedTapeIsNotReplaced` |
| "Later" writes the note the next time the tape is inserted. | `internal/library` `TestDecideAboutAnOldTape`; `internal/tape/marking` `TestMarkLater` |
| "Nobody needs it" retires the tape without erasing; refused while a job needs it or if its files are nowhere else, unless counted. | `internal/library` `TestDecideAboutAnOldTape`, `TestATapeThatAJobNeedsIsNotDiscarded` |
| The API refuses to give up a tape in the same cases as the button; an ordinary copy with an old note cannot be given up, a damaged older copy can. | `internal/api` `TestTheAPIAndTheButtonAgree`; `internal/library` `TestOnlyOldTapesAreGivenUp` |
| If the catalog may lack files of the tape, a request has to say `give_up_unknown_files`, which confirms nothing else. | `internal/api` `TestTheAPIAndTheButtonAgree`, `TestGiveUpUnknownFiles`; `internal/library` `TestGiveUpATapeThatIsUnlisted` |
| The button "Nobody needs it" is only on Tapes for a replaced tape and an older copy; it asks first and says what is gone and what happens. | `internal/library` `TestGiveUpAnOldTape`, `TestOnlyOldTapesAreGivenUp`; `internal/web/pages/tapes` `TestQuestion`, `TestDialogToGiveUpATape`; `test/browser` `TestNobodyNeedsATape`; `test/e2e` `TestNobodyNeedsAnOldTape` |
| The question says that nobody knows everything that is on the tape, also if the catalog knows some files, and asks twice. | `internal/web/pages/tapes` `TestQuestion` (cases "question-unlisted"); `test/e2e` `TestThePageTapesNamesTapesWithoutAList` |
| The number of files that exist nowhere else is counted again when the tape is retired; if it differs, nothing happens and the question has the new one. | `internal/library` `TestTheNumberOfFilesIsCountedAgain`; `internal/web/pages/tapes` `TestGiveUp`; `test/browser` `TestNobodyNeedsATape`; `test/e2e` `TestNobodyNeedsAnOldTape` |
| A tape with files that snapshots on later tapes of its chain need is not given up, also if another chain has them or a later tape is lost. | `internal/library` `TestATapeThatSnapshotsNeedIsNotGivenUp`; `internal/web/pages/tapes` `TestWhyNobodyCanGiveUpATape` |
| In place of the button, the page says that a job needs the tape, that it may be all that is left of its volume, or that it has the only copy of a snapshot. | `internal/library` `TestATapeThatAJobNeedsIsNotGivenUp`, `TestTheLastTapeIsNotGivenUp`, `TestATapeWithTheOnlySnapshotIsNotGivenUp`; `internal/web/pages/tapes` `TestWhyNobodyCanGiveUpATape` |
| A tape that a waiting job has left in the drive is looked at again after somebody has taken it out and inserted it. | `internal/job` `TestAWrongTapeOfTheCatalogStays`; `test/e2e` `TestNobodyNeedsAnOldTape` |
| The note is the chip name, `/_tapeshelf/REPLACED.txt` and a sticker from Labels. | `internal/tape/marking` `TestMark`; `test/e2e` `TestMoveToTwoNewTapes` (stickers) |
| tapeshelf writes the note by itself in an idle drive; a job that needs the tape or drive goes first; a read-only drive writes none. | `internal/tape/marking` `TestMarkWaitsForJobs`, `TestDriveThatOnlyReadsWritesNoNote` |
| A job planned for the next 15 minutes also goes first. | `internal/tape/marking` `TestMarkWaitsForAJobThatBeginsSoon`; `internal/job` `TestWhoWantsTheDriveSoon` |
| The note is the only thing written to an old tape; other files stay, and the file is named only when complete. | `internal/tape/marking` `TestMark`, `TestPowerCutWhileMarking` |
| Write-protected, read-only, erroneous, nearly full or badly ejected tapes get only the chip; the API says what is missing. | `internal/tape/marking` `TestMarkOfAProtectedTape`, `TestMarkOfABadTape`, `TestMarkOfAFullTape`, `TestMarkWithoutTheChip` |
| A failed write is rolled back at once, after a power cut when the tape is back; files are not affected. | `internal/tape/marking` `TestMarkOfATapeThatCannotBeWritten`, `TestPowerCutWhileMarking` |
| A tape without an end of data gets no note, neither the file nor the chip. | `internal/tape/marking` `TestNoNoteOnATapeWithoutAnEnd`, `TestThePowerCutWhileMarkingTakesTheEnd` |
| A tape with files that exist nowhere else gets only the chip, unless the owner has agreed to add to it. | `internal/tape/marking` `TestMarkOfTheOnlyCopy` |
| When the tape becomes something else, the note is written again. | `internal/tape/marking` `TestMark` (kept) |

## Deliberately not in v1

| Decision | Proved by |
| --- | --- |
| No user accounts or roles: a trusted proxy user is always the owner. | `internal/access` `TestAddressOfTheProxy` |
| No encryption; users encrypt before archiving. | Not testable here: the absence of a feature; no code or setting for it exists |
| No tape libraries or changers: only tape drives are opened. | `internal/tape/ltfs` `TestOnlyTapeDrivesAreOpened` |
| No several libraries in one instance. | Not testable here: the absence of a feature; a second library is a second instance |
| No upload through the API; sources are mounts under `/storage`. | Not testable here: the absence of an endpoint; `internal/api` `TestScopesMatchTheDocument` keeps the routes equal to `docs/api.md`, which has none |
| No repair of a tape without an end of data. | `internal/tape/ltfs` `TestNoEndOfData`, `TestLTFSFindsNoEnd` |
| Nothing looks for what the interrupted session has synced to such a tape. | `internal/tape/ltfs` `TestDriveReadsTheLastUnmount`, `TestConformance` (case "no end of data") |
| No check makes such a tape count as a copy again. | `internal/library` `TestNoEndIsForGood`; `internal/library/checking` `TestATapeWithoutAnEndOfData` |

## About the sample data

| Decision | Proved by |
| --- | --- |
| The sample data (Dec 18, 2026: 11 tapes, 6 collections) agrees with the numbers on the mockups. | `internal/app/fixture` `TestTotals`, `TestCollections`, `TestStatesOfTapes`, `TestOverview` |
| PS4 has 341 items, 340 on tape, with one of 38 GB kept back; the choice page shows an unsaved Family archive choice. | `internal/app/fixture` `TestItemsAddUpToTheirCollection`, `TestTheChoiceOfTheMockup` |
| A new collection has 1 copy; the user interface suggests 2 for Archive and Photos (owner, 2026-12-21). | `internal/collection` `TestTwoCopiesAreOnlySuggested`; `internal/web/pages/collections` `TestSuggestsTwoCopies` |
