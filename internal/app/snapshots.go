package app

import "time"

// Snapshots is what the page Snapshots shows about a collection of the kind snapshot.
// Only the sample data has it yet: App gets the method Snapshots with the snapshots
// themselves.
type Snapshots struct {
	Taken []Snapshot // the newest first
	// Next is nil if nothing is scheduled.
	Next *NextSnapshot
	// Room is how many more fit on the newest tape if they are as large as Next.
	Room int
}

// Snapshot is the folders of a collection at one time. The snapshots on one tape are a
// chain: the first one is a full copy, and the later ones have what changed since the one
// before.
type Snapshot struct {
	ID        int64
	Tape      string
	TakenAt   time.Time
	Full      bool
	SizeBytes int64 // written for it
	Files     int64 // in the folders at that time
	// What is different from the snapshot before. A full copy has none of these.
	Changed, New, Deleted int64
}

// NextSnapshot is the one that is scheduled, with the size that it would have now.
type NextSnapshot struct {
	At        time.Time
	SizeBytes int64
}
