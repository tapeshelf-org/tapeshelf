package app

import (
	"context"
	"encoding/json"
	"log/slog"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// leaves is the context of a client that goes away as soon as something is published, which is right
// after a change was stored.
type leaves struct {
	context.Context
	bus    *events.Bus
	before uint64
}

var gone = func() <-chan struct{} { c := make(chan struct{}); close(c); return c }()

func (l leaves) Done() <-chan struct{} {
	if l.bus.LastID() != l.before {
		return gone
	}
	return nil
}

func (l leaves) Err() error {
	if l.bus.LastID() != l.before {
		return context.Canceled
	}
	return nil
}

// A change that is stored is no error, and the job that waits follows it, also if nobody waits for the
// answer any more.
func TestTheClientLeavesAfterAChange(t *testing.T) {
	ctx := access.With(t.Context(), accesstest.Owner)
	log, st, bus := slog.New(slog.DiscardHandler), storetest.New(t), events.New()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	registry, err := drives.Open(ctx, log, st, bus, func(context.Context) ([]tape.Drive, error) { return nil, nil })
	must(err)
	followed := 0
	engine := job.New(job.Config{Log: log, Store: st, Bus: bus, Drives: registry, Explain: Explain})
	description := func(json.RawMessage) (job.Description, error) {
		return job.Description{Title: "Films", Collection: "films", Access: job.WriteNewTape, Steps: []string{job.StepWrite}}, nil
	}
	engine.Register(collection.WriteJob, &jobtest.Kind{OnDescribe: description, OnFollow: func(params json.RawMessage) (job.Description, error) {
		followed++
		return description(params)
	}})
	a := New(log, st, registry, engine, Versions{})
	a.UseCollections(collection.New(st, bus, storage.New(storage.Config{Root: t.TempDir(), Log: log, Bus: bus})))
	c, err := a.CreateCollection(ctx, collection.Changes{Name: new("Films"), Kind: new(collection.Archive)}, nil)
	must(err)
	_, err = engine.Queue(ctx, job.Spec{Kind: collection.WriteJob})
	must(err)

	for name, change := range map[string]func(ctx context.Context, version int64) error{
		"another exporter": func(ctx context.Context, version int64) error {
			_, err := a.UpdateCollection(ctx, c.ID, version, collection.Changes{Exporter: &collection.ExporterChanges{Address: new("http://films:8080")}})
			return err
		},
		"another choice": func(ctx context.Context, version int64) error {
			_, err := a.ChooseItems(ctx, c.ID, collection.ChoiceRequest{Version: version, NewItems: collection.ItemsLater})
			return err
		},
	} {
		before, err := a.Collection(ctx, c.ID)
		must(err)
		followed = 0
		if err := change(leaves{ctx, bus, bus.LastID()}, before.Version); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		after, err := a.Collection(ctx, c.ID)
		must(err)
		if after.Version == before.Version || followed != 1 {
			t.Errorf("%s: the version is %d after %d, and the job has followed %d times", name, after.Version, before.Version, followed)
		}
	}
}
