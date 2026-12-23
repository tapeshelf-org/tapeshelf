package collection_test

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/label"
	"github.com/tapeshelf-org/tapeshelf/internal/setup/setuptest"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/storage/storagetest"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
)

// library has collections, a storage directory and shortcuts for what a scan and
// a job do.
type library struct {
	*collection.Collections
	t       testing.TB
	store   *store.Store
	catalog *catalog.Catalog
	events  *events.Subscription
	storage string
	tape    int64 // 0 before write
}

// newLibrary creates a storage directory with folders, each with a file "f".
func newLibrary(t testing.TB, folders ...string) *library {
	t.Helper()
	l := newInSetup(t, folders...)
	setuptest.Done(t, l.store, events.New())
	return l
}

// newInSetup is newLibrary before the setup has ended.
func newInSetup(t testing.TB, folders ...string) *library {
	t.Helper()
	l := &library{t: t, store: storetest.New(t), storage: t.TempDir()}
	for _, folder := range folders {
		l.must(os.MkdirAll(l.path(folder), 0o755))
		l.must(os.WriteFile(l.path(folder)+"/f", []byte(folder), 0o600))
	}
	bus := events.New()
	l.events = bus.Subscribe()
	l.Collections, l.catalog = collection.New(l.store, bus, storage.New(storage.Config{Root: l.storage, Log: slog.New(slog.DiscardHandler), Bus: bus})), catalog.New(l.store)
	return l
}

func (l *library) must(err error) {
	if err != nil {
		l.t.Helper()
		l.t.Fatal(err)
	}
}

func (l *library) path(rel string) string { return l.storage + "/" + rel }

func (l *library) create(name string, kind collection.Kind, folders ...string) *collection.Collection {
	l.t.Helper()
	var added []collection.NewFolder
	for _, folder := range folders {
		added = append(added, collection.NewFolder{Path: l.path(folder), IncludeSubfolders: true})
	}
	c, err := l.Create(l.t.Context(), collection.Changes{Name: &name, Kind: &kind}, added)
	l.must(err)
	return c
}

func (l *library) add(id, folder string, includeSubfolders bool) (*collection.Folder, error) {
	return l.AddFolder(l.t.Context(), id, collection.NewFolder{Path: l.path(folder), IncludeSubfolders: includeSubfolders})
}

func (l *library) get(id string) *collection.Collection {
	l.t.Helper()
	c, err := l.Get(l.t.Context(), id)
	l.must(err)
	return c
}

// published returns the collections of the events since the last call.
func (l *library) published() string {
	var slugs []string
	for {
		select {
		case m := <-l.events.C:
			if e, ok := m.Event.(events.CollectionUpdated); ok {
				slugs = append(slugs, e.Collection)
			}
		default:
			return strings.Join(slugs, " ")
		}
	}
}

func (l *library) number(id string) int64 {
	l.t.Helper()
	var number int64
	l.must(l.store.ReadTx(l.t.Context(), func(q *gen.Queries) error {
		all, err := catalog.In(l.t.Context(), q).Collections()
		for _, c := range all {
			if c.Slug == id {
				number = c.ID
			}
		}
		return err
	}))
	return number
}

// scan records that a collection has the files f in some folders. They have 10
// bytes and are items of their own.
func (l *library) scan(id string, folders ...string) {
	l.t.Helper()
	ctx := l.t.Context()
	scan, err := l.catalog.StartScan(ctx, catalogtest.Now)
	l.must(err)
	batch := catalog.Batch{Scan: scan, Collection: l.number(id)}
	for _, folder := range folders {
		path := folder + "/f"
		batch.Found = append(batch.Found, catalog.Found{Path: path, Item: path, Size: 10, ModTime: catalogtest.Now, SHA256: catalogtest.Hash(path)})
	}
	_, err = l.catalog.RecordScan(ctx, batch)
	l.must(err)
	sources, err := l.catalog.Sources(ctx, batch.Collection)
	l.must(err)
	var complete []int64
	for _, s := range sources {
		complete = append(complete, s.ID)
	}
	l.must(l.catalog.FinishScan(ctx, scan, catalogtest.Now, complete))
}

