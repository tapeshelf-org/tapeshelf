package api

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

const overviewURL = "/api/v1/overview"

// get reads the answer of an endpoint.
func get[T any](w *workshop, url string) (result T) {
	w.t.Helper()
	rec := w.call("GET", url, "")
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil || rec.Code != 200 {
		w.t.Fatalf("GET %s = %d %s", url, rec.Code, rec.Body)
	}
	return result
}

// put writes files of a collection on a tape, by their numbers.
func (w *workshop) put(number int64, id, on string, verified bool, files ...int) {
	w.t.Helper()
	ctx, cat := w.t.Context(), catalog.New(w.store)
	one, err := w.library.Tape(ctx, on)
	w.must(err)
	folder, err := cat.Folder(ctx, number, id)
	w.must(err)
	page, err := cat.Files(ctx, folder.ID, paging.Request{Limit: 100})
	w.must(err)
	used := one.Usage
	for _, n := range files {
		f := page.Items[n]
		ids, err := cat.RecordWritten(ctx, one.Row, 1, time.Now(), []catalog.Written{{Partition: "b", Block: int64(n) + 1, Size: f.Size, Content: &catalog.WrittenContent{
			File: f.ID, Size: f.Size, ModTime: f.ModTime, SHA256: *catalogtest.Hash(f.Path),
		}}})
		w.must(err)
		if verified {
			w.must(cat.Verified(ctx, ids, time.Now()))
		}
		used.Free -= f.Size
	}
	w.must(w.library.Change(ctx, func(t *library.Tx) error { return t.Written(on, used) }))
}

func (w *workshop) change(do ...func(t *library.Tx) error) {
	w.t.Helper()
	w.must(w.library.Change(w.t.Context(), func(t *library.Tx) error {
		for _, f := range do {
			if err := f(t); err != nil {
				return err
			}
		}
		return nil
	}))
}

// agrees compares the numbers of Overview with what the other endpoints say about the same.
func (w *workshop) agrees(when string) Overview {
	w.t.Helper()
	o := get[Overview](w, overviewURL)
	want := map[string]int64{}
	for _, c := range get[[]Collection](w, "/api/v1/collections") {
		want["collections"]++
		want["on tape"] += c.Stats.OnTapeBytes
		want["later"] += c.Stats.LaterBytes
		if c.State != collection.Active {
			want["later"] += c.Stats.WaitingBytes
		} else if c.Stats.WaitingBytes > 0 {
			want["waiting"] += c.Stats.WaitingBytes
			want["waiting in"]++
		}
		if c.State != collection.Stopped && slices.ContainsFunc(c.Folders, func(f Folder) bool { return f.SizeBytes == nil }) {
			want["not scanned"]++
		}
	}
	// The volumes with a tape that counts.
	type volume struct {
		collection string
		number     int
	}
	tapes := map[volume]bool{}
	for _, t := range get[[]Tape](w, "/api/v1/tapes") {
		if slices.Contains([]library.State{library.StateOpen, library.StateFull, library.StateCheckDue}, t.State) {
			tapes[volume{t.Collection, t.Volume}] = true
		}
	}
	want["volumes"] = int64(len(tapes))
	e := get[Exposure](w, "/api/v1/exposure")
	want["one place"], want["volumes in one place"] = e.Bytes, int64(e.Volumes)
	c := get[Changes](w, changesURL)
	want["undecided"], want["undecided folders"] = c.NotInCollection.Bytes, int64(len(c.NotInCollection.Folders)+c.NotInCollection.MoreFolders)
	got := map[string]int64{
		"collections": int64(o.Collections), "on tape": o.OnTape.Bytes, "later": o.LaterBytes, "waiting": o.Waiting.Bytes, "waiting in": int64(o.Waiting.Collections), "not scanned": int64(o.NotScanned),
		"volumes": int64(o.OnTape.Volumes), "one place": o.OnePlace.Bytes, "volumes in one place": int64(o.OnePlace.Volumes),
		"undecided": o.Undecided.Bytes, "undecided folders": int64(o.Undecided.Folders),
	}
	maps.DeleteFunc(want, func(_ string, n int64) bool { return n == 0 })
	maps.DeleteFunc(got, func(_ string, n int64) bool { return n == 0 })
	if !maps.Equal(got, want) {
		w.t.Errorf("%s: Overview has %v\nthe other pages have %v", when, got, want)
	}
	return o
}

