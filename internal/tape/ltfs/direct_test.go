package ltfs

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/ltfs/ltfsindex"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/scsi"
)

// loseEnd is cutPower, and the data partition has no end of data afterwards. Until the tape is erased, the
// test fails for a command that may write, and for one that moves the tape to a block of the data
// partition behind the files of the last unmount, or reads one.
func (r *rig) loseEnd() {
	r.t.Helper()
	r.cutPower()
	behind := 0
	r.tape.set(func() {
		r.tape.noEnd[1] = true
		blocks := r.tape.blocks[0]
		label, err := ltfsindex.ParseLabel(blocks[2].([]byte))
		r.must(err)
		index, err := ltfsindex.Parse(bytes.NewReader(blocks[5].([]byte)), label)
		r.must(err)
		for _, f := range index.Files {
			for _, e := range f.Extents {
				behind = max(behind, int(e.Block+(e.Bytes+tapeBlock-1)/tapeBlock))
			}
		}
	})
	r.scsi.set(func() {
		r.scsi.onCommand = func(cdb []byte) {
			if r.tape.endless(1) {
				r.scsi.refuseWrites(r.t, cdb)
				r.scsi.stayBefore(r.t, cdb, behind)
			}
		}
	})
}

// refuseWrites fails the test for a command that is not known to leave the tape and the chip as they are.
func (e *emulator) refuseWrites(t *testing.T, cdb []byte) {
	if !slices.Contains([]byte{0x00, 0x08, 0x12, 0x1B, 0x1E, 0x4D, 0x5A, 0x8C, 0x92}, cdb[0]) {
		t.Errorf("the drive got the command % X", cdb)
	}
}

// stayAtLabel fails the test for a command that moves the tape behind the label of an index partition without an
// end of data. There a LOCATE of a real drive has tried for 988 s, and failed.
func (e *emulator) stayAtLabel(t *testing.T, cdb []byte) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.reel == nil || !e.reel.endless(0) || e.unknown == 0x17 {
		return
	}
	const behind = 3
	switch {
	case cdb[0] == 0x92 && cdb[3] == 0 && binary.BigEndian.Uint64(cdb[4:]) >= behind:
		t.Errorf("LOCATE to block %d of an index partition without an end", binary.BigEndian.Uint64(cdb[4:]))
	case cdb[0] == 0x08 && e.partition == 0 && e.position >= behind:
		t.Errorf("READ of block %d of an index partition without an end", e.position)
	}
}

// stayBefore fails the test for a command that moves the tape to a block of the data partition from behind on.
func (e *emulator) stayBefore(t *testing.T, cdb []byte, behind int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	switch {
	case cdb[0] == 0x92 && cdb[3] == 1 && binary.BigEndian.Uint64(cdb[4:]) >= uint64(behind):
		t.Errorf("LOCATE to block %d, and the last file ends before %d", binary.BigEndian.Uint64(cdb[4:]), behind)
	case cdb[0] == 0x08 && e.partition == 1 && e.position >= behind:
		t.Errorf("READ of block %d, and the last file ends before %d", e.position, behind)
	}
}

func readRange(ctx context.Context, v tape.Volume, name string, offset, length int64) ([]byte, error) {
	r, err := v.Open(ctx, name, offset, length)
	if err != nil {
		return nil, err
	}
	data, err := io.ReadAll(r)
	return data, errors.Join(err, r.Close())
}

// image is a tape in an emulator and the volume on it, read without LTFS.
type image struct {
	t       *testing.T
	scsi    *emulator
	tape    *cartridge
	log     *logBuffer
	located []Located
	limits  map[byte]time.Duration // the shortest limit for each command
}

func newImage(t *testing.T, c *cartridge) *image {
	return &image{t: t, scsi: newEmulator(c), tape: c, log: &logBuffer{}, limits: map[byte]time.Duration{}}
}

// Do notes how long a command may take.
func (i *image) Do(r scsi.Request) (scsi.Response, error) {
	if limit, ok := i.limits[r.CDB[0]]; !ok || r.Timeout < limit {
		i.limits[r.CDB[0]] = r.Timeout
	}
	return i.scsi.Do(r)
}

func (i *image) Close() error { return nil }

func (i *image) open() (tape.Volume, error) {
	log := slog.New(slog.NewTextHandler(io.MultiWriter(i.t.Output(), i.log), &slog.HandlerOptions{Level: slog.LevelDebug}))
	return OpenWithoutLTFS(i.t.Context(), scsi.New(i), log, func(l Located) { i.located = append(i.located, l) })
}

func (i *image) mustOpen() tape.Volume {
	i.t.Helper()
	v, err := i.open()
	if err != nil {
		i.t.Fatal(err)
	}
	i.located = nil
	return v
}

