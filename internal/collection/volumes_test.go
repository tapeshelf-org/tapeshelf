package collection_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	registry "github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/plan"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/settings"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

const gb = 1_000_000_000

// lto5 and lto6 are what one drive of that generation writes.
var (
	lto5 = collection.Tapes{New: 5, Append: tape.Generation(5).Writes}
	lto6 = collection.Tapes{New: 6, Append: tape.Generation(6).Writes}
)

// find records files with sizes in GB, as a scan does that has not read them yet.
func (l *library) find(id string, files ...any) {
	l.t.Helper()
	ctx := l.t.Context()
	scan, err := l.catalog.StartScan(ctx, catalogtest.Now)
	l.must(err)
	batch := catalog.Batch{Scan: scan, Collection: l.number(id), Belongs: collection.Owns(l.number(id))}
	for i := 0; i < len(files); i += 2 {
		batch.Found = append(batch.Found, catalog.Found{Path: files[i].(string), Size: int64(files[i+1].(int)) * gb, ModTime: catalogtest.Now})
	}
	_, err = l.catalog.RecordScan(ctx, batch)
	l.must(err)
}

func (l *library) tapes() *registry.Library {
	l.t.Helper()
	cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + l.t.TempDir()})
	l.must(err)
	current, err := settings.Open(l.t.Context(), cfg, l.store)
	l.must(err)
	return registry.New(l.store, events.New(), current)
}

// addTape adds the next volume on a formatted tape with some free space in GB. It returns
// its number in the catalog.
func (l *library) addTape(id string, generation tape.Generation, free int64) int64 {
	l.t.Helper()
	tapes := l.tapes()
	all, err := tapes.Tapes(l.t.Context())
	l.must(err)
	job := int64(len(all) + 1)
	l.must(tapes.Change(l.t.Context(), func(t *registry.Tx) error {
		_, err1 := t.Reserve(job, registry.Target{Collection: id, Copy: 1})
		begun, err2 := t.Begin(job, tape.Tape{Cartridge: fmt.Sprint("C", job), Generation: generation})
		_, err3 := t.Formatted(job, tape.VolumeInfo{UUID: fmt.Sprint("u", job), Barcode: begun.Barcode}, tape.Usage{Capacity: plan.Capacity(generation), Free: free * gb})
		return errors.Join(err1, err2, err3)
	}))
	volumes, err := tapes.Volumes(l.t.Context(), id)
	l.must(err)
	return volumes[len(volumes)-1].Row
}

// plan returns a line for each volume: "V1 open +200, V2 planned +30 (20 missing)".
func (l *library) plan(id string, tapes collection.Tapes, force bool) string {
	l.t.Helper()
	p, err := l.Plan(l.t.Context(), id, tapes, force)
	l.must(err)
	var all []string
	for _, v := range p.Volumes {
		line := fmt.Sprintf("V%d %s of %d +%d", v.Number, v.State, v.Usage.Capacity/gb, v.Adds/gb)
		if v.Missing > 0 {
			line += fmt.Sprintf(" (%d missing)", v.Missing/gb)
		}
		all = append(all, line)
	}
	for _, i := range p.TooLarge {
		all = append(all, "too large "+strings.TrimPrefix(i.Path, l.storage+"/"))
	}
	return strings.Join(all, ", ") + " " + string(p.Plan.Reason)
}

