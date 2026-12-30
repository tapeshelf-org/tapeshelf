package ontape

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/plan"
	"github.com/tapeshelf-org/tapeshelf/internal/summary"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// told is a household whose collection has an exporter.
type told struct {
	*household
	entries  map[string]string // the titles by their paths; "|" and a picture can follow
	pictures map[catalog.SHA256][]byte
	view     map[string][]byte
	own      bool
	ended    bool
	none     bool // the collection has no entries
	broken   error
	newer    int // so many times, there is a newer run when the entries are read
}

func newTold(t *testing.T) *told {
	s := &told{household: newHousehold(t), entries: map[string]string{}, pictures: map[catalog.SHA256][]byte{}}
	s.view = map[string][]byte{"index.html": []byte("the page of tapeshelf"), "view.js": []byte("its program")}
	s.writer.Summaries = &Summaries{Log: slog.New(slog.DiscardHandler), Of: s.of}
	return s
}

// tell adds entries and makes them those that count.
func (s *told) tell(entries map[string]string) {
	s.Helper()
	maps.Copy(s.entries, entries)
	ctx := s.Context()
	s.ok(s.catalog.DropSummaryRuns(ctx, s.collection))
	run, err := s.catalog.NewSummaryRun(ctx, s.collection)
	s.ok(err)
	var all []catalog.SummaryEntry
	for path, text := range s.entries {
		title, picture, has := strings.Cut(text, "|")
		e := catalog.SummaryEntry{Entry: summary.Entry{Path: path, Title: title, Tags: []string{"<b>"}}}
		if has {
			hash := catalog.SHA256(sha256.Sum256([]byte(picture)))
			e.PictureHash, e.Picture, s.pictures[hash] = &hash, "pictures/in the bundle.jpg", []byte(picture)
		}
		all = append(all, e)
	}
	if without, err := run.Add(ctx, all); err != nil || without > 0 {
		s.Fatalf("%d entries have no file: %v", without, err)
	}
	s.ok(run.Finish(ctx, catalog.Summary{At: noon, GeneratedAt: noon, Exporter: summary.Program{Name: "romm", Version: "1.2"}, Entry: summary.Noun{One: "game", Many: "games"}},
		func(catalog.Tx) error { return nil }))
}

func (s *told) of(ctx context.Context, collection string, t library.Tape) (*Summary, error) {
	last, err := s.catalog.Summary(ctx, s.collection)
	if err != nil || last == nil || s.none || collection != "games" {
		return nil, err
	}
	return &Summary{
		Header: summary.ViewHeader{
			Collection: summary.Named{ID: "games", Name: "Games"}, Tape: &summary.Named{ID: t.ID, Name: t.Name},
			Exporter: last.Exporter, GeneratedAt: last.GeneratedAt, Entry: last.Entry,
		},
		View: s.view, OwnView: s.own, Ended: s.ended,
		Entries: func(ctx context.Context, after string, limit int) ([]SummaryEntry, error) {
			if s.newer > 0 {
				s.newer--
				return nil, catalog.ErrOtherRun
			}
			if s.broken != nil {
				return nil, s.broken
			}
			some, err := s.catalog.SummaryEntriesOnTape(ctx, s.collection, last.Run, t.Row, after, limit)
			var entries []SummaryEntry
			for _, e := range some {
				entries = append(entries, SummaryEntry{summary.ViewEntry{Entry: e.Entry, OnNAS: e.OnNAS, Tapes: []summary.Named{{ID: t.ID, Name: t.Name}}}, e.PictureHash})
			}
			return entries, err
		},
		Pictures: func(_ context.Context, hashes []catalog.SHA256) (map[catalog.SHA256]int64, error) {
			sizes := map[catalog.SHA256]int64{}
			for _, h := range hashes {
				if p := s.pictures[h]; p != nil {
					sizes[h] = int64(len(p))
				}
			}
			return sizes, nil
		},
		JPEG: func(_ context.Context, h catalog.SHA256) ([]byte, error) { return s.pictures[h], nil },
	}, nil
}

