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

	"github.com/mikolajmikolajczyk/tapeshelf/internal/filemeta"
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
	// maxID is the same for the 7 digits of a user and of a group.
	maxID = 1<<21 - 1
)

func padded(size int64) int64 { return (size + blockSize - 1) / blockSize * blockSize }

// recordsSize is the length of the records. attributes is that of attributeRecords.
func recordsSize(name string, attributes int) int64 {
	if attributes > 0 {
		attributes += markSize
	}
	return padded(int64(len(name)) + besidesName + int64(attributes))
}

// headersSize is how much is in front of the content of a member without extended
// attributes.
func headersSize(name string) int64 { return recordsSize(name, 0) + 2*blockSize }

// EntrySize is what a file without extended attributes takes in a pack, with its headers.
func EntrySize(name string, size int64) int64 { return headersSize(name) + padded(size) }

// ExtraSize is how much more a file takes because of its extended attributes.
func ExtraSize(name string, a filemeta.Attributes) int64 {
	return recordsSize(name, len(attributeRecords(a))) - recordsSize(name, 0)
}

// The records of a member with extended attributes end with a mark, inside of the comment:
// the length of all of them. So a reader finds their beginning from their end.
const (
	markText = " records="
	markSize = len(markText) + 8 + len("\n")
	// maxRecords is more than the longest name and filemeta.MaxSize need.
	maxRecords = 32 << 10
)

// attributeRecords returns the extended attributes as GNU tar and bsdtar write them.
func attributeRecords(a filemeta.Attributes) []byte {
	var records []byte
	for _, one := range a.List {
		name := strings.NewReplacer("%", "%25", "=", "%3D").Replace(one.Name)
		records = append(records, record("SCHILY.xattr."+name, string(one.Value))...)
	}
	return records
}

// marked returns the length of the records that end right before the last header of a
// member. end is the last bytes of them.
func marked(end []byte, name string) int64 {
	if len(end) >= markSize {
		digits, ok := strings.CutPrefix(string(end[len(end)-markSize:]), markText)
		n, err := strconv.ParseInt(strings.TrimSuffix(digits, "\n"), 10, 64)
		if ok && err == nil && n >= recordsSize(name, 0) && n <= maxRecords && n%blockSize == 0 {
			return n
		}
	}
	return recordsSize(name, 0)
}

// headers returns what is in front of the content of a member. archive/tar is not used
// for it, because the length must not depend on anything but the name and the extended
// attributes, and the bytes must be the same in all versions of this program.
func headers(m Member, size int64, modTime time.Time) []byte {
	name, owner := m.Name, filemeta.Owner{Mode: 0o644}
	if m.Owner != nil {
		owner = *m.Owner
	}
	var records []byte
	if !utf8.ValidString(name) {
		records = append(records, record("hdrcharset", "BINARY")...)
	}
	records = append(records, record("path", name)...)
	records = append(records, record("mtime", seconds(modTime))...)
	if size > maxOctal {
		records = append(records, record("size", strconv.FormatInt(size, 10))...)
	}
	attributes, mark := attributeRecords(m.Attributes), ""
	total := int(recordsSize(name, len(attributes)))
	if len(attributes) > 0 {
		mark = fmt.Sprintf("%s%08d", markText, total)
	}
	var numbers []byte // that the header has no room for
	if owner.UID > maxID {
		numbers = append(numbers, record("uid", strconv.FormatUint(uint64(owner.UID), 10))...)
	}
	if owner.GID > maxID {
		numbers = append(numbers, record("gid", strconv.FormatUint(uint64(owner.GID), 10))...)
	}
	// Only with the longest of everything, there is no room. Then both are 0, and the
	// manifest has them.
	if least := len(record("comment", mark)) + 1; len(records)+len(attributes)+len(numbers)+least <= total {
		records = append(records, numbers...)
	}
	records = append(records, attributes...)
	left := total - len(records)
	records = fmt.Appendf(records, "%d comment=%s%s\n", left, strings.Repeat(" ", left-len(" comment=\n")-len(strconv.Itoa(left))-len(mark)), mark)

	all := append(header('x', "PaxHeaders/pack", int64(len(records)), time.Time{}, filemeta.Owner{Mode: 0o644}), records...)
	return append(all, header('0', name, size, modTime, owner)...)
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
func header(kind byte, name string, size int64, modTime time.Time, owner filemeta.Owner) []byte {
	b := make([]byte, blockSize)
	octal := func(at, digits int, n int64) {
		if n < 0 || n >= 1<<(3*digits) {
			n = 0
		}
		copy(b[at:], fmt.Sprintf("%0*o", digits, n))
	}
	prefix, name := divide(name)
	copy(b[0:100], name)
	// Without setuid and setgid, because tar as root would set them.
	octal(100, 7, int64(owner.Permissions()))
	octal(108, 7, int64(owner.UID))
	octal(116, 7, int64(owner.GID))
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
