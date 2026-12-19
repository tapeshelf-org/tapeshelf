package catalog

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// This file is what "What changed" asks the catalog. docs/product.md, "What
// changed", says what counts.

// ChangeKind is a part of the changes.
type ChangeKind string

const (
	// NewOrChanged are the files on the NAS whose content no readable tape has, without
	// those that are kept for later. They are the same as Totals.WaitingFiles.
	NewOrChanged ChangeKind = "new_or_changed"
	MovedAway    ChangeKind = "moved"
	Gone         ChangeKind = "deleted"
)

// ChangeKinds has all of them, in the order of the list.
var ChangeKinds = []ChangeKind{NewOrChanged, MovedAway, Gone}

// nas is the number of a ChangeKind in the column nas of files.
func (k ChangeKind) nas() int64 {
	if k == MovedAway {
		return 2
	}
	return 1
}

// LastScanBefore returns the last scan that had ended before a time, or 0.
func (t Tx) LastScanBefore(at time.Time) (int64, error) {
	seconds := at.Unix()
	id, err := t.q.GetLastScanBefore(t.ctx, &seconds)
	return id, ignoreMissing(err)
}

// maxDatedFiles is how many files LaterSince looks at. If each is in a folder of its own,
// that takes about 30 ms, and the page Collections asks again whenever a job has news.
const maxDatedFiles = 200

// LaterSince returns when the scan began that found the first of the files that a
// collection keeps for later, as they are now. It returns nil if there are none, or more
// than maxDatedFiles: nothing stored has the answer, and this must be quick.
func (t Tx) LaterSince(collection int64) (*time.Time, error) {
	root, err := t.q.GetRootDir(t.ctx, collection)
	if err != nil || root.LaterFiles == 0 || root.LaterFiles > maxDatedFiles {
		return nil, err
	}
	// The number of files is known, so the walk ends with the last one.
	rows, err := walkFrom(t.ctx, t.q, root.ID, afterPath{Dir: root.ID}, gen.ListFilesParams{Later: 1}, int(root.LaterFiles))
	if err != nil {
		return nil, err
	}
	var scans []int64
	for _, r := range rows {
		scans = append(scans, r.File.ScanID)
	}
	found, err := t.q.ListScansByID(t.ctx, distinct(scans))
	var first *time.Time
	for _, s := range found {
		if at := time.Unix(s.StartedAt, 0); first == nil || at.Before(*first) {
			first = &at
		}
	}
	return first, err
}

// GoneTotals count the files of a collection that are not where they were.
type GoneTotals struct {
	Moved, Deleted Amount
	// Unsaved are those of Deleted whose last version no readable tape has.
	Unsaved Amount
}

// GoneSince counts the files of a collection that the scans after another one found
// moved or deleted, and that are still gone. It reads one or two rows for each scan.
func (t Tx) GoneSince(collection, scan int64) (GoneTotals, error) {
	var sum GoneTotals
	rows, err := t.q.ListGoneTotals(t.ctx, gen.ListGoneTotalsParams{Collection: collection, Since: scan})
	for _, r := range rows {
		if r.Nas == MovedAway.nas() {
			sum.Moved.Add(Amount{r.Files, r.Bytes})
		} else {
			sum.Deleted.Add(Amount{r.Files, r.Bytes})
			sum.Unsaved.Add(Amount{r.Files - r.SavedFiles, r.Bytes - r.SavedBytes})
		}
	}
	return sum, err
}

// ChangesIn says from when on the moved and deleted files of a collection count:
// those that were found by a scan after Since.
type ChangesIn struct {
	Collection int64
	Since      int64
}

// ChangedFile is an entry of the list of changes.
type ChangedFile struct {
	File
	Kind    ChangeKind
	FoundAt time.Time // when the scan began that found the change
	MovedTo string    // the path where that scan found it, if Kind is MovedAway
}

