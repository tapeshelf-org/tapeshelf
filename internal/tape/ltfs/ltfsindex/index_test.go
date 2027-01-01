package ltfsindex

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

const uuid = "442b482d-03b0-4c3c-99b7-7166354c2290"

var sample = Label{UUID: uuid, Partition: "a", Index: "a", Data: "b", BlockSize: 4096}

// index returns an index with a content of the root folder.
func index(contents string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<ltfsindex version="2.4.0"><creator>test</creator><volumeuuid>` + uuid + `</volumeuuid><generationnumber>3</generationnumber>
<updatetime>2026-12-18T10:00:00.000000000Z</updatetime><directory><name>Test</name><contents>` + contents + `</contents></directory></ltfsindex>`
}

func file(name, size, rest string) string {
	return "<file><name>" + name + "</name><length>" + size + "</length><modifytime>2026-12-18T10:00:00.5Z</modifytime>" + rest + "</file>"
}

func extents(list ...[4]string) string {
	s := "<extentinfo>"
	for _, e := range list {
		s += "<extent><partition>b</partition><fileoffset>" + e[0] + "</fileoffset><startblock>" + e[1] +
			"</startblock><byteoffset>" + e[2] + "</byteoffset><bytecount>" + e[3] + "</bytecount></extent>"
	}
	return s + "</extentinfo>"
}

// LTFS 2.4.9.0 writes only 2.4.0. In 2.2, names are never encoded, and the rest that is read
// here looks the same.
func TestReadsAnIndexOfTheFormat22(t *testing.T) {
	t.Parallel()
	old := strings.Replace(index(file("50%25.txt", "3", extents([4]string{"0", "9", "0", "3"}))), "2.4.0", "2.2.0", 1)
	ix, err := Parse(strings.NewReader(old+"\x00\x00"), sample)
	if err != nil {
		t.Fatal(err)
	}
	if len(ix.Files) != 1 || ix.Files[0].Path != "50%25.txt" || ix.Files[0].Position != (tape.Position{Partition: "b", Block: 9}) {
		t.Errorf("files: %+v", ix.Files)
	}
}

func TestDecodesNamesAsLTFS(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]string{
		"a%3Ab":         "a:b",
		"%C5%BC%c5%bc":  "żż",
		"z%CC%87":       "ż", // NFC
		"100%":          "100%",
		"%4":            "%4",
		"%zz%41":        "%zzA",
		"a%2Fb%00%1F":   "a%2Fb%00%1F", // cannot be in a name
		"a/b":           "a_b",
		"&amp;%26&lt;x": "&&<x",
	} {
		b := strings.Replace(index(file("NAME", "0", "")), "<name>NAME", `<name percentencoded="true">`+name, 1)
		ix, err := Parse(strings.NewReader(b), sample)
		if err != nil || ix.Files[0].Path != want {
			t.Errorf("%s: %+v, %v, want %q", name, ix, err, want)
		}
	}
}

func TestRefusesADamagedIndex(t *testing.T) {
	t.Parallel()
	good := index(file("a", "5", extents([4]string{"0", "9", "0", "5"})))
	if _, err := Parse(strings.NewReader(good), sample); err != nil {
		t.Fatal(err)
	}
	change := func(old, new string) string {
		if !strings.Contains(good, old) {
			t.Fatalf("the index has no %s", old)
		}
		return strings.Replace(good, old, new, 1)
	}
	for name, c := range map[string]struct{ xml, want string }{
		"nothing":            {"", "EOF"},
		"cut off":            {good[:len(good)-40], "EOF"},
		"no XML":             {"VOL1", "EOF"},
		"label":              {"<ltfslabel/>", "begins with <ltfslabel>"},
		"version 1":          {change("2.4.0", "1.0"), `version is "1.0"`},
		"version 3":          {change("2.4.0", "3.0.0"), `version is "3.0.0"`},
		"no version":         {change(` version="2.4.0"`, ""), `version is ""`},
		"other volume":       {change(uuid, strings.Repeat("0", 36)), "belongs to the volume"},
		"no generation":      {change("<generationnumber>3</generationnumber>", ""), "<generationnumber> is missing"},
		"two generations":    {change("<generationnumber>", "<generationnumber>1</generationnumber><generationnumber>"), "twice"},
		"no time":            {change("2026-12-18T10:00:00.000000000Z", "yesterday"), `"yesterday", which is no time`},
		"wrong end":          {change("</file>", "</files>"), "syntax error"},
		"negative size":      {change("<length>5", "<length>-5"), `"a": <length> is "-5"`},
		"huge size":          {change("<length>5", "<length>9223372036854775808"), "no number of this size"},
		"no size":            {change("<length>5</length>", ""), `"a": <length> is missing`},
		"element in a text":  {change("<length>5", "<length><b/>5"), "only text"},
		"too short":          {change("<length>5", "<length>4"), "end at byte 5"},
		"no such partition":  {change("<partition>b", "<partition>c"), `extent 1: there is no partition "c"`},
		"no block":           {change("<startblock>9</startblock>", ""), "extent 1: <startblock> is missing"},
		"block overflow":     {change("<startblock>9", "<startblock>9223372036854775807"), "behind every possible block"},
		"offset overflow":    {change("<byteoffset>0", "<byteoffset>9223372036854775807"), "behind every possible block"},
		"overlap":            {index(file("a", "9", extents([4]string{"3", "9", "0", "5"}, [4]string{"0", "8", "0", "4"}))), "two extents have the byte 3"},
		"same file twice":    {index(file("a", "0", "") + file("a", "0", "")), `"a" is there twice`},
		"file and folder":    {index(file("a", "0", "") + "<directory><name>a</name><contents>" + file("b", "0", "") + "</contents></directory>"), "a file and a folder"},
		"no name":            {change("<name>a</name>", ""), "<name> is missing"},
		"empty name":         {change("<name>a", "<name>"), "is no name"},
		"parent folder":      {change("<name>a", "<name>.."), "is no name"},
		"slash":              {change("<name>a", "<name>a/b"), "is no name"},
		"not UTF-8":          {change("<name>a", `<name percentencoded="true">%FF`), "not UTF-8"},
		"folder without":     {index("<directory><contents/></directory>"), "before its name"},
		"long path":          {change("<name>a", "<name>"+strings.Repeat("a", maxPath+1)), "is longer than 4096 bytes"},
		"long text":          {change("<name>a", "<name>"+strings.Repeat("a", maxToken*2)), "longer than"},
		"text in pieces":     {change("<name>a", "<name>"+strings.Repeat(strings.Repeat("a", 1000)+"<!-- -->", maxToken/1000+1)), "longer than"},
		"deep":               {index(strings.Repeat("<directory><name>a</name><contents>", maxDepth)), "inside each other"},
		"deep and unknown":   {index(strings.Repeat("<x>", maxDepth)), "inside each other"},
		"endless attributes": {change("<name>a", "<name "+strings.Repeat(`a="b" `, maxToken/3)+">a"), "longer than"},
	} {
		ix, err := Parse(strings.NewReader(c.xml), sample)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, %v, want an error with %q", name, ix, err, c.want)
		} else if len(err.Error()) > 500 {
			t.Errorf("%s: an error of %d bytes", name, len(err.Error()))
		}
	}
}

func TestRefusesAnIndexWithTooMuch(t *testing.T) {
	t.Parallel()
	p := newParser(strings.NewReader(index(file("a", "0", ""))))
	p.label, p.entries = sample, maxEntries
	if err := p.index(); err == nil || !strings.Contains(err.Error(), "entries") {
		t.Errorf("entries: %v", err)
	}
	p = newParser(strings.NewReader(index(file("a", "0", ""))))
	p.label, p.pathBytes = sample, maxPathBytes
	if err := p.index(); err == nil || !strings.Contains(err.Error(), "its paths") {
		t.Errorf("paths: %v", err)
	}
	if _, err := (&limited{r: strings.NewReader("x"), total: maxBytes + 1}).Read(make([]byte, 1)); err == nil {
		t.Error("no limit for the size")
	}
}

func TestRefusesALabelThatIsNotEnough(t *testing.T) {
	t.Parallel()
	for name, l := range map[string]Label{
		"nothing":        {},
		"no block size":  {UUID: uuid, Partition: "a", Index: "a", Data: "b"},
		"one partition":  {UUID: uuid, Partition: "a", Index: "a", Data: "a", BlockSize: 4096},
		"another letter": {UUID: uuid, Partition: "c", Index: "a", Data: "b", BlockSize: 4096},
	} {
		if _, err := Parse(strings.NewReader(index("")), l); err == nil {
			t.Errorf("%s: Parse took it", name)
		}
		if _, err := NewTape(&memory{}, l); err == nil {
			t.Errorf("%s: NewTape took it", name)
		}
	}
	for _, size := range []string{"", "x", "-1", "512", "1048577"} {
		l, err := ParseLabel([]byte("<ltfslabel><blocksize>" + size + "</blocksize></ltfslabel>\x00"))
		if err != nil || l.BlockSize != 0 {
			t.Errorf("block size %q: %+v, %v", size, l, err)
		}
	}
}

// Whatever is in an index, its files can be read or fail, without a panic.
func FuzzParse(f *testing.F) {
	m := realTape(f)
	f.Add(m.last(f))
	f.Add([]byte(index(file("a", "9", extents([4]string{"4", "7", "4095", "5"}, [4]string{"0", "8", "0", "4"})))))
	label := m.label(f)
	f.Fuzz(func(t *testing.T, b []byte) {
		_, _, _ = Beginning(b)
		_, _ = ParseLabel(b)
		label := label
		if !bytes.Contains(b, []byte(label.UUID)) {
			label.UUID = uuid
		}
		ix, err := Parse(bytes.NewReader(b), label)
		if err != nil {
			return
		}
		r, err := NewTape(m, label)
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range ix.Files {
			for _, offset := range []int64{0, file.Size / 2, file.Size} {
				in, err := r.Open(file, offset, min(file.Size-offset, 10000))
				if err != nil {
					t.Fatal(fmt.Errorf("%q: %w", file.Path, err))
				}
				_, _ = io.Copy(io.Discard, in)
			}
		}
	})
}
