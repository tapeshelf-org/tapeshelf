package e2e

import (
	"crypto/sha256"
	"errors"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/ontape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/pack"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/pipeline"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

// archive writes tapes by hand, in place of a job, to test checkTapes. A test can
// change what is on the tape or in the catalog before end.
type archive struct {
	s       *scenario
	job     int64
	tape    *fake.Tape
	drive   *fake.Drive
	volume  tape.Volume
	row     int64
	entries []catalog.Written
	names   []string // of entries, on the tape
}

// beginTape makes the next volume of a collection, as the registry wants it.
func (s *scenario) beginTape(collection string) *archive {
	s.t.Helper()
	a := &archive{s: s, tape: s.blank()}
	a.job = int64(len(s.shelf.Tapes()))
	var err error
	// The application does not see this drive.
	a.drive, err = s.shelf.AddDrive(fake.DriveOptions{Serial: "HAND-" + a.tape.ID(), Generation: s.generation, Speed: fake.Instant})
	s.must(err)
	ctx := s.t.Context()
	s.must(errors.Join(a.drive.Insert(a.tape), a.drive.Load(ctx)))
	status, err := a.drive.Status(ctx)
	s.must(err)
	var made library.Tape
	s.must(s.library().Change(ctx, func(t *library.Tx) (err error) {
		if _, err = t.Reserve(a.job, library.Target{Collection: collection, Copy: 1}); err == nil {
			made, err = t.Begin(a.job, *status.Tape)
		}
		return err
	}))
	s.must(a.drive.Format(ctx, tape.FormatOptions{Name: made.Name, Barcode: made.Barcode}))
	a.volume, err = a.drive.Mount(ctx, tape.ReadWrite)
	s.must(err)
	s.must(s.library().Change(ctx, func(t *library.Tx) (err error) {
		made, err = t.Formatted(a.job, a.volume.Info(), tape.Usage{Capacity: tapeSize, Free: tapeSize})
		return err
	}))
	a.row = made.Row
	return a
}

// put writes a file that the catalog knows nothing about.
func (a *archive) put(name string, content []byte) {
	a.s.t.Helper()
	w, err := a.volume.Create(a.s.t.Context(), name, time.Time{})
	a.s.must(err)
	_, err = w.Write(content)
	a.s.must(errors.Join(err, w.Close()))
}

// content returns what the catalog has to say about a file of the first collection,
// and what the NAS has.
func (a *archive) content(path string) (catalog.WrittenContent, []byte) {
	a.s.t.Helper()
	c, ctx := catalog.New(a.s.process.store), a.s.t.Context()
	root, err := c.Folder(ctx, 1, "")
	a.s.must(err)
	files := catalogtest.All(a.s.t, 1000, func(p paging.Request) (paging.Page[catalog.File], error) { return c.PresentFiles(ctx, root.ID, p) })
	i := slices.IndexFunc(files, func(f catalog.File) bool { return f.Path == path })
	if i < 0 {
		a.s.t.Fatalf("the catalog does not have the file %s", path)
	}
	f, content := files[i], a.s.nas.read(path)
	return catalog.WrittenContent{File: f.ID, Size: f.Size, ModTime: f.ModTime, SHA256: sha256.Sum256(content)}, content
}

// file writes a whole file.
func (a *archive) file(path string) {
	a.s.t.Helper()
	meta, content := a.content(path)
	a.put(path, content)
	a.names = append(a.names, path)
	a.entries = append(a.entries, catalog.Written{Size: meta.Size, Content: &meta})
}

// part writes the bytes of a file from one offset to another.
func (a *archive) part(path string, from, to int64) {
	a.s.t.Helper()
	meta, content := a.content(path)
	names, err := ontape.NamesAfter(a.s.t.Context(), a.volume)
	a.s.must(err)
	name := names.Part(path, from)
	a.put(name, content[from:to])
	a.names = append(a.names, name)
	a.entries = append(a.entries, catalog.Written{Size: to - from, PartOffset: from, PartSHA256: new(catalog.SHA256(sha256.Sum256(content[from:to]))), Content: &meta})
}

// pack writes files into one tar file. The catalog does not get to know those whose
// path begins with "+".
func (a *archive) pack(name string, paths ...string) {
	a.s.t.Helper()
	var all []pack.Member
	for _, path := range paths {
		path = strings.TrimPrefix(path, "+")
		meta, _ := a.content(path)
		all = append(all, pack.Member{Name: path, Size: meta.Size, Source: pipeline.Disk{Path: a.s.nas.path(path)}})
	}
	p, err := pack.New(all)
	a.s.must(err)
	source, err := p.Open()
	a.s.must(err)
	content, err := io.ReadAll(source)
	a.s.must(errors.Join(err, source.Check(), source.Close()))
	var members []catalog.PackMember
	for i, r := range p.Results(pipeline.Result{}) {
		a.s.must(r.Err)
		if meta, _ := a.content(r.Name); !strings.HasPrefix(paths[i], "+") {
			meta.SHA256 = r.SHA256
			members = append(members, catalog.PackMember{WrittenContent: meta, Offset: r.Offset})
		}
	}
	a.put(name, content)
	a.names = append(a.names, name)
	var item int64
	a.s.must(a.s.process.store.ReadTx(a.s.t.Context(), func(q *gen.Queries) error {
		f, err := q.GetFile(a.s.t.Context(), members[0].File)
		if err == nil && f.File.ItemID != nil {
			item = *f.File.ItemID // the scan has put the file into it
		}
		return err
	}))
	a.entries = append(a.entries, catalog.Written{Size: int64(len(content)), Pack: &catalog.WrittenPack{Item: item, Members: members}})
}

// remove takes a file from the tape again. The catalog gets it all the same.
func (a *archive) remove(name string) {
	a.s.t.Helper()
	i := slices.Index(a.names, name)
	a.place(i)
	a.names[i] = ""
	a.s.must(a.volume.Remove(name))
}

// rename gives a file another name on the tape.
func (a *archive) rename(from, to string) {
	a.s.t.Helper()
	a.s.must(a.volume.Remove(from))
	_, content := a.content(from)
	a.put(to, content)
	a.names[slices.Index(a.names, from)] = to
}

// place looks up where an entry is on the tape, which is certain only after a sync.
func (a *archive) place(i int) {
	a.s.t.Helper()
	if a.names[i] == "" {
		return // it was removed
	}
	a.s.must(a.volume.Sync())
	f, err := a.volume.Stat(a.names[i])
	a.s.must(err)
	a.entries[i].Partition, a.entries[i].Block = f.Position.Partition, f.Position.Block
}

// end syncs the tape and records everything in the catalog.
func (a *archive) end() {
	a.s.t.Helper()
	for i := range a.names {
		a.place(i)
	}
	a.s.must(errors.Join(a.volume.Unmount(), a.drive.Eject(), a.drive.TakeOut()))
	c, ctx := catalog.New(a.s.process.store), a.s.t.Context()
	ids, err := c.RecordWritten(ctx, a.row, a.job, time.Now(), a.entries)
	a.s.must(err)
	a.s.must(c.Verified(ctx, ids, time.Now()))
}
