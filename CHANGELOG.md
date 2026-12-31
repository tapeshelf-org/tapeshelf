# Changelog

What is new in each version, for people who use tapeshelf. From version 1.0.0 on, an upgrade keeps your database; [Upgrade, and go back](https://github.com/tapeshelf-org/tapeshelf/blob/main/docs/install.md#upgrade-and-go-back) has the steps.

## 1.0.0-rc1 (2026-12-31)

The first version that anybody can download, a release candidate for 1.0.0. Use it to try tapeshelf, and keep your originals. A database or a tape of this version may not fit 1.0.0 without a new start.

**What tapeshelf does**

- **Plans and writes tapes.** Folders of your NAS become collections: an archive that keeps every file, snapshots of folders on a date, or photos with previews. A nightly scan finds what is new. Every file is read back from the tape before it counts as archived.
- **Finds and restores.** The catalog knows every file on every tape and is searched without one. You restore files, folders, months of photos, or a folder as it was on a date.
- **Keeps copies.** Second and third copies, with one drive or two; places and trips for tapes in another house; printed labels.
- **Watches over the tapes.** A yearly check of each tape, a plan to rebuild one that is lost or damaged, and messages by phone or email.
- **Does not lock you in.** Tapes are plain LTFS with a description and a copy of the catalog on them, so they can be read without tapeshelf, and the catalog comes back from a backup or from the tapes.
- **Fits your home.** One or two drives, also in another computer; moving to a newer generation of tapes; exporters that say what the files are; an API for scripts.

**What you need**

- A NAS or another computer with Linux, an x86-64 processor, and Docker with Compose.
- An LTO-5 drive or newer, on SAS or Fibre Channel, from HP, HPE, IBM or Quantum. LTO-10 only from IBM.
- 4 GB of free memory, and a local disk for the catalog. [Install](https://github.com/tapeshelf-org/tapeshelf/blob/main/docs/install.md) has the rest.

The image is `ghcr.io/tapeshelf-org/tapeshelf:v1.0.0-rc1`. There is no `latest`, so name the version.

**What it does not do**

- It has no users and no sign-in of its own. Without a [reverse proxy](https://github.com/tapeshelf-org/tapeshelf/blob/main/docs/install.md#sign-in-through-a-reverse-proxy) that asks for a password, everybody who reaches it can do everything.
- It does not encrypt. Encrypt before you archive if you need that.
- It works no tape library or autoloader: a person inserts every tape.
- It does not use LTO-4 or older, because they cannot use LTFS as it does, nor WORM tapes.
- One installation is for one household and one library.
