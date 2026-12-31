# tapeshelf

**Your home archive on LTO tape, without the bookkeeping.** tapeshelf runs in one Docker container on your NAS. It plans the tapes, writes and verifies them, knows where every file and every copy is, and brings files back.

<!-- Delete this comment and the next line with the release of version 1.0. -->
**This is a private preview: version 1.0 is not out yet.**

**[Try the demo](https://demo.tapeshelf.org)** · **[Install](docs/install.md)** · **[User guide](docs/user/README.md)** · **[API](docs/api.md)**

![The page Overview: collections with their tapes, what waits to be written, and which tape to insert next](docs/images/overview.webp)

## What tapeshelf does

- **Plans.** Put folders into collections. A nightly scan finds what is new, and Overview says which tape to insert and when to buy more.
- **Writes and verifies.** Every file is read back from the tape before it counts as archived.
- **Finds and restores.** Search all files without a tape. Restore a file, a month of photos, or a folder as it was on a date.
- **Keeps copies.** Second copies, tapes in another house, and printed labels.
- **Watches over the tapes.** A yearly check of each tape, and a rebuild when one is lost or damaged.
- **Does not lock you in.** Tapes are plain LTFS with a copy of the catalog on them. You can [read them without tapeshelf](docs/user/without-tapeshelf.md).

There are three kinds of collections:

| Kind | For | Keeps |
| --- | --- | --- |
| Archive | games, films, finished projects | every file that ever appeared |
| Snapshot | documents that change | the folders as they were on a date |
| Photos | photos and videos | like Archive, with small previews to browse |

It can also use [a drive in another computer](docs/user/another-computer.md), move collections to [a newer generation of tapes](docs/user/new-drive.md), send notifications, and take descriptions of your files from [exporters](docs/exporters.md).

## What you need

- a NAS or another computer with Linux, an x86-64 processor, and Docker with Compose
- an LTO-5 drive or newer, on SAS or Fibre Channel, from HP, HPE, IBM or Quantum (LTO-10 only from IBM)
- 4 GB of free memory, and a local disk for the catalog

tapeshelf has no users and no encryption of its own. Put a [reverse proxy](docs/install.md#sign-in-through-a-reverse-proxy) with a sign-in in front of it.

## Start

1. [Install it](docs/install.md), step by step.
2. Go through the [first setup](docs/user/first-setup.md), up to the first tape.

To look at it on your own computer first, with sample data and without a drive (needs Go 1.26 or newer):

```bash
TAPESHELF_DEMO=1 make run   # http://localhost:8420
```

## More

- [Changelog](CHANGELOG.md): what is new in each version
- [Tape format](docs/tape-format.md): what is on a tape
- [Exporters](https://github.com/tapeshelf-org/exporters): ready ones, and a kit for your own
- [Contributing](CONTRIBUTING.md): how to build, test and change it, and a map of the repository
- [Security](SECURITY.md): how to report a security problem

## Licence

Copyright (C) 2026 Mikołaj Mikołajczyk

tapeshelf is free software under the [GNU Affero General Public License, version 3](LICENSE) (`AGPL-3.0-only`), without any warranty. If you pass on a changed version, or let others use one over a network, you must offer them its source under the same licence. What tapeshelf uses from others is in [docs/dependencies.md](docs/dependencies.md).