// read returns a file of the folder, compared with its hash.
func (f *Folder) read(t testing.TB, name string) (content []byte) {
	t.Helper()
	if err := f.file(t.Context(), name, func(in io.Reader) (err error) { content, err = io.ReadAll(in); return err }); err != nil {
		t.Fatal(err)
	}
	return content
}

// entriesOf returns the entries of a tape as tell takes them, and checks that its files agree.
func entriesOf(t testing.TB, f *Folder) map[string]string {
	t.Helper()
	if f.Summary == nil {
		for _, file := range f.Files {
			if ofSummary(file.Name) {
				t.Errorf("the tape has no summary, but %s", file.Name)
			}
		}
		return nil
	}
	var data struct {
		Tape    summary.Named
		Panel   bool
		Entries []struct {
			Path, Title string
			Picture     *summary.ViewPicture
		}
	}
	text := strings.TrimSuffix(strings.TrimPrefix(string(f.read(t, "summary/data.js")), "tapeshelfSummary("), ")\n")
	if err := json.Unmarshal([]byte(text), &data); err != nil || data.Tape.ID != f.Tape || data.Panel {
		t.Fatalf("data.js is of %+v, %v", data.Tape, err)
	}
	pictures := map[string]map[string]string{}
	for _, file := range f.Files {
		if pictureNumber(file.Name) == 0 {
			continue
		}
		name := strings.TrimPrefix(file.Name, summaryFolder)
		text, ok := strings.CutPrefix(string(f.read(t, file.Name)), fmt.Sprintf("tapeshelfPictures(%q, ", name))
		all := map[string]string{}
		if err := json.Unmarshal([]byte(strings.TrimSuffix(text, ")\n")), &all); err != nil || !ok {
			t.Fatalf("%s is no script: %v", name, err)
		}
		pictures[name] = all
	}
	z, err := zstd.NewReader(bytes.NewReader(f.read(t, entriesFile)))
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	lines, err := io.ReadAll(z)
	if err != nil {
		t.Fatal(err)
	}
	list := strings.Split(strings.TrimSpace(string(lines)), "\n")
	var header summary.Header
	if err := json.Unmarshal([]byte(list[0]), &header); err != nil || header.Format != "tapeshelf-summary" || header.Tape == nil || header.Tape.ID != f.Tape || header.Collection == nil {
		t.Errorf("the header is %s, %v", list[0], err)
	}
	if list = list[1:]; len(list) != len(data.Entries) || int64(len(list)) != f.Summary.Entries {
		t.Fatalf("there are %d entries in the list and %d in data.js, want %d", len(list), len(data.Entries), f.Summary.Entries)
	}
	entries, withPicture := map[string]string{}, int64(0)
	for i, e := range data.Entries {
		var one summary.Entry
		if err := json.Unmarshal([]byte(list[i]), &one); err != nil || one.Path != e.Path || one.Title != e.Title {
			t.Errorf("the list has %s, want %+v: %v", list[i], e, err)
		}
		entries[e.Path] = e.Title
		if e.Picture == nil {
			if one.Picture != "" {
				t.Errorf("%s has the picture %q", e.Path, one.Picture)
			}
			continue
		}
		withPicture++
		if want := "summary/" + e.Picture.File + "#" + e.Picture.ID; one.Picture != want {
			t.Errorf("the picture is %q in the list, want %q", one.Picture, want)
		}
		jpeg, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(pictures[e.Picture.File][e.Picture.ID], "data:image/jpeg;base64,"))
		if err != nil || len(jpeg) == 0 {
			t.Errorf("%s has no picture %s: %v", e.Picture.File, e.Picture.ID, err)
		}
		entries[e.Path] += "|" + string(jpeg)
	}
	if withPicture != f.Summary.Pictures {
		t.Errorf("%d entries have a picture, want %d", withPicture, f.Summary.Pictures)
	}
	return entries
}

