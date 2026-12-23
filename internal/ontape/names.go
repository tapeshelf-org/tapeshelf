package ontape

import (
	"context"
	"fmt"
	"path"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/tapeshelf-org/tapeshelf/internal/pack"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// later has the files whose path is in use already, such as _tapeshelf/versions/2/a/b for
// the second file a/b on a tape.
const later = folder + "versions/"

// maxName is the longest name of a file on a volume; see tape.ValidatePath.
const maxName = 255

// Names gives the files of one mounted volume their names. A file has the path that it has
// below the storage folder, so the tree on the tape is that of the NAS. Nothing is ever
// overwritten, so a path that is in use, by an older version of the file or by a folder,
// gives a name in _tapeshelf/versions instead. A larger number was written for a newer version. But
// a file that is again as it was before is not written again, so only the manifest says which version is
// the current one.
//
// It is for one goroutine, which can be the one that pipeline.Write reads its list on.
type Names struct {
	volume  volume
	folders map[string]bool
	last    map[string]int // the largest number that a path had at first, if that is not 1, or that was skipped
	packs   *pack.Names
}

type volume interface {
	Stat(path string) (tape.File, error)
	List(ctx context.Context) ([]tape.File, error)
}

// NamesAfter goes on after what is on a volume. Call it once after each mount, before
// anything is written.
func NamesAfter(ctx context.Context, v volume) (*Names, error) {
	files, err := v.List(ctx)
	if err != nil {
		return nil, err
	}
	n := &Names{volume: v, folders: map[string]bool{}, last: map[string]int{}, packs: pack.NamesAfter(files)}
	for _, f := range files {
		n.enter(f.Path)
		if file, version := Version(f.Path); version > 1 {
			n.last[file] = max(n.last[file], version)
		}
	}
	return n, nil
}

func (n *Names) enter(name string) {
	for dir := path.Dir(name); dir != "." && !n.folders[dir]; dir = path.Dir(dir) {
		n.folders[dir] = true
	}
}

// File returns the name for a whole file with a path that pack.Storable accepts. If the
// file could not be written, use the same name again.
//
// A tape can lack an earlier version. Its number stays free, because this one is newer than all that
// are there.
func (n *Names) File(file string) string {
	name, _ := n.After(file, n.last[file])
	return name
}

// After is File for a version that is newer than the one with a number, but not than all others. It also
// returns the number of the name, which is the next one that is free.
func (n *Names) After(file string, number int) (name string, next int) {
	next = n.Next(file, number)
	name = numbered(file, next)
	n.enter(name)
	return name, next
}

// Next is the number that After would take.
func (n *Names) Next(file string, number int) int {
	for number++; !n.free(numbered(file, number)); number++ {
	}
	return number
}

// Skip leaves the next number of a path free, for a newer version than those on the tape which it is known to
// lack: somebody can still add that one after the file that gets its name now.
func (n *Names) Skip(file string) { _, n.last[file] = n.After(file, n.last[file]) }

func numbered(file string, number int) string {
	if number == 1 {
		return file
	}
	return fmt.Sprintf("%s%d/%s", later, number, file)
}

// Part returns the name for the part of a file that begins at an offset. Sorted by name,
// the parts of a file are in their order, also those from several tapes.
func (n *Names) Part(file string, offset int64) string { return n.File(PartOf(file, offset)) }

// PartOf is the path of a part, which is the name of the first one with it on a tape.
func PartOf(file string, offset int64) string {
	end := partEnd(offset)
	dir, name := path.Split(file)
	if len(name)+len(end) > maxName {
		cut := maxName - len(end)
		for !utf8.RuneStart(name[cut]) {
			cut--
		}
		name = name[:cut]
	}
	return dir + name + end
}

func partEnd(offset int64) string { return fmt.Sprintf(".part-%015d", offset) }

// CutPart returns the file and the offset for a name from Part. The file is not certain: it
// can have had a longer name, and any file can be called like this.
func CutPart(name string) (file string, offset int64, ok bool) {
	at := len(name) - len(partEnd(0))
	if at <= 0 {
		return "", 0, false
	}
	offset, err := strconv.ParseInt(strings.TrimPrefix(name[at:], ".part-"), 10, 64)
	return name[:at], offset, err == nil && offset >= 0 && name[at:] == partEnd(offset)
}

// Pack returns the name for the next pack of an item. It is in the folder of the item, or
// in the nearest one above where a file can be.
func (n *Names) Pack(item string) string {
	for at := item; at != "."; at = path.Dir(at) {
		if n.isFile(at) {
			item = strings.TrimPrefix(path.Dir(at), ".")
		}
	}
	name := n.packs.Next(item)
	n.enter(name)
	return name
}

func (n *Names) free(name string) bool {
	for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
		if n.isFile(dir) {
			return false
		}
	}
	return !n.folders[name] && !n.isFile(name)
}

func (n *Names) isFile(name string) bool {
	// If the volume cannot answer, Create will say why.
	_, err := n.volume.Stat(name)
	return err == nil
}

// Own says whether a file on a tape belongs to the description of that tape. Everything
// else is content: the catalog has it, and a copy of the tape must have it too. That
// includes the later versions, although they are in the same folder.
func Own(name string) bool {
	return strings.HasPrefix(name+"/", folder) && Original(name) == name
}

// Original returns the path below the storage folder for a name from Names.File. A name
// from Part keeps its end.
func Original(name string) string {
	file, _ := Version(name)
	return file
}

// Version is Original, and which one on the tape with this path it is: 1 for the first, and a larger
// number for a newer one.
func Version(name string) (file string, version int) {
	if rest, ok := strings.CutPrefix(name, later); ok {
		number, file, _ := strings.Cut(rest, "/")
		if n, err := strconv.Atoi(number); err == nil && n > 1 && file != "" {
			return file, n
		}
	}
	return name, 1
}
