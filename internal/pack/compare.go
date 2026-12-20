package pack

import (
	"cmp"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/pipeline"
)

// Comparer compares the files of a pack while the pack goes somewhere else, from its first byte to
// its last one. So nobody has to keep the pack to look at it afterwards. Read says more: which of
// the files are wrong, and whether they can be read one by one.
type Comparer struct {
	name    string
	entries []Entry // that are left, in the order of their offsets
	at      int64
	front   []byte    // what came last before the content of the next file
	sum     hash.Hash // of that content, or nil before it begins
	wrong   error
}

var _ io.Writer = (*Comparer)(nil)

// mostFront is how much of what is in front of a file can be its headers.
const mostFront = maxRecords + 2*blockSize

// NewComparer returns one for a pack with these files. name is only for errors.
func NewComparer(name string, entries []Entry) *Comparer {
	return &Comparer{name: name, entries: slices.SortedFunc(slices.Values(entries), func(a, b Entry) int { return cmp.Compare(a.Offset, b.Offset) })}
}

// Write never fails; see Wrong.
func (c *Comparer) Write(p []byte) (int, error) {
	all := len(p)
	for c.wrong == nil && len(c.entries) > 0 {
		e := c.entries[0]
		if c.sum == nil {
			n := min(int64(len(p)), e.Offset-c.at)
			if n < 0 {
				c.fail(e, fmt.Errorf("no file can be at %d", e.Offset))
				break
			}
			c.keep(p[:n])
			c.at, p = c.at+n, p[n:]
			if c.at < e.Offset {
				break
			}
			if err := c.begins(e); err != nil {
				c.fail(e, err)
				break
			}
			c.sum = sha256.New()
		}
		n := min(int64(len(p)), e.Offset+e.Size-c.at)
		c.sum.Write(p[:n])
		c.at, p = c.at+n, p[n:]
		if c.at < e.Offset+e.Size {
			break
		}
		if [sha256.Size]byte(c.sum.Sum(nil)) != e.SHA256 {
			c.fail(e, errors.New("the content is different"))
		}
		c.entries, c.sum, c.front = c.entries[1:], nil, c.front[:0]
	}
	return all, nil
}

// Wrong returns a pipeline.ErrMismatch for the first file that is not the expected one, or for one
// that has not come yet. Call it after the last byte.
func (c *Comparer) Wrong() error {
	if c.wrong == nil && len(c.entries) > 0 {
		c.fail(c.entries[0], errors.New("the pack is too short"))
	}
	return c.wrong
}

func (c *Comparer) fail(e Entry, why error) {
	c.wrong = fmt.Errorf("%s at %d in %s: %w: %w", e.Name, e.Offset, c.name, pipeline.ErrMismatch, why)
}

// keep remembers the end of what is in front of a file.
func (c *Comparer) keep(p []byte) {
	p = p[max(0, len(p)-mostFront):]
	if more := len(c.front) + len(p) - mostFront; more > 0 {
		c.front = c.front[:copy(c.front, c.front[more:])]
	}
	c.front = append(c.front, p...)
}

// begins compares the headers in front of a file, as Read does.
func (c *Comparer) begins(e Entry) error {
	if e.Size < 0 || e.Offset%blockSize != 0 || int64(len(c.front)) < headersSize(e.Name) {
		return fmt.Errorf("no file can be at %d", e.Offset)
	}
	length := marked(c.front[:len(c.front)-blockSize], e.Name) + 2*blockSize
	if length > int64(len(c.front)) {
		return errors.New("the header is not as it was written")
	}
	return matches(c.front[int64(len(c.front))-length:], e)
}
