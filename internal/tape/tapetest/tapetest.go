// Package tapetest checks an implementation of tape.Drive and tape.Volume
// against the contract in package tape. The simulated drive passes it in the
// gating suite; a real one must pass it in the vtl and hw tiers:
//
//	func TestConformance(t *testing.T) {
//		tapetest.Run(t, func(t *testing.T) tapetest.Bench { … })
//	}
//
// It allows what the contract leaves open, such as what is left of changes that
// were not synced. Stricter expectations belong in the tests of the
// implementation.
package tapetest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// Bench is a drive with a blank tape that the drive can write, loaded or still
// being loaded. The suite writes a few megabytes to it at most, except for
// FillTape, and leaves it unmounted unless it fails.
type Bench struct {
	Drive tape.Drive

	// CutPower interrupts the drive at once and brings it back with the tape
	// inside. It must return only when the drive answers again. If it is nil, the
	// tests of power cuts are skipped.
	CutPower func(t *testing.T)

	// LoseEnd is CutPower while a volume is mounted for writing, and leaves the tape without an end of data.
	// If it is nil, only the test of such a tape is skipped.
	LoseEnd func(t *testing.T)

	// FillTape allows to write the whole tape, which takes hours on a real one.
	FillTape bool
}

// Run checks the implementation. newBench is called once for each subtest; on a
// real drive it erases the same tape again.
func Run(t *testing.T, newBench func(t *testing.T) Bench) {
	for _, tt := range []struct {
		name string
		test func(t *testing.T, b Bench)
	}{
		{"blank tape", testBlankTape},
		{"format and erase", testFormatAndErase},
		{"load and eject", testLoadAndEject},
		{"one operation at a time", testBusyDrive},
		{"write and read back", testWriteAndReadBack},
		{"read a range", testReadRange},
		{"paths", testPaths},
		{"no overwriting", testNoOverwriting},
		{"one file at a time", testOneFileAtATime},
		{"abort", testAbort},
		{"cancel", testCancel},
		{"remove and replace", testRemoveAndReplace},
		{"rename", testRename},
		{"append after remount", testAppendAfterRemount},
		{"read-only", testReadOnly},
		{"unmounted volume", testUnmounted},
		{"label", testLabel},
		{"status while writing", testStatusWhileWriting},
		{"power cut", testPowerCut},
		{"power cut while writing a file", testPowerCutInFile},
		{"no end of data", testNoEnd},
		{"full tape", testFullTape},
	} {
		t.Run(tt.name, func(t *testing.T) {
			b := newBench(t)
			if err := b.Drive.Load(t.Context()); err != nil {
				t.Fatalf("load the tape: %v", err)
			}
			tt.test(t, b)
		})
	}
}

var names = tape.FormatOptions{Name: "Retro Games Vol. 1", Barcode: "T00007L5"}

func testBlankTape(t *testing.T, b Bench) {
	info := b.Drive.Info()
	if info.Serial == "" || info.Generation == 0 {
		t.Errorf("Info = %+v, want a serial number and a generation", info)
	}
	loaded := loadedTape(t, b.Drive)
	if loaded.Content != tape.ContentBlank || loaded.Volume != (tape.VolumeInfo{}) || loaded.WriteProtected {
		t.Errorf("tape = %+v, want a blank one that can be written", loaded)
	}
	if loaded.End == tape.EndMissing {
		t.Error("the end of the data is missing on a blank tape")
	}
	if !info.Generation.Writes(loaded.Generation) {
		t.Errorf("tape of %s in a drive of %s, want one that it can write", loaded.Generation, info.Generation)
	}
	for _, mode := range []tape.MountMode{tape.ReadOnly, tape.ReadWrite} {
		if _, err := b.Drive.Mount(t.Context(), mode); !errors.Is(err, tape.ErrNoVolume) {
			t.Errorf("Mount a blank tape: %v, want ErrNoVolume", err)
		}
	}
}

func testFormatAndErase(t *testing.T, b Bench) {
	d := b.Drive
	for _, bad := range []tape.FormatOptions{{}, {Name: "x"}, {Name: "x", Barcode: "T007"}, {Name: "a\nb", Barcode: "T00007L5"}, {Name: "a/b", Barcode: "T00007L5"}} {
		if err := d.Format(t.Context(), bad); err == nil {
			t.Fatalf("Format(%+v) succeeded", bad)
		}
	}
	if loaded := loadedTape(t, d); loaded.Content != tape.ContentBlank {
		t.Fatalf("tape = %+v after refused names, want it blank", loaded)
	}
	format(t, d)
	first := loadedTape(t, d)
	if first.Content != tape.ContentVolume || first.Volume.UUID == "" || first.Volume.Name != names.Name || first.Volume.Barcode != names.Barcode {
		t.Errorf("tape after Format = %+v", first)
	}
	if first.Label != names.Name {
		t.Errorf("label after Format = %q, want the volume name", first.Label)
	}
	if err := d.Format(t.Context(), names); !errors.Is(err, tape.ErrNotBlank) {
		t.Errorf("Format again: %v, want ErrNotBlank", err)
	}

	v := mount(t, d, tape.ReadWrite)
	if v.Info() != first.Volume {
		t.Errorf("mounted volume = %+v, want %+v", v.Info(), first.Volume)
	}
	if files := list(t, v); len(files) != 0 {
		t.Errorf("files on a new volume = %v", files)
	}
	write(t, v, "keep", content(1, 1000))
	unmount(t, v)

	if err := d.Erase(t.Context(), "not-"+first.Cartridge); !errors.Is(err, tape.ErrWrongTape) {
		t.Errorf("Erase another cartridge: %v, want ErrWrongTape", err)
	}
	v = mount(t, d, tape.ReadOnly)
	check(t, v, map[string][]byte{"keep": content(1, 1000)})
	unmount(t, v)

	if err := d.Erase(t.Context(), first.Cartridge); err != nil {
		t.Fatalf("Erase: %v", err)
	}
	if loaded := loadedTape(t, d); loaded.Content != tape.ContentBlank || loaded.Cartridge != first.Cartridge {
		t.Errorf("tape after Erase = %+v, want the same cartridge blank", loaded)
	}
	format(t, d)
	if second := loadedTape(t, d); second.Volume.UUID == first.Volume.UUID {
		t.Error("the second volume has the UUID of the first one")
	}
	v = mount(t, d, tape.ReadOnly)
	check(t, v, nil)
	unmount(t, v)
}

