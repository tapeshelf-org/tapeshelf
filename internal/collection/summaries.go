package collection

import (
	"cmp"
	"context"
	"hash/fnv"
	"slices"
	"strconv"
	"strings"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
)

// This file finds files and folders by what the exporters say about them.

// SummaryEntry is an entry of the summary of a collection, with where its file or folder is.
type SummaryEntry struct {
	catalog.SummaryEntry
	Collection string // slug
	Path       string // absolute
	OnNAS      bool
	// Tapes are those that have any version of the file or something from the folder. Those that
	// count come first, and then the lower number.
	Tapes []library.Tape
	// Of is what a restore gets for the entry. SummaryThings fills it in only for what can be
	// selected; it is empty otherwise, and if the catalog has the path no more.
	Of Entry
	// PictureTag is for the cache of a browser, and "" if there is no picture. The package app
	// fills it in, of several versions of a thing only for the first one.
	PictureTag string
}

// Needs returns the tapes that somebody needs for what the entry is about: of the copies of a tape,
// the one that is nearer to home.
func (e SummaryEntry) Needs(home string) (tapes []library.Tape) {
	nearer := Nearer(home)
	for _, t := range e.Tapes {
		if t.Condition != library.OK || slices.ContainsFunc(e.Tapes, func(whole library.Tape) bool { return whole.ID == t.PartOf && whole.Condition == library.OK }) {
			continue // the tape of which it is an older copy has it too
		}
		i := slices.IndexFunc(tapes, func(known library.Tape) bool { return known.Volume == t.Volume })
		if i < 0 {
			tapes = append(tapes, t)
		} else if nearer(t, tapes[i]) < 0 {
			tapes[i] = t
		}
	}
	return tapes
}

// SummaryThing is something that a summary describes, such as a game, with its versions.
type SummaryThing struct {
	// Versions has those that the search has found first. There is at least one.
	Versions []SummaryEntry
	Found    int
}

// Key is the same for a thing in every search, and no other thing has it.
func (t SummaryThing) Key() string {
	first := t.Versions[0]
	h := fnv.New64a()
	h.Write([]byte(cmp.Or(first.Group, first.SummaryEntry.Path)))
	return first.Collection + ":" + strconv.FormatUint(h.Sum64(), 36)
}

// SummaryThings is what a search finds in all summaries.
type SummaryThings struct {
	// Things are the first ones: those with all words in the title, and then the others, both by
	// title.
	Things []SummaryThing
	// Collections are those with one of the things that were found, also if it is not in Things.
	Collections []ThingsOfCollection
	// Partly says that the index of an older catalog is still being made, so that something can
	// be missing.
	Partly bool
}

// ThingsOfCollection is how many things the view of a summary shows for the same search.
type ThingsOfCollection struct {
	Collection string // slug
	Name       string
	Count      int
	More       bool // than Count
}

// summarySearch is a search as the catalog knows it. ok is false if nothing can be found.
func (c *Collections) summarySearch(v files, s Search) (look catalog.SummarySearch, ok bool, err error) {
	look = catalog.SummarySearch{Text: s.Text, Present: !s.Gone}
	if s.Collection != "" {
		row, err := v.collection(s.Collection)
		if err != nil {
			return look, false, err
		}
		look.Collection = row.ID
	}
	if s.Tape != "" {
		for _, t := range v.tapes {
			if t.ID == s.Tape {
				look.Tape = t.Row
			}
		}
		if look.Tape == 0 {
			return look, false, nil
		}
	}
	look.Folder, err = c.relative(s.Folder)
	return look, true, err
}

func (v files) summaryEntry(collection int64, e catalog.ViewedEntry) SummaryEntry {
	entry := SummaryEntry{SummaryEntry: e.SummaryEntry, Collection: v.row(collection).Slug, Path: v.absolute(e.Path), OnNAS: e.OnNAS}
	for _, row := range e.Tapes {
		entry.Tapes = append(entry.Tapes, v.tapes[row])
	}
	last := func(t library.Tape) int {
		if t.Condition == library.OK {
			return 0
		}
		return 1
	}
	slices.SortFunc(entry.Tapes, func(a, b library.Tape) int { return cmp.Or(cmp.Compare(last(a), last(b)), cmp.Compare(a.ID, b.ID)) })
	return entry
}

