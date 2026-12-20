package api

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

const placesURL = "/api/v1/places"

func TestPlaces(t *testing.T) {
	t.Parallel()
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		const home = `{"id":"home","name":"Home","has_drive":true,"distance_km":null,"tapes":0,"version":1}`
		w.want(200, `[`+home+`]`, "GET", placesURL, "")
		stream := w.listen(fmt.Sprint(w.bus.LastID()))
		defer stream.close()
		family := `{"id":"family-house","name":"Family house","has_drive":false,"distance_km":102,"tapes":0,"version":1}`
		w.want(201, family, "POST", placesURL, `{"name":"Family house","distance_km":102}`)
		w.want(200, `[`+home+`,`+family+`]`, "GET", placesURL, "")
		if e := stream.until("places.changed"); e.data != `[`+home+`,`+family+`]` {
			t.Errorf("the event of a new place is %s", e.data)
		}
		const one = placesURL + "/family-house"
		family = strings.NewReplacer("Family house", "Parents", "102", "null", `"version":1`, `"version":2`).Replace(family)
		w.want(200, family, "PATCH", one, `{"version":1,"name":"Parents","distance_km":null}`)
		// A field that is not there changes nothing, and null does.
		w.want(200, strings.NewReplacer("null", "7", `"version":2`, `"version":3`).Replace(family), "PATCH", one, `{"version":2,"distance_km":7}`)
		w.want(200, strings.NewReplacer("null", "7", `"version":2`, `"version":3`).Replace(family), "PATCH", one, `{"version":3}`)
		if details := w.wantError(409, "conflict", "PATCH", one, `{"version":1}`); details["version"] != 3.0 {
			t.Errorf("the details of a stale version are %v", details)
		}
		for _, r := range []struct{ method, url, body, field string }{
			{"POST", placesURL, `{}`, "name"}, {"POST", placesURL, `{"name":"home"}`, "name"}, {"POST", placesURL, `{"name":"x","distance_km":"far"}`, "distance_km"},
			{"POST", placesURL, `{"name":"x","has_drive":true}`, "has_drive"}, {"PATCH", one, `{"name":"x"}`, "version"}, {"PATCH", one, `{"version":3,"distance_km":-1}`, "distance_km"},
			{"PATCH", placesURL + "/home", `{"version":1,"has_drive":false}`, "has_drive"}, {"PATCH", one, `{"version":3,"tapes":1}`, "tapes"},
		} {
			// The document does not allow most of them either.
			rec, _ := w.send(r.method, r.url, r.body)
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"field":"`+r.field+`"`) {
				t.Errorf("%s %s = %d %s", r.method, r.body, rec.Code, rec.Body)
			}
		}
		w.wantError(409, "conflict", "DELETE", placesURL+"/home", "")
		w.wantError(404, "not_found", "PATCH", placesURL+"/nowhere", `{"version":1}`)
		w.wantError(404, "not_found", "DELETE", placesURL+"/nowhere", "")
		w.want(204, "", "DELETE", one, "")
		w.want(200, `[`+home+`]`, "GET", placesURL, "")

		w.caller = withScope(access.Queue)
		w.want(200, `[`+home+`]`, "GET", placesURL, "")
		w.wantError(403, "forbidden_scope", "POST", placesURL, `{"name":"x"}`)
	})
}

// addFullTape makes a tape with 400 GB on it, to which nothing is added.
func (w *workshop) addFullTape(job int64, volume, copy int) string {
	w.t.Helper()
	id := w.addTape(job, library.Target{Collection: "ps5", Volume: volume, Copy: copy}, tape.VolumeInfo{UUID: fmt.Sprint("u", job)})
	w.must(w.library.Change(w.t.Context(), func(t *library.Tx) error {
		return errors.Join(t.Written(id, tape.Usage{Capacity: 1_400_000_000_000, Free: 1_000_000_000_000}), t.Fill(id))
	}))
	return id
}

func TestTrips(t *testing.T) {
	t.Parallel()
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		const trips = "/api/v1/trips"
		w.want(200, `[]`, "GET", trips, "")
		w.want(200, `{"id":1,"from":"home","to":"","date":"","state":"planned","tapes":[],"proposed":true,"suggested":[],"bring_back":[],"version":1}`, "GET", trips+"/next", "")
		w.want(200, `{"volumes":0,"of_volumes":0,"bytes":0,"of_bytes":0,"places":[],"after_next_trip":{"volumes":0,"bytes":0}}`, "GET", "/api/v1/exposure", "")
		w.call("POST", placesURL, `{"name":"Family house"}`)
		w.call("POST", "/api/v1/collections", `{"name":"PS5","kind":"archive","copies":2,"copy_places":["family-house"]}`)
		w.addFullTape(1, 0, 1)
		w.addFullTape(2, 1, 2)
		w.addFullTape(3, 0, 1)
		w.addFullTape(4, 2, 2)

		next := `{"id":1,"from":"home","to":"family-house","date":"","state":"planned","tapes":[{"tape":"T101","ready":true,"arrived_at":null},` +
			`{"tape":"T102","ready":true,"arrived_at":null}],"proposed":true,"suggested":[],"bring_back":[],"version":1}`
		w.want(200, next, "GET", trips+"/next", "")
		w.want(200, `[]`, "GET", trips, "")
		w.want(200, `{"volumes":2,"of_volumes":2,"bytes":800000000000,"of_bytes":800000000000,"places":[{"place":"home","volumes":2,"bytes":800000000000}],`+
			`"after_next_trip":{"volumes":0,"bytes":0}}`, "GET", "/api/v1/exposure", "")

		stream := w.listen(fmt.Sprint(w.bus.LastID()))
		defer stream.close()
		day := time.Now().AddDate(0, 0, 2).Format(time.DateOnly)
		planned := strings.NewReplacer(`"date":""`, `"date":"`+day+`"`, `"proposed":true`, `"proposed":false`, `"version":1`, `"version":2`).Replace(next)
		w.want(200, planned, "PATCH", trips+"/1", `{"version":1,"date":"`+day+`"}`)
		if e := stream.until("trip.updated"); e.data != planned {
			t.Errorf("the event of a planned trip is %s", e.data)
		}
		w.want(200, `[`+planned+`]`, "GET", trips, "")
		w.want(200, planned, "GET", trips+"/next", "")

		if details := w.wantError(409, "conflict", "POST", trips+"/1/pack", `{"version":1}`); details["version"] != 2.0 {
			t.Errorf("the details of a stale version are %v", details)
		}
		packed := strings.NewReplacer(`"state":"planned"`, `"state":"packed"`, `"version":2`, `"version":3`, day, time.Now().Format(time.DateOnly)).Replace(planned)
		w.want(200, packed, "POST", trips+"/1/pack", `{"version":2}`)
		if body := w.call("GET", tapesURL+"/T101", "").Body.String(); !strings.Contains(body, `"place":"home","trip":1,`) {
			t.Errorf("the tape on the way is %s", body)
		}
		w.wantError(409, "conflict", "POST", trips+"/1/pack", "")
		w.wantError(409, "conflict", "DELETE", placesURL+"/family-house", "")

		time.Sleep(time.Hour)
		at := time.Now().UTC().Format("2006-01-02T15:04:05Z")
		some := strings.NewReplacer(`{"tape":"T102","ready":true,"arrived_at":null}`, `{"tape":"T102","ready":true,"arrived_at":"`+at+`"}`, `"version":3`, `"version":4`).Replace(packed)
		w.want(200, some, "POST", trips+"/1/arrive", `{"tapes":["T102"]}`)
		rec := w.call("POST", tapesURL+"/T101/arrive", "")
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"place":"family-house","trip":null`) {
			t.Errorf("a scanned tape arrives with %d %s", rec.Code, rec.Body)
		}
		if body := w.call("GET", trips, "").Body.String(); !strings.Contains(body, `"state":"arrived"`) {
			t.Errorf("the trip is %s", body)
		}
		if body := w.call("GET", "/api/v1/exposure", "").Body.String(); !strings.HasPrefix(body, `{"volumes":0,"of_volumes":2,`) {
			t.Errorf("the exposure is %s", body)
		}
		w.want(200, w.call("GET", tapesURL+"/T101", "").Body.String(), "POST", tapesURL+"/T101/arrive", `{"place":"family-house"}`)

		w.wantError(400, "bad_request", "POST", tapesURL+"/T101/arrive", `{"place":"nowhere"}`)
		w.wantError(400, "bad_request", "PATCH", trips+"/2", `{"version":1,"from":"nowhere"}`)
		w.wantError(409, "conflict", "POST", trips+"/2/arrive", "")
		w.wantError(409, "conflict", "POST", trips+"/2/pack", "")
		for _, url := range []string{trips + "/9/pack", trips + "/9/arrive", trips + "/x/pack", tapesURL + "/T077/arrive"} {
			w.wantError(404, "not_found", "POST", url, "")
		}
		w.caller = withScope(access.Queue)
		for _, url := range []string{trips + "/2/pack", trips + "/1/arrive", tapesURL + "/T101/arrive"} {
			w.wantError(403, "forbidden_scope", "POST", url, "")
		}
		w.wantError(403, "forbidden_scope", "PATCH", trips+"/2", `{"version":1}`)
	})
}

// Two people press "Mark as packed" on their phones, or one of them twice.
func TestPackTwiceWithTheSameKey(t *testing.T) {
	t.Parallel()
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		w.call("POST", placesURL, `{"name":"Family house"}`)
		w.call("POST", "/api/v1/collections", `{"name":"PS5","kind":"archive","copies":2,"copy_places":["family-house"]}`)
		w.addFullTape(1, 0, 1)
		w.addFullTape(2, 1, 2)
		first := w.call("POST", "/api/v1/trips/1/pack", "", "Idempotency-Key", "k1")
		if again := w.call("POST", "/api/v1/trips/1/pack", "", "Idempotency-Key", "k1"); first.Code != 200 || again.Code != 200 || again.Body.String() != first.Body.String() {
			t.Errorf("packed with %d %s, and again with %d %s", first.Code, first.Body, again.Code, again.Body)
		}
	})
}
