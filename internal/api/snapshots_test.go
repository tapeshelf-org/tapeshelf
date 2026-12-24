package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/archiving"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

const docsURL = "/api/v1/collections/docs"

// docs creates a collection of snapshots with two files and a tape.
func (w *workshop) docs() {
	w.t.Helper()
	w.waiting(1, "docs", "snapshot", 30, 10)
	w.addTape(7, library.Target{Collection: "docs", Copy: 1}, tape.VolumeInfo{UUID: "a"})
}

// snapshot takes one with nothing on the tape, as it is when nobody could read a file.
func (w *workshop) snapshot(full bool) {
	w.t.Helper()
	w.must(w.store.WriteTx(w.t.Context(), func(q *gen.Queries) error {
		tx := catalog.In(w.t.Context(), q)
		id, err := tx.Freeze("docs", 7, time.Now())
		if err != nil {
			return err
		}
		_, err = tx.PutSnapshotOnTape(id, 1, 1000*id, full)
		return errors.Join(err, tx.SnapshotDone(id))
	}))
	w.bus.Publish(events.SnapshotTaken{Collection: "docs"})
}

func TestSnapshotsInJSON(t *testing.T) {
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		w.docs()
		w.want(200, `[]`, "GET", docsURL+"/snapshots", "")
		next := func() *time.Time {
			t.Helper()
			c := get[Collection](w, docsURL)
			return c.Snapshot.NextAt
		}
		if at := next(); at != nil {
			t.Errorf("before the first one, the next one is at %v", at)
		}
		stream := w.listen(fmt.Sprint(w.bus.LastID()))
		defer stream.close()

		w.snapshot(true)
		at := time.Now()
		first := `{"id":1,"collection":"docs","tape":"T001","chain":"T001","needs":[],"taken_at":"` + at.UTC().Format(time.RFC3339) + `","kind":"full","size_bytes":1000,"files":0,"new":0,"changed":0,"deleted":0,"left_out":2,"copies":[]}`
		if e := stream.until("snapshot.taken"); e.data != first {
			t.Errorf("the event has %s, want %s", e.data, first)
		}
		w.pass(48 * time.Hour)
		w.snapshot(false)
		second := strings.NewReplacer(`"id":1`, `"id":2`, "full", "changes", ":1000", ":2000", at.UTC().Format(time.RFC3339), time.Now().UTC().Format(time.RFC3339)).Replace(first)
		w.want(200, "["+second+","+first+"]", "GET", docsURL+"/snapshots", "")
		at = time.Now()
		if got, want := next(), time.Date(at.Year(), at.Month()+3, at.Day(), 2, 0, 0, 0, time.Local); got == nil || !got.Equal(want) {
			t.Errorf("the next one is at %v, want %v", got, want)
		}

		// Nothing rebuilds the tape, and the plan says what there is instead.
		plan := get[RecoveryPlan](w, tapesURL+"/T001/recovery-plan")
		got, err := json.Marshal(plan.Snapshots)
		w.must(err)
		want := `{"on_tape":2,"also_elsewhere":0,"tapes":[],"newest_on":[],"begins_again":true,"next_at":"` + next().UTC().Format(time.RFC3339) + `","job":null,"refused":"","chain":null}`
		if string(got) != want || !strings.Contains(plan.Refused, "are not rebuilt") {
			t.Errorf("the plan has %s, want %s, and %q", got, want, plan.Refused)
		}
		// Nor does the card of a failed check say so.
		w.must(w.store.WriteTx(t.Context(), func(q *gen.Queries) error {
			_, err := problem.Open(t.Context(), q, 0, problem.New{Kind: problem.TapeCheck, Tape: "T001", Message: "It went wrong."}, time.Now())
			return err
		}))
		if all, err := w.app.Problems(t.Context()); err != nil || len(all.All) != 1 || !all.All[0].Snapshots {
			t.Errorf("the problems are %+v, %v", all.All, err)
		}
		w.call("POST", tapesURL+"/T001/lost", "")
		refused := w.call("POST", tapesURL+"/T001/rebuild", "")
		if !strings.Contains(refused.Body.String(), plan.Refused) || refused.Code != 409 {
			t.Errorf("rebuild: %d %s", refused.Code, refused.Body)
		}

		w.emptyGames()
		w.wantError(404, "not_found", "GET", gamesURL+"/snapshots", "")
		w.wantError(404, "not_found", "GET", "/api/v1/collections/nothing/snapshots", "")
	})
}