// write puts the file f of a folder on l.tape, not read back yet.
func (l *library) write(id, folder string) (entry int64) {
	l.t.Helper()
	ctx := l.t.Context()
	if l.tape == 0 {
		l.tape = catalogtest.Tape(l.t, l.store, l.number(id))
	}
	dir, err := l.catalog.Folder(ctx, l.number(id), folder)
	l.must(err)
	for _, f := range catalogtest.All(l.t, 10, func(p paging) (files, error) { return l.catalog.Files(ctx, dir.ID, p) }) {
		ids, err := l.catalog.RecordWritten(ctx, l.tape, 1, catalogtest.Now, []catalog.Written{{Size: f.Size, Content: &catalog.WrittenContent{
			File: f.ID, Size: f.Size, ModTime: f.ModTime, SHA256: *catalogtest.Hash(f.Path),
		}}})
		l.must(err)
		entry = ids[0]
	}
	return entry
}

// job adds an unfinished job for a collection.
func (l *library) job(id string, started bool) (end func()) { return l.addJob(id, "archive", started) }

// writes adds a job that writes what waits of a collection to T009. With fixed, it has begun
// with its items.
func (l *library) writes(id string, fixed bool, paths ...string) (end func()) {
	l.t.Helper()
	return l.writesAs(collection.WriteJob, id, fixed, paths...)
}

func (l *library) writesAs(kind, id string, fixed bool, paths ...string) (end func()) {
	l.t.Helper()
	var items []int64
	for _, p := range paths {
		items = append(items, l.itemAt(p))
	}
	end = l.addJob(id, kind, true)
	ctx := l.t.Context()
	l.must(l.store.WriteTx(ctx, func(q *gen.Queries) error {
		jobs, err := job.OfCollection(ctx, q, id)
		last := jobs[len(jobs)-1].ID
		for n, item := range items {
			err = errors.Join(err, q.AddJobItem(ctx, gen.AddJobItemParams{Job: last, N: int64(n) + 1, Item: item}))
		}
		params := gen.SetJobItemsFixedParams{ID: last}
		if fixed {
			params.ItemsFixed = 1
		}
		return errors.Join(err, q.SetJobTapes(ctx, gen.SetJobTapesParams{Tapes: `["T009"]`, ID: last}), q.SetJobItemsFixed(ctx, params))
	}))
	return end
}

func (l *library) addJob(id, kind string, started bool) (end func()) {
	l.t.Helper()
	ctx := l.t.Context()
	var number int64
	update := gen.UpdateJobParams{State: "queued"}
	if started {
		update.State, update.StartedAt = "running", new(catalogtest.Now.Unix())
	}
	l.must(l.store.WriteTx(ctx, func(q *gen.Queries) (err error) {
		number, err = q.AddJob(ctx, gen.AddJobParams{Kind: kind, Title: "Archive", Collection: id, Tapes: "[]", Params: "{}", State: "queued", Access: "write"})
		update.ID = number
		return errors.Join(err, q.UpdateJob(ctx, update))
	}))
	return func() {
		update.State, update.FinishedAt = "done", new(catalogtest.Now.Unix())
		l.must(l.store.WriteTx(ctx, func(q *gen.Queries) error { return q.UpdateJob(ctx, update) }))
	}
}

// wantFault checks the code of an error, and a part of its message if it is not "".
func wantFault(t *testing.T, err error, code fault.Code, message string) {
	t.Helper()
	f, ok := errors.AsType[*fault.Error](err)
	if !ok || f.Code != code || !strings.Contains(f.Message, message) {
		t.Errorf("error %v, want %s with %q", err, code, message)
	}
}

