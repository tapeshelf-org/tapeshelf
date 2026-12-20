// Package pack puts many small files into one tar file on a tape, and reads single
// files back out of it. It knows nothing about jobs or the catalog.
//
//	members → Pack (a pipeline.Source) → pipeline.Write → pack-0412.tar
//	Read, ReadOne ← the byte range of a member ← tape.Volume
//
// # The format
//
// A pack is a plain tar file in the pax format of POSIX.1-2001, because only that has
// exact times and names of any length and any bytes. GNU tar reads it since 2004, and
// bsdtar always did. A program that knows only older formats gets the content, and
// names of up to 100 bytes, or 255 if they can be divided at a slash; it may cut longer
// ones.
//
//	for each member:  block "x", its records, the header of the member, the content,
//	                  zeros up to the next multiple of 512
//	at the end:       at least two blocks of zeros
//
// The name of a member is its whole path below the storage folder, with the same bytes.
// So unpacking all packs of a tape into one folder gives the tree of the NAS.
//
//   - The length of the headers depends on nothing but the length of the name and the
//     extended attributes: a record "comment" fills them up. So the size of a pack is known
//     before its files are opened, and the headers of a member are found from its offset
//     even if the catalog has another time for the file now.
//   - Extended attributes are records "SCHILY.xattr.NAME", as GNU tar and bsdtar write them.
//     Then the comment ends with " records=" and the length of all records in eight digits,
//     because a reader cannot know the attributes. Without them, there is no such end.
//   - The mode has only the permissions, never setuid and setgid. Owner and mode are 0 and
//     0644 if the user does not want to keep them, or if nobody has looked.
//   - The offset of a member is always that of the first byte of its content, and a
//     multiple of 512. Its headers are in front of it.
//   - If the bytes of a name are not UTF-8, a record "hdrcharset=BINARY" says so.
//
// Never change the headers that are written: ReadOne finds those on old tapes by their
// length. An optional record makes them longer; then they need the end that tells the
// length.
//
// The owner and the attributes are those of the catalog when the pack is planned, not those
// that the file has when it is read. So a pack that is written again after a crash is the
// same.
//
// # Without tapeshelf
//
// These commands work with GNU tar and bsdtar, and the last one with any dd. The
// manifest on the tape has the offset and the size.
//
//	tar -xf pack-0412.tar                     everything
//	tar -xf pack-0412.tar 'Games/a/b.txt'     one file; tar reads all that is before it
//	dd if=pack-0412.tar bs=512 skip=$((OFFSET / 512)) | head -c SIZE > b.txt
//	                                          one file; only its bytes are read
//
// GNU tar warns that it does not know "hdrcharset", and gets the name right. The tar of
// macOS finds a name with letters such as "ł" only with a "*" in their place. bsdtar can
// be wrong by two seconds for a time before 1970 with a fraction.
//
// # Files that change
//
// A member is read into memory and checked before its headers are written. If it has
// changed, is gone or cannot be read, the pack goes on without it: there is no trace of
// it, and the pack ends with more zeros instead. So a pack never has a part of a file
// or a mixture of two versions, and whoever unpacks it without the catalog gets only
// good files.
//
// A file of LargeFrom bytes or more does not go through memory. It is always alone in
// its pack, and if something is wrong with it the pipeline drops the pack, as it drops
// a single file.
package pack

import (
	"fmt"
	"path"
	"strconv"
	"strings"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// LargeFrom is the size from which on a file must be alone in its pack.
const LargeFrom = 16 << 20

// OwnFolder is the folder at the top of every tape in which tapeshelf describes the tape.
// What is in it is the matter of the package ontape.
const OwnFolder = "_tapeshelf"

// Entry is a file in a pack.
type Entry struct {
	Name   string // the path below the storage folder
	Offset int64  // of its first byte in the pack; the headers are in front of it
	Size   int64
	SHA256 [32]byte
}

// Storable reports whether a file can be on a volume under its own path. A path that
// LTFS does not take or would change (tape.ValidatePath) cannot, and neither can one
// with the name of a pack in it: a pack may need that name later. The same goes for a
// folder of the user with the name of OwnFolder at the top, also in other letters,
// because Windows and macOS show it as the same one. Such a file always goes into a
// pack, so nothing of tapeshelf is ever in the way of a file of the user.
func Storable(name string) bool {
	if top, _, _ := strings.Cut(name, "/"); strings.EqualFold(top, OwnFolder) {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		if _, ok := number(part); ok {
			return false
		}
	}
	return tape.ValidatePath(name+longer) == nil
}

// longer is more than anybody adds to a path: the name of a pack, and the folder for
// another version of a file (ontape.Names).
var longer = strings.Repeat("/x", 50)

// Names gives the packs of one volume their names. Their numbers count up over the
// whole volume, so "pack 412" means one file there.
type Names struct{ last int }

// NamesAfter goes on after the packs that a volume has, from Volume.List.
func NamesAfter(files []tape.File) *Names {
	n := &Names{}
	for _, f := range files {
		if i, ok := number(path.Base(f.Path)); ok {
			n.last = max(n.last, i)
		}
	}
	return n
}

// Next returns the path of the next pack for an item: in its folder, or in the nearest
// one above that can be on a volume.
func (n *Names) Next(item string) string {
	n.last++
	for item != "" && !Storable(item) {
		item = item[:max(strings.LastIndexByte(item, '/'), 0)]
	}
	return path.Join(item, nameOf(n.last))
}

func nameOf(n int) string { return fmt.Sprintf("pack-%04d.tar", n) }

// IsName says whether a file on a volume has the name of a pack. No other file of tapeshelf
// has one; see Storable.
func IsName(name string) bool {
	_, ok := number(name)
	return ok
}

// number returns the number in the name of a pack.
func number(name string) (int, bool) {
	digits, ok := strings.CutPrefix(name, "pack-")
	if !ok {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimSuffix(digits, ".tar"))
	return n, err == nil && n >= 0 && name == nameOf(n)
}
