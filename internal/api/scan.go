package api

import (
	"net/http"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
)

// ScanStatus is the scan that runs, or else the last one, in JSON.
type ScanStatus struct {
	State         scan.State     `json:"state"`
	Result        *scan.Result   `json:"result"`
	StartedAt     *time.Time     `json:"started_at"`
	FinishedAt    *time.Time     `json:"finished_at"`
	Found         catalog.Amount `json:"found"`
	ExpectedFiles *int64         `json:"expected_files"`
	ToRead        catalog.Amount `json:"to_read"`
	Read          catalog.Amount `json:"read"`
	WaitsForJob   *int64         `json:"waits_for_job"`
	Folder        *string        `json:"folder"`
	QuietSince    *time.Time     `json:"quiet_since"`
	Changes       ScanChanges    `json:"changes"`
	Emptied       []scan.Emptied `json:"emptied"`
	Problems      []scan.Problem `json:"problems"`
	MoreProblems  int            `json:"more_problems"`
	NotRead       []ScanNotRead  `json:"not_read"`
	MoreNotRead   int            `json:"more_not_read"`
	Unread        catalog.Amount `json:"unread"`
	NextAt        *time.Time     `json:"next_at"`
}

// ScanChanges count what a scan changed in the catalog, in JSON.
type ScanChanges struct {
	New      int `json:"new"`
	Changed  int `json:"changed"`
	Returned int `json:"returned"`
	Moved    int `json:"moved"`
	Deleted  int `json:"deleted"`
}

// ScanNotRead is a folder in no collection that the scan could not read, in JSON.
type ScanNotRead struct {
	Path    string      `json:"path"`
	Reason  scan.Reason `json:"reason"`
	At      time.Time   `json:"at"`
	Pattern *string     `json:"pattern"`
}

func toScanNotRead(n scan.NotRead) ScanNotRead {
	result := ScanNotRead{Path: n.Path, Reason: n.Reason, At: n.At.UTC()}
	if n.Pattern != "" {
		result.Pattern = &n.Pattern
	}
	return result
}

func toScanStatus(s scan.Status) ScanStatus {
	result := ScanStatus{
		State: s.State, StartedAt: utc(s.StartedAt), FinishedAt: utc(s.FinishedAt), Found: s.Found, ToRead: s.ToRead, Read: s.Read,
		QuietSince: utc(s.QuietSince),
		Emptied:    each(s.Emptied, same[scan.Emptied]),
		Problems:   each(s.Problems, same[scan.Problem]), MoreProblems: s.MoreProblems, NotRead: each(s.NotRead, toScanNotRead), MoreNotRead: s.MoreNotRead, Unread: s.Unread, NextAt: utc(s.NextAt),
		Changes: ScanChanges{
			New: s.Changes.New, Changed: s.Changes.Changed, Returned: s.Changes.Returned, Moved: s.Changes.Moved, Deleted: s.Changes.Gone,
		},
	}
	if s.Result != "" {
		result.Result = &s.Result
	}
	if s.Expected != 0 {
		result.ExpectedFiles = &s.Expected
	}
	if s.Folder != "" {
		result.Folder = &s.Folder
	}
	if s.WaitsForJob != 0 {
		result.WaitsForJob = &s.WaitsForJob
	}
	return result
}

func (a *API) getScan(r *http.Request) (*response, error) {
	s, err := a.app.Scan(r.Context())
	if err != nil {
		return nil, err
	}
	return ok(toScanStatus(s))
}

// startScan answers before the scan is done, so the status is 202. There is no job,
// because a job belongs to a tape drive.
func (a *API) startScan(r *http.Request) (*response, error) {
	var body struct {
		IncludeCloud bool `json:"include_cloud"`
	}
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	s, err := a.app.StartScan(r.Context(), scan.Options{IncludeCloud: body.IncludeCloud})
	if err != nil {
		return nil, err
	}
	return accepted(toScanStatus(s))
}

func (a *API) cancelScan(r *http.Request) (*response, error) {
	if err := readBody(r, &struct{}{}); err != nil {
		return nil, err
	}
	s, err := a.app.CancelScan(r.Context())
	if err != nil {
		return nil, err
	}
	return accepted(toScanStatus(s))
}

func (a *API) confirmDeleted(r *http.Request) (*response, error) {
	var body struct {
		Path    string `json:"path"`
		Version string `json:"version"`
	}
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	s, err := a.app.ConfirmDeleted(r.Context(), body.Path, body.Version)
	if err != nil {
		return nil, err
	}
	return accepted(toScanStatus(s))
}
