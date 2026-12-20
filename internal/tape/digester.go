package tape

import "context"

// Digester is a Volume that can read a tape without handing over what it reads, because the way
// from the drive to the caller is slow. Get it with As, because a Volume can be wrapped. A volume
// whose content comes fast has no use for it: reading it with Open and hashing it is the same work.
type Digester interface {
	Volume

	// Digest reads ranges in the given order, which should be that of the tape, and calls done for
	// each one in that order. The data comes from the tape, as for Open, and the volume is busy until
	// Digest returns, so done must not read. The two functions run on the goroutine of the caller.
	//
	// read says how much of the next range has come so far, at least once a second while something
	// comes. It may be nil.
	//
	// Ranges that follow each other in a file without a gap (Range.Follows) are read in one go, like
	// one Open. If one of them has an Err, those behind it are left out, without a call of done: they
	// are close to a place that cannot be read, and a drive can try for minutes at each.
	//
	// An error of done ends Digest, which returns it. So does an error that concerns the whole volume
	// (IsFinal), and the end of the context. Every range that done was not called for is unknown
	// then. Without an error, done was called for each, except for those that were left out.
	Digest(ctx context.Context, ranges []Range, read func(bytes int64), done func(Range, Digest) error) error
}

// Range is a part of a file.
type Range struct {
	Path   string
	Offset int64
	// Length can be ToEnd, as in Volume.Open.
	Length int64
	// Content asks for the bytes themselves in place of their hash, such as the headers in a pack. The
	// range must have a Length then, of MostContent at most.
	Content bool
}

// MostContent is the largest Range with Content.
const MostContent = 1 << 20

// Follows reports whether r begins where before ends, in the same file.
func (r Range) Follows(before Range) bool {
	return before.Length >= 0 && r.Path == before.Path && r.Offset == before.Offset+before.Length
}

// Digest is what came of one Range.
type Digest struct {
	Size    int64    // how much was read, also in front of an Err
	SHA256  [32]byte // of all of it, if there is no Err and the range is not one with Content
	Content []byte   // of a range with Content
	// Err is as from Open and its reader, such as fs.ErrNotExist or ErrMedia. Other files may be fine.
	Err error
}
