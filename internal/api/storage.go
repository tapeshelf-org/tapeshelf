package api

import (
	"net/http"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/storage"
)

// Mount is a mount under the storage folder in JSON.
type Mount struct {
	Path       string           `json:"path"`
	Kind       storage.Kind     `json:"kind"`
	Filesystem string           `json:"filesystem"`
	Source     string           `json:"source"`
	SourcePath string           `json:"source_path"`
	Subvolume  string           `json:"subvolume"`
	ReadOnly   bool             `json:"read_only"`
	Freeze     string           `json:"freeze"`
	State      storage.State    `json:"state"`
	Speed      MountSpeed       `json:"speed"`
	BackupsAt  string           `json:"backups_at"`
	Advice     []storage.Advice `json:"advice"`
}

// MountSpeed is the result of the read test of a mount in JSON.
type MountSpeed struct {
	State          storage.SpeedState `json:"state"`
	BytesPerSecond *int64             `json:"bytes_per_second"`
	MeasuredAt     *time.Time         `json:"measured_at"`
}

func toMount(m storage.Mount) Mount {
	result := Mount{
		Path: m.Path, Kind: m.Kind, Filesystem: m.Filesystem, Source: m.Source, SourcePath: m.SourcePath,
		Subvolume: m.Subvolume, ReadOnly: m.ReadOnly, Freeze: m.Freeze, State: m.State, BackupsAt: m.BackupsAt,
		Speed:  MountSpeed{State: m.Speed.State},
		Advice: each(m.Advice, func(a storage.Advice) storage.Advice { return a }),
	}
	if m.Speed.BytesPerSecond > 0 {
		result.Speed.BytesPerSecond = &m.Speed.BytesPerSecond
	}
	if !m.Speed.MeasuredAt.IsZero() {
		at := m.Speed.MeasuredAt.UTC()
		result.Speed.MeasuredAt = &at
	}
	return result
}

// TreeNode is a folder in JSON.
type TreeNode struct {
	Name              string   `json:"name"`
	Path              string   `json:"path"`
	SizeBytes         *int64   `json:"size_bytes"`
	Files             *int64   `json:"files"`
	Collection        string   `json:"collection"`
	CollectionsInside []string `json:"collections_inside"`
}

func toTreeNode(n storage.Node) TreeNode {
	result := TreeNode{
		Name: n.Name, Path: n.Path, Collection: n.Collection,
		CollectionsInside: each(n.CollectionsInside, func(id string) string { return id }),
	}
	if n.Totals != nil {
		result.SizeBytes, result.Files = &n.Totals.Bytes, &n.Totals.Files
	}
	return result
}

func (a *API) listMounts(r *http.Request) (*response, error) {
	s, err := a.app.Storage(r.Context())
	if err != nil {
		return nil, err
	}
	return ok(each(s.Mounts, toMount))
}

// checkMounts answers before the tests are done, so the status is 202. There is no
// job, because a job belongs to a tape drive.
func (a *API) checkMounts(r *http.Request) (*response, error) {
	if err := readBody(r, &struct{}{}); err != nil {
		return nil, err
	}
	s, err := a.app.CheckStorage(r.Context())
	if err != nil {
		return nil, err
	}
	return accepted(each(s.Mounts, toMount))
}

func (a *API) storageTree(r *http.Request) (*response, error) {
	nodes, err := a.app.StorageTree(r.Context(), r.URL.Query().Get("path"))
	if err != nil {
		return nil, err
	}
	return ok(each(nodes, toTreeNode))
}
