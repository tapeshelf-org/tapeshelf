package filemeta

import (
	"bytes"
	"net/http"
	"strings"
)

// HeadSize is how many bytes of a file TypeOf looks at.
const HeadSize = 512

// signatures are for what households have and the standard library does not know, or names
// after something else. The first one that fits decides.
var signatures = []struct {
	at    int
	magic string
	is    string
}{
	{257, "ustar", "application/x-tar"},
	{0, "7z\xbc\xaf\x27\x1c", "application/x-7z-compressed"},
	{0, "\xfd7zXZ\x00", "application/x-xz"},
	{0, "\x28\xb5\x2f\xfd", "application/zstd"},
	{0, "BZh", "application/x-bzip2"},
	{0, "fLaC", "audio/flac"},
	{0, "\xff\xfb", "audio/mpeg"},
	{0, "\xff\xfa", "audio/mpeg"},
	{0, "\xff\xf3", "audio/mpeg"},
	{0, "\xff\xf2", "audio/mpeg"},
	{0, "\x00\x00\x01\xba", "video/mpeg"},
	{0, "\x30\x26\xb2\x75\x8e\x66\xcf\x11", "video/x-ms-asf"},
	{0, "FLV\x01", "video/x-flv"},
	{0, "II*\x00\x10\x00\x00\x00CR", "image/x-canon-cr2"},
	{0, "II*\x00", "image/tiff"},
	{0, "MM\x00*", "image/tiff"},
	{0, "FUJIFILMCCD-RAW", "image/x-fuji-raf"},
	{0, "8BPS", "image/vnd.adobe.photoshop"},
	{0, "SQLite format 3\x00", "application/vnd.sqlite3"},
	{0, "\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1", "application/x-ole-storage"},
	{0, "\x7fELF", "application/x-executable"},
	{0, "MZ", "application/vnd.microsoft.portable-executable"},
	{30, "mimetypeapplication/epub+zip", "application/epub+zip"},
}

// brands are those of the files that are built like MP4. Everything else there is a video.
var brands = []struct{ brand, is string }{
	{"qt", "video/quicktime"}, {"heic", "image/heic"}, {"heix", "image/heic"}, {"mif1", "image/heif"},
	{"avif", "image/avif"}, {"crx", "image/x-canon-cr3"}, {"M4A", "audio/mp4"}, {"M4B", "audio/mp4"}, {"3g", "video/3gpp"},
}

// TypeOf says what a file is by its first HeadSize bytes, or all of them if it has less.
// The name does not matter. The result is a MIME type without parameters, such as
// "text/plain"; "application/octet-stream" means that nobody knows, and "" that the file
// is empty.
func TypeOf(head []byte) string {
	head = head[:min(len(head), HeadSize)]
	if len(head) == 0 {
		return ""
	}
	// The short signatures are letters, and a text can begin with them.
	found, _, _ := strings.Cut(http.DetectContentType(head), ";")
	if strings.HasPrefix(found, "text/") {
		return found
	}
	for _, s := range signatures {
		if len(head) >= s.at && bytes.HasPrefix(head[s.at:], []byte(s.magic)) {
			return s.is
		}
	}
	if len(head) >= 12 && string(head[4:8]) == "ftyp" {
		for _, b := range brands {
			if bytes.HasPrefix(head[8:12], []byte(b.brand)) {
				return b.is
			}
		}
		return "video/mp4"
	}
	if bytes.HasPrefix(head, []byte("\x1aE\xdf\xa3")) { // both are Matroska
		if bytes.Contains(head, []byte("webm")) {
			return "video/webm"
		}
		return "video/x-matroska"
	}
	for _, packet := range []struct{ from, size int }{{0, 188}, {4, 192}} { // the second one is from a camera
		if len(head) > packet.from+packet.size && head[packet.from] == 'G' && head[packet.from+packet.size] == 'G' {
			return "video/mp2t"
		}
	}
	return found
}
