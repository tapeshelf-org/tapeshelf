package catalog

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// This file finds files by parts of their paths. A file is found if every word of the
// search is somewhere in its path, in any order.
//
// The index does not know files, only blocks of 64 files with numbers that follow each
// other. Such files were found by the same scan and mostly lie in the same folder, so
// their paths have much in common, and the block has each piece of them once. The search
// asks the index for the blocks that have all pieces of all words, and then compares the
// paths in them. So the index can name a block in vain, but never miss one.
//
// Blocks that are not complete yet are compared without the index. So a search is
// right at any time, also while the index of an older catalog is still being made.

// blockSize is how many files a block has. The migration has it too.
const blockSize = 64

// blockOf returns the block of a file. The first block is 1 and has the files 1 to 64.
func blockOf(file int64) int64 { return (file + blockSize - 1) / blockSize }

func firstFile(block int64) int64 { return (block-1)*blockSize + 1 }
func lastFile(block int64) int64  { return block * blockSize }

// letters is how many of them a piece of the index has.
const letters = 3

// piece writes up to three letters as one word of the index. The index takes a word to
// end at any ASCII character that is neither a letter nor a digit, so those get other
// numbers. If another piece gets the same word, that only costs a comparison.
func piece(b *strings.Builder, runes []rune) {
	for _, r := range runes {
		if r < utf8.RuneSelf && !('a' <= r && r <= 'z' || '0' <= r && r <= '9') {
			r += 0x700
		}
		b.WriteRune(r)
	}
}

// ofCollection is the word of the index for the files of a collection.
func ofCollection(id int64) string { return "\u07c0" + strconv.FormatInt(id, 10) }

// pieces collects the words of the index for a block.
type pieces struct {
	seen  map[[letters]rune]bool
	runes []rune
	text  strings.Builder
}

// add adds every piece of a folded text. At the end of a word they are shorter, so that
// the index also knows its last two letters. None has a space, because no word of a search
// has one.
func (p *pieces) add(text string) {
	p.runes = p.runes[:0]
	for _, r := range text {
		p.runes = append(p.runes, r)
	}
	end := len(p.runes)
	for i := len(p.runes) - 1; i >= 0; i-- {
		if unicode.IsSpace(p.runes[i]) {
			end = i
			continue
		}
		part := p.runes[i:min(i+letters, end)]
		var key [letters]rune
		copy(key[:], part)
		if !p.seen[key] {
			p.seen[key] = true
			piece(&p.text, part)
			p.text.WriteByte(' ')
		}
	}
}

// words are what a search looks for.
type words struct {
	list []string
	// blocks asks the index. It is "" if no word is worth it.
	blocks string
}

// MaxSearch is how many letters a search can have.
const MaxSearch = 200

// everywhere has letters that almost every block has. The index would have to read a
// large part of itself to say so.
const everywhere = "abcdefghilmnoprstuvwy0123456789"

func parse(text string, collection int64) (words, error) {
	if utf8.RuneCountInString(text) > MaxSearch {
		return words{}, fault.Invalid("q", "must have at most "+strconv.Itoa(MaxSearch)+" letters.")
	}
	w := words{list: strings.FieldsFunc(fold(text), isSpace)}
	if len(w.list) == 0 {
		return w, fault.Invalid("q", "must not be empty.")
	}
	slices.Sort(w.list)
	w.list = slices.Compact(w.list)
	w.blocks = query(w.list, collection, "")
	return w, nil
}

// query asks the index for all pieces of some words. in is what the index has in front of each.
func query(list []string, collection int64, in string) string {
	conditions := map[string]bool{}
	for _, word := range list {
		runes := []rune(word)
		if len(runes) == 1 && strings.Contains(everywhere, word) {
			continue
		}
		for i := 0; i == 0 || i+letters <= len(runes); i++ {
			var b strings.Builder
			b.WriteString(`"` + in)
			piece(&b, runes[i:min(i+letters, len(runes))])
			b.WriteByte('"')
			if len(runes) < letters {
				b.WriteByte('*') // every piece that begins like this
			}
			conditions[b.String()] = true
		}
	}
	if collection != 0 {
		conditions[`"`+ofCollection(collection)+`"`] = true
	}
	return strings.Join(slices.Sorted(maps.Keys(conditions)), " AND ")
}

