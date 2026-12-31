package ontape

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/filemeta"
	"github.com/tapeshelf-org/tapeshelf/internal/settings"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/summary"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/spool"
)

// summary is what a line says, without what is the same everywhere.
func inShort(l Line) string {
	text := fmt.Sprintf("%s %s v%d", l.Kind, l.Path, l.Version)
	if l.Outdated {
		text += " outdated"
	}
	if l.Name != l.Path {
		text += " in " + l.Name
	}
	if l.WrittenAs != "" {
		text += " as " + l.WrittenAs
	}
	return text
}

func TestManifest(t *testing.T) {
	t.Parallel()
	h := newHousehold(t)
	h.scan(map[string]string{"A/one": "1", "A/two": "2", "A/empty": empty, "B/big": noise(1, 3000), "B/twin": "2"})
	w := h.newTape()
	w.add("A/one", "A/empty")
	w.pack("A/two")
	w.part("B/big", 1000, 2500)
	info := w.finish()
	h.scan(map[string]string{"A/one": "new", "A/two": "", "C/moved": "2", "A/empty": "full"})
	w.add("A/one")
	w.finish()

	var got []string
	for _, l := range w.lines() {
		got = append(got, inShort(l))
		// Whatever the kind is, the bytes are where the line says.
		content, err := w.tape.ReadFile(l.Name)
		h.ok(err)
		content = content[l.Offset:][:l.Length]
		if want := map[string]string{"A/one": "1", "A/empty": ""}[l.Path]; l.Version == 1 && l.Kind == Whole && string(content) != want {
			t.Errorf("%s: %q, want %q", inShort(l), content, want)
		}
		if l.Path == "B/big" && (string(content) != h.files["B/big"][1000:2500] || l.Size != 3000 || l.PartOffset != 1000 || l.PartSHA256 != sha256.Sum256(content)) {
			t.Errorf("the part is wrong: %+v", l)
		}
		if l.Path == "B/twin" && (string(content) != "2" || l.Item != "B" || !l.Modified.Equal(h.times["B/twin"])) {
			t.Errorf("the twin is wrong: %+v", l)
		}
		if at := noon.AddDate(1, 0, 0); !l.WrittenAt.Equal(at) || !l.VerifiedAt.Equal(at.AddDate(0, 0, 1)) {
			t.Errorf("%s was written at %s and read at %s", inShort(l), l.WrittenAt, l.VerifiedAt)
		}
	}
	want := []string{
		"file A/empty v1",
		"file A/one v1 outdated",
		"pack A/two v1 in A/pack-0001.tar",
		"copy B/twin v1 in A/pack-0001.tar as A/two",
		"copy C/moved v1 in A/pack-0001.tar as A/two",
		"part B/big v1 in B/big.part-000000000001000",
		"file A/one v2 in _tapeshelf/versions/2/A/one",
	}
	if !slices.Equal(got, want) {
		t.Errorf("the manifest has\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if want := (Content{Files: 4, Bytes: 1502}); info.Content != want || info.ManifestLines != 5 {
		t.Errorf("content = %+v in %d lines, want %+v in 5", info.Content, info.ManifestLines, want)
	}
	if info.Tape != "T001" || info.Barcode != "T00001L5" || info.VolumeUUID != w.volume.Info().UUID || info.Full {
		t.Errorf("tape.json has %+v", info)
	}
}

// Every name survives, and every line is a line of text.
func TestLinesKeepEveryName(t *testing.T) {
	t.Parallel()
	var all []Line
	for i, name := range []string{
		"a", "a,b", `"quoted"`, `"`, "two\nlines", "tab\tand\r", "not UTF-8 \xff\xc0", `back\slash`, `\0101 and` + "\n", "żółw", "\ufffd", "\x7f", " ", "'",
		strings.Repeat(strings.Repeat("\xff", 255)+"/", 15) + "end",
	} {
		all = append(all,
			Line{Kind: Whole, Partition: "b", Block: 7, Length: 5, Size: 5, Name: "x", Path: name, Version: 1, Item: name, Modified: noon.Add(123456789), Owner: &filemeta.Owner{UID: 1<<32 - 1, Mode: 0o7777}},
			Line{
				Kind: Same, Partition: "a", Offset: 512, Length: 5, Size: 9, PartOffset: 4, Name: "x/y", Path: "p", WrittenAs: name, Version: int64(i),
				SHA256: Hash{1, 2, 0xff}, PartSHA256: Hash{3, 0xfe}, Outdated: true, Snapshots: catalog.SnapshotNumbers{{First: 1, Last: 1}, {First: 3, Last: 12}}, WrittenAt: noon, VerifiedAt: noon,
				Attributes: filemeta.Attributes{List: []filemeta.Attribute{{Name: "user." + name, Value: []byte(name)}, {Name: "user.empty", Value: []byte{}}}},
			})
	}
	text := appendHeader(nil)
	for _, l := range all {
		before := len(text)
		text = l.appendTo(text)
		line := string(text[before:])
		if !strings.HasSuffix(line, "\n") || odd(strings.ReplaceAll(line[:len(line)-1], `"`, "")) || strings.Count(line, `"`) != 8 {
			t.Errorf("not a line of text: %q", line)
		}
	}
	f := &Folder{Info: Info{ManifestLines: int64(len(all))}}
	var got []Line
	if err := f.lines(t.Context(), bytes.NewReader(text), func(l Line) error { got = append(got, l); return nil }); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, all) {
		t.Errorf("got  %+v\nwant %+v", got, all)
	}

	// A shell can do it too.
	for _, l := range all {
		if l.WrittenAs != "" && l.escaped() {
			out, err := exec.CommandContext(t.Context(), "sh", "-c", `printf '%b' "$1"`, "sh", escape(l.WrittenAs)).Output()
			if err != nil || string(out) != l.WrittenAs {
				t.Errorf("printf makes %q of %q, %v", out, l.WrittenAs, err)
			}
		}
	}
}

