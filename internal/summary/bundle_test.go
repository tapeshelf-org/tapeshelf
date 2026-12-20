package summary

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"iter"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

const goodHeader = `{"format":"tapeshelf-summary","version":1,"exporter":{"name":"test"}}`

// member is a file in a tar. One without a Typeflag is an ordinary one.
type member struct {
	tar.Header
	content string
}

func file(name, content string) member { return member{tar.Header{Name: name}, content} }

func lines(text ...string) member { return file(entriesFile, strings.Join(text, "\n")) }

// archive returns a whole tar stream.
func archive(t testing.TB, members ...member) []byte {
	t.Helper()
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	for _, m := range members {
		if m.Typeflag == 0 {
			m.Typeflag, m.Mode = tar.TypeReg, 0o644
		}
		m.Size = int64(len(m.content))
		if err := w.WriteHeader(&m.Header); err != nil {
			t.Fatalf("%s: %v", m.Name, err)
		}
		if _, err := io.WriteString(w, m.content); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// got is everything that ReadBundle hands out.
type got struct {
	header   Header
	entries  []Entry
	files    map[string]string
	problems []string
	counts   Counts
}

func (g *got) handler() Handler {
	g.files = map[string]string{}
	return Handler{
		Header: func(h Header) error { g.header = h; return nil },
		Entry:  func(_ int, e Entry) error { g.entries = append(g.entries, e); return nil },
		File: func(name string, size int64, content io.Reader) error {
			text, err := io.ReadAll(content)
			if err == nil && int64(len(text)) != size {
				err = fmt.Errorf("%s has %d bytes and not %d", name, len(text), size)
			}
			g.files[name] = string(text)
			return err
		},
		Problem: func(p Problem) { g.problems = append(g.problems, p.String()) },
	}
}

func readLimited(t testing.TB, stream []byte, limits Limits) (*got, error) {
	t.Helper()
	var g got
	var err error
	g.counts, err = ReadBundle(t.Context(), bytes.NewReader(stream), limits, g.handler())
	return &g, err
}

func read(t testing.TB, members ...member) (*got, error) {
	t.Helper()
	return readLimited(t, archive(t, members...), DefaultLimits())
}

func wantRefused(t *testing.T, err error, text string) {
	t.Helper()
	if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), text) {
		t.Errorf("the error is %v, want that it was refused with %q", err, text)
	}
}

func TestReadBundle(t *testing.T) {
	g, err := read(t,
		member{Header: tar.Header{Name: "./", Typeflag: tar.TypeDir}},
		lines(`{"format":"tapeshelf-summary","version":1,"exporter":{"name":"romm","version":"0.1"},"generated_at":"2026-12-18T20:00:00+01:00",`+
			`"entry":{"one":"game","many":"games"},"fields":[{"name":"platform","label":"Platform","filter":true},{"name":"size","detail":true}],"new":[1]}`,
			`{"path":"games/Golden Sun (Europe).gba","title":"Golden Sun","subtitle":"GBA","year":2001.0,"description":"One\r\ntwo","picture":"pictures/1.png",`+
				`"tags":["a",""],"fields":{"platform":"GBA","genre":["RPG"],"rating":88,"x":null},"links":{"RomM":"https://romm.example/rom/1"},"new":{"a":1}}`,
			"", `{"path":"games/Tomba!","title":null,"picture":"pictures/2.png"}`, ""),
		member{Header: tar.Header{Name: "pictures/", Typeflag: tar.TypeDir}},
		file("view/index.html", "<!DOCTYPE html>"),
		file("pictures/1.png", "one"),
		file("pictures/3.png", "three"),
		file("later.txt", "something"),
		file("view/a/b.js", "b"),
	)
	if err != nil {
		t.Fatal(err)
	}
	if want := (Header{
		Format: "tapeshelf-summary", Version: 1, Exporter: Program{"romm", "0.1"}, GeneratedAt: time.Date(2026, 12, 18, 19, 0, 0, 0, time.UTC),
		Entry: Noun{"game", "games"}, Fields: []Field{{"platform", "Platform", true, false}, {"size", "size", false, true}},
	}); !reflect.DeepEqual(g.header, want) {
		t.Errorf("the header is %+v, want %+v", g.header, want)
	}
	if want := []Entry{{
		Path: "games/Golden Sun (Europe).gba", Title: "Golden Sun", Subtitle: "GBA", Year: 2001, Description: "One\ntwo", Picture: "pictures/1.png",
		Tags: []string{"a"}, Fields: map[string]any{"platform": "GBA", "genre": []string{"RPG"}, "rating": 88.0},
		Links: map[string]string{"RomM": "https://romm.example/rom/1"},
	}, {Path: "games/Tomba!", Title: "Tomba!", Picture: "pictures/2.png"}}; !reflect.DeepEqual(g.entries, want) {
		t.Errorf("the entries are %+v, want %+v", g.entries, want)
	}
	if want := map[string]string{"view/index.html": "<!DOCTYPE html>", "pictures/1.png": "one", "view/a/b.js": "b"}; !maps.Equal(g.files, want) {
		t.Errorf("the files are %q, want %q", g.files, want)
	}
	if want := []string{"line 4: its picture is not in the bundle"}; !slices.Equal(g.problems, want) {
		t.Errorf("the problems are %q, want %q", g.problems, want)
	}
	if want := (Counts{Entries: 2, Pictures: 1, PictureBytes: 3, Unused: 1, NoPicture: 1, ViewFiles: 2, ViewBytes: 16, Bytes: g.counts.Bytes}); g.counts != want {
		t.Errorf("the counts are %+v, want %+v", g.counts, want)
	}
}

