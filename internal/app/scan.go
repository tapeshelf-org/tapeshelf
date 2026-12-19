package app

import (
	"context"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/scan"
)

// UseScanner sets what the methods in this file use. Call it before anything else
// uses the application. The caller runs the scanner.
func (a *App) UseScanner(s *scan.Scanner) { a.scanner = s }

// Scan returns the scan of the storage folder that runs, or else the last one.
func (a *App) Scan(ctx context.Context) (scan.Status, error) { return a.scanner.Status(ctx) }

// StartScan begins a scan and returns at once. While one runs, it returns that one
// and starts nothing twice. The events ScanProgress and ScanDone say when there is
// something new.
func (a *App) StartScan(ctx context.Context, o scan.Options) (scan.Status, error) {
	return a.scanner.Start(ctx, o)
}

// CancelScan ends the scan that runs. What it has found stays in the catalog, and
// nothing counts as deleted. It does nothing if no scan runs.
func (a *App) CancelScan(ctx context.Context) (scan.Status, error) { return a.scanner.Cancel(ctx) }

// JobWithFiles returns the number of a job that uses files of the user now, or 0.
func (a *App) JobWithFiles(ctx context.Context) (int64, error) {
	return a.readingJob(ctx, job.Running, job.Pausing)
}