// wantEntries checks the whole description of a tape.
func (s *told) wantEntries(when string, w *written, paths ...string) *Folder {
	s.Helper()
	f, err := Open(s.Context(), w.volume)
	s.ok(err)
	if err := f.Check(s.Context()); err != nil {
		s.Errorf("%s: %v", when, err)
	}
	want := map[string]string{}
	for _, path := range paths {
		want[path] = s.entries[path]
	}
	if got := entriesOf(s, f); !maps.Equal(got, want) {
		s.Errorf("%s, the tape has\n%q\nwant\n%q", when, got, want)
	}
	known, err := s.catalog.TapeSummary(s.Context(), w.made.Row)
	s.ok(err)
	if (known == nil) != (f.Summary == nil) || known != nil && (known.Entries != int64(len(paths)) || !known.GeneratedAt.Equal(noon)) {
		s.Errorf("%s, the catalog knows %+v about %+v", when, known, f.Summary)
	}
	return f
}

// placesOf returns where the files of the folder are.
func (w *written) placesOf(of func(string) bool) map[string]tape.Position {
	w.h.Helper()
	files, err := w.volume.List(w.h.Context())
	w.h.ok(err)
	at := map[string]tape.Position{}
	for _, f := range files {
		if name, ok := strings.CutPrefix(f.Path, folder); ok && of(name) {
			at[name] = f.Position
		}
	}
	return at
}

func TestSummary(t *testing.T) {
	t.Parallel()
	s := newTold(t)
	s.scan(map[string]string{"A/one": "1", "A/two": "2", "B/three": "3", "C/four": "4", "five": "5", "six": "6"})
	w := s.newTape()
	w.add("A/one", "A/two", "five")
	w.finish()
	s.wantEntries("before the first run", w)
	if names := w.folderFiles(); len(names) != 4 {
		t.Errorf("the folder has %q", names)
	}

	s.tell(map[string]string{"A": "The A|red", "A/two": "Zażółć <gęślą>|blue", "five": "Five", "B": "B|green", "six": "Six|red"})
	s.view["js/a.js"], s.view["js/a.js.new"] = []byte("a"), []byte("another")
	w.finish()
	f := s.wantEntries("after it", w, "A", "A/two", "five")
	if *f.Summary != (SummaryInfo{Exporter: "romm", ExporterVersion: "1.2", GeneratedAt: noon, Entries: 3, Pictures: 2}) {
		t.Errorf("tape.json has %+v", f.Summary)
	}
	for name, want := range s.view {
		if got := f.read(t, summaryFolder+name); !bytes.Equal(got, want) {
			t.Errorf("%s is %q, want %q", name, got, want)
		}
	}

	// Once more without anything new: nothing takes room again.
	before := w.placesOf(ofSummary)
	w.finish()
	if got := w.placesOf(ofSummary); !maps.Equal(got, before) {
		t.Errorf("the files are at\n%v\nwant\n%v as before", got, before)
	}

	// More files come, and the pictures of before stay where they are. "six" has the same as "A".
	w.add("B/three", "six")
	w.finish()
	s.wantEntries("with more files", w, "A", "A/two", "B", "five", "six")
	after := w.placesOf(func(name string) bool { return pictureNumber(name) > 0 })
	if len(after) != 2 || after["summary/pictures-001.js"] != before["summary/pictures-001.js"] {
		t.Errorf("the pictures are at %v, and were at %v", after, before)
	}
	if got := w.placesOf(func(name string) bool { return name == SummaryPage }); got[SummaryPage] != before[SummaryPage] {
		t.Errorf("the page was written again, at %v", got)
	}

	// An entry goes and comes back. Its picture is still there.
	gone := s.entries["A/two"]
	delete(s.entries, "A/two")
	s.tell(nil)
	w.finish()
	s.wantEntries("without an entry", w, "A", "B", "five", "six")
	s.tell(map[string]string{"A/two": gone})
	clear(s.pictures) // tapeshelf does not even need to have them
	w.finish()
	s.wantEntries("with it again", w, "A", "A/two", "B", "five", "six")
	if got := w.placesOf(func(name string) bool { return pictureNumber(name) > 0 }); !maps.Equal(got, after) {
		t.Errorf("the pictures are at %v, and were at %v", got, after)
	}

	// Without the exporter, the summary stays as it is, also if more files come.
	s.ended = true
	before = w.placesOf(ofSummary)
	w.add("C/four")
	w.finish()
	s.wantEntries("without the exporter", w, "A", "A/two", "B", "five", "six")
	s.ended, s.none = false, true
	w.finish()
	s.wantEntries("without entries", w, "A", "A/two", "B", "five", "six")
	if got := w.placesOf(ofSummary); !maps.Equal(got, before) {
		t.Errorf("the files are at\n%v\nwant\n%v as before", got, before)
	}

	// A copy gets what there still is. The pictures are gone, and have to be made again.
	s.ended, s.none = true, false
	second := s.newTape()
	second.add("A/one")
	second.finish()
	s.entries["A"] = "The A"
	s.wantEntries("on a copy", second, "A")
}