// missing is such as "PS5 Vol. 2 copy 2 from T002, ".
func missing(o Overview) (all string) {
	for _, c := range o.MissingCopies {
		all += fmt.Sprintf("%s copy %d from %s, ", c.Volume, c.Copy, c.From)
	}
	return all
}

func blankTapes(o Overview) string {
	b, count, buy := o.BlankTapes, "?", "?"
	if b.Count != nil {
		count, buy = fmt.Sprint(*b.Count), fmt.Sprint(*b.ToBuy)
	}
	return fmt.Sprintf("%d jobs + %d waiting + %d copies, have %s, buy %s, spare %d", b.ForJobs, b.ForWaiting, b.ForCopies, count, buy, b.Spare)
}

func TestOverviewOfNothing(t *testing.T) {
	t.Parallel()
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		w.want(200, `{"first_day":true,"collections":0,"on_tape":{"bytes":0,"volumes":0,"copies":0},"waiting":{"bytes":0,"collections":0,"volumes":0},"later_bytes":0,"collections_not_scanned":0,`+
			`"one_copy":{"volumes":0,"too_few":0},"one_place":{"volumes":0,"bytes":0},"blank_tapes":{"count":null,"for_jobs":0,"for_waiting":0,"for_copies":0,"to_buy":null,"spare":0},`+
			`"missing_copies":[],"tape_changes":[],"not_in_collection":{"folders":0,"files":0,"bytes":0}}`, "GET", overviewURL, "")
		w.must(w.library.SetBlankTapes(t.Context(), 0))
		if got := blankTapes(w.agrees("nothing")); got != "0 jobs + 0 waiting + 0 copies, have 0, buy 0, spare 0" {
			t.Errorf("nobody needs a tape: %s", got)
		}
	})
}

// A script can tell "nothing waits" from "nobody knows yet whether something waits".
func TestOverviewNotScanned(t *testing.T) {
	t.Parallel()
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		check := func(when string, want int) {
			t.Helper()
			if o := w.agrees(when); o.Waiting != (Waiting{}) || o.NotScanned != want {
				t.Errorf("%s: %+v waits, and %d collections were not scanned, want %d", when, o.Waiting, o.NotScanned, want)
			}
		}
		// Their folders are empty, and no scan has ended yet.
		w.waiting(1, "films", "archive")
		w.waiting(2, "media", "archive")
		check("two new collections", 2)
		w.patch("media", `"state":"later"`)
		check("one is for later", 2)
		w.patch("media", `"state":"stopped"`)
		check("one is stopped", 1)

		cat, ctx := catalog.New(w.store), t.Context()
		scan, err := cat.StartScan(ctx, catalogtest.Now)
		w.must(err)
		w.must(cat.FinishScan(ctx, scan, catalogtest.Now, []int64{1}))
		check("scanned", 0)
	})
}

