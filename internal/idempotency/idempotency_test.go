package idempotency

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
)

// client sends requests and counts how often the action runs.
type client struct {
	t    *testing.T
	keys *Keys
	runs int
}

func newClient(t *testing.T, st *store.Store) *client {
	return &client{t: t, keys: New(slog.New(slog.DiscardHandler), st)}
}

var request = Request{Caller: "tok_8fk2", Key: "key-1", Fingerprint: []byte("archive ps5")}

func (c *client) do(req Request, answer Answer) (*Answer, error) {
	return c.keys.Do(c.t.Context(), req, func(context.Context) *Answer {
		c.runs++
		return &answer
	})
}

// wantCode checks that err is a fault with the code.
func wantCode(t *testing.T, err error, code fault.Code) {
	t.Helper()
	var f *fault.Error
	if !errors.As(err, &f) || f.Code != code {
		t.Errorf("error = %v, want the code %s", err, code)
	}
}

// wantReplay repeats request and expects the stored answer.
func (c *client) wantReplay(want Answer) {
	c.t.Helper()
	runs := c.runs
	got, err := c.do(request, Answer{Status: 999})
	if err != nil {
		c.t.Fatal(err)
	}
	if !got.Replayed || got.Status != want.Status || got.ContentType != want.ContentType || !bytes.Equal(got.Body, want.Body) {
		c.t.Errorf("the repeated request got %+v, want %+v again", got, want)
	}
	if c.runs != runs {
		c.t.Error("the repeated request ran the action again")
	}
}

var queued = Answer{Status: 202, ContentType: "application/json", Body: []byte(`{"id":62}`)}

func TestRepeatedRequestGetsTheFirstAnswer(t *testing.T) {
	for name, answer := range map[string]Answer{
		"with a body":         queued,
		"without a body":      {Status: 204},
		"after an error":      {Status: 500, ContentType: "application/json", Body: []byte(`{"error":{}}`)},
		"of the largest size": {Status: 200, ContentType: "application/pdf", Body: make([]byte, maxBody)},
	} {
		t.Run(name, func(t *testing.T) {
			c := newClient(t, storetest.New(t))
			if got, err := c.do(request, answer); err != nil || got.Replayed {
				t.Fatalf("the first request got %+v, %v", got, err)
			}
			c.wantReplay(answer)
			c.wantReplay(answer)
		})
	}
}

func TestAnswerSurvivesARestart(t *testing.T) {
	st := storetest.New(t)
	newClient(t, st).do(request, queued)
	newClient(t, st).wantReplay(queued)
}

func TestKeyForAnotherRequest(t *testing.T) {
	c := newClient(t, storetest.New(t))
	c.do(request, queued)
	other := request
	other.Fingerprint = []byte("archive photos")
	_, err := c.do(other, queued)
	wantCode(t, err, fault.KeyReused)
	c.wantReplay(queued)
}

func TestKeysBelongToTheirCaller(t *testing.T) {
	c := newClient(t, storetest.New(t))
	c.do(request, queued)
	other := request
	other.Caller = "tok_other"
	if got, err := c.do(other, queued); err != nil || got.Replayed || c.runs != 2 {
		t.Errorf("another caller got %+v, %v after %d runs, want an answer of its own", got, err, c.runs)
	}
}

func TestRefusedRequestMayBeRepeated(t *testing.T) {
	c := newClient(t, storetest.New(t))
	c.do(request, Answer{Status: 409, Refused: true})
	// The client may even correct it.
	corrected := request
	corrected.Fingerprint = []byte("corrected")
	if got, err := c.do(corrected, queued); err != nil || got.Replayed || got.Status != 202 {
		t.Errorf("after a refusal, got %+v, %v, want a new answer", got, err)
	}
}

func TestSimultaneousRequests(t *testing.T) {
	c := newClient(t, storetest.New(t))
	_, err := c.keys.Do(t.Context(), request, func(context.Context) *Answer {
		_, err := c.do(request, queued)
		wantCode(t, err, fault.RequestInProgress)
		return &queued
	})
	if err != nil || c.runs != 0 {
		t.Errorf("the first request: %v; the second ran %d times, want 0", err, c.runs)
	}
	c.wantReplay(queued)
}