// The tape of the package ltfsindex comes from the real LTFS, which has also listed it. One of its files
// is in the index partition, so the index is not at block 5 there.
func TestReadsARealTapeWithoutLTFS(t *testing.T) {
	c := newCartridge("ABC1234567")
	archive, err := os.Open("ltfsindex/testdata/tape.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	z, err := gzip.NewReader(archive)
	if err != nil {
		t.Fatal(err)
	}
	for blocks := tar.NewReader(z); ; {
		header, err := blocks.Next()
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
		content, err := io.ReadAll(blocks)
		if err != nil {
			t.Fatal(err)
		}
		for len(c.blocks[partition]) <= block {
			c.blocks[partition] = append(c.blocks[partition], nil)
		}
		if kind != "F" {
			c.blocks[partition][block] = content
		}
	}
	var want []struct {
		Path        string
		Size, Mtime int64
		Partition   string
		Block       int64
	}
	b, err := os.ReadFile("ltfsindex/testdata/files.json")
	if err == nil {
		err = json.Unmarshal(b, &want)
	}
	if err != nil {
		t.Fatal(err)
	}

	i := newImage(t, c)
	i.scsi.onCommand = func(cdb []byte) { i.scsi.refuseWrites(t, cdb) }
	v := i.mustOpen()
	if got := v.Info().Name; got != "Próba: 100%" {
		t.Errorf("the volume is %q", got)
	}
	files, err := v.List(t.Context())
	if err != nil || len(files) != len(want) {
		t.Fatalf("%d files, %v, want %d", len(files), err, len(want))
	}
	for _, w := range want {
		f, err := v.Stat(w.Path)
		if err != nil || f.Size != w.Size || f.ModTime.UnixNano() != w.Mtime || f.Position != (tape.Position{Partition: w.Partition, Block: w.Block}) {
			t.Errorf("Stat = %+v, %v, want %+v", f, err, w)
		}
	}
	for _, f := range files {
		if data, err := readRange(t.Context(), v, f.Path, 0, tape.ToEnd); err != nil || int64(len(data)) != f.Size {
			t.Errorf("%s: %d bytes, %v, want %d", f.Path, len(data), err, f.Size)
		}
	}
	if err := v.Unmount(); err != nil {
		t.Error(err)
	}
	for _, op := range []byte{0x08, 0x92} {
		if i.limits[op] < time.Hour {
			t.Errorf("the command %02Xh may take only %v", op, i.limits[op])
		}
	}
}

// What the drive shows of a tape after a power cut, and not what LTFS would.
func TestDriveReadsTheLastUnmount(t *testing.T) {
	r := newRig(t)
	r.must(r.Format(t.Context(), options))
	v := r.mountTape(tape.ReadWrite)
	r.must(writeTo(t.Context(), v, "games/old", "old"))
	r.must(writeTo(t.Context(), v, "games/kept: 100%", strings.Repeat("kept", tapeBlock/2)))
	r.must(v.Unmount())
	v = r.mountTape(tape.ReadOnly)
	want, err := v.List(t.Context())
	r.must(err)
	r.must(v.Unmount())

	v = r.mountTape(tape.ReadWrite)
	r.must(writeTo(t.Context(), v, "games/new", "new"))
	r.must(v.Remove("games/old"))
	r.must(v.Sync())
	r.loseEnd()
	r.want("Unmount after the cut", v.Unmount(), tape.ErrDriveGone)
	r.ltfs.called()

	opened := r.scsi.opened
	v = r.mountTape(tape.ReadOnly)
	got, err := v.List(t.Context())
	r.must(err)
	if !slices.EqualFunc(got, want, func(a, b tape.File) bool {
		return a.Path == b.Path && a.Size == b.Size && a.ModTime.Equal(b.ModTime) && a.Position == b.Position
	}) {
		t.Errorf("files = %+v, want %+v", got, want)
	}
	if data, err := readRange(t.Context(), v, "games/old", 1, 2); err != nil || string(data) != "ld" {
		t.Errorf("games/old = %q, %v", data, err)
	}
	_, err = readRange(t.Context(), v, "games/new", 0, tape.ToEnd)
	r.want("Open a file of the interrupted session", err, fs.ErrNotExist)
	if u, err := v.Usage(); err != nil || u != (tape.Usage{}) {
		t.Errorf("Usage = %+v, %v, want nothing from a chip that does not say it", u, err)
	}
	mounted := r.scsi.opened
	if got := r.loadedTape(); got.End != tape.EndMissing {
		t.Errorf("the tape is %+v", got)
	}
	r.want("Eject", r.Eject(), tape.ErrBusy)
	if r.scsi.opened != mounted || mounted == opened {
		t.Errorf("the device was opened %d times, want %d from the mount on", r.scsi.opened, mounted)
	}
	r.must(v.Unmount())
	r.must(v.Unmount())
	r.want("Sync", v.Sync(), tape.ErrUnmounted)
	r.must(r.Eject())
	r.wantCalls()
}

func TestUsageWithoutLTFS(t *testing.T) {
	r := without(t, 1)
	mebibytes := func(id uint16, n uint64) {
		r.tape.setAttribute(1, id, memoryValue(id, 0x80, binary.BigEndian.AppendUint64(nil, n)))
	}
	mebibytes(0x0000, 1000)
	mebibytes(0x0001, 1_390_000)
	v := r.mountTape(tape.ReadOnly)
	if u, err := v.Usage(); err != nil || u != (tape.Usage{Capacity: 1_390_000 << 20, Free: 1000 << 20}) {
		t.Errorf("Usage = %+v, %v", u, err)
	}
	r.must(v.Unmount())
}

// A file that was not written to its end can be in the index of an unmount.
func TestUnfinishedWithoutLTFS(t *testing.T) {
	r := newRig(t)
	r.must(r.Format(t.Context(), options))
	r.tape.set(func() {
		r.tape.putIndex(0, &content{next: 9, folders: map[string]bool{"_tapeshelf": true}, files: map[string]*stored{unfinished: {}, "whole": {}}})
		r.tape.noEnd[1] = true
	})
	r.scsi.insert(r.tape)
	v := r.mountTape(tape.ReadOnly)
	r.wantPaths(v, "whole")
	_, err := v.Stat(unfinished)
	r.want("Stat", err, fs.ErrNotExist)
	r.must(v.Unmount())
}

// The last complete index of the index partition counts, and only that one.
func TestWhichIndexIsRead(t *testing.T) {
	const uuid = "83850c7f-3fc3-4e41-9977-049beee964d4"
	index := func(generation uint64, files ...string) []byte {
		c := &content{files: map[string]*stored{}}
		for _, name := range files {
			c.files[name] = &stored{}
		}
		return indexOf(uuid, "Vol", "a", 5, generation, c)
	}
	old, good := index(1, "old"), index(7, "good")
	twice := bytes.Replace(index(8, "one", "two"), []byte(">two<"), []byte(">one<"), 1)
	halves := func(b []byte) (one, two []byte) { return b[:len(b)/2], b[len(b)/2:] }
	first, second := halves(good)
	label := label(uuid, "a")
	fileOnTape := bytes.Repeat([]byte{7}, 100)

	for _, tt := range []struct {
		name   string
		blocks []any  // after the label and its file mark
		chip   int    // the block that the chip names, for the generation 7, or 0
		silent bool   // the drive does not have the log page for the end of the data
		want   string // the only file, or a part of the error
		fails  bool
		reads  int // at most, without the label; 0 is any number
	}{
		{name: "one index", blocks: []any{nil, good, nil}, want: "good"},
		{name: "in several blocks", blocks: []any{nil, first, second, nil}, want: "good"},
		{name: "older ones", blocks: []any{nil, old, nil, nil, good, nil}, want: "good"},
		{name: "older ones, and the chip", blocks: []any{nil, old, nil, nil, good, nil}, chip: 8, want: "good", reads: 3},
		{name: "files in this partition", blocks: []any{fileOnTape, fileOnTape, nil, good, nil, fileOnTape, nil}, want: "good"},
		{name: "a newer one than in the chip", blocks: []any{nil, good, nil, index(8, "newer"), nil}, chip: 5, want: "newer"},
		{name: "another place than in the chip", blocks: []any{nil, good, nil, nil, nil}, chip: 7, want: "good"},
		{name: "a place in the chip that cannot be read", blocks: []any{nil, good, nil}, chip: 4000, want: "good"},
		{name: "damage before the place in the chip", blocks: []any{nil, unreadable, nil, good, nil}, chip: 7, want: "good"},
		{name: "the last one is cut off", blocks: []any{nil, old, nil, good}, want: "old"},
		{name: "another index than the chip says, and no answer about the end", blocks: []any{nil, old, nil, good, nil}, chip: 5, silent: true, want: "good"},
		{name: "the drive cannot say where the end is", blocks: []any{nil, good, nil, unreadable}, chip: 5, silent: true, want: "good", reads: 2},

		{name: "none", blocks: []any{nil}, want: "has no complete index", fails: true},
		{name: "none that is complete", blocks: []any{nil, good}, chip: 5, want: "has no complete index", fails: true},
		{name: "damage", blocks: []any{nil, old, nil, unreadable, nil}, want: "look for the last index", fails: true},
		{name: "a contradiction", blocks: []any{nil, old, nil, twice, nil}, want: `at block 7, cannot be used, and an older one may not have all files: LTFS index, byte`, fails: true},
		{name: "a contradiction that the chip names", blocks: []any{nil, old, nil, twice, nil}, chip: 7, want: `the file "one" is there twice`, fails: true},
		{name: "a contradiction, and no answer about the end", blocks: []any{nil, old, nil, twice, nil}, chip: 7, silent: true, want: `the file "one" is there twice`, fails: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := newCartridge("ABC1234567")
			c.uuid = uuid
			c.blocks[0] = append([]any{vol1("T00001"), nil, label, nil}, tt.blocks...)
			c.blocks[1] = []any{vol1("T00001")}
			if tt.chip > 0 {
				c.index[0] = tt.chip
				c.vouch(0, 7)
			}
			i := newImage(t, c)
			if tt.silent {
				i.scsi.unknown = 0x17
			}
			reads := 0
			i.scsi.onCommand = func(cdb []byte) {
				i.scsi.refuseWrites(t, cdb)
				if cdb[0] == 0x08 {
					reads++
				}
			}
			v, err := i.open()
			if tt.fails {
				if !errors.Is(err, tape.ErrMedia) || !strings.Contains(err.Error(), tt.want) || !strings.Contains(err.Error(), "changes nothing") {
					t.Errorf("error = %v, want %q", err, tt.want)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			files, err := v.List(t.Context())
			if err != nil || len(files) != 1 || files[0].Path != tt.want {
				t.Errorf("files = %+v, %v, want %q", files, err, tt.want)
			}
			if reads -= 3; tt.reads > 0 && reads > tt.reads { // the label takes three
				t.Errorf("%d blocks were read after the label, want at most %d", reads, tt.reads)
			}
		})
	}
}

// If the index partition has lost its index, the one of the data partition takes its place, but only if the chip
// proves that it is as new as the last unmount. Nothing behind it is read.
func TestIndexOfTheDataPartition(t *testing.T) {
	const uuid, other = "83850c7f-3fc3-4e41-9977-049beee964d4", "00000000-3fc3-4e41-9977-049beee964d4"
	index := func(uuid, partition string, generation uint64, name string) []byte {
		return indexOf(uuid, "Vol", partition, 5, generation, &content{files: map[string]*stored{name: {}}})
	}
	old, good := index(uuid, "a", 6, "old"), index(uuid, "b", 7, "good")
	type note struct {
		block      int
		generation uint64
		uuid       string
		since      bool // the tape was written after it
	}
	usual := [2]*note{{5, 6, uuid, true}, {6, 7, uuid, true}}
	const at = 6 // where the index of the data partition is
	halves := []any{nil, good[:400], good[400:], nil}

	for _, tt := range []struct {
		name   string
		index  []any // the index partition after the label and its file mark
		noEnd  bool  // of the index partition
		silent bool  // the drive does not have the log page for the end of the data
		data   []any // the data partition from block 5 on, in place of the good index
		chip   [2]*note
		want   string // the only file, or a part of the error
		fails  bool
	}{
		{name: "cut in the index", index: []any{nil, old[:400]}, chip: usual, want: "good"},
		{name: "cut in the index, and no end", index: []any{nil, old[:400], unreadable}, noEnd: true, chip: usual, want: "good"},
		{name: "cut in the index, and no answer about the end", index: []any{nil, old[:400], unreadable}, silent: true, chip: usual, want: "good"},
		{name: "cut before the index", index: []any{nil}, chip: usual, want: "good"},
		{name: "a whole index, but no end", index: []any{nil, old, nil}, noEnd: true, chip: usual, want: "good"},
		{name: "in several blocks", index: []any{nil}, data: halves, chip: usual, want: "good"},
		{name: "the cut came after the unmount", index: []any{nil, old, nil}, noEnd: true,
			chip: [2]*note{{5, 7, uuid, false}, {6, 7, uuid, false}}, want: "good"},
		{name: "the index partition still has its index", index: []any{nil, old, nil}, chip: usual, want: "old"},

		{name: "no note", index: []any{nil}, chip: [2]*note{usual[0], nil}, want: "the chip does not name one", fails: true},
		{name: "a note about another volume", index: []any{nil}, chip: [2]*note{usual[0], {6, 7, other, true}}, want: "the chip does not name one", fails: true},
		{name: "no note about the last unmount", index: []any{nil}, chip: [2]*note{nil, usual[1]}, want: "does not say which index the last unmount has written", fails: true},
		{name: "an older note than the last unmount", index: []any{nil}, chip: [2]*note{{5, 8, uuid, true}, usual[1]}, want: "names the generation 7, and the last unmount has written 8", fails: true},
		{name: "a chip that has missed a write", index: []any{nil}, chip: [2]*note{{5, 7, uuid, true}, usual[1]}, want: "written after the last note", fails: true},
		{name: "another generation", index: []any{nil}, chip: [2]*note{usual[0], {6, 9, uuid, true}}, want: "has the generation 7, and the chip says 9", fails: true},
		{name: "an index of another volume", index: []any{nil}, data: []any{nil, index(other, "b", 7, "good"), nil}, chip: usual, want: "belongs to the volume", fails: true},
		{name: "no index there", index: []any{nil}, data: []any{nil, []byte("a file"), nil}, chip: usual, want: "there is no index", fails: true},
		{name: "a file mark there", index: []any{nil}, data: []any{nil, nil}, chip: usual, want: "there is no index", fails: true},
		{name: "cut off there", index: []any{nil}, data: []any{nil, good[:400], nil}, chip: usual, want: "LTFS index", fails: true},
		{name: "no file mark there", index: []any{nil}, data: []any{nil, good, []byte("a file")}, chip: usual, want: "no file mark ends it", fails: true},
		{name: "damage there", index: []any{nil}, data: []any{nil, good[:400], unreadable}, chip: usual, want: "the one at block 6", fails: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := newCartridge("ABC1234567")
			c.blocks[0] = append([]any{vol1("T00001"), nil, label(uuid, "a"), nil}, tt.index...)
			if tt.data == nil {
				tt.data = []any{nil, good, nil}
			}
			c.blocks[1] = append([]any{vol1("T00001"), nil, label(uuid, "b"), nil, nil}, tt.data...)
			behind := len(c.blocks[1])
			c.blocks[1] = append(c.blocks[1], []byte("behind"))
			c.noEnd[0] = tt.noEnd
			c.write()
			for p, n := range tt.chip {
				if n != nil {
					c.uuid, c.index[p] = n.uuid, n.block
					c.vouch(p, n.generation)
				}
			}
			if usual := tt.chip[1]; usual == nil || usual.since {
				c.write()
			}
			i := newImage(t, c)
			if tt.silent {
				i.scsi.unknown = 0x17
			}
			i.scsi.onCommand = func(cdb []byte) {
				i.scsi.refuseWrites(t, cdb)
				i.scsi.stayBefore(t, cdb, behind)
				if cdb[0] == 0x92 && cdb[3] == 1 && binary.BigEndian.Uint64(cdb[4:]) != at {
					t.Errorf("LOCATE to block %d of the data partition", binary.BigEndian.Uint64(cdb[4:]))
				}
			}
			v, err := i.open()
			if tt.fails {
				if !errors.Is(err, tape.ErrMedia) || !strings.Contains(err.Error(), tt.want) || !strings.Contains(err.Error(), "index partition has no complete index") {
					t.Errorf("error = %v, want %q", err, tt.want)
				}
				if i.log.count("cannot take its place") != 1 {
					t.Error("the log does not say why")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			files, err := v.List(t.Context())
			if err != nil || len(files) != 1 || files[0].Path != tt.want {
				t.Errorf("files = %+v, %v, want %q", files, err, tt.want)
			}
		})
	}
}

// The power fails while an unmount overwrites the index of the index partition. The files that had counted come
// back, and the tape is recognised although its index partition no longer names the volume.
func TestPowerCutDuringTheUnmount(t *testing.T) {
	for _, tt := range []struct {
		name  string
		left  func(index []byte) []any // what the index partition has behind its label
		noEnd [2]bool
		// silent is a drive that cannot say whether the end is there. LTFS finds it out.
		silent bool
	}{
		{"in the index", func(b []byte) []any { return []any{nil, b[:len(b)/2]} }, [2]bool{true, false}, false},
		{"before the index", func([]byte) []any { return []any{nil} }, [2]bool{true, false}, false},
		{"unreadable", func([]byte) []any { return []any{unreadable} }, [2]bool{true, false}, false},
		{"both partitions without an end", func([]byte) []any { return []any{nil, unreadable} }, [2]bool{true, true}, false},
		{"unreadable, and the drive cannot tell", func([]byte) []any { return []any{nil, unreadable} }, [2]bool{true, false}, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := newRig(t)
			if tt.silent {
				r.scsi.unknown = 0x17
			}
			r.must(r.Format(t.Context(), options))
			v := r.mountTape(tape.ReadWrite)
			r.must(writeTo(t.Context(), v, "counted", "counted"))
			r.must(v.Unmount())
			before := r.loadedTape()

			v = r.mountTape(tape.ReadWrite)
			r.must(writeTo(t.Context(), v, "new", "new"))
			r.must(v.Sync())
			r.must(writeTo(t.Context(), v, "newer", "newer"))
			cut := false
			r.ltfs.on(func(what string) error {
				if what != overwriting || cut {
					return nil
				}
				cut = true
				r.cutPower()
				r.tape.set(func() {
					index := r.tape.blocks[0][5].([]byte)
					r.tape.blocks[0] = append(r.tape.blocks[0][:4:4], tt.left(index)...)
					r.tape.noEnd = tt.noEnd
					r.tape.write()
				})
				return tape.ErrDriveGone
			})
			r.want("Unmount", v.Unmount(), tape.ErrDriveGone)
			if !cut {
				t.Fatal("the unmount did not come to the index partition")
			}
			r.ltfs.called()
			r.scsi.insert(r.tape)
			r.scsi.onCommand = func(cdb []byte) {
				r.scsi.refuseWrites(t, cdb)
				r.scsi.stayAtLabel(t, cdb)
			}

			want := before
			want.Unmounted = false
			if want.End = tape.EndMissing; tt.silent {
				want.End = tape.EndUnknown
			}
			if got := r.loadedTape(); got != want {
				t.Errorf("the tape is %+v, want %+v", got, want)
			}
			_, err := r.Mount(t.Context(), tape.ReadWrite)
			r.want("Mount for writing", err, tape.ErrNoEnd)
			v = r.mountTape(tape.ReadOnly)
			if v.Info() != before.Volume {
				t.Errorf("the volume is %+v, want %+v", v.Info(), before.Volume)
			}
			r.wantPaths(v, "counted", "new", "newer")
			for _, name := range []string{"counted", "newer"} {
				if data, err := readRange(t.Context(), v, name, 0, tape.ToEnd); err != nil || string(data) != name {
					t.Errorf("%s = %q, %v", name, data, err)
				}
			}
			r.must(v.Unmount())
		})
	}
}

// LTFS ends while it overwrites the index of the index partition, and the drive keeps its power. The end of the
// data is marked then, so the plain repair of LTFS may bring the index back.
func TestKilledDuringTheUnmount(t *testing.T) {
	for _, silent := range []bool{false, true} { // whether the drive says that the end is there
		t.Run(fmt.Sprintf("silent %t", silent), func(t *testing.T) {
			r := newRig(t)
			if silent {
				r.scsi.unknown = 0x17
			}
			r.must(r.Format(t.Context(), options))
			v := r.mountTape(tape.ReadWrite)
			r.must(writeTo(t.Context(), v, "counted", "counted"))
			r.must(v.Unmount())
			before := r.loadedTape()
			if !before.Unmounted {
				t.Fatalf("the tape is %+v", before)
			}

			v = r.mountTape(tape.ReadWrite)
			r.must(writeTo(t.Context(), v, "new", "new"))
			r.ltfs.on(func(what string) error {
				if what != overwriting {
					return nil
				}
				r.tape.set(func() {
					r.tape.blocks[0] = append(r.tape.blocks[0][:4:4], nil)
					r.tape.write()
				})
				return tape.ErrProgramEnded
			})
			r.want("Unmount", v.Unmount(), tape.ErrProgramEnded)
			r.ltfs.on(nil)
			r.scsi.insert(r.tape)
			r.ltfs.called()

			want := before
			want.Unmounted = false
			if got := r.loadedTape(); got != want {
				t.Errorf("the tape is %+v, want %+v", got, want)
			}
			_, err := r.Mount(t.Context(), tape.ReadOnly)
			r.want("Mount for reading", err, tape.ErrNeedsRepair)
			r.want("Format", r.Format(t.Context(), options), tape.ErrNotBlank)
			r.wantCalls()

			v, err = r.Mount(t.Context(), tape.ReadWrite)
			r.must(err)
			r.wantCalls("mount", "repair", "mount")
			if v.Info() != before.Volume {
				t.Errorf("the volume is %+v, want %+v", v.Info(), before.Volume)
			}
			r.wantPaths(v, "counted", "new")
			r.must(writeTo(t.Context(), v, "newer", "newer"))
			r.must(v.Unmount())
			r.scsi.insert(r.tape)
			if got := r.loadedTape(); got != before {
				t.Errorf("the tape is %+v after the repair, want %+v", got, before)
			}
		})
	}
}

// What is made of a tape whose index partition ends behind its label, while the end of the data is not missing. Only
// what the chip and the data partition prove makes it a volume, and it is no foreign data while that leaves a
// doubt.
func TestLostIndex(t *testing.T) {
	const uuid, other = "83850c7f-3fc3-4e41-9977-049beee964d4", "00000000-3fc3-4e41-9977-049beee964d4"
	index := func(uuid string, generation uint64) []byte {
		return indexOf(uuid, "Vol", "b", 7, generation, &content{})
	}
	type note struct {
		generation uint64
		uuid       string
	}
	usual := [2]*note{{6, uuid}, {7, uuid}}
	used := []any{[]byte("a file"), nil, index(uuid, 7), nil} // behind the first index
	const at = 9                                              // where its index is

	for _, tt := range []struct {
		name   string
		behind []any
		chip   [2]*note
		same   bool // the chip says that nothing was written since
		change func(*rig)
		is     tape.Content
		why    string // a part of the log
	}{
		{name: "lost in an unmount", behind: used, chip: usual, is: tape.ContentVolume},
		{name: "no change that the chip has noticed", behind: used, chip: [2]*note{{7, uuid}, {7, uuid}}, same: true, is: tape.ContentVolume},
		{name: "lost before its file mark", behind: used, chip: usual, is: tape.ContentVolume,
			change: func(r *rig) { r.tape.blocks[0] = r.tape.blocks[0][:4] }},

		{name: "the chip has missed a write", behind: used, chip: [2]*note{{7, uuid}, {7, uuid}}, is: tape.ContentUnknown, why: "the tape was written after the last note"},
		{name: "an older note than the last unmount", behind: used, chip: [2]*note{{8, uuid}, {7, uuid}}, is: tape.ContentUnknown, why: "the last unmount has written 8"},
		{name: "nothing in the chip", behind: used, is: tape.ContentUnknown, why: "the chip does not name one of this volume"},
		{name: "a chip that cannot be read", behind: used, chip: usual, is: tape.ContentUnknown, why: "cannot take its place",
			change: func(r *rig) { r.scsi.refuse[0x8C] = sense{key: 3, code: 0x1112} }},
		{name: "another generation than in the chip", behind: used, chip: [2]*note{{6, uuid}, {9, uuid}}, is: tape.ContentUnknown, why: "has the generation 7, and the chip says 9"},
		{name: "an index of another volume", behind: []any{[]byte("a file"), nil, index(other, 7), nil}, chip: usual, is: tape.ContentUnknown, why: "belongs to the volume"},
		{name: "a file in place of the index", behind: []any{[]byte("a file"), nil, []byte("a file"), nil}, chip: usual, is: tape.ContentUnknown, why: "cannot take its place"},
		{name: "an unreadable index", behind: []any{[]byte("a file"), nil, unreadable, nil}, chip: usual, is: tape.ContentUnknown, why: "cannot take its place"},
		{name: "a data partition that is unreadable", behind: []any{unreadable}, is: tape.ContentUnknown, why: "cannot take its place"},

		{name: "other data behind the label, and the drive cannot tell about the end", behind: used, is: tape.ContentOther, change: func(r *rig) {
			r.scsi.unknown = 0x17
			r.tape.blocks[0] = append(r.tape.blocks[0], []byte("a file"))
		}},
		{name: "lost in an unmount, and the drive cannot tell about the end", behind: used, chip: usual, is: tape.ContentVolume,
			change: func(r *rig) { r.scsi.unknown = 0x17 }},
		{name: "nothing in the chip, and the drive cannot tell about the end", behind: used, is: tape.ContentUnknown, why: "cannot take its place",
			change: func(r *rig) { r.scsi.unknown = 0x17 }},

		// mkltfs has written the data partition, and the chip still knows the volume from before.
		{name: "a format that was cut off", chip: [2]*note{{20, other}, {1, uuid}}, is: tape.ContentOther},
		{name: "a format that was cut off on a new tape", chip: [2]*note{nil, {1, uuid}}, is: tape.ContentOther},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := newRig(t)
			c := r.tape
			c.blocks[0] = []any{vol1("T00001"), nil, label(uuid, "a"), nil, nil}
			c.blocks[1] = append([]any{vol1("T00001"), nil, label(uuid, "b"), nil, nil, index(uuid, 1), nil}, tt.behind...)
			c.write()
			for p, n := range tt.chip {
				if n != nil {
					c.uuid, c.index[p] = n.uuid, [2]int{5, at}[p]
					c.vouch(p, n.generation)
				}
			}
			if !tt.same {
				c.write()
			}
			if tt.change != nil {
				tt.change(r)
			}
			r.scsi.onCommand = func(cdb []byte) { r.scsi.refuseWrites(t, cdb) }
			got := r.loadedTape()
			want := tape.VolumeInfo{}
			if tt.is == tape.ContentVolume {
				want = tape.VolumeInfo{UUID: uuid, Name: "Vol", Barcode: "T00001L5"}
			}
			end := tape.EndMarked
			if r.scsi.unknown != 0 {
				end = tape.EndUnknown
			}
			if got.Content != tt.is || got.Volume != want || got.End != end || got.Unmounted {
				t.Errorf("the tape is %+v, want %s with %+v, not unmounted", got, tt.is, want)
			}
			if r.lines.count(tt.why) == 0 {
				t.Errorf("the log does not say %q", tt.why)
			}
			if r.Format(t.Context(), options) == nil {
				t.Error("the tape was formatted")
			}
			r.wantCalls()
		})
	}
}