// What is wrong with the structure refuses the bundle.
func TestRefused(t *testing.T) {
	good := lines(goodHeader, `{"path":"a","picture":"pictures/1"}`)
	link := func(name string, kind byte) member {
		return member{Header: tar.Header{Name: name, Linkname: "/etc/passwd", Typeflag: kind}}
	}
	for name, c := range map[string]struct {
		members []member
		want    string
	}{
		"nothing":                     {nil, "has no file summary.jsonl"},
		"only a folder":               {[]member{{Header: tar.Header{Name: "pictures/", Typeflag: tar.TypeDir}}}, "has no file summary.jsonl"},
		"summary.jsonl is not first":  {[]member{file("pictures/1", "x"), good}, `first file is "pictures/1"`},
		"a Mac has put a file first":  {[]member{file("._summary.jsonl", "x"), good}, `first file is "._summary.jsonl"`},
		"a name that begins with ./":  {[]member{file("./summary.jsonl", goodHeader)}, "empty part"},
		"summary.jsonl twice":         {[]member{good, good}, "there twice"},
		"a picture twice":             {[]member{good, file("pictures/1", "x"), file("pictures/1", "y")}, "there twice"},
		"a symbolic link":             {[]member{good, link("pictures/1", tar.TypeSymlink)}, "is a link"},
		"a hard link":                 {[]member{good, link("pictures/1", tar.TypeLink)}, "is a link"},
		"a link as summary.jsonl":     {[]member{link("summary.jsonl", tar.TypeSymlink)}, "is a link"},
		"a device":                    {[]member{good, link("pictures/1", tar.TypeChar)}, "neither a file nor a folder"},
		"a pipe":                      {[]member{good, link("pictures/1", tar.TypeFifo)}, "neither a file nor a folder"},
		"an absolute name":            {[]member{good, file("/etc/passwd", "x")}, `begins with "/"`},
		"a name that leads out":       {[]member{good, file("pictures/../../x", "x")}, "empty part"},
		"a name that ends in ..":      {[]member{good, file("view/..", "x")}, "empty part"},
		"a name with an empty part":   {[]member{good, file("pictures//x", "x")}, "empty part"},
		"a name with a backslash":     {[]member{good, file(`pictures/..\..\x`, "x")}, "backslash"},
		"a name that is not UTF-8":    {[]member{good, file("pictures/\xff", "x")}, "not UTF-8"},
		"a name with a line break":    {[]member{good, file("pictures/a\nb", "x")}, "control characters"},
		"a name that is too long":     {[]member{good, file("pictures/"+strings.Repeat("a", 247), "x")}, "has 256 bytes"},
		"a folder in pictures":        {[]member{good, file("pictures/a/b", "x")}, "in a folder below"},
		"a view without an index":     {[]member{good, file("view/app.js", "x")}, "has no index.html"},
		"an index in capital letters": {[]member{good, file("view/Index.html", "x")}, "has no index.html"},
		"a view with data.js":         {[]member{good, file("view/Data.js", "x")}, "for its own files"},
		"a view with pictures-001.js": {[]member{good, file("view/pictures-001.js", "x")}, "for its own files"},
		"a hidden file in a view":     {[]member{good, file("view/.git", "x")}, "letters a to z"},
		"a space in a view":           {[]member{good, file("view/a b", "x")}, "letters a to z"},
		"a dot at the end":            {[]member{good, file("view/a.", "x")}, "letters a to z"},
		"a letter of another kind":    {[]member{good, file("view/ż", "x")}, "letters a to z"},
		"nearly the same name":        {[]member{good, file("view/A.js", "x"), file("view/a.js", "y")}, "other capital letters"},
		"a file that is a folder":     {[]member{good, file("view/a", "x"), file("view/A/b", "y")}, "also a file"},
		"a folder that is a file":     {[]member{good, file("view/a/b", "x"), file("view/a", "y")}, "there twice"},

		"an empty summary.jsonl":       {[]member{lines("", " ", "")}, "summary.jsonl is empty"},
		"a header that is no JSON":     {[]member{lines("path,title")}, "not a JSON object"},
		"a header that is null":        {[]member{lines("null")}, "not a JSON object"},
		"a header that is a list":      {[]member{lines("[]")}, "not a JSON object"},
		"another format":               {[]member{lines(`{"format":"x","version":1}`)}, `format is not "tapeshelf-summary"`},
		"a key in capital letters":     {[]member{lines(`{"Format":"tapeshelf-summary","version":1}`)}, "format is not"},
		"a newer version":              {[]member{lines(`{"format":"tapeshelf-summary","version":2,"exporter":7}`)}, "version is not 1"},
		"no version":                   {[]member{lines(`{"format":"tapeshelf-summary"}`)}, "version is not 1"},
		"no exporter":                  {[]member{lines(`{"format":"tapeshelf-summary","version":1}`)}, "name is missing"},
		"an exporter without a name":   {[]member{lines(`{"format":"tapeshelf-summary","version":1,"exporter":{"name":" "}}`)}, "name is missing"},
		"no entry can be used":         {[]member{lines(goodHeader, "{}", "{}")}, "none of its 2 entries can be used; line 2: path is missing"},
		"a wrong time":                 {[]member{header(`"generated_at":"yesterday"`)}, "generated_at is not a time"},
		"a name of an entry":           {[]member{header(`"entry":{"one":1}`)}, "entry: one is not a text"},
		"fields that are no list":      {[]member{header(`"fields":{}`)}, "fields is not a list"},
		"a field without a name":       {[]member{header(`"fields":[{}]`)}, "fields, number 1: name is not a name"},
		"a field that is null":         {[]member{header(`"fields":[null]`)}, "number 1: it is not a JSON object"},
		"a field twice":                {[]member{header(`"fields":[{"name":"a"},{"name":"a"}]`)}, "number 2: name a is there twice"},
		"a filter that is a text":      {[]member{header(`"fields":[{"name":"a","filter":"yes"}]`)}, "filter is not true or false"},
		"a label that is too long":     {[]member{header(`"fields":[{"name":"a","label":"` + strings.Repeat("x", 101) + `"}]`)}, "label has 101 bytes"},
		"more fields than allowed":     {[]member{header(`"fields":[` + strings.Repeat(`{"name":"a"},`, 32) + `{"name":"b"}]`)}, "has 33 of them"},
		"a header that is too long":    {[]member{header(`"x":"` + strings.Repeat("x", 64<<10) + `"`)}, "more than 65536 bytes"},
		"a header that is not UTF-8":   {[]member{header("\"x\":\"\xff\"")}, "not UTF-8"},
		"a header with too much after": {[]member{lines(goodHeader + goodHeader)}, "not a JSON object"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := read(t, c.members...)
			wantRefused(t, err, c.want)
		})
	}
}

