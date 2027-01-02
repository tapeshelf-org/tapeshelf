# tapeshelf — product spec

tapeshelf is a self-hosted manager for a home LTO tape archive. It runs as one Docker container on a NAS, decides what goes on which tape, writes and verifies tapes, keeps a catalog of every file ever archived, tracks copies and where they physically are, and restores files. This file records the product decisions made while designing the UI. The mockups in `design/` show every screen; where this file and a mockup disagree, this file wins. `docs/product-conformance.md` names the test that proves each decision, or the issue that adds one; change it with this file.

## Who it is for

- One household per instance. There are no user accounts, roles or passwords.
- Sign-in is handled by an external reverse proxy (Authelia, Authentik, oauth2-proxy) that passes `Remote-User`. tapeshelf only trusts that header from `TAPESHELF_TRUSTED_PROXY`.
- Scripts and home automation use API tokens with scopes.
- Without `TAPESHELF_TRUSTED_PROXY`, as on a fresh install, there is no sign-in: everybody who can reach the address can do everything. The server log warns about it at every start, and Settings › Access & API says so. Websites that the owner visits are still kept out. `docs/api.md`, "Access", has the table of all decisions.
- A change of the sign-in in Settings is refused if it would lock out whoever makes it. `docs/api.md`, "Changing settings", says how to turn the sign-in on.
- Someone who wants two separate libraries runs two instances at different addresses, each with its own tape-number prefix so their tapes never share a number.
- The tool is generic. It never assumes what the files are (games, photos, documents); the sample data in the mockups is only sample data.

## Hardware assumptions

- 1–2 LTO drives on SAS. The reference setup is an HP Ultrium 3000 (LTO-5, 1.5 TB, about 140 MB/s); the migration screens assume a later LTO-7 drive (6 TB, about 300 MB/s).
- Nothing is made for LTO-5 alone: somebody can begin with any generation that LTFS can use. See "Generations".
- No tape libraries or autoloaders in v1: a human inserts every tape.
- Tapes are LTFS-formatted so any LTFS drive can read them without tapeshelf.

### Generations

| | LTO-5 | LTO-6 | LTO-7 | LTO-8 | LTO-9 | LTO-10 |
| --- | --- | --- | --- | --- | --- | --- |
| On the box | 1.5 TB | 2.5 TB | 6 TB | 12 TB | 18 TB | 30 or 40 TB |
| For files, with LTFS | 1,425 GB | 2,408 GB | 5,731 GB | 11,711 GB | 17,549 GB | 27,700 or 36,900 GB |
| Drive writes at most, half height | 140 MB/s | 160 MB/s | 300 MB/s | 300 MB/s | 300 MB/s | 400 MB/s |
| Drive writes at least | 47 MB/s | 54 MB/s | 102 MB/s | 112 MB/s | 177 MB/s | 162 MB/s |
| Reads | 5 | 5, 6 | 5, 6, 7 | 7, 8 | 8, 9 | 10 |
| Writes | 5 | 5, 6 | 6, 7 | 7, 8 | 8, 9 | 10 |
| Barcode ends with | L5 | L6 | L7 | L8 | L9 | LA or PA |

The setup says which tapes to buy in the words of the box, "1.5 TB", and that the "3 TB" there counts on compression; every other page has three digits, such as "1.50 TB". The speeds are from data sheets, without compression. Makers differ, and the table has the more careful number. What LTFS leaves of LTO-10 is calculated; the others are from IBM. None of these numbers is a measurement; run 2 in `docs/hardware-runs.md` measures the speed of LTO-5.

**What cannot be used.** Everything is LTFS, so tapeshelf uses nothing that LTFS cannot. The log, the API, the pages and the jobs say the same sentence about it, with the reason. tapeshelf never formats, erases or writes a tape that it refuses.

- LTO-4 and older, drives and tapes: they have no partitions, which LTFS needs.
- A tape of a generation that the drive cannot write. If the drive can read it, its files can still be restored.
- WORM tapes, which can be written only once. LTFS does not support them.
- M8, an LTO-7 tape that was formatted with 9 TB for an LTO-8 drive. tapeshelf reads one in an LTO-8 drive, and never writes or makes one.
- LTO-10 drives that are not from IBM, because LTFS has no support for them so far.
- Every drive that is not LTO, and a generation that is newer than this version of tapeshelf.

A refused drive is listed on the page Drives, in the setup and in the API, and nothing is ever sent to it.

**A new LTO-9 tape is calibrated first.** The drive measures each new LTO-9 tape when it is loaded for the first time. That is normal and happens once in the life of a tape. It usually takes 40 minutes, and up to two hours.

- tapeshelf says so wherever it speaks of the drive, with the time since when it has been seeing it. Nobody can say how far it is.
- Nothing disturbs the drive meanwhile: tapeshelf asks only whether it is ready, and refuses to eject the tape. If the tape is taken out or the power is cut, it begins again.
- A job that waits for a blank tape goes on by itself afterwards. It can be cancelled, and tapeshelf can be stopped and started: the drive goes on alone.
- The plan and the last step of the setup count 40 minutes for each new tape. A drive that says nothing about it is believed to calibrate when a tape is not ready after five minutes.

**A network of one gigabit** gives about 110 MB/s. That is enough for LTO-5 to LTO-7. A drive of LTO-8 or newer would stop and go back again and again, which wears the tape, so the files are copied to `/staging` first. They are written from there at full speed, if that disk reads faster than the lowest speed of the drive.

## Collections

A collection is a set of folders under `/storage` that share their own tapes and one way of being written. A tape never holds two collections. There are three kinds, fixed once anything is on tape:

| Kind | What it does | Typical use |
| --- | --- | --- |
| Archive | Every file that ever appeared is kept. New files go to the open volume until it is full, then Vol. N+1 starts. | Things that arrive and don't change |
| Snapshot | A chain starts with one full copy; later snapshots add only what changed (deletions recorded). The settings of the collection say how many tapes a chain may take, at first one. When its tapes have no room for the next snapshot, a new chain starts on a new tape. | Work in progress you may want to roll back |
| Photos | An Archive plus a small preview of every image and video, kept in tapeshelf and on each tape. | Photos and home videos you look for by eye |

Two collections never have the same name, because their tapes would look the same on the shelf. Capital letters, the number of spaces and the way an accent is stored make no other name: "PS5 Games" and "ps5  games" are the same, "Zdjęcia" and "Zdjecia" are not. A stopped collection keeps its name, because its tapes stay. The message about a taken name is next to the field, and what was typed stays there. A catalog from before this rule can have the same name twice. Both collections work as before, and all their other settings can be changed; only a new name has to be a free one. The name on the labels is a setting of its own and is not checked.

### Folders

- A folder belongs to one collection at most. Inside it there can be a folder of another collection: **the nearest folder above a file decides**. So `/storage/projects` can be a snapshot while `/storage/projects/old-2015` is in an archive.
- A folder without its subfolders stands only for the files directly in it. For everything below, the next folder above decides.
- A collection cannot have a folder that another one of its folders contains already.
- Folders can be left out on purpose. An exclusion follows the same rule: it can be inside a folder of a collection, and a folder of a collection inside an exclusion. A folder cannot be both.
- When a folder leaves a collection, or goes to another one, nothing of it waits for a tape in the old collection any more. What is on tape stays in its catalog. The new collection writes the files to its own tapes, also those that a tape of the old one has.
- This is not possible while a job of a collection that would lose files is running.
- Nothing of this changes a file on the NAS.
- Some names are left out wherever they are, by patterns; see the next section.

### Names that are always left out

Caches of programs, the bins of desktops and the notes that file browsers leave behind are never worth a tape. A list of patterns leaves them out of every collection.

- **One list for all collections.** It is on the step Your data of the setup and on Settings › Catalog, as chips that can be removed and a field to add one. A new catalog has the names of the table below. The list keeps its order, has at most 100 patterns, and can be empty. No environment variable sets it, as none sets the folders that are left out on purpose.
- **What a new catalog has on it**, and why. Only names that a system or a program gives to a folder of its own are on it, because somebody's own files must not be left out by surprise:

  | Names | What is in there |
  | --- | --- |
  | `node_modules/`, `.cache/`, `*.tmp` | what programs download or calculate, and make again |
  | `.Trash*/` | the bins of Linux desktops and of macOS |
  | `Thumbs.db`, `.DS_Store` | notes of the file browsers of Windows and macOS |
  | `@Recycle/`, `@Recently-Snapshot/`, `.@__thumb/` | QNAP: the bin of a share, its snapshots, and small pictures |
  | `#recycle/`, `#snapshot/`, `@eaDir/`, `@tmp/` | Synology: the bin of a share (also on TerraMaster), its snapshots, small pictures and other data about files, and temporary files |
  | `.zfs/` | ZFS, such as on TrueNAS: the snapshots of a dataset |
  | `.recycle/`, `.Recycle.Bin/` | the bin of a share of Samba, and that of the plugin Recycle Bin of Unraid |
  | `$RECYCLE.BIN/`, `System Volume Information/` | Windows: the bin of a disk, and what the system keeps about it |
  | `.Spotlight-V100/`, `.fseventsd/`, `.TemporaryItems/` | macOS: the index of the search, the journal of changes, and temporary files |
  | `lost+found/` | ext4: pieces of files that a repair of the file system has found |

- **An older catalog gets a longer list only if nobody has changed its own.** The first six names came to every catalog, because there was no list before. The others come with an update of tapeshelf if the list still is exactly those six in their order. A list that somebody has changed, also an empty one, is never changed by itself; the user guide has the names, to add them by hand. The new names count from the next scan, as if somebody had added them, and the box names them until then.
- **A pattern is a name, not a path, and matches at any depth** below the storage folder. One that ends with `/` matches folders, any other one files. `*` stands for any number of characters, also none, and `?` for one; every other character stands for itself, also `[` and `\`. Capital letters are not the same as small ones. A pattern has no `/` except at its end, is not `.` or `..`, has at most 255 bytes, and has a character besides `*` and `?`, so that no pattern leaves out everything. Spaces at its ends are removed, and a pattern that is there already is not added again.
- **A folder that a pattern matches is left out with everything in it**, as a folder that is left out on purpose, and the nearest folder above a file still decides. So a folder of a collection inside it is archived, and so is a folder of a collection that a pattern matches, because somebody has chosen it by its path. A file that a pattern matches is left out in any folder. The marker `.tapeshelf-item` is never left out.
- **A scan does not record what a pattern matches**: it gets no place in the catalog, no item, and nothing of it waits for a tape. The scan still lists these folders, to count them, and the totals of folders in no collection, from which suggestions are made, have their files, as they have those of folders that are left out on purpose. Folders with snapshots are the exception.
- **No scan looks into a folder with the snapshots of a NAS that is left out.** Such a folder has the whole share once for each snapshot, so with 20 of them a scan would list 21 times as many folders, and the amount would be larger than the share.
  - tapeshelf knows these folders by three names: `@Recently-Snapshot`, `#snapshot` and `.zfs`. It does not matter whether a pattern leaves one out or somebody has done it on purpose. Any other folder that is left out is counted as before, also one with snapshots under another name.
  - If a collection has a folder inside, the scan goes the way to that one and passes by all others.
  - Nobody knows how much is in there. So the pattern has no amount: the box names it and says why, and the API has it in a list of its own. The totals of the folders around it do not have these files either.
  - For what a tape has of such a folder, nothing is different: it leaves its collection, it is never deleted or missing, and it can be restored.
- **A change counts from the next scan**, as a new folder does, and starts none. Until then, nothing in the catalog changes, and the box says that the next scan counts the new pattern.
- **What a new pattern matches leaves its collection at that scan**, as the files of a folder that leaves it: nothing of it waits any more. What a tape has stays in the catalog, in the version that the tape has, and is "not in the collection any more"; what no tape has is forgotten. These files are not deleted, moved or changed in "What changed", and the next snapshot does not have them, while the snapshots before keep them. While a job writes the collection, the scan leaves its files as they are, and the first scan after the job takes them out.
- **What a pattern does not match any more**, because somebody has removed it, comes back with the next scan, as files come back to a folder: new if no tape has its content, and with nothing to write if a tape has it.
- **Nothing on the NAS or on a tape changes because of a pattern.** tapeshelf never deletes, moves or rewrites a file that a pattern matches.
- **A restore does not ask the patterns.** What a tape has can come back, also a file that a pattern matches now. Restored into its old place, the next scan leaves it out again.
- **How much they leave out** is counted by every scan that ends complete or incomplete, in the whole storage folder: also in folders of no collection, but not in folders that are left out on purpose and not on cloud mounts that the scan has not listed or in what it could not read. If it could not read a folder that a pattern leaves out, the box names the pattern and says that its size is not known; that is no problem. A file counts once: in a folder that a pattern leaves out, for the pattern of the nearest such folder; otherwise for the first pattern in the list that matches its name. Folders with snapshots are not counted, see above. The box shows the bytes of all patterns together, and when that scan began. A pattern that was added since then is "counted at the next scan", and one that was removed does not count any more. A scan that was cancelled or interrupted keeps the numbers of the one before. The API has them for each pattern.

### Settings and their defaults

| Setting | Choices | Default |
| --- | --- | --- |
| Copies | 1 or 2; 3 only through the API | 1. For Archive and Photos, whose files may exist nowhere else, New collection, the settings of a collection and its card on Collections suggest 2 as long as it keeps 1; Snapshot gets no suggestion |
| Colour on the labels | magenta, blue, orange, violet, green, teal, red, gray | the first that no other collection has |
| Item depth | 1 to 3 | 1 |
| Files that go into packs | off, or below a size up to 16 MB | below 1 MB |
| Size of a pack | 256 MB to 4 GB | 1 GB |
| New items | go on tape by themselves, or wait until they are ticked | go on tape by themselves |
| Start a new volume | any amount, or from a size on | at 50 GB |
| Keep a volume open | above any free space | above 50 GB |
| Fill gaps | on, off | on |
| Snapshot | every 1, 3 or 6 months; only changes or everything | every 3 months, only changes |
| Tapes of a snapshot chain | 1 to 32, on the settings page and in the dialog for a new collection. See "What is written" in "Taking a snapshot" | 1 |
| Previews, only of the kind Photos | 96, 160, 256 or 400 px; keep all, 10, 5 or 1 years, or none on the NAS | 256 px, all |
| GPS position of photos | saved or not | not saved |
| Exporter, not of the kind Snapshot | none, or an address; how long to wait, 1 to 60 minutes; how large its answer may be, only through the API | none; 10 minutes; 8 GiB |

- **The same setting has the same words everywhere**: in the dialog for a new collection, on its settings page and on its card in the setup. The dialog has every setting of the page, behind "More settings", so also the places of the copies. Only two are missing there: the name on the labels, which is the name of the collection until somebody wants another one, and the exporter, which somebody sets up for a collection that is there. The card has only what matters at the beginning, and "All settings" leads to the rest. Of more than 100 folders, it names the 100 largest and says how many more there are; the settings page has them all.
- Next to the place of a copy, "Add a place" opens "Places & trips" in another tab, so that nothing is lost that somebody has typed. The new place is on the list at once, and what is typed and chosen stays.
- Two collections may have the same colour. When all eight are taken, a new collection gets the one that the fewest collections have, and of several the first in the order of the table. A stopped collection counts too, because its tapes stay on the shelf. The colour of a collection changes only when the user changes it; labels that are printed already keep theirs.
- "Stop archiving" writes nothing new. A job that is writing comes to its end. It can be undone.
- A collection can be deleted only as long as it has no tape, not even a lost or an empty one.

### Items

- An item is the unit that is never split across tapes: a file or folder at a configurable depth (1–3 levels), or any folder containing a `.tapeshelf-item` file.
- Changing the depth re-plans only what isn't on tape yet.
- Small files are packed into tar packs (defaults: files under 1 MB, packs up to 1 GB, both configurable). A pack never mixes items. Restoring one small file reads only its bytes inside the pack. 0 as the size of small files turns packs off.
- The only thing ever split is a single file bigger than a whole tape; it continues on the next volume and both tapes say so.

**Which item a file belongs to**

- The depth counts from the folder of the collection. At depth 1, every folder directly in it is an item with everything inside, and every file directly in it is one too. At depth 2, the items are one level further down, and every file above that level is an item of its own.
- A marker always wins. The nearest folder above a file with a `.tapeshelf-item` decides, whether it is above or below the depth. Its content does not matter. A marker in the folder of the collection itself makes all of it one item. The marker is archived like any other file.
- If a collection has two folders inside each other, the nearer one counts for the depth. What lies in between and belongs to another collection, or is left out, is not a part of the item.
- Snapshot collections have items of depth 1 and the default packs. There is no setting for it. An item says only which small files share a pack: what a snapshot writes is planned for one tape as a whole, never item by item for several.

**When the depth, a marker or a folder changes**

- An item of which nothing is on tape is made anew from the rules of now.
- An item of which a job has written something, even a single file, keeps all the files that it has, also those that still wait. So the rest of an item that is half on tape is not torn apart. It goes to the same tape if there is room, and otherwise together to the next one.
- A new file follows the rules of now. With the same settings as before, it joins the item that is on tape, as an addition to it. What waits of an item always goes to one tape together. Nothing that is on tape is written again.
- A file or folder that was moved or renamed belongs to the item of its new place. Its content is still on tape, so it does not wait. This does not count as "written" for the item of the new place: if that changes later, the file follows.
- Nothing changes while a job of the collection is writing. It is made up for right after the job.

**What goes into a pack**

- Only files that still wait are grouped, so a pack on a tape never changes. The packs follow the order of the folders, and the same files always give the same packs.
- A pack has at most 20,000 files.
- A file that is an item of its own is not packed, however small it is, because it would be alone in its pack. For a folder with thousands of small loose files, put a `.tapeshelf-item` into it.
- A name that a tape cannot hold, for example one with a line break, with invalid UTF-8 or longer than 255 bytes, is no reason to leave a file out: the file goes into a pack, whatever its size is and also when packs are off. If the folder of the item has such a name, the pack goes into the nearest folder above that a tape can hold. Such a file of 16 MiB or more is alone in its pack.
- A pack is a plain tar file, and its files have their whole path below the storage folder. `tar -xf` unpacks it without tapeshelf.
- Packs are called `pack-0001.tar`, `pack-0002.tar` and so on, counted over the whole volume. A file or folder of the user with such a name goes into a pack itself, so one is never in the way of the other.
- A file that changes while it is read, is gone or cannot be read is left out of its pack, without a trace. The other files of the pack are archived. The same goes for a file that has grown since the last scan. It is written again at the end, in another pack.

**The preview of settings** comes from the last scan and changes nothing. For a folder that is in no collection yet, only the number and the size of its files are known, for the first three levels of the storage folder. Then the numbers are estimates, and nobody knows about markers. The number of tapes follows "Filling tapes", also for what does not start yet, and where the items are not known exactly, it goes by size alone.

### Choosing what goes on tape

Everything in a collection goes on tape. For an Archive or Photos collection, the owner can keep items for later, one by one or by folder. Screen: `design/screens/ChooseItems.html`, opened with "Choose items" from Collections, from the settings of the collection and from Files.

- **Ticked** is the normal state: the item waits for a tape as soon as it has something that no tape has.
- **Later** means that the item stays in the collection and is scanned, searched and shown, but nothing of it is written. It is the same word and the same idea as "Later" for a whole collection in the plan of the setup: kept and watched, but no tape is planned for it.
- **What counts.** A later item counts for the size and the number of items of its collection, because it is there. It does not count as waiting: not for the threshold of a new volume, not for the tapes to buy, not as "new or changed" on What changed, and not in "Waiting to be written" on Overview. Wherever the waiting amount of a collection is shown, its later amount stands beside it, as "1 item for later · 38 GB" with a link to the choice. Collections adds "new since Dec 2" if all of it is new, which means that a scan found it after the first tape of the collection was formatted. It leaves that out if the items are older, or so many that this would take long (more than 200 files). A collection without later items shows nothing of all this.
- **New items** go on tape by themselves, or they wait as "later" until the user ticks them. This is a setting of the collection, "New items"; the first is the default. The second is for a collection that is archived by hand, for example a year of films when it is over. A new collection has the same setting, behind "More settings": if its items wait, nothing is queued before something is ticked, and "Create collection" leads to "Choose items". Until the first scan has gone through the folders, that page says so, offers "Scan now", and shows the items by itself when the scan is done.
- If something of an item is on tape already, "later" holds back only what is new or changed in it. What is on tape stays there, and copies of that tape are still made. An item that is completely on tape has no choice to make. If something in it changes afterwards, it is what it was before: ticked, unless it was kept for later.
- The choice belongs to the item, not to a job. It applies to the next job, and to one in the queue that has not begun, whose size changes with it. A job has begun when it makes its list, with its tape in the drive; until then it follows, also while it waits for a blank tape. A job that is writing finishes with the items that it had: they stay ticked, and a choice for them or for a folder above them leaves them alone. "Start now anyway" writes only what is ticked.
- If a choice leaves nothing for a job in the queue that has not begun, the job leaves the queue, and the number of a new tape that it had is free again. If it was waiting for its tape already, it is in the history as cancelled. If something is left, the job stays and writes it, also if that alone would not be enough for a new volume. Ticking something later queues a volume again by the rule of the threshold.
- A folder can be ticked as a whole. Afterwards the items in it have the choice, not the folder, so a new item follows the setting of the collection.
- A choice that somebody else has saved is never overwritten: whoever saves second is told, and sees the new state first. A scan in the meantime is no reason to refuse. What it has found in a folder that was ticked as a whole is ticked with it.
- Nothing changes before "Save". Until then the page says how much goes on tape and how much it was, how many tapes that takes, and that the job in the queue follows.
- The choice of an item stays when the item is renamed or moved inside the collection, and when it disappears from the NAS and comes back. An item that the rules make anew, after another depth or a marker, is later if any item that it replaces was later.
- Files that move into an item which is there already have its choice from then on.
- A later item that is deleted from the NAS before it was written is gone, as any file that no tape has. What changed counts it there. If nothing is left of a whole folder, tapeshelf asks first: files that are kept for later are on no tape like the others, and the question counts them. See "Scans", "An emptied folder".
- A collection that is "Later" as a whole or stopped plans no tape, whatever is ticked. Its choice is kept for the moment when it starts.
- A Snapshot collection has no such choice, because a snapshot is the state of everything. To keep a folder out of it, leave the folder out. If another collection becomes one, which is possible as long as nothing is on tape, its choice is lost.
- **In the setup** there is no choice of items, only "Later" for a collection. Who wants only a part of a collection on its first tape ticks "Later" there, chooses the items on Collections afterwards, and starts the collection from Overview.
- **What the page shows in other states.** With nothing ticked: "Nothing of this collection goes on tape", and which job leaves the queue. With nothing that waits: the list is empty and says that everything is on tape and that new items appear after the next scan. During a scan: the sizes are those of the last finished scan, and a line says so. While a job of the collection writes: its items are shown as being written and cannot be unticked. If the job begins while the page is open, Save stores the rest of the choice and leaves those items ticked.
- **What is not saved** lives only in the open page. It stays there when the user opens another folder, turns a page of the list or filters, and it is gone when the page is left. The list goes by the saved choice, so a row stays where it is when its box changes.
- **If somebody else has saved in the meantime**, the page shows the new state with the changes of its user on top of it, says so, and saves nothing. "Save" once more stores both, and "Discard my changes" takes one's own back. A changed item that is not there any more is dropped, and the page says how many.
- **At most 1,000 single changes** fit into one choice. A folder as a whole, or everything that a filter finds, counts as one, and takes the place of the single ones in it. A change above that is not taken, and the page says what to do.

### Filling tapes

- A new volume starts when a threshold has piled up (e.g. 200 GB waiting), or when the user presses "Start now anyway". Items that are kept for later do not count.
- A volume stays open while it has more than a threshold free (default 50 GB); below that it is closed for good and can be copied.
- If the next item doesn't fit, smaller items of the same collection fill the gap first (configurable).
- Duplicates are skipped only inside a collection, so restoring one collection never needs another collection's tapes. If the file that is read for several with the same content has changed or cannot be read, the job reads another one of them.

**In which order**

- The oldest item comes first: the one that tapeshelf found first. The gap gets the next items in this order that fit, and not the largest ones. So what was found together stays together.
- An item that did not fit is the oldest the next time. It is the first one on the next new volume, so smaller items cannot pass it for ever.
- If several volumes are open, the one with the smallest number is filled first. Only what waits of an item of which an open volume has something goes there before everything else.
- Without filling gaps, a volume ends at the first item that does not fit, and is closed when the next volume begins.

**When something starts by itself**

- The same amount has to wait before tapeshelf adds to an open volume by itself. Otherwise somebody would have to insert a tape for every new file.
- Each new volume needs the amount for itself. With 3 TB of photos and a threshold of 200 GB, two LTO-5 tapes are written, and the last 180 GB wait for 20 more.
- **tapeshelf looks again** when something has changed that can matter: a scan has ended, somebody has saved a choice or a setting or has taken a collection back from "Later", a job has ended, a blank tape or a drive is there, and after every start of the program. It never asks every few minutes.
- **There is one write job for each collection at most.** It writes as many volumes as it needs. When it is done and enough is left for another one, for example because new files have come meanwhile, the next job is added. It does not matter what happens at the same time, such as two clicks or a scan that ends during a restart.
- **A job that has not begun follows** what later scans find, like it follows the choice of the items. If nothing is left to write, it leaves the queue.
- **The first tape is for the user to start.** As long as the library has no tape, nothing is added by itself, however much waits and whatever is in the drive: the user sees the plan first, and a blank tape may be there for something else. "Start writing tape 1" at the end of the setup begins the library, and after "Skip" the same button on the page First tape, or "Start now anyway" or "Add to queue" for one collection. From the moment when that tape is formatted the others follow by themselves, in the order of the plan.
- **Not before the setup has ended**, also if the library has tapes already because its catalog was read back from them.
- **Not during a scan**, and not after one that was cancelled, interrupted or failed. Only at its end is it known which files are new and which have only moved. A scan that could not read some folders has come to its end.
- **Not after the catalog was recovered, before a scan has found the files of the collection.** What seems to wait may not be there at all; see "Recovering the catalog".
- **Not without a blank tape.** If all blank tapes that somebody has counted are promised to jobs, a collection that needs a new one waits, and says so. If nobody has counted them, tapeshelf does not know, and adds the job, which asks for a tape then. A blank tape in a drive counts in any case.
- **A job that has ended without its work does not come back by itself.** It was cancelled or taken out of the queue, has failed, could write nothing of what waits, or was finished without files that could not be reached. Otherwise it would ask for a tape again a moment later. The collection waits until one of these has happened:
  - somebody presses "Add to queue" or "Start now anyway";
  - somebody saves another choice of its items or other settings, or it was "Later" or stopped and is active again;
  - as much again as the threshold has piled up on top of what waited then.
- **By hand**, everything goes except what is impossible: a stopped collection, no drive that can write, or items that fit on no tape. "Start now anyway" for a collection that is "Later" also takes it back: what is new in it is written by itself from then on.
- **The order.** Jobs are added in the order of the plan for the first archive, and then the oldest collection first. Jobs that somebody adds go to the end of the queue. A change of the plan does not move jobs that are in the queue, because each of them has its tape number already; the page Jobs changes their order.
- **What is not queued yet** has a list of its own on the page Jobs, below the queue. Each collection in it has its reason: how much is missing, "needs a blank tape", "later" and so on. Overview, Collections and What changed say the same about a collection; see "What Overview says". Copies that are missing are there too, see "Copying a tape". Snapshots have a schedule instead and are not in the list; see "The schedule of the snapshots". Only the second copy of the last one is there while nothing writes it.
- **A dry run** (only in the API) says what "Add to queue" would do at this moment: the volume with its tape, size and time, the volumes after it, and what is kept for later or too large. It is the same calculation as that of the job. It also refuses for the same reasons.

**What is larger than a tape**

- A single file begins on a new tape and fills it. It continues on the next volume at once, whatever the threshold says. Other items follow its last part, and this volume stays open like any other.
- On the tape, its part is in pieces: files of 1/50 of the tape, 28 GB on LTO-5. If the tape ends earlier than expected, or somebody cancels the job, only the last piece is lost, and the file goes on behind the one before it. What a job has written of it before it was cancelled is read back first, also if nothing more of it fits there.
- An item that is larger than an empty tape, and not a single file, is never written as it is. It is reported, does not count as waiting for the threshold, and everything else is written. What helps is a larger item depth, a `.tapeshelf-item` in the folders inside it, or larger tapes. The same goes for a single file whose name a tape cannot hold, because it has to be in a pack.

**How much fits**

- A tape holds less than its data sheet says: LTFS leaves 1,425 GB of an LTO-5 tape for files. "Generations" has the others. With LTO-10, the plan counts tapes of 30 TB, and one of 40 TB as soon as it is in the drive.
- 0.5 % of a tape is never planned, because a drive reports the end early. The index of LTFS, `/_tapeshelf/` with the manifest, the catalog copy and the previews, and the headers in the packs are counted too. All of this is an estimate on the safe side. Compression is not counted.
- A plan changes with the files on the NAS and with the space that is really left on a tape. So a job makes it again before each volume.

### Taking a snapshot

A snapshot is the state of all folders of the collection at one moment. Each one has a job of its own, which is a write job with a few more rules.

**What is in it**

- First the command of the collection runs, if it has one, for example to dump a database. Then a scan looks at the folders, and what it has found is frozen. Nothing that comes later gets into this snapshot. Its time is the one at which the scan began.
- **What is deleted comes from the scan alone,** with all the rules in "Scans". The job never takes a file for deleted because it cannot find it.
- **It waits until each folder is there.** If a share is not mounted, or if a folder is empty that had files at the last scan, the job says so and tries again for 6 hours. If somebody has emptied the folder on purpose, the next scan settles it. "Finish without a snapshot" ends the job.
- After the catalog came back from the tapes, it also waits until a scan has found at least half of the files in each folder. See "Recovering the catalog".
- A file that has changed since the scan, or that cannot be read, is not in the snapshot: neither its old nor its new content would be right. The log names it with the reason when the snapshot is complete, also if a scan has found the change before the job came to the file, and the page Snapshots has the number. A file that one tape did not get and the next one has is not named. The log has room for the first 20 of these files, and says if there are more. The next snapshot has it again.
- **The old content of such a file can be on a tape of the chain all the same,** because another file has the same content. Then the snapshot has the file as it was, and the tape says so, also if a scan has found the new content before the tape was written.
- Of several files with the same content, one is read for all of them. If that one has changed or cannot be read, the job reads the next one instead, after all other files, until one has given the content. Then the snapshot has all of them as they were. Only if none can give it are they left out, and the log has the reason of each. The same holds for the second copy.
- If the job waits for a tape and there is another scan meanwhile, it freezes what that one has found.

**What is written**

- The first snapshot of a chain is a full copy. A later one adds each content that the chain does not have yet. A file that was moved, or is as it was in an older snapshot, is not written again. If nothing has changed, there is a snapshot all the same, and only the description of the tape is written.
- With "everything" in the settings, each snapshot writes all files, also to a tape that has them. A new tape then always begins a new chain, except for the rest of a snapshot for which the tape before had no room.
- **A chain takes as many tapes as the setting "Tapes of a snapshot chain" says, at first one.** Before anything is written, the job decides whether the snapshot fits on the last tape of the chain, with the same rule for the room as every other job. If not, a new tape begins, and the old one is closed and kept. The new tape goes on with the chain and gets only what the chain lacks, if the chain may take another tape. Otherwise it begins a new chain with a full copy. So with the setting at 1, a chain never spans two tapes.
- **A chain does not go on** when one of its tapes is lost, damaged, suspect or has failed its check, when the catalog does not know the names of the files on one of them, when the user wants nothing more on its last tape, or when the next tape is of another generation. It does not matter where the earlier tapes are, because nothing is read from them. A lower number in the setting ends a chain that has more tapes than that. A higher one lets the newest chain go on.
- A file that a check could not read on an earlier tape is written again with the next snapshot, as on a chain of one tape.
- If the last tape has no room and nothing at all has changed, no new tape begins, and there is no snapshot. The log says so. If something was only deleted or moved, there is a snapshot on a new tape, although no file is written for it.
- If the tape ends earlier than expected and the chain may go on, what the job has written and read back stays there, and the next tape of the chain gets the rest. The snapshot then needs both tapes. If the chain may not go on, what the job has written is taken off the tape, and the whole snapshot goes on a new one. In both cases, the old tape keeps its snapshots, and each of them is whole. If the tape is damaged, it can keep files that belong to no snapshot.
- What is written for one snapshot has to fit on one new tape, also in a chain of several. If even a new tape has no room for that, the job fails and says so. What helps is a larger tape, or fewer folders in the collection.
- If an earlier tape of the chain is lost while the job writes, the snapshot would lack files there. So it goes as a full copy on a new tape.

**What the number of tapes means**

More tapes for a chain mean a full copy less often, and more snapshots that need the same tapes. So tapeshelf says in numbers what a choice means, from the catalog alone:

- **The room for changes** is what the tapes of a chain hold, by the rules of "How much fits", less one full copy as large as the folders are now.
- **The snapshots of a chain** are counted whole, tape by tape: the full copy, then as many snapshots of changes as fit after it, then as many as fit on each further tape. The end of a tape stays empty. For 1,300 GB on LTO-5 with 30 GB of changes each time, these are 4, 51 and 98 snapshots on 1, 2 and 3 tapes. More than 100 are not counted.
- **The same number of snapshots can lack files if one tape is lost**, because all of them may need the tape with the full copy.
- **A new full copy comes after that many snapshots**, so with one every 3 months every year, every 12 and every 24 years. From this follows how often each copy takes a new tape.
- **What a snapshot adds** is the average of what the last snapshots of changes wrote, at most 8 of them, on whatever tape they are. If there is none yet, but one full copy, it is what has changed since then, as soon as half of the time to the next snapshot has passed, counted for the whole time. Before that nobody can know it, and tapeshelf says so.
- With "everything" in the settings, every snapshot is a full copy, so the number of tapes changes nothing in these numbers.
- **The size of a tape** is that of the generation that the drive writes. Without such a drive, everything is counted with LTO-5, and tapeshelf says that this is an assumption.
- **A collection that is larger than one tape gets no snapshot**, whatever the number of tapes says, because a full copy is not divided. The numbers then say how many tapes it would take, and from which generation on it fits on one.
- **Little room for changes** means that a chain has 8 snapshots or fewer. As long as nobody knows how much changes, it means that less than a quarter of a tape is left for changes, which is so from about 1,060 GB on LTO-5.

**What the pages say about it**

- **The settings of a snapshot collection and the dialog for a new one have the number of tapes**, and below it a table for 1, 2, 3 and the chosen number: how often a new full copy comes, and how many snapshots one lost tape damages. The settings count again as soon as the number, the interval, the content of a snapshot or the copies change, before anything is saved. "How this is counted" has the room for changes, the new tapes of all copies together, and what the numbers follow from.
- As long as nobody knows how much changes, the table has only the room for changes, and says that the rest is known after the first snapshots. If a folder has no size yet, there are no numbers at all.
- **Before another number is saved**, the settings say what the next snapshot does then, if it is something else than now: it goes on on a new tape with only the changes, or a new chain begins with a full copy. A higher number while the last tape has room says that the chain goes on when that tape is full.
- **If a full copy fits on no tape**, the settings and the dialog say so, how large it is, how much a tape holds and what helps: fewer folders, two collections, the kind Archive while the kind can still change, or a larger tape with the first generation that is enough. The dialog says the same when it adds folders to a collection of snapshots. The collection can be stored all the same: a larger tape may come.
- **If a chain has little room for changes**, they name more tapes for a chain, a longer interval, two collections and a larger tape. The number stays at 1 until the user changes it.
- The setup does not ask for the number, and its plan says on how many tapes the changes go if somebody has chosen more than one. The page Snapshots shows the number among the settings.

**When it counts**

- A snapshot exists when everything was read back from the tape and the tape describes it. Until then no page shows it. After a restart or a power cut, the job goes on with the same snapshot.
- A job that is cancelled leaves no snapshot. The files that it has written and read back stay on the tape, and the next snapshot uses them.

**The command before it**

