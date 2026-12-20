package copy

import "github.com/mikolajmikolajczyk/tapeshelf/internal/storage"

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
		text = "Too slow to stream to tape. Files from it are copied to " + f.Staging + " first, then written in one go."
		if f.Least != "" {
			text = "Too slow to stream to tape, which takes " + f.Least + " or more. Files from it are copied to " + f.Staging +
				" first, then written in one go. So " + f.Staging + " should be on a disk that reads faster than that."
		}
	case storage.CannotFreeze:
		title = f.Folder + " can't be frozen"
		text = Brand + " notes each file's size and date before and after writing it. A file that changed in between is written again " +
			"at the end of the tape. That's fine for collections that only grow; for Snapshot collections a local btrfs or ZFS snapshot is safer."
	case storage.Writable:
		title = f.Folder + is + "writable"
		text = Brand + " never changes your files, but a read-only mount makes sure of it. Add :ro to the end of its line in compose.yml."
	case storage.TooSmallForTape:
		title = "Only " + f.Free + " free in " + f.Staging
		text = "A full tape has " + f.Tape + ". With one drive, a tape can be copied only if all of it fits there."
	}
	return title, text
}
