package preview_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/preview"
	"github.com/tapeshelf-org/tapeshelf/internal/preview/previewtest"
)

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// file writes a file into a new folder and opens it.
func file(t testing.TB, name string, content []byte) preview.File {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	must(t, os.WriteFile(path, content, 0o644))
	modified := time.Date(2020, 2, 3, 4, 5, 6, 0, time.Local)
	must(t, os.Chtimes(path, modified, modified))
	f, err := os.Open(path)
	must(t, err)
	t.Cleanup(func() { f.Close() })
	return preview.File{Path: path, Open: f, ModTime: modified}
}

func maker(t testing.TB, tools preview.Tools) preview.Maker {
	previewtest.Need(t)
	m := tools.New()
	t.Cleanup(m.Close)
	return m
}

var everything = preview.Want{Px: 160, Details: true, GPS: true}

func show(d *catalog.PhotoDetails) string {
	if d == nil {
		return "no details"
	}
	from := map[catalog.TakenFrom]string{catalog.TakenFromPhoto: "photo", catalog.TakenFromVideo: "video", catalog.TakenFromFile: "file"}[d.TakenFrom]
	s := d.Taken.Format("2006-01-02 15:04:05 ") + from
	if d.UTCOffset != nil {
		s += " " + d.UTCOffset.String()
	}
	if d.Camera != "" {
		s += ", " + d.Camera
	}
	if d.Duration != 0 {
		s += ", " + d.Duration.String()
	}
	if d.Position != nil {
		s += fmt.Sprintf(", %.3f %.3f", d.Position.Latitude, d.Position.Longitude)
	}
	return s
}

func decoded(t *testing.T, content []byte) image.Image {
	t.Helper()
	m, err := jpeg.Decode(bytes.NewReader(content))
	if err != nil {
		t.Fatalf("the preview cannot be decoded: %v", err)
	}
	return m
}

// This runs the real programs on every sort of file.
//
// Not parallel: it changes time.Local.
func TestMake(t *testing.T) {
	zone := time.Local
	time.Local = time.FixedZone("test", 3600)
	defer func() { time.Local = zone }()

	photo := previewtest.Photo{
		Width: 400, Height: 300, Make: "Example", Model: "Example One", Taken: "2024:05:01 12:30:00", Offset: "+02:00",
		Latitude: -33.5, Longitude: 20.25,
	}
	turned := photo
	turned.Orientation = 6 // a quarter turn to the right
	m := maker(t, preview.Tools{})
	for _, test := range []struct {
		name          string
		content       []byte
		width, height int
		details       string
	}{
		{"a.jpg", photo.JPEG(), 160, 120, "2024-05-01 12:30:00 photo 2h0m0s, Example One, -33.500 20.250"},
		{"turned.JPG", turned.JPEG(), 120, 160, "2024-05-01 12:30:00 photo 2h0m0s, Example One, -33.500 20.250"},
		{"small.jpg", previewtest.Photo{Width: 40, Height: 30}.JPEG(), 40, 30, "2020-02-03 04:05:06 file"},
		{"raw.NEF", turned.NEF(), 120, 160, "2024-05-01 12:30:00 photo 2h0m0s, Example One, -33.500 20.250"},
		{"b.heic", previewtest.HEIC, 160, 120, "2020-02-03 04:05:06 file"},
		// One hour later it was already January in the zone of the server.
		{"c.mp4", previewtest.Camera, 96, 64, "2025-01-01 00:30:00 video, 1s, 10.500 -20.250"},
		{"d.mov", previewtest.Phone, 96, 64, "2024-07-01 00:30:00 photo 2h0m0s, Example Phone, 1s"},
	} {
		r, err := m.Make(t.Context(), file(t, test.name, test.content), everything)
		must(t, err)
		if got := show(r.Details); got != test.details {
			t.Errorf("%s: %s, want %s", test.name, got, test.details)
		}
		if r.Failure != "" {
			t.Errorf("%s: %s", test.name, r.Failure)
			continue
		}
		p := decoded(t, r.JPEG)
		if size := p.Bounds().Size(); size.X != test.width || size.Y != test.height {
			t.Errorf("%s: the preview has %v, want %dx%d", test.name, size, test.width, test.height)
		}
		if bytes.Contains(r.JPEG, []byte("Exif")) {
			t.Errorf("%s: the preview still has details of the camera", test.name)
		}
		// Turned to the right, the left half with its red comes to the top.
		if test.height == 160 {
			top, _, _, _ := p.At(60, 20).RGBA()
			bottom, _, _, _ := p.At(60, 140).RGBA()
			if top < 0x8000 || bottom > 0x8000 {
				t.Errorf("%s was turned the wrong way", test.name)
			}
		}
		// The first frame of the videos is black.
		if strings.HasSuffix(test.name, "4") || strings.HasSuffix(test.name, "v") {
			brightest := uint32(0)
			for x := range test.width {
				r, g, b, _ := p.At(x, 32).RGBA()
				brightest = max(brightest, r, g, b)
			}
			if brightest < 0x4000 {
				t.Errorf("%s: the frame is black", test.name)
			}
		}
	}

	// Only what is asked for.
	r, err := m.Make(t.Context(), file(t, "a.jpg", photo.JPEG()), preview.Want{Details: true})
	must(t, err)
	if r.JPEG != nil || r.Details.Position != nil || r.Details.WithGPS {
		t.Errorf("without GPS and a picture: %d bytes, %s", len(r.JPEG), show(r.Details))
	}
	r, err = m.Make(t.Context(), file(t, "raw.nef", photo.NEF()), preview.Want{Px: 96})
	must(t, err)
	if r.Details != nil || r.JPEG == nil {
		t.Errorf("without details: %s, %s", show(r.Details), r.Failure)
	}
}

