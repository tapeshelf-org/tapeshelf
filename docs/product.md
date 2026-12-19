# tapeshelf — product spec

tapeshelf is a self-hosted manager for a home LTO tape archive. It runs as one Docker container on a NAS, decides what goes on which tape, writes and verifies tapes, keeps a catalog of every file ever archived, tracks copies and where they physically are, and restores files. This file records the product decisions made while designing the UI. The 35 mockups in `design/` show every screen; where this file and a mockup disagree, this file wins.

## Who it is for

- One household per instance. There are no user accounts, roles or passwords.
- Sign-in is handled by an external reverse proxy (Authelia, Authentik, oauth2-proxy) that passes `Remote-User`. tapeshelf only trusts that header from `TAPESHELF_TRUSTED_PROXY`.
- Scripts and home automation use API tokens with scopes.
- Someone who wants two separate libraries runs two instances at different addresses, each with its own tape-number prefix so their tapes never share a number.
- The tool is generic. It never assumes what the files are (games, photos, documents); the sample data in the mockups is only sample data.

## Hardware assumptions

- 1–2 LTO drives on SAS. The reference setup is an HP Ultrium 3000 (LTO-5, 1.5 TB, about 140 MB/s); the migration screens assume a later LTO-7 drive (6 TB, about 300 MB/s).
- Generation compatibility: a drive writes its own generation and one older, and reads two older (LTO-8 reads only LTO-7 and LTO-8). The Drives screen shows the table.
- No tape libraries or autoloaders in v1: a human inserts every tape.
- Tapes are LTFS-formatted so any LTFS drive can read them without tapeshelf.

## Collections

A collection is a set of folders under `/storage` that share their own tapes and one way of being written. A tape never holds two collections. There are three kinds, fixed once anything is on tape:

| Kind | What it does | Typical use |
| --- | --- | --- |
| Archive | Every file that ever appeared is kept. New files go to the open volume until it is full, then Vol. N+1 starts. | Things that arrive and don't change |
| Snapshot | Each tape starts with one full copy; later snapshots add only what changed (deletions recorded). The whole chain lives on one tape; when the next snapshot won't fit, a new chain starts on a new tape. | Work in progress you may want to roll back |
| Photos | An Archive plus a small preview of every image and video, kept in tapeshelf and on each tape. | Photos and home videos you look for by eye |

### Items

- An item is the unit that is never split across tapes: a file or folder at a configurable depth (1–3 levels), or any folder containing a `.tapeshelf-item` file.
- Changing the depth re-plans only what isn't on tape yet.
- Small files are packed into tar packs (defaults: files under 1 MB, packs up to 1 GB, both configurable). A pack never mixes items. Restoring one small file reads only its bytes inside the pack.
- The only thing ever split is a single file bigger than a whole tape; it continues on the next volume and both tapes say so.

### Filling tapes

- A new volume starts when a threshold has piled up (e.g. 200 GB waiting), or when the user presses "Start now anyway".
- A volume stays open while it has more than a threshold free (default 50 GB); below that it is closed for good and can be copied.
- If the next item doesn't fit, smaller items of the same collection fill the gap first (configurable).
- Duplicates are skipped only inside a collection, so restoring one collection never needs another collection's tapes.

### Copies, places, trips

- Each collection keeps 1 or 2 copies (3 allowed by the API). Copy 2 lives at another place (e.g. "Family house").
- Full volumes are copied tape to tape; an open volume is copied when it closes. Snapshot collections keep their second copy as a separate chain written from the NAS.
- Places are names only, no addresses. Trips move tapes between places: plan, "Mark as packed", "Confirm arrival" (also by scanning the QR on the case).
- Copy numbering: original + 100 (T106 is copy 2 of T006, T206 copy 3) or "next free" — set in Settings › Catalog.
- Overview and Places & trips show how much data has every copy in one place.

## Tapes

- Tape numbers are assigned when a tape is first written, never reused: prefix + digits, default `T` + 3 (`T007`). Barcode/VOLSER is `T00007L5` (media ID per generation: L5, L6, L7, M8, L8).
- States: open, full, check due, lost, damaged, destroyed, replaced, retired.
- Every tape is checked (read back) once a year by default.
- A tape can be marked lost, damaged (tapeshelf reads what it still can) or destroyed. tapeshelf then shows where every file still exists (NAS, other copy, nowhere) and can rebuild the volume onto a new tape with the same name.
- Blank tapes are counted by hand ("Blank tapes on the shelf"); the plan says how many to buy.

### What is on every tape

`/_tapeshelf/` holds:

- `README.txt` — what this is and how to get files back without tapeshelf;
- `manifest.csv.zst` — one line per file: path, size, date, sha256, item, block or pack and offset;
- `catalog.db.zst` — a copy of the whole catalog as of that write;
- for Photos tapes: `previews.zip` and a standalone `index.html` (the same month grid, by file name).

The cartridge memory (MAM) gets the volume name, e.g. "Retro Games Vol. 1". The on-tape format has its own `format_version`.

## Writing and verifying

- One job runs per drive at a time. When the next job needs another tape, the job waits and the user gets a notification naming the tape.
- Every write is read back and compared with sha256 before the files count as archived.
- A power cut loses at most the minutes since the last LTFS index sync; the job resumes from the last synced file.
- A tape with data on it is never overwritten unless the user types ERASE. A write-protected tape is ejected with a note. A cleaning cartridge just cleans. A tape from the catalog inserted when a blank one is wanted is ejected.
- Files are never deleted from the NAS by tapeshelf.

