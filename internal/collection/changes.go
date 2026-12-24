package collection

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// Changes of the NAS are what it has and the tapes do not know yet. docs/product.md,
// "What changed", says what counts, and why.

// NASChanges is the difference between the NAS and the tapes, as of the last scans.
type NASChanges struct {
	// ScannedAt is when the newest scan began that went to its end. It is nil before
	// the first one.
	ScannedAt *time.Time
	Amounts   // of all collections together
	// NotInCollection is what no collection has and what is not left out on purpose.
	NotInCollection Unassigned
	Collections     []CollectionChanges
}

// Amounts are the sums of changes.
type Amounts struct {
	// NewOrChanged are the files on the NAS that no tape has as they are now, without those
	// that the user keeps for later.
	NewOrChanged catalog.Amount
	// Items are those that NewOrChanged belong to.
	Items int64
	catalog.GoneTotals
}

// CollectionChanges are the changes of one collection.
type CollectionChanges struct {
	Collection *Collection
	// ScannedAt is the time at which all folders of the collection had been seen. It
	// is before NASChanges.ScannedAt if the last scan could not judge one of them, and
	// nil if a folder was never seen completely.
	ScannedAt *time.Time
	// Since is when a tape of the collection was written the last time. What was moved
	// or deleted counts if no scan had seen it by then. It is nil if there is no tape
	// that counts, and then everything does.
	Since *time.Time
	Amounts
	// Later is what the user keeps for later. It is not among NewOrChanged.
	Later catalog.ItemAmount
}

// Unassigned are the folders that belong to nobody.
type Unassigned struct {
	// Amount is what is known of all of them.
	catalog.Amount
	// Folders are the largest ones, at most maxUnassigned. More is how many others
	// there are.
	Folders []UnassignedFolder
	More    int
	// Loose are the files directly in the storage folder. No collection can have them
	// there, and nobody can leave them out, so there is nothing to decide about them.
	Loose catalog.Amount
	// Storage is the storage folder, in which the paths of Folders are.
	Storage string
}

const maxUnassigned = 100

// UnassignedFolder is a folder of which no collection has the files.
type UnassignedFolder struct {
	Path string // absolute
	// Whole means that nothing in the folder belongs to a collection or is left out.
	// Otherwise this is only what is left over there, such as the files directly in it.
	Whole bool
	// Amount is nil if no scan has looked into the folder, as on a cloud mount.
	Amount *catalog.Amount
	// ScannedAt is when that scan began. It can be an old one, if the share did not
	// answer since then.
	ScannedAt *time.Time
}

// Changes returns what the NAS has and the tapes do not know yet.
func (c *Collections) Changes(ctx context.Context) (*NASChanges, error) {
	places, err := c.folders.Places(ctx)
	if err != nil {
		return nil, err
	}
	var all *NASChanges
	err = c.store.ReadTx(ctx, func(q *gen.Queries) error {
		s, err := c.load(ctx, q)
		if err != nil {
			return err
		}
		all = &NASChanges{Collections: make([]CollectionChanges, len(s.rows))}
		if err := s.changes(all.Collections); err != nil {
			return err
		}
		for _, one := range all.Collections {
			all.add(one.Amounts)
		}
		stats, err := s.tx.FolderSums()
		if err != nil {
			return err
		}
		all.ScannedAt = s.lastScan(stats)
		all.NotInCollection, err = s.unassigned(stats, places)
		return err
	})
	return all, err
}

func (a *Amounts) add(b Amounts) {
	a.NewOrChanged.Add(b.NewOrChanged)
	a.Items += b.Items
	a.Moved.Add(b.Moved)
	a.Deleted.Add(b.Deleted)
	a.Unsaved.Add(b.Unsaved)
}

// unassignedMade has the last answer of Unassigned.
type unassignedMade struct {
	mu  sync.Mutex
	key string
	Unassigned
}

