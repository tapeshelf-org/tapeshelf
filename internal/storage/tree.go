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

// Known returns what the catalog knows about the folders directly in another one,
// by their names. The path is relative to the storage folder, as in the catalog,
// and "" for the storage folder itself. A folder that is missing in the result was
// never scanned and is in no collection.
type Known func(ctx context.Context, folder string) (map[string]Facts, error)

// Tree returns the folders directly in a folder, in the order of the bytes of their
// names. The path is absolute, and "" is the storage folder. Links are not listed
// and not followed. known may be nil.
func (f *Folders) Tree(ctx context.Context, folder string, known Known) ([]Node, error) {
	rel, err := f.relative(folder)
	if err != nil {
		return nil, err
	}
	shown := path.Join(f.Root, rel)
	v, err := f.view(ctx)
	if err != nil {
		return nil, err
	}
	// The folder hangs if its mount does. One mount must not stop the others, so
	// each has its turns for itself.
	key := "folder root"
	if m, ok := v.at(path.Join(v.root, rel)); ok {
		if _, inside := within(v.root, m.path); inside {
			key = "folder " + strconv.Itoa(m.id)
		}
	}
	found, err := guarded(ctx, &f.guard, key, listLimit, func(ctx context.Context) ([]string, error) {
		return names(ctx, v.root, rel, fs.DirEntry.IsDir)
	})
	if err != nil {
		if ctx.Err() != nil {
			return nil, err
		}
		return nil, explain(shown, err)
	}
	var facts map[string]Facts
	if known != nil {
		if facts, err = known(ctx, rel); err != nil {
			return nil, err
		}
	}
	nodes := make([]Node, len(found))
	for i, name := range found {
		nodes[i] = Node{Name: name, Path: path.Join(shown, name), Facts: facts[name]}
	}
	return nodes, nil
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
	case errors.Is(err, errNoAnswer):
		f = fault.New(fault.SourceUnreachable, "%s does not answer. Check the server or the disk from which it comes.", folder)
	default:
		f = fault.New(fault.SourceUnreachable, "%s cannot be read.", folder)
	}
	f.Cause = err
	return f
}