// A name means nothing to the programs, whatever is in it.
func TestOddNames(t *testing.T) {
	t.Parallel()
	m := maker(t, preview.Tools{})
	photo := previewtest.Photo{Width: 40, Height: 30, Model: "One", Taken: "2024:05:01 12:30:00"}
	for _, name := range []string{
		"-delete_original.jpg", "-rf", "a\nb.jpg", "a\r.jpg", "a\n$x@\"'.jpg", "100%d%s.jpg", "a.jpg[page=2].jpg", "a:b.jpg", "file:x.jpg", "|touch x.jpg",
		`a\n.jpg`, "#[CSTR].jpg", "#.jpg", " .jpg", "a .jpg", "@x.jpg", `"a".jpg`, "$(touch x).jpg", "zdjęcie ż.jpg", "\x80broken.jpg",
	} {
		if name == "\x80broken.jpg" && !latin(t) {
			continue // a Mac has no such names
		}
		for suffix, content := range map[string][]byte{"": photo.JPEG(), ".nef": photo.NEF()} {
			want := preview.Want{Px: 96, Details: true}
			r, err := m.Make(t.Context(), file(t, name+suffix, content), want)
			must(t, err)
			if name == "-rf" && suffix == "" {
				if r.Failure == "" {
					t.Error("a file without a known ending has a preview")
				}
				continue
			}
			if r.Failure != "" || r.Details.TakenFrom == catalog.TakenFromFile {
				t.Errorf("%q: %s, %q", name+suffix, show(r.Details), r.Failure)
			}
		}
	}
}

// latin says whether a file can have a name that is no UTF-8.
func latin(t *testing.T) bool {
	return os.WriteFile(filepath.Join(t.TempDir(), "\x80"), nil, 0o644) == nil
}

// A file that names another one shows nothing of it.
func TestFilesThatNameOthers(t *testing.T) {
	t.Parallel()
	secret := file(t, "secret.mp4", previewtest.Camera).Path
	photo := file(t, "secret.jpg", previewtest.Photo{Width: 40, Height: 30}.JPEG()).Path
	m := maker(t, preview.Tools{})
	for name, content := range map[string]string{
		"concat.mp4": "ffconcat version 1.0\nfile '" + secret + "'\n",
		"list.mp4":   "#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXTINF:1,\nfile://" + secret + "\n#EXT-X-ENDLIST\n",
		"sdp.avi":    "v=0\no=- 0 0 IN IP4 127.0.0.1\nc=IN IP4 127.0.0.1\nm=video 5000 RTP/AVP 96\n",
		"photo.mp4":  string(previewtest.Photo{Width: 40, Height: 30}.JPEG()), // a format that is not on the list
		"svg.png":    `<svg xmlns="http://www.w3.org/2000/svg" width="9" height="9"><image href="file://` + photo + `" width="9" height="9"/></svg>`,
		"msl.jpg":    `<?xml version="1.0"?><image><read filename="` + photo + `"/></image>`,
	} {
		r, err := m.Make(t.Context(), file(t, name, []byte(content)), preview.Want{Px: 96})
		must(t, err)
		if r.Failure == "" {
			t.Errorf("%s has a preview", name)
		}
	}
}