// What a tape says is not trusted.
func TestLinesOfOthers(t *testing.T) {
	t.Parallel()
	const hash = "00000000000000000000000000000000000000000000000000000000000000ff"
	line := func(kind, offset, length, size, at, hash, when, escaped, file, path string) string {
		return strings.Join([]string{kind, "b", "1", offset, length, size, at, hash, when, "", "", "1", "0", escaped, file, path, "", "", "", "", "", "", ""}, ",")
	}
	good := line("file", "0", "5", "5", "0", hash, "", "0", `"a"`, `"a"`)
	read := func(text string, n int64) (lines []Line, err error) {
		f := &Folder{Info: Info{ManifestLines: n}}
		err = f.lines(t.Context(), strings.NewReader(text), func(l Line) error { lines = append(lines, l); return nil })
		return lines, err
	}
	header := strings.Join(columns[:len(columns)-1], ",") // tape is missing, as in the first manifests

	for name, tt := range map[string]struct {
		line, want string
	}{
		"leaves the folder":       {line("file", "0", "5", "5", "0", hash, "", "0", `"a"`, `"../a"`), "cannot be in the column path"},
		"leaves it inside":        {line("file", "0", "5", "5", "0", hash, "", "0", `"a"`, `"a/../../b"`), "cannot be in the column path"},
		"absolute":                {line("file", "0", "5", "5", "0", hash, "", "0", `"a"`, `"/etc/passwd"`), "cannot be in the column path"},
		"leaves it when escaped":  {line("file", "0", "5", "5", "0", hash, "", "1", `"a"`, `"\0056\0056/a"`), "cannot be in the column path"},
		"has a zero byte":         {line("file", "0", "5", "5", "0", hash, "", "1", `"a"`, `"a\0000"`), "cannot be in the column path"},
		"is empty":                {line("file", "0", "5", "5", "0", hash, "", "0", `"a"`, `""`), "cannot be in the column path"},
		"tape file outside":       {line("file", "0", "5", "5", "0", hash, "", "0", `"../a"`, `"a"`), "cannot be in the column file"},
		"impossible on a tape":    {line("file", "0", "5", "5", "0", hash, "", "1", `"a\0012"`, `"a"`), "no file on a tape"},
		"negative":                {line("file", "-1", "5", "5", "0", hash, "", "0", `"a"`, `"a"`), "column offset"},
		"too large for a number":  {line("file", "0", "5", "99999999999999999999", "0", hash, "", "0", `"a"`, `"a"`), "column size"},
		"offset overflows":        {line("pack", "9223372036854775807", "5", "5", "0", hash, "", "0", `"a"`, `"a"`), "column offset"},
		"part outside":            {line("part", "0", "5", "9", "5", hash, "", "0", `"a"`, `"a"`), "not in a file of 9"},
		"part offset overflows":   {line("part", "0", "5", "9", "9223372036854775807", hash, "", "0", `"a"`, `"a"`), "column part_offset"},
		"larger than any file":    {line("file", "0", "1125899906842625", "1125899906842625", "0", hash, "", "0", `"a"`, `"a"`), "column length"},
		"a part of a larger file": {line("part", "0", "5", "9223372036854775807", "0", hash, "", "0", `"a"`, `"a"`), "column size"},
		"an impossible version":   {strings.Replace(good, ",,,1,0,0,", ",,,2147483649,0,0,", 1), "column version"},
		"whole file too short":    {line("file", "0", "4", "5", "0", hash, "", "0", `"a"`, `"a"`), "only 4 of 5"},
		"hash too short":          {line("file", "0", "5", "5", "0", "ff", "", "0", `"a"`, `"a"`), "column sha256"},
		"no hash":                 {line("file", "0", "5", "5", "0", "", "", "0", `"a"`, `"a"`), "column sha256"},
		"no date":                 {line("file", "0", "5", "5", "0", hash, "yesterday", "0", `"a"`, `"a"`), "column modified"},
		"no flag":                 {line("file", "0", "5", "5", "0", hash, "", "2", `"a"`, `"a"`), "column escaped"},
		"backslash":               {line("file", "0", "5", "5", "0", hash, "", "1", `"a"`, `"a\n"`), "column path"},
		"number above a byte":     {line("file", "0", "5", "5", "0", hash, "", "1", `"a"`, `"a\0777"`), "column path"},
		"quotation mark is open":  {line("file", "0", "5", "5", "0", hash, "", "0", `"a`, `a`), "quotation mark"},
		"text after a quotation":  {line("file", "0", "5", "5", "0", hash, "", "0", `"a"b`, `"a"`), "quotation mark"},
		"an owner without a mode": {strings.TrimSuffix(good, ",,,,") + "1:1,,,,", "column mode"},
		"an owner with a name":    {strings.TrimSuffix(good, ",,,,") + "nas:users,0644,,,", "column mode"},
		"a mode that is none":     {strings.TrimSuffix(good, ",,,,") + "1:1,77777,,,", "column mode"},
		"an attribute of nothing": {strings.TrimSuffix(good, ",,") + "user.a,,", "extended attribute"},
		"part hash too short":     {strings.TrimSuffix(good, ",") + "ff,", "column part_sha256"},
		"no snapshot":             {good + "first", "column snapshots"},
		"snapshots from the end":  {good + "3-1", "column snapshots"},
		"snapshots out of order":  {good + "2 1", "column snapshots"},
		"too short":               {"file,b,1", "too short"},
		"a second one":            {good, "more than 1 lines"},
	} {
		t.Run(name, func(t *testing.T) {
			text := header + "\n" + tt.line + "\n"
			if name == "a second one" {
				text += tt.line + "\n"
			}
			_, err := read(text, 1)
			if !errors.Is(err, ErrDamaged) || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %v, want %q", err, tt.want)
			}
		})
	}
	if _, err := read(header+"\n"+good+"\n", 2); !errors.Is(err, ErrDamaged) || !strings.Contains(err.Error(), "ends after line 1 of 2") {
		t.Errorf("a line is missing: %v", err)
	}
	// Each file could be there, but not all of them, and their total has to fit into the catalog.
	largest := line("copy", "0", "1125899906842624", "1125899906842624", "0", hash, "", "0", `"a"`, `"a"`) + "\n"
	if lines, err := read(header+"\n"+strings.Repeat(largest, 65), 65); !errors.Is(err, ErrDamaged) || !strings.Contains(err.Error(), "line 65: no tape") || len(lines) != 64 {
		t.Errorf("more bytes than any tape can have: %d lines, %v", len(lines), err)
	}
	if _, err := read(header+"\n"+strings.Repeat("x", maxLine+1), 1); !errors.Is(err, ErrDamaged) {
		t.Errorf("a line without an end: %v", err)
	}
	if _, err := read(strings.Replace(header, ",sha256,", ",md5,", 1)+"\n"+good+"\n", 1); !errors.Is(err, ErrDamaged) || !strings.Contains(err.Error(), `no column "sha256"`) {
		t.Errorf("a column is missing: %v", err)
	}

	// The first manifests have no owners, modes, attributes and hashes of parts.
	old := strings.Join(columns[:alwaysThere], ",") + "\n" + strings.TrimSuffix(good, ",,,,,") + "\n"
	if lines, err := read(old, 1); err != nil || len(lines) != 1 || lines[0].Path != "a" || lines[0].Owner != nil || !lines[0].Attributes.Empty() {
		t.Errorf("an old manifest: %+v, %v", lines, err)
	}
	// And a later one can have only some of them.
	some := strings.Join(slices.Concat(columns[:alwaysThere], []string{"attributes"}), ",") + "\n" + strings.TrimSuffix(good, ",,,,") + "user.a=0sYg==\n"
	if lines, err := read(some, 1); err != nil || len(lines) != 1 || lines[0].Owner != nil || lines[0].Attributes.Text() != "user.a=0sYg==" {
		t.Errorf("a manifest without owners: %+v, %v", lines, err)
	}

	// What a later version may add is no error.
	lines, err := read("colour,"+header+",mood\n"+"red,"+good+",\"a \"\"good\"\" one\"\n"+"red,hologram,?,?\n", 2)
	if err != nil || len(lines) != 1 || lines[0].Path != "a" || lines[0].Length != 5 || lines[0].SHA256.String() != hash {
		t.Errorf("new columns and kinds: %+v, %v", lines, err)
	}
}

