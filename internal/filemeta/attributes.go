package filemeta

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

const (
	// MaxAttributes and MaxSize limit what is kept of one file.
	MaxAttributes = 32
	MaxSize       = 4096

	prefix = "user."
)

// madeBySystem are attributes that a server writes to every file by itself.
var madeBySystem = []string{"user.DOSATTRIB", "user.org.netatalk.Metadata"}

// Attribute is an extended attribute.
type Attribute struct {
	Name  string
	Value []byte
}

// Attributes are the extended attributes of a file, by name.
type Attributes struct {
	List []Attribute
	// LeftOut is how many the file had besides these, which were too many or too large.
	LeftOut int
}

// Empty says whether there is nothing to store.
func (a Attributes) Empty() bool { return len(a.List) == 0 && a.LeftOut == 0 }

// wanted says whether an attribute belongs to the user.
func wanted(name string) bool {
	return len(name) > len(prefix) && strings.HasPrefix(name, prefix) && !slices.Contains(madeBySystem, name)
}

// Encode returns the form in which the catalog has them. Equal attributes have the same
// one. It is nil if there are none.
func (a Attributes) Encode() []byte {
	if a.Empty() {
		return nil
	}
	b := binary.AppendUvarint(nil, uint64(a.LeftOut))
	for _, one := range a.List {
		b = append(binary.AppendUvarint(b, uint64(len(one.Name))), one.Name...)
		b = append(binary.AppendUvarint(b, uint64(len(one.Value))), one.Value...)
	}
	return b
}

// Decode undoes Encode.
func Decode(b []byte) (Attributes, error) {
	var a Attributes
	broken := errors.New("the stored extended attributes are damaged")
	number := func() int {
		n, size := binary.Uvarint(b)
		if size <= 0 || n > 1<<30 {
			b = nil
			return -1
		}
		b = b[size:]
		return int(n)
	}
	part := func() ([]byte, bool) {
		n := number()
		if n < 0 || n > len(b) {
			return nil, false
		}
		p := b[:n]
		b = b[n:]
		return bytes.Clone(p), true
	}
	if len(b) == 0 {
		return a, nil
	}
	if a.LeftOut = number(); a.LeftOut < 0 {
		return Attributes{}, broken
	}
	for len(b) > 0 {
		name, ok := part()
		value, ok2 := part()
		if !ok || !ok2 {
			return Attributes{}, broken
		}
		a.List = append(a.List, Attribute{string(name), value})
	}
	return a, nil
}

// Hash is a number by which attributes are found and compared. It is 0 if there are none.
func (a Attributes) Hash() int64 { return HashOf(a.Encode()) }

// HashOf is Hash for attributes that are encoded.
func HashOf(encoded []byte) int64 {
	if len(encoded) == 0 {
		return 0
	}
	sum := sha256.Sum256(encoded)
	return cmp.Or(int64(binary.LittleEndian.Uint64(sum[:])), 1)
}

// Text writes the attributes in printable ASCII without quotation marks and commas, for
// the manifest: NAME=0sBASE64, with a space between two. setfattr -v takes such a value as
// it is. In a name, a backslash and three octal digits stand for a byte that is a space,
// one of \ " , = or not printable. LeftOut is not in it.
func (a Attributes) Text() string {
	var b strings.Builder
	for i, one := range a.List {
		if i > 0 {
			b.WriteByte(' ')
		}
		for _, c := range []byte(one.Name) {
			if c <= ' ' || c > '~' || strings.IndexByte(`\",=`, c) >= 0 {
				fmt.Fprintf(&b, `\%03o`, c)
			} else {
				b.WriteByte(c)
			}
		}
		b.WriteString("=0s" + base64.StdEncoding.EncodeToString(one.Value))
	}
	return b.String()
}

// ParseText undoes Text. The text can come from anybody.
func ParseText(text string) (Attributes, error) {
	var a Attributes
	if text == "" {
		return a, nil
	}
	for field := range strings.SplitSeq(text, " ") {
		name, value, ok := strings.Cut(field, "=0s")
		decoded, err := base64.StdEncoding.DecodeString(value)
		if !ok || err != nil {
			return Attributes{}, errors.New("an extended attribute is not NAME=0sBASE64")
		}
		var b strings.Builder
		for {
			before, rest, found := strings.Cut(name, `\`)
			b.WriteString(before)
			if !found {
				break
			}
			code, err := strconv.ParseUint(rest[:min(3, len(rest))], 8, 8)
			if err != nil || len(rest) < 3 || code == 0 {
				return Attributes{}, errors.New("a backslash without a meaning in the name of an extended attribute")
			}
			b.WriteByte(byte(code))
			name = rest[3:]
		}
		if b.Len() == 0 {
			return Attributes{}, errors.New("an extended attribute without a name")
		}
		a.List = append(a.List, Attribute{b.String(), decoded})
	}
	return a, nil
}

// Reader reads the extended attributes of files. It is for one goroutine.
type Reader struct{ names, value []byte }

// Read returns those of a file in an open folder. It does not follow a link. The error is
// errors.ErrUnsupported if the file system has none.
func (r *Reader) Read(folder int, name string) (Attributes, error) {
	if r.names == nil {
		r.names, r.value = make([]byte, 4096), make([]byte, MaxSize)
	}
	f, err := openFile(folder, name)
	if err != nil {
		return Attributes{}, err
	}
	defer f.close()
	var n int
	for {
		if n, err = again(func() (int, error) { return f.list(r.names) }); err != unix.ERANGE {
			break
		}
		if n, err = again(func() (int, error) { return f.list(nil) }); err != nil {
			break
		}
		r.names = make([]byte, n+1024) // there can be a new one meanwhile
	}
	if err != nil {
		return Attributes{}, fmt.Errorf("list the extended attributes: %w", err)
	}
	var names []string
	for one := range strings.SplitSeq(string(r.names[:n]), "\x00") {
		if wanted(one) {
			names = append(names, one)
		}
	}
	slices.Sort(names)
	return collect(names, func(name string) ([]byte, error) {
		n, err := again(func() (int, error) { return f.get(name, r.value) })
		return r.value[:max(n, 0)], err
	})
}

// collect takes as many attributes as there is room for.
func collect(names []string, get func(string) ([]byte, error)) (a Attributes, err error) {
	size := 0
	for _, name := range names {
		if len(a.List) == MaxAttributes {
			a.LeftOut++
			continue
		}
		value, err := get(name)
		switch {
		case err == unix.ERANGE || err == nil && size+len(name)+len(value) > MaxSize:
			a.LeftOut++
			continue
		case err == noAttribute:
			continue // it was removed meanwhile
		case err != nil:
			return Attributes{}, fmt.Errorf("read an extended attribute: %w", err)
		}
		size += len(name) + len(value)
		a.List = append(a.List, Attribute{name, bytes.Clone(value)})
	}
	return a, nil
}

// AttributesOf returns those of the user among some that are stored elsewhere, such as in a tar file.
func AttributesOf(all map[string]string) Attributes {
	var names []string
	for name := range all {
		if wanted(name) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	a, _ := collect(names, func(name string) ([]byte, error) { return []byte(all[name]), nil }) // it cannot fail
	return a
}

func again(call func() (int, error)) (int, error) {
	for {
		if n, err := call(); err != unix.EINTR {
			return n, err
		}
	}
}
