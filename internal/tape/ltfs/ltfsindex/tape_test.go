package ltfsindex

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/scsi"
)

var _ Source = (*scsi.Device)(nil)

// memory is a tape in memory with its two partitions. A nil block is a file mark.
type memory struct {
	blocks    [2][][]byte
	partition uint8
	block     int
	moves     int   // calls of Locate
	reads     int   // calls of ReadBlock
	fail      error // of the next ReadBlock
}

func (m *memory) Locate(partition uint8, block uint64) error {
	m.moves++
	if int(partition) >= len(m.blocks) || block > uint64(len(m.blocks[partition])) {
		return scsi.ErrEndOfData
	}
	m.partition, m.block = partition, int(block)
	return nil
}

func (m *memory) ReadBlock(limit int) ([]byte, error) {
	m.reads++
	if err := m.fail; err != nil {
		m.fail = nil
		return nil, err
	}
	if m.block >= len(m.blocks[m.partition]) {
		return nil, scsi.ErrEndOfData
	}
	b := m.blocks[m.partition][m.block]
	m.block++
	if b == nil {
		return nil, scsi.ErrFilemark
	}
	return slices.Clone(b[:min(limit, len(b))]), nil
}

// realTape returns the tape that testdata/tape.py has written with the real LTFS.
func realTape(t testing.TB) *memory {
	t.Helper()
	f, err := os.Open("testdata/tape.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	found := [2]map[int][]byte{{}, {}}
	for archive := tar.NewReader(z); ; {
		header, err := archive.Next()
		if err == io.EOF {
			break
		}
		var partition, block int
		var kind string
		if err == nil {
			_, err = fmt.Sscanf(header.Name, "%d_%d_%s", &partition, &block, &kind)
		}
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(archive)
		if err != nil {
			t.Fatal(err)
		}
		if kind == "F" {
			content = nil
		}
		found[partition][block] = content
	}
	m := &memory{}
	for p, blocks := range found {
		for i := range len(blocks) {
			b, ok := blocks[i]
			if !ok {
				t.Fatalf("partition %d has no block %d", p, i)
			}
			m.blocks[p] = append(m.blocks[p], b)
		}
	}
	return m
}

func (m *memory) label(t testing.TB) Label {
	t.Helper()
	label, err := ParseLabel(m.blocks[0][2])
	if err != nil {
		t.Fatal(err)
	}
	return label
}

// indexes returns the indexes of a partition: what begins as one, up to the file mark.
func (m *memory) indexes(partition int) [][]byte {
	var list [][]byte
	blocks := m.blocks[partition]
	for i := 0; i < len(blocks); i++ {
		if !bytes.Contains(blocks[i], []byte("<ltfsindex")) {
			continue
		}
		var index []byte
		for ; i < len(blocks) && blocks[i] != nil; i++ {
			index = append(index, blocks[i]...)
		}
		list = append(list, index)
	}
	return list
}

// last returns the index of the last unmount.
func (m *memory) last(t testing.TB) []byte {
	t.Helper()
	list := m.indexes(0)
	if len(list) == 0 {
		t.Fatal("no index on the index partition")
	}
	return list[len(list)-1]
}

// content is what testdata/tape.py has written into a file.
func content(path string, size int64) []byte {
	var b []byte
	switch path {
	case "games/sparse.bin":
		b = make([]byte, size)
		full := lines(path, size)
		copy(b[6000:9000], full[6000:])
		copy(b[15000:16000], full[15000:])
		return b
	case "pack-0001.tar":
		return nil
	}
	return lines(path, size)
}

func lines(path string, size int64) []byte {
	var b []byte
	for i := 0; int64(len(b)) < size; i++ {
		b = fmt.Appendf(b, "%s %08d\n", path, i)
	}
	return b[:size]
}

// seenByLTFS returns the files as a mount of the same tape showed them.
func seenByLTFS(t *testing.T) []tape.File {
	t.Helper()
	b, err := os.ReadFile("testdata/files.json")
	if err != nil {
		t.Fatal(err)
	}
	var list []struct {
		Path        string
		Size, Mtime int64
		Partition   string
		Block       int64
	}
	if err := json.Unmarshal(b, &list); err != nil {
		t.Fatal(err)
	}
	var files []tape.File
	for _, f := range list {
		files = append(files, tape.File{Path: f.Path, Size: f.Size, ModTime: time.Unix(0, f.Mtime).UTC(),
			Position: tape.Position{Partition: f.Partition, Block: f.Block}})
	}
	return files
}

func TestListsTheFilesThatLTFSShows(t *testing.T) {
	t.Parallel()
	m := realTape(t)
	ix, err := Parse(bytes.NewReader(m.last(t)), m.label(t))
	if err != nil {
		t.Fatal(err)
	}
	if ix.Name != "Próba: 100%" || ix.UUID != m.label(t).UUID || ix.Generation < 4 || ix.Time.Year() < 2026 {
		t.Errorf("index of %q, %s, generation %d, %s", ix.Name, ix.UUID, ix.Generation, ix.Time)
	}
	var got, order []tape.File
	for _, f := range ix.Files {
		got = append(got, f.File)
	}
	order = slices.Clone(got)
	slices.SortFunc(got, func(a, b tape.File) int { return strings.Compare(a.Path, b.Path) })
	want := seenByLTFS(t)
	slices.SortFunc(want, func(a, b tape.File) int { return strings.Compare(a.Path, b.Path) })
	if !slices.Equal(got, want) {
		t.Errorf("files:\n%v\nLTFS shows:\n%v", got, want)
	}

	var paths []string
	for _, f := range order {
		paths = append(paths, f.Path)
	}
	wantOrder := []string{
		"games/other partition.small", // on partition a
		"games/one.bin", "games/exact.bin",
		"games/empty.txt", "games/deep/er/zażółć & <gęślą>.txt",
		"games/split.bin", "names/a:b 100%.txt", "names/line\nbreak.txt", "names/%41.txt",
		"games/empty too.txt", "games/changed.bin", "games/sparse.bin", "pack-0001.tar", "_tapeshelf/README.txt",
	}
	if !slices.Equal(paths, wantOrder) {
		t.Errorf("order:\n%q\nwant:\n%q", paths, wantOrder)
	}
}

// Every session has left its index on the data partition.
func TestReadsTheIndexOfEachSession(t *testing.T) {
	t.Parallel()
	m := realTape(t)
	files, generation := 0, uint64(0)
	list := m.indexes(1)
	if len(list) < 4 {
		t.Fatalf("%d indexes", len(list))
	}
	for _, b := range list {
		ix, err := Parse(bytes.NewReader(b), m.label(t))
		if err != nil {
			t.Fatal(err)
		}
		if ix.Generation <= generation || len(ix.Files) < files {
			t.Errorf("generation %d with %d files comes after %d with %d", ix.Generation, len(ix.Files), generation, files)
		}
		files, generation = len(ix.Files), ix.Generation
	}
}

func open(t *testing.T) (*memory, *Tape, map[string]File, []File) {
	t.Helper()
	m := realTape(t)
	ix, err := Parse(bytes.NewReader(m.last(t)), m.label(t))
	if err != nil {
		t.Fatal(err)
	}
	r, err := NewTape(m, m.label(t))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]File{}
	for _, f := range ix.Files {
		files[f.Path] = f
	}
	return m, r, files, ix.Files
}

