# What is on a tape

This is the format that tapeshelf writes, version 1. A tape is meant to be readable in decades, by anybody who has a drive and standard tools. So this file is a promise: what it says about a version never changes.

The promise begins with version 1.0 of tapeshelf. A tape that an earlier version has written can differ from this file.

Every tape has a file `_tapeshelf/README.txt` with commands that get everything back. Read that if you have a tape. Read this if you write a program.

## The volume

- A tape is one LTFS volume. Its name is that of the volume in tapeshelf, such as "Retro Games Vol. 1", and its barcode is the tape number, such as `T00007L5`.
- It has files of one collection.
- Everything of an item is on one tape, unless the item is a single file that is larger than a tape. A later tape can have more of an item only if its tape was closed before: new files, or single ones that could not be read or were not right at first. In a chain of snapshots, a later tape has what changed in an item since; see "Tapes with snapshots".
- A tape that has the beginning of such a large file, but not its end, gets nothing more. See "Files that are larger than a tape".
- The files of the user are on the volume as they are, or in tar files, which are called packs. There is no compression and no encryption.
- Nothing is ever overwritten, except for the files of the folder `_tapeshelf`.

## Names

| What | Name on the tape |
| --- | --- |
| A file | Its path below the storage folder of the NAS, such as `games/ps5/Astro Bot/disc.bin` |
| A pack | `pack-0001.tar` and so on, in the folder of its item. The numbers go through the whole tape and have more digits from 10000 on |
| A file whose path is in use on the tape already | `_tapeshelf/versions/2/` and the path, then `3` and so on. The path is in use if an older version of the file is there, if it is a folder, or if a part of it is a file. A larger number was written for a newer version, but it does not say which version is the current one; see "The current version of a file" |
| A part of a file that is larger than a tape | The path with `.part-` and the 15 digits of the byte at which the part begins, such as `movie.mkv.part-001425000000000`. If that is longer than 255 bytes, the end of the name before `.part-` is cut. A tape has several parts of a file. Sorted by name, all parts from all tapes are in their order |

Some files are always in a pack, whatever their size is, because a volume cannot have their name or tapeshelf needs it:

- a name with bytes that are not UTF-8, with control characters, or with more than 255 bytes;
- a name like that of a pack;
- everything in a folder `_tapeshelf` at the top of the storage folder, in capital or small letters.

A pack is a tar file in the pax format. The names in it are the paths below the storage folder. The content of each file begins at a multiple of 512 bytes. A pack also has the owner, the permissions without setuid and setgid, and the extended attributes of its files, as the manifest has them. Without them, a file in it belongs to user 0 and has the mode 0644. GNU tar restores the attributes with `--xattrs`.

### The current version of a file

The manifest says which version of a file is the current one, and not the number in the name. It is the one whose lines have 0 in the column `outdated`. That is about this tape: a tape that was written later can have a newer version.

The two differ if a file was changed and later changed back. The tape has the first content A at the path of the file and the second content B in `_tapeshelf/versions/2`. When the file is A again, nothing is written, because the tape has A already. So the current version is at the path, and the version with the larger number is the outdated one.

The manifest is as old as the last job that wrote to the tape, and `written_at` in `tape.json` says when that was. If the file was changed back after that, the manifest still calls B the current version, and nothing on this tape can say otherwise. The next job that writes to the tape puts that right.

The numbers say something only if there is no usable manifest. Then the largest one is the best guess.

## Files that are larger than a tape

Such a file is an item by itself. It is cut at any byte, and its parts are files on consecutive volumes of the collection. To get it back, put all parts together in the order of their names.

- One tape has several parts of the file that follow each other. The end of a tape can come early, and then only the part that was being written is lost. How long a part is does not matter to a reader; tapeshelf takes a fiftieth of the tape.
- The manifest of each tape has a line for each part on it: `part_offset` and `length` say which bytes of the file it has, `size` and `sha256` are those of the whole file, and `part_sha256` is that of the part. So each tape can be checked without the others, and all parts with the same `sha256` belong together.
- The parts of one `sha256` cover the file from its first byte on without a gap. If the end is missing, the file was not finished, and the parts are worth nothing by themselves.
- If the file changes before its last part is written, it begins again. Parts of the older content can stay on a tape that was closed meanwhile. They have another `sha256`, or no `verified_at`.