// The page of one exporter takes the place of another one, whatever names the files have.
func TestThePageOfAnotherExporter(t *testing.T) {
	t.Parallel()
	s := newTold(t)
	s.scan(map[string]string{"A/one": "1"})
	s.tell(map[string]string{"A": "A|red"})
	w := s.newTape()
	w.add("A/one")
	w.finish()
	for _, view := range []map[string]string{
		{"index.html": "1", "a": "a file", "b/c": "in a folder", "Index.new": "x"},
		{"index.html": "2", "a/a": "in a folder", "b": "a file"},
		{"index.html": "3", "a/a/a": "deeper", "b.new": "b", "b": "b"},
	} {
		s.own, s.view = true, map[string][]byte{}
		want := []string{"summary.jsonl.zst", "summary/data.js", "summary/pictures-001.js", "summary/pictures-list.csv"}
		for name, content := range view {
			s.view[name] = []byte(content)
			want = append(want, summaryFolder+name)
		}
		w.record()
		changes := 0
		watch := &watched{Volume: w.volume, left: -1, after: func(what string) { changes++; s.wantWhole(w, what) }}
		_, err := w.describe(t.Context(), watch)
		s.ok(err)
		w.remount()
		f := s.wantEntries("with another page", w, "A")
		if !f.Summary.OwnView || string(f.read(t, SummaryPage)) != view["index.html"] {
			t.Errorf("the tape has %+v", f.Summary)
		}
		slices.Sort(want)
		if got := slices.Sorted(maps.Keys(w.placesOf(ofSummary))); !slices.Equal(got, want) {
			t.Errorf("the tape has %q, want %q", got, want)
		}
	}

	for _, name := range []string{"../x", "data.js", "Pictures-001.js", "a b", "/x", "x/..", ""} {
		s.view = map[string][]byte{"index.html": []byte("bad"), name: []byte("bad")}
		w.finish()
		if f := s.wantEntries("after a bad name", w, "A"); string(f.read(t, SummaryPage)) != "3" {
			t.Errorf("a page with the file %q is on the tape", name)
		}
	}
}

// wantWhole checks that the tape has one whole description with a summary.
func (s *told) wantWhole(w *written, when string) (entries int) {
	s.Helper()
	f, err := Open(s.Context(), w.volume)
	if err != nil {
		s.Fatalf("%s: %v", when, err)
	}
	if err := f.Check(s.Context()); err != nil {
		s.Errorf("%s: %v", when, err)
	}
	if f.Summary == nil {
		s.Errorf("%s: the tape has lost its summary", when)
		return 0
	}
	for path, entry := range entriesOf(s, f) {
		if entry != s.entries[path] {
			s.Errorf("%s: %s is %q", when, path, entry)
		}
		entries++
	}
	return entries
}

