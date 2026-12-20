package api

import (
	"net/http"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
)

// PastFiles is a page of what a snapshot had in a folder, in JSON.
type PastFiles struct {
	Snapshot int64        `json:"snapshot"`
	TakenAt  time.Time    `json:"taken_at"`
	NextAt   *time.Time   `json:"next_taken_at"`
	Only     catalog.Only `json:"only"`
	Folder   PastFolder   `json:"folder"`
	Items    []PastEntry  `json:"items"`
	Next     *string      `json:"next_cursor"`
}

// PastFolder is a folder as it was, in JSON.
type PastFolder struct {
	Path         string `json:"path"`
	Files        int64  `json:"files"`
	SizeBytes    int64  `json:"size_bytes"`
	LeftOutFiles int64  `json:"left_out_files"`
}

// PastFile is a file as it was, in JSON.
type PastFile struct {
	ID         int64             `json:"id"`
	Path       string            `json:"path"`
	SizeBytes  int64             `json:"size_bytes"`
	ModifiedAt *time.Time        `json:"modified_at"`
	SHA256     string            `json:"sha256"`
	LeftOut    bool              `json:"left_out"`
	Same       bool              `json:"same"`
	NASStatus  catalog.NASStatus `json:"nas_status"`
	MovedTo    string            `json:"moved_to"`
	Locations  []Location        `json:"locations"`
}

// PastEntry is a folder or a file in a list, in JSON. The other one is null.
type PastEntry struct {
	Folder *PastFolder `json:"folder"`
	File   *PastFile   `json:"file"`
}

func toPastFolder(f collection.PastFolder) PastFolder {
	return PastFolder{Path: f.Path, Files: f.Files, SizeBytes: f.Bytes, LeftOutFiles: f.LeftOut}
}

func toPastEntry(e collection.PastEntry) (result PastEntry) {
	if e.Folder != nil {
		result.Folder = new(toPastFolder(*e.Folder))
	}
	if f := e.File; f != nil {
		result.File = &PastFile{ID: f.ID, Path: f.Path, LeftOut: f.LeftOut, Same: f.Same(), NASStatus: f.Now.NAS, MovedTo: f.Now.MovedTo, Locations: []Location{}}
		if !f.LeftOut { // otherwise nobody knows what it was like
			result.File.SizeBytes, result.File.SHA256, result.File.ModifiedAt = f.Size, hash(f.SHA256), new(f.ModTime.UTC())
			result.File.Locations = each(f.Versions[0].Locations, toLocation)
		}
	}
	return result
}

func (a *API) listPastFiles(r *http.Request) (*response, error) {
	page, err := readPage(r)
	if err != nil {
		return nil, err
	}
	query := r.URL.Query()
	filter := collection.PastFilter{AsOf: time.Now(), Only: catalog.Only(query.Get("only")), Folder: query.Get("path"), Text: query.Get("q")}
	if at := query.Get("as_of"); at != "" {
		if filter.AsOf, err = time.Parse(time.RFC3339, at); err != nil {
			return nil, fault.Invalid("as_of", "must be a time such as 2026-09-30T23:59:59Z.")
		}
	}
	found, err := a.app.PastFiles(r.Context(), r.PathValue("id"), filter, page)
	if err != nil {
		return nil, err
	}
	result := PastFiles{
		Snapshot: found.Snapshot.ID, TakenAt: found.Snapshot.TakenAt.UTC(), Only: filter.Only, Folder: toPastFolder(found.Here), Items: each(found.Items, toPastEntry),
	}
	if next := found.Snapshot.Next; next != nil {
		result.NextAt = new(next.TakenAt.UTC())
	}
	if found.Next != "" {
		result.Next = &found.Next
	}
	return ok(result)
}