// An ordinary tape is identified at its beginning: with one LOCATE and the six blocks up to the index, and with
// nothing from the data partition but its attributes.
func TestCostOfAnOrdinaryTape(t *testing.T) {
	r := newRig(t)
	r.must(r.Format(t.Context(), options))
	locates, reads := 0, 0
	r.scsi.onCommand = func(cdb []byte) {
		switch cdb[0] {
		case 0x92:
			if locates++; cdb[3] != 0 {
				t.Errorf("LOCATE in partition %d", cdb[3])
			}
		case 0x08:
			reads++
		}
	}
	r.scsi.insert(r.tape)
	if got := r.loadedTape(); got.Content != tape.ContentVolume || !got.Unmounted {
		t.Errorf("the tape is %+v", got)
	}
	if locates != 1 || reads != 6 {
		t.Errorf("%d LOCATEs and %d reads, want 1 and 6", locates, reads)
	}
}

// Without a usable note in the chip, a tape that has lost its index stays unknown, and the error says why.
func TestNoIndexAtAll(t *testing.T) {
	r := without(t, 0)
	r.tape.set(func() {
		r.tape.blocks[0][5] = unreadable
		r.tape.write()
	})
	r.scsi.insert(r.tape)
	if got := r.loadedTape(); got.Content != tape.ContentUnknown || got.End != tape.EndMissing || got.Volume != (tape.VolumeInfo{}) || got.LabelUUID == "" {
		t.Errorf("the tape is %+v", got)
	}
	_, err := r.Mount(t.Context(), tape.ReadOnly)
	r.want("Mount", err, tape.ErrMedia)
	if err == nil || !strings.Contains(err.Error(), "the tape was written after the last note in the chip") {
		t.Errorf("the error does not say why: %v", err)
	}
	r.wantCalls()
}

