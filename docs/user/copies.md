# Copies, places and trips

After this page you have your files on a second tape in another house, and you can tell the tapes apart. A tape can break or get lost, and a fire takes the NAS and all tapes that are beside it. A second copy at another place is what helps against both.

> [!WARNING]
> tapeshelf has never used a real tape drive. These steps were followed with the simulated drive of tapeshelf. Until the runs in [hardware-runs.md](../hardware-runs.md) are done, put only tapes into the drive that may be lost, and do not delete anything because tapeshelf has it on a tape.

The pictures show tapeshelf with made-up data, the household of its demo mode.

| You want to | Go to |
| --- | --- |
| have a second copy of everything in a collection | [Two copies by themselves](#two-copies-by-themselves) |
| copy one tape | [Copy one tape](#copy-one-tape) |
| know what you have to do for a copy | [What a copy needs from you](#what-a-copy-needs-from-you) |
| keep tapes in another house | [Places](#places) |
| take tapes there, or bring them back | [Trips](#trips) |
| say where a tape is, with your phone | [The code on a case](#the-code-on-a-case) |
| print labels | [Labels](#labels) |
| know what to do without a tape | [If a tape is lost](#if-a-tape-is-lost) |

You can begin with any of them. The usual order is: add the place, choose two copies, print the labels, and take the first trip.

## Two copies by themselves

Each collection keeps 1 or 2 copies. [Collections](collections.md#a-second-copy) shows how to choose 2 in the settings. There is also a shorter way: choose a tape of the collection on **Tapes**, and press the button that begins with "Keep 2 copies of". It first says what follows: where the second copies go, how many full tapes are copied at once, and how many blank tapes that takes.

From then on, you do nothing but insert tapes:

- A tape is copied as a whole when it is full, and not before. The list on **Tapes** says "1/2 · when full" for one that still gets files.
- As soon as it is full, tapeshelf adds a job for the copy, such as "Copy 2 of PS5 Vol. 2".
- If no blank tape is left for it, or something else is in the way, the copy is on **Jobs** under **Not queued yet**, with the reason.

Snapshots are different: their second copy is written from the NAS, and not from the first tape. [Snapshots](snapshots.md#a-second-copy) explains it.

## Copy one tape

You can copy a single full tape, whatever the settings of its collection say. Choose it on **Tapes** and press **Copy just this tape**.

![The page Copy PS5 Vol. 2 to a new tape, with the steps of the job, the blank tape that it needs and the room in the staging folder](screenshots/20-CopyTape.png)

You should see which number the copy gets, where it goes, each step with an estimate of its time, and whether you have a blank tape and enough room. Nothing has begun yet. Press the button that begins with "Make a copy for" and the name of the place.

If a copy is missing that the collection should have, the button on **Tapes** is **Make the copy**, and it leads to the same page.

## What a copy needs from you

With one drive, you change the tape once. The files wait on a disk in between, in `/staging`:

1. The job asks for the original. Insert it. tapeshelf reads all of it and compares each file with the catalog. It never writes to this tape.
2. The job ejects the original and asks for a blank tape. Put the original into its case, and insert the blank one.
3. tapeshelf writes the copy, reads it back and empties `/staging`. You are not needed for that.

`/staging` must have room for everything that is on the tape, and about 10 % more, but never more than 100 GB more. That is about 1.5 TB for a full LTO-5 tape. <!-- hardware: how much a full LTO-5 tape really has on it --> With less room, tapeshelf does not begin, and says how much is missing. [Install](../install.md#3-make-the-folders), step 3, is about this folder.

A copy keeps the drive busy for most of a day, but you can choose when you change the tape. <!-- hardware: how long a copy of a full LTO-5 tape takes with one drive --> If you are away, press **Skip, run the next job**, and the drive does something else until you insert the tape.

With two drives that can both use the tapes, the job asks for both tapes at once and says which one belongs in which drive. The copy goes straight from one to the other. Nothing goes through `/staging`, and it takes about half of the time. <!-- hardware: a copy from drive to drive with two real drives, and its time -->

You should see the job under **Done** with ✓ verified, the new tape on **Tapes** with "copy 2" next to it, and "2/2" for both. If something on the original cannot be read, there is no copy, because it would look like a whole one. **Problems** then says what to do, as after a [check that has failed](tapes.md#the-yearly-check).

Stick the label on the copy before you put it away. It says "copy 2 of" with the number of the original.

## Places

Open **Tapes** and then **Places & trips**. At first there is one place, "Home", and the drive is there.

1. Type a name under **Places**, such as "Family house", and press **Add**. It is only a name; tapeshelf needs no address. Click the place later to give it another name or a distance.
2. Open the settings of a collection, and choose the place in the field "Copy 2 belongs at". Press **Save**.

You should see the place in the list with "0 tapes". New copies still begin where the drive is, and tapeshelf now knows that they should go away.

tapeshelf changes the place of a tape only when somebody says so. It never guesses from the date of a trip. A tape should be:

| Tape | Where it belongs |
| --- | --- |
| it still gets files, or a job needs it | where the drive is |
| its [yearly check](tapes.md#the-yearly-check) is due soon | where the drive is, so tapeshelf proposes to bring it back about a month before |
| copy 2 that is complete | at the place that you have chosen for copy 2 |
| any other tape | where it is. Nobody asks you to move it |

If you have carried a tape somewhere without a trip, choose it on **Tapes**, open **Change the place or the note**, and choose where it is.

## Trips

The box **Next trip** on **Places & trips** always has a proposal: which tapes should go from one place to another.

![The page Places & trips, with the next trip to Family house, how much has every copy at Home, the places and the history](screenshots/21-Transfers.png)

Before you leave:

1. Look at **From** and **To**. Choose a day in **When** if you like; then the page also says which copies are not ready by then.
2. Look at **Take with you**. Remove the tick from a tape that stays. Type the number of another one below, and press **Put on the list**. Every change is saved at once.
3. A copy that is not finished cannot go, and one in the drive has to be ejected first, with **Eject now** on **Jobs**. The line of the tape says so.
4. Put the tapes into your bag, and press **Mark as packed**.

You should see "On the way to Family house" with your tapes. They do not protect anything yet: they count there only after somebody has confirmed that they have arrived.

When you are there, do one of these:

- Scan the code on each case with your phone and press the large button, as in [The code on a case](#the-code-on-a-case).
- Press **It is here** next to a tape on **Places & trips**.
- Press **Confirm arrival** for all of them at once.

You should see the trip under **History**, and the tapes at their new place. If you have packed the wrong ones, open **The list is wrong** as long as they are on the way.

On the right, the page says how much would be lost in a fire, such as "Every copy at Home", and how much that is after this trip. **Bring back** has the tapes that should come home, for example for their check. A trip goes one way, so they are a trip of their own.

Tapes are not encrypted. Anybody with a suitable drive can read them. Encrypt what is private before it goes on tape, or choose a place that you trust.

## The code on a case

The label of a case has a QR code. Scan it with the camera of your phone, and tapeshelf opens the page of this tape.

![The page behind the code on the case of T007, with the volume, the place where it was last seen and what is on it](screenshots/43-TapeCase.png)

You should see which cartridge belongs in the case, what is on it, and where it is. Opening the page changes nothing. The large button has the place where the tape should be, such as "It is here now: Family house". Press it if you are there. If the tape is at another place, press the name of that place below.

The code is the address of tapeshelf with the number of the tape, so tapeshelf has to know an address that your phone can open, and that stays the same for years. Set it in `compose.yml` before you print the first labels, and run `docker compose up -d`:

```yaml
    environment:
      TAPESHELF_BASE_URL: https://tapes.example.org
```

You can also type it into **Address of tapeshelf** in **Settings › Notifications**, because messages use it for their links, too.

- An address such as `http://192.168.1.20:8420` works as long as the phone is in your network at home. At another place, the phone can only open it if you can reach your home from there, for example with a VPN. Do not put tapeshelf on the internet for that without a [sign-in](../install.md#sign-in-through-a-reverse-proxy). Confirm the arrival when you are home again instead.
- Without this setting, tapeshelf uses the address under which you have opened it, if that is an address of your home network. Otherwise the labels get no code, and the page **Print labels** says so.
- If the address changes, the codes on all labels lead nowhere, and you have to print them again.

## Labels

A tape has two labels with the same number: one on the cartridge and one on the case. They matter more than they seem: with six cartridges on the table, the number is all that tells you which one goes where. tapeshelf itself does not need them, because it knows each tape by its chip.

### What to buy

You print on A4 sheets of labels, with a normal printer.

| Label | What to buy |
| --- | --- |
| Cartridge | 70 × 16.9 mm, 51 on a sheet. Anything from 70 to 79 mm wide and from 15.9 to 17 mm high fits. Never larger than 79 × 17 mm, because the edge could catch in the drive <!-- hardware: a label of 70 × 16.9 mm on a real cartridge, in a real drive --> |
| Case | 99.1 × 67.7 mm, 8 on a sheet, if the flat front of your case has room for it. Or no label at all: a paper insert is cut out of plain paper |

Take matte paper that suits your printer, laser or inkjet. You need no barcode; it is only for machines that change tapes by themselves.

### Print them

Open **Tapes** and then **Print labels**.

![The page Print labels, with the sheets as they will be printed, one pair in its actual proportions, what to buy, and the choice of tapes and sheets](screenshots/22-LabelsCol.png)

1. Under **Which tapes**, choose "Not printed yet", **Pick tapes…**, or **Next blank numbers** for tapes that you have not written yet. Those have only the number, and on the case the code. They are good to have before the first job.
2. Under **Cartridge labels**, choose your sheet in **A4 sheet**. If it is not in the list, choose **Custom: the sizes below** and type its sizes.
3. Under **For the cases**, choose **Sticker** or **Paper insert**. An insert goes around the case, and its back lists what is on the tape.
4. Press **Test print** once for each new kind of sheet, and print it on plain paper. Hold it against the light over a sheet of labels. If it is off, type by how much into **Shift right** and **Shift down**.
5. Press the button that begins with "PDF for". Print the file at 100 %, and not "fit to page".

You should see the labels at their place on the sheet, and the page now says that these tapes have their labels. It counts a label as printed as soon as the PDF is made. If the print went wrong, choose the same tapes with **Pick tapes…** and set **Start at label** back.

- **Start at label** also lets you use up a sheet: tapeshelf remembers where the last print ended.
- An insert of a tape that is not full is offered once more when it is full, because then its list is complete.
- Where a tape is kept is not on the label, because that changes with every trip. The code shows it.

## If a tape is lost

Do not buy anything yet. Choose the tape on **Tapes** and press **Mark as lost or damaged…**. The page first says how many of its files are still on your NAS or on another tape, and how many exist nowhere else. Nothing changes before you press one of its buttons.

1. Choose **Lost**, **Damaged** or **Destroyed or thrown away**.
2. Press one of the buttons below. "Only mark as lost" does that and nothing else. "Mark lost and rebuild" also opens the plan for a new tape, and nothing is written before you press **Rebuild now** there.

If the lost tape was a second copy, tapeshelf adds a job for a new one by itself, and reads it from the first. The new tape then has the next free number, such as T012, and not the one of the old copy.

The tape does not count any more, and no restore asks for it. If a lost tape turns up, choose it on **Tapes** and press **Mark it as found**. It then counts again, as long as no other tape is complete in its place.

If you need the files now and not a new tape, [Find and restore](restore.md) takes them from the copy that is left. The page says which tape to fetch, and from where.

## What was tried

On 2026-12-22, these steps were followed in a browser on tapeshelf with `TAPESHELF_DEV=1`, which has one simulated LTO-5 drive, with one collection of 1.4 MB on two small simulated tapes. It was set to 2 copies with a place "Family house". Both full tapes were copied by themselves through `/staging`, each with one change of tapes; a wrong tape was inserted in between. One copy was packed, and its arrival was confirmed on the page behind the code. It was then marked as lost, and a second simulated drive was connected, and the new copy went directly from drive to drive. The PDF with the labels was made. The dialog "Keep 2 copies of", the page of a paper insert and the page Copy with real sizes were seen in the demo mode of tapeshelf. Not tried:

| What | Why |
| --- | --- |
| a real drive and real tapes | none was there. The sentences that depend on one have a mark in the source of this page |
| a printed label, on a cartridge or a case | nothing was printed. The sizes come from the description of the product |
| scanning a code with a phone | the page behind it was opened by its address |
| finishing a rebuild | only its plan was opened. The tests of tapeshelf do it with simulated tapes |
