package app

import (
	"context"
	"path/filepath"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/backup"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/preview"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
)

// catalogUse is what the methods in this file need.
type catalogUse struct {
	catalog *catalog.Catalog
	backups *backup.Backups
}

// UseCatalog sets what Catalog and BackUpCatalog use. Call it before anything else.
// The caller runs the backups.
func (a *App) UseCatalog(c *catalog.Catalog, b *backup.Backups) { a.catalog = catalogUse{c, b} }

// CatalogStatus is the catalog as a whole, with its backups.
type CatalogStatus struct {
	catalog.Overview
	File   string // where the catalog is
	Backup backup.Status
	// Previews has the collections with previews. It is nil if this instance makes none.
	Previews []preview.Usage
	// PreviewProgress is how far the previews are, or nil like Previews.
	PreviewProgress *preview.Status
}

// UsePreviews sets who makes the previews. Call it before anything else. Without it,
// there are none.
func (a *App) UsePreviews(p *preview.Service) { a.previews = p }

// Catalog returns the size of the catalog and the state of its backups. It takes two
// seconds at most, also when the backup folder does not answer.
func (a *App) Catalog(ctx context.Context) (CatalogStatus, error) {
	overview, err := a.catalog.catalog.Overview(ctx)
	if err != nil {
		return CatalogStatus{}, err
	}
	backups, err := a.catalog.backups.Status(ctx)
	status := CatalogStatus{Overview: overview, File: filepath.Join(a.catalog.backups.DataDir, store.FileName), Backup: backups}
	if err != nil {
		return status, err
	}
	previews, err := a.Previews(ctx)
	status.Previews, status.PreviewProgress = previews.Usage, previews.Progress
	return status, err
}

// PreviewsStatus says how it is with the previews of all collections. All fields are empty
// if this instance makes none.
type PreviewsStatus struct {
	File     string // that has them all
	Progress *preview.Status
	Usage    []preview.Usage // the collections with previews
}

// Previews returns how far the previews are and how much they take.
func (a *App) Previews(ctx context.Context) (status PreviewsStatus, err error) {
	if a.previews == nil {
		return status, nil
	}
	progress := a.previews.Status()
	status.Progress = &progress
	if a.catalog.backups != nil { // a test can be without them
		status.File = filepath.Join(a.catalog.backups.DataDir, store.PreviewsFileName)
	}
	status.Usage, err = a.previews.Usage(ctx)
	return status, err
}

// PreviewProgress returns how far the previews are, and nil if this instance makes none.
// Unlike Previews, it reads nothing from a disk, so a page may ask every second.
func (a *App) PreviewProgress(context.Context) (*preview.Status, error) {
	if a.previews == nil {
		return nil, nil
	}
	progress := a.previews.Status()
	return &progress, nil
}

// DownloadBackup opens a backup of the catalog by the name that it has in Catalog. The caller
// closes it.
func (a *App) DownloadBackup(ctx context.Context, name string) (*backup.Download, error) {
	return a.catalog.backups.Download(ctx, name)
}

// BackUpCatalog starts a backup of the catalog and does not wait for it. The status
// says that it is running, and later how it ended.
func (a *App) BackUpCatalog(ctx context.Context) (CatalogStatus, error) {
	a.catalog.backups.Start()
	return a.Catalog(ctx)
}
