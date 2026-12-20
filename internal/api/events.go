package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/eventstream"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/label"
)

// events answers GET /api/v1/events, the stream for scripts.
//
// Every client loads the resources itself. Sharing them, as internal/web/sse does,
// is not worth it here: a few scripts listen, a running job causes one load a second
// for each of them, and that takes a fifth of a millisecond with 50 jobs in the queue.
func (a *API) events(w http.ResponseWriter, r *http.Request) {
	a.streams.Serve(w, r, func(waiting []events.Message) []eventstream.Message {
		return a.messages(r.Context(), waiting)
	})
}

// messages returns what a client gets for the events that wait. The data are the
// resources as they are now.
func (a *API) messages(ctx context.Context, waiting []events.Message) []eventstream.Message {
	var all []eventstream.Message
	for _, m := range combine(waiting) {
		resource, err := a.resource(ctx, m.Event)
		if f, ok := errors.AsType[*fault.Error](err); ok && f.Code == fault.NotFound {
			// It was removed in the meantime. For a job, queue.changed says so.
			continue
		}
		var data []byte
		if err == nil && resource != nil {
			data, err = json.Marshal(resource)
		}
		if err != nil {
			if ctx.Err() == nil {
				a.log.ErrorContext(ctx, "cannot load what has changed for an event stream", "event", m.Event.Name(), "err", err)
			}
			return append(all, eventstream.StaleMessage)
		}
		if data != nil {
			all = append(all, eventstream.Message{ID: m.ID, Name: m.Event.Name(), Data: string(data)})
		}
	}
	return all
}

// combine keeps one event of several about the same resource, at the place of the
// last one, because they would all have the same data. If one of them says that the
// state of a job has changed, the one that stays says it too.
func combine(waiting []events.Message) []events.Message {
	updated := map[int64]bool{}
	for _, m := range waiting {
		if e, ok := m.Event.(events.JobUpdated); ok {
			updated[e.Job] = true
		}
	}
	var kept []events.Message
	seen := map[events.Event]bool{}
	for _, m := range slices.Backward(waiting) {
		if e, ok := m.Event.(events.JobProgress); ok && updated[e.Job] {
			m.Event = events.JobUpdated(e)
		}
		if !seen[m.Event] {
			seen[m.Event] = true
			kept = append(kept, m)
		}
	}
	slices.Reverse(kept)
	return kept
}

// resource returns the data of an event, the same as GET returns for the resource.
// It is nil for an event whose resource is not in the API yet. An event whose
// resource needs another scope than read must not be added here without a check.
func (a *API) resource(ctx context.Context, e events.Event) (any, error) {
	switch e := e.(type) {
	case events.JobUpdated:
		return a.jobResource(ctx, e.Job)
	case events.JobProgress:
		return a.jobResource(ctx, e.Job)
	case events.QueueChanged:
		ids, err := a.app.JobOrder(ctx)
		return each(ids, same[int64]), err
	case events.CollectionUpdated:
		c, err := a.app.Collection(ctx, e.Collection)
		if err != nil {
			return nil, err
		}
		return toCollection(*c), nil
	case events.SnapshotTaken:
		all, err := a.app.Snapshots(ctx, e.Collection)
		if err != nil || len(all.Taken) == 0 {
			return nil, err
		}
		return toSnapshot(e.Collection, all.Taken[0]), nil
	case events.SummaryUpdated:
		s, err := a.app.Summary(ctx, e.Collection)
		if err != nil {
			return nil, err
		}
		return toSummary(*s), nil
	case events.TapeUpdated:
		t, err := a.app.Tape(ctx, e.Tape)
		return toTape(t), err
	case events.SetupUpdated:
		s, err := a.app.SetupState(ctx)
		return toSetupState(s), err
	case events.BufferUpdated:
		b, err := a.app.Buffer(ctx)
		return toBuffer(b), err
	case events.SettingsUpdated:
		return a.app.Settings(ctx)
	case events.TokensChanged:
		// Only an administrator may see the tokens. Nobody else has to know of the event.
		if access.Check(ctx, access.Admin) != nil {
			return nil, nil
		}
		tokens, err := a.app.Tokens(ctx)
		return each(tokens, toToken), err
	case events.PlacesChanged:
		places, err := a.app.Places(ctx)
		return each(places, toPlace), err
	case events.BlankTapesChanged:
		n, err := a.app.BlankTapes(ctx)
		return BlankTapes{n}, err
	case events.LabelLayoutUpdated:
		l, err := a.app.LabelLayout(ctx, label.Kind(e.Kind))
		return LabelLayout(l), err
	case events.TripUpdated:
		t, err := a.app.Trip(ctx, e.Trip)
		return toTrip(t), err
	case events.DriveUpdated:
		d, err := a.app.Drive(e.Drive)
		if err != nil {
			return nil, err
		}
		return a.driveResource(ctx, d)
	case events.ProblemOpened:
		return a.problemResource(ctx, e.Problem)
	case events.ProblemResolved:
		return a.problemResource(ctx, e.Problem)
	case events.ScanProgress, events.ScanDone:
		s, err := a.app.Scan(ctx)
		return toScanStatus(s), err
	case events.CatalogBackedUp, events.PreviewsProgress:
		s, err := a.app.Catalog(ctx)
		return toCatalogStatus(s), err
	}
	return nil, nil
}

func (a *API) problemResource(ctx context.Context, id int64) (any, error) {
	p, err := a.app.Problem(ctx, id)
	if err != nil {
		return nil, err
	}
	return toProblem(p), nil
}

func (a *API) jobResource(ctx context.Context, id int64) (any, error) {
	j, err := a.app.Job(ctx, id)
	if err != nil {
		return nil, err
	}
	return toJob(*j), nil
}
