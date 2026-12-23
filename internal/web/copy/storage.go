package copy

import "github.com/tapeshelf-org/tapeshelf/internal/storage"

// StorageFacts are the values in the advice about a mount or a folder, already
// formatted. An advice that does not need a value ignores it.
type StorageFacts struct {
	Folder  string // such as /storage/home
	Several bool   // Folder stands for more than one
	Speed   string // of reading the folder
	Drive   string // the highest speed of the drive
	Least   string // the speed below which files go through staging, or "" if they never do
	Staging string // the staging folder
	Free    string // in the staging folder
	Tape    string // the capacity of a tape
	Backups string // the folder for the backups of the catalog
}

// StorageAdvice says what an advice means. Both are complete sentences or titles
// without a full stop.
func StorageAdvice(advice storage.Advice, f StorageFacts) (title, text string) {
	reads, is := " reads at ", " is "
	if f.Several {
		reads, is = " read at ", " are "
	}
	switch advice {
	case storage.SlowerThanDrive:
		title = f.Folder + reads + f.Speed + ", the drive writes up to " + f.Drive
		text = "Fine: the drive slows down to match."
		if f.Least != "" {
			text = "Fine: the drive slows down to match, as long as data comes at " + f.Least + " or more. " +
				"Below that it would stop and rewind over and over, which wears the tape."
		}
	case storage.ThroughStaging:
		title = f.Folder + reads + f.Speed
		text = "Too slow to stream to tape. Files from it go through a buffer in " + f.Staging + "."
		if f.Least != "" {
			text = "Too slow to stream to tape, which takes " + f.Least + " or more. Files from it go through a buffer in " + f.Staging +
				", which should be on a disk that reads faster than that."
		}
	case storage.CannotFreeze:
		title = f.Folder + " can't be frozen"
		text = Brand + " notes each file's size and date before and after writing it. A file that changed in between is written again " +
			"at the end of the tape. That's fine for collections that only grow; for Snapshot collections a local btrfs or ZFS snapshot is safer."
	case storage.Writable:
		title = f.Folder + is + "writable"
		text = Brand + " never changes your files, but a read-only mount makes sure of it. Add :ro to the end of its line in compose.yml."
	case storage.HasBackups:
		title = f.Folder + " has the backups of the catalog"
		text = "It is the same folder as " + f.Backups + ", by another path. " + Brand + " writes a backup there every night, and a collection with this folder " +
			"would put each of them on tape. If you leave the folder out, the backups go on as before."
	case storage.TooSmallForTape:
		title = "Only " + f.Free + " free in " + f.Staging
		text = "A full tape has " + f.Tape + ". With one drive, a tape can be copied only if all of it fits there."
	}
	return title, text
}

// BackupsOnTape is about a folder in a collection in which the backups of the catalog are.
// chosen says that the collection has just this folder, which can only be removed there.
func BackupsOnTape(folder, collection string, chosen bool) (title, text string) {
	title, _ = StorageAdvice(storage.HasBackups, StorageFacts{Folder: folder})
	text = "It belongs to the collection " + collection + ". " + Brand + " writes a backup there every night, and each of them would go on tape. "
	if chosen {
		return title, text + "Remove the folder from the collection, and the backups go on as before."
	}
	return title, text + "If you leave the folder out, the backups go on as before."
}

const BackupsSettings = "Settings of the collection"