func TestPlan(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "g")
	l.create("Games", collection.Archive, "g")
	want := func(when string, tapes collection.Tapes, want string) {
		t.Helper()
		if got := l.plan("games", tapes, false); got != want {
			t.Errorf("%s: %s, want %s", when, got, want)
		}
	}
	want("empty", lto5, " nothing")
	l.find("games", "g/a/x", 30)
	want("too little", lto5, "V1 planned of 1425 +30 (20 missing) too_little")
	if got := l.plan("games", lto5, true); got != "V1 planned of 1425 +30 forced" {
		t.Errorf("by hand: %s", got)
	}
	l.find("games", "g/a/y", 1000, "g/b/x", 500)
	want("two volumes", lto5, "V1 planned of 1425 +1030, V2 planned of 1425 +500 enough")
	want("on a larger tape", lto6, "V1 planned of 2408 +1530 enough")
	want("no drive", collection.Tapes{Capacity: 1425 * gb}, " no_drive")

	first := l.addTape("games", 5, 600)
	want("an open volume", lto5, "V1 open of 1425 +500, V2 planned of 1425 +1030 enough")
	mounted := lto5
	mounted.Usage = map[int]tape.Usage{1: {Capacity: 1425 * gb, Free: 300 * gb}}
	want("the mounted tape knows better", mounted, "V1 open of 1425 +0, V2 planned of 1425 +1030, V3 planned of 1425 +500 enough")
	want("LTO-6 writes it too", lto6, "V1 open of 1425 +500, V2 planned of 2408 +1030 enough")
	want("LTO-7 does not", collection.Tapes{New: 7, Append: tape.Generation(7).Writes}, "V1 open of 1425 +0, V2 planned of 5731 +1530 enough")
	want("the drive is only for new volumes", collection.Tapes{New: 5}, "V1 open of 1425 +0, V2 planned of 1425 +1030, V3 planned of 1425 +500 enough")
	want("the drive says how large a tape is", collection.Tapes{New: 5, Capacity: 1100 * gb}, "V1 open of 1425 +0, V2 planned of 1100 +1030, V3 planned of 1100 +500 enough")

	// What belongs to an item on an open volume goes there, also if an older volume has room.
	second := l.addTape("games", 5, 900)
	l.tape = second
	l.verified("games", "g/b") // its files are on Vol. 2 now
	l.find("games", "g/b/y", 300, "g/c/x", 400)
	want("an addition", lto5, "V1 open of 1425 +400, V2 open of 1425 +300, V3 planned of 1425 +1030 enough")
	if first == second {
		t.Error("both volumes have the same tape")
	}

	l.find("games", "g/a/z", 500, "g/disc", 3000, "g/"+strings.Repeat("n", 254)+"\x01", 2000)
	want("what is too large", lto5, "V1 open of 1425 +400, V2 open of 1425 +300, V3 planned of 1425 +1417, V4 planned of 1425 +1417, V5 planned of 1425 +164, too large g/a, too large g/"+
		strings.Repeat("n", 254)+"\x01 enough")

	for state, forced := range map[collection.State]string{collection.Later: "forced", collection.Stopped: "nothing"} {
		_, err := l.Update(t.Context(), "games", l.get("games").Version, collection.Changes{State: &state, Archive: &collection.ArchiveChanges{StartVolumeAt: new(int64(90_000 * gb))}})
		l.must(err)
		want(string(state), lto5, "V1 open of 1425 +0, V2 open of 1425 +0 nothing")
		if got := l.plan("games", lto5, true); !strings.HasSuffix(got, forced) {
			t.Errorf("%s by hand: %s", state, got)
		}
	}
	if _, err := l.Plan(t.Context(), "nobody", lto5, false); err == nil {
		t.Error("there is a plan for a collection that does not exist")
	}
}

// What a cancelled job has written stays where it is, and takes no room again.
func TestPlanAfterACancel(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "g")
	l.create("Games", collection.Archive, "g")
	l.find("games", "g/a/x", 700, "g/a/y", 30, "g/b/x", 400)
	full := l.addTape("games", 5, 0)
	l.addTape("games", 5, 500)
	want := func(when, want string) {
		t.Helper()
		if got := l.plan("games", lto5, true); got != want {
			t.Errorf("%s: %s, want %s", when, got, want)
		}
	}
	want("before", "V1 open of 1425 +0, V2 open of 1425 +400, V3 planned of 1425 +730 enough")
	write := func(tape int64, path string) {
		t.Helper()
		f := l.files("games")[path]
		_, err := l.catalog.RecordWritten(t.Context(), tape, 1, catalogtest.Now, []catalog.Written{{Size: f.Size, Content: &catalog.WrittenContent{
			File: f.ID, Size: f.Size, ModTime: f.ModTime, SHA256: *catalogtest.Hash(f.Path),
		}}})
		l.must(err)
	}
	write(full, "g/a/x")
	want("a part of an item, and no room for the rest", "V1 open of 1425 +0, V2 open of 1425 +400, V3 planned of 1425 +730 enough")
	write(full, "g/a/y")
	want("a whole item on a full tape", "V1 open of 1425 +730, V2 open of 1425 +400 enough")

	// A job does not try an item again that it could not write.
	leave := lto5
	leave.Leave = []int64{l.files("games")["g/b/x"].Item}
	if got, want := l.plan("games", leave, true), "V1 open of 1425 +730, V2 open of 1425 +0 enough"; got != want {
		t.Errorf("without an item: %s, want %s", got, want)
	}
}

