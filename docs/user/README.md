# Docs for users

These pages are for you if you have a NAS that runs Docker, have an LTO tape drive or are about to buy a used one, and have more files than you want to keep only on disks: photos of many years, a collection of games or films, the papers of a family. You know what a NAS is. You do not need to know LTFS, SAS or what a tape costs.

Read them in this order. [Install](../install.md) comes first; it has the commands for the NAS and all variables.

| Page | When you need it |
| --- | --- |
| [Install](../install.md) | before anything else: build the image, write `compose.yml`, start tapeshelf |
| [First setup](first-setup.md) | the first time you open tapeshelf: the drive, your folders, the plan, the first tape and the first day |
| [Collections](collections.md) | you want to choose what goes on tape, when a tape starts, and how many copies there are |
| [Snapshots](snapshots.md) | you work in a folder, and want to see it again as it was on a date |
| [Photos](photos.md) | you want to find photos and videos by looking, also those that are only on tape |
| [Writing and checking tapes](tapes.md) | you want to know which tapes to buy, what to insert when tapeshelf asks, and whether an old tape can still be read |
| [Copies, places and trips](copies.md) | you want a second copy in another house, and labels on your tapes |
| [Find and restore](restore.md) | you want something back: a file, a folder, a photo, or a folder as it was on a date |
| [Reading a tape without tapeshelf](without-tapeshelf.md) | tapeshelf is gone, and you have only the tapes; [tape-format.md](../tape-format.md) has the details |
| [Summaries and exporters](summaries.md) | you want to see titles and pictures of your games, films or papers; [exporters.md](../exporters.md) has the contract for whoever writes an exporter |
| [A drive in another computer](another-computer.md) | the drive is not in the NAS, but in a computer that you switch on only for tapes |
| [A new drive](new-drive.md) | you connect a second drive, the old one breaks, or you want newer tapes |
| [When something goes wrong](troubleshooting.md) | a job has stopped, a tape is lost or broken, the catalog is gone, or tapeshelf does not find the drive |
| [Drives](drives.md) | you want to know how your tape drive is doing, what the number next to **Drives** in the menu means, or let a tape come out by itself |
| [Settings](settings.md) | you want messages on your phone, a sign-in, other tape numbers, or a backup of the catalog; [Install](../install.md#all-variables) has all variables |
| [Scripts and the API](scripts.md) | a script or Home Assistant should start scans and jobs, or show the state; [api.md](../api.md) is the reference |

The same pages are on the website of tapeshelf, for the version that they describe. A picture shows there; here on GitHub you see only its text, because the pictures come from `make screenshots` and are not kept in the repository.

How these pages are written, and the checks that `make ci` runs on them, are in [AGENTS.md](../../AGENTS.md#docs-for-users).
