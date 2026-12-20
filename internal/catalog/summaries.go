package catalog

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary"
)

// This file keeps what the exporter of a collection says about its files and folders. The
// package collection/describing asks the exporter and decides when something is stored.
//
// The entries of a new run are stored beside the old ones, in transactions that take some
// milliseconds each, and count from one short transaction on, all together. So other writers
// do not wait, and whatever ends the process leaves the old entries or the new ones.

// Summary is what the catalog has about the summary of a collection besides its entries.
type Summary struct {
	Collection int64
	// Run is the number of the run whose entries count, or 0 if there was no good one. The
	// rest until ProblemCount is about this run.
	Run         int64
	At          time.Time // when the answer was complete
	Reason      string    // summary.ForWrite or summary.ForUpdate
	Took        time.Duration
	Address     string // of Exporter, which is another one if the settings have changed since
	Exporter    summary.Program
	GeneratedAt time.Time // At, if the exporter does not say it
	Entry       summary.Noun
	Fields      []summary.Field
	Entries     int64 // without Kept
	Kept        int64 // from earlier runs, for what is only on tape
	Things      int64 // of Entries and Kept, if all versions of one thing count as one
	Pictures    int64 // of Entries, how many have a picture
	WithoutPath int64 // entries whose path the collection does not have
	LeftOut     int64 // entries that break a rule of the contract
	// PicturesLeftOut counts pictures that an entry names and that could not be used when the
	// answer came: they were missing, too large or of another type.
	PicturesLeftOut int64
	ItemsWithout    int64 // items on the NAS without an entry
	TextBytes       int64 // of all entries
	Problems        []summary.Problem
	ProblemCount    int64 // Problems has only the first of them
	// Failure is the last run, if it was not good.
	Failure *SummaryFailure
}

// SummaryFailure is a run that has changed no entry.
type SummaryFailure struct {
	At      time.Time
	Reason  string // as Summary.Reason
	Took    time.Duration
	Message string // a sentence for the user
}

// SummaryEntry says what a file or folder of a collection is.
type SummaryEntry struct {
	ID int64
	// Path in summary.Entry is that of the catalog, also if the exporter has written it in
	// another Unicode form.
	summary.Entry
	// File or Folder is what the path stands for. The other one is 0.
	File, Folder int64
	// Kept means that the last run did not have the entry. It stays because its path is gone
	// from the NAS, and a tape has content of it.
	Kept bool
	// PictureHash is the SHA-256 of the picture as the exporter sent it, or nil.
	// Not every one could be made small; preview.Entries has those that were.
	PictureHash *SHA256
}

// Called returns what one entry and several are called, such as "game" and "versions of games" if
// some of the entries are versions of one thing.
func (s Summary) Called() (one, many string) {
	if s.Things < s.Entries+s.Kept {
		return s.Entry.One, "versions of " + s.Entry.Many
	}
	return s.Entry.One, s.Entry.Many
}

func toSummary(r gen.Summary) (Summary, error) {
	s := Summary{
		Collection: r.CollectionID, Run: r.Run, Reason: r.Reason, Took: time.Duration(r.TookMs) * time.Millisecond,
		Address: r.Address, Exporter: summary.Program{Name: r.Exporter, Version: r.ExporterVersion}, Entry: summary.Noun{One: r.EntryOne, Many: r.EntryMany},
		Entries: r.Entries, Kept: r.Kept, Things: r.Things, Pictures: r.Pictures, WithoutPath: r.WithoutPath, LeftOut: r.LeftOut, PicturesLeftOut: r.PicturesLeftOut,
		ItemsWithout: r.ItemsWithout, TextBytes: r.TextBytes, ProblemCount: r.ProblemCount,
	}
	if r.Run != 0 {
		s.At, s.GeneratedAt = time.Unix(r.At, 0), time.Unix(r.GeneratedAt, 0)
	}
	if r.FailedAt != 0 {
		s.Failure = &SummaryFailure{time.Unix(r.FailedAt, 0), r.FailedReason, time.Duration(r.FailedTookMs) * time.Millisecond, r.Failure}
	}
	var problems []storedProblem
	err := errors.Join(json.Unmarshal([]byte(r.Fields), &s.Fields), json.Unmarshal([]byte(r.Problems), &problems))
	for _, p := range problems {
		s.Problems = append(s.Problems, summary.Problem(p))
	}
	return s, err
}