// A tape without an end of data that has the label of a volume and no index that can be trusted cannot be read, and
// the error says why. It is no foreign data, and only its label says which tape it is. Nothing is read behind the
// index that the chip names, and nothing twice.
func TestOnlyTheLabel(t *testing.T) {
	const uuid, other = "83850c7f-3fc3-4e41-9977-049beee964d4", "00000000-3fc3-4e41-9977-049beee964d4"
	index := func(uuid string, generation uint64) []byte {
		return indexOf(uuid, "Vol", "b", 7, generation, &content{})
	}
	begins := []any{vol1("T00001"), nil, label(uuid, "a"), nil}
	for _, tt := range []struct {
		name   string
		first  []any // the index partition
		noEnd  [2]bool
		noted  uint64 // the generation that the chip has for the index of the data partition, or 0
		reads  int    // blocks of the data partition
		is     tape.Content
		label  string
		reason string
	}{
		{"nothing in the chip", append(begins[:4:4], nil), [2]bool{true, false}, 0, 0, tape.ContentUnknown, uuid, "the chip does not name one"},
		{"no end on the data partition", append(begins[:4:4], nil), [2]bool{false, true}, 0, 0, tape.ContentUnknown, uuid, "the chip does not name one"},
		{"another generation than in the chip", append(begins[:4:4], nil), [2]bool{true, false}, 9, 1, tape.ContentUnknown, uuid, "has the generation 7, and the chip says 9"},
		{"half an index", append(begins[:4:4], nil, index(uuid, 7)[:40]), [2]bool{true, false}, 0, 0, tape.ContentUnknown, uuid, "the chip does not name one"},
		{"an index of another volume", append(begins[:4:4], nil, index(other, 7)), [2]bool{true, false}, 0, 0, tape.ContentUnknown, uuid, "the chip does not name one"},
		{"an index that the chip proves", append(begins[:4:4], nil), [2]bool{true, false}, 7, 1, tape.ContentVolume, "", ""},
		{"a format that was cut off before the label", begins[:2], [2]bool{true, false}, 0, 0, tape.ContentOther, "", ""},
		{"data of another program", []any{[]byte("holiday.tar")}, [2]bool{true, false}, 0, 0, tape.ContentOther, "", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := newRig(t)
			c := r.tape
			c.blocks[0] = tt.first
			c.blocks[1] = []any{vol1("T00001"), nil, label(uuid, "b"), nil, nil, index(uuid, 1), nil, []byte("a file"), nil, index(uuid, 7), nil}
			c.noEnd = tt.noEnd
			c.write()
			if tt.noted != 0 {
				c.uuid, c.index = uuid, [2]int{5, 9}
				c.vouch(0, tt.noted-1)
				c.vouch(1, tt.noted)
				c.write()
			}
			reads, data := 0, false
			r.scsi.onCommand = func(cdb []byte) {
				r.scsi.refuseWrites(t, cdb)
				r.scsi.stayAtLabel(t, cdb)
				switch {
				case cdb[0] == 0x92:
					data = cdb[3] == 1
				case cdb[0] == 0x08 && data:
					reads++
				}
			}
			got := r.loadedTape()
			if got.Content != tt.is || got.End != tape.EndMissing || got.LabelUUID != tt.label || got.Unmounted || (got.Volume.UUID != "") != (tt.is == tape.ContentVolume) {
				t.Errorf("the tape is %+v, want %s with the label %q", got, tt.is, tt.label)
			}
			if reads != tt.reads {
				t.Errorf("%d blocks of the data partition were read, want %d", reads, tt.reads)
			}
			_, err := r.Mount(t.Context(), tape.ReadWrite)
			r.want("Mount for writing", err, tape.ErrNoEnd)
			if r.Format(t.Context(), options) == nil {
				t.Error("the tape was formatted")
			}
			if tt.label != "" {
				for _, mode := range []tape.MountMode{tape.ReadOnly, tape.ReadNoEnd} {
					_, err = r.Mount(t.Context(), mode)
					if !errors.Is(err, tape.ErrMedia) || !strings.Contains(err.Error(), tt.reason) {
						t.Errorf("Mount for reading = %v, want %q", err, tt.reason)
					}
				}
				if r.lines.count(tt.reason) == 0 {
					t.Errorf("the log does not say %q", tt.reason)
				}
				r.want("WriteChip", r.WriteChip(t.Context(), got.Cartridge, "text"), tape.ErrNoEnd)
			}
			r.wantCalls()
		})
	}
}

