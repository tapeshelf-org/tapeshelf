package lab

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// ltfsTape puts a volume with three files into the drive. The data of the second one cannot be read, because
// its block is missing.
func (f *fakeLab) ltfsTape() {
	const uuid = "83850c7f-3fc3-4e41-9977-049beee964d4"
	label := func(partition string) []byte {
		return fmt.Appendf(nil, `<ltfslabel version="2.4.0"><volumeuuid>%s</volumeuuid><location><partition>%s</partition></location>`+
			`<partitions><index>a</index><data>b</data></partitions><blocksize>524288</blocksize></ltfslabel>`, uuid, partition)
	}
	index := fmt.Sprintf(`<ltfsindex version="2.4.0"><volumeuuid>%s</volumeuuid><generationnumber>4</generationnumber>`+
		`<updatetime>2026-12-19T16:01:40Z</updatetime><directory><name>%s</name><contents>`, uuid, "Letters of Jan")
	for i, block := range []int{5, 9000, 6} {
		index += fmt.Sprintf(`<file><name>letter %d.txt</name><length>6</length><modifytime>2026-12-19T16:01:40Z</modifytime><fileuid>%d</fileuid>`+
			`<extentinfo><extent><fileoffset>0</fileoffset><partition>b</partition><startblock>%d</startblock><byteoffset>0</byteoffset>`+
			`<bytecount>6</bytecount></extent></extentinfo></file>`, i+1, i+2, block)
	}
	vol1 := []byte("VOL1JAN001L" + strings.Repeat(" ", 13) + "LTFS" + strings.Repeat(" ", 51) + "4")
	f.blocks = [][]byte{vol1, nil, label("a"), nil, nil, []byte(index + "</contents></directory></ltfsindex>"), nil}
	f.second = [][]byte{vol1, nil, label("b"), nil, nil, []byte("Dear J"), []byte("Dear K")}
}

func TestDirect(t *testing.T) {
	f := newFakeLab(t)
	f.connect()
	f.ltfsTape()
	dir := f.must("direct")
	noSecrets(t, dir)
	var results directResults
	r := readReport(t, dir, &results)
	if r.Status != finished || results.Files != 3 || results.Bytes != 18 || len(results.Read) != 3 {
		t.Fatalf("report = %+v, results = %+v", r, results)
	}
	// In the order of the tape: blocks 5, 6 and 9000.
	for i, f := range results.Read {
		if failed := i == 2; (f.Error != "") != failed || !failed && f.Bytes != 6 {
			t.Errorf("file %d = %+v", i+1, f)
		}
	}
	if got := column(t, dir, "locates.csv", "block"); !slices.Equal(got, []string{"3", "5", "9000"}) {
		t.Errorf("LOCATE to %q", got)
	}
	for _, name := range []string{"report.json", "summary.txt", "ltfs.log", "locates.csv"} {
		if text := readFile(t, dir, name); strings.Contains(text, "letter ") || strings.Contains(text, "Letters of") {
			t.Errorf("%s has the name of a file or of the volume:\n%s", name, text)
		}
	}
	sum := fmt.Sprintf("sha256 %x  %q\n", sha256.Sum256([]byte("Dear K")), "letter 3.txt")
	if out := f.out.String(); !strings.Contains(out, sum) || strings.Count(out, "\nsha256 ") != 2 {
		t.Errorf("the terminal does not say %q, or not two checksums:\n%s", sum, out)
	}
	if !strings.Contains(f.out.String(), "letter 2.txt") || f.drive.written != nil {
		t.Errorf("the terminal does not list the files, or the drive was written to:\n%s", f.out)
	}
	for _, path := range f.opened {
		if path != "/dev/sg1" {
			t.Errorf("the command opened %s", path)
		}
	}
}

func TestDirectBackwards(t *testing.T) {
	f := newFakeLab(t)
	f.connect()
	f.ltfsTape()
	dir := f.must("direct", "--backwards", "--most", "5B")
	if got := column(t, dir, "locates.csv", "block"); !slices.Equal(got, []string{"3", "9000", "6", "5"}) {
		t.Errorf("LOCATE to %q", got)
	}
	if out := f.out.String(); strings.Contains(out, "sha256") {
		t.Errorf("there is a checksum of a part of a file:\n%s", out)
	}
}

func TestSpreadOver(t *testing.T) {
	for _, tt := range []struct {
		n, count int
		want     []int
	}{{0, 10, nil}, {3, 10, []int{0, 1, 2}}, {3, 0, []int{0, 1, 2}}, {100, 1, []int{0}}, {101, 3, []int{0, 50, 100}}} {
		if got := spreadOver(tt.n, tt.count); !slices.Equal(got, tt.want) {
			t.Errorf("spreadOver(%d, %d) = %d, want %d", tt.n, tt.count, got, tt.want)
		}
	}
}
