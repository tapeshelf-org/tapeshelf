# What is on a tape

This is the format that tapeshelf writes, version 1. A tape is meant to be readable in decades, by anybody who has a drive and standard tools. So this file is a promise: what it says about a version never changes.

Until tapeshelf has written its first real tape, the promise has not begun. Everything here is exercised on the simulated drive only.

Every tape has a file `_tapeshelf/README.txt` with commands that get everything back. Read that if you have a tape. Read this if you write a program.

## The volume

- A tape is one LTFS volume. Its name is that of the volume in tapeshelf, such as "Retro Games Vol. 1", and its barcode is the tape number, such as `T00007L5`.
- It has files of one collection.
- Everything of an item is on one tape, unless the item is a single file that is larger than a tape. A later tape can have more of an item only if its tape was closed before: new files, or single ones that could not be read or were not right at first.
- A tape that has the beginning of such a large file, but not its end, gets nothing more. See "Files that are larger than a tape".
- The files of the user are on the volume as they are, or in tar files, which are called packs. There is no compression and no encryption.
- Nothing is ever overwritten, except for the files of the folder `_tapeshelf`.

## Names

| What | Name on the tape |
| --- | --- |
| A file | Its path below the storage folder of the NAS, such as `games/ps5/Astro Bot/disc.bin` |
| A pack | `pack-0001.tar` and so on, in the folder of its item. The numbers go through the whole tape and have more digits from 10000 on |
| A file whose path is in use on the tape already | `_tapeshelf/versions/2/` and the path, then `3` and so on. The path is in use if an older version of the file is there, if it is a folder, or if a part of it is a file. Of two numbers with the same path, the larger one is newer |
| A part of a file that is larger than a tape | The path with `.part-` and the 15 digits of the byte at which the part begins, such as `movie.mkv.part-001425000000000`. If that is longer than 255 bytes, the end of the name before `.part-` is cut. A tape has several parts of a file. Sorted by name, all parts from all tapes are in their order |

Some files are always in a pack, whatever their size is, because a volume cannot have their name or tapeshelf needs it:

- a name with bytes that are not UTF-8, with control characters, or with more than 255 bytes;
- a name like that of a pack;
- everything in a folder `_tapeshelf` at the top of the storage folder, in capital or small letters.

A pack is a tar file in the pax format. The names in it are the paths below the storage folder. The content of each file begins at a multiple of 512 bytes. A pack also has the owner, the permissions without setuid and setgid, and the extended attributes of its files, as the manifest has them. Without them, a file in it belongs to user 0 and has the mode 0644. GNU tar restores the attributes with `--xattrs`.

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

The folder `versions` has content, see above. A program that copies a tape copies it, and writes the rest of `_tapeshelf` anew for the copy.

While tapeshelf writes a file, its name is `_tapeshelf/unfinished`. It gets its own name when it is complete, so no other file on the tape is a part of one. The file `unfinished` is left only when the writing was interrupted or the tape was full, and means nothing.

These names are reserved for later: `previews.zip`, `index.html`, `summary.jsonl.zst`, the folder `summary`, `REPLACED.txt` and `history`. A reader ignores every file that it does not know.

### When it is written

The folder is written right after the tape was formatted, and at the end of every job that adds something. The files are written under their names with `.new` at the end, `tape.json.new` as the last one. Then they take the place of the old ones, again `tape.json` as the last one. So a reader does this:

1. If there is a `tape.json.new`, and each file that it lists is there with the right size, as `NAME.new` or otherwise as `NAME`, that set is the valid one.
2. Otherwise `tape.json` and the files that it lists are.

Without an interruption there are no files with `.new`, except on a tape that was full right then. A tape with neither `tape.json.new` nor `tape.json` was not finished. Its files are good all the same.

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
| `copy` | 1 for the first copy of the volume, 2 for the second one |
| `full` | `true` if nothing more was going to be added. A volume can also be closed later, when the next one begins. Then its own tape still says `false` |
| `content` | What is on the tape |
| `content.files` | How many files, in packs or not. What the tape has of a file that goes on on other tapes counts as one |
| `content.bytes` | How many bytes these files have |
| `manifest_lines` | How many lines the manifest has, without its header |
| `files` | The other files of the folder |
| `files[].name` | The name without a folder |
| `files[].size` | The size in bytes |
| `files[].sha256` | The SHA-256 in hexadecimal digits |