// far returns a tape with files of one block at these places, each with its number as the content.
func far(t *testing.T, places ...int) *image {
	t.Helper()
	c := newCartridge("ABC1234567")
	c.format("Vol", "T00001")
	now := &content{files: map[string]*stored{}, next: 99}
	filler := []byte("filler")
	for _, at := range places {
		for len(c.blocks[1]) < at {
			c.blocks[1] = append(c.blocks[1], filler)
		}
		data := []byte(fmt.Sprint(at))
		c.blocks[1] = append(c.blocks[1], data)
		now.files[fmt.Sprint(at)] = &stored{data: data, block: int64(at), placed: true}
	}
	c.putIndex(0, now)
	return newImage(t, c)
}

// read reads the file at a place.
func (i *image) read(v tape.Volume, at int) error {
	i.t.Helper()
	data, err := readRange(i.t.Context(), v, fmt.Sprint(at), 0, tape.ToEnd)
	if err == nil && string(data) != fmt.Sprint(at) {
		i.t.Errorf("file %d has %q", at, data)
	}
	return err
}

// wantLocated checks where the tape was sent since the last call.
func (i *image) wantLocated(what string, blocks ...uint64) {
	i.t.Helper()
	var got []uint64
	for _, l := range i.located {
		got = append(got, l.Block)
	}
	if !slices.Equal(got, blocks) {
		i.t.Errorf("%s: LOCATE to %d, want %d", what, got, blocks)
	}
	i.located = nil
}