func TestCreateWithDefaults(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "games")
	c := l.create("  Retro Games ", collection.Archive, "games")
	if c.ID != "retro-games" || c.Name != "Retro Games" || c.LabelName != "Retro Games" || c.State != collection.Active || c.Copies != 1 || c.Version != 1 {
		t.Errorf("created %+v", c)
	}
	if time.Since(c.CreatedAt) > time.Minute {
		t.Errorf("created at %v", c.CreatedAt)
	}
	want := collection.ArchiveSettings{ItemDepth: 1, PackBelow: 1 << 20, PackMax: 1 << 30, StartVolumeAt: 50e9, KeepOpenAbove: 50e9, FillGaps: true, NewItems: collection.ItemsNow}
	if *c.Settings.Archive != want || c.Settings.Snapshot != nil || c.Settings.Photos != nil {
		t.Errorf("settings %+v", c.Settings)
	}
	if got := l.published(); got != "retro-games" {
		t.Errorf("events for %q", got)
	}
	if got := l.get(c.ID); fmt.Sprintf("%+v", got.Folders) != fmt.Sprintf("%+v", c.Folders) || len(got.Folders) != 1 || got.Folders[0].Path != l.path("games") {
		t.Errorf("stored %+v, returned %+v", got.Folders, c.Folders)
	}
}

// A new collection has 1 copy of every kind; the pages suggest 2 for Archive and Photos, and
// none for Snapshot (the decision of the owner of 2026-12-21).
func TestTwoCopiesAreOnlySuggested(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "games", "photos", "docs")
	for kind, folder := range map[collection.Kind]string{collection.Archive: "games", collection.Photos: "photos", collection.Snapshot: "docs"} {
		if c := l.create(string(kind), kind, folder); c.Copies != 1 {
			t.Errorf("a new %s collection has %d copies, want 1", kind, c.Copies)
		}
	}
	for kind, want := range map[collection.Kind]int{collection.Archive: 2, collection.Photos: 2, collection.Snapshot: 1} {
		if got := collection.SuggestedCopies(kind); got != want {
			t.Errorf("for %s, %d copies are suggested, want %d", kind, got, want)
		}
	}
}

