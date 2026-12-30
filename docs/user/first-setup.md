# First setup

This page is for the first time you open tapeshelf, after [Install](../install.md) up to its step 5. The setup has five pages: **Drive**, **Storage**, **Your data**, **Plan** and **First tape**. This page goes through them in that order, with the dialog that adds folders as a step of its own, and then through the first day on **Overview**. Each step says what you should see afterwards.

The pictures show tapeshelf with made-up data, the household of its demo mode. Your pages have your own drive, folders and numbers.

| Step | Page | What you do there |
| --- | --- | --- |
| [1. The drive](#1-the-drive) | **Drive** | see that tapeshelf has found the drive; test it if you want |
| [2. Your folders](#2-your-folders) | **Storage** | see what is under `/storage`, and how fast it reads |
| [3. Collections](#3-collections) | **Your data** | decide which folders go on tape, and how |
| [4. Add folders](#4-add-folders) | a dialog of **Your data** | put folders into a collection |
| [5. The plan](#5-the-plan) | **Plan** | choose which collection goes on tape first |
| [6. The first tape](#6-the-first-tape) | **First tape** | insert a blank tape and start, decide about a used one, or skip |
| [7. The first day](#7-the-first-day) | **Overview** | watch tape 1, and do what is left |

You need no blank tape for steps 1 to 5. You can end the setup without one and start the first tape later.

## Before you start

- tapeshelf runs, and `http://<address of the NAS>:8420` opens it in your browser. [Install](../install.md), steps 1 to 5, does that.
- The folders that you want on tape are under `/storage` in the container ([Install](../install.md#4-write-composeyml), step 4).
- The drive is connected and switched on, if you have it already ([Install](../install.md#7-connect-the-tape-drive), step 7). You can also do that later.

The row at the top of every page of the setup shows the five steps, and a ✓ on those that are done. **Back** and the buttons that begin with "Next" lead from one step to the other, and you can go back to a step at any time. Until the setup has ended, the address of tapeshelf opens the setup again, at the step where you go on. The pages Collections, Jobs, Drives and Settings work already, if you need them.

## 1. The drive

Open `http://<address of the NAS>:8420`. The page **Let's check your tape drive** opens: the step **Drive**.

![The page Drive of the setup, with an HP LTO-5 drive that tapeshelf has found](screenshots/01-SetupDrive.png)

You should see your drive with its model, its generation, such as LTO-5, the device, its serial number and its firmware. Below it are **LTFS is installed** and **Drive looks healthy**, with the hours for which the drive was switched on in its life. On the right, **What this drive can do** says which tapes it writes and reads, and what to buy. <!-- hardware: that a real HP Ultrium 3000 in the container shows its model, serial number, firmware and power-on hours here -->

If you see **No tape drive found**, choose where the drive is:

- **The drive is in this computer**, the one that runs tapeshelf. The page says why it finds no drive and what to do: switch the drive on, look for its device on the NAS, and give the container the lines that the page shows, with a button that copies them. They are the same as in [Install](../install.md#7-connect-the-tape-drive), step 7. After `docker compose up -d`, the drive appears on this page by itself.
- **The drive is in another computer**: **Make a token** leads to **Settings › Access & API**, which works before the setup has ended, and **Back to the setup** leads back here. [A drive in another computer](another-computer.md#connect-it) has the steps. When that computer connects, the page says so by itself, with its name, such as "workshop is connected". If it has no drive yet, the page says what to do there.

You can also go on without a drive. Then you can set up everything except the first tape, and nobody can say how many tapes you need.

The test of the drive is optional, but worth its time with a used drive, or with one that you have just connected: it can show a bad cable or a worn drive before your files depend on them. **Run test** writes 2 GB to a blank tape, reads them back, says how fast both were, and erases the tape. <!-- hardware: the test with a real drive and a real blank tape, and how long it takes --> After you press it, the box says **Waiting for a tape** until you insert a blank tape. **See it in Jobs** shows the test on the page Jobs, and **Cancel test** stops it.

- The test takes only a tape that is certainly blank. If the tape has data on it, the test changes nothing on it and asks first; it changes the tape only if you type ERASE where the page leads you.
- If a test is cancelled or fails while it writes, the tape has test data on it and is not blank any more. tapeshelf never erases it by itself. To use it again, insert it when a job asks for a blank tape, and type ERASE.

If you had tapeshelf before and have lost its catalog, do not go on: **Rebuild catalog →** brings the catalog back from your tapes. [Install](../install.md#recover-the-catalog-without-a-backup) says more.

Press **Next: storage**.

## 2. Your folders

The page **Where is your data?** is the step **Storage**. tapeshelf sees only what you mount into the container, and everything that you may want on tape belongs under `/storage`.

![The page Storage of the setup, with seven mounts under /storage and advice about them](screenshots/02-SetupStorage.png)

You should see the table **Mounts under /storage**, with a line for each mount:

| Column | What it says |
| --- | --- |
| Folder | the path in the container, such as `/storage/photos` |
| Type | network, local or cloud, and the file system |
| Comes from | the share or the disk on the NAS |
| Access | `read-only`, or `writable` |
| Read speed | how fast tapeshelf could read files there. A full bar is the speed of your drive; without a drive there is no bar |
| Frozen while writing | whether tapeshelf can freeze the folder during a job, with a snapshot of btrfs or ZFS. If not, it checks the files for changes before and after writing them |

The speed comes from a short test that reads real files and writes nothing. **Check again** runs it once more, for example after you have changed a mount.

Below the table, **What this means** says what to do about each mount, if anything:

- A folder that is too slow for the drive would stop the tape often, which wears tape and drive. Its files can go through a buffer on a fast disk, the folder `/staging`. **Show me how** says how. You do not have to do that before the first tape.
- A folder that is `writable` should get `:ro` at the end of its line in `compose.yml`. tapeshelf never changes your files, but a read-only mount makes sure of it.

- A folder that "has the backups of the catalog" is the one into which tapeshelf writes its nightly backup, seen a second time through a share that is mounted whole. **Leave out** keeps it off your tapes, and the backups go on as before. tapeshelf says this only when it is sure. It cannot tell if you have mounted the server once by its name and once by its address, or once by NFS and once by SMB. If your backups are in a share that you archive, look for the folder yourself.

**tapeshelf's own folders** shows `/data` for the catalog, `/staging`, and the drive. If a folder is missing, **Missing a folder?** has a whole `compose.yml` as an example. Add the folder to the `volumes` there, run `docker compose up -d`, and open this page again: a mount that was added while tapeshelf ran shows up only after the restart.

Press **Next: scan your data**.

## 3. Collections

The page **What should go on tape?** is the step **Your data**. Everything on tape belongs to a collection: some folders from `/storage` that have their own tapes and one way of writing. Nothing goes on tape that is in no collection.

![The page Your data of the setup, with six collections, the folders that have none, and the box Always left out](screenshots/03-SetupSources.png)

There are three kinds of collection, and the box **Kinds of collection** on the page explains them:

| Kind | For | What the tapes keep |
| --- | --- | --- |
| Archive | folders to which you mostly add, such as games or films | every file that was ever there |
| Snapshot | folders in which you work, change and delete, such as documents | how the folders looked on each date |
| Photos | photos and videos | the same as Archive, and a small picture of each photo, in tapeshelf and on each tape |

At the top, a box says how many files tapeshelf has found in how many mounts, and when. tapeshelf scans `/storage` soon after it starts; on a large NAS, the first scan can take hours. The box shows how much it has found so far, and into which folder it looks. The page works meanwhile. The sizes grow and say "so far" until the scan has ended, and then the page fills in by itself. If nothing has come for a minute, the box says so and names the folder: look there if it stays that way.

Then:

1. **Suggested from the scan** lists collections that tapeshelf proposes, each with its kind, name, folders and settings, and a line **Why:** with the numbers behind it. **Add** makes the collection as it is shown. **Undo** removes it again, as long as nothing of it is written and you have changed nothing in it. Nothing is made before you press **Add**.

   Each folder directly in `/storage` is one suggestion, because you have sorted your files into them already. Small folders of the same kind come together: collections never share a tape, so each of them would need one of its own. If a large folder inside calls for another kind, such as photos in a folder of projects, it is suggested too; add both, in any order. Where the numbers say too little, tapeshelf suggests an Archive and says that it is a guess. **Check this first** is on folders in which new files seem to replace old ones, such as backups: an Archive keeps all of them and needs more and more tapes.
2. **+ New collection** opens the dialog of [step 4](#4-add-folders) to make one of your own.
3. **Not in a collection** lists the folders that belong to no collection, each with what tapeshelf knows about it. **Add to collection…** opens the same dialog for this folder. **Leave out** keeps it off tape; such folders are listed below, each with **Put back**.
4. Each collection shows its most important settings: which level of folders is one item, whether small files are packed together, how many copies it keeps, and **Start a new volume when** a certain amount is waiting. Every change is saved at once. **More** opens the page of the collection with all its settings. An item is never split across tapes.
5. A folder that you have just added has not been scanned yet, and the page says so, with **Scan now**. Press it, so that the plan can count its files. You need not wait for the end: the plan says **Counting…** for what it does not know yet.
6. **Always left out** has the names that no collection gets, such as `.DS_Store` and the bins of a NAS. Type another one and press **Add**.

You do not have to decide about every folder. You should see each collection with its size and with how many tapes one copy takes, and at the bottom how many folders are still undecided.

Press **Next: plan**.

## 4. Add folders

**+ New collection**, **+ Add folders** in a collection and **Add to collection…** next to a folder open the same dialog. **New collection** on the page **Collections** opens it too, also after the setup.

![The dialog that adds folders, with a box before each folder of /storage on the left and what is chosen on the right](screenshots/04-SetupAddFolder.png)

1. On the left are the folders of `/storage`, with a box before each. The line of a folder says to which collection it belongs, or `no collection` or `left out`. A red line, such as `could not be reached at 03:13`, is what the last scan found at that time: the share did not answer, or tapeshelf has no permission. Correct that, press **Scan now** above the list, and open the dialog again when the scan has ended. Open a folder with the arrow in front of it.
2. Tick every folder that you want in the collection, such as four of the twenty folders in `/storage/games`. They can be anywhere in `/storage`. **Chosen folders** on the right lists them all, and below you see their number and size. The button × there takes a folder out again.
3. For a new collection, change the **Name** if you like, and choose the **Kind**. If the dialog asks **Add to**, choose the collection there; the likely ones come first.
4. **More settings** has the rest. You can leave it closed, and change all of it later.
5. Press **Create collection**, or the button that says how many folders it adds.

In a long list, these help:

- Type a part of a name into **Filter by name, or type a path**. Only the open folders whose names have it stay in the list, and **Tick all** at the top ticks them. Folders that you ticked before stay chosen.
- Type a path that begins with `/` there, and press Enter to go to that folder.
- Hold Shift and click to tick all folders since the last one.
- With the keyboard, the arrows up and down go through the list, right and left open and close a folder, and Space ticks it.

A ticked folder has everything in it, so the folders inside are ticked too, and you cannot take one out by itself. To leave one out, untick the folder around it, and tick the others in it.

The dialog closes, and the collection has all the folders. If one of them cannot be added, none is, and the dialog says which one and why. Nothing is written to a tape yet, and nothing on the NAS changes. A folder belongs to one collection only: if you tick a folder that is inside a folder of another collection, it moves from there.

## 5. The plan

The page **Your first archive** is the step **Plan**. It has the collections of which nothing is on tape yet.

![The page Plan of the setup, with six collections in the order of writing and the tapes that they need](screenshots/05-SetupPlan.png)

You should see four numbers at the top: **To write**, **Tapes needed**, **Writing time** and **Blank tapes you have**. The writing time is an estimate from what the drive can do at full speed. <!-- hardware: compare the writing time of Plan with how long a real LTO-5 drive takes for a full tape --> Type how many blank tapes you have into **Blank tapes you have**: the page then says whether they are enough, and how many to buy.

**Order of writing** has the collections in the order in which they go on tape. Each collection begins on a new tape, and the top one goes on tape 1.

- tapeshelf suggests the order: what you cannot get back anywhere else first, then what could be found again, the biggest first. Drag a row, or use the arrows, to change it. **Reset to our order** brings the suggestion back.
- **Later** keeps a collection set up and watched, but plans no tape for it. You start it on Overview whenever you like.
- A collection with less than its amount in **Start a new volume when** gets no tape yet. Its row says how much more it takes, and its tape begins by itself when that is there.

On the right, the page says what tapeshelf will remind you of later, and whether reminders reach your phone. **Open Settings** leads to the notifications; [Install](../install.md#8-notifications-if-you-want-them), step 8, has the variables for them.

Every change counts at once; there is no button to save. Press **Next: first tape**.

## 6. The first tape

The page **Insert your first blank tape** is the step **First tape**.

![The page First tape of the setup, with a blank tape that becomes T001](screenshots/06-SetupFirstTape.png)

Without a tape in the drive, you should see **No tape in the drive**, what the blank tape becomes, such as T001 with the first collection of the plan, and the four steps of the job: format and name the tape, write the files, read them back and compare every file, and write `/_tapeshelf/`, the folder in which every tape describes itself. On the right is the label of the tape.

Insert a blank tape. After some seconds, the page says **Blank tape found**, and "It becomes T001", with the name of the first volume of the collection. <!-- hardware: how long a real drive takes to load a new tape, and that tapeshelf finds it blank -->

Now choose one of the two buttons. Both end the setup and open Overview.

- **Start writing tape 1** adds the job that writes tape 1 and starts it. It works only while a blank tape is in the drive. For a used tape, see below.
- **Skip, I'll insert it later** writes nothing. The plan stays, and nothing is written until you start tape 1.

If you have only a used tape, insert it. The page says **Tape is not blank**, and nothing on it changes.

1. Press **Decide about this tape**. That adds the job for tape 1 and ends the setup, but you stay on this page. The job looks at what is on the tape and writes nothing.
2. After a moment you should see **The tape in the drive has data on it**, with the name of the tape, how many files are on it, and its first folders.
3. If you do not need any of that, type ERASE into the field, in capital letters, and press the button below. The job erases the tape and writes tape 1 to it. If you are not sure, press **Eject now**, and insert another tape. The job waits for it.

What you type counts only for the tape that is in the drive at that moment. If you exchange it, the page asks again about the other one. If tapeshelf has written the tape, the question says so. If it is yours, do not erase it: press **Read this tape**, which leads to the page where tapeshelf brings a catalog back from tapes. [Use a tape again](tapes.md#use-a-tape-again) says more.

Some tapes cannot be used this way, and the page says why: a tape that your catalog still counts on, one of the wrong generation, and one that the drive cannot read. For a write-protected tape, slide the red tab on the cartridge back and insert it again. **Eject now** takes such a tape out. A cleaning cartridge only cleans the drive.

If the plan has no collection for tape 1, the page says **Nothing is planned for tape 1** and leads back with **Pick folders**.

## 7. The first day

**Overview** is the page that opens after the setup, and the one that opens from now on.

![Overview on the first day, with the card Setup is done, tape 1 being written and the plan below](screenshots/07-FirstDay.png)

You should see:

- The card **Setup is done**, with a short list of what is left: a test message that has reached you, the labels for the first tapes, and the blank tapes that the plan needs. Each item has a link, such as **Send one** and **Print labels**, and ticks itself when it is done. **Hide this** closes the card for good.
- The drive, with what it does now, such as formatting or writing tape 1, and **Open Jobs**.
- **Collections**, in the order of the plan. A volume that has no tape yet has a dashed frame. The collection on tape 1 says how far the job is, with **Open job**.
- **Next up**: what happens when tape 1 is done, and which tape comes next.

Writing tape 1 takes hours. <!-- hardware: how long the first tape takes with a real LTO-5 drive --> You can close the page meanwhile; the job goes on. The page **Jobs** shows each step of it.

If you pressed **Skip, I'll insert it later**, the card says to insert a blank tape and start tape 1, with **Start tape 1**. It leads to the page **Insert your first blank tape** again, which works as in [step 6](#6-the-first-tape).

When tape 1 is done, every file on it was read back and compared. On **Jobs**, the job is under **Done**, with ✓ verified. **Overview** now shows what is on tape, what still waits and how many tapes have only one copy, and the first day is over. Tape 1 stays in the drive, because the next job may need it. Press **Eject now** on **Jobs** when you want it out, stick on its label, and put it in its case.

Keep the files on the NAS all the same. Tape 1 is one copy, and a tape can break or get lost. Before you delete anything, have [a second copy](copies.md), best in another house.

Three things are worth doing on the first day:

1. Notifications: set them up as [Install](../install.md#8-notifications-if-you-want-them), step 8, says, and press **Send a test** in **Settings › Notifications**. tapeshelf asks for tapes through them.
2. Labels: **Print labels** makes a PDF for A4 label sheets, with the labels of the tapes that the plan needs first.
3. The catalog: let tapeshelf back it up every night ([Install](../install.md#6-let-it-back-up-the-catalog), step 6). The tapes have a copy too, but a backup is faster to restore.
