package summary

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"path/filepath"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

var smallLimits = Limits{Bytes: 64 << 10, Entries: 5, Line: 1000, Picture: 600, ViewFiles: 3, ViewBytes: 1000}

func seeds(t testing.TB) [][]byte {
	entry := `{"path":"films/Żółć (1927)","title":"A\u202e\n","subtitle":"b","year":1927,"description":"c\r\nd","picture":"pictures/1","tags":["a"],` +
		`"fields":{"a":"b","c":[1,"2"],"d":1e3},"links":{"a":"https://a.example/"},"group":" \u2028g","edition":"\u202eh\n"}`
	good := lines(strings.TrimSuffix(goodHeader, "}")+`,"entry":{"one":"a","many":"b"},"fields":[{"name":"a","label":"b","filter":true}]}`,
		entry, `{"path":"b/c","picture":"pictures/2","year":2e3}`, `{"path":"../b"}`, strings.Repeat("x", 2000))
	index := file("view/index.html", "<!DOCTYPE html>")
	whole := archive(t, good, file("pictures/1", "\xff\xd8\xff"), file("pictures/2", strings.Repeat("x", 700)), index, file("view/a/b.js", "x"), file("x", "y"))
	return [][]byte{
		whole,
		whole[:len(whole)-1024],
		archive(t, good, file("pictures/../../x", "x"), index),
		archive(t, good, file("pictures/"+strings.Repeat("ż", 120), "x")),
		archive(t, good, member{Header: tar.Header{Name: "pictures/1", Linkname: "x", Typeflag: tar.TypeSymlink}}),
		archive(t, lines(goodHeader), index, member{Header: tar.Header{Name: "view/", Typeflag: tar.TypeDir}}),
		archive(t, good, member{tar.Header{Name: "pictures/1", PAXRecords: map[string]string{"SCHILY.xattr.user.x": "y", "comment": "z"}}, "x"}),
	}
}

// survives reads a stream and fails if the reader hands out something that breaks a rule,
// or reads more than it may. repair makes the headers valid again, because hardly anything
// gets past a wrong checksum.
func survives(t testing.TB, stream []byte, repair bool) {
	if repair {
		for at := 0; at+512 <= len(stream); at += 512 {
			if string(stream[at+257:at+262]) == "ustar" {
				fixChecksum(stream[at : at+512])
			}
		}
	}
	in := &counting{in: bytes.NewReader(stream)}
	entries, files, viewFiles := 0, map[string]bool{}, 0
	var viewBytes int64
	counts, err := ReadBundle(t.Context(), in, smallLimits, Handler{
		Entry: func(line int, e Entry) error {
			entries++
			if why := broken(e); why != "" {
				t.Errorf("line %d: %s: %+v", line, why, e)
			}
			return nil
		},
		File: func(name string, size int64, content io.Reader) error {
			n, err := io.Copy(io.Discard, content)
			isPicture := strings.HasPrefix(name, "pictures/") && strings.Count(name, "/") == 1
			switch {
			case err == nil && n != size, n > size:
				t.Errorf("%q has %d bytes and not %d", name, n, size)
			case files[name]:
				t.Errorf("%q came twice", name)
			case !filepath.IsLocal(name) || !utf8.ValidString(name) || strings.ContainsAny(name, "\\\x00") || filepath.Clean(name) != name || len(name) > 255:
				t.Errorf("%q is no good name", name)
			case isPicture && n > smallLimits.Picture:
				t.Errorf("a picture has %d bytes", n)
			case !isPicture && !strings.HasPrefix(name, "view/"):
				t.Errorf("%q is neither a picture nor of the view", name)
			}
			files[name] = true
			if !isPicture {
				viewFiles++
				viewBytes += n
			}
			return err
		},
		Problem: func(p Problem) {
			if text := p.String(); !utf8.ValidString(text) || strings.ContainsFunc(text, unicode.IsControl) || len(text) > 1000 {
				t.Errorf("this is no message for anybody: %q", text)
			}
		},
	})
	if err != nil && (!utf8.ValidString(err.Error()) || strings.ContainsFunc(err.Error(), unicode.IsControl) || len(err.Error()) > 1000) {
		t.Errorf("this is no message for anybody: %q", err)
	}
	if in.n > smallLimits.Bytes || counts.Bytes != in.n || entries > smallLimits.Entries || viewFiles > smallLimits.ViewFiles || viewBytes > smallLimits.ViewBytes {
		t.Errorf("the limits %+v are broken: %d bytes read, %d entries, %d files with %d bytes in the view", smallLimits, in.n, entries, viewFiles, viewBytes)
	}
}

