package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/label"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// The buttons of the pages about moving collections, without the job before them: T001 has volume 1 and
// T002 volume 2, and both are on the new tape T003.
func TestReplaceTapesAndRetireThem(t *testing.T) {
	t.Parallel()
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		w.must(os.Mkdir(w.storage+"/projects", 0o755))
		w.call("POST", "/api/v1/collections", fmt.Sprintf(`{"name":"PS5","kind":"archive","folders":[{"path":%q}]}`, w.storage+"/games"))
		used := tape.Usage{Capacity: 1500, Free: 100}
		for job := range int64(2) {
			id := w.addTape(1001+job, library.Target{Collection: "ps5", Copy: 1}, tape.VolumeInfo{UUID: fmt.Sprint("old ", job)})
			w.change(func(t *library.Tx) error { return errors.Join(t.Written(id, used), t.Fill(id), t.Complete(id)) })
		}
		var job int64
		add := func(state string) {
			w.must(w.store.WriteTx(t.Context(), func(q *gen.Queries) (err error) {
				job, err = q.AddJob(t.Context(), gen.AddJobParams{Kind: collection.MoveJob, Collection: "ps5", Tapes: "[]", Params: "{}", State: state, Rank: 1000, Access: "read"})
				return errors.Join(err, q.UpdateJob(t.Context(), gen.UpdateJobParams{State: state, Rank: 1000, StartedAt: new(int64(1)), FinishedAt: new(int64(2)), ID: job}))
			}))
		}
		// The test print has the sheet of the stickers while there is an old tape.
		testPages := func() int {
			t.Helper()
			return bytes.Count(w.pdf(testPrintURL, `{}`).Body.Bytes(), []byte("/Type /Page\n"))
		}
		if n := testPages(); n != 2 {
			t.Errorf("before the replacement, the test print has %d pages, want 2", n)
		}
		add("cancelled")
		w.wantError(409, "conflict", "POST", fmt.Sprintf("/api/v1/jobs/%d/replace", job), "")
		add("done")
		url := fmt.Sprintf("/api/v1/jobs/%d/replace", job)
		w.wantError(409, "conflict", "POST", url, "")
		number := w.addTape(job, library.Target{Collection: "ps5", Volume: 2, Copy: 1, Instead: true, Moves: true, From: 1}, tape.VolumeInfo{UUID: "new"})
		w.change(func(t *library.Tx) error { return errors.Join(t.Written(number, used), t.Complete(number)) })

		w.wantError(404, "not_found", "POST", "/api/v1/jobs/99/replace", "")
		w.wantError(400, "bad_request", "POST", url, `{"missing_files":"none"}`)
		w.wantError(409, "conflict", "POST", url, `{"missing_files":3}`)
		w.wantError(409, "conflict", "POST", tapesURL+"/T001/retire", `{"disposition":"discard"}`)
		w.caller = withScope(access.Manage)
		w.wantError(403, "forbidden_scope", "POST", url, "")
		w.caller = withScope(access.Admin)
		var all []Tape
		rec := w.call("POST", url, `{"missing_files":0,"keep_old":false}`)
		if rec.Code != 200 {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
		w.must(json.Unmarshal(rec.Body.Bytes(), &all))
		said := ""
		for _, t := range all {
			said += fmt.Sprintf("%s %s %q; ", t.ID, t.State, t.ReplacedBy)
		}
		if want := `T001 replaced "T003"; T002 replaced "T003"; T003 open ""; `; said != want {
			t.Fatalf("the tapes are %s, want %s", said, want)
		}
		if n := testPages(); n != 3 {
			t.Errorf("with old tapes, the test print has %d pages, want 3", n)
		}
		if new := all[2]; new.FirstVolume == nil || *new.FirstVolume != 1 || new.Volume != 2 || new.Mark != nil {
			t.Errorf("the new tape is %+v", new)
		}
		if m := all[0].Mark; m == nil || m.State != library.MarkWaiting || m.Text != "PS5 Vol. 1 · replaced by T003" || m.Missing == nil {
			t.Errorf("the note on T001 is %+v", m)
		}

		retire := func(id, body string) (one Tape) {
			t.Helper()
			rec := w.call("POST", tapesURL+"/"+id+"/retire", body)
			w.must(json.Unmarshal(rec.Body.Bytes(), &one))
			if rec.Code != 200 {
				t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
			}
			return one
		}
		w.wantError(400, "bad_request", "POST", tapesURL+"/T001/retire", `{"disposition":"burn"}`)
		w.wantError(404, "not_found", "POST", tapesURL+"/T099/retire", `{"disposition":"keep"}`)
		w.wantError(409, "conflict", "POST", tapesURL+"/T003/retire", `{"disposition":"keep"}`)
		w.caller = withScope(access.Queue)
		w.wantError(403, "forbidden_scope", "POST", tapesURL+"/T001/retire", `{"disposition":"keep"}`)
		w.caller = withScope(access.Manage)
		if one := retire("T001", `{"disposition":"later"}`); one.Mark.State != library.MarkLater {
			t.Errorf("later: %+v", one.Mark)
		}
		if one := retire("T001", `{"disposition":"keep"}`); one.OlderCopyOf != "T003" || one.CopyNumber != 2 || one.ReplacedBy != "" {
			t.Errorf("kept: %+v", one)
		}
		// The catalog has no file on it, so nobody knows what is there.
		w.wantError(409, "conflict", "POST", tapesURL+"/T002/retire", `{"disposition":"discard","missing_files":0}`)
		if one := retire("T002", `{"disposition":"discard","missing_files":0,"give_up_unknown_files":true}`); one.State != "retired" || one.Mark.Text != "PS5 Vol. 2 · retired" {
			t.Errorf("discarded: %+v with %+v", one, one.Mark)
		}
		var volumes []Volume
		w.must(json.Unmarshal(w.call("GET", "/api/v1/collections/ps5/volumes", "").Body.Bytes(), &volumes))
		if last := volumes[len(volumes)-1]; last.FirstVolume == nil || *last.FirstVolume != 1 || fmt.Sprint(last.OlderCopies) != "[{2 T001 home written true}]" {
			t.Errorf("the volumes are %+v", volumes)
		}
		// The sticker says which tape has the files now.
		var sheets []LabelSheet
		w.must(json.Unmarshal(w.call("POST", "/api/v1/labels/sheet", `{"select":"unprinted","kinds":["old_tape"]}`).Body.Bytes(), &sheets))
		if got, want := fmt.Sprintf("%q %q", sheets[0].Cells[0].Lines, sheets[0].Cells[1].Lines), `["T001 · COPY 2" "The main tape is T003" "PS5 Vol. 1–2"] ["T002 · RETIRED" "The main tape is T003" "PS5 Vol. 1–2"]`; got != want {
			t.Errorf("the stickers say %s, want %s", got, want)
		}
		w.must(json.Unmarshal(w.call("POST", "/api/v1/labels/sheet", `{"select":"unprinted","kinds":["old_tape"],"start_at":{"old_tape":3}}`).Body.Bytes(), &sheets))
		if c := sheets[0].Cells; c[1].State != label.Used || c[2].Tape != "T001" || c[3].Tape != "T002" {
			t.Errorf("from the third sticker on, the cells are %+v", c[:4])
		}
		w.wantError(409, "conflict", "POST", "/api/v1/labels/sheet", `{"select":"tapes","tapes":["T003"],"kinds":["old_tape"]}`)
		// Of old and other tapes, the old ones get the stickers and the others the labels. Old ones
		// alone get what is asked for.
		printed := func(body string) (all []string) {
			t.Helper()
			w.must(json.Unmarshal(w.call("POST", "/api/v1/labels/sheet", body).Body.Bytes(), &sheets))
			for _, s := range sheets {
				for _, c := range s.Cells {
					if c.State == label.Now {
						all = append(all, string(s.Layout.Kind)+" "+c.Tape)
					}
				}
			}
			return all
		}
		if got := printed(`{"select":"tapes","tapes":["T001","T003"],"kinds":["cartridge","old_tape"]}`); fmt.Sprint(got) != "[cartridge T003 old_tape T001]" {
			t.Errorf("of old and other tapes, the labels are %q", got)
		}
		if got := printed(`{"select":"tapes","tapes":["T001"],"kinds":["cartridge","old_tape"]}`); fmt.Sprint(got) != "[cartridge T001 old_tape T001]" {
			t.Errorf("of an old tape alone, the labels are %q", got)
		}
		w.wantError(400, "bad_request", "POST", "/api/v1/labels/sheet", `{"select":"next_blank","count":1,"kinds":["old_tape"]}`)
	})
}