// Unassigned returns the folders that belong to nobody, as Changes does.
//
// Overview asks for them again and again, and there can be a folder for each item. So the
// answer is kept until a scan begins or ends, or somebody changes the folders of the
// collections, what is left out or what is mounted.
func (c *Collections) Unassigned(ctx context.Context) (Unassigned, error) {
	places, err := c.folders.Places(ctx)
	if err != nil {
		return Unassigned{}, err
	}
	c.free.mu.Lock()
	defer c.free.mu.Unlock()
	err = c.store.ReadTx(ctx, func(q *gen.Queries) error {
		tx := catalog.In(ctx, q)
		layout, err := layoutIn(tx)
		if err != nil {
			return err
		}
		last, err := tx.LastScan()
		if err != nil {
			return err
		}
		var key strings.Builder
		if last != nil {
			fmt.Fprint(&key, last.ID, last.FinishedAt == nil)
		}
		for _, f := range layout.sources {
			fmt.Fprintf(&key, "\n%d %t %d %s", f.Collection, f.IncludeSubfolders, f.Scan, f.Path)
		}
		fmt.Fprintf(&key, "\n%q", layout.excluded)
		for _, p := range places {
			fmt.Fprintf(&key, "\n%q", p.Path)
		}
		if c.free.key == key.String() {
			return nil
		}
		s, err := c.load(ctx, q)
		if err != nil {
			return err
		}
		stats, err := tx.FolderSums()
		if err != nil {
			return err
		}
		all, err := s.unassigned(stats, places)
		if err == nil {
			c.free.key, c.free.Unassigned = key.String(), all
		}
		return err
	})
	return c.free.Unassigned, err
}

// changes fills in the changes of each collection, in the order of s.rows.
func (s *state) changes(all []CollectionChanges) error {
	tapes, err := library.Tapes(s.ctx, s.q)
	if err != nil {
		return err
	}
	for i, row := range s.rows {
		one := &all[i]
		if one.Collection, err = s.view(row); err != nil {
			return err
		}
		one.ScannedAt = s.scannedAt(row.ID)
		var since int64
		if since, one.Since, err = s.since(row, tapes); err != nil {
			return err
		}
		one.NewOrChanged = catalog.Amount{Files: row.Statistics.WaitingFiles, Bytes: row.Statistics.WaitingBytes}
		one.Items = row.Statistics.WaitingItems
		one.Later = catalog.ItemAmount{Items: row.Statistics.LaterItems, Bytes: row.Statistics.LaterBytes}
		if one.GoneTotals, err = s.tx.GoneSince(row.ID, since); err != nil {
			return err
		}
	}
	return nil
}

// since returns when files of the NAS were written to a tape of a collection the
// last time, and the last scan that had ended by then. Of each volume, the first copy
// that counts decides, because the others are made from it later and know nothing new.
func (s *state) since(row catalog.Collection, tapes []library.Tape) (scan int64, at *time.Time, err error) {
	for _, v := range s.volumes {
		first := slices.IndexFunc(v.Copies, func(c library.Copy) bool { return c.State == library.CopyWritten })
		if v.Collection != row.Slug || first < 0 {
			continue
		}
		tape := slices.IndexFunc(tapes, func(t library.Tape) bool { return t.ID == v.Copies[first].Tape })
		if written := tapes[tape].WrittenAt; written != nil && (at == nil || written.After(*at)) {
			at = written
		}
	}
	if at != nil {
		scan, err = s.tx.LastScanBefore(*at)
	}
	return scan, at, err
}

// LaterSince says for each collection since when there is something that it keeps for
// later, if all of that is new: no scan had found it when the first tape of the collection
// was formatted. The others are not in the answer, and neither are those that keep too many
// files to tell quickly.
func (c *Collections) LaterSince(ctx context.Context) (map[string]time.Time, error) {
	since := map[string]time.Time{}
	err := c.store.ReadTx(ctx, func(q *gen.Queries) error {
		tx := catalog.In(ctx, q)
		rows, err := tx.Collections()
		if err != nil {
			return err
		}
		tapes, err := library.Tapes(ctx, q)
		if err != nil {
			return err
		}
		first := map[string]time.Time{}
		for _, t := range tapes {
			if at, ok := first[t.Collection]; !t.FormattedAt.IsZero() && (!ok || t.FormattedAt.Before(at)) {
				first[t.Collection] = t.FormattedAt
			}
		}
		for _, row := range rows {
			tape, ok := first[row.Slug]
			if !ok || row.Statistics.LaterItems == 0 {
				continue
			}
			at, err := tx.LaterSince(row.ID)
			if err != nil {
				return err
			}
			if at != nil && at.After(tape) {
				since[row.Slug] = *at
			}
		}
		return nil
	})
	return since, err
}

// scannedAt returns the oldest time at which a folder of a collection was seen, or
// nil if there is no folder or one was never seen.
func (s *state) scannedAt(collection int64) (oldest *time.Time) {
	for _, f := range s.sources {
		switch {
		case f.Collection != collection:
		case f.ScannedAt == nil:
			return nil
		case oldest == nil || f.ScannedAt.Before(*oldest):
			oldest = f.ScannedAt
		}
	}
	return oldest
}

