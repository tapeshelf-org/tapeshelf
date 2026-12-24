package catalog

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// TapePath is a path of the NAS whose content is on a tape, in one version.
type TapePath struct {
	TapeEntry        // Location is where the content is, also if File is a duplicate
	Item      string // the path of the item to which File belongs, or ""
	// WrittenAs is the path under which the content was written, if that is another one
	// than File.Path: the file was moved or copied on the NAS, or has a duplicate.
	WrittenAs string
	// Outdated says that the tape has something of a newer version of File too.
	Outdated bool
	// Snapshots are those on the tape in which File was like this, by their numbers there.
	Snapshots SnapshotNumbers
}

// manifestPage is how many entries of a tape, or files, are read in one transaction.
const manifestPage = 1000

// TapePaths calls each for everything that a tape is good for, in the order of the tape:
// first the file that was written, then all others that have or had the same content. It
// does not matter whether a file is still on the NAS. A path is there once for each of its
// contents, or for each part of one. One with File.NeverHere is not there, unless
// a snapshot on the tape has it.
//
// It reads page by page, so it needs no more memory for a tape with millions of files,
// except for the numbers of the files that share a content. An error of each ends it.
// While a job writes to the tape, the result is not complete.
func (c *Catalog) TapePaths(ctx context.Context, tape int64, each func(TapePath) error) error {
	snapshots, err := c.store.Read().ListSnapshotsOnTape(ctx, tape)
	if err != nil {
		return err
	}
	return c.pathsOn(ctx, tape, tape, snapshots, each)
}

// EarlierPath is a file that a snapshot on a tape has, and only an earlier tape of the same chain.
type EarlierPath struct {
	TapePath
	From ChainTape // the tape of Location
	Name string    // of the file or of the pack on that tape
}