## Catalog and metadata

- The catalog lives in `/data` (SQLite) and knows every file ever archived, every version, where it is on tape and whether it is still on the NAS. Around 300 bytes per file; the sample install has 509,871 files and a 180 MB catalog.
- Per file: path, item, size and mtime, sha256, tape location, versions, seen on the NAS, last check; optional owner and permissions, MIME type from contents, extended attributes; photo and video details (date taken, camera, length, GPS optional) only in Photos collections.
- The catalog is backed up nightly to the NAS (keep last 30) and copied to every tape. If `/data` is lost, the newest catalog is rebuilt from any tape plus the tapes written after it (Recovery screen).
- Change detection by size and mtime, then sha256. Moved or renamed files with the same content are recorded in the catalog only, not written again.

## Photos and previews

- Preview size is chosen per collection: 96, 160, 256 or 400 px (about 2, 5, 12 or 30 KB each).
- How long previews stay in tapeshelf is set per collection: all, last 10/5/1 years, or none. Older previews are read back from tape on demand (about 10 s).
- Previews are stored in a separate `/data/previews.db` and on each tape; they can be deleted from tapeshelf without touching tapes.
- RAW files (e.g. NEF): use the embedded JPEG. Videos: one frame.
- Saving GPS location is off by default.

## Labels

- What matters is that the human-readable number on the cartridge label matches the one on the case label, so tapes don't end up in the wrong case. Barcodes are optional (only for autoloaders).
- Labels are printed as an exact-scale PDF on A4 label sheets people can buy. Sizes, margins, gaps, columns/rows and a printer offset are adjustable; "start at label N" uses partly used sheets.
- Cartridge label ideal size is 79 × 17 mm (same for every LTO generation); 70–79 × 15.9–17 mm is fine; never larger than 79 × 17 mm. A common stock is 70 × 16.9 mm, 51 per A4 sheet (3 × 17).
- With a barcode: Code 39, 600 dpi, narrow bar 9 dots (0.381 mm), wide 25 dots, full code about 65.7 mm, label at least 68 mm wide.
- Case labels: no standard. Default stock 99.1 × 67.7 mm, 8 per A4 (2 × 4). They show number, collection, volume, contents summary and a QR code; where a tape lives is not printed (it changes with every trip).
- Copies say so on both labels: "T101 · copy 2 of T001".

## Notifications

- Channels: ntfy, email (SMTP), and any service via shoutrrr-style URLs.
- Configured by docker-compose environment variables; a value set by env wins and shows locked in the UI. Secrets only via `*_FILE`.
- Events: tape needs changing, a problem (repeated every morning while open), job finished (only if it ran longer than N min), check or copy due, weekly summary. Quiet hours; tape changes wait for the morning, problems are sent anyway.

Environment variables used by the mockups:

```
TAPESHELF_NTFY_URL            # e.g. https://ntfy.sh/ts-7f3a
TAPESHELF_NTFY_TOKEN_FILE
TAPESHELF_SMTP_URL            # smtps://me@smtp.example.org:465
TAPESHELF_SMTP_PASSWORD_FILE
TAPESHELF_MAIL_TO
TAPESHELF_NOTIFY_URLS         # extra shoutrrr URLs
TAPESHELF_TRUSTED_PROXY       # e.g. 172.20.0.0/16
TAPESHELF_USER_HEADER         # default Remote-User
```

Docker device access without a restart for new drives:

```yaml
devices:
  - /dev:/dev
device_cgroup_rules:
  - "c 9:* rmw"    # st / nst tape devices
  - "c 21:* rmw"   # sg, for drive logs
```

## Setup and first day

1. Drive found and tested.
2. Storage: `/storage` (NAS shares, local or network mounts) and `/data` (catalog) mounted.
3. Your data: tapeshelf scans `/storage` and suggests collections; the user adds, edits or leaves folders out.
4. Plan: the order of writing (drag or arrows; the top collection goes on tape 1), "Later" per collection, blank tapes needed, reminders.
5. First tape: insert a blank tape → it becomes T001. "Start writing tape 1" or "Skip, I'll insert it later".

Both buttons end setup and open Overview in its first-day state: a "Setup is done" card with a short checklist (notifications tested, print labels, buy tapes), the plan shown as dashed volumes, and the drive card writing T001 (or, if skipped, saying "Insert a blank tape to start").

## Drive changes and migration

- A new drive is detected automatically. The user chooses "keep both drives" (old one finishes its volumes and makes copies) or "the new drive replaces it".
- Per collection the plan says what changes (e.g. open LTO-5 volume finishes on LTO-5, next volume on LTO-7; snapshot chains start fresh on the new generation).
- Optional migration copies whole collections onto new-generation tapes, verifies every file against the catalog, then replaces the old tapes in the library. Old tapes get "replaced" in the cartridge chip, a `REPLACED.txt`, and a sticker; they can become copy 2 or be retired.

## Deliberately not in v1

- User accounts and roles.
- Encryption (users encrypt before archiving).
- Tape libraries / changers.
- Several libraries in one instance.
- Uploading data through the API; sources are mounts under `/storage`.

## About the sample data

The mockups show an install that has run for a year (Dec 18, 2026): 11 tapes, 6 collections (PS5, PS4, Retro Games, Photos, Family archive, Projects & docs). PS5 and PS4 keep 2 copies only to show the feature. When implementing, default to 2 copies for what can't be replaced (Photos, Family archive), and treat all sample names and numbers as fixtures, not product rules.
