package api

import (
	"context"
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
	"github.com/mikolajmikolajczyk/tapeshelf/internal/problem"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/scan"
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
			return strings.NewReplacer(append(changed, "$", w.storage, "TAPE", tape)...).Replace(`{"tape":TAPE,"in_drive":false,"job":null,"scanned_at":null,"not_seen":[],` +
				`"files":{"files":3,"bytes":6},"on_nas":{"files":1,"bytes":1},"on_tapes":{"files":1,"bytes":2},"nowhere":{"files":1,"bytes":3},` +
				`"other_tapes":[{"tape":"T101","place":"home","away":false,"files":1,"bytes":2}],"nowhere_folders":[{"path":"$/games","files":1,"bytes":3}],"more_folders":0,"damage":null,` +
				`"successor":"","next_tape":"T002","rebuild_job":null,"rebuild_refused":"REFUSED",` +
				// One drive reads the whole old tape, then what the NAS and the copy have, at the
				// speeds of LTO-5 and of a network of one gigabit, and writes 1 GB.
				`"rebuild_reads":[{"tape":"T001","bytes":1000000000,"seconds":7,"away":false},{"tape":"","bytes":1,"seconds":0,"away":false}COPY],` +
				`"write_seconds":7,"verify_seconds":7,"snapshots":null}`)
		}
		const fine = "T001 counts, and nothing is missing on it, so there is nothing to rebuild. Check it if you do not trust it."
		w.want(200, plan("REFUSED", fine, "COPY", `,{"tape":"T101","bytes":2,"seconds":0,"away":false}`), "GET", url+"/recovery-plan", "")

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
		w.staging = 1e15
		w.want(200, plan("REFUSED", "", "COPY", "", `"on_tapes":{"files":1,"bytes":2},"nowhere":{"files":1,"bytes":3}`, `"on_tapes":{"files":0,"bytes":0},"nowhere":{"files":2,"bytes":5}`,
			`[{"tape":"T101","place":"home","away":false,"files":1,"bytes":2}]`, `[]`, `games","files":1,"bytes":3`, `games","files":2,"bytes":5`), "GET", url+"/recovery-plan", "")
		// Somebody has looked at a tape that counted.
		for _, what := range []string{"/lost", "/found"} {
			rec = w.call("POST", tapesURL+"/T101"+what, `{"version":1}`)
			if rec.Code != 409 || !strings.Contains(rec.Body.String(), `"version":2`) {
				t.Errorf("an old version for %s: %d %s", what, rec.Code, rec.Body)
			}
		}
		w.wantError(400, "bad_request", "POST", tapesURL+"/T101/found", `{"version":"2"}`)
		rec = w.call("POST", tapesURL+"/T101/found", `{"version":2}`)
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

