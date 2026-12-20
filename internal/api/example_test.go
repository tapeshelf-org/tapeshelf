package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access/accesstest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/setup/setuptest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
)

// This file has an invented resource, a shelf for tapes, with one endpoint of
// every kind. It shows how to write real ones, and conventions_test.go proves the
// conventions with it. The contract is in testdata/example.yaml.

// 1. The domain, which is a package such as internal/collection.

type shelf struct {
	ID        int64
	Name      string
	Places    int
	Version   int64
	CreatedAt time.Time
}

// shelfChange has nil for everything that stays as it is.
type shelfChange struct {
	Version int64
	Name    *string
	Places  *int
}

// shelves also stands in for app. It keeps its data in the settings table,
// because a table for a test would be in every real database.
type shelves struct {
	store *store.Store
	// sort is what SortShelf does.
	sort func(context.Context) error
}

func shelfKey(id int64) string { return "shelf." + strconv.FormatInt(id, 10) }

func (s *shelves) Shelves(ctx context.Context, p paging.Request) (paging.Page[shelf], error) {
	type position struct{ ID int64 }
	var after position
	if err := p.After(&after); err != nil {
		return paging.Page[shelf]{}, err
	}
	var found []shelf
	err := s.store.ReadTx(ctx, func(q *gen.Queries) error {
		for id := after.ID + 1; len(found) < p.Limit+1; id++ {
			sh, err := getShelf(ctx, q, id)
			if f, ok := errors.AsType[*fault.Error](err); ok && f.Code == fault.NotFound {
				return nil
			} else if err != nil {
				return err
			}
			found = append(found, sh)
		}
		return nil
	})
	return paging.Cut(found, p.Limit, func(sh shelf) any { return position{sh.ID} }), err
}

func getShelf(ctx context.Context, q *gen.Queries, id int64) (shelf, error) {
	var sh shelf
	rows, err := q.ListSettings(ctx)
	if err != nil {
		return sh, err
	}
	for _, row := range rows {
		if row.Key == shelfKey(id) {
			return sh, json.Unmarshal([]byte(row.Value), &sh)
		}
	}
	return sh, fault.New(fault.NotFound, "There is no shelf %d.", id)
}

func putShelf(ctx context.Context, q *gen.Queries, sh shelf) error {
	value, err := json.Marshal(sh)
	if err != nil {
		return err
	}
	return q.SetSetting(ctx, gen.SetSettingParams{Key: shelfKey(sh.ID), Value: string(value)})
}

func (s *shelves) CreateShelf(ctx context.Context, name string, places int) (shelf, error) {
	if name == "" {
		return shelf{}, fault.Invalid("name", "must not be empty.")
	}
	sh := shelf{ID: 1, Name: name, Places: places, Version: 1, CreatedAt: time.Now()}
	err := s.store.WriteTx(ctx, func(q *gen.Queries) error {
		rows, err := q.ListSettings(ctx)
		if err != nil {
			return err
		}
		sh.ID += int64(len(rows))
		return putShelf(ctx, q, sh)
	})
	return sh, err
}

func (s *shelves) ChangeShelf(ctx context.Context, id int64, change shelfChange) (sh shelf, err error) {
	err = s.store.WriteTx(ctx, func(q *gen.Queries) error {
		// Inside the transaction, so that nothing comes between the check and the
		// change.
		if sh, err = getShelf(ctx, q, id); err != nil {
			return err
		}
		if err := fault.CheckVersion(sh.Version, change.Version); err != nil {
			return err
		}
		if change.Name != nil {
			sh.Name = *change.Name
		}
		if change.Places != nil {
			sh.Places = *change.Places
		}
		sh.Version++
		return putShelf(ctx, q, sh)
	})
	return sh, err
}

func (s *shelves) DeleteShelf(ctx context.Context, id int64) error {
	return s.store.WriteTx(ctx, func(q *gen.Queries) error { return q.DeleteSetting(ctx, shelfKey(id)) })
}

func (s *shelves) SortShelf(ctx context.Context, id int64) (int64, error) { return 62, s.sort(ctx) }

func (s *shelves) PlanSort(context.Context, int64) (moves int, err error) { return 3, nil }

func (s *shelves) ShelfKey(context.Context, int64) (string, error) { return "ts_secret", nil }

// 2. The form in JSON, with the names of docs/api.md.

type Shelf struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	Places    int       `json:"places"`
	Version   int64     `json:"version"`
	CreatedAt time.Time `json:"created_at"`
}

func toShelf(sh shelf) Shelf {
	return Shelf{ID: sh.ID, Name: sh.Name, Places: sh.Places, Version: sh.Version, CreatedAt: sh.CreatedAt.UTC()}
}

// 3. The handlers, which are methods of API in real code.

type shelfAPI struct{ app *shelves }

func (a shelfAPI) listShelves(r *http.Request) (*response, error) {
	page, err := readPage(r)
	if err != nil {
		return nil, err
	}
	found, err := a.app.Shelves(r.Context(), page)
	if err != nil {
		return nil, err
	}
	return okPage(found, toShelf)
}