- It is one line for a shell, and runs as root in the container for at most an hour. It is killed together with all that it has started. If it fails, the job stops before it has touched a tape, and waits for "Run it again".
- The log of the job has the last lines of its output, at most 20. Neither the command nor this log is on any tape, because a password can be in them.
- It comes only from the settings of the collection, and never from something that a scan or a tape has. `docs/install.md`, "Tokens for scripts", says who can set it.

**The schedule of the snapshots**

- **The next snapshot is on the same day of the month**, 1, 3 or 6 months after the last one, at 02:00 in the time zone of the server. If that month is shorter, it is its last day. Only the last snapshot counts: after Jan 31 come Feb 28 and then Mar 28, not Mar 31. On a day without 02:00, because the clocks go forward, it begins at 03:00.
- **The last one is the last complete snapshot, however it began**: by the schedule, with "Snapshot now", with "Run now" or with the API. So the date moves with each of them, also when a tape was late. Nothing is added to make up for anything.
- **Its job is in the queue from the beginning**, as "scheduled". It says which tape it needs and about how much it writes. Both follow the scans, the settings and the tapes until the day. If it needs a new tape, it has no number yet and no blank tape is promised to it: those are for the jobs that begin before it.
- **"About 31 GB changed" comes from the catalog alone**, so from the last scan. Nothing is read for it. The job scans once more before it begins.
- **There is one job for each collection at most.** It has joined the queue, or it is scheduled, but never both. With another interval it moves at once. If the new date has passed, the snapshot is taken in the next night at 02:00 and not in this moment.
- **"Snapshot now" begins the scheduled job early**, before the rest of the queue. Without one, it adds a new job at the end of the queue.
- **If the server was off on the day**, the job joins the queue when it starts again. After a year there is still one snapshot and not four, because the folders are only what they are now. The next date comes from that one.
- **A snapshot that did not happen is skipped.** If somebody takes the scheduled job out of the queue, the next one is an interval after its date. If the job was cancelled, has failed or has ended without a snapshot, the next one is an interval after that moment. So nothing asks again a minute later, and the schedule does not end. A snapshot that somebody has begun before the date of the schedule and then cancelled changes nothing: the date stays.
- **The schedule rests** while the collection is stopped or kept for later, and while no file is in its folders. When the collection is active again, the date is the old one, or the next night if that has passed. There is no "only by hand" besides this.
- **The first snapshot has no date.** It is added by itself as soon as the collection has files, a scan has ended and there is a blank tape, in the order of the plan and with the rules of "When something starts by itself". So nothing begins before the setup has ended and the first tape of the library was started. If that job ends without a snapshot, the next try is an interval later.
- **The user is asked for the tape in the morning**, also without quiet hours; see "Notifications". If the tape is in the drive already, the snapshot is done by then.
- A snapshot with a date more than a day ahead was taken while the clock was wrong. It does not count for the schedule.

**The page Snapshots**

- It shows each chain with its tapes: what every snapshot has added, how full each tape is, and how many more snapshots like the last ones fit. The newest chain comes first. The chain on a tape that was retired or replaced stays in the list, because it is history.
- **A chain on several tapes is one chain.** It has a bar for each of its tapes and one table, in which the snapshots stand below the tape on which they are. There the page says which other tapes of the chain they need, as the catalog counts it: a snapshot whose files are all on two tapes does not name the third. The page also says how many tapes the chain has and may have, and whether the next tape goes on with the chain or begins a new one with a full copy, for the same reasons as the job.
- **"If one tape is lost"** says for each tape of the last chain how many snapshots would be gone and how many would lack files, with a link to the page that marks it as lost. "Most files" is said only if the catalog counts more than half. With a second chain, a lost tape costs no snapshot that the other one has, so the page only names the snapshots with one copy.
- **The form for a restore names the tapes** in the order in which the job asks for them, also for a folder inside a folder of the collection if the address has one. If the chain has a tape that is not needed, the page says that too.
- **Collections and Tapes name the chain** of a tape that goes on with one. The details of a tape have its place in the chain, the earlier tapes that its snapshots need, and the later ones whose snapshots need it.
- A chain on a tape that is lost, damaged, suspect or not at home says so, and what that means for a restore. Nothing more is written to such a tape, so the page does not say how many more fit.
- Above the chains stands why there is no next snapshot, if there is a reason: a job takes one now or waits for a tape, the collection is stopped or kept for later, no file was found yet, the NAS has not been seen since the catalog came back from the tapes, or the last one was skipped.
- The second chain has its own place in the list, with "copy 2" beside its tape. It says for each snapshot how many files are missing there. What it waits for stands above the chains, after the state of the first one. If a job waits for a tape, or asks about the one in the drive, the page leads to "Insert a tape", as every other page does. If some snapshots are on one tape only, the page says how many, and on which tapes.
- **What changed is the same in both chains**, and so are its links: the snapshot compared with the one before it, also on a tape that lacks that one. What such a tape got is in "Written", so a snapshot with "0 changed" can have written the changes of the one that this tape missed, as a full copy on a new tape writes everything.
- "Take a snapshot now" rests while a job for a snapshot is in the queue. "Snapshot now" on Overview and Collections does the same.
- A page that stays open shows each new snapshot by itself. What somebody has chosen in the form for a restore stays.
- **Each number of files is a link to these files:** what was new, changed or deleted, what was left out, and the folders as they were. "Looking at the past" says how that works. A full copy on a new tape is compared with the snapshot before too. Only the very first one has nothing to be compared with, and says "everything".

`docs/tape-format.md`, "Tapes with snapshots", says how each one can be put together without tapeshelf, from its tape and the others that this one names.

### The second copy of snapshots

With 2 copies in the settings, each snapshot goes on two tapes, and each of them belongs to a chain of its own. No tape is copied to the other one: both are written from the NAS, one after the other.

**What a snapshot is**

- **The first chain decides.** A snapshot is frozen once, and counts as soon as the first chain has it, whatever becomes of the second one. The next date of the schedule comes from that moment too.
- **The second chain gets the same snapshot**, with the same time and the same list of files. The command does not run again, nothing is scanned, and nothing that is new since then gets in. So what the command has written must stay on the NAS until the second copy is done.
- **A file that has changed or was deleted on the NAS since the first write is missing on the second tape.** tapeshelf cannot write its old content any more, and does not write the new one under the date of the snapshot. The snapshot itself stays whole on the first tape. The log names the first 20 of these files, and the page Snapshots, the API and the second tape have their number. The sooner somebody comes with the second tape, the fewer these are.
- If a later snapshot brings such a content to the second tape after all, it is not missing there any more.

**When it is written**

- Its job is added by itself as soon as the snapshot is complete. It waits for its tape without holding up anything: other jobs use the drive meanwhile. The tape of the first chain stays in the drive, so the next snapshot still begins at night without anybody. Whoever has the second tape ejects the first one.
- **If tapes that no job needs come out by themselves** (off at first; see "A tape that no job needs"), the tape of the first chain is one of them: the job for the second chain does not need it. It stays in only if the next snapshot begins within a day after it would come out. So whoever comes with the second tape mostly finds an empty drive, and the first tape is in its case during the weeks or months until the next snapshot. In return, that one asks for its tape again.
- **Only the newest snapshot goes on the second chain.** If nobody has come before the next one is taken, the job writes that one, and the older one stays on one tape. If the job had begun to write, it first completes the one that it has begun.
- **A second write that has stopped halfway holds up nothing.** The next snapshot is taken as usual, also if the folders or the items of the collection have changed since: the files that the second write has on its list stay in their items, and all others go into their new ones. Only if the first chain has lost its tape can such a file be in the way. Then the next snapshot stops and names the job, which somebody has to let go on or cancel.
- **It begins when there is a next snapshot.** Whoever changes a collection to 2 copies later gets nothing at once: the second chain begins with a full copy of the next snapshot, and what was before stays on one tape. "Take a snapshot now" does not wait for the date. With 1 copy again, the second tape keeps what it has and gets no more.
- Why there is no job for the second copy of the last snapshot is under "Not queued yet" on the page Jobs: no blank tape that is not planned, a tape that is at another place, no drive that can write it, and so on. The user gets one message for each of these reasons. As soon as the reason is gone, the job is added.
- A job that was cancelled or has failed does not come back by itself for this snapshot. "Add to queue" starts it again, and the next snapshot begins with both copies anyway.
- With the first chain at night, the message that asks for the second tape waits for the morning, as the one for the first tape does.

**Two chains, not two copies of a tape**

- **Each chain goes from tape to tape by itself.** If the tape of one is full or smaller, this chain begins a new tape at the next snapshot, by the rules in "What is written", and so it does with a full copy if the tape is lost, damaged or retired. The other one goes on where it is. So the two tapes of "Vol. 2" may not have the same snapshots, and a chain can have a volume that the other one does not have.
- Every snapshot on a tape needs nothing but that tape and, if its chain has several, earlier ones of the same chain. So either chain is enough for each snapshot that it has, except for the files that are missing there.
- If the tape of the second chain is lost, nothing is written at once: the snapshots before the next one stay on one tape.
- The tape numbers follow the same rule as for every other copy, so copy 2 of T009 is T109.
- **The second tape belongs at its place between two snapshots**, although its chain goes on there. It is on the next trip as soon as it has the newest snapshot, and it belongs at home again as soon as there is a newer one. Whoever wants to spare the way keeps no place for copy 2.
- A tape is protected if another chain has its newest snapshot whole. "Copies" on the page Tapes and "Data with every copy in one place" count that.
- **A chain on several tapes is one copy, never as many as it has tapes.** It has a snapshot whole only if the tape with the snapshot and every tape that it needs count. If an earlier tape is lost, the later ones still count as tapes, but they no longer protect the other chain. It is at a place only with all of these tapes: with one of them at home and the other at the family house, the loss of either place leaves gaps in it.
- **A restore takes either chain**, with the rule for all tapes: the one with the most of what is selected, then the one in the drive, then one at home, and a suspect one last. The plan names the tape before anything begins. If that tape cannot be read, or if somebody marks it as lost while the job waits for it, the job goes on with the other chain.
- A check is for one tape, as always. If it finds files on one chain that cannot be read, the other chain still has them.
- Each tape has the catalog with both chains on it, so a recovery can begin with either.
- **What does not work:** "Copy just this tape" and "Rebuild now" for a tape with snapshots. Both say so. Instead, a chain begins anew with the next snapshot; see "When a tape of snapshots is lost or damaged".

### Copies, places, trips

- Each collection keeps 1 or 2 copies. The pages offer no more; 3 are possible only through the API, and then the pages show them. Copy 2 lives at another place (e.g. "Family house").
- Full volumes are copied tape to tape; an open volume is copied when it closes. "Copying a tape" has the rules. Snapshot collections keep their second copy as a separate chain written from the NAS; see "The second copy of snapshots". This follows from the kind, so there is no setting for it.
- Places are names only, no addresses. Trips move tapes between places: plan, "Mark as packed", "Confirm arrival" (also by scanning the QR on the case). See "Where a tape is and where it belongs" and "Trips".
- Copy numbering: original + 100 (T106 is copy 2 of T006, T206 copy 3) or "next free" — set in Settings › Catalog. "Tape numbers" has the exact rule.
- Overview and Places & trips show how much data has every copy in one place. See "Data with every copy in one place".

### Copying a tape

- **A copy has every file of the original that counts**, with the same name, the same content and the same time. It says on the tape and on both labels which copy it is, and has its own description in `/_tapeshelf/`. Each of its files counts as soon as it was read back, and the tape counts as a copy when all of them have.
- **The job reads the original, asks for the other tape, writes it and reads it back.** In between, the files are in `/staging`. One drive does both if it can read the one tape and write the other. If two drives can share the work, nothing goes through `/staging`: see "A copy with two drives".
- **The original is only read.** Reading it is a check at the same time: each file is compared with the catalog, what is wrong with the tape has the same consequences, and if nothing is wrong, its next check is a full interval away.
- **If a file on the original cannot be read, there is no copy**, also if the NAS or another tape has that file, because a copy without it would pass for a whole one. The job reads to the end, says how many files are missing, and fails before it needs a blank tape. The original is suspect, and the problem lists the files. No copy is made of a suspect tape until a check has read everything on it.
- **`/staging` must take the whole tape at once**, unless two drives do the work. The job needs as much room as the tape has data, and about 10 % more but at most 100 GB, so that write jobs keep theirs. For a full LTO-5 tape that is about 1.5 TB. With less room, the job is refused and the message has both numbers. tapeshelf does not copy a tape in several rounds: each round would need two more changes of tapes, and a person for them. The room is looked at again when the job begins; if it is gone by then, the job stops and asks.
- **`/staging` is emptied** when the job ends, however it ends. A job that is paused, waits for its blank tape or was interrupted keeps its files there, because it goes on with them. If some of them are lost after a power cut, the job asks for the original again, twice at most.
- **The copy can be on another generation of tape.** If what the original holds does not fit on a new tape for the drive, the job is refused at once. A blank tape that is too small, such as an older one, is ejected and nothing is written to it.
- If the new tape turns out to be bad, it does not count any more, and the job asks for the next blank one. It does not need the original again for that.
- **If the copy lacks something at the end**, although every file was written and read back, the job reads the original once more and writes what is missing on the same tape. If that does not help, the job fails and names some of the files. It never takes another blank tape for this.
- **If the tape of the copy does not come back** while the job waits for it, mark it as lost or damaged on its page: the job goes on with the next blank tape. It does the same if another drive has the jobs by then that cannot write the tape it has begun. That tape is retired, because nobody ever completes it.
- Once everything is in `/staging`, the job needs the original no more, also if it is lost meanwhile or the new drive cannot read it. Before that, the job fails and says why. It also fails if the tapes of the new drive are too small.
- A copy that was cancelled or has failed stays unfinished and never counts. The next job for the same copy goes on with that tape.
- **Every page says the same about the copies of a volume**, and none counts one that is not finished, also while a job writes it or reads it back. Files by tape has the line of the page Tapes about the copies and about the last check. In the API, such a copy has `complete: false`, whatever its `state` is, and is among the `missing_copies` if no job goes on with it.

**Copies that are made by themselves**

- When a volume closes and its collection keeps more copies than there are, one job is added for each copy that is missing, the lower number first. The same goes for a copy that was lost, and for full volumes of a collection that keeps more copies from now on.
- If the first copy itself is lost, that is a rebuild and no copy; see "Rebuilding a volume". A copy of a tape that lacks files lacks the same.
- What has no job is under "Not queued yet" on the page Jobs, with its reason: no blank tape that is not planned, no drive that can do it, no room in `/staging`, a tape that is too large, or an original that is suspect.
- **"Add to queue" stays for a copy that needs a blank tape** (the decision of the owner of 2026-12-21). It goes to the end of the queue as every job that somebody adds, so the jobs before it get the blank tapes on the shelf first, and it waits for one more. Its line says so with the numbers that those jobs were promised: "queued now, it comes after the jobs for T010, T011 and T106, which get the blank tapes first". Only somebody who may add it reads that. A job that is moved up afterwards takes the blank tape of the jobs that it passes.
- What waits to be written gets the blank tapes before the copies do.
- As for collections, a job that was cancelled or has failed does not come back by itself. "Add to queue" starts it again, and so does a change of the collection. After a job that has failed, a check of the original that finds nothing wrong does it too.
- Nothing is copied by itself for a stopped collection, or before the setup has ended.

**One more copy by hand.** "Copy just this tape" makes the first copy that is missing, or one more than the collection keeps, up to 3. It also works for a stopped collection. It can have a place of its own; without one it belongs where the collection keeps that copy. The page shows the plan before: which number the copy gets, where it belongs, what is ahead of it, and how long each step takes. The times are those of the drive as fast as it was lately, or else at full speed, and there are none without a drive that can do it. If a job for this copy has begun a tape already, the page says that the new job goes on with it, and the place stays what it was.

### Where a tape is and where it belongs

- A new installation has one place, "Home", with the drive. Exactly one place has the drive, and new tapes begin there. When the drive moves, say so for the place where it is now.
- **The place of a tape changes only because somebody says so:** with "Confirm arrival", with the button behind the code on its case, or by changing the place of the tape. Time, a job or a planned trip never changes it.
- A change of the place by hand is an arrival too. A tape on the way has arrived if the new place is where its trip goes; otherwise it is off the trip. A tape in the drive can only be where the drive is. A lost tape must be found first, and a destroyed one is nowhere. A tape that a job needs may be moved: the job waits for it.
- Where a tape belongs is the first of these that fits:
  1. Where the drive is, if an unfinished job needs it. A job with a date in the future does not count.
  2. Where the drive is, if something on it is missing or was not read back yet, or if it is there and still gets files. A tape of copy 2 or 3 with snapshots still gets files only as long as it does not have the newest one. Of a chain on several tapes, only the last one gets files, and none if the chain has ended.
  3. Where the drive is, if its check is due within 30 days, or within a quarter of the interval if tapes are checked more often than every 4 months. So it can come back with a trip that somebody makes anyway.
  4. The place that somebody has chosen for this one copy, or else the one that the collection has for it, for copies 2 and 3.
  5. Otherwise, where it is. That is so for a full first copy, and for a copy that has no place in the settings. Nobody is told to move them.
- The collection can have a place for copy 2 and for copy 3 before it keeps that many copies. Two copies may have the same place.
- A tape in place of a lost one belongs where the lost one did, as soon as it is complete.
- **A place keeps its id** when it gets another name, so trips and tapes follow. It cannot be deleted while the drive or a tape is there (also a lost one), while a tape is on the way there, or while a collection keeps copies there. A trip that is only planned to or from it is given up. The history of the trips keeps its id.

### Trips

- A trip takes tapes from one place to another. There is always one next trip, and there can be any number of places.
- **The next trip is a proposal** until somebody changes or packs it: the tapes that belong somewhere else, from one place to one other. It changes with the tapes. First comes a trip that can start now, then one that starts at the drive, then the one with the most tapes. It has no date.
- After somebody has changed the trip, its list stays. Tapes that should go the same way since then are only suggested. Tapes that should come back are listed too; they need a trip of their own, because a trip goes one way.
- A copy that a job is still making is on the list, but not ready. **Only a tape that is complete and read back can leave the place with the drive.** It must not be in the drive, and no job may need it. The page says when a copy will be ready, and until when a blank tape must be there for the copy to come along. It says so only if the trip has a date and the time of every job before is known.
- "Mark as packed" takes the tapes that are ready; the others stay for the next trip. The date of the trip is then the day on which it was packed, whatever was planned.
- **A tape is on the way until somebody confirms that it has arrived,** however long that takes. Some tapes of a trip can arrive before the others. After packing, only the list of tapes can change: for one that was forgotten, and for one that stayed. Without any tape left, the trip was not packed after all.
- The page saves every change of the trip at once; there is no button for it. If somebody else has changed the trip since the page showed it, neither a change nor "Mark as packed" does anything, and the page says so. Choosing one end of the trip as the other one turns it around.
- A tape that is lost or destroyed on the way is not waited for. If it is found, it is on the way again.

### Data with every copy in one place

- A volume counts here if one place has every complete copy of it. Damaged, lost and replaced tapes are no copies, and neither is one that was not read back completely. A volume without any tape that counts is not in the sum; it is a problem of another kind.
- **If the newer tape is lost and only old ones still count, they are what is left of the volume.** It is in the sum with what these tapes have, whatever they are copies of, and nothing counts twice. What only one of them has, or only tapes in one place, is at risk. If the newer tape had several volumes, each one that is left counts for itself. In "Only one copy" on Overview, such a volume has a single copy, because nobody knows whether two old tapes have the same.
- **A tape on the way counts in both places**, where it was and where it goes, because nobody knows in which one it is. So packing a copy does not make anything look safer; only its arrival does. With a copy at home, the volume still has every copy in one place until then.
- The size is that of the first copy, so every volume counts once.
- **A file that only an old tape has counts for itself.** After a recovery of the catalog, or when somebody has kept a replaced tape, an old tape can have files that the newer one lacks. They are at risk if all tapes that have them are in one place, wherever the copies of the newer tape are. Their size is added to that of the volume. The volume counts once, but it can be in the numbers of two places. If only some files of a volume are at risk, Places & trips says so. "Only one copy" on Overview counts copies of volumes, so it does not change: one more copy of the newer tape would not have these files either. The next move brings them; see "What only another copy has comes along".
- For a tape with snapshots, the chains that have its newest snapshot whole are its copies.
- "After the next trip" is what stays when everything on the way and everything on the next trip has arrived, also the copies that are still being made.
- **"Keep 2 copies" of a collection** is a button on Tapes and on Places & trips. It asks first, and says what follows: which place the second copies get, how many full volumes are copied at once, how many blank tapes that takes, how many to buy, and how long the drive is busy with it. It leaves out what nobody knows. The place is the one in the settings of the collection, or else the first one without the drive. Snapshot collections have no such button.

### What Overview says

Its numbers are those of the other pages. What those do not explain:

- **On tape** has every content once, also a file that was deleted from the NAS since, because a tape has it.
- **Waiting to be written** has the active collections, with what a job is writing at the moment. What stays off tape stands below it as "stays off tape for now": the items that are kept for later, and everything in a collection that is stopped or kept for later.
- **Nobody knows what is in a folder that no scan has gone through.** While a collection that is not stopped has one, no page and no notice says that everything is on tape, that nothing waits or that no tape is needed. They say that some folders were not scanned yet, and put "at least" before an amount that is known.
- **Only one copy** counts copies that are written and read back completely, as the number on the volume does. A volume whose tapes are all lost, damaged or destroyed is in none of these numbers: its files wait again. A volume that was replaced is not there either. If there was something on tape and nothing is left, the tiles say that the earlier tapes are lost or do not count any more, and not that the first tape is still to come.
- **Blank tapes.** Needed are those that jobs in the queue were promised, those for everything else that waits, and the missing copies of active collections. Space on an open tape counts before a blank one does. A collection below the threshold of a new volume needs none. To buy is what is missing, and one to spare for new data. If no tape is needed, there is nothing to buy, also without a spare one.
- **If nobody has counted the blank tapes**, that is not 0. The page says so, gives no advice, and leads to where they can be counted. A blank tape in a drive is certain: if more are there than somebody has counted, the tile says so, and the advice goes by the drives.
- **Overview, Collections and What changed say the same about a collection**, with the same words:
  - They say how much waits, what it waits for, its place in the queue, and what becomes of each copy that a volume lacks. The reason says how much is missing, as in "waits for 200 GB · 126 GB to go", because that is what somebody wants to know. A copy that is missing always has its reason, as in "copy 2 needs a blank tape" or "copy 2 not finished (job cancelled)", also copy 3, or none if a job has come or gone a moment ago.
  - A page with less room shows a part of it and leads to the rest. What changed has no buttons: "waits for 200 GB" leads to the card of the collection, and a missing copy to "Not queued yet" on Jobs, where its job can be added. The number on a volume on Overview, "1/2", has the words as its title. On the page Photos, the months that are on no tape yet say the same as What changed when the page is loaded.
  - Overview and Collections have the same buttons for it: "Start now anyway", "Add to queue", "Snapshot now", or the way to the job that has begun.
  - A copy that comes by itself is orange, and one that does not come without somebody is red.
  - On the first day, Overview has the plan of the first tapes instead; see "Setup and first day".
- **Next up** has the jobs that need somebody to insert a tape. The times are the earliest ones: of one drive at full speed that gets each tape at once. With several drives, or while a job waits for somebody, there are no times.
- **The previews of a Photos collection that waits**, in the queue or not, are on its line while some are missing and being made: "previews are being made now, 31%", or "previews are 31% made, the rest after job #57" while a job needs the disk (the decision of the owner of 2026-12-21). The numbers are those of this collection, not of all Photos collections as on the page Photos. Nothing is said once they are made, or of those that could not be read; the page Photos explains these. While its own job writes it, the line is about the job.
- The page follows the jobs, the scans and the drives by itself. While a scan runs over a very large collection, the number of tapes to buy can be some seconds old, at most 50 times as old as counting it takes.

### The page behind the code on a case

- It says which cartridge belongs into the case, what is on it, where the tape is and where it should be. "It is here now" says that the tape is at the place on the button. That is where its trip goes, or else where it belongs. The other places are below.
- **Opening the page changes nothing**, because a phone or a chat can open the address of a code by itself. Only the button does.
- It works without scripts and needs no sign-in of its own; the rules for access are those of the other pages. Somebody who may only look sees no button.
- A label can be older than its tape or belong to none. The page says then what to do: the number was printed in advance, a job is going to use it, its format failed, or nobody knows it.
- A tape that does not count any more says so, and which tape has taken its place. So does an old tape that still counts, as a copy of the new one: "T012 has taken the place of this tape. It still counts, as copy 2 of T012."

## Tapes

- Tape numbers are assigned when a tape is first written, never reused: prefix + digits, default `T` + 3 (`T007`). Another prefix or another count of digits is only for tapes that get their number later. See "Tape numbers".
- States: open, full, check due, lost, damaged, destroyed, replaced, retired. See "States of a tape".
- Every tape is checked (read back) once a year by default. The year begins with the last check of the whole tape, or with its format. See "Checking a tape".
- A tape can be marked lost, damaged (tapeshelf reads what it still can) or destroyed. tapeshelf then shows where every file still exists (NAS, other copy, nowhere) and can rebuild the volume onto a new tape with the same name.
- The list of tapes keeps its filter and the chosen tape in its address (`/tapes?place=home&tape=T007`), so they survive a reload and "back", and a link leads somebody else to the same view. `/tapes/T007` is a page of its own: the one behind the code on the case.
- See "Lost and damaged tapes" for what happens then.
- The list says what is on each tape with the number of its files, and for a tape of snapshots with the number of those. Photos have the years that they are from. It comes from sums that the catalog keeps, so a library of 200 tapes opens as quickly as a small one.
- **A copy that a volume lacks is in the list too**, with what happens to it: a job is making it, a job for it waits, it is planned and needs a blank tape, or nothing is queued and why.
- **"Blank tapes you have" is the same everywhere:** at the top of the page Tapes, on the page Jobs and in the plan of the setup. It has the number, which can be typed or changed with "−" and "+", what the tapes are planned for, and how many to buy. Any other page that asks for the number leads to Tapes. "–" stands for "nobody has counted them", which is not 0.
- A page about a copy says that the original is only read, which blank tape the copy needs, and where the copy goes. tapeshelf never chooses a tape that has data for a copy.
- Blank tapes are counted by hand. There is one number for all generations. It has every tape on which tapeshelf has written nothing, also one that is in a drive already. tapeshelf takes off each tape that it formats for a collection, so nobody has to do that. A drive test leaves its tape blank and changes nothing. A tape that was in the library and is erased counts as a blank one again. A tape of another program does not, because nobody knows whether somebody has counted it: whoever keeps it as a blank one adds it. If the number is 0 already, somebody has forgotten a tape, and it stays 0.

### Tape numbers

- **A job gets its number when it is queued.** So the queue can say "it becomes T010", and the next job gets T011. If the job is cancelled before it has touched a tape, the next new job gets T010.
- **The number is used for ever right before the tape is formatted.** If the format fails, or the job is cancelled after it, no other tape gets the number. The same job may format the same cartridge again with it; for another cartridge it takes a new number.
- "Next blank numbers" for labels are the numbers that the next new tapes get, with those of queued jobs. After a failed format or with another prefix or number of digits, a label of a printed sheet can be left over.
- **Copies have their own blocks of numbers.** 001–100 are for new tapes, 101–200 and 201–300 for their copies 2 and 3, 301–400 for new tapes again, and so on: after T100 comes T301. So "original + 100" is always free, and a number above 100 tells at a glance that it is a copy. This is so with "next free" too, where a copy takes the next number for new tapes, because the setting can be changed at any time.
- Whatever cannot be "original + 100" gets the next number for new tapes: the second T106 after the first one was lost, and a copy of a tape that took the place of another copy.
- A copy has the prefix and the digits of its original, whatever the settings say now.
- When the digits run out, the number gets one more: T901 to T1000. Each prefix counts from 1. T007 and T0007 cannot both exist, because they have the same barcode.
- The barcode (VOLSER) is the prefix, the number filled up with zeros to six characters, and two characters for the generation: `T00007L5`, L6, L7, L8, L9, and for LTO-10 LA, or PA for a tape of 40 TB. A label that is printed in advance has LA, because nobody knows before the tape is in the drive. With M8, an LTO-7 tape formatted for an LTO-8 drive, tapeshelf reads a tape but never makes one.

### States of a tape

| From | To | When |
| --- | --- | --- |
| open | full | nothing more is added |
| open, full | check due | the next check is due. An open tape can still get files, unless it is suspect |
| open, full, check due | lost | nobody can find it. "Found" undoes it, and the tape is what it was |
| open, full, check due, lost | damaged | it cannot be read completely, or it has no end of data and a file on it ever counted. A check without errors undoes it, but never for a tape without an end of data |
| any | destroyed | it does not exist any more, or its cartridge became another tape. This is final |
| open, full, check due, lost, damaged | replaced | another tape has everything, after a rebuild or a move. "Keep it" brings it back as one more copy |
| open, full, check due, damaged, replaced | retired | nobody needs it: somebody has said so, the job that made it was cancelled, or it has no end of data and nothing on it ever counted |

- Only an open or full tape counts as a copy, also when its check is due.
- A tape that is made in place of another one counts only when it is complete. Until then the old tape keeps its place, and can be found again.
- A volume is open while its first copy that counts is open.
- tapeshelf recognises a tape by the unique id of its LTFS volume, not by its label. A cartridge that was formatted again is another tape.
- **That a tape has no end of data stays with it for good**, whatever state it has or gets. It is no state of its own. If such a tape was lost or replaced, it keeps that state, and it is damaged when somebody finds or keeps it. Only erasing ends it, because the cartridge is another tape then. See "A tape without an end of data".

### Lost and damaged tapes

- **The page first says what is safe without the tape**, with numbers, and then what is not. Each file is in one of three groups: the NAS has the same content, as of the last scan and at whatever path; or another tape that counts has it; or nothing else has it. The page names the folders of the third group and has a list of its files.
- **It is green only if nothing speaks against it.** These are the doubts, and each one has its sentence: nobody knows everything that is on the tape (see "Checking a tape"); the last scan has not come to its end, or could not look into a folder of the collection; a tape that has the rest must be checked itself; or the tape lacks files of its volume already, which are in no number of the page.
- The numbers are those of this moment. They change on the open page when a scan ends or a tape changes, and what somebody has chosen stays. For a tape with millions of files they can take some seconds, or up to half a minute if the NAS has none of them any more, so the page opens first and says what it is looking for.
- **To mark a tape deletes nothing.** The tape does not count as a copy any more, and restores do not ask for it. Its files stay in the catalog. Those that are on the NAS and on no other tape wait for a tape again.
- "Lost" can be undone, as long as no other tape is complete in its place. "Damaged" is undone only by a check that reads the whole tape without an error, and for a tape without an end of data by nothing. "Destroyed" is undone by nothing either. So both ask first.
- **A page that is out of date marks nothing.** If the tape has changed since the page was made, for example because somebody has found it, the action is refused, and the page shows how things are now. A script can leave this check out.
- **A lost tape that turns up while a new one is made** counts again at once. The job goes on, and at its end the new tape takes the place of the old one all the same, so the page says that the job can be cancelled.
- **A replaced tape that is found, or that can be read after all, can count again**, as the first copy of its volume that nobody has or makes: copy 2, or copy 3 if there is a copy 2. The button is on the page about a lost tape, and the Tapes page and the page behind the code on its case lead there. The tape gets no more files, and its check is due at once, so restores take another copy first. **One that was marked as damaged is damaged again** (the decision of the owner of 2026-12-23): it stays beside the new tape as an older copy, nothing asks for it, and only a check that reads all of it without an error makes it count, or nothing if it has no end of data. The button says so. A catalog from before this rule cannot always tell a damaged tape from a lost one, so there every tape that may have been damaged is. The page says why it cannot be kept: it was never complete, it has snapshots, its files are in another volume now, or the volume has every copy that it can have. If the tape in its place has other volumes too, or still gets files, see "Old tapes after the replacement".
- A tape that is packed for a trip can be marked too, and the trip does not wait for it. One that was still open gets no more files: the next ones go on the next volume.
- A tape cannot be marked while a job that needs it is in the queue or at work. If that job waits for somebody, is paused or has stopped, the tape can be marked, and the job goes on without it: a tape that is stuck in a broken drive never comes out. A tape in the drive is neither lost nor destroyed.
- **Rebuilding is a step of its own.** "Mark lost and rebuild" marks the tape and shows the plan; nothing is written before "Rebuild now". The files come from the closest place: what the old tape can still read, then the NAS, then another tape. An old tape without an end of data comes last; see "Rebuilding a volume". If that one is away, the new tape can be written without its files and get them later, or the job waits for it.
- **What a damaged tape still has comes from its last check**, so nobody has to insert it again only to find out. The plan says when the check was. A file counts as readable only if the check has read it and it had its sha256; in a pack, the files before and after a bad place can. Each other file has one of these sources, in this order: the NAS, another tape that counts, or none. If it has none, it is "gone" if the check could not read it, and "not read yet" if the check has not come to it, because it was cancelled, for example.
- A check says nothing about what happens later. So the plan forgets it when a tape is marked as damaged whose last check was fine, when a lost tape turns up damaged, and when a job has trouble writing to the tape. Then it calls unknown what the tape still has, and offers a check. The job that rebuilds the volume does not need one, because it asks for the old tape and tries what it can read.
- A second check that is cancelled changes only what it has read. For the rest, the older one still holds, and the plan has the date of the older one.
- **The plan trusts the last scan about the NAS**, which knows most files only by their size and date. The job compares each file with its sha256 when it copies it. One that has changed in secret comes from the next source.
- **The plan says what it takes**: the next free number, the time of each step (see "Rebuilding a volume"), and how many blank tapes there are, how many of them the jobs in the queue need, and what to buy if that is not enough. Where another copy has to be brought, it says what "Rebuild now" leaves out and what "Wait for T101" does instead. While there is a job, the plan shows how far it is in place of the buttons.
- **If no new tape can be made now, the plan says why** and has no button: there is no drive that can do it, no room in `/staging`, or the new tape would be too small.
- **A file can be left only on a tape on which the last check could not read it.** The job does not ask for that tape because of the file, so the pages say it before: the plan of a rebuild, the page "Mark a tape as lost or damaged", the page with the new tapes of a move, and the details of the tape on the page Tapes. They name the tape and how many files that concerns, and offer "Add a check to the queue", because another try often succeeds. Then the job takes the files from there. If a job needs that tape already, the page leads to the job instead. The details of an older copy say the same about its own files. Nothing is shown when the NAS or another tape that a job would read has the file. A damaged tape has what its last check has read, so it counts for a file only if that check has come to it.
- **The old tape is kept until the new one was read back.** No page suggests to erase it or to throw it away before.

### Rebuilding a volume

"Rebuild now" adds a job that makes a new tape with the name and the copy number of the old one and the next free tape number. It works for a tape that is lost, damaged or destroyed, and for one that has failed its check.

