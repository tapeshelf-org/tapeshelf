package ontape

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/backup"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/filemeta"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/pack"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/pipeline"
	"github.com/tapeshelf-org/tapeshelf/internal/settings"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// noon is when everything on the NAS was changed the first time.
var noon = time.Date(2021, 3, 4, 12, 0, 0, 0, time.UTC)

// household is a NAS with one collection, a catalog and tapes. It does what a write job
// does, step by step.
type household struct {
	*testing.T
	store      *store.Store
	catalog    *catalog.Catalog
	library    *library.Library
	settings   *settings.Service
	shelf      *fake.Shelf
	writer     *Writer
	dir        string // of the NAS
	collection int64
	scans      int
	files      map[string]string // on the NAS
	times      map[string]time.Time
	seen       map[string]catalog.Seen // what a scan sees of them, if it is in here
	keep       filemeta.Keep
	kind       string // of the collection
	chainTapes int    // that a chain may have
}

func newHousehold(t *testing.T) *household { t.Helper(); return newHouseholdOf(t, "archive") }

func newHouseholdOf(t *testing.T, kind string) *household {
	t.Helper()
	h := &household{T: t, kind: kind, store: storetest.New(t), dir: t.TempDir(), files: map[string]string{}, times: map[string]time.Time{}}
	h.catalog = catalog.New(h.store)
	cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + t.TempDir()})
	h.ok(err)
	h.settings, err = settings.Open(t.Context(), cfg, h.store)
	h.ok(err)
	bus := events.New()
	h.library = library.New(h.store, bus, h.settings)
	backups, err := backup.Open(t.Context(), backup.Config{Log: slog.New(slog.DiscardHandler), Store: h.store, Bus: bus, DataDir: cfg.DataDir.Value})
	h.ok(err)
	h.writer = &Writer{Catalog: h.catalog, Backups: backups, TempDir: t.TempDir(), Program: "tapeshelf test"}
	h.writer.Keep = func(context.Context) (filemeta.Keep, error) { return h.keep, nil }
	h.shelf, err = fake.Open(t.TempDir())
	h.ok(err)
	h.collection, err = h.catalog.AddCollection(t.Context(), catalog.Collection{
		Slug: "games", Name: "PS1 & PS2 <games>", Kind: kind, LabelName: "Games", CreatedAt: noon,
	})
	h.ok(err)
	return h
}

func (h *household) ok(err error) {
	if err != nil {
		h.Helper()
		h.Fatal(err)
	}
}

// scan makes files the content of the NAS. "" deletes a file, and empty makes one that is
// empty. The item of a file is the folder that it is in, or at the top the file itself.
func (h *household) scan(changes map[string]string) {
	h.Helper()
	h.scans++
	scan, err := h.catalog.StartScan(h.Context(), noon)
	h.ok(err)
	batch := catalog.Batch{Scan: scan, Collection: h.collection}
	for path, text := range changes {
		if text == "" {
			batch.Gone = append(batch.Gone, h.file(path).ID)
			delete(h.files, path)
			continue
		}
		text = strings.TrimPrefix(text, empty)
		h.files[path], h.times[path] = text, noon.Add(time.Duration(h.scans)*time.Hour+time.Duration(len(path))*time.Second)
		item := path
		if dir := filepath.Dir(path); dir != "." {
			item = dir
		}
		hash := catalog.SHA256(sha256.Sum256([]byte(text)))
		batch.Found = append(batch.Found, catalog.Found{
			Path: path, Item: item, Size: int64(len(text)), ModTime: h.times[path], SHA256: &hash, Seen: h.seen[path],
		})
		h.ok(os.WriteFile(h.onNAS(path), []byte(text), 0o600))
	}
	_, err = h.catalog.RecordScan(h.Context(), batch)
	h.ok(err)
	h.ok(h.catalog.FinishScan(h.Context(), scan, noon, nil))
}

const empty = "\x00"

// onNAS is where the content is. The name is not the real one, because not every disk on
// which the tests run takes every name.
func (h *household) onNAS(path string) string {
	return filepath.Join(h.dir, fmt.Sprintf("%x", sha256.Sum256([]byte(path))))
}

