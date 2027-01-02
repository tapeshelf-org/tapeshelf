# Drives

After this page you know what your tape drives tell you, when one of them needs you, and what you can set for them. Most homes change nothing here.

The pictures show tapeshelf with made-up data, the household of its demo mode.

| You want to | Go to |
| --- | --- |
| see how your drive is doing, and which tapes it can use | [The page](#the-page) |
| know what the number in the menu means | [The number in the menu](#the-number-in-the-menu) |
| choose what each of two drives does | [More than one drive](#more-than-one-drive) |
| let a tape come out by itself, or change the memory | [Writing and ejecting](#writing-and-ejecting) |
| help a tape that keeps stopping | [A buffer for slow folders](#a-buffer-for-slow-folders) |

A value that a variable in `compose.yml` has set is locked here, as on the pages of the settings; see [Here or in compose.yml](settings.md#here-or-in-composeyml).

## The page

![The page Drives, with two drives, their numbers and the table of the tapes that they can use on the left, and the configuration on the right](screenshots/28-Drives.png)

**Drives** is in the menu, between **Jobs** and **Settings**. On the left, under **Drives and computers**, is what is there now: computers with a drive, the drives, and which tapes they can use. On the right, under **Configuration**, is what you can set. In a narrow window or on a phone, the configuration is at the end of the page, and the link **Configuration** at the top leads there.

You should see a box for each drive, with what it does now. The numbers come from the drive: how long it was switched on, how many tapes it has loaded, when it was cleaned, and what it warns of in **TapeAlert**. <!-- hardware: which of these numbers a real HP Ultrium 3000 gives --> **Temperature** says how warm the drive is, and when tapeshelf last asked it. It is there only if the drive says it. tapeshelf calls no temperature too high by itself, because each drive allows another one. If your drive names its limit, or warns of the heat, the line says so. **Read errors, 90 days** counts errors that the drive has corrected and files that could not be read. **Which tapes each drive can use** is the table below. Look there before you buy tapes, or another drive.

## The number in the menu

A number next to **Drives** says how many things there need you. It counts:

- a computer that wants to connect and that you can accept;
- a drive that warns of something in **TapeAlert**, or that asks for cleaning;
- a new drive that waits until you decide what it is for.

The number changes by itself, on every page. When nothing needs you, there is none. It does not count a computer whose token was revoked, because that one needs a new token, nor one that you have accepted and that has not connected yet.

## More than one drive

A new drive gets no jobs until you decide. Its box says what would change, with two buttons: **Keep both drives**, or **Use this drive instead**. After that, each drive has a **Role**:

| Role | What the drive does |
| --- | --- |
| **Write everything** | all jobs |
| **Write new volumes** | begins new tapes, makes copies and reads |
| **Finish open volumes, copy and read** | adds to tapes that are not full, makes copies and reads |
| **Read only** | restores and checks. Nothing is written in it |

A new role counts from the next job on. **What if I buy another drive…** shows what another generation would change, before you buy it.

**Overview**, **Jobs** and this page have the same name for a drive: the maker, the model and the generation, such as "HP Ultrium 3000 · LTO-5". If you have two of the same model, the serial number is in the name, too. All three say what the drive does and which tape is in it, and have **Eject now** while no job uses the tape.

A drive in another computer is in the same list, and its name ends with the name of the computer. [Install](../install.md#a-drive-in-another-computer) has the steps. Its token is made on the page [Access & API](settings.md#access--api), with **Connect a tape drive**.

## Writing and ejecting

**Writing to a tape** has the memory for each drive, how much is written again after an interruption, and which folders go through the buffer. Its values are right for most homes, and each one has a sentence that says when to change it.

A tape stays in the drive until you eject it. Tick **Eject it by itself** and choose the minutes if you want the tape to come out alone. **Overview**, **Jobs** and the card of the drive on this page then say when that happens, with the button **Keep it in**. <!-- hardware: that a real drive gives the tape out by itself -->

## A buffer for slow folders

**Open the page about the buffer**, on **Drives**, leads there. You need it when a card on **Overview** or **Jobs** says that the tape keeps stopping.

![The page A buffer for slow folders, with the state of the folder /staging and of each folder under /storage](screenshots/45-Buffer.png)

You should see the folder `/staging`, its disk, its free room and its speed, and below it for each of your folders whether it keeps the tape running. If there is something to do, the page has the steps, and [Slow folders](tapes.md#slow-folders) goes through them. **Check again** measures the disk; it does not work while a job runs.
