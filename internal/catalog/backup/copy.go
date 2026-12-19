package backup

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/klauspost/compress/zstd"
	"golang.org/x/sys/unix"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
)

const (
	// copyPattern has the copies in the data directory, with the files that SQLite
	// puts next to them.
	copyPattern = "catalog-copy-*"
	// dataReserve stays free in the data directory. Without room there, the catalog
	// could not be written any more.
	dataReserve = 200_000_000
)

var errNoRoomForCopy = errors.New("not enough room in the data directory for a copy of the catalog")

// removeCopies deletes what a process that was killed has left behind. Nothing may
// be copying.
func (b *Backups) removeCopies() error {
	names, err := filepath.Glob(filepath.Join(b.DataDir, copyPattern))
	for _, name := range names {
		err = errors.Join(err, os.Remove(name))
	}
	return err
}

// copyCatalog makes an uncompressed copy of the catalog and returns its path. The
// caller deletes it.
//
// It is in the data directory, because that is the one place that is certainly there,
// on a local disk, and large enough for a catalog.
func (b *Backups) copyCatalog(ctx context.Context, copyTo func(context.Context, string) error) (string, error) {
	size, err := b.Store.Size(ctx)
	if err != nil {
		return "", err
	}
	var disk unix.Statfs_t
	if err := unix.Statfs(b.DataDir, &disk); err != nil {
		return "", &fs.PathError{Op: "statfs", Path: b.DataDir, Err: err}
	}
	if free := int64(disk.Bavail) * int64(disk.Bsize); free < size+b.reserve {
		return "", fmt.Errorf("%w: %d bytes are free, %d are needed", errNoRoomForCopy, free, size+b.reserve)
	}
	path := filepath.Join(b.DataDir, "catalog-copy-"+rand.Text()+".tmp")
	err = copyTo(ctx, path)
	if errors.Is(err, store.ErrNoRoom) {
		err = fmt.Errorf("%w: %w", errNoRoomForCopy, err)
	}
	return path, err
}

// Export writes a compressed copy of the catalog, as it is now, to w, for a tape. It is
// what a backup has in it, except for what must not leave the house: the addresses for
// messages, and the commands that run before a snapshot. Unpack reads it. Writers of the
// catalog go on meanwhile.
//
// For some minutes it needs as much room in the data directory as the catalog. The
// first byte comes only when that copy is complete.
func (b *Backups) Export(ctx context.Context, w io.Writer) error {
	path, err := b.copyCatalog(ctx, b.Store.CopyForTape)
	if err != nil {
		return err
	}
	defer os.Remove(path)
	_, err = pack(ctx, w, path)
	return err
}

// pack compresses a file and returns its size.
func pack(ctx context.Context, w io.Writer, path string) (size int64, err error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return 0, err
	}
	// Much of a catalog is hashes, which nothing can make smaller. So a better level
	// takes much longer and saves little: the 85 MB of 300,000 files become 43 MB in
	// 0.3 s with this one, 42 MB in 1.4 s with SpeedBetterCompression, and 38 MB in 5 s
	// with the best one on two threads. One thread leaves the others to a job that
	// writes a tape.
	z, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedFastest), zstd.WithEncoderConcurrency(1))
	if err != nil {
		return 0, err
	}
	z.ResetContentSize(w, info.Size()) // so that tools can show the size
	_, err = io.Copy(z, cancellable{ctx, f})
	return info.Size(), errors.Join(err, z.Close())
}

// Unpack reads what Export has written and writes the database to w. It fails if
// anything is missing or was changed. Under the name store.FileName, store.Open then
// opens it, and adds the migrations that it lacks.
func Unpack(ctx context.Context, w io.Writer, r io.Reader) error {
	// zstd itself accepts no larger window either without being told to. The file may
	// come from a tape that anybody has written.
	z, err := zstd.NewReader(cancellable{ctx, r}, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxWindow(128<<20))
	if err != nil {
		return err
	}
	defer z.Close()
	n, err := io.Copy(w, z)
	if err == nil && n == 0 {
		return io.ErrUnexpectedEOF // an empty file is valid for zstd
	}
	return err
}

// cancellable ends with ctx.
type cancellable struct {
	ctx context.Context
	r   io.Reader
}

func (c cancellable) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}
