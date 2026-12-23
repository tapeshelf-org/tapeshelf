package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

const tapesURL = "/api/v1/tapes"

// addTape does what a job does to make a tape, as if the drive had formatted v.
func (w *workshop) addTape(job int64, target library.Target, v tape.VolumeInfo) (id string) {
	w.t.Helper()
	w.must(w.library.Change(w.t.Context(), func(t *library.Tx) error {
		_, err1 := t.Reserve(job, target)
		begun, err2 := t.Begin(job, tape.Tape{Cartridge: fmt.Sprint("C", job), Generation: 5})
		v.Barcode = begun.Barcode
		_, err3 := t.Formatted(job, v, tape.Usage{Capacity: 1_400_000_000_000, Free: 1_399_000_000_000})
		id = begun.ID
		return errors.Join(err1, err2, err3)
	}))
	return id
}

func TestTapes(t *testing.T) {
	t.Parallel()
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		const collection = "/api/v1/collections/ps5"
		w.want(200, `[]`, "GET", tapesURL, "")
		w.call("POST", "/api/v1/collections", `{"name":"PS5","kind":"archive","copies":2}`)
		w.call("POST", "/api/v1/places", `{"name":"Family house"}`)
		w.want(200, `[]`, "GET", collection+"/volumes", "")

		// A job waits for a blank tape. There is no tape yet, but a volume.
		w.must(w.library.Change(t.Context(), func(t *library.Tx) error {
			_, err := t.Reserve(1, library.Target{Collection: "ps5", Copy: 1})
			return err
		}))
		planned := `[{"collection":"ps5","number":1,"first_volume":null,"state":"planned","used_bytes":0,"capacity_bytes":0,"planned_bytes":0,"missing_bytes":0,"copies":[` +
			`{"number":1,"tape":"T001","place":"home","state":"queued","complete":false},{"number":2,"tape":"","place":"","state":"planned","complete":false}],"older_copies":[]}]`
		w.want(200, planned, "GET", collection+"/volumes", "")
		w.want(200, `[]`, "GET", tapesURL, "")
		if body := w.call("GET", collection, "").Body.String(); !strings.Contains(body, `"volumes":0},"volumes":`+planned) {
			t.Errorf("the collection is %s", body)
		}

		stream := w.listen(fmt.Sprint(w.bus.LastID()))
		defer stream.close()
		formatted := time.Now().UTC()
		w.addTape(1, library.Target{Collection: "ps5", Copy: 1}, tape.VolumeInfo{UUID: "u1"})
		one := `{"id":"T001","barcode":"T00001L5","generation":"lto5","collection":"ps5","volume":1,"copy_number":1,"state":"open","suspect":false,` +
			`"version":1,"place":"home","trip":null,"used_bytes":1000000000,"capacity_bytes":1400000000000,"own_bytes":null,"written_at":null,"last_check_at":null,` +
			`"failed_check_at":null,"next_check_at":"` + formatted.AddDate(1, 0, 0).Format("2006-01-02T15:04:05Z") + `","label_printed":false,"replaced_by":"","first_volume":null,"older_copy_of":"","mark":null,"missing_files":0,"note":""}`
		w.want(200, one, "GET", tapesURL+"/T001", "")
		w.want(200, `[`+one+`]`, "GET", tapesURL, "")
		if e := stream.until("tape.updated"); e.data != one {
			t.Errorf("the event of a new tape is %s", e.data)
		}
		volumes := strings.NewReplacer("planned\",\"used_bytes\":0,\"capacity_bytes\":0", "open\",\"used_bytes\":1000000000,\"capacity_bytes\":1400000000000", "queued", "written").Replace(planned)
		w.want(200, volumes, "GET", collection+"/volumes", "")
		if e := stream.until("collection.updated"); `[`+e.data+`]` != w.call("GET", "/api/v1/collections", "").Body.String() || !strings.Contains(e.data, `"volumes":1},"volumes":[{"collection":"ps5","number":1`) {
			t.Errorf("the event of the collection is %s", e.data)
		}

		edited := strings.NewReplacer(`"version":1`, `"version":2`, `"place":"home"`, `"place":"family-house"`, `"note":""`, `"note":"blue box"`).Replace(one)
		w.want(200, edited, "PATCH", tapesURL+"/T001", `{"version":1,"place":"family-house","note":"blue box"}`)
		if e := stream.until("tape.updated"); e.data != edited {
			t.Errorf("the event of an edited tape is %s", e.data)
		}
		if details := w.wantError(409, "conflict", "PATCH", tapesURL+"/T001", `{"version":1,"note":"x"}`); details["version"] != 2.0 {
			t.Errorf("the details of a stale version are %v", details)
		}
		w.wantError(404, "not_found", "PATCH", tapesURL+"/T002", `{"version":1}`)
		w.wantError(404, "not_found", "GET", tapesURL+"/T01", "")
		w.wantError(404, "not_found", "GET", "/api/v1/collections/nothing/volumes", "")
		for body, field := range map[string]string{
			`{"note":"x"}`: "version", `{"version":2,"place":"Family house"}`: "place", `{"version":2,"state":"lost"}`: "state", `{"version":2,"note":7}`: "note",
		} {
			// The document does not allow them either.
			rec, _ := w.send("PATCH", tapesURL+"/T001", body)
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"field":"`+field+`"`) {
				t.Errorf("PATCH %s = %d %s", body, rec.Code, rec.Body)
			}
		}
		w.want(200, edited, "GET", tapesURL+"/T001", "")

		// An empty tape is enough to keep the collection and its kind.
		w.wantError(409, "conflict", "DELETE", collection, "")
		w.wantError(409, "kind_immutable", "PATCH", collection, `{"version":1,"kind":"photos"}`)

		w.caller = withScope(access.Read)
		w.want(200, `[`+edited+`]`, "GET", tapesURL, "")
		w.caller = withScope(access.Queue)
		w.wantError(403, "forbidden_scope", "PATCH", tapesURL+"/T001", `{"version":2,"note":"x"}`)
	})
}

func TestTheDriveKnowsOurTapes(t *testing.T) {
	t.Parallel()
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		w.call("POST", "/api/v1/collections", `{"name":"PS5","kind":"archive"}`)
		w.must(w.sim.AddTape("volume", 5, false))
		tapes := w.sim.State().Tapes
		w.must(w.sim.Insert(tapes[len(tapes)-1].ID))
		time.Sleep(2 * time.Minute)
		jobtest.Settle()
		if l := w.drive().Loaded; l == nil || !l.Foreign || l.Tape != "" {
			t.Fatalf("the drive has %+v, want a foreign tape", l)
		}
		d, err := w.registry.Get(w.drive().ID)
		w.must(err)

		w.addTape(1, library.Target{Collection: "ps5", Copy: 1}, d.Loaded.Cartridge.Volume)
		if l := w.drive().Loaded; l.Foreign || l.Tape != "T001" || !l.LTFS {
			t.Errorf("the drive has %+v, want T001", l)
		}
		var list []Drive
		rec := w.call("GET", drivesURL, "")
		if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || list[0].Loaded.Tape != "T001" {
			t.Errorf("the drives are %s", rec.Body)
		}
		if !d.Loaded.Foreign {
			t.Error("an answer of the registry has changed afterwards")
		}
		w.must(w.library.Change(t.Context(), func(t *library.Tx) error { return t.Lose("T001") }))
		if l := w.drive().Loaded; l.Foreign || l.Tape != "T001" {
			t.Errorf("the drive has %+v, want the lost tape T001", l)
		}
	})
}
