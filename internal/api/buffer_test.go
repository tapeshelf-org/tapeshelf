package api

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/buffer"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/pipeline"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
)

const bufferURL = "/api/v1/storage/buffer"

func (w *workshop) buffer(method, url, body string) (b Buffer) {
	w.t.Helper()
	rec := w.call(method, url, body)
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil || rec.Code != 200 {
		w.t.Fatalf("%s %s %s = %d %s", method, url, body, rec.Code, rec.Body)
	}
	return b
}

// The whole way: a job has written from a slow share without a staging folder, so there is a
// proposal; the user says not now, and then changes his mind.
func TestBuffer(t *testing.T) {
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		b := w.buffer("GET", bufferURL, "")
		if b.Folder.Path != "/staging" || b.Folder.State != "missing" || b.Folder.OwnMount || b.SizeBytes != 100e9 || b.StageBelowBytesPerSecond != 47e6 || len(b.StageAlways) != 0 {
			t.Errorf("%+v", b)
		}
		before := len(b.Sources)

		j := w.job("POST", driveURL+"/test", "")
		w.want(200, `[]`, "GET", jobURL(j.ID, "/flow"), "")
		w.wantError(404, "not_found", "GET", jobURL(4711, "/flow"), "")
		stream := w.listen("")
		defer stream.close()
		w.flows.Keep(t.Context(), j.ID, buffer.TapeFor(5), map[string]pipeline.Flow{"/storage/movies": {
			Bytes: 300e9, Refused: 300e9, Obstacle: pipeline.NoFolder, Largest: 40e9, Took: 3 * time.Hour, Stops: 220, Idle: 30 * time.Minute,
			Read: 300e9, ReadTime: 8000 * time.Second,
		}})
		flow := fmt.Sprintf(`{"job":%d,"source":"/storage/movies","at":%q,"tape_generation":"lto5","tape_bytes":1500000000000,"bytes":300000000000,"staged_bytes":0,`+
			`"not_staged_bytes":300000000000,"obstacle":"no_folder","seconds":10800,"stops":220,"stops_per_hour":73.3,"idle_seconds":1800,"refills":0,"refill_seconds":0,`+
			`"bytes_per_second":37500000,"disk_bytes_per_second":null,"needed_bytes_per_second":47000000}`, j.ID, time.Now().UTC().Truncate(time.Second).Format(time.RFC3339))
		w.want(200, "["+flow+"]", "GET", jobURL(j.ID, "/flow"), "")

		b = w.buffer("GET", bufferURL, "")
		if len(b.Sources) != before+1 {
			t.Fatalf("%+v", b.Sources)
		}
		source := func(b Buffer) string {
			for _, s := range b.Sources {
				if s.Path == "/storage/movies" {
					text, err := json.Marshal(s)
					w.must(err)
					return string(text)
				}
			}
			return ""
		}
		rest := `"proposal":{"tape_generation":"lto5","tape_bytes":1500000000000,"size_bytes":100000000000,"room_bytes":101000000000,"disk_bytes_per_second":47000000,` +
			`"without":{"stops":1100,"seconds":54000},"with":{"stops":12,"seconds":54000},"measured":true,"worth":true},"last":` + flow + `,"before":null}`
		head := `{"path":"/storage/movies","bytes_per_second":37500000,"state":"stops","reason":"no_folder","remedies":["mount_folder"],`
		if got, want := source(b), head+`"ask":true,"answer":null,`+rest; got != want {
			t.Errorf("%s\nwant\n%s", got, want)
		}
		if e := stream.until("buffer.updated"); source(decodeBuffer(t, e.data)) != source(b) {
			t.Errorf("the event has %s", e.data)
		}

		b = w.buffer("POST", bufferURL+"/answer", `{"source":"/storage/movies","answer":"not_now"}`)
		answer := fmt.Sprintf(`"answer":{"answer":"not_now","at":%q},`, time.Now().UTC().Truncate(time.Second).Format(time.RFC3339))
		if got, want := source(b), head+`"ask":false,`+answer+rest; got != want {
			t.Errorf("%s\nwant\n%s", got, want)
		}
		if b = w.buffer("POST", bufferURL+"/answer", `{"source":"/storage/movies","answer":null}`); source(b) != head+`"ask":true,"answer":null,`+rest {
			t.Errorf("the answer was not forgotten: %s", source(b))
		}
		w.wantError(400, "bad_request", "POST", bufferURL+"/answer", `{"source":"/storage/movies","answer":"maybe"}`)
		w.wantError(404, "not_found", "POST", bufferURL+"/answer", `{"source":"/storage/other","answer":"never"}`)
		w.caller = access.Caller{Name: "script", Via: access.ViaToken, Scope: access.Queue}
		w.wantError(403, "forbidden_scope", "POST", bufferURL+"/answer", `{"source":"/storage/movies","answer":"never"}`)
	})
}

