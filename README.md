# tapeshelf

A self-hosted manager for a home LTO tape archive. One Docker container on your NAS decides what goes on which tape, writes and verifies LTFS tapes, keeps a catalog of every file ever archived, tracks where each copy physically is, and restores files.

<!-- Delete this comment and the next line with the release of version 1.0. -->
**This is a private preview: version 1.0 is not out yet.**

**[Install tapeshelf](docs/install.md)** on a NAS, step by step, then go through the **[first setup](docs/user/first-setup.md)**. [docs/user](docs/user/README.md) has all pages for users.

To look at it, or to work on it:

```bash
make run                               # needs Go 1.26+; serves http://localhost:8420
docker compose -f compose.dev.yml up   # the same in a container, without LTFS
make image                             # the production image, with LTFS and the media tools
TAPESHELF_DEMO=1 make run              # every page with sample data
```

## What tapeshelf does

- **Plans the tapes.** You put your folders into collections: Archive keeps every file that ever appeared, Snapshot keeps folders as they were on a date, and Photos is an Archive with a small preview of each photo and video. A nightly scan finds what is new. Overview says what is on tape, what waits and what to buy.
- **Writes and verifies.** A job formats a tape, writes to it, and reads every file back before it counts as archived. A job takes as many tapes as it needs, also for a file that is larger than a tape. If a folder is too slow for the drive, tapeshelf proposes a buffer.
- **Finds and restores.** The catalog has every file that was ever written, and you search it without a tape. You restore files, folders, whole months of photos, or a folder as it was in a snapshot, and the page says which tape to insert.
- **Keeps copies.** Full tapes get a second copy by themselves or by hand, with one drive through the folder `/staging`, or straight from one drive to another. tapeshelf knows where each tape is, plans the trips that take copies to another place, and prints the labels.
- **Watches over the tapes.** Each tape is due for a check once a year, which lists the files that cannot be read and where else they are. If a tape is lost or damaged, a page says what is safe without it, and rebuilds it from the old tape, the NAS and the other copies. A tape of snapshots is not rebuilt: the next snapshot puts all of today's folders on a new one.
- **Survives its own loss.** Every tape is plain LTFS, with a manifest and a copy of the catalog on it, so it can be read without tapeshelf. The catalog comes back from its nightly backup, or from the tapes.
- **Works with your drives.** It uses one drive or two, each with its role, shows their health, and tests and cleans them. A drive can be in another computer that runs `tapeshelf drive-agent`. For a drive of a newer generation, a plan says what changes, also before you buy it, and whole collections move to the new tapes.
- **Tells and listens.** Notifications go to your phone and by email. A program of yours, an [exporter](docs/exporters.md), can say what the files are, and the summary is on a page with a search, filters and pictures, and on each tape. The [API](docs/api.md) does everything that the buttons do, with tokens. A reverse proxy does the sign-in.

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

The image contains LTFS 2.4.9.0, built from its source without changes, and the packages `ffmpeg`, `libimage-exiftool-perl` and `libvips-tools` from Debian. The licence texts are in `/usr/local/share/doc/tapeshelf`, `/usr/local/share/doc/ltfs` and `/usr/share/doc/<package>/copyright` in the image. `tapeshelf version` prints the versions. [docs/dependencies.md](docs/dependencies.md) lists everything that tapeshelf uses from others.

## Contents

| Path | What |
| --- | --- |
| [CLAUDE.md](CLAUDE.md) | context for Claude Code |
| [AGENTS.md](AGENTS.md) | package map, commands, conventions and forbidden list for coding agents |
| `cmd/`, `internal/` | the application |
| [docs/install.md](docs/install.md) | how to install, protect, back up and upgrade it; all variables |
| [docs/user/](docs/user/README.md) | the docs for users, from the first setup on |
| [CHANGELOG.md](CHANGELOG.md) | what is new in each version |
| [CONTRIBUTING.md](CONTRIBUTING.md), [SECURITY.md](SECURITY.md) | how to propose a change, and how to report a security problem |
| [docs/product.md](docs/product.md) | product spec and decisions |
| [docs/implementation-plan.md](docs/implementation-plan.md) | stack, architecture, repo layout, conventions, risks |
| [docs/api.md](docs/api.md) | `/api/v1` specification |
| [docs/tape-format.md](docs/tape-format.md) | what is on a tape, and how to read it without tapeshelf |
| [docs/exporters.md](docs/exporters.md) | how a program of yours can describe what the files are, and the contract for it. Ready ones are in [tapeshelf-org/exporters](https://github.com/tapeshelf-org/exporters) |
| [docs/drive-agent.md](docs/drive-agent.md) | design of a tape drive in another computer |
| [docs/hardware-runs.md](docs/hardware-runs.md) | the measurements with the real drive, step by step |
| [docs/release.md](docs/release.md) | the steps of a release, with the [checklist for the real drive](docs/release-checklist.md) |
| [docs/public-demo.md](docs/public-demo.md) | demo mode on the internet: the commands, the costs, and what a stranger can do |
| [docs/performance.md](docs/performance.md) | how fast the catalog is with five million files |
| `design/screens/` | 56 static mockups; open `index.html` in a browser |
| `design/screenshots/` | full-page PNG of every screen |

## Licence

Copyright (C) 2026 Mikołaj Mikołajczyk

tapeshelf is free software under the GNU Affero General Public License, version 3 (`AGPL-3.0-only`). The text is in `LICENSE`. You may use, change and pass on tapeshelf. If you pass on a changed version, or let others use one over a network, you must offer them its source under the same licence. There is no warranty.

What tapeshelf uses from others has its own licences; see [docs/dependencies.md](docs/dependencies.md).
