package app

import (
	"context"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/selftest"
)

// TestedDrive is a drive with the last test that somebody has made of it.
type TestedDrive struct {
	drives.Drive
	// Test may still wait or run. It is nil if there was none.
	Test *job.Job
}

// DriveTests returns all drives that were ever connected, the oldest first, with their
// tests. A test that is older than the last thousand jobs is forgotten.
func (a *App) DriveTests(ctx context.Context) ([]TestedDrive, error) {
	list := a.drives.List()
	if len(list) == 0 {
		return nil, nil
	}
	// What is not finished comes first, and then the newest. There is one test for each
	// drive at a time, so the first one that is found is the last one that was made.
	jobs, err := a.jobs.List(ctx, nil, paging.Request{Limit: paging.MaxLimit})
	if err != nil {
		return nil, err
	}
	all := make([]TestedDrive, len(list))
	for i, d := range list {
		all[i].Drive = d
		for _, j := range jobs.Items {
			if j.Kind == selftest.Name && j.OnlyDrive == d.Serial {
				all[i].Test = &j
				break
			}
		}
	}
	return all, nil
}

// FirstTape is the last step of the setup: what goes on tape 1, and the drives that can
// write it.
type FirstTape struct {
	// Drives are those that write new tapes, the oldest first, with the tape that is in
	// each. There may be none.
	Drives []drives.Drive
	// Next is what goes on the next blank tape, or nil if nothing is planned.
	Next *NextTape
	// Later is how many collections are kept for later. Without a Next it says why.
	Later int
}

// NextTape is the first tape of the plan. Nobody has begun it yet, so the estimates are
// those of FirstPlan.
type NextTape struct {
	// Tape is the number that the blank tape gets, and Barcode what a label has for it.
	Tape, Barcode string
	Collection    collection.Collection
	Volume        int
	Name          string // of the volume, such as "Projects & docs Vol. 1"
	// Bytes is what goes on this tape, and Total what the whole collection has to write.
	Bytes, Total int64
	// Format, Write, Read and Finish are how long each step takes.
	Format, Write, Read, Finish time.Duration
}

// Time returns how long the drive works on the tape.
func (n NextTape) Time() time.Duration { return n.Format + n.Write + n.Read + n.Finish }