func TestNames(t *testing.T) {
	t.Parallel()
	h := newHousehold(t)
	w := h.newTape()
	long := strings.Repeat("ł", 127)
	use := func(name string) string { w.put(name, noon, []byte("x")); return name }
	for _, tt := range []struct{ got, want string }{
		{use(w.names.File("a/b")), "a/b"},
		{w.names.File("a/c"), "a/c"},
		{w.names.File("a/c"), "a/c"}, // it was not written
		{use(w.names.File("a/b")), "_tapeshelf/versions/2/a/b"},
		{use(w.names.File("a/b")), "_tapeshelf/versions/3/a/b"},
		{use(w.names.File("a")), "_tapeshelf/versions/4/a"},         // up to 3, it is a folder
		{use(w.names.File("a/b/c")), "_tapeshelf/versions/5/a/b/c"}, // up to 4, something above is a file
		{use(w.names.Part("big", 0)), "big.part-000000000000000"},
		{use(w.names.Part("big", 0)), "_tapeshelf/versions/2/big.part-000000000000000"},
		{use(w.names.Part("d/"+long, 1_425_000_000_000)), "d/" + strings.Repeat("ł", 117) + ".part-001425000000000"},
		{use(w.names.Pack("games")), "games/pack-0001.tar"},
		{use(w.names.Pack("a/b")), "a/pack-0002.tar"}, // an item that is a file
		{use(w.names.Pack("big.part-000000000000000/x/y")), "pack-0003.tar"},
	} {
		if tt.got != tt.want {
			t.Errorf("name = %q, want %q", tt.got, tt.want)
		}
		if err := tape.ValidatePath(tt.got); err != nil {
			t.Error(err)
		}
	}
	w.remount() // everything is still known
	for _, tt := range []struct{ got, want string }{
		{w.names.File("a/b"), "_tapeshelf/versions/6/a/b"}, // 5 is the folder of a/b/c
		{w.names.Pack(""), "pack-0004.tar"},
		{w.names.File("games"), "_tapeshelf/versions/2/games"},
	} {
		if tt.got != tt.want {
			t.Errorf("after a mount: name = %q, want %q", tt.got, tt.want)
		}
	}

	// The tape lacks the versions 1 and 3 of a file, and one that is newer than all others. Whatever comes now
	// is newer than those, except for what is said to be older.
	use("_tapeshelf/versions/2/c/d")
	use("_tapeshelf/versions/4/c/d")
	w.remount()
	name := func(name string, _ int) string { return name }
	for _, tt := range []struct{ got, want string }{
		{w.names.File("c/d"), "_tapeshelf/versions/5/c/d"},
		{name(w.names.After("c/d", 0)), "c/d"},
		{name(w.names.After("c/d", 2)), "_tapeshelf/versions/3/c/d"},
	} {
		if tt.got != tt.want {
			t.Errorf("with gaps: name = %q, want %q", tt.got, tt.want)
		}
	}
	for _, path := range []string{"c/d", "a/b", "new", "new"} {
		w.names.Skip(path)
	}
	for _, tt := range []struct{ got, want string }{
		{w.names.File("c/d"), "_tapeshelf/versions/6/c/d"},
		{w.names.File("a/b"), "_tapeshelf/versions/7/a/b"},
		{w.names.File("new"), "_tapeshelf/versions/3/new"},
	} {
		if tt.got != tt.want {
			t.Errorf("after a number that is left free: name = %q, want %q", tt.got, tt.want)
		}
	}

	for name, want := range map[string]int{"a": 1, "_tapeshelf/versions/2/a": 2, "_tapeshelf/versions/12/a/b": 12, "_tapeshelf/versions/1/a": 1} {
		if _, version := Version(name); version != want {
			t.Errorf("%s is version %d, want %d", name, version, want)
		}
	}

	for name, want := range map[string]struct {
		own      bool
		original string
	}{
		"_tapeshelf/README.txt":     {true, "_tapeshelf/README.txt"},
		"_tapeshelf/tape.json.new":  {true, "_tapeshelf/tape.json.new"},
		"_tapeshelf/previews.zip":   {true, "_tapeshelf/previews.zip"},
		"_tapeshelf/versions/2/a/b": {false, "a/b"},
		"_tapeshelf/versions/12/a":  {false, "a"},
		"_tapeshelf/versions/a/b":   {true, "_tapeshelf/versions/a/b"},
		"_tapeshelf/versions/2":     {true, "_tapeshelf/versions/2"},
		"a/_tapeshelf/versions/2/b": {false, "a/_tapeshelf/versions/2/b"},
		"_tapeshelf2/a":             {false, "_tapeshelf2/a"},
		"a":                         {false, "a"},
	} {
		if Own(name) != want.own || Original(name) != want.original {
			t.Errorf("%s: Own = %t, Original = %q, want %+v", name, Own(name), Original(name), want)
		}
	}
}