// What is broken costs one preview, and the next file works.
func TestBrokenFiles(t *testing.T) {
	t.Parallel()
	m := maker(t, preview.Tools{})
	photo := previewtest.Photo{Width: 400, Height: 300, Model: "One", Taken: "2024:05:01 12:30:00"}
	nef := photo.NEF()
	for name, content := range map[string][]byte{
		"empty.jpg": {}, "empty.nef": {}, "empty.mp4": {}, "text.jpg": []byte("this is no picture"), "text.nef": []byte("no photo"),
		"zeros.mp4": make([]byte, 5000), "cut.mp4": previewtest.Camera[:1500], "cut.heic": previewtest.HEIC[:1000], "cut.nef": nef[:150],
		"empty.mov": {},
	} {
		r, err := m.Make(t.Context(), file(t, name, content), everything)
		must(t, err)
		if r.Failure == "" || r.JPEG != nil {
			t.Errorf("%s has a preview", name)
		}
		if r.Details == nil || r.Details.Taken != time.Date(2020, 2, 3, 4, 5, 6, 0, time.UTC) && r.Details.TakenFrom == catalog.TakenFromFile {
			t.Errorf("%s: %s", name, show(r.Details))
		}
		t.Logf("%s: %s", name, r.Failure)
	}
	if r, err := m.Make(t.Context(), file(t, "a.nef", nef), everything); err != nil || r.Failure != "" || r.Details.Camera != "NIKON CORPORATION One" {
		t.Errorf("the next file: %+v, %v", r, err)
	}
}

// Programs that crash, hang, or write nonsense or too much.
func TestProgramsThatMisbehave(t *testing.T) {
	t.Parallel()
	photo := previewtest.Photo{Width: 40, Height: 30, Taken: "2024:05:01 12:30:00"}
	for name, test := range map[string]struct {
		script []string
		limit  time.Duration
		want   string
	}{
		"crash":    {[]string{"echo 'bad\tblock' >&2", "kill -SEGV $$"}, 0, "crashed (segmentation fault): bad block"},
		"fails":    {[]string{"echo '[in#0 @ 0x7c60400000] no reader' >&2", "exit 3"}, 0, "could not read it: no reader"},
		"hangs":    {[]string{"exec 3>$(dirname $0)/pipe", "sleep 1000 &", "wait"}, 2 * time.Second, "did not finish within 2s"},
		"goes on":  {[]string{"exec >&-", "exec sleep 1000"}, 200 * time.Millisecond, "did not finish within 200ms"},
		"garbage":  {[]string{"echo this is no picture"}, 0, "no picture"},
		"nothing":  {[]string{"exit 0"}, 0, "no picture"},
		"too much": {[]string{"exec cat /dev/zero"}, 0, "wrote more than"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for _, video := range []bool{false, true} {
				script := previewtest.Script(t, test.script...)
				pipe, gone := filepath.Join(filepath.Dir(script), "pipe"), make(chan error, 1)
				if test.limit == 2*time.Second {
					must(t, syscall.Mkfifo(pipe, 0o600))
					go func() {
						_, err := os.ReadFile(pipe) // it ends when nobody has the pipe open any more
						gone <- err
					}()
				}
				tools := preview.Tools{VipsThumbnail: script, PictureLimit: test.limit}
				name, content, want := "a.jpg", photo.JPEG(), test.want
				if video {
					tools = preview.Tools{FFmpeg: script, VideoLimit: test.limit}
					name, content, want = "a.mp4", previewtest.Camera, strings.Replace(test.want, "no picture", "found no frame", 1)
				}
				r, err := maker(t, tools).Make(t.Context(), file(t, name, content), everything)
				must(t, err)
				if !strings.Contains(r.Failure, want) || r.JPEG != nil {
					t.Errorf("%s: %q, want %q", name, r.Failure, want)
				}
				// The computer can be to blame for a crash and for what takes too long.
				if pass := strings.Contains(want, "crashed") || strings.Contains(want, "did not finish"); r.FailureCanPass != pass {
					t.Errorf("%s: %q can pass: %t", name, r.Failure, r.FailureCanPass)
				}
				// What is known about the photo stays.
				if r.Details.TakenFrom == catalog.TakenFromFile {
					t.Errorf("%s: %s", name, show(r.Details))
				}
				if test.limit == 2*time.Second {
					select {
					case err := <-gone:
						must(t, err)
					case <-time.After(10 * time.Second):
						t.Errorf("%s: a process that the program has started still runs", name)
					}
				}
			}
		})
	}
}