// afterChange is a position in the list of changes. The first fields are for
// NewOrChanged, whose files come in the order of collections and folders. The
// others come by scan, the newest first.
type afterChange struct {
	// List has the kinds and the folder of the list. A cursor means nothing in a list
	// with others.
	List       string     `json:"list"`
	Kind       ChangeKind `json:"kind"`
	Collection int64      `json:"collection,omitempty"`
	Dir        int64      `json:"dir,omitempty"`
	Name       []byte     `json:"name,omitempty"`
	Scan       int64      `json:"scan,omitempty"`
	File       int64      `json:"file,omitempty"`
}

// ChangedFiles lists the changes of some collections, which come in the order of
// their numbers, below a folder, "" for all: first what is new or changed, then what
// was moved, then what is deleted. kinds says which of them, in this order.
func (t Tx) ChangedFiles(in []ChangesIn, folder string, kinds []ChangeKind, page paging.Request) (paging.Page[ChangedFile], error) {
	none := paging.Page[ChangedFile]{}
	list := fmt.Sprintf("%s %q", kinds, folder) // %q, because JSON replaces bytes that are not UTF-8
	var after afterChange
	if err := page.After(&after); err != nil {
		return none, err
	}
	if page.Cursor != "" && after.List != list {
		return none, fault.Invalid("cursor", "must be the next_cursor of the same list.")
	}
	l := changeLister{Tx: t, in: in, folder: folder, count: page.Limit + 1}
	for _, kind := range kinds {
		at := afterChange{}
		if after.Kind != "" {
			if kind != after.Kind {
				continue
			}
			at, after.Kind = after, ""
		}
		var err error
		if kind == NewOrChanged {
			err = l.waiting(at)
		} else {
			err = l.gone(kind, at)
		}
		if err != nil {
			return none, err
		}
		if len(l.rows) >= l.count {
			break
		}
	}
	files, err := l.complete()
	if err != nil {
		return none, err
	}
	positions := make(map[int64]afterChange, len(l.rows))
	for i, r := range l.rows {
		p := afterChange{List: list, Kind: l.kinds[i]}
		if p.Kind == NewOrChanged {
			p.Collection, p.Dir, p.Name = r.CollectionID, r.File.DirID, []byte(r.File.Name)
		} else {
			p.Scan, p.File = r.File.ScanID, r.File.ID
		}
		positions[r.File.ID] = p
	}
	return paging.Cut(files, page.Limit, func(f ChangedFile) any { return positions[f.ID] }), nil
}

// changeLister collects the rows of one page. A file is in it once at most, because
// it is either on the NAS or gone.
type changeLister struct {
	Tx
	in     []ChangesIn
	folder string
	count  int
	rows   []row
	kinds  []ChangeKind // of the rows
}

func (l *changeLister) add(kind ChangeKind, r row) {
	l.rows, l.kinds = append(l.rows, r), append(l.kinds, kind)
}

func (l *changeLister) waiting(after afterChange) error {
	for _, c := range l.in {
		if c.Collection < after.Collection {
			continue
		}
		top, err := findDir(l.ctx, l.q, c.Collection, l.folder)
		if errors.Is(err, sql.ErrNoRows) || err == nil && top.WaitingFiles == 0 {
			continue
		}
		if err != nil {
			return err
		}
		at := afterPath{Dir: top.ID}
		if c.Collection == after.Collection {
			at = afterPath{Dir: after.Dir, File: after.Name}
		}
		rows, err := walkFrom(l.ctx, l.q, top.ID, at, gen.ListFilesParams{Waiting: 1}, l.count-len(l.rows))
		if err != nil {
			return err
		}
		for _, r := range rows {
			l.add(NewOrChanged, r)
		}
		if len(l.rows) >= l.count {
			break
		}
	}
	return nil
}

// rowsAtOnce is how many files are read to look for those in a folder.
const rowsAtOnce = 1000