func (w words) in(path string) bool {
	return !slices.ContainsFunc(w.list, func(word string) bool { return !strings.Contains(path, word) })
}

// paths knows the folded paths of directories, with a / in front of each name.
type paths struct {
	ctx   context.Context
	q     *gen.Queries
	known map[int64]dirPath
}

type dirPath struct {
	path       string
	collection int64
}

func (p *paths) of(dir int64) (dirPath, error) {
	if known, ok := p.known[dir]; ok {
		return known, nil
	}
	d, err := p.q.GetDir(p.ctx, dir)
	if err != nil {
		return dirPath{}, err
	}
	result := dirPath{collection: d.CollectionID}
	if d.ParentID != nil {
		above, err := p.of(*d.ParentID)
		if err != nil {
			return dirPath{}, err
		}
		result.path = above.path + "/" + fold(d.Name)
	}
	p.known[dir] = result
	return result, nil
}

// Search says which files to look for.
type Search struct {
	// Text has the words. All other characters have no meaning of their own.
	Text       string
	Collection int64 // 0 for all
	// Gone is true to find also files that are not at their path on the NAS any more.
	Gone bool
}

type afterFound struct {
	Search string `json:"search"`
	File   int64  `json:"found"`
}

// blocksAtOnce is how many blocks one request compares at most: 3,840 files. If that is
// not enough to fill the page, it has fewer entries and the next one goes on.
const blocksAtOnce = 60

// blocksBefore is how many of them it compares before it asks the index for a word of
// one or two letters. For that, the index has to collect all pieces that begin with them.
// If that is much work, then because many files match, and these blocks fill the page.
const blocksBefore = 20

// Search returns the files that have all words in their paths, the one that was found
// first on the NAS first. A page can have fewer files than the limit, even none, and
// still be followed by another one.
func (t Tx) Search(s Search, page paging.Request) (paging.Page[File], error) {
	none := paging.Page[File]{}
	w, err := parse(s.Text, s.Collection)
	if err != nil {
		return none, err
	}
	at := afterFound{Search: fmt.Sprintf("%q %d %t", w.list, s.Collection, s.Gone)}
	same := at.Search
	if err := page.After(&at); err != nil {
		return none, err
	}
	if at.Search != same || at.File < 0 {
		return none, fault.Invalid("cursor", "must be the next_cursor of the same search.")
	}
	found, err := t.search(w, s, at, page)
	if err != nil {
		return none, err
	}
	rows, err := t.q.ListFilesByID(t.ctx, found.Items)
	if err != nil {
		return none, err
	}
	files, err := load(t.ctx, t.q, toRows(rows, func(r gen.ListFilesByIDRow) row { return row(r) }))
	slices.SortFunc(files, func(a, b File) int { return cmp.Compare(a.ID, b.ID) })
	return paging.Page[File]{Items: files, Next: found.Next}, err
}

// blocksOf finds the blocks in which a file can match.
type blocksOf struct {
	Tx
	words
	atOnce int64 // how many to ask the index for
	before int   // how many come first without asking the index; see blocksBefore
	read   int   // how many it has returned
	next   int64 // the first block that is not in the index
	last   int64 // the number of the last file
	found  []int64
}

func (t Tx) blocksOf(w words, atOnce int64) (b blocksOf, err error) {
	b = blocksOf{Tx: t, words: w, atOnce: atOnce}
	if strings.Contains(w.blocks, "*") {
		b.before = blocksBefore
	}
	if b.next, err = t.q.GetSearchProgress(t.ctx); err != nil {
		return b, err
	}
	b.last, err = t.q.GetLastFile(t.ctx)
	return b, err
}

