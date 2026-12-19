package storage

import (
	"context"
	"errors"
	"io/fs"
	"path"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/guard"
)

// Node is a folder in the tree.
type Node struct {
	Name string
	Path string // such as /storage/games/retro
	Facts
}

// Facts are what the catalog knows about a folder.
type Facts struct {
	// Totals is nil if no scan has seen the folder yet.
	Totals *Totals
	// Collection is the id of the collection to which the folder belongs, itself or
	// with a folder above it, or "".
	Collection string
	// CollectionsInside are the ids of other collections with a folder inside this
	// one.
	CollectionsInside []string
}

// Totals are the files in a folder and in all folders below it, as of the last scan.
type Totals struct{ Bytes, Files int64 }

// Known returns what the catalog knows about the folders with some names directly in
// another one. The path is relative to the storage folder, as in the catalog, and ""
// for the storage folder itself. A folder that is missing in the result was never
// scanned and is in no collection.
type Known func(ctx context.Context, folder string, names []string) (map[string]Facts, error)

// Tree returns the folders directly in a folder, in the order of the bytes of their
// names. The path is absolute, and "" is the storage folder. Links are not listed
// and not followed. known may be nil.
func (f *Folders) Tree(ctx context.Context, folder string, known Known) ([]Node, error) {
	rel, err := f.relative(folder)
	if err != nil {
		return nil, err
	}
	shown := path.Join(f.Root, rel)
	found, err := reading(ctx, f, rel, func(ctx context.Context, root string) ([]string, error) {
		return names(ctx, root, rel, fs.DirEntry.IsDir)
	})
	if err != nil {
		return nil, err
	}
	var facts map[string]Facts
	if known != nil {
		if facts, err = known(ctx, rel, found); err != nil {
			return nil, err
		}
	}
	nodes := make([]Node, len(found))
	for i, name := range found {
		nodes[i] = Node{Name: name, Path: path.Join(shown, name), Facts: facts[name]}
	}
	return nodes, nil
}

// reading calls do for a folder below the storage folder, and explains its error. do
// gets the storage folder without links.
func reading[T any](ctx context.Context, f *Folders, rel string, do func(ctx context.Context, root string) (T, error)) (T, error) {
	var nothing T
	v, err := f.view(ctx)
	if err != nil {
		return nothing, err
	}
	// The folder hangs if its mount does. One mount must not stop the others, so
	// each has its turns for itself.
	key := "folder root"
	if m, ok := v.at(path.Join(v.root, rel)); ok {
		if _, inside := within(v.root, m.path); inside {
			key = "folder " + strconv.Itoa(m.id)
		}
	}
	result, err := guard.Within(ctx, &f.guard, key, listLimit, func(ctx context.Context) (T, error) { return do(ctx, v.root) })
	if err != nil && ctx.Err() == nil {
		err = explain(path.Join(f.Root, rel), err)
	}
	return result, err
}

// Find makes sure that a folder below the storage folder exists, can be opened and
// has no link in its path. It returns the path relative to the storage folder, as
// the catalog has it.
func (f *Folders) Find(ctx context.Context, folder string) (string, error) {
	rel, err := f.Relative(folder)
	if err != nil {
		return "", err
	}
	_, err = reading(ctx, f, rel, func(_ context.Context, root string) (struct{}, error) {
		opened, err := openFolder(root, rel)
		if err != nil {
			return struct{}{}, err
		}
		return struct{}{}, opened.Close()
	})
	return rel, err
}

// Relative returns the path of a folder relative to the storage folder, as the
// catalog has it, without looking whether the folder exists. The storage folder
// itself is refused.
func (f *Folders) Relative(folder string) (string, error) {
	rel, err := f.relative(folder)
	if err == nil && rel == "" {
		err = fault.Invalid("path", "must be a folder in "+f.Root+", not the folder itself.")
	}
	return rel, err
}

// Kinds returns where the files in some folders come from, in the same order. The
// paths are relative to the storage folder. Only the table of the mounts is read, so
// a folder that does not exist has the kind of the one above it.
func (f *Folders) Kinds(ctx context.Context, folders []string) ([]Kind, error) {
	if len(folders) == 0 {
		return nil, nil
	}
	v, err := f.view(ctx)
	if err != nil {
		return nil, err
	}
	kinds := make([]Kind, len(folders))
	for i, rel := range folders {
		m, _ := v.at(path.Join(v.root, rel))
		kinds[i] = kindOf(m.filesystem)
	}
	return kinds, nil
}

// relative turns a path from the user into one below the storage folder. openFolder
// is what makes sure that it stays there; this is for the message.
func (f *Folders) relative(p string) (string, error) {
	if p == "" {
		return "", nil
	}
	for part := range strings.SplitSeq(p, "/") {
		if part == ".." {
			return "", fault.Invalid("path", "must not contain \"..\".")
		}
	}
	rel, inside := within(f.Root, path.Clean(p))
	if !inside || !path.IsAbs(p) || strings.ContainsRune(p, 0) {
		return "", fault.Invalid("path", "must be a folder in "+f.Root+".")
	}
	return rel, nil
}

func explain(folder string, err error) error {
	var f *fault.Error
	switch {
	case errors.Is(err, errLink):
		f = fault.New(fault.NotFound, "%s goes through a symbolic link. Links are not followed, so open the folder that it points to.", folder)
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, unix.ENOTDIR), errors.Is(err, unix.ENAMETOOLONG):
		f = fault.New(fault.NotFound, "There is no folder %s.", folder)
	case errors.Is(err, fs.ErrPermission):
		f = fault.New(fault.SourceUnreachable, "tapeshelf is not allowed to open %s.", folder)
	case errors.Is(err, guard.ErrNoAnswer):
		f = fault.New(fault.SourceUnreachable, "%s does not answer. Check the server or the disk from which it comes.", folder)
	default:
		f = fault.New(fault.SourceUnreachable, "%s cannot be read.", folder)
	}
	f.Cause = err
	return f
}
