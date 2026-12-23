// Package catalog knows every file that was ever seen or archived: where it is
// on the NAS, its versions, and where each of them is on tape.
//
// A collection has a tree of folders. A File is a path in it and keeps that path
// for ever. Its content can change, which gives it another Version. What a tape
// holds is a content, identified by collection and SHA-256, and not a path. So a
// file that was moved, a duplicate, and a file that comes back are on tape
// without another write, as soon as their hash is known.
//
// Paths are relative to the storage directory, such as "games/retro/doom.zip".
// They are bytes, as on Linux: not always valid UTF-8, and two names that differ
// only in case or in their Unicode form are two names.
//
// # Order
//
// Names are sorted byte by byte, so "Z" comes before "a". In the order of
// folders, the files of a folder come first, then its subfolders, each with
// everything in it. A cursor holds the last path, which never changes. So a list
// that changes between two pages neither repeats nor skips the entries that were
// there all the time.
package catalog

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// Catalog is the catalog in a store. It is safe for concurrent use.
type Catalog struct {
	store *store.Store
}

func New(st *store.Store) *Catalog { return &Catalog{store: st} }

// SHA256 is the hash of a content.
type SHA256 [32]byte

func (h SHA256) String() string { return hex.EncodeToString(h[:]) }

// Source is a folder of the storage directory that belongs to a collection.
type Source struct {
	ID                int64
	Collection        int64
	Path              string
	IncludeSubfolders bool
	// ScannedAt is when the last complete scan of the folder started. Every file
	// in it that is present was seen at that time or later. It is nil before the
	// first one.
	ScannedAt *time.Time
	// Scan is the number of that scan, or 0.
	Scan int64
	// Unseen means that the catalog came back from the tapes, and that no scan has found the
	// files of the folder since. Perhaps the NAS is not there yet.
	Unseen bool
}

// Sources returns the folders of a collection.
func (c *Catalog) Sources(ctx context.Context, collection int64) ([]Source, error) {
	rows, err := c.store.Read().ListFolders(ctx, collection)
	if err != nil {
		return nil, err
	}
	sources := make([]Source, len(rows))
	for i, r := range rows {
		sources[i] = toSource(r)
	}
	return sources, nil
}

func toSource(r gen.ListFoldersRow) Source {
	return Source{
		ID: r.ID, Collection: r.CollectionID, Path: r.Path, IncludeSubfolders: r.IncludeSubfolders != 0,
		ScannedAt: unixOrNil(r.ScannedAt), Scan: value(r.ScanID), Unseen: r.Unseen != 0,
	}
}

// Totals count the files below a folder or of an item. They are stored, and
// triggers keep them exact.
type Totals struct {
	Files int64 // on the NAS
	Bytes int64
	// Waiting are those of them that no readable tape has, without those of an item that is
	// kept for Later. A content that several files have counts once for each, because it may
	// not be known yet that it is the same.
	WaitingFiles int64
	WaitingBytes int64
	LaterFiles   int64
	LaterBytes   int64
	Gone         int64 // deleted, moved away or Left, and not in Files
}

// ItemCounts count the items with files on the NAS.
type ItemCounts struct {
	Items        int64
	WaitingItems int64 // with something that waits
	LaterItems   int64 // with something that is kept for later
}

// Statistics are the numbers of a collection.
type Statistics struct {
	Totals
	ItemCounts
	// OnTapeBytes counts every content once, also if it has several copies or is
	// gone from the NAS.
	OnTapeBytes int64
}

// Statistics returns the numbers of a collection.
func (c *Catalog) Statistics(ctx context.Context, collection int64) (Statistics, error) {
	return In(ctx, c.store.Read()).Statistics(collection)
}

// Statistics returns the numbers of a collection, without what the transaction has changed
// since the last choice was stored.
func (t Tx) Statistics(collection int64) (Statistics, error) {
	r, err := t.q.GetCollectionTotals(t.ctx, collection)
	if err != nil {
		return Statistics{}, unlessMissing(err, "There is no such collection.")
	}
	return statisticsOf(r.Dir, r.OnTapeBytes), nil
}

// statisticsOf takes the numbers of a collection from the root of its tree.
func statisticsOf(root gen.Dir, onTape int64) Statistics {
	return Statistics{Totals: totalsOf(root), ItemCounts: countsOf(root), OnTapeBytes: onTape}
}

func totalsOf(r gen.Dir) Totals {
	return Totals{r.Files, r.Bytes, r.WaitingFiles, r.WaitingBytes, r.LaterFiles, r.LaterBytes, r.GoneFiles}
}

func countsOf(r gen.Dir) ItemCounts { return ItemCounts{r.Items, r.WaitingItems, r.LaterItems} }

// Overview counts what is in the whole catalog.
type Overview struct {
	Collections int64
	Items       int64 // with files on the NAS
	Files       int64 // on the NAS
	Gone        int64 // deleted or moved away, and not in Files
	Bytes       int64 // of the database
}

// Overview returns the numbers of all collections together. They are stored, so it
// takes no longer with many files.
func (c *Catalog) Overview(ctx context.Context) (Overview, error) {
	r, err := c.store.Read().GetCatalogTotals(ctx)
	if err != nil {
		return Overview{}, err
	}
	size, err := c.store.Size(ctx)
	return Overview{r.Collections, r.Items, r.Files, r.GoneFiles, size}, err
}

func unlessMissing(err error, message string) error {
	if errors.Is(err, sql.ErrNoRows) {
		return fault.New(fault.NotFound, "%s", message)
	}
	return err
}

// ValidPath says whether something can be the path of a file below the storage directory. What a tape
// says without a list can be anything.
func ValidPath(path string) bool { return checkPath(path) == nil }

// checkPath refuses what cannot be the path of a file or folder below the
// storage directory. The scanner never finds such a path, so it is a defect.
func checkPath(path string) error {
	if strings.ContainsRune(path, 0) {
		return fmt.Errorf("path %q: contains NUL", path)
	}
	for part := range strings.SplitSeq(path, "/") {
		if part == "" || part == "." || part == ".." {
			return fmt.Errorf("path %q: must be relative and clean", path)
		}
	}
	return nil
}

// split cuts a path into the folder, "" for the storage directory, and the name.
func split(path string) (folder, name string) {
	i := strings.LastIndexByte(path, '/')
	return path[:max(i, 0)], path[i+1:]
}

func join(folder, name string) string {
	if folder == "" {
		return name
	}
	return folder + "/" + name
}

var (
	earliest = time.Unix(0, math.MinInt64)
	latest   = time.Unix(0, math.MaxInt64)
)

// nanoseconds is the time as the catalog stores it. A file system can have times
// before 1677 and after 2262, which do not fit; they become the nearest that
// does, so they still compare as equal in the next scan.
func nanoseconds(t time.Time) int64 {
	if t.Before(earliest) {
		return math.MinInt64
	}
	if t.After(latest) {
		return math.MaxInt64
	}
	return t.UnixNano()
}

func unixOrNil(seconds *int64) *time.Time {
	if seconds == nil {
		return nil
	}
	t := time.Unix(*seconds, 0)
	return &t
}

func number(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

// pointer and value translate between 0 and NULL. No id is 0.
func pointer(id int64) *int64 {
	if id == 0 {
		return nil
	}
	return &id
}

func value(id *int64) int64 {
	if id == nil {
		return 0
	}
	return *id
}