With the standard tools, for a file with the hash `SUM` and a tape at `$TAPE`:

```sh
zstd -dc "$TAPE/_tapeshelf/manifest.csv.zst" | grep '^part,' | grep -F SUM   # for each tape: which parts it has
cat parts/* > file                                                           # all parts from all tapes, sorted by part_offset
sha256sum file                                                               # prints SUM again
```

The README of each tape with a part has the complete commands.

## The folder `_tapeshelf`

| File | Content |
| --- | --- |
| `tape.json` | What this tape is, the version of the format, and the size and the hash of the other files |
| `README.txt` | What this is and how to get the files back, for this very tape |
| `manifest.csv.zst` | One line for each file, compressed with zstd |
| `catalog.db.zst` | A copy of the whole catalog, an SQLite database, compressed with zstd |

A tape of the kind `photos` has more files, from the first photo on. No other tape has them. See "Tapes with photos".

| File | Content |
| --- | --- |
| `index.html` | A page with the previews of the photos, for any browser |
| `photos/` | The scripts and the style sheet of that page |
| `previews.zip`, `previews-2.zip` and so on | The previews as pictures |
| `previews.csv.zst` | Which photo has which preview, or why it has none |

A tape of a collection with an exporter has these, from the first summary on. An exporter is a program of the user that knows what the files are. See "Tapes with a summary".

| File | Content |
| --- | --- |
| `summary.jsonl.zst` | What the exporter has said about the files of this tape, compressed with zstd |
| `summary/` | A page that shows it in any browser, with the pictures |

The folder `versions` has content, see above. A program that copies a tape copies it, and writes the rest of `_tapeshelf` anew for the copy.

While tapeshelf writes a file, its name is `_tapeshelf/unfinished`. It gets its own name when it is complete, so no other file on the tape is a part of one. The file `unfinished` is left only when the writing was interrupted or the tape was full, and means nothing.

A tape to which the files of older tapes have moved has the folder `history`. `history/T001.csv.zst` is the `manifest.csv.zst` of the tape T001 as it was then, with the places of the files on that tape. It is missing if that tape could not give it. A copy of the new tape does not have this folder. Nothing needs it to read the files.

A tape in whose place there is another one can have the file `REPLACED.txt`. It is a text for a person and says which tape has the files now, and whether this one still counts as a copy. `tape.json` does not list it, because it is written later, after the last job of the tape, and nothing else on the tape changes then. Its first name is `REPLACED.txt.new`; a file with this name was not finished and means nothing. A reader does not need either of them, and a missing one proves nothing: a write-protected tape does not get it. A copy of the tape does not have it.

A reader ignores every file that it does not know.

### When it is written

The folder is written right after the tape was formatted, and at the end of every job that adds something. The files are written under their first names, which have `.new` at the end, `tape.json.new` as the last one. Then they take the place of the old ones, again `tape.json` as the last one. The first name of `summary/NAME` is `summary.new/NAME`, because the files in that folder can be those of somebody else, with any ending. So a reader does this:

1. If there is a `tape.json.new`, and each file that it lists is there with the right size, under its first name or otherwise under its own, that set is the valid one.
2. Otherwise `tape.json` and the files that it lists are.

A file that the new set has as it was is not written again and keeps its name. Files in `summary/` that the new set does not list are deleted before the first file gets its name, because a folder in the new set can have the name of a file in the old one. Then `tape.json.new` is complete already, so rule 1 holds.

Without an interruption there are no first names, except on a tape that was full right then. A tape with neither `tape.json.new` nor `tape.json` was not finished. Its files are good all the same.

### After a power cut

If the power of a drive fails while it writes, the tape can be left without an end of data, and LTFS does not mount it any more. The format needs nothing for that, and no file on the tape says it, because nothing can be written any more.

