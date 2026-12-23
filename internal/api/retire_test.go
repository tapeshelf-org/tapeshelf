package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// oldTapes makes T001 with volume 1 and
// the files on1, T002 with volume 2 and one file, and T003, which takes the place of both. With one, the new
// tape is T002 and has only volume 1. It gets no more files, so T001 becomes an ordinary copy. The number of the
// new tape comes back.
func (w *workshop) oldTapes(one bool, on1 ...int) string {
	w.t.Helper()
	w.waiting(1, "ps5", "archive", 1, 1, 1)
	w.patch("ps5", `"copies":2`)
	full := func(job int64, target library.Target, files ...int) string {
		id := w.addTape(job, target, tape.VolumeInfo{UUID: fmt.Sprint("volume ", job)})
		w.put(1, "ps5", id, true, files...)
		w.change(func(t *library.Tx) error { return t.Fill(id) })
		return id
	}
	full(1001, library.Target{Collection: "ps5", Copy: 1}, on1...)
	last, files := 1, []int{0, 1}
	if !one {
		full(1002, library.Target{Collection: "ps5", Copy: 1}, 2)
		last, files = 2, []int{0, 1, 2}
	}
	moved := library.Target{Collection: "ps5", Volume: last, Copy: 1, Instead: true, Moves: true, From: 1}
	number := full(1003, moved, files...)
	w.change(func(t *library.Tx) error { return errors.Join(t.Complete(number), t.TakePlace(number, one)) })
	return number
}

func (w *workshop) mark(id string, is library.Condition) {
	w.t.Helper()
	_, err := w.app.MarkTape(w.t.Context(), id, is, 0)
	w.must(err)
}

// unlisted says that the catalog may lack files of a tape, as a recovery does.
func (w *workshop) unlisted(id string) {
	w.t.Helper()
	w.change(func(t *library.Tx) error { return t.SetUnlisted(id, true) })
}

