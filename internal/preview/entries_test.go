package preview_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/preview"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/preview/previewtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
)

// A red rectangle of 600x300, and the same with a blue one after it. cwebp -lossless and
// img2webp have made them.
const (
	redWebP   = "UklGRioAAABXRUJQVlA4TB0AAAAvV8JKAAcQRY7+BwQkSf//hxH9z/jPf/7zn/+fBwA="
	movesWebP = "UklGRqAAAABXRUJQVlA4WAoAAAACAAAAVwIAKwEAQU5JTQYAAAD/////AABBTk1GNgAAAAAAAAAAAFcCACsBAGQAAAJWUDhMHQAAAC9XwkoABxBFjv4HBCRJ//+HEf3P+M9//vOf/58HAEFOTUY2AAAAAAAAAAAAVwIAKwEAZAAAAFZQOEwdAAAAL1fCSgAHEFHk/gcEJEn//4cR/c/4z3/+85//nwcA"
)

func webp(t *testing.T, text string) []byte {
	t.Helper()
	content, err := base64.StdEncoding.DecodeString(text)
	must(t, err)
	return content
}

func pngOf(t *testing.T, width, height int, c color.Color) []byte {
	t.Helper()
	m := image.NewNRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		for x := range width {
			m.Set(x, y, c)
		}
	}
	var b bytes.Buffer
	must(t, png.Encode(&b, m))
	return b.Bytes()
}

// pngSays makes a PNG claim another size, with a right checksum.
func pngSays(content []byte, width, height uint32) []byte {
	content = bytes.Clone(content)
	binary.BigEndian.PutUint32(content[16:], width)
	binary.BigEndian.PutUint32(content[20:], height)
	binary.BigEndian.PutUint32(content[29:], crc32.ChecksumIEEE(content[12:29]))
	return content
}

// segments returns the markers of a JPEG before its pixels.
func segments(t *testing.T, content []byte) (all []string) {
	t.Helper()
	for at := 2; ; {
		marker := content[at+1]
		if content[at] != 0xff {
			t.Fatalf("there is no marker at %d", at)
		}
		all = append(all, fmt.Sprintf("%x", marker))
		if marker == 0xda {
			return all
		}
		at += 2 + int(binary.BigEndian.Uint16(content[at+2:]))
	}
}

// This runs the real program on every sort of picture that an exporter may send.
func TestEntryPicture(t *testing.T) {
	t.Parallel()
	previewtest.Need(t)
	turned := previewtest.Photo{Width: 600, Height: 300, Make: "Example", Orientation: 6, Taken: "2024:05:01 12:30:00", Latitude: 10.5, Longitude: 20.25}.JPEG()
	comment := slices.Concat(turned[:2], []byte{0xff, 0xfe, 0, 9}, []byte("comment"), turned[2:])
	for name, test := range map[string]struct {
		content       []byte
		width, height int
		red, green    uint32 // of the first pixel
	}{
		"jpeg":          {comment, 200, 400, 220, 0},
		"small":         {previewtest.Photo{Width: 40, Height: 30}.JPEG(), 40, 30, 220, 0},
		"png":           {pngOf(t, 600, 300, color.NRGBA{R: 220, A: 255}), 400, 200, 220, 0},
		"transparent":   {pngOf(t, 600, 300, color.NRGBA{}), 400, 200, 255, 255},
		"webp":          {webp(t, redWebP), 400, 200, 200, 0},
		"animated webp": {webp(t, movesWebP), 400, 200, 200, 0},
	} {
		// What it is called plays no role.
		content, failure, err := preview.Tools{}.EntryPicture(t.Context(), file(t, "cover.svg", test.content).Open)
		must(t, err)
		if failure != "" {
			t.Errorf("%s: %s", name, failure)
			continue
		}
		m := decoded(t, content)
		r, g, _, _ := m.At(5, 5).RGBA()
		near := func(a, b uint32) bool { return max(a, b)-min(a, b) < 8 }
		if size := m.Bounds().Size(); size.X != test.width || size.Y != test.height || !near(r>>8, test.red) || !near(g>>8, test.green) {
			t.Errorf("%s: %v, and the first pixel is %d %d", name, size, r>>8, g>>8)
		}
		// Tables, the size and the pixels, and at most the marker that says it is a JPEG: no
		// profile, no comment and nothing of a camera.
		for _, s := range segments(t, content) {
			if !slices.Contains([]string{"e0", "db", "c0", "c2", "c4", "dd", "da"}, s) {
				t.Errorf("%s: the picture has a segment %s", name, s)
			}
		}
	}
}