// watched stops the writing of a volume after some changes, or calls a function after
// every one.
type watched struct {
	tape.Volume
	left  int // changes until everything fails
	after func(what string)
}

var errStopped = errors.New("stopped")

func (v *watched) change(what string, do func() error) error {
	if v.left == 0 {
		return errStopped
	}
	err := do()
	if err == nil { // removing what is not there changes nothing
		v.left--
		if v.after != nil {
			v.after(what)
		}
	}
	return err
}

func (v *watched) Remove(path string) error {
	return v.change("remove "+path, func() error { return v.Volume.Remove(path) })
}

func (v *watched) Rename(from, to string) error {
	return v.change("rename "+from, func() error { return v.Volume.Rename(from, to) })
}
func (v *watched) Sync() error { return v.change("sync", v.Volume.Sync) }

func (v *watched) Create(ctx context.Context, path string, at time.Time) (tape.FileWriter, error) {
	if v.left == 0 {
		return nil, errStopped
	}
	w, err := v.Volume.Create(ctx, path, at)
	return &watchedFile{w, v, path}, err
}

type watchedFile struct {
	tape.FileWriter
	v    *watched
	path string
}

func (w *watchedFile) Close() error { return w.v.change("write "+w.path, w.FileWriter.Close) }

// At every moment of a write, the tape has one whole description, that of before or the
// new one. And wherever a write was interrupted, the next one puts everything in order.
func TestAnInterruptedWriteLeavesAWholeDescription(t *testing.T) {
	t.Parallel()
	h := newHousehold(t)
	h.scan(map[string]string{"A/one": "1", "A/two": "2"})
	w := h.newTape()
	w.add("A/one")
	first := w.finish()
	w.add("A/two")
	w.record()

	// What the index of the tape says after each change is what a power cut can leave.
	whole := func(what string) (files int64) {
		t.Helper()
		f, err := Open(t.Context(), w.volume)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if err := f.Check(t.Context()); err != nil {
			t.Errorf("%s: %v", what, err)
		}
		n := int64(0)
		if err := f.Manifest(t.Context(), func(l Line) error { n++; return nil }); err != nil || n != f.ManifestLines || f.Content.Files != n {
			t.Errorf("%s: the manifest has %d lines, want %d: %v", what, n, f.ManifestLines, err)
		}
		return f.Content.Files
	}
	var changes []string
	var counts []int64
	v := &watched{Volume: w.volume, left: -1, after: func(what string) {
		if v := strings.TrimPrefix(what, "write "); v == what || strings.HasSuffix(v, unfinished) {
			changes, counts = append(changes, what), append(counts, whole(what))
		}
	}}
	if _, err := w.describe(t.Context(), v); err != nil {
		t.Fatal(err)
	}
	// Four files are written, four renamed, and one sync ends it. The last file decides.
	if want := []int64{1, 1, 1, 2, 2, 2, 2, 2, 2}; !slices.Equal(counts, want) {
		t.Errorf("after %q, the tape said it has %d files, want %d", changes, counts, want)
	}

	for stop := range len(changes) {
		for _, again := range []int{0, 1, 4, 7} { // the second one is interrupted too
			// Every description is different, so a mixture of two cannot pass.
			h.scan(map[string]string{"A/two": "2"})
			for _, left := range []int{stop, again} {
				if _, err := w.describe(t.Context(), &watched{Volume: w.volume, left: left}); err != nil && !errors.Is(err, errStopped) {
					t.Fatal(err)
				}
				if got := whole(fmt.Sprint("stopped after ", stop, " and ", again)); got != 2 {
					t.Errorf("the tape says it has %d files", got)
				}
			}
		}
		info, err := w.describe(t.Context(), w.volume)
		h.ok(err)
		if info.VolumeUUID != first.VolumeUUID {
			t.Errorf("uuid = %s", info.VolumeUUID)
		}
		w.wantFolder(t)
	}
}