// The tiles agree with the catalog and the registry, whatever has happened to the tapes.
func TestOverviewAgrees(t *testing.T) {
	t.Parallel()
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		const tb = 1_000_000_000_000
		cat := catalog.New(w.store)
		w.waiting(1, "media", "archive", 1000, 1000, 1000, 1000, 1000, 20)
		w.waiting(2, "films", "archive", 1300)
		w.waiting(3, "letters", "archive", 1300)
		w.waiting(4, "docs", "snapshot", 100)
		w.patch("media", `"copies":2`)
		w.patch("films", `"state":"stopped"`)
		w.patch("letters", `"state":"later"`)

		check := func(when string, onTape, waiting int64, volumes, oneCopy, tooFew int, missingCopies, blank string) {
			t.Helper()
			o := w.agrees(when)
			if o.OnTape.Copies != volumes-oneCopy || o.OnTape.Bytes != onTape || o.Waiting.Bytes != waiting || o.OnTape.Volumes != volumes || o.OneCopy != (OneCopy{oneCopy, tooFew}) {
				t.Errorf("%s: %+v waiting %+v one copy %+v, want %d, %d, %d volumes, %d with one copy, %d too few",
					when, o.OnTape, o.Waiting, o.OneCopy, onTape, waiting, volumes, oneCopy, tooFew)
			}
			if got := missing(o); got != missingCopies {
				t.Errorf("%s: missing is %q, want %q", when, got, missingCopies)
			}
			if got := blankTapes(o); got != blank {
				t.Errorf("%s: the blank tapes are %q, want %q", when, got, blank)
			}
		}
		// Five tapes for media, where 20 GB fit on one of them, and one for docs.
		check("before the first tape", 0, 5*tb+120e9, 0, 0, 0, "", "0 jobs + 6 waiting + 0 copies, have ?, buy ?, spare 0")
		if o := get[Overview](w, overviewURL); o.LaterBytes != 2600e9 || !o.FirstDay {
			t.Errorf("stopped and for later: %+v", o)
		}
		w.must(w.library.SetBlankTapes(t.Context(), 4))
		check("with too few tapes", 0, 5*tb+120e9, 0, 0, 0, "", "0 jobs + 6 waiting + 0 copies, have 4, buy 3, spare 1")

		jobs := int64(0)
		add := func(id string, volume, copy int) string {
			t.Helper()
			jobs++
			return w.addTape(jobs, library.Target{Collection: id, Volume: volume, Copy: copy}, tape.VolumeInfo{UUID: fmt.Sprint("u", jobs)})
		}
		// media fills a tape with a file.
		media := func(on string, verified bool, file int) {
			t.Helper()
			w.put(1, "media", on, verified, file)
			if verified {
				w.change(func(t *library.Tx) error { return t.Fill(on) })
			}
		}
		t1 := add("media", 0, 1)
		media(t1, false, 0)
		// Nothing was read back, so it is still the first day, and the files wait.
		check("written and not read back", 0, 5*tb+120e9, 1, 1, 1, "", "0 jobs + 5 waiting + 0 copies, have 3, buy 3, spare 1")
		w.must(cat.Verified(t.Context(), []int64{1}, time.Now()))
		w.change(func(t *library.Tx) error { return t.Fill(t1) })
		check("read back", 1*tb, 4*tb+120e9, 1, 1, 1, "media Vol. 1 copy 2 from T001, ", "0 jobs + 5 waiting + 1 copies, have 3, buy 4, spare 1")
		if get[Overview](w, overviewURL).FirstDay {
			t.Error("the first day has not ended")
		}

		t101 := add("media", 1, 2)
		media(t101, false, 0)
		// No job goes on with it, so it is missing, but it needs no other tape.
		check("copy 2 is not read back", 1*tb, 4*tb+120e9, 1, 1, 1, "media Vol. 1 copy 2 from T001, ", "0 jobs + 5 waiting + 0 copies, have 2, buy 4, spare 1")
		w.must(cat.Verified(t.Context(), []int64{2}, time.Now()))
		w.change(func(t *library.Tx) error { return t.Fill(t101) })
		if o := w.agrees("with copy 2"); o.OnTape.Copies != 1 || o.OneCopy.Volumes != 0 {
			t.Errorf("with copy 2: %+v, %+v", o.OnTape, o.OneCopy)
		}

		t2, t3 := add("media", 0, 1), add("media", 0, 1)
		media(t2, true, 1)
		media(t3, true, 2)
		docs := add("docs", 0, 1)
		w.put(4, "docs", docs, true, 0)
		w.must(w.library.SetBlankTapes(t.Context(), 1))
		const two = "media Vol. 2 copy 2 from T002, media Vol. 3 copy 2 from T003, "
		check("two volumes without copy 2", 3*tb+100e9, 2*tb+20e9, 4, 3, 2, two, "0 jobs + 2 waiting + 2 copies, have 1, buy 4, spare 1")

		w.change(func(t *library.Tx) error { return t.Damage(t101) })
		const three = "media Vol. 1 copy 2 from T001, " + two
		check("a damaged copy 2", 3*tb+100e9, 2*tb+20e9, 4, 4, 3, three, "0 jobs + 2 waiting + 3 copies, have 1, buy 5, spare 1")
		w.change(func(t *library.Tx) error { return t.Repair(t101) }, func(t *library.Tx) error { return t.Lose(t1) })
		check("copy 1 is lost, and copy 2 is there", 3*tb+100e9, 2*tb+20e9, 4, 4, 3, "media Vol. 1 copy 1 from T101, "+two, "0 jobs + 2 waiting + 3 copies, have 1, buy 5, spare 1")
		w.change(func(t *library.Tx) error { return t.Destroy(t101) })
		// Nothing is left of Vol. 1, so its files wait for a new volume.
		check("both are gone", 2*tb+100e9, 3*tb+20e9, 3, 3, 2, two, "0 jobs + 3 waiting + 2 copies, have 1, buy 5, spare 1")
		w.change(func(t *library.Tx) error { return t.Find(t1) })
		check("found again", 3*tb+100e9, 2*tb+20e9, 4, 4, 3, three, "0 jobs + 2 waiting + 3 copies, have 1, buy 5, spare 1")

		// The files of T003 are on a newer tape of another volume now.
		t5 := add("media", 0, 1)
		media(t5, true, 2)
		w.change(func(t *library.Tx) error { return t.Replace(t3, t5) })
		check("replaced", 3*tb+100e9, 2*tb+20e9, 4, 4, 3, "media Vol. 1 copy 2 from T001, media Vol. 2 copy 2 from T002, media Vol. 4 copy 2 from T005, ",
			"0 jobs + 2 waiting + 3 copies, have 0, buy 6, spare 1")

		// What somebody keeps for later does not wait.
		for _, i := range get[struct{ Items []ItemEntry }](w, "/api/v1/collections/media/items?path="+url.QueryEscape(w.storage+"/media")).Items {
			if i.Item != nil && i.Item.Path == w.storage+"/media/4" {
				if rec := w.call("POST", "/api/v1/collections/media/choice", fmt.Sprintf(`{"version":2,"changes":[{"item":%d,"choice":"later"}]}`, i.Item.ID)); rec.Code != 200 {
					t.Fatal(rec.Body)
				}
			}
		}
		const copies = "media Vol. 1 copy 2 from T001, media Vol. 2 copy 2 from T002, media Vol. 4 copy 2 from T005, "
		check("with an item for later", 3*tb+100e9, 1*tb+20e9, 4, 4, 3, copies, "0 jobs + 1 waiting + 3 copies, have 0, buy 5, spare 1")
		if o := get[Overview](w, overviewURL); o.LaterBytes != 2600e9+1*tb {
			t.Errorf("for later are %d bytes", o.LaterBytes)
		}

		// Nothing goes on tape again for a file that only has another path, and a deleted one
		// does not wait. What the tapes have of both is still there. There is a folder about which nobody has decided.
		w.must(os.Mkdir(w.storage+"/downloads", 0o755))
		ctx := t.Context()
		folder, err := cat.Folder(ctx, 1, "media")
		w.must(err)
		page, err := cat.Files(ctx, folder.ID, paging.Request{Limit: 100})
		w.must(err)
		first, second, small := page.Items[0], page.Items[1], page.Items[5]
		scan, err := cat.StartScan(ctx, time.Now())
		w.must(err)
		_, err = cat.RecordScan(ctx, catalog.Batch{Scan: scan, Collection: 1, Gone: []int64{second.ID, small.ID}, Found: []catalog.Found{
			{Path: "media/moved", Item: "media/moved", Size: first.Size, ModTime: first.ModTime, SHA256: catalogtest.Hash(first.Path), MovedFrom: first.ID},
		}})
		w.must(err)
		w.must(cat.SetFolderStats(ctx, scan, []catalog.FolderStats{
			{Path: "", Amount: catalog.Amount{Files: 10, Bytes: 100}}, {Path: "media", Amount: catalog.Amount{Files: 6, Bytes: 60}}, {Path: "downloads", Amount: catalog.Amount{Files: 4, Bytes: 40}},
		}, nil))
		w.must(cat.FinishScan(ctx, scan, time.Now(), nil))
		check("moved and deleted", 3*tb+100e9, 1*tb, 4, 4, 3, copies, "0 jobs + 1 waiting + 3 copies, have 0, buy 5, spare 1")

		// Nobody plans a tape for a collection that was stopped.
		w.patch("media", `"state":"stopped"`)
		check("stopped", 3*tb+100e9, 0, 4, 4, 3, "", "0 jobs + 0 waiting + 0 copies, have 0, buy 0, spare 0")
	})
}

