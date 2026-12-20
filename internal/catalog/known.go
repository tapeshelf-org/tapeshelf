package catalog

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/filemeta"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// This file is what a scan asks the catalog. It loads no locations and no versions,
// because it goes through every file.

// Known is a file as a scan compares it with the NAS.
type Known struct {
	ID         int64
	Collection int64
	Folder     int64
	Path       string // only the name in KnownFiles
	Present    bool
	Size       int64
	Content    int64 // 0 while nobody has read the file
	// ChangedBy is the scan that found the file new, changed or back.
	ChangedBy int64
	// Unsaved means that no readable tape has the content, also if the item of the file is
	// kept for later. Only the method Unsaved says it.
	Unsaved bool
	// Owner is nil if it is not known. Only KnownFiles has it.
	Owner *filemeta.Owner

	mtime      int64
	attributes int64 // the hash of the extended attributes, also only in KnownFiles
}

// ModTime is as exact as the catalog stores it.
func (k Known) ModTime() time.Time { return time.Unix(0, k.mtime) }

// SameTime says whether a file on the NAS has the time that the catalog knows.
func (k Known) SameTime(t time.Time) bool { return k.mtime == nanoseconds(t) }

// KnownFiles returns the files directly in a folder whose name comes after another
// one, in the order of the names. Path has only the name.
func (c *Catalog) KnownFiles(ctx context.Context, folder int64, after string, limit int) ([]Known, error) {
	rows, err := c.store.Read().ListKnownFiles(ctx, gen.ListKnownFilesParams{Dir: folder, After: after, Count: int64(limit)})
	if err != nil {
		return nil, err
	}
	files := make([]Known, len(rows))
	for i, r := range rows {
		files[i] = Known{ID: r.ID, Folder: folder, Path: r.Name, Present: r.Nas == 0, Size: r.Size, Content: value(r.ContentID), mtime: r.Mtime,
			Owner: ownerOf(r.Uid, r.Gid, r.Mode), attributes: value(r.Attributes)}
	}
	return files, nil
}

// KnownFolder is a directory in the tree of a collection.
type KnownFolder struct {
	ID    int64
	Name  string
	Files int64 // on the NAS, with everything below
}

// KnownFolders returns the folders directly in a folder, in the order of the names.
func (c *Catalog) KnownFolders(ctx context.Context, folder int64) ([]KnownFolder, error) {
	rows, err := c.store.Read().ListSubdirs(ctx, &folder)
	if err != nil {
		return nil, err
	}
	folders := make([]KnownFolder, len(rows))
	for i, r := range rows {
		folders[i] = KnownFolder(r)
	}
	return folders, nil
}

// FindFolder returns a folder by its path. Its ID is 0 if the collection never had a
// file there.
func (c *Catalog) FindFolder(ctx context.Context, collection int64, path string) (folder KnownFolder, err error) {
	err = c.store.ReadTx(ctx, func(q *gen.Queries) error {
		dir, err := findDir(ctx, q, collection, path)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		folder = KnownFolder{dir.ID, dir.Name, dir.Files}
		return err
	})
	return folder, err
}

// KnownByID returns files with their paths, in no certain order. One that is not in
// the catalog any more is missing in the result.
func (c *Catalog) KnownByID(ctx context.Context, ids []int64) ([]Known, error) {
	return c.known(ctx, func(q *gen.Queries) ([]row, error) {
		rows, err := q.ListFilesByID(ctx, ids)
		return toRows(rows, func(r gen.ListFilesByIDRow) row { return row(r) }), err
	})
}

// Unsaved returns those of some files that the catalog has as present, and says which
// of them no readable tape has. They come without their paths, in the order of ids.
func (c *Catalog) Unsaved(ctx context.Context, ids []int64) ([]Known, error) {
	rows, err := c.store.Read().ListFilesUnsaved(ctx, ids)
	if err != nil {
		return nil, err
	}
	files := make([]Known, len(rows))
	for i, r := range rows {
		files[i] = Known{ID: r.ID, Folder: r.DirID, Present: true, Size: r.Size, Content: value(r.ContentID), Unsaved: r.Unsaved != 0, mtime: r.Mtime}
	}
	slices.SortFunc(files, func(a, b Known) int { return cmp.Compare(a.ID, b.ID) })
	return files, nil
}

// Unread returns files on the NAS that nobody has read, folder by folder. Continue
// after the last one; the zero value is the beginning.
func (c *Catalog) Unread(ctx context.Context, after Known, limit int) ([]Known, error) {
	return c.known(ctx, func(q *gen.Queries) ([]row, error) {
		rows, err := q.ListUnreadFiles(ctx, gen.ListUnreadFilesParams{Dir: after.Folder, ID: after.ID, Count: int64(limit)})
		return toRows(rows, func(r gen.ListUnreadFilesRow) row { return row(r) }), err
	})
}

