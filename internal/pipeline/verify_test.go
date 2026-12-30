package pipeline

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// verify compares and returns one line for each file.
func (r *rig) verify(ctx context.Context, o Options, files ...Expected) ([]string, error) {
	var lines []string
	_, err := r.p.Verify(ctx, r.volume, slices.Values(files), o, func(v Verified) error {
		what := "ok"
		for _, err := range []error{ErrMismatch, tape.ErrMedia, fs.ErrNotExist} {
			if errors.Is(v.Err, err) {
				what = err.Error()
			}
		}
		if v.Err != nil && what == "ok" {
			what = v.Err.Error()
		}
		lines = append(lines, v.Name+": "+what)
		return nil
	})
	return lines, err
}

// written puts files on the tape and mounts it again.
func (r *rig) written(sizes ...int) []Expected {
	r.Helper()
	var files []File
	for i, size := range sizes {
		files = append(files, file(fmt.Sprint(i), &source{size: size}))
	}
	_, err := r.write(small(), files...)
	r.ok(err)
	r.remount()
	var expected []Expected
	for _, result := range r.results {
		r.ok(result.Err)
		expected = append(expected, result.Expected())
	}
	return expected
}

func TestVerify(t *testing.T) {
	bothWays(t, func(t *testing.T, r *rig) {
		files := r.written(0, 1, block, 100*block, 100*kB+1, 100*kB, 100*kB, 10)
		r.ok(r.tape.Corrupt("4", 50*kB))
		r.ok(r.tape.MakeUnreadable("5", 50*kB))
		files[6].Size++
		files = append(files, files[3])
		files[8].Size--
		files = append(files, Expected{Name: "none"}, files[7])

		var last Progress
		o := small()
		o.Progress = func(p Progress) { last = p }
		lines, err := r.verify(t.Context(), o, files...)
		r.ok(err)
		bad, gone := ErrMismatch.Error(), fs.ErrNotExist.Error()
		want := []string{"0: ok", "1: ok", "2: ok", "3: ok", "4: " + bad, "5: " + tape.ErrMedia.Error(), "6: " + bad, "7: ok", "3: " + bad, "none: " + gone, "7: ok"}
		if !slices.Equal(lines, want) {
			t.Errorf("got  %q\nwant %q", lines, want)
		}
		if last != (Progress{Phase: Reading, File: "7", Files: 6, Bytes: 1 + block + 100*block + 20}) {
			t.Errorf("last progress = %+v", last)
		}
		r.ok(r.volume.Unmount()) // no file is open
	})
}

func TestVerifyEnds(t *testing.T) {
	tests := []struct {
		name  string
		setup func(r *rig, o *Options, cancel func())
		want  error
	}{
		{"drive gone", func(r *rig, o *Options, _ func()) {
			time.AfterFunc(4*time.Second, r.drive.PowerOff)
		}, tape.ErrDriveGone},
		{"cancelled", func(r *rig, o *Options, cancel func()) {
			time.AfterFunc(4*time.Second, cancel)
		}, context.Canceled},
		{"stopped", func(r *rig, o *Options, _ func()) {
			begin := time.Now()
			o.Stop = func() bool { return time.Since(begin) > 4*time.Second }
		}, ErrStopped},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bothWays(t, func(t *testing.T, r *rig) {
				files := r.written(100*kB, 500*kB, 100*kB)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				o := small()
				tt.setup(r, &o, cancel)
				lines, err := r.verify(ctx, o, files...)
				if !errors.Is(err, tt.want) {
					t.Errorf("Verify = %v, want %v", err, tt.want)
				}
				if len(lines) == 0 || len(lines) == 3 {
					t.Errorf("results = %q", lines)
				}
				// The volume is not busy.
				if err := r.volume.Unmount(); err != nil && !errors.Is(err, tt.want) {
					t.Errorf("Unmount = %v", err)
				}
			})
		})
	}
	t.Run("by done", func(t *testing.T) {
		bothWays(t, func(t *testing.T, r *rig) {
			files := r.written(100*kB, 500*kB)
			mine := errors.New("mine")
			_, err := r.p.Verify(t.Context(), r.volume, slices.Values(files), small(), func(Verified) error { return mine })
			if err != mine {
				t.Errorf("Verify = %v", err)
			}
			r.ok(r.volume.Unmount())
		})
	})
}

// slowWriter is a disk that takes a moment for each block.
type slowWriter struct {
	bytes.Buffer
	takes time.Duration
}

func (w *slowWriter) Write(p []byte) (int, error) {
	time.Sleep(w.takes)
	return w.Buffer.Write(p)
}

func TestRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		files := r.written(0, 1, 30*block, 10*block, 10*block, 100)
		r.ok(r.tape.Corrupt("3", 50))
		r.ok(r.tape.MakeUnreadable("4", 5*block))
		files = append(files, Expected{Name: "none"})

		got := map[string]*slowWriter{}
		var good []string
		_, err := r.p.Read(t.Context(), r.volume, slices.Values(files), small(), func(e Expected) (io.Writer, error) {
			if got[e.Name] != nil {
				t.Errorf("%s has two writers", e.Name)
			}
			got[e.Name] = &slowWriter{takes: 10 * time.Millisecond}
			return got[e.Name], nil
		}, func(v Verified) error {
			if v.Err == nil {
				good = append(good, v.Name)
				if w := got[v.Name]; int64(w.Len()) != v.Size || sha256.Sum256(w.Bytes()) != v.SHA256 {
					t.Errorf("%s came with %d other bytes", v.Name, w.Len())
				}
			}
			return nil
		})
		r.ok(err)
		if want := []string{"0", "1", "2", "5"}; !slices.Equal(good, want) {
			t.Errorf("right are %q, want %q", good, want)
		}
		if got["none"] != nil {
			t.Error("a file that is not there has a writer")
		}
		r.ok(r.volume.Unmount())
	})
}

func TestReadEndsWithTheErrorOfAWriter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		files := r.written(10*block, 10*block)
		full := errors.New("the disk is full")
		for _, to := range []func(Expected) (io.Writer, error){
			func(Expected) (io.Writer, error) { return nil, full },
			func(Expected) (io.Writer, error) {
				in, out := io.Pipe()
				in.CloseWithError(full)
				return out, nil
			},
		} {
			_, err := r.p.Read(t.Context(), r.volume, slices.Values(files), small(), to, func(v Verified) error {
				t.Errorf("%s: %v", v.Name, v.Err)
				return nil
			})
			if err != full {
				t.Errorf("Read = %v", err)
			}
		}
		r.ok(r.volume.Unmount())
	})
}