func TestPastFiles(t *testing.T) {
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		w.docs()
		w.snapshot(true)
		first := time.Now().UTC().Format(time.RFC3339)
		w.pass(48 * time.Hour)
		files, err := w.app.PastFiles(t.Context(), "docs", collection.PastFilter{AsOf: time.Now()}, paging.Request{Limit: 10})
		w.must(err)
		gone := files.Items[0].Folder.Path
		w.must(w.store.WriteTx(t.Context(), func(q *gen.Queries) error {
			return q.SetFile(t.Context(), gen.SetFileParams{ID: 1, N: 1, Size: 30e9, Nas: 1, ScanID: 1, ItemID: new(int64(1))})
		}))
		w.snapshot(false)
		second := time.Now().UTC().Format(time.RFC3339)

		list := docsURL + "/snapshots/files"
		newest := get[PastFiles](w, list)
		if newest.Snapshot != 2 || newest.TakenAt.Format(time.RFC3339) != second || newest.NextAt != nil || newest.Folder.Path != w.storage || newest.Folder.LeftOutFiles != 1 {
			t.Errorf("the newest snapshot has %+v", newest)
		}
		deleted := get[PastFiles](w, list+"?only=deleted&as_of="+first)
		if deleted.Snapshot != 1 || deleted.Only != "deleted" || deleted.NextAt == nil || deleted.NextAt.Format(time.RFC3339) != second || deleted.Folder.Files != 1 ||
			len(deleted.Items) != 1 || deleted.Items[0].Folder == nil || deleted.Items[0].File != nil || deleted.Next != nil {
			t.Errorf("what was deleted is %+v", deleted)
		}
		all := get[PastFiles](w, list+"?q=docs&as_of="+first+"&path="+gone)
		if len(all.Items) != 2 || all.Items[0].File == nil || !all.Items[0].File.LeftOut || all.Items[0].File.Same || all.Items[0].File.ModifiedAt != nil || all.Items[0].File.NASStatus == all.Items[1].File.NASStatus {
			t.Errorf("the files are %+v", all)
		}
		for query, field := range map[string]string{"?only=gone": "only", "?only=deleted": "only", "?as_of=yesterday": "as_of", "?as_of=1990-01-01T00:00:00Z": "as_of", "?cursor=x": "cursor", "?path=relative": "path"} {
			if details := w.wantError(400, "bad_request", "GET", list+query, ""); details["field"] != field {
				t.Errorf("%s: the error is about %v, want %s", query, details["field"], field)
			}
		}
		w.wantError(404, "not_found", "GET", list+"?path="+w.storage+"/nothing", "")
		w.wantError(404, "not_found", "GET", "/api/v1/collections/nothing/snapshots/files", "")
		w.emptyGames()
		w.wantError(400, "bad_request", "GET", gamesURL+"/snapshots/files", "")
	})
}

// emptyGames creates the collection games without files.
func (w *workshop) emptyGames() {
	w.t.Helper()
	w.call("POST", "/api/v1/collections", `{"name":"Games","kind":"archive","folders":[]}`)
}

func TestTakeASnapshot(t *testing.T) {
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		w.docs()
		// As the schedule does it.
		spec, at := archiving.SnapshotSpec("docs"), time.Now().AddDate(0, 3, 0)
		spec.Automatic, spec.ScheduledAt = true, &at
		scheduled, err := w.app.QueueJob(t.Context(), spec)
		w.must(err)
		jobtest.Settle()
		if j := w.job("GET", jobURL(scheduled.ID, ""), ""); j.State != "scheduled" || j.Title != "docs: snapshot → Vol. 1" || fmt.Sprint(j.Tapes) != "[T001]" || j.Progress.TotalBytes != 40e9 {
			t.Errorf("the scheduled job is %+v", j)
		}
		planned := func() *SnapshotsElsewhere {
			return get[RecoveryPlan](w, tapesURL+"/T001/recovery-plan").Snapshots
		}
		// A button that begins the scheduled job is not refused.
		if s := planned(); s.Refused != "" || s.Job != nil {
			t.Errorf("before it, the plan has %+v", s)
		}
		if first, err := w.app.FirstTape(t.Context()); err != nil || first.Job != nil {
			t.Errorf("the page First tape shows the next snapshot: %+v, %v", first.Job, err)
		}
		for _, url := range []string{docsURL + "/snapshot", jobsURL} {
			body := ""
			if url == jobsURL {
				body = `{"kind":"snapshot","collection":"docs"}`
			}
			if j := w.job("POST", url, body); j.ID != scheduled.ID || j.State == job.Scheduled {
				t.Errorf("POST %s = %+v, want the scheduled job", url, j)
			}
			if details := w.wantError(409, "conflict", "POST", url, body); details["job"] != float64(scheduled.ID) {
				t.Errorf("a second one: %v", details)
			}
			w.call("POST", jobURL(scheduled.ID, "/cancel"), "")
			w.pass(time.Minute)
			spec.ScheduledAt = new(time.Now().AddDate(0, 3, 0))
			scheduled, err = w.app.QueueJob(t.Context(), spec)
			w.must(err)
		}
		w.must(w.app.RemoveJob(t.Context(), scheduled.ID))
		if j := w.job("POST", docsURL+"/snapshot", ""); j.ID <= scheduled.ID || j.Automatic || j.AddedBy == "" {
			t.Errorf("without a scheduled job: %+v", j)
		}
		if s := planned(); s.Refused == "" || s.Job == nil || s.NextAt != nil {
			t.Errorf("with a job in the queue, the plan has %+v", s)
		}

		w.emptyGames()
		w.wantError(409, "conflict", "POST", gamesURL+"/snapshot", "")
		w.wantError(404, "not_found", "POST", "/api/v1/collections/nothing/snapshot", "")
	})
}

