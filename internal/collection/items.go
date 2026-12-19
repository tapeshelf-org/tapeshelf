package collection

import (
	"slices"
	"strings"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// This file has the rules for items and packs as pure functions. arrange.go applies
// them to the catalog, and preview.go says what other settings would do.

// ItemRules say what stays together on one tape.
type ItemRules struct {
	Depth     int   // how many levels below a folder of the collection its items are
	PackBelow int64 // the size from which on a file is not packed; 0 for no packs
	PackMax   int64 // the size of a pack
}

// Items returns the rules for items. A snapshot collection has no settings for them, and
// uses the defaults.
func (s Settings) Items() ItemRules {
	if s.Archive == nil {
		s = defaults(Archive)
	}
	return ItemRules{Depth: s.Archive.ItemDepth, PackBelow: s.Archive.PackBelow, PackMax: s.Archive.PackMax}
}

// level is a folder of the NAS inside a folder of a collection, or that one itself. F is
// how the caller names folders: by path or by number.
type level[F any] struct {
	depth int // 0 is the folder of the collection
	// item is the folder that is the item of all files directly in this one. It is nil
	// if each of them is an item of its own.
	item *F
}

// enter goes from a folder into one that it contains, or with above = nil into the folder
// of the collection. marked says whether there is a marker.
//
// This is the only implementation of the rule: the nearest folder with a marker decides,
// and without one the folder at the depth of the items.
func enter[F any](above *level[F], folder F, marked bool, items int) level[F] {
	var l level[F]
	if above != nil {
		l = level[F]{above.depth + 1, above.item}
	}
	if marked || l.item == nil && l.depth == items {
		l.item = &folder
	}
	return l
}

const (
	// maxMembers limits the files in a pack, because a pack is recorded in one
	// transaction. It takes about a second for that many.
	maxMembers = 20_000

	tarBlock = 512
	// tarHeaders is what a file takes in a pack besides its content: its header, and a
	// second one with a block for what does not fit into the first, such as a long name
	// and the exact time.
	tarHeaders = 3 * tarBlock
	tarEnd     = 2 * tarBlock
)

// ItemFile is a file of an item that has to be written.
type ItemFile struct {
	ID   int64 // in the catalog
	Path string
	Size int64
}

// Split decides how the files of an item are written: in packs, or on their own under
// their paths. Give it only the files that still have to be written, because a pack on a
// tape never changes.
//
// The files of a pack follow each other in the order of folders, as a disk reads them
// fastest. The result does not depend on the order of the argument.
//
// A file whose path cannot be on a volume goes into a pack whatever its size is, also
// when packs are off, because a tar file can have any name. Otherwise a file that is the
// item itself is not packed: it would be alone in its pack.
func (r ItemRules) Split(item string, files []ItemFile) (packs [][]ItemFile, single []ItemFile) {
	p := packer{max: r.PackMax}
	for _, f := range slices.SortedFunc(slices.Values(files), func(a, b ItemFile) int { return inFolders(a.Path, b.Path) }) {
		if !r.packs(f.Path == item, tape.ValidatePath(f.Path) == nil, f.Size) {
			single = append(single, f)
			continue
		}
		if p.add(f.Size) {
			packs = append(packs, nil)
		}
		packs[len(packs)-1] = append(packs[len(packs)-1], f)
	}
	return packs, single
}

// packs says whether a file goes into a pack. alone says that it is an item of its own,
// and storable that its path can be on a volume.
func (r ItemRules) packs(alone, storable bool, size int64) bool {
	return !storable || !alone && size < r.PackBelow
}

// packer fills one pack after the other with the files of an item, in the order in which
// they come.
type packer struct {
	max   int64
	bytes int64 // of the tar file that is open
	files int
	count int64 // of packs
}

// add puts a file into a pack and says whether it is the first one there. Only a file
// that is larger than a pack by itself makes a pack larger than max.
func (p *packer) add(size int64) (first bool) {
	size = tarHeaders + (size+tarBlock-1)/tarBlock*tarBlock
	if first = p.count == 0 || p.files == maxMembers || p.bytes+size > p.max; first {
		p.count, p.files, p.bytes = p.count+1, 0, tarEnd
	}
	p.files++
	p.bytes += size
	return first
}

// inFolders compares paths in the order of folders: the files of a folder, then its
// subfolders, each with everything in it, and all by name. The catalog lists files in
// this order.
func inFolders(a, b string) int {
	for {
		i, j := strings.IndexByte(a, '/'), strings.IndexByte(b, '/')
		switch {
		case i < 0 && j < 0:
			return strings.Compare(a, b)
		case i < 0:
			return -1
		case j < 0:
			return 1
		}
		if c := strings.Compare(a[:i], b[:j]); c != 0 {
			return c
		}
		a, b = a[i+1:], b[j+1:]
	}
}
