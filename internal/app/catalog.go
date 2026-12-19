package app

import (
	"context"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/backup"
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
	Backup backup.Status
}

// Catalog returns the size of the catalog and the state of its backups. It takes two
// seconds at most, also when the backup folder does not answer.
func (a *App) Catalog(ctx context.Context) (CatalogStatus, error) {
	overview, err := a.catalog.catalog.Overview(ctx)
	if err != nil {
		return CatalogStatus{}, err
	}
	backups, err := a.catalog.backups.Status(ctx)
	return CatalogStatus{overview, backups}, err
}

// BackUpCatalog starts a backup of the catalog and does not wait for it. The status
// says that it is running, and later how it ended.
func (a *App) BackUpCatalog(ctx context.Context) (CatalogStatus, error) {
	a.catalog.backups.Start()
	return a.Catalog(ctx)
}