// The second copy of the newest snapshot: what waits, the job, and what is wrong with a request.
func TestCopyASnapshot(t *testing.T) {
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		const waiting = jobsURL + "/not-queued"
		w.docs()
		body := `{"kind":"snapshot_copy","collection":"docs","copy":2}`
		w.wantError(409, "conflict", "POST", jobsURL, body) // it keeps one copy
		w.call("PATCH", docsURL, `{"version":1,"copies":2}`)
		w.wantError(409, "conflict", "POST", jobsURL, body) // it has no snapshot
		w.snapshot(true)
		w.must(w.library.SetBlankTapes(t.Context(), 0))
		row := func(reason, job string, force bool) string {
			return fmt.Sprintf(`[{"kind":"snapshot_copy","collection":"docs","tape":"T001","copy":2,"reason":"%s","waiting_bytes":0,"missing_bytes":0,"later":{"items":0,"bytes":0},"job":%s,"can_force":%t,"cannot_read":false}]`, reason, job, force)
		}
		w.want(200, row("blank_tape", "null", true), "GET", waiting, "")
		w.must(w.library.SetBlankTapes(t.Context(), 2))
		w.want(200, row("soon", "null", true), "GET", waiting, "")

		w.wantError(409, "conflict", "POST", jobsURL, `{"kind":"snapshot_copy","collection":"docs","copy":3}`)
		w.wantError(400, "bad_request", "POST", jobsURL, `{"kind":"snapshot_copy","collection":"docs","copy":1}`)
		w.wantError(400, "bad_request", "POST", jobsURL, `{"kind":"snapshot_copy","collection":"nothing","copy":2}`)
		w.caller = withScope(access.Read)
		w.wantError(403, "forbidden_scope", "POST", jobsURL, body)
		w.caller = withScope(access.Queue)
		j := w.job("POST", jobsURL, body)
		if j.Kind != "snapshot_copy" || fmt.Sprint(j.Tapes) != "[T101]" || j.Title != "docs: snapshot → Vol. 1, copy 2" {
			t.Errorf("the job is %+v", j)
		}
		w.want(200, `[]`, "GET", waiting, "")
		if details := w.wantError(409, "conflict", "POST", jobsURL, body); details["job"] != float64(j.ID) {
			t.Errorf("a second one: %v", details)
		}
		w.call("POST", jobURL(j.ID, "/cancel"), "")
		w.want(200, row("cancelled", fmt.Sprint(j.ID), true), "GET", waiting, "")
	})
}

