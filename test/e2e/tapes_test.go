package e2e

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/ontape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/pack"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/settings"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

// checkTapes compares every tape that tapeshelf has made with the catalog, file by
// file, and fails the test for each difference. It reads the tapes as they are after
// the last sync, with their damage, and needs no drive.
//
//   - Every file that the catalog has on a tape is there, at that place and with the
//     right SHA-256. That includes files in packs, also their names there, files that nobody has read back
//     yet, and those of which each tape has a part.
//   - Nothing else is on the tape or in a pack, except /_tapeshelf/.
//
// So call it when no job is in the middle of a write: between a sync and the
// transaction after it, the tape is ahead. It also fails if there is no tape to
// compare.
func (s *scenario) checkTapes() {
	s.t.Helper()
	for _, difference := range s.differences() {
		s.t.Error(difference)
	}
}

func (s *scenario) library() *library.Library {
	s.t.Helper()
	p := s.process
	current, err := settings.Open(s.t.Context(), p.config, p.store)
	s.must(err)
	return library.New(p.store, events.New(), current)
}

func (s *scenario) differences() []string {
	s.t.Helper()
	known, err := s.library().Tapes(s.t.Context())
	s.must(err)
	c := comparison{s: s, catalog: catalog.New(s.process.store), tapes: map[int64]*fake.Tape{}, whole: map[joined]string{}}
	for _, k := range known {
		for _, t := range s.shelf.Tapes() {
			if t.State().Volume.UUID == k.UUID {
				c.tapes[k.Row] = t
			}
		}
	}
	for _, k := range known {
		switch {
		case c.tapes[k.Row] != nil:
			c.compare(k, c.tapes[k.Row])
		case k.Condition == library.OK:
			c.add("%s is in the library, but no tape on the shelf has its volume", k.ID)
		}
	}
	if len(known) == 0 {
		c.add("tapeshelf has made no tape, so there is nothing to compare")
	}
	return c.found
}

// comparison collects the differences between the catalog and the tapes.
type comparison struct {
	s       *scenario
	catalog *catalog.Catalog
	tapes   map[int64]*fake.Tape // by their number in the catalog
	found   []string
	// whole has what join has put together, because each of fifty parts asks for it.
	whole map[joined]string
}

// joined says which version of a file it is, and from which tape most parts come.
type joined struct{ tape, file, n int64 }

func (c *comparison) add(format string, args ...any) {
	c.found = append(c.found, fmt.Sprintf(format, args...))
}

func (c *comparison) compare(known library.Tape, t *fake.Tape) {
	files, err := t.Files()
	c.s.must(err)
	entries := catalogtest.All(c.s.t, 1000, func(p paging.Request) (paging.Page[catalog.TapeEntry], error) {
		return c.catalog.TapeEntries(c.s.t.Context(), known.Row, p)
	})
	seen := map[string]bool{}
	for len(entries) > 0 {
		// The files of a pack follow each other, and share its place.
		first := entries[0]
		end := slices.IndexFunc(entries, func(e catalog.TapeEntry) bool { return e.Location.TapeFile != first.Location.TapeFile })
		if end < 0 {
			end = len(entries)
		}
		written := entries[:end]
		entries = entries[end:]

		what := fmt.Sprintf("%s: %q", known.ID, first.File.Path)
		if first.Location.Pack != 0 {
			what = fmt.Sprintf("%s: the pack with %q", known.ID, first.File.Path)
		}
		i := slices.IndexFunc(files, func(f tape.File) bool { return isAt(f, first) })
		switch {
		case i < 0:
			c.add("%s is missing: no file begins in block %d of partition %q", what, first.Location.Block, first.Location.Partition)
			continue
		case seen[files[i].Path]:
			c.add("%s is in the catalog twice, as the file %q", what, files[i].Path)
			continue
		}
		seen[files[i].Path] = true
		// The catalog has the size of each file in a pack, not that of the pack.
		if first.Location.Pack == 0 && files[i].Size != first.Location.Size {
			c.add("%s is the file %q with %d bytes, and the catalog says %d", what, files[i].Path, files[i].Size, first.Location.Size)
			continue
		}
		content, err := t.ReadFile(files[i].Path)
		switch {
		case err != nil:
			c.add("%s cannot be read: %v", what, err)
		case first.Location.Pack != 0:
			c.comparePack(what, files[i].Path, content, written)
		default:
			c.compareFile(what, files[i].Path, content, first)
		}
	}
	for _, f := range files {
		if !seen[f.Path] && !ontape.Own(f.Path) {
			c.add("%s: the catalog does not know the file %q in block %d", known.ID, f.Path, f.Position.Block)
		}
	}
}