// from returns the first block that has a file with this number or a higher one, or 0.
// Each call goes on where the one before has ended.
func (b *blocksOf) from(file int64) (int64, error) {
	for file <= b.last {
		block := blockOf(file)
		if b.blocks != "" && block < b.next && b.read >= b.before {
			if len(b.found) == 0 {
				found, err := b.q.FindBlocks(b.ctx, gen.FindBlocksParams{Pieces: b.blocks, First: block, LastBlock: b.next - 1, Count: b.atOnce})
				if err != nil {
					return 0, err
				}
				b.found = found
			}
			if len(b.found) == 0 {
				file = firstFile(b.next)
				continue
			}
			block, b.found = b.found[0], b.found[1:]
		}
		b.read++
		return block, nil
	}
	return 0, nil
}

// search returns the numbers of the files.
func (t Tx) search(w words, s Search, at afterFound, page paging.Request) (none paging.Page[int64], err error) {
	blocks, err := t.blocksOf(w, blocksAtOnce)
	if err != nil {
		return none, err
	}
	dirs := paths{t.ctx, t.q, map[int64]dirPath{}}
	result := paging.Fill[int64](page)
	for from := at.File + 1; ; {
		if blocks.read == blocksAtOnce && from <= blocks.last {
			at.File = from - 1
			return result.Stop(at), nil
		}
		block, err := blocks.from(from)
		if err != nil || block == 0 {
			return result.End(), err
		}
		files, err := t.q.ListPathsOfFiles(t.ctx, gen.ListPathsOfFilesParams{First: max(from, firstFile(block)), Last: lastFile(block)})
		if err != nil {
			return none, err
		}
		for _, f := range files {
			if f.Nas != 0 && !s.Gone {
				continue
			}
			dir, err := dirs.of(f.DirID)
			if err != nil {
				return none, err
			}
			if s.Collection != 0 && s.Collection != dir.collection || !w.in(dir.path+"/"+fold(f.Name)) {
				continue
			}
			at.File = f.ID
			if !result.Add(f.ID, at) {
				return result.Stop(at), nil
			}
		}
		from = lastFile(block) + 1
	}
}

// indexFiles puts blocks into the index that have all their files, at most as many as
// most. It returns whether there are more.
func indexFiles(ctx context.Context, q *gen.Queries, most int) (more bool, err error) {
	next, err := q.GetSearchProgress(ctx)
	if err != nil {
		return false, err
	}
	last, err := q.GetLastFile(ctx)
	if err != nil {
		return false, err
	}
	before, end := next, last/blockSize
	dirs := paths{ctx, q, map[int64]dirPath{}}
	for ; next <= end && next < before+int64(most); next++ {
		files, err := q.ListPathsOfFiles(ctx, gen.ListPathsOfFilesParams{First: firstFile(next), Last: lastFile(next)})
		if err != nil {
			return false, err
		}
		p := pieces{seen: map[[letters]rune]bool{}}
		known, collections := map[int64]bool{}, map[int64]bool{}
		for _, f := range files {
			dir, err := dirs.of(f.DirID)
			if err != nil {
				return false, err
			}
			if !known[f.DirID] {
				known[f.DirID] = true
				p.add(dir.path + "/")
			}
			if !collections[dir.collection] {
				collections[dir.collection] = true
				p.text.WriteString(ofCollection(dir.collection) + " ")
			}
			// Also the piece that begins in the name of the folder.
			last, _ := utf8.DecodeLastRuneInString(dir.path)
			p.add(string(last) + "/" + fold(f.Name))
		}
		if err := q.SetBlock(ctx, gen.SetBlockParams{Block: next, Pieces: p.text.String()}); err != nil {
			return false, err
		}
	}
	if next != before {
		err = q.SetSearchProgress(ctx, next)
	}
	return next <= end, err
}

// IndexFiles makes the index for the search complete, if the catalog is from a version
// without one. RecordScan does it for new files. Until it is done, a search takes longer
// and its pages have fewer entries.
func (c *Catalog) IndexFiles(ctx context.Context) error {
	for more := true; more; {
		err := c.store.WriteTx(ctx, func(q *gen.Queries) (err error) {
			more, err = indexFiles(ctx, q, 100) // others can write in between
			return err
		})
		if err != nil {
			return err
		}
	}
	return nil
}
