package lab

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape/scsi"
)

const (
	labUUID = "77a0f881-f00b-436b-82d4-18502f3cff95" // of fakeVolume
	noEnd   = 0xFFFFFFFF                             // in fakeDrive.used
)

// labTape puts what the tape has into blocks, so that it can be read without LTFS. Its index has only the files
// of these folders.
func (f *fakeLab) labTape(folders ...string) {
	f.t.Helper()
	const size = 512 << 10
	label := func(partition string) []byte {
		return fmt.Appendf(nil, `<ltfslabel version="2.4.0"><volumeuuid>%s</volumeuuid><location><partition>%s</partition></location>`+
			`<partitions><index>a</index><data>b</data></partitions><blocksize>%d</blocksize></ltfslabel>`, labUUID, partition, size)
	}
	vol1 := []byte("VOL1LAB001L" + strings.Repeat(" ", 13) + "LTFS" + strings.Repeat(" ", 51) + "4")
	f.second = [][]byte{vol1, nil, label("b"), nil, nil}
	var index strings.Builder
	fmt.Fprintf(&index, `<ltfsindex version="2.4.0"><volumeuuid>%s</volumeuuid><generationnumber>4</generationnumber>`+
		`<updatetime>2026-12-19T16:01:40Z</updatetime><directory><name>%s</name><contents>`, labUUID, volumeName)
	id := 2
	for _, folder := range folders {
		fmt.Fprintf(&index, `<directory><name>%s</name><contents>`, folder)
		files, err := os.ReadDir(filepath.Join(f.content, folder))
		if err != nil {
			f.t.Fatal(err)
		}
		for _, file := range files {
			content := []byte(readFile(f.t, f.content, folder, file.Name()))
			fmt.Fprintf(&index, `<file><name>%s</name><length>%d</length><modifytime>2026-12-19T16:01:40Z</modifytime><fileuid>%d</fileuid>`+
				`<extentinfo><extent><fileoffset>0</fileoffset><partition>b</partition><startblock>%d</startblock><byteoffset>0</byteoffset>`+
				`<bytecount>%d</bytecount></extent></extentinfo></file>`, file.Name(), len(content), id, len(f.second), len(content))
			f.second = slices.AppendSeq(f.second, slices.Chunk(content, size))
			id++
		}
		index.WriteString("</contents></directory>")
	}
	index.WriteString("</contents></directory></ltfsindex>")
	f.blocks = [][]byte{vol1, nil, label("a"), nil, nil, []byte(index.String()), nil}
}

// note is attribute 080Ch.
func note(change, generation, block uint64) scsi.Attribute {
	b := []byte{8}
	for _, n := range []uint64{change, generation, block} {
		b = binary.BigEndian.AppendUint64(b, n)
	}
	b = append(append(b, 0, 43), "LTFS\x00"+labUUID+"\x00\x01"...)
	return scsi.Attribute{ID: scsi.AttrCoherency, Value: b}
}

// The power goes while files are added to a tape with a closed session.
func TestVerifyWithoutAnEnd(t *testing.T) {
	f := newFakeLab(t)
	f.connect()
	f.must(append([]string{"powercut", "write", "--for", "4s", "--sync", "1s", "--rate", "5", "--file-size", "2500KB"}, erase...)...)
	closed, err := os.ReadDir(f.content)
	if err != nil || len(closed) != 1 {
		t.Fatalf("%v, %v", closed, err)
	}
	f.later = time.Hour
	second := f.must("powercut", "write", "--append", "--for", "4s", "--sync", "1s", "--rate", "5", "--file-size", "2500KB")
	records, err := readJournal(filepath.Join(second, logName))
	if err != nil {
		t.Fatal(err)
	}
	cut(t, second, records[len(records)-3].Seq)
	f.labTape(closed[0].Name())
	f.drive.used = []uint32{37, noEnd}
	// A start of a program of LTFS would fail the test.
	for _, program := range []string{"mkltfs", "ltfsck"} {
		if err := os.Remove(filepath.Join(f.programs, program)); err != nil {
			t.Fatal(err)
		}
	}
	// Somebody was careful.
	f.drive.answers[string([]byte{0x5A, 0, 0})][3] |= 0x80

	verify := func(args ...string) (string, *verifyResults) {
		t.Helper()
		f.out.Reset()
		dir := f.must(append([]string{"powercut", "verify"}, args...)...)
		noSecrets(t, dir)
		results := &verifyResults{}
		readReport(t, dir, results)
		return dir, results
	}
	dir, results := verify()
	d := results.Direct
	if !slices.Equal(results.Ends, []string{"marked", "missing"}) || d == nil || results.FileCounts != nil || results.Tape.Check.Outcome != "" || results.Tape.Repair != nil {
		t.Fatalf("results = %+v", results)
	}
	if d.Sessions != 1 || d.Files == 0 || d.Present != d.Files || !is(d.Lost, 0) || d.Compared != d.Files || !is(d.Damaged, 0) || d.Interrupted == 0 || d.InterruptedPresent != 0 || d.Locates == 0 {
		t.Errorf("files = %+v", d)
	}
	if found := column(t, dir, "files.csv", "found"); !slices.Contains(found, "complete") || !slices.Contains(found, notReadable) {
		t.Errorf("files.csv = %q", found)
	}
	if n := len(column(t, dir, "locates.csv", "block")); n != d.Locates {
		t.Errorf("%d lines in locates.csv, want %d", n, d.Locates)
	}
	for _, want := range []string{"partition 1: missing", "000000.bin: " + notReadable} {
		if !strings.Contains(f.out.String(), want) {
			t.Errorf("the terminal does not say %q:\n%s", want, f.out)
		}
	}
	if f.drive.written != nil {
		t.Error("the chip was written")
	}

	// Nobody has read a file, so nobody knows what is lost.
	if dir, results = verify("--read", "none"); results.Direct.Lost != nil || results.Direct.Damaged != nil || strings.Contains(readFile(t, dir, "summary.txt"), "LOST") {
		t.Errorf("without a comparison: %+v", results.Direct)
	}

	// Another byte on the tape.
	f.second[6] = bytes.Clone(f.second[6])
	f.second[6][0] ^= 1
	if _, results = verify(); !is(results.Direct.Damaged, 1) || !is(results.Direct.Lost, 0) {
		t.Errorf("after damage: %+v", results.Direct)
	}

	// With --repair the lab goes on to ltfsck, but not on a tape that is write-protected.
	if _, err := f.do("powercut", "verify", "--repair"); err == nil || !strings.Contains(err.Error(), "write-protected") {
		t.Errorf("verify --repair = %v", err)
	}
	f.drive.answers[string([]byte{0x5A, 0, 0})][3] &^= 0x80
	dir, err = f.do("powercut", "verify", "--repair")
	results = &verifyResults{}
	readReport(t, dir, results)
	if p := results.Tape.Repair; err == nil || p == nil || p.Mode != "find the end of the data" || p.Error == "" || results.Direct != nil || results.FileCounts != nil {
		t.Errorf("verify --repair = %v, %+v, want a repair that fails, because there is no ltfsck", err, results)
	}
	if text := readFile(t, dir, "summary.txt"); !strings.Contains(text, "not looked at") || strings.Contains(text, "LOST") {
		t.Errorf("summary.txt after a failed repair:\n%s", text)
	}
	if _, err := f.do("powercut", "verify", "--keep-lost-blocks"); err == nil || !strings.Contains(err.Error(), "--repair") {
		t.Errorf("verify --keep-lost-blocks = %v", err)
	}
}

