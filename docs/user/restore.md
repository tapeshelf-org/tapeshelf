# Find and restore

This page is for the day when you want something back from tape: one photo, a game, or a folder as it was half a year ago. You look for it in the catalog, which needs no tape. You choose where it goes, and tapeshelf tells you which tape to insert.

The pictures show tapeshelf with made-up data, the household of its demo mode.

| You want | Go to |
| --- | --- |
| a file or a folder whose name you know, at least in part | [Find it by its name](#find-it-by-its-name) |
| something whose folder you know | [Find it by its folder](#find-it-by-its-folder) |
| a photo that you would recognise | [Find a photo by looking](#find-a-photo-by-looking) |
| a game or a film by its title | [Find it in a summary](#find-it-in-a-summary) |
| a folder as it was on a date | [A folder as it was](#a-folder-as-it-was) |
| something that was deleted, and you do not know its name | [What was deleted](#what-was-deleted) |
| to do it from a script | [With the API](#with-the-api) |

All of them lead to the same two steps: [where it goes](#where-it-goes) and [insert the tape](#insert-the-tape). If tapeshelf itself is gone, read [Reading a tape without tapeshelf](without-tapeshelf.md).

## Before you start

Restored files go to `/storage/restore`, unless you choose another folder. That has to be a folder of your NAS, with enough room and without `:ro`. [Install](../install.md#6-let-it-back-up-the-catalog), step 6, has the line for `compose.yml`. Without it, tapeshelf refuses the restore and says why.

## Find it by its name

Open **Files** and then **Search**.

1. Type a part of the name into the field at the top. The results come while you type. Every word must be somewhere in the path, in any order. Capital letters and accents do not matter.
2. **Collection** searches only one collection. **Include** says whether you also want files that are gone from the NAS; at first you do.
3. Tick what you want.

![Files, Search, with five results for DSC_0144, two of them ticked, and on the right where they go and which tape is needed](screenshots/18-Restore.png)

You should see a line for each file, with its size, the tape that has it, and whether it is `still on the NAS` or `deleted from the NAS`. Below the files are the items to which they belong, such as the whole folder of a game, so that you can take all of it.

What you ticked stays selected while you search for something else, so one restore can have files from several searches and several tapes. **Select nothing** starts again. You can tick at most 100 files and folders one by one; a folder counts as one, with everything in it. A file without a box is on no tape that can be read, and its line says so. If only a damaged tape has it, the line says that, and [you can still try](#from-a-damaged-tape).

## Find it by its folder

There are two ways:

- On **Files › Search**, leave the field empty and choose a **Collection**. You see its folders. Open one with its name, and tick files or whole folders.
- **Files › By collection** shows more about each file. Choose a file, and next to the list you see on which tapes it is, since when, and which older versions there are. **Restore** leads to **Search** with that file ticked. Each older version has a **Restore** of its own.

**Files › By tape** shows what is on one tape, which can stay on the shelf. **Restore from this tape** leads to **Search** with the folders of this tape.

A folder brings back what is in it now, and also what was in it and has been deleted from the NAS, as far as a tape has it. If you want it without the deleted files, take it [as it was](#a-folder-as-it-was) on a date; that works for collections of the kind Snapshot.

## Find a photo by looking

Open **Collections**, and press **Browse** at a collection of the kind Photos. The page shows small pictures by month, also of photos that are only on tape. No tape is needed for that.

![The page Photos, with small pictures by month and what is selected](screenshots/17-PhotosBrowse.png)

Click the photos that you want, or press **Select all** for a whole month. The box with your selection says on which tape they are. Its button, such as "Restore 3 files", leads to **Files › Search** with these photos ticked.

## Find it in a summary

If a collection has an exporter, a program that knows what your files are, you find a game or a film by its title, also if its files have other names. Type a part of the title on **Files › Search**. The box **In summaries** is above the files.

![Files, Search, with six games in the box In summaries, one of them ticked, and the files below](screenshots/48-RestoreSummaries.png)

Tick the picture of what you want. If there are several versions of it, press the link with their number, such as "2 versions", and choose. **Details** shows more about it. Without an exporter, this box does not exist, and nothing is missing.

## Where it goes

As soon as something is ticked, the box on the right has three choices:

| Choice | What happens |
| --- | --- |
| `/storage/restore/` and the date | The files come into a new folder, with their paths below `/storage`. So `/storage/documents/taxes/2024.txt` comes back as `/storage/restore/2026-12-22/documents/taxes/2024.txt`. You look at them and move them yourself |
| **Back where they were** | The files go to the places from which they were archived. Their folder must be mounted without `:ro` as long as that takes |
| "Another folder in /storage" | You type the folder. It cannot be inside a folder of a collection, because the next scan would take the files for new ones |

Nothing is ever overwritten on this page. If a file is there already, it stays, and the one from the tape gets another name: `2024.txt.restored`.

### Who owns the files

A restored file gets back the time of its last change, and its owner, group and permissions as they were on the NAS, if **Owner and permissions** in **Settings › Catalog** was on, which it is at first. tapeshelf knows owners as numbers, such as `1000:100`, and a share on another computer may refuse to set them. Then the files belong to the user with whom tapeshelf writes there.

In a restore to where the files were, a folder that is missing is made again, and belongs to the owner of the folder above it. In a restore to another place, this holds:

- New folders are as open as the folder above them. They get its owner and its group, and if the group can write there, it can write in the new folders too. Others can never write. A folder that exists already stays as it is.
- A file that cannot get its owner back can be used by the group of the folder in which it is, in the same way as its owner could use it.
- A file that has its owner back is as private as it was. If only another person of your household could open it, that is still so.

New folders have the time of the restore. tapeshelf does not keep the times of folders, only those of files.

### If you cannot open or delete what came back

Open the log of the job on **Jobs**. "The system did not allow to set this for 3 new folders: group" says that tapeshelf wanted to let you in and was refused. If the log says nothing like this, the folder above does not let you in either. With the numbers of your user and your group, which `id` shows on the NAS, do this there:

1. For what has come back already: `sudo chown -R 1000:100` and the path of the folder. Then it is yours, and you can open, change and delete it.
2. For the next restore: change the folder into which tapeshelf restores, as in step 6 of [Install](../install.md#6-let-it-back-up-the-catalog). New folders follow it.

## Insert the tape

Below the choices you see **Tape needed**, or **Tapes needed**, with each tape, where it is, how much of it is read, and whether there is room for the files. Look at the place now: a tape that is with your family has to be fetched first.

1. Press **Restore · add to queue**. The page **Jobs** opens, with the restore in it.
2. When it is its turn, the job says **Waiting for a tape**, and which one. You also get a notification, if you have set them up. If the tape is in the drive already, the job begins by itself.
3. **Insert the tape** shows in which case the tape is, and what happens with a wrong one: nothing is written to it. Insert the right tape. The job sees it and goes on by itself. <!-- hardware: how long a real drive takes to load a tape until the job goes on -->
4. If the restore needs several tapes, the job ejects the first one when it has read it, and asks for the next. "tape 1 of 2" says where it is. They are read in the order in which the page named them.

If you cannot get the tape now, **Skip, run the next job** lets other jobs use the drive. The restore is not lost, and goes on when its tape is in the drive.

You should then see the job under **Done** on **Jobs**, with what came back and where to, and ✓ verified: each file was compared with its checksum. The page says before how long it will take; that is an estimate. <!-- hardware: how long a real LTO-5 drive takes to find and read one file at the end of a tape, and whether the estimate fits -->

A tape is only read, so a restore cannot damage what is on it, and its write-protect tab may be closed. If something on the tape cannot be read, tapeshelf takes it from another tape that has it. If there is none, the others come back all the same, and the log of the job names the files that did not. The name of the job under **Done** opens its log.

While a file is being restored, its name begins with `.tapeshelf-restore-`. A file with its own name is complete.

## From a damaged tape

A tape that is marked as damaged does not count, but a part of it can often still be read. If nothing else has a file that you want, tapeshelf can try.

1. Tick what you want. A box below **Tape needed** says how many files are only on a damaged tape, and on which.
2. Press the button in that box, such as "Restore from T004…". If other tapes have a part of what you ticked, it is called "Restore all, also from T004…", and **Restore · add to queue** brings back only the rest.
3. Read the question and confirm it. Then go on as in [Insert the tape](#insert-the-tape), with the write-protect tab of the tape closed. For a tape without an end of data, the tab can stay as it is.

You should see the job under **Done**. What could not be read is in its log, and the rest is in the folder that you chose. Each file was compared with its checksum: one that is not right does not come back.

- Nothing is written to the damaged tape, and it stays damaged.
- The files are not safe yet. They count as archived only when they are on another tape. So put them into a folder of a collection, and archive them.
- If the drive cannot open the tape at all, the job ends and says so. [Clean the drive](tapes.md#clean-the-drive) and try once more.
- A tape that is lost, destroyed or replaced cannot be used like that.

If a tape is damaged because [it has no end of data after a power cut](troubleshooting.md#a-tape-without-an-end-of-data), the page says so, and that tapeshelf reads it without LTFS. You do the same as above. What was on the tape at its last proper unmount can come back. What the interrupted job had added cannot, but it usually is still on the NAS.

If you have not marked the tape yet, restore first and mark it afterwards. Then there is no question, and a move takes its files along.

## A folder as it was

This is for collections of the kind Snapshot. Open **Collections**, and press **Open** at the collection. The page with its snapshots opens.

![The page of a Snapshot collection, with its tape, the table of its snapshots and the form Restore as of](screenshots/19-Snapshots.png)

1. Under **Restore as of**, choose the snapshot. **Restore** in the line of a snapshot chooses it too.
2. Under **What**, choose **Everything in the collection** or one of its folders.
3. Press **Show what comes back**. Nothing begins yet. You should see how many files come back, from which tapes and where these are, and the new folder for them, such as `/storage/restore/projects-docs-2026-06-30-020000/`.
4. Press the button below. It says which tape to insert, such as "Restore · insert T009". If the snapshot needs several tapes of its chain, the job asks for one after the other. From here on it is the same as in [Insert the tape](#insert-the-tape).

You get the folder as it was then: a file that has changed since has its old content, a file that was deleted later is there, and one that came later is not. The folder on the NAS stays as it is. What the snapshot had to leave out, because it could not be read at that moment, does not come back, and the page gives its number. If a tape of the chain is lost, the page also says how many files no tape has any more, and the rest comes back. Empty folders and links never come back.

For a smaller folder, for single files, or for another place, follow **Choose single files, or another place for them**.

## What was deleted

You have deleted something in a Snapshot collection, and do not remember its name.

On the page with its snapshots, each line of the table says how many files were new, changed and deleted since the snapshot before. Click the number of deleted files.

![Files, Search, in the past: the files of a collection that were deleted by the next snapshot, two of them ticked](screenshots/50-RestoreAsOf.png)

**Files › Search** opens in the past, and says so in a box above the list. You should see what was deleted, as the snapshot before still has it. Tick it, and go on with [where it goes](#where-it-goes); the button now names the date.

- **As of** goes to another snapshot. Then nothing is selected any more, so that you never get a file from another day than you think.
- **Show** changes between everything that the snapshot had, and only what was new, changed, deleted or replaced.
- **Back to now** leaves the past.

If you do remember the name, search for it as in [Find it by its name](#find-it-by-its-name). The search knows every file that was ever on a tape, in collections of every kind.

## With the API

A script can do the same. Make a token on **Settings › Access & API** that can queue jobs, and put its secret into `TOKEN`.

This looks for a file, also among those that are gone from the NAS:

```sh
NAS=http://nas:8420
TOKEN=ts_...
curl -H "Authorization: Bearer $TOKEN" "$NAS/api/v1/search?include_deleted=true&q=receipt"
```

And this restores a folder of the collection `documents`. The first request only says which tapes that takes, and changes nothing. The second one adds the job.

```sh
WHAT='{"kind": "restore", "folders": [{"collection": "documents", "path": "/storage/documents/taxes"}]}'
curl -H "Authorization: Bearer $TOKEN" -d "$WHAT" "$NAS/api/v1/jobs?dry_run=true"
curl -H "Authorization: Bearer $TOKEN" -d "$WHAT" "$NAS/api/v1/jobs"
```

You should see the job with its number, in `id`, and its tapes. It waits for its tape like any other. If only a damaged tape has the files, the answer says so, and `"allow_damaged_tapes": true` in the request is the confirmation. For single files, for a snapshot, and for what happens with files that are there already, see "How a restore works" and "Worked examples" in [api.md](../api.md#worked-examples).