The tape still has everything from its last proper unmount: the index of LTFS in the index partition, the files that this index names, and with them a whole folder `_tapeshelf`. The index says for each file in which blocks of the data partition it is, and `block` in the manifest is the first of them. A block has 512 KiB, and the last one of a piece can be shorter. Everything that the interrupted session has written is behind these files, and a reader ignores it. If the power fails during the unmount itself, the index partition can be without a whole index. LTFS writes the same index to the data partition before that.

A program that reads such a tape must not write to it, not even a new end. The README says how to get a file with `mt` and `dd`.

### `tape.json`

A JSON object. Times are in UTC, as in RFC 3339. A reader looks at `format` and `format_version` first, and reads nothing else if it does not know the version.

| Field | Meaning |
| --- | --- |
| `format` | Always `tapeshelf` |
| `format_version` | 1 |
| `written_by` | The program and its version |
| `written_at` | When the folder was written |
| `tape` | The number of the tape, such as `T007` |
| `barcode` | The number as the barcode has it, such as `T00007L5` |
| `generation` | The LTO generation of the tape, such as 5 |
| `volume_uuid` | The UUID of the LTFS volume. If it is not that of the volume, the folder was copied from another tape |
| `volume_name` | The name of the volume |
| `formatted_at` | When the tape was formatted |
| `collection` | The collection on the tape |
| `collection.id` | Its id in tapeshelf, such as `retro-games` |
| `collection.name` | Its name, such as `Retro Games` |
| `collection.kind` | `archive`, `snapshot` or `photos` |
| `volume` | The number of the volume in the collection |
| `first_volume` | Only on a tape with the files of several volumes that were on older tapes: the first of them. `volume` is the last one, and all between them are there |
| `copy` | 1 for the first copy of the volume, 2 for the second one |
| `full` | `true` if nothing more was going to be added. A volume can also be closed later, when the next one begins. Then its own tape still says `false` |
| `incomplete` | Only on a tape to which the files of older tapes were still moving: `true`. These tapes are the ones that count, whatever this one has |
| `content` | What is on the tape |
| `content.files` | How many files, in packs or not. What the tape has of a file that goes on on other tapes counts as one |
| `content.bytes` | How many bytes these files have |
| `manifest_lines` | How many lines the manifest has, without its header |
| `photos` | Only on a tape with the page `index.html`: how many photos and videos that page has |
| `photos.files` | How many there are, also those with the same content |
| `photos.previews` | How many of them have a preview |
| `summary` | Only on a tape with a summary: what it is |
| `summary.exporter` | The name of the exporter |
| `summary.exporter_version` | Its version, or nothing |
| `summary.generated_at` | When the exporter put it together |
| `summary.entries` | How many entries `summary.jsonl.zst` has |
| `summary.pictures` | How many of them have a picture on this tape |
| `summary.own_view` | `true` if the exporter has made the page in `summary/`, `false` if it is that of tapeshelf |
| `snapshots` | Only on a tape with snapshots: all of them, the oldest first. See "Tapes with snapshots" |
| `snapshots[].number` | Its number on this tape, from 1 on. The column `snapshots` of the manifest has these numbers |
| `snapshots[].taken_at` | When the folders were as the snapshot has them |
| `snapshots[].full` | `true` if every file was written for it. The first one of a chain always has `true`, and the first one on a tape only if the tape begins a chain or got a full copy |
| `snapshots[].files` | How many files it has, on this tape and on the tapes in `needs` together |
| `snapshots[].needs` | The numbers of the other tapes that have files of it, the earliest one first. Each of them is in `chain.tapes`. Missing if this tape has everything |
| `snapshots[].files_here` | How many of its files are on this tape itself |
| `snapshots[].bytes` | How many bytes were written for it |
| `snapshots[].new` | How many of its files were not in the snapshot before, which can be on another tape |
| `snapshots[].changed` | How many files were there with another content or another time |
| `snapshots[].deleted` | How many files of the snapshot before it does not have, because they were deleted |
| `snapshots[].left_out` | How many files were there and are not in the snapshot, because they could not be read or were changed at that moment. On a tape of copy 2 or 3, also those that had changed before they were written to it. The manifest does not name them, but the copy of the catalog on the tape knows them |
| `chain` | Only on a tape of a collection of the kind `snapshot`: which tapes belong together. See "A chain on several tapes" |
| `chain.tape` | The place of this tape in its chain, from 1 on |
| `chain.tapes` | The tapes of the chain up to this one, in the order in which they were written. This one is the last |
| `chain.tapes[].tape` | The number of that tape, such as `T007` |
| `chain.tapes[].barcode` | Its barcode |
| `chain.tapes[].volume` | The number of its volume in the collection |
| `chain.tapes[].volume_uuid` | The UUID of its LTFS volume. This decides whether a tape is the one that is meant |
| `chain.may_take` | How many tapes the chain could have when this was written. It does not say that they exist |
| `chain.unfinished` | `true` if the tape was full while a snapshot was written to it. This tape does not have that snapshot, but files of it. The next tape of the chain has it, if there is one |
| `files` | The other files of the folder, without those in `versions` |
| `files[].name` | The name in the folder. It has no folder itself, except for `photos/` and `summary/`, below which there can be more folders |
| `files[].size` | The size in bytes |
| `files[].sha256` | The SHA-256 in hexadecimal digits |