// A tape that another one has replaced is in somebody's hand again.
func TestKeepAReplacedTape(t *testing.T) {
	t.Parallel()
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		w.must(os.Mkdir(w.storage+"/projects", 0o755))
		w.call("POST", "/api/v1/collections", fmt.Sprintf(`{"name":"PS5","kind":"archive","folders":[{"path":%q}]}`, w.storage+"/games"))
		used := tape.Usage{Capacity: 1500, Free: 100}
		old := w.addTape(1, library.Target{Collection: "ps5", Copy: 1}, tape.VolumeInfo{UUID: "u1"})
		w.change(func(t *library.Tx) error { return errors.Join(t.Written(old, used), t.Lose(old)) })
		successor := w.addTape(2, library.Target{Collection: "ps5", Volume: 1, Copy: 1}, tape.VolumeInfo{UUID: "u2"})
		w.change(func(t *library.Tx) error {
			return errors.Join(t.Written(successor, used), t.Fill(successor), t.Complete(successor))
		})

		const url = tapesURL + "/T001"
		var before, kept Tape
		w.must(json.Unmarshal(w.call("GET", url, "").Body.Bytes(), &before))
		w.wantError(409, "conflict", "POST", url+"/keep", fmt.Sprintf(`{"version":%d}`, before.Version-1))
		w.wantError(409, "conflict", "POST", tapesURL+"/T002/keep", "")
		w.wantError(404, "not_found", "POST", tapesURL+"/T099/keep", "")
		w.wantError(400, "bad_request", "POST", url+"/keep", `{"version":"2"}`)
		w.caller = withScope(access.Queue)
		w.wantError(403, "forbidden_scope", "POST", url+"/keep", "")
		w.caller = withScope(access.Manage)
		rec := w.call("POST", url+"/keep", fmt.Sprintf(`{"version":%d}`, before.Version))
		w.must(json.Unmarshal(rec.Body.Bytes(), &kept))
		if rec.Code != 200 || before.State != "replaced" || kept.State != "check_due" || kept.CopyNumber != 2 {
			t.Errorf("%d: a tape that was %s is %s", rec.Code, before.State, rec.Body)
		}
		w.wantError(409, "conflict", "POST", url+"/keep", "")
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
			`"other_tapes":[{"tape":"T101","place":"home","away":false,"files":1,"bytes":3}]}`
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

// What a check has found stays, and where the files are changes with the NAS and the other tapes.
// The card of the problem and the plan both say how it is now.
func TestWhatSpeaksAgainstThePlan(t *testing.T) {
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		s := &seed{workshop: w, catalog: catalog.New(w.store), files: map[string]int64{}}
		w.call("POST", "/api/v1/collections", fmt.Sprintf(`{"name":"PS5","kind":"archive","folders":[{"path":%q}]}`, w.storage+"/games"))
		names := []string{"games/a=a", "games/b=bb", "games/c=ccc"}
		s.scan(map[int64][]string{1: names}, nil)
		s.write(w.addTape(1, library.Target{Collection: "ps5", Copy: 1}, tape.VolumeInfo{UUID: "u1"}), true, names...)
		s.write(w.addTape(2, library.Target{Collection: "ps5", Volume: 1, Copy: 2}, tape.VolumeInfo{UUID: "u2"}), true, "games/b=bb")
		s.scan(nil, map[int64][]string{1: {"games/b"}})
		w.must(w.store.WriteTx(t.Context(), func(q *gen.Queries) error {
			files, err := q.ListToCheck(t.Context(), gen.ListToCheckParams{Tape: 1, Count: 10})
			for _, f := range files {
				err = errors.Join(err, catalog.In(t.Context(), q).Checked(f.TapeFile.ID, []int64{0}, true))
			}
			_, opened := problem.Open(t.Context(), q, 0, problem.New{
				Kind: problem.TapeCheck, Tape: "T001", Message: "It went wrong.", Facts: problem.CheckFacts{Files: 3, Unreadable: 3, OnNAS: 3, Description: true},
			}, time.Now())
			return errors.Join(err, opened)
		}))
		w.change(func(t *library.Tx) error { return t.CheckFailed("T001") })

		card := func(when string, want *problem.CheckFacts) {
			t.Helper()
			all, err := w.app.Problems(t.Context())
			w.must(err)
			for _, p := range all.All {
				if p.Kind != app.ProblemTapeCheck {
					continue
				}
				if want == nil || p.CheckNow == nil || *p.CheckNow != *want || p.Check.OnNAS != 3 {
					t.Errorf("%s: the card has %+v, want %+v", when, p.CheckNow, want)
				}
				return
			}
			if want != nil {
				t.Errorf("%s: there is no card", when)
			}
		}
		facts := problem.CheckFacts{Files: 3, Unreadable: 3, OnNAS: 2, OnTapes: 1, CopyPlace: "Home", Description: true}
		card("after the check", &facts)
		if r, err := w.app.RecoveryPlan(t.Context(), "T001"); err != nil || len(r.NotSeen) > 0 || len(r.CannotRead) > 0 {
			t.Errorf("nothing speaks against %+v, %v", r, err)
		}

		// The other tape is lost. Then the folder has no files at the next scan, which can be a disk
		// that is not mounted.
		w.call("POST", tapesURL+"/T101/lost", "")
		facts.OnTapes, facts.Lost, facts.CopyPlace = 0, 1, ""
		card("without the other tape", &facts)
		w.call("POST", tapesURL+"/T101/found", "")
		ctx, stop := context.WithCancel(t.Context())
		ended := make(chan struct{})
		go func() { defer close(ended); w.scanner.Run(ctx) }()
		defer func() { stop(); <-ended }()
		changes := w.bus.Subscribe()
		defer changes.Close()
		if s := w.scanStatus(changes, "POST", scanURL, "", 202); s.Result == nil || *s.Result != scan.Incomplete {
			t.Errorf("the scan is %+v", s)
		}
		r, err := w.app.RecoveryPlan(t.Context(), "T001")
		if err != nil || fmt.Sprint(r.NotSeen) != "["+w.storage+"/games]" || r.OnNAS.Files != 2 || r.Refused != "" && !strings.Contains(r.Refused, "staging") {
			t.Errorf("after the scan, the folders %q were not seen, and %+v, %q, %v", r.NotSeen, r.OnNAS, r.Refused, err)
		}

		w.call("POST", tapesURL+"/T001/lost", `{"reason":"destroyed"}`)
		card("after somebody has thrown it away", nil)
	})

	// Nobody is asked for a tape that the drive cannot read.
	withDrive(t, 9, func(t *testing.T, w *workshop) {
		s := &seed{workshop: w, catalog: catalog.New(w.store), files: map[string]int64{}}
		w.call("POST", "/api/v1/collections", fmt.Sprintf(`{"name":"PS5","kind":"archive","folders":[{"path":%q}]}`, w.storage+"/games"))
		s.scan(map[int64][]string{1: {"games/a=a"}}, nil)
		s.write(w.addTape(1, library.Target{Collection: "ps5", Copy: 1}, tape.VolumeInfo{UUID: "u1"}), true, "games/a=a")
		s.write(w.addTape(2, library.Target{Collection: "ps5", Volume: 1, Copy: 2}, tape.VolumeInfo{UUID: "u2"}), true, "games/a=a")
		s.scan(nil, map[int64][]string{1: {"games/a"}})
		if r, err := w.app.RecoveryPlan(t.Context(), "T001"); err != nil || fmt.Sprint(r.CannotRead) != "[T101]" || r.New != 9 {
			t.Errorf("an LTO-9 drive cannot read %q, and writes LTO-%d, %v", r.CannotRead, r.New, err)
		}
	})
}
