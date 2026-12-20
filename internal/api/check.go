package api

import (
	"net/http"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
)

// UnreadableFile is a file that the last check of a tape could not read, or that a rebuilt tape
// lacks, in JSON.
type UnreadableFile struct {
	Path       string      `json:"path"`
	SHA256     string      `json:"sha256"`
	SizeBytes  int64       `json:"size_bytes"`
	PartOffset int64       `json:"part_offset"`
	PartSize   int64       `json:"part_size_bytes"`
	OnNAS      bool        `json:"on_nas"`
	Tapes      []OtherCopy `json:"tapes"`
}

// OtherCopy is another tape with a file in JSON.
type OtherCopy struct {
	Tape       string     `json:"tape"`
	Place      string     `json:"place"`
	VerifiedAt *time.Time `json:"verified_at"`
	Suspect    bool       `json:"suspect"`
}

func toUnreadable(f app.UnreadableFile) UnreadableFile {
	return UnreadableFile{
		Path: f.Path, SHA256: hash(&f.SHA256), SizeBytes: f.Size, PartOffset: f.PartOffset, PartSize: f.PartSize, OnNAS: f.OnNAS,
		Tapes: each(f.Tapes, func(t app.OtherCopy) OtherCopy { return OtherCopy{t.Tape, t.Place, utc(t.Verified), t.Suspect} }),
	}
}

func (a *API) checkTape(r *http.Request) (*response, error) {
	return acceptedJob(a.app.CheckTape(r.Context(), r.PathValue("id")))
}

func (a *API) listUnreadable(r *http.Request) (*response, error) {
	page, err := readPage(r)
	if err != nil {
		return nil, err
	}
	lost, err := readBool(r, "lost")
	if err != nil {
		return nil, err
	}
	files, err := a.app.UnreadableFiles(r.Context(), r.PathValue("id"), lost, page)
	if err != nil {
		return nil, err
	}
	return okPage(files, toUnreadable)
}

func (a *API) listMissing(r *http.Request) (*response, error) {
	page, err := readPage(r)
	if err != nil {
		return nil, err
	}
	files, err := a.app.MissingFiles(r.Context(), r.PathValue("id"), page)
	if err != nil {
		return nil, err
	}
	return okPage(files, toUnreadable)
}
