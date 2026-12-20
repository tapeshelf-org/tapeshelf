package pipeline

import (
	"context"
	"fmt"
	"io"
	"slices"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// nowhere is a volume that takes everything at once and keeps nothing. Reading
// returns zeros.
type nowhere struct {
	tape.Volume
	size int64
}

func (nowhere) Create(context.Context, string, time.Time) (tape.FileWriter, error) {
	return nowhereFile{}, nil
}

func (v nowhere) Open(context.Context, string, int64, int64) (io.ReadCloser, error) {
	return io.NopCloser(io.LimitReader(zeros{}, v.size)), nil
}

type nowhereFile struct{}

func (nowhereFile) Write(p []byte) (int, error) { return len(p), nil }
func (nowhereFile) Close() error                { return nil }
func (nowhereFile) Abort()                      {}

// zeros is a source in memory that costs nothing but clearing the block.
type zeros struct{ size int64 }

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }
func (z zeros) Open() (Content, error)   { return z, nil }
func (z zeros) Info() Info               { return Info{Size: z.size, Device: 1} }
func (zeros) Check() error               { return nil }
func (zeros) Close() error               { return nil }

// BenchmarkWrite measures the pipeline alone, with SHA-256 and the real memory:
//
//	go test -run '^$' -bench . -benchmem ./internal/pipeline
//
// An LTO-5 drive takes 140 MB/s, and an LTO-9 drive 400 MB/s.
func BenchmarkWrite(b *testing.B) {
	for _, c := range []struct {
		name  string
		size  int64
		files int
	}{{"one file of 4 GB", 4e9, 1}, {"1000 files of 1 MB", 1e6, 1000}, {"10000 files of 1 kB", 1e3, 10000}} {
		b.Run(c.name, func(b *testing.B) {
			files := func(yield func(File) bool) {
				for i := range c.files {
					if !yield(File{Name: fmt.Sprint(i), Source: zeros{c.size}}) {
						return
					}
				}
			}
			b.SetBytes(c.size * int64(c.files))
			b.ReportAllocs()
			p := New()
			for b.Loop() {
				if _, err := p.Write(b.Context(), nowhere{}, files, Options{}, func(r Result) error { return r.Err }); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkVerify(b *testing.B) {
	const size = 4e9
	p := New()
	var expected Expected
	_, err := p.Write(b.Context(), nowhere{}, slices.Values([]File{{Name: "a", Source: zeros{size}}}), Options{}, func(r Result) error {
		expected = r.Expected()
		return r.Err
	})
	if err != nil {
		b.Fatal(err)
	}
	b.SetBytes(size)
	b.ReportAllocs()
	for b.Loop() {
		_, err := p.Verify(b.Context(), nowhere{size: size}, slices.Values([]Expected{expected}), Options{}, func(v Verified) error { return v.Err })
		if err != nil {
			b.Fatal(err)
		}
	}
}

// The benchmarks do not run in make ci. This does, with the real memory and
// clock, and finds an allocation for each block.
func TestAllocations(t *testing.T) {
	p := New()
	const size = 100e6
	files := slices.Values([]File{{Name: "a", Source: zeros{size}}, {Name: "b", Source: zeros{size}}})
	allocations := testing.AllocsPerRun(1, func() {
		if _, err := p.Write(t.Context(), nowhere{}, files, Options{Buffer: 20e6}, func(r Result) error { return r.Err }); err != nil {
			t.Error(err)
		}
	})
	if allocations > 1000 { // 190 blocks; mmap and the timers for waiting need some
		t.Errorf("%v allocations", allocations)
	}
}

func TestConfigured(t *testing.T) {
	c, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + t.TempDir(), "TAPESHELF_BUFFER_MB=500"})
	if err != nil {
		t.Fatal(err)
	}
	s, err := c.WithUI(nil)
	if err != nil {
		t.Fatal(err)
	}
	if o := Configured(s.Writing, "/staging", 5); o.Buffer != 500e6 || o.StageBelow != 47e6 || o.Staging != "/staging" {
		t.Errorf("options = %+v", o)
	}
	// A gigabit network gives about 110 MB/s: enough for LTO-7, and too little for LTO-9.
	if o := Configured(s.Writing, "/staging", 7); o.StageBelow > 110e6 {
		t.Errorf("LTO-7: %+v", o)
	}
	if o := Configured(s.Writing, "/staging", 9); o.StageBelow != 177e6 {
		t.Errorf("LTO-9: %+v", o)
	}
	for set, want := range map[int]int64{0: 0, 60: 60e6} {
		s.Writing.StageBelowMBps.Value = set
		if o := Configured(s.Writing, "/staging", 9); o.StageBelow != want {
			t.Errorf("set to %d: %+v", set, o)
		}
	}
}