### `manifest.csv.zst`

A table in CSV, in UTF-8, with a header. Each record is one line that ends with a line feed. The columns with names follow each other and are always in quotation marks, and a name never has a quotation mark in it. No other column has one. So a simple tool can divide a line at its quotation marks, and the part before the first one at the commas.

A reader finds the columns by their names in the header. Later writers can add columns at the end.

tapeshelf reads a list only up to a number that cannot be true: more than 2^50 in `block`, `offset`, `length`, `size` or `part_offset`, more than 2^31 in `version`, or files with more than 2^56 bytes together. The list counts as damaged then.

| Column | Meaning |
| --- | --- |
| `kind` | What the line is about, see below |
| `partition` | The LTFS partition in which `file` is, `a` or `b`. Nothing for an empty file |
| `block` | The block at which `file` begins there. Reading in this order never winds back |
| `offset` | The byte of `file` at which the content begins. 0 if it is not in a pack |
| `length` | How many bytes the content has there |
| `size` | The size of the whole file. It differs from `length` only if the tape has a part of it |
| `part_offset` | The byte of the whole file at which this part begins, otherwise 0 |
| `sha256` | The SHA-256 of the whole file, in hexadecimal digits. Nothing for the kind `unknown` |
| `modified` | When the file was changed the last time, in UTC, as exactly as the NAS says it |
| `written_at` | When it was written to this tape |
| `verified_at` | When it was read back from this tape the first time. Nothing if it was not |
| `version` | The number of the version of the file at `path`, from 1 on. The catalog has the same numbers. 0 for the kind `unknown` |
| `outdated` | 1 if this tape has content of a newer version of `path` too, otherwise 0. This column decides which version is the current one, and not the number in `file`; see "The current version of a file" |
| `escaped` | 1 if the names of this line are escaped, otherwise 0 |
| `file` | The name on the tape: of the file itself, of its part, or of the pack |
| `path` | The path below the storage folder of the NAS |
| `written_as` | For the kind `copy`: the path under which the content was written. It is also the name in the pack |
| `item` | The path of the item to which the file belongs: the folder or the file that is never split across tapes, unless it is a single file that is larger than one |
| `owner` | The numbers of the user and of the group to which the file belonged, such as `1000:100` |
| `mode` | Its permissions as `chmod` takes them, such as `0644`. The first digit has setuid, setgid and sticky |
| `attributes` | Its extended attributes with names that begin with `user.`, see below |
| `part_sha256` | For a part of a file: the SHA-256 of these `length` bytes, in hexadecimal digits. Otherwise nothing |
| `snapshots` | The numbers of the snapshots on this tape in which the file at `path` had this content, such as `1-3 5` for 1, 2, 3 and 5. Nothing on a tape without snapshots, and for a content that is in none. See "Tapes with snapshots" |
| `tape` | For the kind `earlier`: the number of the tape that has the content, which is one of `chain.tapes` before this one. Nothing on every other line. If it names another tape, the manifest is damaged |