func (h *household) file(path string) catalog.File {
	h.Helper()
	dir := filepath.Dir(path)
	if dir == "." {
		dir = ""
	}
	folder, err := h.catalog.Folder(h.Context(), h.collection, dir)
	h.ok(err)
	page, err := h.catalog.Files(h.Context(), folder.ID, paging.Request{Limit: 1000})
	h.ok(err)
	i := slices.IndexFunc(page.Items, func(f catalog.File) bool { return f.Path == path })
	if i < 0 {
		h.Fatalf("there is no file %q", path)
	}
	return page.Items[i]
}

// written is a tape that is in a drive.
type written struct {
	h      *household
	tape   *fake.Tape
	drive  *fake.Drive
	volume tape.Volume
	made   library.Tape
	names  *Names
	// what is not in the catalog yet
	entries []catalog.Written
	at      []string
	ids     map[string]int64 // what the catalog has, by name
	// want is what each of its snapshots has, and unfinished what the job knows about another one.
	want       []map[string]string
	unfinished bool
}

var capacity int64 = 20e6

func (h *household) newTape() *written { h.Helper(); return h.tapeAfter(nil) }

// tapeAfter is a new tape that goes on with the chain of another one, or begins one.
func (h *household) tapeAfter(first *written) *written {
	h.Helper()
	w := &written{h: h, ids: map[string]int64{}}
	var err error
	job := int64(len(h.shelf.Tapes()) + 1)
	w.tape, err = h.shelf.AddTape(fake.TapeOptions{Generation: 5, Capacity: capacity})
	h.ok(err)
	w.drive, err = h.shelf.AddDrive(fake.DriveOptions{Serial: fmt.Sprint("HU", job), Generation: 5, Speed: fake.Instant})
	h.ok(err)
	h.ok(errors.Join(w.drive.Insert(w.tape), w.drive.Load(h.Context())))
	status, err := w.drive.Status(h.Context())
	h.ok(err)
	h.ok(h.library.Change(h.Context(), func(t *library.Tx) error {
		if _, err := t.Reserve(job, library.Target{Collection: "games", Copy: 1}); err != nil {
			return err
		}
		w.made, err = t.Begin(job, *status.Tape)
		return err
	}))
	h.ok(w.drive.Format(h.Context(), tape.FormatOptions{Name: w.made.Name, Barcode: w.made.Barcode}))
	w.mount()
	h.ok(h.library.Change(h.Context(), func(t *library.Tx) (err error) {
		var chain int64
		if first != nil {
			chain = first.made.Row
		}
		w.made, err = t.FormattedAfter(job, w.volume.Info(), tape.Usage{Capacity: capacity, Free: capacity}, chain)
		return err
	}))
	return w
}

func (w *written) mount() {
	w.h.Helper()
	var err error
	w.volume, err = w.drive.Mount(w.h.Context(), tape.ReadWrite)
	w.h.ok(err)
	w.names, err = NamesAfter(w.h.Context(), w.volume)
	w.h.ok(err)
}

func (w *written) remount() {
	w.h.Helper()
	w.h.ok(w.volume.Unmount())
	w.mount()
}

func (w *written) put(name string, at time.Time, content []byte) {
	w.h.Helper()
	out, err := w.volume.Create(w.h.Context(), name, at)
	w.h.ok(err)
	_, err = out.Write(content)
	w.h.ok(errors.Join(err, out.Close()))
}

func (w *written) content(path string) catalog.WrittenContent {
	w.h.Helper()
	return catalog.WrittenContent{
		File: w.h.file(path).ID, Size: int64(len(w.h.files[path])), ModTime: w.h.times[path], SHA256: sha256.Sum256([]byte(w.h.files[path])),
	}
}