// header is a summary.jsonl with more keys in its header.
func header(more string) member {
	return lines(strings.TrimSuffix(goodHeader, "}") + "," + more + "}")
}

// What a tar can have that only looks strange.
func TestAccepted(t *testing.T) {
	good := lines(goodHeader, `{"path":"a","picture":"pictures/`+strings.Repeat("ż", 120)+`"}`)
	long := file("pictures/"+strings.Repeat("ż", 120), "x") // needs a pax header
	for name, members := range map[string][]member{
		"pax":              {good, long},
		"gnu":              {good, {tar.Header{Name: long.Name, Format: tar.FormatGNU}, "x"}},
		"a header for all": {{Header: tar.Header{Typeflag: tar.TypeXGlobalHeader, PAXRecords: map[string]string{"comment": "x"}}}, good, long},
		"attributes":       {good, {tar.Header{Name: long.Name, PAXRecords: map[string]string{"SCHILY.xattr.user.x": "y"}}, "x"}},
		"no entries":       {lines(goodHeader)},
		"no end of line":   {file(entriesFile, goodHeader+"\r\n"+`{"path":"a"}`)},
	} {
		t.Run(name, func(t *testing.T) {
			g, err := read(t, members...)
			if err != nil || len(g.problems) > 0 {
				t.Errorf("error %v, problems %q", err, g.problems)
			}
			if len(members) > 1 && len(g.files) != 1 {
				t.Errorf("files %q, want the picture", g.files)
			}
		})
	}
}