// The check of the folder answers at once, and is for administrators.
func TestCheckBuffer(t *testing.T) {
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		rec := w.call("POST", bufferURL+"/check", "")
		if b := decodeBuffer(t, rec.Body.String()); rec.Code != 202 || b.Folder.State != "missing" || b.Folder.Speed.State != storage.NotMeasured || b.Folder.Speed.ReadBytesPerSecond != nil {
			t.Errorf("%d %s", rec.Code, rec.Body)
		}
		at := time.Date(2026, 12, 18, 21, 0, 0, 0, time.UTC)
		b := toBuffer(app.Buffer{Least: 47e6, Speed: storage.DiskSpeed{State: storage.Measured, Write: 198e6, Read: 212e6, MeasuredAt: at}})
		text, err := json.Marshal(b.Folder.Speed)
		if want := `{"state":"measured","write_bytes_per_second":198000000,"read_bytes_per_second":212000000,"measured_at":"2026-12-18T21:00:00Z","needed_bytes_per_second":47000000}`; err != nil || string(text) != want {
			t.Errorf("%s, %v\nwant\n%s", text, err, want)
		}
		w.caller = access.Caller{Name: "script", Via: access.ViaToken, Scope: access.Manage}
		w.wantError(403, "forbidden_scope", "POST", bufferURL+"/check", "")
	})
}

func decodeBuffer(t *testing.T, data string) (b Buffer) {
	t.Helper()
	if err := json.Unmarshal([]byte(data), &b); err != nil {
		t.Fatal(err)
	}
	return b
}

// The two settings of the buffer: the list is sorted, has each folder once, and needs whole paths.
func TestBufferSettings(t *testing.T) {
	c := newSettingsClient(t, storetest.New(t))
	writing := func() string {
		t.Helper()
		var all struct {
			Writing struct {
				Size struct {
					Value  int
					Source string
				} `json:"staging_gb"`
				Always struct {
					Value  []string
					Source string
				} `json:"stage_always"`
			}
		}
		if err := json.Unmarshal(c.call("GET", settingsURL, "").Body.Bytes(), &all); err != nil {
			t.Fatal(err)
		}
		return fmt.Sprint(all.Writing)
	}
	c.settings("PATCH", `{"version":1,"writing":{"staging_gb":250,"stage_always":["/storage/b/","/storage/a","/storage/b"]}}`)
	if got := writing(); got != "{{250 ui} {[/storage/a /storage/b] ui}}" {
		t.Error(got)
	}
	for _, wrong := range []string{`"staging_gb":0`, `"staging_gb":20001`, `"stage_always":["movies"]`, `"stage_always":"/storage/a"`} {
		c.wantError(400, "bad_request", "PATCH", settingsURL, `{"version":2,"writing":{`+wrong+`}}`)
	}
	c.settings("PATCH", `{"version":2,"writing":{"staging_gb":null,"stage_always":null}}`)
	if got := writing(); got != "{{100 default} {[] default}}" {
		t.Error(got)
	}
}