| Kind | Meaning |
| --- | --- |
| `file` | `file` is the whole content |
| `pack` | The content is in the pack `file` |
| `part` | `file` is one part of the content |
| `copy` | The file at `path` was not written, because `written_as` has the same content: it is a duplicate, or the file was moved. The line says where that content is. These lines come right after the one of the file that was written. A path that the file has left, and under which no tape has anything, has no line, unless a snapshot on this tape has it. The first tapes can have such lines |
| `unknown` | Something is on the tape that tapeshelf did not write, or that does not count and could not be deleted. `path` is the same as `file` |
| `earlier` | A snapshot on this tape has the file at `path`, but only an earlier tape of the chain has its content: the one in the column `tape`. See "A chain on several tapes" |

Whatever the kind is, `length` bytes of `file` from `offset` on are the content or the part of it, for `earlier` on the tape in the column `tape`. A reader skips lines of a kind that it does not know.

If `escaped` is 1, `\\` in the names means a backslash and `\0` with three octal digits means the byte with that number. `printf %b` in a shell understands it. It is used for a line with a name that has control characters, quotation marks, or bytes that are not UTF-8. Otherwise a backslash is a backslash.

`owner`, `mode` and `attributes` have nothing if the user did not want to keep them, or if tapeshelf did not know them. They are those that the NAS had when it was scanned last. A file that was changed since has those of its version. The first tapes do not have these three columns.

`attributes` has `NAME=0sVALUE` for each attribute, with the value in base64 and one space between two of them. `setfattr -n NAME -v 0sVALUE` sets one on Linux. In a name, `\` with three octal digits means the byte with that number; it is used for spaces, quotation marks, commas, `=`, `\`, and everything that is not printable ASCII. Attributes can be missing: tapeshelf keeps at most 32 of a file, and at most 4096 bytes with their names.

A file that was deleted on the NAS still has its line. A path has a line for each of its versions of which the tape has the content.

### `catalog.db.zst`

The database of tapeshelf at that moment, so every tape lists all others. tapeshelf of the same version or a newer one can work with it. Its tables are not part of this promise, because they change with the versions of tapeshelf. The README has queries that work with the copy beside it.

Tapes are kept by other people at other places, so this is not in it: API tokens, the addresses for notifications, the settings of the sign-in, the commands that run before a snapshot and what they have printed, and the keys of repeated requests. Passwords are never in the catalog. Paths, names of places and hashes are in it.

## Tapes with snapshots

A tape of a collection of the kind `snapshot` has one or more snapshots: the folders of the collection as they were at different times. They belong to a chain, which is on one tape or on several that were written one after the other. The first snapshot of a chain is a full copy. For a later one, a tape gets only the files whose content no tape of the chain has, or everything again if the user wants that. So a snapshot can be put together from its own tape and the tapes in its `needs`, and never needs a tape that was written later.

If the collection keeps two copies, the second one is another chain, which was written from the NAS after the first one, and not a copy of the tape. Both have the same snapshots with the same `taken_at`, but their tapes may begin with different ones, so one snapshot can have another number on each. A file that had changed between the two writes is only on the tape of the first copy, and `left_out` of the second one counts it. Everything in this section is true for each of the two chains alone, and a tape names only tapes of its own chain. The two can be divided among their tapes in different ways.

There is no other layout for them. The files have the names that they have on every tape: the first version of a file is at its path, and later ones are in `_tapeshelf/versions`. What belongs together is only in the manifest of the tape that has the snapshot:

- Snapshot N is all lines that have N in the column `snapshots`, also those of the kind `earlier`. `length` bytes of `file` from `offset` on are the file at `path`, as in every manifest. Nothing has to be put on top of something else. These lines have as many different paths as `snapshots[].files` says. If there are fewer, the manifest is damaged.
- A file that did not change is in many snapshots, and its line has all of their numbers. A file that was moved or that has a duplicate has a line of the kind `copy` for each path.
- A file that was deleted does not have the numbers of the snapshots after that. It still has its line, so nothing says "deleted" besides the missing number and `snapshots[].deleted`.
- If a content was written twice, such as for a full copy, there are several lines with the same `path`, `sha256` and numbers. Each of them will do.
- A content without a number is the rest of a job that was cancelled, or belongs to a snapshot that is on the next tape; see `chain.unfinished`.

Example: `report.txt` was changed before snapshot 3 and deleted before snapshot 5.

| file | path | snapshots |
| --- | --- | --- |
| docs/report.txt | docs/report.txt | 1-2 |
| _tapeshelf/versions/2/docs/report.txt | docs/report.txt | 3-4 |

The tape describes a snapshot only after everything that was written for it was read back from the tape. If the tape ends before that, the snapshot is on the next tape, and this one keeps those that it had. If the chain goes on there, what this tape has got for the snapshot stays, and the next tape needs it. Otherwise the snapshot goes as a whole on the next tape, which begins another chain.

With the standard tools, the files of snapshot 3 of a tape at `$TAPE`:

```sh
zstd -dc "$TAPE/_tapeshelf/manifest.csv.zst" | awk -F'"' -v n=3 '{ split($9, e, ","); m = split(e[6], r, " ");
  for (i = 1; i <= m; i++) { c = split(r[i], to, "-"); if (n >= to[1] + 0 && n <= to[c] + 0) print (e[7] == "" ? "this tape" : e[7]) ":", $2, "has", $4 } }'