// The plan goes on behind the parts of a large file that tapes have. It does not if the file
// was changed, or if the tape with the beginning is lost.
func TestPlanOfAFileInParts(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "g")
	l.create("Games", collection.Archive, "g")
	l.find("games", "g/disc", 3000, "g/a", 20)
	want := func(when, want string) {
		t.Helper()
		if got := l.plan("games", lto5, false); got != want {
			t.Errorf("%s: %s, want %s", when, got, want)
		}
	}
	want("before", "V1 planned of 1425 +1417, V2 planned of 1425 +1417, V3 planned of 1425 +184 enough")
	unread := int64(0)
	part := func(tape, from, size int64) {
		t.Helper()
		f := l.files("games")["g/disc"]
		ids, err := l.catalog.RecordWritten(t.Context(), tape, 1, catalogtest.Now, []catalog.Written{{Size: size * gb, PartOffset: from * gb, Content: &catalog.WrittenContent{
			File: f.ID, Size: f.Size, ModTime: f.ModTime, SHA256: *catalogtest.Hash(fmt.Sprint(f.Path, f.Size)),
		}}})
		l.must(err)
		if tape != unread {
			l.must(l.catalog.Verified(t.Context(), ids, catalogtest.Now))
		}
	}
	part(l.addTape("games", 5, 10), 0, 1400)
	want("after one part", "V1 open of 1425 +0, V2 planned of 1425 +1417, V3 planned of 1425 +202 enough")
	part(l.addTape("games", 5, 60), 1400, 1300)
	want("on the open volume", "V1 open of 1425 +0, V2 open of 1425 +52, V3 planned of 1425 +267 enough")

	l.must(l.tapes().Change(t.Context(), func(t *registry.Tx) error { return t.Lose("T001") }))
	want("without the beginning", "V1 closed of 1425 +0, V2 open of 1425 +20, V3 planned of 1425 +1417, V4 planned of 1425 +1417, V5 planned of 1425 +164 enough")
	l.must(l.tapes().Change(t.Context(), func(t *registry.Tx) error { return t.Find("T001") }))
	l.find("games", "g/disc", 2900)
	want("after a change", "V1 open of 1425 +0, V2 open of 1425 +20, V3 planned of 1425 +1417, V4 planned of 1425 +1417, V5 planned of 1425 +64 enough")

	// A job was cancelled before it read back what it has written. That comes first, and only
	// on the tape that has it.
	unread = l.addTape("games", 5, 10)
	part(unread, 0, 1400)
	want("with a part that nobody has read back", "V1 open of 1425 +0, V2 open of 1425 +20, V3 open of 1425 +2, V4 planned of 1425 +1417, V5 planned of 1425 +79 enough")
}

// Nothing can be added to a volume whose copy 1 is lost, also if copy 2 has room.
func TestPlanWithoutCopy1(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "g")
	l.create("Games", collection.Archive, "g")
	l.addTape("games", 5, 600)
	tapes := l.tapes()
	l.must(tapes.Change(t.Context(), func(t *registry.Tx) error {
		_, err1 := t.Reserve(2, registry.Target{Collection: "games", Volume: 1, Copy: 2})
		begun, err2 := t.Begin(2, tape.Tape{Cartridge: "C2", Generation: 5})
		_, err3 := t.Formatted(2, tape.VolumeInfo{UUID: "u2", Barcode: begun.Barcode}, tape.Usage{Capacity: 1425 * gb, Free: 600 * gb})
		return errors.Join(err1, err2, err3)
	}))
	l.find("games", "g/a/x", 100)
	if got := l.plan("games", lto5, false); got != "V1 open of 1425 +100 enough" {
		t.Errorf("with both copies: %s", got)
	}
	l.must(tapes.Change(t.Context(), func(t *registry.Tx) error { return t.Lose("T001") }))
	if got := l.plan("games", lto5, false); got != "V1 open of 1425 +0, V2 planned of 1425 +100 enough" {
		t.Errorf("without copy 1: %s", got)
	}
}

// The plan counts the copy of the whole catalog, what the tape has already, and the
// previews.
func TestPlanCountsWhatTapeshelfWrites(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "g", "p")
	l.create("Games", collection.Archive, "g")
	l.create("Photos", collection.Photos, "p")
	l.find("games", "g/a", 100, "g/b", 100, "g/c", 100)
	l.tape = l.addTape("photos", 5, 600)
	l.record("photos", []string{"p/a/f"})
	l.verified("photos", "p/a")
	l.find("photos", "p/2025", 100)
	size := func(id string) int64 {
		p, err := l.Plan(t.Context(), id, lto5, false)
		l.must(err)
		return p.Plan.Volumes[0].Size - p.Plan.Volumes[0].Bytes
	}
	const perItem = 100 + 1024*101/2
	if got, want := size("games"), int64(2*(64<<10+5*150)+3*perItem); got != want {
		t.Errorf("3 games take %d bytes more, want %d", got, want)
	}
	if got, want := size("photos"), int64(2*((64+192)<<10+5*150+100+200)+perItem+200+12_000*24/10); got != want {
		t.Errorf("a photo on a tape with another one takes %d bytes more, want %d", got, want)
	}

	// What an exporter has said is in the copy of the catalog on every tape. On those of its own
	// collection, it is there twice more, with a page and the pictures.
	before := map[string]int64{"games": size("games"), "photos": size("photos")}
	ctx := t.Context()
	run, err := l.catalog.NewSummaryRun(ctx, l.number("games"))
	l.must(err)
	entries := []catalog.SummaryEntry{{Entry: summary.Entry{Path: "g/a", Title: "Ten bytes!", Picture: "a"}, PictureHash: new(catalog.SHA256)}, {Entry: summary.Entry{Path: "g/b", Title: "B"}}}
	if without, err := run.Add(ctx, entries); err != nil || without > 0 {
		t.Fatalf("%d entries have no file: %v", without, err)
	}
	l.must(run.Finish(ctx, catalog.Summary{At: catalogtest.Now, GeneratedAt: catalogtest.Now, Pictures: 1}, func(catalog.Tx) error { return nil }))
	texts := (size("photos") - before["photos"]) / 2
	last, err := l.catalog.Summary(ctx, l.number("games"))
	l.must(err)
	if texts < last.TextBytes || last.TextBytes < 11 {
		t.Errorf("on other tapes, the texts of %d bytes take %d", last.TextBytes, texts)
	}
	if got, want := size("games")-before["games"], 2*(texts+100_000+2*last.TextBytes+2*500)+40_000; got != want {
		t.Errorf("the summary takes %d bytes, want %d", got, want)
	}
}

