# tapeshelf

A self-hosted manager for a home LTO tape archive. One Docker container on your NAS decides what goes on which tape, writes and verifies LTFS tapes, keeps a catalog of every file ever archived, tracks where each copy physically is, and restores files.

The design and the plan are finished. The application is at its start: it runs, answers `/healthz` and shows the sidebar and the setup wizard around empty pages.

```bash
make run                               # needs Go 1.26+; serves http://localhost:8420
docker compose -f compose.dev.yml up   # the same in a container, without LTFS
make image                             # the production image, with LTFS and the media tools
```

## Runtime requirements

`compose.yml` is an example of how to run the production image on a NAS. It contains everything below that Docker can set.

| The host needs | Why |
| --- | --- |
| an x86-64 CPU and Docker with Compose | the image is built for `linux/amd64` only |
| the kernel modules `sg` and `fuse` | LTFS reaches the drive through `/dev/sg*`, not `/dev/st*`, and mounts a tape with FUSE. Not every system loads `sg` by itself: check that `/dev/sg*` exists, or run `modprobe sg`. |
| a drive that LTFS supports | LTO-5 or newer, on SAS or Fibre Channel, from HP, HPE, IBM or Quantum |

| The container needs | Why |
| --- | --- |
| `/dev/fuse` and the capability `SYS_ADMIN` | mounting a tape |
| `apparmor:unconfined` | Docker's AppArmor profile forbids mounts, also with `SYS_ADMIN`. The option does nothing on a host without AppArmor. |
| `/dev` as a volume, with the rules `c 9:* rmw` and `c 21:* rmw` | tape drives, also one that is connected later. The rules keep the disks of the host out of reach. |
| root as the user, with `DAC_OVERRIDE`, `CHOWN` and `FOWNER` | Docker gives capabilities only to root. The files to archive have any owner, and restored files get theirs back. |
| a `stop_grace_period` of minutes | LTFS writes its index to the tape when it stops; being killed at that moment costs a long check of the tape |
| `/data`, `/staging` and folders under `/storage` | see `docs/product.md` |

The image contains LTFS 2.4.9.0, built from its source without changes, and the packages `ffmpeg`, `libimage-exiftool-perl` and `libvips-tools` from Debian. The licence texts are in `/usr/local/share/doc/ltfs` and `/usr/share/doc/<package>/copyright` in the image. `tapeshelf version` prints the versions. `docs/dependencies.md` lists everything that tapeshelf uses from others.

## Contents

| Path | What |
| --- | --- |
| `CLAUDE.md` | context for Claude Code |
| `AGENTS.md` | package map, commands, conventions and forbidden list for coding agents |
| `cmd/`, `internal/` | the application |
| `docs/product.md` | product spec and decisions |
| `docs/implementation-plan.md` | stack, architecture, repo layout, conventions, risks |
| `docs/api.md` | `/api/v1` specification |
| `docs/tape-format.md` | what is on a tape, and how to read it without tapeshelf |
| `docs/hardware-runs.md` | the measurements with the real drive, step by step |
| `design/screens/` | 36 static mockups; open `index.html` in a browser |
| `design/screenshots/` | full-page PNG of every screen |

## Licence

Copyright (C) 2026 Mikołaj Mikołajczyk

tapeshelf is free software under the GNU Affero General Public License, version 3 (`AGPL-3.0-only`). The text is in `LICENSE`. You may use, change and pass on tapeshelf. If you pass on a changed version, or let others use one over a network, you must offer them its source under the same licence. There is no warranty.

What tapeshelf uses from others has its own licences; see `docs/dependencies.md`.