func TestSettingsAreChecked(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	type (
		changes  = collection.Changes
		archive  = collection.ArchiveChanges
		snapshot = collection.SnapshotChanges
		photos   = collection.PhotoChanges
	)
	for _, kind := range []collection.Kind{collection.Archive, collection.Snapshot, collection.Photos} {
		l.create(string(kind), kind)
	}
	for _, c := range []struct {
		id, field string // "" when it is accepted
		set       changes
	}{
		{"archive", "", changes{Archive: &archive{ItemDepth: new(3), PackBelow: new(int64(0)), StartVolumeAt: new(int64(0))}}},
		{"archive", "", changes{Archive: &archive{}}},
		{"archive", "archive.item_depth", changes{Archive: &archive{ItemDepth: new(0)}}},
		{"archive", "archive.item_depth", changes{Archive: &archive{ItemDepth: new(4)}}},
		{"archive", "archive.pack_below_bytes", changes{Archive: &archive{PackBelow: new(int64(-1))}}},
		{"archive", "archive.pack_below_bytes", changes{Archive: &archive{PackBelow: new(int64(16<<20 + 1))}}},
		{"archive", "archive.pack_max_bytes", changes{Archive: &archive{PackMax: new(int64(0))}}},
		{"archive", "archive.pack_max_bytes", changes{Archive: &archive{PackMax: new(int64(4<<30 + 1))}}},
		{"archive", "archive.start_volume_at_bytes", changes{Archive: &archive{StartVolumeAt: new(int64(-1))}}},
		{"archive", "archive.keep_open_above_bytes", changes{Archive: &archive{KeepOpenAbove: new(int64(1e15))}}},
		{"archive", "snapshot", changes{Snapshot: &snapshot{}}},
		{"archive", "photos", changes{Photos: &photos{SaveGPS: new(false)}}},
		{"snapshot", "", changes{Snapshot: &snapshot{EveryMonths: new(6), Mode: new("full"), PreCommand: new("forgejo dump -f /tmp/x")}}},
		{"snapshot", "snapshot.every_months", changes{Snapshot: &snapshot{EveryMonths: new(2)}}},
		{"snapshot", "snapshot.mode", changes{Snapshot: &snapshot{Mode: new("all")}}},
		{"snapshot", "snapshot.pre_command", changes{Snapshot: &snapshot{PreCommand: new("a\nb")}}},
		{"snapshot", "", changes{Snapshot: &snapshot{ChainTapes: new(32)}}},
		{"snapshot", "", changes{Snapshot: &snapshot{ChainTapes: new(1)}}},
		{"snapshot", "snapshot.chain_tapes", changes{Snapshot: &snapshot{ChainTapes: new(0)}}},
		{"snapshot", "snapshot.chain_tapes", changes{Snapshot: &snapshot{ChainTapes: new(33)}}},
		{"snapshot", "snapshot.chain_tapes", changes{Snapshot: &snapshot{ChainTapes: new(-1)}}},
		{"archive", "snapshot", changes{Snapshot: &snapshot{ChainTapes: new(2)}}},
		{"photos", "snapshot", changes{Snapshot: &snapshot{ChainTapes: new(2)}}},
		{"snapshot", "archive", changes{Archive: &archive{FillGaps: new(true)}}},
		{"photos", "", changes{Archive: &archive{ItemDepth: new(2)}, Photos: &photos{PreviewPx: new(96), KeepLocal: new("none"), SaveGPS: new(true)}}},
		{"photos", "photos.preview_px", changes{Photos: &photos{PreviewPx: new(100)}}},
		{"photos", "photos.keep_local", changes{Photos: &photos{KeepLocal: new("2y")}}},
		{"photos", "copies", changes{Copies: new(0)}},
		{"photos", "copies", changes{Copies: new(4)}},
		{"photos", "state", changes{State: new(collection.State("paused"))}},
		{"photos", "kind", changes{Kind: new(collection.Kind(""))}},
		{"photos", "name", changes{Name: new(" ")}},
		{"photos", "name", changes{Name: new("a\nb")}},
		{"photos", "color", changes{Colour: new(label.Colour("pink"))}},
		{"photos", "color", changes{Colour: new(label.Colour(""))}},
		{"photos", "label_name", changes{LabelName: new(strings.Repeat("ę", 61))}},
		{"photos", "", changes{LabelName: new(strings.Repeat("ę", 60)), CopyPlaces: &[]string{}}},
		{"photos", "copy_places", changes{CopyPlaces: &[]string{"nowhere"}}},
	} {
		before := l.get(c.id)
		_, err := l.Update(t.Context(), c.id, before.Version, c.set)
		if c.field == "" {
			l.must(err)
			continue
		}
		f, ok := errors.AsType[*fault.Error](err)
		if !ok || f.Code != fault.BadRequest || f.Details["field"] != c.field {
			t.Errorf("%s: %v, want that %s is refused", c.id, err, c.field)
		}
		if after := l.get(c.id); after.Version != before.Version {
			t.Errorf("a refused %s made version %d", c.field, after.Version)
		}
	}
	if s := l.get("photos").Settings; *s.Photos != (collection.PhotoSettings{PreviewPx: 96, KeepLocal: "none", SaveGPS: true}) || s.Archive.ItemDepth != 2 {
		t.Errorf("the settings of photos are %+v and %+v", s.Photos, s.Archive)
	}
}

func TestUpdateNeedsTheCurrentVersion(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	l.create("Games", collection.Archive)
	l.published()
	c, err := l.Update(t.Context(), "games", 1, collection.Changes{Copies: new(2), Name: new("PlayStation")})
	if err != nil || c.Version != 2 || c.ID != "games" || c.Name != "PlayStation" || c.LabelName != "Games" {
		t.Fatalf("updated to %+v, %v", c, err)
	}
	_, err = l.Update(t.Context(), "games", 1, collection.Changes{Copies: new(3)})
	wantFault(t, err, fault.Conflict, "changed in the meantime")
	_, err = l.Update(t.Context(), "games", 0, collection.Changes{Copies: new(3)})
	wantFault(t, err, fault.BadRequest, "version")
	// The same again changes nothing.
	if c, err = l.Update(t.Context(), "games", 2, collection.Changes{Copies: new(2)}); err != nil || c.Version != 2 {
		t.Errorf("without a change: %+v, %v", c, err)
	}
	if got := l.published(); got != "games" {
		t.Errorf("events for %q, want one", got)
	}
}

