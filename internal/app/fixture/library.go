package fixture

import (
	"context"
	"fmt"
	"slices"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/backup"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/label/printing"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/preview"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// Collections returns all of them in the order in which they were added.
func (a *App) Collections(context.Context) ([]collection.Collection, error) {
	var all []collection.Collection
	for _, c := range a.home.collections {
		c.Volumes = a.home.volumes(c.ID)
		all = append(all, c.Collection)
	}
	return all, nil
}

// Collection returns one collection.
func (a *App) Collection(_ context.Context, id string) (*collection.Collection, error) {
	for _, c := range a.home.collections {
		if c.ID == id {
			c.Volumes = a.home.volumes(id)
			return &c.Collection, nil
		}
	}
	return nil, noCollection(id)
}

func noCollection(id string) error {
	return fault.New(fault.NotFound, "There is no collection %s.", id)
}

// Volumes returns the volumes of a collection with their copies, also those that a job
// in the queue is going to write.
func (a *App) Volumes(ctx context.Context, id string) ([]library.Volume, error) {
	if _, err := a.Collection(ctx, id); err != nil {
		return nil, err
	}
	return a.home.volumes(id), nil
}

// Tapes returns all tapes that were ever formatted, by number.
func (a *App) Tapes(context.Context) ([]library.Tape, error) { return slices.Clone(a.home.tapes), nil }

// Tape returns one tape.
func (a *App) Tape(_ context.Context, id string) (library.Tape, error) {
	for _, t := range a.home.tapes {
		if t.ID == id {
			return t, nil
		}
	}
	return library.Tape{}, fault.New(fault.NotFound, "There is no tape %s.", id)
}

// Places returns where tapes are kept. The first one has the drive.
func (a *App) Places(context.Context) ([]library.Place, error) {
	return slices.Clone(a.home.places), nil
}

// Trips returns all trips, the newest first.
func (a *App) Trips(context.Context) ([]library.Trip, error) { return slices.Clone(a.home.trips), nil }

// Scan returns when the storage folder was read, and what was found.
func (a *App) Scan(context.Context) (scan.Status, error) { return a.home.scan, nil }

// Catalog returns the size of the catalog and the state of its backups.
func (a *App) Catalog(ctx context.Context) (app.CatalogStatus, error) {
	s := app.CatalogStatus{Overview: catalog.Overview{Collections: int64(len(a.home.collections))}, File: "/data/catalog.db"}
	for _, c := range a.home.collections {
		s.Items += c.Statistics.Items
		s.Files += c.Statistics.Files
		s.Gone += c.Statistics.Gone
	}
	s.Bytes = 353 * s.Files // the mockup says 180 MB for its half a million files
	s.Backup = backup.Status{Dir: "/storage/backup/tapeshelf", Keep: 30, NextAt: at(2026, 12, 19, 4, 0), LastAt: a.home.backupAt, Files: []backup.File{}}
	for night := range s.Backup.Keep {
		if a.home.backupAt != nil {
			made := a.home.backupAt.AddDate(0, 0, -night)
			name := "tapeshelf-catalog-5e1f07a2-" + made.UTC().Format("20060102T150405Z") + ".db.zst"
			s.Backup.Files = append(s.Backup.Files, backup.File{Name: name, Size: s.Bytes / 3, MadeAt: made})
		}
	}
	previews, err := a.Previews(ctx)
	s.Previews = previews.Usage
	return s, err
}

// Previews returns how much the previews take, and how far they are.
func (a *App) Previews(ctx context.Context) (s app.PreviewsStatus, err error) {
	s.File = "/data/previews.db"
	s.Progress, _ = a.PreviewProgress(ctx)
	for _, c := range a.home.collections {
		if c.Kind == collection.Photos {
			one := preview.Usage{Collection: c.ID, Bytes: 160_000_000}
			if s.Progress != nil {
				one.Bytes = s.Progress.Of(c.ID).Done * previewBytes
			}
			s.Usage = append(s.Usage, one)
		}
	}
	return s, nil
}

// madePreviews is how far the previews are on the first day, as in the mockup FirstDay (07).
const madePreviews = 31 // percent

// previewBytes is about what one preview with 160 px takes. The 33,000 that Everyday has here
// take 160 MB.
const previewBytes = 4_800

// PreviewProgress returns the previews of the fresh install while they are being made, right
// after the setup. photoRuns says which ones are made. The other scenarios have all of them.
func (a *App) PreviewProgress(context.Context) (*preview.Status, error) {
	if a.scenario != FreshInstall {
		return nil, nil
	}
	s := preview.Status{State: preview.Making}
	for _, c := range a.home.collections {
		if c.Kind == collection.Photos {
			files := c.waiting.files
			// Rounded up, so that format.Percent, which rounds down, says the same number.
			done := (files*madePreviews + 99) / 100
			s.Files, s.Done = s.Files+files, s.Done+done
			s.Collections = append(s.Collections, preview.CollectionStatus{Collection: c.ID, Files: files, Done: done})
		}
	}
	return &s, nil
}

// DownloadBackup is refused, because there is no file behind the names.
func (a *App) DownloadBackup(context.Context, string) (*backup.Download, error) {
	return nil, Refused()
}

// BackUpCatalog is refused, as every other action.
func (a *App) BackUpCatalog(context.Context) (app.CatalogStatus, error) {
	return app.CatalogStatus{}, Refused()
}

// UpcomingNumbers returns the next numbers with the rules of the package library, and the
// settings that the household has: T, three digits, and original + 100 for copies.
func (a *App) UpcomingNumbers(ctx context.Context) (library.Upcoming, error) {
	next, err := a.labels(ctx, printing.Request{Select: printing.NextBlank, Count: 1})
	if err != nil {
		return library.Upcoming{}, err
	}
	var newest tape.Generation
	for _, d := range a.home.drives {
		if d.Role != drives.RoleReadOnly {
			newest = max(newest, d.Generation)
		}
	}
	u := library.Upcoming{Tape: next[0].Number, Barcode: barcode(next[0].Number, newest)}
	if missing := a.home.missingCopies(); len(missing) > 0 {
		var original int
		if _, err := fmt.Sscanf(missing[0].From, "T%d", &original); err != nil {
			return library.Upcoming{}, err
		}
		u.Copy, u.CopyOf = fmt.Sprintf("T%03d", original+100*(missing[0].Copy-1)), missing[0].Name
	}
	return u, nil
}

// EditTape is refused, as every other action.
func (a *App) EditTape(context.Context, string, int64, library.Changes) (library.Tape, error) {
	return library.Tape{}, Refused()
}