// lastScan returns when the newest scan began that went to its end. Every such scan
// stores the statistics of the folders that it has listed.
func (s *state) lastScan(stats []catalog.FolderStats) (last *time.Time) {
	for _, f := range stats {
		if last == nil || f.ScannedAt.After(*last) {
			last = &f.ScannedAt
		}
	}
	return last
}

// unassigned finds the topmost folders of which no collection has anything, and what
// is left over in the folders above those of collections. stats need no details.
func (s *state) unassigned(stats []catalog.FolderStats, places []storage.Place) (result Unassigned, err error) {
	result.Storage = s.storage
	known := map[string]*catalog.FolderStats{}
	inside := map[string][]string{} // the folders directly in another one
	around := s.around()
	for i, f := range stats {
		known[f.Path] = &stats[i]
		if f.Path != "" {
			inside[above(f.Path)] = append(inside[above(f.Path)], f.Path)
		}
	}
	var all []UnassignedFolder
	add := func(path string, whole bool, a catalog.Amount) {
		if a.Files > 0 {
			at := known[path].ScannedAt
			all = append(all, UnassignedFolder{Path: s.absolute(path), Whole: whole, Amount: &a, ScannedAt: &at})
		}
	}
	var visit func(path string) error
	visit = func(path string) error {
		free, mixed := s.nearest(path) == nil && !s.LeftOut(path), around[path]
		if path != "" && free && !mixed {
			add(path, true, known[path].Amount)
			return nil
		}
		f := s.at(path)
		alone := f != nil && !f.IncludeSubfolders // somebody has only the files directly in it
		if !free && !alone && !mixed {
			return nil // everything inside is in the same hands, however many folders there are
		}
		rest := known[path].Amount
		for _, folder := range inside[path] {
			// One that the same scan did not list, such as a share that was not there, is not
			// in the sum of the folder above.
			if known[folder].ScannedAt.Equal(known[path].ScannedAt) {
				rest.Add(catalog.Amount{Files: -known[folder].Files, Bytes: -known[folder].Bytes})
			}
			if err := visit(folder); err != nil {
				return err
			}
		}
		if (free || alone) && strings.Count(path, "/") == catalog.StatsDepth-1 {
			free = true
			// The folders below have no statistics. What collections have there is known.
			for _, row := range s.rows {
				totals, err := s.tx.FolderTotals(row.ID, path)
				if err != nil {
					return err
				}
				rest.Add(catalog.Amount{Files: -totals.Files, Bytes: -totals.Bytes})
			}
		}
		switch left := (catalog.Amount{Files: rest.Files, Bytes: max(rest.Bytes, 0)}); {
		case path == "" && left.Files > 0:
			result.Loose = left
		case path != "" && free:
			add(path, false, left)
		}
		return nil
	}
	if known[""] != nil {
		if err := visit(""); err != nil {
			return result, err
		}
	}
	for _, p := range places {
		if p.Path != "" && known[p.Path] == nil && s.nearest(p.Path) == nil && !s.LeftOut(p.Path) {
			all = append(all, UnassignedFolder{Path: s.absolute(p.Path), Whole: !around[p.Path]})
		}
	}

	result.Add(result.Loose)
	for _, f := range all {
		if f.Amount != nil {
			result.Add(*f.Amount)
		}
	}
	bytes := func(f UnassignedFolder) int64 {
		if f.Amount == nil {
			return -1
		}
		return f.Amount.Bytes
	}
	slices.SortFunc(all, func(a, b UnassignedFolder) int {
		return cmp.Or(cmp.Compare(bytes(b), bytes(a)), strings.Compare(a.Path, b.Path))
	})
	result.Folders = all[:min(len(all), maxUnassigned)]
	result.More = len(all) - len(result.Folders)
	return result, nil
}

func above(path string) string { return path[:max(strings.LastIndexByte(path, '/'), 0)] }

// around returns every folder in which one of a collection or one that is left out lies, at
// any depth. The storage folder is "".
func (l *Layout) around() map[string]bool {
	all := map[string]bool{}
	add := func(path string) {
		for path != "" && !all[above(path)] {
			path = above(path)
			all[path] = true
		}
	}
	for _, f := range l.sources {
		add(f.Path)
	}
	for _, path := range l.excluded {
		add(path)
	}
	return all
}

// ChangeFilter selects files from the list of changes.
type ChangeFilter struct {
	Kind       catalog.ChangeKind // "" for all
	Collection string             // "" for all
	Folder     string             // absolute; "" for all
}

// TapeState says what the tapes have of a file that has changed. The first one in
// this order that fits is the one.
type TapeState string