// The shelf should show as many colours as there are.
func TestColour(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	all := label.Colours()
	for i := range len(all) + 2 {
		name := fmt.Sprint("c", i)
		if c := l.create(name, collection.Archive); c.Colour != all[i%len(all)] || l.get(name).Colour != c.Colour {
			t.Errorf("collection %d has the colour %s, want %s", i, c.Colour, all[i%len(all)])
		}
	}

	// The colour that only the deleted collection had is free again. Nobody else's
	// changes, not even with the kind.
	l.must(l.Delete(t.Context(), "c3"))
	kind := collection.Snapshot
	c, err := l.Update(t.Context(), "c4", 1, collection.Changes{Kind: &kind})
	if err != nil || c.Colour != all[4] {
		t.Errorf("another kind gave %+v, %v", c, err)
	}
	if c := l.create("new", collection.Archive); c.Colour != all[3] {
		t.Errorf("a new collection has the colour %s, want %s, which is free", c.Colour, all[3])
	}

	// The user may choose one that is taken, for a new collection too.
	if c, err = l.Update(t.Context(), "c4", 2, collection.Changes{Colour: &all[0]}); err != nil || c.Colour != all[0] || c.Version != 3 || l.get("c4").Colour != all[0] {
		t.Errorf("changed to %+v, %v", c, err)
	}
	if c, err = l.Create(t.Context(), collection.Changes{Name: new("Same"), Kind: &kind, Colour: &all[0]}, nil); err != nil || c.Colour != all[0] {
		t.Errorf("created %+v, %v", c, err)
	}
	_, err = l.Create(t.Context(), collection.Changes{Name: new("Pink"), Kind: &kind, Colour: new(label.Colour("pink"))}, nil)
	wantFault(t, err, fault.BadRequest, "must be one of magenta, blue, ")
}

// docs/product.md: a stopped collection counts for the colour of a new one, because its tapes
// stay on the shelf.
func TestAStoppedCollectionKeepsItsColour(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	all := label.Colours()
	l.create("Old", collection.Archive)
	if err := l.Stop(t.Context(), "old"); err != nil || l.get("old").State != collection.Stopped || l.get("old").Colour != all[0] {
		t.Fatalf("stopped: %+v, %v", l.get("old"), err)
	}
	for i := 1; i < len(all); i++ {
		if c := l.create(fmt.Sprint("New ", i), collection.Archive); c.Colour != all[i] {
			t.Errorf("new collection %d has the colour %s, want %s, which nobody has", i, c.Colour, all[i])
		}
	}
	// All are taken once now, so the first one comes again, the stopped one with it.
	if c := l.create("Again", collection.Archive); c.Colour != all[0] {
		t.Errorf("when all are taken, a new collection has %s, want %s", c.Colour, all[0])
	}
}

// Collections that are created at the same time do not get the same colour.
func TestColoursAtTheSameTime(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	all := label.Colours()
	kind := collection.Archive
	for _, err := range atOnce(len(all), func(i int) error {
		_, err := l.Create(t.Context(), collection.Changes{Name: new(fmt.Sprint("Name ", i)), Kind: &kind}, nil)
		return err
	}) {
		l.must(err)
	}
	collections, err := l.List(t.Context())
	l.must(err)
	for i, c := range collections { // the oldest first
		if c.Colour != all[i] {
			t.Errorf("collection %d has the colour %s, want %s", i, c.Colour, all[i])
		}
	}
}