// CountUnread counts all files that Unread returns.
func (c *Catalog) CountUnread(ctx context.Context) (files, bytes int64, err error) {
	r, err := c.store.Read().CountUnreadFiles(ctx)
	return r.Files, r.Bytes, err
}

// WithContent returns the files of all collections that have the same content now or had
// it when they were last seen, the oldest entry first.
func (c *Catalog) WithContent(ctx context.Context, content int64) ([]Known, error) {
	files, err := c.known(ctx, func(q *gen.Queries) ([]row, error) {
		rows, err := q.ListFilesNowWithContent(ctx, content)
		return toRows(rows, func(r gen.ListFilesNowWithContentRow) row { return row(r) }), err
	})
	slices.SortFunc(files, func(a, b Known) int { return cmp.Compare(a.ID, b.ID) })
	return files, err
}

func (c *Catalog) known(ctx context.Context, list func(*gen.Queries) ([]row, error)) (files []Known, err error) {
	err = c.store.ReadTx(ctx, func(q *gen.Queries) error {
		rows, err := list(q)
		if err != nil {
			return err
		}
		dirs := make([]int64, len(rows))
		for i, r := range rows {
			dirs[i] = r.File.DirID
		}
		paths, err := folderPaths(ctx, q, dirs)
		if err != nil {
			return err
		}
		files = make([]Known, len(rows))
		for i, r := range rows {
			f := r.File
			files[i] = Known{
				ID: f.ID, Collection: r.CollectionID, Folder: f.DirID, Path: join(paths[f.DirID], f.Name), Present: f.Nas == 0,
				Size: f.Size, Content: value(f.ContentID), ChangedBy: f.ScanID, mtime: f.Mtime,
			}
		}
		return nil
	})
	return files, err
}

// ScanRecord is a scan in the history.
type ScanRecord struct {
	ID         int64
	StartedAt  time.Time
	FinishedAt *time.Time // nil while it runs, and for ever if the process stopped
	Result     string     // a JSON object that the catalog does not look into
}

// LastScans returns the newest scans, the newest first.
func (c *Catalog) LastScans(ctx context.Context, count int) ([]ScanRecord, error) {
	rows, err := c.store.Read().ListLastScans(ctx, int64(count))
	if err != nil {
		return nil, err
	}
	scans := make([]ScanRecord, len(rows))
	for i, r := range rows {
		scans[i] = toScanRecord(r)
	}
	return scans, nil
}

func toScanRecord(r gen.Scan) ScanRecord {
	s := ScanRecord{ID: r.ID, StartedAt: time.Unix(r.StartedAt, 0), FinishedAt: unixOrNil(r.FinishedAt)}
	if r.Result != nil {
		s.Result = *r.Result
	}
	return s
}

// SetScanResult stores what came of a scan, as a JSON object. Call it before
// FinishScan.
func (c *Catalog) SetScanResult(ctx context.Context, scan int64, result string) error {
	return c.store.WriteTx(ctx, func(q *gen.Queries) error {
		return q.SetScanResult(ctx, gen.SetScanResultParams{ID: scan, Result: &result})
	})
}

// SetSeen records that a scan has found the files of some folders; see Source.Unseen.
func (c *Catalog) SetSeen(ctx context.Context, sources []int64) error {
	if len(sources) == 0 {
		return nil
	}
	return c.store.WriteTx(ctx, func(q *gen.Queries) error {
		for _, source := range sources {
			if err := q.SetFolderSeen(ctx, source); err != nil {
				return err
			}
		}
		return nil
	})
}

// ScannedMounts returns what was mounted where, by path, when the files there were
// seen. The catalog does not look into the identities.
func (c *Catalog) ScannedMounts(ctx context.Context) (map[string]string, error) {
	rows, err := c.store.Read().ListScannedMounts(ctx)
	mounts := map[string]string{}
	for _, r := range rows {
		mounts[r.Path] = r.Identity
	}
	return mounts, err
}

// SetScannedMount remembers what is mounted at a path. "" forgets the path.
func (c *Catalog) SetScannedMount(ctx context.Context, path, identity string) error {
	return c.store.WriteTx(ctx, func(q *gen.Queries) error {
		if identity == "" {
			return q.DeleteScannedMount(ctx, path)
		}
		return q.SetScannedMount(ctx, gen.SetScannedMountParams{Path: path, Identity: identity})
	})
}