// What the page Snapshots says about the next snapshot, besides its date.
func TestWhyNoSnapshot(t *testing.T) {
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		w.docs()
		want := func(when string, first, job, skipped bool) {
			t.Helper()
			got, err := w.app.Snapshots(t.Context(), "docs")
			w.must(err)
			if (got.First != nil) != first || (got.Job != nil) != job || got.Skipped.IsZero() == skipped {
				t.Errorf("%s: first %+v, job %+v, skipped %v", when, got.First, got.Job, got.Skipped)
			}
		}
		want("before the first one", true, false, false)
		spec := archiving.SnapshotSpec("docs")
		spec.Automatic, spec.ScheduledAt = true, new(time.Now().AddDate(0, 3, 0))
		scheduled, err := w.app.QueueJob(t.Context(), spec)
		w.must(err)
		jobtest.Settle()
		want("scheduled", false, false, false)
		w.job("POST", docsURL+"/snapshot", "")
		want("in the queue", false, true, false)
		w.call("POST", jobURL(scheduled.ID, "/cancel"), "")
		w.pass(time.Minute)
		want("cancelled", false, false, true)
		w.snapshot(true)
		want("after a snapshot", false, false, false)
		w.call("PATCH", docsURL, `{"version":1,"state":"stopped"}`)
		want("stopped", false, false, false)

		// What is on a tape that is gone is still history.
		w.must(w.library.Change(t.Context(), func(tx *library.Tx) error { return tx.Retire("T001") }))
		got, err := w.app.Snapshots(t.Context(), "docs")
		if err != nil || len(got.Taken) != 1 || got.Taken[0].Tape != "T001" {
			t.Errorf("with a retired tape: %+v, %v", got.Taken, err)
		}
	})
}

// chainOnThree makes a chain of three snapshots, each one on a tape of its own. Both files go to T001. The second one
// changes before the next snapshot, which is on T002, and the first one before the last, on T003.
func (w *workshop) chainOnThree() {
	w.t.Helper()
	w.docs()
	ctx, cat := w.t.Context(), catalog.New(w.store)
	begun, err := w.library.Tape(ctx, "T001")
	w.must(err)
	first := begun.Row
	folder, err := cat.Folder(ctx, 1, "docs")
	w.must(err)
	for i, changed := range [][]int{{0, 1}, {1}, {0}} {
		job, on := int64(7+i), fmt.Sprintf("T00%d", i+1)
		if i > 0 {
			w.pass(48 * time.Hour)
			w.change(
				func(tx *library.Tx) error { return tx.Fill(fmt.Sprintf("T00%d", i)) },
				func(tx *library.Tx) error {
					_, err1 := tx.Reserve(job, library.Target{Collection: "docs", Volume: i + 1, Copy: 1})
					begun, err2 := tx.Begin(job, tape.Tape{Cartridge: fmt.Sprint("C", job), Generation: 5})
					_, err3 := tx.FormattedAfter(job, tape.VolumeInfo{UUID: fmt.Sprint(job), Barcode: begun.Barcode}, begun.Usage, first)
					return errors.Join(err1, err2, err3)
				})
		}
		scan, err := cat.StartScan(ctx, time.Now())
		w.must(err)
		batch, written := catalog.Batch{Scan: scan, Collection: 1}, []catalog.Written{}
		page, err := cat.Files(ctx, folder.ID, paging.Request{Limit: 10})
		w.must(err)
		for _, n := range changed {
			f, size := page.Items[n], int64(1+i)*1e9
			hash := catalogtest.Hash(fmt.Sprint(f.Path, size))
			batch.Found = append(batch.Found, catalog.Found{Path: f.Path, Item: f.Path, Size: size, ModTime: catalogtest.Now, SHA256: hash})
			written = append(written, catalog.Written{Partition: "b", Block: int64(n + 1), Size: size, Content: &catalog.WrittenContent{File: f.ID, Size: size, ModTime: catalogtest.Now, SHA256: *hash}})
		}
		_, err = cat.RecordScan(ctx, batch)
		w.must(err)
		one, err := w.library.Tape(ctx, on)
		w.must(err)
		ids, err := cat.RecordWritten(ctx, one.Row, job, time.Now(), written)
		w.must(err)
		w.must(cat.Verified(ctx, ids, time.Now()))
		w.must(w.store.WriteTx(ctx, func(q *gen.Queries) error {
			tx := catalog.In(ctx, q)
			id, err := tx.Freeze("docs", job, time.Now())
			if err != nil {
				return err
			}
			_, err = tx.PutSnapshotOnTape(id, one.Row, 1000, i == 0)
			return errors.Join(err, tx.SnapshotDone(id))
		}))
	}
}