// SearchSummaries returns a page of the entries that have all words of the text in what the
// exporters say, by collection and then by path. A page can have fewer entries than the limit,
// even none, and still be followed by another one.
func (c *Collections) SearchSummaries(ctx context.Context, search Search, page paging.Request) (result paging.Page[SummaryEntry], err error) {
	err = c.viewFiles(ctx, func(v files) error {
		look, ok, err := c.summarySearch(v, search)
		if err != nil || !ok {
			return err
		}
		found, err := v.tx.SearchSummaries(look, page)
		if err != nil {
			return err
		}
		result.Next = found.Next
		for _, f := range found.Items {
			result.Items = append(result.Items, v.summaryEntry(f.Collection, f.ViewedEntry))
		}
		return nil
	})
	return result, err
}

// SummaryThings returns at most as many things as most that a search finds in the summaries. open
// is the Key of one whose versions somebody wants to see.
func (c *Collections) SummaryThings(ctx context.Context, search Search, open string, most int) (result SummaryThings, err error) {
	err = c.viewFiles(ctx, func(v files) error {
		look, ok, err := c.summarySearch(v, search)
		if err != nil || !ok {
			return err
		}
		type found struct {
			collection int64
			catalog.SummaryThing
		}
		var all []found
		for _, row := range v.rows {
			if look.Collection != 0 && row.ID != look.Collection {
				continue
			}
			in := look
			in.Collection = row.ID
			hits, err := v.tx.FindThings(in, most)
			if err != nil {
				return err
			}
			result.Partly = result.Partly || hits.Partly
			if len(hits.Things) == 0 {
				continue
			}
			result.Collections = append(result.Collections, ThingsOfCollection{Collection: row.Slug, Name: row.Name, Count: hits.Count, More: hits.More})
			for _, t := range hits.Things {
				all = append(all, found{row.ID, t})
			}
		}
		slices.SortStableFunc(all, func(a, b found) int { return catalog.CompareThings(a.SummaryThing, b.SummaryThing) })
		for _, f := range all[:min(len(all), most)] {
			thing := SummaryThing{Found: f.Found}
			for _, e := range f.Versions {
				thing.Versions = append(thing.Versions, v.summaryEntry(f.collection, e))
			}
			if len(thing.Versions) == 1 || thing.Key() == open {
				if err := v.restorable(f.collection, thing.Versions); err != nil {
					return err
				}
			}
			result.Things = append(result.Things, thing)
		}
		// Those with the most come first, as the first link is the one that people want.
		slices.SortStableFunc(result.Collections, func(a, b ThingsOfCollection) int {
			return cmp.Or(cmp.Compare(b.Count, a.Count), strings.Compare(a.Name, b.Name))
		})
		return nil
	})
	return result, err
}

// restorable fills in SummaryEntry.Of.
func (v files) restorable(collection int64, entries []SummaryEntry) error {
	var ids []int64
	for _, e := range entries {
		if e.File != 0 {
			ids = append(ids, e.File)
		}
	}
	list, err := v.tx.FilesByID(ids)
	if err != nil {
		return err
	}
	shown, err := v.all(list)
	if err != nil {
		return err
	}
	for i := range entries {
		e := &entries[i]
		if e.File != 0 {
			if at := slices.IndexFunc(shown, func(f File) bool { return f.ID == e.File }); at >= 0 {
				e.Of.File = &shown[at]
			}
			continue
		}
		folder, err := v.folder(v.row(collection), e.SummaryEntry.Path)
		if err == nil {
			e.Of.Folder = &folder
		} else if !missing(err) {
			return err
		}
	}
	return nil
}
