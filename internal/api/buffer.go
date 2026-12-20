package api

import (
	"net/http"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/buffer"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/pipeline"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
)

// Buffer is the staging folder as a buffer, and what is known about the sources, in JSON.
type Buffer struct {
	Folder                   BufferFolder   `json:"folder"`
	SizeBytes                int64          `json:"size_bytes"`
	StageBelowBytesPerSecond int64          `json:"stage_below_bytes_per_second"`
	StageAlways              []string       `json:"stage_always"`
	Sources                  []BufferSource `json:"sources"`
}

// BufferFolder is the staging folder in JSON.
type BufferFolder struct {
	Path       string        `json:"path"`
	State      storage.State `json:"state"`
	OwnMount   bool          `json:"own_mount"`
	Kind       storage.Kind  `json:"kind"`
	Filesystem string        `json:"filesystem"`
	FreeBytes  int64         `json:"free_bytes"`
	Speed      BufferSpeed   `json:"speed"`
}

// BufferSpeed is the result of the test of the staging folder in JSON.
type BufferSpeed struct {
	State                storage.SpeedState `json:"state"`
	WriteBytesPerSecond  *int64             `json:"write_bytes_per_second"`
	ReadBytesPerSecond   *int64             `json:"read_bytes_per_second"`
	MeasuredAt           *time.Time         `json:"measured_at"`
	NeededBytesPerSecond *int64             `json:"needed_bytes_per_second"`
}

// BufferSource is the advice for one source in JSON.
type BufferSource struct {
	Path           string          `json:"path"`
	BytesPerSecond *int64          `json:"bytes_per_second"`
	State          buffer.State    `json:"state"`
	Reason         *buffer.Reason  `json:"reason"`
	Remedies       []buffer.Remedy `json:"remedies"`
	Ask            bool            `json:"ask"`
	Answer         *BufferAnswer   `json:"answer"`
	Proposal       *BufferProposal `json:"proposal"`
	Last           *JobFlow        `json:"last"`
	Before         *JobFlow        `json:"before"`
}

// BufferAnswer is what the user has said in JSON.
type BufferAnswer struct {
	Answer buffer.Answer `json:"answer"`
	At     time.Time     `json:"at"`
}

// BufferProposal is a buffer for a source in JSON.
type BufferProposal struct {
	TapeGeneration     string         `json:"tape_generation"`
	TapeBytes          int64          `json:"tape_bytes"`
	SizeBytes          *int64         `json:"size_bytes"`
	RoomBytes          *int64         `json:"room_bytes"`
	DiskBytesPerSecond int64          `json:"disk_bytes_per_second"`
	Without            BufferEstimate `json:"without"`
	With               BufferEstimate `json:"with"`
	Measured           bool           `json:"measured"`
	Worth              bool           `json:"worth"`
}

// BufferEstimate is what a full tape costs in JSON.
type BufferEstimate struct {
	Stops   int    `json:"stops"`
	Seconds *int64 `json:"seconds"`
}

// JobFlow is how steadily a source has fed the tape in a job, in JSON.
type JobFlow struct {
	Job                  int64              `json:"job"`
	Source               string             `json:"source"`
	At                   time.Time          `json:"at"`
	TapeGeneration       string             `json:"tape_generation"`
	TapeBytes            int64              `json:"tape_bytes"`
	Bytes                int64              `json:"bytes"`
	StagedBytes          int64              `json:"staged_bytes"`
	NotStagedBytes       int64              `json:"not_staged_bytes"`
	Obstacle             *pipeline.Obstacle `json:"obstacle"`
	Seconds              int64              `json:"seconds"`
	Stops                int                `json:"stops"`
	StopsPerHour         *float64           `json:"stops_per_hour"`
	IdleSeconds          int64              `json:"idle_seconds"`
	Refills              int                `json:"refills"`
	RefillSeconds        int64              `json:"refill_seconds"`
	BytesPerSecond       *int64             `json:"bytes_per_second"`
	DiskBytesPerSecond   *int64             `json:"disk_bytes_per_second"`
	NeededBytesPerSecond int64              `json:"needed_bytes_per_second"`
}