// storedProblem is summary.Problem in the catalog.
type storedProblem struct {
	Line   int    `json:"line,omitempty"`
	File   string `json:"file,omitempty"`
	Reason string `json:"reason"`
}

// Summary returns what there is about the summary of a collection, or nil if its exporter
// was never asked.
func (t Tx) Summary(collection int64) (*Summary, error) {
	r, err := t.q.GetSummary(t.ctx, collection)
	if err != nil {
		return nil, ignoreMissing(err)
	}
	s, err := toSummary(r)
	return &s, err
}

// Summary is Tx.Summary in a transaction of its own.
func (c *Catalog) Summary(ctx context.Context, collection int64) (*Summary, error) {
	return In(ctx, c.store.Read()).Summary(collection)
}

// SummaryTexts returns how many bytes all summaries have, for the room that a copy of the
// catalog takes.
func (t Tx) SummaryTexts() (int64, error) { return t.q.SumSummaryTexts(t.ctx) }

func encoded(v any) string {
	text, err := json.Marshal(v)
	if err != nil {
		panic(err) // the types of this file cannot fail
	}
	return string(text)
}

// listed is encoded with [] for nil.
func listed[T any](all []T) string {
	if all == nil {
		return "[]"
	}
	return encoded(all)
}

// named is encoded with {} for nil.
func named[T any](all map[string]T) string {
	if all == nil {
		return "{}"
	}
	return encoded(all)
}

// SummaryRun stores the entries of a new run. Only one may be at work for a collection.
type SummaryRun struct {
	Run        int64
	Collection int64
	c          *Catalog
	before     int64 // the run whose entries count until Finish
	odd        map[oddFolder]map[string][]string
}

// oddFolder is a folder, and whether its files or its folders are meant.
type oddFolder struct {
	dir   int64
	files bool
}

// summaryAtOnce is how many entries a transaction stores. It takes about 20 ms on a computer
// of 2026, so that other writers wait for a moment only.
const summaryAtOnce = 200

// NewSummaryRun begins a run. Rows of one that was interrupted must be gone; see
// DropSummaryRuns.
func (c *Catalog) NewSummaryRun(ctx context.Context, collection int64) (*SummaryRun, error) {
	r := &SummaryRun{Collection: collection, c: c, odd: map[oddFolder]map[string][]string{}}
	err := c.store.ReadTx(ctx, func(q *gen.Queries) error {
		row, err := q.GetSummary(ctx, collection)
		if ignoreMissing(err) != nil {
			return err
		}
		last, err := q.GetLastSummaryRun(ctx, collection)
		r.before, r.Run = row.Run, max(row.Run, last)+1
		return err
	})
	return r, err
}

// Add stores entries. Those whose path the collection does not have are only counted. A path
// is compared byte by byte first. If there is none, it can be one that differs only in its
// Unicode form, because a Mac writes "é" as two characters; but only if exactly one does.
//
// The collection has a path if it is on the NAS, or if a tape has content of it.
func (r *SummaryRun) Add(ctx context.Context, entries []SummaryEntry) (without int, err error) {
	for len(entries) > 0 {
		n := min(len(entries), summaryAtOnce)
		unmatched := 0
		err := r.c.store.WriteTx(ctx, func(q *gen.Queries) error {
			unmatched = 0
			m := matcher{SummaryRun: r, ctx: ctx, q: q, dirs: map[string]gen.Dir{}}
			index := textIndexer{ctx: ctx, q: q}
			for _, e := range entries[:n] {
				found, err := m.find(e.Path)
				if err != nil {
					return err
				}
				if found == nil {
					unmatched++
					continue
				}
				params := gen.AddSummaryEntryParams{
					CollectionID: r.Collection, Run: r.Run, Path: found.path, FileID: pointer(found.file), DirID: pointer(found.dir),
					Title: e.Title, Subtitle: e.Subtitle, Year: int64(e.Year), Description: e.Description, Picture: e.Picture,
					Tags: listed(e.Tags), Fields: named(e.Fields), Links: named(e.Links), GroupKey: e.Group, Edition: e.Edition, TitleKey: titleKey(e.Title),
				}
				// An entry that says the same as before needs no new text in the index.
				if r.before != 0 {
					params.SearchID, err = q.FindSameSummaryText(ctx, gen.FindSameSummaryTextParams{
						CollectionID: r.Collection, Run: r.before, Path: params.Path, Title: params.Title, Subtitle: params.Subtitle, Year: params.Year,
						Description: params.Description, Tags: params.Tags, Fields: params.Fields, Edition: params.Edition,
					})
					if ignoreMissing(err) != nil {
						return err
					}
				}
				if params.SearchID == nil {
					id, err := index.add(r.Collection, params.Path, e.Entry)
					if err != nil {
						return err
					}
					params.SearchID = &id
				}
				if e.PictureHash != nil {
					params.PictureSha256 = e.PictureHash[:]
				}
				if err := q.AddSummaryEntry(ctx, params); err != nil {
					return err
				}
			}
			return index.flush()
		})
		if err != nil {
			return without, err
		}
		without += unmatched
		entries = entries[n:]
	}
	return without, nil
}