func TestShortWaysAreRead(t *testing.T) {
	i := far(t, 10, 11, 11+readOver, 13+2*readOver, 20+2*readOver)
	// A file mark, as around an index of an earlier sync.
	i.tape.blocks[1][50] = nil
	v := i.mustOpen()
	for _, step := range []struct {
		at      int
		located []uint64
	}{
		{10, []uint64{10}},
		{11, nil},
		{11 + readOver, nil},
		{13 + 2*readOver, []uint64{13 + 2*readOver}}, // one block too far
		{20 + 2*readOver, nil},
		{10, []uint64{10}}, // back
	} {
		if err := i.read(v, step.at); err != nil {
			t.Error(err)
		}
		i.wantLocated(fmt.Sprint("file ", step.at), step.located...)
	}
}

// A block that the drive does not find is tried once by reading towards it.
func TestLocateThatFails(t *testing.T) {
	const near, next, beyond = 2000, 4000, 4000 + readToward + 10
	for _, tt := range []struct {
		name    string
		lost    int // LOCATE does not find this block
		broken  int // this block cannot be read, or 0
		located []uint64
		fails   bool
	}{
		{"reading gets there", near, 0, []uint64{near, 10}, false},
		{"reading does not get there", near, 1000, []uint64{near, 10}, true},
		{"the way is too long", beyond, 0, []uint64{beyond}, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			i := far(t, 10, near, next, beyond)
			if tt.broken > 0 {
				i.tape.blocks[1][tt.broken] = unreadable
			}
			v := i.mustOpen()
			i.scsi.onCommand = func(cdb []byte) {
				i.scsi.set(func() {
					delete(i.scsi.refuse, 0x92)
					if cdb[0] == 0x92 && binary.BigEndian.Uint64(cdb[4:]) == uint64(tt.lost) {
						i.scsi.refuse[0x92] = unreadable
					}
				})
			}
			before, after := 10, next
			if tt.lost == beyond {
				before, after = next, near
			}
			if err := i.read(v, before); err != nil {
				t.Fatal(err)
			}
			i.located = nil
			err := i.read(v, tt.lost)
			if errors.Is(err, tape.ErrMedia) != tt.fails || !tt.fails && err != nil {
				t.Errorf("error = %v, want ErrMedia: %t", err, tt.fails)
			}
			i.wantLocated("the file", tt.located...)
			if err := i.read(v, after); err != nil {
				t.Errorf("the next file: %v", err)
			}
		})
	}
}

