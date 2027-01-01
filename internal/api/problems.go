package api

import (
	"net/http"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
)

// Problem is something that waits for an answer, or has got one, in JSON.
type Problem struct {
	ID         int64           `json:"id"`
	Kind       app.ProblemKind `json:"kind"`
	Job        *int64          `json:"job"`
	Tape       string          `json:"tape"`
	Drive      string          `json:"drive"`
	Message    string          `json:"message"`
	Actions    []string        `json:"actions"`
	Action     string          `json:"action"`
	OpenedAt   time.Time       `json:"opened_at"`
	ResolvedAt *time.Time      `json:"resolved_at"`
	Erase      *EraseQuestion  `json:"erase"`
	Check      *CheckFacts     `json:"check"`
	NoEnd      *NoEndFacts     `json:"no_end"`
	OnlyCopy   *OnlyCopyFacts  `json:"only_copy"`
}

// OnlyCopyFacts says what a power cut could take away, in JSON.
type OnlyCopyFacts struct {
	Files       int64 `json:"files"`
	SizeBytes   int64 `json:"size_bytes"`
	UnsureFiles int64 `json:"unsure_files"`
	MayHaveMore bool  `json:"may_have_unknown_files"`
	EndsChain   bool  `json:"blank_tape_ends_chain"`
}

// NoEndFacts says where the files of a tape without an end of data are now, in JSON.
type NoEndFacts struct {
	FoundAt      time.Time `json:"found_at"`
	Counted      bool      `json:"counted"`
	Files        int64     `json:"files"`
	SizeBytes    int64     `json:"size_bytes"`
	OnNASFiles   int64     `json:"on_nas_files"`
	OnNASBytes   int64     `json:"on_nas_bytes"`
	OnTapesFiles int64     `json:"on_tapes_files"`
	OnTapesBytes int64     `json:"on_tapes_bytes"`
	OnlyFiles    int64     `json:"only_files"`
	OnlyBytes    int64     `json:"only_bytes"`
	NotSeenFiles int64     `json:"not_seen_files"`
	NotSeenBytes int64     `json:"not_seen_bytes"`
	MayHaveMore  bool      `json:"may_have_unknown_files"`
}

// CheckFacts is what a check could not read, in JSON.
type CheckFacts struct {
	Files       int64 `json:"files"`
	Unreadable  int64 `json:"unreadable"`
	OnNAS       int64 `json:"on_nas"`
	OnTapes     int64 `json:"on_tapes"`
	Lost        int64 `json:"lost"`
	Description bool  `json:"description_damaged"`
}

// EraseQuestion is the tape that would be erased in JSON. Files is null if nobody can read
// it.
type EraseQuestion struct {
	Name       string            `json:"name"`
	Cartridge  string            `json:"cartridge"`
	Generation string            `json:"generation"`
	Files      *int64            `json:"files"`
	SizeBytes  *int64            `json:"size_bytes"`
	Folders    []string          `json:"folders"`
	Tapeshelf  bool              `json:"tapeshelf"`
	Number     string            `json:"number"`
	Collection string            `json:"collection"`
	State      library.Condition `json:"state"`
	OnlyFiles  int64             `json:"only_files"`
	OnlyBytes  int64             `json:"only_bytes"`

	NotSeenFiles int64 `json:"not_seen_files"`
	NotSeenBytes int64 `json:"not_seen_bytes"`
	MayHaveMore  bool  `json:"may_have_unknown_files"`
}

func toProblem(p app.Problem) Problem {
	result := Problem{
		ID: p.ID, Kind: p.Kind, Tape: p.Tape, Drive: p.Drive, Actions: each(p.Actions(), same[string]), Action: p.Action, Message: p.Message,
		OpenedAt: p.OpenedAt.UTC(), ResolvedAt: utc(p.ResolvedAt),
	}
	if p.Job != nil {
		result.Job = &p.Job.ID
	}
	if c := p.Check; p.Kind == app.ProblemTapeCheck {
		result.Check = &CheckFacts{c.Files, c.Unreadable, c.OnNAS, c.OnTapes, c.Lost, c.Description}
	}
	if f := p.OnlyCopy; p.Kind == app.ProblemOnlyCopy {
		result.OnlyCopy = &OnlyCopyFacts{f.Files, f.Bytes, f.Unsure, f.Unknown, f.Chain}
	}
	if f := p.NoEnd; p.Kind == app.ProblemTapeNoEnd {
		result.NoEnd = &NoEndFacts{
			f.FoundAt.UTC(), f.Counted, f.Files, f.Bytes, f.OnNASFiles, f.OnNASBytes, f.OnTapesFiles, f.OnTapesBytes, f.OnlyFiles, f.OnlyBytes,
			f.NotSeenFiles, f.NotSeenBytes, f.Unknown,
		}
	}
	if q := p.Erase; q != nil {
		e := &EraseQuestion{Name: q.Name, Cartridge: q.Cartridge, Generation: generation(q.Generation), Folders: []string{}}
		if f := q.Found; f != nil {
			e.Files, e.SizeBytes, e.Folders = &f.Files, &f.Bytes, each(f.Folders, same[string])
		}
		if t := q.Archive; t != nil {
			e.Tapeshelf, e.Number, e.Collection = true, t.Tape, t.Collection
		}
		if k := q.Known; k != nil {
			e.Tapeshelf, e.Number, e.State, e.OnlyFiles, e.OnlyBytes = true, k.Tape, k.Condition, k.OnlyFiles, k.OnlyBytes
			e.NotSeenFiles, e.NotSeenBytes, e.MayHaveMore = k.NotSeenFiles, k.NotSeenBytes, k.Unknown
		}
		result.Erase = e
	}
	return result
}

func (a *API) listProblems(r *http.Request) (*response, error) {
	page, err := readPage(r)
	if err != nil {
		return nil, err
	}
	open, err := readBool(r, "open")
	if err != nil {
		return nil, err
	}
	problems, err := a.app.ListProblems(r.Context(), open, page)
	if err != nil {
		return nil, err
	}
	return okPage(problems, toProblem)
}

func (a *API) getProblem(r *http.Request) (*response, error) {
	id, err := readID(r, "id")
	if err != nil {
		return nil, err
	}
	p, err := a.app.Problem(r.Context(), id)
	if err != nil {
		return nil, err
	}
	return ok(toProblem(p))
}

func (a *API) resolveProblem(r *http.Request) (*response, error) {
	id, err := readID(r, "id")
	if err != nil {
		return nil, err
	}
	var body struct {
		Action  string `json:"action"`
		Confirm string `json:"confirm"`
	}
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	p, err := a.app.ResolveProblem(r.Context(), id, body.Action, body.Confirm)
	if err != nil {
		return nil, err
	}
	return ok(toProblem(p))
}
