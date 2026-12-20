package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/describing"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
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

// EntryFiles is an entry of a summary with what the catalog knows about its files, in JSON.
type EntryFiles struct {
	Path    string `json:"path"` // below the storage folder, as the catalog has it
	Title   string `json:"title"`
	Edition string `json:"edition"`
	Year    *int   `json:"year"`
	Kind    string `json:"kind"` // file or folder
	// FileID and Version are what POST /jobs needs to restore a file: the newest version that can
	// come back, or else the current one. They are null for a folder.
	FileID  *int64 `json:"file_id"`
	Version *int64 `json:"version"`
	// NASStatus is that of a file. A folder is there as long as a file in it is.
	NASStatus catalog.NASStatus `json:"nas_status"`
	SizeBytes int64             `json:"size_bytes"`
	// Restorable is true if POST /jobs can restore something of it, and RestoreTapes are the
	// tapes for which such a job asks, in that order.
	Restorable   bool         `json:"restorable"`
	RestoreTapes []string     `json:"restore_tapes"`
	OnTapes      []EntryShare `json:"on_tapes"`
}

// EntryShare is how much of an entry a tape has, in JSON.
type EntryShare struct {
	TapeShare
	Volume int    `json:"volume"`
	Place  string `json:"place"`  // the id, or "" if nobody has said where it is
	Counts bool   `json:"counts"` // it can be read, as far as tapeshelf knows
}

// SummaryEntryDetails is one entry of a summary with everything, in JSON.
type SummaryEntryDetails struct {
	EntryFiles
	Collection  string `json:"collection"`
	Subtitle    string `json:"subtitle"`
	Description string `json:"description"`
	// Kept means that the exporter no longer lists it. It stays because a tape has its files.
	Kept    bool         `json:"kept"`
	Picture *string      `json:"picture"` // the address, or null
	Tags    []string     `json:"tags"`
	Fields  []EntryField `json:"fields"`
	Links   []EntryLink  `json:"links"`
	// Versions are the entries with the same group, with this one, or none.
	Versions     []EntryFiles `json:"versions"`
	MoreVersions bool         `json:"more_versions"`
}

// EntryField is a field of an entry in JSON. Value is a text, a number or a list of texts.
type EntryField struct {
	Name  string `json:"name"`
	Label string `json:"label"`
	Value any    `json:"value"`
}

// EntryLink is a link of an entry in JSON.
type EntryLink struct {
	Label   string `json:"label"`
	Address string `json:"address"`
}

func toEntryFiles(e app.EntryFiles) EntryFiles {
	size, _ := e.Size()
	result := EntryFiles{
		Path: e.Entry.Path, Title: e.Entry.Title, Edition: e.Entry.Edition, Year: orNull(e.Entry.Year), Kind: "folder", NASStatus: catalog.Deleted, SizeBytes: size,
		Restorable: e.Files.Files > 0, RestoreTapes: each(e.Files.Tapes, func(t collection.OnTapes) string { return t.Tape.ID }),
		OnTapes: each(e.Files.Held(), func(h collection.Held) EntryShare {
			return EntryShare{TapeShare: toTapeShare(h.OnTapes), Volume: h.Tape.Volume, Place: h.Tape.Place, Counts: h.Counts}
		}),
	}
	if e.OnNAS() {
		result.NASStatus = catalog.Present
	}
	if f := e.Files.File; f != nil {
		result.Kind, result.NASStatus, result.FileID, result.Version = "file", f.NAS, &f.ID, &e.Files.Version
	}
	return result
}

func (a *API) getSummaryEntry(r *http.Request) (*response, error) {
	e, err := a.app.SummaryEntry(r.Context(), r.PathValue("id"), r.URL.Query().Get("path"))
	if err != nil {
		return nil, err
	}
	if e == nil {
		return nil, fault.New(fault.NotFound, "The summary has no entry with this path.")
	}
	result := SummaryEntryDetails{
		EntryFiles: toEntryFiles(e.EntryFiles), Collection: e.Collection, Subtitle: e.Entry.Subtitle, Description: e.Entry.Description, Kept: e.Entry.Kept,
		Tags: each(e.Entry.Tags, same[string]), Fields: []EntryField{}, Links: []EntryLink{}, Versions: each(e.Versions, toEntryFiles), MoreVersions: e.MoreVersions,
	}
	for _, f := range e.Fields {
		if value, ok := e.Entry.Fields[f.Name]; ok {
			result.Fields = append(result.Fields, EntryField{f.Name, f.Label, value})
		}
	}
	for _, label := range slices.Sorted(maps.Keys(e.Entry.Links)) {
		result.Links = append(result.Links, EntryLink{label, e.Entry.Links[label]})
	}
	if e.PictureTag != "" {
		result.Picture = new(fmt.Sprintf("/api/v1/collections/%s/summary/pictures/%s?v=%s", e.Collection, e.Entry.PictureHash, url.QueryEscape(e.PictureTag)))
	}
	return ok(result)
}

func (a *API) getEntryPicture(r *http.Request) (*response, error) {
	picture, err := a.app.EntryPicture(r.Context(), r.PathValue("id"), r.PathValue("hash"))
	if err != nil {
		return nil, err
	}
	return asPicture(r, picture)
}