// matcher finds the paths of entries in one transaction.
type matcher struct {
	*SummaryRun
	ctx  context.Context
	q    *gen.Queries
	dirs map[string]gen.Dir // by path; one without an ID does not exist
}

// place is a path of the catalog, and the row for it.
type place struct {
	path      string
	file, dir int64
}

func (m *matcher) find(path string) (*place, error) {
	found, err := m.at(path)
	if found != nil || err != nil || isASCII(path) {
		// The few signs that are no ASCII and become ASCII are in no name that somebody types.
		return found, err
	}
	var all []*place
	if _, err := m.similar("", path, func(p *place) bool {
		all = append(all, p)
		return len(all) < 2
	}); err != nil || len(all) != 1 {
		return nil, err
	}
	return all[0], nil
}

func isASCII(text string) bool {
	for i := range len(text) {
		if text[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func (m *matcher) dir(path string) (gen.Dir, error) {
	if d, ok := m.dirs[path]; ok {
		return d, nil
	}
	var d gen.Dir
	var err error
	if path == "" {
		d, err = m.q.GetRootDir(m.ctx, m.Collection)
	} else {
		folder, name := split(path)
		var above gen.Dir
		if above, err = m.dir(folder); err == nil && above.ID != 0 {
			d, err = m.q.FindDir(m.ctx, gen.FindDirParams{ParentID: &above.ID, Name: name})
		}
	}
	if err = ignoreMissing(err); err == nil {
		m.dirs[path] = d
	}
	return d, err
}

// at returns what is at exactly this path, or nil. If it was a file and is a folder now, or
// the other way round, what is on the NAS counts.
func (m *matcher) at(path string) (*place, error) {
	folder, name := split(path)
	above, err := m.dir(folder)
	if err != nil || above.ID == 0 {
		return nil, err
	}
	d, err := m.dir(path)
	if err != nil {
		return nil, err
	}
	if d.Files > 0 {
		return &place{path: path, dir: d.ID}, nil
	}
	f, err := m.q.FindFile(m.ctx, gen.FindFileParams{DirID: above.ID, Name: name})
	if ignoreMissing(err) != nil {
		return nil, err
	}
	if f.ID != 0 {
		held := f.Nas == 0
		if !held {
			if held, err = fileOnTape(m.ctx, m.q, f.ID); err != nil {
				return nil, err
			}
		}
		if held {
			return &place{path: path, file: f.ID}, nil
		}
	}
	if d.ID == 0 {
		return nil, nil
	}
	held, err := dirOnTape(m.ctx, m.q, d.ID)
	if err != nil || !held {
		return nil, err
	}
	return &place{path: path, dir: d.ID}, nil
}

// similar hands out everything in a folder and below it whose path has the same letters as
// rest, until yield returns false, and then more is false.
func (m *matcher) similar(folder, rest string, yield func(*place) bool) (more bool, err error) {
	above, err := m.dir(folder)
	if err != nil || above.ID == 0 {
		return true, err
	}
	first, rest, inside := strings.Cut(rest, "/")
	names, err := m.names(above.ID, first, !inside)
	if err != nil {
		return false, err
	}
	for _, name := range names {
		path := join(folder, name)
		if inside {
			if more, err := m.similar(path, rest, yield); err != nil || !more {
				return more, err
			}
			continue
		}
		found, err := m.at(path)
		if err != nil || found != nil && !yield(found) {
			return false, err
		}
	}
	return true, nil
}

const (
	// maxOddNames is how many names with letters beyond ASCII are compared in one folder.
	// Nobody has more; an exporter could keep tapeshelf busy for hours otherwise.
	maxOddNames = 200_000
	// maxOddFolders is for how many folders they are kept in memory.
	maxOddFolders = 64
)

// names returns the names in a folder that differ from name at most in their Unicode form.
func (m *matcher) names(dir int64, name string, files bool) ([]string, error) {
	if isASCII(name) {
		return []string{name}, nil
	}
	all := m.SummaryRun.oddNames(oddFolder{dir, false})
	if all == nil {
		list, err := m.q.ListDirsOddlyNamed(m.ctx, gen.ListDirsOddlyNamedParams{Parent: &dir, Count: maxOddNames})
		if err != nil {
			return nil, err
		}
		all = m.SummaryRun.keepOdd(oddFolder{dir, false}, list)
	}
	key := norm.NFC.String(name)
	found := all[key]
	if !files {
		return found, nil
	}
	if all = m.SummaryRun.oddNames(oddFolder{dir, true}); all == nil {
		list, err := m.q.ListFilesOddlyNamed(m.ctx, gen.ListFilesOddlyNamedParams{Dir: dir, Count: maxOddNames})
		if err != nil {
			return nil, err
		}
		all = m.SummaryRun.keepOdd(oddFolder{dir, true}, list)
	}
	both := append([]string{}, found...)
	for _, name := range all[key] {
		if !slices.Contains(both, name) { // it was a file once and a folder at another time
			both = append(both, name)
		}
	}
	return both, nil
}

func (r *SummaryRun) oddNames(folder oddFolder) map[string][]string { return r.odd[folder] }

// keepOdd keeps the names of a folder by their usual form. They can be out of date some
// transactions later, so whoever uses one looks whether it is there.
func (r *SummaryRun) keepOdd(folder oddFolder, names []string) map[string][]string {
	if len(r.odd) == maxOddFolders {
		clear(r.odd)
	}
	all := make(map[string][]string, len(names))
	for _, name := range names {
		key := norm.NFC.String(name)
		all[key] = append(all[key], name)
	}
	r.odd[folder] = all
	return all
}

// fileOnTape says whether a tape has any version of a file, under whatever path. A lost tape
// counts too: it may be found again.
func fileOnTape(ctx context.Context, q *gen.Queries, file int64) (bool, error) {
	on, err := q.FileIsOnTape(ctx, file)
	return on != 0, ignoreMissing(err)
}

// dirOnTape says the same of a folder and everything below it.
func dirOnTape(ctx context.Context, q *gen.Queries, dir int64) (bool, error) {
	tapes, err := q.ListTapesOfDirs(ctx, []int64{dir})
	if err != nil || len(tapes) > 0 {
		return len(tapes) > 0, err
	}
	_, err = q.FindFileOnTapeBelow(ctx, dir)
	return err == nil, ignoreMissing(err)
}

// entryOnTape is for an entry. gone says whether its path is gone from the NAS.
func entryOnTape(ctx context.Context, q *gen.Queries, file, dir *int64) (gone, on bool, err error) {
	if file != nil {
		f, err := q.GetFile(ctx, *file)
		if err != nil {
			return false, false, err
		}
		on, err = fileOnTape(ctx, q, *file)
		return f.File.Nas != 0, on, err
	}
	d, err := q.GetDir(ctx, value(dir))
	if err != nil {
		return false, false, err
	}
	on, err = dirOnTape(ctx, q, d.ID)
	return d.Files == 0, on, err
}

// Keep takes over the entries that the run does not have although a tape has content of
// them, if their paths are gone from the NAS: nobody can ask for them again. Call it after
// the last Add. picture is called for each picture that stays, before the entry is stored.
func (r *SummaryRun) Keep(ctx context.Context, picture func(SHA256) error) error {
	if r.before == 0 {
		return nil
	}
	for after, more := "", true; more; {
		err := r.c.store.WriteTx(ctx, func(q *gen.Queries) error {
			rows, err := q.ListSummaryEntriesNotIn(ctx, gen.ListSummaryEntriesNotInParams{
				Collection: r.Collection, Run: r.before, Other: r.Run, After: after, Count: summaryAtOnce,
			})
			if err != nil {
				return err
			}
			for _, o := range rows {
				gone, on, err := entryOnTape(ctx, q, o.FileID, o.DirID)
				if err != nil {
					return err
				}
				if !gone || !on {
					continue
				}
				if hash := hashOf(o.PictureSha256); hash != nil {
					if err := picture(*hash); err != nil {
						return err
					}
				}
				if err := q.KeepSummaryEntry(ctx, gen.KeepSummaryEntryParams{Run: r.Run, ID: o.ID}); err != nil {
					return err
				}
			}
			if more = len(rows) == summaryAtOnce; more {
				after = rows[len(rows)-1].Path
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// Paths calls each for the paths of the entries of the run, also the kept ones.
func (r *SummaryRun) Paths(ctx context.Context, each func(path string)) error {
	for after := ""; ; {
		paths, err := r.c.store.Read().ListSummaryEntryPaths(ctx, gen.ListSummaryEntryPathsParams{
			Collection: r.Collection, Run: r.Run, After: after, Count: 10_000,
		})
		if err != nil {
			return err
		}
		for _, path := range paths {
			each(path)
		}
		if len(paths) < 10_000 {
			return nil
		}
		after = paths[len(paths)-1]
	}
}

// Finish makes the entries of the run those that count. s says everything about the run but
// Collection, Run and the numbers of entries that the catalog knows. still is called in the
// same transaction, and an error of it means that the old entries stay.
func (r *SummaryRun) Finish(ctx context.Context, s Summary, still func(Tx) error) error {
	// Before the transaction, because it reads every row. Only this run changes them.
	n, err := r.c.store.Read().CountSummaryEntries(ctx, gen.CountSummaryEntriesParams{CollectionID: r.Collection, Run: r.Run})
	if err != nil {
		return err
	}
	problems := make([]storedProblem, len(s.Problems))
	for i, p := range s.Problems {
		problems[i] = storedProblem(p)
	}
	return r.c.store.WriteTx(ctx, func(q *gen.Queries) error {
		if err := still(In(ctx, q)); err != nil {
			return err
		}
		return q.SetSummary(ctx, gen.SetSummaryParams{
			CollectionID: r.Collection, Run: r.Run, At: s.At.Unix(), Reason: s.Reason, TookMs: s.Took.Milliseconds(),
			Address: s.Address, Exporter: s.Exporter.Name, ExporterVersion: s.Exporter.Version, GeneratedAt: s.GeneratedAt.Unix(),
			EntryOne: s.Entry.One, EntryMany: s.Entry.Many, Fields: listed(s.Fields),
			Entries: n.Entries, Kept: n.Kept, Pictures: n.Pictures, WithoutPath: s.WithoutPath, LeftOut: s.LeftOut,
			ItemsWithout: s.ItemsWithout, TextBytes: n.TextBytes, Problems: listed(problems), ProblemCount: s.ProblemCount,
			PicturesLeftOut: s.PicturesLeftOut, Things: n.Things,
		})
	})
}

// DropSummaryRuns deletes the entries of a collection that do not count: those of the run
// before the last good one, and what an interrupted run has left. Nothing may store a run of
// the collection at the same time.
func (c *Catalog) DropSummaryRuns(ctx context.Context, collection int64) error {
	before, err := c.store.Read().CountDifferentTexts(ctx)
	if err != nil {
		return err
	}
	for deleted := int64(summaryAtOnce); deleted == summaryAtOnce; {
		err := c.store.WriteTx(ctx, func(q *gen.Queries) error {
			row, err := q.GetSummary(ctx, collection)
			if ignoreMissing(err) != nil {
				return err
			}
			deleted, err = q.DeleteOtherSummaryRuns(ctx, gen.DeleteOtherSummaryRunsParams{Collection: collection, Run: row.Run, Count: summaryAtOnce})
			return err
		})
		if err != nil {
			return err
		}
	}
	texts, err := c.store.Read().CountDifferentTexts(ctx)
	if err != nil || (before-texts)*8 <= texts {
		return err
	}
	return c.mergeTexts(ctx)
}

// SummaryFailed stores that a run has failed. The entries stay. still is as in Finish.
func (c *Catalog) SummaryFailed(ctx context.Context, collection int64, f SummaryFailure, still func(Tx) error) error {
	return c.store.WriteTx(ctx, func(q *gen.Queries) error {
		if err := still(In(ctx, q)); err != nil {
			return err
		}
		return q.SetSummaryFailure(ctx, gen.SetSummaryFailureParams{
			CollectionID: collection, FailedAt: f.At.Unix(), FailedReason: f.Reason, FailedTookMs: f.Took.Milliseconds(), Failure: f.Message,
		})
	})
}

// EndSummary is for a collection that has no exporter any more: the entries of which a tape
// has content stay, as kept ones, and the others go. It can be interrupted and called again.
func (c *Catalog) EndSummary(ctx context.Context, collection int64) error {
	if err := c.DropSummaryRuns(ctx, collection); err != nil {
		return err
	}
	run := int64(0)
	for after, more := "", true; more; {
		err := c.store.WriteTx(ctx, func(q *gen.Queries) error {
			row, err := q.GetSummary(ctx, collection)
			if err != nil {
				more = false
				return ignoreMissing(err)
			}
			run = row.Run
			rows, err := q.ListSummaryEntriesNotIn(ctx, gen.ListSummaryEntriesNotInParams{
				Collection: collection, Run: run, Other: -1, After: after, Count: summaryAtOnce,
			})
			if err != nil {
				return err
			}
			for _, o := range rows {
				_, on, err := entryOnTape(ctx, q, o.FileID, o.DirID)
				if err != nil {
					return err
				}
				if on {
					err = q.SetSummaryEntryKept(ctx, o.ID)
				} else {
					err = q.DeleteSummaryEntry(ctx, o.ID)
				}
				if err != nil {
					return err
				}
			}
			if more = len(rows) == summaryAtOnce; more {
				after = rows[len(rows)-1].Path
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return c.store.WriteTx(ctx, func(q *gen.Queries) error {
		n, err := q.CountSummaryEntries(ctx, gen.CountSummaryEntriesParams{CollectionID: collection, Run: run})
		if err != nil {
			return err
		}
		if n.Entries+n.Kept == 0 {
			return q.DeleteSummary(ctx, collection)
		}
		return q.SetSummaryKept(ctx, gen.SetSummaryKeptParams{Kept: n.Kept, Things: n.Things, Pictures: n.Pictures, TextBytes: n.TextBytes, CollectionID: collection})
	})
}

func toSummaryEntry(r gen.CurrentSummary) (SummaryEntry, error) {
	e := SummaryEntry{
		ID: r.ID, File: value(r.FileID), Folder: value(r.DirID), Kept: r.Kept != 0, PictureHash: hashOf(r.PictureSha256),
		Entry: summary.Entry{Path: r.Path, Title: r.Title, Subtitle: r.Subtitle, Year: int(r.Year), Description: r.Description, Picture: r.Picture, Group: r.GroupKey, Edition: r.Edition},
	}
	err := errors.Join(json.Unmarshal([]byte(r.Tags), &e.Tags), json.Unmarshal([]byte(r.Fields), &e.Fields), json.Unmarshal([]byte(r.Links), &e.Links))
	if err != nil {
		return e, fmt.Errorf("decode the summary entry %d: %w", r.ID, err)
	}
	// JSON does not say that a list has only texts.
	for name, v := range e.Fields {
		if list, ok := v.([]any); ok {
			texts := make([]string, len(list))
			for i, one := range list {
				texts[i], _ = one.(string)
			}
			e.Fields[name] = texts
		}
	}
	return e, nil
}

// SummaryEntries returns the entries of a collection that come after a path, byte by byte,
// or the first ones for "".
func (c *Catalog) SummaryEntries(ctx context.Context, collection int64, after string, limit int) ([]SummaryEntry, error) {
	rows, err := c.store.Read().ListCurrentSummaries(ctx, gen.ListCurrentSummariesParams{Collection: collection, After: after, Count: int64(limit)})
	entries := make([]SummaryEntry, len(rows))
	for i, r := range rows {
		one, failed := toSummaryEntry(r)
		entries[i], err = one, cmp.Or(err, failed)
	}
	return entries, err
}

// SummaryPicture is the picture of an entry.
type SummaryPicture struct {
	Path, Title string // of the entry
	Name        string // in the bundle
	Hash        SHA256 // as SummaryEntry.PictureHash
}

// SummaryPictures returns the pictures of the entries that come after a path, as
// SummaryEntries does. Several entries can have the same one.
func (c *Catalog) SummaryPictures(ctx context.Context, collection int64, after string, limit int) ([]SummaryPicture, error) {
	rows, err := c.store.Read().ListCurrentPictures(ctx, gen.ListCurrentPicturesParams{Collection: collection, After: after, Count: int64(limit)})
	list := make([]SummaryPicture, len(rows))
	for i, r := range rows {
		list[i] = SummaryPicture{r.Path, r.Title, r.Picture, SHA256(r.PictureSha256)}
	}
	return list, err
}

// SummaryEntry returns the entry for a path, or nil.
func (c *Catalog) SummaryEntry(ctx context.Context, collection int64, path string) (*SummaryEntry, error) {
	row, err := c.store.Read().FindCurrentSummary(ctx, gen.FindCurrentSummaryParams{CollectionID: collection, Path: path})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	e, err := toSummaryEntry(row)
	return &e, err
}

// SummaryVersions returns the entries of a collection with a group, which are versions of one
// thing, in no order.
func (c *Catalog) SummaryVersions(ctx context.Context, collection int64, group string, limit int) ([]SummaryEntry, error) {
	rows, err := c.store.Read().ListCurrentSummariesOfGroup(ctx, gen.ListCurrentSummariesOfGroupParams{Collection: collection, GroupKey: group, Count: int64(limit)})
	if err != nil {
		return nil, err
	}
	entries := make([]SummaryEntry, len(rows))
	for i, r := range rows {
		if entries[i], err = toSummaryEntry(r); err != nil {
			return nil, err
		}
	}
	return entries, nil
}

// PresentItem is an item with files on the NAS.
type PresentItem struct {
	Path    string
	Bytes   int64
	Changed time.Time // the newest of its files
}

// PresentItems calls each for the items of a collection with files on the NAS, the oldest
// first.
func (c *Catalog) PresentItems(ctx context.Context, collection int64, each func(PresentItem) error) error {
	for after := int64(0); ; {
		var rows []gen.Item
		var found []PresentItem
		err := c.store.ReadTx(ctx, func(q *gen.Queries) (err error) {
			rows, err = q.ListPresentItems(ctx, gen.ListPresentItemsParams{Collection: collection, After: after, Count: summaryAtOnce})
			if err != nil {
				return err
			}
			items, err := toItems(ctx, q, rows)
			if err != nil {
				return err
			}
			for i, r := range rows {
				var at int64
				if r.Name != "" {
					at, err = q.GetFileTime(ctx, gen.GetFileTimeParams{DirID: r.DirID, Name: r.Name})
				} else {
					at, err = q.GetLastFileTimeBelow(ctx, gen.GetLastFileTimeBelowParams{Dir: r.DirID, Item: r.ID})
				}
				if err != nil {
					return err
				}
				found = append(found, PresentItem{items[i].Path, r.Bytes, time.Unix(0, at)})
			}
			return nil
		})
		if err != nil {
			return err
		}
		for _, item := range found {
			if err := each(item); err != nil {
				return err
			}
		}
		if len(rows) < summaryAtOnce {
			return nil
		}
		after = rows[len(rows)-1].ID
	}
}
