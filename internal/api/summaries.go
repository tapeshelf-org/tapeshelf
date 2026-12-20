package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/describing"
)

// ExporterSettings are the settings of the program that describes a collection, in JSON.
type ExporterSettings struct {
	Address   string `json:"address"`
	TimeLimit int    `json:"time_limit_minutes"`
	MaxBundle int64  `json:"max_bundle_bytes"`
}

// exporterChanges is the block exporter of a request: missing, null to remove the exporter,
// or the fields that change.
type exporterChanges struct{ *collection.ExporterChanges }

func (e *exporterChanges) UnmarshalJSON(text []byte) error {
	if string(text) == "null" {
		e.ExporterChanges = &collection.ExporterChanges{Remove: true}
		return nil
	}
	var fields struct {
		Address   *string `json:"address"`
		TimeLimit *int    `json:"time_limit_minutes"`
		MaxBundle *int64  `json:"max_bundle_bytes"`
	}
	decoder := json.NewDecoder(bytes.NewReader(text))
	decoder.DisallowUnknownFields() // the one of the body does not reach this far
	if err := decoder.Decode(&fields); err != nil {
		return err
	}
	e.ExporterChanges = &collection.ExporterChanges{Address: fields.Address, TimeLimit: fields.TimeLimit, MaxBundle: fields.MaxBundle}
	return nil
}

// Summary is the state of the summary of a collection in JSON.
type Summary struct {
	Collection string            `json:"collection"`
	Exporter   *ExporterSettings `json:"exporter"` // null without one
	Running    *SummaryRun       `json:"running"`  // null while nobody is asked
	Last       *SummaryResult    `json:"last"`     // null before the first good answer
	Failure    *SummaryFailure   `json:"failure"`  // null if the last run was good
}

// SummaryRun is a question to an exporter that is going on, in JSON.
type SummaryRun struct {
	Since     time.Time `json:"since"`
	Reason    string    `json:"reason"`
	Job       *int64    `json:"job"`
	TimeLimit int64     `json:"time_limit_seconds"`
}

// SummaryResult is the last good answer of an exporter in JSON.
type SummaryResult struct {
	At          time.Time `json:"at"`
	Reason      string    `json:"reason"` // write or update
	Took        float64   `json:"took_seconds"`
	Exporter    string    `json:"exporter"`
	Version     string    `json:"exporter_version"`
	GeneratedAt time.Time `json:"generated_at"`
	EntryOne    string    `json:"entry_one"` // such as game
	EntryMany   string    `json:"entry_many"`
	Entries     int64     `json:"entries"`
	Kept        int64     `json:"kept_entries"` // not among Entries
	Things      int64     `json:"things"`       // of both, if versions of one thing count as one
	Pictures    int64     `json:"pictures"`
	// PictureFiles is null while nobody has counted them, and if this instance makes none.
	PictureFiles *SummaryPictures `json:"picture_files"`
	WithoutPath  int64            `json:"entries_without_path"`
	LeftOut      int64            `json:"left_out_entries"`
	ItemsWithout int64            `json:"items_without_entry"`
	Problems     []SummaryProblem `json:"problems"`
	MoreProblems int64            `json:"more_problems"`
}

// SummaryPictures is how far the small pictures of the entries are, in JSON.
type SummaryPictures struct {
	Ready   int64   `json:"ready"`
	Waiting int64   `json:"waiting"`
	LeftOut int64   `json:"left_out"`
	Missing int64   `json:"missing"`
	Trouble *string `json:"trouble"` // why nobody works on Waiting
}

// SummaryProblem says what is wrong with a part of a bundle, in JSON.
type SummaryProblem struct {
	Line   *int   `json:"line"` // of summary.jsonl; null for a file
	File   string `json:"file"`
	Reason string `json:"reason"`
}

// SummaryFailure is a run that has changed nothing, in JSON.
type SummaryFailure struct {
	At      time.Time `json:"at"`
	Reason  string    `json:"reason"`
	Took    float64   `json:"took_seconds"`
	Message string    `json:"message"`
}

func toSummary(s describing.Summary) Summary {
	result := Summary{Collection: s.Collection, Exporter: (*ExporterSettings)(s.Exporter)}
	if r := s.Running; r != nil {
		result.Running = &SummaryRun{Since: r.Since.UTC().Truncate(time.Second), Reason: r.Reason, TimeLimit: int64(r.Limit.Seconds())}
		if r.Job != 0 {
			result.Running.Job = &r.Job
		}
	}
	last := s.Last
	if last == nil {
		return result
	}
	if f := last.Failure; f != nil {
		result.Failure = &SummaryFailure{f.At.UTC(), f.Reason, f.Took.Seconds(), f.Message}
	}
	if last.Run == 0 {
		return result
	}
	result.Last = &SummaryResult{
		At: last.At.UTC(), Reason: last.Reason, Took: last.Took.Seconds(), Exporter: last.Exporter.Name, Version: last.Exporter.Version,
		GeneratedAt: last.GeneratedAt.UTC(), EntryOne: last.Entry.One, EntryMany: last.Entry.Many,
		Entries: last.Entries, Kept: last.Kept, Things: last.Things, Pictures: last.Pictures, WithoutPath: last.WithoutPath, LeftOut: last.LeftOut, ItemsWithout: last.ItemsWithout,
		Problems: []SummaryProblem{},
	}
	problems, more := s.Problems()
	result.Last.MoreProblems = more
	if p := s.Pictures; p != nil {
		result.Last.PictureFiles = &SummaryPictures{Ready: p.Ready, Waiting: p.Waiting, LeftOut: s.PicturesLeftOut(), Missing: p.Missing}
		if p.Trouble != "" {
			result.Last.PictureFiles.Trouble = &p.Trouble
		}
	}
	for _, p := range problems {
		problem := SummaryProblem{File: p.File, Reason: p.Reason}
		if p.Line > 0 {
			problem.Line = &p.Line
		}
		result.Last.Problems = append(result.Last.Problems, problem)
	}
	return result
}

func (a *API) getSummary(r *http.Request) (*response, error) {
	s, err := a.app.Summary(r.Context(), r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	return ok(toSummary(*s))
}

// updateSummary answers before the exporter does, so the status is 202. There is no job,
// because a job belongs to a tape drive.
func (a *API) updateSummary(r *http.Request) (*response, error) {
	if err := readBody(r, &struct{}{}); err != nil {
		return nil, err
	}
	s, err := a.app.UpdateSummary(r.Context(), r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	return accepted(toSummary(*s))
}

// ExporterTest is the answer of an exporter to the question who it is, in JSON.
type ExporterTest struct {
	OK        bool   `json:"ok"`
	Detail    string `json:"detail"`
	Exporter  string `json:"exporter"`
	Version   string `json:"exporter_version"`
	Contracts []int  `json:"contracts"`
}

func (a *API) testExporter(r *http.Request) (*response, error) {
	var body struct {
		Address *string `json:"address"`
	}
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	t, err := a.app.TestExporter(r.Context(), r.PathValue("id"), body.Address)
	if err != nil {
		return nil, err
	}
	return ok(ExporterTest{t.OK, t.Detail, t.Exporter, t.Version, each(t.Contracts, same[int])})
}
