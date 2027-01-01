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