// At every moment, the tape has one whole description, with a whole summary.
func TestAnInterruptedWriteOfASummary(t *testing.T) {
	t.Parallel()
	s := newTold(t)
	s.scan(map[string]string{"A/one": "1", "B/two": "2"})
	s.tell(map[string]string{"A": "A|red", "B": "B|blue"})
	w := s.newTape()
	w.add("A/one")
	w.finish()
	w.add("B/two")
	w.record()
	s.view["more/b.css"] = []byte("b")
	changes, seen := 0, []int{}
	_, err := w.describe(t.Context(), &watched{Volume: w.volume, left: -1, after: func(what string) {
		changes++
		seen = append(seen, s.wantWhole(w, what))
	}})
	s.ok(err)
	if changes < 20 || seen[0] != 1 || !slices.IsSorted(seen) || seen[len(seen)-1] != 2 {
		t.Fatalf("after %d changes, the tape had %d entries", changes, seen)
	}
	want := []string{"A", "B"}
	for stop := range changes {
		// An entry that the tape does not have yet, and a page with other files, so that all
		// files are written each time, and some go.
		name := fmt.Sprintf("C%02d", stop)
		s.scan(map[string]string{name + "/x": name})
		s.tell(map[string]string{name: name + "|" + name})
		s.view = map[string][]byte{"index.html": []byte(name), fmt.Sprint("more", stop%2, "/", name): []byte(name), "more": []byte("a file")}
		w.add(name + "/x")
		w.record()
		for _, left := range []int{stop, stop / 2} {
			if _, err := w.describe(t.Context(), &watched{Volume: w.volume, left: left}); err != nil && !errors.Is(err, errStopped) {
				t.Fatal(err)
			}
			s.wantWhole(w, fmt.Sprint("stopped after ", left))
		}
		_, err := w.describe(t.Context(), w.volume)
		s.ok(err)
		want = append(want, name)
		f := s.wantEntries(fmt.Sprint("after ", stop, " changes and once more"), w, want...)
		listed := append(namesOf(f.Files), infoFile)
		if names := w.folderFiles(); len(names) != len(listed) {
			t.Fatalf("after %d changes, the folder has %q, but lists only %q", stop, names, listed)
		}
	}
}

// Whatever is wrong with the summary, the tape is described, and keeps the one that it had.
func TestASummaryThatCannotBeRead(t *testing.T) {
	defer func(before int) { entriesAtOnce = before }(entriesAtOnce)
	entriesAtOnce = 2 // so that there are some pages
	s := newTold(t)
	s.scan(map[string]string{"A/one": "1", "B/two": "2", "C/three": "3"})
	s.tell(map[string]string{"A": "A|red", "B": "B|blue", "C": "C|green"})
	w := s.newTape()
	w.add("A/one")
	w.finish()
	w.add("B/two")
	s.broken = errors.New("the database is broken")
	if info := w.finish(); info.Content.Files != 2 {
		t.Errorf("the tape says %+v", info.Content)
	}
	s.wantEntries("with a broken database", w, "A")
	s.broken = nil

	// There is a newer run in the middle of it, once or all the time.
	s.newer = 1
	w.finish()
	s.wantEntries("after a newer run", w, "A", "B")
	w.add("C/three")
	s.newer = 1000
	if info := w.finish(); info.Content.Files != 3 || info.Summary.Entries != 2 {
		t.Errorf("the tape says %+v and %+v", info.Content, info.Summary)
	}
	s.wantEntries("with newer runs all the time", w, "A", "B")
	s.newer = 0
	w.finish()
	s.wantEntries("with the last one", w, "A", "B", "C")

	// Without the list of the pictures, they are written again.
	for name, content := range map[string]string{"nothing": "", "another header": "a,b\n", "half a line": "id,file\nabc\n"} {
		w.change(pictureList, []byte(content))
		w.finish()
		s.wantEntries("after a list with "+name, w, "A", "B", "C")
	}
	s.ok(w.volume.Remove(folder + pictureList))
	w.finish()
	s.wantEntries("without the list", w, "A", "B", "C")
	if left, err := os.ReadDir(s.writer.TempDir); err != nil || len(left) != 0 {
		t.Errorf("%v is left in the folder for temporary files, %v", left, err)
	}
}

