# A new drive

After this page you know what happens when you connect a second drive, when the old one breaks, and when you buy a drive of a newer generation, and how to bring your files to newer tapes.

> [!WARNING]
> tapeshelf has never used a real tape drive. These steps were followed with the simulated drives of tapeshelf. Until the runs in [hardware-runs.md](../hardware-runs.md) are done, put only tapes into the drive that may be lost, and do not delete anything because tapeshelf has it on a tape.

The pictures show tapeshelf with made-up data, the household of its demo mode. It has an LTO-5 drive and buys an LTO-7 drive.

| You want to | Go to |
| --- | --- |
| know which drive to buy | [Before you buy](#before-you-buy) |
| use two drives at the same time | [A second drive](#a-second-drive) |
| go on after the old drive has broken | [A drive that breaks](#a-drive-that-breaks) |
| write on newer tapes from now on | [A newer generation](#a-newer-generation) |
| bring old tapes to new ones | [Move your collections](#move-your-collections) |
| know what to do with the old tapes | [The old tapes](#the-old-tapes) |

If you have no drive yet, begin with [First setup](first-setup.md) instead.

## Before you buy

Drives of LTO are made in generations, and each reads only some older tapes. [Which tapes to buy](tapes.md#which-tapes-to-buy) has the table. The important line in it: LTO-8 and newer drives do not read LTO-5 and LTO-6 tapes. <!-- hardware: that a newer drive reads the tapes of the older one, as the data sheets say -->

You can see the plan for a drive that you do not have. Open **Settings › Drives** and press **What if I buy another drive…**. Choose a generation in **New drive**. The page says for each collection what would change, how many blank tapes you would need, and whether the drive reads the tapes that you have. Nothing happens by looking, and the page has nothing to press as long as there is no such drive.

If a drive cannot read your old tapes, the page names them at the top. Keep the old drive then, until everything on them is moved.

## A second drive

Connect the drive to the NAS and switch it on, or [connect the computer that has it](another-computer.md). You do not have to restart tapeshelf, if `compose.yml` has the lines from [Install](../install.md#7-connect-the-tape-drive), step 7. <!-- hardware: that tapeshelf finds a second real drive without a restart -->

**Overview** then says "New drive found". The new drive gets no jobs until you have decided.

![Overview with the message that a new LTO-7 drive was found, next to the LTO-5 drive](screenshots/32-HomeDrive.png)

- **See what changes** opens the plan, if the drive is of a newer generation than your tapes. [A newer generation](#a-newer-generation) goes through it.
- **It replaces the old drive** gives all jobs to the new drive. See [A drive that breaks](#a-drive-that-breaks).
- **Later** hides the message. The drive waits in **Settings › Drives**, with **New**.

For two drives of the same generation, open **Settings › Drives** and press **Keep both drives**.

![Settings, Drives, with the LTO-5 drive that writes and the new LTO-7 drive below it, with the buttons Keep both drives and Use this drive instead](screenshots/28-Drives.png)

You should see a field **Role** on both cards now. The role says which jobs a drive gets:

| Role | What the drive does |
| --- | --- |
| **Write everything** | everything |
| **Write new volumes** | begins new volumes, makes copies and reads |
| **Finish open volumes, copy and read** | adds to the tapes that are open, makes copies and reads. It begins no new volume |
| **Read only** | restores and checks |

Two drives of the same generation both write everything. If one is older, it finishes the open volumes, and the newer one begins the new ones. You can change that; press **Save** after it. A new role counts from the next job on.

What changes with two drives:

- Two jobs run at the same time, if each has its tape. The page **Insert a tape** says which drive to use.
- A [copy of a tape](copies.md#copy-one-tape) goes straight from one drive to the other. You insert both tapes at once, and it takes about half of the time. <!-- hardware: how long a copy between two real drives takes -->

### Check that it reads your tapes

Two drives are never quite the same, and it is better to find that out now than on the day when you need a file. Press **Check the old tapes** on the card of the new drive. The job reads some files of each tape, and you insert the tapes in any order, today or over some weeks. If the drive cannot read one, the card names the tape, and the page **Jobs** says ✕ not all readable at the end. Copy it with the drive that still reads it. <!-- hardware: how long this check takes for each tape, and whether two real drives read the tapes of each other -->

## A drive that breaks

A broken drive loses none of your files: they are on the tapes. If a drive is switched off or broken, its card says that it is not connected, and the jobs wait. tapeshelf cannot know whether you will repair it, so it never gives the jobs to another drive by itself.

1. Take out the tape, if the drive still gives it back.
2. Connect the new drive. A used one is fine, if it reads your tapes and writes tapes that you can still buy.
3. Open **Settings › Drives**. The card of the new drive says which tapes it can write, which ones it can only read, and which open tapes would be closed. Read this first, because a closed tape cannot be opened again.
4. Press **Use this drive instead**. If the old drive still works on a job, the page names the job; pause or cancel it on **Jobs** first.

You should see the jobs that waited for the old drive go on with the new one. A job that was in the middle of a tape asks for that tape, and goes on behind what was read back. The old drive stays in the list with its history. If it is repaired, press **Use this drive instead** on its card.

If a tape is stuck in the broken drive, choose the tape on **Tapes**, press **Mark as lost or damaged…**, and choose **Damaged**. The job then goes on without it. [A tape that is lost or damaged](troubleshooting.md#a-tape-that-is-lost-or-damaged) says what happens with its files.

After that, [check that the new drive reads your tapes](#check-that-it-reads-your-tapes).

## A newer generation

With **See what changes** on **Overview** or in **Settings › Drives**, you open the plan. Its title is such as "Moving to LTO-7". Nothing happens before you press **Apply plan**.

![The plan for a move to LTO-7, with the choice of the drives, what a new tape is like, and what happens with each collection](screenshots/33-DriveChange.png)

1. Under **Which drives you keep**, choose **Keep both drives**, or that the new one replaces the old one. Keep both as long as the old one works: it can fill the tapes that are open, and use up your blank tapes. If you choose the other one, the page lists what you lose with the old drive.
2. Look at **Blank tapes**: it says how many new ones to buy. The old tapes that are left on your shelf still work in the old drive only, or in a drive that is one generation newer.
3. In **Plan per collection**, each collection has a line with what is so now and what comes. Where you can choose, there is a field:

   | Your choice | What it does |
   | --- | --- |
   | "Finish Vol. 3 on LTO-5, then Vol. 4 on LTO-7" | the open tape is filled in the old drive first |
   | "Close Vol. 3 now, Vol. 4 on LTO-7" | the open tape gets nothing more. The rest of it stays unused |
   | "Start Vol. 3 on LTO-7 at 200 GB" | the next tape waits until enough files are there, as before |
   | "Start Vol. 3 on LTO-7 now" | the next tape begins with what is there |
   | "New chain on LTO-7 from Dec 30" | for a [Snapshot](snapshots.md) collection: the next snapshot is a full copy on a new tape |

4. For the tapes that you have, the box at the bottom asks whether to keep them or to merge them onto new ones. Choose **Keep them, remind me later** if you are not sure. You can come back at any time.
5. Press **Apply plan**.

You should see when it was applied, and both drives with their roles in **Settings › Drives**. Jobs in the queue follow the plan, also those that wait for a tape. You can open the plan again and change it; the button is then **Apply the changes**.

## Move your collections

You do not have to move anything as long as a drive reads your old tapes. There are two good reasons: the next drive does not read them any more, or you want fewer tapes. In the example, 8 LTO-5 tapes go on 4 LTO-7 tapes, and each has room for more.

You need the new drive with a role that begins volumes, a drive that reads the old tapes, which can be the same one, and the blank tapes. With one drive, `/staging` also needs room for the largest old tape. The old tapes are only read, so you can stop at any time without losing anything.

1. On the plan, choose "Merge onto LTO-7 now", or the choice below it that keeps the old tapes as a second copy. Press the link **See the new tapes, as designed**.

   ![The page Move collections, with the collections to move and the new tapes with the old volumes on them](screenshots/34-MigratePlan.png)

2. Under **1 · Collections**, untick what you do not want to move. Snapshots are not moved: their next snapshot begins on a new tape anyway, and the old tapes stay as history.
3. Under **Copy from**, choose **Old tapes, drive to drive** with two drives, or **One old tape at a time through /staging** with one.

   If this page says that the move leaves files behind on a tape that is marked as damaged, press **Check now** there and insert that tape first. If the check finds no error, the move takes these files along. Otherwise, copy them yourself, as the page says.

4. Press the button that begins with "Start with". One collection is moved at a time, and it is a job like others. It asks for the old tapes one after the other, and for the new one.

   You should see on the page of the collection how far it is: the copy, then every byte of the new tape read back, then each file compared with the catalog. It takes hours for each old tape. <!-- hardware: how long a move from LTO-5 to a newer generation takes --> Files that wait on the NAS for this collection go on tape after the move.

5. When the title ends with "checked, ready to replace", look at the page.

   ![The page about PS5, which was copied to T012 and checked, with the three old tapes and the button Replace in library](screenshots/35-MigrateVerify.png)

   It says which files could not be read from an old tape, and where they were taken from. If nobody had a file any more, there is a list. For each old tape it says what becomes of it. An old tape stays as copy 2 if the collection wants two copies and has only one; press **change** if you do not want that.

6. Press **Replace in library**.

You should see that restores, checks and new files use the new tape from then on. Nothing was erased, and nothing was written to the old tapes for this. Then start the next collection, today or in a month.

## The old tapes

### The note and the sticker

tapeshelf writes on each old tape what it is now, so that nobody takes it for the current one. It does so by itself when the tape is in a drive that has nothing to do. A drive with the role **Read only** does not do it, so use the other one. Insert the tapes for that now, or press **Mark later**, and it happens at the next check. <!-- hardware: that a real drive writes the name into the chip of an old tape -->

The sticker says the same on the outside. The button that begins with "Print" makes the stickers, on the page **Print labels**.

### Keep them or use them again

- A tape that stays as copy 2 can go to [another place](copies.md#places). It is checked every year like any other.
- A tape that says **Replaced** is not needed any more. Keep it for some months if you have the room: it still has its files.
- To use its cartridge again, choose the tape on **Tapes**, press **Nobody needs it**, and read the question: it says whether files on the tape exist nowhere else. This cannot be undone. Nothing is erased yet. Insert the tape when a job wants a blank one: tapeshelf asks, and [erases it only if you type ERASE](tapes.md#use-a-tape-again).

## What was tried

On 2026-12-22, these steps were followed in a browser on tapeshelf with `TAPESHELF_DEV=1` and simulated drives. An LTO-7 drive was connected next to an LTO-5 drive, and the plan was applied with **Keep both drives**. A collection of 1.8 MB on two small LTO-5 tapes was moved from drive to drive onto one LTO-7 tape, checked, and replaced in the library. One old tape was then marked as destroyed, and inserted for a job that wanted a blank tape: tapeshelf asked for ERASE. The button **Nobody needs it** is from the day after. In a second installation, the LTO-5 drive was switched off while it wrote, and the job went on in an LTO-6 drive after **Use this drive instead**. **Check the old tapes** was started there. The numbers and tapes in the pictures are those of the demo mode. Not tried:

| What | Why |
| --- | --- |
| real drives and real tapes | none was there. The sentences that depend on one have a mark in the source of this page |
| a move with one drive, through `/staging` | the tests of tapeshelf do it with simulated tapes |
| writing the note on an old tape, and the PDF with its stickers | only the page that offers them was seen |
| giving up an old tape with **Nobody needs it** | the tests of tapeshelf do it with simulated tapes, and then erase the tape for a job |
| finishing the check of the old tapes | it was cancelled while it asked for the first tape |
| a tape that is stuck | a simulated drive always gives its tape back |
