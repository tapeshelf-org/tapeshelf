package catalog

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary"
)

// This file finds entries of summaries by what the exporters say about them. An entry is found
// if every word of the search is somewhere in its texts, in any order, as it is in the view of a
// summary: what a search finds here, the same search finds there. The words and the letters are
// those of the search for paths in search.go.
//
// The index has one row for the texts of an entry, with every piece of them once, and with those
// of the title once more behind a sign. It can name an entry in vain, but never miss one. An
// entry that a new run brings with the same texts keeps its row, so most runs write nothing to
// the index.

// ofTitle is in front of the pieces of a title in the index.
const ofTitle = "\u07c1"

// searchedText has everything that a search compares, as textOf does in summaryview.js.
func searchedText(e summary.Entry) string {
	all := []string{e.Title, e.Subtitle, "", e.Description}
	if e.Year != 0 {
		all[2] = fmt.Sprint(e.Year)
	}
	all = append(append(all, e.Tags...), e.Edition)
	for _, v := range e.Fields {
		switch v := v.(type) {
		case string:
			all = append(all, v)
		case []string:
			all = append(all, v...)
		case []any: // the same list after it was in a file as JSON, as the entries of a run are
			for _, one := range v {
				text, _ := one.(string)
				all = append(all, text)
			}
		case float64:
			if v == 0 {
				v = math.Abs(v) // JavaScript writes -0 as 0
			}
			number, _ := json.Marshal(v) // the same digits as in JavaScript
			all = append(all, string(number))
		}
	}
	return strings.Join(all, "\n")
}

// piecesOfEntry returns the words of the index for an entry.
func piecesOfEntry(collection int64, e summary.Entry) string {
	p := pieces{seen: map[[letters]rune]bool{}}
	p.text.WriteString(ofCollection(collection) + " ")
	p.add(fold(searchedText(e)))
	title := pieces{seen: map[[letters]rune]bool{}}
	title.add(fold(e.Title))
	for one := range strings.FieldsSeq(title.text.String()) {
		p.text.WriteString(ofTitle + one + " ")
	}
	return p.text.String()
}

// titleKey returns what puts titles in order, nearly as a view does: "The" does not count at the
// beginning, and "Part 2" comes before "Part 10".
func titleKey(title string) string {
	text := fold(summary.TitleOrder(title))
	var b strings.Builder
	for text != "" {
		end := strings.IndexFunc(text, func(r rune) bool { return r < '0' || r > '9' })
		if end < 0 {
			end = len(text)
		}
		if end > 0 {
			// A longer number is a larger one.
			digits := strings.TrimLeft(text[:end], "0")
			b.WriteByte(byte('0' + min(len(digits), 40)))
			b.WriteString(digits)
			text = text[end:]
			continue
		}
		if end = strings.IndexAny(text, "0123456789"); end < 0 {
			end = len(text)
		}
		b.WriteString(text[:end])
		text = text[end:]
	}
	return b.String()
}

// textIndexer puts the texts of entries into the index, in one transaction.
type textIndexer struct {
	ctx   context.Context
	q     *gen.Queries
	next  int64 // the number of the next row, or 0 if it is not known yet
	texts []string
	paths map[string]bool // of texts
}

// add returns the number of the row, which is there after flush.
func (x *textIndexer) add(collection int64, path string, e summary.Entry) (int64, error) {
	if x.paths[path] {
		// The entry takes the place of another one, whose row goes with it. So it has to be there.
		if err := x.flush(); err != nil {
			return 0, err
		}
	}
	if x.next == 0 {
		next, err := x.q.GetNextSummaryText(x.ctx)
		if err != nil {
			return 0, err
		}
		x.next, x.paths = next, map[string]bool{}
	}
	x.texts = append(x.texts, piecesOfEntry(collection, e))
	x.paths[path] = true
	x.next++
	return x.next - 1, nil
}

