package remote

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/spool"
)

func (r *rig) digester(v tape.Volume) tape.Digester {
	r.Helper()
	d, ok := tape.As[tape.Digester](v)
	if !ok {
		r.Fatal("the volume is no Digester")
	}
	return d
}

func files(names ...string) (ranges []tape.Range) {
	for _, name := range names {
		ranges = append(ranges, tape.Range{Path: name, Length: tape.ToEnd})
	}
	return ranges
}

// The connection breaks at any byte, in both directions. Then no range has an answer that it did not
// get, and the drive comes back.
func TestDigestBreaksAnywhere(t *testing.T) {
	t.Parallel()
	const breaks = 40
	for name, which := range map[string]func(*line) *pipe{
		"to the agent":        func(l *line) *pipe { return l.up },
		"to the main program": func(l *line) *pipe { return l.down },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var total int64
			broken, some := 0, 0
			for i := range breaks + 1 {
				in(t, func(t *testing.T) {
					r := newRig(t, usual, fake.DriveOptions{Serial: "HU1", Generation: 5, Speed: fake.Instant}, 20e6, nil)
					r.ready()
					l := newLine()
					r.connect(l.way)
					v := r.mount()
					var ranges []tape.Range
					for k := range 30 {
						name := fmt.Sprint(k)
						r.put(v, name, 50_000)
						ranges = append(ranges, tape.Range{Path: name, Length: 1000, Content: true}, tape.Range{Path: name, Offset: 1000, Length: tape.ToEnd})
					}
					r.ok(v.Sync())
					r.ok(r.tape.Corrupt("29", 5000))
					synctest.Wait()
					before := which(l).total()
					if i > 0 {
						which(l).set(func(p *pipe) { p.cutAt = p.sent + max(1, total*int64(i)/(breaks+1)) })
					}
					n := 0
					err := r.digester(v).Digest(t.Context(), ranges, nil, func(of tape.Range, d tape.Digest) error {
						want := bytesOf(of.Path, 50_000)
						if of != ranges[n] || d.Err != nil {
							t.Errorf("%d: %+v, %v", n, of, d.Err)
						}
						if n++; of.Content && string(d.Content) != string(want[:1000]) {
							t.Errorf("%s has other content", of.Path)
						}
						if !of.Content && (d.Size != 49_000 || (d.SHA256 == sha256.Sum256(want[1000:])) == (of.Path == "29")) {
							t.Errorf("%s: %d bytes with the hash %x", of.Path, d.Size, d.SHA256)
						}
						return nil
					})
					switch {
					case i == 0:
						r.ok(err)
						total = which(l).total() - before
						return
					case err == nil && n == len(ranges): // only the end of the connection was cut
					default:
						broken++
						r.is(err, tape.ErrDriveGone)
						if n > 0 {
							some++
						}
					}
					if l.cut(); n > len(ranges) {
						t.Errorf("%d answers", n)
					}
					r.again()
					r.ok(r.mount().Unmount())
				})
			}
			if broken < breaks/2 {
				t.Errorf("only %d of %d calls were broken", broken, breaks)
			}
			t.Logf("%d bytes, %d calls were broken, %d of them after the first answer", total, broken, some)
		})
	}
}

// While the tape is slow, the caller hears how far it is, and a cancel or an error of done ends the
// reading at once. Then the drive is free.
func TestDigestOfASlowTape(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r := newRig(t, usual, fake.DriveOptions{}, 150e6, nil)
		r.ready()
		r.connect(newLine().way)
		v := r.mount()
		r.put(v, "a", 50e6)
		r.put(v, "b", 10)
		r.ok(v.Sync())
		d := r.digester(v)
		var steps []int64
		start, longest := time.Now(), time.Duration(0)
		var last time.Time
		read := func(bytes int64) {
			if steps = append(steps, bytes); len(steps) > 1 { // the tape winds in front of the first one
				longest = max(longest, time.Since(last))
			}
			last = time.Now()
		}
		r.ok(d.Digest(t.Context(), files("a"), read, func(_ tape.Range, d tape.Digest) error {
			if d.SHA256 != sha256.Sum256(bytesOf("a", 50e6)) {
				t.Error("another hash")
			}
			return d.Err
		}))
		took := time.Since(start)
		// A block of 1 MiB takes 75 seconds here.
		if longest > 80*time.Second+usual.watch || len(steps) < 40 || !slices.IsSorted(steps) || steps[len(steps)-1] > 50e6 {
			t.Errorf("%v apart, %d steps up to %d", longest, len(steps), steps[len(steps)-1])
		}

		for name, f := range map[string]func(ctx context.Context, cancel func()) error{
			"a cancel": func(ctx context.Context, cancel func()) error {
				time.AfterFunc(took/3, cancel)
				return d.Digest(ctx, files("a"), nil, func(tape.Range, tape.Digest) error { t.Error("it has an answer"); return nil })
			},
			"done": func(ctx context.Context, cancel func()) error {
				return d.Digest(ctx, files("b", "a"), nil, func(tape.Range, tape.Digest) error { return context.Canceled })
			},
		} {
			ctx, cancel := context.WithCancel(t.Context())
			start := time.Now()
			r.is(f(ctx, cancel), context.Canceled)
			if d := time.Since(start); d > took/2 {
				t.Errorf("%s: it has ended after %v of %v", name, d, took)
			}
			cancel()
			start = time.Now()
			file, err := v.Open(t.Context(), "b", 0, tape.ToEnd)
			r.ok(err)
			_, err = io.ReadAll(file)
			r.ok(errors.Join(err, file.Close()))
			if d := time.Since(start); d > took {
				t.Errorf("%s: the drive was busy for %v", name, d)
			}
		}
		r.ok(v.Unmount())
	})
}

