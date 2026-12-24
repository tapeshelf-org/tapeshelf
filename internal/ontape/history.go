package ontape

import (
	"context"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// This file is about a tape to which the files of older tapes have moved. It keeps the manifests of
// these, as they were:
//
//	history/T001.csv.zst   the manifest of T001
//
// Nothing needs them to read the new tape. They say where each file was before and when it was
// written there.

const (
	historyFolder = "history/"
	historyEnd    = ".csv.zst"
)

// ofHistory says whether a file of the folder is one of those in this file.
func ofHistory(name string) bool { return strings.HasPrefix(name, historyFolder) }

// Manifests are files on a disk with the manifests of other tapes, by the numbers of these.
type Manifests map[string]string

// WriteMoved is Write for a tape that has now everything that older ones had, with their manifests.
func (w *Writer) WriteMoved(ctx context.Context, v tape.Volume, t library.Tape, c Collection, old Manifests) (Info, error) {
	return w.writeAll(ctx, v, t, c, ChainState{}, false, old)
}

// addHistory writes the manifests of other tapes under their first names.
func addHistory(ctx context.Context, v tape.Volume, info *Info, old Manifests) error {
	for _, number := range slices.Sorted(maps.Keys(old)) {
		f, err := create(ctx, v, historyFolder+number+historyEnd, info.WrittenAt, func(out io.Writer) error {
			in, err := os.Open(old[number])
			if err != nil {
				return err
			}
			defer in.Close()
			_, err = io.Copy(out, in)
			return err
		})
		if err != nil {
			return err
		}
		info.Files = append(info.Files, f)
	}
	return nil
}

// KeepManifest writes the manifest of a tape to a file on a disk, as it is on the tape. After an
// error, there is no such file.
func (f *Folder) KeepManifest(ctx context.Context, to string) (err error) {
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	out, err := os.OpenFile(to+unfinished, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	err = f.file(ctx, manifestFile, func(in io.Reader) error { _, err := io.Copy(out, in); return err })
	if err = errors.Join(err, out.Sync(), out.Close()); err != nil {
		return errors.Join(err, os.Remove(out.Name()))
	}
	return os.Rename(out.Name(), to)
}

// unfinishedHistory returns the first names that an interrupted Write has left.
func unfinishedHistory(ctx context.Context, v tape.Volume) ([]string, error) {
	names, err := inFolder(ctx, v, historyFolder)
	return slices.DeleteFunc(names, func(name string) bool { return !strings.HasSuffix(name, unfinished) }), err
}
