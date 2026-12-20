package describing

import (
	"context"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
)

// The folder of a collection is Config.Folder/<slug>. It has one folder for each run, with
// the number of the run as its name, and that of the last good run is the only one that
// counts. In it are
//
//	pictures/<SHA-256>   the pictures that an entry names, as the exporter sent them, until
//	                     the small ones are made; see pictures.go
//	view/…               the page of the exporter, if it has one
//	entries.jsonl        only while the run is going on

const (
	picturesFolder = "pictures"
	viewFolder     = "view"
	entriesFile    = "entries.jsonl"
)

type folder string

func (s *Service) folder(id string) folder { return folder(filepath.Join(s.Folder, id)) }

// folders returns the names of everything in Config.Folder.
func (s *Service) folders() (map[string]bool, error) {
	entries, err := os.ReadDir(s.Folder)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	all := map[string]bool{}
	for _, e := range entries {
		all[e.Name()] = true
	}
	return all, err
}

func (f folder) run(name string) string { return filepath.Join(string(f), name) }

func (f folder) removeAll() error { return os.RemoveAll(string(f)) }

// removeOthers deletes everything but one run.
func (f folder) removeOthers(keep string) error {
	entries, err := os.ReadDir(string(f))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	for _, e := range entries {
		if e.Name() != keep {
			err = errors.Join(err, os.RemoveAll(f.run(e.Name())))
		}
	}
	return err
}

func pictureFile(run string, hash catalog.SHA256) string {
	return filepath.Join(run, picturesFolder, hex.EncodeToString(hash[:]))
}

// takeOver puts a picture of an earlier run into the folder of this one. Usually it is gone,
// because the small one is there. Only if it was not made yet, the new run has to have it.
func (b *bundle) takeOver(from string, hash catalog.SHA256) error {
	before, after := pictureFile(from, hash), pictureFile(b.folder, hash)
	err := os.Link(before, after)
	if err == nil || errors.Is(err, fs.ErrExist) || errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	// Some file systems have no links.
	in, err := os.Open(before)
	if err != nil {
		return err
	}
	defer in.Close()
	return b.copy(after, in)
}

// keepPictures deletes what no entry of the run needs any more, for a collection that has
// lost its exporter.
func (s *Service) keepPictures(ctx context.Context, c collection.Described, run string) error {
	f := s.folder(c.ID)
	if err := f.removeOthers(run); err != nil {
		return err
	}
	entries, err := os.ReadDir(filepath.Join(f.run(run), picturesFolder))
	if errors.Is(err, fs.ErrNotExist) {
		return os.RemoveAll(f.run(run))
	}
	if err != nil {
		return err
	}
	needed := map[string]bool{}
	for after, more := "", true; more; {
		some, err := s.Catalog.SummaryEntries(ctx, c.Row, after, atOnce)
		if err != nil {
			return err
		}
		for _, e := range some {
			if e.PictureHash != nil {
				needed[hex.EncodeToString(e.PictureHash[:])] = true
			}
			after = e.Path
		}
		more = len(some) == atOnce
	}
	for _, e := range entries {
		if !needed[e.Name()] {
			err = errors.Join(err, os.RemoveAll(filepath.Join(f.run(run), picturesFolder, e.Name())))
		}
	}
	return errors.Join(err, os.RemoveAll(filepath.Join(f.run(run), viewFolder)))
}

// syncFile makes sure that a file is on the disk.
func syncFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

// syncAll does it for everything below a folder, also the folders themselves.
func syncAll(path string) error {
	err := filepath.WalkDir(path, func(path string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return syncFile(path)
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}