// Each snapshot says with which tape its chain begins, and which other tapes have files of it.
func TestSnapshotsOnSeveralTapesInJSON(t *testing.T) {
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		w.chainOnThree()
		w.addTape(20, library.Target{Collection: "docs", Volume: 1, Copy: 2}, tape.VolumeInfo{UUID: "copy"})
		w.must(w.store.WriteTx(t.Context(), func(q *gen.Queries) error {
			tx := catalog.In(t.Context(), q)
			other, err := w.library.In(t.Context(), q)
			if err != nil {
				return err
			}
			on, err := other.Tape("T101")
			if err != nil {
				return err
			}
			_, err = tx.PutSnapshotCopy(3, on.Row, 20, 500, true) // which lacks everything
			return errors.Join(err, tx.SnapshotCopyDone(20))
		}))
		want := func(when string) {
			t.Helper()
			got := ""
			for _, s := range get[[]Snapshot](w, docsURL+"/snapshots") {
				got += fmt.Sprintf("%s in %s with %q; ", s.Tape, s.Chain, s.Needs)
				for _, c := range s.Copies {
					got += fmt.Sprintf("copy %s in %s with %q lacks %d; ", c.Tape, c.Chain, c.Needs, c.Lacks)
				}
			}
			// The last one has nothing on T001 any more.
			if want := `T003 in T001 with ["T002"]; copy T101 in T101 with [] lacks 2; T002 in T001 with ["T001"]; T001 in T001 with []; `; got != want {
				t.Errorf("%s, the snapshots are %s, want %s", when, got, want)
			}
		}
		want("with all tapes")

		// What the pages show besides that. T002 has both files as the second snapshot has them, except for one on T001.
		all, err := w.app.Snapshots(t.Context(), "docs")
		w.must(err)
		var from []string
		for _, s := range all.Taken {
			from = append(from, fmt.Sprint(s.Needs, s.FilesFrom))
		}
		contents, err := w.app.TapeContents(t.Context())
		w.must(err)
		if got := fmt.Sprint(from, all.GoesOn); got != "[[T002] [1] [T001] [1] [] []] false" {
			t.Errorf("the snapshots have files on %s", got)
		}
		if got := fmt.Sprint(contents["T001"].NeededBy, contents["T002"].Needs, contents["T002"].NeededBy, contents["T003"].Needs, contents["T101"].NeededBy); got != "[T002] [T001] [T003] [T002] []" {
			t.Errorf("the tapes need each other as in %s", got)
		}
		w.call("POST", tapesURL+"/T002/lost", "") // it still says what is needed
		want("without T002")
	})
}

// The plan for a tape in the middle of a chain says which tapes need it and what the snapshots lack without it, and
// nobody can give it up.
func TestATapeInTheMiddleOfAChain(t *testing.T) {
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		w.chainOnThree()
		without := func(when, id, want string) {
			t.Helper()
			got, err := json.Marshal(get[RecoveryPlan](w, tapesURL+"/"+id+"/recovery-plan").Snapshots.Chain)
			w.must(err)
			if string(got) != want {
				t.Errorf("%s, the plan of %s has %s, want %s", when, id, got, want)
			}
		}
		middle := `{"tapes":["T001","T002","T003"],"place":2,"needed_by":["T003"],"whole":1,"lacking":2,"gone":0,"lacks":{"files":1,"bytes":2000000000},"lacks_elsewhere":{"files":0,"bytes":0}}`
		without("before it", "T002", middle)
		without("before it", "T001", `{"tapes":["T001","T002","T003"],"place":1,"needed_by":["T002"],"whole":1,"lacking":1,"gone":1,"lacks":{"files":2,"bytes":2000000000},"lacks_elsewhere":{"files":0,"bytes":0}}`)
		without("before it", "T003", `{"tapes":["T001","T002","T003"],"place":3,"needed_by":[],"whole":2,"lacking":1,"gone":0,"lacks":{"files":1,"bytes":3000000000},"lacks_elsewhere":{"files":0,"bytes":0}}`)
		w.call("POST", tapesURL+"/T002/lost", "")
		without("when it is lost", "T002", middle)
		w.call("POST", tapesURL+"/T002/found", "")
		without("when it was found", "T002", middle)

		again := w.addTape(20, library.Target{Collection: "docs", Volume: 2, Copy: 1, Instead: true}, tape.VolumeInfo{UUID: "again"})
		w.change(func(tx *library.Tx) error {
			return errors.Join(tx.Written(again, tape.Usage{Capacity: 1.4e12, Free: 1e12}), tx.Fill(again), tx.Complete(again))
		})
		rec := w.call("POST", tapesURL+"/T002/retire", `{"disposition":"discard","missing_files":1}`)
		if rec.Code != 409 || !strings.Contains(rec.Body.String(), "Keep the tape, because nothing can write them again.") {
			t.Errorf("discard: %d %s", rec.Code, rec.Body)
		}
	})
}