// A drive that is lost in the middle ends the call, and does not make a range damaged.
func TestDigestOfADriveThatIsGone(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r := newRig(t, usual, fake.DriveOptions{}, 150e6, nil)
		r.ready()
		r.connect(newLine().way)
		v := r.mount()
		r.put(v, "a", 10)
		r.put(v, "b", 50e6)
		r.ok(v.Sync())
		time.AfterFunc(10*time.Minute, r.real.PowerOff)
		var got []string
		err := r.digester(v).Digest(t.Context(), files("a", "b"), nil, func(r tape.Range, d tape.Digest) error {
			got = append(got, fmt.Sprint(r.Path, d.Err))
			return nil
		})
		r.is(err, tape.ErrDriveGone)
		if !slices.Equal(got, []string{"a<nil>"}) {
			t.Errorf("answers: %q", got)
		}
	})
}

// A file that waits in the spool is not on the tape yet. A check writes it there first, and then reads
// the tape and not the disk.
func TestDigestOfTheSpool(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		dir, under := t.TempDir(), &reads{}
		r := newRig(t, usual, fake.DriveOptions{}, 150e6, func(d tape.Drive) tape.Drive {
			under.Drive = d
			return spool.New(under, spool.Options{
				Dir: dir, Size: 10_000 * MB, Least: 1000, Reserve: 1, Memory: 256 * MB,
				Fastest: 140 * MB, Slowest: 47 * MB, DriveMemory: 256 * MB, Log: quiet,
			})
		})
		r.ready()
		r.connect(newLine().way)
		v := r.spooled()
		r.ok(v.Begin(t.Context(), "key", tape.SpoolOptions{}))
		r.put(v, "a", 2000*MB)
		r.put(v, "b", 1000*MB)
		time.Sleep(time.Minute) // news of the spool arrive later
		if s := v.Spool(); s.Waiting == 0 || under.bytes.Load() != 0 {
			t.Fatalf("%+v, and %d bytes were read from the tape", s, under.bytes.Load())
		}
		n := 0
		r.ok(r.digester(v).Digest(t.Context(), files("a", "b"), nil, func(of tape.Range, d tape.Digest) error {
			if n++; d.SHA256 != sha256.Sum256(bytesOf(of.Path, int(d.Size))) {
				t.Errorf("%s has another hash", of.Path)
			}
			return d.Err
		}))
		if s := v.Spool(); n != 2 || s.Waiting != 0 || under.bytes.Load() != 3000*MB {
			t.Errorf("%d answers, %+v, and %d bytes were read from the tape", n, s, under.bytes.Load())
		}
		r.ok(v.Unmount())
	})
}

// reads counts the bytes that come from the tape.
type reads struct {
	tape.Drive
	bytes atomic.Int64
}

func (d *reads) Mount(ctx context.Context, mode tape.MountMode) (tape.Volume, error) {
	v, err := d.Drive.Mount(ctx, mode)
	if err != nil {
		return nil, err
	}
	return readsVolume{v, d}, nil
}

type readsVolume struct {
	tape.Volume
	d *reads
}

func (v readsVolume) Open(ctx context.Context, path string, offset, length int64) (io.ReadCloser, error) {
	in, err := v.Volume.Open(ctx, path, offset, length)
	if err != nil {
		return nil, err
	}
	return struct {
		io.Reader
		io.Closer
	}{io.TeeReader(in, v), in}, nil
}

func (v readsVolume) Write(p []byte) (int, error) {
	v.d.bytes.Add(int64(len(p)))
	return len(p), nil
}

