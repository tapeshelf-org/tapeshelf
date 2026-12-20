package ontape

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// album is a household whose collection has photos, with their previews by the hash.
type album struct {
	*household
	previews map[catalog.SHA256][]byte
	missing  map[catalog.SHA256]Missing
	broken   error
}

func newAlbum(t *testing.T) *album {
	h := newHousehold(t)
	a := &album{household: h, previews: map[catalog.SHA256][]byte{}, missing: map[catalog.SHA256]Missing{}}
	h.kind = "photos"
	h.writer.Photos = &Photos{
		Log: slog.New(slog.DiscardHandler), Previews: a,
		Page:   func(out io.Writer, p Page) error { return json.NewEncoder(out).Encode(p) },
		Assets: map[string][]byte{"page-0a.css": []byte("css"), "page-0b.js": []byte("js")},
	}
	return a
}

func (a *album) Of(_ context.Context, collection string) (CollectionPreviews, error) {
	if collection != "games" {
		return nil, fmt.Errorf("no collection %q", collection)
	}
	return a, nil
}

func (a *album) Known(_ context.Context, hashes []catalog.SHA256) (map[catalog.SHA256]Preview, error) {
	known := map[catalog.SHA256]Preview{}
	for _, h := range hashes {
		if p, ok := a.previews[h]; ok {
			known[h] = Preview{Bytes: int64(len(p))}
		} else if why, ok := a.missing[h]; ok {
			known[h] = Preview{Missing: why}
		}
	}
	return known, nil
}

func (a *album) JPEG(_ context.Context, h catalog.SHA256) ([]byte, error) {
	return a.previews[h], a.broken
}

// shoot puts photos on the NAS and makes previews of them.
func (a *album) shoot(paths ...string) {
	a.Helper()
	files := map[string]string{}
	for _, path := range paths {
		files[path] = "original of " + path
	}
	a.scan(files)
	for _, path := range paths {
		a.previews[a.hash(path)] = []byte("preview of " + path)
	}
}

func (a *album) hash(path string) catalog.SHA256 { return *a.file(path).SHA256 }

// shown is a photo as the files on a tape have it.
type shown struct{ preview, taken, missing, where string }

// onTape reads every file with photos and checks that they agree.
func (w *written) onTape() map[string]shown {
	w.h.Helper()
	f, err := Open(w.h.Context(), w.volume)
	w.h.ok(err)
	w.h.ok(f.Check(w.h.Context()))
	read := func(name string) []byte {
		w.h.Helper()
		var content []byte
		w.h.ok(f.file(w.h.Context(), name, func(in io.Reader) (err error) { content, err = io.ReadAll(in); return err }))
		return content
	}
	var page Page
	w.h.ok(json.Unmarshal(read(pageFile), &page))
	script := func(function, name string, number int64, into any) {
		w.h.Helper()
		text, ok := strings.CutPrefix(string(read(name)), fmt.Sprintf("tapeshelf.%s(%d, ", function, number))
		text, end := strings.CutSuffix(text, ");\n")
		if !ok || !end {
			w.h.Fatalf("%s is no script", name)
		}
		w.h.ok(json.Unmarshal([]byte(text), into))
	}

	zipped := map[string]string{}
	for _, file := range f.Files {
		if !zipName.MatchString(file.Name) {
			continue
		}
		content := read(file.Name)
		z, err := zip.NewReader(bytes.NewReader(content), int64(len(content)))
		w.h.ok(err)
		for _, e := range z.File {
			in, err := e.Open()
			w.h.ok(err)
			picture, err := io.ReadAll(in)
			w.h.ok(err)
			if !regexp.MustCompile(`^[0-9a-f]{64}\.jpg$`).MatchString(e.Name) || e.Method != zip.Store {
				w.h.Errorf("%s has %q with the method %d", file.Name, e.Name, e.Method)
			}
			zipped[file.Name+"/"+e.Name] = string(picture)
		}
	}

	z, err := zstd.NewReader(bytes.NewReader(read(previewsFile)))
	w.h.ok(err)
	defer z.Close()
	list, err := io.ReadAll(z)
	w.h.ok(err)
	lines := strings.Split(strings.TrimSpace(string(list)), "\n")[1:]

	var rows [][]any
	for _, l := range page.Lists {
		if l.First != int64(len(rows)) {
			w.h.Errorf("the list %d begins with %d, want %d", l.Number, l.First, len(rows))
		}
		var some [][]any
		script("photos", listFile(l.Number), l.Number, &some)
		rows = append(rows, some...)
	}
	if len(rows) != len(lines) || int64(len(rows)) != f.Photos.Files {
		w.h.Fatalf("there are %d photos in the page and %d in the list, want %d", len(rows), len(lines), f.Photos.Files)
	}
	found, withPreview := map[string]shown{}, int64(0)
	for i, row := range rows {
		fields, err := split(lines[i], nil)
		w.h.ok(err)
		one := shown{taken: row[2].(string), missing: row[6].(string), where: row[0].(string)}
		if len(row) > 7 {
			one.where = fmt.Sprint(row[7], " ", row[8], " ", row[9])
		}
		if number := int64(row[4].(float64)); number > 0 {
			var pictures []string
			script("pictures", picturesFile(number), number, &pictures)
			picture, err := base64.StdEncoding.DecodeString(pictures[int(row[5].(float64))])
			w.h.ok(err)
			if one.preview = string(picture); zipped[fields[1]+"/"+fields[0]+".jpg"] != one.preview {
				w.h.Errorf("%s is %q in the page and %q in %s", fields[7], one.preview, zipped[fields[1]+"/"+fields[0]+".jpg"], fields[1])
			}
			withPreview++
		}
		if one.missing != fields[4] || one.taken != fields[5] || (one.preview == "") != (one.missing != "") {
			w.h.Errorf("the list has %q, the page %q", fields, row)
		}
		found[fields[7]] = one
	}
	if withPreview != f.Photos.Previews {
		w.h.Errorf("%d photos have a preview, want %d", withPreview, f.Photos.Previews)
	}
	return found
}