func testLoadAndEject(t *testing.T, b Bench) {
	d := b.Drive
	format(t, d)
	before := loadedTape(t, d)
	if err := d.Load(t.Context()); err != nil {
		t.Errorf("Load a loaded tape: %v", err)
	}
	for range 2 {
		if err := d.Eject(); err != nil {
			t.Fatalf("Eject: %v", err)
		}
		if st := status(t, d); st.State != tape.StateNoTape || st.Tape != nil {
			t.Errorf("status after Eject = %+v, want no tape", st)
		}
	}
	if _, err := d.Mount(t.Context(), tape.ReadOnly); !errors.Is(err, tape.ErrNoTape) {
		t.Errorf("Mount without a tape: %v, want ErrNoTape", err)
	}
	if err := d.Format(t.Context(), names); !errors.Is(err, tape.ErrNoTape) {
		t.Errorf("Format without a tape: %v, want ErrNoTape", err)
	}
	if err := d.Erase(t.Context(), before.Cartridge); !errors.Is(err, tape.ErrNoTape) {
		t.Errorf("Erase without a tape: %v, want ErrNoTape", err)
	}
	if err := d.Load(t.Context()); err != nil {
		t.Fatalf("Load the ejected tape: %v", err)
	}
	if after := loadedTape(t, d); after != before {
		t.Errorf("tape = %+v, want %+v as before", after, before)
	}
}

func testBusyDrive(t *testing.T, b Bench) {
	d := b.Drive
	format(t, d)
	v := mount(t, d, tape.ReadWrite)
	if _, err := d.Mount(t.Context(), tape.ReadOnly); !errors.Is(err, tape.ErrBusy) {
		t.Errorf("Mount twice: %v, want ErrBusy", err)
	}
	if err := d.Format(t.Context(), names); !errors.Is(err, tape.ErrBusy) {
		t.Errorf("Format a mounted tape: %v, want ErrBusy", err)
	}
	if err := d.Erase(t.Context(), loadedTape(t, d).Cartridge); !errors.Is(err, tape.ErrBusy) {
		t.Errorf("Erase a mounted tape: %v, want ErrBusy", err)
	}
	if err := d.Eject(); !errors.Is(err, tape.ErrBusy) {
		t.Errorf("Eject a mounted tape: %v, want ErrBusy", err)
	}
	write(t, v, "still works", content(1, 10))
	unmount(t, v)
}

func testWriteAndReadBack(t *testing.T, b Bench) {
	d := b.Drive
	format(t, d)
	v := mount(t, d, tape.ReadWrite)
	empty := usage(t, v)

	// The names sort in another order than the files are written.
	want := map[string][]byte{}
	modTime := time.Date(2019, 3, 31, 2, 30, 0, 0, time.UTC)
	var order []string
	for i, size := range []int{0, 1, 511, 512, 513, 100_000, 70_001} {
		path := fmt.Sprintf("Items/%d/file %d.bin", 9-i, size)
		want[path] = content(uint64(i), size)
		order = append(order, path)
		w, err := v.Create(t.Context(), path, modTime.Add(time.Duration(i)*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		// In pieces that match no block size.
		for part := range slices.Chunk(want[path], 33_333) {
			if n, err := w.Write(part); n != len(part) || err != nil {
				t.Fatalf("Write = %d, %v; want %d bytes", n, err, len(part))
			}
		}
		for range 2 {
			if err := w.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}
		}
		if _, err := w.Write([]byte("late")); err == nil {
			t.Error("Write after Close succeeded")
		}
		w.Abort() // no effect after Close
	}
	for range 2 { // the second one has nothing to do
		if err := v.Sync(); err != nil {
			t.Fatalf("Sync: %v", err)
		}
	}
	files := list(t, v)
	var last tape.Position
	for i, f := range files {
		if i >= len(order) || f.Path != order[i] {
			t.Fatalf("file %d is %q, want the order %q", i, f.Path, order)
		}
		if !f.ModTime.Truncate(time.Second).Equal(modTime.Add(time.Duration(i) * time.Hour)) {
			t.Errorf("%s: time = %v", f.Path, f.ModTime)
		}
		if f.Size == 0 {
			continue
		}
		if f.Position.Partition == "" || f.Position.Block <= last.Block {
			t.Errorf("%s is at %+v after %+v, want a later block", f.Path, f.Position, last)
		}
		last = f.Position
	}
	check(t, v, want)
	// A drive counts in whole megabytes, so less than one can leave Free as it was.
	if u := usage(t, v); u.Capacity <= 0 || u.Free < 0 || u.Free > empty.Free {
		t.Errorf("usage = %+v after writing, %+v before", u, empty)
	}
	unmount(t, v)

	v = mount(t, d, tape.ReadOnly)
	check(t, v, want)
	if again := list(t, v); !slices.EqualFunc(again, files, sameFile) {
		t.Errorf("files after mounting again = %+v, want %+v", again, files)
	}
	unmount(t, v)
}

func testReadRange(t *testing.T, b Bench) {
	format(t, b.Drive)
	v := mount(t, b.Drive, tape.ReadWrite)
	data := content(1, 50_000)
	write(t, v, "pack.tar", data)
	write(t, v, "after", content(2, 10))
	sync(t, v)
	for _, r := range []struct{ offset, length int64 }{
		{0, 50_000}, {0, 1}, {49_999, 1}, {12_345, 6789}, {512, 0}, {50_000, 0}, {0, 0},
		{0, tape.ToEnd}, {40_000, tape.ToEnd}, {50_000, tape.ToEnd},
	} {
		end := r.offset + r.length
		if r.length == tape.ToEnd {
			end = int64(len(data))
		}
		got, err := read(t, v, "pack.tar", r.offset, r.length)
		if err != nil || !bytes.Equal(got, data[r.offset:end]) {
			t.Errorf("bytes %d+%d: %d bytes, %v; want %d", r.offset, r.length, len(got), err, end-r.offset)
		}
	}
	for _, r := range []struct{ offset, length int64 }{{-1, 1}, {0, 50_001}, {50_001, 0}, {49_999, 2}, {50_001, tape.ToEnd}, {0, -2}} {
		if _, err := v.Open(t.Context(), "pack.tar", r.offset, r.length); err == nil {
			t.Fatalf("bytes %d+%d can be read, want an error", r.offset, r.length)
		}
	}
	if _, err := v.Open(t.Context(), "missing", 0, tape.ToEnd); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Open a missing file: %v, want fs.ErrNotExist", err)
	}
	_, digests := tape.As[tape.Digester](v)
	unmount(t, v)
	if digests { // known only here, and a real tape takes minutes to format
		t.Run("hashes", func(t *testing.T) { testDigest(t, b) })
	}
}

