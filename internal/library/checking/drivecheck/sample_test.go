package drivecheck

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/pipeline"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

func TestSpread(t *testing.T) {
	// The size is the second number of each, and the place on the tape is the first.
	file := func(block, size int64) tape.File {
		return tape.File{Path: fmt.Sprint("f", block), Size: size, Position: tape.Position{Partition: "b", Block: block}}
	}
	all := []tape.File{file(9, 5), file(1, 70), file(2, 30), file(3, 0), file(4, 10), file(5, 20), file(6, 90), {Path: "_tapeshelf/tape.json", Size: 4}}
	for n, want := range map[int]string{
		1:  "f9 5,f4 10,f5 20,f2 30,f1 70,f6 90",
		2:  "f4 10,f2 30,f1 70; f9 5,f5 20,f6 90",
		20: "f1 70; f2 30; f4 10; f5 20; f6 90; f9 5",
	} {
		var got []string
		for _, part := range spread(all, n) {
			var names []string
			for _, f := range part {
				names = append(names, fmt.Sprint(f.Path, " ", f.Size))
			}
			got = append(got, strings.Join(names, ","))
		}
		if got := strings.Join(got, "; "); got != want {
			t.Errorf("%d parts are %s, want %s", n, got, want)
		}
	}
	if got := spread(nil, 20); len(got) != 0 {
		t.Errorf("an empty tape has the parts %v", got)
	}
}

// endless has one file of any size, with zeros, and counts what was read.
type endless struct {
	tape.Volume
	read int64
}

func (e *endless) Open(_ context.Context, _ string, _, length int64) (io.ReadCloser, error) {
	return io.NopCloser(io.TeeReader(io.LimitReader(zeros{}, length), e)), nil
}

func (e *endless) Write(p []byte) (int, error) { e.read += int64(len(p)); return len(p), nil }

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func TestALargeFileIsReadInPart(t *testing.T) {
	t.Parallel()
	const small = 3_000_000
	right := sha256.Sum256(bytes.Repeat([]byte{0}, small))
	for _, tt := range []struct {
		size, reads int64
		hash        catalog.SHA256
		want        error
	}{
		{small, small, right, nil},
		{small, small, catalog.SHA256{}, pipeline.ErrMismatch},
		{50 * enough, enough, catalog.SHA256{}, nil},
	} {
		s := &sampleOf{at: tape.File{Path: "f", Size: tt.size}}
		s.known.SHA256, s.known.Size, s.known.WholeSize = tt.hash, tt.size, tt.size
		v := &endless{}
		if err := whole(t.Context(), v, s); !errors.Is(err, tt.want) || v.read != tt.reads {
			t.Errorf("of %d bytes, %d were read: %v, want %d and %v", tt.size, v.read, err, tt.reads, tt.want)
		}
	}
}