- **Only files with the right content get on the new tape.** Each one is compared with the sha256 of the catalog while it is copied. If it differs, the next source is asked, and the catalog says that a tape with a wrong file has to be checked.
- **With one drive, every source is read once**, in this order: the old tape, the NAS, the other tapes, and then comes the blank tape. The other tape with the most missing files is asked for first. The job always says which tape it needs next.
- **An old tape without an end of data comes last.** The NAS and the other tapes give what they have, and the job asks for the old tape only if it has files that nothing else has. It is read without LTFS, and each file is compared as always. However much of it can be read, it never counts again in place of the new tape.
- **The time of the plan has every step**, because they come one after the other: "about 3 h to read T001 and the NAS, then about 4 h to write, then about 3 h to read it back". The old tape counts as a whole, since reading it is a check, unless it is lost or destroyed, or has no end of data and is not needed; the NAS and the other tapes count with what they give. Where no check has said yet what the old tape still reads, they count with everything that they have, as the list of the sources does. A tape is read as fast as the drive has read back tapes lately, and an older generation no faster than its own speed; the NAS as fast as the slowest mount of the collection that a job or a measurement has found (see "A buffer for slow sources"), or else at 110 MB/s, a network of one gigabit. A tape that no drive here can read is left out. A copy that is away is not in the sum, because "Rebuild now" reads it later; the plan says what "Wait for T101" adds. The time in which somebody changes a tape is not in it.
- **Two drives change nothing in this.** Unlike a copy, a rebuild collects files of several sources and compares each one with its sha256 in `/staging`, so it reads everything first and writes afterwards, also with two drives.
- The old tape is asked for unless it is lost or destroyed, or has no end of data and nothing that only it has. If it cannot be found, mark it as lost while the job waits, and the job goes on without it. Reading it is a check at the same time. If nothing is wrong with it after all, it counts again, and no new tape is written, except for a tape without an end of data.
- A tape that cannot be read at all, or that gives nothing but errors, is given up, and the job goes on with the next source.
- **A pack that is damaged in one place** is not lost as a whole. If another tape has the same pack, it is taken from there. Otherwise the files in it are collected one by one from all sources, and go into a new pack.
- **The new tape counts when all of it was read back.** At the same moment, and not before, the old tape is replaced. If the job is cancelled or fails, the old tape is what it was.
- **What no source has is missing on the new tape.** The job says how many files that are. The page of the tape says it as long as it is so, and has a list of them with every place where each one is now. They stay in the catalog.
- **A copy that is away does not stop the job.** With "Rebuild now", the files that only that copy has are missing at first. When that tape is in the drive some other day, tapeshelf adds a job that writes them to the new tape, as long as there is room. If that job is cancelled or fails, it does not come back by itself; "Look for them now" adds it again. With "Wait for T101", the job asks for the copy instead, and writes the new tape only after that.
- **`/staging` must take the whole tape at once**, as for a copy, and the job is refused without this room. The same holds for a new tape that is too small for what the old one has.
- If the new tape turns out to be bad, the job asks for the next blank one. It does not need the sources again.
- **If `/staging` has lost files**, the job collects everything again, twice at most. It looks before it formats a blank tape. If it notices the loss only while it writes, it goes on with another blank tape, because files from other places can get other names the next time.
- **If the new tape lacks something at the end** that belongs on the old one, and the job has not said that nobody has it, the job fails after this tape and names some of the files. It takes no other blank tape, because that one would lack the same. Nothing changes for the old tape. A job that adds files later fails in the same way, and the tape goes on counting.
- A rebuilt tape gets no more files of the collection, also if the old one was open. New files go on the next volume.
- **Copies 2 and 3 are rebuilt in the same way.** If one is lost or damaged while another copy is complete, tapeshelf makes a new one from that copy by itself, so there is usually nothing to rebuild; see "Copying a tape". If that job is cancelled, "Rebuild now" is the other way.
- **A tape with snapshots is not rebuilt**, and its page says what there is instead; see the next section.
- A tape that was never completed is not rebuilt either, because nothing was ever only there. Its page leads to the tape in whose place it was made.

### When a tape of snapshots is lost or damaged

Nothing rebuilds such a tape. This is a decision and not a gap:

- **What matters after a loss is on the NAS**, and the next snapshot puts all of it on a new tape. With two chains, the second one gets it too. That takes one blank tape and the time of one full copy. A rebuild would take the same, and a whole tape of room in `/staging`, only for old states that are still on another tape.
- A rebuilt tape gets no more files. So the chain would need one more tape at the next snapshot all the same.
- Where no other tape has an old state, a rebuild has nothing to take it from. What still reads on a damaged tape would give snapshots with gaps. A snapshot that is written has everything on the tapes of its chain, except for the files that it names as left out, and that is worth more.
- Whoever wants to be sure of an old state restores it to the NAS. In a folder of a collection of archives, it goes on a tape and stays there.

So the pages say which snapshots are safe, and offer what helps:

| Case | What is safe | What the page offers |
| --- | --- | --- |
| The last snapshot was only there | nothing but the NAS is sure to have the folders until the next snapshot | "Take a snapshot now", and the date on which it comes by itself |
| The other chain has the last snapshot | the folders, as they were then | "Take a snapshot now" for whoever wants two copies again before the date |
| An older tape that was full, of a chain that has ended | the snapshots that other tapes have | nothing: the next snapshots do not need it |
| The first tape of a chain on several tapes | nothing whole: the snapshots on it are gone, and the later ones lack most of their files, because what never changed is only there | "Take a snapshot now": the chain has ended, and the next snapshot is a full copy on a new tape |
| A later tape of such a chain | the snapshots on the tapes before it; those on it and after it lack the files that only it had | the same |
| It has failed its check | what the check could read | restore what you need now; "Take a snapshot now", because nothing more is written to this tape |
| It is marked as damaged | nothing, but what it still gives can come back | a check. If that reads everything, the tape counts again. A restore reads it after a confirmation; see "A damaged tape" in "Finding and restoring files" |
| It has no end of data after a power cut | what other tapes have. Nothing on it counts, but the snapshots that it had at its last proper unmount can come back | a restore after a confirmation, as for a damaged tape, and no check, because none makes it count again. The chain has ended. The job that was writing takes its snapshot again, as a full copy on a new tape; otherwise "Take a snapshot now" |
| It is lost | it comes back if it turns up | "I found T009" |
| It is destroyed | what other tapes have | |

- **The page counts snapshots and not only files**, for example "Of the 3 snapshots on T009, 2 are also on T109". That all files are on the NAS does not make an old snapshot safe, because only a tape says which files there were on that day. So the box about a loss is not green while a snapshot is nowhere else, or lacks a file that no other chain has.
- **Of a chain on several tapes, the numbers are about the whole chain:** how many snapshots are whole, how many lack files, how many have nothing left, and how many files that is. A file that several snapshots have as it was counts once. What a tape of another chain still has is a number of its own, because a restore takes it from there. The API has them in the plan for the tape, with the later tapes that need this one. They are the same before somebody marks the tape and afterwards.
- **The page about a loss shows the snapshots of such a chain in groups:** whole, whole on another chain, lacking files, and gone, each with its dates and tapes. What another chain has does not count as lost there. That the snapshots lack most of their files is said only if each of them lacks more than half. Where the files of the tape itself are is below that, folded.
- **To mark any tape of a chain ends the chain.** The page says so before, and that the other tapes stay, because the older snapshots need them.
- **A tape that is found brings everything back.** The catalog never forgets what each snapshot needs from each tape, so all numbers are again what they were, and so is what a restore finds.
- **If a check cannot read some files of such a tape, only the snapshots that need them lack them**, also those on later tapes. A check that can read them again takes that back.
- A tape that lacks files of a snapshot does not count as one that has it, and the page says how many are missing. A tape that must be checked itself is named too.
- **Nothing writes an old snapshot to a second tape again**, and the page says so.
- "Take a snapshot now" is not there while a job takes one already, or if it would be refused, for example because the collection is stopped. The page says why.
- **The card of a failed check is over when the next snapshot of this copy is on a tape of another chain**, because then nothing has to be decided any more. A later tape of the same chain does not end it, because its snapshots need the tape that has failed. The tape stays suspect until a check has read all of it or somebody marks it.

### Checking a tape

- **A check reads everything on the tape once and compares it with the catalog**, each file in a pack and each part of a large file too, and the description that the tape has of itself. It never writes to the tape, not even to repair it. If LTFS would have to do that first, the job asks to close the write-protect tab of the tape.
- **A tape without an end of data is checked without LTFS**, and with its write-protect tab as it is. The check records what it could read, so that the plan of a rebuild knows it. But it never makes the tape count again, also if it has read everything, just as no check can pass for a tape whose list is damaged. The list "Done" says "no end of data" and how many files could be read. The check opens no problem of its own, because the tape has its card already.
- **tapeshelf says when a check is due, and somebody adds it.** It is on Overview and under "Not queued yet" on the page Jobs, the suspect tapes first. No check begins by itself, because somebody has to find the tape and insert it, and the drive is busy for hours. A tape that is lost, destroyed, replaced or retired is never due.
- A tape in another place is due like any other one. The row says where it is, and its check can be added; the job waits until somebody brings the tape back. See "Trips".
- The job can be paused, skipped and cancelled as any other one, and goes on where it was, also after a power cut. It takes its turn in the queue; nothing stops a job that runs so that another one can go first.
- **The result is for the whole tape**: when it was read back without any error. For single files, tapeshelf keeps only those that could not be read, and how far the check has come. That is enough for the plan of a damaged tape, see "Lost and damaged tapes".
- So "Last check" on the page Tapes is the last check that read the whole tape without an error. A check that failed is not one: the tape keeps the date of the one before, or says "none of the whole tape yet", and is suspect. What the failed check found is on its card, as long as the tape matters.
- **The day of a check that failed is beside it**, if it came after the last one that passed, for example "Last check: Mar 2 · read back · failed on Jul 3" or "none of the whole tape yet · failed on Jul 3" (the decision of the owner of 2026-12-21). It is the day on which that check began, and it stays after the card has ended, also when the tape was replaced or marked as damaged or lost, until a check reads the whole tape without an error. "Checked" on the page with the files of a tape says it in the same way, and the API has it as `failed_check_at`. Something that happens to the tape after the check, such as a write error, ends it, because then nobody knows any more what the check has found.
- **What cannot be read does not count any more**, from that moment on. If it is on the NAS, it waits for a tape again; a restore takes it from another tape. The tape gets nothing more and is suspect. All its other files still count. A pack with such a file does not count as a whole, as when it is written, because a pack is read in one go; a restore still reads the other files in it if nothing else has them.
- **A check that could not read everything is a problem.** Its card says how many files these are and whether every one of them exists somewhere else now, not at the time of the check. With more than 20,000 of them that takes too long for a card, so it says what the check has found, and that this can have changed. "Show the files" lists them, each with the places where it is now: the NAS, or another tape with its place and when it was read back there, or nowhere else.
- **"Check again" may take back what a check has said**, because a dirty drive can be the reason. A check that reads everything makes the tape normal again, also a damaged one, but not one without an end of data, and the problem is over. A tape that was closed stays closed.
- The card is over as soon as the tape does not matter any more: after a check without an error, when a rebuilt tape has taken its place, and when it is marked as lost or destroyed. It stays for a tape that is marked as damaged, because that one can still be read or rebuilt. For a tape of snapshots, it is also over when a new chain has begun on another tape.
- If such a check is cancelled, no problem is open any more, but the tape is still suspect and its check is due.
- If LTFS cannot open the tape at all, although it is the right one, nothing on it can be read. Errors that can come from the drive or the computer say nothing about the tape: the job fails, and the tape stays what it was.
- If only the description of the tape cannot be read, that is a problem too, though no file is in danger.
- Files on the tape that the catalog does not have do no harm if a job that was interrupted has left them. The log of the job names some of them.
- **The catalog may not know everything that is on a tape:** its list of files was damaged or was not read when the catalog came back, or the tape was written after the last time that the catalog knows, for example because an old backup of the catalog was put in place. The pages for a copy, a move, a rebuild and a lost tape then say that nobody knows everything that is on it.
  - **A check of such a tape adds the files to the catalog.** It takes the list on the tape if that is good. Otherwise it reads the files that the catalog does not know, also those in packs, with their sha256, and then it compares everything as always. The content decides what a file is: one with a path that the catalog has already becomes an older version of that file.
  - Nobody knows whether the NAS has such a file until a scan has looked. Until then it counts as one that is only on tape.
  - If several files had the same content, the tape has it only once, and the paths of the others were only in the damaged list. The content is safe, and the log of the job says that these paths are missing.
  - **If nothing shows that the tape was unmounted properly after the last write, the check closes it** before it adds anything: the tape gets no more files. The files count as always, but maybe only an interrupted session has written them. The next write would begin with a repair, and a power cut during that could take them; see "A tape without an end of data". The log and the result of the check say that the tape was closed, and why. The chip of the tape shows whether it was unmounted properly, also if its write-protect tab is closed. If the drive, or an older drive agent, cannot tell, the check closes the tape too. A check that finds nothing new closes nothing.
  - **Nothing writes to such a tape again:** no new files, no new description, no note that another tape has taken its place, and not what a rebuilt tape had lacked. That job ends and says why. To read the catalog from the tape once more does not open it again. Only the note in its chip can still change, and somebody can erase it with the word ERASE.
  - If the check cannot read all of these files, it adds what it can read and fails, and the tape is suspect. The next check tries the others again.
  - **It does so for a tape that is marked as damaged too**, and that tape does not count because of it. If the list on the tape is damaged, no check can pass, so it stays damaged for good, although every file may be fine. What the check has added is on a tape that does not count, so it is no copy of anything. But the plan of a rebuild has these files now, and the new tape gets them. If the catalog knows no file of the tape yet, that page has no plan and offers the check in its place.
  - Until a check has read all of it, a tape that counts is neither copied, moved nor rebuilt, and it goes on counting. The answer says to check it first. If a check cannot read everything, mark the tape as damaged and rebuild it. For an older copy or a tape of snapshots, see the next point. The job then says that the new tape has every file that the catalog knows, and that there can have been more.
  - **An older copy and a tape of snapshots are never rebuilt.** So no text tells anybody to mark one and rebuild it. While such a tape counts, the texts say to restore first what only it has, to a folder of a collection, and to mark it after that. That is still better than the other way round, although a restore can read a damaged tape: a tape that counts is read without a question, and a move and a new copy take its files along. A restore reads such a tape also after a check that has failed. Then it can be marked, and a move goes on without it. The API says the same when it refuses a move.
  - **The question before such a tape is marked as damaged** has the number of files that only this tape has, and says that they count as safe nowhere after that, and that a restore can still bring back what can be read, after a question. If the catalog may not know all files of the tape, it says that a restore brings these back only after a check has found them, and that a damaged folder `/_tapeshelf` means that no check can make the tape count again. The button stays: it is the owner's tape.
  - **Tapes names every such tape**, whatever has become of it, but not one that is destroyed. The list says "May have more files", and the details say why and what helps: "Add a check to the queue" for a tape that counts; for a lost one, to mark it as found first; for a replaced one, "I still have this tape" first; and for a damaged one, a check first and then a rebuild, because that copies only what the catalog knows. For a damaged one that is not rebuilt, because it is an older copy or has snapshots, they say to restore what only it has after the check. Nothing in tapeshelf copies files from a retired tape, or files that the catalog does not know. So the details also say how to read a tape without it.

### What is on every tape

`/_tapeshelf/` holds:

- `README.txt` — what this is and how to get files back without tapeshelf, with commands for this very tape;
- `manifest.csv.zst` — one line per file: path, size, date, sha256, item, block or pack and offset;
- `catalog.db.zst` — a copy of the whole catalog as of that write, without what is nobody's business: API tokens, the addresses for notifications, who may sign in and through which proxy, and the commands that run before a snapshot with what they have printed;
- `tape.json` — which tape this is and the version of the format, for programs;
- only on tapes with Photos: `previews.zip` and a standalone `index.html` (the same month grid, by file name). See "Previews on tape";
- only on tapes of a collection with an exporter: `summary.jsonl.zst`, which says what the files are, and `summary/index.html`, a page that shows it in any browser, with the pictures. See "Summaries".

A tape with snapshots also says which other tapes belong to it. `tape.json` and the README name the tapes of the chain up to this one, and for each snapshot those that it needs. The manifest has a line for each file of a snapshot that is on an earlier tape, with the number of that tape and the place there. So the list of one tape is enough to put each of its snapshots together, and the README has the commands for that, one tape after the other. A tape names only tapes of its own chain: one of copy 2 never names one of copy 1.

- It cannot name later tapes, because nothing is written to it afterwards. It says how many tapes the chain can have, and that a later tape can need it.
- Files that are only on earlier tapes do not count as files of this one. A check, a copy, a restore and the recovery ignore these lines.
- A tape that was full while a snapshot was written has files of it, but not the snapshot. It says so if it still has room for a new description. If not, it keeps the old one, which does not have the newest files, and the README of the next tape names them and says where they are.
- If the catalog does not know the names of the files on the tapes of a chain, because they were written by an older version of tapeshelf, the chain does not go on on another tape. The next one begins with a full copy.

The cartridge memory (MAM) gets the volume name, e.g. "Retro Games Vol. 1". The on-tape format has its own `format_version`, and `docs/tape-format.md` describes it. tapeshelf does not touch a tape that a newer version has written.

- It is written right after the format and again at the end of every job that adds something. At every moment, the tape has a whole description, also after a power cut. On a tape without an end of data, it is the one from the last proper unmount, if there was one.
- Files by tape says how large this folder is. The catalog has the number from the job that wrote the description, from a recovery, or from a check, which also gives it to a tape from before the catalog kept it.
- The files of the user are in their folders, as on the NAS. A later version of a file goes to `/_tapeshelf/versions/2/` and so on, because nothing is overwritten. The manifest says which version is the current one, and not the number: a file that was changed and changed back is not written again, so its current version has the smaller number. The manifest knows that from the next job on that writes to the tape.
- A folder `_tapeshelf` of the user at the top of the storage folder is archived too, in packs.
- A file that has the same content as another one is not written, but it has its line in the manifest. A path that a file has left, and under which nothing was ever written, has none; see "Finding and restoring files".

## Writing and verifying

- One job runs per drive at a time. When the next job needs another tape, the job waits and the user gets a notification naming the tape.
- A file whose size or date changes while it is written is not kept on the tape. It is written again at the end, once. If that fails too, it goes on waiting for the next job, like a file that is gone or cannot be read, and the log of the job says so. If its content is another one than the last scan has read, but its size and date are the same, the tape has what the file is now, and the catalog learns that.
- A file that has changed between the last scan and the write is written as it is now, and the same job does not write it again. It counts as archived after the next scan.
- If the share of a collection is not mounted, a write job waits before it touches a tape, or after what it has in hand. The same goes for many unreadable files in a row. The job tries again every 15 minutes for 6 hours and goes on by itself when the files are there. After that it stops, so that the drive is free for others. "Try now" tries at once. "Finish without them, add them later" ends the job with what it has: that counts, the rest goes on waiting, and no job begins for it by itself, as after a job that was cancelled. Files never look deleted because of a share that is gone.
- A source that is too slow for the tape, which depends on its generation, goes through a buffer in `/staging`, so that the tape runs for as long as possible. If that folder is missing, full or on the same disk, the file is written directly, and the tape stops more often. tapeshelf counts that and proposes what to do; see "A buffer for slow sources".
- The number next to Jobs in the sidebar counts the jobs that have begun and not ended, also while one waits for a tape or is paused. Jobs that are only in the queue do not count.
- Every write is read back and compared with sha256 before the files count as archived. The tape is unmounted and mounted again before that. An item counts as a whole, so after an interruption its files are read once more. A file that is not right is taken off the tape and written to it once more in the same job. If that is not right either, nobody can rely on the tape: it is closed and suspect, and the job asks before it goes on with the next blank tape. If the tape takes no change any more or has no room, the file goes to the next one or goes on waiting.
- If a job is cancelled, what it has written stays on the tape. Files that were not read back do not count, so they go on waiting. They stay planned for that tape, also if it is full by now: the next job for it reads them back and does not write them again. The rest goes on the next tape. A cancel in the last step, when everything was read back, waits until the tape has its new description, because what is on it counts already and no later job may come back to it. Only a stop of tapeshelf ends that. Then the tape keeps the description from before, as when it has no room for a new one, and the catalog has what counts.
- A tape that ends earlier than it says, or that the drive cannot write any more, is closed with what is whole on it. The item that did not fit goes as a whole on the next tape. After an error of the drive, the tape is also suspect, and the job stops before it uses another blank tape, because the drive may be what is wrong: it can be cleaned first. A pause makes no difference: the job is paused, and asks after it goes on. The same happens if the tape refuses to let go of a file. If the drive reports the error only when it unmounts the tape at the very end, everything on the tape was read back and described before that. So all of it counts, also a snapshot, and the job asks for another tape only if something is left for one. The tape takes nothing more and is suspect.
- **A suspect tape** still counts, with what was read back from it. But its check of the whole tape is due at once, a restore takes another copy first if there is one, and only a check that finds nothing wrong makes it a normal tape again. If it is still open, no job adds anything to it before that, also no snapshot.
- **A tape that LTFS cannot open or list** when a job needs it can be damaged. But the drive can also be dirty or have a bad cable, and then the tape is a good one. So the job stops and asks, and changes nothing about the tape yet:
  - "Try again" mounts it once more, for example after a cleaning. If that works, nothing has happened.
  - "Go on without T001" marks it as suspect and writes what waits on another tape, also what no job has read back on T001. It is not closed, because a check that reads everything shows that it was the drive, and then it gets files again. A check that finds something closes it. A cancel does the same, so no later job asks for the tape before somebody has checked it.
  - No blank tape is used up without this answer, so a broken drive cannot use up one after the other.
- **A tape with less room than its generation says** exists: some cartridges are shorter, and bad spots take room. Only the format shows it. A tape gets what fits, and the rest goes on the next one. If nothing of what waits fits on an empty tape, the job stops before it takes another blank tape, and says how much room there is. The next tape can be as small, so "Insert a blank tape" is an answer for this one tape: no job asks about it again, and another small one is a new question. The empty tape stays open and gets what fits later. A job that somebody adds by hand after a cancel comes to the same question. For a snapshot it is the same, but a chain never goes back to an older tape, so the empty one stays empty.
- A drive that gives no warning before the end can leave a tape on which nothing can be changed any more. Then what the tape has of that item stays on it and does not count, and there is no room for a new manifest, so the one from before the job stays. The log says both, and the catalog has everything that counts.
- **A restart or a kill** of tapeshelf or of LTFS, or a cable that comes off, loses at most what was written since the last LTFS index sync (`TAPESHELF_SYNC_EVERY_GB`), as long as the drive keeps its power; the job resumes from the last synced file. The same goes for a power cut after which the tape still has its end of data, for example because nothing was in the memory of the drive. While many files are copied to staging, nothing is synced, so there it is the last batch. Nothing that a sync has saved is written again, also if tapeshelf ends before the catalog knows about it.
- **A real power cut during a write costs the whole session that it has interrupted**, also what was synced, because the tape then has no end of data. The job writes all of that again on another tape. What was read back before is not lost; see "A tape without an end of data".
- A restart of tapeshelf or of its container is no power cut, also if it was killed: the job goes on by itself. After a real one, which tapeshelf recognises because the computer was started anew, the job asks first, but only if the tape was mounted for writing at that moment. It does not ask if the tape is in the drive and has no end of data, because then there is nothing to decide: it leaves the tape. While the job plans, formats, reads back or waits for a tape, nothing can be lost, and it goes on by itself.
- After a kill, or a power cut that has left the end of data on the tape, LTFS has to find the last data and repair its index before anything else is written. On a full tape that can take long. The job says so, and can be cancelled meanwhile. Then the job compares the tape with the catalog. What the last sync has brought to the tape is recorded and read back like everything else. Files that nobody has recorded are taken off the tape if the NAS still has exactly the same ones, because then they are written again. Anything else that the catalog does not know stays on the tape and does not count.
- **If tapeshelf or LTFS is killed just while the tape is unmounted**, or the cable comes off then, the index partition can have no index at all, because LTFS overwrites it. tapeshelf still knows the tape: by the label at its beginning, and by the index of the data partition that the chip names, if the chip shows that it is at least as new as the last proper unmount. The next job that writes to the tape repairs it, as after any kill.
- **If that proof is missing**, the tape counts as one that cannot be read, and the log says why. tapeshelf does not call it foreign data if the data partition has more than its first index. A tape on which somebody broke off the format has no more than that, and is other data as before.
- A job writes as many volumes as it needs, one after the other. Each is read back and described before the job asks for the next blank tape, and each time the job looks again at what waits: what somebody has kept for later meanwhile is not written. What is left for another volume has to reach the threshold of the collection by itself, unless somebody has said "write now". Otherwise the job ends, and the rest waits.
- The job says which tape of how many it is at. The number of tapes is what the plan says now, so it can change while the job runs. Only the tape in hand has its number; the next one gets it when it is its turn.
- A job ends if nothing on a new tape was right, so that a broken drive or a bad folder does not use up the blank tapes. An item that could not be written is not tried again by the same job.
- One collection has one write job at a time.
- An item stays on its tape. If it gets new files later, or if one of its files could not be read or was not right on the tape, only that goes on waiting. It goes to the same tape as long as that is open, and to another one when it is closed. To write the whole item again could take a whole tape.
- Nothing is ever added to a closed volume. A volume closes when the job is done with it, if the plan says so: the threshold of the collection is reached, gaps are not filled and the next volume begins, the tape has ended, or a file goes on on the next tape.
- **A file that is larger than a tape** is read once while it is written, and hashed again on the way. If all parts together are not what the last scan has found, the file has changed without a new size or date, and it begins again. If the catalog does not know its hash yet, the job reads the whole file once before it asks for a tape, because each tape has to say what the whole is.
- If such a large file changes before its last part is written, what the tapes have of it is worth nothing. It begins again on a new tape, and until then nothing claims to have it. If it only cannot be read, its parts stay good, and the next job goes on behind them.
- A tape with data on it is never overwritten unless the user types ERASE. See "Which tape a job takes".
- Files are never deleted from the NAS by tapeshelf.

### A tape without an end of data

A drive marks the end of the data on a tape. If its power fails while it writes, this mark can be missing afterwards. Then LTFS does not mount the tape any more, also not read-only.

- **The drive itself says that the end is missing.** tapeshelf asks it when a tape is loaded, before any program of LTFS starts.
- **tapeshelf starts no program of LTFS for such a tape, and writes nothing to it:** no repair, no file, and nothing in its chip. The only exception is to erase it after somebody has typed ERASE; see "Which tape a job takes".
- **Why it is never repaired:** with an HP LTO-5 drive and LTFS 2.4.9.0, the repair of LTFS failed on both tapes that were tried, after up to 1 h 40 min, and a new end that was written by hand made data unreadable that lay far in front of it, also on both. As long as nothing was written to the tape, everything could be read up to the place of the cut. Nobody has tried other drives.
- **A drive that cannot say whether the end is there:** if the record of the job shows that the power was gone while the tape was mounted for writing, tapeshelf treats the tape as one without an end of data (the decision of the owner of 2027-01-01). The log says that the drive cannot tell, and that tapeshelf does not risk the tape. Without such a record, everything is as for a tape with its end.
- **Reading such a tape in a drive that cannot say it:** what the catalog knows is enough, so a job that only reads does not ask for the tab. If the catalog does not know it yet, and the tape was not unmounted properly, a job asks for it once with its write-protect tab closed, as for every tape that needs a repair. Then LTFS can look at it without writing, and reports that the end is missing. From then on, the catalog knows it.
- **What can come back** is what the tape had at its last proper unmount. tapeshelf takes the index from then and reads the files itself, without LTFS. The write-protect tab can stay open as soon as the drive or the catalog knows that the end is missing. Every file that ever counted is among them, because a file counts only after it was read back, and the tape is unmounted before that. A check can also add files that only an interrupted session has written, while the end is still there. Then it closes the tape, so that no later write can cost the end; see "Checking a tape". Each one is compared with its checksum.
- **What the interrupted session has written does not count**, also if it was synced, and tapeshelf does not look for it. It waits again. If a file of it was deleted from the NAS meanwhile and no other tape has it, tapeshelf cannot bring it back.
- **If the power fails just while the tape is unmounted**, the index partition can lose its only index, because LTFS overwrites it. Before that, LTFS writes the same index to the data partition and notes its place in the chip. tapeshelf takes that one if the chip shows that it is at least as new as the last proper unmount. It can also have files of the interrupted session. They do not count either, but they can be read. This order was read in the source of LTFS 2.4.9.0, and three such cuts with an HP LTO-5 drive fit it: after two, both indexes were whole, and after the third, the index partition had no end of data and the data partition had the new index. `tapeshelf lab` read the files without LTFS each time; "Run 4" in `docs/hardware-runs.md` has the details.
- **If there is no complete index**, or the chip does not show that the one of the data partition is new enough, tapeshelf cannot read the tape. The error and the log say why. tapeshelf takes no index that could lack files that count by what the chip says, and never searches the data partition for one.
- **Such a tape is still no foreign data**, because its label says that it has an LTFS volume. If the catalog knows that volume, the pages and the jobs name the tape, and it is damaged or retired like any other tape without an end of data. Only its name is known then: nothing on it is read, written or counted. An older drive agent does not send the label, so the tape has no number there. A format that a power cut has broken off behind the label looks the same, and counts as such a tape too.
- **The tape is damaged** if a file on it ever counted, or if the catalog may not know everything that is on it. **Otherwise it is retired**, also if it was made as a copy or in place of another tape and was not complete. Its number is used up in both cases. Nothing on it counts, and no check, no "Found" and no "Keep it" changes that (the decision of the owner of 2027-01-01).

**What a job does** that finds its tape without an end of data:

- **A job that writes** leaves the tape, records why, and goes on with a blank one, without a question. It writes what the interrupted session had written, and also what had counted on the old tape, as far as the NAS still has it and no other tape that counts does. What had counted does not have to reach the threshold of the collection again, because it was archived before. The log names what only the old tape has.
- **It does the same if only the drive was without power**, and the computer was not started anew.
- **If the tape is not in the drive**, the job asks as after any power cut, and looks at the tape when it is there.
- **A snapshot** ends its chain with the tape. The job takes the same snapshot again, as a full copy on a new tape. The second chain does the same with its own tape.
- **A copy, a rebuild and a move** ask for the next blank tape if the new tape has lost its end, as if it had turned out to be bad. The tapes that they read are never touched. If a job was adding to a rebuilt tape what it had lacked, it ends and says so, and the files stay where they came from.
- **A drive test** says that the power was gone, and not that the drive has failed.

The page "Insert a tape" says that the old tape goes back into its case, and that nobody should repair it with another program. The card on Problems says what only this tape has; see "Problems".

### Before something is added to the only copy

A power cut while something is added to a tape can take away the whole tape as a copy, also the files that were on it before. They come back only through tapeshelf and with a restore of hours. So tapeshelf does not add to a tape that has the only copy of files before the owner has agreed.

- **Which jobs ask:** a write job that adds to an open volume, a snapshot and the second copy of a snapshot on a tape of their chain, and the job that adds later what a rebuilt tape has lacked. They ask also if they only write the description of the tape. A job does not ask about a tape that it has formatted itself.
- **When:** before the tape is mounted for writing. The job stops, and gives its drive to others. That holds for a job that has begun by itself at night, too. Nobody has to insert the tape for the question. A job that has begun to add to the tape does not ask in the middle, whatever happens on the NAS meanwhile.
- **"Exists nowhere else"** means the third group of "Lost and damaged tapes": the NAS does not have the content, as of the last scan, and no other tape that counts has it. Older versions of files and the files of old snapshots count as well. Every doubt that is named there counts as "only here", for example if the last scan has not come to its end or could not look into a folder of the collection, or if the other tape must be checked itself.
- **What the question says:** how many files exist nowhere else and how large they are, what a power cut would do to them, and what each answer costs. It also says that nobody is asked when another tape that counts has these files.
- **"Add to this tape"** is kept with the tape. Nobody is asked about it again, by this or any other job (the decision of the owner of 2027-01-01).
- **"Use a blank tape"** closes the tape, and the job goes on with the next volume. That costs a blank tape and the room that is left on the old one. For a chain of snapshots, it ends the chain, and the snapshot is a full copy on the new tape. The question says so before. The job that adds later what a rebuilt tape has lacked does not offer it, because its tape is full already and its volume has no next tape for that. Who does not want to add there cancels the job.
- To cancel the job changes nothing on the tape and answers nothing: the next job asks again.
- The note on an old tape never asks; see "Old tapes after the replacement".

### Which tape a job takes

A job that needs its own tape takes only that one: the same cartridge with the same volume on it, whatever the labels say. Nothing is written to any other tape. A tape of the catalog stays in the drive until somebody ejects it: the page "Insert a tape" names it, says into which case it goes, and has "Eject now". Every other tape is ejected. "Whose tape is in the drive" below says when that is a mistake to talk about.

A job that needs a blank tape, also a drive test, does this:

| In the drive | What happens |
| --- | --- |
| a blank tape that the drive can write | It is used. Blank means that the drive has proved it. Any doubt, such as an error while reading, counts as "not blank". While the drive still moves the tape, tapeshelf waits and does not judge it. If the first look fails, there is a second one, but a tape whose beginning the drive could not read once stays "not blank" until it is erased or inserted again. |
| a tape of the library | It stays in the drive, and nothing is written to it. If somebody has inserted it by mistake, the message names it and its number, and the page "Insert a tape" has "Eject now". |
| a blank tape on a cartridge of the library | The same, as long as the catalog counts on that cartridge. |
| a tape with data that nobody here counts on | The job asks. The user types ERASE, or inserts another tape. |
| a write-protected tape | Ejected, with a note about the red tab. |
| a tape whose chip or data the drive cannot identify, or one that cannot be used, see "Generations" | Ejected. There is no question about it. |
| a cleaning cartridge | It cleans the drive, the date is recorded, and the job asks for its tape again. |

**Tapes that were in the library.** The question comes only for a tape that the user has marked as destroyed or retired. It says which tape it was and how many of its files exist nowhere else. It also says how many count as on the NAS although no scan has found their folder since the catalog came back from the tapes, and whether the tape can have files that the catalog does not know. A tape that counts, and one marked as lost, damaged or replaced, is never offered, also if all its files have a copy elsewhere: a lost one was just found, a damaged one may have the last copy of a file, and a replaced one still has its files. The message says what to do instead. A tape that the job has left in the drive is looked at once more when somebody has taken it out and inserts it again, so a decision about it counts for the job that waits. The same is true for a copy of the volume on another cartridge.

**Tapes without an end of data.** A retired one gets the question with ERASE like any other retired tape, and so does one that is not of this library. The question also says that the tape has no end of data after a power cut, and that it can only be erased here to be used again. After ERASE it is a blank tape like any other. A damaged one is never offered, as above. The same holds if only the label of the tape can be read.

**Tapes of another tapeshelf,** with another prefix or another catalog, are like the tapes of any other program: this instance cannot know whether somebody counts on them. The question says that tapeshelf has written the tape, with its number and its collection, and warns that a lost catalog can be recovered from it.

**What was left behind.** A tape on which formatting or erasing was interrupted, or with the data of a drive test that has failed or was cancelled, is not blank. The question comes for it, too. If a job was interrupted while it formatted, the number of that tape is used up.

**What ERASE is worth:**

- It is exactly this word, in capital letters, and the server checks it. A script sends it, too.
- It is for the tape that is in the drive at that moment, and only until it leaves the drive, is ejected, or the server or the drive restarts. The same tape inserted again gets a new question.
- It counts once. Before it erases, the job compares the cartridge and what is on it again. If anything is different, nothing is erased, and the job asks again.
- It is for what the question has said. Days can lie between a question and its answer, so the numbers are read again. If more files can be lost by then, nothing is erased, and the job asks again with the new numbers and says why.
- If the job was skipped, paused or cancelled meanwhile, the answer comes too late and is refused. If the job does not need a tape any more, nothing is erased.
- If erasing is interrupted, the job does not go on by itself: it asks again. If the drive cannot erase the tape, or the tape is not blank after that, it is ejected, and the message says not to use it any more.

**Where the question is.** It is one question with the same words everywhere: what kind of tape it is, its name, what LTFS finds on it, the field for ERASE, and "Eject now". For a tape that tapeshelf has written, it has the way to the recovery of the catalog too.

- It is on the job on Jobs, on the page of the job, `/jobs/{id}/insert-tape`, and for tape 1 on the page First tape of the setup. Overview has an amber box above everything else, "The tape in the drive has data on it", with the name of the tape and one button, "Decide about this tape". The notification says that a decision is needed.
- **A job that waits does not look like one that writes.** Overview, Jobs and the box of the drive say "Waiting for your decision". A job that waits and has moved nothing yet has no bar and no percentage.
- **Names follow what somebody has to do.** The page of the job and every link to it say "Insert a tape" or "Insert the tape" only while the job needs one: the drive is empty, or a wrong tape is in it. With a question, both say "Decide about this tape". While the drive asks for a cleaning, the title is "Clean the drive". If nobody has to do anything, it is "The tape of this job": the job works or is over, tapeshelf has yet to look at the tape that is inside, or the drive is cleaning itself, and then the page says to leave the cartridge in.

**Whose tape is in the drive.** The tape of the job before is usually still there when the next job needs another one. That is no mistake, so the job ejects it and only asks for its own tape: no message, no page and no log says a word about a wrong tape. The page "Insert a tape" says that this one is out of the drive and into which case it goes.

