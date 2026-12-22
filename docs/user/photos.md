# Photos

After this page you can look through your photos and videos by month, also those that are only on a tape, and decide how large the small pictures are and how long tapeshelf keeps them. It is about collections of the kind Photos. [Collections](collections.md) shows how to make one, and everything about items, tapes and copies there holds here too.

> [!WARNING]
> tapeshelf has never used a real tape drive. These steps were followed with the simulated drive of tapeshelf. Until the runs in [hardware-runs.md](../hardware-runs.md) are done, do not delete anything because tapeshelf has it on a tape.

The pictures show tapeshelf with made-up data, the household of its demo mode.

## What is kept where

A Photos collection is written like an Archive: the tape gets each file as it is. In addition, tapeshelf makes a small picture of each photo, and one of a frame of each video. This is a preview.

| | In your folders | In tapeshelf | On the tape |
| --- | --- | --- | --- |
| The photo itself | as long as you keep it there | never | yes, in its original quality |
| Its preview | no | as long as you choose | yes, on the tape with the photo |
| Its date and name | in the file | always, in the catalog | yes |

So you can see what is on a tape without inserting it. You need the tape only to get the original back.

## The page Photos

Press **Browse** on the card of the collection on **Collections**.

![The page Photos, with small pictures by month, the tape of each month, and the box Previews on the right](screenshots/17-PhotosBrowse.png)

You should see your photos and videos by month, the newest first. Next to each month is the tape that has it, or that it is not on tape yet. The pictures are there soon after the first scan, before anything is on tape. While some are being made, the page says how many are done. They appear by themselves, and a scan or a job that needs the disk comes first.

- **Jump to** goes to a year, and **Tape** shows only what is on one tape, or what is on none yet.
- **Folder or name** finds photos by a part of their path, such as `2019/12`.
- **Grid** makes the pictures on the page larger or smaller.

A photo that you have deleted from the NAS stays on this page as long as a tape has it.

The month comes from the date that the camera has written into the photo. If there is none, tapeshelf takes the date of the file, which can be wrong after copying it. Files of other kinds in these folders, such as `.xmp`, go on tape too, but are not on this page; **Files** has them.

If a photo has no picture, the usual reasons are that the file cannot be read, or that it is on a cloud mount, from which tapeshelf does not read photos for this. The photo itself goes on tape all the same.

To get photos back, click them or press **Select all** for a month, and go on with [Find a photo by looking](restore.md#find-a-photo-by-looking).

## How large, and how long

The box **Previews** on the right shows what the collection has now. **Change** opens its settings, with these fields under **Previews**:

| Field | Choices | At first |
| --- | --- | --- |
| **Preview size** | 96, 160, 256 or 400 px. The list says about how large each picture is | 256 px |
| **Keep in tapeshelf** | all, the last 10 years, the last 5 years, the last year, or none | all |
| **Keep the place where a photo was taken** | yes or no. The files on tape have it in any case | no |

Press **Save** at the top.

- Another size: tapeshelf makes the previews that it has once more from the photos on the NAS. Tapes that are written keep the size that they have.
- Fewer years: this is about the date of the photo. A preview leaves tapeshelf only if a tape has it, and that tape was read back. All others stay, whatever you choose.
- More years again: what has left does not come back by itself, because that needs a tape. See the next section.

Begin with **All**. Choose less only if the previews take too much room: **In tapeshelf** in the box says how much it is.

## Load previews back

If tapeshelf does not keep the previews of some months, you see these months without pictures, and "These previews are only on T003", with the number of your tape.

1. Press the button below it, such as "Load from T003".
2. You should see a job on **Jobs**. If the tape is not in the drive, the job asks for it. It only reads the tape, and only the previews. <!-- hardware: how long a real LTO-5 drive takes to load the previews of a full tape -->
3. The pictures appear on the page **Photos** while the job runs. They stay for at least 30 days, also if your setting would not keep them.

**Delete these previews from tapeshelf** in the box does the opposite and frees the room. It asks first. The photos and the tapes stay as they are, and previews that no tape has stay too. **Settings › Catalog & previews** has the same for each collection.

## The page on the tape itself

Each tape with photos has a page of its own, `/_tapeshelf/index.html`, for the day when there is no tapeshelf. It needs a browser and no internet. Open the tape on a computer with LTFS, as [Reading a tape without tapeshelf](without-tapeshelf.md) says, and open the file. <!-- hardware: that the page opens from a real tape, and how long its pictures take -->

You should see the photos of this tape by month, with their names. Click one, and the page says where the original is on the tape. A tape is slow at jumping back and forth, so the page itself says what to copy to your computer first.

## What was tried

On 2026-12-22, these steps were followed in a browser on tapeshelf with `TAPESHELF_DEV=1`, which has one simulated LTO-5 drive, with 16 photos of two years and a short video. They were seen by month before anything was on tape, and written to a tape. With **Keep in tapeshelf** at none, the previews stayed until the tape was read back, and then left. They were loaded from the tape, and deleted again with the button. All photos were selected, up to the page that restores them. The size was changed after that. The page `index.html` was opened from the files of the simulated tape, and a photo was clicked there. The page with many years was seen in the demo mode of tapeshelf. Not tried:

| What | Why |
| --- | --- |
| a real drive and real tapes | none was there. The sentences that depend on one have a mark in the source of this page |
| many thousands of photos, RAW files and photos of phones | the photos were small JPEG files made for this |
| a cloud mount | only local folders were used |