```

The README of each tape with snapshots has the complete commands, also for the names that are escaped and for all tapes of the chain.

### A chain on several tapes

Tape 2 of a chain does not have what tape 1 has. So its manifest says for each file of its snapshots that only an earlier tape has where that is, in a line of the kind `earlier`:

- `partition`, `block`, `offset`, `length`, `file`, `written_at` and `verified_at` are about the tape in the column `tape`. The other columns mean the same as in every line: `path`, `size`, `sha256`, `modified`, `version` and `snapshots`, whose numbers are those of the snapshots on this tape. `outdated` is 1 if this tape has content of a newer version of `path`.
- `written_as` is the path under which the content was written, if that is another one, as for the kind `copy`. A line of the kind `earlier` does not say whether `file` is a pack.
- The file is not on this tape. `content` in `tape.json` does not count it, `manifest_lines` does. A program that checks or copies this tape ignores these lines, and so does one that asks what is on it.
- There is one such line for each path and content. If several earlier tapes have the content, it names the newest one of them. If this tape has it too, there is no such line.
- These lines come after all others, by the order of the tapes in `chain.tapes` and then by the place there. So whoever reads them in this order needs each tape once and never winds back.
- `length` can be less than `size` in a later version of the program: then the line is about a part of the file, as for the kind `part`. Version 1 of the format allows it, but no program has written it yet.

Example: the third tape of a chain, with one snapshot. `needs` of the snapshot is `["T001", "T002"]`, and `files_here` is 1.

| kind | file | path | snapshots | tape |
| --- | --- | --- | --- | --- |
| file | docs/plan.txt | docs/plan.txt | 1 | |
| earlier | docs/pack-0001.tar | docs/letter.txt | 1 | T001 |
| earlier | docs/report.txt | docs/report.txt | 1 | T002 |

Only the tapes before a tape are in its `chain`. Nothing on a tape says which ones came after it. The copy of the catalog on the newest tape knows all of them.

A tape is never written again after the next one of its chain has begun. And if it was full, there can be no room for a new description. Then the old one stays, which is whole but does not have the files that the last job wrote. So:

- To get a snapshot, use the manifest of the tape that has it, and never that of an earlier tape. It has every file that the snapshot needs, with its place, also those that the earlier tape does not list itself.
- To find out whether the manifest of a tape is complete, compare it with the volume. Every file of the volume outside `_tapeshelf`, and every one in `_tapeshelf/versions`, is in the column `file` of a line that is not of the kind `earlier`. If one is not there, the job that wrote it could not describe the tape any more. Nothing else on the tape says so. An empty file can have a line with another name.

## Tapes with photos

Besides the photos themselves, such a tape has small previews of them, made by tapeshelf: JPEG files whose longer side is 96 to 400 pixels, without any metadata. Where a photo was taken is neither in a preview nor in any file of this section. Of a video, the preview shows one frame.

The manifest, the catalog and `README.txt` matter more than the previews. So all files of this section are written after a description without them is complete. If there is not enough room on the tape, some photos have no preview, the older ones first. If even the page has no room, the tape has only the files that every tape has, or the page of an earlier job.

### `previews.zip`

A preview has the name `SHA256.jpg`, with the hash that the photo has in the manifest. So photos with the same content have one preview, and no name of the user is in the file. The previews are stored without another compression. Each zip file has at most 50,000 previews and about 2 GB, so it does not need ZIP64.

A tape does not get the space of a replaced file back. So a zip file is never written again: each job that adds photos adds a zip file with the new previews, with the next number. A preview stays as it is, also if the size of the previews in tapeshelf changes later.

### `previews.csv.zst`

A table in CSV like the manifest, with the same rules. It has one line for each photo and video on the tape, the newest one first. Photos that were moved or have a newer version on the same tape are there only in their last place.

| Column | Meaning |
| --- | --- |
| `sha256` | The hash of the photo, as in the manifest |
| `preview` | The zip file with the preview. Nothing if there is none |
| `pictures` | The script in `photos/` that has the same preview for the page |
| `picture` | Its place in that script, from 0 on |
| `missing` | Why there is no preview, see below. Nothing if there is one |
| `taken` | When the photo was taken, as a clock there showed it, without a time zone. If the photo does not say it, when the file was changed the last time |
| `escaped` | 1 if the path is escaped, as in the manifest |
| `path` | The path below the storage folder of the NAS |

| Reason in `missing` | Meaning |
| --- | --- |
| `not_made` | tapeshelf had not made it when the tape was written. tapeshelf does not read the files of a cloud storage for previews, for example |
| `unreadable` | None can be made, because the file is damaged or of a kind that tapeshelf does not know |
| `elsewhere` | tapeshelf had it only on another tape |
| `no_room` | The tape was too full |

The next job that adds something to the tape tries it again for these photos.

### The page

`index.html` works from the tape and from any copy of it, without a server and without internet. It forbids the browser to load anything but its own files. A browser does not let such a page read a file next to it, not even `previews.zip`, but it may load a script. One page with all pictures in it would be too large to open. So the photos and their pictures are in scripts, and the page loads those that it needs for what somebody looks at.

| File | Content |
| --- | --- |
| `index.html` | The months with the numbers of their photos, and the numbers of the scripts with the photos |
| `photos/page-HASH.css`, `photos/page-HASH.js` | The looks and the program of the page. They are written again only when another version of tapeshelf has others |
| `photos/list-NNNN.js` | Up to 5,000 photos. It calls `tapeshelf.photos(NNNN, [photo, …])`, and the photos are in the order of `previews.csv.zst` |
| `photos/pictures-NNNN.js` | About 3 MB of pictures. It calls `tapeshelf.pictures(NNNN, ["…", …])` with the previews in base64 |

A photo in a list is an array: the path, the size in bytes, when it was taken, the seconds of a video or 0, the number of the script with its picture or 0, the place in it, and the reason why there is none. If it is not simply at its path on the tape, these follow: `kind` and `file` as in the manifest, but never `copy`, and for a pack the path in it. A byte of a name that is not UTF-8 is replaced by U+FFFD, so the manifest has the last word about names.

The numbers in `photos/` go up with each file and are never used again. The scripts with pictures stay when photos are added, for the same reason as the zip files. The others are small and written anew.

So each preview is on the tape twice, and a photo needs about 2.4 times the size of its preview. With 12 KB for a preview of 256 pixels, that is 29 MB for 1,000 photos, which have about 5 GB themselves. If each job wrote one zip file with all previews again, 300 jobs with 1,000 photos each would use 540 GB for the zip files alone. This way, the previews take 9 GB, and the lists, which are written anew each time, about 6 GB.

While `index.html` and `previews.csv.zst` are replaced, they have `.new` at the end, as every file of the folder. The files with a number or a hash have their names at once, because `tape.json` says which of them count. A file that it does not list is the rest of an interrupted job, and the next job deletes it.

## Tapes with a summary

An exporter says what the files of a collection are: that a folder is a film with a title, a year and a poster, for example. [exporters.md](exporters.md) is the contract with it. A tape has the entries of everything that is on it, from any version of a file, and of nothing else. An entry can be about a folder of which the tape has only a part. No entry says that the exporter did not know the file.

As on tapes with photos, all of this is written after a description without it is complete. If there is not enough room on the tape, some entries have no picture, those with the last titles first. If even the entries have no room, or something else goes wrong, the tape keeps the summary that it had, or has none. It also keeps it if the collection has no exporter any more. A summary is from one moment, so it can be older than the rest of the folder, and then it does not have the files that came last. `generated_at` says from when it is.

### `summary.jsonl.zst`

JSON Lines in UTF-8: the first line is the header, each other line an entry, sorted by `path`. Both are as in [exporters.md](exporters.md#the-header), "The header" and "An entry", with these differences:

- The header has two keys more: `collection` and `tape`, each with `id` and `name`.
- `picture` of an entry is where its picture is in the folder `_tapeshelf`: the script, then `#`, then the id of the picture in it, such as `summary/pictures-001.js#1d0c…`. It is missing if the tape has no picture for the entry.