- A tape is "done with" as soon as a job has used it: written, formatted or erased it, or read it because it was the right one. It stays that until it leaves the drive. A job that has only looked at a tape to see whether it is blank has not used it.
- Any other tape is one that somebody has inserted, so the job names it and says that nothing was written to it. A tape of the catalog stays in the drive then, and the job does not look at it again until it has left the drive. The same goes for a tape that was ejected and is inserted again, and for one that is taken out and put back between two looks of tapeshelf at the drive.
- Each drive has its own answer. It is stored, so it survives a restart of tapeshelf, and of the drive.
- **What nobody can know:** while tapeshelf or the drive is off, somebody can take a tape out and put the same one in again. It counts as done with then, like the tape that is in the drive when a version without this rule is updated. The sentences are true in both cases, because they only say that the job needs another tape.
- If a tape cannot be used for a reason that matters, such as the red tab, the job says that in any case. It says "nothing was written to it" only if no job has used the tape since it was inserted.

### The page Jobs

- **The card of a job names the tape that it uses now**, not every tape that it needs. A copy, a rebuild and a move with one drive name the tape that they read, and then the new one. With two drives, they name both as long as files go from one to the other, and only the new tape while it is read back. While a job is paused or has stopped, that stays. While it waits for a tape, the card names only the one to insert.
- **How long something takes** comes from how fast the drive was lately. For each kind of job and each of its steps that moves data, it is the middle one of the last five that took at least a minute. As long as nobody has measured that, it is the speed that the drive can reach with the tape, which is the best case. With several drives, nobody knows which one takes a job, so there are no times.
- A job in the queue says how much it moves, when somebody has to insert which tapes, and about how long it takes. The time until a tape is needed includes reading back what is written before. What is not known is left out.
- **The box "Blank tapes you have"** is the one of the page Tapes; see "Tapes". tapeshelf takes off one for each blank tape that it writes to.
- **The box "Notifications"** says what each channel tells somebody, and leads to the settings.
- **The list "Done"** says how each job has ended. A write or a copy is "verified" when everything was read back. A restore is "verified" when each file was compared with its checksum while it was read from the tape. What it has written to the NAS is not read again, except the files that were in parts. A check is "healthy", or "not healthy" if something on the tape is wrong. The check of a drive that could not read some of the tapes is "not all readable", in amber and not in red, because the drive can be what is wrong. A job that a problem has held up and that is done now has "finished late", with what was in the way, and from when until when. That somebody had to insert a tape or had to type ERASE is no such problem. A cancelled job says how far it came: the step and how much of it was done, what it has left on the tape, and what it has written to the tape before. It does not say any more what it has asked for.
- **A button acts on what its card shows.** If somebody else was faster, or the job or the tape is another one by now, nothing happens: the card shows what is there now, with a message. This goes for "Skip, run the next job", "Remind me in 1 h", "Eject now" and every answer to a problem.

### A job that waits for a tape

The page "Insert a tape" of a job (`/jobs/{id}/insert-tape`) is for somebody who stands at the drive with a phone. It follows the job by itself.

- It says which tape the job needs, where that tape is, which drive to use if there are several, and what happens with every other tape. If the tape is at another place or on the way to one, it says so and proposes to skip the job.
- For another tape in the drive it says what that tape is, and what happens with it. If a job has used that tape, nothing is wrong, and the page only says that it can go back into its case. One from the catalog is never offered for erasing. For a tape with data that nobody here counts on, somebody types ERASE; a click is not enough. The field and the button name the tape that is erased. The page shows how many files are on it and the first folders, so that people recognise their own tape.
- The second copy of a snapshot waits without the drive from the beginning, as if somebody had skipped it. The user is asked for its tape all the same.
- For copy 2 or 3, the page says which copy the tape is or becomes, and where it belongs afterwards.
- **Skip, run the next job** gives the drive to the next job in the queue. The skipped one is not lost: it goes on when its tape is inserted while no job runs in the drive. If it has asked about the tape in the drive, the question is gone, and it does not ask about that tape again: it goes on with a blank one.
- **Remind me in 1 h** changes nothing for the job. It goes on as soon as it has its tape, and a question stays open.
- **Eject now** works while no job uses the tape. It takes a question about the tape back. tapeshelf can also eject a tape that no job needs by itself; see "A tape that no job needs".

### Problems

The page "Problems" (`/problems`) has what waits for a decision and is more than a tape to insert: jobs that have stopped, jobs that wait for a folder, a cleaning or an answer, drives that ask for cleaning, folders that the last scan could not judge, and tapes without an end of data that have something which is nowhere else. A job that has failed is over, so it is in the history and not here.

- Each card says what has happened, what is safe, and what to do. The questions about emptied folders are worded as questions; see "An emptied folder" below.
- The page Jobs says how many there are, with a link. The number in the sidebar stays the number of jobs.
- A problem that is solved in one tab disappears from all of them.

What each kind does to its job, and what the user can answer:

| What has happened | The job | Answers |
| --- | --- | --- |
| The tape in the drive has data of somebody else | waits and keeps its drive | type ERASE, or insert another tape |
| A folder can't be reached | waits and tries again every 15 minutes, and stops after 6 hours | Try now; Finish without them, add them later. For a snapshot: Finish without a snapshot |
| The command before a snapshot has failed, or took longer than an hour | has stopped before it has touched a tape | Run it again |
| Write error on a tape | has stopped. The tape is closed and suspect | Insert a blank tape; Clean the drive first |
| A tape does not keep what is written to it, also the second time | the same | the same |
| LTFS can't read the tape of a job | has stopped. The tape is not changed, and it is suspect when the job goes on or ends without it | Try again; Clean the drive first; Go on without the tape |
| Nothing of what waits fits on an empty tape | has stopped before it takes another blank tape | Insert a blank tape |
| The drive was gone, or LTFS ended, three times at the same place | has stopped | Continue |
| Stopped by a power cut | has stopped, and does not keep its drive | Continue; Later, which leaves the job stopped until somebody resumes it on the page Jobs. The tape is not changed before that. This is for a tape that still has its end of data, or that is not in the drive yet |
| A tape has no end of data after a power cut | has left the tape and goes on with a blank one. The tape is damaged, and nothing repairs it or writes to it | none. The card says how many files the NAS has, how many another tape has and how many only this one has, with the way to restore these. It ends when nothing is only on this tape any more, or when the tape is retired, replaced or destroyed. It stays as long as nobody can be sure of that: if the catalog may not know every file of the tape, or if no scan has seen some of them on the NAS since the catalog came back from the tapes. A tape that is retired from the beginning gets no card. The numbers follow each scan and each job, and if something is only on this tape again later, there is a new card. Overview has the card too, above everything else |
| The tape has files that exist nowhere else, and the job would add to it | has stopped before it has mounted the tape, and does not keep its drive | Add to this tape; Use a blank tape. See "Before something is added to the only copy" |
| A tape has failed its check | is over. The tape is closed and suspect | Rebuild the tape, or What to do now for an older copy or a tape of snapshots, Check again; the list of the files |
| The drive asks for cleaning | goes on | Clean the drive first. It ends when the drive does not ask any more |

- An answer counts once, and only as long as the problem is open. If somebody has answered in another window, or has cancelled the job, a second answer is refused and changes nothing.
- While a job waits for an answer, it can be cancelled on the page Jobs like any other one. What is on a tape stays there.
- What needs no answer is no problem, except for a drive that asks for cleaning and a tape without an end of data: that a tape had no room for a new manifest, or which files could not be read, is in the log of the job.

### A buffer for slow sources

A drive cannot write as slowly as it likes. If a source gives less, the tape stops, goes back a little and starts again, which wears the tape and the drive. `/staging` is the buffer against that: files are collected there before the tape starts, and while it runs, more of them are collected.

- **What is counted:** for each job that writes a tape, and for each mount that it reads, how often the tape had no data, how long, how fast the source was, and how much went through `/staging` or why not. The drive has a memory of its own, so a short pause of the source is no stop. Not counted are the syncs, another tape, a pause by the user, a share that is gone, and the stops to fill the buffer again. The numbers are calculated from what tapeshelf sees. The counters of the drive are not read, because it is not known whether that disturbs a write.
- **When it is too often:** more than 100 stops for a full tape, at least 10 of them in the job, and the job has written at least a thirtieth of a tape from this source, which is 50 GB with LTO-5. The last such job decides, if it is not older than 180 days. These limits are chosen and not measured; run 2 in `docs/hardware-runs.md` shows whether they are right.
- **Before the first tape**, the speeds of the storage check say the same: a source that would stop the tape more than 100 times, with no `/staging` that can help, is named.
- **The reasons:** no folder is mounted at `/staging`; nothing can be written there; there is too little room, or the buffer is set too small; it is on the disk of the source; its disk is slower than the drive needs; the setting `TAPESHELF_STAGE_BELOW_MB_S` keeps the source away from it; or the source is fast enough on average but has gaps.
- **The proposal** is 100 GB, or so much more that a full tape stops about 100 times at most: 150 GB for LTO-8, 200 for LTO-9 and 300 for LTO-10. If the disk has less room, and less is enough too, it is less. A file may be larger than the buffer, because it goes through it piece by piece.
- **How it works:** the buffer is filled before the tape starts. Then it is emptied to the tape and filled again at the same time, until it is empty, and the tape waits until it is full. The tape runs longer that way than with two halves or with filling and emptying in turns. It starts before the buffer is full if everything that is left comes in time. The buffer never takes more than its size, and always leaves 1 GB of the disk free. The order of the files stays the same.
- **A disk that is too slow** to be read and written at the same time is noticed by the job itself within seconds. Until its end, it then fills the buffer and empties it in turns. If the disk is too slow even for that, the files go to the tape directly.
- **Nothing counts as written** because it is in the buffer, only because it is on the tape and the tape has an index with it. After a power cut, a pause or an error, what was in the buffer is read from the source again.
- **Small files** fill the buffer too: up to 100,000 of them wait in it, also in packs, because their names are in the memory.
- **What it changes:** the tape stops only to fill the buffer again. That is 10 times for a full LTO-5 tape with 100 GB and a source that gives 38 MB/s, and 14 times at most. A job takes about as long as before. With a disk that does one after the other, a full LTO-5 tape takes about 3 hours more. The disk must be read faster than the lowest speed of the drive. If a buffer does not at least halve the stops, nobody is asked to make one.
- **A source that turns out to be slow** while a large file is on its way to the tape goes through the buffer from there on.
- **The question** is a card on Overview and on Jobs, while the job writes and afterwards. It says how often the tape has stopped and why, what a stop does, what a buffer is, and what it changes, also how long the job takes. The word on the pages is "buffer". The card is calm, because nothing is broken. There is a card only for a source that has stopped the tape; one of which only the speed is known is named in the setup and on the page about the buffer. One message goes out for each source.
- **The steps** are on a page of their own, `/drives/buffer`, which also works during the setup. They are only those for this case: the disk and what it must have, the folder, the line for `compose.yml`, the command that starts tapeshelf again. A setting has a button, or a line for `compose.yml` if it comes from there. A job that runs takes a setting over with its next tape, or after a pause or a new start.
- **The folder is checked** on the same page: whether something is mounted there, its free room and its speed. A folder that is only inside the container, or on the disk of the slow files, is no buffer, and the page says so.
- **A folder that does not answer** within 2 seconds counts as one that cannot be used, so the card asks for a change. tapeshelf then looks at it again every 5 seconds, and when it answers, the card and the page follow by themselves.
- **The speed of the folder** is measured by writing a file and reading it while another part is written, with 1 GB at most and for 10 seconds at most. That happens with "Check again", and once at a start if a job has needed a buffer and no job is about to run. It is refused while a job runs, because the job may use the disk, and it ends when a job begins. The file has no name while something is in it, so nothing stays if the process dies.
- **Whether it has helped** is said once after the next job: the card shows both jobs for three days, and one message goes out.
- **A copy or a new tape from other tapes** is written from `/staging`. If the tape stops too often there, only a faster disk helps. A copy with two drives comes from the original itself, see "A copy with two drives"; there the buffer helps as for a slow folder, and nothing is counted, because there is no folder to advise about.
- **Nobody is asked again and again:** "Not now" lasts 30 days, and "never" is for the source. The page Drives leads to the page about the buffer, which has the answers and "Ask again". After a change, nothing is asked until the next job shows whether it has helped.
- None of this ever stops a job or makes it fail.

### What a job says while files wait for the tape

Files wait in `/staging`, or in the spool of a drive on another computer (see `docs/drive-agent.md`). The tape has nothing for hours then, and nothing is wrong. So the card of a job that writes a tape says what happens next and when, on the page Jobs, and in a few words on Overview and at the drive.

- **The largest text is about what comes next:** "The tape starts in about 9 min", "The tape goes on in about 45 min", "43% on tape, about 6 min left", "39% compared, about 7 min left". Below it is why, and below that are the bars.
- **While files are collected, the state is "Collecting files"**, and the drive "Waits on purpose". Both say from when on the tape writes.
- **One bar has what is collected, with a mark where the tape starts, and one has what is on the tape.** Everything about how far a job is counts only what is on the tape, as before.
- **The mark comes from the rules by which the tape starts**, and not from a second guess: the buffer is full, everything is there, or the rest comes in time. It moves with the speed of the files. With "Collect everything first" it is at the end. A tape can only start with a complete file, so the mark is never before the end of the file that arrives now.
- **What nobody knows is not said.** In the first minute, or with an older program on the computer with the drive, there is no mark and no time, and the text says that it is not known yet.
- **If the job is larger than the buffer, the bar is the buffer:** how full it is, and at which level the tape starts.
- **While the tape runs, the bar shows what still waits**, and the text says whether that is enough to the end. How often the tape has stopped is below the steps.
- **"Nothing has arrived" is said after a minute** in which the NAS has not answered one read. It is not said while files are hashed, while the tape is wound, or while the job waits for room in a full buffer. After two minutes the job waits for the folder, and Problems has it, as before.
- **When the job is done** counts the wait for the start and the time until everything has come.
- The numbers move about once a second. Each bar has its numbers as text, also for screen readers, and nothing is said only by a colour.
- A job without a buffer has the same card with the bar of the tape alone.

### The settings of writing

The page Drives has the five values that say how files get to a tape: the memory for each drive, how much an interruption may cost, which folders go through the buffer, which ones always do, and how large the buffer is. Each has a sentence that says what it changes and when to touch it, for somebody who does not know tapes, and the value that it has at first. The page about the buffer proposes values for this household and has buttons for them; both change the same settings.

- **Which folders go through the buffer** is a choice, because the numbers `-1` and `0` of `TAPESHELF_STAGE_BELOW_MB_S` say nothing to anybody: those that are too slow for the drive, those below a speed of one's own, or only those in the list.
- A value that is set in compose.yml is locked, as everywhere.

**Two windows.** A page of the settings follows what is changed in another window or by a script, and so does the list of the API tokens. A form in which somebody types, or has made a mistake, stays as it is. If one of its settings was changed elsewhere in the meantime, "Save" is refused, changes nothing and leaves what was typed; a change of other settings is no reason to refuse.

## Catalog and metadata

- The catalog lives in `/data` (SQLite) and knows every file ever archived, every version, where it is on tape and whether it is still on the NAS. Around 300 bytes per file; the sample install has 509,871 files and a 180 MB catalog.
- Per file: path, item, size and mtime, sha256, tape location, versions, seen on the NAS, last check; optional owner and permissions, MIME type from contents, extended attributes (see "Owner, type and extended attributes"); photo and video details (date taken, camera, length, GPS optional) only in Photos collections.
- The catalog is backed up nightly to the NAS (keep last 30) and copied to every tape. See "Backups of the catalog". If `/data` is lost, the newest catalog is rebuilt from any tape plus the tapes written after it; see "Recovering the catalog".
- Change detection by size and mtime, then sha256. Moved or renamed files with the same content are recorded in the catalog only, not written again.

### Owner, type and extended attributes

Three switches in the settings decide what else tapeshelf keeps about a file.

| Switch | What is kept | Where | At first |
| --- | --- | --- | --- |
| Owner and permissions | the numbers of the user and the group, and the mode, such as `1000:100 0644` | catalog, manifest on the tape, packs | on |
| Type from contents | such as `text/plain`, from the first bytes of the file and not from its name | catalog | on |
| Extended attributes | names and values of those that begin with `user.` | catalog, manifest on the tape, packs | off |

- **None of it is a change of the file.** After `chmod` or `chown`, the catalog has the new owner and mode with the next scan. There is no new version, nothing under "What changed", and nothing goes on tape again. The tape keeps what it got.
- **After a switch is turned on:** the owner, the mode and the attributes of all files are there after the next scan. The type comes only when a file is read anyway, because it is new, was touched or goes on tape. Nothing is read again just for its type, so old files stay without one.
- **After a switch is turned off,** tapeshelf collects nothing more and writes nothing more of it to tapes. Owners, modes and types that the catalog has stay there as they were last seen. Extended attributes are deleted from the catalog at once, because they can be secret. The database file in `/data` can have remains of them until it uses the space again; new backups and the copies on tapes have none. Tapes and backups that exist stay as they are.
- **Owners are numbers.** A container does not know the users of the NAS, and a wrong name would be worse than none. The details of a file on the page Files show them with the mode, such as `1000:100 0644`, and the whole sha256, which can be compared with what `sha256sum` says.
- **Which attributes.** Never those of the system: `security.*`, `trusted.*` and `system.*`, which also has the ACLs. Of a file with an ACL, the mode is kept, and its group digit is the mask. Two in `user.` that Samba and Netatalk write by themselves are left out too: `user.DOSATTRIB` and `user.org.netatalk.Metadata`.
- **Limits:** 32 attributes of a file, and 4096 bytes for all names and values together. They are taken in the order of their names; one that does not fit is left out whole, and the details of the file say how many those are.
- **Values are never shown,** neither on the page Files nor in the API, only names and sizes. They are in the catalog, in its backups and on the tapes. Nothing there is encrypted.
- Attributes need one more question to the NAS for each file, so a scan takes longer with them. Files on a cloud mount are not asked.
- A file that is restored gets its owner, mode and attributes back if they are known and the system allows it. It never becomes setuid or setgid. If it cannot have its owner, see "Who may open what comes back".

### Rebuilding the catalog from tapes

- The page is for a data folder that is empty or lost. Any tape will do as the first one, and the others may come in any order and on another day.
- **The newest copy of the catalog counts.** If two tapes say different things, the one that was written last is right. An older copy never replaces a newer one.
- A tape that was open in the copy that was read may have newer files, so the page asks for it, the one that was written last first. It can be skipped, or be damaged. Then the page says which tapes are missing and since when, and they can be added later.
- A tape of another tapeshelf can have the same number as one of this library. It is recognised by its id, and nothing is read from it into the catalog.
- **A tape that is not added** gets the reason, on the page and in the job. "Which tapes belong together" below has the reasons. Only a tape whose own catalog says so is called one of another tapeshelf.
- Reading never changes a tape. To start with an empty catalog instead, somebody has to type FRESH, because the numbers of the tapes begin again.
- A tape without an end of data can be read too, with what it had at its last proper unmount. See "Recovering the catalog".
- Four things are on no tape and must be set again: the addresses for notifications, the commands before a snapshot, the sign-in if it was set in the settings, and the API tokens. The computer with the drive needs no new token for that: it can be accepted with the one that it has ("Tape drives").
- None of these is taken from a tape either, even if one has it: a tape from before a rule, or one that somebody has changed. Above all, no command ever runs because a tape says so. A backup on the NAS keeps the addresses and the commands.
- **The sign-in belongs to the instance and not to the catalog.** After a recovery, it is exactly as this instance had it before, also if it had none, whatever the tape says. Otherwise a tape could open an instance to everybody, or lock its owner out with the address of an old proxy. The same goes for starting afresh with FRESH.

### Looking at the catalog

| Filter | Files in the list |
| --- | --- |
| Not on tape yet | on the NAS, and no tape that counts has their content. These are the files that are "waiting" and those that are kept for later. A file comes back here when its only tape is lost |
| Later | the part of "Not on tape yet" that is kept for later; see "Choosing what goes on tape" |
| Only on tape | their content is not on the NAS any more, and at least one tape that counts has it. A file that was moved, or that has a duplicate in the collection, is not among them |
| Deleted from the NAS | the last scan did not find them, and not at another path either, whether a tape has them or not |

- A folder with something that waits is "not on tape yet", also if other files in it are kept for later. It is "later" if everything in it that no tape has is kept for later. Both amounts are shown beside each other.
- A file that is gone from the NAS and whose tapes are all lost, damaged, destroyed, replaced or retired is "lost". It stays in the catalog, with its versions and the tapes, because a lost tape can be found.
- A folder that was renamed or moved stays in the list under its old name, as "moved on the NAS", whether something was written under that name or not. When it is opened, it names the new path of its first file. If only a part was moved, it says how many files that were, beside what was deleted or is lost. What was moved and is now neither on the NAS nor on a tape that counts is lost, so a folder of which nothing else is left says "lost".
- The contents of a tape stay visible after it was lost or replaced. They are what was written to it, at the paths of that time.
- **The tapes of a file or a folder** are listed copy 1 first, then copy 2 and 3, and the tapes of one copy by their volume; a tape that does not count any more comes last. The order in which they were written does not count: copy 1 of a volume that was rebuilt or moved is newer than its copy 2. Find and restore names something else there: the tapes from which a restore would read it; see "Finding and restoring files".

**Search** finds a file if every word is somewhere in its path: in its name or in a folder above, also in the middle of a name, in any order.

- Capital letters and accents make no difference, in both directions: `zdjecia` finds `Zdjęcia`, and `Łódź` finds `lodz`. `ß` is the same as `ss`, and curly quotes and long dashes are the same as those on the keyboard.
- No character has a special meaning: `*`, `"`, `(`, `-` or `AND` are looked for as they are. A word can have `/` in it, so a part of a path works.
- One or two letters work, also in Chinese or Japanese. A word in a name with spaces is found as several words.
- Files that are not on the NAS any more are found only if the user asks for them, as the page Restore does.
- The order is that in which tapeshelf found the files on the NAS, so files of one folder mostly follow each other. There is no ranking.

### Finding and restoring files

The pages "By collection" and "By tape" show the catalog, and "Find and restore" selects what comes back. Search, filter, folder and page are in the address, so a link, a reload and the button Back keep them.

- A large catalog is read in parts. While there is more to read, a page never says that nothing was found: it goes on by itself for some time, with a button to stop it, and then asks.
- **A page of a search** has 50 files, and below them the first five items to which they belong, to restore whole. Its title counts both, as rows: "55 results so far" while more follow, "55 results on this page" on a later page. A page with fewer files that stopped because the catalog is large says so, however many items it has.
- **What can be selected:** files, an older version of a file, whole items and whole folders. The page Photos leads here with photos and whole months; see "Selecting photos". The selection stays while the user searches, opens folders and turns pages. It is in the address, too, so it has at most 100 entries, and fewer if their paths are very long; a folder counts as one, with any number of files in it, and so do months of photos that follow each other. More than 40 single photos from the page Photos are one entry together, with room for about 2,000, or for 5,000 that follow each other. Over that, the page says so and restores nothing. The API takes 10,000.
- **What it takes** stands below the selection: the tapes in the order in which the job asks for them, with their places or "in the drive", about how long it takes, and how much room there is. The page asks for it again only when the selection or the folder changes.
- **"Search" is the orange button until something can be restored** (the decision of the owner of 2026-12-21). From then on "Restore · add to queue" is the next thing to do and the only orange button, and "Search" is grey. Somebody who may not restore keeps the orange "Search".
- **A small picture** is in front of each photo that has its preview in tapeshelf.
- **A refusal** stands next to what it concerns, the folder or the selection, and what was typed stays. The button is checked again when somebody presses it.
- **A link with a path** (`/restore?select=…`) selects a file or a folder, also one that is gone from the NAS. The path is absolute, or begins below the storage folder. Of a file it is the newest version that a tape has. If several collections have had the path, it is the one whose tapes have it, and then the one to which the path belongs now. If the catalog does not have it, the page says so and looks for the last part of it.
- What overlaps is restored once. An older version of a file is something of its own.
- **A folder, an item or a collection brings back everything that is in it now, and every path in it that is gone from the NAS,** as far as a tape has the content. Only a path that a file has left, and under which nothing was ever written, does not come back. So for a file that was moved or renamed, this is what counts:

  | The file was moved | What comes back |
  | --- | --- |
  | before it was written | only the new path |
  | after it was written | both. The old path is what the tape has, and the new one is what the NAS has had since |
  | several times | the path under which it was written, and the last one. Those in between do not |

  So a folder that was renamed after it was written can be selected under both names, alone or as a part of what is around it, and the lists, the plan and the API name its tapes for both. A folder that was moved to another collection has no tape there yet, because each collection has tapes of its own: it waits, and its old path still brings it back.

  A path without anything written under it is in nothing that can be restored: not in the manifest and the README of a tape, not in its summary, and not under "Only on tape". But nobody loses sight of it. The search and the lists of files still have the old path and say where the file is now, and who wants to restore it is sent there. If a tape has an earlier version of the file under the old path, that comes back too. A restore as of a snapshot brings the paths that the snapshot had, and so its tape lists them.
- Two files with the same content that were never moved are two files, and both come back, also if only one of them was written.
- The names that are always left out do not matter here: a file that a pattern matches now comes back like any other that a tape has.
- A file can be restored if a tape that counts has the version, with every part of it. One on no tape yet, or only on tapes that are lost, destroyed, replaced or retired, cannot be selected, and the page says why. One that only a damaged tape has can be selected, and the plan asks first; see "A damaged tape" below.
- Of several copies, the one in the drive is read, then one at home, and then the one with the lowest number. A suspect tape is read only if no other tape has the file. A copy that was never read back is the last resort: the job takes it if no other tape has the file, because its checksum says whether it is right. The page does not offer such a file, and the API does.
- **Where it goes:** into a folder of its own, `/storage/restore/<date>`, with the paths below the storage folder; to the places where the files were; or into another folder. It never overwrites: a file that comes to a place where one is already gets another name, such as `x.restored`, also if both are the same. The API can also leave such files out or replace what is there.
- **Who may open what comes back** into a folder other than the places where the files were. The person who may use that folder must be able to open and delete what is restored into it, and nobody else gets in through it:
  - A new folder follows the folder above it. It gets the owner and the group of that one, and its group can write if that of the folder above can. Others can at most read, and only if they can do so above. It has setgid, so what is made in it later gets the same group: 2775 below 775, and 2770 below 770. A folder that exists stays as it is, also in the second restore of a day.
  - A file that gets its owner back has the permissions that it had, also if they close it to the person who restores it: it is private to somebody else.
  - A file that cannot get its owner, or whose owner is not known, belongs to the user of tapeshelf. This is so in a container whose root has no power on the computer, and on many shares. Permissions such as 0600 would then close it to everybody but tapeshelf. So its group is that of its folder, and the group may do what the owner of the file could, as far as the folder lets the group do it. Others keep what they had, as far as the folder lets them, but can never write. This wins over the old permissions, because a file that nobody can open has not come back, and whoever can open it now was let into the folder by its owner.
  - Nothing is ever made writable for everybody, also if that were the only way to let the person in.
  - If the system refuses the owner, the group or the permissions, the restore succeeds all the same, and the log of the job says for how many files and new folders. A number that only stands for "a user whom this container does not know" is never set, because it could belong to a stranger on the computer.
  - Where the files were, a missing folder is made with the usual permissions and gets the owner and the group of the folder above it, and a file has its old permissions also if it cannot get its owner. The places in a collection are the owner's own order, which a restore does not change.
- **Folders have the time of the restore.** Neither the catalog nor a tape has the time of a folder, so there is none to give back.
- **Where nothing is restored to:** into or around a folder of a collection, because the next scan would take the files for new ones; only the places where the files were are possible there. Nor outside the storage folder, through a link, into the folder of the backups, or onto a share that is mounted read-only or not at all. In the container, the folder has to come from the NAS.
- **A file has its name only when it is complete.** Until then it is `.tapeshelf-restore-…` in the same folder, which no scan sees. After an interruption the job goes on, and a job that is cancelled deletes what is not complete.
- **What cannot be read** from one tape is read from another one that has it. If there is none, the log names the file, the first 100 of them, and the others come back. The name of a finished job on the page Jobs leads to its log. The job has failed only if nothing came back.
- **A damaged tape** can still have files that nothing else has. A restore reads them after a confirmation (the decision of the owner of 2026-12-23):
  - The page says which files are only on tapes that are marked as damaged, and on which. The button for these asks: some of the files may not be readable, each one is compared with its checksum, and nothing counts as safe again until it is archived anew. If other tapes have a part of the selection, that part can come back without it. In the API, `allow_damaged_tapes` is the confirmation. Without it, a restore of which only damaged tapes have something is refused, and the answer names them.
  - A file that a tape has that counts is read from that one, also from a suspect one or a copy that was never read back. Only if all of these fail, a restore with the confirmation tries the damaged one. A restore without it does not, and its log says that the damaged tape may still have the file.
  - The job goes on over what cannot be read, and the log lists it. If the newest version of a file is only on the damaged tape and cannot be read there, the last older one that a tape has that counts comes back, and the log says so. That does not happen to a version that somebody has chosen, and not in a restore as of a date.
  - A damaged tape that cannot be opened at all is given up: the job says so, goes on with the other tapes, and has failed if nothing came back. If the tape only needs a repair, the job asks once for it with its write-protect tab closed, as for every other tape.
  - **A tape without an end of data** is read without LTFS, and its write-protect tab can stay open. It gives what it had at its last proper unmount, and each file is compared with its checksum. A file that is not in the index from then cannot be read from this tape, and the job goes on.
  - The tape stays damaged, whatever the job finds, and nothing is written to it. What comes back counts as archived only when it is on a tape that counts. The lists, the numbers of what is safe, the warnings and the moves count a damaged tape nowhere.
  - A lost, destroyed, replaced or retired tape is not read, with or without the confirmation. The page Photos does not offer what only a damaged tape has; its folders on "Find and restore" do.
- **Tapes are only read**, also one that was in the drive when the power failed. There are two cases:
  - It still has its end of data, but needs a repair, which would write to it. A restore does not do that: it ejects the tape and asks for it with its write-protect tab closed, and then reads what was there at the last sync.
  - It has no end of data. Then nothing could write to it, so nobody has to close the tab. It is read as "A damaged tape" above says. Only if neither the drive nor the catalog knows that, it is the first case; see "A tape without an end of data".
- **Room:** a restore that certainly does not fit is refused. If the disk fills up meanwhile, the job stops, keeps what has come back, and goes on after "Resume".
- Several versions of one file come back beside each other: the second one is `x.version-2`.
- The catalog keeps only totals for folders. So the size of a folder with deleted files or old versions is an estimate, and the page says "about".
- A name can have anything in it. A byte that is not valid UTF-8 and a mark that turns the direction of the text are shown as `�`, and a line break as `␊`. The file is found by its number and is restored with the right name.

### Looking at the past

Somebody has deleted something in spring and does not know its name. "Find and restore" shows the folders of a collection of the kind Snapshot as they were, so that nobody has to know it. There is no other page for that: the search, the folders, the selection and the restore are the same.

- **Two fields say what the list has.** "As of" is now or one of the snapshots. "Show" is everything that this snapshot had, or a part of it, each with its number of files: what was new or had changed since the snapshot before, what the next one does not have any more or has with another content, and what was left out. The numbers on the page Snapshots lead here, and the page "By collection" leads to that one.
- **What was deleted is shown as of the snapshot before**, because that one still has it. "88 deleted" of Sep 30 is the list "Deleted by Sep 30" of Jun 30.
- **The same number everywhere:** the table, the field "Show", the list and the restore of everything in it. A file that was moved is deleted at its old path and new at the other one, and the list says where it is now. A file that was left out is not deleted and not changed, but left out. If a folder leaves the collection, its files are deleted in the next snapshot, and the older lists stay as they are.
- **Up to 200 files of a part are in one list**, with a line for each folder. Of more, the list has the folders with their numbers, and the user opens them. "Select all" and the checkbox of a folder select only the part that is shown: with "Deleted", a folder brings back what was deleted there and nothing else. What lies in a folder that is selected is ticked and cannot be taken out.
- **The past is marked** wherever somebody can select or restore: above the list, in the field "As of", above the selection and on the button, which says "Restore as of Jun 30, 2026".
- **A selection belongs to one time.** If somebody changes to another snapshot, to now or to another collection, nothing is selected any more, and the page says so. So nothing comes back in another state than the one in which it was ticked.
- A line says what is different now: the file was moved, has changed since, is on the NAS again, or was deleted. Nothing is said about a file that is as the list makes one expect.
- A snapshot that a job is still writing is not there, as on the page Snapshots.
- The search looks only for files that the snapshot had, or that belong to the part that is shown.

### Restoring a snapshot

A collection of the kind Snapshot comes back as it was at a time. The form "Restore as of" on the page Snapshots and `as_of` in the API do that; without it, a restore brings the last versions, as for every other collection. Everything in "Finding and restoring files" holds here too.

**Which snapshot**

- It is the last one that was taken at that time or before. So a time between two snapshots means the earlier one, and a time to come means the newest. The plan and the log say when it was taken. Only a snapshot that is whole counts, and never one that a job is still writing.
- A time before the first snapshot is refused, and so is a collection that has none or is of another kind. One restore is for one collection.
- If a clock was wrong, a later snapshot can have an earlier time. Whoever gives the exact time of a snapshot gets that one.
- The job decides when it begins. A snapshot that is taken later does not change it.

**On the page Snapshots**

- Somebody chooses one of the snapshots, and everything or one folder of the collection. There is no field for a time, so nobody has to know the time zone, and nobody gets another snapshot than the one he sees. Two snapshots of one day have their times, and two of the hour that comes twice in autumn also have their time zones.
- **What comes back stands there before anything begins:** the snapshot, the files and their size, what was left out, what no tape has any more, each tape with its place, how long it takes, and the folder. Only then there is a button, and it says which tape to insert. It restores what is written above it, also if somebody has changed the form since or if there is a newer snapshot.
- The page always restores into a folder of its own, and says so. For another place, for a smaller folder or for single files it leads to "Find and restore" with the same snapshot.
- **A single file that was deleted long ago** is easier to find there: the search knows every file that was ever on a tape, with its versions, and needs no date. Whoever does not know the name either begins with the number of deleted files in the table; see "Looking at the past".

**What comes back**

- The whole collection, a folder, an item or a single file, as it was then. What had been deleted is not there, what was moved later is at its old path, and a content that was in two places comes twice. A folder that has left the collection since then is there too. The storage folder as `path` means everything that the collection had.
- Of a folder, only a part if somebody wants that: what was new, changed, deleted by the next snapshot or replaced by it. If two parts of the same folder are selected, the same file can be in both. It comes back once, and the plan says "about".
- **What the snapshot had to leave out,** because it could not be read or was changed at that moment, does not come back, and no other version takes its place. The plan has the number and up to 100 names, and so has the log of the job.
- **What does not come back:** empty folders and links, which no collection has. A file that only got another time has the time at which a snapshot first had this content. Owner, permissions and extended attributes are not part of a snapshot: a file gets those that it last had with this content.

**From which tape**

- A snapshot can need several tapes of its chain, and many of its files are often in the next chain or in the other copy too. The tape that has most of what is selected is read, then the one that has most of the rest, and so on. So one tape is enough if one has everything, and no tape is asked for whose files are all on others that are read anyway. Between two that have the same, the usual order decides: in the drive, at home, the lowest number. A suspect tape comes last.
- **The plan names every tape with its place before anything begins.** The numbers that each snapshot has of the tapes that it needs, `needs` in the API, are from the day when it was taken. The plan counts again, so it can name fewer tapes, and never one that does not count any more.
- If a tape is lost while the job waits for it, its files come from tapes that the job needs anyway, and then from as few others as possible.
- If the tape of a chain is lost or damaged, what other tapes have of it still comes back. The plan has the number of files that no tape has any more. The log of the job names up to 100 of them, each with the tapes that had it and what has become of these, such as "because T010 is lost". What only a damaged tape has comes back after the confirmation of "A damaged tape" above.

**Where it goes**

