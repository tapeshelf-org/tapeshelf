package drivecheck

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"io/fs"
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/ontape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/pack"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/pipeline"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

const (
	// Files is how many files the job reads from each tape, if it has so many.
	Files = 20
	// enough is how much it reads of a larger file. The hash says nothing then, but the drive has
	// checked every block by itself. Twenty whole images of a disc would take hours.
	enough = 1e9
	// hopeless is after how many files the answer is clear. Each one can take a drive minutes.
	hopeless = 3
)

var errPause = errors.New("the user wants a pause")

// sampled is what came of a tape. opened is false if LTFS could not open it.
type sampled struct {
	opened            bool
	files, unreadable int
}

// sample reads some files of a volume. An error says nothing about the tape.
func (w *work) sample(ctx context.Context, v tape.Volume, t library.Tape) (s sampled, err error) {
	all, err := v.List(ctx)
	if errors.Is(err, tape.ErrMedia) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	s.opened = true
	var chosen []*sampleOf
	packs := 0
	for _, part := range spread(all, Files) {
		one, err := w.known(ctx, t.Row, part)
		if err != nil {
			return s, err
		}
		if one == nil {
			continue
		}
		if chosen = append(chosen, one); one.known.Pack != 0 {
			packs++
		}
	}
	// A tape with a few large packs has enough files too, inside them.
	left := Files - (len(chosen) - packs)
	for _, one := range chosen {
		n := 0
		if one.known.Pack != 0 {
			n = (left + packs - 1) / packs
			left, packs = left-n, packs-1
		}
		reads, err := w.reads(ctx, v, one, n)
		if err != nil {
			return s, err
		}
		for _, read := range reads {
			if w.run.PauseRequested() {
				return s, errPause
			}
			err := read()
			if ctx.Err() != nil {
				return s, ctx.Err()
			}
			s.files++
			switch {
			case err == nil:
			case errors.Is(err, pipeline.ErrMismatch):
				drives.ReadWrong(w.run.Drive()) // it notices by itself what cannot be read
				s.unreadable++
			case errors.Is(err, tape.ErrMedia), errors.Is(err, fs.ErrNotExist):
				s.unreadable++
			default:
				return s, err
			}
			if s.unreadable == hopeless {
				return s, nil
			}
		}
	}
	return s, nil
}

// spread divides the files of a volume into at most n parts, in the order in which they are on the
// tape, so that one of each is a sample from the beginning to the end. The smallest one of each part
// comes first in it. Empty files, and those of tapeshelf itself, are left out.
func spread(all []tape.File, n int) (parts [][]tape.File) {
	files := slices.DeleteFunc(slices.Clone(all), func(f tape.File) bool { return f.Size == 0 || ontape.Own(f.Path) })
	slices.SortStableFunc(files, func(a, b tape.File) int {
		return cmp.Or(cmp.Compare(a.Position.Partition, b.Position.Partition), cmp.Compare(a.Position.Block, b.Position.Block))
	})
	n = min(n, len(files))
	for i := range n {
		part := files[i*len(files)/n : (i+1)*len(files)/n]
		slices.SortStableFunc(part, func(a, b tape.File) int { return cmp.Compare(a.Size, b.Size) })
		parts = append(parts, part)
	}
	return parts
}

// sampleOf is a file on the volume with what the catalog has about it.
type sampleOf struct {
	at    tape.File
	known catalog.ToCheck
}

// tries is how many files of a part the catalog is asked about. It knows nearly all of them.
const tries = 5

// known returns the first file of a part that was read back once, or nil.
func (w *work) known(ctx context.Context, row int64, part []tape.File) (*sampleOf, error) {
	for _, f := range part[:min(tries, len(part))] {
		// The first file at this place, because a number is larger than 0.
		next, err := w.Catalog.ToCheck(ctx, row, catalog.Recorded{Partition: f.Position.Partition, Block: f.Position.Block}, 1)
		if err != nil {
			return nil, err
		}
		if len(next) == 1 && next[0].Partition == f.Position.Partition && next[0].Block == f.Position.Block && next[0].Size == f.Size && next[0].Verified && !next[0].Failed {
			return &sampleOf{f, next[0]}, nil
		}
	}
	return nil, nil
}

// reads returns what reads the file, or some of the files in it if it is a pack.
func (w *work) reads(ctx context.Context, v tape.Volume, s *sampleOf, n int) (reads []func() error, err error) {
	if s.known.Pack == 0 {
		return []func() error{func() error { return whole(ctx, v, s) }}, nil
	}
	members, err := w.Catalog.PackMembers(ctx, s.known.Pack)
	if err != nil {
		return nil, err
	}
	n = min(n, len(members))
	for i := range n {
		m := members[i*len(members)/n]
		reads = append(reads, func() error {
			return pack.ReadOne(ctx, io.Discard, v, s.at.Path, pack.Entry{Name: m.Path, Offset: m.Offset, Size: m.Size, SHA256: m.SHA256})
		})
	}
	return reads, nil
}

// whole reads a file and compares it, or reads the beginning of a large one.
func whole(ctx context.Context, v tape.Volume, s *sampleOf) error {
	length := min(s.at.Size, enough)
	in, err := v.Open(ctx, s.at.Path, 0, length)
	if err != nil {
		return err
	}
	defer in.Close()
	hash := sha256.New()
	for buffer := make([]byte, 1<<20); ; {
		n, err := io.ReadFull(in, buffer)
		hash.Write(buffer[:n])
		length -= int64(n)
		switch {
		case err == io.EOF || err == io.ErrUnexpectedEOF:
			want := s.known.SHA256
			if s.known.Part() && s.known.PartSHA256 != nil {
				want = *s.known.PartSHA256
			}
			if length != 0 || s.at.Size <= enough && catalog.SHA256(hash.Sum(nil)) != want {
				return pipeline.ErrMismatch
			}
			return nil
		case err != nil:
			return err
		case ctx.Err() != nil:
			return ctx.Err()
		}
	}
}
