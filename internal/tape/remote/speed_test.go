package remote

import (
	"context"
	"io"
	"syscall"
	"testing"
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

func computing() time.Duration {
	var u syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &u); err != nil {
		return 0
	}
	return time.Duration(u.Utime.Nano() + u.Stime.Nano())
}

// endless is a drive with a tape that has room for everything and keeps nothing.
type endless struct{ tape.Drive }

func (endless) Info() tape.DriveInfo { return tape.DriveInfo{Serial: "HU1", Generation: 9} }
func (endless) Mount(context.Context, tape.MountMode) (tape.Volume, error) {
	return endlessVolume{}, nil
}

type endlessVolume struct{ tape.Volume }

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
func (endlessVolume) Open(_ context.Context, _ string, _, length int64) (io.ReadCloser, error) {
	return io.NopCloser(io.LimitReader(endlessFile{}, length)), nil
}

type endlessFile struct{}

func (endlessFile) Write(p []byte) (int, error) { return len(p), nil }
func (endlessFile) Read(p []byte) (int, error)  { return len(p), nil }
func (endlessFile) Close() error                { return nil }
func (endlessFile) Abort()                      {}