// folderFiles are the names in the folder of the tape.
func (w *written) folderFiles() (names []string) {
	w.h.Helper()
	files, err := w.volume.List(w.h.Context())
	w.h.ok(err)
	for _, f := range files {
		if name, ok := strings.CutPrefix(f.Path, folder); ok && !strings.HasPrefix(name, "versions/") {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// A tape with photos shows each of them once, with everything that the page needs.
func TestPhotos(t *testing.T) {
	t.Parallel()
	a := newAlbum(t)
	odd := "2019/a \"quoted\"\n</script><b>\u2028 \xff.jpg"
	a.shoot("2019/one.jpg", "2019/film.mov", "2019/small.jpg", odd, "2020/raw.nef", "2020/late.jpg", "2020/notes.txt")
	a.scan(map[string]string{"2021/again.jpg": a.files["2019/one.jpg"]})
	delete(a.previews, a.hash("2020/raw.nef"))
	delete(a.previews, a.hash("2020/late.jpg"))
	a.missing[a.hash("2020/raw.nef")] = Unreadable
	a.ok(a.store.WriteTx(t.Context(), func(q *gen.Queries) error {
		contents, err := q.ListHashes(t.Context(), []int64{1, 2, 3, 4, 5, 6, 7})
		if err != nil {
			return err
		}
		for _, c := range contents {
			if catalog.SHA256(c.Sha256) == a.hash("2019/film.mov") {
				err = catalog.In(t.Context(), q).SetPhotoDetails(a.collection, c.ID, catalog.PhotoDetails{
					Version: 1, Taken: time.Date(2018, 7, 1, 23, 30, 0, 0, time.UTC), Duration: 83 * time.Second, WithGPS: true,
					Position: &catalog.Position{Latitude: 54.321987, Longitude: 18.654321},
				})
			}
		}
		return err
	}))
	w := a.newTape()
	if info, err := w.describe(t.Context(), w.volume); err != nil || info.Photos != nil {
		t.Fatalf("an empty tape has photos: %v, %v", info.Photos, err)
	}
	w.wantFolder(t)
	w.add("2019/one.jpg", "2019/film.mov", "2020/raw.nef", "2020/late.jpg", "2020/notes.txt")
	w.pack("2019/small.jpg", odd)
	w.finish()

	local := func(path string) string {
		return time.Unix(onTheWall(a.times[path].Local()), 0).UTC().Format(wallClock)
	}
	name := escape(odd)
	want := map[string]shown{
		"2019/one.jpg":   {"preview of 2019/one.jpg", local("2019/one.jpg"), "", "2019/one.jpg"},
		"2021/again.jpg": {"preview of 2019/one.jpg", local("2021/again.jpg"), "", "file 2019/one.jpg "},
		"2019/film.mov":  {"preview of 2019/film.mov", "2018-07-01T23:30:00", "", "2019/film.mov"},
		"2019/small.jpg": {"preview of 2019/small.jpg", local("2019/small.jpg"), "", "pack 2019/pack-0001.tar 2019/small.jpg"},
		name:             {"preview of " + odd, local(odd), "", "pack 2019/pack-0001.tar " + strings.ReplaceAll(odd, "\xff", "\ufffd")},
		"2020/raw.nef":   {"", local("2020/raw.nef"), "unreadable", "2020/raw.nef"},
		"2020/late.jpg":  {"", local("2020/late.jpg"), "not_made", "2020/late.jpg"},
	}
	if got := w.onTape(); !maps.Equal(got, want) {
		t.Errorf("the tape shows\n%q\nwant\n%q", got, want)
	}

	// Where somebody was is not for a tape that leaves the house. The catalog has it, if the
	// user wants it there.
	for path, content := range readTree(t, filepath.Join(w.tape.FilesDir(), "_tapeshelf")) {
		if strings.HasSuffix(path, ".zst") && path != catalogFile {
			z, err := zstd.NewReader(strings.NewReader(content))
			a.ok(err)
			plain, err := io.ReadAll(z)
			z.Close()
			a.ok(err)
			content = string(plain)
		}
		if strings.Contains(content, "54.3") || strings.Contains(content, "18.65") {
			t.Errorf("%s says where a photo was taken", path)
		}
		if strings.HasSuffix(path, ".js") && strings.ContainsAny(content, "<>\u2028") {
			t.Errorf("%s has a name that is not escaped: %s", path, content)
		}
	}

}

// The README speaks of the page and copies it.
func TestTheReadmeOfATapeWithPhotos(t *testing.T) {
	t.Parallel()
	a := newAlbum(t)
	a.shoot("2019/one.jpg", "2019/it's \"one\".jpg")
	w := a.newTape()
	w.add("2019/one.jpg")
	w.pack("2019/it's \"one\".jpg")
	w.finish()
	out := t.TempDir()
	follow(t, w, out)
	copied := readTree(t, filepath.Join(out, "page"))
	for name, content := range readTree(t, filepath.Join(w.tape.FilesDir(), "_tapeshelf")) {
		if _, isPage := ofPhotos(name); isPage && !zipName.MatchString(name) && name != previewsFile && copied[name] != content {
			t.Errorf("the commands did not copy %s", name)
		}
	}
	readme, err := os.ReadFile(filepath.Join(w.tape.FilesDir(), "_tapeshelf", readmeFile))
	a.ok(err)
	for _, text := range []string{"_tapeshelf/index.html", "_tapeshelf/previews.zip", "_tapeshelf/previews.csv.zst"} {
		if !strings.Contains(string(readme), text) {
			t.Errorf("the README does not mention %s:\n%s", text, readme)
		}
	}
	if strings.Contains(string(readme), "previews-2.zip") {
		t.Error("the README mentions a file that is not there")
	}
}

// Pictures that are on a tape are never written again, also if tapeshelf has deleted them.
func TestPhotosThatComeLater(t *testing.T) {
	t.Parallel()
	a := newAlbum(t)
	a.shoot("2019/a.jpg", "2019/b.jpg", "2020/c.jpg")
	late := a.previews[a.hash("2019/b.jpg")]
	delete(a.previews, a.hash("2019/b.jpg"))
	w := a.newTape()
	w.add("2019/a.jpg", "2019/b.jpg")
	w.finish()
	positions := func() map[string]tape.Position {
		files, err := w.volume.List(t.Context())
		a.ok(err)
		at := map[string]tape.Position{}
		for _, f := range files {
			if strings.Contains(f.Path, "previews") && strings.HasSuffix(f.Path, ".zip") || strings.Contains(f.Path, "/pictures-") || strings.Contains(f.Path, "/page-") {
				at[f.Path] = f.Position
			}
		}
		return at
	}
	first := positions()

	// Once more without anything new: the page is as it was.
	before := w.folderFiles()
	w.finish()
	if got := w.folderFiles(); !slices.Equal(got, before) {
		t.Errorf("the folder has %q, want %q as before", got, before)
	}

	clear(a.previews)
	a.missing[a.hash("2019/a.jpg")] = Elsewhere // which is this tape
	a.previews[a.hash("2019/b.jpg")] = late
	a.missing[a.hash("2020/c.jpg")] = Elsewhere
	w.add("2020/c.jpg")
	w.finish()
	got := w.onTape()
	for path, want := range map[string]string{"2019/a.jpg": "preview of 2019/a.jpg", "2019/b.jpg": "preview of 2019/b.jpg", "2020/c.jpg": "elsewhere"} {
		if got[path].preview+got[path].missing != want {
			t.Errorf("%s has %q, want %q", path, got[path], want)
		}
	}
	now := positions()
	for path, at := range first {
		if now[path] != at {
			t.Errorf("%s was written again", path)
		}
	}
	want := []string{
		"README.txt", "catalog.db.zst", "index.html", "manifest.csv.zst", "photos/list-0004.js", "photos/page-0a.css", "photos/page-0b.js",
		"photos/pictures-0001.js", "photos/pictures-0003.js", "previews-2.zip", "previews.csv.zst", "previews.zip", "tape.json",
	}
	if names := w.folderFiles(); !slices.Equal(names, want) {
		t.Errorf("the folder has %q, want %q", names, want)
	}
}

// At every moment, the tape has one whole description, with the previews or without them.
func TestAnInterruptedWriteOfPhotos(t *testing.T) {
	t.Parallel()
	a := newAlbum(t)
	a.shoot("2019/a.jpg", "2020/b.jpg")
	w := a.newTape()
	w.add("2019/a.jpg")
	w.finish()
	w.add("2020/b.jpg")
	w.record()
	whole := func(what string) {
		t.Helper()
		f, err := Open(t.Context(), w.volume)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if err := f.Check(t.Context()); err != nil {
			t.Errorf("%s: %v", what, err)
		}
		if f.Photos == nil || f.Photos.Previews < 1 {
			t.Errorf("%s: the tape has lost its previews: %+v", what, f.Photos)
		}
	}
	changes := 0
	if _, err := w.describe(t.Context(), &watched{Volume: w.volume, left: -1, after: func(what string) { changes++; whole(what) }}); err != nil {
		t.Fatal(err)
	}
	if changes < 20 {
		t.Fatalf("there were only %d changes", changes)
	}
	want := w.onTape()
	for stop := range changes {
		// A preview that the tape does not have yet, so that all files are written each time.
		path := fmt.Sprintf("2021/%d.jpg", stop)
		a.shoot(path)
		w.add(path)
		w.record()
		for _, left := range []int{stop, stop / 2} {
			if _, err := w.describe(t.Context(), &watched{Volume: w.volume, left: left}); err != nil && !errors.Is(err, errStopped) {
				t.Fatal(err)
			}
			whole(fmt.Sprint("stopped after ", left))
		}
		_, err := w.describe(t.Context(), w.volume)
		a.ok(err)
		want[path] = shown{preview: "preview of " + path, taken: time.Unix(onTheWall(a.times[path].Local()), 0).UTC().Format(wallClock), where: path}
		if got := w.onTape(); !maps.Equal(got, want) {
			t.Fatalf("after %d changes and once more, the tape shows\n%q\nwant\n%q", stop, got, want)
		}
		f, err := Open(t.Context(), w.volume)
		a.ok(err)
		listed := append(namesOf(f.Files), infoFile)
		if names := w.folderFiles(); len(names) != len(listed) {
			t.Fatalf("after %d changes, the folder has %q, but lists only %q", stop, names, listed)
		}
	}
}

// Previews never cost the description its place.
func TestNoRoomForPreviews(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name  string
		room  int64 // after the photos
		size  int   // of a preview
		ends  int64 // where the tape really ends, before that, or 0
		files int64
		some  bool
	}{
		{"for some of them", 600_000, 50_000, 0, 20, true},
		{"for none of them", 150_000, 100_000, 0, 20, false},
		{"not even for the page", 60_000, 10, 0, 0, false},
		{"the tape ends in the zip file", 3_000_000, 50_000, 200_000, 0, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			a := newAlbum(t)
			var paths []string
			for i := range 20 {
				paths = append(paths, fmt.Sprintf("2019/%02d%s.jpg", i, strings.Repeat("x", i))) // the last one is the newest
			}
			a.shoot(paths...)
			for _, path := range paths {
				a.previews[a.hash(path)] = bytes.Repeat([]byte(path), test.size/len(path))
			}
			w := a.newTape()
			w.add(paths...)
			usage, err := w.volume.Usage()
			a.ok(err)
			w.put("filler.bin", noon, make([]byte, usage.Free-test.room))
			w.record()
			if test.ends > 0 {
				usage, err := w.volume.Usage()
				a.ok(err)
				a.ok(w.tape.EndAt(usage.Used() + test.ends))
			}
			info, err := w.describe(t.Context(), w.volume)
			if err != nil {
				t.Fatal(err)
			}
			w.remount()
			if lines := w.lines(); len(lines) != 21 || info.Content.Files != 20 {
				t.Errorf("the tape describes %d files", len(lines))
			}
			if test.files == 0 {
				if info.Photos != nil {
					t.Errorf("the tape says it shows %+v", info.Photos)
				}
				if test.ends == 0 {
					w.wantFolder(t)
				}
				return
			}
			if info.Photos == nil || info.Photos.Files != test.files || (info.Photos.Previews > 0) != test.some || info.Photos.Previews == 20 {
				t.Fatalf("photos = %+v", info.Photos)
			}
			got := w.onTape()
			newest, oldest := got[paths[19]], got[paths[0]]
			if (newest.missing == "") != test.some || oldest.missing != string(NoRoom) {
				t.Errorf("the newest one has %.20q and the oldest one %.20q", newest, oldest)
			}
		})
	}
}

// Whatever is wrong with the previews, the tape is described.
func TestPreviewsThatCannotBeRead(t *testing.T) {
	t.Parallel()
	a := newAlbum(t)
	a.shoot("2019/a.jpg", "2020/b.jpg")
	w := a.newTape()
	w.add("2019/a.jpg")
	w.finish()
	w.add("2020/b.jpg")
	a.broken = errors.New("the database is broken")
	if info := w.finish(); info.Content.Files != 2 || info.Photos.Files != 1 {
		t.Errorf("the tape says %+v and %+v", info.Content, info.Photos)
	}
	if got := w.onTape(); len(got) != 1 || got["2019/a.jpg"].preview == "" {
		t.Errorf("the tape shows %q, want the page of before", got)
	}

	// The list of the previews is damaged: they are written again, and the old zip file stays.
	a.broken = nil
	w.change(previewsFile, []byte("nothing"))
	w.finish()
	got := w.onTape()
	if len(got) != 2 || got["2019/a.jpg"].preview == "" || got["2020/b.jpg"].preview == "" {
		t.Errorf("the tape shows %q", got)
	}
	if names := w.folderFiles(); !slices.Contains(names, "previews.zip") || !slices.Contains(names, "previews-2.zip") {
		t.Errorf("the folder has %q", names)
	}
}

// Without tools for previews, the page has only names.
func TestPhotosWithoutPreviews(t *testing.T) {
	t.Parallel()
	a := newAlbum(t)
	a.shoot("2019/a.jpg")
	a.writer.Photos.Previews = nil
	w := a.newTape()
	w.add("2019/a.jpg")
	if info := w.finish(); info.Photos.Files != 1 || info.Photos.Previews != 0 {
		t.Errorf("photos = %+v", info.Photos)
	}
	if got := w.onTape(); got["2019/a.jpg"].missing != string(NotMade) {
		t.Errorf("the tape shows %q", got)
	}
	out := t.TempDir()
	follow(t, w, out)
}

// Pictures in a collection of another kind are files like all others.
func TestNoPageForAnotherKind(t *testing.T) {
	t.Parallel()
	a := newAlbum(t)
	a.kind = "archive"
	a.shoot("2019/a.jpg")
	w := a.newTape()
	w.add("2019/a.jpg")
	info := w.finish()
	if names, want := w.folderFiles(), []string{"README.txt", "catalog.db.zst", "manifest.csv.zst", "tape.json"}; info.Photos != nil || !slices.Equal(slices.Sorted(slices.Values(names)), want) {
		t.Errorf("the folder has %q and tape.json has %+v", names, info.Photos)
	}
	readme, err := os.ReadFile(filepath.Join(w.tape.FilesDir(), "_tapeshelf", readmeFile))
	a.ok(err)
	if strings.Contains(string(readme), pageFile) || strings.Contains(string(readme), "previews") {
		t.Error("the README speaks of files that are not there")
	}
}
