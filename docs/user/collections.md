# Collections

After this page you can make a collection that suits your files, choose what of it goes on tape, and know when tapeshelf asks for a tape. [First setup](first-setup.md#3-collections) makes your first collections; this page is for the days after it.

The pictures show tapeshelf with made-up data, the household of its demo mode.

| You want to | Go to |
| --- | --- |
| understand the page **Collections** | [What you see](#what-you-see) |
| put new folders on tape | [A new collection](#a-new-collection) |
| keep a folder or some names off tape | [What is left out](#what-is-left-out) |
| decide what is kept together on one tape | [Items](#items) |
| put only a part of a collection on tape | [Choose what goes on tape](#choose-what-goes-on-tape) |
| know when a tape is written | [When a tape starts](#when-a-tape-starts) |
| have everything on two tapes | [A second copy](#a-second-copy) |
| change or end a collection | [The settings](#the-settings) |

## What you see

A collection is a set of folders under `/storage` that have their own tapes and one way of being written. A tape never has files of two collections. The tapes of a collection are its volumes: Vol. 1, Vol. 2 and so on.

Open **Collections**.

![The page Collections, with six collections, the volumes and tapes of each, and the folders that are in no collection](screenshots/09-Collections.png)

You should see a card for each collection: its folders and size, its most important settings, what it does now or waits for, and its volumes with the number of each tape. A volume that is "open" gets more files. One that is "full · closed" gets none any more. Below the cards are the folders that belong to no collection.

## Choose the kind

| Kind | For | What the tapes keep |
| --- | --- | --- |
| **Archive** | things that arrive and do not change, such as games, films or scans | every file that was ever there, also after you delete it from the NAS |
| **Snapshot** | folders in which you work, change and delete | how the folders looked on each date; see [Snapshots](snapshots.md) |
| **Photos** | photos and videos | the same as Archive, and a small picture of each one, so that you find it by looking; see [Photos](photos.md) |

If you are not sure, ask yourself whether you will ever want a folder back as it was on a certain day. If yes, take Snapshot. If you only want each file back, take Archive. The kind can change as long as nothing of the collection is on tape, and never afterwards.

## A new collection

1. Press **New collection** on **Collections**. A dialog has the folders of the NAS on the left, with a box before each.
2. Tick the folders. The number is up to you, and they can be in different places. [Add folders](first-setup.md#4-add-folders) says how to find some in a long list.
3. Type a **Name**, or keep the one that is suggested. It has to be a new one, because it is also on the labels of the tapes.
4. Choose the **Kind**.
5. If only a part of an Archive or Photos collection goes on tape, open **More settings** and set **New items** to **wait until I tick them**. Otherwise, everything does.
6. **More settings** also has the copies, with the place where the second one belongs, and what else the kind needs. You can change all of it later: the page **Settings** of the collection has the same fields. **Work it out** counts what is in the folders and how many tapes that takes.
7. Press **Create collection**.

![The dialog New collection, with the folders to tick on the left, and the name and the three kinds on the right](screenshots/11-NewCollection.png)

You should see the new card on **Collections**, with **Not scanned yet**. Press **Scan now**, or wait for the scan of the next night. During a scan, the card says **Being scanned**, and a box above the cards says how much was found so far and in which folder the scan is. When the scan has ended, the card has the size of the collection. If the items wait until you tick them, the page **Choose items** opens instead.

For a folder without a collection there is a shorter way: next to it under **Not in a collection**, **Add to collection…** opens the dialog with this folder ticked, and you can tick more. To give a collection more folders later, press **+ Add folders** on its settings.

## Folders

- A folder belongs to one collection at most. A folder inside it can belong to another one: the nearest folder above a file decides. So `/storage/projects` can be a snapshot, while `/storage/projects/old-2015` is in an archive.
- To add or remove a folder later, open **Settings** on the card. The box **Folders** is at the top, and a change there counts at once, without **Save**. The × next to a folder asks first.
- If you remove a folder from a collection, or give it to another one, its files on tape stay there and can be restored. What was not on tape yet does not go there any more. The other collection writes all files of the folder to its own tapes.

tapeshelf never changes, moves or deletes a file in these folders.

## What is left out

For a folder: **Leave out** next to a folder under **Not in a collection** says that you do not want it on tape. It is then in the line below, such as "2 folders left out on purpose". Open the line and press **Put back** if you change your mind.

If tapeshelf could not read a folder that is in no collection, there is a line such as "2 folders could not be read" in the same place. Nothing is wrong with your archive then. If you want the folder on tape, let tapeshelf read it and press **Scan now**. If not, press **Leave out** next to it, and it is off the list. A folder that you have left out and that cannot be read only says that its size is not known.

For names: some files are never worth a tape, wherever they are. **Settings › Catalog & previews** has the box **Always left out**, with names such as `.DS_Store`, `*.tmp` and `node_modules/`. It counts for all collections, and you can change it.

- Type a name and press **Add**. A name that ends with `/` leaves out folders with everything in them, any other one leaves out files. `*` stands for any characters, and `?` for one.
- A change counts from the next scan. The box then says how much was left out.
- What is on tape already stays there, and you can still find and restore it. The × next to a name brings its files back into their collections at the next scan.
- In a Snapshot collection, the next snapshot counts such files as deleted, because it does not have them any more. The snapshots before keep them.

These names are on the list from the start:

| Names | What is in there |
| --- | --- |
| `node_modules/`, `.cache/`, `*.tmp` | what programs download or calculate, and can make again |
| `.Trash*/` | the bins of Linux desktops and of macOS |
| `Thumbs.db`, `.DS_Store` | notes of the file browsers of Windows and macOS |
| `@Recycle/`, `@Recently-Snapshot/`, `.@__thumb/` | QNAP: deleted files, snapshots of the share, small pictures |
| `#recycle/`, `#snapshot/`, `@eaDir/`, `@tmp/` | Synology: deleted files (TerraMaster too), snapshots of the share, small pictures and data about files, temporary files |
| `.zfs/` | TrueNAS and others with ZFS: snapshots |
| `.recycle/`, `.Recycle.Bin/` | deleted files of a Samba share, and of a share on Unraid with the plugin Recycle Bin |
| `$RECYCLE.BIN/`, `System Volume Information/` | Windows: deleted files, and what the system keeps about a disk |
| `.Spotlight-V100/`, `.fseventsd/`, `.TemporaryItems/` | macOS: the index of the search, a journal of changes, temporary files |
| `lost+found/` | Linux: pieces of files that a repair of the disk has found. Look into it after a repair |

- If you keep something of your own in a folder with one of these names, press the × next to the name, or give the folder another name on the NAS.
- If your tapeshelf is older than the names of QNAP, Synology and the other systems on this list, they come with the update, as long as you have never changed the list. If you have, it stays as it is: add the names that you want.
- tapeshelf does not look into `@Recently-Snapshot/`, `#snapshot/` and `.zfs/` as long as they are left out, because each snapshot shows the whole share once more. So the box names them without an amount.

## Items

An item is what tapeshelf never splits between two tapes: a game with all its files, a film with its subtitles, a folder of scans. You say on which level the items of a collection are. **Settings** on the card has the field **Items**:

| Level | An item is, for the folder `/storage/games` |
| --- | --- |
| 1 | everything directly in it, such as `games/Tomba` |
| 2 | one level further down, such as `games/psx/Tomba` |
| 3 | two levels further down |

Take the level on which one folder is one thing. Below the field you see what the setting gives, such as the number of items and the largest one. After you have changed it, press **Refresh** to see the new numbers before you save.

- If one folder should be an item although it is on another level, put an empty file with the name `.tapeshelf-item` into it. It counts from the next scan.
- An item that is larger than a whole tape is not written, and the page says so. Take a deeper level then. Only a single file that is larger than a tape is split, and continues on the next one.
- Small files are packed together into tar files, because a tape writes many small files very slowly. A pack never has files of two items, and any computer can open it.
- Another level counts only for what is not on tape yet.

A Snapshot collection has no such setting, because a snapshot is the state of everything. All its folders together must fit on one tape, also if [a chain may take more tapes](snapshots.md#how-many-tapes-a-chain-may-take). If they do not, or if they fill most of one, the page says so before you create the collection. It also says what helps, such as fewer folders, two collections or a larger tape.

## Choose what goes on tape

Everything in an Archive or Photos collection goes on tape. If you do not want that, press **Choose items** on its card.

![The page Choose items, with the folders on the left, items with their boxes, and on the right how much goes on tape with this choice](screenshots/36-ChooseItems.png)

1. Choose a folder on the left. Its items are in the list.
2. Take away the tick of what should wait. The box of a folder does it for everything in it, and **Untick all** for the whole list. **Filter by name** makes the list shorter.
3. Look at **With this choice**: how much goes on tape, how much is for later, and how many tapes that takes. Nothing has changed yet.
4. Press **Save**.

You should see on the card how much is kept, such as "1 item for later". Such an item stays in the collection. It is scanned, and you find it in the search, but no tape is planned for it. Tick it when it is time.

**New items** on the same page says what happens with what comes later: they **go on tape by themselves**, or they **wait until I tick them**. The second one is good for a collection that you archive by hand, such as the films of a year when the year is over.

What is on tape cannot be taken off it here. A choice also never stops a job that is writing already.

## When a tape starts

You start the first tape of all yourself, at the end of the [first setup](first-setup.md#6-the-first-tape) or with **Start now anyway** on a card. After that, tapeshelf adds the jobs by itself:

- It waits until enough is there. Otherwise it would ask you for a tape for each new file. The setting is **Start a new volume when**, and it is 50 GB at first. The card says how much waits and how much is missing, such as "waits for 50 GB · 12 GB to go". The same amount counts for adding to a tape that is still open.
- It fills a tape before it begins the next one. If the next item does not fit, smaller ones of the same collection fill the gap.
- It closes a tape when it is nearly full. The setting is **Keep a volume open while more than**, also 50 GB at first. A closed tape never gets files again, and can be copied.

If you do not want to wait, press **Start now anyway** on the card. You should see the job on **Jobs**. If it needs a tape that is not in the drive, it says which one. What has no job yet is on **Jobs** under **Not queued yet**, each with its reason, such as an amount that is missing or a blank tape.

A Snapshot collection goes by dates and not by amounts; see [Snapshots](snapshots.md#when-the-next-one-is-taken).

## A second copy

A collection keeps 1 copy at first: each file is on one tape. If that tape breaks, and the file is not on your NAS any more, it is gone. So tapeshelf suggests 2 copies for Archive and Photos.

1. Open **Settings** on the card, and go to **Copies**.
2. Choose "2 copies", and in "Copy 2 belongs at" the place for it. The best one is another house. If it is not on the list, **Add a place** opens **Places & trips** in another tab, where you type its name. It is on the list here after you have pressed **Save**.
3. Press **Save**.

You should see what is missing on the card, such as "copy 2 queued", or "copy 2 needs a blank tape". A full volume is copied from tape to tape, and an open one as soon as it is full. So each volume needs a second blank tape, and `/staging` needs room for everything that is on the tape if you have one drive ([Install](../install.md#3-make-the-folders), step 3). For Snapshot, the second copy works in [another way](snapshots.md#a-second-copy).

Within one collection, two files with the same content are written once. Between two collections they are not compared, so you never need the tape of one collection to restore another.

## The settings

**Settings** on the card opens them. **Save** at the top saves everything but the folders.

![The settings of a collection, with its folders, items, how tapes are filled, copies, exporter and labels](screenshots/10-CollectionEdit.png)

| Box | What it decides |
| --- | --- |
| **Folders** | which folders belong to it; see [Folders](#folders) |
| **Name and kind** | the name in tapeshelf |
| **Items** | what stays together, and which small files are packed; see [Items](#items) |
| **Filling tapes** | when a tape starts and when it is closed; see [When a tape starts](#when-a-tape-starts) |
| **Snapshots** | only for Snapshot: how often, what is written, and how many tapes a chain may take; see [Snapshots](snapshots.md#the-settings) |
| **Copies** | 1 or 2, and where copy 2 belongs |
| **Previews** | only for Photos: how large the small pictures are, and how long they stay; see [Photos](photos.md#how-large-and-how-long) |
| **Exporter** | not for Snapshot: a program that knows what your files are; see [exporters.md](../exporters.md) |
| **Labels** | the name and the color on the labels of its tapes |

A change counts for what is written from then on. Nothing that is on tape is written again.

To end a collection, press the button that begins with "Stop archiving", such as "Stop archiving Retro Games". No new files go on tape. Its tapes stay in the catalog, and you can restore from them. **Archive again** takes it back. You can delete a collection only as long as it has no tape.

## Get something back

[Find and restore](restore.md) shows how you find a file and get it back from its tape.