// wantFolder checks that the folder has nothing but what belongs there.
func (w *written) wantFolder(t *testing.T) {
	t.Helper()
	files, err := w.volume.List(t.Context())
	w.h.ok(err)
	var names []string
	for _, f := range files {
		if Own(f.Path) {
			names = append(names, f.Path)
		}
	}
	slices.Sort(names)
	if want := []string{"_tapeshelf/README.txt", "_tapeshelf/catalog.db.zst", "_tapeshelf/manifest.csv.zst", "_tapeshelf/tape.json"}; !slices.Equal(names, want) {
		t.Errorf("the folder has %q, want %q", names, want)
	}
}

// The same with a drive that really loses its power, at some places in the files and
// around the sync.
func TestAPowerCutDuringWrite(t *testing.T) {
	t.Parallel()
	h := newHousehold(t)
	h.scan(map[string]string{"A/one": "1", "A/two": "2"})
	w := h.newTape()
	w.add("A/one")
	first := w.finish()
	total := int64(0)
	for _, f := range first.Files {
		total += f.Size
	}
	w.add("A/two")
	w.record()
	cuts := map[string]func(){
		"before the index": func() { w.drive.PowerOffAtSync(1, fake.BeforeIndex) },
		"after the index":  func() { w.drive.PowerOffAtSync(1, fake.AfterIndex) },
	}
	for _, n := range []int64{0, 5000, first.Files[0].Size + 50, total - 5000, total + 500} {
		cuts[fmt.Sprintf("after %d bytes", n)] = func() { w.drive.PowerOffAfter(n) }
	}
	want := int64(1)
	for _, name := range append(slices.DeleteFunc(slices.Sorted(maps.Keys(cuts)), func(s string) bool { return s == "after the index" }), "after the index") {
		if name == "after the index" {
			want = 2
		}
		cuts[name]()
		if _, err := w.describe(t.Context(), w.volume); !errors.Is(err, tape.ErrDriveGone) {
			t.Fatalf("%s: %v, want ErrDriveGone", name, err)
		}
		w.drive.PowerOn()
		h.ok(w.drive.Load(t.Context()))
		if err := w.volume.Unmount(); !errors.Is(err, tape.ErrDriveGone) {
			t.Fatal(err)
		}
		w.mount()
		f, err := Open(t.Context(), w.volume)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if err := f.Check(t.Context()); err != nil || f.Content.Files != want {
			t.Errorf("%s: the tape says it has %d files, want %d: %v", name, f.Content.Files, want, err)
		}
	}
	w.finish()
	w.wantFolder(t)
}

// change replaces a file of the folder.
func (w *written) change(name string, content []byte) {
	w.h.Helper()
	w.h.ok(w.volume.Remove(folder + name))
	w.put(folder+name, noon, content)
}

func TestANewerFormatIsRefused(t *testing.T) {
	t.Parallel()
	h := newHousehold(t)
	h.scan(map[string]string{"A/one": "1"})
	w := h.newTape()
	w.add("A/one")
	w.finish()
	newer := []byte(`{"format": "tapeshelf", "format_version": 2, "written_at": {"not": "a date"}, "files": 17}`)
	w.change(infoFile, newer)
	before, err := w.volume.List(t.Context())
	h.ok(err)

	_, openErr := Open(t.Context(), w.volume)
	_, writeErr := w.describe(t.Context(), w.volume)
	for _, err := range []error{openErr, writeErr} {
		var forUser *fault.Error
		if !errors.Is(err, ErrNewer) || !errors.As(err, &forUser) || !strings.Contains(forUser.Message, "Update tapeshelf") {
			t.Errorf("error = %v, want ErrNewer for the user", err)
		}
	}
	if after, err := w.volume.List(t.Context()); err != nil || !slices.Equal(after, before) {
		t.Errorf("the tape has changed: %+v, %v", after, err)
	}
	// Also if the newer version was interrupted.
	w.change(infoFile, []byte("{}"))
	w.put(folder+infoFile+unfinished, noon, newer)
	if _, err := Open(t.Context(), w.volume); !errors.Is(err, ErrNewer) {
		t.Errorf("error = %v, want ErrNewer", err)
	}

	// A field that this version does not know is no reason.
	w = h.newTape()
	_, err = w.describe(t.Context(), w.volume)
	h.ok(err)
	text, err := w.tape.ReadFile(folder + infoFile)
	h.ok(err)
	w.change(infoFile, bytes.Replace(text, []byte("{"), []byte(`{"mood": ["good"],`), 1))
	if f, err := Open(t.Context(), w.volume); err != nil || f.Tape != "T002" {
		t.Errorf("an unknown field: %v", err)
	}
}

