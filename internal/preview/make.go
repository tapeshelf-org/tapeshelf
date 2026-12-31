package preview

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"slices"
	"strings"
	"time"
)

// Tools are the programs and how long each may take for one file. The zero value has
// the defaults.
type Tools struct {
	ExifTool, VipsThumbnail, FFmpeg string // names or paths

	DetailsLimit, PictureLimit, VideoLimit time.Duration

	// Slots are shared by all Tools that have them.
	Slots Slots
}

// Programs are what has to be installed.
var Programs = []string{"exiftool", "vipsthumbnail", "ffmpeg"}

func (t Tools) withDefaults() Tools {
	t.ExifTool = cmp.Or(t.ExifTool, Programs[0])
	t.VipsThumbnail = cmp.Or(t.VipsThumbnail, Programs[1])
	t.FFmpeg = cmp.Or(t.FFmpeg, Programs[2])
	t.DetailsLimit = cmp.Or(t.DetailsLimit, 30*time.Second)
	t.PictureLimit = cmp.Or(t.PictureLimit, time.Minute)
	t.VideoLimit = cmp.Or(t.VideoLimit, 2*time.Minute)
	return t
}

const (
	// maxEmbedded is the size of a picture in a RAW file. Those of 100 megapixels have
	// less.
	maxEmbedded = 64 << 20
	maxPicture  = 4 << 20 // what a program may return for a preview
	quality     = 75
)

// New returns a Maker that uses these programs. Close it, because it can have a process.
func (t Tools) New() Maker { return t.maker() }

func (t Tools) maker() *maker {
	t = t.withDefaults()
	return &maker{Tools: t, exif: exiftool{name: t.ExifTool, limit: t.DetailsLimit}}
}

type maker struct {
	Tools
	exif exiftool
}

func (m *maker) Close() { m.exif.close() }

// Check says whether the programs work. Otherwise every file would be noted as broken.
func (t Tools) Check(ctx context.Context) error {
	m := t.maker()
	defer m.Close()
	if version, err := m.exif.ask(ctx, 100, "/", "-ver"); err != nil || len(version) == 0 {
		return fmt.Errorf("%s does not work: %w", m.ExifTool, cmp.Or(err, errors.New("no answer")))
	}
	var gray bytes.Buffer
	if err := jpeg.Encode(&gray, image.NewGray(image.Rect(0, 0, 16, 16)), nil); err != nil {
		return err
	}
	if _, err := m.shrinkBytes(ctx, gray.Bytes(), 96); err != nil {
		return fmt.Errorf("%s does not work: %w", m.VipsThumbnail, err)
	}
	nothing, err := fromMemory(nil)
	if err != nil {
		return err
	}
	defer nothing.Close()
	if _, err := m.run(ctx, m.PictureLimit, 1<<20, nothing, nil, m.FFmpeg, "-version"); err != nil {
		return fmt.Errorf("%s does not work: %w", m.FFmpeg, err)
	}
	return nil
}

func (m *maker) Make(ctx context.Context, f File, w Want) (Result, error) {
	kind := kindOf(f.Path)
	var (
		found   tags
		unknown error // why ExifTool knows nothing
		result  Result
	)
	if w.Details || w.Px > 0 && (kind == raw || kind == video) {
		var names []string
		if w.Details {
			names = wanted(w)
		} else if kind == video {
			names = []string{"Duration"}
		}
		if kind == raw {
			names = append(append(names, "Orientation"), embeddedTags...)
		}
		found, unknown = m.exif.details(ctx, f.Path, names...)
		if unknown != nil && !blames(unknown) {
			return Result{}, unknown
		}
	}
	if w.Details {
		d := photoDetails(found, f, w, kind, time.Now(), time.Local)
		result.Details = &d
		if unknown != nil {
			result.NoDetails, result.NoDetailsCanPass = unknown.Error(), canPass(unknown)
		}
	}
	if w.Px == 0 {
		return result, nil
	}

	var content []byte
	var err error
	switch kind {
	case picture:
		content, err = m.shrink(ctx, f.Open, w.Px)
	case raw:
		content, err = m.fromRaw(ctx, f, w.Px, found, unknown)
	case video:
		duration, _ := found.number("Duration")
		content, err = m.frame(ctx, f.Open, w.Px, duration)
	default:
		err = failed("it is no photo or video")
	}
	if blames(err) {
		result.Failure, result.FailureCanPass = err.Error(), canPass(err)
		return result, nil
	}
	result.JPEG = content
	return result, err
}

// blames says whether an error is about the file.
func blames(err error) bool {
	var f failure
	return errors.As(err, &f)
}

// shrink makes a preview of a picture.
func (m *maker) shrink(ctx context.Context, file *os.File, px int) ([]byte, error) {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	return m.vips(ctx, file, px)
}

func (m *maker) shrinkBytes(ctx context.Context, content []byte, px int) ([]byte, error) {
	file, err := fromMemory(content)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return m.vips(ctx, file, px)
}

func (m *maker) vips(ctx context.Context, file *os.File, px int) ([]byte, error) {
	content, err := m.run(ctx, m.PictureLimit, maxPicture, file, nil, m.VipsThumbnail, "stdin", "--vips-concurrency=1",
		// ">" never makes it larger. It is turned as the camera says, and nothing but the
		// pixels gets into the preview: a position must not.
		"--size", fmt.Sprintf("%dx%d>", px, px), "--export-profile", "srgb", "-o", fmt.Sprintf(".jpg[Q=%d,strip]", quality))
	if err != nil {
		return nil, err
	}
	return content, check(content, px)
}

