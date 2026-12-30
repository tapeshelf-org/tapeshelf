package api

import (
	"encoding/json"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
)

// Job is a job in JSON.
type Job struct {
	ID         int64    `json:"id"`
	Kind       string   `json:"kind"`
	Title      string   `json:"title"`
	Collection string   `json:"collection"`
	Tapes      []string `json:"tapes"`
	TapeIndex  int      `json:"tape_index"`
	TapeCount  int      `json:"tape_count"`
	Drive      string   `json:"drive"`
	// SecondDrive only reads for the job, while Drive writes.
	SecondDrive string `json:"second_drive"`
	// Drives may run it next. It is null once the job has ended.
	Drives []string `json:"drives"`
	// Blocked says why no drive can run it now, or is empty.
	Blocked     string     `json:"blocked"`
	State       job.State  `json:"state"`
	Wait        *JobWait   `json:"wait"`
	Position    int        `json:"position"`
	AddedBy     string     `json:"added_by"`
	Automatic   bool       `json:"automatic"`
	Steps       []JobStep  `json:"steps"`
	Progress    *Progress  `json:"progress"`
	Problem     *int64     `json:"problem"`
	CreatedAt   time.Time  `json:"created_at"`
	StartedAt   *time.Time `json:"started_at"`
	FinishedAt  *time.Time `json:"finished_at"`
	ScheduledAt *time.Time `json:"scheduled_at"`
	// Spool is what waits on the disk of a drive on another computer, while the job writes there.
	Spool *JobSpool `json:"spool"`
	// Buffer is what is collected for the tape, there or in /staging, while the job writes through it.
	Buffer *JobBuffer `json:"buffer"`
	// QuietSince is since when the NAS has not answered a read of the job.
	QuietSince *time.Time `json:"quiet_since"`
}

// JobBuffer is a job.Buffer in JSON.
type JobBuffer struct {
	ArrivedBytes  int64  `json:"arrived_bytes"`
	WaitingBytes  int64  `json:"waiting_bytes"`
	RoomBytes     int64  `json:"room_bytes"`
	StartsAtBytes *int64 `json:"starts_at_bytes"`
	StartsIn      *int64 `json:"starts_in_seconds"`
	TapeRuns      bool   `json:"tape_runs"`
	Stops         int    `json:"stops"`
	Rate          int64  `json:"rate_bytes_per_second"`
}

// JobSpool is a tape.SpoolState in JSON. A speed is 0 while it is not measured.
type JobSpool struct {
	WaitingBytes int64 `json:"waiting_bytes"`
	RoomBytes    int64 `json:"room_bytes"`
	Writing      bool  `json:"writing"`
	Stops        int   `json:"stops"`
	IdleSeconds  int64 `json:"idle_seconds"`
	DiskAlone    int64 `json:"disk_alone_bytes_per_second"`
	DiskBoth     int64 `json:"disk_both_bytes_per_second"`
	DiskTurns    bool  `json:"disk_takes_turns"`
	Source       int64 `json:"source_bytes_per_second"`
}

// JobWait is what a job waits for in JSON.
type JobWait struct {
	Reason      job.Reason `json:"reason"`
	Tape        string     `json:"tape"`
	Generation  string     `json:"generation"`
	WrongTape   string     `json:"wrong_tape"`
	WrongNumber string     `json:"wrong_tape_number"`
	OutTape     string     `json:"ejected_tape"`
	OutNumber   string     `json:"ejected_tape_number"`
	// Drive is for which drive it is, if the job needs two. Also is what is missing in the other one.
	Drive        string      `json:"drive"`
	Also         *AlsoWanted `json:"also"`
	Since        time.Time   `json:"since"`
	SnoozedUntil *time.Time  `json:"snoozed_until"`
}

// AlsoWanted is a tape for a second drive in JSON.
type AlsoWanted struct {
	Reason job.Reason `json:"reason"`
	Tape   string     `json:"tape"`
	Drive  string     `json:"drive"`
}

// JobStep is a step of a job in JSON.
type JobStep struct {
	Name       string        `json:"name"`
	State      job.StepState `json:"state"`
	StartedAt  *time.Time    `json:"started_at"`
	FinishedAt *time.Time    `json:"finished_at"`
	Detail     string        `json:"detail"`
	Warning    bool          `json:"warning"`
	Rate       int64         `json:"rate_bytes_per_second"`
}

