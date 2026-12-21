package app

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/buffer"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/notify/notices"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/pipeline"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

const movies = "/storage/movies"

// withFlows gives the application a staging folder that is missing, and what jobs have counted.
// Nothing measures it, so what waits for that goes on waiting.
func (r *told) withFlows() (flows *buffer.Records, staging string) {
	r.t.Helper()
	root := r.t.TempDir()
	staging = filepath.Join(root, "staging")
	log := slog.New(slog.DiscardHandler)
	flows = buffer.New(log, r.store, r.bus, func(context.Context) string { return "" })
	r.UseStorage(storage.New(storage.Config{Root: root, Data: root, Staging: staging, Log: log, Bus: r.bus}), r.settings.Get)
	r.UseFlows(flows)
	return flows, staging
}

// counted adds a job that has written 900 GB of an LTO-8 tape from the share.
func (r *told) counted(flows *buffer.Records, f pipeline.Flow) (id int64) {
	r.t.Helper()
	id = r.add("long", time.Second)
	f.Bytes, f.Took, f.Read, f.ReadTime = 900e9, 4*time.Hour, 900e9, 9000*time.Second // 100 MB/s
	flows.Keep(r.ctx, id, buffer.TapeFor(8), map[string]pipeline.Flow{movies: f})
	r.pass(10 * time.Second)
	return id
}

var (
	badFlow  = pipeline.Flow{Stops: 400, Refused: 900e9, Obstacle: pipeline.NoFolder}
	goodFlow = pipeline.Flow{Staged: 900e9, Refills: 5}
)

// One message for a folder, whatever the jobs after it do, until the time of "not now" is over.
func TestTellingAboutTheBuffer(t *testing.T) {
	whenTold(t, noon, func(r *told) {
		flows, staging := r.withFlows()
		r.watching()
		r.want("nothing was written")
		const stops = "The tape keeps stopping at files from " + movies + " | In job #1, the tape has stopped 400 times in 4 h. / " +
			"That wears the tape and the drive. With a buffer on a fast disk, it would be about 63 times for a full tape, not 5,333. / Nothing is lost, and the job goes on. The page has the steps."
		r.counted(flows, badFlow)
		r.want("a job has stopped the tape", stops)
		r.counted(flows, badFlow)
		r.want("one more job")

		_, err := r.AnswerBuffer(r.ctx, movies, buffer.NotNow)
		if err != nil {
			r.t.Fatal(err)
		}
		r.counted(flows, badFlow)
		r.want("the user has said not now")
		// 31 days would take too long here, so the answer becomes older.
		err = r.store.WriteTx(r.ctx, func(q *gen.Queries) error {
			return q.SetBufferAnswer(r.ctx, gen.SetBufferAnswerParams{Source: movies, Answer: string(buffer.NotNow), At: time.Now().Add(-31 * 24 * time.Hour).Unix()})
		})
		if err != nil {
			r.t.Fatal(err)
		}
		r.add("long", time.Second) // the watcher looks again
		r.want("its time is over", strings.Replace(stops, "#1", "#3", 1))

		if err := os.Mkdir(staging, 0o700); err != nil {
			r.t.Fatal(err)
		}
		r.counted(flows, goodFlow)
		r.want("the buffer works", "The tape keeps running with files from "+movies+" | It stops about 66 times for a full tape now, not 5,333.")
		r.counted(flows, goodFlow)
		r.want("one more job with it")
	})
}

// The disk is measured only if it matters, and never next to a job.
func TestCheckBuffer(t *testing.T) {
	whenTold(t, noon, func(r *told) {
		flows, staging := r.withFlows()
		state := func(b Buffer, err error) storage.SpeedState {
			r.t.Helper()
			if err != nil {
				r.t.Fatal(err)
			}
			return b.Speed.State
		}
		first := func() storage.SpeedState {
			r.t.Helper()
			if err := r.FirstBufferCheck(r.ctx); err != nil {
				r.t.Fatal(err)
			}
			return state(r.Buffer(r.ctx))
		}
		if got := state(r.CheckBuffer(r.ctx)); got != storage.NotMeasured {
			t.Errorf("without a folder: %s", got)
		}
		if err := os.Mkdir(staging, 0o700); err != nil {
			r.t.Fatal(err)
		}
		if got := first(); got != storage.NotMeasured {
			t.Errorf("no job has needed a buffer: %s", got)
		}
		if news, err := r.BufferNews(r.ctx); err != nil || len(news.Sources) > 0 || news.Folder.Path != "" {
			t.Errorf("no job has needed a buffer: %+v, %v", news, err)
		}
		r.counted(flows, badFlow)

		id := r.add("long", time.Hour)
		if _, err := r.CheckBuffer(r.ctx); err == nil || Explain(err).Code != fault.Conflict || Explain(err).Details["job"] != id {
			t.Errorf("while a job runs: %v", err)
		}
		if got := first(); got != storage.NotMeasured {
			t.Errorf("while a job runs: %s", got)
		}
		r.pass(2 * time.Hour)
		if got := first(); got != storage.Waiting {
			t.Errorf("at the start: %s", got)
		}
		if b, err := r.Buffer(r.ctx); err != nil || b.Least != b.StageBelow {
			t.Errorf("%+v, %v", b, err)
		}
	})
}

// Old records stay in the catalog, but neither a card nor a notification asks about them.
func TestBufferAdviceExpiresAfter180Days(t *testing.T) {
	t.Parallel()
	for _, days := range []int{179, 181} {
		t.Run(fmt.Sprintf("%d days", days), func(t *testing.T) {
			t.Parallel()
			whenTold(t, noon, func(r *told) {
				flows, _ := r.withFlows()
				id := r.counted(flows, badFlow)
				// Age the committed record without running months of drive polling.
				err := r.store.WriteTx(r.ctx, func(q *gen.Queries) error {
					f := gen.AddJobFlowParams{Job: id, Source: movies, At: time.Now().Add(-time.Duration(days) * 24 * time.Hour).Unix(), Generation: 8, Capacity: buffer.TapeFor(8).Capacity}
					return q.AddJobFlow(r.ctx, f)
				})
				if err != nil {
					r.t.Fatal(err)
				}
				if kept, err := flows.OfJob(r.ctx, id); err != nil || len(kept) != 1 || kept[0].Stops != badFlow.Stops {
					r.t.Fatalf("stored record: %+v, %v", kept, err)
				}
				b, err := r.Buffer(r.ctx)
				if err != nil {
					r.t.Fatal(err)
				}
				news, err := r.BufferNews(r.ctx)
				if err != nil {
					r.t.Fatal(err)
				}
				messages, err := r.bufferNotices(r.ctx, notices.Moment{})
				if err != nil {
					r.t.Fatal(err)
				}
				want := 0
				if days == 179 {
					want = 1
				}
				if len(b.Sources) != want || len(news.Sources) != want || len(messages) != want {
					r.t.Errorf("after %d days: %d sources, %d cards, %d messages; want %d", days, len(b.Sources), len(news.Sources), len(messages), want)
				}
			})
		})
	}
}
