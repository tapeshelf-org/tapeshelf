# A drive in another computer

After this page you know whether your tape drive can stay in a computer that is not the NAS, how to connect that computer, and what you do when a job waits for it.

The pictures show tapeshelf with made-up data, the household of its demo mode. The computer with the drive is called workshop there.

| You want to | Go to |
| --- | --- |
| know whether this is for you | [When it helps](#when-it-helps) |
| connect the computer | [Connect it](#connect-it) |
| know where your files are in between | [What happens to a file](#what-happens-to-a-file) |
| find out why a tape takes so long | [The slowest part](#the-slowest-part) |
| know when the computer has to be on | [Switch it on for a job](#switch-it-on-for-a-job) |
| let tapeshelf switch it off | [Let it switch itself off](#let-it-switch-itself-off) |
| know why it does not connect | [If it does not connect](#if-it-does-not-connect) |

## When it helps

tapeshelf runs on the NAS and is on all day. A tape drive needs a SAS card, makes noise, and works only some hours a month. So it can be in another computer that runs Linux with Docker, and that you switch on when there is something to write. That computer needs:

- the drive, with its SAS card and cable. [Install](../install.md#1-look-at-the-nas), step 1, shows how to see whether Linux has found it;
- a disk with room for some hundred GB, better an SSD, on which files wait for the tape;
- the network at home. A cable with one gigabit is enough for LTO-5 to LTO-7. <!-- hardware: how fast files reach a drive in another computer through one gigabit, and whether that is enough for the drive -->

If the drive fits into the NAS, put it there. That is simpler, and [Install](../install.md#7-connect-the-tape-drive), step 7, connects it.

The small program on that computer is called the drive agent. It is the same image as tapeshelf, started with the command `tapeshelf drive-agent`. It has no page of its own, and keeps no catalog and no list of your files: everything that you do stays on the pages of tapeshelf. It calls tapeshelf, and not the other way round, so you open no port on that computer.

## Connect it

[Install](../install.md#a-drive-in-another-computer) has the files and the commands. You can do this before the [first setup](first-setup.md) has ended: its first page has a button that leads to the token. In short:

1. Make a token for the computer. Open **Settings › Access & API**, press **New token**, type a name such as "Workshop drive", choose **Connect a tape drive**, and press **Create the token**. The text that begins with `ts_` is the token. Copy it now, because it is shown only this once, and press **I have copied it**. This token can do nothing else than connect a drive.
2. On the computer with the drive, use the same version of the image as on the NAS: the line `image:` of `compose.agent.yml` names it, and Docker downloads it at the start. Put the token into `secrets/drive_token`, next to `compose.agent.yml`, with the commands that [Install](../install.md#1-make-a-token) and the page have: the file has to belong to root, or the agent cannot read it.
3. In `compose.agent.yml`, set the address of tapeshelf, the name of the computer and the folder for the spool. The name is what the pages show later, so choose one that you know, such as `workshop`.
4. Switch off automatic sleep on that computer, at least while jobs run. A computer that sleeps breaks the connection. <!-- hardware: whether the drive and LTFS survive sleep -->
5. Start it. If you use a reverse proxy with nginx, it needs a few more lines, which [Install](../install.md#3-let-the-upgrade-through-the-proxy) has.

Open **Drives**. Within some seconds, you should see the computer with **Connected**, and below it a card for its drive. During the first setup, the page **Drive** says it too.

![The page Drives, with the computer garage, which wants to connect, the computer workshop, which is connected, its drive that writes to T008, the spool with what waits there, the slowest part of the way, and on the right the configuration](screenshots/51-DrivesAgent.png)

If it is the only drive that tapeshelf has ever seen, it gets all jobs by itself. If there is another one, the new drive says **New** and gets no jobs until you choose; [A new drive](new-drive.md#a-second-drive) goes on from there.

With an address that begins with `http://`, the card says that everybody in your network can read the token and the files. At home, that is usually all right. Through the internet it is not: use `https://` there. Whoever has the token can pretend to be your drive and get the files that a job writes, so keep it as safe as the files. If the computer is sold or stolen, press **Revoke** next to its token in **Settings › Access & API**.

## What happens to a file

A tape wants its files without a pause, and a network has pauses. So the files wait on the disk of the computer with the drive first. This place is called the spool.

1. tapeshelf reads a file on the NAS and sends it to the spool.
2. As soon as enough has come that the tape can run without stopping, the drive begins to write. <!-- hardware: that the tape runs without stopping from the spool -->
3. At the end, the tape is read back as for every drive. That happens on the computer with the drive, so the files do not travel a second time.

Only what is on the tape counts, never what waits in the spool. The job on **Jobs** says how much waits there.

- The size of the spool is a variable in `compose.agent.yml`, `TAPESHELF_AGENT_SPOOL_GB`, 200 GB if you set nothing. If the disk has less room, or the folder cannot be used, the card says **No spool** and why. Jobs then work without it, as with a drive in the NAS.
- When the tape starts is on **Drives**, under **When the tape starts in a drive on another computer**. The first choice is right for most homes. Choose **When all files of the tape are there** if the tape stops often all the same, and you do not mind waiting longer.

`/staging` and the page about [slow folders](tapes.md#slow-folders) are for drives in the NAS. A copy of a tape still needs `/staging` if you have one drive only.

## While files are collected

Files go to a folder on the disk of that computer first, the spool. The tape starts when enough of them are there to run without stopping. Until then, **Jobs** says **Collecting files** and about when the tape starts, and the drive **Waits on purpose**. That can take an hour or more, and nothing is wrong. [What a job does](tapes.md#what-a-job-does) explains the two bars.

If the page says that the start is not known yet for more than a minute, the program on that computer may be older than tapeshelf. The job works all the same.

## The slowest part

While a job writes to the drive, its card and the page **Jobs** say which part of the way is the slowest: **The NAS**, **The network**, **The disk of the spool** or **The drive**.

![Jobs, with a job that writes through the spool of workshop, and a table with the speed of each part](screenshots/demo-another-computer-jobs.png)

Below it is what that means for a full tape: how many hours it takes, and how often the tape stops. The numbers are measured on your computers, except the one of the drive, which is from its data sheet. <!-- hardware: how fast a real drive writes from the spool -->

| The slowest part | What helps |
| --- | --- |
| **The drive** | nothing, and nothing is wrong. This is how it should be |
| **The network** | a cable in place of Wi-Fi. If the page names a larger spool that would help, set it |
| **The NAS** | less other work for its disks during the job |
| **The disk of the spool** | a faster disk, such as an SSD, for the spool |

A few stops for a whole tape are no problem. The page says when it is not worth to change anything.

## Switch it on for a job

You need the computer only when a job needs the drive. Everything else works without it: finding files, looking at photos, adding jobs, planning a trip.

If jobs wait and the computer is off, **Overview** and **Jobs** say so, such as "4 jobs wait. Switch on the computer with the drive.", with about how long the jobs take.

![Jobs, with a card that says that four jobs wait and that the computer with the drive has to be switched on](screenshots/52-JobsAgent.png)

After ten minutes, you also get a message, if **A tape needs changing** is ticked in **Settings › Notifications**.

1. Look at **Jobs** to see which tapes will be needed, so you go there only once.
2. Switch the computer on. Within a minute after it has started, the drive is back, and the first job goes on by itself.
3. Insert the tapes that the jobs ask for, as with every drive.
4. When nothing runs any more, switch the computer off. Shut it down in the usual way, and do not cut its power. tapeshelf can also [do that for you](#let-it-switch-itself-off).

If you shut it down while a job writes, nothing breaks. The drive finishes the file in hand, and the tape gets its list of files. That can take some minutes, so let the computer do it. <!-- hardware: how long LTFS needs to finish a tape at a shutdown, and that 10 minutes are enough --> When it is on again, the job goes on by itself.

If the power fails, or somebody pulls the plug, it matters whether the drive has lost its power too:

- **Stopped by a power cut** is on **Problems** if only the computer went off. Press **Continue**. tapeshelf looks at the end of the tape and goes on. <!-- hardware: what a power cut of only the computer with the drive leaves on a tape -->
- "T011 has no end of data" is there if the drive went off while it wrote. The job goes on with a blank tape. Do not repair the old one, also not with LTFS on that computer. [After a power cut](troubleshooting.md#after-a-power-cut) says how its files come back.

What was in the spool of that computer is not lost, because the files are still on the NAS. A small UPS belongs to the drive and its computer; one for the NAS alone does not protect the tape.

If only the network is gone for a while, the drive writes on with what it has, and the job waits until the computer is there again. Its card can say **Still busy** then, until the drive is done with that.

tapeshelf cannot switch the computer on for you.

## Let it switch itself off

tapeshelf can switch the computer off when the jobs are done, so you do not have to come back for that. You allow it on the computer itself, once: [Install](../install.md#4-let-tapeshelf-switch-the-computer-off) has the steps. Before that, its card says "Tapeshelf cannot switch this computer off".

Then the card of the computer on **Drives** has:

- **Switch off**, for now. tapeshelf asks first. The button is not there while a job works in the drive. Jobs that wait go on when the computer is on again.
- **Switch off when nothing has needed it for**, with a time such as half an hour. Press **Save**. The card then says when it goes off, or which job keeps it on.

The computer stays on by itself while a job runs or waits, also one that waits for a tape or for your answer, and if a job begins within the next 12 hours, such as the snapshot of this night. It also stays on for the scan of the night if that begins within an hour. If you have just switched it on, have changed the tape or are looking at **Drives**, the time begins again. <!-- hardware: that a real computer goes off after the last job, and how long that takes -->

A tape that is in the drive stays there and takes no harm, but you cannot eject it until the computer is on again. If you want it out first, tick **Eject it by itself** on the same page, with a shorter time than that of the computer. <!-- hardware: whether the button on the drive gives the tape out while its computer is off, and what the drive does with a tape inside when the power comes back -->

Afterwards, the pages say "Switched off by tapeshelf", with the time. That is no fault, and you get no message about it. When a job needs the drive again, you are asked to switch the computer on.

| What the card says | What to do |
| --- | --- |
| "It was to be switched off … and stayed on", with files in the spool | Nothing. The files wait for the tape, and go with the next job |
| "It was to be switched off and is still on" | The text says which part did not work. Compare that computer with step 4 of [Install](../install.md#4-let-tapeshelf-switch-the-computer-off) |
| "Tapeshelf cannot switch it off now" | The folder for the request is missing or cannot be written. The text names it |

## If it does not connect

**Drives** says under **A computer was refused** what is wrong, as long as the computer reaches tapeshelf at all. The log of the agent has the same: `docker compose -f compose.agent.yml logs --tail 20`.

| What you see | What to do |
| --- | --- |
| **Wants to connect** next to the name of the computer | tapeshelf does not know its token. [Accept a computer that has a token](#accept-a-computer-that-has-a-token) says what to do |
| **Token revoked** next to the name of the computer | Somebody has revoked its token here. Make a new token, and put it into `secrets/drive_token` with the same command as before. Then restart the agent |
| "The API token is wrong or was revoked." | The file has no whole token. Make a new one, and store it in the same way |
| nothing in tapeshelf, and "permission denied" in the log of the agent | The file with the token belongs to you and not to root. Run `sudo chown root:root secrets/drive_token`. The agent then starts by itself |
| "install the same version on both" | One of the programs is older, and the text says which. If it is the agent, write the version of tapeshelf into the line `image:` of `compose.agent.yml`, and run `docker compose -f compose.agent.yml up -d`. If it is tapeshelf, follow [Upgrade, and go back](../install.md#upgrade-and-go-back) |
| "the proxy has to pass on the headers Upgrade and Connection" | [Install](../install.md#3-let-the-upgrade-through-the-proxy) has the lines |
| "A token is for one computer" | Two computers use the same token. Make another one for the second |
| "It has no tape drive that tapeshelf can use." | The computer is connected, but its drive is not found. [The drive is not found](troubleshooting.md#the-drive-is-not-found) helps on that computer, too |
| **Drives** says nothing at all | The computer does not reach tapeshelf. Look at the address in `compose.agent.yml`, and open it in a browser on that computer |

The agent tries again by itself, at least once a minute. You restart it only after you have changed one of its files.

## Accept a computer that has a token

If the catalog of tapeshelf was lost, your computer still has its token, but the new tapeshelf does not know it. You do not have to make another one.

1. Open tapeshelf. The first page of the setup shows the computer with **Wants to connect**. If the setup is over, open **Drives**.
2. Compare the **Code** on the page with the one in the log of the agent. On the computer with the drive, in the folder with `compose.agent.yml`:

   ```
   docker compose -f compose.agent.yml logs --tail 20
   ```

   If the codes are the same, it is your computer. The name proves nothing, because every computer can call itself as it likes. If the log of an older agent has no code, compare the **Address** and the time of the **First try**.
3. Press **Accept this computer**. It connects by itself, which can take a minute, and the page then shows its drive.

If the page shows a computer that is not yours, do nothing. It cannot connect, and it goes from the page five minutes after its last try.

**Settings › Access & API** has the token with a name such as "workshop, accepted". You can revoke it there as every other.