const (
	// Saved means that every copy that the collection wants has the last version.
	Saved TapeState = "saved"
	// CopiesMissing means that fewer tapes have it, but at least one.
	CopiesMissing TapeState = "copies_missing"
	// Unverified means that it was written, but not read back yet, or not all parts of
	// it. That does not count as a copy.
	Unverified TapeState = "unverified"
	// OlderVersion means that only a version before it is on a tape.
	OlderVersion TapeState = "older_version"
	// Lost means that all tapes that had a version do not count any more.
	Lost TapeState = "lost"
	// Never means that no version was ever written.
	Never TapeState = "never"
)

// ChangedFile is an entry of the list of changes.
type ChangedFile struct {
	catalog.ChangedFile
	Path       string // absolute
	MovedTo    string // absolute; "" if it was not moved
	Collection string // slug
	// Changed is true if a version before this one was on a tape.
	Changed   bool
	TapeState TapeState
	// OnTapes are all places of all versions, the oldest version first.
	OnTapes []OnTape
}

// OnTape is a version of a file on a tape.
type OnTape struct {
	Version   int64
	Tape      library.Tape // without State
	WrittenAt time.Time
	Verified  bool // it was read back
}

// ChangedFiles returns a page of the files behind Changes: what is new or changed,
// then what was moved, then what is deleted.
func (c *Collections) ChangedFiles(ctx context.Context, filter ChangeFilter, page paging.Request) (result paging.Page[ChangedFile], err error) {
	kinds := catalog.ChangeKinds
	if filter.Kind != "" {
		if !slices.Contains(kinds, filter.Kind) {
			return result, fault.Invalid("change", "must be new_or_changed, moved or deleted.")
		}
		kinds = []catalog.ChangeKind{filter.Kind}
	}
	folder, err := c.relative(filter.Folder)
	if err != nil {
		return result, err
	}
	err = c.store.ReadTx(ctx, func(q *gen.Queries) error {
		s, err := c.load(ctx, q)
		if err != nil {
			return err
		}
		tapes, err := library.Tapes(ctx, q)
		if err != nil {
			return err
		}
		if filter.Collection != "" {
			s.rows = slices.DeleteFunc(s.rows, func(row catalog.Collection) bool { return row.Slug != filter.Collection })
			if len(s.rows) == 0 {
				return fault.New(fault.NotFound, "There is no collection %s.", filter.Collection)
			}
		}
		in := make([]catalog.ChangesIn, len(s.rows))
		for i, row := range s.rows {
			since, _, err := s.since(row, tapes)
			if err != nil {
				return err
			}
			in[i] = catalog.ChangesIn{Collection: row.ID, Since: since}
		}
		files, err := s.tx.ChangedFiles(in, folder, kinds, page)
		if err != nil {
			return err
		}
		result = paging.Page[ChangedFile]{Items: make([]ChangedFile, len(files.Items)), Next: files.Next}
		for i, f := range files.Items {
			result.Items[i] = s.changedFile(f, tapes)
		}
		return nil
	})
	return result, err
}

func (s *state) changedFile(f catalog.ChangedFile, tapes []library.Tape) ChangedFile {
	row := s.row(f.Collection)
	result := ChangedFile{ChangedFile: f, Path: s.absolute(f.Path), Collection: row.Slug, Changed: len(f.Versions) > 1}
	if f.MovedTo != "" {
		result.MovedTo = s.absolute(f.MovedTo)
	}
	// counts is true for a version that is on a tape that counts, read back or not.
	counts := map[int64]bool{}
	for _, v := range f.Versions {
		for _, l := range v.Locations {
			tape := tapes[slices.IndexFunc(tapes, func(t library.Tape) bool { return t.Row == l.Tape })]
			counts[v.N] = counts[v.N] || tape.Condition == library.OK
			on := OnTape{Version: v.N, Tape: tape, WrittenAt: l.WrittenAt, Verified: l.VerifiedAt != nil}
			result.OnTapes = append(result.OnTapes, on)
		}
	}
	result.TapeState = tapeState(catalog.Copies(f.Size, f.Locations), row.Copies, counts[f.N], len(counts) > 0, slices.ContainsFunc(f.Versions, func(v catalog.Version) bool { return counts[v.N] }))
	return result
}

// tapeState takes the number of copies of the last version and how many there should
// be, whether the last version is on a tape that counts, whether any was ever written,
// and whether any is on a tape that counts.
func tapeState(copies, wanted int, lastCounts, written, anyCounts bool) TapeState {
	switch {
	case copies >= wanted:
		return Saved
	case copies > 0:
		return CopiesMissing
	case lastCounts:
		return Unverified
	case anyCounts:
		return OlderVersion
	case written:
		return Lost
	}
	return Never
}