- Without another choice, into a folder for this snapshot, `/storage/restore/<collection>-<date>-<time>`, so two snapshots never get mixed. `/staging` is not used, because a restore can be larger than it.
- The folders of the collection stay as they are. Back where the files were, a file that is there is kept and the other one is called `x.restored`. Only the API can replace files, and even then what is newer than the snapshot is not deleted.

### Backups of the catalog

- **When:** every day at 04:00, in the time zone of the variable `TZ`, after every tape that was finished, and with "Back up now". The time is not a setting. If tapeshelf was off at 04:00, it makes one backup five minutes after it starts. After a failure it tries again every hour.
- Every night has its backup, also if nothing has changed: the scan of the NAS changes the catalog anyway, and a new date shows that the backups work.
- **What:** the whole catalog at one moment, with the collections, the settings, the drives and the history of the jobs, in one file such as `tapeshelf-catalog-3f9a1c02-20261219T030000Z.db.zst`. The time in the name is in UTC. `zstd -d` unpacks it to an SQLite database. The API tokens are not in it, because a recovery would bring revoked ones back; create new ones afterwards. The answers kept for `Idempotency-Key` are not in it either.
- **Who can read it:** only the owner of the file, which is root in the container, if the share knows permissions. A backup has the names of all your files, the addresses for notifications that were typed into the UI, the positions of your photos if they are kept, the extended attributes of files if they are kept, and the commands before a snapshot. A password in such a command is in the backup too. Secrets from a file (`*_FILE`) and the API tokens are never in it.
- **Deleting old ones:** a new backup is written, read back and only then counted; after that, the oldest are deleted until `TAPESHELF_BACKUP_KEEP` are left. A failed backup deletes nothing. tapeshelf deletes only files with its own names and the number of this instance, which is in the name, so several instances can share the folder. Rename a backup to keep it for ever.
- **Downloading:** Settings lists the backups in the folder, each with the link "Download". Only somebody with the scope `admin` sees it. An interrupted download can go on, and a backup that is deleted meanwhile still arrives completely. If the folder fails in the middle, the browser reports that the download has failed. tapeshelf keeps no record of downloads.
- **The folder** must exist and be writable, and be apart from `/data` and `/staging`; see "Storage check". tapeshelf does not create it, and does not use a folder that has suddenly lost all its backups, because the share is then probably not mounted. "Back up now" uses it anyway, for somebody who has deleted them.
- Settings shows when the last backup was, why the last try failed, and whether the folder is on the disk with the catalog, where it would be lost together with it. It can be on the same disk without tapeshelf noticing, for example in another subvolume.
- **Room:** a backup of 300,000 files takes 43 MB. From that, we estimate about 720 MB for five million files; nobody has measured it yet. While it is made, `/data` needs as much free room as the catalog takes, and 200 MB more.

### Recovering the catalog

Without a backup, the catalog comes back from the tapes. Each has a list of its own files, and a copy of the whole catalog from when it was written.

- **When it begins:** tapeshelf has started with an empty `/data`, nobody has begun with the setup, and a tape that looks like one of tapeshelf is in the drive. The name of the volume or the barcode says so. Every other page then leads to the page Recovery. Only the steps of the setup stay as they are, because somebody may be typing there: a step that is open says at once that the catalog can come back, with a link. Whoever does not want that writes FRESH on the page Recovery, or ejects the tape, and the normal setup is back.
- **Tapes are only read**, always. A tape that needs a repair, because the power failed while it was in the drive, is ejected and asked for with its write-protect tab closed.
- **A tape without an end of data** can be read as it is, without LTFS and without closing the tab. Only if the drive cannot say that the end is missing, and no catalog knows it yet, the tape can be asked for with its tab closed first. Its copy of the catalog and its list are those of its last proper unmount, and the page says from when they are. The tape comes into the catalog as damaged and without an end of data. Nothing on it counts, and a restore can bring its files back after a confirmation.
- **Any order.** The user can begin with any tape. The newest copy of the catalog counts, whenever its tape is read. The times that the tapes say about themselves decide, not the order of inserting.
- **What the tapes are afterwards** depends only on which ones were read. That matters for a collection that has moved to new tapes, and for copies that were made again:
  - An old tape is replaced only if a tape that counts has everything that the catalog knows on it. So every file on a tape that was read counts, and no replaced tape has the only copy of one.
  - A tape can have files that the catalog does not know: its list is damaged, or it is asked for and nobody has read it. Then nobody can say that another tape has all of them, so the recovery never replaces it. It goes on counting beside the new tape, as an older copy. One that is lost or damaged stays that.
  - If the new tape lacks something, also something that the catalog says is missing there, the old first copy goes on counting beside it, as an older copy. The next move brings what only the old one has. That happens if the list of files on the new tape is damaged, or if somebody has moved the volume without a file that nobody could read. The details of the old tape on the page Tapes say why it still counts, and so does the answer to a request to copy or rebuild it.
  - The note on a replaced tape names the first tape that has taken its place, as the sticker does. If that one was not read, it names the next one that was.
  - A copy 2 or 3 counts as a copy of the new tape only if it has everything that is on it. Otherwise it is an older copy, and a new one is made.
  - If there is only the copy of a new tape, it counts for all of its volumes, and the old tapes are replaced by it.
- **Which tapes are asked for:** those to which something can have been written after that copy. That is every tape of an open volume that was not read. Nobody can know of tapes that were begun after the newest copy, so the page says: if you have a tape that is not in the list, read it too.
  - If a tape was full in the middle of a snapshot, the job says that the next tape of the chain has the rest, and asks to read that one too.
- **Without a tape:** "Skip" goes on without one that is asked for. The catalog then says that it may lack files on this tape, and nothing more is written to the tape. A tape that cannot be read counts the same. A check of the tape brings these files; see "Checking a tape".
- **A tape whose copy cannot be used**, because it is damaged or missing, adds its files from its own list. If the list is damaged too, what can be read of it counts, and the job ends with a warning. The same goes for a list that contradicts the catalog somewhere. If a newer version of tapeshelf has written the tape, the page asks to update tapeshelf.
- **A tape whose list is older than its last files.** A tape can end earlier than it says, and then have no room for a new list. It keeps the one from before that job. The same happens if tapeshelf was stopped before it could write the list. Nothing in the old list says that files are missing, so the recovery compares the list with the names of the files on the tape.
  - If a copy of the catalog from a tape that was written later has these files, nothing is missing.
  - Otherwise, the job ends with a warning and says how many files are not in the list. The page has a sentence about the tape, the catalog says that it may lack files on it, and nothing more is written to it.
  - The next tape of a chain has these files in its copy of the catalog. So reading that tape too brings them back, in whatever order. If there is none, a check of the tape brings them.
- **A chain on several tapes** comes back as one chain, in whatever order its tapes are read. The next snapshot goes on on its last tape. The tapes before that one are closed, whatever they say about themselves.
- **Older versions of a file** keep the numbers that they had, also if only the lists say them and in whatever order the tapes are read. So a number can be missing: the catalog has version 3 of a file and no other one if no tape with the first two was read.
  - Two tapes can give different contents the same number, if one was written after a recovery that did not have the other. Then the time at which each was changed decides which is newer. The versions on one tape always keep the order that this tape says.
- **One bad tape never stops the recovery.** It ends with a catalog that says which tapes can have files that it does not know, whatever has become of them: also one that is lost, damaged, destroyed or retired, or that waits to take the place of others. The list of tapes on the page names them, and nothing more is written to them.
- **A tape that does not count**, for example because it is lost in the catalog, gets no files from its list. The job says so, and what to do: mark it as found, and then read it again. A damaged one gets them from a check; see "Checking a tape".
- **Other tapes** change nothing: one of another program, of another library or a blank one. The page says which it is. A tape that has no usable copy does not say to which library it belongs. Before the end of the setup it is taken as one of the same, unless something speaks against that; see the next point.
- **Which tapes belong together:** a copy of the catalog has the name of its library, which is random, and the id of every tape that the library had then. So two tapes are of the same library if their copies have a name in common, or if the copy on one of them knows the other tape.
  - They are not if the copies have different names and neither knows the other tape. A tape that has only its own list is not either, if a copy that was made later does not know it, or knows another tape with its number.
  - A library that came back from the lists of files alone has a new name. When one of its tapes proves that the old name is of the same library, tapeshelf remembers both. So a tape whose copy can be read only later is accepted, and so are all others with that name.
  - After the setup, a tape is only accepted with such evidence. If nothing speaks for it or against it, the job says so: read a tape of the library first that was written later, because its copy knows both.
  - The reasons for which a tape is not added, and what the job and the page say:
    - Its copy of the catalog has another name, and nothing connects it with the catalog here: it belongs to another tapeshelf, or to a catalog that was lost.
    - Another tape has its number here. That happens if the catalog came back from an old tape or an old backup, and a new tape got the number then. The job names the tape that has it, and says whether this one is of this library or whether nobody knows. tapeshelf does not take a tape under another number.
    - It has only its own list, and the catalog does not know it: nothing says where it belongs. Before the end of the setup, a tape that was written later can speak for it, and the job says that. After it, no other tape can.
    - Its files can be read without tapeshelf in all these cases, and the text says so where nothing else helps. Nothing is written to the tape.
  - Before the end of the setup, an older copy and a newer tape without a copy are taken together, because nothing can say more about them. If one of them is from another tapeshelf, FRESH begins again.
  - This recognises tapes that were mixed up. It is no protection against somebody who has read one of your tapes and forges another one.
- **When no tape is asked for any more**, tapeshelf stops everything for a moment, puts the recovered catalog in place in one step, and starts again by itself. After a power cut at any moment, either the recovery goes on or the recovered catalog is there. A tape that is even newer can still be read; then that happens once more.
- **Jobs** that were not done when the copy was made are cancelled. What they were about waits for a tape again.
  - The job that made the copy is an exception, if nothing was left to write. A tape gets the copy after everything on it was read back, and before the job ends, so the job is still at work in the copy, although its files are on the tape. It counts as done, at the time of the copy, and as "verified".
  - Its log says what the copy cannot know: whether the job read the description of the tape back too, or did anything after that. It tells you to add a check of the tape to be certain. The tape itself does not count as checked as a whole.
  - That holds for a write job, a snapshot, a copy and a rebuild. The job is cancelled like the others if another tape or a part of a file was still to come, if the tape had ended too early or was suspect, if somebody had cancelled it, or if the catalog has something on the tape that nobody has read back.
  - A move to new tapes is always cancelled then, because the old tapes may be replaced only after a move that is done. If the new tape has everything, the recovery replaces them by itself.
- **The NAS is compared with the catalog** by a scan that then begins by itself. A file with the known size and time is not opened. What is on a tape is never queued again, whatever the NAS looks like at this moment, because the contents on the tapes decide.
- **The NAS may not be there yet**, or may be lost too. So after a recovery each folder of a collection counts as not seen, until a scan has found at least half of its files there with the same names and sizes. Files in a part that could not be read are not found:
  - Nothing in it counts as deleted without a question, also if tapes have all of it. The scan says what is missing, and the page Problems has "I deleted them".
  - Nothing of its collection goes on tape by itself. The page Jobs says "waits for the NAS". By hand, it goes.
  - Another share or disk at the same place is accepted, because it is probably another NAS. Each folder is judged on its own then. A restore goes there too. If only a share is missing on the same NAS, a restore to it is refused as always.
  - A folder that is at another path now: add that path to the collection, and its files are recognised as moved. They are read once for that.
- **What somebody still has to set** is a list on the page, with links: which drive writes, the addresses for notifications, the command before a snapshot, the sign-in if there is none, and the API tokens. It appears when the catalog is in place. What is set earlier in the collections is gone if another tape brings a newer catalog; the addresses, the sign-in, the tokens and the role of the drives stay. That includes the token of a computer that somebody has accepted.
- **If the recovered catalog cannot be put in place**, tapeshelf goes on with the one from before, and the page says so. If the data folder has no room, it says to make room and to restart. For any other reason, it says to read any of the tapes again: that prepares the catalog once more, and no restart is needed. FRESH works then too.
- **"Finish"** ends the setup. It works as soon as the catalog is in place, also while the comparison runs. Nothing is written, copied, checked or taken as a snapshot by itself before that. After a restart at any moment, the page is at the same step again, and a comparison that was interrupted begins again.
- **What does not come back:** API tokens, so create new ones, or accept the computer with the drive; the sign-in, if it was set in the settings and not with variables; the addresses for notifications and the command before a snapshot, because other people keep tapes; the previews, which are made again from the photos on the NAS, or loaded from a tape for photos that are only there; and what happened after the newest tape, such as a new place or a changed setting. The times of the newest tape itself can be some seconds earlier than before. The role of the drives is the one in the new installation.
- **From a list of files alone**, the files, their tapes and the collection with its kind come back, and nothing else: not its folders, its settings, its snapshots and the days on which they were taken, nor the summaries. That concerns only tapes that are newer than the newest copy that can be read. The page says which collections have no folder. Such a tape of a chain joins the chain if an earlier tape of it is known. The lines about files on earlier tapes are not taken for files of this tape.
- **After the setup**, the catalog belongs to the user, and there is no FRESH any more. A tape that was left out, or one of the same library that the catalog does not know, can still be read. It only adds its own files. That also helps after a backup was restored that is older than the newest tape.
  - The page `/recovery` has the button "Read this tape" for that (the decision of the owner of 2026-12-23), and the question of a job that asks for ERASE leads to the page if tapeshelf has written the tape. It is the same job as `POST /recovery/read-tape`, with the same evidence, and nobody can vouch for a tape instead. The page then says how many files are new in the catalog and leads to the tape, or says why it was not added.
  - A tape that the catalog knows can be read too, because it can have got files after the backup.
  - A job that waits for a tape keeps its drive, so the page names it. If it waits for a blank tape, it has also chosen the number of the new one, and after an older backup that can be the number of the tape that is to be read. Then the tape is not added, and the reason names the job: cancel it, read the tape, and start the job again.
- **FRESH** gives an empty catalog, also after tapes were read. The tapes stay as they are. The numbers of new tapes begin again, so a new tape can get the number of an old one.
- **Room:** `/data` needs about three times the size of the catalog, and 200 MB more. Measured with a million files on a busy computer: the catalog has 360 MB, and during the recovery there were 830 MB at most in `/data`. To read the copy, put it in place and compare it with 79,000 files on the NAS took half a minute, without the time of a real drive.

## Photos and previews

- Preview size is chosen per collection: 96, 160, 256 or 400 px (about 2, 5, 12 or 30 KB each).
- How long previews stay in tapeshelf is set per collection: all, last 10/5/1 years, or none. Older previews can be loaded back from their tape. See "Which previews stay here".
- Previews are stored in a separate `/data/previews.db` and on each tape; they can be deleted from tapeshelf without touching tapes.
- RAW files (e.g. NEF): use the embedded JPEG. Videos: one frame.
- Saving GPS location is off by default. When it is switched off later, the positions that are stored are deleted at once.

**When previews are made.** After each scan, in the background, for the photos and videos of Photos collections whose checksum is known. Nothing is made for other kinds. A collection that becomes another kind loses its previews and details.

- A job that uses files of the NAS, the scanner and the measurement of a folder come first. The previews stop within about two seconds, also in the middle of a file, and go on when the disk is free. After a restart they go on where they were.
- `TAPESHELF_PREVIEW_WORKERS` says how many are made at the same time, together with the pictures of summaries. Without it, there are two, and the pictures of summaries can take the other processors; see "Summaries". The programs run with the lowest priority.
- The type of a file comes from its name. Photos: JPEG, PNG, GIF, WebP, TIFF, HEIC and AVIF. RAW: the formats of the usual cameras, such as NEF, CR2, CR3, ARW, DNG, RAF and ORF. Videos: MP4, MOV, M4V, 3GP, AVI, MKV, WebM, MTS, MPEG and WMV. Files that begin with `._` are none, because a Mac leaves them next to the real ones.
- **The newest photos come first** in each collection, by the date that gives a photo its month on the page Photos. Those of one day come folder by folder. Before its preview is made, that is the modification time of the file, because nobody has read the real date yet. Both come from the same reading, so a photo that turns out to be older or newer only moves on the page, and is not read again. While a job waits for the previews, those of its volume come before all of these; see "Previews on tape".
- Files on a cloud mount get no previews, because reading them takes long and can cost money.
- **The catalog needs its disk more.** As much as the catalog takes and 2 GB more always stay free there, as for the pictures of summaries. With less, no previews are made. The page Photos says how much is free and how much is needed, and tapeshelf looks again every hour. A job that writes does not wait for them.
- A file that cannot be read costs only its own preview. The reason is noted, and the file is not tried again until it changes, the size of the previews changes, or a new version of tapeshelf makes previews in another way. If a program has crashed, was killed or did not finish in time, the computer can be to blame, for example without free memory. So such a file is tried again after the next two scans before that is noted. After a restart, the tries begin again. A share that does not answer is not the fault of the file: the next scan tries again.
- The same photo twice in a collection is read once. If another Photos collection has it with the same size of previews, its preview is copied.
- **Another size** makes the previews again that are in tapeshelf and that the collection keeps. The old one of each photo stays until the new one is there. Photos that are gone from the NAS keep the old size, and so do previews that only a tape has.
- `previews.db` can be deleted while tapeshelf is stopped. Everything is made again from the files on the NAS. For photos that are gone from there, load the previews from their tapes. Nobody knows then which tape has which preview, so the page Photos offers it for each volume with such photos, and says that the tape may have them. The pictures of summaries come with the next answer of the exporter, except those of entries that only a tape still has. A damaged database is replaced by itself. It is in no backup of the catalog.

**Previews on tape.** A tape with photos gets the previews of all photos and videos on it, in `previews.zip` under the hash of each photo, and the page `index.html`. The page shows them by month, also in many years: it needs a browser, and neither tapeshelf nor internet. Somebody who selects a photo there sees where its original is on the tape.

- Before a job writes a volume, it waits for the previews that can still be made. It says how many are missing, and they are made before those of other collections. The first ones are those of the volume: of the photos that the job is going to write, and of those that the tape has already, the newest first. Then comes the rest of the collection. So a tape for the oldest photos gets as many of its previews as there is time for, too. The job waits for an hour at most, and not at all if nothing can be made, because a program is missing or the files are on a cloud mount, for example. Then it writes without them. While the drive writes, none are made.
- A missing preview never stops a job. The log says how many photos have none, the page says why and lists them, and the next job that adds something to the tape adds what is there by then.
- The photos, the manifest and the catalog copy matter more. On a tape that is fuller than planned, the newest photos get their previews first, and the page names the others.
- A preview stays on the tape as it is. If the size of the previews changes, only later ones have the new size. Nothing that a later job writes needs it from tapeshelf again, so tapeshelf can delete its own. After writing, the job notes which previews it has read back.
- No position of a photo is in these files, also if the collection keeps positions. The copy of the catalog on the tape has those that the collection keeps.

**Which previews stay here.** The setting "Kept here" of a collection is about the date of the photo, not about when its preview was made. The years are whole ones: in 2026, the last 10 years begin with January 2016, and the last year with January 2025. A photo that nobody has read a date from keeps its preview, unless the setting is "none".

- **A preview goes only if it is safe on a tape.** Safe means that tapeshelf has read the file with the preview back from the tape after writing it, and that the tape is neither lost, damaged, destroyed or replaced, nor under suspicion. All other previews stay, whatever the setting is. Previews on a tape that was written before `previews.db` was lost count as soon as a job has loaded previews from that tape, or a check has read it.
- **A check of a tape reads its previews too.** Those in a file that is damaged are not safe any more: they stay here, or are made again after the next scan if the photo is still on the NAS.
- **When.** After each scan, and soon after the setting was changed. It stops while a job or a scan needs the disk, and goes on afterwards. The file `previews.db` becomes smaller in small steps.
- **A preview that only a tape has is not made again**, although the photo may still be on the NAS: the setting says that nobody wants it here, and loading it from the tape is faster than reading every photo. No job waits for it.
- **To keep more again**, change the setting. That alone brings nothing back, because it would need a tape. The page Photos shows the names of such photos and "Load from T003". Of several copies that have the previews, it names the one that a restore would take.
- **"Load from T003"** adds a job that reads what is missing here, and only that, in the order of the tape. The pictures appear in the page while it runs. It never writes to the tape. After an interruption, it goes on with what is still missing. A damaged file costs only the previews in it that cannot be read. It leaves 1 GB free in the data folder, and stops with a message if that is not enough.
- **What was loaded stays for 30 days at least**, also if the setting would not keep it. Otherwise the next scan would delete what somebody has just fetched a tape for.
- **"Delete these previews from tapeshelf"** deletes all that are safe on a tape, also those that were just loaded and those that the setting keeps. The catalog and the tapes stay as they are. While a job loads previews of the collection, it is refused. "Delete…" next to each collection in Settings › Catalog & previews opens the same dialog. It says how many previews would go and how many stay because no tape that counts has them, before anything is deleted. If nothing can go, it says why and has no button for it.
- **If the tape is lost later**, is destroyed or replaced, and no other tape has the preview, it is made again after the next scan if the photo is still on the NAS. If not, the preview is gone with the last copy of its photo; it is there again if the tape is found. A tape under suspicion still counts as having its previews, but none is deleted here because of it.

**The date of a photo** decides its month. tapeshelf takes the first of these that can be true:

| Photo | Video |
| --- | --- |
| when it was taken (`DateTimeOriginal`) | the date with a time zone that phones write (`CreationDate`) |
| when it was digitised (`CreateDate`) | when it was taken (`DateTimeOriginal`) |
| the date in IPTC or XMP (`DateCreated`) | when it was recorded (`CreateDate`), which videos have in UTC |
| the modification time of the file | the modification time of the file |

- The date is what a clock on the wall showed where the photo was taken. So a photo from New Year's Eve in New York is in December, wherever the NAS is. The time zone is kept beside it if the file has one, and nothing is converted.
- Only times in UTC, and modification times, are converted to the time zone of the container. Set it with `TZ`. Some cameras write the local time into a video and call it UTC; nobody can tell, so such a video can be some hours off.
- These dates cannot be true: zeros and other days that do not exist, a date more than a day in the future, one before 1826, and the first second of 1904, 1970, 1980 or 2000, where a clock begins that was never set.
- A date from the modification time is marked as such, because copying a file can change it.

Photos collections also keep the camera and the length of videos. Positions are not even read unless saving them is allowed.

**The page Photos** shows the photos and videos of a collection by month, and the API has the same list.

- Each photo or video on the NAS is there once, in its current version and with the tape of its first copy that counts. If that tape is lost, it is the tape of the next copy.
- The same photo at two paths is there twice, because both are files that somebody can look for.
- A photo that is gone from the NAS, or whose folder was taken out of the collection, stays there as long as a tape has it. It goes when a file on the NAS has the same content. Of several such files with the same content, only the newest one is there.
- If a photo is gone and the tape has only an earlier version, that version is there.
- A photo that nobody has read yet is in the month of its modification time, without a preview. It moves to its real month as soon as the date is known.
- Other files, such as the `.xmp` next to a photo, are neither there nor counted. The page Files has them.
- The numbers above the grid and in the box "Previews" follow by themselves. The grid waits until nobody has scrolled or typed for a second, and what somebody looks at or has selected stays in its place.
- While previews are missing, the page says how many are made, or what they wait for. These numbers are for all Photos collections together. The newest photos of a collection get their previews first, so the page fills from the top; see "When previews are made". A month says "previews still to come" if it has none yet, or if they are missing for photos of it that are shown. When the work is over, a month without any says "no previews yet".

**Selecting photos.** A click, or Space on the keyboard, selects one photo. "Select all" next to a month selects the whole month, and "Select whole" above the grid a year or everything that is shown, such as everything on one tape. A photo can be taken out again.

- A whole month is the month itself and not a list of its photos. So it costs nothing to select 50,000 photos, and the page Find and restore shows years that follow each other as one line. Only photos on a tape are in it.
- With a text in the filter, "Select all" selects the photos that it has found.
- The selection stays in this tab of the browser: while somebody looks at other months and tapes, after the way to Find and restore and back, and after a reload. The page says how many files it has, how large they are and on which tapes they are.
- If a tape is lost meanwhile, its months go over to the copy.

## Summaries

tapeshelf knows the names of files, but not what they are. A collection of the kind Archive or Photos can have one **exporter**: a small program of somebody, beside tapeshelf, that says it. `docs/exporters.md` is the contract with such programs. tapeshelf itself knows nothing about films or games.

**When it is asked.** A write job begins with the step "Summary", before it plans what goes on the tape, and only once, however many tapes it writes. It also happens with "Update now" on the page Summary and in the settings of the collection. Nothing is asked at night or after a scan.

**A write never depends on an exporter.** If it does not answer in time, sends nonsense or breaks off, the step ends with a warning that says why, and the job goes on with the last good summary.

- The time limit is for everything from the question to the last byte of the answer, so an exporter that sends one byte a minute is stopped too. The drive is kept during this time, because the job has begun.
- An exporter that was changed in the settings while it was asked counts as no answer.
- If "Update now" is under way when a job begins, the job waits for that answer and does not ask again. While a job asks, "Update now" is refused.
- When the job is cancelled or paused, or the server stops, the question ends at once. A job that goes on after a restart asks again if it had no answer yet.
- The last good summary stays until the next one is complete, whatever happens in between, also a power cut. Nobody ever sees half of a new one.

**What is kept.** The entries go into the catalog, and the pictures and the page of the exporter into the data directory.

- An entry belongs to a file or a folder of the collection, compared byte by byte. Only if there is none, the same name in another Unicode form counts, because a Mac writes "é" in another way; and only if exactly one has it.
- An entry for a path that the collection does not have is counted and not kept. So is the number of items without any entry, which no exporter has to avoid.
- **An entry stays when its files are only on a tape.** If a path is gone from the NAS and the exporter does not name it any more, its last entry stays as long as a tape has something of it. If files are still on the NAS, the exporter decides, and an entry that it leaves out is gone.
- A file that was moved is a new path. The entry of the old one stays with what the tape has. If nothing was ever written under the old path, its entry does not stay.
- Another exporter takes the place of the first one at its first good answer, by the same rules. "Remove" deletes the entries at once, except those whose files a tape has.

**Pictures.** tapeshelf makes a JPEG with at most 400 pixels on the longer side of each picture, and shows only those. What was transparent becomes white, and nothing else that was in the file, such as a position or a comment, stays.

- They are made in the background after an answer, with the lowest priority. Neither a job nor another answer waits for them. What the page shows first is made first: the entries by title.
- One is made for each processor at the same time, 8 at most. If `TAPESHELF_PREVIEW_WORKERS` is set, that number counts. The previews of photos are in the same limit.
- While a job uses files of the NAS, one is made at a time, so that the job has the processor. They do not stop, because the tape that the job writes gets the pictures that are there at its end.
- A picture that did not change is not made again, and one that several entries have is made once.
- The picture of an entry stays as long as the entry, also if only a tape has its files.
- A picture that cannot be used costs only itself, and is tried again with the next two answers of the exporter.
- If the program for pictures is missing, the entries have none, and the settings say why.

**What the settings show:** when the exporter was asked last and by what, how many entries and pictures there are, how many pictures are still to be made, what was left out and why, and, if the last question failed, why. "Test" only asks who answers at an address, and stores nothing.

**The page Summary** of a collection shows what the exporter has said. Collections, Files and the settings link to it, if the collection has an exporter.

- At the top is which exporter it was and when, how many items have no entry, and "Update now". If nothing of the collection is on tape yet, the page says so, and which tape is going to be the first.
- If the last question failed, the page says why, from when the summary is that it shows, and that writing to tape goes on. "Try again" takes the place of "Update now".
- If the exporter was removed and some entries stay because a tape has their files, the page goes on showing them and says so. No link leads there any more, only the address. Without any entry, the page says what an exporter is.
- The entries are in a frame: those that the exporter names and those that stay. The page in the frame is that of tapeshelf, or the one that the exporter has brought.
- When somebody chooses an entry there, the panel of this entry opens beside the frame; see below.
- An open page gets a new summary by itself. The frame starts again then, without the search that somebody had typed. It also does so once, when all small pictures are made. Until then, the pictures in sight appear by and by, and the search stays. A page that an exporter has brought may show them only at the end.

**The summary of one tape.** A menu on the page Summary has the tapes of which the collection has an entry. With a tape chosen, the frame shows what the tape has: the same entries and pictures that the next write would put on it. The page works without a drive, asks no drive and makes no job.

- The choice is in the address, so a reload, Back and a link keep it.
- Above the frame is where the tape is, or that it is on the way, lost, damaged, destroyed, replaced or retired, and how many entries it has. A lost tape is shown like any other. A copy has what its original has.
- The frame has the newest entries, and the tape keeps those that it got. If these differ, the page says from when the summary on the tape is and how many entries that has, and whether the tape gets another one. If the tape was written before the summary existed, it says: "This summary is only in tapeshelf. The tape was written before it existed."
- The details of a tape on the page Tapes, the files of a tape and the page behind the code on its case have a link "Summary", but only if the tape has an entry.
- A tape that does not exist or belongs to another collection is not found. A tape without an entry is not in the menu; its address says that nothing describes what it has.
- When something about the tape changes, what is above the frame changes. The frame starts again only when its data is another one: after a new summary, and when the tape gets more entries.

**The entries in the frame of tapeshelf** are sorted by title, without "The" at the beginning. They are a grid of pictures, or a list if fewer than half of them have one, and two buttons change that.

- The search looks for every word in the title, the subtitle, the year, the description, the tags, the fields and the edition. Capital letters, accents and letters such as "ł" make no difference, as everywhere in tapeshelf.
- **Versions are stacked.** An exporter can say which entries are versions of one thing, such as the files of one game for several regions. Then there is one tile for all of them, which looks like a stack of cards and says how many there are, and one row in the list. The line above says "1,594 games, 1,790 versions". An exporter that says nothing about versions gets a page without any of this.
  - A stack has the title and the picture of its first version: one with a picture, and of those the first by title and path. So it is the same each time, and the same on a tape with the same files.
  - The tile says on which tapes its versions are. If some are on none, it says how many: "2 not on tape yet".
  - An opened stack has the list of its versions, with the edition or the name of the file, the title if it is another one, the year, the tapes, and whether it is not on tape yet or was deleted from the NAS. On a tape, the list is in the frame; in tapeshelf, it is in the panel beside it.
  - The search and the menus for fields show a stack if one of its versions fits. Those that fit come first, also on the tile, and the others stay in the list, below "Other versions". The menu for the tapes shows only the versions on the chosen tape. The line above counts both: "312 of 1,594 games, 340 of 1,790 versions".
  - "Stack versions" can be switched off. Then each version is a tile of its own and says which edition it is. It is on again the next time.
- There is a menu for each field that the exporter has marked as a filter, and one for the tapes if there is more than one.
- The list has a column for each field that is not marked as a detail, and the year.
- An entry shows everything that the exporter has said, its path, and the tapes that have any version of the file or something from the folder. Tapes that are lost, replaced, retired or destroyed are not named.
- "Not on tape yet" and "deleted from NAS" are as they were when the page was opened.
- Everything works with the keyboard: the arrows, Home and End go through the entries, Enter opens one, and Escape closes it and goes back to where it was. In the list of versions, the arrows, Home and End go through them, and Enter chooses one.

**The panel of an entry** stands beside the frame when somebody has chosen an entry there. tapeshelf makes it from the catalog, so it is the same for every view. The view only says which path was chosen, and a path without an entry changes nothing.

- **Nothing is there twice.** The frame keeps the search, the filters and the entries, and marks the chosen one. The panel has everything else: the picture, the title, the versions, the tapes, the path with a link to Files, the description, the tags, the fields and the links. Without a chosen entry, the frame has the whole width. A page on a tape shows the entry itself, because there is nobody else who could. So does a page of an exporter that does not look whether there is a panel.
- **The tapes stand above the description**, each with its volume, its copy and its place. If there are several, the panel says which one a restore asks for. It asks the code that plans the restore, so both always say the same; see "Finding and restoring files".
- **"Restore"** leads to Find and restore with this entry selected, and nothing else. There the plan and the last button are. It stands out only if the files are gone from the NAS.
- **Versions** are a list with the edition, the name of the file, the tape and the year. The chosen one is marked. A click on another one shows it, and the button says "Restore this version". The order is that of the editions, because tapeshelf does not know what somebody has typed in the frame; the one that the search found is the one that is shown. If one tape is chosen above the frame, the versions that it does not have come last, below "Not on T007". Of more than 200 versions, the first 200 are in the list.
- The address has the open entry, so a reload and a link keep it. Closing the panel, or Back, does not load the frame again, and its search and its place stay. Choosing one entry after another is one step for the button Back, which closes the panel.
- The panel follows what happens: a tape that is lost, moved or put into the drive, and a new summary. If that does not have the entry any more, the panel closes.

| The entry is | The panel says | Restore |
| --- | --- | --- |
| on one tape | the tape and its place, or "in the drive" | yes |
| on several copies | all of them, and "A restore asks for T001." | yes |
| on a lost tape and on a copy that is fine | the copy first, then "lost, last seen at Home", and which one a restore asks for | yes |
| only on tapes that are lost or cannot be used | the tapes and what is wrong with them, and that a lost one can be marked as found | no |
| on no tape yet | that it is only on the NAS, and for which tape it is queued | no |
| a folder that was moved and has only empty files | that its files are on tape, but were written under another path | no |
| deleted from the NAS | "deleted from NAS", and that the entry stays because a tape has the files | yes, and it stands out |
| a folder that was moved or renamed | "moved on the NAS" | if a tape has something of it |
| a folder with parts on several tapes | each tape with the size of its part, and the order in which a restore asks for them | yes |

- Of a folder, the sizes are an estimate, as on Find and restore. If the NAS has files in it that no tape has yet, the panel says how many.
- In a window narrower than 1,100 px, the panel covers the page. "← Retro Games", Back and Escape close it, and the frame is as it was. A view can open it there only right after a click or a key of the user.
- With the keyboard, Enter chooses an entry in the frame. The focus stays in the frame, so that the arrows go on, and a screen reader says the title and the tape. The panel is next after the frame. Escape in the panel closes it and goes back to the frame. Where the panel covers the page, it gets the focus.

**Several entries at once.** Each version in the panel has a tick, and an entry without versions has "Select" beside "Restore". "Select all" takes all versions in the list that can be restored. What is on no tape that can be read has no tick.

- What is selected is in a box above the panel, the one of the page Photos: "3 selected", the size, the tapes in the order in which a restore asks for them, "Select nothing", and "Restore", which leads to Find and restore with all of it. In a narrow window the box is at the lower edge, also while the panel covers the page.
- It stays while somebody opens other entries, searches or scrolls in the frame, closes the panel or chooses another tape above the frame. It is in the address, so a reload, the way to Find and restore and back, and a link keep it too. The button Back closes the panel, and never takes a tick away.
- An entry is selected as its file or its folder, as Find and restore does it. So it stays selected if a new summary does not have the entry any more. A file that the catalog does not have any more is dropped. If the last tape of one is lost, it stays, and the box says that it cannot be restored now.
- The limits are those of Find and restore, because a proxy refuses an address that is too long: 100 folders and older versions of files, fewer if their paths are long, and 5,000 files in their current version. If a tick or "Select all" would be too much, nothing is added and the box says so.
- If the server cannot take a tick, it goes back, and the page says why.

**The frame can do nothing but show itself**, because the page in it can be a program of somebody else. It has no access to tapeshelf, to its sign-in or to the page around it, and cannot load anything from another server. Only a click of a person opens a link, in a new tab. What the browser does not prevent is in `docs/exporters.md`, "Running an exporter".

- The address of the files in the frame has a secret key instead of the sign-in, because a browser sends no cookie from such a frame. Only somebody who may see the page of the collection gets the key. It ends with the next summary and with a restart of tapeshelf.
- The address shows nothing by itself: a browser that opens it as a page comes to the page Summary.

**The address** is `http://` or `https://`. An exporter normally runs beside tapeshelf, so addresses of the own network are allowed on purpose, also that of the NAS itself. tapeshelf therefore tells nobody more than it has to about what answers there: it follows no redirect, and shows of a foreign answer only what `docs/exporters.md`, "Errors", says. Only the scope `manage` can set or test an address. There is no field for a password, because each tape has a copy of the catalog. The settings say next to the address that only an exporter that you trust belongs there, because a browser cannot keep its page from sending titles and paths to another server.

