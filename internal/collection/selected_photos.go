package collection

import (
	"cmp"
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
)

// This file has a part of the page Photos as one entry of a selection, because a year has
// thousands of photos. The page counts them by month and tape, so the numbers are exact.

// photosOf returns the collection of selected photos, and what they are for the catalog.
func (v files) photosOf(one SelectedPhotos) (row catalog.Collection, r catalog.PhotoRange, err error) {
	if row, err = v.collection(one.Collection); err != nil {
		return row, r, err
	}
	if Kind(row.Kind) != Photos {
		return row, r, fault.New(fault.NotFound, "%s is not a collection of photos.", row.Name)
	}
	for _, month := range []struct {
		text string
		to   *catalog.Month
	}{{one.FirstMonth, &r.First}, {one.LastMonth, &r.Last}} {
		if month.text != "" {
			if *month.to, err = catalog.ParseMonth(month.text); err != nil {
				return row, r, err
			}
		}
	}
	if one.Tape != "" {
		if r.Tape = v.tape(one.Tape).Row; r.Tape == 0 {
			return row, r, fault.New(fault.NotFound, "There is no tape %s.", one.Tape)
		}
	}
	return row, r, nil
}

// selectPhotos adds the entries for photos, and finds the single files that are in them.
func (v files) selectPhotos(selected []SelectedPhotos, better func(a, b library.Tape) int, result *Selected) error {
	if len(selected) == 0 {
		return nil
	}
	var files []int64
	for _, e := range result.Entries {
		if e.File != nil {
			files = append(files, e.File.ID)
		}
	}
	for _, one := range selected {
		files = append(files, one.Except...)
	}
	places, err := v.tx.PhotoPlaces(files)
	if err != nil {
		return err
	}
	alone := len(result.Entries)
	for i, one := range selected {
		row, photos, err := v.photosOf(one)
		if missing(err) {
			result.Unknown++
			continue
		} else if err != nil {
			return err
		}
		sums, err := v.tx.PhotosIn(row.ID, photos)
		if err != nil {
			return err
		}
		for _, id := range distinct(one.Except) {
			if p, ok := places[id]; ok && p.Collection == row.ID && p.In(photos) {
				sum := sums[p.Tape]
				sums[p.Tape] = catalog.Amount{Files: sum.Files - 1, Bytes: sum.Bytes - p.Size}
			}
		}
		entry := SelectedEntry{Photos: &selected[i], Collection: one.Collection}
		for tape, sum := range sums {
			if sum.Files == 0 {
				continue
			}
			entry.Add(sum)
			chosen, err := v.bestCopy(row, v.tapes[tape], better)
			if err != nil {
				return err
			}
			entry.Tapes = add(entry.Tapes, OnTapes{chosen, sum})
		}
		slices.SortFunc(entry.Tapes, func(a, b OnTapes) int { return cmp.Compare(a.Tape.ID, b.Tape.ID) })
		result.Entries = append(result.Entries, entry)
		for j := range result.Entries[:alone] {
			e := &result.Entries[j]
			if e.File == nil || e.Version != e.File.N || slices.Contains(one.Except, e.File.ID) {
				continue
			}
			p, ok := places[e.File.ID]
			e.InPhotos = e.InPhotos || ok && p.Collection == row.ID && p.In(photos)
		}
	}
	return nil
}

// bestCopy returns the tape from which a restore reads what is on a tape: the first one
// in the order of better that has the same volume and as much of it.
func (v files) bestCopy(row catalog.Collection, first library.Tape, better func(a, b library.Tape) int) (library.Tape, error) {
	best := first
	var has map[string]int64
	for _, t := range v.tapes {
		if t.Collection != first.Collection || t.Volume != first.Volume || t.Condition != library.OK || better(t, best) >= 0 {
			continue
		}
		if has == nil {
			all, err := v.folder(row, "")
			if err != nil {
				return best, err
			}
			has = map[string]int64{}
			for _, on := range all.Tapes {
				has[on.Tape.ID] = on.Files
			}
		}
		if has[t.ID] >= has[first.ID] {
			best = t
		}
	}
	return best, nil
}

func (v files) inPhotos(one SelectedPhotos, page paging.Request) (result paging.Page[catalog.File], err error) {
	row, photos, err := v.photosOf(one)
	if err != nil {
		return result, err
	}
	result, err = v.tx.PhotoFiles(row.ID, photos, page)
	result.Items = slices.DeleteFunc(result.Items, func(f catalog.File) bool { return slices.Contains(one.Except, f.ID) })
	return result, err
}

// mayOverlap says whether another entry can have some of the photos too. Then the sum is
// only an estimate, and the job finds out.
func (p *SelectedPhotos) mayOverlap(other SelectedEntry) bool {
	if other.Collection != p.Collection || other.File != nil || other.Files == 0 {
		return false
	}
	o := other.Photos
	if o == nil {
		return true
	}
	if p.Tape != "" && o.Tape != "" && p.Tape != o.Tape {
		return false
	}
	before := func(last, first string) bool { return last != "" && first != "" && last < first }
	return !before(p.LastMonth, o.FirstMonth) && !before(o.LastMonth, p.FirstMonth)
}

func distinct(ids []int64) []int64 {
	ids = slices.Clone(ids)
	slices.Sort(ids)
	return slices.Compact(ids)
}
