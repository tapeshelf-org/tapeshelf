package pack

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"os"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/pipeline"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// ranged is a pack in memory, of which a part can be read.
type ranged []byte

func (r ranged) Stat(name string) (tape.File, error) {
	return tape.File{Path: name, Size: int64(len(r))}, nil
}

func (r ranged) Open(_ context.Context, _ string, offset, length int64) (io.ReadCloser, error) {
	if offset+length > int64(len(r)) {
		return nil, os.ErrInvalid
	}
	return io.NopCloser(bytes.NewReader(r[offset : offset+length])), nil
}

// A Comparer finds the same as Read, whatever is wrong with a pack and however it arrives.
func TestComparerFindsWhatReadFinds(t *testing.T) {
	content, all := made(t, withDetails(members()))
	random := rand.New(rand.NewPCG(3, 4))
	judge := func(what string, content []byte, entries []Entry) bool {
		t.Helper()
		c := NewComparer("pack", entries)
		for left := content; len(left) > 0; {
			n := min(len(left), 1+random.IntN([]int{3, 700, 200_000}[random.IntN(3)]))
			if wrote, err := c.Write(left[:n]); wrote != n || err != nil {
				t.Fatalf("%s: wrote %d of %d: %v", what, wrote, n, err)
			}
			left = left[n:]
		}
		wrong := false
		if err := Read(t.Context(), ranged(content), "pack", entries, nil, func(_ Entry, err error) error {
			wrong = wrong || err != nil
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		err := c.Wrong()
		if (err != nil) != wrong || err != nil && !errors.Is(err, pipeline.ErrMismatch) {
			t.Errorf("%s: it says %v, and Read finds something: %t", what, err, wrong)
		}
		return wrong
	}
	if judge("as it was written", content, all) {
		t.Error("a good pack is wrong")
	}
	if judge("without some of the files", content, append(all[:3:3], all[5:]...)) {
		t.Error("the other files are wrong")
	}
	last := all[len(all)-1]
	for _, length := range []int64{0, 700, int64(len(content)) / 2, last.Offset - 1, last.Offset + last.Size - 1} {
		if !judge("a short one", content[:length], all) {
			t.Errorf("%d bytes are enough", length)
		}
	}
	found := 0
	for range 300 {
		damaged := bytes.Clone(content)
		damaged[random.IntN(len(damaged))] ^= 1 << random.IntN(8)
		if judge("a damaged one", damaged, all) {
			found++
		}
	}
	if found < 100 { // the rest are in the padding
		t.Errorf("only %d of 300 damages were found", found)
	}
	other := append([]Entry{}, all...)
	other[4].SHA256[0] ^= 1
	other[7].Offset += blockSize
	if !judge("other files than expected", content, other) {
		t.Error("nobody has noticed")
	}
}
