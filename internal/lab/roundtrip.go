package lab

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/ltfs"
)

// roundtripResults answers whether LTFS works in this container at all.
type roundtripResults struct {
	Steps []step `json:"steps"`
	Files int    `json:"files"`
	Bytes int64  `json:"bytes"`
	// Same is true when every file was read back and was the same.
	Same bool `json:"all_files_the_same"`
}

type step struct {
	Name    string  `json:"name"`
	Seconds float64 `json:"seconds"`
	MBps    float64 `json:"mb_s,omitempty"`
	Error   string  `json:"error,omitempty"`
}

func (l *lab) roundtrip(ctx context.Context, args []string) (err error) {
	var o targetOptions
	fs := l.flags("roundtrip", roundtripHelp)
	o.register(fs, true)
	total, fileSize := size(4e9), size(5e8)
	fs.Var(&total, "total", "how much to write, as a `size`")
	fs.Var(&fileSize, "file-size", "the `size` of each file")
	if err := parse(fs, args); err != nil {
		return err
	}
	var results roundtripResults
	ctx, r, err := l.newReport(ctx, "roundtrip", o.report, &results, func() string { return roundtripSummary(results) })
	if err != nil {
		return err
	}
	defer func() { err = r.finish(ctx, err) }()
	steps, err := r.table("steps.csv", "step", "seconds", "mb_s", "error")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, steps.close()) }()

	do := func(name string, bytes int64, f func() error) error {
		r.say("%s ...", name)
		start := time.Now()
		err := f()
		s := step{Name: name, Seconds: seconds(start)}
		if bytes > 0 {
			s.MBps = rateOf(bytes, time.Since(start))
		}
		if err != nil {
			s.Error = err.Error()
		}
		r.change(func() { results.Steps = append(results.Steps, s) })
		return errors.Join(err, steps.add(s.Name, s.Seconds, s.MBps, s.Error), r.save())
	}

	t, err := o.open(ctx, l, r)
	if err != nil {
		return err
	}
	r.change(func() { r.content.Target = t })
	if err := do("format", 0, func() error { return t.prepare(ctx, &o, r) }); err != nil {
		return err
	}
	var v volume
	mount := func(readOnly bool) func() error {
		return func() (err error) {
			v, err = t.mount(ctx, ltfs.MountOptions{ReadOnly: readOnly})
			return err
		}
	}
	if err := do("mount", 0, mount(false)); err != nil {
		return err
	}
	mounted := true
	defer func() {
		if mounted {
			err = errors.Join(err, stop(v))
		}
	}()
	count := int((total + fileSize - 1) / fileSize)
	names := make([]string, count)
	for i := range names {
		names[i] = fmt.Sprintf("roundtrip-%s-%03d.bin", r.content.Started.Format("150405"), i)
	}
	written := int64(count) * int64(fileSize)
	if err := do("write and sync", written, func() error {
		for _, name := range names {
			if err := writeContent(ctx, t.space, filepath.Join(v.Dir(), name), name, int64(fileSize)); err != nil {
				return err
			}
		}
		_, err := v.Sync(ctx)
		return err
	}); err != nil {
		return err
	}
	if err := do("unmount", 0, func() error { mounted = false; return stop(v) }); err != nil {
		return err
	}
	if err := do("mount again, read-only", 0, mount(true)); err != nil {
		return err
	}
	mounted = true
	if err := do("read back and compare", written, func() error {
		for _, name := range names {
			if err := compareContent(ctx, filepath.Join(v.Dir(), name), name, int64(fileSize)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	r.change(func() { results.Files, results.Bytes, results.Same = count, written, true })
	if err := do("unmount again", 0, func() error { mounted = false; return stop(v) }); err != nil {
		return err
	}
	if t.ltfs == nil {
		return nil
	}
	return do("ltfsck", 0, func() error { _, err := t.ltfs.Check(ctx); return err })
}

// ioSize is the block size of the commands that do not measure one.
const ioSize = 1 << 20

// writeContent writes the generated content with this name.
func writeContent(ctx context.Context, room *space, path, name string, size int64) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	// Neither side has a method that would pass by the buffer and the limit.
	_, err = io.CopyBuffer(limitedWriter{f, room}, stoppable{ctx, contentOf(name, size)}, make([]byte, ioSize))
	return errors.Join(err, f.Close())
}

// limitedWriter asks before it writes.
type limitedWriter struct {
	w     io.Writer
	space *space
}

func (l limitedWriter) Write(p []byte) (int, error) {
	if err := l.space.take(int64(len(p))); err != nil {
		return 0, err
	}
	return l.w.Write(p)
}

// errDiffers means that a file on the tape is not what was written.
var errDiffers = errors.New("the file differs from what was written")

// compareContent compares a file with the generated content with this name.
func compareContent(ctx context.Context, path, name string, size int64) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	dropFromCache(f.Fd())
	want := contentOf(name, size)
	a, b := make([]byte, ioSize), make([]byte, ioSize)
	for at := int64(0); ; at += ioSize {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, errA := io.ReadFull(f, a)
		m, errB := io.ReadFull(want, b)
		if errA != nil && errA != io.EOF && errA != io.ErrUnexpectedEOF {
			return errA
		}
		if n != m || !bytes.Equal(a[:n], b[:m]) {
			return fmt.Errorf("%s at about byte %d: %w", filepath.Base(path), at, errDiffers)
		}
		if errA != nil || errB != nil {
			return nil
		}
	}
}

// stoppable is a reader that ends with its context.
type stoppable struct {
	ctx context.Context
	r   io.Reader
}

func (s stoppable) Read(p []byte) (int, error) {
	if err := s.ctx.Err(); err != nil {
		return 0, err
	}
	return s.r.Read(p)
}

func roundtripSummary(results roundtripResults) string {
	text := ""
	for _, s := range results.Steps {
		outcome := "ok"
		if s.Error != "" {
			outcome = s.Error
		}
		rate := ""
		if s.MBps > 0 {
			rate = fmt.Sprintf("%.1f MB/s", s.MBps)
		}
		text += fmt.Sprintf("%-24s %9.1f s  %-12s %s\n", s.Name, s.Seconds, rate, outcome)
	}
	if results.Same {
		text += fmt.Sprintf("\n%d files, %s: read back after a new mount and the same as written.\n", results.Files, formatSize(results.Bytes))
	}
	return text
}