// Progress is the progress of a job in JSON.
type Progress struct {
	DoneBytes  int64  `json:"done_bytes"`
	TotalBytes int64  `json:"total_bytes"`
	Rate       int64  `json:"rate_bytes_per_second"`
	ETA        *int64 `json:"eta_seconds"`
	FilesDone  int64  `json:"files_done"`
	FilesTotal int64  `json:"files_total"`
}

// JobLogLine is a line of the log of a job in JSON.
type JobLogLine struct {
	At   time.Time `json:"at"`
	Text string    `json:"text"`
}

func toJob(j job.Job) Job {
	result := Job{
		ID: j.ID, Kind: j.Kind, Title: j.Title, Collection: j.Collection, Tapes: each(j.Tapes, same[string]), Drives: j.Drives, Blocked: j.Blocked, TapeIndex: j.TapeIndex, TapeCount: j.TapeCount,
		Drive: j.Drive, SecondDrive: j.SecondDrive, State: j.State, Position: j.Position, AddedBy: j.AddedBy, Automatic: j.Automatic,
		Steps: each(j.Steps, toJobStep), Problem: j.Problem, CreatedAt: j.CreatedAt.UTC(),
		StartedAt: utc(j.StartedAt), FinishedAt: utc(j.FinishedAt), ScheduledAt: utc(j.ScheduledAt),
	}
	if w := j.Wait; w != nil {
		result.Wait = &JobWait{Reason: w.Reason, Tape: w.Tape, Generation: generation(w.Generation), WrongTape: w.WrongTape, WrongNumber: w.WrongNumber, OutTape: w.OutTape, OutNumber: w.OutNumber, Since: w.Since.UTC(), SnoozedUntil: utc(w.SnoozedUntil), Drive: w.Drive}
		if w.Also != nil {
			result.Wait.Also = &AlsoWanted{Reason: w.Also.Reason, Tape: w.Also.Tape, Drive: w.Also.Drive}
		}
	}
	if s := j.Spool; s != nil {
		result.Spool = &JobSpool{
			WaitingBytes: s.Waiting, RoomBytes: s.Room, Writing: s.Writing, Stops: s.Stops, IdleSeconds: int64(s.Idle.Seconds()),
			DiskAlone: s.Speed.Alone, DiskBoth: s.Speed.Both, DiskTurns: s.Speed.Turns, Source: s.Speed.Source,
		}
	}
	if b := j.Buffer; b != nil {
		result.Buffer = &JobBuffer{ArrivedBytes: b.Arrived, WaitingBytes: b.Waiting, RoomBytes: b.Room, TapeRuns: b.Runs, Stops: b.Stops, Rate: b.Rate}
		if b.Starts > 0 {
			result.Buffer.StartsAtBytes = &b.Starts
		}
		if in, ok := b.StartsIn(); ok {
			result.Buffer.StartsIn = new(int64(math.Ceil(in.Seconds())))
		}
	}
	if !j.Quiet.IsZero() {
		result.QuietSince = new(j.Quiet.UTC())
	}
	if p := j.Progress; p != nil {
		result.Progress = &Progress{DoneBytes: p.Done.Bytes, TotalBytes: p.Total.Bytes, Rate: p.Rate, FilesDone: p.Done.Files, FilesTotal: p.Total.Files}
		if p.Remaining > 0 {
			seconds := int64(math.Ceil(p.Remaining.Seconds()))
			result.Progress.ETA = &seconds
		}
	}
	return result
}

func toJobStep(s job.Step) JobStep {
	return JobStep{Name: s.Name, State: s.State, StartedAt: utc(s.StartedAt), FinishedAt: utc(s.FinishedAt), Detail: s.Detail, Warning: s.Warning, Rate: s.Rate}
}

func toJobLogLine(l job.LogLine) JobLogLine { return JobLogLine{At: l.At.UTC(), Text: l.Text} }

