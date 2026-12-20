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

// ConfirmDeleted says about a problem of the last scan that the files were deleted on
// purpose. version is the one of scan.Deletion. It begins a scan that marks the files,
// if it finds exactly what the user has seen.
func (a *App) ConfirmDeleted(ctx context.Context, path, version string) (scan.Status, error) {
	return a.scanner.ConfirmDeleted(ctx, path, version)
}

// JobWithFiles returns the number of a job that uses files of the user now, or 0.
func (a *App) JobWithFiles(ctx context.Context) (int64, error) { return a.OtherJobWithFiles(ctx, 0) }

// OtherJobWithFiles is JobWithFiles without one of the jobs.
func (a *App) OtherJobWithFiles(ctx context.Context, except int64) (int64, error) {
	return a.readingJob(ctx, except, job.Running, job.Pausing)
}