func (x *textIndexer) flush() error {
	if len(x.texts) == 0 {
		return nil
	}
	first, texts := x.next-int64(len(x.texts)), encoded(x.texts)
	x.texts = nil
	clear(x.paths)
	return x.q.AddSummaryTexts(x.ctx, gen.AddSummaryTextsParams{First: first, Texts: texts})
}

// textsAtOnce is how many entries of an older catalog get their rows in one transaction, so that
// others can write in between.
const textsAtOnce = 200

// IndexSummaries makes the index for the search in the summaries complete, if the catalog is from
// a version without one. Until it is done, a search goes through the entries one after another.
func (c *Catalog) IndexSummaries(ctx context.Context) error {
	for more := true; more; {
		err := c.store.WriteTx(ctx, func(q *gen.Queries) error {
			rows, err := q.ListSummariesWithoutText(ctx, textsAtOnce)
			if err != nil {
				return err
			}
			index := textIndexer{ctx: ctx, q: q}
			for _, r := range rows {
				e, err := toSummaryEntry(gen.CurrentSummary(r))
				if err != nil {
					return err
				}
				id, err := index.add(r.CollectionID, strconv.FormatInt(r.ID, 10), e.Entry)
				if err != nil {
					return err
				}
				if err := q.SetSummaryText(ctx, gen.SetSummaryTextParams{SearchID: &id, TitleKey: titleKey(e.Title), ID: r.ID}); err != nil {
					return err
				}
			}
			more = len(rows) == textsAtOnce
			return index.flush()
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// mergeTexts drops what was deleted from the index for the search, which SQLite keeps until it
// writes that part of the index anew. Each step writes about two megabytes, so that others can
// write in between.
func (c *Catalog) mergeTexts(ctx context.Context) error {
	const pages = 500
	for step, done := int64(-pages), false; !done; step = pages {
		err := c.store.WriteTx(ctx, func(q *gen.Queries) error {
			before, err := q.CountChanges(ctx)
			if err != nil {
				return err
			}
			if err := q.MergeSummaryTexts(ctx, step); err != nil {
				return err
			}
			after, err := q.CountChanges(ctx)
			done = after-before < 2 // as the manual of FTS5 says
			return err
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// SummarySearch says which entries to look for.
type SummarySearch struct {
	Text       string // as Search.Text
	Collection int64  // 0 for all
	// Tape is the number of a tape in the catalog that must have something of the entry, as
	// ViewedEntry.Tapes says it, or 0.
	Tape int64
	// Present leaves out what is not on the NAS any more.
	Present bool
	// Folder is a path. Only entries for it and for what is below it are found, "" for all.
	Folder string
}

func (s SummarySearch) has(e ViewedEntry) bool {
	return (s.Folder == "" || e.Path == s.Folder || strings.HasPrefix(e.Path, s.Folder+"/")) && (s.Tape == 0 || slices.Contains(e.Tapes, s.Tape)) && (!s.Present || e.OnNAS)
}

// PlainSearch returns a search with one space between its words, so that a view takes it apart as
// the catalog does. The two do not agree about two rare signs.
func PlainSearch(text string) string { return strings.Join(strings.FieldsFunc(text, isSpace), " ") }

// isSpace also has the sign for the byte order, which JavaScript takes for a space.
func isSpace(r rune) bool { return unicode.IsSpace(r) || r == '\ufeff' }

const (
	// fewEntries is how many entries a search loads and compares, all of them, before it sorts
	// them. If the index names more, so many match that it is better to go through all entries in
	// the order that is asked for, until there are enough.
	fewEntries = 1000
	// entriesAtOnce is how many it goes through at most for one answer. 50,000 entries with 600
	// letters each are 100 times as many as a page may take time for.
	entriesAtOnce = 1500
	// entriesPerStep is how many it loads at once on its way.
	entriesPerStep = 250
)

// summariesOf looks for entries of one collection.
type summariesOf struct {
	Tx
	words
	SummarySearch
	run int64
	// whole says that the index has all entries. Without that, nobody asks it.
	whole bool
	left  int // how many entries may still be read
}

func (t Tx) summariesOf(s SummarySearch, run int64) (*summariesOf, error) {
	w, err := parse(s.Text, s.Collection)
	if err != nil {
		return nil, err
	}
	without, err := t.q.HasSummariesWithoutText(t.ctx)
	return &summariesOf{Tx: t, words: w, SummarySearch: s, run: run, whole: without == 0, left: entriesAtOnce}, err
}

// few says whether the index names so few entries that all of them can be compared.
func (s *summariesOf) few(pieces string) (bool, error) {
	if !s.whole {
		return false, nil
	}
	n, err := s.q.CountSummaryTexts(s.ctx, gen.CountSummaryTextsParams{Pieces: pieces, Count: fewEntries + 1})
	return n <= fewEntries, err
}

// found is an entry with all words, and the folded title.
type foundSummary struct {
	ViewedEntry
	key     string // see titleKey
	inTitle bool   // the title alone has all words
}

// compare returns those of some rows that have all words.
func (s *summariesOf) compare(rows []gen.SummaryEntry) ([]foundSummary, error) {
	s.left -= len(rows)
	var found []foundSummary
	for _, r := range rows {
		e, err := toSummaryEntry(gen.CurrentSummary(r))
		if err != nil {
			return nil, err
		}
		if s.in(fold(searchedText(e.Entry))) {
			found = append(found, foundSummary{ViewedEntry: ViewedEntry{SummaryEntry: e}, key: cmp.Or(r.TitleKey, titleKey(e.Title)), inTitle: s.in(fold(e.Title))})
		}
	}
	return found, nil
}

// located fills in where the entries are, and leaves out those that the search does not want.
func (s *summariesOf) located(found []foundSummary) ([]foundSummary, error) {
	entries := make([]ViewedEntry, len(found))
	for i, f := range found {
		entries[i] = f.ViewedEntry
	}
	if err := s.places(entries); err != nil {
		return nil, err
	}
	wanted := found[:0]
	for i, f := range found {
		if f.ViewedEntry = entries[i]; s.has(f.ViewedEntry) {
			wanted = append(wanted, f)
		}
	}
	return wanted, nil
}

// FoundSummary is an entry that a search has found.
type FoundSummary struct {
	Collection int64
	ViewedEntry
}

type afterSummary struct {
	Search     string `json:"summaries"`
	Collection int64  `json:"collection"`
	Path       string `json:"path"`
}

// SearchSummaries returns the entries that have all words, by the number of their collection and
// then by path. A page can have fewer entries than the limit, even none, and still be followed
// by another one.
func (t Tx) SearchSummaries(s SummarySearch, page paging.Request) (none paging.Page[FoundSummary], err error) {
	w, err := parse(s.Text, s.Collection)
	if err != nil {
		return none, err
	}
	at := afterSummary{Search: fmt.Sprintf("%q %d %d %t %q", w.list, s.Collection, s.Tape, s.Present, s.Folder)}
	same := at.Search
	if err := page.After(&at); err != nil {
		return none, err
	}
	if at.Search != same {
		return none, fault.Invalid("cursor", "must be the next_cursor of the same search.")
	}
	all, err := t.q.ListSummaries(t.ctx)
	if err != nil {
		return none, err
	}
	result, left := paging.Fill[FoundSummary](page), entriesAtOnce
	for _, c := range all {
		if c.CollectionID < at.Collection || s.Collection != 0 && s.Collection != c.CollectionID {
			continue
		}
		if c.CollectionID != at.Collection {
			at.Collection, at.Path = c.CollectionID, ""
		}
		in := s
		in.Collection = c.CollectionID
		entries, err := t.summariesOf(in, c.Run)
		if err != nil {
			return none, err
		}
		entries.left = left
		few, err := entries.few(entries.blocks)
		if err != nil {
			return none, err
		}
		for more := true; more; {
			var rows []gen.SummaryEntry
			step := int64(entriesPerStep)
			if few {
				// Nearly all of them match, unless somebody wants only those in one place.
				if step = int64(page.Limit) + 1; s.Tape != 0 || s.Present || s.Folder != "" {
					step = fewEntries
				}
				rows, err = t.q.FindSummariesByPath(t.ctx, gen.FindSummariesByPathParams{Pieces: entries.blocks, Collection: c.CollectionID, Run: c.Run, After: at.Path, Count: step})
			} else {
				rows, err = t.summariesAfter(c.CollectionID, at.Path, step)
			}
			if err != nil {
				return none, err
			}
			more = len(rows) == int(step)
			found, err := entries.compare(rows)
			if err == nil {
				found, err = entries.located(found)
			}
			if err != nil {
				return none, err
			}
			for _, f := range found {
				at.Path = f.Path
				if !result.Add(FoundSummary{c.CollectionID, f.ViewedEntry}, at) {
					return result.Stop(at), nil
				}
			}
			if len(rows) > 0 {
				at.Path = rows[len(rows)-1].Path
			}
			if left = entries.left; left <= 0 {
				return result.Stop(at), nil
			}
		}
	}
	return result.End(), nil
}

func (t Tx) summariesAfter(collection int64, path string, limit int64) ([]gen.SummaryEntry, error) {
	rows, err := t.q.ListCurrentSummaries(t.ctx, gen.ListCurrentSummariesParams{Collection: collection, After: path, Count: limit})
	all := make([]gen.SummaryEntry, len(rows))
	for i, r := range rows {
		all[i] = gen.SummaryEntry(r)
	}
	return all, err
}

// SummaryThing is one thing that a summary describes, such as a game, with the versions of it
// that the search wants. What has no group is a thing of one version.
type SummaryThing struct {
	// Versions has those that the search has found first, and of both kinds those with a picture
	// first. The rest is in the order of the titles.
	Versions []ViewedEntry
	Found    int // how many of Versions the search has found
	// InTitle says that the title of a version has all words.
	InTitle bool
	key     string
}

// CompareThings puts things in order for somebody who has searched for them: those with all words
// in the title first, and then by title.
func CompareThings(a, b SummaryThing) int {
	first := func(t SummaryThing) int {
		if t.InTitle {
			return 0
		}
		return 1
	}
	return cmp.Or(cmp.Compare(first(a), first(b)), cmp.Compare(a.key, b.key), cmp.Compare(a.Versions[0].Path, b.Versions[0].Path))
}

// SummaryHits is what a search finds in the summary of one collection.
type SummaryHits struct {
	// Things are the first ones, in the order of CompareThings.
	Things []SummaryThing
	// Count is how many there are, and if More is true, there are more than that. The view of the
	// summary with the same search has as many; it knows neither SummarySearch.Present nor Folder.
	Count int
	More  bool
	// Partly says that the index of an older catalog is still being made, so that something can
	// be missing.
	Partly bool
}

// CountedThings is how far SummaryHits.Count goes.
const CountedThings = 100

// maxVersions is how many versions of one thing a SummaryThing has.
const maxVersions = 200

// FindThings looks for things in the summary of the collection that the search names, and
// returns at most as many as most.
func (t Tx) FindThings(search SummarySearch, most int) (none SummaryHits, err error) {
	about, err := t.Summary(search.Collection)
	if err != nil || about == nil || about.Run == 0 {
		return none, err
	}
	s, err := t.summariesOf(search, about.Run)
	if err != nil {
		return none, err
	}
	few, err := s.few(s.blocks)
	if err != nil {
		return none, err
	}
	things := thingsOf{summariesOf: s, most: most, counted: map[string]bool{}}
	if few {
		rows, err := t.q.FindSummariesByTitle(t.ctx, gen.FindSummariesByTitleParams{Pieces: s.blocks, Collection: s.Collection, Run: s.run, Count: fewEntries})
		if err == nil {
			err = things.take(rows, true)
		}
		if err != nil {
			return none, err
		}
	} else if err := things.ofMany(); err != nil {
		return none, err
	}
	hits := SummaryHits{Count: min(len(things.counted), CountedThings), More: things.more || len(things.counted) > CountedThings, Partly: !s.whole}
	hits.Things, err = things.best()
	return hits, err
}

// thingsOf collects the things of one collection.
type thingsOf struct {
	*summariesOf
	most    int
	counted map[string]bool
	more    bool // the count has ended before the entries did
	found   []foundSummary
	seen    map[int64]bool // the entries in found
	titles  map[string]bool
	all     map[string]bool
}

// thingKey is the same for all versions of a thing.
func thingKey(e summary.Entry) string {
	if e.Group != "" {
		return "g" + e.Group
	}
	return "p" + e.Path
}

// take keeps those of some rows that the search wants. count says whether they belong into the
// number of things.
func (s *thingsOf) take(rows []gen.SummaryEntry, count bool) error {
	for rows := range slices.Chunk(rows, entriesPerStep) {
		found, err := s.compare(rows)
		if err != nil {
			return err
		}
		if s.Tape == 0 && count {
			s.count(found)
		}
		if s.Folder != "" {
			found = slices.DeleteFunc(found, func(f foundSummary) bool { return f.Path != s.Folder && !strings.HasPrefix(f.Path, s.Folder+"/") })
		}
		if s.Tape != 0 || s.Present {
			// The view of a tape has what is on it, and nothing in a view says what is on the NAS.
			present := s.Present
			s.Present = false
			found, err = s.located(found)
			s.Present = present
			if err != nil {
				return err
			}
			if s.Tape != 0 && count {
				s.count(found)
			}
			found = slices.DeleteFunc(found, func(f foundSummary) bool { return !s.has(f.ViewedEntry) })
		}
		if s.seen == nil {
			s.seen, s.titles, s.all = map[int64]bool{}, map[string]bool{}, map[string]bool{}
		}
		for _, f := range found {
			if s.seen[f.ID] {
				continue
			}
			s.seen[f.ID] = true
			s.found = append(s.found, f)
			key := thingKey(f.Entry)
			s.all[key] = true
			if f.inTitle {
				s.titles[key] = true
			}
		}
	}
	return nil
}

func (s *thingsOf) count(found []foundSummary) {
	for _, f := range found {
		s.counted[thingKey(f.Entry)] = true
	}
}

// ofMany is for a search that so many entries may match that nobody wants to see them all. It
// looks for enough of those that come first, and counts as far as somebody can see at a glance.
func (s *thingsOf) ofMany() error {
	if !s.whole {
		s.more = true
		for after := ""; s.left > 0; {
			rows, err := s.summariesAfter(s.Collection, after, entriesPerStep)
			if err == nil {
				err = s.take(rows, true)
			}
			if err != nil || len(rows) < entriesPerStep {
				return err
			}
			after = rows[len(rows)-1].Path
		}
		return nil
	}
	// The entries with all words in the title come first.
	titles := query(s.list, s.Collection, ofTitle)
	few, err := s.few(titles)
	if err != nil {
		return err
	}
	if few {
		rows, err := s.q.FindSummariesByTitle(s.ctx, gen.FindSummariesByTitleParams{Pieces: titles, Collection: s.Collection, Run: s.run, Count: fewEntries})
		if err == nil {
			err = s.take(rows, true)
		}
		if err != nil {
			return err
		}
	}
	// Those that the index names match nearly always, so it does not take many to count to 100.
	s.left = entriesAtOnce
	for after := int64(0); len(s.counted) <= CountedThings; {
		if s.left <= 0 {
			s.more = true
			break
		}
		rows, err := s.q.FindSummaries(s.ctx, gen.FindSummariesParams{Pieces: s.blocks, After: after, Collection: s.Collection, Run: s.run, Count: entriesPerStep})
		if err == nil {
			err = s.take(rows, true)
		}
		if err != nil {
			return err
		}
		if len(rows) < entriesPerStep {
			break
		}
		after = value(rows[len(rows)-1].SearchID)
	}
	if few && len(s.titles) >= s.most {
		return nil
	}
	// The rest comes by title. What is too far behind stays out, as if it came later.
	s.left = entriesAtOnce
	for at, after := "", int64(0); s.left > 0; {
		rows, err := s.q.ListSummariesByTitle(s.ctx, gen.ListSummariesByTitleParams{Collection: s.Collection, Run: s.run, Title: at, After: after, Count: entriesPerStep})
		if err == nil {
			err = s.take(rows, false)
		}
		if err != nil || len(rows) < entriesPerStep || len(s.titles) >= s.most || few && len(s.all) >= s.most {
			return err
		}
		last := rows[len(rows)-1]
		at, after = last.TitleKey, last.ID
	}
	return nil
}

// best returns the first things of those that were found, with all of their versions.
func (s *thingsOf) best() ([]SummaryThing, error) {
	// The first entry of a thing says where it comes.
	slices.SortStableFunc(s.found, func(a, b foundSummary) int {
		return CompareThings(SummaryThing{Versions: []ViewedEntry{a.ViewedEntry}, InTitle: a.inTitle, key: a.key}, SummaryThing{Versions: []ViewedEntry{b.ViewedEntry}, InTitle: b.inTitle, key: b.key})
	})
	var things []SummaryThing
	at := map[string]int{}
	for _, f := range s.found {
		key := thingKey(f.Entry)
		i, there := at[key]
		if !there {
			if len(things) == s.most {
				continue
			}
			i = len(things)
			at[key] = i
			things = append(things, SummaryThing{InTitle: f.inTitle, key: f.key})
		}
		if len(things[i].Versions) < maxVersions {
			things[i].Versions = append(things[i].Versions, f.ViewedEntry)
		}
	}
	for i := range things {
		if err := s.complete(&things[i]); err != nil {
			return nil, err
		}
	}
	return things, nil
}

// complete adds the versions of a thing that the search has not found, and says where all of them
// are.
func (s *thingsOf) complete(thing *SummaryThing) error {
	if group := thing.Versions[0].Group; group != "" {
		rows, err := s.q.ListCurrentSummariesOfGroup(s.ctx, gen.ListCurrentSummariesOfGroupParams{Collection: s.Collection, GroupKey: group, Count: maxVersions})
		if err != nil {
			return err
		}
		there := map[int64]bool{}
		for _, v := range thing.Versions {
			there[v.ID] = true
		}
		for _, r := range rows {
			if there[r.ID] {
				continue
			}
			e, err := toSummaryEntry(r)
			if err != nil {
				return err
			}
			thing.Versions = append(thing.Versions, ViewedEntry{SummaryEntry: e})
		}
	}
	if err := s.places(thing.Versions); err != nil {
		return err
	}
	thing.Versions = slices.DeleteFunc(thing.Versions, func(v ViewedEntry) bool { return !s.has(v) })
	matches := map[int64]bool{}
	for _, v := range thing.Versions {
		if s.in(fold(searchedText(v.Entry))) {
			matches[v.ID] = true
		}
	}
	thing.Found = len(matches)
	last := func(yes bool) int {
		if yes {
			return 1
		}
		return 0
	}
	slices.SortStableFunc(thing.Versions, func(a, b ViewedEntry) int {
		return cmp.Or(cmp.Compare(last(!matches[a.ID]), last(!matches[b.ID])), cmp.Compare(last(a.PictureHash == nil), last(b.PictureHash == nil)),
			cmp.Compare(titleKey(a.Title), titleKey(b.Title)), cmp.Compare(a.Path, b.Path))
	})
	return nil
}
