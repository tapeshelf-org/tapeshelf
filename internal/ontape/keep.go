package ontape

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"hash/maphash"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/klauspost/compress/zstd"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// This file keeps the list of files of a tape on a disk, for whoever needs it when the tape
// is not in the drive any more.

// Keep writes tape.json and the manifest into dir, a folder on a disk that has no such files.
// Every line is parsed and written again, so what is there is right, whatever the tape has.
// It writes at most about limit bytes; more is ErrTooLarge.
//
// If the error is ErrDamaged, dir has the lines before the damage, as a list that is whole.
// After any other error, what is there is of no use.
func (f *Folder) Keep(ctx context.Context, dir string, limit int64) error {
	if err := os.MkdirAll(filepath.Join(dir, folder), 0o700); err != nil {
		return err
	}
	info := f.Info
	var damage error
	list, err := keepFile(dir, manifestFile, func(out io.Writer) error {
		z, err := zstd.NewWriter(&limited{w: out, left: limit}, zstd.WithEncoderLevel(zstd.SpeedFastest), zstd.WithEncoderConcurrency(1))
		if err != nil {
			return err
		}
		defer z.Close() // a second time is no error
		buffer := appendHeader(nil)
		info.ManifestLines = 0
		err = f.Manifest(ctx, func(l Line) error {
			buffer = l.appendTo(buffer)
			_, err := z.Write(buffer)
			buffer = buffer[:0]
			info.ManifestLines++
			return err
		})
		if errors.Is(err, ErrDamaged) && !final(ctx, err) {
			damage, err = err, nil
		}
		if err == nil {
			_, err = z.Write(buffer) // the header of an empty list
		}
		return errors.Join(err, z.Close())
	})
	if err != nil {
		return err
	}
	info.Photos, info.Files = nil, []File{list}
	_, err = keepFile(dir, infoFile, func(out io.Writer) error { return json.NewEncoder(out).Encode(info) })
	return errors.Join(err, damage)
}

// Unlisted returns the files on v, the mounted tape, that its manifest does not have, in the order of their data. The
// tape can have such files if it was full before a job had described it anew, or if the job was stopped
// there. Files without content have no data that could be lost, and duplicates of them are often under
// another name, so they are left out. If the manifest is damaged, the error is ErrDamaged.
func (f *Folder) Unlisted(ctx context.Context, v tape.Volume) (all []tape.File, err error) {
	// A hash takes less memory than a name, and a tape can have millions of them. Two names with the
	// same one are less likely than any fault of the tape.
	seed, listed := maphash.MakeSeed(), map[uint64]struct{}{}
	err = f.Manifest(ctx, func(l Line) error {
		listed[maphash.String(seed, l.Name)] = struct{}{}
		return nil
	})
	if err != nil {
		return nil, err
	}
	files, err := v.List(ctx)
	for _, one := range files {
		if _, ok := listed[maphash.String(seed, one.Path)]; !ok && one.Size > 0 && !Own(one.Path) {
			all = append(all, one)
		}
	}
	return all, err
}

// keepFile writes a file that is on the disk when it returns.
func keepFile(dir, name string, write func(io.Writer) error) (_ File, err error) {
	out, err := os.OpenFile(filepath.Join(dir, folder, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return File{}, err
	}
	defer func() { err = errors.Join(err, out.Close()) }()
	buffered := bufio.NewWriter(out)
	sum := sha256.New()
	count := &counter{w: io.MultiWriter(buffered, sum)}
	err = write(count)
	return File{Name: name, Size: count.n, SHA256: Hash(sum.Sum(nil))}, errors.Join(err, buffered.Flush(), out.Sync())
}

// Kept opens what Keep has written into dir. Only Info and Manifest are of use.
func Kept(ctx context.Context, dir string) (*Folder, error) { return Open(ctx, onDisk(dir)) }

// onDisk is a folder on a disk as a volume.
type onDisk string

func (d onDisk) Stat(path string) (tape.File, error) {
	info, err := os.Stat(filepath.Join(string(d), filepath.FromSlash(path)))
	if err != nil {
		return tape.File{}, err
	}
	return tape.File{Path: path, Size: info.Size(), ModTime: info.ModTime()}, nil
}

func (d onDisk) Open(_ context.Context, path string, offset, length int64) (io.ReadCloser, error) {
	in, err := os.Open(filepath.Join(string(d), filepath.FromSlash(path)))
	if err != nil {
		return nil, err
	}
	if length == tape.ToEnd {
		info, err := in.Stat()
		if err != nil {
			return nil, errors.Join(err, in.Close())
		}
		length = info.Size() - offset
	}
	if offset < 0 || length < 0 {
		return nil, errors.Join(&fs.PathError{Op: "read", Path: path, Err: fmt.Errorf("%d bytes from %d on", length, offset)}, in.Close())
	}
	return struct {
		io.Reader
		io.Closer
	}{io.NewSectionReader(in, offset, length), in}, nil
}
