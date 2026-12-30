package fixture

import (
	"fmt"
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// everyday is the evening of the mockups, one year after the setup.
func everyday() *household {
	return aYear(snapshotsOfDocs("T009"), [2]string{"T010", "T011"}).finish()
}

// aYear is everyday with other snapshots of Projects & docs, before finish. next are the tapes that the
// jobs in the queue write for a new volume.
func aYear(snapshots []app.Snapshot, next [2]string) *household {
	h := &household{blank: 3, places: places(), undecided: undecided(), details: tapeDetails, gone: goneFrom}

	h.addCollections()
	h.collection(ps5).waiting = contents{96 * gb, 2, 2}
	h.collection(ps5).gone = 9
	// PS4 is archived by hand: what is new waits until somebody ticks it.
	h.collection(ps4).Settings.Archive.NewItems = collection.ItemsLater
	h.collection(ps4).later = contents{38 * gb, 1, 1}
	h.collection(ps4).laterSince = new(at(2026, time.December, 2, 2, 0))
	h.collection(retro).waiting = contents{630 * gb, 214, 41_589}
	h.collection(retro).gone = 4
	h.describe(false)
	h.collection(photos).waiting = contents{74 * gb, 3, 318}
	h.collection(photos).gone = 109
	h.collection(photos).moved = contents{22 * gb, 1, 12}
	h.collection(family).waiting = contents{474 * gb, 6519, 6519}
	h.collection(docs).waiting = contents{31 * gb, 0, 846}
	h.collection(docs).onNAS = contents{322 * gb, 0, 22_240}
	h.collection(docs).gone = 19
	h.collection(docs).deleted = contents{13 * gb / 10, 0, 19}

	tape := func(id, collection string, volume int, used int64, formatted, full time.Time) {
		fill(h.write(id, collection, volume, 1, home, used, formatted), full)
	}
	tape("T001", ps5, 1, 1460*gb, at(2025, time.December, 8, 20, 0), at(2025, time.December, 9, 14, 20))
	tape("T002", ps4, 1, 1450*gb, at(2025, time.December, 9, 18, 0), at(2025, time.December, 10, 12, 5))
	h.tape("T002").CheckedAt = new(at(2026, time.November, 20, 18, 5)) // job 52
	tape("T003", photos, 1, 1470*gb, at(2026, time.January, 13, 19, 0), at(2026, time.January, 14, 11, 40))
	tape("T004", ps4, 2, 1450*gb, at(2025, time.December, 10, 19, 0), at(2026, time.October, 10, 16, 15))
	tape("T005", photos, 2, 1480*gb, at(2026, time.January, 15, 18, 30), at(2026, time.October, 20, 22, 10))
	tape("T006", ps5, 2, 1490*gb, at(2025, time.December, 11, 20, 0), at(2026, time.July, 14, 23, 30))
	tape("T007", retro, 1, 1470*gb, at(2026, time.March, 3, 18, 0), at(2026, time.December, 12, 22, 40))
	// What job 57 has written does not count before it was read back.
	h.write("T008", ps5, 3, 1, home, 1150*gb, at(2026, time.July, 20, 19, 0)).WrittenAt = new(on(21, 20))
	h.collection(docs).snapshots = snapshots
	volume := 0
	for _, one := range slices.Backward(snapshots) {
		if last := &h.tapes[len(h.tapes)-1]; last.ID != one.Tape {
			if last.Collection == docs { // the snapshot did not fit there any more
				fill(last, *last.WrittenAt)
			}
			volume++
			h.write(one.Tape, docs, volume, 1, home, 0, one.TakenAt).Chain = one.Chain
		}
		t := h.tape(one.Tape)
		t.Usage.Free -= one.SizeBytes
		t.WrittenAt = new(one.TakenAt.Add(70 * time.Minute))
	}
	arrived := at(2026, time.October, 12, 17, 30)
	for _, original := range []string{"T001", "T002"} {
		o := *h.tape(original)
		day := at(2026, time.October, 11, 13, 0)
		copied := h.write("T1"+original[2:], o.Collection, o.Volume, 2, familyHouse, o.Usage.Used(), day.Add(-7*time.Hour))
		fill(copied, day)
		copied.PlacedAt = new(arrived)
	}
	for _, id := range []string{"T004", "T007", "T008", snapshots[0].Tape} {
		h.tape(id).LabelPrinted = false
	}
	// The manifest, the copy of the catalog as it was then, and the previews of the photos.
	for id, own := range map[string]int64{
		"T001": 12 * mb, "T002": 12 * mb, "T003": 174 * mb, "T004": 47 * mb, "T005": 131 * mb, "T006": 38 * mb, "T007": 51 * mb,
		"T008": 45 * mb, "T009": 63 * mb, "T010": 64 * mb, "T011": 66 * mb, "T101": 48 * mb, "T102": 48 * mb,
	} {
		if i := slices.IndexFunc(h.tapes, func(t library.Tape) bool { return t.ID == id }); i >= 0 {
			h.tapes[i].OwnBytes = new(own)
		}
	}
	h.contents = map[string]contents{
		"T001": {items: 96, files: 12_903}, "T006": {items: 82, files: 4_310}, "T008": {items: 34, files: 2_218},
		"T002": {items: 172, files: 178}, "T004": {items: 168, files: 173},
		"T003": {items: 157, files: 23_692}, "T005": {items: 57, files: 24_310},
		"T007": {items: 1832, files: 371_540},
		"T009": {files: 24_550}, // a full copy with 21,647, and 2,903 that were changed or new in two snapshots
	}

	h.drives = []drives.Drive{lto5Drive(1320, 3412)}
	h.drives[0].Temperature = degrees(49)
	h.drives[0].AddedAt, h.drives[0].CleanedAt = at(2025, time.December, 13, 10, 0), Now.AddDate(0, 0, -41)
	h.load("T008", 57)

	h.jobs = []job.Job{h.addToPS5()}
	h.queue(job.Job{ID: 58, AddedBy: user}, promise{tape: next[0], collection: family, volume: 1, copy: 1})
	h.queue(job.Job{ID: 59, Automatic: true}, promise{tape: next[1], collection: retro, volume: 2, copy: 1})
	h.queue(job.Job{ID: 60, Automatic: true}, promise{tape: "T106", collection: ps5, volume: 2, copy: 2})
	h.wait(job.Job{
		ID: 61, Kind: collection.SnapshotJob, Title: "Projects & docs · snapshot", Collection: docs, Tapes: []string{snapshots[0].Tape},
		State: job.Scheduled, Automatic: true, ScheduledAt: new(at(2026, time.December, 30, 2, 0)),
	})
	h.jobs = append(h.jobs, history()...)
	h.setbacks = map[int64][]app.Setback{53: {{
		Kind: app.ProblemSource, Tape: "T008", Path: "/storage/games", From: at(2026, time.November, 24, 21, 40), Until: at(2026, time.November, 25, 8, 10),
	}}}

	h.trips = []library.Trip{
		{ID: 2, From: home, To: familyHouse, Date: at(2026, time.December, 24, 0, 0), State: library.TripPlanned, Tapes: []library.TripTape{{Tape: "T106"}}, Version: 2},
		{ID: 1, From: home, To: familyHouse, Date: at(2026, time.October, 12, 0, 0), State: library.TripArrived, Version: 4, Tapes: []library.TripTape{
			{Tape: "T101", Ready: true, ArrivedAt: new(arrived)},
			{Tape: "T102", Ready: true, ArrivedAt: new(arrived)},
		}},
	}
	h.backupAt = new(at(2026, time.December, 18, 4, 0))
	h.scan = scan.Status{
		State: scan.Idle, StartedAt: new(on(21, 5)), FinishedAt: new(on(21, 21)), NextAt: new(at(2026, time.December, 19, 3, 0)),
		Report: scan.Report{Result: scan.Complete, Found: catalog.Amount{Files: 538_204, Bytes: 20_800 * gb}, Expected: 538_190},
	}
	return h
}

// addCollections adds the six collections with their settings and folders. Every
// scenario has the same.
func (h *household) addCollections() {
	archive := func(depth int, startAt int64) collection.Settings {
		return collection.Settings{Archive: &collection.ArchiveSettings{
			ItemDepth: depth, PackBelow: 1 << 20, PackMax: 1 << 30, StartVolumeAt: startAt, KeepOpenAbove: 50 * gb, FillGaps: true, NewItems: collection.ItemsNow,
		}}
	}
	folder := func(path string, kind storage.Kind) collection.Folder {
		return collection.Folder{Path: path, MountKind: kind}
	}
	sized := func(path string, kind storage.Kind, size int64) collection.Folder {
		return collection.Folder{Path: path, MountKind: kind, Size: &size}
	}
	withPreviews := archive(2, 200*gb)
	withPreviews.Photos = &collection.PhotoSettings{PreviewPx: 160, KeepLocal: "10y"}
	h.add(ps5, "PS5", collection.Archive, "blue", 2, archive(1, 50*gb), folder("/storage/games/ps5", storage.Network))
	h.add(ps4, "PS4", collection.Archive, "violet", 2, archive(1, 50*gb), folder("/storage/games/ps4", storage.Network))
	h.add(retro, "Retro Games", collection.Archive, "magenta", 1, archive(2, 200*gb), folder("/storage/games/retro", storage.Network))
	h.add(photos, "Photos", collection.Photos, "green", 1, withPreviews, folder("/storage/photos", storage.Network))
	h.add(family, "Family archive", collection.Archive, "teal", 1, archive(1, 50*gb),
		sized("/storage/home/scans", storage.Network, 210*gb),
		sized("/storage/movies/family", storage.Network, 180*gb),
		sized("/storage/projects/old-2015", storage.Local, 84*gb))
	h.add(docs, "Projects & docs", collection.Snapshot, "orange", 1,
		collection.Settings{Snapshot: &collection.SnapshotSettings{EveryMonths: 3, Mode: "incremental", PreCommand: "forgejo dump", ChainTapes: 1}},
		sized("/storage/projects", storage.Local, 310*gb), sized("/storage/docs", storage.Local, 12*gb))
	for _, id := range []string{ps5, ps4} {
		h.collection(id).CopyPlaces = []string{familyHouse}
	}
}

func lto5Drive(hours, loads int) drives.Drive {
	return drives.Drive{
		DriveInfo: tape.DriveInfo{Serial: "HU10427XJK", Vendor: "HP", Model: "Ultrium 3000", Firmware: "Z51U", Device: "/dev/nst0", Generation: 5},
		Role:      drives.RoleAll, Version: 1, State: drives.StateIdle, PowerOnHours: &hours, Loads: &loads,
		AlertsKnown: true, AddedAt: Now,
	}
}

// degrees is what a drive has said a minute ago.
func degrees(celsius int) *tape.Temperature {
	return &tape.Temperature{Celsius: celsius, ReadAt: Now.Add(-time.Minute)}
}

func places() []library.Place {
	return []library.Place{{ID: home, Name: "Home", HasDrive: true, Version: 1}, {ID: familyHouse, Name: "Family house", DistanceKm: new(102), Version: 1}}
}

func undecided() []storage.Node {
	folder := func(path, name string, bytes, files int64) storage.Node {
		return storage.Node{Name: name, Path: path, Facts: storage.Facts{Totals: &storage.Totals{Bytes: bytes, Files: files}}}
	}
	return []storage.Node{
		folder("/storage/home/mikolaj/Downloads", "Downloads", 620*gb, 9_412),
		folder("/storage/home/mikolaj/recordings", "recordings", 38*gb, 412),
		folder("/storage/home/shared", "shared", 300*gb, 12_880),
		folder(cloud, "cloud", 310*gb, 5_827),
	}
}

// addToPS5 is the job that runs: what waits in PS5 goes to its open volume.
func (h *household) addToPS5() job.Job {
	waiting, total := h.collection(ps5).waiting, job.Amount{}
	total.Bytes, total.Files = waiting.bytes, waiting.files
	rate := int64(108e6)
	done := job.Amount{Bytes: 60 * gb, Files: 1}
	return job.Job{
		ID: 57, Kind: "write", Title: fmt.Sprintf("PS5: %d new items → Vol. 3", waiting.items), Collection: ps5, Tapes: []string{"T008"}, Drive: "HU10427XJK",
		State: job.Running, HoldsDrive: true, ItemsFixed: true, AddedBy: user, CreatedAt: on(21, 12), StartedAt: new(on(21, 13)),
		Progress: &job.Progress{Done: done, Total: total, Rate: rate, Remaining: time.Duration((total.Bytes-done.Bytes)/rate) * time.Second},
		Steps: []job.Step{
			{Name: job.StepPlan, State: job.StepDone, Detail: fmt.Sprintf("%d new items, %d GB · 1 file already on tape under another name, so catalog only", waiting.items, waiting.bytes/gb)},
			{Name: job.StepWrite, State: job.StepRunning, Detail: "Item 1 of 2 done, writing the second"},
			{Name: job.StepVerify, State: job.StepPending},
			{Name: job.StepFinalize, State: job.StepPending},
		},
	}
}

func history() []job.Job {
	finished := func(id int64, kind, title, collection, tape, what string, end time.Time) job.Job {
		started := end.Add(-2 * time.Hour)
		return job.Job{
			ID: id, Kind: kind, Title: title, Collection: collection, Tapes: []string{tape}, Drive: "HU10427XJK", State: job.Done,
			Automatic: true, CreatedAt: started, StartedAt: &started, FinishedAt: &end,
			Steps: []job.Step{{Name: job.StepPlan, State: job.StepDone}, {Name: job.StepWrite, State: job.StepDone, Detail: what}, {Name: job.StepVerify, State: job.StepDone}},
		}
	}
	return []job.Job{
		finished(56, "write", "Retro Games · Vol. 1", retro, "T007", "last 140 GB, tape closed as full", at(2026, time.December, 12, 22, 40)),
		finished(55, "write", "PS5 · Vol. 3", ps5, "T008", "3 items, 210 GB", at(2026, time.December, 12, 12, 10)),
		finished(54, "write", "PS5 · Vol. 3", ps5, "T008", "4 items, 260 GB", at(2026, time.November, 28, 20, 15)),
		finished(53, "write", "PS5 · Vol. 3", ps5, "T008", "2 items, 130 GB", at(2026, time.November, 25, 9, 30)),
		finished(52, "check", "Check PS4 Vol. 1", ps4, "T002", "T002 read back, 172 items", at(2026, time.November, 20, 18, 5)),
	}
}
