// Package idempotency lets a client repeat a request without repeating what it
// does. The client sends the same key again when it did not get the answer, and
// gets the first answer from here.
//
// An action runs at most once for a key. When it is not known whether an earlier
// request took effect, the client gets an error and must look, because writing a
// tape twice is worse than asking.
package idempotency

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

const (
	// lifetime is how long a key and its answer are kept.
	lifetime = 24 * time.Hour
	// maxBody is the size of the largest answer that is kept. The answers are in
	// the catalog, which must stay small enough to be copied to every tape.
	maxBody = 1 << 20
)

// Request is a request with a key.
type Request struct {
	// Caller is who sent it. Callers cannot see the keys of each other.
	Caller string
	Key    string
	// Fingerprint is a hash of everything that the request asks for. A request
	// with the same key and another fingerprint is a mistake of the client.
	Fingerprint []byte
}

// Answer is the HTTP response to a request.
type Answer struct {
	Status      int
	ContentType string // empty without a body
	Body        []byte
	// Header has more headers. They are not stored, so only a GET may have some.
	Header map[string]string

	// Refused means that the request changed nothing, so it may be repeated with
	// the same key.
	Refused bool
	// Secret means that the answer must not be stored, because it holds a secret.
	// It cannot be replayed.
	Secret bool
	// Replayed means that this is the stored answer to an earlier request.
	Replayed bool
}

// Keys remembers the keys of the last 24 hours. It is safe for concurrent use.
type Keys struct {
	log   *slog.Logger
	store *store.Store

	mu sync.Mutex
	// running has the requests that are being carried out. A stored key without an
	// answer that is not in here was interrupted.
	running map[callerKey]bool
}

type callerKey struct{ caller, key string }

// New returns the keys in st. Only one Keys may use a store.
func New(log *slog.Logger, st *store.Store) *Keys {
	return &Keys{log: log, store: st, running: map[callerKey]bool{}}
}

// Do calls action and returns its answer, or returns the stored answer if req was
// answered before. The action goes on when ctx is cancelled, so that its answer
// is there when the client asks again.
//
// The error is a *fault.Error when the key cannot be used: the first request with
// it still runs, was another request, or has no answer that could be replayed.
func (k *Keys) Do(ctx context.Context, req Request, action func(context.Context) *Answer) (*Answer, error) {
	id := callerKey{req.Caller, req.Key}
	if !k.start(id) {
		return nil, fault.New(fault.RequestInProgress, "A request with this Idempotency-Key is still being carried out. Try again in a moment.")
	}
	defer k.end(id)
	ctx = context.WithoutCancel(ctx)

	earlier, err := k.reserve(ctx, req)
	switch {
	case err != nil:
		return nil, err
	case earlier == nil:
	case !bytes.Equal(earlier.Fingerprint, req.Fingerprint):
		return nil, fault.New(fault.KeyReused, "This Idempotency-Key was used for another request. Use a new key for every action.")
	case earlier.Status == nil:
		return nil, fault.New(fault.AnswerUnavailable, "A request with this Idempotency-Key was made before, but its answer is not available. "+
			"Check whether it took effect before you repeat it with a new key.")
	default:
		return &Answer{Status: int(*earlier.Status), ContentType: earlier.ContentType, Body: earlier.Body, Replayed: true}, nil
	}

	answer := action(ctx)
	// The action is over, so the client gets its answer even if this fails. The
	// key then stays without an answer, which is safe.
	if err := k.finish(ctx, req, answer); err != nil {
		k.log.ErrorContext(ctx, "cannot store the answer to a request with an Idempotency-Key", "err", err)
	}
	return answer, nil
}

func (k *Keys) start(id callerKey) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.running[id] {
		return false
	}
	k.running[id] = true
	return true
}

func (k *Keys) end(id callerKey) {
	k.mu.Lock()
	defer k.mu.Unlock()
	delete(k.running, id)
}

// reserve stores the key without an answer, or returns what is stored for it. It
// also deletes the keys that are too old.
func (k *Keys) reserve(ctx context.Context, req Request) (earlier *gen.IdempotencyKey, err error) {
	err = k.store.WriteTx(ctx, func(q *gen.Queries) error {
		now := time.Now()
		if err := q.DeleteIdempotencyKeysUntil(ctx, now.Add(-lifetime).Unix()); err != nil {
			return err
		}
		row, err := q.GetIdempotencyKey(ctx, gen.GetIdempotencyKeyParams{Caller: req.Caller, Key: req.Key})
		if err == nil {
			earlier = &row
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		return q.AddIdempotencyKey(ctx, gen.AddIdempotencyKeyParams{
			Caller: req.Caller, Key: req.Key, Fingerprint: req.Fingerprint, CreatedAt: now.Unix(),
		})
	})
	return earlier, err
}

func (k *Keys) finish(ctx context.Context, req Request, answer *Answer) error {
	if !answer.Refused && (answer.Secret || len(answer.Body) > maxBody) {
		return nil
	}
	return k.store.WriteTx(ctx, func(q *gen.Queries) error {
		if answer.Refused {
			return q.DeleteIdempotencyKey(ctx, gen.DeleteIdempotencyKeyParams{Caller: req.Caller, Key: req.Key})
		}
		status := int64(answer.Status)
		return q.StoreIdempotentAnswer(ctx, gen.StoreIdempotentAnswerParams{
			Status: &status, ContentType: answer.ContentType, Body: answer.Body, Caller: req.Caller, Key: req.Key,
		})
	})
}