// A summary never costs the description its place.
func TestNoRoomForASummary(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name     string
		room     int64 // after the files
		ends     int64 // where the tape really ends, before that, or 0
		entries  int64
		pictures bool // some
	}{
		{"for all pictures", 450_000, 0, 20, true},
		{"for any picture", 180_000, 0, 20, false}, // in the middle of what fits: the copy of the catalog takes a part, and grows with each table
		{"for the entries", 60_000, 0, 0, false},
		{"although the tape said so", 3_000_000, 60_000, 0, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := newTold(t)
			files, entries := map[string]string{}, map[string]string{}
			for i := range 20 {
				path := fmt.Sprintf("%02d", i)
				files[path], entries[path] = path, path+"|"+strings.Repeat(path, 25_000)
			}
			s.scan(files)
			s.tell(entries)
			w := s.newTape()
			w.add(slices.Sorted(maps.Keys(files))...)
			usage, err := w.volume.Usage()
			s.ok(err)
			w.put("filler.bin", noon, make([]byte, usage.Free-test.room))
			w.record()
			if test.ends > 0 {
				usage, err := w.volume.Usage()
				s.ok(err)
				s.ok(w.tape.EndAt(usage.Used() + test.ends))
			}
			info, err := w.describe(t.Context(), w.volume)
			s.ok(err)
			w.remount()
			if lines := w.lines(); len(lines) != 21 || info.Content.Files != 20 {
				t.Errorf("the tape describes %d files", len(lines))
			}
			if test.entries == 0 {
				if info.Summary != nil {
					t.Errorf("the tape says it has %+v", info.Summary)
				}
				return
			}
			if info.Summary == nil || info.Summary.Entries != test.entries || (info.Summary.Pictures > 0) != test.pictures || info.Summary.Pictures == 20 {
				t.Fatalf("summary = %+v", info.Summary)
			}
			f, err := Open(t.Context(), w.volume)
			s.ok(err)
			if got := entriesOf(t, f); (strings.Contains(got["00"], "|")) != test.pictures || strings.Contains(got["19"], "|") {
				t.Error("not the first pictures are on the tape")
			}
		})
	}
}

// A tape that takes no new names any more has everything under the first ones.
func TestNoRoomForTheNamesOfASummary(t *testing.T) {
	t.Parallel()
	s := newTold(t)
	s.kind = "photos"
	a := &album{household: s.household, previews: map[catalog.SHA256][]byte{}}
	s.writer.Photos = &Photos{Log: slog.New(slog.DiscardHandler), Previews: a, Page: func(io.Writer, Page) error { return nil }}
	s.scan(map[string]string{"A/one.jpg": "1"})
	s.tell(map[string]string{"A": "A|red"})
	w := s.newTape()
	w.add("A/one.jpg")
	w.record()
	_, err := w.describe(t.Context(), &onlySomeNames{w.volume, 4})
	s.ok(err)
	w.remount()
	if _, err := w.volume.Stat("_tapeshelf/summary.new/index.html"); err != nil {
		t.Error(err)
	}
	s.wantEntries("without new names", w, "A")
	w.finish()
	f := s.wantEntries("later", w, "A")
	if f.Photos == nil {
		t.Error("the tape has no page with photos")
	}
	if names := w.folderFiles(); slices.ContainsFunc(names, func(n string) bool { return strings.Contains(n, unfinished) }) {
		t.Errorf("the folder has %q", names)
	}
}

// onlySomeNames is full after some changes of names.
type onlySomeNames struct {
	tape.Volume
	left int
}

func (v *onlySomeNames) Rename(from, to string) error {
	if v.left == 0 {
		if _, err := v.Stat(from); err != nil {
			return err
		}
		return tape.ErrNoSpace
	}
	err := v.Volume.Rename(from, to)
	if err == nil {
		v.left--
	}
	return err
}