func TestDamage(t *testing.T) {
	t.Parallel()
	h := newHousehold(t)
	h.scan(map[string]string{"A/one": "1", "A/two": noise(1, 5000)})
	w := h.newTape()
	if _, err := Open(t.Context(), w.volume); !errors.Is(err, ErrNone) {
		t.Errorf("an empty volume: %v, want ErrNone", err)
	}
	w.add("A/one", "A/two")
	info := w.finish()
	manifest := func(f *Folder) error { return f.Manifest(t.Context(), func(Line) error { return nil }) }
	database := func(f *Folder) error { return f.Catalog(t.Context(), io.Discard, 1<<30) }
	check := func(f *Folder) error { return f.Check(t.Context()) }

	for name, tt := range map[string]struct {
		do    func() error
		read  func(*Folder) error
		media bool
	}{
		"a byte of the manifest":          {func() error { return w.tape.Corrupt(folder+manifestFile, 100) }, manifest, false},
		"the last byte of the catalog":    {func() error { return w.tape.Corrupt(folder+catalogFile, info.Files[0].Size-1) }, database, false},
		"a byte of the README":            {func() error { return w.tape.Corrupt(folder+readmeFile, 100) }, check, false},
		"a bad spot in the manifest":      {func() error { return w.tape.MakeUnreadable(folder+manifestFile, 0) }, manifest, true},
		"a bad spot in the catalog":       {func() error { return w.tape.MakeUnreadable(folder+catalogFile, 0) }, database, true},
		"a bad spot, when all is checked": {func() error { return w.tape.MakeUnreadable(folder+readmeFile, 0) }, check, true},
	} {
		t.Run(name, func(t *testing.T) {
			h.ok(tt.do())
			f, err := Open(t.Context(), w.volume)
			h.ok(err)
			if err := tt.read(f); !errors.Is(err, ErrDamaged) || errors.Is(err, tape.ErrMedia) != tt.media || !strings.Contains(err.Error(), "the description of the tape is damaged") {
				t.Errorf("error = %v", err)
			}
			h.ok(w.tape.ClearFaults())
			h.ok(tt.read(f))
		})
	}

	// Something is missing or too short. The rest can still be read.
	text, err := w.tape.ReadFile(folder + manifestFile)
	h.ok(err)
	w.change(manifestFile, text[:len(text)-1])
	f, err := Open(t.Context(), w.volume)
	h.ok(err)
	if err := manifest(f); !errors.Is(err, ErrDamaged) {
		t.Errorf("a short manifest: %v", err)
	}
	h.ok(database(f))
	// Nothing of tape.json is of any use.
	for _, text := range []string{"", "{", "[]", `{"format": "other", "format_version": 1}`, `{"format": "tapeshelf"}`,
		`{"format": "tapeshelf", "format_version": 1, "files": [{"name": "../../etc/passwd", "size": 1}]}`,
		`{"format": "tapeshelf", "format_version": 1, "files": [{"name": "a", "size": -1}]}`,
		strings.Repeat(" ", maxInfo) + "{}"} {
		w.change(infoFile, []byte(text))
		if _, err := Open(t.Context(), w.volume); !errors.Is(err, ErrDamaged) {
			t.Errorf("%.80q: %v, want ErrDamaged", text, err)
		}
	}
	// The next job makes it good again.
	_, err = w.describe(t.Context(), w.volume)
	h.ok(err)
	w.wantFolder(t)
	w.lines()
}

