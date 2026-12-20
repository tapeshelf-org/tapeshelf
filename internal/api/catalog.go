package api

import (
	"net/http"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/attachment"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/backup"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/preview"
)

// CatalogStatus is the catalog as a whole in JSON.
type CatalogStatus struct {
	SizeBytes   int64         `json:"size_bytes"`
	Collections int64         `json:"collections"`
	Items       int64         `json:"items"`
	Files       int64         `json:"files"`
	GoneFiles   int64         `json:"gone_files"`
	Backup      CatalogBackup `json:"backup"`
	// Previews and PreviewProgress are null if this instance makes no previews.
	Previews        []PreviewUsage   `json:"previews"`
	PreviewProgress *PreviewProgress `json:"preview_progress"`
}

// PreviewProgress is how far the previews of all collections are.
type PreviewProgress struct {
	State       preview.State `json:"state"`
	Files       int64         `json:"files"`
	Done        int64         `json:"done"`
	WaitsForJob *int64        `json:"waits_for_job"`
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
	// SummaryBytes are the pictures of the entries in the summary of the collection.
	SummaryBytes int64 `json:"summary_pictures_bytes"`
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
		status.Previews = each(s.Previews, func(p preview.Usage) PreviewUsage { return PreviewUsage{p.Collection, p.Bytes, p.EntryBytes} })
	}
	if p := s.PreviewProgress; p != nil {
		status.PreviewProgress = &PreviewProgress{State: p.State, Files: p.Files, Done: p.Done}
		if p.WaitsForJob != 0 {
			status.PreviewProgress.WaitsForJob = &p.WaitsForJob
		}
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

// downloadBackup answers with the file itself, which can be too large for the memory.
func (a *API) downloadBackup(w http.ResponseWriter, r *http.Request) {
	d, err := a.app.DownloadBackup(r.Context(), r.PathValue("name"))
	if err != nil {
		write(w, a.fail(r, err))
		return
	}
	defer d.Close()
	attachment.Serve(w, r, attachment.File{Name: d.Name, Type: backup.MediaType, ModTime: d.MadeAt, Content: d})
}

func (a *API) backUpCatalog(r *http.Request) (*response, error) {
	s, err := a.app.BackUpCatalog(r.Context())
	if err != nil {
		return nil, err
	}
	return accepted(toCatalogStatus(s))
}