**Room on the disk.** On the disk with the catalog, as much as the catalog takes and 2 GB more always stay free. An answer that would need that room is refused. While a new answer arrives, the old one is still there, so for a moment an exporter needs twice the room of its pictures. When the small ones are made, what the exporter sent is deleted. Then about 30 KB for each picture stay in `previews.db`, which is 1.5 GB for 50,000 entries, and the page of the exporter. Settings › Catalog says how much it is for each collection.

**On the tapes.** Each tape gets the summary of what is on it, with the rest of its description: the entries as a list for programs, and the page with the pictures, which opens from the tape or from a copy of one folder, without tapeshelf.

- A tape has the entries of which it has content, and no others: each volume its own, and an open volume more of them when it gets more. A folder that is on two tapes is on both pages. An empty file alone does not count for its folder, because all empty files have the same content. The copy of the catalog on each tape has the entries of all tapes, and the README shows how to search both.
- The page is that of the exporter if it has brought one, otherwise that of tapeshelf. The README says whose it is. A page of the exporter is on the tape exactly as it came, and nobody has checked it.
- A tape keeps the page and the entries that it got until another job writes to it. A job of any kind does that, also one that writes a copy, and it uses the last good answer: a copy can have newer entries than the first tape.
- No job waits for a picture. An entry whose picture is not made yet goes on the tape without one, and gets it with the next job that writes to this tape. If that never comes, the tape stays without it.
- A picture that is on the tape is never written again, because a tape does not give its space back.
- If the tape has no room for all pictures, the last ones by title are missing. On a tape of Photos, the previews get the room that the summary leaves. Whatever goes wrong with a summary costs only the summary, and never the files, the description or the job.
- If a collection has no entries, its tapes get nothing. If its exporter was removed, the tapes keep what they have. A new tape or a copy gets the entries that stayed, with the page of tapeshelf.
- On a tape of Photos, the page with the photos has a link to the summary.
- The planning leaves room for the entries and the pictures of the whole collection on each tape. A page of an exporter that is larger than 100 kB has its room in the reserve at the end of the tape.
- tapeshelf knows which tapes have a summary. A tape that was full before its collection got an exporter has none, and gets none.

### From a summary to a restore

The panel of an entry, the selection of several and the hits in Find and restore exist. The mockups with all their states are `SummaryPanelStates.html` and `SummaryPhone.html` in `design/screens/`. The case that decides is: "I want to play this game again, and it is only on tape."

**The shortest way is Find and restore:** type a part of the title, tick the game, press "Restore · add to queue". The tape and its place stand there before the last step.

**"In summaries"** is a strip above the files that a search has found. It has up to six entries of all summaries, each with its picture, title, subtitle, year, the tape and its place.

- The words are looked for as in the frame: in the title, the subtitle, the year, the description, the tags, the fields and the edition. So a game is found by its title also if its file has another name. The menus for the collection and for files that are gone from the NAS count here too, and so does the tape if another page has led here with one.
- Entries with every word in the title come first, then the others, both by title. Entries of several collections are mixed, and then each also has the name of its collection.
- Versions of one thing are one of the six. "3 versions" opens the list of them below the cards, where each has a tick, and "Select all" ticks those that can be restored. Only one list is open at a time.
- **A tick is the same as one in the list of files**, and selects the file or folder of the entry. A row of the list whose tick is in the strip has none and says "selected above, in summaries", or "above, in summaries" while it is not ticked. So nothing can be ticked twice.
- An entry that is on no tape, or only on tapes that cannot be read, has no tick and says why, in the words of the list of files.
- Below the cards is a link for each collection that has an entry: "All 14 in Retro Games · 1 in Family archive", also if none of its entries is among the six. It leads to the Summary of this collection with the same search in the frame, and what is selected stays selected. It counts as the frame does, so versions of one game are one. Over 100 it says "more than 100".
- "Details" on a card leads to the Summary with the panel of this entry open.
- An entry without a picture has the first letter of its title in its place. If none of the six has a picture, there is no place for one.
- Without an entry that fits, there is no strip. If only the strip has something, the list below still says that no file matches. The strip does not wait for the files, which can take longer. They say "Still looking" until then.
- After the update to the version with this search, tapeshelf prepares the summaries that it has for a minute or two. No exporter is asked for that. Until it is done, the strip says that something can be missing, and the links below it have no numbers.
- The API has the same search: `GET /summaries`. It answers with entries, so each version of a thing is one of them.

**On a phone** and in other narrow windows

- On Find and restore, what is selected is in a box at the lower edge of the window, as on the pages Photos and Summary, with the tape, its place and "Restore". This button leads down to the plan. Nobody has to scroll past the files.
- Find and restore leaves out its introduction and puts its two menus side by side, so that the first hit is in sight. Results come while somebody types, so the button "Search" is there only without scripts.

**With the keyboard**

- In Find and restore, Tab goes from the search to the cards, and Space ticks. After the strip comes the link "Go to the restore", which is in sight only while it has the focus and jumps over the files.

## Labels