// patch changes a collection.
func (w *workshop) patch(id string, set string) {
	w.t.Helper()
	on := "/api/v1/collections/" + id
	c := get[Collection](w, on)
	if rec := w.call("PATCH", on, fmt.Sprintf(`{"version":%d,%s}`, c.Version, set)); rec.Code != 200 {
		w.t.Fatal(rec.Body)
	}
}

// A dashboard sees when somebody has to go to the drive, and the tape that a job was promised.
func TestOverviewTapeChanges(t *testing.T) {
	t.Parallel()
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		w.waiting(1, "films", "archive", 100)
		w.waiting(2, "media", "archive", 1300, 1300)
		// A job looks at its files before it asks for a tape. These take no space.
		for name, size := range map[string]int64{"films/0": 100e9, "media/0": 1300e9} {
			path := w.storage + "/" + name
			w.must(os.WriteFile(path, nil, 0o644))
			w.must(os.Truncate(path, size))
			w.must(os.Chtimes(path, catalogtest.Now, catalogtest.Now))
		}
		changes := func(want string) {
			t.Helper()
			o := w.agrees("with jobs")
			got, err := json.Marshal(o.TapeChanges)
			if err != nil || string(got) != want {
				t.Errorf("%s, %v\nwant %s", got, err, want)
			}
		}
		w.job("POST", "/api/v1/collections/films/archive", `{}`)
		w.pass(time.Minute)
		films := `{"job":1,"due":true,"in_seconds":null,"tape":"T001","blank":true,"volume":"films Vol. 1","copy":1,"trip":null}`
		changes(`[` + films + `]`)
		w.job("POST", "/api/v1/collections/media/archive", `{}`)
		w.pass(time.Minute)
		// The first one takes 100 GB twice, at 140 MB/s.
		changes(`[` + films + `,{"job":2,"due":false,"in_seconds":1428,"tape":"T002","blank":true,"volume":"media Vol. 1","copy":1,"trip":null}]`)
		if got := blankTapes(get[Overview](w, overviewURL)); got != "2 jobs + 1 waiting + 0 copies, have ?, buy ?, spare 0" {
			t.Error(got)
		}
		w.call("POST", jobURL(1, "/cancel"), "")
		w.call("POST", jobURL(2, "/cancel"), "")
		w.pass(time.Minute)
		w.job("POST", driveURL+"/test", "")
		w.pass(time.Minute)
		changes(`[{"job":3,"due":true,"in_seconds":null,"tape":null,"blank":true,"volume":null,"copy":null,"trip":null}]`)
	})
}