### The page in `summary/`

`summary/index.html` works from the tape and from any copy of the folder `summary`, without a server and without internet. The page is that of tapeshelf, or one that the exporter has brought. In that case `own_view` is `true`, and the files are exactly those of the exporter. Such a page can be a program of anybody.

[exporters.md](exporters.md#a-view), "A view", has the contract between the page and its data, so that both can be read by other programs:

- `data.js` calls `tapeshelfSummary({…})` with the entries. Those with the same `group` are versions of one thing, and the page of tapeshelf shows them as a stack.
- `pictures-001.js` and so on call `tapeshelfPictures(FILE, {ID: "data:image/jpeg;base64,…", …})`. The pictures are JPEG files with at most 400 pixels on the longer side.
- `pictures-list.csv` is for the next job and not for the page. It is a table with the header `id,file`, and says for each picture in which script it is.

All other files belong to the page. Each can be in a folder. Its name has only the letters a to z and A to Z, digits, `.`, `_` and `-`, and no part of it begins or ends with `.`.

A file with pictures is never written again, because a tape does not give its space back. Each job that adds something puts the new pictures into files with the next numbers. A picture stays although its entry is gone, and counts again if the entry comes back. Everything else is small, and is written again only if it is not the same as before.

## Versions of the format

`format_version` goes up when a reader of the older version would misunderstand something. A reader refuses a newer version and writes nothing to such a tape. These changes do not need a new version: another field in `tape.json`, another column at the end of the manifest, another kind of line, another file in the folder.

## Reading what others have written

Anybody can write a tape. A reader of tapeshelf:

- refuses a `tape.json` with more than 16 MiB, a line of the manifest with more than 256 KiB, and more lines than `manifest_lines`;
- gives a decompressor at most 128 MiB of memory, and writes no more of the catalog than the caller allows;
- refuses a `path` that is absolute or has a part that is empty, `.` or `..`, and a name in `summary/` that no page can have;
- compares each file with its hash, and says what is damaged. What was read before the damage can still be used.