// Of several changes of one version, only one is stored.
func TestUpdatesAtTheSameTime(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	l.create("Games", collection.Archive)
	errs := atOnce(10, func(i int) error {
		_, err := l.Update(t.Context(), "games", 1, collection.Changes{Name: new(fmt.Sprint("Name ", i))})
		return err
	})
	if n := failed(t, errs, fault.Conflict); n != 9 {
		t.Errorf("%d of 10 changes were refused", n)
	}
}

// atOnce calls do n times at the same time.
func atOnce(n int, do func(i int) error) []error {
	errs := make([]error, n)
	var wait sync.WaitGroup
	for i := range n {
		wait.Go(func() { errs[i] = do(i) })
	}
	wait.Wait()
	return errs
}

// failed counts the errors, which must all have a code.
func failed(t *testing.T, errs []error, code fault.Code) (n int) {
	t.Helper()
	for _, err := range errs {
		if err != nil {
			n++
			wantFault(t, err, code, "")
		}
	}
	return n
}

func TestKind(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	l.create("Games", collection.Archive)
	change := func(kind collection.Kind) (*collection.Collection, error) {
		return l.Update(t.Context(), "games", l.get("games").Version, collection.Changes{Kind: &kind, Copies: new(2)})
	}
	_, err := l.Update(t.Context(), "games", 1, collection.Changes{Archive: &collection.ArchiveChanges{ItemDepth: new(3)}})
	l.must(err)
	c, err := change(collection.Photos)
	if err != nil || c.Settings.Archive.ItemDepth != 3 || c.Settings.Photos == nil {
		t.Errorf("archive became %+v, %v; photos has the same settings and more", c, err)
	}
	if c, err = change(collection.Snapshot); err != nil || c.Settings.Archive != nil || c.Settings.Photos != nil || c.Settings.Snapshot.EveryMonths != 3 {
		t.Errorf("photos became %+v, %v", c, err)
	}

	end := l.job("games", false)
	_, err = change(collection.Archive)
	wantFault(t, err, fault.Conflict, "Job #1 for Games")
	if _, err = change(collection.Snapshot); err != nil {
		t.Errorf("the kind that it has already: %v", err)
	}
	end()

	// From the first file on a tape on, and whatever happens to it.
	l.scan("games", "a", "b")
	refused := func(when string) {
		t.Helper()
		before := l.get("games")
		_, err := change(collection.Archive)
		wantFault(t, err, fault.KindImmutable, "Games")
		if after := l.get("games"); after.Version != before.Version || after.Kind != collection.Snapshot {
			t.Errorf("%s: changed to %+v", when, after)
		}
		wantFault(t, l.Delete(t.Context(), "games"), fault.Conflict, "Stop it instead")
	}
	entry := l.write("games", "a")
	refused("written, but not read back")
	l.must(l.catalog.Verified(t.Context(), []int64{entry}, catalogtest.Now))
	refused("on tape")
	l.must(l.store.WriteTx(t.Context(), func(q *gen.Queries) error { return catalog.In(t.Context(), q).SetReadable(l.tape, false) }))
	refused("on a lost tape")
	_, err = l.catalog.RecordScan(t.Context(), catalog.Batch{Scan: 1, Collection: l.number("games"), Gone: []int64{1}})
	l.must(err)
	refused("on a lost tape and gone from the NAS")

	// An empty tape has the name of the collection, and what its kind needs.
	l.must(l.catalog.Forget(t.Context(), []int64{entry}))
	refused("with an empty tape")
}

func TestDelete(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "games", "other")
	l.create("Games", collection.Archive, "games")
	l.create("Other", collection.Archive, "other")
	l.scan("games", "games")
	l.scan("other", "other")
	end := l.job("games", false)
	wantFault(t, l.Delete(t.Context(), "games"), fault.Conflict, "Job #1 for Games")
	end()
	l.published()
	l.must(l.Delete(t.Context(), "games"))
	if got := l.published(); got != "games" {
		t.Errorf("events for %q", got)
	}
	_, err := l.Get(t.Context(), "games")
	wantFault(t, err, fault.NotFound, "games")
	wantFault(t, l.Delete(t.Context(), "games"), fault.NotFound, "games")
	if all, err := l.List(t.Context()); err != nil || len(all) != 1 || all[0].Statistics.Files != 1 {
		t.Errorf("the list is %+v, %v", all, err)
	}
	// The folder is free again.
	if _, err := l.add("other", "games", true); err != nil {
		t.Error(err)
	}
}

