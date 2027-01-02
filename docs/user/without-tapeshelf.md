# Reading a tape without tapeshelf

This page is for the day when tapeshelf is gone, or the NAS with it, and you have only the tapes. You do not need tapeshelf to read them. Your files are on the tape in the folders that they had, small ones in ordinary tar files, and nothing is encrypted.

If only tapeshelf or its catalog is gone, and you can install it again, that is easier: it reads its catalog back from the tapes. [Install](../install.md#recover-the-catalog-without-a-backup) says how.

The picture shows tapeshelf with made-up data, the household of its demo mode.

Do this once while nothing is lost, with one tape and one file. Then you know that your drive, your computer and LTFS work without the NAS.

## What you need

- A drive that reads the tape. The last two characters of the barcode on the label are its generation, such as `L5` for LTO-5. An LTO-5 tape can be read by a drive of LTO-5, LTO-6 or LTO-7. <!-- hardware: this comes from the specification of LTO; only an LTO-5 drive will be tried -->
- A computer with Linux, to which you can connect the drive.
- LTFS, a free program that shows a tape as a folder. The makers of the drives offer it, and its source is at <https://github.com/LinearTapeFileSystem/ltfs>.
- The programs `zstd`, `tar` and `sqlite3`. Every Linux has them or can install them.

## 1. Open the tape

Slide the write-protect switch of the cartridge to the closed lock. Then nothing can damage what is on the tape. Insert it, make an empty folder `/mnt/tape`, and run this as root:

```sh
ltfs -o devname=/dev/sg0 -o ro /mnt/tape
```

Your drive can have another name than `/dev/sg0`; `ltfs -o device_list` shows it. <!-- hardware: that this command opens a real tape, and how long that takes -->

You should see your folders in `/mnt/tape`, and one more: `_tapeshelf`. If LTFS refuses the tape, and the power has failed while it was written, go to [the end of this page](#if-ltfs-refuses-a-tape-after-a-power-cut), and do not repair it.

## 2. Read the README of the tape

Open `/mnt/tape/_tapeshelf/README.txt` in any editor. tapeshelf has written it for this very tape. It says what is on the tape and has all commands to get it back, with real names from this tape. If you can read it, follow it. The rest of this page shows the same way in short, so that you know what to expect.

Beside it are the manifest, which is the list of all files on this tape, and a copy of the catalog, which knows all your tapes. If the tape has photos, open `_tapeshelf/index.html` in a browser to look at small pictures of them. If it has a summary, `_tapeshelf/summary/index.html` shows what is on the tape. Both pages need no internet.

This is how tapeshelf shows the same tape, while you still have it:

![Files, By tape: the folders on tape T007, and on the right a box that names the manifest on the tape](screenshots/16-TapeFiles.png)

## 3. Find a file in the manifest

Say where the tape is and where the files go. There has to be enough room.

```sh
TAPE=/mnt/tape
OUT=$HOME/from-tape
mkdir -p "$OUT/files"
cd "$OUT/files"
```

Unpack the manifest, and look for a part of the name:

```sh
zstd -dc "$TAPE/_tapeshelf/manifest.csv.zst" > ../manifest.csv
grep -F 'receipt' ../manifest.csv
```

You should see a line for each file that fits. This one is shortened:

```text
pack,b,61,…,"family/documents/pack-0001.tar","family/documents/receipt-118.txt",…
```

The first word says how the file is on the tape. The first name in quotes is where it is on the tape, and the second one is the name that it had on the NAS. A spreadsheet opens the manifest too. If you see two lines with the same second name, the tape has two versions of the file. The current one has a 0 in the column `outdated`, whatever the names on the tape are.

## 4. Get the file back

If the line begins with `file`, the file is on the tape as it was. Copy it:

```sh
mkdir -p ../one
cp -p "$TAPE/family/videos/wedding.mp4" ../one/
```

If it begins with `pack`, the file is in a tar file with other small files. Give `tar` both names:

```sh
mkdir -p ../one
tar -xf "$TAPE/family/documents/pack-0001.tar" -C ../one 'family/documents/receipt-118.txt'
```

To be sure that a file is right, compare its checksum with the long one in its line of the manifest:

```sh
sha256sum ../one/family/documents/receipt-118.txt
```

If the line begins with `copy`, another file has the same content, and only that one was written; step 3 of the README says how to get it from there, and how to give it its own date. If it begins with `part`, see the next step.

For everything on the tape, or for all files of one snapshot, use step 4 of the README. It reads the tape from its beginning to its end. That is much faster than copying folder after folder. The files come back with their dates. <!-- hardware: how long it takes to read a full LTO-5 tape this way -->

A snapshot can need several tapes. The README of its tape says so at the top, with the numbers of the others, and step 4 then has one line such as `get T001` for each of them. Take out the tape, insert that one, mount it in the same place, and run the line. The commands stop if another tape is there, or none. You need only the list of the tape that has the snapshot, and not those of the others.

## 5. A file that is larger than a tape

Such a file is in pieces on several tapes, and you need all of them. Step 6 of the README finds the tapes, and its step 3 copies the pieces of one tape into the folder `../one/parts`. Do that with each tape, into the same folder. Then put the pieces together:

```sh
cat ../one/parts/* > ../one/joined
sha256sum ../one/joined
```

The last command has to print the checksum that the lines of the pieces have. If it does not, a piece is missing or damaged.

The joined file has the date of today. `touch -d DATE ../one/joined` gives it its own, with the date as it is in the column `modified` of the manifest.

## 6. Find the right tape

Any tape tells you about the others, because each has a copy of the catalog from the day on which it was last written. The tape that was written last knows most.

```sh
zstd -dc "$TAPE/_tapeshelf/catalog.db.zst" > ../catalog.db
```

It is a database of SQLite. Step 6 of the README has two questions for it, ready to paste: which tapes there are and where they were kept, and on which tapes a file is. Use those of the same tape, because the catalog can look different in another version of tapeshelf.

## 7. Take the tape out

Leave the folder of the tape in every terminal, and then:

```sh
umount /mnt/tape
```

Wait until it has ended before you eject the tape. <!-- hardware: how long umount takes with a real drive -->

## If LTFS refuses a tape after a power cut

If the power of the drive fails while it writes, the mark behind the last data can be missing on the tape. LTFS does not open such a tape any more, also not for reading only. The files that were there when it was last unmounted properly can still be read, as long as nobody writes to the tape.

> [!WARNING]
> Do not repair the tape, not with `ltfsck` and not with any other program. That has made such tapes unreadable. Slide the write-protect switch to the closed lock.

The simplest way is tapeshelf, also one that you install only for this. It reads the tape without LTFS, [brings the catalog back from it](troubleshooting.md#without-a-backup), and then [the files](restore.md#from-a-damaged-tape).

Without tapeshelf, `mt` and `dd` can read the tape on Linux. This is work by hand, file by file. You need the `mt` of the package `mt-st`, because others of that name cannot do all of this. Become root, and load the driver with `modprobe st`. <!-- hardware: these commands on a real tape without an end of data -->

1. Get the list of LTFS, which is in the first of the two parts of the tape:

   ```sh
   DRIVE=/dev/nst0
   mt -f $DRIVE stsetoptions can-partitions
   mt -f $DRIVE setblk 0
   mt -f $DRIVE setpartition 0
   mt -f $DRIVE rewind
   mt -f $DRIVE fsf 3
   dd if=$DRIVE bs=512k > index.xml
   tail -c 20 index.xml
   ```

   Be patient: if the drive does not find a place on the tape, it can search for more than a quarter of an hour before it gives up. The last command has to show `</ltfsindex>`. If it does not, the power has failed while the tape was unmounted, and only tapeshelf can look for another list.

2. Find a file by its name without the folders. Begin with the manifest, which says what is on the tape:

   ```sh
   sed -n '\|<name>manifest.csv.zst</name>|,\|</file>|p' index.xml | grep -E 'startblock|bytecount'
   ```

   A file is in one piece or in several. For each piece you should see two lines: `startblock` is the block at which it begins in the second part of the tape, and `bytecount` is how many bytes it has.

3. Tell the shell how to get a piece. A block has 512 KiB:

   ```sh
   mt -f $DRIVE setpartition 1
   get() { mt -f $DRIVE seek "$1" && dd if=$DRIVE bs=512k count=$((($2 + 524287) / 524288)) | head -c "$2"; }
   ```

4. Get it, with the two numbers of your file in the place of these. If there are more pieces, get them in their order, and write `>>` in the place of `>`:

   ```sh
   get 1234 56789 > manifest.csv.zst
   ```

5. Unpack the manifest as in [step 3](#3-find-a-file-in-the-manifest) above, and get the files that you need in the same way, with steps 2 and 4. For a small file, get the tar file that its line names. Compare each file with its checksum.

## If the README cannot be read

[What is on a tape](../tape-format.md) describes every file and every column, so that somebody can write a program for it. It is worth keeping a copy of that page and of this one where your tapes are. Even without the folder `_tapeshelf`, LTFS shows your files, and `tar` opens the packs.
