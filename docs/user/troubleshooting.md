# When something goes wrong

After this page you know what to do when a job stops, when a tape is lost or broken, when the catalog is gone, and when tapeshelf does not find the drive.

The pictures show tapeshelf with made-up data, the household of its demo mode.

| What has happened | Go to |
| --- | --- |
| a job has stopped, or you got a message about a problem | [The page Problems](#the-page-problems) |
| the power has failed while a tape was written | [After a power cut](#after-a-power-cut) |
| a tape is gone, broken or thrown away | [A tape that is lost or damaged](#a-tape-that-is-lost-or-damaged) |
| the folder `data` of tapeshelf is lost | [The catalog is lost](#the-catalog-is-lost) |
| there is no drive in tapeshelf | [The drive is not found](#the-drive-is-not-found) |
| the drive is broken | [A drive that breaks](new-drive.md#a-drive-that-breaks) |
| the computer with the drive does not connect | [If it does not connect](another-computer.md#if-it-does-not-connect) |
| tapeshelf says that a tape belongs to somebody else | [A tape of another program](#a-tape-of-another-program) |
| tapeshelf does not start, or its page does not open | [Install](../install.md#if-something-does-not-work) has a table |

## Before you do anything

Three things are true for every problem on this page:

- tapeshelf never deletes a file on your NAS.
- A file counts as archived only after it was read back from the tape. What a stopped job had not read back yet is still on the NAS, and is written again.
- A tape with data is erased only if you type ERASE.

So you have time. Do not erase or throw away a tape because of an error, and do not buy a new one before you have read what the page says.

## The page Problems

If a job cannot go on without you, it stops at a safe place. **Jobs** and **Overview** say how many problems there are. Press **Look at them**, or open the link in the message on your phone. Messages about problems that are still open come again every morning.

![The page Problems, with a card for each problem: what has happened, what is safe, and the buttons with what you can do](screenshots/24-Problems.png)

Each card says what has happened, what is safe, and has a button for each thing that you can do. An answer counts once. When a problem is solved, its card goes away by itself.

### The power, and the drive

| The card says | What it means, and what you do |
| --- | --- |
| **Stopped by a power cut** | The computer went off while a tape was written. Press **Continue**, and insert the tape if the job asks for it. tapeshelf looks at the end of the tape and goes on from there. With **Later**, the job stays on **Jobs** until you press **Resume**. [After a power cut](#after-a-power-cut) says what can follow <!-- hardware: what a power cut during an index or an unmount leaves on a real tape --> |
| "T011 has no end of data" | The power of the drive has failed while this tape was written, and LTFS cannot open it any more. tapeshelf can still read it. Do not repair it. [A tape without an end of data](#a-tape-without-an-end-of-data) has the steps |
| **The drive was gone several times** | The drive has disappeared three times at the same place. Look at its cable and its power, and at the log. Then press **Continue** <!-- hardware: what a loose cable or a drive that is switched off looks like to tapeshelf --> |
| **LTFS ended several times** | LTFS, the program that works with the tape, ended three times at the same place before it was done. The drive is probably fine. Look at whether the memory of the computer with the drive is full, and at the log of tapeshelf there. Then press **Continue** |
| **The drive was gone, and LTFS ended** | Both have happened, three times in all. Look at everything that the two lines above name, and press **Continue** |
| **The drive asks for cleaning** | Nothing is lost, and jobs go on. [Clean the drive](tapes.md#clean-the-drive) when you have a cartridge <!-- hardware: that a real drive asks for cleaning in a way that tapeshelf sees --> |

If the drive is gone only once, or for a short time, there is no question: the job says that it waits for the drive, and goes on when it is back.

### After a power cut

> [!WARNING]
> Never repair the tape yourself, not with `ltfsck --deep-recovery` and not with any other program, and write nothing to it. That has made tapes unreadable which could still be read before.

1. Switch on the drive, and then the NAS. Leave the tape in the drive. The drive can need some minutes until it is ready.
2. Open **Problems** and **Jobs**. One of these has happened:

| What you see | What it means, and what you do |
| --- | --- |
| **Stopped by a power cut**, and after **Continue** the job goes on with the same tape | The tape is fine. tapeshelf first looks for the end of what is on it. That can take some minutes, and at worst as long as reading the whole tape. Let it work <!-- hardware: how long LTFS takes to find the end of a nearly full tape after an interruption --> |
| "T011 has no end of data", or only a job that asks for a blank tape and says so about T011 | The drive marks the end of the data on a tape, and this mark is missing now. Go on with [the next part](#a-tape-without-an-end-of-data) |
| the same, and the log of the job says that the drive cannot tell whether the end of the data is there | Some drives cannot say it. The tape may be fine, but tapeshelf does not risk it. Do the same as in the line above |

If the power fails while no tape is written, the jobs go on by themselves.

A small UPS, which is a battery for the drive and the NAS, spares you all of this.

### A tape without an end of data

Nothing on this tape counts as archived any more, and no check can change that. But tapeshelf can still read what was on it when it was last unmounted properly, and everything that ever counted was there by then. <!-- hardware: that the files of a closed session come back from such a tape through tapeshelf -->

1. Take the tape out, put it back into its case, and keep it. If it is still in the drive, press **Eject now**. Do not repair it.
2. Insert a blank tape when the job asks for it. The job writes everything again that is on the NAS and on no other tape. You do not have to start anything for that.
3. Look at the card. It says how many files of the old tape are on the NAS, how many are on another tape, and how many exist nowhere else. **See the files** has a list.
4. If some exist nowhere else, press the button that begins with "Restore", or **Choose what to restore**. Take **Back where they were**, so that the files are in a folder of a collection again and go on another tape. Then go on as in [From a damaged tape](restore.md#from-a-damaged-tape).

The card goes away by itself when nothing is only on this tape any more.

The restore reads the tape without LTFS, and compares each file with its checksum. Most of the time goes into reading and winding: a full LTO-5 tape takes about 3 hours. <!-- hardware: how long a restore from a tape without an end of data takes -->

What the interrupted job had written does not come back from this tape, but it is still on the NAS, unless you have deleted it since. If the power fails just while the tape is unmounted, one of the two lists of files on it can be lost, and tapeshelf takes the other one. If it says that it cannot read the tape at all, it has found no list that it can trust. Keep the tape, and do not repair it either.

On **Tapes**, the tape is **Damaged**. If nothing on it had ever counted, it is **Retired** and there is no card, because nothing is lost. You can [use the cartridge again](tapes.md#use-a-tape-again) then.

### A tape

| The card says | What it means, and what you do |
| --- | --- |
| "Write error on T011" | The drive could not go on writing. The tape is closed, and gets a check before anything relies on it. What was read back counts. Press **Insert a blank tape**, and the rest goes there. If this happens with more than one tape, press **Clean the drive first** <!-- hardware: how a real drive reports a write error --> |
| "T011 does not keep what is written to it" | What was read back is not what was written, two times. Do the same as for a write error |
| "LTFS can't read T011" | The tape is the right one, but cannot be opened. Nothing on it was changed. Press **Clean the drive first** if the drive was not cleaned for a long time, or **Try again**. If that does not help, press the button that begins with "Go on without". The job takes another tape, and this one waits for a check <!-- hardware: which errors a worn tape or a dirty drive gives with LTFS --> |
| "Nothing that waits fits on T011" | The next item is larger than the room on this tape. Press **Insert a blank tape** |
| "T011 has files that exist nowhere else" or "T011 may have files that exist nowhere else" | A job is about to add files to this tape, and the tape has the only copy of others. A power cut meanwhile could take that copy away. Press **Add to this tape** or **Use a blank tape**. [Before a job adds to the only copy](tapes.md#before-a-job-adds-to-the-only-copy) says what each one means |
| "T001 failed its check" | Some files on the tape cannot be read any more. The card says how many, and whether they exist somewhere else. [The yearly check](tapes.md#the-yearly-check) says what the buttons do, and [Rebuild a tape](#rebuild-a-tape) goes on from there |

### A folder on the NAS

| The card says | What it means, and what you do |
| --- | --- |
| **A folder can't be reached** | Usually a network share that is not mounted. Bring it back, and press **Try now**. tapeshelf also tries by itself, every 15 minutes for 6 hours. **Finish without them, add them later** ends the job with what it has |
| **A folder is empty, and not everything from it is on tape** or **A folder is gone, and not everything from it is on tape** | tapeshelf cannot know whether you have deleted the files or a disk is missing. Look at the folder on the NAS. If the files should be there, bring the disk or the share back and press **Look again**. If you have deleted them on purpose, press **I deleted them** |
| **A folder could not be scanned** or **A folder has changed during the scan** | The card says why. Its files stay in the catalog as they are. If a share did not answer, the scan has tried it twice. Press **Look again** when the reason is gone. Only a folder of a collection, or one above it, gets this card. One in no collection is listed on **Collections**, under [Not in a collection](collections.md#what-is-left-out) |
| **Files of the recovered catalog are not on the NAS** | This comes after [the catalog came back from the tapes](#without-a-backup). If the files are lost, [restore them](restore.md). If the folder is not mounted yet, mount it and press **Look again** |
| "The command before the snapshot of Projects & docs has failed" | No snapshot was taken. **Show its output** has the last lines of the command. Correct it, and press **Run it again** |

A job that has failed for good is not here, because there is nothing to answer. It is on **Jobs** under **Done**. Click its name to see why.

## A tape that is lost or damaged

Do not buy anything yet. Choose the tape on **Tapes** and press **Mark as lost or damaged…**. The page first says what is still safe without the tape: how many of its files are on your NAS with the same content, how many are on another tape, and how many exist nowhere else. It has a list of those.

![The page about T005, with the number of files that exist nowhere else, the choice of what has happened, and where the files still are](screenshots/25-TapeLost.png)

1. Choose what has happened:

   | Choose | If | Can you take it back? |
   | --- | --- | --- |
   | **Lost** | you cannot find it | yes. Choose it on **Tapes** and press **Mark it as found** |
   | **Damaged** | it fell, got wet, or has a cracked case. Do not throw it away: some of it may still be read. If the page says that nothing makes a new tape in its place, [restore first what only it has](tapes.md#a-tape-that-may-have-more-files) | only with a check that reads the whole tape without an error |
   | **Destroyed or thrown away** | it will never come back | no |

2. Press one of the buttons below. "Only mark as lost" does that and nothing else. "Mark lost and rebuild" also opens the plan for a new tape.

The tape does not count any more. A restore reads it only if you have chosen **Damaged**, and [asks before it does](restore.md#from-a-damaged-tape). Nothing is deleted from the catalog. Files that are on your NAS and on no other tape wait for a tape again.

If the collection keeps 2 copies and the other tape is complete, you have nothing more to do than to insert a blank tape: tapeshelf adds a job for a new second copy by itself. The new tape has the next free number, such as T012, and not the one of the old tape.

If you need the files now and not a new tape, [Find and restore](restore.md) takes them from the copy that is left.

If a job needs the tape, the page says which one. Cancel that job first, or wait until it is done. If the job only waits for the tape, you can mark it, and the job goes on without it.

### Rebuild a tape

To rebuild a tape means to make a new one with the same files, from every place that still has them. The plan opens with "Mark lost and rebuild", or with **Rebuild the tape** on **Problems**. Nothing is written before you press **Rebuild now**.

![The plan to rebuild T001, with the files that come from the old tape, from the NAS and from the copy at Family house, and what the new tape needs](screenshots/26-Rebuild.png)

1. Look where the files come from: first what the old tape still gives, then your NAS, then another tape. If nothing has a file any more, the plan says so.
2. Look at **New tape**. It has the number that the tape gets, whether you have a blank one, and about how long it all takes. <!-- hardware: how long a rebuild of a full tape takes --> `/staging` needs as much room as the whole tape, also with two drives. If there is not enough, the page says how much is missing.
3. Press **Rebuild now**. If the other copy is in another house and has files that nothing else has, there is also a button such as "Wait for T101". With that one, the job waits until you have brought the tape. With **Rebuild now**, the new tape gets these files later, when that tape is in the drive some day.
4. Insert the tapes that the job asks for: the old one, if you still have it, then a copy if it is needed, and then a blank one.

Every file is compared with the catalog before it goes on the new tape, and the new tape is read back. You should then see the old tape as **Replaced**, and the new one with the same volume. Keep the old tape until that is so.

If files are missing on the new tape because nothing had them, its page says how many, and has a list. They stay in the catalog. The day on which another tape has them, a job adds them by itself.

If this page has no plan but says "Nobody knows everything that is on T001", the catalog knows no file of this tape, so there is nothing to rebuild yet. Press **Add a check to the queue** there and insert it. The check reads its files and adds them to the catalog, also if the tape stays marked as damaged. After that, the page has the plan.

> [!NOTE]
> A tape of a **Snapshot** collection is not rebuilt. This is on purpose: the next snapshot puts all of today's folders on a new tape. The page says which snapshots other tapes still have, and which ones on later tapes lack files without this one. It offers **Take a snapshot now**. [Snapshots](snapshots.md#if-a-tape-is-lost-or-damaged) says more.
>
> An older copy, which stays beside a newer tape after a move, is not rebuilt either. The page says how many files only this tape has. [Restore them](tapes.md#a-tape-that-may-have-more-files) before you mark the tape as damaged. After that it still works, but [with a question](restore.md#from-a-damaged-tape), and only as far as the tape can be read.

### If a lost tape turns up

Choose it on **Tapes** and press **Mark it as found**. It counts again, as long as no new tape is complete in its place. If a job is making a new one, the page says so, and you can cancel that job.

If there is a new tape already, the old one is a spare and says **Replaced**. You can put it into a drawer, or press **I still have this tape** on **Tapes**. If tapeshelf can use it, that page has a button such as "Keep T002 as copy 2". Let tapeshelf [check it](tapes.md#the-yearly-check) then, because nobody knows what has happened to it. If the tape was marked as damaged before, the button says "Keep T002 as damaged", and the tape counts only after a check that reads all of it.

## The catalog is lost

The catalog is the list of everything that is on your tapes. It is in the folder `data` of tapeshelf. If the disk with it breaks, your files are still on the tapes, and the list comes back.

### With a backup

tapeshelf backs the catalog up every night and after each tape, if you have set that up in [Install](../install.md#6-let-it-back-up-the-catalog), step 6. [Restore the catalog from a backup](../install.md#restore-the-catalog-from-a-backup) has the commands. It takes some minutes, and is the best way: everything comes back but the API tokens.

If a tape was written after the backup, do step 5 there before you let tapeshelf write anything: insert the tape, open `/recovery` in your browser, and press **Read this tape**. The page then says what is new in the catalog, or why the tape was not added.

### Without a backup

Every tape has a copy of the whole catalog from the day on which it was written. So one tape brings back almost everything, and the newest one all of it. Tapes are only read for this.

1. Start tapeshelf with an empty folder `data`, and with your folders at the same places as before, if you still have them. If the files on the NAS are lost too, that is no problem.
   If the drive is in another computer, the page Drive shows that computer with **Wants to connect**, because the new catalog does not know its token. Press **Accept this computer** after you have compared the code, as in [Accept a computer that has a token](another-computer.md#accept-a-computer-that-has-a-token). It connects by itself within about a minute.
2. Insert a tape. The one that was written last is the best, but any other works. Within a minute, tapeshelf opens the page **Rebuild your catalog from tapes**. If you are in the setup, the button **Rebuild catalog →** on the page Drive leads there. <!-- hardware: how long a real drive takes until the page has the tape -->

   ![The page Rebuild your catalog from tapes, with the four steps, the tapes in the catalog, and which ones may have something newer](screenshots/27-RebuildCatalog.png)

3. Press **Read this tape**. Reading the copy is short, but winding the tape is not. <!-- hardware: how long it takes to read the catalog from a full tape -->
4. The page now has a list of your tapes. If one of them may have something newer, it asks for it. Insert it and press the button that begins with "I inserted". If you do not have it here, press the one that begins with "Skip". On any later day, choose the tape on **Tapes** and press **Add a check to the queue**.
5. When no tape is asked for any more, tapeshelf starts again by itself, with your catalog. It then compares the catalog with the files on the NAS. You do not have to wait for that.
6. Go through **Check the settings**. The addresses for messages, the commands before a snapshot and the API tokens are on no tape, because a tape can come into other hands. Set them again. The sign-in does not come from the tapes either: it is as this installation has it. If the page says **not set** beside **Sign-in**, everybody who can open tapeshelf can do everything, so [set it](../install.md#sign-in-through-a-reverse-proxy).
7. Press **Finish**. Nothing is written to a tape by itself before that.

You should see your collections on **Overview** and your tapes on **Tapes**, and [Find and restore](restore.md) finds your files again.

If you have a tape that is not in the list, read it too: it was begun after the copy was made. Do that before anything new is written, because a new tape would get its number.

If the page says **not added** or **another tapeshelf** about a tape, it also says why. [Install](../install.md#a-tape-that-is-not-added) says what you can do in each case. Do not erase the tape: its files can be read without tapeshelf.

**Start fresh instead** makes an empty catalog. Then tapeshelf knows none of your tapes, and new ones get the same numbers as the old ones. Do this only if no tape can be read.

If you do not want to install tapeshelf again, [read the tapes without it](without-tapeshelf.md).

## The drive is not found

**Drives** says **No drive is connected**, or the first page of the setup says **No tape drive found**. Go through these in their order:

1. Is the drive on, and is its cable in? Some computers see a drive only if it was on before they were started. <!-- hardware: whether the NAS finds a drive that is switched on later -->
2. Does Linux see it? `ls /dev/sg* /dev/nst*` on the NAS must show both kinds. If not, load the driver with `sudo modprobe -a sg st`, and restart the container. [Install](../install.md#1-look-at-the-nas), step 1, says how to make that last after a restart of the NAS.
3. May the container open it? Compare your `compose.yml` with the lines on **Drives**, under **New drives without a restart**. **Copy** takes them all. Then run `docker compose up -d`.
4. What does the log say? `docker compose logs --tail 50` has a line for a drive that is left out, with the reason.

If the drive is there, but says **Cannot be used**, no setting changes that. The page says why: it is older than LTO-5, for example, or LTFS has no support for it.

If the drive was there yesterday, and its card now says that it is not connected, only step 1 matters. tapeshelf knows it by its serial number, so it may be at another port.

You do not need a drive to look for files, to see your photos or to change settings. Jobs wait until it is back.

## A tape of another program

If you insert a tape that is not in your catalog, tapeshelf writes nothing to it. If a job needs a blank tape, **Overview** says that the job waits for your decision, and the job shows what is on this tape and asks. [Use a tape again](tapes.md#use-a-tape-again) goes through it.

| The question says | What it means, and what you do |
| --- | --- |
| **That tape is not in your catalog, and it is not blank.** | Something else has written it, such as `tar` or a backup program, or you with LTFS. If you do not know what it is, press **Eject now** and look at it with that program |
| **tapeshelf has written that tape, but it is not in your catalog.** | tapeshelf has written it, but not this one. If you have two installations, it belongs to the other one. If you have lost a catalog at some time, do not erase it: [the catalog can come back from it](#without-a-backup). If you have restored a backup and wrote the tape after it, press **Read this tape**: the page that opens adds its files to your catalog |
| **You have given it up, so it can be used again.** | You have marked it as destroyed, or pressed **Nobody needs it** on **Tapes**. The question says which tape it was, and how many of its files exist nowhere else |

A tape of your own that is lost, damaged or replaced is never offered for erasing. For a replaced one, [say first that nobody needs it](tapes.md#use-a-tape-again). If tapeshelf does not want to use a tape that you think is empty, that is the reason, or the tape is one that [this drive cannot write](tapes.md#which-tapes-to-buy).