- What matters is that the human-readable number on the cartridge label matches the one on the case label, so tapes don't end up in the wrong case. Barcodes are optional (only for autoloaders).
- Labels are printed as an exact-scale PDF on A4 label sheets people can buy. Sizes, margins, gaps, columns/rows and a printer offset are adjustable; "start at label N" uses partly used sheets.
- Cartridge label ideal size is 79 × 17 mm (same for every LTO generation); 70–79 × 15.9–17 mm is fine; never larger than 79 × 17 mm. A common stock is 70 × 16.9 mm, 51 per A4 sheet (3 × 17).
- With a barcode: Code 39, 600 dpi, narrow bar 9 dots (0.381 mm), wide 25 dots, full code about 65.7 mm, label at least 68 mm wide and 15.9 mm high. The [specification of IBM](https://www.ibm.com/support/pages/ibm-lto-ultrium-cartridge-label-specification) asks for bars of at least 11.1 mm, on the side of the hub, so the number stands above them, together with the text of the barcode. There is no check character.
- Case labels: no standard. Default stock 99.1 × 67.7 mm, 8 per A4 (2 × 4). They show number, collection, volume, contents summary and a QR code; where a tape lives is not printed (it changes with every trip).
- Both labels show the colour of the collection, so that its tapes can be found on the shelf: a strip of 4 mm on the left edge of the cartridge label, and a band on top of the case label with the name of the collection in white. A blank tape has no colour. The numbers, the barcode and the QR code are always black on white, and the name of the collection is on every label, so a label from a black and white printer says the same. White text has a contrast of at least 4.5 to 1 on every colour.
- On a cartridge label with a barcode, the strip is only as high as the row of text (about 4 mm), because there is no room beside the bars. It stays 1 mm away from them.
- Copies say so on both labels: "T101 · copy 2 of T001". This line and the number are never cut, only printed smaller.
- A collection name that is too long becomes smaller, down to 75 %, and is then cut with "…". The fonts have Latin, Greek and Cyrillic letters. Any other character, such as a Chinese one or most emoji, is printed as "□"; the preview shows the same.
- Nothing is printed within 4.3 mm of the edge of the paper, because most printers cannot. On labels that touch the edge, the content moves inward.
- **Which tapes:** "Not printed yet" and "All" are tapes that count. A tape that is lost, damaged, destroyed, replaced or retired needs no label any more; a label for one can be printed by choosing the tape, except for a destroyed one, because its number must not get onto another cartridge. One print has labels for at most 200 tapes.
- **What counts as printed:** a label counts as soon as its PDF was made, because tapeshelf does not see the printer. Labels for cartridges and for cases count by themselves, so "Not printed yet" offers the case label of a tape whose cartridge label was printed alone. "Label printed" of a tape is the label on the cartridge.
- **Labels in advance** ("Next blank numbers") have only the number, and on the case also the QR code. They count as the labels of the tapes that get these numbers later, because they are on the cartridge and the case by then. To get labels with the collection, choose the tape. Asking again prints the same numbers again, until tapes have got them. They cannot have a barcode, because it contains the generation of the tape, which is not known before the tape is formatted; printing is refused then.
- **The next free label** of a sheet is remembered for each kind, and every print moves it. It can be set by hand, for a new sheet or one that was used elsewhere. Two prints never get the same label of a sheet. If a PDF was lost, the same tapes can be printed again from the same label.
- **What is on the tape** ("168 items · 1.45 TB · 2025–2026") is on the case label only when the tape is full. On any other tape, it would soon be wrong. It is the line of the insert: the items and their size, for Photos the photos and videos, for snapshots their number.
- **The QR code** has the address of the tape in tapeshelf, such as `https://tapes.example.org/tapes/T007`. It begins with `TAPESHELF_BASE_URL`. Without this setting, it is the address under which tapeshelf is open when the labels are printed, but only if nobody can forge it and a phone can use it: a private IP address, a name without a dot, one with a private ending or from `TAPESHELF_HOSTS`, not `localhost`, and not through a reverse proxy. Otherwise the labels have no QR code, because a wrong one would stay on the case for years. A change of the address makes the codes on old labels useless, so choose one that stays.
- The test print has the outline of every label, marks with millimetres and a line of 100 mm to check the scale. It has a page for each sheet that has a form on the page: the cartridges, the cases, and the stickers for old tapes.

**Stickers for old tapes**

- A tape in whose place there is another one gets a sticker over its old label, so that nobody mistakes it: "T003 · COPY 2", "T001 · REPLACED" or "T002 · RETIRED". Below are the number and the volumes of the main tape.
- It is a kind of label of its own, with its own sheet. The default is the sheet of the cartridge labels. It never has a barcode, and it counts by itself as printed. When the tape becomes something else, it is offered again.
- "Not printed yet" and "All" mean the old tapes here: those that have or need a note, see "Old tapes after the replacement". It cannot be printed for any other tape, and not in advance.
- The page Print labels offers it for the old tapes that are chosen, as the link "Print stickers" on the page of a moved collection does, and with "Not printed yet" and "All" next to the labels of the other tapes, with a button of its own. A chosen old tape gets only the sticker and keeps its labels, and the other chosen tapes get their labels, also when both are chosen together.
- Its sheet has a form of its own on the page, below those of the cartridges and the cases, while the library has an old tape. The test print has a page for it then.
- The stickers have no QR code, so they never bring the warning that the labels get none.

**Paper inserts for the cases**

An insert is one sheet of paper that goes around the case, with a front, a spine and a back.

- **Sticker or insert:** a case gets one of the two. The page Print labels has the choice, and the instance remembers it. Each form has its own sizes, and changing the form keeps those of the other one. Stickers are the default, so nothing changes for somebody who already has a sheet of them.
- **Sizes:** the default is 225 × 108 mm with a spine of 22 mm, so the front and the back have 101.5 mm each. This is the case of an LTO-5 cartridge from HPE, measured by hand, because we found no size that a maker publishes. Every case is a little different, so the width, the height and the spine can be set to a tenth of a millimetre. The front and the back are always equally wide, at least 70 mm. The spine has 18 to 60 mm, and the height is at least 80 mm. At most 278.4 × 191.4 mm fit on the paper with the marks, and less if the print is shifted. Any other size is refused with the reason.
- **The sheet:** plain A4 on its side, with one insert in the middle, printed at 100 %. Marks at the corners, 1 mm outside the insert, say where to cut. Dashed marks above and below say where to fold. There are no lines on the insert itself. A line below it has the number and the sizes, and is cut off.
- **The test print** of an insert has scales with millimetres along the edges and across the folds. Put it around the case, read off where the folds and the edges belong, and type that in.
- **Nothing crosses a fold.** Text stays at least 3.5 mm away from each fold and each cut, and the bands of colour 2 mm. So 2 mm of error in the measures do no harm.
- **The front** is a larger sticker: the collection on its colour, the number, the volume and the generation, the contents, and the QR code.
- **The spine** has the number as large as possible, up to 15 mm high on the default insert, then the collection on its colour, the volume and the years. It is read from the top to the bottom; "Spine reads upwards" turns it. The front is always on the right of the spine.
- **The back** lists what is on the tape, with sizes, in one, two or three columns:
  - **Archive:** the items in the order of an index, with the title from the summary of the collection if it has one, and otherwise the name of the file or folder. Of an item on several tapes, the size is the part on this tape. If there are too many, the last line is "and 1,791 more".
  - **Photos:** the months with the number of photos and videos, or the years if the months do not fit. A second copy has the numbers of its original.
  - **Snapshots:** the date and the size of each one, and which one is a full copy. If they need files on earlier tapes of the chain, the line above the list says "Belongs with Vol. 1".
- **Reading the tape without tapeshelf:** the back ends with two lines that name the drives that can read the tape, the free program LTFS and `_tapeshelf/README.txt`.
- **The smallest text** has a size of 2.75 mm, so its capital letters are 2 mm high. It is for long lists, the two lines at the end and narrow spines. A short list has 3.4 mm. A longer list never makes the text smaller; it says how many entries are missing. A name that does not fit is cut with "…".
- **A copy** says "copy 2 of T001" on all three sides.
- **A tape that is not full** gets an insert too. Its front and its spine have no sums and no years, which would soon be wrong. The back says of which day the list is: "On 18 Dec 2026: 34 items · 1.15 TB. More can follow."
- **"Not printed yet" offers an insert again** when the tape has become full since its insert was printed. This happens once. A sticker is not offered again, because it lists nothing.
- **An insert in advance** has only the number and the QR code. The tape counts as having its insert until it is full; then the one with the list is offered.
- **Each form counts by itself.** After a change from stickers to inserts, every tape is offered once more. Going back offers no sticker that was printed before.

## Notifications

- Channels: ntfy, email (SMTP), and any service via shoutrrr-style URLs.
- Configured by docker-compose environment variables; a value set by env wins and shows locked in the UI. Secrets only via `*_FILE`.
- Events: tape needs changing, a problem (repeated every morning while open), job finished (only if it ran longer than N min), check or copy due, an exporter has failed, a tape came out by itself (only if that is switched on), a folder makes the tape stop too often, weekly summary. Quiet hours: problems are sent anyway, and everything else waits for the morning.
- **Quiet hours** may go over midnight. The same time twice means no quiet hours, and that is how they are switched off. They go by the clock on the wall, also in the nights when it changes. Only problems are sent in them, and a reminder, because the user has chosen its time ("Remind me in 1 h").
- **The morning** is the end of the quiet hours, whatever time that is, and 07:00 without quiet hours. What has waited is sent then, if it is still so: nobody hears of a tape that was changed during the night.
- **A tape needs changing:** one message for every tape that a job asks for, and another one when somebody has inserted a wrong tape. The tape of the job before is no wrong one; see "Which tape a job takes". A blank tape of another generation is another tape, so a job that asks for LTO-8 in place of LTO-5 after a change of drives or roles says so. The same tape in another drive is no new message. A job that was skipped asks for nothing. The text names the tape, or the generation of the blank one, with the number that it gets and the job. If the tape is at another place or on the way to one, the text says where. A snapshot begins at night because of its schedule, so its message waits for the next morning even without quiet hours. The same goes for the second copy of that snapshot. Jobs that wait for a drive in another computer that is off get one message too, after ten minutes, as nobody can insert a tape there before: "Switch on workshop", with how many jobs wait and about how long they take. It is not repeated for one more job, and comes again only after the computer was back. If it goes out together with messages about tapes, the title counts only the tapes: "2 tapes to insert, and switch on workshop".
- **A problem** is everything on the page Problems. A job that waits for its drive or for a cleaning cartridge counts after five minutes. Two more are only in the messages: a job that has failed, which is told once and not repeated, because nothing about it can be decided, and a catalog without a new backup for two days while the tries fail. A tape without an end of data is told once too, as soon as tapeshelf knows what is only on it, and not at all if that is nothing. In the morning, all other open problems are in one message. One that was told less than an hour before waits for the next morning.
- **A job finished** is told when it ran longer than the limit of the rule, from its start to its end, with the time that it waited for tapes. It says what the job has done with each tape, as the history does, so also how many files were left out. Only about a job that has read back everything that it wrote does it say so. About a restore it says that each file was compared with its checksum while it was read from the tape. Nothing is said about a cancelled job, as somebody was there, or about one that ended more than a day ago.
- **A check is due:** at most one message a day, with all tapes that have become due since the last one. Each tape is told once; the weekly summary names it until it is checked. A tape whose check has just failed is a problem, and not due for another check. **A missing copy** is told once for each reason that only you can change: no blank tape, no drive for it, no room in `/staging`, or a tape that is too large.
- **An exporter has failed** is told once for each collection when it did not answer a write, with the reason. The tape is written without its new answer, so this is no problem and waits for the morning. The next failures say nothing until it has given a good answer. "Update now" and "Test" show their result on the page and send nothing.
- **The weekly summary** comes on Monday morning: what was written and on which tapes, what waits, the collections whose new items wait for a choice, the blank tapes and how many to buy, the tapes that are due for a check, and how many problems are open. An instance that was off on Monday sends it as soon as it runs, and only the last one. Two settings belong to it: `notify.weekly_summary` switches it on or off, and the ticks of its rule say where it goes. It needs both.
- **The extra services** in `TAPESHELF_NOTIFY_URLS` have no column of their own. They get every event that has at least one tick.
- **Nothing is told twice.** What was sent is in the catalog, so a restart changes nothing. Several messages of one kind at the same moment are one message, so an instance that was off for a week sends a few and not a hundred. Nothing is said about the time before the end of the setup.
- **A channel that fails** is tried again by itself after 1 minute, 5 minutes, 30 minutes, 2 hours and 6 hours, and then not any more for this message. The others do not get it again. If some of the extra services have a message and others do not, it is not tried again, because those that have it would get it twice. A service that accepts a message and does not say so within 15 seconds can get it twice.
- **If the process dies while a message is on its way**, nobody knows whether it arrived. It counts as sent. So a crash can cost a message, and never sends one twice: an open problem is told again in the morning, and everything is on the pages.
- A change of the rules or of the quiet hours has an effect within ten minutes. A tick that is added later does not bring old messages.
- **The link** in a message leads to the page about it. It begins with `TAPESHELF_BASE_URL`, and without this setting there is no link, because tapeshelf does not know under which address the phone finds it.
- **A tape came out by itself** is told once for each tape: which one it is, the case that it goes into, and the place where it belongs if that is another one than where it is. A tape that is not in the catalog is named as well as the drive can say. It waits for the end of the quiet hours, and is not sent any more if another tape is in the drive by then. A drive that does not give the tape out is told once, too. Nothing is said about a tape that a person or a job has ejected. As long as tapeshelf ejects no tapes by itself, the page Notifications does not have this event.
- **A folder makes the tape stop** is told once for each folder, and once more when the 30 days of "Not now" are over. When a buffer has helped, that is told once, too. See "A buffer for slow sources".
- Settings › Notifications stores only what was changed there, so other defaults can still change with a new version. A test goes to the saved addresses. The setup has "Send a test" too, for the phone, on the page Plan.
- **Below each channel** is what became of its last message, also after a reload: when, its title, and whether the service accepted it or why not, and that it is tried again. A test counts as a message.
- Ticking the weekly summary switches it on again if it was switched off through the API. If `TAPESHELF_WEEKLY_SUMMARY` switched it off, its boxes are locked.

`docs/install.md`, "All variables", lists every environment variable with its default.

- An empty variable counts as unset.
- An unknown `TAPESHELF_*` variable or a malformed value stops start-up. The message lists every problem and never shows a value.
- The folders, `TAPESHELF_LISTEN`, `TAPESHELF_HOSTS`, `TAPESHELF_DRIVE_DEVICE`, `TAPESHELF_DEV…` and `TAPESHELF_DEMO` belong to the process and are not in Settings. The rest can also be changed in the UI, except for the files and the extra URLs. A value changed in the UI is kept while a variable overrides it.
- shoutrrr URLs usually contain a token, so all of them are treated as secrets: they are never stored in the catalog, and the UI and the API show only the service, such as `gotify://…`.
- The addresses for messages are whole only for whoever may change the settings, with the scope `admin`. Everybody else, such as a dashboard with a token that may only read, sees where messages go and not more: `https://ntfy.sh/…`, `smtps://…@smtp.example.org:465` and `…@example.org`, on the pages as in the API. On ntfy.sh the topic works as a password: whoever knows it reads every message and can send some.

**How messages are sent**

- Every channel and every extra service gets its message by itself, within 15 seconds. One that does not answer does not hold up the others.
- `smtps://` encrypts from the start, on port 465 if the address has none. `smtp://` uses port 587, and encrypts with STARTTLS if the server offers it. The password is never sent without encryption. A server without encryption works only without a user.
- Mail comes from the user in `TAPESHELF_SMTP_URL` if that is an email address, and otherwise from the address in `TAPESHELF_MAIL_TO`.
- An ntfy token goes unencrypted over the network if the address begins with `http://`.
- Redirects are not followed, so that a token does not get to another server. Set the final address.
- For a server with a certificate of your own authority, put the certificate of the authority into a directory as a PEM file, mount the directory into the container, and name it in the variable `SSL_CERT_DIR`. The public authorities still work. Parameters of shoutrrr URLs that turn off the check of certificates have no effect for services that use HTTP.

The address in `TAPESHELF_TRUSTED_PROXY` must be that of the proxy alone. In Docker, name the address of its container and never the whole network: Docker passes on some connections to a published port from its own gateway address, such as `172.20.0.1`, which is in the same network as the proxy. Everybody who reaches the port that way could then name any user. A network is accepted all the same, so that a setup from an earlier version still starts, but the server log warns about it at every start, and Settings › Access & API says so below the field.

**Reverse proxy.** `docs/install.md`, "Sign-in through a reverse proxy", has the examples for nginx, Traefik and Caddy, which were tried with the real programs. Open pages get their updates through one long response, `/events`, and scripts through `/api/v1/events`. The proxy must pass them on at once:

- It must not collect the response (buffering). tapeshelf asks for that with the header `X-Accel-Buffering: no`, which nginx follows unless `proxy_ignore_headers` names it. Without it, nginx holds back even the first byte. So does the middleware `buffering` of Traefik.
- It must not close a connection that has been quiet for less than 60 seconds. tapeshelf sends something every 25 seconds. In nginx that is `proxy_read_timeout`; the default is enough.
- It may compress the response. nginx and Traefik pass on each message at once also then.
- It should speak HTTP/2 with the browser. Over HTTP/1.1, a browser has six connections for one name, and every visible window keeps one of them. The next windows do not load.

If something in between holds the updates back, the page says after a minute that it may be out of date.

When the sign-in at the proxy has expired, an open stream goes on, because nginx and Traefik check the sign-in only when it begins, and tapeshelf cannot see that. As soon as the stream ends, the page says the same as above, keeps its content, and continues after the next sign-in in any tab.

### Tape drives

With `TAPESHELF_DRIVE_DEVICE=auto`, tapeshelf looks every five seconds which tape drives there are.

A drive can also be in another computer, such as one that is on only for backups, with `tapeshelf drive-agent`; `docs/drive-agent.md` has the design and `docs/install.md`, "A drive in another computer", the steps. Homes differ in the disk, the network and the generation of the tapes, so tapeshelf measures instead of assuming:

- **The page Drives** shows each such computer: its address, since when it is connected, the versions, its tapeshelf next to this one, and how much was sent to it at which speed. A computer that reaches tapeshelf through an `http://` address gets the warning that everybody in the network can read the token and the files, which is all right in a home network. Only that computer knows it, because TLS can end at a proxy. Below it is a full card for each of its drives, as for a drive of the NAS, with its state and its spool: the size, what waits there now, when the tape starts, and how fast the disk of the spool is, alone and while files arrive. No drive is on the page twice: the list of the drives has only those of the NAS (decision of the owner, 2026-12-21). A computer that is off keeps the cards of its drives, which are gone until it is back. A drive that still finishes something from before the connection ended says "Still busy", what it finishes and which job goes on afterwards, and the page changes as soon as it is done. A computer that stopped answering was switched off or has lost the network, and its card says so. The line below the title counts the drives of other computers with those of the NAS, and names the computers: "1 drive, on the computer workshop", or "2 drives, 1 on the computer workshop". A drive of a computer that is not connected still counts there, because it comes back when the computer is on, and the line says "which is not connected"; a drive of the NAS that is gone does not count.
- **The first page of the setup** says it too, in one line for each computer, next to the check of LTFS: connected and with which drive, not connected, switched off, or refused, with the reason. It changes by itself. Without a drive, the page asks where the drive is, and "in another computer" leads to the token, which can be made before the setup has ended. When a computer is connected that has no drive yet, the page says what to do there, and no longer what `compose.yml` needs.
- **The slowest part of the way** is named while a job writes there, on the page Drives and on the card of the job: the NAS, the network, the disk of the spool or the drive. Then what that means for a full tape of the generation, in hours and stops, with the calculation of the buffer for slow folders, and a larger spool if one would keep the tape from stopping more than 100 times. Only measured speeds count. What is not measured yet is left out, and so is the advice.
- **A computer that is off** is "Not connected" there, with the time and the reason of the end, and how many jobs wait for its drive. Its drives stay in the list as gone, with its name. Every page that needs no tape works. Overview and Jobs say "3 jobs wait. Switch on the computer with the drive.", with about how long they take; see "Notifications". If tapeshelf itself has switched it off, all of them say that; see "A computer that nothing needs".
- **A refusal** is shown with its reason in plain words: a token that is wrong or revoked, which side has the older version, a proxy that has dropped the upgrade, another computer with the same token, or a drive whose serial number another computer has already.
- **A computer with a token that nobody knows here** can be accepted. That is how the computer with the drive looks after the catalog was lost, because tokens are on no tape. The first page of the setup, the page Drives and the page Recovery show it, with "Accept this computer". Then the token that it has counts, only for connecting a drive, and nobody has to make a new one and store it there.
  - The page shows a code that the log of the computer has too, the address, and the first and the last try. It says that the name is only what the computer says about itself.
  - Nothing is accepted by itself, and only what the page has shown. If the computer comes from another address or with another name meanwhile, the button is refused, and the page shows what is there now.
  - The page changes by itself when a computer knocks and when it is connected. After the button, that can take a minute, and the page says so.
  - A computer whose token was revoked here says that, with the time, and cannot be accepted. The page leads to a new token.
  - Settings › Access & API lists the accepted token with the name "workshop, accepted". It is revoked there like every other.
  - At most eight computers are shown, three of them from one address, and each until five minutes after its last try. A new one never takes the place of another.
- When the tape starts in such a drive is a setting under "Writing to a tape": as soon as it can run without stopping, or when all files of the tape are there.

- The kernel says in `/sys` which device is a tape drive, of which generation and with which serial number. tapeshelf never opens another device, such as a disk or the robot of a tape library, and no drive that it cannot use; see "Generations". The first command to a drive is INQUIRY, which changes nothing.
- **A drive has one name on every page and in every notification:** the maker, the model and the generation, such as "HP Ultrium 3000 · LTO-5", with the serial number if there are two of the model, and with the computer if it is in another one. The title of a job about a drive, such as "Test of the drive HP Ultrium 3000", has the maker and the model, with the serial number in the same case. A notification always has the serial number after the name. Overview, Jobs and Drives also say the same about what it does, which tape is in it and for which job, and all three have "Eject now" and "Keep it in". Overview adds how much of the job is done, Jobs the room on the tape, and Drives the role, the history and the health.
- A drive is its serial number. It keeps its role and its history when it gets another device name, also when two drives swap their names. While a job uses a drive, it keeps the device that it began with; if the drive is gone, the job notices that itself.
- The first drive gets all jobs by itself. Another one gets jobs only after a click: in place of the first one, see "Another drive takes over", or next to it, see "Two drives at work".
- A drive without a serial number is not used. Of two with the same number, only one is: the one that is known already, or else the first.
- A drive that nobody uses is asked every 10 seconds whether a tape is in it. Every 5 minutes, and after each job, each new tape and each cleaning, tapeshelf also reads the power-on hours, the number of loads, the temperature and the TapeAlert flags. While a job uses the drive, tapeshelf sends no command to it beside those of LTFS.
- **While a tape is mounted**, tapeshelf asks LTFS once a minute for two log pages of the drive: the temperature and the TapeAlert flags. LTFS reads them between two blocks, in some milliseconds. More often would tell nobody more, because a drive gets warmer over many minutes. The cartridge memory is not read then, because that takes long enough to slow the writing. If the drive or LTFS does not answer, tapeshelf does not ask again before the next mount, and the job does not notice. This works for a drive in another computer too; with an older version there, or here, the temperature is only missing.
- **The temperature** is on the card of the drive, with the time at which it was read, and only if the drive says it. There is no warning for heat, because nobody gives a limit that is right for every drive. Only the drive itself knows one: if it names a limit, the card has it and says when the drive is above it, and if it raises the TapeAlert flag for its temperature, the card says that the drive has warned of it.
- **What the drive does not say is unknown**, on the pages and in the API, never 0 and never "healthy". Some drives have no counters, and some do not say whether they raise a TapeAlert.
- **Read errors of the last 90 days** are two numbers. "Corrected" are those that the drive put right by itself, from its log page for read errors. It counts them from the moment when a tape goes in, so tapeshelf asks after each job and before each eject. Numbers of two makers do not compare, so no number is called good or bad. "Failed" is what tapeshelf noticed: a file that could not be read, or came back wrong. The counting begins with the first job that had a tape in the drive, and the page says since when.
- "Tapes it wrote" are the tapes of the library with files that this drive wrote. Formatting a tape does not count.
- A drive that asks for cleaning is on the page "Problems" until it does not ask any more, except while it is switched off. The date of the last cleaning is the time when tapeshelf noticed that a cleaning was over and the drive had counted it. A cleaning from before tapeshelf knew the drive has no date.
- **Cleaning.** A cleaning cartridge can be inserted at any time when no job uses the drive, also while a job waits for a tape. For a drive that has a queue there is "Clean the drive first" on the page "Problems": a job that goes before all others, ejects the tape that is in the drive, and asks for the cartridge. While another job keeps the drive, because it waits for a tape or is paused, the button is refused and says so; insert the cartridge directly then. A cartridge that is used up is ejected, and the job asks for another one.
- **A drive that asks for cleaning still gets jobs.** Every file is read back before it counts, so a dirty drive cannot lose anything unnoticed: it gets slower, or the job stops. Waiting for a cleaning cartridge that somebody has to buy first would leave new files without any copy for days.
- **A drive that is gone** during a job is waited for, and the job goes on when it is back. If that happens three times at the same place, the job stops and says so. Otherwise a drive or an LTFS that fails each time would keep it busy for ever. "Continue" on the page "Problems" tries again.
- **A drive that another program uses** is not gone, and tapeshelf says so in these words. Examples are `tapeshelf lab` and a second tapeshelf with the same drive. An operation tries again for 20 seconds, because such a program often only looks at a new tape. Before each new attempt to format, erase or mount, it looks at the tape once more, because the other program can have changed it. After that, a job waits until the drive is free, however long it takes, and goes on by itself. While tapeshelf looks at a tape, no other program that uses LTFS or tapeshelf can open the drive.
- **If something else ends LTFS** while it formats, erases, mounts or repairs a tape, for example because the memory is full, the job does the same as after a drive that was gone. It looks at the tape first, and formats without a question only one that is still blank. A tape that was half formatted or half erased is not blank, so a job asks for ERASE again before it uses it, and the test of a drive leaves the tape that it was erasing as it is. After three times, the job says that LTFS ended, and not that the drive was gone.

What keeps tapeshelf from using a drive is in the log once, with what to do, and not again until it changes.

Docker gives the container access to new drives without a restart through the volume `/dev:/dev` and the rules `c 9:* rmw` and `c 21:* rmw` under `device_cgroup_rules`. `docs/install.md`, step 7, has the lines, and the page Drive of the setup and the page Drives show the same ones.

`/dev` is a volume on purpose. Under `devices:` it would give the container access to every disk of the host, and only to devices that exist when it starts.

- The second rule is for all SCSI generic devices, and disks have one, too. Docker cannot tell them apart, so it is only tapeshelf that leaves them alone.
- With one line such as `/dev/sg1:/dev/sg1` under `devices:`, the container has this one device. A drive that gets another name is lost until the container starts again, and Docker does not start it while the device is missing.
- The host needs the kernel module `sg` (`modprobe sg`) before the container starts. Docker can leave out the rule for a kind of device that the kernel does not know yet, and then the drive stays closed until the container starts again. The container sees `/sys` of the host without a setting.
- If the host itself does not notice a drive that was switched on later, let it look: `echo "- - -" > /sys/class/scsi_host/host0/scan`, with the number of the controller.

### The page Drives

- **Drives is an entry of the menu**, between Jobs and Settings, and has everything about the drives and the computers that they are in. Settings has nothing of it and begins with Notifications. The owner decided it on 2026-12-30: the page shows mostly how the hardware is doing, and nobody looks for that in the settings.
- **It has two columns** (the decision of the owner of 2026-12-31). On the left, "Drives and computers" has the computers that want to connect, the connected ones, the drives, and which tapes each drive can use. On the right, "Configuration" has when a tape comes out by itself, how files get to a tape, how to connect a computer, and what `compose.yml` needs. The configuration begins at the top however long the list on the left is; below the list, nobody would know that it is there. Where two columns do not fit, the configuration is below the list, and a link at the top of the page leads to it.
- **The number next to Drives in the menu** says how many things there need a person: each computer that can be accepted, each drive with an active TapeAlert flag, such as one that asks for cleaning, and each new drive that gets no jobs until somebody decides. A drive counts once, whatever it has. Without any, there is no number.
- What nobody can or has to do anything about does not count: a computer whose token was revoked, because it needs a new token; one that was accepted and has not connected yet; what a cleaning cartridge is just putting right; a drive for which somebody has pressed "Later"; and a drive that is gone and gets no jobs any more.
- The number is on every page, changes by itself as the one next to Jobs, and follows what the page Drives shows. A screen reader hears what it means: "2 things need you". No drive is asked for it.
- The old addresses `/settings/drives` and `/settings/buffer`, which are in messages and bookmarks, lead to `/drives` and `/drives/buffer`, with the same query.

### A tape that no job needs

A tape stays in the drive until somebody ejects it or a job wants another one. The page Drives can change that: then tapeshelf ejects a tape that no job has needed for some time, and says which one is out. It is off at first, and no other page speaks of it then.

- The time is 30 minutes when somebody switches it on, and can be from 5 minutes to a day. The variable is `TAPESHELF_EJECT_AFTER_MINUTES`, where 0 is off. Less than 5 minutes would be too short for somebody who has just inserted a tape and looks for the button, and for the jobs that tapeshelf adds by itself after another one.
- The time begins when the tape goes in, and again after each job that used the drive, after a restart of tapeshelf or of the drive, and when the setting is changed. After a restart nobody knows how long the tape was there, so it never comes out at once.
- **A job needs the tape** if it runs in this drive or keeps it, also while it is paused, has stopped with a problem or waits for an answer. A job that has not ended and names the tape needs it too, wherever it waits. So does a job in the queue that could begin in this drive, whatever tape it wants, because it changes the tape itself. A blank tape is also needed by every job that waits for one which this drive can write.
- A job with a time of its own counts if it begins within 24 hours after the moment when the tape would come out. So the tape stays in for the snapshot at 02:00 tomorrow, which is done in the morning without anybody. For the one in two weeks, the tape is better in its case, and the message about a tape that needs changing comes in time.
- The second copy of a snapshot is no reason to keep the tape of the first one in. Its job wants another tape and may wait for weeks; see "The second copy of snapshots". Each of the two tapes has its own message: which one is out, and which one to insert.
- A check or a copy that is only due does not count, because nothing has been added for it yet. If it is added later, the job asks for its tape like any other.
- Directly before it ejects the tape, tapeshelf looks at the jobs and at the setting again. A job that is added in that moment either keeps the tape in, or finds the drive empty and asks for its tape.
- The pages Overview, Jobs, "Insert a tape" and Drives say when the tape comes out, with the button "Keep it in". Then it stays in until a person or a job ejects it, also after other jobs and a restart. If the setting is switched off and on again, that is forgotten.
- If the drive does not give the tape out, one message says so, and the pages too. tapeshelf does not try it again with this tape. A drive that is switched off, or that has no role, is left alone.
- Nothing is ejected before the setup has ended, which includes the first tape, the test of the drive and the recovery of the catalog. A cleaning cartridge is none of these tapes: the drive ejects it itself.

### A computer that nothing needs

A computer with a drive agent can be on only for backups. Somebody switches it on, and tapeshelf can switch it off, if a setting of that computer allows it. That setting is a file there, so nobody who uses tapeshelf can allow it. Without it, the card of the computer on the page Drives has one line with a link to `docs/install.md`. Tapeshelf cannot switch a computer on.

- **"Switch off"** on the card asks first, says that nobody can switch it on from here, and how many jobs keep its drive and then wait. It works while they only wait, because they go on later. While a job works in a drive of that computer, the card names the job in place of the button, and the API refuses.
- **"Switch off when nothing has needed it for"** is never, 15 or 30 minutes, 1, 2 or 4 hours, and never at first. It is one setting for all computers that allow it. The variable is `TAPESHELF_POWEROFF_AFTER_MINUTES`, from 10 minutes to a day, where 0 is never. With less than 10 minutes, it could go off while somebody looks for the next tape.
- **A job needs the computer** if it keeps one of its drives or could begin in one, also while it is paused, has stopped with a problem, or waits for a tape or an answer. A job in the queue that can only go to another drive does not. A job with two drives needs the computers of both.
- **A job with a time of its own** counts from 12 hours before it begins. Who switches the computer on in the evening for the snapshot of the night does not find it off in the morning, with the snapshot not done. The snapshot in three days does not keep it on until then.
- **A scan counts** while it runs, and from one hour before the nightly one, because it can add jobs. It is only an hour because there is a scan every night and most find nothing for a tape: with 12 hours, the computer would be on every evening until the morning.
- **A person has time.** The minutes begin when the computer connects, and again when a tape goes in or out, when somebody ejects or keeps one or changes the drive, opens the page Drives, or changes the setting. They begin again after each job and after a restart of tapeshelf, too.
- **A tape in the drive** is no reason to stay on. It is not mounted, so nothing is open on it. It stays in the drive, and nobody can take it out with the button of tapeshelf until the computer is on. Who does not want that lets tapeshelf eject it first; see "A tape that no job needs". Its time has to be the shorter one.
- **The computer has the last word.** It refuses while anything uses a drive, and while its spool has files that are not on tape, such as those of a job that was cancelled; these go with the next job. The page then says why, and the minutes begin again.
- **If it is still on five minutes after it has agreed**, it works again as before, and the card says what went wrong. By itself, tapeshelf tries it again only after something has used the computer.
- **It is no fault that it is off.** Overview, Jobs, the page Drives and the messages say "switched off by tapeshelf" with the time. No message is sent only because of that. A job that comes later waits, and asks to switch the computer on, as for every computer that is off. After a restart of tapeshelf, the pages only know that it is not connected.
- Only a computer with a drive agent is ever switched off, never the one with tapeshelf. Nothing happens by itself before the setup has ended.

### Two drives at work

A second drive works next to the first one after somebody has said so ("keep both drives"). Until then it is new and gets no jobs. Any generation from LTO-5 on can be the first or the second one. Nothing here changes anything for a household with one drive.

**Roles.** They say what a drive gets. A drive that is added gets all jobs, and an older one next to it that had all jobs finishes its volumes from then on. If the added drive is the older one, it is the one that only finishes. Two drives of the same generation both get everything. A role that somebody has chosen stays, and each one can be changed.

| Role | New volumes | Open volumes | Copies and rebuilds | Reading |
| --- | --- | --- | --- | --- |
| Write everything, `all` | yes | yes | yes | yes |
| Write new volumes, `new_volumes` | yes | only on tapes that no other drive of those that add to volumes can write | yes | yes |
| Finish open volumes, `finish_volumes` | no | yes | yes, and before the others | yes |
| Read only, `read_only` | no | no | no | yes |

The second row has its exception because otherwise each job would begin a new tape: nobody could add to the one that this drive has begun. Copies of old tapes go to the drive that finishes, because a copy is always one tape, and an old volume would leave most of a newer one empty.

A new role counts for the next job. A job that has begun to write keeps its drive, also while it waits or is paused, and ends by the old role.

A job that waits for a tape and has written nothing follows the new roles at once, so that nobody inserts a tape that is no longer wanted. This goes for every change of them: a role that somebody changes, a drive that is added, and the plan for a newer generation.

- If its drive may not do it any more, the job gives the drive back and goes to its old place in the queue. It asks for its tape in the drive that gets it, with the generation of that drive. If no role allows the job, it stays in the queue.
- If its drive still may do it, it keeps the drive and what it asks for. But if an open volume can get what it wanted a blank tape for, it asks for the tape of that volume.
- The same goes for a job that was skipped or that waits without a drive, and for a copy that waits for tapes in two drives, if the two cannot do it together any more.
- A copy or a rebuild stays in a drive that makes copies, also if that begins no new volumes. So a copy that waits for a blank LTO-5 tape goes on in the old drive, and moves only if that may only read from now on.
- A copy, a rebuild and a move to a newer generation choose a drive when they are added, if only one can do them or does it better. When roles change, they choose again: another drive, or two together. Nothing is read for a new tape that no drive may write, so such a job waits in the queue until a role allows it.
- A paused job follows when somebody resumes it, and one that is at work when its step ends, if it has not begun to write by then.
- If no role allows a job, or if the only drive that it has chosen is not connected, the page Jobs says so next to the job, and what would help. A drive that is not connected changes nothing by itself, because tapeshelf cannot know whether it comes back. The role "Read only" for it, if another drive can make the copy, or "Use this drive instead" for another one is the answer.

**Where somebody chooses.** Overview has a banner for a new drive, with the way to the plan of its generation, or to the page Drives if it is of no newer generation than the tapes. It always leads to the card of the drive on the page Drives too, and "Later" hides it. That a drive replaces another one is only decided on the page Drives and in the plan, because both name the tapes that are closed for good (the decision of the owner of 2026-12-23). If no drive gets jobs yet, the banner has "Use this drive", which closes nothing. The page Drives offers both choices, and says before the click which tapes the drive can write, read or not read. The menu with the roles is there as soon as a second drive has jobs, or if the only one has another role than "Write everything". Below the drives is what each role means, and each drive says which jobs in the queue it can run. Nothing stays unwritten without a word: the page warns if no drive begins new volumes, if an open tape gets nothing more although a drive here could write it, and if no drive may run a job in the queue.

**Which job gets which drive.** There is one queue with one order, which the user sees and changes as before. Whenever a drive is free, the jobs are given out in that order:

1. A job only gets a drive that can do what the job does next: the role allows it, and the drive can write the generation of the tape, or read it if the job only reads. So a drive never gets a job whose tape it cannot use while another one could. The job waits in the queue for the other drive, also if that is switched off, and the jobs behind it go on. The API says for each job which drives can run it.
2. Of the free drives that can, it gets the one that has its tape already, or a blank one if it needs that. A blank tape in the old drive is used, as long as that drive begins new volumes. Who does not want that gives it the role "Finish open volumes".
3. Otherwise it gets an empty drive, then one whose tape no other job wants, then any.
4. If there is still a choice, a job that reads takes the drive that does not write new volumes, and then the older one, and a new volume takes the newest generation.
5. A job whose only tape another job has in its hands is passed over until that one is done. So two jobs never ask for the same tape. Two jobs that write to the same collection cannot be in the queue at the same time anyway.

If no drive with a fitting role can use the tape at all, the role alone decides, as with one drive: the job gets the drive, takes another tape if it can, or ends and says why. If no role allows the job, it stays in the queue until somebody changes one.

**While a job runs:**

- **It waits for a tape.** It keeps its drive, and the other drive goes on with the rest of the queue. If somebody puts the tape, or a blank one, into the other drive, and that one is free and can use it, the job goes on there.
- **It takes several tapes.** It keeps its drive for the next one as long as this drive can use that. The next blank tape can go into either drive.
- **It needs another drive for the next part**, such as a restore from tapes of several generations, or an old volume that is full and a new one that begins. It leaves its drive and is in the queue again at its old place, so it is the first one for the other drive. A restore reads everything that one drive can read before it goes to the other one.
- **Its drive is gone.** It waits for that drive. It goes on in the other one if somebody inserts its tape there, if somebody skips it, or if the other drive replaces the broken one. Then everything is as after a power cut: what was read back counts.

**Can it read the old tapes?** Drives differ a little, and it is better to notice that now than on the day of a restore. The check of a drive reads the index of a tape and 20 files from its beginning to its end, and compares them with the catalog. That takes some minutes for each tape.

- It is for the tapes that count, that the drive has not written, and whose generation it can read: for all of them, or for some that somebody names.
- Nobody has to fetch fifty tapes in one day. The job takes whichever of its tapes is inserted, in any order, and ejects it when it is done. Other jobs get the drive while it waits. It can be cancelled at any time, and the next check has only the tapes that are left.
- Of a file over 1 GB, only the first gigabyte is read. Then the drive says that it can read it, and nothing is compared.
- After three files that cannot be read, the answer is clear, and the next tape follows.
- A tape that this drive cannot read keeps its state, because the drive can be what is wrong. The job ends with a warning that names such tapes, and the list "Done" says "not all readable". An ordinary check says what is wrong with a tape.

### A copy with two drives

One drive reads the original while the other one writes the copy. There is no change of tapes, no room in `/staging` is needed, and it takes about half of the time. Everything in "Copying a tape" holds here too: the same files, the same check of the original, the same reading back.

**Which two drives.** The one that reads must be able to read the original; every role allows that, also `read_only`. The one that writes needs a role for copies, and must be able to write the tape of the copy: a blank one with enough room, or the one that an earlier job has begun. If there is a choice, the tapes that are inside already decide, then the drive that finishes open volumes writes, then the newest one. A copy is planned in this way whenever such a pair is there, and it is then not refused for too little room in `/staging`.

**When the copy is the next job in the queue:**

1. Both drives are free: the job takes both at once, and the copy goes straight from tape to tape.
2. One of them works for another job, or is switched off: the job does not wait for it. It goes through `/staging` with the drive that is free, if that one can do the job and there is room. It stays on this way to its end, also if the other drive is free a minute later, because a half-filled folder would be of no use otherwise.
3. One of them has no time, and there is no way through `/staging`: the job is passed over and the jobs behind it go on. It keeps its place in the queue, and starts as soon as both drives are free at the same moment. Nothing is reserved for it, so with a long queue it can be late; moving the other jobs behind it helps.

A job that was added before the second drive goes through `/staging`.

**No two jobs can wait for each other.** A job gets two drives in one step or none, and gives both back together. Nobody who has a drive ever waits for another one. The only exception is a drive that disappears while it works: the job keeps the other one for at most five minutes, in which a cable is in again or the computer has started, and then gives it back too.

**The tapes.** The job asks for both at once and says which one belongs in which drive. It keeps none of the drives meanwhile, so the rest of the queue goes on in both. It starts when both tapes are there and nobody works in the two drives; if they were inserted the other way round and that is fine too, it takes them so. A wrong tape is ejected, and only what is missing is asked for again. If the blank tape is not blank, the question whether to erase it is the usual one, and the job keeps both drives until it is answered, because the original is in the other one.

**What the user does:**

- **Pause** stops after the file that is being written. Both drives are kept, with their tapes.
- **Skip** gives both drives back. The job goes on when both are free and the tapes are there.
- **Cancel** gives both back. Nothing that is on the copy counts, and the next job for the same copy goes on with that tape.

**What counts.** Each file is compared with the catalog while it arrives, and is only complete on the copy after that comparison. The catalog has it after the next index sync, and it counts after it was read back, as always. After a power cut, the job finds out what is on the copy, and reads the original again from the first file that is missing there. Nothing is written twice. If the copy has no end of data, the job gives it up and begins another one, and reads the original from its beginning.

**A file on the original that cannot be read** ends the writing, because there is no copy without it, see "Copying a tape". The original is read to its end, so that the problem lists everything. The job fails. Here the new tape was begun already: it does not count, keeps its number, and the next job for this copy goes on with it.

**The speeds.** A drive that reads can be slower than the one that writes, and it stops where the tape has gaps. The memory for the buffer is shared by both sides, and if the drive reads too slowly for the other one, the files go through the buffer in `/staging`, as for a slow folder, if there is one. Files come in the order in which they are on the original, so it is read from its beginning to its end.

**One of the drives is gone in the middle:**

- It is back within five minutes: the job goes on by itself.
- It stays away: the job gives back the other one, and waits for both. The page names the drive that is missing. The same happens if the drive has gone while the job waited for an answer, or just before somebody has resumed it.
- Somebody inserts the original in the drive that is left, if that one can do everything: after five minutes, the job reads there what the copy does not have yet, through `/staging` if there is room, and goes on alone. What is on the copy stays there.
- Another drive can take the place of the broken one as for any job, see "Another drive takes over".

**The new tape is of no use.** The job gives it up, as with one drive. Nothing is in a folder, so everything is read from the original again, and the job needs both tapes for that.

When everything is on the copy, the drive that has read is free for other jobs, and the copy is read back in the one that has written it. The original stays in its drive until the job has ended. After that, "A tape that no job needs" decides about both tapes.

### Another drive takes over

This is about a drive that gets the jobs in place of the other one, and not next to it. The page Drives and the page Drive of the setup offer "Use this drive instead" for every other one that is connected. The banner on Overview only leads there. The page Drives says before the click which tapes the new drive can write, which it can only read, which it cannot read, and which are closed. During the setup there are no tapes yet.

- **A click is always needed.** tapeshelf cannot know whether a drive that is gone is broken, switched off or on its way to another port. A drive that somebody has borrowed or tries out must not begin to format tapes, and closing a tape cannot be undone. Nothing is lost while the jobs wait for the click. The only exception is a new instance: if the first drive that it ever sees is the only one, it gets the jobs. If there are two from the start, none gets any until somebody chooses.
- The drive that was replaced stays in the list with its history and gets no jobs, also when it comes back, until it is chosen again. That is the same click in the other direction. A drive that is not connected, or that tapeshelf cannot use, cannot be chosen.
- The serial number decides. The same drive at another port or with another device name is no other drive, and goes on by itself.
- Everything happens at once or not at all, and the same click again changes nothing.

What happens to a job, by its state at the click:

| Job | With the new drive |
| --- | --- |
| In the queue, or planned for later | Runs there when it is its turn. |
| At work on the old drive | The click is refused, and the page names the job: pause or cancel it first. If the old drive is gone, the job notices that within some minutes and waits for the drive. |
| Waits for a tape, a blank tape or the drive | Moves over and looks anew at what it needs. It can ask for another tape than before. |
| Was in the middle of writing | As after a power cut: what was read back counts. The job asks for its tape and goes on behind that, or takes another tape if the new drive cannot write this one. |
| Waits with a question about the tape in the old drive, or about cleaning | The question is withdrawn. If the same tape goes into the new drive, the job asks again. |
| Has stopped, because the old drive was gone again and again | Goes on by itself. |
| Has stopped for another reason, such as a power cut, a full tape or a failed write | The question stays. The answer is carried out with the new drive. |
| Paused | Stays paused, and goes on with the new drive. |
| Waits for files on the NAS | Goes on waiting and is tried again as before. |
| Tests or cleans the old drive, or checks tapes in it | Is cancelled. |

**A tape that does not come out of the old drive.** Mark it as damaged or lost on its page. The job that waits for it goes on with another tape by itself, and writes there what is not on any other tape that counts. A restore reads the files from another copy, or says that there is none. If the tape comes out later, "lost" can be undone, and "damaged" by a check.

**Another generation.** What a drive can do with which tape is in "Generations".

- Open tapes that the new drive can only read are closed for good, because no drive adds to them any more. Files there that were not read back never counted, so they wait and go on a new tape.
- Open tapes that it cannot even read stay as they are. The page says that only another drive can read them. If the old drive is chosen again, it adds to them as before.
- New tapes are of the generation of the new drive, and plans use its capacity. Jobs in the queue get new plans at once.
- The number of blank tapes is forgotten if the new drive cannot write the generation of the old one, because those tapes are of no use any more. Somebody counts the new ones; until then the pages say that nobody has.
- A check of a tape that only the old drive can read stays due, but cannot be added. The pages of the tape, Overview and the list "Not queued yet" say so in place of the button, and the message about the check says it too.
- A restore takes the files from a tape that the new drive can read, if there is one, also if another one is closer. If there is none, the page says before the click that no drive here can read the tape, and that what only this tape has does not come back. The rest can be restored all the same. If no drive here can read any of the tapes, the page says so in place of the button, and the restore is refused.
- A copy that nobody has finished is not closed, because it must not look like a whole one.

## Demo mode

With `TAPESHELF_DEMO=1`, tapeshelf shows every screen with sample data, for somebody who wants to look at it without a tape drive. The household is made up, and so is the time: it is always Dec 18, 2026, 21:24.

| Scenario | Address | Shows |
| --- | --- | --- |
| Everyday | `/demo/everyday/` | a library after one year; job #57 writes to T008 |
| Fresh install | `/demo/fresh-install/` | the setup is done, and job #1 writes the first tape, which stops too often, because nothing is mounted at `/staging`; the pages of the setup show the same data |
| Used tape | `/demo/used-tape/` | Fresh install a few minutes earlier, with a tape of another program in the drive: job #1 asks whether it may erase it, and has written nothing; the page First tape of the setup shows the same question; a scan runs, because a folder was added to Retro Games |
| Migration | `/demo/migration/` | Everyday with a second drive, LTO-7, and the plan to move the collections to T012 to T015. Nothing has begun; only the pages about one collection are an example from some weeks later, and say so |
| Another computer | `/demo/another-computer/` | Everyday with its drive in the computer workshop, which is connected; job #57 writes to T008 through the spool there. The computer garage has an old token and can be accepted |
| Computer off | `/demo/computer-off/` | Another computer after workshop was switched off while job #57 wrote: that job and the three after it wait for the drive |
| Chain on 3 tapes | `/demo/long-chain/` | Everyday with a snapshot of Projects & docs every month, whose chain may take 3 tapes and is on T009, T010 and T011; job #57 collects files from a slow folder in `/staging`, and the tape has not started |

Another computer and Computer off have the household of Everyday, with the same tapes, jobs and numbers; only the place of the drive and what follows from it differ. Each is a scenario of its own, because the computer is either connected or not, and the pages show that on Overview, Jobs and Drives alike.

- Every page says "Demo data" and that everything is made up, and has links to the other scenarios. Only the pictures of the product site leave this box out, because nobody has it in a library of their own; the site says in words that the data are made up. The scenario is a part of the address, so every browser tab can show another one. An address without a scenario leads to Everyday.
- Nothing real is touched. The catalog is not opened, no drive, file or share is looked at, and no notification is sent. The data directory must exist, but nothing is read from it or written to it.
- A button answers "This is demo data, so nothing happens."
- The previews of photos are real photos that their authors have given away under CC0, small, without metadata, and each in the season of its month; `internal/app/fixture/previews/CREDITS.md` names them. The covers of the summaries are drawn shapes.
- The API is off and says so. A script could otherwise take made-up tapes for real ones. `/healthz` works.
- The sign-in and the check of host names work as always, but only with the variables of the environment, because settings from the UI are in the catalog. There are no API tokens; those on the page "Access & API" are made up.
- Only the variable turns it on, and the process serves either the demo or the real data, never both.
- It can be open to the internet; [public-demo.md](public-demo.md) describes that. So it takes no form above 64 KB, waits 10 seconds for one, takes no address above 8 KB, and sends at most 500 MB at once and then 500 KB a second in all answers together. It compresses its texts, so that it counts what a visitor gets, and `/robots.txt` asks all robots to stay away. Only the public demo also has a limit for one address, with `TAPESHELF_DEMO_ADDRESS_HEADER`: 1,200 requests at once and then 600 an hour. And only it has a limit for the month, with `TAPESHELF_DEMO_TRAFFIC_DIR`: after 100 GB in a calendar month (UTC), it answers only a short page that says when it is back. It keeps the count in that folder, which is not the data directory, and if it cannot, it is closed. Nothing changes in the demo, so its pages have no event stream, except with `TAPESHELF_DEV`.

## Setup and first day

1. Drive found and tested. The test is optional: it writes 2 GB to a blank tape, reads them back, shows how fast both were, and erases the tape. See "Drive test".
2. Storage: `/storage` (NAS shares, local or network mounts) and `/data` (catalog) mounted.
3. Your data: tapeshelf scans `/storage` and suggests collections; the user adds, edits or leaves folders out.
4. Plan: the order of writing (drag or arrows; the top collection goes on tape 1), "Later" per collection, blank tapes needed, reminders. Single items are chosen after the setup; see "Choosing what goes on tape".
5. First tape: insert a blank tape → it becomes T001. "Start writing tape 1" or "Skip, I'll insert it later".

No step of the setup erases a tape. Only a job does, and only after somebody has typed ERASE:

- The page Drive shows what can be used and what not: no drive (with the lines for `compose.yml`, and a link to where a computer that has the drive is connected), one that is not connected, one that only reads, a new one that has no role yet. The test of each drive says which tape it takes, and what it would do with the one that is in the drive now. Without a drive, the user can go on.
- On the page First tape, "Start writing tape 1" can be used only while a blank tape is in the drive. For any other tape the page says what is wrong and that nothing on it is changed. With several drives it is about the one with the blank tape, or else about one with a tape that can be decided about.
- **A used tape is no dead end.** If the job for tape 1 would ask about the tape in the drive, the page has the button "Decide about this tape". It starts that job, which ends the setup, and the page stays open and shows the question of the job; see "Where the question is". The step does not ask by itself: only a job that has the drive can look at what is on the tape, and an answer counts only for the tape that was in the drive when the job asked. So there is one set of checks, and not a weaker one for the setup. A tape that the catalog counts on, a write-protected one, one of another kind and one that the drive cannot read have no such button. If there is also an empty drive, the job takes that one first, and the page says so.
- Once there is a job, the page says how far it is: that it looks at the tape, that it waits and for what, or that it writes.

Both buttons end setup and open Overview in its first-day state: a "Setup is done" card with a short checklist (notifications tested, print labels, buy tapes), the plan shown as dashed volumes, and the drive card writing T001 (or, if skipped, saying "Insert a blank tape to start").

**Until the setup has ended**

- Every other page leads to the step with which the setup goes on. That step follows from what the user has done: it is not where somebody was last. Each step can be opened at any time, and two tabs can be at different ones.
- What the steps lead to works already: the folders and their collections, the test of the drive with the page Jobs, the problems, the places, the labels, the settings and the recovery. A drive test is the only job that can write to a tape, and it asks for ERASE if there is data on it. While the catalog comes back from tapes, every other page leads to the page Recovery; see "Recovering the catalog".
- "Skip" always ends the setup: without a drive, without a blank tape, without a collection, and with everything kept for later.
- "Start writing tape 1" and "Decide about this tape" end the setup only together with the job. If no tape is there with which the job could begin or about which it would ask, or if the plan begins with another collection than the one on the page, nothing ends and no job is added, and the page says why. Pressed twice, also in two tabs, it makes one job.
- Tape 1 is for the first collection in the plan that gets a tape. If each has less than its threshold, the first one that has anything is taken all the same. If it cannot be written, because an item or a whole snapshot is too large for a tape, the page says so and leads to the plan. A collection whose folders no scan has seen yet is named there too, with "Scan now".
- The setup ends once. After that its pages can still be opened, and what is changed there counts. The page First tape offers "Start writing tape 1" until a job for it is there, and then says how it goes on.
- An installation from before this rule has its setup behind it if it has a collection or a tape.

**Your data**

- The page works while the first scan runs, which can take hours. The sizes of the collections grow meanwhile and say "so far". The folders without a collection are listed when a scan has ended. "Scan now" starts the first scan if none has run yet; see "Scans".
- Each collection shows its most important settings, and every change is saved at once. The rest, also the kind, is on its own page. If two pages change different settings, both are saved. If both change the same one, the second one is refused, shows what is stored, and says which name was typed.
- Folders go into a collection through one dialog with the tree of `/storage`, which has a box before each folder. The setup, Overview, Collections and the settings of a collection all open the same one, for a new collection and for one that exists. Any number of folders can be ticked, at any level and in different shares. The line of each folder says to whom it belongs, or that it is left out or not scanned. If the last scan could not read the folder, the line says that and when it was, because nobody has looked since then: "could not be reached at 03:13" for a share that did not answer, "could not be read at 03:13, no permission" for a missing right, and "was not mounted at 03:13". Above the tree, the dialog then has "Scan now", which leaves it open. A folder that cannot be ticked says why when somebody presses it.
- **What is ticked is always in sight.** Beside the tree is the list of the chosen folders, each with its size and a button that takes it out, and below both is the sum. The list has also what is in a closed folder, or what the filter hides. A closed folder with a ticked one in it has a line in its box.
- **A ticked folder has everything in it.** The folders inside have a tick that cannot be taken away one by one: whoever wants to leave one out unticks the folder around it and ticks the others. A folder inside that has a collection of its own stays there, and the dialog says so. It can be ticked by itself, and moves then.
- **All or nothing.** The collection gets all ticked folders in one step. If one of them is refused, for example because somebody has added it to another collection meanwhile, nothing changes, and the dialog names the folder and the reason.
- The field above the tree filters the folders that are open by their names, and "Tick all" then ticks what is left. A path that begins with "/" leads to that folder. With Shift, a click ticks all folders since the last one.
- The name of a new collection is suggested if one folder is ticked, or if all of them are in the same folder. The kind is suggested from the files. Neither changes any more when somebody has set it. A collection can also begin without a folder.
- **The likely collections come first** (the decision of the owner of 2026-12-21): the collection whose dialog it is, the one that tapeshelf guesses, and a new collection, each with its kind and size. The other collections follow as a short list of names. The order does not change with the choice. A dialog that belongs to one collection, or to a new one, does not ask.
- The folder belongs to one collection. One that is inside a folder of another collection moves from there. The folder itself has to be removed from its collection first. When somebody adds a folder around those of others, the others keep theirs, and a collection cannot have a folder twice. What is left out on purpose stays out until somebody puts it back, but a folder inside of it can be added.
- A file on a cloud mount has to be downloaded to go on tape. The dialog says so, and the scan looks into such a mount only if somebody asks for it, or a collection has a folder there.
- The number of tapes in the dialog is an estimate from the sizes. The plan and the page of the collection count the items.
- tapeshelf suggests collections from the scan; see "Suggestions". "Add" creates one as it is shown there, and "Undo" removes it again. Both need the scope `manage`, as a new collection does.
- Nobody has to decide about every folder to go on. The button "Next" says how many are left.
- The box "Always left out" has the patterns of names that no collection gets, with a field to add one, and how much they left out at the last scan; see "Names that are always left out".

**Suggestions**

- **People have sorted their files already.** Each folder directly in `/storage` is one suggestion with the name of the folder, however large it is: a collection that is larger than a tape gets volumes. (The decision of the owner of 2026-12-23.)
- If `/storage` has only one folder, and that one only holds the others, the folders in it are the suggestions. It only holds others if at least a quarter of it clearly calls for another kind, or if two folders in it have 200 GB or more. A folder of photos or of work stays one. The same goes for a share in which everything is in a single folder, if a quarter of that calls for another kind.
- The kind follows from what was measured of the whole folder. The first rule that fits decides:

  | What was measured | Then | `reason` |
  | --- | --- | --- |
  | at least 50 files; 90 % of the files and of the bytes are from the last 90 days, with at least 10 % of the files in the last 30 days and 10 % before | leave out | `short_lived` |
  | 80 % images and videos, and half of those are images; half of the images are of the types that cameras and scanners make, with 512 KB or more on average; not mostly below 64 KB, not mostly films above 1 GB, and not often changed | Photos | `pictures` |
  | 10 % is older than a year and half is from the last 90 days, or something has changed in half of the older folders; files have less than 16 MB on average, and all together at most 1 TB | Snapshot | `often_changed` |
  | everything else | Archive | see below |

- **Why it is an Archive** is said too. The numbers speak for it if at most 1 % is from the last year (`quiet`), if things were added and at least 5 old items stay as they are (`growing_items`), or if there are 10,000 files or more, 80 % of them below 1 MB, and the old ones stay (`small_files`). It is only a guess, and the page says so, if a quarter is older than a year and the rest is not (`partly_changing`), with fewer than 10 files (`few_files`), if 95 % is from the last 30 days, as after a copy that has not kept the dates (`same_date`), and if nothing of that fits (`unclear`). An item is a folder directly inside, or a file if those beside it have 16 MB or more on average.
- **Backups of other computers** have the mark "Check this first" (`replaced`): at least 50 files with 16 MB or more on average, half of them from the last 90 days, 10 % from the last 30, and at most 10 % older than a year. New ones seem to replace old ones, and an Archive keeps every one of them, so it would fill one tape after another.
- **A folder inside** that clearly calls for another kind and has 200 GB or more, such as photos in a folder of projects, is a suggestion of its own next to the folder around it. It is always the highest folder of which that is true, and never the folders in it one by one. The collection of the folder around it gets these files too, until somebody adds the other one; the page says so, and the order does not matter. If the folder inside looks as if it should be left out, the page has the button for that.
- **Small folders share one collection** if the same kind fits all of them and each has less than 200 GB, because collections never share a tape, and each of them would need one of its own. If there already is a collection of that kind with only small folders, the guess is to add them there. The name has all of theirs, or is "Small archives" if they are too long together. These are the only folders of different shares that come together. A small one that stays alone is suggested all the same, and the page says that it needs a tape of its own.
- Nothing is created, added or left out before somebody says so.
- They come from what the last complete scan has counted for the folders of the first three levels: how many files there are, how old and how large, and which extensions are frequent. Nothing is read from the NAS for them. The name of a folder decides nothing; it only becomes the name of the collection. If a collection has that name already, the suggestion gets another one, such as "Old games" or "Games 2".
- Before the first scan has ended, there is none, also if it was stopped or interrupted. The page says which. A later scan that does not end leaves those of the scan before.
- What a collection has already, and what is left out, does not count for the folder around it: its suggestion is about the rest.
- There is no limit for the number of suggestions, or for the folders in one, except that a Snapshot has at most 1 TB. The card names the 100 largest folders and says how many more there are. Every folder without a collection is in the list "Not in a collection" with the reason and the guess, also one that is not suggested: one to leave out, one that no scan has seen, or one with a cloud mount. "Add to collection…" makes a collection of it all the same.
- The settings fit to the numbers: items are one or two levels further down where they would be larger than 200 GB, packs are off where there are hardly any small files, and a volume begins at 200, 50 or 10 GB, so that the last year would have filled it about twice. Everything else has its default, with one copy.
- Nothing from a cloud mount is suggested, because all of it would have to be downloaded. A guess for such a folder is there after somebody has scanned it.
- What somebody accepts is what was shown: the same name, kind, folders and settings. If a scan, another collection or a change of the folders would make it another one, or if a folder is not there, nothing is created, and the page says so. To accept it twice, also in two tabs, makes one collection.
- Undo is there as long as the collection has no tape and no job that has not ended, and nobody has changed its settings, its folders or the choice of its items. A scan does not count. After that, only deleting the collection helps. Then, and after undo, the suggestion can come again.
- Paths have one line on the page. A long one is shortened in front of its last name, and all of it is there on hover and for screen readers. macOS and Windows cannot store some characters in a name on a share, so a Mac writes another one that no font has. The page shows the one that was typed, such as `*` or `?`; the path that is stored and sent keeps the character of the disk.

**The plan**

- The plan has the collections of which nothing is on tape yet. Those that are kept for later are in a list of their own below it, and nothing counts them: not the size, not the tapes, not the hours, not what to buy. Who takes one back gets it at the end of the order.
- **The suggested order** is a guess from the kind and the size of what waits: what cannot be got back anywhere else comes first, then the biggest that could be found again. A Snapshot is the user's own work, and photos exist once. An Archive can be anything; one of at most 1 TB goes with them, because it takes little time and nobody can tell. Among all these the smallest comes first, so that most collections are safe soon. Then come the other Archives, the biggest first, because it would be the most work to find again. What has nothing to write yet is at the end.
- The suggested order follows the sizes, for example while the first scan runs. As soon as the user moves a collection, the order is the user's: it stays as it is when sizes change, and a new collection comes after all others. Whoever only keeps something for later has not chosen an order.
- A collection that has a tape number already, because a job has begun its first tape or is going to, has a fixed place before all others. Nothing in the plan changes a number that a job was promised. The order of jobs is changed on the page Jobs. While a job of a collection has not ended, the collection cannot be kept for later in the plan.
- The plan counts its tapes from 1, and each collection begins on a new one, whatever the order. How many there are comes from what LTFS leaves of a tape, 1,425 GB on LTO-5. So there can be more than when the sizes are divided by 1.5 TB, as in the mockup: its 11 tapes are 13. If two tabs change the plan at once, the second one is refused, gets the new plan, and says so.
- The tapes and hours of a collection come from "Filling tapes". The hours are those of the drive at full speed, for writing and for reading back, and for calibrating new LTO-9 tapes. A collection that is smaller than the threshold of a new volume gets no tape yet, and its row says how much more it takes. If items are too large for every tape, the row says how many, with a link to the settings of the collection. Without a drive that writes, nobody can say, and the page shows "–".
- To buy is what is missing for the whole plan, and one tape to spare for new data. A plan that needs no tape needs no spare one.
- Every change counts at once; there is no button to save. "Reset to our order" brings back the suggested order, with nothing kept for later.

**The first day**

- It begins when the setup ends, and ends when the first tape is complete: read back, so that something counts as on tape. From then on, Overview is the everyday one, and the rest of the plan is in it as queued volumes. It does not come back, whatever becomes of that tape later: a tape that is lost was still the first one. A library that already has something on tape, for example after recovery, has no first day.
- The first day shows the plan in its order, the numbers of its tapes, the time that is left in place of the copies, and what comes next. Collections that are kept for later come last, each with a button to start it.
- A Photos collection that waits says how far its previews are, as "previews are being made now, 31%", or "the rest after job #1" while a job needs the disk; see "What Overview says".
- "Hide this" closes only the card, for good. Labels and blank tapes are still on their own pages.
- The card asks for what is missing: a collection, a drive or a blank tape. After "Skip" it leads to the page First tape, because a tape that is only inserted starts nothing. If everything is kept for later, it says so. If tape 1 has begun and nothing is being written, it leads to Jobs.
- When tape 1 is done, it stays in the drive until somebody ejects it, because the next job may go on with it. The page says so. If somebody has switched on that tapes come out by themselves, it does that as soon as no job needs it.
- Blank tapes that nobody has counted are not 0 here either: the plan shows "–", and the page asks to count them.
- Nobody can tick an item. A test message that got through, labels that were printed and the tapes that were counted do that.

### Storage check

- Everything mounted under `/storage` is listed with its kind (network, local or cloud), where it comes from, and whether it can be frozen during a job (btrfs, ZFS). `/storage` itself is listed only if files lie directly in it or in a folder that is not a mount.
- The speed is measured once when the server starts, unless a job is waiting or running, and with "Check again". The results are not kept over a restart. After the setup, the same table is on the page about the buffer, `/drives/buffer`, which the page Drives leads to.
- The test reads real files of 1 MB or more for at most 20 seconds or 4 GB per mount, one mount after the other. It never writes. On Linux it first drops its own files from the memory of the computer, so that it measures the disk or the network. A cache in the NAS on the other side, of ZFS or of rclone can still make the result too high.
- **The bar of a speed is full at the speed of the fastest drive**, and the page says so. A network of one gigabit fills most of it with LTO-5. Without a drive there is nothing to compare with, so there is only the number.
- The advice: a mount slower than the drive is fine; one that is too slow to keep the tape moving goes through `/staging`; one that cannot be frozen has its files checked before and after writing; a writable one could be read-only. The mount with the backup folder has to be writable, and so has one for restored files.
- A mount that would stop the tape too often, without a buffer that can help, is named first, with how often and a link to the steps. Nobody has to set one up before the first tape.
- **The backups of the catalog in a share.** A share can be mounted as a source, and a folder in it once more for the backups. The share then shows this folder too, and a collection of all of it would archive every backup. The page names the place and has the button "Leave out", which puts it among the folders that are left out on purpose. tapeshelf does not leave it out by itself, because then a folder would be missing on the tapes that nobody has decided about. After it is left out, nothing is said any more. Settings › Catalog, where the folder for the backups can be changed later, says the same with the same button.
  - The folder can also be in a collection by its own path, such as in a collection of `/storage/backup`. Both pages then name the folder and the collection, unless that collection is stopped. If the collection has just this folder and not one around it, there is no button, but a link to the settings of the collection, because the folder can only be removed there.
  - It is said only when it is certain: the table of the mounts of Linux shows both in the same file system, or in the same share of a server with the same name, one inside the other, and both paths open the same folder.
  - Not noticed, and so not said: a server that is mounted once by its name and once by its address, or once by NFS and once by SMB; a cloud mount; a pool such as mergerfs beside one of its disks; a folder for the backups that does not exist yet or does not answer.
- A share that does not answer is shown as unreachable and holds up nothing else. tapeshelf then looks at it again every 5 seconds, and when it answers or is no longer mounted, the page follows by itself. Nothing is sent when a share stops answering, only when it answers again, so one that comes and goes causes no loop.
- Symbolic links under `/storage` are neither listed nor followed. Mount the folder that a link points to instead.
- **`/data` and `/staging` are apart from `/storage`.** Neither is the same folder, lies inside it, or has it or a part of it inside, also not through a link, and in a container not as another path to the same folder of a disk or share. tapeshelf writes and deletes files in its own folders and changes nothing in `/storage` but what it restores, so it does not start otherwise, and says which folders overlap. Demo mode touches none of them and does not look.
- **`/data` and `/staging` are apart from each other** in the same way. `/data` has the catalog, which nothing can make again but the tapes, and `/staging` only what is on its way to a tape, which tapeshelf deletes after each job, and which its owner may empty as well. They can be on the same disk.
- **The folder for the backups of the catalog is apart from `/data` and `/staging`**, in the same way, and usually lies in `/storage`. A backup in `/data` would be lost together with the catalog it should replace, and one in `/staging` would lie among what tapeshelf deletes. tapeshelf does not start with such a folder, and Settings refuses to save it; the answer names `/data` and `/staging`, but not what was typed. A folder that was saved and then moved there by a link or a mount stops the start, and only `TAPESHELF_BACKUP_DIR` can replace it then. On the same disk as `/data`, the folder is only a warning; see "Backups of the catalog".

### Scans

A scan compares the files in `/storage` with the catalog. It runs every night at 03:00 (`TAPESHELF_SCAN_AT`), soon after the start if it was missed, and with "Scan now". One that a restart has interrupted is repeated once at the start, also if no scan runs at night. There is one at a time, and it can be cancelled.

- **A new folder starts no scan.** Somebody often adds several one after the other, and on a large NAS each scan takes hours. Until the next one has ended, the files of the folder are missing in all numbers. So Collections, What changed, the settings of the collection, Your data, the plan and First tape name the collections that this concerns, with the button "Scan now". A folder on a cloud mount is among them, because every scan lists the folders of collections.
- **A scan that runs is seen on every page with numbers from it.** One box says since when it runs, how many files and bytes it has found so far, and into which folder it looks. When it ends, the page fills in by itself.
  - Nobody knows how many files a first scan will find, so its bar only moves. After an earlier scan it says "of about", with the number of files of that one, and the bar shows a share. If there are more than before, it says that and only moves again.
  - If nothing has come from a disk or a share for 1 minute, the box says since when, and names the folder. So a slow scan and one that hangs can be told apart. With several disks at once, the folder is that of the disk that has been silent for longest. A scan that waits on purpose, for a job, says that instead.
  - When the scan tries a share once more that did not answer, the box says so. Its files are counted from the beginning then, so the number of files found can become smaller, and the bar only moves in place of going back. The minute without news begins when the share is asked again.
  - Until the scan has ended, a card says "Being scanned" with its numbers "so far", and never "Nothing new". Tiles and rows without a number say "Counting…" or "being scanned", never "0 B" or "None". A job that runs or waits for the user keeps its own words.
  - Without a scan that runs, a collection of which no folder was scanned says "Not scanned yet", and one with a new folder "Not all scanned yet".
- **What it looks at:** names, sizes and times. A file that has the known size and time is not opened. A file with the known size and another time is read, so that one that was only touched does not need a tape again.
- **Moved files:** a new file that is as large as a missing one is read. If the contents are the same, the file was moved, and nothing of it is written again. If several files have the same content, the same name and the same renamed folder decide.
- **Deleted files** stay in the catalog and are marked. A file counts as deleted only when its folder could be read, and never on a share that is not mounted, does not answer, or has changed during the scan. Then the scan ends as "incomplete" and says where the problem is. The line at the top of Overview and the log say how many problems the last scan had.
- **A second try:** before a scan ends, it asks each share or disk that did not answer once more, and scans it from its beginning if it answers now. A server that starts again takes only a few minutes, and without this, its files would wait for the next night. If it still does not answer, or something else is mounted there, everything stays as after the first try. Each question has the same limit of time as all others, and there is no third try. A share that is not mounted when the scan begins is not tried again, and neither is a folder without the right to read it.
  - **Nothing counts as deleted on such a share in this scan**, whatever is missing there, also if tapes have all of it, because a server that has just started may not have all of its disks yet. If something is missing, the scan ends as "incomplete" with a problem, and the next one decides. A file that is somewhere else now counts as moved.
  - If the share stops answering again, the rule for deleted files is the same as the first time.
- **A folder in no collection that cannot be read** is no problem, and the scan ends as "complete". Nobody wants a file of it on tape, so there is nothing to put right, and a NAS often has such folders: those of the system, or the backups of another computer. A warning about them would come back every night, and nobody could end it, so people would learn to look at none.
  - "Not in a collection" on Collections and on Your data has a line such as "2 folders could not be read". It opens a list with the reason, the time and the button "Leave out" for each, which takes the folder off the list at once, and "Scan now". A folder that has a line of its own there anyway has the note on that line.
  - A folder that is left out on purpose, or a part of it, says in the list of these folders that its size is not known. For one that a pattern leaves out, the box "Always left out" says it.
  - A folder of a collection stays a problem, also inside a folder that is left out, and so does each folder above it. The same goes for a share that stops answering in a folder of nobody if a collection has files elsewhere on it, and for the storage folder itself.
  - The log names these folders without a warning. The API has them in `not_read`: at most 100 about which nobody has decided, and at most 100 that are left out.
- **An emptied folder** is not a problem if everything in it is on tape. The owner archives the films of a year, deletes them from the NAS and begins a new year. If no file is left of what a folder of a collection has on a mount, the catalog decides:

  | What tapes have | What happens |
  | --- | --- |
  | every file as it was at last, on a copy that counts and was read back | the files count as deleted, and the scan says how many there were and in which folder |
  | not every file | a problem, and nothing counts as deleted. It says how many files and bytes are on no tape. The user scans again when the files are back, or confirms that they were deleted |

  - The same goes for a folder of a collection that does not exist any more, if the folder above it could be read on the same mount as before. If a link is in its place, it stays a problem. So does a folder that was gone before any scan saw it.
  - The folder stays in its collection, so new files in it are found. Removing it from the collection marks nothing as deleted: what is on tape stays in the catalog as "left".
  - Files that were moved are found first, also in another folder or another collection. Only the others are counted. A duplicate that was there before is not a copy on a tape, so such a file is asked about.
  - The confirmation is for exactly the files that the user has seen, and for what was on tape of them. If there is a file again, a tape was lost or the share is gone, it is refused. A file that a pattern of names leaves out, such as a `.DS_Store`, is none here either. Otherwise it begins a scan, which looks once more and marks them.
- **A share that has lost its disk looks like an emptied folder.** If everything is on tape, its files count as deleted until it is back, after a day or a month. Then they count as present again, and nothing is read or written twice. A snapshot waits as long as a folder is empty that had files at the last scan. If a scan has counted them as deleted already, a snapshot that is taken in between does not have them, the ones before it still do, and the one after it has them again without writing them. tapeshelf never deletes a copy because a file is gone from the NAS.
- **After the catalog was recovered**, files that are missing are asked about also if tapes have all of them; see "Recovering the catalog".
- **Another share at the same place** is accepted if at least half of the known files are there, for example when a server has a new name.
- **New files are read in the background** after the scan, so that they can be recognised when they are moved. One file at a time is read from each disk or server, and none while a job uses files of the user.
- **Cloud mounts** outside of the collections are not even listed, unless the user asks for it. Inside a collection, their files are listed but not read in the background, because that costs time and sometimes money.
- **Folders in no collection:** only their totals are stored, down to three levels below `/storage`, by age, size and kind of file.
- **Names that are always left out** are not recorded, and the scan counts what they leave out, except in folders with the snapshots of a NAS, into which it does not look. A pattern that is new takes its files out of their collections at the next scan; see "Names that are always left out".
- **What it cannot see:** a file that was changed without another size or time. A disk that is missing in a pool such as mergerfs looks like deleted files, if others of the same folder are still there; they count as back when the disk is back. The same goes for an empty share into which something writes a file before the next scan. Nobody is asked then, but "What changed" counts the files that no tape has on their own.

### What changed

The page compares the NAS, as the last scan saw it, with the tapes. It answers two questions: what would the next tapes get, and what is not on the NAS any more where a tape has it? So everything counts from the last tape and not from the last scan. Otherwise the list would be empty after every second scan.

| Number | What it counts |
| --- | --- |
| New or changed | files on the NAS whose content no tape has as a copy, whenever they appeared. This is the same as "waiting" of a collection. Items are counted as soon as one of their files is among them. Items that are kept for later are not among them; each collection has their amount beside it. See "Choosing what goes on tape" |
| Moved or renamed | files that a scan found at another path, with the same content, since a tape of the collection was written the last time |
| Deleted from the NAS | files that a scan found missing since that time. Those that no tape has in their last version are counted once more on their own, because they cannot be restored as they were |
| Not in a collection | folders that belong to nobody and are not left out on purpose, with what the last scan saw there. Files directly in `/storage` are beside it, because no collection can have them there: somebody has to move them into a folder. So are the folders that the last scan could not read; see "Scans" |

- "Since a tape was written" means: found by a scan that had not ended when a tape of the collection was written the last time. For a snapshot, this is what the next one will record. Of a volume with several copies, the first one that counts decides, because the others are made from it. Without such a tape, everything counts since the beginning.
- The numbers count files. A moved folder is as many moves as it has files, and a duplicate that waits counts each time, as in "waiting".

| What happened to a file | How it counts |
| --- | --- |
| new, then changed before it was ever written | new. Nobody keeps the version in between |
| changed, with an earlier version on a tape | changed, with the number of the version |
| changed and then changed back | not at all, because a tape has it |
| new or changed, then written but not read back yet | still new or changed. "Unverified" says so |
| its only tape was lost | new or changed again, because it has to be written once more. "Lost" says so |
| moved, not changed | moved. The new path waits for nothing if a tape has the content |
| moved before it was ever written | moved at the old path, new at the new one. Only the new one can be restored later |
| moved and changed between two scans | deleted at the old path, new at the new one. Nobody can know that it is the same |
| moved twice | two moves, each with the path to which it went |
| moved to a folder of another collection | moved in the old collection, new in the other one, because each has its own tapes |
| deleted, then back with the same content | not at all, or new if no tape has it |
| deleted, then back with another content | changed, or new if no tape had it |
| in a folder that was taken out of its collection | not at all. It counts as "not in a collection", if the folder belongs to nobody else |
| matched by a pattern of names that was added | not at all, and not as "not in a collection" either. What a tape has of it stays "not in the collection any more" |
| matched by a pattern that was removed again | as a file that comes back: new if no tape has its content, and not at all if a tape has it |

- **Scans that did not see everything.** Files on a share that did not answer, or in a folder that is suddenly empty although not all of it is on tape, are not deleted; they stay as they were, and the scan has a problem that says so. Each collection has the time at which all its folders were seen the last time. If it is older than the last scan, the page says so, and leads to the problems if the last scan had some. What a cancelled or interrupted scan has recorded counts.
- **What is not known about folders in no collection:** which files are new there. The number for a cloud mount is missing until a scan has listed it, and for a share that did not answer, also if it stopped in the middle of the scan, or a folder that could not be read it is an old one, with its date. The folders above count it with that number, so neither sizes nor suggestions shrink because of a share that is away. Folders more than three levels below `/storage` count for the one above. If a part of such a folder is left out on purpose, its files are still in the number.
- **After the user has confirmed** that the files of an empty folder were deleted, they are in the list like all others. Those that no tape has are "never written", or "an older version" if a tape has one before the last.
- A collection that is stopped still has its line. Its files are in the sums, although nobody is going to write them.

### Drive test

- It uses only a tape that is certainly blank. For any other one the rules of "Which tape a job takes" hold: it stays in the drive or is ejected, unchanged, or the test asks, and somebody types ERASE.
- At the end it erases only the volume that it has made itself, and only if nothing else was added to it. If somebody has used the tape for something else during a pause or a restart, the test ends and leaves the tape alone.
- If it fails, is cancelled, or is interrupted while it formats or erases, the tape is not blank. tapeshelf never erases such a tape by itself, also not in the next test. The user is told, and makes it blank like any tape with data: insert it when a job or a test asks for a blank tape, and type ERASE.
- One test per drive at a time, and only while no job holds the drive.

## Drive changes and migration

- A new drive is detected automatically. The user chooses "keep both drives" (old one finishes its volumes and makes copies) or "the new drive replaces it". Both work without a plan: see "Two drives at work" and "Another drive takes over".
- Per collection the plan says what changes (e.g. open LTO-5 volume finishes on LTO-5, next volume on LTO-7; snapshot chains start fresh on the new generation). See "The plan and its choices".
- Optional migration copies whole collections onto new-generation tapes, verifies every file against the catalog, then replaces the old tapes in the library. Old tapes get "replaced" in the cartridge chip, a `REPLACED.txt`, and a sticker; they can become copy 2 or be retired. See "Replacing the old tapes".
- The plan can be looked at for every generation that is newer than the oldest tape, also without such a drive: the page Drives has the link "What if I buy another drive". Without any tape, the oldest drive that has jobs counts in place of the oldest tape, and then the new one. The suggestion is the generation of a connected newer drive, or else the newest that still reads the old tapes. The choices are in the address of the page. Without such a drive, nothing can be applied or started.
- A drive that cannot read the old tapes, such as LTO-8 for LTO-5, should replace the old drive only after everything is moved. The plan names the tapes that only the old drive reads in a box of its own, above the choice of the drives, with what it means to give that drive away. It says how many missing copies nobody could make any more, and offers no move with the new drive alone. It can still be applied, because the old drive may be broken.
- Merging is offered only if it needs fewer tapes than the collections have now. A volume is never divided between two new tapes. What waits is no part of the move: it goes on the last new tape with the next ordinary job, after the replacement, so the plan counts only what is on the old tapes. Snapshot collections are never moved, because the job refuses them: the next snapshot begins a chain on the new generation, and the plan shows the old chain without a box to tick.
- One collection is moved at a time, and nobody has to finish: between two collections everything is in order. The page about a collection shows its state at any time: not started, in the queue, copying, waiting for a tape, checking, checked, replaced, or ended early.
- Before the check is over and Replace is pressed, the old tapes are the ones that count, and no page says that one of them is not needed. Afterwards, an old tape becomes copy 2 where the collection wants two copies and has one. Any other one is replaced, stays as it is, and the user decides whether to reuse it.

The job that copies a collection to new tapes and reads them back is built, and so is the step after it that puts them in the place of the old ones. The pages Move collections and Verify and replace start them, and so does the API; see "Moving a collection to new tapes" and "Replacing the old tapes".

- The page about a collection follows the newest move job of the collection, also after the replacement. Before the replacement it says what each old tape will become, as the library would decide it at that moment.
- Files that no new tape has, because nobody had them any more, are listed with a link to them. Replace then asks first, and sends their number, which the server wants.
- "change" next to what becomes of the old tapes switches to a replacement that keeps no old tape as a copy. It is in the address of the page, and the button sends it.
- After the replacement, every old tape has a row with the state of its note, also while it is being written. The row promises only what tapeshelf does by itself. A tape in a drive that only reads by its role gets no note there, so the row says to eject it and to insert it in the other drive. If only the chip could not get the name, the tape counts as marked, and the row says what is missing. "Mark later" for a tape that somebody has to insert stops the page from asking for it; the note is then written whenever the tape is in a drive. "Print stickers" leads to Print labels with these tapes.
- The panel of a tape on the page Tapes shows the note of an old tape and whether it is written.

### The plan and its choices

The plan depends only on the library, the drives and the choices. It needs no drive of the new generation, and looking at it changes nothing. "Apply plan" stores the choices. Any generation from LTO-5 on can be the old one, and any later one the new one.

**Roles come first.** The generation and the role of a drive decide what it can do; see "Two drives at work". A choice never gives a drive a job that its role does not allow. It can only do two things:

- **Take an old tape away from the next jobs.** "Close Vol. 3 now" and "New chain" mark the open tapes of the collection. A marked tape gets nothing new, although a drive could still write it. It is closed when the next volume or chain has begun. Until then the choice can be taken back, and the tape goes on. Of a chain on several tapes, only the last one is open, so the choice is about that one. The others stay as they are.
  - "Keep adding" means that the snapshots go on on the last tape of the chain until it is full, although the chain could take more tapes. Then the next snapshot begins a new chain on the new generation: a new tape is always of the generation of the drive that begins volumes, and a chain is never on tapes of two generations.
- **Begin the next volume with less than its threshold.** "Start Vol. 3 now" counts once, and only while new tapes are of that generation. The volume after it waits for the threshold again. If the last job of the collection was cancelled or has failed, so that no new one came by itself, one comes now.

So there is a choice only where the drives leave one. If no drive that stays can add to an open tape, the plan says what happens without asking. A collection whose next volume has begun on a new tape has nothing left to choose.

**What "Apply plan" does.** All of it happens at once or not at all:

- A new drive that has no jobs yet gets them. With "Keep both drives", that is the same as adding it, with the same roles. With "replaces it", it is the same as "Use this drive instead": open tapes that the new drive can only read are closed for good. Tapes that it cannot even read stay open, get nothing, and go on if the old drive comes back.
- It is refused if a drive, a tape, a collection or a choice has changed since the plan was shown. Sizes that change all the time, such as what waits, do not count. The page then shows the new plan, with those of the choices that are still possible, and says beside the button that nothing was applied. A choice that has become impossible is named, and counts again if it becomes possible.
- It is refused without a drive of that generation, if the role of that drive does not let it begin volumes, and, for "replaces it", while a job works on the old drive.
- The page follows the drives, the jobs and the library while it is open, and keeps what somebody has just chosen.
- It can be applied again with other choices. The page says when it was applied and which drives work since then, and has nothing to press until a choice is another one. The last choices are the suggestion then. Only a drive that was replaced has to be chosen again on the page Drives.

| Job | After "Apply plan" |
| --- | --- |
| In the queue, or planned for later | Follows the choices, with another tape if needed. |
| Waits for a tape and has written nothing | Plans again, and may ask for another tape, also in the other drive. |
| Has begun to write | Ends as it was planned, also on a marked tape. The job after it follows the choices. |
| Copies, checks and restores | Go on. Copies of old tapes go to the drive that finishes volumes. |

**How tapes are counted.** With the space that files really get, which is less than the number on the box: 5.73 TB on LTO-7. "Buy" has the volumes that begin now, the chains that begin with the next snapshot, and the copies that are written with them, without the blank tapes on the shelf that fit. The old drive needs tapes of its own generation for copies, and the plan counts those separately. Blank tapes that no drive can write any more are named. The number comes from sizes alone, so large items that leave gaps can make it one more.

### Moving a collection to new tapes

One job copies everything that is on the old tapes of one collection to as few tapes of the newer generation as possible, and reads all of these back. The old tapes are only read. Collections of archives and of photos can be moved.

**What goes where.**

- The new generation is that of the newest connected drive that begins new volumes. Old is every tape of an earlier generation. No pair of generations is special: what counts is what the connected drives can read and write.
- The volumes keep their order, and the files on each tape keep theirs. As many volumes as fit follow each other on one new tape. A volume is never divided, and so neither is an item. One that is larger than a new tape is refused.
- A new tape with several volumes has a name that says which: "PS5 Vol. 1–3". If a volume in the middle is lost, the name ends before it, and the next volume begins another tape. The lost volume stays as it is.
- Each volume comes from its first copy, or from another one if the first one is lost, damaged or incomplete. If a tape has several volumes, it comes before a tape that has only one of them.
- **A tape of which nobody knows everything is not moved.** The catalog may lack files that are on it; see "Checking a tape". The job would leave them behind without a word. So the page with the new tapes names each such tape, also an older copy beside an old tape, and offers "Add a check to the queue" in place of the button that starts the move, and a request to the API is refused. After a check that has read everything, the files belong to the plan as all others do.
- **What only another copy has comes along.** The catalog can know files on another tape of the same volume that it does not know on the one from which the job reads. That can be so after a recovery of the catalog, and when somebody has kept a replaced tape. The job treats such a file like one that the old tape cannot give: it takes it from the NAS, or asks for the tape that has it. The plan counts what older copies have, so there is room for it on the new tape. If nobody brings that tape, the file is missing on the new one, and the tape that has it goes on counting.
- If such a file belongs to a tape of the newer generation already, the move does not bring it there. The plan and the log of the job, or the refusal if there is nothing to move, name the tape that has it, and say what to do.
- Everything that counts on the old tapes goes along: files that are not on the NAS any more, and older versions of files. The plan says how many files that are not on the NAS any more it keeps, and counts only those that a tape that counts has, in any version: not those of a lost tape, nor those that were never written.
- The last new tape stays open for more files. The ones before it are full.
- What waits on the NAS is not added by this job. It waits until the new tapes have taken the place of the old ones, and then a normal job puts it on the last new tape.

**The order of the work.** The old tapes are read one after the other, in the order of the volumes. With two drives that fit together, the files go straight from one tape to the other, as in "A copy with two drives". With one drive, or if the other one has no time or stays away, each old tape goes through `/staging`, and the job asks for the old and the new tape by turns. `/staging` must then have room for the largest old tape, not for all of them. When every old tape is done, the new one is read back as a whole, and only then begins the next new tape.

**A file that the old tape cannot give** is looked for as in "Rebuilding a volume", in this order:

1. The rest of the old tape. A file that cannot be read does not stop the job.
2. The NAS, but only with the sha256 of the catalog. A file with other content is not used, and the log names it.
3. The other tapes that have the file, such as the second copy. The job asks for those that are at home. One that is away does not stop it. The job does not ask for a tape on which the last check could not read the file. It says so, and a check of that tape that can read the file changes that. The plan says it before the job; see "Lost and damaged tapes".

The job says for each old tape how many files came from it, from the NAS and from which other tapes (a file that two of them have given counts once, for the first one), how many on the NAS had other content, and how many are missing. An old tape with a file that cannot be read has to be checked, as after every reading.

**What nobody has is missing on the new tape.** That does not stop the job, because the old tape would not give it later either. The page of the new tape lists the files. The old tapes go on counting, so whoever reads this list can first bring a copy, or decide that the new tape is good enough.

**A blank tape is formatted only when something can be written to it,** as for a rebuild (the decision of the owner of 2026-12-21). The job looks at the sources of an old tape first: the old tape itself, the NAS, and the other tapes.

- With one drive, an old tape of which nothing could be found needs no blank tape. The job goes on with the next old tape, and the new tape, when it is formatted, lacks the files of the old one.
- With two drives, the job reads the old tape first, until its first file is right, because the files go straight from there. If the first file cannot be read, nothing would go straight, so the job reads that old tape to its end, and its files go through `/staging` with those of the NAS and the other tapes, as with one drive.
- If nothing at all could be read, the job fails without a new tape, and says which files are nowhere any more and which are only on tapes that nobody has brought. No blank tape was used, and the old tapes count as before.
- If the sources vanish after the blank tape was formatted, the job fails as well, and the new tape, which is not complete, is retired as below.

**A damaged older copy stays behind.** The job reads only old tapes that count. So the page with the new tapes and the page of one collection name each older copy that is marked as damaged and has files that nothing else has, with their number, or whose files nobody knows. They say what helps: a check without an error makes the tape count again, unless it has no end of data, and then the move takes these files along. Otherwise somebody restores them, which a damaged tape allows after a confirmation, to a folder of a collection. The page of one collection says it before the job and between its end and the replacement, but not while the job is at work.

**Until the new tapes take the place of the old ones, they count for nothing.** Their page says "Not in use yet". Restores, checks, second copies, the plan, the sizes on Overview and the page that says what is safe look only at the old tapes. A new tape can be marked as damaged or destroyed, and then it is out for good: no check and no repair makes it count.

- Meanwhile, nothing is written to the collection, because files that are added to an old tape now would not be on the new one. The page Jobs says so next to what waits. Second copies of old tapes are still made.
- Only one collection moves at a time, and not while a job writes to it or rebuilds one of its tapes.

**If something happens:**

- **A power cut, a pause, or a drive that disappears:** as for a copy. The job goes on where it was. After a power cut it asks first. What is on the new tape and in the catalog is not written again. If the new tape has no end of data, it is of no use, and the job does not ask; see the next point.
- **The new tape is of no use,** because it is bad or too small, or somebody marked it as damaged: the job asks for another blank tape and reads the old tapes of this one again. New tapes that were complete before stay.
- **`/staging` has lost files:** the job reads the old tape at which it is again, twice at most, and stays with the new tape. Only if it notices the loss while it writes them, it begins with another blank tape.
- **The new tape lacks something at the end** that is on an old tape, or on another copy of one, and the job has not said that nobody has it: the job fails after this tape and names some of the files. It takes no other blank tape, because that one would lack the same.
- **An old tape is marked as lost while the job waits for it:** the job goes on without this tape, with the NAS and the other copies.
- **Cancel, or a failure:** the new tape that was not complete is retired. Those that were complete wait, and the next move of the collection brings only the rest to more tapes. To begin from the start instead, mark them as destroyed.

**What does not move:**

- **Snapshots.** Each chain begins with a full snapshot on a new tape anyway; that is the choice "New chain" in the plan. The older snapshots stay on the old tapes.
- **Photos whose previews are only on the old tapes.** The job writes the previews that tapeshelf has. If some are missing here, it is refused, and says from which tape to load them first.

**What a new tape says about itself.** It has a manifest, a copy of the catalog and the manifests of its old tapes; see `history` in `docs/tape-format.md`. If the catalog is lost and comes back from the tapes, a new tape that was complete takes the place of its old ones at once, because it has all that they have, and nobody could press a button of a job that is gone. No file counts twice, in whatever order the tapes are read. A new tape that was not complete never counts in this way.

### Replacing the old tapes

Nothing changes in the library until somebody presses "Replace in library". Then all new tapes of the collection take the place of the old ones in one step: after a power cut, either all of it has happened or nothing. Nothing is written to any tape for that, and nothing is erased.

**It is refused, with the reason,** in these cases:

- The job is not done. So every byte of the new tapes was read back and compared before. If a job was cancelled after one of several new tapes, that tape waits for the next move, which brings the rest. A collection is never half on new tapes.
- A job that is not finished needs the collection or one of its tapes, also one that is planned for later.
- A volume of the old tapes is on no new tape that is good, for example because a new one was marked as lost or damaged since. The answer names those tapes. The next move makes a new tape for them.
- An old tape that counts, whatever copy it is, has a file that the new one does not have and that nobody has reported as missing.
- Nobody knows everything that is on an old first copy, or on an older copy, that counts; see "Checking a tape". A copy 2 or 3 is no reason, because it goes on counting.
- **Files are missing on the new tapes because nobody had them,** and the request does not say how many. The API has their number and the list, so that whoever presses the button can see both before. If the number has changed since, it is refused again.
- **Files stay behind on an older copy that is marked as damaged,** and the request does not say how many (the decision of the owner of 2026-12-23). The job reads only tapes that count, so a file that only such a tape has comes to no new tape. The page names each of these tapes with its files, and the button asks about them. The number is counted again in the transaction that replaces the tapes. If the catalog may lack files of such a tape, there is no number, and the request has to say that with a field of its own, `give_up_unknown_files`. It confirms nothing else.

Nothing asks this but the button and the API, because nothing else ends a move. A rebuild leaves such a tape as it is: an older copy of the new tape, still damaged. A recovery of the catalog, where nobody could answer, does the same if nobody knows everything that is on the tape. If the catalog knows it, the tape is replaced then, and nothing is erased.

**Afterwards everything uses the new tapes:** restores, checks that are due, missing copies, trips, "only one copy", and the inserts and labels. A folder that was renamed after it was written is found on the new tape as well. The last new tape is the open volume. What has waited on the NAS goes on it with the next ordinary job, by the same rules as for any open tape; "Not queued yet" says when. The catalog on the new tape says it from its next job on; a recovery from the tapes comes to the same result by itself before that.

### Old tapes after the replacement

**What happens to each old tape.** A copy that is good is never thrown away without need:

- **Copies 2 and 3 that count go on counting.** One that nobody has finished is replaced, unless it has a file that the new tape lacks.
- **A tape of which nobody knows everything goes on counting**, whatever copy it is, until a check has read all of it or somebody has marked it.
- **A tape that was kept for a file goes on counting as long as the new tape lacks that file.** When the new tape has it, the old one is a first copy like the others; see the next point.
- **A first copy becomes copy 2, or 3,** if the collection wants more copies than its volume has then. It must be complete and without errors. This can be switched off for the request.
- **Every other old tape is replaced.** It counts for nothing, stays as it is, and waits for a decision. A destroyed tape stays destroyed, and a damaged one is replaced.

**Older copies.** A new tape often has several volumes, or is still open, and no old tape has all of that. An old tape that still counts is an *older copy* of it: "copy 2 of T012", with the volume that it had.

- It counts for the files that are on it: in restores, in the numbers of what would be lost, on trips, and in the yearly checks. It gets no more files, is not copied, and is not rebuilt.
- If the new tape is lost or damaged and no other copy of it counts, its older copies are all that is left. No page calls that a whole volume: Overview and Collections say that so much is "left on an old tape", with copy 1 as lost, and Tapes says that the old one still counts without the new one. They are still not copied and not rebuilt, but a rebuild of the new tape and the next move take the files from them.
- If older copies have every volume of the new tape together, they are a whole copy of it, and no other one is made. That holds until the new tape gets more files. Then no set of old tapes has everything, so an ordinary copy is due as soon as the new tape is full.
- When that copy is complete, the older ones go on counting beside it, also those with its number. A copy never replaces them, so nothing is less safe than before. Their yearly checks go on as well, until somebody decides that nobody needs them.
- Whoever moves three volumes with two copies each to one tape has the new tape and three older copies 2 afterwards. If only Vol. 3 has no copy 2, the old first copy of Vol. 3 becomes one, and those of Vol. 1 and 2 are replaced.
- If the new tape has only the same volume and is full, the old one is an ordinary copy of it, unless the new tape has got more files since.
- After a recovery of the catalog from the tapes, nobody knows whether the new tape has got files since. So older copies are no whole copy then, and a new one is made when the tape is full.

**What somebody can decide about an old tape:**

- **Keep it:** a replaced tape becomes the first copy that its volume lacks. It is the same as "Keep it" for a tape that was found again, with the same rules. Its check is due at once, and one that was marked as damaged is damaged again.
- **Later:** the note is not written while the tape is in the drive now, but when it is inserted the next time.
- **Nobody needs it:** the tape is retired, and may be used as a blank one. Nothing is erased; that happens only when a job takes the tape and somebody confirms it. It is refused in the cases below, and if files of it are neither on the NAS nor on another tape that counts, unless the request says how many. No old tape is retired by itself.

**The button "Nobody needs it"** is in the details of a replaced tape and of an older copy on Tapes, and nowhere else (the decision of the owner of 2026-12-23). It opens a question, which says:

- how many files of the tape exist nowhere else, with a list of them, and where the others are. A file that a check could not read on another tape does not count as being there. If the last scan has not come to its end, could not look into a folder of the collection, or another tape with the files has to be checked itself, the question says that nobody knows for sure;
- what happens: the tape is retired, its checks end, and its cartridge can be used as a blank tape. Nothing is erased now. If the collection keeps several copies, a new one can become due;
- that nothing can undo it. A retired tape can only be marked as destroyed. Its files stay on it until it is erased, but tapeshelf does not restore from it any more.

If files exist nowhere else, or the catalog may lack files of the tape (see "Checking a tape"), a second question names that before anything happens. The question then never says that everything is safe, also if every file that the catalog knows is somewhere else, and it says how somebody can find out first. The number is counted again in the transaction that retires the tape. If it has changed, or the tape has, nothing happens, and the question comes back with the new number.

The page has a sentence in place of the button in these cases, and the API refuses them with a reason:

- **A job needs the tape.** The sentence has the number of the job.
- **The tape may be all that is left of its volume**, because no newer tape with the same volumes counts any more. A new tape has to be made first, by a rebuild or a move, which takes what it needs from this one. That is so even if every file is on the NAS now, because then nothing on tape would be left of the volume. Somebody who has thrown the tape away can still mark it as destroyed.
- **A snapshot on the tape is on no other tape that counts.** The number of files does not say that.
- **Snapshots on later tapes of its chain have files on it.** The sentence names these tapes. It is so too if another chain has the same snapshots, and if one of these tapes is lost, because that one can turn up. When all of them are destroyed or retired, the tape can be given up.

**The API has the same rules as the button** (the decision of the owner of 2026-12-23), and they are looked at in the transaction that retires the tape:

- An ordinary copy cannot be given up, also if it still has the note from when it was an old tape: nothing has its place. An older copy that is damaged can.
- If the catalog may lack files of the tape, or knows none although something was written to it, the API refuses it too, because nobody can say whether they exist anywhere else. What the button asks a second time, a request has to confirm with a field of its own, `give_up_unknown_files`. It confirms nothing else.

**The note on an old tape** says which tape has the files now, so that nobody mistakes the cartridge. It consists of the name in the chip of the cartridge, such as "PS5 Vol. 3 · copy 2 of T012", the file `/_tapeshelf/REPLACED.txt`, and the sticker, which a person puts on. The sticker is in "Labels".

- **tapeshelf writes it by itself**, as soon as such a tape is in a drive that has nothing to do. Nobody has to insert a tape only for that; the yearly check is soon enough. A job that needs the tape or the drive goes first, also one that is planned for the next 15 minutes. A drive that only reads by its role writes no note.
- It is the only thing that is ever written to an old tape. It changes no other file, and the file gets its name only when it is complete.
- **Some tapes get only the chip:** a write-protected one, one that the drive can only read, one that has errors or has to be checked first, one that is almost full or was not ejected properly the last time, and one with files that exist nowhere else, unless the owner has agreed that something is added to it. A write can do harm there, and the note is not worth it. The API says what is missing, in `mark` of the tape, and tapeshelf tries the file again when the tape is inserted the next time, unless the tape is damaged. Some drives may refuse to write to the chip of a write-protected cartridge; then that is missing too. A name that is missing only in the chip is not tried again.
- **A tape without an end of data gets no note at all**, neither the file nor the chip.
- If writing fails, the tape is brought back to its last good state at once. After a power cut, that happens as soon as tapeshelf runs again and has the tape in a drive, if the tape still has its end of data. The files of the tape are not affected by either.
- **If the note was interrupted**, tapeshelf tries it again after a restart, its own or that of the drive, or when the tape is inserted the next time, and not before. While such a tape is still in the drive, Tapes and Move collections say what to do: eject it and insert it again.
- When the tape becomes something else, for example because it is kept, the note is written again.

## Deliberately not in v1

- User accounts and roles.
- Encryption (users encrypt before archiving).
- Tape libraries / changers.
- Several libraries in one instance.
- Uploading data through the API; sources are mounts under `/storage`.
- Repairing a tape without an end of data.
- Looking for what the interrupted session has synced to such a tape.
- Counting such a tape as a copy again, also after a check that has read all of it.

## About the sample data

The mockups show an install that has run for a year (Dec 18, 2026): 11 tapes, 6 collections (PS5, PS4, Retro Games, Photos, Family archive, Projects & docs). PS4 shows the choice of items: its new items wait until they are ticked, and one of 38 GB does, so PS4 has 341 items, 340 of them on tape. The page of the choice shows Family archive with a choice that is not saved, so no other screen has it. PS5 and PS4 keep 2 copies only to show the feature. A new collection has 1 copy, and the user interface suggests 2 for Archive and Photos, as "Settings and their defaults" says. Treat all sample names and numbers as fixtures, not product rules.