func (l *changeLister) gone(kind ChangeKind, after afterChange) error {
	// The totals know which scans found something, so no row is read in vain, except
	// those of other collections or folders that the same scan found.
	found := map[int64][]int64{} // the collections by scan
	for _, c := range l.in {
		top, err := findDir(l.ctx, l.q, c.Collection, l.folder)
		if errors.Is(err, sql.ErrNoRows) || err == nil && top.GoneFiles == 0 {
			continue
		}
		if err != nil {
			return err
		}
		rows, err := l.q.ListGoneTotals(l.ctx, gen.ListGoneTotalsParams{Collection: c.Collection, Since: c.Since})
		if err != nil {
			return err
		}
		for _, r := range rows {
			if r.Nas == kind.nas() && (after.Scan == 0 || r.ScanID <= after.Scan) {
				found[r.ScanID] = append(found[r.ScanID], c.Collection)
			}
		}
	}
	scans := make([]int64, 0, len(found))
	for scan := range found {
		scans = append(scans, scan)
	}
	slices.Sort(scans)
	for _, scan := range slices.Backward(scans) {
		last := int64(0)
		if scan == after.Scan {
			last = after.File
		}
		for {
			limit := l.count - len(l.rows)
			if l.folder != "" {
				limit = rowsAtOnce
			}
			files, err := l.q.ListGoneFiles(l.ctx, gen.ListGoneFilesParams{
				Nas: kind.nas(), ScanID: scan, ID: last, Collections: found[scan], Limit: int64(limit),
			})
			if err != nil {
				return err
			}
			inside, err := l.inFolder(files)
			if err != nil {
				return err
			}
			for _, f := range files {
				if last = f.File.ID; inside(f.File.DirID) {
					l.add(kind, row(f))
				}
				if len(l.rows) >= l.count {
					return nil
				}
			}
			if len(files) < limit {
				break
			}
		}
	}
	return nil
}

// inFolder returns a function that says whether a directory of some files is the
// folder of the list or below it.
func (l *changeLister) inFolder(files []gen.ListGoneFilesRow) (func(dir int64) bool, error) {
	if l.folder == "" {
		return func(int64) bool { return true }, nil
	}
	dirs := make([]int64, len(files))
	for i, f := range files {
		dirs[i] = f.File.DirID
	}
	paths, err := folderPaths(l.ctx, l.q, dirs)
	return func(dir int64) bool { return paths[dir] == l.folder || strings.HasPrefix(paths[dir], l.folder+"/") }, err
}

// complete adds to the rows what else the list shows.
func (l *changeLister) complete() ([]ChangedFile, error) {
	files, err := load(l.ctx, l.q, l.rows)
	if err != nil {
		return nil, err
	}
	var targets, scans []int64
	for _, f := range files {
		if f.MovedTo != 0 {
			targets = append(targets, f.MovedTo)
		}
		scans = append(scans, f.ChangedBy)
	}
	paths, err := filePaths(l.ctx, l.q, targets)
	if err != nil {
		return nil, err
	}
	started, err := l.q.ListScansByID(l.ctx, distinct(scans))
	if err != nil {
		return nil, err
	}
	at := map[int64]time.Time{}
	for _, s := range started {
		at[s.ID] = time.Unix(s.StartedAt, 0)
	}
	changed := make([]ChangedFile, len(files))
	for i, f := range files {
		changed[i] = ChangedFile{File: f, Kind: l.kinds[i], FoundAt: at[f.ChangedBy], MovedTo: paths[f.MovedTo]}
	}
	return changed, nil
}

// filePaths returns the paths of files by their ids.
func filePaths(ctx context.Context, q *gen.Queries, ids []int64) (map[int64]string, error) {
	paths := map[int64]string{}
	if len(ids) == 0 {
		return paths, nil
	}
	rows, err := q.ListFilesByID(ctx, distinct(ids))
	if err != nil {
		return nil, err
	}
	dirs := make([]int64, len(rows))
	for i, r := range rows {
		dirs[i] = r.File.DirID
	}
	folders, err := folderPaths(ctx, q, dirs)
	for _, r := range rows {
		paths[r.File.ID] = join(folders[r.File.DirID], r.File.Name)
	}
	return paths, err
}