func TestEnd(t *testing.T) {
	f := newFakeLab(t)
	f.connect()
	f.labTape()
	f.blocks = append(f.blocks, []byte(`<ltfsindex version="2.4.0"><generationnumber>5</generationnumber>Letters of`)) // half an index
	f.second = append(f.second, []byte("data"), []byte("data"), f.blocks[5], nil, []byte("behind"))
	f.drive.used = []uint32{37, noEnd}
	f.drive.memory[scsi.AttrVolumeChange] = scsi.Attribute{ID: scsi.AttrVolumeChange, Value: []byte{0, 0, 0, 9}}
	f.drive.memory[scsi.AttrCoherency] = note(7, 3, 5)
	f.drive.second = map[scsi.AttributeID]scsi.Attribute{scsi.AttrCoherency: note(8, 4, 7)}

	dir := f.must("end")
	noSecrets(t, dir)
	var results endResults
	readReport(t, dir, &results)
	if results.Listed == nil || !*results.Listed || !slices.Equal(results.Ends, []string{"marked", "missing"}) || results.VolumeChange == nil || *results.VolumeChange != 9 {
		t.Errorf("results = %+v", results)
	}
	if want := []string{"0000h: 01", "0203h: 07 00 00 00 00 00 00 25 07 00 00 01 FF FF FF FF"}; !slices.Equal(results.Parameters, want) {
		t.Errorf("log page 17h = %q, want %q", results.Parameters, want)
	}
	if want := []chipNote{{0, "", 7, 3, 5}, {1, "", 8, 4, 7}}; !slices.Equal(results.Notes, want) {
		t.Errorf("chip = %+v", results.Notes)
	}
	var found []string
	for _, b := range results.Blocks {
		what, _, _ := strings.Cut(b.Found, ": ")
		found = append(found, fmt.Sprintf("%d:%d %d %s", b.Partition, b.Block, b.Count, what))
	}
	if want := []string{
		"0:4 1 LOCATE", "0:4 1 a file mark", "0:5 1 the beginning of an index of generation 4, and its end", "0:6 1 a file mark",
		"0:7 1 the beginning of an index of generation 5", "0:8 1 the end of the data",
		"1:7 1 LOCATE", "1:7 1 the beginning of an index of generation 4, and its end", "1:8 1 a file mark",
	}; !slices.Equal(found, want) {
		t.Errorf("blocks = %q, want %q", found, want)
	}
	if f.drive.written != nil {
		t.Error("the chip was written")
	}

	// The recording of the page still says it, and can become a fixture.
	recorded, err := filepath.Glob(filepath.Join(dir, "scsi-sg1", "*-log-sense.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(recorded, func(path string) bool {
		x, err := scsi.ReadExchange(path)
		return err == nil && x.CDB[2]&0x3F == pageVolume && bytes.HasSuffix(x.Data, []byte{7, 0, 0, 1, 0xFF, 0xFF, 0xFF, 0xFF})
	}) {
		t.Errorf("no recording of log page 17h in %q", recorded)
	}

	// A drive without the page, and a tape without notes.
	f = newFakeLab(t)
	f.connect()
	f.blocks = [][]byte{[]byte("old data")}
	delete(f.drive.memory, scsi.AttrCoherency)
	dir = f.must("end", "--blocks", "0")
	results = endResults{}
	readReport(t, dir, &results)
	if results.Listed == nil || *results.Listed || results.PageError == "" || !slices.Equal(results.Ends, []string{"unknown", "unknown"}) || len(results.Blocks) != 0 || results.Notes[0].Error == "" {
		t.Errorf("without the page: %+v", results)
	}
	if text := readFile(t, dir, "summary.txt"); !strings.Contains(text, "does not list log page 17h") {
		t.Errorf("summary.txt:\n%s", text)
	}
}
