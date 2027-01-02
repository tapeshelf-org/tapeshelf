# Writing and checking tapes

After this page you know which tapes to buy, what tapeshelf does with a blank one, what to insert when it asks, and how it finds out that a tape has gone bad. [Collections](collections.md) decide what goes on tape and when. This page is about the tapes, the drive and the pages **Jobs** and **Tapes**.

The pictures show tapeshelf with made-up data, the household of its demo mode.

| You want to | Go to |
| --- | --- |
| buy tapes | [Which tapes to buy](#which-tapes-to-buy) |
| know what becomes of a blank tape | [Blank tapes and their numbers](#blank-tapes-and-their-numbers) |
| follow a job | [What a job does](#what-a-job-does) |
| change what comes first | [The queue](#the-queue) |
| know what to do when tapeshelf asks for a tape | [Insert a tape](#insert-a-tape) |
| use a tape that has data on it | [Use a tape again](#use-a-tape-again) |
| know why a job asks whether it may add to a tape | [Before a job adds to the only copy](#before-a-job-adds-to-the-only-copy) |
| know what happens when a tape is full | [A full tape](#a-full-tape) |
| help a drive that stops all the time | [Slow folders](#slow-folders) |
| know that a tape can still be read | [The yearly check](#the-yearly-check) |
| clean the drive | [Clean the drive](#clean-the-drive) |
| understand a word in the list of tapes | [The states of a tape](#the-states-of-a-tape) |

## Which tapes to buy

A drive can use only some generations of tape. The page **Drive** of the [first setup](first-setup.md#1-the-drive) says it for your drive, under **What this drive can do**, and later **Drives** does, under **Which tapes each drive can use**.

| Your drive | Buy | It says on the box | The drive also reads |
| --- | --- | --- | --- |
| LTO-5 | LTO-5 | 1.5 TB | |
| LTO-6 | LTO-6 | 2.5 TB | LTO-5 |
| LTO-7 | LTO-7 | 6 TB | LTO-5, LTO-6 |
| LTO-8 | LTO-8 | 12 TB | LTO-7 |
| LTO-9 | LTO-9 | 18 TB | LTO-8 |
| LTO-10 | LTO-10 | 30 or 40 TB | |

The table is from the data sheets of the makers. <!-- hardware: how much an LTO-5 tape really holds with LTFS, and that the drive reads and writes what the table says --> A little less than the number on the box is left for your files. The larger number that is also there, such as 3 TB, counts on compression, and photos, films and games hardly get smaller. LTO-6 to LTO-9 drives can write tapes of the generation before, too.

- Buy normal tapes that can be written again. tapeshelf refuses tapes of the kind WORM, which can be written only once, and tapes of LTO-4 and older.
- Buy one cleaning cartridge, "LTO Universal". It is no tape for data, and you need it [seldom](#clean-the-drive).
- You need no tape with a barcode label. The number of a tape comes from tapeshelf, and [you print it yourself](copies.md#labels).
- **Overview** says how many tapes you need, and how many to buy, in the box **Blank tapes**.

A new LTO-9 tape is measured by the drive when it goes in for the first time. That usually takes 40 minutes and can take two hours. <!-- hardware: how long an LTO-9 drive calibrates a new tape; the numbers are from the maker --> tapeshelf says **Calibrating a new tape**. Leave the tape in and the drive on.

## Blank tapes and their numbers

Open **Tapes**. At the top is **Blank tapes you have**. Type the number, or press − and +. Below it is what they are planned for, and how many to buy. **Jobs** has the same box. tapeshelf takes off each one that it writes to, so you change the number only when you buy some. As long as nobody has counted them, tapeshelf cannot say how many to buy.

![The page Tapes with eleven tapes, their volumes, copies and places, and the details of T007 on the right](screenshots/12-TapesSimple.png)

A blank tape has no number. It gets one when a job is queued for it, such as T007, and from then on the pages say "it becomes T007". You do not choose a tape: take any blank one, insert it, and stick the label with this number on it. If you want to have labels first, [print some in advance](copies.md#print-them).

A number is never used for two tapes. Second copies have numbers of their own: T107 is copy 2 of T007, for example. **Settings › Catalog & previews** has the letter, the digits and the way in which copies are counted, under **Tape numbers**. A change there counts only for new tapes.

You should see your tapes in the list as soon as they are written. Click one to see on the right what is on it, how many copies there are, and when it was last read back.

## What a job does

Everything that needs the drive is a job. tapeshelf adds most of them by itself; [When a tape starts](collections.md#when-a-tape-starts) says when. The very first one you start yourself.

Open **Jobs**. The job at the top is the one that has the drive.

![The page Jobs, with a job that writes to T008, the queue, what is not queued yet, and the jobs that are done](screenshots/13-JobsSimple.png)

The largest text says how far the tape is and about how long it still takes. If your files come more slowly than the drive writes, tapeshelf collects some of them first. The drive then **Waits on purpose**, and the job says **Collecting files** and about when the tape starts.

![The page Jobs, with a job that collects files: the tape starts in about 9 minutes, and a mark on the bar shows where](screenshots/demo-long-chain-jobs.png)

The upper bar is what has been collected, and the mark on it is where the tape starts. The lower bar is what is on the tape. It can stay at 0 for a long time, and nothing is wrong. In the first minute there is no mark yet, because nobody knows how fast the files come.

If the job says that nothing has arrived for some time, the NAS does not answer. The job goes on by itself when it is back. After two minutes, **Problems** says which folder it is.

A job that writes goes through these steps:

| Step | What happens |
| --- | --- |
| **Plan** | tapeshelf decides which items go on this tape |
| **Format the tape** | only with a blank tape: it gets its name and its number |
| "Write to T008" | your files are copied to the tape. The page shows how much is done, how fast, and about how long it still takes |
| **Read back and compare sha256** | each new file is read from the tape again and compared with what was read from the NAS |
| **Update catalog and /_tapeshelf/** | the tape gets a list of its files, a copy of the catalog and a text that says how to read it [without tapeshelf](without-tapeshelf.md) |

A collection with an exporter has one step more, in which the exporter is asked what the files are.

A file counts as archived only after it was read back. So a job takes about twice as long as writing alone. <!-- hardware: how long writing and reading back take for a full LTO-5 tape --> A file that changes while it is written is written once more at the end.

Do not delete files from the NAS before their job says ✓ verified, and better not before there is [a second copy](copies.md) of them. If the tape has been on the shelf for a long time, [check it](#the-yearly-check) first.

When the job is done, you should see it under **Done** with ✓ verified. Click its name to see what happened. The tape stays in the drive until the next job needs another one, or until you press **Eject now** on **Overview**, on **Jobs** or on **Drives**. Under **When no job needs the tape** on **Drives**, you can let tapeshelf eject it after a while.

- **Pause after this file** stops the job until you press **Resume**. It keeps the drive.
- **Cancel job** ends it. What was read back stays on the tape and counts. The rest waits, and no new job starts for it until much more has piled up: press **Add to queue** under **Not queued yet** if you want one sooner.
- You can restart tapeshelf at any time. The job goes on by itself. Let it stop in the usual way, because LTFS still has to unmount the tape, which can take some minutes.
- A power cut is different. If the drive loses its power while it writes, the tape can be unreadable for LTFS afterwards. The job then goes on with a blank tape, and tapeshelf can still read the old one. [After a power cut](troubleshooting.md#after-a-power-cut) says what to do, and above all what not to do. <!-- hardware: how often a cut leaves a tape without its end, also during an index or an unmount -->

## The queue

One drive does one job at a time. The others are under **Queue**, in the order in which they run. Each says which tape it will need, and about when.

- ↑ and ↓ move a job. **Remove** takes it out.
- **Run now** is there for a job with a date, such as a snapshot.
- **Not queued yet** has what waits without a job, each with its reason: not enough files yet, no blank tape, or a check that is due. **Start now anyway** and **Add to queue** put it at the end of the queue.

If the next job can use the tape that is in the drive, it begins by itself. If it needs another one, it ejects the tape of the job before, and waits for you.

## Insert a tape

When a job needs a tape, it says **Waiting for a tape** on **Jobs** and on **Overview**. You also get a message on your phone, if you have [set that up](../install.md#8-notifications-if-you-want-them). Press **Insert the tape**. The page is made for a phone, so you can take it with you to the drive. Its title follows the job: **Insert a tape** while the job needs one, and **Decide about this tape** when the tape in the drive has data on it.

![The page Insert a tape, on which a job waits for a blank tape while T004 is in the drive](screenshots/23-InsertTape.png)

At the top is what to insert: a blank tape, or the one with a certain number and the place where it is. Push it into the drive. The page notices it by itself, and the job goes on; you press nothing. <!-- hardware: how long a real drive takes to load a tape until tapeshelf sees it -->

You cannot destroy anything with a wrong tape. tapeshelf knows its tapes by the chip in the cartridge, and not by the label. This is what happens with each tape: <!-- hardware: each row of this table with a real drive, run 5 of hardware-runs.md -->

| You insert | What happens |
| --- | --- |
| the right tape | the job goes on |
| a blank tape, when the job needs one | it is formatted, and the job writes to it |
| another tape of yours | nothing is written. It stays in the drive, and the page says which one it is and into which case it goes. Press **Eject now** |
| a tape with data that tapeshelf does not know | nothing is written. If the job needs a blank tape, the page [asks you](#use-a-tape-again); otherwise the tape is ejected |
| a write-protected tape, when the job has to write | it is ejected. Slide the red tab on the cartridge back, and insert it again |
| a tape that the drive cannot use | it is ejected |
| a cleaning cartridge | it cleans the drive. After that, the job asks for its tape again |

If you do not have the tape now:

- **Skip, run the next job** gives the drive to the next job. The skipped one is not lost, and goes on when its tape is in the drive and no other job runs.
- **Remind me in 1 h** sends you the message once more. The job goes on waiting meanwhile.

## Use a tape again

A tape with data is never overwritten unless you say so. If a job needs a blank tape, and the one in the drive has data that is not from your catalog, the job says **Waiting for your decision**. It is not writing: nothing is written until you decide. You also get a message, if you have set that up.

You find the question in these places, and it is the same everywhere:

- **Overview** has a box at the top, **The tape in the drive has data on it**. Press **Decide about this tape**.
- **Jobs** has the question on the job itself.
- In the first setup, the step [First tape](first-setup.md#6-the-first-tape) has it for tape 1.

The question shows the name of the tape, how many files are on it and its first folders, as far as LTFS can read them.

1. Look whether it is a tape that you still need. If you are not sure, press **Eject now**. Nothing has changed on it.
2. To use it, type ERASE into the field, in capital letters, and press the button below. The button has the name of the tape, such as "Erase “BACKUP” and use it".

You should see the job go on with **Format the tape**. What was on the tape is gone, and nobody can bring it back. <!-- hardware: erasing a tape with a real drive, how long it takes, and that the drive finds it blank afterwards -->

A tape of your own that still counts, or that is marked as lost, damaged or replaced, is never offered for erasing. If tapeshelf says that another tapeshelf has written the tape, think twice: a lost catalog can be brought back from it.

An old tape whose files are on a newer one has the button **Nobody needs it** on **Tapes**: one that says **Replaced**, and one that still counts beside a newer tape. Press it to use the cartridge again.

1. Read the question. If files on the tape exist nowhere else, it says how many, and has a link to the list. Copy them to your NAS first if you want to keep them.
2. Press the button below. Nothing can undo this. The tape is not checked any more, and tapeshelf does not restore from it.
3. Insert the tape when a job needs a blank one, and type ERASE. Only that erases it. If it is in the drive already, press **Eject now** and insert it again. If the question says that files were not seen on the NAS again, which can happen after the catalog came back from the tapes, press **Eject now** and let a scan look first.

If there is a sentence in place of the button, a job needs the tape, snapshots on later tapes have files on it, or it may be the last one with its files.

## Before a job adds to the only copy

An open tape gets more files later. If the power fails while a job adds to it, the whole tape can stop counting, also the files that were on it before. tapeshelf can still read them, but only with a restore of hours, and you need another tape for them.

So a job asks before it adds to a tape that has files which exist nowhere else. **Problems** has a card such as "T008 has files that exist nowhere else", which says how many they are. Nothing is written until you answer, and the other jobs can use the drive meanwhile.

- **Add to this tape** goes on with this tape. Nobody asks about this tape again, also not for a later job. Take it if the risk is small enough for you, for example because the drive and the NAS are on a UPS.
- **Use a blank tape** closes this tape and goes on with a blank one. The room that is left on the old tape stays empty. For snapshots, the next one is then a full copy. If a job only adds what a [rebuilt tape](troubleshooting.md#rebuild-a-tape) was lacking, this button is not there.
- If you want neither, cancel the job. The next one asks again.

Nobody asks if the files are also on the NAS, or on another tape that counts. So a second copy takes the question away. [Snapshots](snapshots.md#a-second-copy) get theirs right after the first one. In the other collections, a tape is [copied when it is full](copies.md#two-copies-by-themselves), so keep the files on the NAS until then.

## A tape that may have more files

If the list on **Tapes** says **May have more files**, the catalog may not know everything that is on the tape. That can happen after you have [brought the catalog back from tapes](troubleshooting.md#without-a-backup): the list of files on the tape was damaged or older than its last files, or you went on without the tape.

1. Choose the tape on **Tapes**. The page says what helps for this tape.
2. If the tape counts, press **Add a check to the queue** and insert it. The check reads the files that the catalog does not know, and adds them. If it is lost or was replaced, the page has a button that you press first.
3. If the tape is marked as damaged, press **Add a check to the queue** too. The check adds the files, and the tape stays damaged if something is wrong with it. Then [rebuild it](troubleshooting.md#rebuild-a-tape), so that the new tape gets these files too.

Two kinds of tapes are never rebuilt: an older copy, which stays beside a newer tape, and a tape of a **Snapshot** collection. So bring back what only such a tape has before you mark it as damaged. As long as the tape counts, a restore does not ask, and the next move of the collection takes its files along:

1. Check the tape, so that the catalog knows as much of it as can be read.
2. Press **Mark as lost or damaged…**, but do not choose anything there yet. The page says how many files only this tape has, and has a list of them.
3. [Restore](restore.md) these files while the tape still counts, also if its check has failed. Choose a folder of a collection, so that they go on another tape. The page then says that everything is somewhere else.
4. Now you can mark the tape as damaged. The next move of the collection goes on without it.

If the tape is marked already, a check without an error makes it count again. Otherwise, [restore from the damaged tape](restore.md#from-a-damaged-tape), to a folder of a collection. Files that the catalog does not know you can only copy yourself, as `README.txt` in the folder `_tapeshelf` on the tape says.

You should see the mark go away when the check is done. Before that, do not give up or erase the tape: nobody can say whether its files exist somewhere else. If the mark stays, the check could not read all of these files. Clean the drive and check the tape again. If that does not help, the page says what to do with this tape.

## A full tape

You do not have to watch how full a tape gets. tapeshelf fills it with whole items, and closes it when less is free than **Keep a volume open while more than** says, in the settings of the collection. The list on **Tapes** then says **Full** in place of **Open**.

- Nothing is added to a full tape any more. Its content never changes, so it can be [copied](copies.md).
- If more is waiting than fits, the same job goes on with the next tape: it reads the first one back, ejects it, and asks for a blank one. "tape 1 of 2" on **Jobs** says where it is.
- Put the full tape into its case, upright, somewhere cool and dry. You may slide its red tab, so that no drive can write to it: reading, checking and copying it still work. <!-- hardware: check and copy a write-protected tape with a real drive -->

If a tape ends too early, or the drive reports an error while it writes, nothing that was read back is lost. The item that did not fit goes on the next tape. After an error, the job stops and asks on **Problems** before it uses another blank tape. <!-- hardware: how a real drive reports the end of a tape and a write error -->

## Slow folders

A tape drive needs its files without a pause. If they come too slowly, the drive stops, winds the tape back a little and starts again. That wears the tape and the drive. Nothing is lost by it. <!-- hardware: how often a real LTO-5 drive stops with a slow source, and what that costs -->

tapeshelf counts these stops. If there are too many, a card on **Jobs** and **Overview** says **The tape keeps stopping. A buffer would help**, and names the folder.

![The page Jobs, with a card that says that the tape keeps stopping and that a buffer would help](screenshots/44-JobsBuffer.png)

The buffer is a folder on a fast disk, `/staging` in the container. tapeshelf collects files there first, and writes them to the tape from there without stopping. Press **Show me how**.

![The page A buffer for slow folders, with how often the tape stops now and with a buffer, and the steps](screenshots/45-Buffer.png)

1. Under **What to do**, the page has the steps for your case: which disk to take, the folder, and the line for `compose.yml`. If you have made `/staging` during the [installation](../install.md#3-make-the-folders), most of that is done.
2. Follow them, and start tapeshelf again if the page says so. A job that runs goes on afterwards.
3. Open the page again. **The buffer** should now show your folder, its disk and its size. **Check again** measures how fast it is.

After the next job, the card says whether it has helped. If you do not want a buffer, press **Not now**, which is good for 30 days, or **Never ask about this folder**. You find the page later on **Drives**, with **Open the page about the buffer**. At its end is the table **Mounts under /storage** of the first setup, with the speed of each folder. **Check again** there measures them once more.

## The yearly check

A tape can go bad on the shelf, and you would notice it only when you need it. So tapeshelf wants to read each tape once a year. **Settings › Catalog & previews** has the interval, in **Read every tape back after**.

A check never begins by itself, because you have to insert the tape, and the drive is busy for hours. <!-- hardware: how long the check of a full LTO-5 tape takes --> When one is due, the tape says **Check due** on **Tapes**, and it is on **Overview** and on **Jobs** under **Not queued yet**.

1. Press **Add a check to the queue** there. For any other tape, choose it on **Tapes** and press the same button.
2. Insert the tape when the job asks for it.

The job reads everything on the tape and compares it with the catalog. It writes nothing to the tape. You should see it under **Done** with ✓ healthy, and the new date next to **Last check** on **Tapes**. The next check is a whole interval later. A copy of a tape reads all of the original, and counts as its check, too.

If something cannot be read, the job says ✕ not healthy, and there is a card on **Problems**, such as "T001 failed its check". It says how many files that are, and whether each one still exists on the NAS or on another tape.

- **Show the files** lists them, each with the places where it is now.
- **Check again** reads the tape once more. A dirty drive can be the reason, so clean it first if it asks for that. If everything can be read this time, the tape is normal again.
- **Rebuild the tape** makes a new tape with everything that can still be found: on the old tape, the NAS and the other copy. Keep the old tape until the new one is done. For a tape with snapshots, there is another way, and the card leads to it.

Until then, the tape gets no new files, and a restore takes another copy first.

## Clean the drive

Clean the drive when it asks for it, and not more often, because each cleaning wears it a little. The drive then says **Needs cleaning**, and **Problems** has the card **The drive asks for cleaning**. <!-- hardware: that a real drive asks for cleaning in a way that tapeshelf sees -->

- If no job uses the drive, eject the tape and insert the cleaning cartridge. You need no button for it.
- If jobs wait in the queue, press **Clean the drive first**. It goes before all of them, ejects the tape and asks for the cartridge.

The drive cleans itself in some minutes and ejects the cartridge. <!-- hardware: how long a cleaning takes, and whether the drive ejects the cartridge by itself --> You should see the date next to **Last cleaning** on **Drives**, and the card is gone. If the cartridge is used up, tapeshelf asks for another one.

A dirty drive cannot lose anything unnoticed, because every file is read back. So jobs go on until you have a cartridge.

## The states of a tape

These words are in the column **Status** on **Tapes**:

| Status | What it means | What you do |
| --- | --- | --- |
| **Open** | it still gets files | nothing. Keep it where the drive is |
| **Full** | it gets no more files | nothing |
| **Check due** | it was not read back for a year. It still counts | [check it](#the-yearly-check) |
| **Suspect** | something on it could not be written or read. Its good files still count | check it |
| **Lost** | you have said that you cannot find it. It does not count | if you find it, press **Mark it as found** |
| **Damaged** | you have said that it is broken, or a power cut has taken its end of data. It does not count | rebuild it, or look at **What to do now** for a tape that is not rebuilt. A check without an error takes the mark away, but not after [a power cut](troubleshooting.md#a-tape-without-an-end-of-data) |
| **Destroyed** | it does not exist any more | nothing |
| **Replaced** | another tape has everything that was on it | nothing |
| **Retired** | nobody needs it. That can also be a tape on which nothing counted yet when the power failed | you can [use the cartridge again](#use-a-tape-again) |

If a tape is gone or broken, choose it on **Tapes** and press **Mark as lost or damaged…**. The page first says what is still safe without the tape, and nothing changes before you press one of its buttons. [A tape that is lost or damaged](troubleshooting.md#a-tape-that-is-lost-or-damaged) goes through it.
