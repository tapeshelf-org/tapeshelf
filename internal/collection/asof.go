package collection

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
)

// This file says what comes back if somebody wants folders as they were in a snapshot. Unlike
// that of other folders, the answer is exact, because a snapshot has a list of its files.

// SnapshotOf is a snapshot that somebody has asked for by its time.
type SnapshotOf struct {
	catalog.Snapshot
	Collection string // its id
	Name       string
}

// SnapshotAt returns the snapshot that counts for a time: the last complete one of the
// collection of the selection that was taken at that time or before. The error is about the
// field as_of if there is none.
func (c *Collections) SnapshotAt(ctx context.Context, selection Selection, at time.Time) (result SnapshotOf, err error) {
	err = c.viewFiles(ctx, func(v files) error {
		var from []int64
		for part := range slices.Chunk(selection.Files, selectAtOnce) {
			ids := make([]int64, len(part))
			for i, f := range part {
				ids[i] = f.ID
			}
			found, err := v.tx.FilesByID(ids)
			if err != nil {
				return err
			}
			for _, f := range found {
				from = append(from, f.Collection)
			}
		}
		for _, id := range selection.Items {
			item, err := v.tx.ItemByID(id)
			if err == nil {
				from = append(from, item.Collection)
			} else if !missing(err) {
				return err
			}
		}
		for _, f := range selection.Folders {
			if row, err := v.collection(f.Collection); err == nil {
				from = append(from, row.ID)
			}
		}
		slices.Sort(from)
		switch from = slices.Compact(from); {
		case len(from) == 0:
			return fault.New(fault.BadRequest, "The catalog does not have what is selected.")
		case len(from) > 1:
			return fault.Invalid("as_of", "works for one collection at a time, because each has snapshots of its own.")
		}
		row := v.row(from[0])
		if Kind(row.Kind) != Snapshot {
			return fault.Invalid("as_of", "works only for a collection of the kind Snapshot, and "+row.Name+" is of another one.")
		}
		all, err := v.tx.Snapshots(row.ID)
		if err != nil {
			return err
		}
		if len(all) == 0 {
			return fault.Invalid("as_of", "needs a snapshot, and "+row.Name+" has none yet.")
		}
		// Somebody who has chosen a snapshot by its time gets that one, also if a clock that was
		// wrong has given a later one an earlier time. The newest comes first.
		i := slices.IndexFunc(all, func(s catalog.Snapshot) bool { return s.TakenAt.Equal(at) })
		if i < 0 {
			i = slices.IndexFunc(all, func(s catalog.Snapshot) bool { return !s.TakenAt.After(at) })
		}
		if i < 0 {
			return fault.Invalid("as_of", "is before the first snapshot of "+row.Name+", which was taken at "+all[len(all)-1].TakenAt.UTC().Format(time.RFC3339)+".")
		}
		result = SnapshotOf{all[i], row.Slug, row.Name}
		return nil
	})
	return result, err
}

// SelectedAsOf is a selection with what a snapshot has of it.
type SelectedAsOf struct {
	Selected // About is always false
	// LeftOut is how many files were there, but are not in the snapshot, and LeftOutFiles has
	// the absolute paths of the first MaxLeftOut.
	LeftOut      int64
	LeftOutFiles []string
	// OnNoTape are the files of the snapshot that no tape that can be used has any more.
	OnNoTape int64
	// Better is the order of the tapes by which a tape was chosen for each file. It takes the
	// place of better.
	Better func(a, b library.Tape) int
}

// MaxLeftOut is how many of the files that a snapshot does not have are named.
const MaxLeftOut = 100

// SelectedAsOf looks up everything in a selection of one collection, as it was in the snapshot
// of the selection. better compares two tapes that have the same, and puts those last that nobody
// can read, which never knows.
//
// A snapshot is on one tape, but another chain can have many of the same files, or all. So that
// nobody has to insert two tapes for what is on one, the tape that has the most is the best,
// and better decides between several. Only a tape that nobody can read, or that
// somebody doubts, comes last all the same.
func (c *Collections) SelectedAsOf(ctx context.Context, selection Selection, never func(library.Tape) bool, better func(a, b library.Tape) int) (result SelectedAsOf, err error) {
	err = c.viewFiles(ctx, func(v files) error {
		result = SelectedAsOf{}
		var all []snapshotEntry
		for part := range slices.Chunk(selection.Files, selectAtOnce) {
			found, err := v.filesAsOf(selection.Snapshot, part)
			if err != nil {
				return err
			}
			result.Unknown += len(part) - len(found)
			all = append(all, found...)
		}
		for _, id := range selection.Items {
			item, err := v.tx.ItemByID(id)
			if err == nil {
				var in catalog.Scope
				if in, err = v.tx.InItem(id); err == nil {
					all, err = v.scopeAsOf(selection.Snapshot, all, v.row(item.Collection).Slug, v.absolute(item.Path), in)
				}
			}
			if missing(err) {
				result.Unknown++
			} else if err != nil {
				return err
			}
		}
		for _, one := range selection.Folders {
			folder, err := c.relative(one.Path)
			if err == nil {
				var row catalog.Collection
				if row, err = v.collection(one.Collection); err == nil {
					var in catalog.Scope
					if in, err = v.tx.InFolder(row.ID, folder); err == nil {
						all, err = v.scopeAsOf(selection.Snapshot, all, row.Slug, strings.TrimSuffix(v.absolute(folder), "/"), in)
					}
				}
			}
			if missing(err) {
				result.Unknown++
			} else if err != nil {
				return err
			}
		}
		// What is selected twice comes back once.
		var around []string
		for _, e := range all {
			if e.File == nil {
				around = append(around, strings.TrimSuffix(e.Path, "/")+"/")
			}
		}
		seen := map[string]bool{}
		for i, e := range all {
			all[i].twice = seen[e.Path] || slices.ContainsFunc(around, func(folder string) bool { return strings.HasPrefix(e.Path, folder) })
			seen[e.Path] = true
		}
		if err := result.name(v, all); err != nil {
			return err
		}
		result.choose(all, never, better)
		return nil
	})
	if err != nil {
		return SelectedAsOf{}, err
	}
	return result, nil
}