// Nothing of this reaches a program: there is none, and that would be another error.
func TestWhatIsNoPictureOfAnEntry(t *testing.T) {
	t.Parallel()
	photo := previewtest.Photo{Width: 40, Height: 30, Make: "Example"}.JPEG()
	i := bytes.Index(photo, []byte{0xff, 0xc0})
	wide := bytes.Clone(photo)
	copy(wide[i+5:], []byte{0xff, 0xff, 0xff, 0xff}) // 65535 x 65535
	small := pngOf(t, 4, 4, color.Black)
	canvas := webp(t, movesWebP)
	copy(canvas[24:], []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff})
	lossless := webp(t, redWebP)
	copy(lossless[21:], []byte{0xff, 0xff, 0xff, 0x0f}) // 16384 x 16384
	lossy := slices.Concat([]byte("RIFF\x00\x01\x00\x00WEBPVP8 \x00\x01\x00\x00\x30\x01\x00\x9d\x01\x2a"), []byte{0xff, 0x3f, 0xff, 0x3f}, make([]byte, 50))
	tools := preview.Tools{VipsThumbnail: "/nonexistent/vips"}
	for name, test := range map[string]struct {
		content []byte
		want    string
	}{
		"svg":             {[]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="9" height="9"/>`), "it is not a JPEG, PNG or WebP"},
		"svg with xml":    {[]byte(`<?xml version="1.0"?><svg/>`), "it is not a JPEG, PNG or WebP"},
		"pdf":             {[]byte("%PDF-1.7\n"), "it is not a JPEG, PNG or WebP"},
		"text":            {[]byte("cover"), "it is not a JPEG, PNG or WebP"},
		"gif":             {[]byte("GIF89a\x01\x00\x01\x00\x00\x00\x00\x00"), "it is not a JPEG, PNG or WebP"},
		"tiff":            {photoTIFF(), "it is not a JPEG, PNG or WebP"},
		"nothing":         {nil, "it is not a JPEG, PNG or WebP"},
		"heic":            {previewtest.HEIC, "it is not a JPEG, PNG or WebP"},
		"too many bytes":  {append(bytes.Clone(photo), make([]byte, 8<<20)...), "bytes, and 8388608 are allowed"},
		"huge png":        {pngSays(small, 100_000, 100_000), "it has 100000 x 100000 pixels, and 50 million are allowed"},
		"tall png":        {pngSays(small, 1, 1<<31), "it has 1 x 2147483648 pixels, and 50 million are allowed"},
		"a bit too large": {pngSays(small, 10_000, 5_001), "it has 10000 x 5001 pixels, and 50 million are allowed"},
		"huge jpeg":       {wide, "it has 65535 x 65535 pixels, and 50 million are allowed"},
		"huge webp":       {canvas, "it has 16777216 x 16777216 pixels, and 50 million are allowed"},
		"huge lossless":   {lossless, "it has 16384 x 16384 pixels, and 50 million are allowed"},
		"huge lossy":      {lossy, "it has 16383 x 16383 pixels, and 50 million are allowed"},
		"empty png":       {pngSays(small, 0, 7), "does not say how large it is"},
		"short png":       {small[:20], "does not say how large it is"},
		"short jpeg":      {photo[:i], "does not say how large it is"},
		"shorter jpeg":    {photo[:3], "does not say how large it is"},
		"endless jpeg":    {bytes.Repeat([]byte{0xff}, 100_000), "it is not a JPEG, PNG or WebP"},
		"odd jpeg":        {append([]byte{0xff, 0xd8}, bytes.Repeat([]byte{0xff}, 100_000)...), "does not say how large it is"},
		"odd webp":        {[]byte("RIFF\x00\x01\x00\x00WEBPJUNK                  "), "does not say how large it is"},
	} {
		content, failure, err := tools.EntryPicture(t.Context(), file(t, "cover.png", test.content).Open)
		if err != nil || content != nil || !strings.Contains(failure, test.want) {
			t.Errorf("%s: %q, %v, want %q", name, failure, err, test.want)
		}
	}
	// The largest size that is allowed gets there.
	if _, _, err := tools.EntryPicture(t.Context(), file(t, "cover.png", pngSays(small, 10_000, 5_000)).Open); err == nil {
		t.Error("a picture of 50 million pixels does not reach the program")
	}
}

func photoTIFF() []byte { return previewtest.Photo{Width: 4, Height: 4}.NEF() }

// What has the right beginning and is broken costs only itself, and so does a program that
// misbehaves.
func TestEntryPicturesThatFail(t *testing.T) {
	t.Parallel()
	previewtest.Need(t)
	photo := previewtest.Photo{Width: 600, Height: 300}.JPEG()
	cut := pngOf(t, 600, 300, color.White)
	for name, test := range map[string]struct {
		script  []string
		content []byte
		limit   time.Duration
		want    string
	}{
		"broken png": {nil, slices.Concat(cut[:33], bytes.Repeat([]byte("x"), 1000)), 0, "could not read it"},
		"hangs":      {[]string{"exec sleep 1000"}, photo, 200 * time.Millisecond, "did not finish within 200ms"},
		"crash":      {[]string{"kill -SEGV $$"}, photo, 0, "crashed (segmentation fault)"},
		"garbage":    {[]string{"echo '<svg>'"}, photo, 0, "no picture"},
		"no modules": {[]string{`echo "in $VIPSHOME" >&2; exit 1`}, photo, 0, "in /nonexistent"},
		"too large":  {[]string{"exec cat"}, photo, 0, "no picture of at most 400 pixels"},
	} {
		tools := preview.Tools{PictureLimit: test.limit}
		if test.script != nil {
			tools.VipsThumbnail = previewtest.Script(t, test.script...)
		}
		content, failure, err := tools.EntryPicture(t.Context(), file(t, "a", test.content).Open)
		if err != nil || content != nil || !strings.Contains(failure, test.want) {
			t.Errorf("%s: %q, %v, want %q", name, failure, err, test.want)
		}
	}
	// The end of tapeshelf is not the fault of a picture.
	ctx, stop := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer stop()
	if _, failure, err := (preview.Tools{VipsThumbnail: previewtest.Script(t, "exec sleep 1000")}).EntryPicture(ctx, file(t, "a", photo).Open); failure != "" || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("at the end of the context: %q, %v", failure, err)
	}

	// The other programs do not matter.
	must(t, preview.Tools{ExifTool: "/nonexistent", FFmpeg: "/nonexistent"}.CheckEntryPictures(t.Context()))
	for _, vips := range []string{"/nonexistent", previewtest.Script(t, "exit 1")} {
		if err := (preview.Tools{VipsThumbnail: vips}).CheckEntryPictures(t.Context()); err == nil || !strings.Contains(err.Error(), "does not work") {
			t.Errorf("with %s: %v", vips, err)
		}
	}
}

func entriesIn(t *testing.T, dir string) (*preview.Entries, *store.Previews) {
	t.Helper()
	p, replaced, err := store.OpenPreviews(t.Context(), dir)
	must(t, errors.Join(err, replaced))
	t.Cleanup(func() { p.Close() })
	return &preview.Entries{Store: p}, p
}

func TestEntries(t *testing.T) {
	t.Parallel()
	e, _ := entriesIn(t, t.TempDir())
	ctx := t.Context()
	hash := func(n int) catalog.SHA256 { return *catalogtest.Hash(fmt.Sprint(n)) }
	const films, games = 3, 8
	var made []preview.MadeEntry
	for n := range 1200 {
		made = append(made, preview.MadeEntry{Hash: hash(n), JPEG: fmt.Appendf(nil, "picture %d", n)})
	}
	must(t, e.Keep(ctx, films, 1, made))
	must(t, e.Keep(ctx, games, 1, []preview.MadeEntry{{Hash: hash(1), JPEG: []byte("another")}, {Hash: hash(2), Failure: "broken", Name: "pictures/2"}}))

	// In parts, each once, in the same order.
	var all []catalog.SHA256
	total := int64(0)
	for after := (catalog.SHA256{}); ; {
		some, err := e.List(ctx, films, after, 500)
		must(t, err)
		for _, p := range some {
			all, total, after = append(all, p.Hash), total+p.Bytes, p.Hash
		}
		if len(some) < 500 {
			break
		}
	}
	sorted := slices.IsSortedFunc(all, func(a, b catalog.SHA256) int { return bytes.Compare(a[:], b[:]) })
	if n, size, err := e.Usage(ctx, films); err != nil || len(all) != 1200 || !sorted || n != 1200 || size != total {
		t.Errorf("the list has %d pictures with %d bytes, and there are %d with %d, %v", len(all), total, n, size, err)
	}
	if list, err := e.List(ctx, games, catalog.SHA256{}, 10); err != nil || len(list) != 1 || list[0] != (preview.EntryPicture{Hash: hash(1), Bytes: 7}) {
		t.Errorf("the other collection has %v, %v", list, err)
	}
	have, err := e.Have(ctx, games, []catalog.SHA256{hash(1), hash(2), hash(3)})
	if err != nil || !maps.Equal(have, map[catalog.SHA256]int64{hash(1): 7}) {
		t.Errorf("it has %v, %v", have, err)
	}
	tags, err := e.Tags(ctx, games, []catalog.SHA256{hash(1), hash(2), hash(3)})
	if _, tag, err2 := e.Picture(ctx, games, hash(1)); err != nil || err2 != nil || len(tags) != 1 || len(tag) < 5 || tags[hash(1)] != tag {
		t.Errorf("the tags are %v, and the one of the picture %q, %v, %v", tags, tag, err, err2)
	}
	jpeg := func(collection int64, n int) string {
		t.Helper()
		content, err := e.JPEG(ctx, collection, hash(n))
		must(t, err)
		return string(content)
	}
	if jpeg(films, 1) != "picture 1" || jpeg(games, 1) != "another" || jpeg(games, 2) != "" || jpeg(games, 5000) != "" {
		t.Error("a picture is another one")
	}

	must(t, e.Delete(ctx, films, all))
	if n, size, err := e.Usage(ctx, films); err != nil || n != 0 || size != 0 || jpeg(games, 1) != "another" {
		t.Errorf("after the deletion, there are %d pictures with %d bytes, %v", n, size, err)
	}
	if rows, err := e.Collections(ctx); err != nil || !slices.Equal(rows, []int64{games}) {
		t.Errorf("the collections are %v, %v", rows, err)
	}
}

// A failure has three chances, each with another answer of the exporter.
func TestTriesOfAnEntryPicture(t *testing.T) {
	t.Parallel()
	e, _ := entriesIn(t, t.TempDir())
	hash := *catalogtest.Hash("a")
	done := func(run int64) (done bool) {
		t.Helper()
		must(t, e.Tried(t.Context(), 1, run, func(_ catalog.SHA256, d bool) { done = d }))
		return done
	}
	for run := int64(1); run <= 3; run++ {
		must(t, e.Keep(t.Context(), 1, run, []preview.MadeEntry{{Hash: hash, Failure: fmt.Sprint("broken ", run), Name: "pictures/a"}}))
		if !done(run) || done(run+1) != (run == 3) {
			t.Errorf("after %d failures, it is done for this answer: %t, and for the next one: %t", run, done(run), done(run+1))
		}
	}
	n, first, err := e.Failed(t.Context(), 1, 10)
	if err != nil || n != 1 || len(first) != 1 || first[0].String() != "pictures/a: broken 3" {
		t.Errorf("%d have failed: %v, %v", n, first, err)
	}
	must(t, e.Keep(t.Context(), 1, 9, []preview.MadeEntry{{Hash: hash, JPEG: []byte("x")}}))
	if n, first, err := e.Failed(t.Context(), 1, 10); err != nil || n != 0 || first != nil || !done(10) {
		t.Errorf("after it has worked, %d have failed: %v, %v", n, first, err)
	}
}

// What was stored before Sync is in the file itself, whatever becomes of the log beside it.
func TestEntriesSurviveAPowerCut(t *testing.T) {
	t.Parallel()
	dir, after := t.TempDir(), t.TempDir()
	e, p := entriesIn(t, dir)
	hash := *catalogtest.Hash("a")
	must(t, e.Keep(t.Context(), 1, 1, []preview.MadeEntry{{Hash: hash, JPEG: []byte("x")}}))
	if done, err := p.Sync(t.Context()); err != nil || !done {
		t.Fatalf("done: %t, %v", done, err)
	}
	content, err := os.ReadFile(filepath.Join(dir, store.PreviewsFileName))
	must(t, err)
	must(t, os.WriteFile(filepath.Join(after, store.PreviewsFileName), content, 0o600))
	e, _ = entriesIn(t, after)
	if got, err := e.JPEG(t.Context(), 1, hash); err != nil || string(got) != "x" {
		t.Errorf("after the power cut: %q, %v", got, err)
	}
}

// The same bytes can be a photo and the picture of an entry, in the same collection. Whoever
// deletes the one leaves the other alone.
func TestPhotosAndEntriesAreApart(t *testing.T) {
	t.Parallel()
	bubble(t, func(r *rig) {
		ctx := r.t.Context()
		r.create("games", collection.Archive)
		r.write("photos/a.jpg=1")
		r.scan()
		r.run()
		c, err := r.collections.Described(ctx, "photos")
		must(t, err)
		games, err := r.collections.Described(ctx, "games")
		must(t, err)
		e := preview.Entries{Store: r.previews}
		photo := *catalogtest.Hash("1") // the content of the photo
		must(t, e.Keep(ctx, c.Row, 1, []preview.MadeEntry{{Hash: photo, JPEG: []byte("cover")}, {Hash: *catalogtest.Hash("no photo"), JPEG: []byte("1")}}))
		must(t, e.Keep(ctx, games.Row, 1, []preview.MadeEntry{{Hash: photo, JPEG: []byte("12")}}))
		usage := func() string {
			list, err := r.Usage(ctx)
			must(t, err)
			return fmt.Sprintf("%+v", list)
		}
		if got := usage(); !strings.Contains(got, "EntryBytes:6}") || !strings.Contains(got, "{Collection:games Bytes:0 EntryBytes:2}") || strings.Contains(got, "{Collection:photos Bytes:0") {
			t.Errorf("they take %s", got)
		}

		must(t, e.Delete(ctx, games.Row, []catalog.SHA256{photo}))
		must(t, e.Delete(ctx, c.Row, []catalog.SHA256{photo}))
		if picture, _, err := r.Picture(ctx, c.Row, photo); err != nil || picture == nil {
			t.Errorf("the photo went with the entries: %v", err)
		}
		must(t, e.Keep(ctx, games.Row, 1, []preview.MadeEntry{{Hash: photo, JPEG: []byte("12")}}))

		// The photos go, and every preview that no file needs.
		must(t, r.collections.Delete(ctx, "photos"))
		settle()
		rows, err := r.previews.Read().ListPreviewUsage(ctx)
		must(t, err)
		n, _, err := e.Usage(ctx, c.Row)
		must(t, err)
		if picture, err := e.JPEG(ctx, games.Row, photo); err != nil || len(rows) != 0 || n != 1 || string(picture) != "12" {
			t.Errorf("there are previews of %d collections; of the entries, %d are left, and the other collection has %q, %v", len(rows), n, picture, err)
		}
	})
}