// check looks at a preview before it is stored, because a browser gets it.
func check(content []byte, px int) error {
	config, err := jpeg.DecodeConfig(bytes.NewReader(content))
	if err != nil || config.Width > px || config.Height > px {
		return failed("the preview is no picture of at most %d pixels", px)
	}
	if _, err := jpeg.Decode(bytes.NewReader(content)); err != nil {
		return failed("the preview is damaged: %v", err)
	}
	return nil
}

// embeddedTags are the pictures that a RAW file can have inside. ThumbnailImage is tiny,
// and has black edges in many.
var embeddedTags = []string{"JpgFromRaw", "PreviewImage", "OtherImage", "ThumbnailImage"}

// fromRaw makes a preview of the picture that the camera has put into a RAW file. That
// takes a small part of the time that developing the file would take, and looks as it did
// on the camera.
func (m *maker) fromRaw(ctx context.Context, f File, px int, found tags, unknown error) ([]byte, error) {
	if unknown != nil {
		return nil, unknown
	}
	var best []byte
	most := 0
	for _, key := range found.embedded() {
		content, err := m.exif.ask(ctx, maxEmbedded, f.Path, "-b", "-api", "LargeFileSupport=1", "-"+key)
		if blames(err) {
			if !canPass(unknown) {
				unknown = err // another one may work
			}
			continue
		}
		if err != nil {
			return nil, err
		}
		size, err := jpeg.DecodeConfig(bytes.NewReader(content))
		if side := max(size.Width, size.Height); err == nil && side > most {
			best, most = content, side
		}
		if most >= px {
			break
		}
	}
	if best != nil {
		orientation, _ := found.number("Orientation")
		return m.shrinkBytes(ctx, turned(best, int(orientation)), px)
	}
	if unknown != nil {
		return nil, unknown
	}
	// libvips can read some RAW files, such as a plain TIFF.
	content, err := m.shrink(ctx, f.Open, px)
	if fault, ok := errors.AsType[failure](err); ok {
		fault.reason = "it has no picture inside that can be used, and " + fault.reason
		err = fault
	}
	return content, err
}

// embedded returns the fields with a picture, the smallest first, and those with a tiny
// one last.
func (t tags) embedded() []string {
	var keys []string
	for key := range t {
		_, name, _ := strings.Cut(key, ":")
		if size := t.binary(key); slices.Contains(embeddedTags, name) && size > 0 && size <= maxEmbedded {
			keys = append(keys, key)
		}
	}
	tiny := func(key string) int {
		if strings.HasSuffix(key, ":ThumbnailImage") {
			return 1
		}
		return 0
	}
	slices.SortFunc(keys, func(a, b string) int {
		return cmp.Or(tiny(a)-tiny(b), t.binary(a)-t.binary(b), strings.Compare(a, b))
	})
	return keys
}

// frame makes a preview of one frame of a video.
func (m *maker) frame(ctx context.Context, file *os.File, px int, seconds float64) ([]byte, error) {
	// Many videos begin with black or with the cameraman's hand.
	at := min(seconds/10, 10)
	content, err := m.frameAt(ctx, file, px, at)
	var fault failure
	if errors.As(err, &fault) && !fault.late || err == nil && len(content) == 0 {
		content, err = m.frameAt(ctx, file, px, 0)
	}
	if err != nil {
		return nil, err
	}
	if config, err := png.DecodeConfig(bytes.NewReader(content)); err != nil || config.Width > px || config.Height > px {
		return nil, failed("%s found no frame", m.FFmpeg)
	}
	decoded, err := png.Decode(bytes.NewReader(content))
	if err != nil {
		return nil, failed("the frame is damaged: %v", err)
	}
	var out bytes.Buffer
	err = jpeg.Encode(&out, decoded, &jpeg.Options{Quality: quality})
	return out.Bytes(), err
}

func (m *maker) frameAt(ctx context.Context, file *os.File, px int, seconds float64) ([]byte, error) {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	args := []string{
		"-nostdin", "-hide_banner", "-loglevel", "error",
		// Only the open file, and only formats that are no lists of other files.
		"-protocol_whitelist", "fd", "-format_whitelist", "mov,matroska,avi,mpegts,mpeg,mpegvideo,asf",
		"-threads", "1",
	}
	if seconds > 0 {
		// The frame before that time that can be decoded by itself.
		args = append(args, "-ss", fmt.Sprintf("%.2f", seconds), "-noaccurate_seek", "-skip_frame", "nokey")
	}
	// A pixel need not be a square, and a small video stays as it is.
	scale := fmt.Sprintf(`min(1\,%d/max(iw*sar\,ih))`, px)
	args = append(args, "-i", "fd:", "-map", "0:V:0", "-frames:v", "1",
		"-vf", fmt.Sprintf(`scale=w=max(1\,iw*sar*%[1]s):h=max(1\,ih*%[1]s),setsar=1,format=rgb24`, scale),
		"-filter_threads", "1", "-threads", "1", "-c:v", "png", "-f", "image2pipe", "pipe:1")
	return m.run(ctx, m.VideoLimit, maxPicture, file, nil, m.FFmpeg, args...)
}
