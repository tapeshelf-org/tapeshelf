package pack

import (
	"archive/tar"
	"bufio"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/filemeta"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// Content is a file in a pack of which nobody has a list, as the pack itself has it.
type Content struct {
	Entry
	ModTime time.Time
	// Owner is nil if the pack says nothing about it.
	Owner      *filemeta.Owner
	Attributes filemeta.Attributes
}

// Contents reads and hashes everything in a pack that nobody has a list of. whole is false if the
// pack ends in the middle of a file or behind one, without its last two blocks: then its writing was
// interrupted, and a file that is cut is left out.
// Any other thing that is not as it should be is an error, and then there may be more in the pack.
// read is called with how much of the pack was read, and can end it with an error.
func Contents(ctx context.Context, v Volume, name string, read func(int64) error) (files []Content, whole bool, err error) {
	at, err := v.Stat(name)
	if err != nil {
		return nil, false, err
	}
	in, err := v.Open(ctx, name, 0, tape.ToEnd)
	if err != nil {
		return nil, false, err
	}
	defer in.Close()
	from := &counted{in: bufio.NewReaderSize(in, 1<<20), read: read}
	for r := tar.NewReader(from); ; {
		h, err := r.Next()
		if err == io.EOF {
			// The reader of tar files says the same without the two empty blocks at the end, but only then
			// does it come to the end of the input.
			if !from.ended {
				return files, true, nil
			}
			err = io.ErrUnexpectedEOF
		}
		var one Content
		if err == nil {
			one, err = contentOf(h, from.n)
		}
		if err == nil {
			sum := sha256.New()
			if _, err = io.Copy(sum, r); err == nil {
				one.SHA256 = [sha256.Size]byte(sum.Sum(nil))
				files = append(files, one)
				continue
			}
		}
		if errors.Is(err, io.ErrUnexpectedEOF) {
			if from.n == at.Size {
				return files, false, nil
			}
			err = fmt.Errorf("%w: only %d of %d bytes come", tape.ErrMedia, from.n, at.Size)
		}
		return nil, false, fmt.Errorf("%s: %w", name, err)
	}
}

// counted says how much was read. The reader of tar files never reads ahead, so after a header it is
// the offset of the file.
type counted struct {
	in    io.Reader
	n     int64
	ended bool // there was nothing more
	read  func(int64) error
}

func (c *counted) Read(p []byte) (int, error) {
	n, err := c.in.Read(p)
	c.n += int64(n)
	c.ended = c.ended || err == io.EOF
	if err == nil && c.read != nil {
		err = c.read(c.n)
	}
	return n, err
}

func contentOf(h *tar.Header, offset int64) (Content, error) {
	if h.Typeflag != tar.TypeReg {
		return Content{}, fmt.Errorf("%q is no file", h.Name)
	}
	c := Content{Entry: Entry{Name: h.Name, Offset: offset, Size: h.Size}, ModTime: h.ModTime}
	// This is what a pack has if nobody wants to keep the owner.
	if o := (filemeta.Owner{UID: uint32(h.Uid), GID: uint32(h.Gid), Mode: uint16(h.Mode)}); o != (filemeta.Owner{Mode: 0o644}) {
		c.Owner = &o
	}
	attributes := map[string]string{}
	for key, value := range h.PAXRecords {
		if name, ok := strings.CutPrefix(key, "SCHILY.xattr."); ok {
			attributes[strings.NewReplacer("%25", "%", "%3D", "=").Replace(name)] = value
		}
	}
	c.Attributes = filemeta.AttributesOf(attributes)
	return c, nil
}