// The README finds a title on this tape and on the others.
func TestTheReadmeOfATapeWithASummary(t *testing.T) {
	t.Parallel()
	s := newTold(t)
	s.scan(map[string]string{"A/one": "1", "A/sub/pack": "2", "B/two": "3", "C/three": "4", "moved": "5"})
	first, second := s.newTape(), s.newTape()
	first.add("A/one", "moved")
	first.pack("A/sub/pack")
	first.record()
	second.add("A/one", "B/two", "C/three")
	second.record()
	s.scan(map[string]string{"moved": "", "here/now": "5"})
	s.tell(map[string]string{"A": "It's ZAżółć $(touch no)", "B": "Something else", "C": "C: it's ZAż", "here": "here it's ZAż"})
	first.finish()
	second.finish()
	out := t.TempDir()
	steps := follow(t, first, out)
	found, all, ok := strings.Cut(steps["W"], "title|path|tape\n")
	if lines := strings.Split(strings.TrimSpace(found), "\n"); !ok || len(lines) != 2 || !strings.Contains(lines[0], `"path":"A"`) || !strings.Contains(lines[1], `"path":"here"`) {
		t.Errorf("on this tape, the commands find\n%s", steps["W"])
	}
	want := "C: it's ZAż|C|T002\nIt's ZAżółć $(touch no)|A|T001\nIt's ZAżółć $(touch no)|A|T002\nhere it's ZAż|here|T001\n"
	if strings.TrimSpace(all) != strings.TrimSpace(want) {
		t.Errorf("on all tapes, the commands find\n%s\nwant\n%s", all, want)
	}

	text := func(w *written) string {
		content, err := os.ReadFile(filepath.Join(w.tape.FilesDir(), "_tapeshelf", readmeFile))
		s.ok(err)
		return strings.Join(strings.Fields(string(content)), " ")
	}
	for _, want := range []string{"the exporter romm, has said what the files are, on 2021-03-04", "for 2 of its files and folders", "_tapeshelf/summary/index.html"} {
		if !strings.Contains(text(first), want) {
			t.Errorf("the README does not say %q:\n%s", want, text(first))
		}
	}
	const foreign = "That page was made by the exporter romm, and not by tapeshelf."
	if strings.Contains(text(first), foreign) {
		t.Error("the README says that the page of tapeshelf is that of the exporter")
	}
	s.own = true
	first.finish()
	if !strings.Contains(text(first), foreign) {
		t.Error("the README does not say who has made the page")
	}
}

// almostFullVolume models the last free megabytes of a larger LTFS volume. Its free
// space and every write are real; the already consumed gigabyte needs no test file.
type almostFullVolume struct {
	tape.Volume
	capacity int64
}

func (v almostFullVolume) Usage() (tape.Usage, error) {
	u, err := v.Volume.Usage()
	u.Capacity = v.capacity
	return u, err
}