// Each limit, with a bundle that just keeps to it and one that does not.
func TestLimits(t *testing.T) {
	limits := Limits{Bytes: 1 << 20, Entries: 3, Line: 100, Picture: 10, ViewFiles: 2, ViewBytes: 10}
	entry := func(n int) string { return fmt.Sprintf(`{"path":"%d","picture":"pictures/%d"}`, n, n) }
	long := func(n int) string { return entry(1) + strings.Repeat(" ", n-len(entry(1))-1) + "x" }
	index := file("view/index.html", "12345")
	whole := archive(t, lines(goodHeader, entry(1)))

	for name, c := range map[string]struct {
		good, bad []member
		refused   string
	}{
		"entries":       {[]member{lines(goodHeader, entry(1), "{}", entry(3))}, []member{lines(goodHeader, entry(1), "{}", entry(3), entry(4))}, "more than 3 entries"},
		"files in view": {[]member{lines(goodHeader), index, file("view/a", "")}, []member{lines(goodHeader), index, file("view/a", ""), file("view/b", "")}, "more than 2 files"},
		"bytes in view": {[]member{lines(goodHeader), index, file("view/a", "12345")}, []member{lines(goodHeader), index, file("view/a", "123456")}, "more than 10 bytes"},
	} {
		if _, err := readLimited(t, archive(t, c.good...), limits); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		_, err := readLimited(t, archive(t, c.bad...), limits)
		wantRefused(t, err, c.refused)
	}

	limits.Bytes = int64(len(whole))
	if g, err := readLimited(t, whole, limits); err != nil || g.counts.Bytes != limits.Bytes {
		t.Errorf("a bundle of %d bytes: %v, and %d were read", limits.Bytes, err, g.counts.Bytes)
	}
	limits.Bytes--
	_, err := readLimited(t, whole, limits)
	wantRefused(t, err, fmt.Sprintf("more than %d bytes", limits.Bytes))
	limits.Bytes = 1 << 20

	// The length of a line concerns only its entry, whatever it is.
	for _, c := range []struct {
		line string
		want string
	}{
		{long(100), "line 3: it is not a JSON object"},
		{long(101), "line 3: it has more than 100 bytes"},
		{long(5000), "line 3: it has more than 100 bytes"},
		{long(1 << 18), "line 3: it has more than 100 bytes"},
	} {
		for _, after := range []string{"\n" + entry(3), ""} {
			g, err := readLimited(t, archive(t, lines(goodHeader, entry(2), c.line+after)), limits)
			if err != nil || len(g.problems) == 0 || g.problems[0] != c.want || len(g.entries) != 1+min(len(after), 1) {
				t.Errorf("a line of %d bytes: %v, %q, %d entries", len(c.line), err, g.problems, len(g.entries))
			}
		}
	}

	g, err := readLimited(t, archive(t, lines(goodHeader, entry(1), entry(2)), file("pictures/1", "1234567890"), file("pictures/2", "12345678901")), limits)
	if want := []string{"pictures/2: the picture has 11 bytes, and 10 are allowed"}; err != nil || !slices.Equal(g.problems, want) || len(g.files) != 1 {
		t.Errorf("pictures: %v, %q, %d files", err, g.problems, len(g.files))
	}
}

