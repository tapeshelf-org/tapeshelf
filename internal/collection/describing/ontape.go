package describing

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/ontape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary"
)

// This file has what a tape gets of the last good summary: the same as the frame in the page
// of a collection, with only the entries of which the tape has content.

// NamesOf returns the tapes that a file can still be on, by their numbers in the catalog.
func NamesOf(tapes []library.Tape) map[int64]summary.Named {
	names := map[int64]summary.Named{}
	for _, t := range tapes {
		if t.Condition == library.OK || t.Condition == library.Damaged {
			names[t.Row] = summary.Named{ID: t.ID, Name: t.Name}
		}
	}
	return names
}

// OnTape is ontape.Summaries.Of. A picture that is not made yet counts as one that there is
// not: no job waits for it, and the next one that adds something to the tape can have it.
func (s *Service) OnTape(ctx context.Context, id string, t library.Tape) (*ontape.Summary, error) {
	v, err := s.View(ctx, id)
	if v == nil || err != nil {
		return nil, err
	}
	tapes, err := s.Tapes(ctx)
	if err != nil {
		return nil, err
	}
	names := NamesOf(tapes)
	this := summary.Named{ID: t.ID, Name: t.Name}
	names[t.Row] = this
	result := &ontape.Summary{Header: v.header(), OwnView: v.Own, View: s.DefaultView, Ended: v.c.Exporter == nil}
	result.Header.Tape = &this
	if v.Own {
		if result.View, err = v.files(); errors.Is(err, fs.ErrNotExist) {
			// Another run has taken the place of this one, and its folder is gone.
			return nil, fmt.Errorf("%w: %w", catalog.ErrOtherRun, err)
		} else if err != nil {
			return nil, err
		}
	}
	result.Entries = func(ctx context.Context, after string, limit int) ([]ontape.SummaryEntry, error) {
		some, err := s.Catalog.SummaryEntriesOnTape(ctx, v.c.Row, v.last.Run, t.Row, after, limit)
		entries := make([]ontape.SummaryEntry, len(some))
		for i, e := range some {
			entries[i] = ontape.SummaryEntry{ViewEntry: viewEntry(e, names), Hash: e.PictureHash}
		}
		return entries, err
	}
	result.Pictures = func(ctx context.Context, hashes []catalog.SHA256) (map[catalog.SHA256]int64, error) {
		if s.Pictures == nil {
			return nil, nil
		}
		return s.Pictures.Store.Have(ctx, v.c.Row, hashes)
	}
	result.JPEG = func(ctx context.Context, hash catalog.SHA256) ([]byte, error) {
		return s.Pictures.Store.JPEG(ctx, v.c.Row, hash)
	}
	return result, nil
}

// viewEntry is an entry for data.js, without its picture.
func viewEntry(e catalog.ViewedEntry, tapes map[int64]summary.Named) summary.ViewEntry {
	one := summary.ViewEntry{Entry: e.Entry, OnNAS: e.OnNAS, Kept: e.Kept}
	for _, row := range e.Tapes {
		if t, ok := tapes[row]; ok {
			one.Tapes = append(one.Tapes, t)
		}
	}
	return one
}

// files returns the whole page that the exporter has brought, by the names of the files. The
// limits are those of the bundle, so they hold unless somebody has changed the folder.
func (v *View) files() (map[string][]byte, error) {
	files, limits, left := map[string][]byte{}, summary.DefaultLimits(), summary.DefaultLimits().ViewBytes
	root, err := os.OpenRoot(v.folder())
	if err != nil {
		return nil, err
	}
	defer root.Close()
	err = fs.WalkDir(root.FS(), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if !d.Type().IsRegular() || len(files) == limits.ViewFiles {
			return fmt.Errorf("the folder %s has other files than the exporter has sent: %s", v.folder(), path)
		}
		f, err := root.Open(filepath.FromSlash(path))
		if err != nil {
			return err
		}
		defer f.Close()
		content, err := io.ReadAll(io.LimitReader(f, left+1))
		if left -= int64(len(content)); err == nil && left < 0 {
			return fmt.Errorf("the folder %s has more than %d bytes", v.folder(), limits.ViewBytes)
		}
		files[path] = content
		return err
	})
	if err != nil {
		return nil, err
	}
	return files, nil
}