// broken says which rule of docs/exporters.md an entry breaks. It has its own words for
// them, so that a mistake in the reader is not here too.
func broken(e Entry) string {
	text := func(s string, limit int) bool {
		return len(s) <= limit && utf8.ValidString(s) && s == strings.TrimSpace(s) && !strings.ContainsFunc(s, func(r rune) bool {
			return r != '\n' && unicode.IsControl(r) || strings.ContainsRune("\u2028\u2029\u202a\u202b\u202c\u202d\u202e\u2066\u2067\u2068\u2069", r)
		})
	}
	line := func(s string, limit int) bool { return s != "" && text(s, limit) && !strings.Contains(s, "\n") }
	name := func(s string) bool { return fieldName.MatchString(s) && len(s) <= 32 }
	// A path has no limit for its parts in filepath.
	for part := range strings.SplitSeq(e.Path, "/") {
		if part == "" || part == "." || part == ".." || len(part) > 255 {
			return "path"
		}
	}
	if len(e.Path) > 4096 || !utf8.ValidString(e.Path) || strings.ContainsAny(e.Path, "\\\x00") {
		return "path"
	}
	if !line(e.Title, 300) || e.Subtitle != "" && !line(e.Subtitle, 300) || e.Group != "" && !line(e.Group, 300) || e.Edition != "" && !line(e.Edition, 300) || !text(e.Description, 8000) {
		return "a text"
	}
	if e.Year < 0 || e.Year > 9999 {
		return "year"
	}
	if rest, ok := strings.CutPrefix(e.Picture, "pictures/"); e.Picture != "" && (!ok || rest == "" || strings.Contains(rest, "/")) {
		return "picture"
	}
	if len(e.Tags) > 32 || len(e.Fields) > 32 || len(e.Links) > 8 {
		return "too many"
	}
	for _, tag := range e.Tags {
		if !line(tag, 100) {
			return "tag"
		}
	}
	for key, value := range e.Fields {
		good := name(key)
		switch v := value.(type) {
		case string:
			good = good && line(v, 500)
		case []string:
			good = good && len(v) > 0 && len(v) <= 32
			for _, s := range v {
				good = good && line(s, 500)
			}
		case float64:
		default:
			good = false
		}
		if !good {
			return "field " + key
		}
	}
	for label, address := range e.Links {
		if !line(label, 100) || !line(address, 2000) || !strings.HasPrefix(address, "http://") && !strings.HasPrefix(address, "https://") {
			return "link"
		}
	}
	if _, err := json.Marshal(e); err != nil {
		return err.Error()
	}
	return ""
}

// To look for something new: go test -run=- -fuzz=FuzzReadBundle ./internal/summary. What
// it finds goes into testdata/fuzz, which every test run reads.
func FuzzReadBundle(f *testing.F) {
	for _, s := range seeds(f) {
		f.Add(s, true)
		f.Add(s, false)
	}
	f.Fuzz(func(t *testing.T, stream []byte, repair bool) { survives(t, bytes.Clone(stream), repair) })
}

// go test runs a fuzz test only with its seeds. This damages them in some thousand ways,
// always the same ones, so that make ci looks at more than that.
func TestDamagedBundles(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	snippets := []string{"\x00", "\n", `"`, "{", "}", "[", "\\", "\xff", "../", "/", "1e999", "null", `\ud800`, `\u0000`, "\u2028", "77777777777", "S", "x", "L", "ustar", "GNU.sparse.map"}
	all := seeds(t)
	for n := range 4000 {
		stream := bytes.Clone(all[r.IntN(len(all))])
		for range 1 + r.IntN(4) {
			at, snippet := r.IntN(len(stream)), snippets[r.IntN(len(snippets))]
			if len(stream) >= 1024 && r.IntN(3) == 0 {
				at = r.IntN(len(stream)/512-1) * 512 // in a header or at the beginning of a file
				at += []int{0, 124, 156, 257}[r.IntN(4)]
			}
			switch r.IntN(5) {
			case 0:
				stream = stream[:at+1]
			case 1:
				stream[at] ^= 1 << r.IntN(8)
			default:
				copy(stream[at:], snippet)
			}
		}
		survives(t, stream, n%4 != 0)
		if t.Failed() {
			t.Fatalf("number %d", n)
		}
	}
	// The same for single lines, which the headers around them do not protect.
	entry := []byte(`{"path":"a/b","title":"c\n","year":1927,"tags":["d","e"],"picture":"pictures/f","fields":{"g":"h","i":[1],"j":-2e3},"links":{"k":"http://l.example/"}}`)
	for n := range 20000 {
		line := bytes.Clone(entry)
		for range 1 + r.IntN(3) {
			at := r.IntN(len(line))
			line = fmt.Appendf(bytes.Clone(line[:at]), "%s%s", snippets[r.IntN(len(snippets))], line[min(len(line), at+r.IntN(3)):])
		}
		if e, err := parseEntry(line); err == nil {
			if why := broken(e); why != "" {
				t.Fatalf("number %d: %s breaks the rule of %s", n, line, why)
			}
		}
	}
}
