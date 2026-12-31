package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

const (
	planURL  = "/api/v1/plan"
	blankURL = "/api/v1/inventory/blank-tapes"
)

// waiting adds a collection with a file of each size, in GB, that no tape has. Its folder
// has the name of its id.
func (w *workshop) waiting(number int64, id, kind string, sizes ...int64) {
	w.t.Helper()
	w.must(os.Mkdir(w.storage+"/"+id, 0o755))
	if rec := w.call("POST", "/api/v1/collections", fmt.Sprintf(`{"name":%q,"kind":%q,"folders":[{"path":%q}]}`, id, kind, w.storage+"/"+id)); rec.Code != http.StatusCreated {
		w.t.Fatal(rec.Body)
	}
	cat := catalog.New(w.store)
	scan, err := cat.StartScan(w.t.Context(), catalogtest.Now)
	w.must(err)
	batch := catalog.Batch{Scan: scan, Collection: number}
	for i, size := range sizes {
		path := fmt.Sprintf("%s/%d", id, i)
		batch.Found = append(batch.Found, catalog.Found{Path: path, Item: path, Size: size * 1e9, ModTime: catalogtest.Now})
	}
	_, err = cat.RecordScan(w.t.Context(), batch)
	w.must(err)
}

// plan sends a request whose answer is a plan.
func (w *workshop) plan(method, url, body string) (p Plan) {
	w.t.Helper()
	rec := w.call(method, url, body)
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || rec.Code != http.StatusOK {
		w.t.Fatalf("%s %s %s = %d %s", method, url, body, rec.Code, rec.Body)
	}
	return p
}

func TestPlan(t *testing.T) {
	t.Parallel()
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		w.want(200, `{"count":0}`, "GET", blankURL, "")
		w.want(200, `{"count":3}`, "PUT", blankURL, `{"count":3}`)
		w.want(200, `{"count":3}`, "GET", blankURL, "")
		w.waiting(1, "films", "archive", 1300, 1300)
		w.waiting(2, "photos", "photos", 1300, 1300)
		w.waiting(3, "tiny", "archive", 10)

		const tiny = `{"collection":"tiny","size_bytes":10000000000,"first_tape":0,"last_tape":0,"missing_bytes":40000000000}`
		const photos = `{"collection":"photos","size_bytes":2600000000000,"first_tape":1,"last_tape":2,"missing_bytes":0}`
		const films = `{"collection":"films","size_bytes":2600000000000,"first_tape":3,"last_tape":4,"missing_bytes":0}`
		first := w.plan("GET", planURL, "")
		if first.WriteSeconds < 2*2*18_570 || first.WriteSeconds > 2*2*18_700 {
			t.Errorf("5.2 TB at 140 MB/s, twice, take %d s", first.WriteSeconds)
		}
		answer := func(order, later string, suggested bool, needed, buy int, p Plan) string {
			return fmt.Sprintf(`{"order":[%s],"later":[%s],"suggested":%t,"tapes_needed":%d,"tape_generation":"lto5","begun_tapes":0,"blank_tapes":3,"tapes_to_buy":%d,"total_bytes":%d,"write_seconds":%d,"version":%q}`,
				order, later, suggested, needed, buy, p.TotalBytes, p.WriteSeconds, p.Version)
		}
		w.want(200, answer(tiny+","+photos+","+films, "", true, 4, 2, first), "GET", planURL, "")

		change := func(version, rest string) string { return `{"version":"` + version + `",` + rest + `}` }
		moved := w.plan("PUT", planURL, change(first.Version, `"order":["films","photos","tiny"],"later":[]`))
		swapped := strings.NewReplacer(`"first_tape":1,"last_tape":2`, `"first_tape":3,"last_tape":4`, `"first_tape":3,"last_tape":4`, `"first_tape":1,"last_tape":2`)
		w.want(200, answer(swapped.Replace(films)+","+swapped.Replace(photos)+","+tiny, "", false, 4, 2, moved), "GET", planURL, "")

		details := w.wantError(409, "conflict", "PUT", planURL, change(first.Version, `"order":["photos","films","tiny"],"later":[]`))
		if details["version"] != moved.Version {
			t.Errorf("the details of a stale version are %v", details)
		}
		later := w.plan("PUT", planURL, change(moved.Version, `"order":["photos"],"later":["films","tiny"]`))
		if later.TapesNeeded != 2 || later.TapesToBuy != 0 || len(later.Order) != 1 || fmt.Sprint(later.Later) != "[films tiny]" {
			t.Errorf("with films for later: %+v", later)
		}
		if rec := w.call("GET", "/api/v1/collections/films", ""); !strings.Contains(rec.Body.String(), `"state":"later"`) {
			t.Errorf("the collection is %s", rec.Body)
		}
		reset := w.plan("POST", planURL+"/reset", "")
		if reset.Version != first.Version || !reset.Suggested || len(reset.Later) != 0 {
			t.Errorf("after a reset: %+v", reset)
		}

		for _, body := range []string{
			`{}`, change(reset.Version, `"order":[]`), change(reset.Version, `"later":[]`), change("", `"order":["films","photos","tiny"],"later":[]`),
			change(reset.Version, `"order":["films","photos"],"later":[]`), change(reset.Version, `"order":["films","photos","tiny","x"],"later":[]`),
		} {
			w.wantError(400, "bad_request", "PUT", planURL, body)
		}
		for _, body := range []string{`{}`, `{"count":-1}`, `{"count":10000}`, `{"count":"3"}`} {
			w.wantError(400, "bad_request", "PUT", blankURL, body)
		}

		w.want(204, "", "POST", "/api/v1/setup/checklist/hide", "")
		w.want(204, "", "POST", "/api/v1/setup/checklist/hide", "")
	})
}

