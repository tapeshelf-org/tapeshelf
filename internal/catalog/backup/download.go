package backup

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"slices"
	"syscall"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/guard"
)

// MediaType is the type of a backup.
const MediaType = "application/zstd"

// downloadLimit is how long somebody waits for the folder when a download begins, and for
// each part of the file. A disk that sleeps needs some seconds.
const downloadLimit = 30 * time.Second

// Download is an open backup. It stays complete when the file is deleted meanwhile, for
// example because a new backup was made.
type Download struct {
	File
	io.ReadSeeker // the content
	close         func()
}

// NewDownload returns a Download of any content. Tests of the pages use it without a folder.
func NewDownload(file File, content io.ReadSeeker, close func()) *Download {
	return &Download{file, content, close}
}

// Close must be called after the last read.
func (d *Download) Close() { d.close() }

// Download opens a backup that Status lists. Any other name does not exist, whatever is in
// the folder, so the name may come from a request.
//
// The content is read until ctx ends. Every read goes through the guard.
func (b *Backups) Download(ctx context.Context, name string) (*Download, error) {
	current, err := b.Settings(ctx)
	if err != nil {
		return nil, err
	}
	dir := current.Catalog.BackupDir.Value
	type opened struct {
		File
		file *os.File
	}
	found, err := inFolder(ctx, b, "download", dir, downloadLimit, func(ctx context.Context, f *folder) (opened, error) {
		file, handle, err := f.open(name)
		if err == nil && ctx.Err() != nil { // nobody waits any more
			handle.Close()
			err = ctx.Err()
		}
		return opened{file, handle}, err
	})
	if err != nil {
		return nil, unreadable(ctx, name, err)
	}
	content := &guardedFile{ctx: ctx, b: b, dir: dir, name: name, file: found.file}
	return NewDownload(found.File, io.NewSectionReader(content, 0, found.Size), content.Close), nil
}

func (f *folder) open(name string) (File, *os.File, error) {
	finished, _, err := f.list(time.Now())
	if err != nil {
		return File{}, nil, err
	}
	i := slices.IndexFunc(finished, func(file File) bool { return file.Name == name })
	if i < 0 {
		return File{}, nil, fs.ErrNotExist
	}
	if err := f.step("read"); err != nil {
		return File{}, nil, err
	}
	// The root does not follow a link that leads out of the folder, if somebody puts one there
	// in this moment.
	handle, err := f.root.Open(name)
	if err != nil {
		return File{}, nil, err
	}
	info, err := handle.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = fs.ErrNotExist
	}
	if err != nil {
		handle.Close()
		return File{}, nil, err
	}
	file := finished[i]
	file.Size = info.Size()
	return file, handle, nil
}

// unreadable says what the user can do when a backup cannot be opened.
func unreadable(ctx context.Context, name string, err error) error {
	message := "The backup cannot be read. The server log says why."
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, fs.ErrNotExist) && !errors.Is(err, errMissing):
		return fault.New(fault.NotFound, "There is no backup %s in the backup folder.", name)
	case errors.Is(err, fs.ErrPermission):
		message = "tapeshelf may not read this backup. Check the permissions of the backup folder and of the file."
	case errors.Is(err, errMissing), errors.Is(err, errNoFolder), errors.Is(err, syscall.ENOTDIR), errors.Is(err, guard.ErrNoAnswer):
		message = explain(err)
	}
	return &fault.Error{Code: fault.SourceUnreachable, Message: message, Cause: err}
}

// guardedFile reads a file that can hang.
type guardedFile struct {
	ctx       context.Context
	b         *Backups
	dir, name string
	file      *os.File
}

func (g *guardedFile) ReadAt(p []byte, offset int64) (int, error) {
	file, before, size := g.file, g.b.before, len(p)
	content, err := guard.Within(g.ctx, &g.b.guard, "download "+g.dir, downloadLimit, func(context.Context) ([]byte, error) {
		if err := before("download", "read"); err != nil {
			return nil, err
		}
		// Not p: a call that hangs can write into it when somebody else has it already.
		content := make([]byte, size)
		n, err := file.ReadAt(content, offset)
		return content[:n], err
	})
	if err != nil && err != io.EOF && g.ctx.Err() == nil {
		g.b.Log.Warn("a download of a backup was cut off", "folder", g.dir, "file", g.name, "err", err)
	}
	return copy(p, content), err
}

// Close does not wait for a share that hangs.
func (g *guardedFile) Close() {
	go g.file.Close()
}