// A few bytes on a tape cannot fill the disk or the memory.
func TestBombs(t *testing.T) {
	t.Parallel()
	h := newHousehold(t)
	w := h.newTape()
	var packed bytes.Buffer
	z, err := zstd.NewWriter(&packed)
	h.ok(err)
	_, err = io.CopyN(z, zeros{}, 50<<20)
	h.ok(errors.Join(err, z.Close()))
	sum := File{Size: int64(packed.Len())}
	sum.SHA256 = sha256.Sum256(packed.Bytes())
	info := Info{Format: format, FormatVersion: 1, ManifestLines: 1 << 60}
	for _, name := range []string{manifestFile, catalogFile} {
		sum.Name = name
		info.Files = append(info.Files, sum)
		w.put(folder+name, noon, packed.Bytes())
	}
	text, err := json.Marshal(info)
	h.ok(err)
	w.put(folder+infoFile, noon, text)
	f, err := Open(t.Context(), w.volume)
	h.ok(err)
	if err := f.Manifest(t.Context(), func(Line) error { return nil }); !errors.Is(err, ErrDamaged) {
		t.Errorf("the manifest: %v", err)
	}
	var got counter
	got.w = io.Discard
	if err := f.Catalog(t.Context(), &got, 1<<20); !errors.Is(err, ErrTooLarge) || got.n > 1<<20 {
		t.Errorf("the catalog: %v after %d bytes", err, got.n)
	}
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

// The copy of the catalog is whole, and has nothing that other people must not see.
func TestCatalog(t *testing.T) {
	t.Parallel()
	h := newHousehold(t)
	h.scan(map[string]string{"A/one": "1"})
	for field, value := range map[string]string{"ntfy_url": "https://ntfy.example/SECRET-topic", "mail_to": "SECRET@example.org"} {
		current, err := h.settings.Get(t.Context())
		h.ok(err)
		_, err = h.settings.Update(t.Context(), current.Version, settings.Changes{"notify." + field: value}, nil)
		h.ok(err)
	}
	h.ok(h.store.WriteTx(t.Context(), func(q *gen.Queries) error {
		return q.AddToken(t.Context(), gen.AddTokenParams{ID: "tok_1", Name: "SECRET token", Scope: "admin", Hash: []byte("SECRET hash"), CreatedAt: 1})
	}))
	w := h.newTape()
	w.add("A/one")
	w.finish()
	f, err := Open(t.Context(), w.volume)
	h.ok(err)
	var database bytes.Buffer
	h.ok(f.Catalog(t.Context(), &database, 1<<30))
	dir := t.TempDir()
	h.ok(os.WriteFile(filepath.Join(dir, store.FileName), database.Bytes(), 0o600))
	copied := storetest.Open(t, dir)
	tapes, err := copied.Read().ListTapes(t.Context())
	if err != nil || len(tapes) != 1 || *tapes[0].VolumeUuid != f.VolumeUUID {
		t.Errorf("the copy has the tapes %+v, %v", tapes, err)
	}
	if bytes.Contains(database.Bytes(), []byte("SECRET")) {
		t.Error("the tape has something that must not leave the house")
	}
	if failed := errors.New("no room"); !errors.Is(f.Catalog(t.Context(), failing{failed}, 1<<30), failed) {
		t.Error("an error of the disk is lost")
	}
	if err := f.Catalog(t.Context(), failing{errStopped}, 1<<30); errors.Is(err, ErrDamaged) {
		t.Errorf("a full disk counts as a damaged tape: %v", err)
	}
}

type failing struct{ err error }

func (f failing) Write([]byte) (int, error) { return 0, f.err }

func TestWriteRefuses(t *testing.T) {
	t.Parallel()
	h := newHousehold(t)
	h.scan(map[string]string{"A/one": "1", "A/two": "2", "A/empty": empty})
	other := h.newTape()
	// The tape and the catalog do not fit together. Better no manifest than a wrong one.
	for _, name := range []string{"A/one", "A/two", "A/empty"} {
		w := h.newTape()
		w.add("A/one", "A/two", "A/empty")
		w.finish()
		if _, err := other.describe(t.Context(), w.volume); !errors.Is(err, tape.ErrWrongTape) {
			t.Errorf("another tape: %v", err)
		}
		h.ok(w.volume.Remove(name))
		if _, err := w.describe(t.Context(), w.volume); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("without %s: %v", name, err)
		}
		w.wantFolder(t)
		w.lines() // the old one
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := other.describe(cancelled, other.volume); err == nil {
		t.Error("a cancelled Write succeeds")
	}
	left, err := os.ReadDir(h.writer.TempDir)
	if err != nil || len(left) != 0 {
		t.Errorf("%v is left in the folder for temporary files, %v", left, err)
	}
}

// The last bytes of a tape are gone, and the old description is still there.
func TestNoSpace(t *testing.T) {
	t.Parallel()
	h := newHousehold(t)
	h.scan(map[string]string{"A/one": "1", "A/two": "2"})
	w := h.newTape()
	w.add("A/one")
	w.finish()
	w.add("A/two")
	w.record()
	usage, err := w.volume.Usage()
	h.ok(err)
	h.ok(w.tape.EndAt(usage.Used() + 18_000))
	if _, err := w.describe(t.Context(), w.volume); !errors.Is(err, tape.ErrNoSpace) {
		t.Fatalf("error = %v, want ErrNoSpace", err)
	}
	w.remount()
	w.wantFolder(t)
	if lines := w.lines(); len(lines) != 1 {
		t.Errorf("the tape describes %d files", len(lines))
	}
}

// The same with a spool, which learns of the end only when it writes a file that the description
// has closed already. The spool is larger than the copy of the catalog, and not than that and the
// README, so the tape gets the copy while the README waits. The spool tells of the end at once, and
// not again at the Unmount, and the names of the new description are not left on the tape.
func TestNoSpaceBehindASpool(t *testing.T) {
	t.Parallel()
	h := newHousehold(t)
	h.scan(map[string]string{"A/one": "1", "A/two": "2"})
	w := h.newTape()
	w.add("A/one")
	w.finish()
	described, err := w.volume.Stat(folder + catalogFile)
	h.ok(err)
	w.add("A/two")
	w.record()
	usage, err := w.volume.Usage()
	h.ok(errors.Join(err, w.volume.Unmount()))
	h.ok(w.tape.EndAt(usage.Used() + described.Size/2))
	o := spool.Options{Dir: t.TempDir(), Size: described.Size + 2_000, Least: 1000, Reserve: 1, Memory: 4096, Log: slog.New(slog.DiscardHandler)}
	v, err := spool.New(w.drive, o).Mount(t.Context(), tape.ReadWrite)
	h.ok(err)
	if _, err := w.describe(t.Context(), v); !errors.Is(err, tape.ErrNoSpace) {
		t.Fatalf("error = %v, want ErrNoSpace", err)
	}
	if err := v.Unmount(); err != nil {
		t.Errorf("the unmount says %v", err)
	}
	w.mount()
	w.wantFolder(t)
	if lines := w.lines(); len(lines) != 1 {
		t.Errorf("the tape describes %d files", len(lines))
	}
	files, err := w.volume.List(t.Context())
	h.ok(err)
	for _, f := range files {
		if strings.HasSuffix(f.Path, unfinished) {
			t.Errorf("%s is left on the tape", f.Path)
		}
	}
}

// keepsNames is a tape that is full since the last file was written: it takes no new names.
type keepsNames struct{ tape.Volume }

func (keepsNames) Rename(string, string) error { return tape.ErrNoSpace }

// The description is complete then, under the first names.
func TestNoRoomForTheNames(t *testing.T) {
	t.Parallel()
	h := newHousehold(t)
	h.scan(map[string]string{"A/one": "1", "A/two": "2"})
	w := h.newTape()
	w.add("A/one")
	w.finish()
	w.add("A/two")
	w.record()
	if _, err := w.describe(t.Context(), keepsNames{w.volume}); err != nil {
		t.Fatal(err)
	}
	w.remount()
	if _, err := w.volume.Stat("_tapeshelf/tape.json.new"); err != nil {
		t.Error(err)
	}
	if lines := w.lines(); len(lines) != 2 {
		t.Errorf("the tape describes %d files", len(lines))
	}
}

// A tape that is copied file by file, without the folder, gets the same manifest.
func TestACopyOfATape(t *testing.T) {
	t.Parallel()
	h := newHousehold(t)
	w := fullTape(h)
	w.finish()
	second := h.newTape()
	files, err := w.volume.List(t.Context())
	h.ok(err)
	for _, f := range files {
		if id, ok := w.ids[f.Path]; ok == Own(f.Path) && f.Path != "stranger.txt" {
			t.Errorf("Own(%q) = %t", f.Path, Own(f.Path))
		} else if ok {
			content, err := w.tape.ReadFile(f.Path)
			h.ok(err)
			second.put(f.Path, f.ModTime, content)
			second.entries, second.at = append(second.entries, catalog.Written{CopyOf: id}), append(second.at, f.Path)
		}
	}
	second.finish()
	var lines [2][]string
	for i, tape := range []*written{w, second} {
		for _, l := range tape.lines() {
			if l.Kind != Unknown {
				lines[i] = append(lines[i], fmt.Sprint(inShort(l), l.Offset, l.SHA256))
			}
		}
	}
	if !slices.Equal(lines[0], lines[1]) {
		t.Errorf("the copy has\n%s\nwant\n%s", strings.Join(lines[1], "\n"), strings.Join(lines[0], "\n"))
	}
}

// The plan of a tape reserves so many bytes for each line; see manifestLine in
// internal/plan/capacity.go. Without that, a full tape has no room for its manifest.
func TestTheManifestFitsIntoTheReserve(t *testing.T) {
	t.Parallel()
	const reserved, files = 100, 50_000
	var text []byte
	for f := range catalogtest.Files(files) {
		l := Line{
			Kind: Packed, Partition: "b", Block: int64(len(text)), Offset: int64(len(text)) * 512, Length: f.Size, Size: f.Size, Version: 1,
			SHA256: Hash(*catalogtest.Hash(f.Path)), Modified: f.ModTime, WrittenAt: noon, VerifiedAt: noon,
			Name: f.Item + "/pack-0001.tar", Path: f.Path, Item: f.Item, Owner: f.Owner, Attributes: *f.Attributes,
		}
		text = l.appendTo(text)
	}
	z, err := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1))
	if err != nil {
		t.Fatal(err)
	}
	if got := len(z.EncodeAll(text, nil)) / files; got > reserved {
		t.Errorf("a line takes %d bytes, and the plan reserves %d", got, reserved)
	}
}