// Whoever gives up an old tape with the API or with the button "Nobody needs it" gets the same answer. Only what the
// button asks a second time needs a field of its own in the request, and that field gets past nothing else.
func TestTheAPIAndTheButtonAgree(t *testing.T) {
	t.Parallel()
	const (
		retired = "retired"
		left    = "may be all that is left. Make a new tape first."
		notOld  = "No other tape has taken the place of T001, so it cannot be retired. If nobody needs it all the same, mark it as destroyed."
		unknown = "T001 can have files that the catalog does not know, so nobody can say whether they exist anywhere else."
	)
	keep := func(w *workshop) {
		_, err := w.app.KeepReplaced(w.t.Context(), "T001", 0)
		w.must(err)
	}
	for name, tt := range map[string]struct {
		makes func(w *workshop)
		tape  string // T001 if empty
		want  string // for the button, and for a request with the field
		plain string // for a request without the field, if it is something else
	}{
		"a replaced tape":         {makes: func(w *workshop) { w.oldTapes(false, 0, 1) }, want: retired},
		"an older copy":           {makes: func(w *workshop) { w.oldTapes(false, 0, 1); keep(w) }, want: retired},
		"an older copy, damaged":  {makes: func(w *workshop) { w.oldTapes(false, 0, 1); keep(w); w.mark("T001", library.Damaged) }, want: retired},
		"the new tape is damaged": {makes: func(w *workshop) { w.mark(w.oldTapes(false, 0, 1), library.Damaged) }, want: left},
		"the new tape is lost":    {makes: func(w *workshop) { w.mark(w.oldTapes(false, 0, 1), library.Lost) }, want: left},
		"an older copy, and the new tape is lost": {makes: func(w *workshop) {
			number := w.oldTapes(false, 0, 1)
			keep(w)
			w.mark(number, library.Lost)
		}, want: left},
		"an ordinary copy with a note": {makes: func(w *workshop) {
			w.oldTapes(true, 0, 1)
			if one := get[Tape](w, tapesURL+"/T001"); one.Mark == nil || one.OlderCopyOf != "" || one.CopyNumber != 2 || one.State != "full" {
				w.t.Fatalf("T001 is %+v", one)
			}
		}, want: notOld},
		"an ordinary copy, and the new tape is lost": {makes: func(w *workshop) { w.mark(w.oldTapes(true, 0, 1), library.Lost) }, want: notOld},
		"the catalog may lack files":                 {makes: func(w *workshop) { w.oldTapes(false, 0, 1); w.unlisted("T001") }, want: retired, plain: unknown},
		"the catalog knows no file":                  {makes: func(w *workshop) { w.oldTapes(false); w.unlisted("T001") }, want: retired, plain: unknown},
		"the catalog knows no file, and not why":     {makes: func(w *workshop) { w.oldTapes(false) }, want: retired, plain: unknown},
		"unknown files on the last tape": {makes: func(w *workshop) {
			number := w.oldTapes(false, 0, 1)
			w.unlisted("T001")
			w.mark(number, library.Lost)
		}, want: left},
		"unknown files on an ordinary copy": {makes: func(w *workshop) { w.oldTapes(true, 0, 1); w.unlisted("T001") }, want: notOld},
		"the only copy of a snapshot":       {makes: (*workshop).oldChain, tape: "T101", want: "T101 has snapshots that are on no other tape that counts."},
		"unknown files and a snapshot":      {makes: func(w *workshop) { w.oldChain(); w.unlisted("T101") }, tape: "T101", want: "T101 has snapshots that are on no other tape that counts."},
		"a job needs it": {makes: func(w *workshop) {
			w.oldTapes(false, 0, 1)
			w.must(w.store.WriteTx(w.t.Context(), func(q *gen.Queries) error {
				id, err := q.AddJob(w.t.Context(), gen.AddJobParams{Kind: collection.MoveJob, Collection: "ps5", Tapes: `["T001"]`, Params: "{}", State: "paused", Rank: 1000, Access: "read"})
				return errors.Join(err, q.UpdateJob(w.t.Context(), gen.UpdateJobParams{State: "paused", Rank: 1000, ID: id}))
			}))
		}, want: "T001 is needed by job #"},
	} {
		if tt.tape == "" {
			tt.tape = "T001"
		}
		if tt.plain == "" {
			tt.plain = tt.want
		}
		request := func(field string) func(w *workshop) string {
			return func(w *workshop) string {
				files := get[RecoveryPlan](w, tapesURL+"/"+tt.tape+"/recovery-plan").Nowhere.Files
				rec := w.call("POST", tapesURL+"/"+tt.tape+"/retire", fmt.Sprintf(`{"disposition":"discard","missing_files":%d%s}`, files, field))
				var refused errorBody
				w.must(json.Unmarshal(rec.Body.Bytes(), &refused))
				if rec.Code != 200 && (rec.Code != 409 || refused.Error.Code != fault.Conflict) {
					w.t.Errorf("the answer is %d %s", rec.Code, rec.Body)
				}
				return refused.Error.Message
			}
		}
		for way, does := range map[string]struct {
			do   func(w *workshop) string // returns why it is refused
			want string
		}{
			"request":            {request(""), tt.plain},
			"request, confirmed": {request(`,"give_up_unknown_files":true`), tt.want},
			"button": {func(w *workshop) string {
				g, err := w.app.BeforeGivingUp(w.t.Context(), tt.tape)
				w.must(err)
				if (g.Refused == "") != (tt.want == retired) {
					w.t.Errorf("the page says %q", g.Refused)
				}
				if _, err = w.app.GiveUpTape(w.t.Context(), tt.tape, g.Elsewhere.Nowhere.Files, g.Tape.Version); err == nil {
					return ""
				}
				return app.Explain(err).Message
			}, tt.want},
		} {
			t.Run(name+"/"+way, func(t *testing.T) {
				t.Parallel()
				withWorkshop(t, nil, func(t *testing.T, w *workshop) {
					tt.makes(w)
					before := get[Tape](w, tapesURL+"/"+tt.tape)
					refused := does.do(w)
					after := get[Tape](w, tapesURL+"/"+tt.tape)
					switch {
					case does.want == retired:
						if refused != "" || after.State != retired {
							t.Errorf("it is refused with %q, and the tape is %s", refused, after.State)
						}
					case !strings.Contains(refused, does.want):
						t.Errorf("it is refused with %q, want %q", refused, does.want)
					case after.State != before.State || after.Version != before.Version:
						t.Errorf("a refusal has changed %+v to %+v", before, after)
					}
				})
			})
		}
	}
}

