package fixture

import (
	"fmt"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/notify"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// freshInstall is another household: the setup is done, the first tape is being
// written, and the plan is in the queue. The pages of the setup show the same data.
func freshInstall() *household { return firstEvening().finish() }

// firstEvening has the facts of freshInstall, and nothing that follows from them.
func firstEvening() *household {
	h := &household{blank: 5, places: places(), undecided: undecided(), cloudUnseen: true, noStaging: true, tested: notify.Ntfy}

	h.addCollections()
	h.collection(ps5).waiting = contents{4100 * gb, 212, 19_424}
	h.collection(ps4).waiting = contents{2900 * gb, 340, 352}
	h.collection(retro).waiting = contents{2100 * gb, 2046, 413_125}
	h.collection(photos).waiting = contents{3000 * gb, 214, 48_211}
	h.collection(family).waiting = contents{474 * gb, 6519, 6519}
	all := contents{322 * gb, 0, 21_647}
	h.collection(docs).waiting, h.collection(docs).onNAS = all, all
	for i := range h.collections {
		h.collections[i].CreatedAt = on(19, 50)
	}

	first := h.write("T001", docs, 1, 1, home, 0, on(20, 48))
	first.WrittenAt, first.LabelPrinted = nil, false // nothing was read back yet

	h.drives = []drives.Drive{lto5Drive(1284, 3301)}
	h.load("T001", 1)

	rate := int64(95e6)
	written := job.Amount{Bytes: all.bytes * 38 / 100, Files: all.files * 38 / 100}
	// The title is that of the mockup 44, as the titles of the queue are those of the mockups.
	h.jobs = []job.Job{{
		ID: 1, Kind: collection.SnapshotJob, Title: "Projects & docs: the first full copy", Collection: docs, Tapes: []string{"T001"}, Drive: "HU10427XJK",
		State: job.Running, HoldsDrive: true, ItemsFixed: true, AddedBy: user, CreatedAt: on(20, 47), StartedAt: new(on(20, 47)),
		Progress: &job.Progress{
			Done: written, Total: job.Amount{Bytes: all.bytes, Files: all.files}, Rate: rate,
			Remaining: time.Duration((all.bytes-written.Bytes)/rate) * time.Second,
		},
		Steps: []job.Step{
			{Name: job.StepPlan, State: job.StepDone, Detail: fmt.Sprintf("A full copy of 2 folders, %d GB", all.bytes/gb)},
			{Name: job.StepFormat, State: job.StepDone},
			{Name: job.StepWrite, State: job.StepRunning},
			{Name: job.StepVerify, State: job.StepPending},
			{Name: job.StepFinalize, State: job.StepPending},
		},
	}}
	next := 2
	for _, plan := range []struct {
		collection string
		volumes    int
	}{{family, 1}, {photos, 2}, {ps5, 3}, {ps4, 2}, {retro, 2}} {
		for volume := range plan.volumes {
			h.queue(job.Job{ID: int64(next), AddedBy: user, CreatedAt: on(20, 46)},
				promise{tape: fmt.Sprintf("T%03d", next), collection: plan.collection, volume: volume + 1, copy: 1})
			next++
		}
	}

	h.scan = scan.Status{
		State: scan.Idle, StartedAt: new(on(19, 40)), FinishedAt: new(on(19, 46)), NextAt: new(at(2026, time.December, 19, 3, 0)),
		Report: scan.Report{Result: scan.Complete, Found: catalog.Amount{Files: 538_204, Bytes: 20_800 * gb}},
	}
	return h
}
