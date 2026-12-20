package buffer

import (
	"fmt"
	"math"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/pipeline"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

// shrunk is how many times smaller than in reality the sizes and the speeds are here, so the times
// are the real ones.
const shrunk = 10_000

// share is a file of zeros on a share with a speed, which says nothing for some time after each
// gigabyte.
type share struct {
	size  int64
	speed float64 // bytes per second
	gap   time.Duration
}

func (s share) Open() (pipeline.Content, error) { return &shareContent{share: s}, nil }

type shareContent struct {
	share
	read, next int64
}

func (c *shareContent) Info() pipeline.Info { return pipeline.Info{Size: c.size, Device: 4711} }
func (c *shareContent) Check() error        { return nil }
func (c *shareContent) Close() error        { return nil }

func (c *shareContent) Read(p []byte) (int, error) {
	if c.read >= c.next {
		time.Sleep(c.gap)
		c.next += gb / shrunk
	}
	clear(p)
	c.read += int64(len(p))
	time.Sleep(time.Duration(float64(len(p)) / c.speed * float64(time.Second)))
	return len(p), nil
}

// The pipeline does on the simulated drive what the Model says, and that is better than the other
// ways to use the same room. No job takes more than a tenth longer than reading its source.
func TestTheModelIsRight(t *testing.T) {
	t.Parallel()
	const size = 10 * gb
	for _, tt := range []struct {
		name  string
		share share
		total int64
	}{
		{"10 MB/s", share{speed: 10 * mb}, 150 * gb},
		{"38 MB/s", share{speed: 38 * mb}, 150 * gb},
		{"46 MB/s", share{speed: 46 * mb}, 150 * gb},
		{"a short job", share{speed: 38 * mb}, 8 * gb},
		{"a job that is a little longer than the buffer", share{speed: 46 * mb}, 16 * gb},
		{"110 MB/s with gaps", share{speed: 110 * mb, gap: 10 * time.Second}, 150 * gb},
		{"200 MB/s with gaps", share{speed: 200 * mb, gap: time.Second}, 150 * gb},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				// Files of 4 GB, and one that is larger than the buffer.
				sizes := []int64{min(13*gb, tt.total/2)}
				for left := tt.total - sizes[0]; left > 0; left -= 4 * gb {
					sizes = append(sizes, min(left, 4*gb))
				}
				stats, took := simulate(t, tt.share, size, tt.total, sizes)

				// What the source gives in a second, with its gaps.
				perGB := time.Duration(gb/tt.share.speed*float64(time.Second)) + tt.share.gap
				source := int64(gb / perGB.Seconds())
				m := ModelOf(Tape{5, tt.total}, source)
				want := m.Through(size, 0)
				if stops := stats.Stops + stats.Refills; math.Abs(float64(stops-want.Stops)) > 1 {
					t.Errorf("the tape has stopped %d times, and the model says %d", stops, want.Stops)
				}
				if took > want.Time*11/10 || took < want.Time*99/100 {
					t.Errorf("it took %s, and the model says %s", took, want.Time)
				}
				halves := int(math.Ceil(float64(tt.total)/(size/2))) - 1
				if tt.total > 100*gb && stats.Stops+stats.Refills >= halves/2 {
					t.Errorf("%d stops are not less than with filling and emptying in turns: %d, with two halves: %d", stats.Stops+stats.Refills, halves/2, halves)
				}
			})
		})
	}
}

// simulate writes files from a share to a simulated tape through a buffer.
func simulate(t *testing.T, s share, size, total int64, sizes []int64) (pipeline.Stats, time.Duration) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	shelf, err := fake.Open(t.TempDir())
	must(err)
	drive, err := shelf.AddDrive(fake.DriveOptions{Serial: "HU1", Generation: 5})
	must(err)
	blank, err := shelf.AddTape(fake.TapeOptions{Generation: 5, Capacity: 1500 * gb / shrunk})
	must(err)
	must(drive.Insert(blank))
	must(drive.Load(t.Context()))
	must(drive.Format(t.Context(), tape.FormatOptions{Name: "Test", Barcode: "T00001L5"}))
	v, err := drive.Mount(t.Context(), tape.ReadWrite)
	must(err)

	g := tape.Generation(5)
	_, fastest := g.Native()
	o := pipeline.Options{
		Buffer: 500 * mb / shrunk, Block: 1000, StageBelow: g.Slowest() / shrunk, Staging: t.TempDir(), StagingLimit: size / shrunk,
		Total: total / shrunk, Fastest: fastest / shrunk, Slowest: g.Slowest() / shrunk, DriveMemory: g.Memory() / shrunk,
	}
	s.speed /= shrunk
	files := func(yield func(pipeline.File) bool) {
		for i, size := range sizes {
			s.size = size / shrunk
			if !yield(pipeline.File{Name: fmt.Sprint(i), Source: s, Stage: s.gap > 0}) {
				return
			}
		}
	}
	begin := time.Now()
	var took time.Duration
	stats, err := pipeline.New().Write(t.Context(), v, files, o, func(r pipeline.Result) error {
		took = time.Since(begin)
		return r.Err
	})
	must(err)
	must(v.Unmount())
	return stats, took
}