// testDigest is for volumes that are a tape.Digester. The tape has a volume.
func testDigest(t *testing.T, b Bench) {
	v := mount(t, b.Drive, tape.ReadWrite)
	defer unmount(t, v)
	d, ok := tape.As[tape.Digester](v)
	if !ok {
		t.Fatal("the volume is no Digester any more")
	}
	a, c := content(1, 1_200_000), content(2, 10)
	write(t, v, "a", a)
	write(t, v, "empty", nil)
	write(t, v, "c", c)
	hash := func(p []byte) tape.Digest { return tape.Digest{Size: int64(len(p)), SHA256: sha256.Sum256(p)} }
	bytesOf := func(p []byte) tape.Digest { return tape.Digest{Size: int64(len(p)), Content: p} }
	missing := tape.Digest{Err: fs.ErrNotExist}
	outside := tape.Digest{Err: errors.New("any")}
	const all = tape.ToEnd
	tests := []struct {
		r    tape.Range
		want tape.Digest
	}{
		// The files are not synced yet, and can still be on the way to the tape.
		{tape.Range{Path: "a", Length: all}, hash(a)},
		{tape.Range{Path: "empty", Length: all}, hash(nil)},
		{tape.Range{Path: "c", Length: all}, hash(c)},
		{tape.Range{Path: "c", Offset: 10, Length: all}, hash(nil)},
		// In one go.
		{tape.Range{Path: "a", Length: 1000, Content: true}, bytesOf(a[:1000])},
		{tape.Range{Path: "a", Offset: 1000, Length: 0}, hash(nil)},
		{tape.Range{Path: "a", Offset: 1000, Length: 0, Content: true}, bytesOf(nil)},
		{tape.Range{Path: "a", Offset: 1000, Length: 1_100_000}, hash(a[1000:1_101_000])},
		{tape.Range{Path: "a", Offset: 1_101_000, Length: 7, Content: true}, bytesOf(a[1_101_000:1_101_007])},
		{tape.Range{Path: "a", Offset: 1_101_007, Length: all}, hash(a[1_101_007:])},
		// Back again, and what is not there.
		{tape.Range{Path: "a", Offset: 5, Length: tape.MostContent, Content: true}, bytesOf(a[5 : 5+tape.MostContent])},
		{tape.Range{Path: "missing", Length: all}, missing},
		{tape.Range{Path: "missing", Length: 5}, missing},
		{tape.Range{Path: "missing"}, missing},
		{tape.Range{Path: "", Length: all}, missing},
		{tape.Range{Path: "\xff", Length: all}, missing},
		{tape.Range{Path: "c", Offset: -1, Length: 2}, outside},
		{tape.Range{Path: "c", Offset: 11, Length: all}, outside},
		{tape.Range{Path: "c", Length: -2}, outside},
		{tape.Range{Path: "c", Offset: 1, Length: math.MaxInt64}, outside},
		{tape.Range{Path: "a", Length: tape.MostContent + 1, Content: true}, outside},
		{tape.Range{Path: "c", Offset: 8, Length: 3}, outside},
		{tape.Range{Path: "c", Length: all}, hash(c)},
	}
	for _, again := range []bool{false, true} {
		if again {
			unmount(t, v)
			v = mount(t, b.Drive, tape.ReadOnly)
			d, _ = tape.As[tape.Digester](v)
		}
		ranges := make([]tape.Range, len(tests))
		for i, tt := range tests {
			ranges[i] = tt.r
		}
		n := 0
		err := d.Digest(t.Context(), ranges, func(int64) {}, func(r tape.Range, got tape.Digest) error {
			tt := tests[n]
			n++
			if r != tt.r {
				t.Fatalf("answer %d is for %+v, want %+v", n, r, tt.r)
			}
			switch {
			case tt.want.Err == nil && got.Err == nil && got.Size == tt.want.Size && got.SHA256 == tt.want.SHA256 && bytes.Equal(got.Content, tt.want.Content):
			case tt.want.Err != nil && got.Err != nil && (tt.want.Err != fs.ErrNotExist || errors.Is(got.Err, fs.ErrNotExist)):
			default:
				t.Errorf("%+v: %d bytes with the hash %x, %d of them here, %v. Want %d and %x, %v", r, got.Size, got.SHA256, len(got.Content), got.Err, tt.want.Size, tt.want.SHA256, tt.want.Err)
			}
			if _, err := v.Open(t.Context(), "c", 0, 1); !errors.Is(err, tape.ErrBusy) {
				t.Errorf("Open meanwhile: %v, want ErrBusy", err)
			}
			if _, err := v.Stat("c"); err != nil {
				t.Errorf("Stat meanwhile: %v", err)
			}
			return nil
		})
		if err != nil || n != len(tests) {
			t.Errorf("%d answers for %d ranges, %v", n, len(tests), err)
		}
	}
	whole := []tape.Range{{Path: "a", Length: all}, {Path: "c", Length: all}}
	mine := errors.New("mine")
	if err := d.Digest(t.Context(), whole, nil, func(tape.Range, tape.Digest) error { return mine }); err != mine {
		t.Errorf("the error of done became %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if err := d.Digest(ctx, whole, nil, func(tape.Range, tape.Digest) error { cancel(); return nil }); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled meanwhile: %v, want context.Canceled", err)
	}
	never := func(r tape.Range, _ tape.Digest) error { t.Errorf("there is an answer for %+v", r); return nil }
	if err := d.Digest(ctx, whole, nil, never); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled before: %v, want context.Canceled", err)
	}
	if err := d.Digest(t.Context(), nil, nil, never); err != nil {
		t.Errorf("without ranges: %v", err)
	}
	if got, err := read(t, v, "a", 0, all); err != nil || !bytes.Equal(got, a) { // it is free again
		t.Errorf("Open afterwards: %d bytes, %v", len(got), err)
	}
	unmount(t, v)
	if err := d.Digest(t.Context(), whole, nil, never); !errors.Is(err, tape.ErrUnmounted) {
		t.Errorf("after Unmount: %v, want ErrUnmounted", err)
	}
}

