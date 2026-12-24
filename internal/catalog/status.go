package catalog

import (
	"cmp"
	"slices"
	"time"
)

// NASStatus says what happened to a path on the NAS.
type NASStatus string

const (
	Present NASStatus = "present"
	Deleted NASStatus = "deleted"
	// Moved means that the same content is now at another path.
	Moved NASStatus = "moved"
	// Left means that no folder of the collection contains the path any more. So
	// nobody looks whether the NAS still has the file. A tape has it.
	Left NASStatus = "left"
)

// nasStatuses has the statuses by their number in the table files. The query ListFilesWithContent
// names each number.
var nasStatuses = []NASStatus{Present, Deleted, Moved, Left}

// TapeStatus says how safe the current content of a file is.
type TapeStatus string

const (
	OnTape  TapeStatus = "on_tape"
	Queued  TapeStatus = "queued"  // on the NAS only, and a job will write it
	Waiting TapeStatus = "waiting" // on the NAS only
	// Later is like Waiting, but the user keeps the item of the file for later.
	Later TapeStatus = "later"
	// OnlyCopy means that the content is gone from the NAS and one tape has it.
	OnlyCopy TapeStatus = "only_copy"
	// Lost means that the content is neither on the NAS nor on a readable tape.
	Lost TapeStatus = "lost"
)

// Facts are what the TapeStatus of a content depends on.
type Facts struct {
	// OnNAS is true when a file of the collection has the content now. That can be
	// another one than the file in question: the one to which it was moved, or a
	// duplicate. A file that is Left does not count, because it can be deleted
	// without anybody noticing. So its only copy is marked as such.
	OnNAS bool
	// Copies is the result of Copies.
	Copies int
	// Queued is true when a job is going to write the content.
	Queued bool
	// Later is true when no job is going to write the content before the user ticks an item.
	Later bool
}

// TapeStatus derives the status. The status of the path on the NAS does not
// matter for it, only whether the content is there.
func (f Facts) TapeStatus() TapeStatus {
	switch {
	case f.Copies > 1 || f.Copies == 1 && f.OnNAS:
		return OnTape
	case f.Copies == 1:
		return OnlyCopy
	case !f.OnNAS:
		return Lost
	case f.Queued:
		return Queued
	case f.Later:
		return Later
	default:
		return Waiting
	}
}

// FolderStatus says how safe the files of a folder or an item are together.
type FolderStatus string

const (
	// SomeWaiting means that at least one file on the NAS waits for a tape. Others can be
	// kept for later, and the totals say how many.
	SomeWaiting FolderStatus = "waiting"
	// SomeQueued is SomeWaiting of an item that a job is going to write. The catalog does not
	// know the jobs, so Totals.Status never returns it.
	SomeQueued FolderStatus = "queued"
	// SomeLater means that what no tape has is all kept for later.
	SomeLater FolderStatus = "later"
	// AllOnTape means that a tape has everything that is on the NAS.
	AllOnTape FolderStatus = "on_tape"
	// AllGone means that none of its files is at its path on the NAS any more. Each
	// file says whether a tape has it.
	AllGone FolderStatus = "gone"
)

// Status derives the status of a folder or an item from its totals.
func (t Totals) Status() FolderStatus {
	switch {
	case t.WaitingFiles > 0:
		return SomeWaiting
	case t.LaterFiles > 0:
		return SomeLater
	case t.Files > 0:
		return AllOnTape
	default:
		return AllGone
	}
}

// Filter selects files by their status.
type Filter string

const (
	AllFiles Filter = ""
	// NotOnTape are the files of Totals.WaitingFiles and Totals.LaterFiles.
	NotOnTape Filter = "not_on_tape"
	// KeptForLater are only those of Totals.LaterFiles.
	KeptForLater Filter = "later"
	// OnlyOnTape are files whose content is gone from the NAS and on at least one tape.
	OnlyOnTape Filter = "only_on_tape"
	// DeletedFiles were found missing, and not at another path. A tape need not have them.
	DeletedFiles Filter = "deleted"
)

