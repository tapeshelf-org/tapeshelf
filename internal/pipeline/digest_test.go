package pipeline

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// everything is all that Verify says: each result with the text of its error, the progress after it,
// and the end.
func (r *rig) everything(o Options, files []Expected) string {
	var b strings.Builder
	ended := false
	o.Progress = func(p Progress) {
		if ended {
			fmt.Fprintf(&b, "%+v\n", p)
		}
		ended = false
	}
	stats, err := r.p.Verify(r.Context(), r.volume, slices.Values(files), o, func(v Verified) error {
		fmt.Fprintf(&b, "%s with %d bytes: %v\n", v.Name, v.Size, v.Err)
		ended = true
		return nil
	})
	fmt.Fprintf(&b, "%+v %v\n", stats, err)
	return b.String()
}

// Whatever is wrong with the files, Verify says the same in both ways, word for word.
func TestVerifyTheSame(t *testing.T) {
	t.Parallel()
	in(t, "any damage", func(t *testing.T) {
		r := newRig(t)
		random := rand.New(rand.NewPCG(3, 4))
		var sizes []int
		for range 60 {
			sizes = append(sizes, []int{1, 10, block - 1, block, block + 1, 5 * block, 20*block + 7}[random.IntN(7)])
		}
		sizes = append(sizes, 10*block) // with damage far behind the end that is expected
		files := r.written(sizes...)
		files[60].Size = 2
		r.ok(r.tape.MakeUnreadable("60", 8*block))
		for i, size := range sizes[:60] {
			name := fmt.Sprint(i)
			switch random.IntN(5) {
			case 0:
				r.ok(r.tape.Corrupt(name, random.Int64N(int64(size))))
			case 1:
				r.ok(r.tape.MakeUnreadable(name, random.Int64N(int64(size))))
			}
			switch random.IntN(8) {
			case 0:
				files[i].Size = 1 + random.Int64N(files[i].Size) // the tape has more, and perhaps the damage is there
			case 1:
				files[i].Size += 1 + random.Int64N(3*block)
			case 2:
				files[i].Name += "x"
			case 3:
				files[i].SHA256[5]++
			}
		}
		files = append(files, files[:20]...)
		beside := r.everything(small(), files)
		r.away()
		if away := r.everything(small(), files); away != beside {
			t.Errorf("beside the drive:\n%s\nin another computer:\n%s", beside, away)
		}
		for _, part := range []string{"<nil>", "does not have", "is different", tape.ErrMedia.Error(), "x: file does not exist", "60 with 2 bytes: 60: the content on the tape is not what was written: it does not have 2 bytes"} {
			if !strings.Contains(beside, part) {
				t.Errorf("no file has %q:\n%s", part, beside)
			}
		}
	})
}

// A file that takes long is followed, and not only its end. A tape of these tests needs 7.5 seconds for
// the 1 MiB that the other computer reads at once, where a real one needs as many milliseconds.
func TestVerifyShowsHowFarItIs(t *testing.T) {
	t.Parallel()
	in(t, "progress", func(t *testing.T) {
		r := newRig(t)
		files := r.written(60*tapeSpeed, 30*tapeSpeed) // 90 seconds
		r.away()
		o := small()
		var seen []int64
		var longest time.Duration
		last := time.Now()
		o.Progress = func(p Progress) {
			if len(seen) > 0 && p.Bytes < seen[len(seen)-1] {
				t.Errorf("from %d bytes back to %d", seen[len(seen)-1], p.Bytes)
			}
			longest, last = max(longest, time.Since(last)), time.Now()
			seen = append(seen, p.Bytes)
		}
		lines, err := r.verify(t.Context(), o, files...)
		r.ok(err)
		if len(lines) != 2 || len(seen) < 12 || longest > 11*time.Second || seen[len(seen)-1] != 90*tapeSpeed {
			t.Errorf("%q with %d steps, at most %s apart, up to %d", lines, len(seen), longest, seen[len(seen)-1])
		}
	})
}

