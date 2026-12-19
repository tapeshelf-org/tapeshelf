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

	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// Catalog is the catalog in a store. It is safe for concurrent use.
type Catalog struct {
	store *store.Store
}

func New(st *store.Store) *Catalog { return &Catalog{store: st} }

// SHA256 is the hash of a content.
type SHA256 [32]byte

func (h SHA256) String() string { return hex.EncodeToString(h[:]) }

// Collection is what AddCollection stores. The package collection has the rules.
type Collection struct {
	Slug      string // its id in URLs
	Name      string
	Kind      string // archive, snapshot or photos
	LabelName string
	CreatedAt time.Time
}

// AddCollection stores a collection with an empty tree and returns the number by
// which the catalog knows it.
func (c *Catalog) AddCollection(ctx context.Context, col Collection) (id int64, err error) {
	err = c.store.WriteTx(ctx, func(q *gen.Queries) error {
		id, err = q.AddCollection(ctx, gen.AddCollectionParams{
			Slug: col.Slug, Name: col.Name, Kind: col.Kind, LabelName: col.LabelName, CreatedAt: col.CreatedAt.Unix(),
		})
		if err != nil {
			return err
		}
		return q.AddRootDir(ctx, id)
	})
	return id, err
}

// Source is a folder of the storage directory that belongs to a collection.
type Source struct {
	ID                int64
	Path              string
	IncludeSubfolders bool
	// ScannedAt is when the last complete scan of the folder started. Every file
	// in it that is present was seen at that time or later. It is nil before the
	// first one.
	ScannedAt *time.Time
}

// AddSource adds a folder to a collection.
func (c *Catalog) AddSource(ctx context.Context, collection int64, path string, includeSubfolders bool) (id int64, err error) {
	if err := checkPath(path); err != nil {
		return 0, err
	}
	err = c.store.WriteTx(ctx, func(q *gen.Queries) error {
		id, err = q.AddFolder(ctx, gen.AddFolderParams{CollectionID: collection, Path: path, IncludeSubfolders: number(includeSubfolders)})
		return err
	})
	return id, err
}

// Sources returns the folders of a collection.
func (c *Catalog) Sources(ctx context.Context, collection int64) ([]Source, error) {
	rows, err := c.store.Read().ListFolders(ctx, collection)
	if err != nil {
		return nil, err
	}
	sources := make([]Source, len(rows))
	for i, r := range rows {
		sources[i] = Source{ID: r.ID, Path: r.Path, IncludeSubfolders: r.IncludeSubfolders != 0, ScannedAt: unixOrNil(r.ScannedAt)}
	}
	return sources, nil
}

// Totals count the files below a folder or of an item. They are stored, and
// triggers keep them exact.
type Totals struct {
	Files int64 // on the NAS
	Bytes int64
	// Waiting are those of them that no readable tape has. A content that several
	// files have counts once for each, because it may not be known yet that it is
	// the same.
	WaitingFiles int64
	WaitingBytes int64
	Gone         int64 // deleted or moved away, and not in Files
}

// Statistics are the numbers of a collection.
type Statistics struct {
	Totals
	Items int64
	// OnTapeBytes counts every content once, also if it has several copies or is
	// gone from the NAS.
	OnTapeBytes int64
}

// Statistics returns the numbers of a collection.
func (c *Catalog) Statistics(ctx context.Context, collection int64) (Statistics, error) {
	r, err := c.store.Read().GetCollectionTotals(ctx, collection)
	if err != nil {
		return Statistics{}, unlessMissing(err, "There is no such collection.")
	}
	return Statistics{
		Totals: Totals{r.Files, r.Bytes, r.WaitingFiles, r.WaitingBytes, r.GoneFiles},
		Items:  r.Items, OnTapeBytes: r.OnTapeBytes,
	}, nil
}

func unlessMissing(err error, message string) error {
	if errors.Is(err, sql.ErrNoRows) {
		return fault.New(fault.NotFound, "%s", message)
	}
	return err
}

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
