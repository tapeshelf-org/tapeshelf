package remote

import (
	"context"
	"io"
	"strconv"
	"syscall"
	"testing"
	"testing/iotest"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// BenchmarkContent measures one file in both directions over a local connection, with both sides in
// this process and a tape that takes no time. An LTO-9 drive needs 400 MB/s. s/GB is the computing
// time of both sides together.
//
//	go test -run=- -bench=Content -benchtime=8000x ./internal/tape/remote
func BenchmarkContent(b *testing.B) {
	d := endless{}
	a := NewAgent(AgentOptions{Log: quiet, Drives: func(context.Context) ([]tape.Drive, error) { return []tape.Drive{d}, nil }})
	agent, main := direct(b)
	go func() { _ = a.Serve(agent) }()
	c, err := Connect(b.Context(), main, quiet)
	if err != nil {
		b.Fatal(err)
	}
	defer a.Shutdown(context.Background())
	defer c.Close()
	v, err := c.Offers()[0].Drive.Mount(b.Context(), tape.ReadWrite)
	if err != nil {
		b.Fatal(err)
	}
	piece := make([]byte, largestFrame)
	measured := func(b *testing.B, f func()) {
		b.SetBytes(largestFrame)
		before := computing()
		b.ResetTimer()
		f()
		b.ReportMetric((computing()-before).Seconds()/(float64(b.N)*largestFrame/1e9), "s/GB")
	}
	b.Run("write", func(b *testing.B) {
		measured(b, func() {
			w, err := v.Create(b.Context(), "file", time.Time{})
			if err != nil {
				b.Fatal(err)
			}
			for range b.N {
				if _, err := w.Write(piece); err != nil {
					b.Fatal(err)
				}
			}
			if err := w.Close(); err != nil {
				b.Fatal(err)
			}
		})
	})
	b.Run("read", func(b *testing.B) {
		measured(b, func() {
			r, err := v.Open(b.Context(), "file", 0, int64(b.N)*largestFrame)
			if err != nil {
				b.Fatal(err)
			}
			defer r.Close()
			for range b.N {
				if _, err := io.ReadFull(r, piece); err != nil {
					b.Fatal(err)
				}
			}
		})
	})
}

// BenchmarkDigest measures a check, where only hashes travel. One range has 1 GiB, as a large file.
//
//	go test -run=- -bench=Digest -benchtime=16000x ./internal/tape/remote
func BenchmarkDigest(b *testing.B) {
	d := endless{}
	a := NewAgent(AgentOptions{Log: quiet, Drives: func(context.Context) ([]tape.Drive, error) { return []tape.Drive{d}, nil }})
	agent, main := direct(b)
	go func() { _ = a.Serve(agent) }()
	c, err := Connect(b.Context(), main, quiet)
	if err != nil {
		b.Fatal(err)
	}
	defer a.Shutdown(context.Background())
	defer c.Close()
	v, err := c.Offers()[0].Drive.Mount(b.Context(), tape.ReadOnly)
	if err != nil {
		b.Fatal(err)
	}
	for _, size := range []int64{1 << 30, 1 << 20} {
		b.Run(strconv.FormatInt(size>>20, 10)+"MiB", func(b *testing.B) {
			var ranges []tape.Range
			for left := int64(b.N) * largestFrame; left > 0; left -= size {
				ranges = append(ranges, tape.Range{Path: "file" + strconv.FormatInt(left, 10), Length: min(left, size)})
			}
			b.SetBytes(largestFrame)
			before := computing()
			b.ResetTimer()
			if err := v.(tape.Digester).Digest(b.Context(), ranges, nil, func(_ tape.Range, d tape.Digest) error { return d.Err }); err != nil {
				b.Fatal(err)
			}
			b.ReportMetric((computing()-before).Seconds()/(float64(b.N)*largestFrame/1e9), "s/GB")
		})
	}
}

func computing() time.Duration {
	var u syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &u); err != nil {
		return 0
	}
	return time.Duration(u.Utime.Nano() + u.Stime.Nano())
}

// endless is a drive with a tape that has room for everything and keeps nothing.
type endless struct {
	tape.Drive
	damaged int64 // the byte of each file that cannot be read, if it is not 0
}

func (endless) Info() tape.DriveInfo { return tape.DriveInfo{Serial: "HU1", Generation: 9} }
func (d endless) Mount(context.Context, tape.MountMode) (tape.Volume, error) {
	return endlessVolume{damaged: d.damaged}, nil
}

type endlessVolume struct {
	tape.Volume
	damaged int64
}

func (endlessVolume) Info() tape.VolumeInfo { return tape.VolumeInfo{} }
func (endlessVolume) Usage() (tape.Usage, error) {
	return tape.Usage{Capacity: 1 << 60, Free: 1 << 60}, nil
}
func (endlessVolume) List(context.Context) ([]tape.File, error) { return nil, nil }
func (endlessVolume) Stat(path string) (tape.File, error)       { return tape.File{Path: path}, nil }
func (endlessVolume) Unmount() error                            { return nil }
func (endlessVolume) Create(context.Context, string, time.Time) (tape.FileWriter, error) {
	return endlessFile{}, nil
}
func (v endlessVolume) Open(_ context.Context, _ string, offset, length int64) (io.ReadCloser, error) {
	if v.damaged >= offset && v.damaged < offset+length && v.damaged > 0 {
		return io.NopCloser(io.MultiReader(io.LimitReader(endlessFile{}, v.damaged-offset), iotest.ErrReader(tape.ErrMedia))), nil
	}
	return io.NopCloser(io.LimitReader(endlessFile{}, length)), nil
}

type endlessFile struct{}

func (endlessFile) Write(p []byte) (int, error) { return len(p), nil }
func (endlessFile) Read(p []byte) (int, error)  { return len(p), nil }
func (endlessFile) Close() error                { return nil }
func (endlessFile) Abort()                      {}