// snapshotEntry is an entry of a selection while its tapes are chosen.
type snapshotEntry struct {
	SelectedEntry
	parts   []snapshotPart
	leftOut int64
	// names returns the paths of the first files that were left out, as the catalog has them.
	names func() ([]string, error)
	twice bool // another entry has it too
}

// filesAsOf returns the entries for single files, without those that the catalog does not have.
func (v files) filesAsOf(snapshot int64, list []SelectedFile) (all []snapshotEntry, err error) {
	now, _, err := v.byID(list, 0)
	if err != nil {
		return nil, err
	}
	then, leftOut, err := v.byID(list, snapshot)
	if err != nil {
		return nil, err
	}
	for _, one := range list {
		f, ok := now[one.ID]
		if !ok {
			continue
		}
		e := snapshotEntry{SelectedEntry: SelectedEntry{Collection: f.Collection, Path: f.Path, File: &f}}
		if was, ok := then[one.ID]; ok {
			e.File, e.parts = &was, []snapshotPart{partOf(was.Versions[0])}
		}
		e.Version = e.File.N
		if slices.ContainsFunc(leftOut, func(l catalog.File) bool { return l.ID == one.ID }) {
			e.leftOut, e.names = 1, func() ([]string, error) { return []string{f.File.Path}, nil }
		}
		all = append(all, e)
	}
	return all, nil
}

// scopeAsOf adds the entry for a folder or an item.
func (v files) scopeAsOf(snapshot int64, all []snapshotEntry, collection, path string, in catalog.Scope) ([]snapshotEntry, error) {
	e := snapshotEntry{SelectedEntry: SelectedEntry{Collection: collection, Path: path}}
	parts, leftOut, err := v.tx.SumAsOf(snapshot, in)
	if err != nil {
		return all, err
	}
	for _, p := range parts {
		e.parts = append(e.parts, snapshotPart{p.Amount, v.tapesOf(p.Counts), v.tapesOf(p.Others)})
	}
	e.leftOut, e.names = leftOut, func() ([]string, error) { return v.tx.LeftOutAsOf(snapshot, in, MaxLeftOut) }
	return append(all, e), nil
}

// name fills in what the snapshot does not have.
func (s *SelectedAsOf) name(v files, all []snapshotEntry) error {
	var names []string
	for _, e := range all {
		if e.twice || e.leftOut == 0 {
			continue
		}
		s.LeftOut += e.leftOut
		some, err := e.names()
		if err != nil {
			return err
		}
		names = append(names, some...)
	}
	slices.Sort(names)
	for _, name := range names[:min(len(names), MaxLeftOut)] {
		s.LeftOutFiles = append(s.LeftOutFiles, v.absolute(name))
	}
	return nil
}

// snapshotPart are files of a snapshot that are on the same tapes: on counts as copies that
// count, and on others as the last resort.
type snapshotPart struct {
	catalog.Amount
	counts, others []library.Tape
}

// from are the tapes from which the files can be read, as restoring takes them.
func (p snapshotPart) from() []library.Tape {
	if len(p.counts) > 0 {
		return p.counts
	}
	return p.others
}

func partOf(v FileVersion) snapshotPart {
	p := snapshotPart{Amount: catalog.Amount{Files: 1, Bytes: v.Size}}
	for _, l := range v.Locations {
		if l.Size < v.Size {
			continue // a snapshot has no files in parts
		}
		if l.Readable {
			p.counts = append(p.counts, l.Tape)
		} else if l.Tape.Condition == library.OK {
			p.others = append(p.others, l.Tape)
		}
	}
	return p
}

// tapesOf returns the tapes with some numbers in the catalog that can be used.
func (v files) tapesOf(rows []int64) (all []library.Tape) {
	for _, row := range rows {
		if t, ok := v.tapes[row]; ok && t.Condition == library.OK {
			all = append(all, t)
		}
	}
	return all
}

// choose finds the tape for each part, and adds everything up.
func (s *SelectedAsOf) choose(all []snapshotEntry, never func(library.Tape) bool, better func(a, b library.Tape) int) {
	has := map[int64]int64{} // how many of the files each tape has
	for _, e := range all {
		if e.twice {
			continue
		}
		for _, p := range e.parts {
			from := p.from()
			if len(from) == 0 {
				s.OnNoTape += p.Files
			}
			for i, t := range from {
				if !slices.ContainsFunc(from[:i], func(o library.Tape) bool { return o.Row == t.Row }) {
					has[t.Row] += p.Files
				}
			}
		}
	}
	s.Better = func(a, b library.Tape) int {
		if a.Suspect != b.Suspect || never(a) != never(b) {
			return better(a, b)
		}
		return cmp.Or(cmp.Compare(has[b.Row], has[a.Row]), better(a, b))
	}
	for _, e := range all {
		for _, p := range e.parts {
			if from := p.from(); len(from) > 0 {
				e.Add(p.Amount)
				e.Tapes = add(e.Tapes, OnTapes{slices.MinFunc(from, s.Better), p.Amount})
			}
		}
		s.Entries = append(s.Entries, e.SelectedEntry)
	}
	s.Sum()
}