// More ranges than fit into one call get their answers as if it was one. What follows a damaged range
// is left out, also if it belongs to the next call.
func TestManyRanges(t *testing.T) {
	t.Parallel()
	const all, damaged, gap = 2*mostRanges + 500, mostRanges - 5, mostRanges + 10
	in(t, func(t *testing.T) {
		d := endless{damaged: damaged*10 + 3}
		r := newRig(t, usual, fake.DriveOptions{}, 0, func(tape.Drive) tape.Drive { return d })
		r.connect(newLine().way)
		v := r.mount()
		ranges := make([]tape.Range, all)
		for i := range ranges {
			ranges[i] = tape.Range{Path: "a", Offset: int64(i) * 10, Length: 10}
			if i >= gap {
				ranges[i].Offset++
			}
		}
		at := 0
		r.ok(r.digester(v).Digest(t.Context(), ranges, nil, func(of tape.Range, got tape.Digest) error {
			if of != ranges[at] || (got.Err != nil) != (at == damaged) || got.Err == nil && got.Size != 10 || got.Err != nil && (got.Size != 3 || !errors.Is(got.Err, tape.ErrMedia)) {
				t.Fatalf("%d: %+v has %+v", at, of, got)
			}
			if at++; got.Err != nil {
				at = gap
			}
			return nil
		}))
		if at != all {
			t.Errorf("the last answer is for %d of %d", at, all)
		}
	})
}

// The Agent does not read what it cannot understand, and not without a limit.
func TestRangesThatCannotBe(t *testing.T) {
	t.Parallel()
	ranges := func(r ...wireRange) []byte { frame, _ := message(arguments, digestArguments(r)); return frame }
	end := seal(whole, make([]byte, frameHead))
	many := ranges(make([]wireRange, 5000)...)
	many = slices.Concat(ranges(wireRange{Path: "a"}), slices.Concat(slices.Repeat([][]byte{many}, mostRanges/5000)...))
	for name, request := range map[string][]byte{
		"no path":            slices.Concat(ranges(wireRange{Length: 5}), end),
		"a negative offset":  slices.Concat(ranges(wireRange{Path: "a", Offset: -1}), end),
		"a negative length":  slices.Concat(ranges(wireRange{Path: "a", Length: -2}), end),
		"much content":       slices.Concat(ranges(wireRange{Path: "a", Length: tape.MostContent + 1, Content: true}), end),
		"too many":           slices.Concat(many, end),
		"no end":             ranges(wireRange{Path: "a", Length: 5}),
		"content":            slices.Concat(seal(content, make([]byte, frameHead+5)), end),
		"something else":     slices.Concat(seal(arguments, append(make([]byte, frameHead), "{}"...)), end),
		"a damaged argument": slices.Concat(ranges(wireRange{Path: "a", Length: 5})[:12], end),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			in(t, func(t *testing.T) {
				r := newRig(t, usual, fake.DriveOptions{}, 0, nil)
				r.ready()
				r.connect(newLine().way)
				v := r.mount().(*volume)
				k, err := v.c.start(v.path("digest"), request, nil) // fails if the end comes before the answer
				for err == nil {
					var kind byte
					if kind, _, err = k.in.next(largestFrame); kind == digested {
						t.Error("it has an answer")
					}
				}
				<-r.conn.Done()
				r.is(<-r.ends, errDamaged)
				r.again()
			})
		})
	}
}

// A reader may say that the file ends together with its last bytes. They count all the same.
func TestDigestOfAnEarlyEnd(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r := newRig(t, usual, fake.DriveOptions{}, 0, func(tape.Drive) tape.Drive { return earlyEnd{} })
		r.connect(newLine().way)
		n := 0
		r.ok(r.digester(r.mount()).Digest(t.Context(), append(files("a"), tape.Range{Path: "a", Length: 1000}), nil, func(_ tape.Range, d tape.Digest) error {
			if n++; d.Size != 1000 || d.SHA256 != sha256.Sum256(bytesOf("a", 1000)) {
				t.Errorf("%d bytes with the hash %x", d.Size, d.SHA256)
			}
			return d.Err
		}))
		if n != 2 {
			t.Errorf("%d answers", n)
		}
	})
}

type earlyEnd struct{ endless }

func (earlyEnd) Mount(context.Context, tape.MountMode) (tape.Volume, error) {
	return earlyEndVolume{}, nil
}

type earlyEndVolume struct{ endlessVolume }

func (earlyEndVolume) Open(context.Context, string, int64, int64) (io.ReadCloser, error) {
	return io.NopCloser(iotest.DataErrReader(bytes.NewReader(bytesOf("a", 1000)))), nil
}