// What comes before a damaged block can be used, and the reader does not go on behind it.
func TestDamagedBlockWithoutLTFS(t *testing.T) {
	r := newRig(t)
	r.must(r.Format(t.Context(), options))
	v := r.mountTape(tape.ReadWrite)
	r.must(writeTo(t.Context(), v, "file", strings.Repeat("x", 6*tapeBlock)))
	r.must(v.Unmount())
	f, err := r.mountedFile("file")
	r.must(err)
	r.tape.set(func() { r.tape.noEnd[1], r.tape.blocks[1][f.Position.Block+3] = true, unreadable })
	r.scsi.insert(r.tape)
	v = r.mountTape(tape.ReadOnly)
	file, err := v.Open(t.Context(), "file", 0, tape.ToEnd)
	r.must(err)
	data, err := io.ReadAll(file)
	r.want("read", err, tape.ErrMedia)
	if len(data) != 3*tapeBlock {
		t.Errorf("%d bytes were read, want %d", len(data), 3*tapeBlock)
	}
	if n, err := file.Read(make([]byte, 10)); n != 0 || !errors.Is(err, tape.ErrMedia) {
		t.Errorf("another Read: %d, %v", n, err)
	}
	r.must(file.Close())
	if _, err := readRange(t.Context(), v, "file", 4*tapeBlock, tape.ToEnd); err != nil {
		t.Errorf("the rest: %v", err)
	}
	r.must(v.Unmount())
}

