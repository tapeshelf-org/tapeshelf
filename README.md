# tapeshelf

A self-hosted manager for a home LTO tape archive. One Docker container on your NAS decides what goes on which tape, writes and verifies LTFS tapes, keeps a catalog of every file ever archived, tracks where each copy physically is, and restores files.

> [!WARNING]
> **Do not use tapeshelf yet.** There is no version 1.0, and it has never been tested with a real tape drive, only with simulated ones. It may lose data or write tapes that cannot be read back. Until 1.0, anything may change without notice, also the catalog and the format of the tapes.

The design and the plan are finished, and the application is being built. The code is public so that you can read it and follow the work.

**[Install tapeshelf](docs/install.md)** on a NAS, step by step, then go through the **[first setup](docs/user/first-setup.md)**. [docs/user](docs/user/README.md) has all pages for users.

To look at it, or to work on it:

```bash
make run                               # needs Go 1.26+; serves http://localhost:8420
docker compose -f compose.dev.yml up   # the same in a container, without LTFS
make image                             # the production image, with LTFS and the media tools
TAPESHELF_DEMO=1 make run              # every finished page with sample data
```

## What works today

As of 2026-12-20:

| | |
| --- | --- |
| works | the container, the setup, the nightly scan and what it finds, collections, the plan for the first tapes, Overview with what is on tape, what waits and what to buy, notifications, asking a program of yours what the files are and keeping its answer in the catalog and on a page with a search, filters and pictures, previews of photos and the page that shows them by month, looking through the files in the catalog, the nightly backup of the catalog, settings, the sign-in through a reverse proxy, tokens and the API for all this |
| works with a simulated drive, and was never tried with a real one | finding a drive, its state, its health and its history in Settings › Drives, giving the jobs of a broken drive to another one, two drives that work at the same time, each with its role, a check whether a new one can read the old tapes, the plan that says what a drive of a newer generation changes for each collection, also before somebody buys it, the test that writes 2 GB to a blank tape, cleaning, and writing Archive and Photos collections to tapes and reading them back, asking for a buffer when a folder makes the tape stop too often, with a page that shows the photos from the tape itself, and one that shows what a program of yours says about the files on that tape, and loading the previews of photos back: the first tape from the setup or by hand, and the others by themselves, with as many tapes for one job as it needs, also for a file that is larger than a tape. Overview follows a job while it runs. Finding files and restoring them, from the page Find and restore, from the page Photos with whole months and years, or with the API. Checking a tape once a year, with a list of the files that cannot be read and where else they are. Snapshots of folders that change, every 1, 3 or 6 months or with a button, the page that shows them, and restoring the folders, or a part of them, as they were in any snapshot. A second copy of each snapshot as a chain of its own, written from the NAS. Second copies of full tapes, by themselves or by hand, with one drive through the folder `/staging`, or straight from one drive to another. The tapes with their places, what is wrong with them and the blank ones on the shelf, and trips that take copies to another place. A page that says what is safe without a tape before it is marked as lost or damaged, and rebuilding its volume from what the old tape still gives, the NAS and the other copies. Copying a whole collection to tapes of a newer generation and reading them back, with one drive or two, putting the new tapes in the place of the old ones, and writing on the old ones what has become of them, on the pages Move collections and Verify and replace or with the API. Reading the catalog back from the tapes after the data folder was lost, and comparing it with the files on the NAS. A drive in another computer with `tapeshelf drive-agent` ([docs/drive-agent.md](docs/drive-agent.md)), with a spool on its disk, which Settings › Drives shows with the slowest part of the way, and jobs that say when to switch that computer on |
| is not built yet | rebuilding a tape of snapshots |

## Runtime requirements

`compose.yml` is an example of how to run the production image on a NAS. It contains everything below that Docker can set. [docs/install.md](docs/install.md) has the steps.