// Run with the race detector. Every request gets the one answer or is told to
// wait.
func TestManySimultaneousRequests(t *testing.T) {
	c := newClient(t, storetest.New(t))
	errs := make(chan error)
	for range 20 {
		go func() {
			_, err := c.do(request, queued)
			errs <- err
		}()
	}
	for range 20 {
		if err := <-errs; err != nil {
			wantCode(t, err, fault.RequestInProgress)
		}
	}
	if c.runs != 1 {
		t.Errorf("the action ran %d times, want once", c.runs)
	}
}

// crash runs the action of request and never gets to store the answer.
func crash(t *testing.T, st *store.Store) {
	defer func() {
		if recover() == nil {
			t.Error("the action did not panic")
		}
	}()
	newClient(t, st).keys.Do(t.Context(), request, func(context.Context) *Answer { panic("power cut") })
}

func TestCrashBeforeTheAnswerIsStored(t *testing.T) {
	st := storetest.New(t)
	crash(t, st)
	c := newClient(t, st)
	_, err := c.do(request, queued)
	wantCode(t, err, fault.AnswerUnavailable)
	if c.runs != 0 {
		t.Error("the action ran again, although the first run may have taken effect")
	}
}

func TestAnswersThatAreNotStored(t *testing.T) {
	for name, answer := range map[string]Answer{
		"secret":    {Status: 201, Body: []byte("ts_secret"), Secret: true},
		"too large": {Status: 200, Body: make([]byte, maxBody+1)},
	} {
		t.Run(name, func(t *testing.T) {
			st := storetest.New(t)
			c := newClient(t, st)
			if got, err := c.do(request, answer); err != nil || !bytes.Equal(got.Body, answer.Body) {
				t.Fatalf("the first request got %v, want the answer", err)
			}
			_, err := c.do(request, answer)
			wantCode(t, err, fault.AnswerUnavailable)
			if c.runs != 1 {
				t.Errorf("the action ran %d times, want once", c.runs)
			}
			stored, err := c.keys.reserve(t.Context(), request)
			if err != nil || stored.Body != nil {
				t.Errorf("the store has the body %q, %v", stored.Body, err)
			}
		})
	}
}

func TestActionGoesOnWhenTheClientLeaves(t *testing.T) {
	c := newClient(t, storetest.New(t))
	ctx, leave := context.WithCancel(t.Context())
	_, err := c.keys.Do(ctx, request, func(ctx context.Context) *Answer {
		leave()
		if ctx.Err() != nil {
			t.Error("the action was cancelled")
		}
		return &queued
	})
	if err != nil {
		t.Fatal(err)
	}
	c.wantReplay(queued)
}

func TestClientGetsTheAnswerThatCannotBeStored(t *testing.T) {
	st := storetest.New(t)
	var log strings.Builder
	keys := New(slog.New(slog.NewTextHandler(&log, nil)), st)
	got, err := keys.Do(t.Context(), request, func(context.Context) *Answer {
		st.Close() // the disk fails
		return &queued
	})
	if err != nil || got.Status != 202 {
		t.Errorf("got %+v, %v, want the answer", got, err)
	}
	if !strings.Contains(log.String(), "level=ERROR") {
		t.Errorf("the log does not mention the failure: %s", &log)
	}
}

func TestKeysExpireAfter24Hours(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newClient(t, storetest.New(t))
		c.do(request, queued)
		time.Sleep(24*time.Hour - time.Second)
		c.wantReplay(queued)
		time.Sleep(time.Second)

		// The next request with any key deletes the old answer.
		other := request
		other.Key = "key-2"
		c.do(other, queued)
		_, err := c.keys.store.Read().GetIdempotencyKey(t.Context(), gen.GetIdempotencyKeyParams{Caller: request.Caller, Key: request.Key})
		if !errors.Is(err, sql.ErrNoRows) {
			t.Errorf("the old key is still in the store: %v", err)
		}
		if got, err := c.do(request, queued); err != nil || got.Replayed {
			t.Errorf("after 24 hours, got %+v, %v, want a new answer", got, err)
		}
	})
}