func TestStopLeavesTapesAndJobs(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "games")
	l.create("Games", collection.Archive, "games")
	l.scan("games", "games")
	l.write("games", "games")
	l.job("games", true)
	l.published()
	before := l.get("games")
	for range 2 { // the second time nothing changes
		l.must(l.Stop(t.Context(), "games"))
	}
	c := l.get("games")
	if c.State != collection.Stopped || c.Version != 2 || len(c.Folders) != 1 || c.Statistics != before.Statistics {
		t.Errorf("stopped: %+v", c)
	}
	if got := l.published(); got != "games" {
		t.Errorf("events for %q", got)
	}
	jobs, err := l.store.Read().ListUnfinishedJobs(t.Context())
	if err != nil || len(jobs) != 1 || jobs[0].State != "running" {
		t.Errorf("the jobs are %+v, %v", jobs, err)
	}
	if c, err = l.Update(t.Context(), "games", 2, collection.Changes{State: new(collection.Active)}); err != nil || c.State != collection.Active {
		t.Errorf("started again: %+v, %v", c, err)
	}
}

func TestIDs(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	for _, c := range [][2]string{
		{"Zdjęcia 2010–2021", "zdjecia-2010-2021"},
		{"Żółw / Łódź", "zolw-lodz"},
		{"Cafe\u0301 Straße", "cafe-strasse"}, // the accent is a character of its own
		{"Mum’s photos", "mums-photos"},
		{"PS5 ゲーム", "ps5"},
		{"Фото", "collection"},
		{"***", "collection-2"},
		{"preview", "preview-2"},
		{"Games", "games"},
		{"GAMES!", "games-2"},
		{"Games 2", "games-2-2"},
		{"Games?", "games-3"},
		{strings.Repeat("ab ", 40), strings.Repeat("ab-", 19) + "ab"},
	} {
		if got := l.create(c[0], collection.Archive).ID; got != c[1] {
			t.Errorf("%q got the id %q, want %q", c[0], got, c[1])
		}
	}
	errs := atOnce(10, func(i int) error {
		_, err := l.Create(t.Context(), collection.Changes{Name: new("Same" + strings.Repeat("!", i)), Kind: new(collection.Photos)}, nil)
		return err
	})
	l.must(errors.Join(errs...))
	l.get("same-10")
}

// No operation may write below the storage directory. Every one works while the
// directories are read-only, and leaves all files as they were.
func TestTheStorageStaysAsItIs(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "games/retro", "games/new", "movies")
	var dirs []string
	l.must(filepath.WalkDir(l.storage, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			dirs = append(dirs, path)
		}
		return err
	}))
	for _, dir := range dirs {
		l.must(os.Chmod(dir, 0o555))
	}
	t.Cleanup(func() {
		for _, dir := range dirs {
			l.must(os.Chmod(dir, 0o755)) // so that the test can delete them
		}
	})
	before := storagetest.Take(t, l.storage)

	l.create("Games", collection.Archive, "games")
	l.scan("games", "games/retro", "games/new")
	l.create("Retro", collection.Archive, "games/retro")
	l.scan("retro", "games/retro")
	movies, err := l.add("retro", "movies", true)
	l.must(err)
	l.must(l.RemoveFolder(t.Context(), "retro", movies.ID))
	_, err = l.SetExclusions(t.Context(), []string{l.path("movies"), l.path("games/new")})
	l.must(err)
	_, err = l.Update(t.Context(), "retro", 1, collection.Changes{Kind: new(collection.Photos)})
	l.must(err)
	l.must(l.Stop(t.Context(), "games"))
	l.must(l.Delete(t.Context(), "retro"))
	l.must(l.Delete(t.Context(), "games"))

	storagetest.Same(t, l.storage, before)
}