func TestWrongStreams(t *testing.T) {
	whole := archive(t, lines(goodHeader, `{"path":"a","picture":"pictures/1"}`), file("pictures/1", strings.Repeat("x", 1024)), file("later", strings.Repeat("\x00", 2048)))
	end := len(whole) - 1024
	var zipped bytes.Buffer
	z := gzip.NewWriter(&zipped)
	z.Write(whole)
	z.Close()

	for name, c := range map[string]struct {
		stream []byte
		want   string
	}{
		"nothing":             {nil, "is empty"},
		"gzip":                {zipped.Bytes(), "compressed with gzip"},
		"zstd":                {append([]byte("\x28\xb5\x2f\xfd"), whole...), "compressed with zstd"},
		"HTML":                {[]byte("<!DOCTYPE html><title>404</title>"), `not a tar stream; it begins with "<!DOCTYPE ht"`},
		"more HTML":           {[]byte(strings.Repeat("<!DOCTYPE html>", 100)), "not a tar stream"},
		"half of a header":    {whole[:700], "ends in the middle"},
		"no end":              {whole[:end], "ends in the middle"},
		"half of the end":     {whole[:end+512], "ends in the middle"},
		"most of the end":     {whole[:end+1023], "ends in the middle"},
		"between two files":   {whole[:512+512], "ends in the middle"},
		"in a picture":        {whole[:512+512+512+100], "ends in the middle"},
		"garbage in it":       {slices.Concat(whole[:1024], bytes.Repeat([]byte("x"), 512), whole[1024:]), "damaged after 1536 bytes"},
		"one block of zeros":  {slices.Concat(whole[:1024], make([]byte, 512), whole[1024:]), "damaged"},
		"a summary cut short": {whole[:520], "ends in the middle"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := readLimited(t, c.stream, DefaultLimits())
			wantRefused(t, err, c.want)
			// The same if the last bytes come together with the end, or one by one.
			for _, in := range []io.Reader{iotest.DataErrReader(bytes.NewReader(c.stream)), iotest.OneByteReader(bytes.NewReader(c.stream))} {
				_, err := ReadBundle(t.Context(), in, DefaultLimits(), Handler{})
				wantRefused(t, err, c.want)
			}
		})
	}

	// What comes after the end does not matter, and is not read.
	broken := errors.New("nobody should read this")
	after := iotest.ErrReader(broken)
	for _, in := range []io.Reader{bytes.NewReader(whole), iotest.DataErrReader(bytes.NewReader(whole)), io.MultiReader(bytes.NewReader(whole), after)} {
		if _, err := ReadBundle(t.Context(), in, DefaultLimits(), Handler{}); err != nil {
			t.Error(err)
		}
	}
	_, err := ReadBundle(t.Context(), io.MultiReader(bytes.NewReader(whole[:end]), after), DefaultLimits(), Handler{})
	if errors.Is(err, ErrRefused) || !errors.Is(err, broken) || !strings.Contains(err.Error(), "the connection broke after") {
		t.Errorf("a broken connection = %v, want its error", err)
	}
}

// block is a header with a size that no stream keeps to, or other fields that the package
// tar does not write.
func block(t testing.TB, name string, change func(b []byte)) []byte {
	b := archive(t, file(name, ""))[:512]
	change(b)
	fixChecksum(b)
	return b
}

func fixChecksum(b []byte) {
	copy(b[148:156], "        ")
	sum := 0
	for _, c := range b[:512] {
		sum += int(c)
	}
	copy(b[148:156], fmt.Sprintf("%06o\x00 ", sum))
}