// Without a drive that writes, nobody knows how many tapes it takes, but there is an order.
func TestPlanWithoutADrive(t *testing.T) {
	t.Parallel()
	c := newClient(t, app.Versions{})
	rec := c.call("POST", "/api/v1/collections", `{"name":"Games","kind":"archive","folders":[{"path":"`+c.storage+`/games"}]}`)
	if rec.Code != http.StatusCreated {
		t.Fatal(rec.Body)
	}
	var p Plan
	rec = c.call("GET", planURL, "")
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || len(p.Order) != 1 || p.TapeGeneration != nil || p.TapesNeeded != 0 || p.TapesToBuy != 0 || p.WriteSeconds != 0 {
		t.Errorf("the plan is %s", rec.Body)
	}
}

// A blank tape in the drive needs a label, also if nobody has counted it.
func TestLabelOfTheTapeInTheDrive(t *testing.T) {
	t.Parallel()
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		w.waiting(1, "films", "archive", 1300)
		w.must(w.library.SetBlankTapes(t.Context(), 0))
		w.insertBlank()
		time.Sleep(3 * time.Second) // of the fake clock
		d, err := w.app.FirstDay(t.Context())
		w.must(err)
		if d.Plan.Labelled() != 1 || d.LabelsPrinted || len(d.Checklist()) != 3 {
			t.Errorf("%+v has the list %+v", d, d.Checklist())
		}
	})
}

// The first day ends with the first file that counts as on tape.
func TestFirstDay(t *testing.T) {
	t.Parallel()
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		ctx := access.With(t.Context(), accesstest.Owner)
		w.waiting(1, "films", "archive", 1300, 1300)
		w.must(w.library.SetBlankTapes(ctx, 1))
		d, err := w.app.FirstDay(ctx)
		w.must(err)
		if d == nil || d.Plan.Needed() != 2 || d.Plan.ToBuy() != 2 || d.Left != d.Plan.Time() || d.Left == 0 || d.Hidden || d.LabelsPrinted || d.Tested != "" {
			t.Fatalf("at first: %+v", d)
		}
		w.must(w.app.HideChecklist(ctx))
		if d, err = w.app.FirstDay(ctx); err != nil || !d.Hidden {
			t.Errorf("the list is hidden: %+v, %v", d, err)
		}

		w.must(w.library.Change(ctx, func(tx *library.Tx) error {
			if _, err := tx.Reserve(1, library.Target{Collection: "films", Copy: 1}); err != nil {
				return err
			}
			one, err := tx.Begin(1, tape.Tape{Generation: 5})
			if err != nil {
				return err
			}
			_, err = tx.Formatted(1, tape.VolumeInfo{UUID: "u", Barcode: one.Barcode}, tape.Usage{Capacity: 1425e9, Free: 1400e9})
			return err
		}))
		if d, err = w.app.FirstDay(ctx); err != nil || d.Plan.Blank != 0 || d.Plan.Begun != 1 || d.Plan.Needed() != 2 || d.Plan.ToBuy() != 2 {
			t.Errorf("with the first tape: %+v, %v", d, err)
		}
		r, err := w.app.RecoveryPlan(ctx, "T001")
		w.must(err)
		if r.Blank == nil || *r.Blank != 0 || r.ToBuy() != 1 {
			t.Errorf("the rebuild of T001 has %+v", r)
		}

		// A blank tape in the drive is there, whatever somebody has counted.
		w.insertBlank()
		time.Sleep(3 * time.Second) // of the fake clock
		if d, err = w.app.FirstDay(ctx); err != nil || d.Plan.Blank != 0 || d.Plan.InDrives != 1 || d.Plan.Missing() != 0 || d.Plan.ToBuy() != 1 || d.LabelsPrinted {
			t.Errorf("with a blank tape in the drive: %+v, %v", d, err)
		}
		jobtest.Settle()
	})
}

// The first day is over for good when the first tape was read back, whatever becomes of that tape.
func TestTheFirstDayDoesNotComeBack(t *testing.T) {
	t.Parallel()
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		ctx := access.With(t.Context(), accesstest.Owner)
		w.waiting(1, "films", "archive", 1300, 1300)
		is := func(when string, first, noneLeft bool) {
			t.Helper()
			d, err := w.app.FirstDay(ctx)
			w.must(err)
			o, err := w.app.Overview(ctx)
			w.must(err)
			if d != nil != first || o.FirstDay != nil != first || o.NoneLeft != noneLeft {
				t.Errorf("%s: the first day is %+v, and none is left %t", when, d, o.NoneLeft)
			}
		}
		one := w.addTape(1, library.Target{Collection: "films", Copy: 1}, tape.VolumeInfo{UUID: "1"})
		w.put(1, "films", one, false, 0)
		w.change(func(tx *library.Tx) error { return tx.Lose(one) })
		is("a tape is lost that was never read back", true, false)
		if d, err := w.app.FirstDay(ctx); err != nil || d.Plan.Begun != 0 {
			t.Errorf("the lost tape has begun: %+v, %v", d, err)
		}
		two := w.addTape(2, library.Target{Collection: "films", Volume: 1, Copy: 1}, tape.VolumeInfo{UUID: "2"})
		w.put(1, "films", two, true, 0)
		is("read back", false, false)
		w.change(func(tx *library.Tx) error { return tx.Lose(two) })
		is("all tapes are lost", false, true)
	})
}