// Filters has all of them except AllFiles.
var Filters = []Filter{NotOnTape, KeptForLater, OnlyOnTape, DeletedFiles}

// count returns how many files of a folder belong to the selection, as far as its totals
// know that. Otherwise ok is false, and the number is the most that there can be.
func (f Filter) count(t Totals) (files int64, ok bool) {
	switch f {
	case NotOnTape:
		return t.WaitingFiles + t.LaterFiles, true
	case KeptForLater:
		return t.LaterFiles, true
	case OnlyOnTape, DeletedFiles:
		return t.Gone, false
	}
	return t.Files + t.Gone, true
}

// shows says whether a file belongs to the selection.
func (f Filter) shows(file File) bool {
	switch f {
	case NotOnTape:
		status := file.TapeStatus(false)
		return file.NAS == Present && (status == Waiting || status == Later)
	case KeptForLater:
		return file.NAS == Present && file.TapeStatus(false) == Later
	case OnlyOnTape:
		return !file.contentOnNAS && !file.NeverHere && file.TapeStatus(false) != Lost
	case DeletedFiles:
		return file.NAS == Deleted
	}
	return true
}

// mayShow says the same as far as the row of the file tells, without its locations.
func (f Filter) mayShow(nas int64, archived bool) bool {
	switch f {
	case NotOnTape, KeptForLater:
		return nas == 0 && !archived
	case OnlyOnTape:
		return nas != 0 && archived
	case DeletedFiles:
		return nas == 1
	}
	return true
}

// Location is a place on a tape that has a content or a part of it.
type Location struct {
	TapeFile  int64 // the number of what was written there, as returned by RecordWritten
	Tape      int64
	Partition string // "a" or "b", or "" for an empty file, which has no place
	Block     int64  // where the file or the pack begins
	// Pack is the tar file that has the content, or 0 if it is a file of its own.
	// Offset is where the first byte of the content is in the pack.
	Pack   int64
	Offset int64
	// PackSize is the size of that pack on the tape, or 0.
	PackSize int64
	// A file that is larger than a tape has a location for each part: Size bytes
	// from PartOffset on. Otherwise that is the whole content.
	PartOffset int64
	Size       int64
	PartSHA256 *SHA256 // of the part itself; nil for a whole content
	WrittenAs  int64   // the File whose path it has on the tape or in the pack
	Name       *string // as in Written
	Job        int64   // 0 if it is not known
	WrittenAt  time.Time
	// VerifiedAt is when it was read back first, or nil.
	VerifiedAt *time.Time
	// Readable is true while this counts as a copy: it was read back, and its tape
	// is neither lost nor replaced.
	Readable bool
}

// Copies returns how many tapes have all of a content of the given size. Two
// copies on one tape count once. Of a content in parts, it is the number of
// tapes that have the part with the fewest copies.
func Copies(size int64, locations []Location) int {
	readable := make([]Location, 0, len(locations))
	// The number of tapes changes only where a part begins.
	begins := []int64{0}
	for _, l := range locations {
		if l.Readable {
			readable = append(readable, l)
			begins = append(begins, l.PartOffset, l.PartOffset+l.Size)
		}
	}
	fewest := -1
	for _, at := range begins {
		if at >= size && at > 0 {
			continue
		}
		var tapes []int64
		for _, l := range readable {
			if l.PartOffset <= at && (at < l.PartOffset+l.Size || size == 0) {
				tapes = append(tapes, l.Tape)
			}
		}
		slices.Sort(tapes)
		if n := len(slices.Compact(tapes)); fewest < 0 || n < fewest {
			fewest = n
		}
	}
	return fewest
}

// InTapeOrder compares the places of two locations on the same tape, so that a
// job which reads in this order never winds back.
func InTapeOrder(a, b Location) int {
	return cmp.Or(
		cmp.Compare(a.Partition, b.Partition),
		cmp.Compare(a.Block, b.Block),
		cmp.Compare(a.TapeFile, b.TapeFile),
		cmp.Compare(a.Offset, b.Offset),
	)
}