func testPaths(t *testing.T, b Bench) {
	format(t, b.Drive)
	v := mount(t, b.Drive, tape.ReadWrite)
	want := map[string][]byte{}
	for i, path := range []string{
		"_tapeshelf/README.txt",
		"a/b/c/d/e/f",
		" leading space", "trailing dot.", "quote\"s & <tags>", "100%41", "back\\slash:colon",
		"Case", "case",
		"caf\u00e9", "cafe\u0301", // composed and decomposed
		"zażółć/写真/📼",
		strings.Repeat("x", 255),
		strings.Repeat(strings.Repeat("d", 99)+"/", 12) + "deep",
	} {
		data := content(uint64(i), 100+i)
		w, err := v.Create(t.Context(), path, time.Time{})
		if errors.Is(err, tape.ErrInvalidPath) {
			t.Logf("this implementation refuses %q", path)
			continue
		}
		if err != nil {
			t.Fatalf("Create(%q): %v", path, err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatalf("Close(%q): %v", path, err)
		}
		want[path] = data
	}
	if len(want) < 4 {
		t.Errorf("only %d paths are possible", len(want))
	}
	for _, path := range []string{"", ".", "/", "/a", "a/", "a//b", "../a", "a/../b", "./a", "\xff", "a\nb", "a\x00", strings.Repeat("x", 256)} {
		if _, err := v.Create(t.Context(), path, time.Time{}); !errors.Is(err, tape.ErrInvalidPath) {
			t.Fatalf("Create(%q): %v, want ErrInvalidPath", path, err)
		}
	}
	unmount(t, v)
	v = mount(t, b.Drive, tape.ReadOnly)
	check(t, v, want)
	unmount(t, v)
}

func testNoOverwriting(t *testing.T, b Bench) {
	format(t, b.Drive)
	v := mount(t, b.Drive, tape.ReadWrite)
	data := content(1, 1000)
	write(t, v, "folder/file", data)
	for range 2 { // before and after Sync
		for _, path := range []string{"folder/file", "folder", "folder/file/below"} {
			if _, err := v.Create(t.Context(), path, time.Time{}); !errors.Is(err, fs.ErrExist) {
				t.Fatalf("Create(%q): %v, want fs.ErrExist", path, err)
			}
		}
		sync(t, v)
	}
	check(t, v, map[string][]byte{"folder/file": data})
	unmount(t, v)
}

func testOneFileAtATime(t *testing.T, b Bench) {
	format(t, b.Drive)
	v := mount(t, b.Drive, tape.ReadWrite)
	first, second := content(1, 2000), content(2, 1000)
	write(t, v, "first", first)

	w, err := v.Create(t.Context(), "second", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(second[:500]); err != nil {
		t.Fatal(err)
	}
	busy := func(what string) {
		t.Helper()
		if _, err := v.Create(t.Context(), "third", time.Time{}); !errors.Is(err, tape.ErrBusy) {
			t.Fatalf("Create while %s: %v, want ErrBusy", what, err)
		}
		if _, err := v.Open(t.Context(), "first", 0, tape.ToEnd); !errors.Is(err, tape.ErrBusy) {
			t.Fatalf("Open while %s: %v, want ErrBusy", what, err)
		}
		for name, call := range map[string]func() error{
			"Remove": func() error { return v.Remove("first") }, "Sync": v.Sync, "Unmount": v.Unmount,
			"SetLabel": func() error { return v.SetLabel("x") }, "Rename": func() error { return v.Rename("first", "x") },
		} {
			if err := call(); !errors.Is(err, tape.ErrBusy) {
				t.Fatalf("%s while %s: %v, want ErrBusy", name, what, err)
			}
		}
		usage(t, v)
		// The open file is not there yet, and the other one still is.
		if files := list(t, v); len(files) == 0 || files[0].Path != "first" || files[0].Size != 2000 {
			t.Errorf("files while %s = %+v", what, files)
		}
	}
	busy("writing")
	if _, err := v.Stat("second"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Stat a file that is being written: %v, want fs.ErrNotExist", err)
	}
	if _, err := w.Write(second[500:]); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	r, err := v.Open(t.Context(), "second", 0, tape.ToEnd)
	if err != nil {
		t.Fatal(err)
	}
	busy("reading")
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	check(t, v, map[string][]byte{"first": first, "second": second})
	unmount(t, v)
}

func testAbort(t *testing.T, b Bench) {
	format(t, b.Drive)
	v := mount(t, b.Drive, tape.ReadWrite)
	write(t, v, "before", content(1, 1000))
	sync(t, v)
	free := usage(t, v).Free
	w, err := v.Create(t.Context(), "file", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(content(2, 60_000)); err != nil {
		t.Fatal(err)
	}
	w.Abort()
	w.Abort()
	if err := w.Close(); err == nil {
		t.Error("Close after Abort succeeded")
	}
	if _, err := w.Write([]byte("x")); err == nil {
		t.Error("Write after Abort succeeded")
	}
	check(t, v, map[string][]byte{"before": content(1, 1000)})
	// The path is free again, but the space is not.
	write(t, v, "file", content(3, 500))
	if got := usage(t, v).Free; got > free {
		t.Errorf("free space grew from %d to %d", free, got)
	}
	unmount(t, v)
	v = mount(t, b.Drive, tape.ReadOnly)
	check(t, v, map[string][]byte{"before": content(1, 1000), "file": content(3, 500)})
	unmount(t, v)

	// The tape can be used again also when nothing but the aborted file was written.
	v = mount(t, b.Drive, tape.ReadWrite)
	if w, err = v.Create(t.Context(), "last", time.Time{}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(content(4, 500)); err != nil {
		t.Fatal(err)
	}
	w.Abort()
	unmount(t, v)
	v = mount(t, b.Drive, tape.ReadWrite)
	write(t, v, "last", content(5, 500))
	check(t, v, map[string][]byte{"before": content(1, 1000), "file": content(3, 500), "last": content(5, 500)})
	unmount(t, v)
}

func testCancel(t *testing.T, b Bench) {
	d := b.Drive
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	for name, call := range map[string]func() error{
		"Status": func() error { _, err := d.Status(cancelled); return err },
		"Format": func() error { return d.Format(cancelled, names) },
		"Erase":  func() error { return d.Erase(cancelled, loadedTape(t, d).Cartridge) },
	} {
		if err := call(); !errors.Is(err, context.Canceled) {
			t.Errorf("%s: %v, want context.Canceled", name, err)
		}
	}
	// The tape may be neither blank nor hold a volume now.
	if err := d.Erase(t.Context(), loadedTape(t, d).Cartridge); err != nil {
		t.Fatalf("Erase after a cancelled Format: %v", err)
	}
	format(t, d)
	if _, err := d.Mount(cancelled, tape.ReadWrite); !errors.Is(err, context.Canceled) {
		t.Fatalf("Mount: %v, want context.Canceled", err)
	}
	v := mount(t, d, tape.ReadWrite)
	data := content(1, 70_000)
	write(t, v, "before", data)

	if _, err := v.Create(cancelled, "file", time.Time{}); !errors.Is(err, context.Canceled) {
		t.Errorf("Create: %v, want context.Canceled", err)
	}
	if _, err := v.Open(cancelled, "before", 0, tape.ToEnd); !errors.Is(err, context.Canceled) {
		t.Errorf("Open: %v, want context.Canceled", err)
	}
	if _, err := v.List(cancelled); !errors.Is(err, context.Canceled) {
		t.Errorf("List: %v, want context.Canceled", err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	w, err := v.Create(ctx, "file", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(data); err != nil {
		t.Fatal(err)
	}
	cancel()
	if _, err := w.Write(data); !errors.Is(err, context.Canceled) {
		t.Errorf("Write: %v, want context.Canceled", err)
	}
	if err := w.Close(); !errors.Is(err, context.Canceled) {
		t.Errorf("Close: %v, want context.Canceled", err)
	}

	// Close alone notices it too.
	ctx, cancel = context.WithCancel(t.Context())
	defer cancel()
	if w, err = v.Create(ctx, "file", time.Time{}); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := w.Close(); !errors.Is(err, context.Canceled) {
		t.Errorf("Close right after cancelling: %v, want context.Canceled", err)
	}

	ctx, cancel = context.WithCancel(t.Context())
	defer cancel()
	r, err := v.Open(ctx, "before", 0, tape.ToEnd)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(r, make([]byte, 1000)); err != nil {
		t.Fatal(err)
	}
	cancel()
	if _, err := io.ReadAll(r); !errors.Is(err, context.Canceled) {
		t.Errorf("Read: %v, want context.Canceled", err)
	}
	if err := r.Close(); err != nil {
		t.Errorf("close the reader: %v", err)
	}

	// The volume is as usable as before.
	write(t, v, "file", data[:10])
	unmount(t, v)
	v = mount(t, d, tape.ReadOnly)
	check(t, v, map[string][]byte{"before": data, "file": data[:10]})
	unmount(t, v)
}

func testRemoveAndReplace(t *testing.T, b Bench) {
	format(t, b.Drive)
	v := mount(t, b.Drive, tape.ReadWrite)
	write(t, v, "_tapeshelf/manifest", content(1, 20_000))
	write(t, v, "item/1", content(2, 1000))
	write(t, v, "item/2", content(3, 1000))
	sync(t, v)
	free := usage(t, v).Free
	for _, path := range []string{"_tapeshelf/manifest", "item/1", "item/2"} {
		if err := v.Remove(path); err != nil {
			t.Fatalf("Remove(%q): %v", path, err)
		}
	}
	if err := v.Remove("item/1"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Remove again: %v, want fs.ErrNotExist", err)
	}
	if _, err := v.Stat("item/1"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Stat a removed file: %v, want fs.ErrNotExist", err)
	}
	if got := usage(t, v).Free; got > free {
		t.Errorf("free space grew from %d to %d by removing files", free, got)
	}
	want := map[string][]byte{"_tapeshelf/manifest": content(4, 300), "item": content(5, 10)}
	write(t, v, "_tapeshelf/manifest", want["_tapeshelf/manifest"])
	write(t, v, "item", want["item"]) // the folder is gone with its files
	unmount(t, v)
	v = mount(t, b.Drive, tape.ReadOnly)
	check(t, v, want)
	unmount(t, v)
}

func testRename(t *testing.T, b Bench) {
	format(t, b.Drive)
	v := mount(t, b.Drive, tape.ReadWrite)
	want := map[string][]byte{"_tapeshelf/manifest": content(1, 20_000), "item/1": content(2, 1000), "item/empty": {}}
	for _, path := range slices.Sorted(maps.Keys(want)) {
		write(t, v, path, want[path])
	}
	sync(t, v)
	before, err := v.Stat("item/1")
	if err != nil {
		t.Fatal(err)
	}
	next := content(3, 300)
	write(t, v, "_tapeshelf/manifest.new", next)
	for _, r := range [][2]string{
		{"_tapeshelf/manifest.new", "_tapeshelf/manifest"}, // in place of the old one
		{"item/1", "other/folder/2"}, {"item/empty", "empty"}, {"empty", "empty"},
	} {
		if err := v.Rename(r[0], r[1]); err != nil {
			t.Fatalf("Rename(%q, %q): %v", r[0], r[1], err)
		}
	}
	want = map[string][]byte{"_tapeshelf/manifest": next, "other/folder/2": want["item/1"], "empty": {}}
	write(t, v, "item", content(4, 10)) // the folder is gone with its files
	want["item"] = content(4, 10)
	for _, r := range []struct {
		from, to string
		want     error
	}{
		{"missing", "new", fs.ErrNotExist},
		{"item", "other", fs.ErrExist},                // a folder
		{"item", "other/folder/2/below", fs.ErrExist}, // below a file
		{"item", "item/below", fs.ErrExist},
		{"other/folder/2", "other", fs.ErrExist},
		{"item", "a\nb", tape.ErrInvalidPath},
	} {
		if err := v.Rename(r.from, r.to); !errors.Is(err, r.want) {
			t.Errorf("Rename(%q, %q): %v, want %v", r.from, r.to, err, r.want)
		}
	}
	check(t, v, want)
	sync(t, v)
	if after, err := v.Stat("other/folder/2"); err != nil || after.Position != before.Position || !after.ModTime.Equal(before.ModTime) {
		t.Errorf("the file was %+v and is %+v, %v", before, after, err)
	}
	// Also of a file that got its name before the first sync.
	if f, err := v.Stat("_tapeshelf/manifest"); err != nil || f.Position == (tape.Position{}) {
		t.Errorf("a renamed file has no position after Sync: %+v, %v", f, err)
	}
	// Another name alone is a change too.
	if err := v.Rename("empty", "renamed"); err != nil {
		t.Fatal(err)
	}
	want["renamed"] = want["empty"]
	delete(want, "empty")
	unmount(t, v)
	v = mount(t, b.Drive, tape.ReadOnly)
	check(t, v, want)
	if err := v.Rename("item", "new"); !errors.Is(err, tape.ErrReadOnly) {
		t.Errorf("Rename on a read-only volume: %v, want ErrReadOnly", err)
	}
	unmount(t, v)
}

func testAppendAfterRemount(t *testing.T, b Bench) {
	format(t, b.Drive)
	want := map[string][]byte{}
	var free int64
	for i := range 3 {
		v := mount(t, b.Drive, tape.ReadWrite)
		check(t, v, want)
		if got := usage(t, v).Free; i > 0 && got > free {
			t.Errorf("free space grew from %d to %d", free, got)
		}
		path := fmt.Sprintf("Vol/%d", i)
		want[path] = content(uint64(i), 10_000)
		write(t, v, path, want[path])
		sync(t, v)
		free = usage(t, v).Free
		unmount(t, v)
		// The tape may go back to the shelf in between.
		if err := b.Drive.Eject(); err != nil {
			t.Fatal(err)
		}
		if err := b.Drive.Load(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	v := mount(t, b.Drive, tape.ReadOnly)
	check(t, v, want)
	unmount(t, v)
}

func testReadOnly(t *testing.T, b Bench) {
	format(t, b.Drive)
	v := mount(t, b.Drive, tape.ReadWrite)
	want := map[string][]byte{"file": content(1, 1000)}
	write(t, v, "file", want["file"])
	unmount(t, v)

	v = mount(t, b.Drive, tape.ReadOnly)
	if _, err := v.Create(t.Context(), "new", time.Time{}); !errors.Is(err, tape.ErrReadOnly) {
		t.Fatalf("Create: %v, want ErrReadOnly", err)
	}
	if err := v.Remove("file"); !errors.Is(err, tape.ErrReadOnly) {
		t.Errorf("Remove: %v, want ErrReadOnly", err)
	}
	if err := v.SetLabel("x"); !errors.Is(err, tape.ErrReadOnly) {
		t.Errorf("SetLabel: %v, want ErrReadOnly", err)
	}
	if err := v.Sync(); err != nil {
		t.Errorf("Sync without changes: %v", err)
	}
	check(t, v, want)
	unmount(t, v)
}

func testUnmounted(t *testing.T, b Bench) {
	format(t, b.Drive)
	v := mount(t, b.Drive, tape.ReadWrite)
	write(t, v, "file", content(1, 10)) // Unmount syncs it
	info := v.Info()
	unmount(t, v)
	if err := v.Unmount(); err != nil {
		t.Errorf("Unmount again: %v", err)
	}
	if v.Info() != info {
		t.Errorf("Info = %+v, want %+v", v.Info(), info)
	}
	for name, call := range map[string]func() error{
		"Usage":    func() error { _, err := v.Usage(); return err },
		"List":     func() error { _, err := v.List(t.Context()); return err },
		"Stat":     func() error { _, err := v.Stat("file"); return err },
		"Create":   func() error { _, err := v.Create(t.Context(), "new", time.Time{}); return err },
		"Open":     func() error { _, err := v.Open(t.Context(), "file", 0, tape.ToEnd); return err },
		"Remove":   func() error { return v.Remove("file") },
		"Rename":   func() error { return v.Rename("file", "other") },
		"Sync":     v.Sync,
		"SetLabel": func() error { return v.SetLabel("x") },
	} {
		if err := call(); !errors.Is(err, tape.ErrUnmounted) {
			t.Errorf("%s: %v, want ErrUnmounted", name, err)
		}
	}
	v = mount(t, b.Drive, tape.ReadOnly)
	check(t, v, map[string][]byte{"file": content(1, 10)})
	unmount(t, v)
}

func testLabel(t *testing.T, b Bench) {
	format(t, b.Drive)
	v := mount(t, b.Drive, tape.ReadWrite)
	if err := v.SetLabel(strings.Repeat("ż", 100)); err != nil {
		t.Fatal(err)
	}
	unmount(t, v)
	loaded := loadedTape(t, b.Drive)
	if loaded.Label != strings.Repeat("ż", 80) {
		t.Errorf("label = %q, want 80 characters of two bytes", loaded.Label)
	}
	if loaded.Volume.Name != names.Name {
		t.Errorf("volume name = %q, want it unchanged", loaded.Volume.Name)
	}
	if _, ok := b.Drive.(tape.ChipWriter); ok {
		testChip(t, b, loaded.Cartridge)
	}
}

// testChip writes the label without a volume.
func testChip(t *testing.T, b Bench, cartridge string) {
	if err := tape.WriteChip(t.Context(), b.Drive, cartridge+"0", "wrong"); !errors.Is(err, tape.ErrWrongTape) {
		t.Errorf("WriteChip with another cartridge: %v, want ErrWrongTape", err)
	}
	v := mount(t, b.Drive, tape.ReadOnly)
	if err := tape.WriteChip(t.Context(), b.Drive, cartridge, "wrong"); !errors.Is(err, tape.ErrBusy) {
		t.Errorf("WriteChip while mounted: %v, want ErrBusy", err)
	}
	unmount(t, v)
	if err := tape.WriteChip(t.Context(), b.Drive, cartridge, "PS5 Vol. 1 · replaced by T003"); err != nil {
		t.Fatal(err)
	}
	if loaded := loadedTape(t, b.Drive); loaded.Label != "PS5 Vol. 1 · replaced by T003" || loaded.Volume.Name != names.Name {
		t.Errorf("after WriteChip: %+v", loaded)
	}
}

// testStatusWhileWriting is mainly for the race detector.
func testStatusWhileWriting(t *testing.T, b Bench) {
	format(t, b.Drive)
	v := mount(t, b.Drive, tape.ReadWrite)
	stop := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		for {
			_, err := b.Drive.Status(t.Context())
			if err == nil {
				_, err = v.Usage()
			}
			if err == nil {
				_, err = v.List(t.Context())
			}
			select {
			case <-stop:
				done <- err
				return
			default:
			}
			if err != nil {
				done <- err
				return
			}
		}
	}()
	for i := range 5 {
		write(t, v, fmt.Sprint(i), content(uint64(i), 50_000))
		sync(t, v)
	}
	close(stop)
	if err := <-done; err != nil {
		t.Errorf("while writing: %v", err)
	}
	unmount(t, v)
}

func testPowerCut(t *testing.T, b Bench) {
	if b.CutPower == nil {
		t.Skip("this bench cannot cut the power")
	}
	format(t, b.Drive)
	v := mount(t, b.Drive, tape.ReadWrite)
	synced := map[string][]byte{"1": content(1, 30_000), "2": content(2, 500), "manifest": content(3, 100)}
	for _, path := range []string{"1", "2", "manifest"} {
		write(t, v, path, synced[path])
	}
	sync(t, v)
	free := usage(t, v).Free
	later := map[string][]byte{"3": content(4, 30_000), "4": content(5, 500)}
	for _, path := range []string{"3", "4"} {
		write(t, v, path, later[path])
	}
	b.CutPower(t)
	if _, err := v.Create(t.Context(), "5", time.Time{}); !errors.Is(err, tape.ErrDriveGone) {
		t.Fatalf("Create after the power came back: %v, want ErrDriveGone", err)
	}
	for range 2 {
		if err := v.Sync(); !errors.Is(err, tape.ErrDriveGone) {
			t.Errorf("Sync after the power came back: %v, want ErrDriveGone", err)
		}
	}
	if err := v.Unmount(); !errors.Is(err, tape.ErrDriveGone) {
		t.Errorf("Unmount after the power came back: %v, want ErrDriveGone", err)
	}

	afterFailure(t, b.Drive, synced, later, free)
}

func testPowerCutInFile(t *testing.T, b Bench) {
	if b.CutPower == nil {
		t.Skip("this bench cannot cut the power")
	}
	format(t, b.Drive)
	v := mount(t, b.Drive, tape.ReadWrite)
	synced := map[string][]byte{"1": content(1, 30_000)}
	write(t, v, "1", synced["1"])
	sync(t, v)
	free := usage(t, v).Free
	w, err := v.Create(t.Context(), "2", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(content(2, 60_000)); err != nil {
		t.Fatal(err)
	}
	b.CutPower(t)
	if _, err := w.Write(content(3, 100)); !errors.Is(err, tape.ErrDriveGone) {
		t.Errorf("Write: %v, want ErrDriveGone", err)
	}
	if err := w.Close(); !errors.Is(err, tape.ErrDriveGone) {
		t.Errorf("Close: %v, want ErrDriveGone", err)
	}
	if err := v.Unmount(); !errors.Is(err, tape.ErrDriveGone) {
		t.Errorf("Unmount: %v, want ErrDriveGone", err)
	}
	// The file was never completed, so it must not be there at all.
	afterFailure(t, b.Drive, synced, nil, free)
}

// afterFailure mounts a volume that was not unmounted properly. It must have
// the synced files, may have the later ones, and must be usable.
func afterFailure(t *testing.T, d tape.Drive, synced, later map[string][]byte, free int64) {
	t.Helper()
	if err := d.Load(t.Context()); err != nil {
		t.Fatal(err)
	}
	if loadedTape(t, d).Unmounted {
		t.Error("after an interrupted session, the drive says that the volume was unmounted")
	}
	v := mount(t, d, tape.ReadWrite)
	want := map[string][]byte{}
	for path, data := range synced {
		want[path] = data
	}
	for _, f := range list(t, v) {
		if data, ok := later[f.Path]; ok {
			want[f.Path] = data
		}
	}
	check(t, v, want)
	if got := usage(t, v).Free; got > free {
		t.Errorf("free space grew from %d to %d", free, got)
	}
	want["new"] = content(99, 5000)
	write(t, v, "new", want["new"])
	unmount(t, v)
	if !loadedTape(t, d).Unmounted {
		t.Error("after an unmount, the drive does not say so")
	}
	v = mount(t, d, tape.ReadOnly)
	check(t, v, want)
	unmount(t, v)
}

// testNoEnd is about a tape that is never written again until it is erased, and can be read.
func testNoEnd(t *testing.T, b Bench) {
	if b.LoseEnd == nil {
		t.Skip("this bench cannot make a tape without an end of data")
	}
	d := b.Drive
	format(t, d)
	v := mount(t, d, tape.ReadWrite)
	unmounted := map[string][]byte{"item/1": content(1, 30_000), "item/2": content(2, 500), "item/3": content(3, 700), "manifest": content(4, 100)}
	for _, path := range slices.Sorted(maps.Keys(unmounted)) {
		write(t, v, path, unmounted[path])
	}
	unmount(t, v)
	before := loadedTape(t, d)
	if before.End == tape.EndMissing {
		t.Fatalf("tape = %+v after Unmount, want its end marked or unknown", before)
	}

	// A session that is synced, but not unmounted. Nothing of it is there afterwards.
	v = mount(t, d, tape.ReadWrite)
	write(t, v, "manifest.new", content(5, 200))
	for _, err := range []error{v.Rename("manifest.new", "manifest"), v.Remove("item/2"), v.Rename("item/3", "moved")} {
		if err != nil {
			t.Fatal(err)
		}
	}
	sync(t, v)
	write(t, v, "later", content(6, 20_000))
	b.LoseEnd(t)
	if err := v.Unmount(); !errors.Is(err, tape.ErrDriveGone) {
		t.Errorf("Unmount after the power came back: %v, want ErrDriveGone", err)
	}
	if err := d.Load(t.Context()); err != nil {
		t.Fatal(err)
	}

	for _, again := range []bool{false, true} {
		if again {
			if err := d.Eject(); err != nil {
				t.Fatal(err)
			}
			if err := d.Load(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		// A drive that cannot say it learns it from the first mount.
		want := before
		want.Unmounted = false
		if got := loadedTape(t, d); got.End == tape.EndUnknown {
			if got != want {
				t.Errorf("tape = %+v before the first mount, want %+v", got, want)
			}
			if _, err := d.Mount(t.Context(), tape.ReadWrite); !errors.Is(err, tape.ErrNoEnd) {
				t.Fatalf("the first Mount: %v, want ErrNoEnd", err)
			}
		}
		want.End = tape.EndMissing
		if got := loadedTape(t, d); got != want {
			t.Errorf("tape = %+v, want %+v", got, want)
		}
		refused := map[string]func() error{
			"Mount for writing": func() error { _, err := d.Mount(t.Context(), tape.ReadWrite); return err },
			"Format":            func() error { return d.Format(t.Context(), names) },
		}
		if _, ok := d.(tape.ChipWriter); ok {
			refused["WriteChip"] = func() error { return tape.WriteChip(t.Context(), d, before.Cartridge, "wrong") }
		}
		for name, call := range refused {
			if err := call(); !errors.Is(err, tape.ErrNoEnd) || errors.Is(err, tape.ErrNeedsRepair) {
				t.Fatalf("%s: %v, want ErrNoEnd and not ErrNeedsRepair", name, err)
			}
		}
		if got := loadedTape(t, d); got != want {
			t.Errorf("tape = %+v, want %+v", got, want)
		}

		v = mount(t, d, tape.ReadOnly)
		if v.Info() != before.Volume {
			t.Errorf("mounted volume = %+v, want %+v", v.Info(), before.Volume)
		}
		_, err := v.Create(t.Context(), "new", time.Time{})
		for name, err := range map[string]error{
			"Create": err, "Remove": v.Remove("manifest"), "Rename": v.Rename("manifest", "new"), "SetLabel": v.SetLabel("x"),
		} {
			if !errors.Is(err, tape.ErrReadOnly) {
				t.Errorf("%s: %v, want ErrReadOnly", name, err)
			}
		}
		if err := v.Sync(); err != nil {
			t.Errorf("Sync without changes: %v", err)
		}
		if err := d.Eject(); !errors.Is(err, tape.ErrBusy) {
			t.Errorf("Eject a mounted tape: %v, want ErrBusy", err)
		}
		check(t, v, unmounted)
		if got, err := read(t, v, "item/1", 12_345, 6789); err != nil || !bytes.Equal(got, unmounted["item/1"][12_345:12_345+6789]) {
			t.Errorf("a part of a file: %d bytes, %v", len(got), err)
		}
		unmount(t, v)
	}

	// Somebody who knows it needs no other mount first, also if the drive cannot say it.
	if err := errors.Join(d.Eject(), d.Load(t.Context())); err != nil {
		t.Fatal(err)
	}
	v = mount(t, d, tape.ReadNoEnd)
	check(t, v, unmounted)
	if _, err := v.Create(t.Context(), "new", time.Time{}); !errors.Is(err, tape.ErrReadOnly) {
		t.Errorf("Create: %v, want ErrReadOnly", err)
	}
	unmount(t, v)
	if got := loadedTape(t, d); got.End != tape.EndMissing {
		t.Errorf("tape = %+v after ReadNoEnd, want its end missing", got)
	}
	if _, err := d.Mount(t.Context(), tape.ReadWrite); !errors.Is(err, tape.ErrNoEnd) {
		t.Errorf("Mount for writing after ReadNoEnd: %v, want ErrNoEnd", err)
	}

	if err := d.Erase(t.Context(), "not-"+before.Cartridge); !errors.Is(err, tape.ErrWrongTape) {
		t.Errorf("Erase another cartridge: %v, want ErrWrongTape", err)
	}
	if err := d.Erase(t.Context(), before.Cartridge); err != nil {
		t.Fatalf("Erase: %v", err)
	}
	if got := loadedTape(t, d); got.Content != tape.ContentBlank || got.End == tape.EndMissing {
		t.Errorf("tape after Erase = %+v, want it blank, and its end not missing", got)
	}
	format(t, d)
	v = mount(t, d, tape.ReadWrite)
	write(t, v, "new", content(7, 1000))
	unmount(t, v)
	v = mount(t, d, tape.ReadOnly)
	check(t, v, map[string][]byte{"new": content(7, 1000)})
	unmount(t, v)
}

func testFullTape(t *testing.T, b Bench) {
	if !b.FillTape {
		t.Skip("this bench must not fill the tape")
	}
	format(t, b.Drive)
	v := mount(t, b.Drive, tape.ReadWrite)
	want := map[string][]byte{"first": content(1, 1000)}
	write(t, v, "first", want["first"])

	w, err := v.Create(t.Context(), "too big", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	chunk := content(2, 1<<20)
	for err == nil {
		var n int
		n, err = w.Write(chunk)
		if n < len(chunk) && err == nil || n > len(chunk) {
			t.Fatalf("Write = %d of %d bytes without an error", n, len(chunk))
		}
	}
	if !errors.Is(err, tape.ErrNoSpace) {
		t.Fatalf("Write to a full tape: %v, want ErrNoSpace", err)
	}
	if _, err := w.Write([]byte("x")); !errors.Is(err, tape.ErrNoSpace) {
		t.Errorf("Write again: %v, want ErrNoSpace", err)
	}
	if err := w.Close(); !errors.Is(err, tape.ErrNoSpace) {
		t.Errorf("Close: %v, want ErrNoSpace", err)
	}
	if u := usage(t, v); u.Free != 0 {
		t.Errorf("usage = %+v, want nothing free", u)
	}
	check(t, v, want)
	// Removing a file gives no space back, but the index still fits. Where the drive does
	// not warn early enough, LTFS refuses every change.
	if err := v.Remove("first"); err == nil {
		want = nil
	} else if !errors.Is(err, tape.ErrNoSpace) {
		t.Fatal(err)
	}
	if _, err := v.Create(t.Context(), "next", time.Time{}); !errors.Is(err, tape.ErrNoSpace) {
		t.Fatalf("Create on a full tape: %v, want ErrNoSpace", err)
	}
	sync(t, v)
	unmount(t, v)
	v = mount(t, b.Drive, tape.ReadOnly)
	check(t, v, want)
	unmount(t, v)
}

// content returns size bytes that are different for each seed.
func content(seed uint64, size int) []byte {
	data := make([]byte, size)
	rand.NewChaCha8([32]byte{byte(seed), byte(seed >> 8), 1}).Read(data)
	return data
}

func status(t *testing.T, d tape.Drive) tape.Status {
	t.Helper()
	st, err := d.Status(t.Context())
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if t0 := st.Temperature; t0 != nil && (t0.ReadAt.IsZero() || t0.ReadAt.After(time.Now())) {
		t.Errorf("the drive has said its temperature at %v", t0.ReadAt)
	}
	return st
}

func loadedTape(t *testing.T, d tape.Drive) tape.Tape {
	t.Helper()
	st := status(t, d)
	if st.State != tape.StateLoaded || st.Tape == nil {
		t.Fatalf("status = %+v, want a loaded tape", st)
	}
	if in := st.Tape; in.LabelUUID != "" && (in.Content != tape.ContentUnknown || in.End != tape.EndMissing || in.Volume != (tape.VolumeInfo{})) {
		t.Errorf("the tape is %+v, and LabelUUID is only for one that has no end and cannot be read", *in)
	}
	return *st.Tape
}

func format(t *testing.T, d tape.Drive) {
	t.Helper()
	if err := d.Format(t.Context(), names); err != nil {
		t.Fatalf("Format: %v", err)
	}
}

func mount(t *testing.T, d tape.Drive, mode tape.MountMode) tape.Volume {
	t.Helper()
	v, err := d.Mount(t.Context(), mode)
	if err != nil {
		t.Fatalf("Mount: %v", err)
	}
	t.Cleanup(func() { v.Unmount() }) // for tests that fail
	return v
}

func unmount(t *testing.T, v tape.Volume) {
	t.Helper()
	if err := v.Unmount(); err != nil {
		t.Fatalf("Unmount: %v", err)
	}
}

func sync(t *testing.T, v tape.Volume) {
	t.Helper()
	if err := v.Sync(); err != nil {
		t.Fatalf("Sync: %v", err)
	}
}

func usage(t *testing.T, v tape.Volume) tape.Usage {
	t.Helper()
	u, err := v.Usage()
	if err != nil {
		t.Fatalf("Usage: %v", err)
	}
	return u
}

func list(t *testing.T, v tape.Volume) []tape.File {
	t.Helper()
	files, err := v.List(t.Context())
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	return files
}

func write(t *testing.T, v tape.Volume, path string, data []byte) {
	t.Helper()
	w, err := v.Create(t.Context(), path, time.Time{})
	if err != nil {
		t.Fatalf("Create(%q): %v", path, err)
	}
	defer w.Abort()
	if _, err := w.Write(data); err != nil {
		t.Fatalf("Write to %q: %v", path, err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("Close %q: %v", path, err)
	}
}

func read(t *testing.T, v tape.Volume, path string, offset, length int64) ([]byte, error) {
	t.Helper()
	r, err := v.Open(t.Context(), path, offset, length)
	if err != nil {
		return nil, err
	}
	data, err := io.ReadAll(r)
	return data, errors.Join(err, r.Close())
}

// check compares the volume with the files it should have.
func check(t *testing.T, v tape.Volume, want map[string][]byte) {
	t.Helper()
	files := list(t, v)
	if len(files) != len(want) {
		t.Errorf("%d files, want %d: %+v", len(files), len(want), files)
	}
	// Before anything is read: a volume with a spool writes an index first, and then knows the places.
	for _, f := range files {
		if st, err := v.Stat(f.Path); err != nil || !sameFile(st, f) {
			t.Errorf("Stat(%q) = %+v, %v; want %+v as in List", f.Path, st, err, f)
		}
	}
	for _, f := range files {
		data, ok := want[f.Path]
		if !ok {
			t.Errorf("unexpected file %+v", f)
			continue
		}
		if f.Size != int64(len(data)) {
			t.Errorf("%s has %d bytes, want %d", f.Path, f.Size, len(data))
		}
		got, err := read(t, v, f.Path, 0, tape.ToEnd)
		if err != nil || !bytes.Equal(got, data) {
			t.Errorf("%s: read %d bytes, %v; want the %d bytes that were written", f.Path, len(got), err, len(data))
		}
	}
}

func sameFile(a, b tape.File) bool {
	return a.Path == b.Path && a.Size == b.Size && a.ModTime.Equal(b.ModTime) && a.Position == b.Position
}
