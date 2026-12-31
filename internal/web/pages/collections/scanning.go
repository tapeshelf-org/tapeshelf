package collections

import (
	"context"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/fetch"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// ScanID is the fragment about the scan, for every page with numbers that come from one. It
// is empty if none runs and none is missing.
const ScanID = "collections-scan"

// ScanApp is what the fragment needs.
type ScanApp interface {
	Scan(ctx context.Context) (scan.Status, error)
	Collections(ctx context.Context) ([]collection.Collection, error)
}

// AddScan registers the fragment ScanID, for the pages that have it. now is time.Now, except in
// tests.
func AddScan(live *sse.Live, a ScanApp, now func() time.Time) {
	live.Add(ScanID, access.Read, func(ctx context.Context) (templ.Component, error) {
		var err error
		status := fetch.Get(ctx, &err, a.Scan)
		all := fetch.Get(ctx, &err, a.Collections)
		if err != nil {
			return nil, err
		}
		return Scan(NewScan(all, status, now())), nil
	}, events.ScanProgress{}, events.ScanDone{}, events.CollectionUpdated{})
}

// ScanVM is the scan that runs, or the note that one is missing.
type ScanVM struct {
	Running   *RunningVM // nil if no scan runs
	Unscanned UnscannedVM
}

func NewScan(all []collection.Collection, status scan.Status, now time.Time) ScanVM {
	if status.State == scan.Idle {
		return ScanVM{Unscanned: NewUnscanned(all, status, ScanID)}
	}
	vm := NewRunning(status, now)
	if vm.Note = copy.ScanGrows; status.Again {
		vm.Note = "" // the number of files has just become smaller
	}
	if names := unscannedNames(all); names != "" {
		vm.First = copy.ScanCompletes(names)
	}
	return ScanVM{Running: &vm}
}

// RunningVM is how far a scan is.
type RunningVM struct {
	Since string
	Bar   ui.MeterProps
	// Folder is where the scan is, "" if nobody can say, and Doing what it does there.
	Doing, Folder string
	Quiet         string // since when nothing has come from Folder, "" within the first minute
	Waits         string // for a job
	Again         string // why a place is looked at once more
	First, Note   string
}

// NewRunning is about a scan that runs. A first scan has no total, so there is no percentage and
// a mark moves in its place. A later one is compared with the scan before, as an estimate.
func NewRunning(s scan.Status, now time.Time) RunningVM {
	files := format.CountOf(s.Found.Files, copy.CollectionFile, copy.CollectionFileMany)
	size, before := format.Bytes(s.Found.Bytes), format.Count(s.Expected)
	vm := RunningVM{Doing: copy.ScanFolder, Bar: ui.MeterProps{Name: copy.ScanBar, Amount: copy.ScanFound(files, size), Unknown: true}}
	switch {
	case s.State == scan.Reading:
		vm.Doing = copy.ScanReading
		vm.Bar = ui.MeterProps{
			Name:   copy.ScanReads,
			Amount: copy.ScanReadOf(format.Count(s.Read.Files), format.CountOf(s.ToRead.Files, copy.CollectionFile, copy.CollectionFileMany)),
			Parts:  []ui.MeterPart{{Pct: format.Percent(s.Read.Bytes, s.ToRead.Bytes), Fill: ui.FillBlue}},
		}
	case s.Again:
		// Found has just become smaller, or does so if the place answers. A share of the files would go
		// back, as if something was lost.
		vm.Doing = copy.ScanAgain
	case s.Expected > 0 && s.Found.Files < s.Expected:
		vm.Bar.Unknown, vm.Bar.Parts = false, []ui.MeterPart{{Pct: format.Percent(s.Found.Files, s.Expected), Fill: ui.FillBlue}}
		vm.Bar.Amount = copy.ScanFoundOf(format.Count(s.Found.Files), before, size)
	case s.Expected > 0:
		vm.Bar.Amount = copy.ScanFoundMore(files, size, before)
	case s.Found.Files == 0:
		vm.Bar.Amount = copy.ScanCounting
	}
	if s.StartedAt != nil {
		vm.Since = copy.ScanStarted(format.At(*s.StartedAt, now))
	}
	if s.Folder != "" {
		vm.Folder = format.Path(s.Folder)
	}
	if s.QuietSince != nil {
		vm.Quiet = copy.ScanQuiet(format.DateTime(*s.QuietSince, now))
	}
	if s.Again {
		vm.Again = copy.ScanAgainHow
	}
	if s.WaitsForJob > 0 {
		vm.Waits = copy.DataScanWaits(format.Count(s.WaitsForJob))
	}
	return vm
}