// A snapshot collection has another schedule and no volumes of this kind.
func TestNoPlanForSnapshots(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "g")
	l.create("Docs", collection.Snapshot, "g")
	l.find("docs", "g/a/x", 300)
	if got := l.plan("docs", lto5, true); got != " nothing" {
		t.Errorf("the plan is %s", got)
	}
}

// The items come in several transactions, and the preview says the same as the plan.
func TestPlanOfManyItems(t *testing.T) {
	t.Parallel()
	const files = 25_000 // more than Plan reads at once
	l := newLibrary(t, "g")
	l.create("Games", collection.Archive, "g")
	var found []catalog.Found
	for i := range files {
		path := fmt.Sprintf("g/%05d", i)
		found = append(found, catalog.Found{Path: path, Item: path, Size: 180_000_000, ModTime: catalogtest.Now})
	}
	scan, err := l.catalog.StartScan(t.Context(), catalogtest.Now)
	l.must(err)
	_, err = l.catalog.RecordScan(t.Context(), catalog.Batch{Scan: scan, Collection: 1, Found: found})
	l.must(err)
	l.complete("games")

	p, err := l.Plan(t.Context(), "games", lto5, false)
	l.must(err)
	items := 0
	for _, v := range p.Plan.Volumes {
		items += len(v.Items)
	}
	if items != files || len(p.Volumes) != 4 {
		t.Errorf("%d items have a place on %d volumes, want %d on 4", items, len(p.Volumes), files)
	}
	preview := l.preview(collection.PreviewRequest{Collection: "games", Tapes: lto5})
	if *preview.TapesNeeded != 4 || *preview.TooLarge != 0 {
		t.Errorf("the preview says %d tapes", *preview.TapesNeeded)
	}
}

func TestTapesInThePreview(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "g")
	l.create("Games", collection.Archive, "g")
	l.find("games", "g/a/x", 800, "g/a/y", 10, "g/b/x", 800, "g/c/x", 800, "g/rom", 5)
	tapes := func(r collection.PreviewRequest) string {
		p := l.preview(r)
		if p.TapesNeeded == nil {
			return "unknown"
		}
		if p.TooLarge == nil {
			return fmt.Sprint(*p.TapesNeeded)
		}
		return fmt.Sprint(*p.TapesNeeded, " and ", *p.TooLarge, " too large")
	}
	want := func(when string, r collection.PreviewRequest, want string) {
		t.Helper()
		if got := tapes(r); got != want {
			t.Errorf("%s: %s, want %s", when, got, want)
		}
	}
	now := collection.PreviewRequest{Collection: "games", Tapes: lto5}
	want("scanned in part, so by size", now, "2")
	l.complete("games")
	want("no two items fit one tape", now, "3 and 0 too large")
	want("no drive", collection.PreviewRequest{Collection: "games"}, "unknown")
	// The folder itself is the item above all others.
	deeper := now
	deeper.Archive = &collection.ArchiveChanges{ItemDepth: new(2)}
	want("files as items", deeper, "3 and 0 too large")
	// A marker makes one item of everything.
	l.find("games", "g/.tapeshelf-item", 0)
	want("a marker", now, "0 and 1 too large")
	l.addTape("games", 5, 900)
	want("also with an open volume", now, "0 and 1 too large")
	want("another collection has no open volume", collection.PreviewRequest{
		Kind: new(collection.Archive), Folders: &[]collection.NewFolder{{Path: l.path("g/a"), IncludeSubfolders: true}}, Tapes: lto5,
	}, "1 and 0 too large")
	want("but this one has", collection.PreviewRequest{Collection: "games", Folders: &[]collection.NewFolder{{Path: l.path("g/a"), IncludeSubfolders: true}}, Tapes: lto5}, "0 and 0 too large")
}
