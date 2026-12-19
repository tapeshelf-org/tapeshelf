package e2e

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/settings"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

// ownFolder is what tapeshelf writes about itself. The catalog does not have it.
const ownFolder = "_tapeshelf/"

// checkTapes compares every tape that tapeshelf has made with the catalog, file by
// file, and fails the test for each difference. It reads the tapes as they are after
// the last sync, with their damage, and needs no drive.
//
//   - Every file that the catalog has on a tape is there, at that place and with the
//     right SHA-256. That includes files in packs, files that nobody has read back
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
	c := comparison{s: s, catalog: catalog.New(s.process.store), tapes: map[int64]*fake.Tape{}}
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
}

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
			c.comparePack(what, content, written)
		default:
			c.compareFile(what, files[i].Path, content, first)
		}
	}
	for _, f := range files {
		if !seen[f.Path] && !strings.HasPrefix(f.Path, ownFolder) {
			c.add("%s: the catalog does not know the file %q in block %d", known.ID, f.Path, f.Position.Block)
		}
	}
}

// isAt says whether a file on a tape is the one that the catalog means. An empty file
// has no place, only a name.
func isAt(f tape.File, e catalog.TapeEntry) bool {
	if e.Location.Partition == "" {
		return f.Size == 0 && f.Path == nameOnTape(e)
	}
	return f.Position == tape.Position{Partition: e.Location.Partition, Block: e.Location.Block}
}

// nameOnTape is the name of a whole file that is not in a pack. The task of the
// format on tape, tapeshelf-89u.4, decides it. Until then, it is the path below the
// storage folder.
func nameOnTape(e catalog.TapeEntry) string { return e.File.Path }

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
		var err error
		if content, err = c.join(e.Location.Tape, v); err != nil {
			c.add("%s is a part of a file, %v", what, err)
			return
		}
	} else if name != nameOnTape(e) {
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

func (c *comparison) comparePack(what string, content []byte, members []catalog.TapeEntry) {
	inPack, err := readPack(content)
	if err != nil {
		c.add("%s cannot be read: %v", what, err)
		return
	}
	for _, e := range members {
		member, ok := inPack[e.Location.Offset]
		if !ok {
			c.add("%s has no file at the offset %d, where the catalog has %q", what, e.Location.Offset, e.File.Path)
			continue
		}
		delete(inPack, e.Location.Offset)
		if problem := differs(member.content, versionOf(e)); problem != "" {
			c.add("%s: %q %s", what, e.File.Path, problem)
		}
	}
	for offset, member := range inPack {
		c.add("%s has the file %q at the offset %d, which the catalog does not know", what, member.name, offset)
	}
}

type packed struct {
	name    string
	content []byte
}

// readPack returns the files in a pack by the offset of their first byte. It is the
// only place here that knows what a pack looks like. So far it knows that it is a
// plain tar file: the task of the packs, tapeshelf-89u.3, replaces this with its own
// reader, and then compares the names too.
func readPack(content []byte) (map[int64]packed, error) {
	source := bytes.NewReader(content)
	members := map[int64]packed{}
	for r := tar.NewReader(source); ; {
		header, err := r.Next()
		if errors.Is(err, io.EOF) {
			return members, nil
		}
		if err != nil {
			return nil, err
		}
		offset, err := source.Seek(0, io.SeekCurrent)
		if err != nil {
			return nil, err
		}
		file, err := io.ReadAll(r)
		if err != nil {
			return nil, err
		}
		members[offset] = packed{header.Name, file}
	}
}