func toBuffer(b app.Buffer) Buffer {
	f := b.Folder
	speed := BufferSpeed{
		State: b.Speed.State, WriteBytesPerSecond: orNull(b.Speed.Write), ReadBytesPerSecond: orNull(b.Speed.Read), NeededBytesPerSecond: orNull(b.Least),
	}
	if at := b.Speed.MeasuredAt.UTC(); !at.IsZero() {
		speed.MeasuredAt = &at
	}
	return Buffer{
		Folder: BufferFolder{
			Path: f.Path, State: f.State, OwnMount: f.State != storage.Missing && !f.InContainer, Kind: f.Kind, Filesystem: f.Filesystem, FreeBytes: f.FreeBytes,
			Speed: speed,
		},
		SizeBytes: b.Size, StageBelowBytesPerSecond: b.StageBelow, StageAlways: each(b.Always, same[string]), Sources: each(b.Sources, toBufferSource),
	}
}

func toBufferSource(s buffer.Source) BufferSource {
	result := BufferSource{Path: s.Path, BytesPerSecond: orNull(s.Speed), State: s.State, Remedies: each(s.Remedies, same[buffer.Remedy]), Ask: s.Ask}
	if s.Reason != "" {
		result.Reason = &s.Reason
	}
	if s.Given.Answer != "" {
		result.Answer = &BufferAnswer{s.Given.Answer, s.Given.At.UTC()}
	}
	if p := s.Proposal; p != nil {
		estimate := func(e buffer.Estimate) BufferEstimate {
			return BufferEstimate{e.Stops, orNull(int64(e.Time.Seconds()))}
		}
		result.Proposal = &BufferProposal{
			TapeGeneration: p.Tape.Generation.String(), TapeBytes: p.Tape.Capacity, SizeBytes: orNull(p.Size), RoomBytes: orNull(p.Room),
			DiskBytesPerSecond: p.DiskSpeed, Without: estimate(p.Without), With: estimate(p.With), Measured: p.Measured, Worth: p.Worth,
		}
	}
	for _, r := range []struct {
		from *buffer.Record
		to   **JobFlow
	}{{s.Last, &result.Last}, {s.Before, &result.Before}} {
		if r.from != nil {
			flow := toJobFlow(*r.from)
			*r.to = &flow
		}
	}
	return result
}

func toJobFlow(r buffer.Record) JobFlow {
	f := JobFlow{
		Job: r.Job, Source: r.Source, At: r.At.UTC(), TapeGeneration: r.Tape.Generation.String(), TapeBytes: r.Tape.Capacity,
		Bytes: r.Bytes, StagedBytes: r.Staged, NotStagedBytes: r.Refused, Seconds: int64(r.Took.Seconds()),
		Stops: r.Stops, IdleSeconds: int64(r.Idle.Seconds()), Refills: r.Refills, RefillSeconds: int64(r.Filling.Seconds()),
		BytesPerSecond: orNull(r.Speed()), DiskBytesPerSecond: orNull(r.DiskSpeed()), NeededBytesPerSecond: r.Tape.Generation.Slowest(),
	}
	if r.Obstacle != "" {
		f.Obstacle = &r.Obstacle
	}
	if r.Took >= time.Minute { // less says nothing about an hour
		perHour := float64(int(float64(r.Stops)/r.Took.Hours()*10)) / 10
		f.StopsPerHour = &perHour
	}
	return f
}

func (a *API) getBuffer(r *http.Request) (*response, error) {
	b, err := a.app.Buffer(r.Context())
	if err != nil {
		return nil, err
	}
	return ok(toBuffer(b))
}

// checkBuffer answers before the test is done, as checkMounts does.
func (a *API) checkBuffer(r *http.Request) (*response, error) {
	if err := readBody(r, &struct{}{}); err != nil {
		return nil, err
	}
	b, err := a.app.CheckBuffer(r.Context())
	if err != nil {
		return nil, err
	}
	return accepted(toBuffer(b))
}

func (a *API) answerBuffer(r *http.Request) (*response, error) {
	var body struct {
		Source string         `json:"source"`
		Answer *buffer.Answer `json:"answer"`
	}
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	answer := buffer.Answer("")
	if body.Answer != nil {
		answer = *body.Answer
	}
	b, err := a.app.AnswerBuffer(r.Context(), body.Source, answer)
	if err != nil {
		return nil, err
	}
	return ok(toBuffer(b))
}

func (a *API) getJobFlow(r *http.Request) (*response, error) {
	id, err := readID(r, "id")
	if err != nil {
		return nil, err
	}
	records, err := a.app.JobFlow(r.Context(), id)
	if err != nil {
		return nil, err
	}
	return ok(each(records, toJobFlow))
}
