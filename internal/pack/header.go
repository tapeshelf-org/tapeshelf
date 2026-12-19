package pack

import (
	"archive/tar"
	"bytes"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	blockSize = 512
	// EndSize is what a pack has after its last member, at least.
	EndSize = 2 * blockSize
	// besidesName is the room for everything in the records but the name itself: the
	// longest time, the longest size, hdrcharset, and a comment.
	besidesName = 128
	// maxOctal is the largest number in a field with 11 digits. 8 GB do not fit.
	maxOctal = 1<<33 - 1
)

func padded(size int64) int64 { return (size + blockSize - 1) / blockSize * blockSize }

func recordsSize(name string) int64 { return padded(int64(len(name)) + besidesName) }

// headersSize is how much is in front of the content of a member.
func headersSize(name string) int64 { return recordsSize(name) + 2*blockSize }

// EntrySize is what a file takes in a pack, with its headers.
func EntrySize(name string, size int64) int64 { return headersSize(name) + padded(size) }

// headers returns what is in front of the content of a member. archive/tar is not used
// for it, because the length must not depend on anything but the name, and the bytes
// must be the same in all versions of this program.
func headers(name string, size int64, modTime time.Time) []byte {
	var records []byte
	if !utf8.ValidString(name) {
		records = append(records, record("hdrcharset", "BINARY")...)
	}
	records = append(records, record("path", name)...)
	records = append(records, record("mtime", seconds(modTime))...)
	if size > maxOctal {
		records = append(records, record("size", strconv.FormatInt(size, 10))...)
	}
	left := int(recordsSize(name)) - len(records)
	records = fmt.Appendf(records, "%d comment=%s\n", left, strings.Repeat(" ", left-len(" comment=\n")-len(strconv.Itoa(left))))

	all := append(header('x', "PaxHeaders/pack", int64(len(records)), time.Time{}), records...)
	return append(all, header('0', name, size, modTime)...)
}

// record returns a pax record. Its length in front counts itself too.
func record(key, value string) string {
	rest := len(key) + len(value) + len(" =\n")
	length := rest + len(strconv.Itoa(rest))
	length = rest + len(strconv.Itoa(length))
	return fmt.Sprintf("%d %s=%s\n", length, key, value)
}

// seconds writes a time as pax does: a decimal number, also before 1970.
func seconds(t time.Time) string {
	s, ns, sign := t.Unix(), int64(t.Nanosecond()), ""
	if s < 0 {
		sign, s = "-", -s
		if ns > 0 {
			s, ns = s-1, 1e9-ns
		}
	}
	return fmt.Sprintf("%s%d.%09d", sign, s, ns)
}

// header returns a block in the format ustar. What does not fit is 0 or cut, because
// the records have it.
func header(kind byte, name string, size int64, modTime time.Time) []byte {
	b := make([]byte, blockSize)
	octal := func(at, digits int, n int64) {
		if n < 0 || n > maxOctal {
			n = 0
		}
		copy(b[at:], fmt.Sprintf("%0*o", digits, n))
	}
	prefix, name := divide(name)
	copy(b[0:100], name)
	octal(100, 7, 0o644) // the mode
	octal(108, 7, 0)     // the user and the group
	octal(116, 7, 0)
	octal(124, 11, size)
	octal(136, 11, modTime.Unix())
	copy(b[148:], "        ") // the checksum counts as spaces
	b[156] = kind
	copy(b[257:], "ustar\x0000")
	octal(329, 7, 0) // the numbers of a device
	octal(337, 7, 0)
	copy(b[345:500], prefix)

	sum := int64(0)
	for _, c := range b {
		sum += int64(c)
	}
	octal(148, 6, sum)
	b[154] = 0
	return b
}

// divide splits a name of more than 100 bytes at a slash, for programs that do not know
// pax records. If that is not possible, the name is cut.
func divide(name string) (prefix, rest string) {
	if len(name) > 100 {
		at := strings.IndexByte(name[len(name)-101:], '/') + len(name) - 101
		if at >= len(name)-101 && at <= 155 {
			return name[:at], name[at+1:]
		}
	}
	return "", name
}

// matches says whether these are the headers of a member, and nothing else.
func matches(read []byte, e Entry) error {
	from := bytes.NewReader(read)
	h, err := tar.NewReader(from).Next()
	switch {
	case err == io.EOF: // zeros
		return errors.New("there is the end of the pack")
	case err != nil:
		return fmt.Errorf("there is no header of a file: %w", err)
	case from.Len() != 0 || h.Typeflag != tar.TypeReg:
		return errors.New("the header is not as it was written")
	case h.Name != e.Name || h.Size != e.Size:
		return fmt.Errorf("there is %q with %d bytes", h.Name, h.Size)
	}
	return nil
}
