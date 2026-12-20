// Package buffer knows whether the tape keeps running while files are written to it, and what
// a buffer on a disk would change if it does not.
//
// A drive cannot write as slowly as it likes. If a source gives less, the tape stops, goes back
// and starts again, which wears it. So internal/pipeline collects the files of a slow source in
// the staging folder first, which is the buffer here. If that does not work, the files go to the
// tape directly and nothing fails, so somebody has to say it.
//
//   - Records keeps for each job and source what pipeline.Flow has counted.
//   - Advise decides for each source whether the tape stops too often, why, and what the user can
//     do about it. Nothing else decides that.
//   - Model calculates how often the tape stops for a source, with a buffer and without one.
//
// Nothing here may fail a job, or ask for something that does not help. The limits in advice.go
// are provisional until somebody has measured a real drive; see the issue tapeshelf-ebk.6.
//
// The drive itself counts how often it goes back, in log page 34h. That is not used: nobody knows
// yet whether the page can be read while LTFS has the drive without disturbing the write, nor
// whether the number is about the last 100 MB or everything since the load. See "Run 2" and
// "Run 3" in docs/hardware-runs.md.
package buffer

import (
	"context"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/pipeline"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// Records has what the jobs have counted, and what the user has answered.
type Records struct {
	log   *slog.Logger
	store *store.Store
	bus   *events.Bus
	disk  func(context.Context) string
}

// New returns the records. disk says what the staging folder is on, as storage.OwnFolder.Disk.
func New(log *slog.Logger, st *store.Store, bus *events.Bus, disk func(context.Context) string) *Records {
	return &Records{log: log, store: st, bus: bus, disk: disk}
}

// Tape is what a job writes to.
type Tape struct {
	Generation tape.Generation
	Capacity   int64
}

// Record is how one source has fed the tape in one job.
type Record struct {
	Job int64
	// Source is the path of a mount, or the staging folder for a job that copies from there.
	Source string
	At     time.Time // of the last change
	// Tape is the last one of the job.
	Tape Tape
	// Disk is what the staging folder was on.
	Disk string
	pipeline.Flow
}

// Speed is how fast the source was read, in bytes per second, or 0 if that is not known.
func (r *Record) Speed() int64 { return rate(r.Read, r.ReadTime) }

// DiskSpeed is how fast the staging folder was read, or 0 if that is not known.
func (r *Record) DiskSpeed() int64 { return rate(r.Spooled, r.SpoolTime) }

func rate(bytes int64, took time.Duration) int64 {
	if took < time.Second { // the disk was not asked, only the memory of the computer
		return 0
	}
	return int64(float64(bytes) / took.Seconds())
}

// Keep adds what a job has counted since the last call, by source. It only writes an error to
// the log, because the numbers are not worth a job.
func (r *Records) Keep(ctx context.Context, job int64, t Tape, flows map[string]pipeline.Flow) {
	if len(flows) == 0 {
		return
	}
	ctx = context.WithoutCancel(ctx) // a job that stops has counted too
	disk, now := r.disk(ctx), time.Now().Unix()
	tell := false
	err := r.store.WriteTx(ctx, func(q *gen.Queries) error {
		for _, source := range slices.Sorted(maps.Keys(flows)) {
			f := flows[source]
			tell = tell || f.Stops+f.Refills > 0
			err := q.AddJobFlow(ctx, gen.AddJobFlowParams{
				Job: job, Source: source, At: now, Generation: int64(t.Generation), Capacity: t.Capacity, Disk: disk,
				Bytes: f.Bytes, Staged: f.Staged, Refused: f.Refused, Obstacle: string(f.Obstacle), Largest: f.Largest, Took: f.Took.Milliseconds(),
				Stops: int64(f.Stops), Idle: f.Idle.Milliseconds(), Refills: int64(f.Refills), Cramped: int64(f.Cramped), Filling: f.Filling.Milliseconds(),
				Read: f.Read, ReadTime: f.ReadTime.Milliseconds(), Spooled: f.Spooled, SpoolTime: f.SpoolTime.Milliseconds(),
			})
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		r.log.WarnContext(ctx, "cannot store how steadily a tape was written", "job", job, "err", err)
	} else if tell {
		r.bus.Publish(events.BufferUpdated{})
	}
}

// OfJob returns what one job has counted, by source.
func (r *Records) OfJob(ctx context.Context, job int64) ([]Record, error) {
	rows, err := r.store.Read().ListJobFlows(ctx, job)
	return recordsOf(rows), err
}

// Since returns what all jobs have counted since a time, the newest first.
func (r *Records) Since(ctx context.Context, at time.Time) ([]Record, error) {
	rows, err := r.store.Read().ListJobFlowsSince(ctx, at.Unix())
	return recordsOf(rows), err
}

func recordsOf(rows []gen.JobFlow) []Record {
	records := make([]Record, len(rows))
	for i, f := range rows {
		ms := func(n int64) time.Duration { return time.Duration(n) * time.Millisecond }
		records[i] = Record{
			Job: f.Job, Source: f.Source, At: time.Unix(f.At, 0), Tape: Tape{tape.Generation(f.Generation), f.Capacity}, Disk: f.Disk,
			Flow: pipeline.Flow{
				Bytes: f.Bytes, Staged: f.Staged, Refused: f.Refused, Obstacle: pipeline.Obstacle(f.Obstacle), Largest: f.Largest, Took: ms(f.Took),
				Stops: int(f.Stops), Idle: ms(f.Idle), Refills: int(f.Refills), Cramped: int(f.Cramped), Filling: ms(f.Filling),
				Read: f.Read, ReadTime: ms(f.ReadTime), Spooled: f.Spooled, SpoolTime: ms(f.SpoolTime),
			},
		}
	}
	return records
}

// Answer is what the user has said to the question whether a source needs a buffer.
type Answer string

const (
	// NotNow means that nobody asks again for the time NotNowFor.
	NotNow Answer = "not_now"
	// Never means that nobody asks again for this source.
	Never Answer = "never"
)

// NotNowFor is how long NotNow lasts.
const NotNowFor = 30 * 24 * time.Hour

// Given is an Answer and its time.
type Given struct {
	Answer Answer
	At     time.Time
}

// Answers returns what the user has answered, by source.
func (r *Records) Answers(ctx context.Context) (map[string]Given, error) {
	rows, err := r.store.Read().ListBufferAnswers(ctx)
	if err != nil {
		return nil, err
	}
	answers := map[string]Given{}
	for _, a := range rows {
		answers[a.Source] = Given{Answer(a.Answer), time.Unix(a.At, 0)}
	}
	return answers, nil
}

// SetAnswer stores the answer for a source, or forgets it if it is "".
func (r *Records) SetAnswer(ctx context.Context, source string, a Answer) error {
	err := r.store.WriteTx(ctx, func(q *gen.Queries) error {
		if a == "" {
			return q.DeleteBufferAnswer(ctx, source)
		}
		return q.SetBufferAnswer(ctx, gen.SetBufferAnswerParams{Source: source, Answer: string(a), At: time.Now().Unix()})
	})
	if err == nil {
		r.bus.Publish(events.BufferUpdated{})
	}
	return err
}