// FolderStats describe what lies in a folder and everything below it, whether it
// belongs to a collection or not. Only the folders near the top of the storage
// folder have them.
type FolderStats struct {
	Path      string // "" for the storage folder
	ScannedAt time.Time
	Amount
	FolderDetails
}

// Amount is a number of files with their size.
type Amount struct {
	Files int64 `json:"files"`
	Bytes int64 `json:"bytes"`
}

// Add adds another amount.
func (a *Amount) Add(b Amount) { a.Files += b.Files; a.Bytes += b.Bytes }

// FolderDetails are what a suggestion for a folder can be based on.
type FolderDetails struct {
	// Newest is when the last file changed, in Unix seconds. A time in the future
	// does not count.
	Newest int64 `json:"newest"`
	// Ages sort the files by the time since their last change, with the limits
	// AgeLimits. The last one has the older files.
	Ages [len(AgeLimits) + 1]Amount `json:"ages"`
	// Sizes sort the files by their size, with the limits SizeLimits. The last one
	// has the larger files.
	Sizes [len(SizeLimits) + 1]Amount `json:"sizes"`
	// Kinds has the most frequent extensions, in lower case and with the dot, such as
	// ".jpg". "" has all others and the files without one.
	Kinds map[string]Amount `json:"kinds"`
}

// StatsDepth is how far down a folder has statistics of its own: three levels are
// /storage/home/ann/Downloads. What is further down counts for the folder above it.
const StatsDepth = 3

const day = 24 * time.Hour

// AgeLimits are the ages in FolderDetails.Ages.
var AgeLimits = [...]time.Duration{30 * day, 90 * day, 365 * day, 2 * 365 * day}

// SizeLimits are the sizes in FolderDetails.Sizes: a file below the first one is in
// the first group. They are the choices for packing small files.
var SizeLimits = [...]int64{64 << 10, 1 << 20, 16 << 20, 1 << 30}

// FolderStats returns the statistics of all folders that have them, each after the
// one above it.
func (c *Catalog) FolderStats(ctx context.Context) ([]FolderStats, error) {
	return folderStats(ctx, c.store.Read())
}

func folderStats(ctx context.Context, q *gen.Queries) ([]FolderStats, error) {
	rows, err := q.ListFolderStats(ctx)
	if err != nil {
		return nil, err
	}
	all := make([]FolderStats, len(rows))
	for i, r := range rows {
		all[i] = FolderStats{
			Path: join(r.FolderStat.Parent, r.FolderStat.Name), ScannedAt: time.Unix(r.StartedAt, 0),
			Amount: Amount{r.FolderStat.Files, r.FolderStat.Bytes},
		}
		if err := json.Unmarshal([]byte(r.FolderStat.Details), &all[i].FolderDetails); err != nil {
			return nil, err
		}
	}
	return all, nil
}

// SetFolderStats stores the statistics that a scan has made and forgets those of
// other folders.
func (c *Catalog) SetFolderStats(ctx context.Context, scan int64, stats []FolderStats, forget []string) error {
	return c.store.WriteTx(ctx, func(q *gen.Queries) error {
		for _, path := range forget {
			parent, name := split(path)
			if err := q.DeleteFolderStats(ctx, gen.DeleteFolderStatsParams{Parent: parent, Name: name}); err != nil {
				return err
			}
		}
		for _, s := range stats {
			details, err := json.Marshal(s.FolderDetails)
			if err != nil {
				return err
			}
			parent, name := split(s.Path)
			if err := q.SetFolderStats(ctx, gen.SetFolderStatsParams{
				Parent: parent, Name: name, ScanID: scan, Files: s.Files, Bytes: s.Bytes, Details: string(details),
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

// FolderAmounts returns what the last scan found in the folders directly in another
// one, by their names. For the folders near the top it is everything in them, and
// further down what one collection has there. collection is 0 if the folder belongs
// to none.
func (t Tx) FolderAmounts(folder string, collection int64) (map[string]Amount, error) {
	amounts := map[string]Amount{}
	rows, err := t.q.ListFolderStatsIn(t.ctx, folder)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		amounts[r.Name] = Amount{r.Files, r.Bytes}
	}
	if len(rows) > 0 || collection == 0 {
		return amounts, nil
	}
	dir, err := findDir(t.ctx, t.q, collection, folder)
	if errors.Is(err, sql.ErrNoRows) {
		return amounts, nil
	}
	if err != nil {
		return nil, err
	}
	dirs, err := t.q.ListSubdirTotals(t.ctx, &dir.ID)
	for _, d := range dirs {
		if d.Files+d.GoneFiles > 0 { // otherwise nothing was ever recorded
			amounts[d.Name] = Amount{d.Files, d.Bytes}
		}
	}
	return amounts, err
}