// A damaged older copy has a file that nothing else has, and nobody knows everything that is on it. The answer says how
// many files stay behind and on which tape, until the request says that somebody knows.
func TestReplaceSaysWhatIsLeftBehind(t *testing.T) {
	t.Parallel()
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		// T001 was kept beside T003, which has both volumes. Then both volumes move to T004.
		w.oldTapes(false, 0, 1)
		_, err := w.app.KeepReplaced(t.Context(), "T001", 0)
		w.must(err)
		var job int64
		w.must(w.store.WriteTx(t.Context(), func(q *gen.Queries) (err error) {
			job, err = q.AddJob(t.Context(), gen.AddJobParams{Kind: collection.MoveJob, Collection: "ps5", Tapes: "[]", Params: "{}", State: "done", Rank: 1000, Access: "read"})
			return errors.Join(err, q.UpdateJob(t.Context(), gen.UpdateJobParams{State: "done", Rank: 1000, StartedAt: new(int64(1)), FinishedAt: new(int64(2)), ID: job}))
		}))
		number := w.addTape(job, library.Target{Collection: "ps5", Volume: 2, Copy: 1, Instead: true, Moves: true, From: 1}, tape.VolumeInfo{UUID: "newest"})
		w.put(1, "ps5", number, true, 0, 1, 2)
		w.change(func(t *library.Tx) error { return errors.Join(t.Fill(number), t.Complete(number)) })
		w.mark("T001", library.Damaged)
		w.unlisted("T001")

		url := fmt.Sprintf("/api/v1/jobs/%d/replace", job)
		w.wantError(400, "bad_request", "POST", url, `{"give_up_unknown_files":"yes"}`)
		if d := w.wantError(409, "conflict", "POST", url, ""); fmt.Sprint(d) != "map[left_behind_files:0 tapes:[T001]]" {
			t.Errorf("the details are %v", d)
		}
		if d := w.wantError(409, "conflict", "POST", url, `{"left_behind_files":3,"give_up_unknown_files":true}`); fmt.Sprint(d) != "map[left_behind_files:0 tapes:[]]" {
			t.Errorf("with a wrong number, the details are %v", d)
		}
		if rec := w.call("POST", url, `{"left_behind_files":0,"give_up_unknown_files":true}`); rec.Code != 200 {
			t.Errorf("confirmed: %d %s", rec.Code, rec.Body)
		}
		if one := get[Tape](w, tapesURL+"/T001"); one.State != "replaced" || one.ReplacedBy != number {
			t.Errorf("T001 is %+v", one)
		}
	})
}
