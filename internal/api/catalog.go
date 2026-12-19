package api

import (
	"net/http"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/backup"
)

// CatalogStatus is the catalog as a whole in JSON.
type CatalogStatus struct {
	SizeBytes   int64         `json:"size_bytes"`
	Collections int64         `json:"collections"`
	Items       int64         `json:"items"`
	Files       int64         `json:"files"`
	GoneFiles   int64         `json:"gone_files"`
	Backup      CatalogBackup `json:"backup"`
	// Previews is null as long as there are no previews in tapeshelf.
	Previews []PreviewUsage `json:"previews"`
}

// CatalogBackup says how the backups of the catalog are.
type CatalogBackup struct {
	Dir        string       `json:"dir"`
	Keep       int          `json:"keep"`
	Running    bool         `json:"running"`
	NextAt     time.Time    `json:"next_at"`
	LastAt     *time.Time   `json:"last_at"`
	FailedAt   *time.Time   `json:"failed_at"`
	Problem    string       `json:"problem"`
	OnDataDisk bool         `json:"on_data_disk"`
	Files      []BackupFile `json:"files"` // null if the folder cannot be read
}

// BackupFile is a backup in the folder.
type BackupFile struct {
	Name      string    `json:"name"`
	SizeBytes int64     `json:"size_bytes"`
	MadeAt    time.Time `json:"made_at"`
}

// PreviewUsage is how much the previews of a collection take.
type PreviewUsage struct {
	Collection string `json:"collection"`
	SizeBytes  int64  `json:"size_bytes"`
}

func toCatalogStatus(s app.CatalogStatus) CatalogStatus {
	b := s.Backup
	status := CatalogStatus{
		SizeBytes: s.Bytes, Collections: s.Collections, Items: s.Items, Files: s.Files, GoneFiles: s.Gone,
		Backup: CatalogBackup{
			Dir: b.Dir, Keep: b.Keep, Running: b.Running, NextAt: b.NextAt.UTC(), LastAt: utc(b.LastAt),
			FailedAt: utc(b.FailedAt), Problem: b.Problem, OnDataDisk: b.SameDisk,
		},
	}
	if b.Files != nil {
		status.Backup.Files = each(b.Files, func(f backup.File) BackupFile { return BackupFile{f.Name, f.Size, f.MadeAt.UTC()} })
	}
	if s.Previews != nil {
		status.Previews = each(s.Previews, func(p app.PreviewUsage) PreviewUsage { return PreviewUsage{p.Collection, p.Bytes} })
	}
	return status
}

func (a *API) getCatalog(r *http.Request) (*response, error) {
	s, err := a.app.Catalog(r.Context())
	if err != nil {
		return nil, err
	}
	return ok(toCatalogStatus(s))
}

func (a *API) backUpCatalog(r *http.Request) (*response, error) {
	s, err := a.app.BackUpCatalog(r.Context())
	if err != nil {
		return nil, err
	}
	return accepted(toCatalogStatus(s))
}