// With more files than fit into one call, and with a caller who is slower than the tape.
func TestVerifyManyFiles(t *testing.T) {
	t.Parallel()
	in(t, "many", func(t *testing.T) {
		r := newRig(t)
		files := r.written(5, 0, 7)
		var many []Expected
		for i := range 2*digestAtOnce + 5 {
			many = append(many, files[i%3])
		}
		r.away()
		n := 0
		_, err := r.p.Verify(t.Context(), r.volume, slices.Values(many), small(), func(v Verified) error {
			if v.Expected != many[n] || v.Err != nil {
				t.Fatalf("%d: %+v", n, v)
			}
			if n++; n%100 == 0 {
				time.Sleep(time.Second)
			}
			return nil
		})
		r.ok(err)
		if n != len(many) {
			t.Errorf("%d results for %d files", n, len(many))
		}
		if _, err := r.p.Verify(t.Context(), r.volume, slices.Values([]Expected(nil)), small(), nil); err != nil {
			t.Errorf("no files: %v", err)
		}
	})
}

// Wherever the connection breaks, no file counts as right that was not compared.
func TestVerifyWithABreak(t *testing.T) {
	t.Parallel()
	for after := int64(1); after < 1600; after += 113 {
		in(t, fmt.Sprint(after), func(t *testing.T) {
			r := newRig(t)
			files := r.written(slices.Repeat([]int{3 * block}, 20)...)
			r.ok(r.tape.Corrupt("19", 5))
			cable := r.away()
			cable.CutAfter(after)
			lines, err := r.verify(t.Context(), small(), files...)
			for i, line := range lines {
				if (line == fmt.Sprint(i, ": ok")) != (i < 19) {
					t.Error(line)
				}
			}
			var gone *TapeError
			if err == nil && len(lines) == 20 && after > 1000 {
				return // everything had arrived
			}
			if !errors.As(err, &gone) || !errors.Is(err, tape.ErrDriveGone) || len(lines) < 20 && gone.Name != files[len(lines)].Name {
				t.Errorf("%d results, and then %v", len(lines), err)
			}
		})
	}
}

// Restores need the content, so it travels.
func TestReadGetsTheContent(t *testing.T) {
	t.Parallel()
	in(t, "read", func(t *testing.T) {
		r := newRig(t)
		files := r.written(50 * block)
		cable := r.away()
		before := cable.Bytes()
		var got bytes.Buffer
		_, err := r.p.Read(context.Background(), r.volume, slices.Values(files), small(), func(Expected) (io.Writer, error) { return &got, nil }, func(v Verified) error { return v.Err })
		r.ok(err)
		if got.Len() != 50*block || cable.Bytes()-before < 50*block {
			t.Errorf("%d bytes came, and %d went over the connection", got.Len(), cable.Bytes()-before)
		}
	})
}

// forgetful is a volume that leaves out the answer for a file and says nothing about it.
type forgetful struct {
	tape.Digester
	leaveOut string
}

func (v forgetful) Digest(ctx context.Context, ranges []tape.Range, read func(int64), done func(tape.Range, tape.Digest) error) error {
	return v.Digester.Digest(ctx, ranges, read, func(r tape.Range, d tape.Digest) error {
		if r.Path == v.leaveOut {
			return nil
		}
		return done(r, d)
	})
}

// No file counts as checked, and none is mixed up with another one, if an answer is missing.
func TestVerifyWithoutAnAnswer(t *testing.T) {
	t.Parallel()
	for missing := range 3 {
		in(t, fmt.Sprint(missing), func(t *testing.T) {
			r := newRig(t)
			files := r.written(5, 5, 5)
			r.away()
			d, _ := tape.As[tape.Digester](r.volume)
			r.volume.Volume = forgetful{d, files[missing].Name}
			lines, err := r.verify(t.Context(), small(), files...)
			var of *TapeError
			if !errors.As(err, &of) || of.Name != files[missing].Name || !errors.Is(err, errNoAnswer) || len(lines) != missing {
				t.Errorf("%q, and then %v", lines, err)
			}
		})
	}
}