// oldChain makes T101 with the first of two snapshots. The tape in its place has only the second one, and T001, which
// has both, is lost.
func (w *workshop) oldChain() {
	w.t.Helper()
	w.docs()
	w.patch("docs", `"copies":2`)
	second := func(job int64, target library.Target, snapshot int64) string {
		id := w.addTape(job, target, tape.VolumeInfo{UUID: fmt.Sprint("chain ", job)})
		one, err := w.library.Tape(w.t.Context(), id)
		w.must(err)
		w.must(w.store.WriteTx(w.t.Context(), func(q *gen.Queries) error {
			tx := catalog.In(w.t.Context(), q)
			_, err := tx.PutSnapshotCopy(snapshot, one.Row, job, 100, false)
			return errors.Join(err, tx.SnapshotCopyDone(job))
		}))
		w.change(func(t *library.Tx) error {
			return errors.Join(t.Written(id, tape.Usage{Capacity: 1500, Free: 100}), t.Fill(id))
		})
		return id
	}
	w.snapshot(false)
	w.change(func(t *library.Tx) error { return t.Written("T001", tape.Usage{Capacity: 1500, Free: 100}) })
	old := second(1101, library.Target{Collection: "docs", Volume: 1, Copy: 2}, 1)
	w.pass(time.Minute)
	w.snapshot(false)
	again := second(1102, library.Target{Collection: "docs", Volume: 1, Copy: 2, Instead: true}, 2)
	w.change(func(t *library.Tx) error { return t.Complete(again) })
	w.mark("T001", library.Lost)
	if one := get[Tape](w, tapesURL+"/"+old); old != "T101" || one.State != "replaced" {
		w.t.Fatalf("the old tape is %+v", one)
	}
}

// The number of files and the version are compared as before, whether the field is there or not, and it does nothing
// for the other decisions.
func TestGiveUpUnknownFiles(t *testing.T) {
	t.Parallel()
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		w.oldTapes(false, 0, 1)
		w.unlisted("T001")
		const url = tapesURL + "/T001/retire"
		version := get[Tape](w, tapesURL+"/T001").Version
		w.wantError(400, "bad_request", "POST", url, `{"disposition":"discard","give_up_unknown_files":"yes"}`)
		w.wantError(409, "conflict", "POST", url, `{"disposition":"discard"}`)
		w.wantError(409, "conflict", "POST", url, `{"disposition":"discard","give_up_unknown_files":false}`)
		if d := w.wantError(409, "conflict", "POST", url, `{"disposition":"discard","missing_files":2,"give_up_unknown_files":true}`); fmt.Sprint(d["missing_files"]) != "0" {
			t.Errorf("with a wrong number, the details are %v", d)
		}
		w.wantError(409, "conflict", "POST", url, fmt.Sprintf(`{"disposition":"discard","version":%d,"give_up_unknown_files":true}`, version-1))
		if rec := w.call("POST", url, `{"disposition":"keep","give_up_unknown_files":true}`); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"older_copy_of":"T003"`) {
			t.Errorf("keep: %d %s", rec.Code, rec.Body)
		}
		if rec := w.call("POST", url, `{"disposition":"discard","give_up_unknown_files":true}`); rec.Code != 200 {
			t.Errorf("discard: %d %s", rec.Code, rec.Body)
		}
	})
}