// EarlierPaths calls each for every file that a snapshot on a tape has, but the tape itself does not. The
// tapes before it in its chain have these files, and chain is what ChainUpTo returns. If several of them have one,
// only the newest counts. A file has one path for each content that such a snapshot has of it. The order is that of the tapes and
// then as in TapePaths, so everything can be read without winding back. Snapshots are those on
// the tape itself.
//
// It is an error if the catalog does not know the name of such a file on its tape, because nobody
// else knows it either while that tape is not in the drive.
func (c *Catalog) EarlierPaths(ctx context.Context, tape int64, chain []ChainTape, each func(EarlierPath) error) error {
	snapshots, err := c.store.Read().ListSnapshotsOnTape(ctx, tape)
	if err != nil || len(snapshots) == 0 {
		return err
	}
	place := map[int64]int{}
	for i, t := range chain {
		place[t.Row] = i + 1
	}
	for _, from := range chain {
		if from.Row == tape {
			return nil
		}
		err := c.pathsOn(ctx, from.Row, tape, snapshots, func(p TapePath) error {
			if len(p.Snapshots) == 0 || p.Location.TapeFile != p.newestOn(place, place[tape]) {
				return nil
			}
			written := cmp.Or(p.WrittenAs, p.File.Path)
			if p.Location.Name == nil {
				return fmt.Errorf("catalog: nobody has noted under which name %q is on %s", written, from.ID)
			}
			name := *p.Location.Name
			if name == "" {
				name = written
			}
			return each(EarlierPath{TapePath: p, From: from, Name: name})
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// newestOn returns the number of the place from which a file is read, or 0 if the tape itself has it. place has the
// tapes of its chain, from 1 on, and itself is that of the tape. What can be read comes before what cannot.
func (p *TapePath) newestOn(place map[int64]int, itself int) int64 {
	var best *Location
	better := func(a, b *Location) int {
		readable := func(l *Location) int { return int(number(l.Readable)) }
		own := func(l *Location) int { return int(number(l.WrittenAs == p.File.ID)) } // see tapePaths
		return cmp.Or(cmp.Compare(readable(a), readable(b)), cmp.Compare(place[a.Tape], place[b.Tape]), cmp.Compare(own(a), own(b)), cmp.Compare(a.TapeFile, b.TapeFile))
	}
	version := p.Version()
	for i := range version.Locations {
		l := &version.Locations[i]
		switch at := place[l.Tape]; {
		case at == itself:
			return 0
		case at == 0 || at > itself || l.VerifiedAt == nil || l.Size != version.Size: // on no tape of the chain, or not as a whole
		case best == nil || better(l, best) > 0:
			best = l
		}
	}
	if best == nil {
		return 0
	}
	return best.TapeFile
}

// pathsOn is TapePaths for what one tape has. Outdated and Snapshots are about another one, on which
// these snapshots are.
func (c *Catalog) pathsOn(ctx context.Context, tape, about int64, snapshots []gen.ListSnapshotsOnTapeRow, each func(TapePath) error) error {
	for after, last := (afterBlock{}), false; !last; {
		var entries []TapeEntry
		var paths []pathOf
		err := c.store.ReadTx(ctx, func(q *gen.Queries) (err error) {
			var contents []int64
			if entries, contents, err = tapeEntries(ctx, q, tape, after, manifestPage); err == nil {
				paths, err = pathsOf(ctx, q, entries, contents)
			}
			return err
		})
		if err != nil {
			return err
		}
		for part := range slices.Chunk(paths, manifestPage) {
			var found []TapePath
			err := c.store.ReadTx(ctx, func(q *gen.Queries) (err error) {
				if found, err = tapePaths(ctx, q, tape, entries, part); err != nil {
					return err
				}
				return markSnapshots(ctx, q, snapshots, found)
			})
			if err != nil {
				return err
			}
			for _, p := range found {
				if p.File.NeverHere && len(p.Snapshots) == 0 {
					continue
				}
				p.Outdated = slices.ContainsFunc(p.File.Versions, func(v Version) bool {
					return v.N > p.N && slices.ContainsFunc(v.Locations, func(l Location) bool { return l.Tape == about })
				})
				if err := each(p); err != nil {
					return err
				}
			}
		}
		if last = len(entries) < manifestPage; !last {
			after = behind(entries[len(entries)-1])
		}
	}
	return nil
}

// pathOf is a file that has or had the content of an entry. other is 0 for the one that
// was written.
type pathOf struct {
	entry int
	other int64
}

// pathsOf finds all files with the contents of entries.
func pathsOf(ctx context.Context, q *gen.Queries, entries []TapeEntry, contents []int64) ([]pathOf, error) {
	ids := distinct(contents)
	nullable := make([]*int64, len(ids))
	for i := range ids {
		nullable[i] = &ids[i]
	}
	now, err := q.ListFilesNowWithContents(ctx, nullable)
	if err != nil {
		return nil, err
	}
	once, err := q.ListFilesOnceWithContents(ctx, ids)
	if err != nil {
		return nil, err
	}
	files := map[int64][]int64{}
	for _, f := range now {
		files[value(f.ContentID)] = append(files[value(f.ContentID)], f.ID)
	}
	for _, f := range once {
		files[f.ContentID] = append(files[f.ContentID], f.FileID)
	}
	var paths []pathOf
	for i, e := range entries {
		paths = append(paths, pathOf{entry: i})
		for _, id := range distinct(files[contents[i]]) {
			if id != e.File.ID {
				paths = append(paths, pathOf{i, id})
			}
		}
	}
	return paths, nil
}

// tapePaths completes everything in paths but Outdated.
func tapePaths(ctx context.Context, q *gen.Queries, tape int64, entries []TapeEntry, paths []pathOf) ([]TapePath, error) {
	var others []int64
	for _, p := range paths {
		if p.other != 0 {
			others = append(others, p.other)
		}
	}
	byID := map[int64]File{}
	if len(others) > 0 {
		rows, err := q.ListFilesByID(ctx, distinct(others))
		if err != nil {
			return nil, err
		}
		files, err := loadFor(ctx, q, toRows(rows, func(r gen.ListFilesByIDRow) row { return row(r) }), tape)
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			byID[f.ID] = f
		}
	}

	found := make([]TapePath, 0, len(paths))
	var items []int64
	for _, p := range paths {
		e := entries[p.entry]
		if e.N == 0 {
			return nil, fmt.Errorf("the catalog has no version of %q for entry %d of the tape", e.File.Path, e.Location.TapeFile)
		}
		path := TapePath{TapeEntry: e}
		if p.other != 0 {
			path.File, path.WrittenAs, path.N = byID[p.other], e.File.Path, 0
			hash := e.Version().SHA256
			for _, v := range path.File.Versions {
				if v.SHA256 != nil && *v.SHA256 == *hash {
					path.N = v.N
				}
			}
			if path.N == 0 {
				continue // a scan has found something else there meanwhile
			}
			// Or the tape has the content twice, and once under this path.
			if slices.ContainsFunc(path.Version().Locations, func(l Location) bool {
				return l.Tape == e.Location.Tape && l.WrittenAs == p.other && l.PartOffset == e.Location.PartOffset
			}) {
				continue
			}
		}
		found = append(found, path)
		if path.File.Item != 0 {
			items = append(items, path.File.Item)
		}
	}
	rows, err := q.ListItemsByID(ctx, distinct(items))
	if err != nil {
		return nil, err
	}
	known, err := toItems(ctx, q, rows)
	if err != nil {
		return nil, err
	}
	names := map[int64]string{}
	for _, i := range known {
		names[i.ID] = i.Path
	}
	for i := range found {
		found[i].Item = names[found[i].File.Item]
	}
	return found, nil
}

// Version returns the version of the file that the tape has.
func (e TapeEntry) Version() Version {
	i := slices.IndexFunc(e.File.Versions, func(v Version) bool { return v.N == e.N })
	return e.File.Versions[i]
}