func (a *API) listJobs(r *http.Request) (*response, error) {
	page, err := readPage(r)
	if err != nil {
		return nil, err
	}
	var states []job.State
	for _, list := range r.URL.Query()["state"] {
		for name := range strings.SplitSeq(list, ",") {
			states = append(states, job.State(name))
		}
	}
	jobs, err := a.app.Jobs(r.Context(), states, page)
	if err != nil {
		return nil, err
	}
	return okPage(jobs, toJob)
}

func (a *API) getJob(r *http.Request) (*response, error) {
	id, err := readID(r, "id")
	if err != nil {
		return nil, err
	}
	j, err := a.app.Job(r.Context(), id)
	if err != nil {
		return nil, err
	}
	return ok(toJob(*j))
}

func (a *API) getJobLog(r *http.Request) (*response, error) {
	id, err := readID(r, "id")
	if err != nil {
		return nil, err
	}
	lines, err := a.app.JobLog(r.Context(), id)
	if err != nil {
		return nil, err
	}
	return ok(each(lines, toJobLogLine))
}

// createJob knows no kind: everything in the body except kind belongs to the kind,
// which checks it in job.Kind.Describe.
func (a *API) createJob(r *http.Request) (*response, error) {
	spec, err := readSpec(r)
	if err != nil {
		return nil, err
	}
	j, err := a.app.QueueJob(r.Context(), spec)
	if err != nil {
		return nil, err
	}
	return accepted(toJob(*j))
}

func readSpec(r *http.Request) (spec job.Spec, err error) {
	params := map[string]json.RawMessage{}
	if err := readBody(r, &params); err != nil {
		return spec, err
	}
	if raw, given := params["kind"]; given && json.Unmarshal(raw, &spec.Kind) != nil {
		return spec, fault.Invalid("kind", "must be a text.")
	}
	delete(params, "kind")
	spec.Params, err = json.Marshal(params)
	return spec, err
}

func (a *API) pauseJob(r *http.Request) (*response, error) {
	id, err := readID(r, "id")
	if err != nil {
		return nil, err
	}
	return acceptedJob(a.app.PauseJob(r.Context(), id))
}

func (a *API) resumeJob(r *http.Request) (*response, error) {
	id, err := readID(r, "id")
	if err != nil {
		return nil, err
	}
	return acceptedJob(a.app.ResumeJob(r.Context(), id))
}

func (a *API) cancelJob(r *http.Request) (*response, error) {
	id, err := readID(r, "id")
	if err != nil {
		return nil, err
	}
	return acceptedJob(a.app.CancelJob(r.Context(), id))
}

func (a *API) removeJob(r *http.Request) (*response, error) {
	id, err := readID(r, "id")
	if err != nil {
		return nil, err
	}
	if err := a.app.RemoveJob(r.Context(), id); err != nil {
		return nil, err
	}
	return done()
}

func (a *API) moveJob(r *http.Request) (*response, error) {
	id, err := readID(r, "id")
	if err != nil {
		return nil, err
	}
	var body struct {
		To job.Direction `json:"to"`
	}
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	return acceptedJob(a.app.MoveJob(r.Context(), id, body.To))
}

func (a *API) runJobNow(r *http.Request) (*response, error) {
	id, err := readID(r, "id")
	if err != nil {
		return nil, err
	}
	return acceptedJob(a.app.RunJobNow(r.Context(), id))
}

func (a *API) skipJob(r *http.Request) (*response, error) {
	id, err := readID(r, "id")
	if err != nil {
		return nil, err
	}
	var body struct {
		Since *time.Time `json:"since"`
	}
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	return acceptedJob(a.app.SkipJob(r.Context(), id, body.Since))
}

func (a *API) snoozeJob(r *http.Request) (*response, error) {
	id, err := readID(r, "id")
	if err != nil {
		return nil, err
	}
	var body struct {
		Seconds int64      `json:"seconds"`
		Since   *time.Time `json:"since"`
	}
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	// A larger number would not fit into a time.Duration, and could become one that
	// is allowed.
	delay := time.Duration(max(0, min(body.Seconds, math.MaxInt32))) * time.Second
	return acceptedJob(a.app.SnoozeJob(r.Context(), id, delay, body.Since))
}

// acceptedJob answers with the job that a method of app has returned.
func acceptedJob(j *job.Job, err error) (*response, error) {
	if err != nil {
		return nil, err
	}
	return accepted(toJob(*j))
}