// A large exporter page uses the end reserve, even when the last planned item just fits.
func TestALargeExporterPageFitsTheEndReserve(t *testing.T) {
	t.Parallel()
	s := newTold(t)
	s.scan(map[string]string{"one": "1"})
	s.tell(map[string]string{"one": "One"})
	s.own = true
	s.view = map[string][]byte{"index.html": bytes.Repeat([]byte("page "), 600_000)} // 3 MB, well over 100 kB
	w := s.newTape()
	w.add("one")
	w.record()
	w.volume = almostFullVolume{Volume: w.volume, capacity: 1_000_000_000}
	u, err := w.volume.Usage()
	s.ok(err)
	in := plan.Input{Force: true, CatalogFiles: 2, SummaryBytes: 1024,
		Open:  []plan.Open{{Number: 1, Capacity: u.Capacity, Free: u.Free, Files: 1}},
		Items: []plan.Item{{ID: 2, Files: 1, Entries: 1}}}
	// Find the largest whole item accepted by the real planner, without copying its arithmetic.
	low, high := int64(1), u.Free
	for low < high {
		mid := low + (high-low+1)/2
		in.Items[0].Bytes = mid
		p := plan.Make(in)
		if len(p.Volumes) == 1 && slices.Contains(p.Volumes[0].Items, int64(2)) {
			low = mid
		} else {
			high = mid - 1
		}
	}
	in.Items[0].Bytes = low
	p := plan.Make(in)
	if len(p.Volumes) != 1 || !slices.Equal(p.Volumes[0].Items, []int64{2}) {
		t.Fatalf("the last item has no place: %+v", p)
	}
	in.Items[0].Bytes++
	if more := plan.Make(in); len(more.Homeless) != 1 {
		t.Fatalf("one more byte still fits: %+v", more)
	}
	s.scan(map[string]string{"payload.bin": strings.Repeat("x", int(low))})
	w.add("payload.bin")
	info := w.finish()
	f := s.wantEntries("at the planning limit", w, "one")
	if info.Content.Files != 2 || f.Summary == nil || !f.Summary.OwnView || !bytes.Equal(f.read(t, SummaryPage), s.view["index.html"]) {
		t.Errorf("the full tape did not keep its exporter page: content %+v, summary %+v", info.Content, f.Summary)
	}
}

// Summary entries and pictures take their space before Photos chooses its previews.
func TestPhotosPreviewsUseWhatTheSummaryLeaves(t *testing.T) {
	t.Parallel()
	a := newAlbum(t)
	s := &told{household: a.household, entries: map[string]string{}, pictures: map[catalog.SHA256][]byte{},
		view: map[string][]byte{"index.html": []byte("the summary page")}}
	s.writer.Summaries = &Summaries{Log: slog.New(slog.DiscardHandler), Of: s.of}
	var paths []string
	for i := range 20 {
		paths = append(paths, fmt.Sprintf("2019/%02d.jpg", i))
	}
	a.shoot(paths...)
	for _, path := range paths {
		a.previews[a.hash(path)] = bytes.Repeat([]byte(path), 50_000/len(path))
	}
	s.tell(map[string]string{"2019": "Album|" + strings.Repeat("s", 100_000)})
	var counts []int64
	for _, withSummary := range []bool{false, true} {
		s.none = !withSummary
		w := s.newTape()
		w.add(paths...)
		u, err := w.volume.Usage()
		s.ok(err)
		w.put("filler.bin", noon, make([]byte, u.Free-600_000))
		info := w.finish()
		f, err := Open(t.Context(), w.volume)
		s.ok(err)
		s.ok(f.Check(t.Context()))
		if info.Content.Files != 20 || info.Photos == nil || info.Photos.Files != 20 || info.Photos.Previews == 0 || info.Photos.Previews >= 20 {
			t.Fatalf("with summary %t: content %+v, photos %+v", withSummary, info.Content, info.Photos)
		}
		counts = append(counts, info.Photos.Previews)
		shown, have := w.onTape(), int64(0)
		for _, photo := range shown {
			if photo.missing == "" {
				have++
			} else if photo.missing != string(NoRoom) {
				t.Errorf("a preview was lost for another reason: %+v", photo)
			}
		}
		if len(shown) != 20 || have != info.Photos.Previews {
			t.Errorf("the Photos page has %d photos, %d previews; tape.json has %+v", len(shown), have, info.Photos)
		}
		if withSummary {
			if entries := entriesOf(t, f); len(entries) != 1 || entries["2019"] != s.entries["2019"] {
				t.Errorf("the summary did not keep its entry and complete picture; paths %v", slices.Sorted(maps.Keys(entries)))
			}
			if f.Summary == nil || f.Summary.Entries != 1 || f.Summary.Pictures != 1 {
				t.Errorf("previews cost the summary its room: %+v", f.Summary)
			}
		}
	}
	if counts[1] >= counts[0] {
		t.Errorf("previews did not give room to the summary: without %d, with %d", counts[0], counts[1])
	}
}