func TestDeclaredSizes(t *testing.T) {
	first := archive(t, lines(goodHeader, `{"path":"a","picture":"pictures/1"}`))
	first = first[:len(first)-1024]
	huge := func(b []byte) { copy(b[124:136], "77777777777\x00") }
	eight := func(b []byte) { // 2^62 in binary
		copy(b[124:136], "\x80\x00\x00\x00\x40\x00\x00\x00\x00\x00\x00\x00")
	}
	zeros := func() io.Reader { return endless{} }
	limits := DefaultLimits()
	limits.Bytes = 100_000

	for name, c := range map[string]struct {
		member []byte
		want   string
	}{
		"a picture of 8 GiB":        {block(t, "pictures/1", huge), "more than 100000 bytes"},
		"a picture of 4 EiB":        {block(t, "pictures/1", eight), "more than 100000 bytes"},
		"a view of 4 EiB":           {block(t, "view/a", eight), "view/ has more than"},
		"an unknown file":           {block(t, "x", eight), "more than 100000 bytes"},
		"a sparse file of GNU":      {block(t, "pictures/1", func(b []byte) { b[156] = 'S'; copy(b[257:], "ustar  \x00"); huge(b[0:]) }), ""},
		"a pax header that is long": {block(t, "x", func(b []byte) { b[156] = 'x'; huge(b) }), ""},
	} {
		read := &counting{in: io.MultiReader(bytes.NewReader(first), bytes.NewReader(c.member), zeros())}
		_, err := ReadBundle(t.Context(), read, limits, Handler{File: func(_ string, _ int64, in io.Reader) error {
			_, err := io.Copy(io.Discard, in)
			return err
		}})
		t.Logf("%s: %v", name, err)
		wantRefused(t, err, c.want)
		if read.n > limits.Bytes {
			t.Errorf("%s: %d bytes were read, and %d are allowed", name, read.n, limits.Bytes)
		}
	}

	// A sparse file in the pax format, which looks like an ordinary one.
	sparse := archive(t, lines(goodHeader, `{"path":"a","picture":"pictures/1"}`),
		member{tar.Header{Name: "pictures/1", PAXRecords: map[string]string{"TAPE.sparse.major": "1"}}, "0\n"})
	sparse = bytes.ReplaceAll(sparse, []byte("TAPE.sparse.major"), []byte("GNU.sparse.xmajor"))
	_, err := readLimited(t, sparse, DefaultLimits())
	wantRefused(t, err, "sparse")
}

type endless struct{}

func (endless) Read(p []byte) (int, error) { clear(p); return len(p), nil }

type counting struct {
	in io.Reader
	n  int64
}

func (c *counting) Read(p []byte) (int, error) {
	n, err := c.in.Read(p)
	c.n += int64(n)
	return n, err
}

