package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job/jobtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library/checking"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// A check has found three files that cannot be read. One is on the NAS, one on another tape and
// one is nowhere else, and the tape waits for another check.
func TestUnreadableFiles(t *testing.T) {
	t.Parallel()
	kind := &jobtest.Kind{OnDescribe: func(params json.RawMessage) (job.Description, error) {
		var r checking.Request
		err := json.Unmarshal(params, &r)
		return job.Description{Title: "Check " + r.Tape, Access: job.ReadTape, Steps: []string{job.StepVerify}, Tapes: []string{r.Tape}}, err
	}, OnStep: func(ctx context.Context, _ *job.Run) (job.Outcome, error) {
		<-ctx.Done() // it takes longer than this test
		return job.Outcome{}, ctx.Err()
	}}
	withWorkshop(t, map[string]*jobtest.Kind{checking.Name: kind}, func(t *testing.T, w *workshop) {
		s := &seed{workshop: w, catalog: catalog.New(w.store), files: map[string]int64{}}
		w.call("POST", "/api/v1/collections", fmt.Sprintf(`{"name":"PS5","kind":"archive","folders":[{"path":%q}]}`, w.storage+"/games"))
		s.scan(map[int64][]string{1: {"games/a=a", "games/b=bb", "games/c=ccc", "games/d=dddd"}}, nil)
		first := w.addTape(1, library.Target{Collection: "ps5", Copy: 1}, tape.VolumeInfo{UUID: "u1"})
		s.write(first, true, "games/a=a", "games/b=bb", "games/c=ccc", "games/d=dddd")
		second := w.addTape(2, library.Target{Collection: "ps5", Volume: 1, Copy: 2}, tape.VolumeInfo{UUID: "u2"})
		s.write(second, true, "games/b=bb")
		s.scan(nil, map[int64][]string{1: {"games/b", "games/c"}})

		const url, waiting = tapesURL + "/T001", jobsURL + "/not-queued"
		w.want(200, `{"items":[],"next_cursor":null}`, "GET", url+"/unreadable", "")
		w.want(200, `[]`, "GET", waiting, "")

		w.must(w.store.WriteTx(t.Context(), func(q *gen.Queries) error {
			tx := catalog.In(t.Context(), q)
			return errors.Join(tx.Checked(1, []int64{0}, true), tx.Checked(2, []int64{0}, true), tx.Checked(3, []int64{0}, true))
		}))
		w.must(w.library.Change(t.Context(), func(tx *library.Tx) error { return tx.CheckFailed(first) }))
		var page struct {
			Items []UnreadableFile `json:"items"`
			Next  *string          `json:"next_cursor"`
		}
		rec := w.call("GET", url+"/unreadable?limit=2", "")
		w.must(json.Unmarshal(rec.Body.Bytes(), &page))
		if len(page.Items) != 2 || page.Next == nil || page.Items[0].Path != w.storage+"/games/a" || !page.Items[0].OnNAS || len(page.Items[0].Tapes) != 0 {
			t.Fatalf("the first page is %s", rec.Body)
		}
		if b := page.Items[1]; b.OnNAS || len(b.Tapes) != 1 || b.Tapes[0].Tape != second || b.Tapes[0].Place != "Home" || b.Tapes[0].VerifiedAt == nil || b.SizeBytes != 2 || b.PartSize != 2 {
			t.Errorf("a file on another tape is %+v", b)
		}
		rec = w.call("GET", url+"/unreadable?limit=2&cursor="+*page.Next, "")
		if !strings.HasPrefix(rec.Body.String(), `{"items":[{"path":"`+w.storage+`/games/c","sha256":"`) || !strings.HasSuffix(rec.Body.String(), `","size_bytes":3,"part_offset":0,"part_size_bytes":3,"on_nas":false,"tapes":[]}],"next_cursor":null}`) {
			t.Errorf("the second page is %s", rec.Body)
		}
		if got := w.call("GET", url+"/unreadable?lost=true", "").Body.String(); strings.Count(got, `"path"`) != 1 || !strings.Contains(got, "/games/c") {
			t.Errorf("nowhere else: %s", got)
		}

		got := w.call("GET", waiting, "").Body.String()
		if want := `{"kind":"check","collection":"ps5","tape":"T001","copy":null,"reason":"suspect","waiting_bytes":0,"missing_bytes":0,"later":{"items":0,"bytes":0},"job":null,"can_force":false,"cannot_read":false}]`; !strings.HasSuffix(got, want) {
			t.Errorf("what waits is %s", got)
		}
		w.caller = withScope(access.Read)
		w.wantError(403, "forbidden_scope", "POST", url+"/check", "")
		w.caller = withScope(access.Queue)
		if j := w.job("POST", url+"/check", ""); j.Kind != checking.Name || fmt.Sprint(j.Tapes) != "[T001]" {
			t.Errorf("the job is %+v", j)
		}
		if got := w.call("GET", waiting, "").Body.String(); strings.Contains(got, `"check"`) {
			t.Errorf("with a job, what waits is %s", got)
		}
		w.wantError(404, "not_found", "GET", tapesURL+"/T099/unreadable", "")
		w.wantError(400, "bad_request", "GET", url+"/unreadable?lost=maybe", "")
	})
}

// With a newer drive, the check stays due, and the list says why nobody can add it.
func TestCheckWithoutTheOldDrive(t *testing.T) {
	t.Parallel()
	withDrive(t, 9, func(t *testing.T, w *workshop) {
		w.call("POST", "/api/v1/collections", `{"name":"PS5","kind":"archive"}`)
		w.addTape(1, library.Target{Collection: "ps5", Copy: 1}, tape.VolumeInfo{UUID: "u1"})
		w.must(w.library.Change(t.Context(), func(tx *library.Tx) error {
			return errors.Join(tx.Written("T001", tape.Usage{Capacity: 1000, Free: 100}), tx.Suspect("T001"))
		}))
		if got := w.call("GET", jobsURL+"/not-queued", "").Body.String(); !strings.Contains(got, `"tape":"T001"`) || !strings.Contains(got, `"cannot_read":true`) {
			t.Errorf("what waits is %s", got)
		}
	})
}
