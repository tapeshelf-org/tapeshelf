package collection

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
)

// This file says what comes back if somebody wants folders as they were in a snapshot. Unlike
// that of other folders, the answer is exact, because a snapshot has a list of its files.

// SnapshotOf is a snapshot that somebody has asked for by its time.
type SnapshotOf struct {
	catalog.Snapshot
	Collection string // its id
	Name       string
	// Before and Next are the snapshots of the collection around it, or nil.
	Before, Next *catalog.Snapshot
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
		if result, err = v.snapshotAt(v.row(from[0]), at); err != nil {
			return err
		}
		for _, f := range selection.Folders {
			if _, err := result.part(f.Only); err != nil {
				return err
			}
		}
		return nil
	})
	return result, err
}

// SelectedAsOf is a selection with what a snapshot has of it.
type SelectedAsOf struct {
	Selected // About is false, unless two parts of the snapshot overlap
	// LeftOut is how many files were there, but are not in the snapshot, and LeftOutFiles has
	// the absolute paths of the first MaxLeftOut.
	LeftOut      int64
	LeftOutFiles []string
	// OnNoTape are the files of the snapshot that no tape that can be used has any more, also those in
	// Rest.
	OnNoTape int64
	// Better is the order of the tapes by which a tape was chosen for each file: first those that are needed, as
	// they were chosen, and then the others. It takes the place of better.
	Better func(a, b library.Tape) int
}

// MaxLeftOut is how many of the files that a snapshot does not have are named.
const MaxLeftOut = 100