func TestAStreamWithoutAnEnd(t *testing.T) {
	first := archive(t, lines(goodHeader))
	folders := archive(t, member{Header: tar.Header{Name: "pictures/", Typeflag: tar.TypeDir}})[:512]
	long := block(t, entriesFile, func(b []byte) { copy(b[124:136], "77777777777\x00") })
	for name, in := range map[string]io.Reader{
		"folders":  io.MultiReader(bytes.NewReader(first[:1024]), repeat(folders)),
		"a line":   io.MultiReader(bytes.NewReader(long), strings.NewReader(goodHeader+"\n"), repeat([]byte("x"))),
		"no lines": io.MultiReader(bytes.NewReader(long), strings.NewReader(goodHeader), repeat([]byte("\n"))),
		"entries":  io.MultiReader(bytes.NewReader(long), strings.NewReader(goodHeader), repeat([]byte("\n{}"))),
	} {
		limits := DefaultLimits()
		limits.Bytes = 1 << 20
		want := "more than 1048576 bytes"
		if name == "entries" {
			limits.Entries, want = 1000, "more than 1000 entries"
		}
		_, err := ReadBundle(t.Context(), in, limits, Handler{})
		wantRefused(t, err, want)
	}

	// Without a limit for the bytes, the context ends it.
	ctx, cancel := context.WithCancelCause(t.Context())
	limits := DefaultLimits()
	limits.Bytes = 1 << 60
	read := 0
	slow := readerFunc(func(p []byte) (int, error) {
		if read += copy(p, folders); read > 100*512 {
			cancel(errors.New("that was long enough"))
		}
		return len(folders), nil
	})
	if _, err := ReadBundle(ctx, io.MultiReader(bytes.NewReader(first[:1024]), slow), limits, Handler{}); err == nil || err.Error() != "that was long enough" {
		t.Errorf("after the end of the context: %v", err)
	}
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

func repeat(text []byte) io.Reader {
	at := 0
	return readerFunc(func(p []byte) (int, error) {
		for i := range p {
			p[i] = text[at%len(text)]
			at++
		}
		return len(p), nil
	})
}

func TestErrorsOfTheHandlerEndTheReading(t *testing.T) {
	stream := archive(t, lines(goodHeader, `{"path":"a","picture":"pictures/1"}`), file("pictures/1", "x"))
	full := errors.New("the disk is full")
	for name, h := range map[string]Handler{
		"header": {Header: func(Header) error { return full }},
		"entry":  {Entry: func(int, Entry) error { return full }},
		"file":   {File: func(string, int64, io.Reader) error { return full }},
	} {
		if _, err := ReadBundle(t.Context(), bytes.NewReader(stream), DefaultLimits(), h); err != full {
			t.Errorf("%s: %v, want the error of the handler", name, err)
		}
	}
	// If the stream ends while a file is read, the handler only knows that its copy failed.
	cut := stream[:len(stream)-1024-512]
	_, err := ReadBundle(t.Context(), io.MultiReader(bytes.NewReader(cut), iotest.ErrReader(io.ErrUnexpectedEOF)), DefaultLimits(), Handler{
		File: func(_ string, _ int64, in io.Reader) error {
			_, err := io.Copy(io.Discard, in)
			return errors.Join(errors.New("cannot write"), err)
		},
	})
	wantRefused(t, err, "ends in the middle")
}

func TestThePathThatIsThereTwice(t *testing.T) {
	g, err := read(t, lines(goodHeader, `{"path":"a","title":"1"}`, `{"path":"b"}`, `{"path":"a","title":"2"}`))
	if err != nil || len(g.entries) != 3 || g.entries[2].Title != "2" {
		t.Errorf("%v, entries %+v", err, g.entries)
	}
	if want := []string{"line 2: line 4 has the same path, and replaces it"}; !slices.Equal(g.problems, want) {
		t.Errorf("the problems are %q, want %q", g.problems, want)
	}
}

func TestWriteEntries(t *testing.T) {
	g, err := read(t, lines(
		strings.TrimSuffix(goodHeader, "}")+`,"generated_at":"2026-12-18T19:00:00Z","fields":[{"name":"a","label":"Ż","filter":true,"detail":true}]}`,
		`{"path":"a\nb <&> \u2028 `+"\u202e"+`","title":"Q&A <1> \"x\" żółć","year":9999,"description":"a\n\n b\\n","picture":"pictures/1",`+
			`"tags":["x"],"fields":{"a":"b","n":-1.5e-7,"big":1e300,"l":["1","2"]},"links":{"a":"http://a.example/?q=<>&x"}}`,
		`{"path":"c"}`))
	if err != nil || len(g.entries) != 2 {
		t.Fatal(err, g.problems)
	}
	each := func(entries []Entry, after error) iter.Seq2[Entry, error] {
		return func(yield func(Entry, error) bool) {
			for _, e := range entries {
				if !yield(e, nil) {
					return
				}
			}
			if after != nil {
				yield(Entry{}, after)
			}
		}
	}
	var b strings.Builder
	h := g.header
	h.Format, h.Version = "", 0 // it sets them itself
	h.Collection, h.Tape = &Named{"films", "Films"}, &Named{"T007", "Films Vol. 1"}
	if err := WriteEntries(&b, h, each(g.entries, nil)); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{`"title":"Q&A <1> \"x\" żółć"`, `"collection":{"id":"films","name":"Films"},"tape":{"id":"T007","name":"Films Vol. 1"}`} {
		if !strings.Contains(b.String(), text) {
			t.Errorf("there is no %s in\n%s", text, &b)
		}
	}
	again, err := read(t, file(entriesFile, b.String()))
	if err != nil || !reflect.DeepEqual(again.entries, g.entries) || !reflect.DeepEqual(again.header, g.header) {
		t.Errorf("%v; after writing and reading it is\n%+v\nwant\n%+v", err, again, g)
	}
	gone := errors.New("the catalog is gone")
	if err := WriteEntries(io.Discard, h, each(g.entries, gone)); err != gone {
		t.Errorf("with an error in between: %v", err)
	}
}