// mountedFile returns a file as a mount shows it.
func (r *rig) mountedFile(name string) (tape.File, error) {
	v := r.mountTape(tape.ReadOnly)
	f, err := v.Stat(name)
	return f, errors.Join(err, v.Unmount())
}

// A command that takes long is no lost drive, and nobody has to wait for it.
func TestSlowDriveWithoutLTFS(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.must(r.Format(t.Context(), options))
		v := r.mountTape(tape.ReadWrite)
		r.must(writeTo(t.Context(), v, "file", "content"))
		r.must(v.Unmount())
		r.loseEnd()
		v = r.mountTape(tape.ReadOnly)
		guard := r.scsi.onCommand
		r.scsi.set(func() {
			r.scsi.onCommand = func(cdb []byte) {
				guard(cdb)
				switch cdb[0] {
				case 0x92:
					time.Sleep(time.Minute)
				case 0x08:
					time.Sleep(4 * time.Minute)
				}
			}
		})
		begun := time.Now()
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		_, err := readRange(ctx, v, "file", 0, tape.ToEnd)
		r.want("read", err, context.DeadlineExceeded)
		if took := time.Since(begun); took != 10*time.Second {
			t.Errorf("the end of the context was noticed after %v", took)
		}
		if st := r.status(); st.State != tape.StateLoaded || time.Since(begun) != 10*time.Second {
			t.Errorf("Status = %+v after %v", st, time.Since(begun))
		}
		if data, err := readRange(t.Context(), v, "file", 0, tape.ToEnd); err != nil || string(data) != "content" {
			t.Errorf("read after that: %q, %v", data, err)
		}
		if took := time.Since(begun); took < 5*time.Minute {
			t.Errorf("all of it took only %v", took)
		}
		r.must(v.Unmount())
	})
}

// After a reset or another tape, no block is read any more, because nobody knows which one it would be.
func TestDriveLostWithoutLTFS(t *testing.T) {
	for _, tt := range []struct {
		name string
		lose func(e *emulator)
		back func(e *emulator)
		want error
	}{
		{"switched off", func(e *emulator) { e.gone = true }, func(e *emulator) { e.gone = false }, tape.ErrDriveGone},
		{"switched off and on", func(e *emulator) { e.news = []sense{resetNews} }, func(*emulator) {}, tape.ErrDriveGone},
		{"another tape", func(e *emulator) { e.news = []sense{mediumChange} }, func(*emulator) {}, tape.ErrDriveGone},
		{"tape taken out", func(e *emulator) { e.state = noTape }, func(e *emulator) { e.state = sense{} }, tape.ErrNoTape},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := newRig(t)
			r.must(r.Format(t.Context(), options))
			v := r.mountTape(tape.ReadWrite)
			for _, name := range []string{"1", "2", "3"} {
				r.must(writeTo(t.Context(), v, name, name))
			}
			r.must(v.Unmount())
			r.loseEnd()
			v = r.mountTape(tape.ReadOnly)
			if _, err := readRange(t.Context(), v, "1", 0, tape.ToEnd); err != nil {
				t.Fatal(err)
			}
			r.scsi.set(func() { tt.lose(r.scsi) })
			// The way to it is short, so the first command is a READ.
			_, err := readRange(t.Context(), v, "3", 0, tape.ToEnd)
			r.want("read", err, tt.want)
			r.scsi.set(func() { tt.back(r.scsi) })
			_, err = v.Open(t.Context(), "2", 0, tape.ToEnd)
			r.want("Open after that", err, tt.want)
			_, err = v.List(t.Context())
			r.want("List after that", err, tt.want)
			if tt.want == tape.ErrDriveGone {
				_, err = r.Status(t.Context())
				r.want("Status", err, tape.ErrDriveGone)
				r.want("Unmount", v.Unmount(), tape.ErrDriveGone)
			} else {
				r.must(v.Unmount())
			}
			v = r.mountTape(tape.ReadOnly)
			r.wantPaths(v, "1", "2", "3")
			r.must(v.Unmount())
		})
	}
}