// SelectedAsOf looks up everything in a selection of one collection, as it was in the snapshot
// of the selection. better compares two tapes that have the same, and puts those last that nobody
// can read, which never knows.
//
// A snapshot can need several tapes of its chain, and another chain can have many of the same files, or all. So
// that nobody inserts more tapes than necessary, the tape that has the most comes first, then the one that has the
// most of the rest, and so on; better decides between several. Only a tape that nobody can read, or that
// somebody doubts, comes last all the same.
func (c *Collections) SelectedAsOf(ctx context.Context, selection Selection, never func(library.Tape) bool, better func(a, b library.Tape) int) (result SelectedAsOf, err error) {
	err = c.viewFiles(ctx, func(v files) error {
		result = SelectedAsOf{}
		var all []snapshotEntry
		var parts []catalog.Past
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
						var part catalog.Past
						if part, err = v.partOf(row, selection.Snapshot, one.Only); err != nil {
							return err
						}
						if one.Only != catalog.AllOfSnapshot {
							parts = append(parts, part)
						}
						all, err = v.scopeAsOf(selection.Snapshot, all, row.Slug, strings.TrimSuffix(v.absolute(folder), "/"), in.Of(part))
						if err == nil {
							all[len(all)-1].Only = one.Only
						}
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
		if err := v.findParts(all, parts); err != nil {
			return err
		}
		for i := range all {
			all[i].twice = slices.ContainsFunc(all[:i], func(o snapshotEntry) bool { return o.has(all[i].SelectedEntry) }) ||
				slices.ContainsFunc(all[i+1:], func(o snapshotEntry) bool {
					return o.has(all[i].SelectedEntry) && !all[i].has(o.SelectedEntry)
				})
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

// findParts says for each single file to which of some parts of the snapshot it belongs.
func (v files) findParts(all []snapshotEntry, parts []catalog.Past) error {
	var single []catalog.File
	for _, e := range all {
		if e.File != nil {
			single = append(single, e.File.File)
		}
	}
	done := map[catalog.Only]bool{}
	for _, p := range parts {
		if done[p.Only] {
			continue
		}
		done[p.Only] = true
		for some := range slices.Chunk(single, selectAtOnce) {
			those, err := v.tx.ThoseOf(p, some)
			if err != nil {
				return err
			}
			for i, e := range all {
				if e.File != nil && slices.ContainsFunc(those, func(f catalog.File) bool { return f.ID == e.File.ID }) {
					all[i].Parts = append(all[i].Parts, p.Only)
				}
			}
		}
	}
	return nil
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
		e.parts = append(e.parts, snapshotPart{p.Amount, v.tapesOf(p.Counts, library.OK), v.tapesOf(p.Others, library.OK), v.tapesOf(p.Others, library.Damaged)})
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
// count, and on others as the last resort. damaged are for the Rest, if there are neither.
type snapshotPart struct {
	catalog.Amount
	counts, others, damaged []library.Tape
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
		} else if l.Tape.Condition == library.Damaged {
			p.damaged = append(p.damaged, l.Tape)
		}
	}
	return p
}

// addTo adds the files to an entry, with the first of their tapes in the order of better.
func (p snapshotPart) addTo(e *SelectedEntry, better func(a, b library.Tape) int) {
	if from := p.from(); len(from) > 0 {
		e.Add(p.Amount)
		e.Tapes = add(e.Tapes, OnTapes{slices.MinFunc(from, better), p.Amount})
	} else if len(p.damaged) > 0 {
		e.Rest.Add(p.Amount)
		e.Rest.Tapes = add(e.Rest.Tapes, OnTapes{slices.MinFunc(p.damaged, better), p.Amount})
	}
}

// tapesOf returns the tapes with some numbers in the catalog that are in a condition.
func (v files) tapesOf(rows []int64, is library.Condition) (all []library.Tape) {
	for _, row := range rows {
		if t, ok := v.tapes[row]; ok && t.Condition == is {
			all = append(all, t)
		}
	}
	return all
}

// choose finds the tape for each part, and adds everything up.
func (s *SelectedAsOf) choose(all []snapshotEntry, never func(library.Tape) bool, better func(a, b library.Tape) int) {
	var parts []wanted
	for _, e := range all {
		if e.twice {
			continue
		}
		for _, p := range e.parts {
			from := p.from()
			if len(from) == 0 {
				s.OnNoTape += p.Files
				from = p.damaged // of several damaged tapes too, as few as possible
			}
			if len(from) > 0 && p.Files > 0 {
				parts = append(parts, wanted{p.Files, from})
			}
		}
	}
	rank := map[int64]int{}
	for i, t := range fewest(parts, func(a, b library.Tape) bool { return a.Suspect == b.Suspect && never(a) == never(b) }, better) {
		rank[t.Row] = i + 1
	}
	last := len(rank) + 1
	s.Better = func(a, b library.Tape) int {
		return cmp.Or(cmp.Compare(cmp.Or(rank[a.Row], last), cmp.Or(rank[b.Row], last)), better(a, b))
	}
	for _, e := range all {
		for _, p := range e.parts {
			p.addTo(&e.SelectedEntry, s.Better)
		}
		s.Entries = append(s.Entries, e.SelectedEntry)
	}
	s.Sum()
}

// wanted are files that can be read from each of some tapes.
type wanted struct {
	files int64
	from  []library.Tape
}

// fewest returns the tapes from which everything can be read: the one that has the most, then the one that has the
// most of the rest, and so on. That is not always the smallest number there is, but no tape of the result is there for
// files that the others have too. alike says whether two tapes may be compared by what they have. If they may not, the
// one that better puts first gets everything that it has.
func fewest(parts []wanted, alike func(a, b library.Tape) bool, better func(a, b library.Tape) int) (chosen []library.Tape) {
	on := func(p wanted, t library.Tape) bool {
		return slices.ContainsFunc(p.from, func(o library.Tape) bool { return o.Row == t.Row })
	}
	for left := parts; len(left) > 0; {
		has, tapes := map[int64]int64{}, []library.Tape{}
		for _, p := range left {
			for i, t := range p.from {
				if slices.ContainsFunc(p.from[:i], func(o library.Tape) bool { return o.Row == t.Row }) {
					continue
				}
				if _, known := has[t.Row]; !known {
					tapes = append(tapes, t)
				}
				has[t.Row] += p.files
			}
		}
		next := slices.MinFunc(tapes, func(a, b library.Tape) int {
			if !alike(a, b) {
				return better(a, b)
			}
			return cmp.Or(cmp.Compare(has[b.Row], has[a.Row]), better(a, b))
		})
		chosen = append(chosen, next)
		left = slices.DeleteFunc(slices.Clone(left), func(p wanted) bool { return on(p, next) })
	}
	// What a tape was chosen for can be on later ones too, which had to come anyway.
	for i := 0; i < len(chosen); {
		t := chosen[i]
		needed := slices.ContainsFunc(parts, func(p wanted) bool {
			return on(p, t) && !slices.ContainsFunc(chosen, func(o library.Tape) bool {
				return o.Row != t.Row && on(p, o) && (alike(o, t) || better(o, t) < 0)
			})
		})
		if needed {
			i++
		} else {
			chosen = slices.Delete(chosen, i, i+1)
		}
	}
	return chosen
}