// The same for ExifTool, which is one process for many files.
func TestExifToolThatMisbehaves(t *testing.T) {
	t.Parallel()
	previewtest.Need(t)
	real, err := exec.LookPath("exiftool")
	must(t, err)
	photo := previewtest.Photo{Width: 40, Height: 30, Taken: "2024:05:01 12:30:00"}
	// The script ends on the file with "bad" in its name, as a crash of Perl would.
	for name, do := range map[string]string{
		"crash":   "kill -SEGV $$",
		"exit":    "exit 1",
		"hangs":   "sleep 1000",
		"garbage": "echo '[{'",
		"endless": "cat /dev/zero",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// It answers each question with a process of its own. The limit of "hangs" counts for
			// the good files too, and a busy computer can need longer than that to start Perl.
			answer := `printf '%s\n' "$args" | "` + real + `" -@ -`
			if name == "hangs" {
				answer = `echo '[{"ExifIFD:DateTimeOriginal": "2024:05:01 12:30:00"}]'`
			}
			script := previewtest.Script(t, `args=
while IFS= read -r line; do
  case $line in
  -execute*)
    case $args in
    *bad*) `+do+` ;;
    *) `+answer+` ;;
    esac
    echo "{ready${line#-execute}}"; args= ;;
  *) args="$args$line
" ;;
  esac
done`)
			tools, names := preview.Tools{ExifTool: script}, []string{"good.jpg", "bad.jpg", "good.jpg", "bad.nef", "good.jpg"}
			if name == "hangs" {
				tools.DetailsLimit, names = 4*time.Second, names[2:]
			}
			m := maker(t, tools)
			for _, name := range names {
				content := photo.JPEG()
				if strings.HasSuffix(name, "nef") {
					content = photo.NEF()
				}
				r, err := m.Make(t.Context(), file(t, name, content), everything)
				must(t, err)
				if bad := strings.HasPrefix(name, "bad"); bad != (r.Details.TakenFrom == catalog.TakenFromFile) {
					t.Errorf("%s: %s", name, show(r.Details))
				}
				if pass := strings.HasPrefix(name, "bad") && (strings.HasPrefix(do, "kill") || strings.HasPrefix(do, "sleep")); r.NoDetailsCanPass != pass {
					t.Errorf("%s: %q can pass: %t", name, r.NoDetails, r.NoDetailsCanPass)
				}
				// A JPEG needs no ExifTool for its picture.
				if failed := r.Failure != ""; failed != (name == "bad.nef") {
					t.Errorf("%s: %q", name, r.Failure)
				}
			}
		})
	}
}

func TestMakeEndsWithItsContext(t *testing.T) {
	t.Parallel()
	script := previewtest.Script(t, "exec sleep 1000")
	for name, tools := range map[string]preview.Tools{
		"a.jpg": {VipsThumbnail: script}, "a.nef": {ExifTool: script}, "a.mp4": {FFmpeg: script},
	} {
		ctx, stop := context.WithTimeout(t.Context(), 300*time.Millisecond)
		defer stop()
		began := time.Now()
		_, err := maker(t, tools).Make(ctx, file(t, name, previewtest.Camera), preview.Want{Px: 96})
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(began) > 10*time.Second {
			t.Errorf("%s: %v after %s", name, err, time.Since(began))
		}
	}
}

func TestCheck(t *testing.T) {
	t.Parallel()
	previewtest.Need(t)
	must(t, preview.Tools{}.Check(t.Context()))
	broken := previewtest.Script(t, "exit 1")
	for _, tools := range []preview.Tools{
		{ExifTool: broken}, {VipsThumbnail: broken}, {FFmpeg: broken}, {ExifTool: "/nonexistent/exiftool"}, {VipsThumbnail: "/nonexistent/vips"},
	} {
		if err := tools.Check(t.Context()); err == nil || !strings.Contains(err.Error(), "does not work") {
			t.Errorf("%+v: %v", tools, err)
		}
	}
	// A program that is not there is no fault of the file.
	if _, err := maker(t, preview.Tools{VipsThumbnail: "/nonexistent/vips"}).Make(t.Context(), file(t, "a.jpg", nil), everything); err == nil {
		t.Error("without the program, the file was blamed")
	}
}
