package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// A tape is lost, what it had is told from the NAS and from its copy, and it is found.
func TestRecoveryPlan(t *testing.T) {
	t.Parallel()
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		s := &seed{workshop: w, catalog: catalog.New(w.store), files: map[string]int64{}}
		w.must(os.Mkdir(w.storage+"/projects", 0o755))
		w.call("POST", "/api/v1/collections", fmt.Sprintf(`{"name":"PS5","kind":"archive","folders":[{"path":%q}]}`, w.storage+"/games"))
		w.call("POST", "/api/v1/collections", fmt.Sprintf(`{"name":"Projects","kind":"archive","folders":[{"path":%q}]}`, w.storage+"/projects"))
		time.Sleep(time.Hour)
		s.scan(map[int64][]string{1: {"games/a=a", "games/b=bb", "games/c=ccc"}}, nil)
		first := w.addTape(1, library.Target{Collection: "ps5", Copy: 1}, tape.VolumeInfo{UUID: "u1"})
		s.write(first, true, "games/a=a", "games/b=bb", "games/c=ccc")
		second := w.addTape(2, library.Target{Collection: "ps5", Volume: 1, Copy: 2}, tape.VolumeInfo{UUID: "u2"})
		s.write(second, true, "games/b=bb")
		time.Sleep(time.Hour)
		s.scan(nil, map[int64][]string{1: {"games/b", "games/c"}})

		const url = tapesURL + "/T001"
		plan := func(changed ...string) string {
			tape := w.call("GET", url, "").Body.String()
			return strings.NewReplacer(append(changed, "$", w.storage, "TAPE", tape)...).Replace(`{"tape":TAPE,"in_drive":false,"job":null,"scanned_at":null,` +
				`"files":{"files":3,"bytes":6},"on_nas":{"files":1,"bytes":1},"on_tapes":{"files":1,"bytes":2},"nowhere":{"files":1,"bytes":3},` +
				`"other_tapes":[{"tape":"T101","place":"home","files":1,"bytes":2}],"nowhere_folders":[{"path":"$/games","files":1,"bytes":3}],"more_folders":0,"damage":null,` +
				`"successor":"","next_tape":"T002","rebuild_job":null}`)
		}
		w.want(200, plan(), "GET", url+"/recovery-plan", "")

		stream := w.listen(fmt.Sprint(w.bus.LastID()))
		defer stream.close()
		before := w.call("GET", url, "").Body.String()
		rec := w.call("POST", url+"/lost", `{"reason":"damaged"}`)
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"state":"damaged"`) {
			t.Errorf("damaged: %d %s", rec.Code, rec.Body)
		}
		if e := stream.until("tape.updated"); e.data != rec.Body.String() {
			t.Errorf("the event of a damaged tape is %s", e.data)
		}
		w.wantError(409, "conflict", "POST", url+"/found", "")
		// Without a reason, it is lost. The copy says what is left of itself in the same way.
		rec = w.call("POST", tapesURL+"/T101/lost", "")
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"state":"lost"`) {
			t.Errorf("lost: %d %s", rec.Code, rec.Body)
		}
		w.want(200, plan(`"on_tapes":{"files":1,"bytes":2},"nowhere":{"files":1,"bytes":3}`, `"on_tapes":{"files":0,"bytes":0},"nowhere":{"files":2,"bytes":5}`,
			`[{"tape":"T101","place":"home","files":1,"bytes":2}]`, `[]`, `games","files":1,"bytes":3`, `games","files":2,"bytes":5`), "GET", url+"/recovery-plan", "")
		rec = w.call("POST", tapesURL+"/T101/found", "")
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"state":"open"`) {
			t.Errorf("found: %d %s", rec.Code, rec.Body)
		}
		if strings.Contains(before, "damaged") {
			t.Errorf("the tape was %s at first", before)
		}

		w.wantError(409, "conflict", "POST", url+"/lost", "")
		for body, field := range map[string]string{`{"reason":"ok"}`: "reason", `{"reason":"retired"}`: "reason", `{"rebuild":true}`: "rebuild"} {
			// The document does not allow them either.
			rec, _ := w.send("POST", tapesURL+"/T101/lost", body)
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"field":"`+field+`"`) {
				t.Errorf("POST %s = %d %s", body, rec.Code, rec.Body)
			}
		}
		w.wantError(404, "not_found", "GET", tapesURL+"/T099/recovery-plan", "")
		w.wantError(404, "not_found", "POST", tapesURL+"/T099/lost", "")
		w.wantError(404, "not_found", "POST", tapesURL+"/T099/found", "")
		w.caller = withScope(access.Queue)
		w.wantError(403, "forbidden_scope", "POST", url+"/lost", "")
		w.wantError(403, "forbidden_scope", "POST", url+"/found", "")
		if rec := w.call("GET", url+"/recovery-plan", ""); rec.Code != 200 {
			t.Errorf("to read the plan: %d %s", rec.Code, rec.Body)
		}
	})
}