// add writes whole files.
func (w *written) add(paths ...string) {
	w.h.Helper()
	for _, path := range paths {
		c, name := w.content(path), w.names.File(path)
		w.put(name, c.ModTime, []byte(w.h.files[path]))
		w.entries, w.at = append(w.entries, catalog.Written{Size: c.Size, Name: catalog.NameOnTape(name, path), Content: &c}), append(w.at, name)
	}
}

// part writes a part of a file.
func (w *written) part(path string, from, to int) {
	w.h.Helper()
	c, name := w.content(path), w.names.Part(path, int64(from))
	w.put(name, c.ModTime, []byte(w.h.files[path][from:to]))
	hash := catalog.SHA256(sha256.Sum256([]byte(w.h.files[path][from:to])))
	w.entries = append(w.entries, catalog.Written{Size: int64(to - from), Name: catalog.NameOnTape(name, path), PartOffset: int64(from), PartSHA256: &hash, Content: &c})
	w.at = append(w.at, name)
}

// pack writes files into one tar file in the folder of the first one.
func (w *written) pack(paths ...string) {
	w.h.Helper()
	var all []pack.Member
	for _, path := range paths {
		f := w.h.file(path)
		all = append(all, pack.Member{Name: path, Size: f.Size, Source: pipeline.Disk{Path: w.h.onNAS(path)}, Owner: f.Owner, Attributes: f.Attributes})
		w.h.ok(os.Chtimes(w.h.onNAS(path), noon, w.h.times[path]))
	}
	p, err := pack.New(all)
	w.h.ok(err)
	source, err := p.Open()
	w.h.ok(err)
	content, err := io.ReadAll(source)
	w.h.ok(errors.Join(err, source.Check(), source.Close()))
	var members []catalog.PackMember
	for _, r := range p.Results(pipeline.Result{}) {
		w.h.ok(r.Err)
		members = append(members, catalog.PackMember{WrittenContent: w.content(r.Name), Offset: r.Offset})
	}
	name := w.names.Pack(filepath.Dir(paths[0]))
	w.put(name, noon, content)
	item := w.h.file(paths[0]).Item
	w.entries = append(w.entries, catalog.Written{Size: int64(len(content)), Name: catalog.NameOnTape(name, ""), Pack: &catalog.WrittenPack{Item: item, Members: members}})
	w.at = append(w.at, name)
}

// record syncs the tape and tells the catalog what is on it.
func (w *written) record() {
	w.h.Helper()
	w.h.ok(w.volume.Sync())
	for i, name := range w.at {
		f, err := w.volume.Stat(name)
		w.h.ok(err)
		w.entries[i].Partition, w.entries[i].Block = f.Position.Partition, f.Position.Block
	}
	ids, err := w.h.catalog.RecordWritten(w.h.Context(), w.made.Row, 1, noon.AddDate(1, 0, 0), w.entries)
	w.h.ok(err)
	w.h.ok(w.h.catalog.Verified(w.h.Context(), ids, noon.AddDate(1, 0, 1)))
	for i, name := range w.at {
		w.ids[name] = ids[i]
	}
	w.entries, w.at = nil, nil
}

func (w *written) describe(ctx context.Context, v tape.Volume) (Info, error) {
	c := Collection{ID: "games", Name: "PS1 & PS2 <games>", Kind: w.h.kind}
	if w.h.kind == "snapshot" {
		return w.h.writer.WriteInChain(ctx, v, w.made, c, ChainState{MayTake: w.h.chainTapes, Unfinished: w.unfinished})
	}
	return w.h.writer.Write(ctx, v, w.made, c)
}

// finish records and describes the tape, and mounts it again.
func (w *written) finish() Info {
	w.h.Helper()
	w.record()
	info, err := w.describe(w.h.Context(), w.volume)
	w.h.ok(err)
	w.remount()
	return info
}

// lines reads the manifest.
func (w *written) lines() []Line {
	w.h.Helper()
	f, err := Open(w.h.Context(), w.volume)
	w.h.ok(err)
	w.h.ok(f.Check(w.h.Context()))
	var lines []Line
	w.h.ok(f.Manifest(w.h.Context(), func(l Line) error { lines = append(lines, l); return nil }))
	return lines
}