// docs/tape-format.md is the promise, so it has every column, kind and field.
func TestTheSpecificationIsComplete(t *testing.T) {
	t.Parallel()
	text, err := os.ReadFile("../../docs/tape-format.md")
	if err != nil {
		t.Fatal(err)
	}
	// The rows of all tables, by their first cell.
	rows := regexp.MustCompile("(?m)^\\| `([^`]+)` \\|").FindAllSubmatch(text, -1)
	var documented []string
	for _, r := range rows {
		documented = append(documented, string(r[1]))
	}
	want := slices.Concat(columns, previewColumns, []string{
		"README.txt", manifestFile, catalogFile, infoFile,
		pageFile, pageFile, photosFolder, previewsFile, "photos/list-NNNN.js", "photos/pictures-NNNN.js",
		string(NotMade), string(Unreadable), string(Elsewhere), string(NoRoom),
		entriesFile, summaryFolder,
	})
	for _, kind := range []Kind{Whole, Packed, Part, Same, Unknown, Earlier} {
		want = append(want, string(kind))
	}
	var fields func(prefix string, of reflect.Type)
	fields = func(prefix string, of reflect.Type) {
		for i := range of.NumField() {
			name := prefix + strings.TrimSuffix(of.Field(i).Tag.Get("json"), ",omitempty")
			want = append(want, name)
			switch inner := of.Field(i).Type; {
			case inner == reflect.TypeFor[[]File](), inner == reflect.TypeFor[[]Snapshot](), inner == reflect.TypeFor[[]ChainTape]():
				fields(name+"[].", inner.Elem())
			case inner.Kind() == reflect.Pointer:
				fields(name+".", inner.Elem())
			case inner.Kind() == reflect.Struct && inner != reflect.TypeFor[time.Time]():
				fields(name+".", inner)
			}
		}
	}
	fields("", reflect.TypeFor[Info]())
	slices.Sort(want)
	slices.Sort(documented)
	if !slices.Equal(want, documented) {
		t.Errorf("docs/tape-format.md has the rows\n%q\nwant\n%q", documented, want)
	}
	for _, name := range []string{first("summary/NAME"), SummaryPage, summary.ViewData, summary.PicturesFile(1), strings.TrimPrefix(pictureList, summaryFolder)} {
		if !bytes.Contains(text, []byte("`"+name+"`")) {
			t.Errorf("docs/tape-format.md does not say what %s is", name)
		}
	}
	if !bytes.Contains(text, fmt.Appendf(nil, "version %d", FormatVersion)) {
		t.Errorf("docs/tape-format.md does not say that it is about version %d", FormatVersion)
	}
}

func TestCutPart(t *testing.T) {
	t.Parallel()
	names := newHousehold(t).newTape().names
	if file, offset, ok := CutPart(names.Part("d/big.iso", 1_425_000_000_000)); !ok || file != "d/big.iso" || offset != 1_425_000_000_000 {
		t.Errorf("CutPart = %q, %d, %v", file, offset, ok)
	}
	for _, name := range []string{"", "a", ".part-000000000000000", "a.part-00000000000000x", "a.part--00000000000001", "a.part-+00000000000001", "a.tart-000000000000000"} {
		if file, offset, ok := CutPart(name); ok {
			t.Errorf("CutPart(%q) = %q, %d", name, file, offset)
		}
	}
}
