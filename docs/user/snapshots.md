# Snapshots

After this page you can keep a folder in which you work as it looked every few months, and you know what such a snapshot can do for you and what it cannot. It is about collections of the kind Snapshot. [Collections](collections.md) explains the other kinds, and how to make a collection.

The pictures show tapeshelf with made-up data, the household of its demo mode.

## What a snapshot is

A snapshot is the state of all folders of the collection at one moment: which files there were, where, and with what content. If you change a text later, the snapshot still has the old one. If you delete a file, the snapshots before that still have it.

A snapshot is not your daily backup. What you write today and delete tomorrow is in no snapshot. If your disk breaks, the last snapshot may be months old. Files that you change every day also need a backup every day, on a disk or in the cloud. Snapshots on tape are for what such a backup does not keep: how it was last year.

Take Snapshot for documents, projects and other folders that change. Take Archive for large things that only arrive, such as films.

## The first snapshot

1. Make a collection of the kind Snapshot, as [Collections](collections.md#a-new-collection) says. You need only a name and the folders.
2. Press **Scan now** on **Collections**, or wait for the scan of the next night.
3. The first snapshot begins by itself when a blank tape is there, after you have started the first tape of tapeshelf. If you do not want to wait, press **Open** on the card of the collection, and then **Take a snapshot now**.

You should see **A snapshot is on its way**. Before it writes, the job scans the folders once more, so the snapshot has what is there at that moment. If the job needs a tape, **Insert the tape** says which one. The snapshot appears on the page when it was written and read back, and not before.

The first snapshot is a full copy of the folders.

## What you see

**Open** on the card leads to the page of the collection.

![The page of a Snapshot collection, with three snapshots on the tape T009, the table with what each one changed, and the form Restore as of](screenshots/19-Snapshots.png)

You should see the tape with its snapshots, and how full it is. The table has a line for each snapshot:

| Column | What it says |
| --- | --- |
| **Kind** | **Full** for a full copy, **Changes** for one that has added only what was new |
| **Written** | how much went on the tape |
| **Changed** and **Deleted** | how many files were changed, new or deleted since the snapshot before. A file that was moved counts as deleted at its old place and as new at the other one |
| **Folder state** | how many files the folders had |

Each number of files is a link to these files.

## The chain

The snapshots belong together, as a chain. The first one is a full copy, and each later one adds only the content that the chain does not have. A file that was only moved or renamed is not written again. So a snapshot of a large folder is small if little has changed.

At first, a chain is never on two tapes. If the next snapshot does not fit any more, a new tape begins with a full copy, and the old one is kept. To get back any day, you need one tape. You can [let a chain take more tapes](#how-many-tapes-a-chain-may-take). The page says how many more snapshots about as large as the last ones fit.

A chain on several tapes has a bar for each tape. In the table, the snapshots stand below the tape on which they are, with the other tapes that they need: "also needs T009". The box **If one tape is lost** says for each tape how many snapshots would be gone or lack files.

The other side of it: if the only tape of a chain breaks, all its snapshots are gone. Your files are still on the NAS as they are today. If the old states matter to you, keep [a second copy](#a-second-copy).

## When the next one is taken

- By itself: every 1, 3 or 6 months, at 02:00, on the same day of the month as the last one. At first it is every 3 months. The page shows the date next to **Next**, and **Jobs** has the snapshot in its queue, as "scheduled".
- With the button: **Take a snapshot now** here, or **Snapshot now** on **Overview** and on the card on **Collections**. Do that before you clean up a folder or change much in it. The next date then counts from this one.

The snapshot needs the tape on which the last one is, as long as there is room. If that tape is in the drive, everything is done in the morning. If not, tapeshelf asks you for it, in the morning and not at night. <!-- hardware: that a snapshot at night begins with a tape that has been in a real drive for weeks -->

If the NAS was off on that night, the snapshot is taken when it is on again. If you cancel a snapshot, or take it out of the queue, it is skipped, and the page says **One snapshot was skipped**. The next one comes at its date.

If a folder is empty or its share is not mounted, the job waits, up to 6 hours, and does not take the files for deleted.

## Files that are open

A file that changes while it is read is left out, because neither its old nor its new content would be right. The page says how many files a snapshot is without, and the next one has them again.

A database changes all the time. Let a command write it into a file first: **Command before each snapshot** in the settings, such as `forgejo dump`. The command runs as root in the container of tapeshelf, so the program must be there. If it fails, the job stops before it touches a tape. Whoever may change collections can set this command; [Install](../install.md#tokens-for-scripts) says what that means for tokens.

## A second copy

1. Press **Change** in the box **Settings** on the page of the collection.
2. Under **Copies**, choose "2 copies", and where copy 2 belongs. Press **Save**.
3. Press **Take a snapshot now**, or wait for the next date. The second copy begins with the next snapshot, and not before.

As soon as the snapshot is on the first tape, it counts, and you should see **The last snapshot goes on a second tape**. The job for it asks for another tape. It waits as long as you like, and other jobs can use the drive meanwhile. But do not wait for weeks: both tapes are written from the NAS, and a file that you change before the second one is written is missing there. The page says how many these are.

Afterwards, the page has two chains, the second with "copy 2" beside it. Each is on tapes of its own, and either one is enough to get a snapshot back.

- The second tape gets only the newest snapshot at that time. Older ones stay on one tape, and the page says which: **Some snapshots are on one tape only**.
- If you keep the second tape at another place, bring it home for the next snapshot, and take it back afterwards.

## The settings

**Change** on the page of the collection opens them.

| Field | Choices |
| --- | --- |
| **Take a snapshot** | every month, every 3 months or every 6 months |
| **Each snapshot has** | **Only what changed**, or **Everything**: a full copy each time, which fills the tape faster |
| **Command before each snapshot** | one line, or empty for none |
| **A chain may take** | 1 to 32 tapes; see below |
| **Copies** | 1 or 2 |

You cannot leave out single items of a Snapshot collection. To keep a folder out of it, [leave the folder out](collections.md#what-is-left-out), or give it to another collection.

### How many tapes a chain may take

If your folders fill most of a tape, nearly every snapshot needs a new tape with a full copy. Let a chain take 2 tapes then: when the first one is full, the next tape gets only what changed.

The other side of it: later snapshots need the earlier tapes too. If one tape is lost, more snapshots lack files. The table below the number says both for 1, 2 and 3 tapes, with the size of your folders:

| Column | What it says |
| --- | --- |
| **New full copy** | how often everything is written again |
| **One lost tape damages** | how many snapshots can lack files if one tape of the chain is lost |

Before the first snapshots, nobody knows how much changes. The table has **Room for changes** then. When you type another number, the page also says what the next snapshot does. Nothing counts until you press **Save**. If the number is lower than the tapes that the chain has, the next snapshot begins a new chain with a full copy. What is on tape stays as it is.

## If a tape is lost or damaged

Nothing makes this tape again. **Take a snapshot now** puts today's folders on a new tape, as a full copy. If you keep 2 copies, the other tape still has its snapshots.

If the chain is on several tapes, open the tape on **Tapes** and press **Mark as lost or damaged…**. Nothing is marked yet. The page says what each snapshot of the chain is without this tape:

- "Whole": you get it back from the other tapes.
- "Lack files": you get back the rest of it. Without the first tape of a chain, most of the files are missing, because what never changed is only there.
- "Gone": nothing of it is left.

As soon as you mark the tape, the chain ends, and the next snapshot is a full copy on a new tape. Keep the other tapes of the chain, because the older snapshots need them. If you find the tape again and mark it as found, everything is as it was.

If a tape has failed its check but still counts, restore what you need from it before you mark it as damaged. If it is marked already, you can [restore from it all the same](restore.md#from-a-damaged-tape), as far as it can be read.

## Get something back

- [A folder as it was](restore.md#a-folder-as-it-was) on the day of a snapshot, with the form **Restore as of** on this page.
- [What was deleted](restore.md#what-was-deleted), if you do not know the name any more.