// isAt says whether a file on a tape is the one that the catalog means. An empty file
// has no place, only a name.
func isAt(f tape.File, e catalog.TapeEntry) bool {
	if e.Location.Partition == "" {
		return f.Size == 0 && ontape.Original(f.Path) == e.File.Path
	}
	return f.Position == tape.Position{Partition: e.Location.Partition, Block: e.Location.Block}
}

func versionOf(e catalog.TapeEntry) catalog.Version {
	for _, v := range e.File.Versions {
		if v.N == e.N {
			return v
		}
	}
	return catalog.Version{}
}

// differs says what is wrong with the content of a version, or "".
func differs(content []byte, v catalog.Version) string {
	switch {
	case v.SHA256 == nil:
		return "has no SHA-256 in the catalog"
	case int64(len(content)) != v.Size:
		return fmt.Sprintf("has %d bytes, and the catalog says %d", len(content), v.Size)
	case sha256.Sum256(content) != *v.SHA256:
		return "has other contents than the catalog says"
	}
	return ""
}

func (c *comparison) compareFile(what, name string, content []byte, e catalog.TapeEntry) {
	v := versionOf(e)
	if e.Location.PartOffset != 0 || e.Location.Size != v.Size {
		if hash := e.Location.PartSHA256; hash == nil || sha256.Sum256(content) != *hash {
			c.add("%s is a part with other contents than the catalog says", what)
		}
		key := joined{e.Location.Tape, e.File.ID, e.N}
		problem, known := c.whole[key]
		if !known {
			if whole, err := c.join(e.Location.Tape, v); err != nil {
				problem = fmt.Sprintf("is a part of a file, %v", err)
			} else {
				problem = differs(whole, v)
			}
			c.whole[key] = problem
		}
		if problem != "" {
			c.add("%s %s", what, problem)
		}
		return
	}
	if ontape.Original(name) != e.File.Path {
		c.add("%s has the name %q on the tape", what, name)
	}
	if problem := differs(content, v); problem != "" {
		c.add("%s %s", what, problem)
	}
}

// join puts the parts of a version together. Where several tapes have a part, it
// takes the one on the tape with that number.
func (c *comparison) join(prefer int64, v catalog.Version) ([]byte, error) {
	var whole []byte
	for at := int64(0); at < v.Size; at = int64(len(whole)) {
		var part *catalog.Location
		for _, l := range v.Locations {
			fits := l.Pack == 0 && l.PartOffset <= at && at < l.PartOffset+l.Size && c.tapes[l.Tape] != nil
			if fits && (part == nil || l.Tape == prefer) {
				part = &l
			}
		}
		if part == nil {
			return nil, fmt.Errorf("and no tape has what follows after %d bytes", at)
		}
		t := c.tapes[part.Tape]
		files, err := t.Files()
		if err != nil {
			return nil, err
		}
		i := slices.IndexFunc(files, func(f tape.File) bool {
			return f.Size == part.Size && f.Position == tape.Position{Partition: part.Partition, Block: part.Block}
		})
		if i < 0 {
			return nil, fmt.Errorf("and the part from %d on is missing on its tape", part.PartOffset)
		}
		content, err := t.ReadFile(files[i].Path)
		if err != nil {
			return nil, fmt.Errorf("and the part from %d on cannot be read: %w", part.PartOffset, err)
		}
		whole = append(whole, content[at-part.PartOffset:]...)
	}
	return whole, nil
}

// comparePack reads the files that the catalog has in a pack as the restore does, and
// then looks with another program whether there are more.
func (c *comparison) comparePack(what, name string, content []byte, members []catalog.TapeEntry) {
	var entries []pack.Entry
	for _, e := range members {
		v := versionOf(e)
		if v.SHA256 == nil {
			c.add("%s: %q has no SHA-256 in the catalog", what, e.File.Path)
			continue
		}
		entries = append(entries, pack.Entry{Name: e.File.Path, Offset: e.Location.Offset, Size: v.Size, SHA256: *v.SHA256})
	}
	known := map[int64]bool{}
	c.s.must(pack.Read(c.s.t.Context(), onePack(content), name, entries, nil, func(e pack.Entry, err error) error {
		known[e.Offset] = true
		if err != nil {
			c.add("%s: %v", what, err)
		}
		return nil
	}))

	source := bytes.NewReader(content)
	for r := tar.NewReader(source); ; {
		header, err := r.Next()
		if errors.Is(err, io.EOF) {
			return
		}
		if err != nil {
			c.add("%s is not a tar file: %v", what, err)
			return
		}
		if offset := int64(len(content) - source.Len()); !known[offset] {
			c.add("%s has the file %q at the offset %d, which the catalog does not know", what, header.Name, offset)
		}
	}
}

// onePack is a volume with a single file.
type onePack []byte

func (p onePack) Stat(name string) (tape.File, error) {
	return tape.File{Path: name, Size: int64(len(p))}, nil
}

func (p onePack) Open(_ context.Context, _ string, offset, length int64) (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader(p[offset : offset+length])), nil
}