func read(t *testing.T, r *Tape, f File, offset, length int64) []byte {
	t.Helper()
	in, err := r.Open(f, offset, length)
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(in)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestReadsWhatWasWritten(t *testing.T) {
	t.Parallel()
	_, r, files, order := open(t)
	for name, n := range map[string]int{"games/split.bin": 2, "games/changed.bin": 3, "games/sparse.bin": 2, "games/one.bin": 1, "games/empty.txt": 0} {
		if got := len(files[name].Extents); got != n {
			t.Errorf("%s has %d extents, so the test does not test what it should", name, got)
		}
	}
	check := func(f File) {
		want := content(f.Path, f.Size)
		if want == nil {
			return // the pack, see below
		}
		if got := read(t, r, f, 0, tape.ToEnd); !bytes.Equal(got, want) {
			t.Errorf("%s: %d bytes are not the %d that were written", f.Path, len(got), len(want))
		}
		for offset := int64(0); offset <= f.Size; offset += 1237 {
			for _, length := range []int64{0, 1, 4096, 9001} {
				length = min(length, f.Size-offset)
				if got := read(t, r, f, offset, length); !bytes.Equal(got, want[offset:offset+length]) {
					t.Errorf("%s: wrong bytes for %d+%d", f.Path, offset, length)
				}
			}
		}
	}
	for _, f := range order {
		check(f)
	}
	for _, f := range slices.Backward(order) {
		check(f)
	}

	pack := files["pack-0001.tar"]
	archive, n := tar.NewReader(bytes.NewReader(read(t, r, pack, 0, tape.ToEnd))), 0
	for ; ; n++ {
		header, err := archive.Next()
		if err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		if got, err := io.ReadAll(archive); err != nil || !bytes.Equal(got, lines(header.Name, header.Size)) {
			t.Errorf("%s in the pack is wrong (%v)", header.Name, err)
		}
	}
	if n != 5 {
		t.Errorf("%d files in the pack", n)
	}
}

func TestMovesTheTapeOnlyWhenItHasTo(t *testing.T) {
	t.Parallel()
	m, r, files, _ := open(t)
	one, exact := files["games/one.bin"], files["games/exact.bin"]

	// The two files lie next to each other, and ranges of one share blocks.
	for offset := int64(0); offset < one.Size; offset += 1000 {
		read(t, r, one, offset, 1000)
	}
	read(t, r, exact, 0, tape.ToEnd)
	if m.moves != 1 || m.reads != 5 {
		t.Errorf("%d moves and %d reads for 5 blocks in a row", m.moves, m.reads)
	}
	read(t, r, one, 0, tape.ToEnd)
	if m.moves != 2 {
		t.Errorf("%d moves after going back", m.moves)
	}
	// Zeros are on no tape.
	m.moves, m.reads = 0, 0
	if got := read(t, r, files["games/sparse.bin"], 0, 6000); !bytes.Equal(got, make([]byte, 6000)) || m.moves+m.reads > 0 {
		t.Errorf("a hole took %d moves and %d reads", m.moves, m.reads)
	}
}

func TestReadsAgainAfterAnError(t *testing.T) {
	t.Parallel()
	m, r, files, _ := open(t)
	f := files["games/one.bin"]
	in, err := r.Open(f, 0, tape.ToEnd)
	if err != nil {
		t.Fatal(err)
	}
	first := make([]byte, 4096)
	if _, err := io.ReadFull(in, first); err != nil {
		t.Fatal(err)
	}
	m.fail = scsi.ErrMedium
	if _, err := in.Read(make([]byte, 10)); !errors.Is(err, scsi.ErrMedium) || !strings.Contains(err.Error(), "games/one.bin, byte 4096: block 8") {
		t.Errorf("err = %v", err)
	}
	rest, err := io.ReadAll(in)
	if err != nil || !bytes.Equal(append(first, rest...), content(f.Path, f.Size)) {
		t.Errorf("after the error: %d bytes, %v", len(rest), err)
	}
	if m.moves != 2 {
		t.Errorf("%d moves; after an error the place of the tape is not known", m.moves)
	}
}

func TestRefusesBlocksThatDoNotFitTheIndex(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(m *memory){
		"short block": func(m *memory) { m.blocks[1][7] = m.blocks[1][7][:4095] },
		"file mark":   func(m *memory) { m.blocks[1][7] = nil },
		"end of data": func(m *memory) { m.blocks[1] = m.blocks[1][:7] },
	} {
		m, r, files, _ := open(t)
		change(m)
		in, err := r.Open(files["games/one.bin"], 0, tape.ToEnd)
		if err != nil {
			t.Fatal(err)
		}
		if b, err := io.ReadAll(in); err == nil {
			t.Errorf("%s: %d bytes and no error", name, len(b))
		}
	}
}

func TestRefusesARangeOutsideTheFile(t *testing.T) {
	t.Parallel()
	_, r, files, _ := open(t)
	f := files["games/one.bin"]
	for _, c := range [][2]int64{{-1, 1}, {0, 10001}, {10001, 0}, {10001, tape.ToEnd}, {1, -2}, {5, 1<<63 - 1}} {
		if _, err := r.Open(f, c[0], c[1]); err == nil {
			t.Errorf("no error for %d+%d", c[0], c[1])
		}
	}
}

func TestBeginningNamesTheVolume(t *testing.T) {
	t.Parallel()
	m := realTape(t)
	b := m.last(t)
	// The index has the name of a rule before that of the volume, and is cut off here.
	b = b[:bytes.Index(b, []byte("<contents>"))]
	whole, err := Parse(bytes.NewReader(m.last(t)), m.label(t))
	if err != nil {
		t.Fatal(err)
	}
	got, err := Beginning(b)
	if err != nil || got.UUID != m.label(t).UUID || got.Name != "Próba: 100%" || got.Generation != whole.Generation || got.Generation == 0 {
		t.Errorf("%+v, %v", got, err)
	}
	if _, err := Beginning(b[:bytes.Index(b, []byte("<directory>"))]); err == nil {
		t.Error("no error for a beginning without the name")
	}
	if _, err := Beginning(m.blocks[0][2]); err == nil {
		t.Error("no error for a label")
	}
}

func TestSortsFilesWithoutNumbers(t *testing.T) {
	t.Parallel()
	p := parser{ix: Index{Files: []File{{File: tape.File{Path: "b"}}, {File: tape.File{Path: "a"}}}}}
	p.sort()
	if p.ix.Files[0].Path != "a" {
		t.Errorf("order %v", p.ix.Files)
	}
}