| The host needs | Why |
| --- | --- |
| an x86-64 CPU and Docker with Compose | the image is built for `linux/amd64` only |
| the kernel modules `sg` and `fuse` | LTFS reaches the drive through `/dev/sg*`, not `/dev/st*`, and mounts a tape with FUSE. Not every system loads `sg` by itself: check that `/dev/sg*` exists, or run `modprobe sg`. |
| a drive that LTFS supports | LTO-5 or newer, on SAS or Fibre Channel, from HP, HPE, IBM or Quantum; LTO-10 only from IBM |

| The container needs | Why |
| --- | --- |
| `/dev/fuse` and the capability `SYS_ADMIN` | mounting a tape |
| `apparmor:unconfined` | Docker's AppArmor profile forbids mounts, also with `SYS_ADMIN`. The option does nothing on a host without AppArmor. |
| `/dev` as a volume, with the rules `c 9:* rmw` and `c 21:* rmw` | tape drives, also one that is connected later. The rules keep the container from the disks of the host under their normal names, but not from their `/dev/sg*`; see "What the container may do" in [docs/install.md](docs/install.md#what-the-container-may-do) |
| root as the user, with `DAC_OVERRIDE`, `CHOWN` and `FOWNER` | Docker gives capabilities only to root. The files to archive have any owner, and restored files get theirs back. |
| a `stop_grace_period` of minutes | LTFS writes its index to the tape when it stops; being killed at that moment costs a long check of the tape |
| `/data`, `/staging` and folders under `/storage` | see [docs/install.md](docs/install.md) |

The image contains LTFS 2.4.9.0, built from its source without changes, and the packages `ffmpeg`, `libimage-exiftool-perl` and `libvips-tools` from Debian. The licence texts are in `/usr/local/share/doc/ltfs` and `/usr/share/doc/<package>/copyright` in the image. `tapeshelf version` prints the versions. [docs/dependencies.md](docs/dependencies.md) lists everything that tapeshelf uses from others.

## Contents

| Path | What |
| --- | --- |
| [CLAUDE.md](CLAUDE.md) | context for Claude Code |
| [AGENTS.md](AGENTS.md) | package map, commands, conventions and forbidden list for coding agents |
| `cmd/`, `internal/` | the application |
| [docs/install.md](docs/install.md) | how to install, protect, back up and upgrade it; all variables |
| [docs/user/](docs/user/README.md) | the docs for users, from the first setup on |
| [docs/product.md](docs/product.md) | product spec and decisions |
| [docs/implementation-plan.md](docs/implementation-plan.md) | stack, architecture, repo layout, conventions, risks |
| [docs/api.md](docs/api.md) | `/api/v1` specification |
| [docs/tape-format.md](docs/tape-format.md) | what is on a tape, and how to read it without tapeshelf |
| [docs/exporters.md](docs/exporters.md) | how a program of yours can describe what the files are, and the contract for it. Ready ones are in [tapeshelf-org/exporters](https://github.com/tapeshelf-org/exporters) |
| [docs/drive-agent.md](docs/drive-agent.md) | design for a tape drive in another computer, and what of it is built |
| [docs/hardware-runs.md](docs/hardware-runs.md) | the measurements with the real drive, step by step |
| [docs/public-demo.md](docs/public-demo.md) | demo mode on the internet: the commands, the costs, and what a stranger can do |
| [docs/performance.md](docs/performance.md) | how fast the catalog is with five million files |
| `design/screens/` | 52 static mockups; open `index.html` in a browser |
| `design/screenshots/` | full-page PNG of every screen |

## Licence

Copyright (C) 2026 Mikołaj Mikołajczyk

tapeshelf is free software under the GNU Affero General Public License, version 3 (`AGPL-3.0-only`). The text is in `LICENSE`. You may use, change and pass on tapeshelf. If you pass on a changed version, or let others use one over a network, you must offer them its source under the same licence. There is no warranty.

What tapeshelf uses from others has its own licences; see [docs/dependencies.md](docs/dependencies.md).