func (a shelfAPI) createShelf(r *http.Request) (*response, error) {
	body := struct {
		Name   string `json:"name"`
		Places int    `json:"places"`
	}{Places: 10}
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	sh, err := a.app.CreateShelf(r.Context(), body.Name, body.Places)
	if err != nil {
		return nil, err
	}
	return created(toShelf(sh))
}

func (a shelfAPI) changeShelf(r *http.Request) (*response, error) {
	id, err := readID(r, "id")
	if err != nil {
		return nil, err
	}
	var body struct {
		Version int64   `json:"version"`
		Name    *string `json:"name"`
		Places  *int    `json:"places"`
	}
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	sh, err := a.app.ChangeShelf(r.Context(), id, shelfChange(body))
	if err != nil {
		return nil, err
	}
	return ok(toShelf(sh))
}

func (a shelfAPI) deleteShelf(r *http.Request) (*response, error) {
	id, err := readID(r, "id")
	if err != nil {
		return nil, err
	}
	if err := a.app.DeleteShelf(r.Context(), id); err != nil {
		return nil, err
	}
	return done()
}

func (a shelfAPI) sortShelf(r *http.Request) (*response, error) {
	id, err := readID(r, "id")
	if err != nil {
		return nil, err
	}
	job, err := a.app.SortShelf(r.Context(), id)
	if err != nil {
		return nil, err
	}
	return accepted(json.RawMessage(strings.Replace(sampleJob, "62", strconv.FormatInt(job, 10), 1)))
}

// sampleJob is the job in docs/api.md, "Worked examples", with all fields.
const sampleJob = `{"id":62,"kind":"restore","title":"Restore 3 files","collection":"","tapes":["T003"],"tape_index":0,"tape_count":0,"drive":"","second_drive":"","drives":["HU1"],"blocked":"",` +
	`"state":"queued","wait":null,"position":4,"added_by":"mikolaj","automatic":false,` +
	`"steps":[{"name":"plan","state":"done","started_at":null,"finished_at":null,"detail":"","warning":false,"rate_bytes_per_second":0}],` +
	`"progress":{"done_bytes":0,"total_bytes":144703488,"rate_bytes_per_second":0,"eta_seconds":null,"files_done":0,"files_total":3},` +
	`"problem":null,"created_at":"2026-12-19T08:14:02Z","started_at":null,"finished_at":null,"scheduled_at":null,"spool":null}`

// planSort is the dry run of sortShelf.
func (a shelfAPI) planSort(r *http.Request) (*response, error) {
	id, err := readID(r, "id")
	if err != nil {
		return nil, err
	}
	moves, err := a.app.PlanSort(r.Context(), id)
	if err != nil {
		return nil, err
	}
	return ok(struct {
		Moves int `json:"moves"`
	}{moves})
}

func (a shelfAPI) createShelfKey(r *http.Request) (*response, error) {
	id, err := readID(r, "id")
	if err != nil {
		return nil, err
	}
	secret, err := a.app.ShelfKey(r.Context(), id)
	if err != nil {
		return nil, err
	}
	return createdOnce(struct {
		Secret string `json:"secret"`
	}{secret})
}

// 4. The routes, which are in routes.go in real code.

func (a shelfAPI) table() []route {
	return []route{
		{on: "GET /api/v1/shelves", scope: access.Read, do: a.listShelves},
		{on: "POST /api/v1/shelves", scope: access.Manage, do: a.createShelf},
		{on: "PATCH /api/v1/shelves/{id}", scope: access.Manage, do: a.changeShelf},
		{on: "DELETE /api/v1/shelves/{id}", scope: access.Manage, do: a.deleteShelf},
		{on: "POST /api/v1/shelves/{id}/sort", scope: access.Queue, do: a.sortShelf, dryRun: a.planSort},
		{on: "POST /api/v1/shelves/{id}/key", scope: access.Admin, do: a.createShelfKey},
	}
}

// 5. A test.

func TestExampleCreatesAShelf(t *testing.T) {
	t.Parallel()
	c, _ := newExample(t)
	rec := c.call("POST", "/api/v1/shelves", `{"name": "Hallway"}`)
	var sh Shelf
	if err := json.Unmarshal(rec.Body.Bytes(), &sh); err != nil || rec.Code != 201 || sh.Name != "Hallway" || sh.Places != 10 {
		t.Errorf("got %d %s", rec.Code, rec.Body)
	}
	c.wantError(400, "bad_request", "POST", "/api/v1/shelves", `{"name": ""}`)
}

// newExample returns a client for the example. Real tests use newClient.
func newExample(t *testing.T) (*client, *shelves) {
	example, err := os.ReadFile("testdata/example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	spec, err := newContract(openAPI, example)
	if err != nil {
		t.Fatal(err)
	}
	log := &strings.Builder{}
	logger := slog.New(slog.NewTextHandler(log, nil))
	st := storetest.New(t)
	sh := &shelves{store: st, sort: func(context.Context) error { return nil }}
	plain := app.New(logger, st, nil, nil, app.Versions{})
	plain.UseSetup(setuptest.Done(t, st, events.New()))
	a := &API{log: logger, app: plain}
	a.register(append(a.table(), shelfAPI{sh}.table()...))
	return &client{t: t, api: a, spec: spec, log: log, caller: accesstest.Owner}, sh
}