// After a failed check, the plan says what the tape still has, without reading it again.
func TestDamageInARecoveryPlan(t *testing.T) {
	t.Parallel()
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		s := &seed{workshop: w, catalog: catalog.New(w.store), files: map[string]int64{}}
		w.must(os.Mkdir(w.storage+"/projects", 0o755))
		w.call("POST", "/api/v1/collections", fmt.Sprintf(`{"name":"PS5","kind":"archive","folders":[{"path":%q}]}`, w.storage+"/games"))
		w.call("POST", "/api/v1/collections", fmt.Sprintf(`{"name":"Projects","kind":"archive","folders":[{"path":%q}]}`, w.storage+"/projects"))
		names := []string{"games/a=a", "games/b=bb", "games/c=ccc", "games/d=dddd", "games/e=eeeee"}
		s.scan(map[int64][]string{1: names}, nil)
		s.write(w.addTape(1, library.Target{Collection: "ps5", Copy: 1}, tape.VolumeInfo{UUID: "u1"}), true, names...)
		s.write(w.addTape(2, library.Target{Collection: "ps5", Volume: 1, Copy: 2}, tape.VolumeInfo{UUID: "u2"}), true, "games/c=ccc")
		s.scan(nil, map[int64][]string{1: {"games/c", "games/d", "games/e"}})
		began := time.Now()
		w.must(w.store.WriteTx(t.Context(), func(q *gen.Queries) error {
			files, err := q.ListToCheck(t.Context(), gen.ListToCheckParams{Tape: 1, Count: 10})
			in := catalog.In(t.Context(), q)
			for i, f := range files[:4] { // and then somebody has cancelled it
				f := f.TapeFile
				err = errors.Join(err, in.ReadUpTo(1, catalog.Recorded{ID: f.ID, Partition: f.Partition, Block: f.StartBlock}, began))
				if i > 0 {
					err = errors.Join(err, in.Checked(f.ID, []int64{0}, true))
				}
			}
			return err
		}))
		w.change(func(t *library.Tx) error { return t.CheckFailed("T001") })

		var plan RecoveryPlan
		w.must(json.Unmarshal(w.call("GET", tapesURL+"/T001/recovery-plan", "").Body.Bytes(), &plan))
		got, err := json.Marshal(plan.Damage)
		want := `{"read_at":"` + began.UTC().Format(time.RFC3339) + `","percent":6,"readable":{"files":1,"bytes":1},"unreadable":{"files":3,"bytes":9},"not_read":{"files":1,"bytes":5},` +
			`"on_nas":{"files":1,"bytes":2},"on_tapes":{"files":1,"bytes":3},"only_here":{"files":1,"bytes":5},"nowhere":{"files":1,"bytes":4},` +
			`"other_tapes":[{"tape":"T101","place":"home","files":1,"bytes":3}]}`
		if err != nil || string(got) != want {
			t.Errorf("the damage is %s, %v\nwant %s", got, err, want)
		}
	})
}

func TestAPlanWithManyFolders(t *testing.T) {
	t.Parallel()
	p := app.RecoveryPlan{}
	p.Folders = make([]catalog.ElsewhereFolder, maxRecoveryFolders+7)
	if got := toRecoveryPlan(p); len(got.Folders) != maxRecoveryFolders || got.MoreFolders != 7 {
		t.Errorf("%d folders and %d more", len(got.Folders), got.MoreFolders)
	}
}