### `manifest.csv.zst`

A table in CSV, in UTF-8, with a header. Each record is one line that ends with a line feed. The columns with names follow each other and are always in quotation marks, and a name never has a quotation mark in it. No other column has one. So a simple tool can divide a line at its quotation marks, and the part before the first one at the commas.

A reader finds the columns by their names in the header. Later writers can add columns at the end.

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
| `outdated` | 1 if this tape has content of a newer version of `path` too, otherwise 0 |
| `escaped` | 1 if the names of this line are escaped, otherwise 0 |
| `file` | The name on the tape: of the file itself, of its part, or of the pack |
| `path` | The path below the storage folder of the NAS |
| `written_as` | For the kind `copy`: the path under which the content was written. It is also the name in the pack |
| `item` | The path of the item to which the file belongs: the folder or the file that is never split across tapes, unless it is a single file that is larger than one |
| `owner` | The numbers of the user and of the group to which the file belonged, such as `1000:100` |
| `mode` | Its permissions as `chmod` takes them, such as `0644`. The first digit has setuid, setgid and sticky |
| `attributes` | Its extended attributes with names that begin with `user.`, see below |
| `part_sha256` | For a part of a file: the SHA-256 of these `length` bytes, in hexadecimal digits. Otherwise nothing |

| Kind | Meaning |
| --- | --- |
| `file` | `file` is the whole content |
| `pack` | The content is in the pack `file` |
| `part` | `file` is one part of the content |
| `copy` | The file at `path` was not written, because `written_as` has the same content: it is a duplicate, or the file was moved. The line says where that content is. These lines come right after the one of the file that was written |
| `unknown` | Something is on the tape that tapeshelf did not write, or that does not count and could not be deleted. `path` is the same as `file` |

Whatever the kind is, `length` bytes of `file` from `offset` on are the content or the part of it. A reader skips lines of a kind that it does not know.

If `escaped` is 1, `\\` in the names means a backslash and `\0` with three octal digits means the byte with that number. `printf %b` in a shell understands it. It is used for a line with a name that has control characters, quotation marks, or bytes that are not UTF-8. Otherwise a backslash is a backslash.

`owner`, `mode` and `attributes` have nothing if the user did not want to keep them, or if tapeshelf did not know them. They are those that the NAS had when it was scanned last. A file that was changed since has those of its version. The first tapes do not have these three columns.

`attributes` has `NAME=0sVALUE` for each attribute, with the value in base64 and one space between two of them. `setfattr -n NAME -v 0sVALUE` sets one on Linux. In a name, `\` with three octal digits means the byte with that number; it is used for spaces, quotation marks, commas, `=`, `\`, and everything that is not printable ASCII. Attributes can be missing: tapeshelf keeps at most 32 of a file, and at most 4096 bytes with their names.

A file that was deleted on the NAS still has its line. A path has a line for each of its versions of which the tape has the content.

### `catalog.db.zst`

The database of tapeshelf at that moment, so every tape lists all others. tapeshelf of the same version or a newer one can work with it. Its tables are not part of this promise, because they change with the versions of tapeshelf. The README has queries that work with the copy beside it.

Tapes are kept by other people at other places, so this is not in it: API tokens, the addresses for notifications, the commands that run before a snapshot, and the keys of repeated requests. Passwords are never in the catalog. Paths, names of places and hashes are in it.

## Versions of the format

`format_version` goes up when a reader of the older version would misunderstand something. A reader refuses a newer version and writes nothing to such a tape. These changes do not need a new version: another field in `tape.json`, another column at the end of the manifest, another kind of line, another file in the folder.

## Reading what others have written

Anybody can write a tape. A reader of tapeshelf:

- refuses a `tape.json` with more than 1 MiB, a line of the manifest with more than 256 KiB, and more lines than `manifest_lines`;
- gives a decompressor at most 128 MiB of memory, and writes no more of the catalog than the caller allows;
- refuses a `path` that is absolute or has a part that is empty, `.` or `..`;
- compares each file with its hash, and says what is damaged. What was read before the damage can still be used.
