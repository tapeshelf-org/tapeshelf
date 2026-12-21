package filemeta

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/filemeta/filemetatest"
)

func read(t *testing.T, path string) Attributes {
	t.Helper()
	folder, err := os.Open(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	defer folder.Close()
	var r Reader
	a, err := r.Read(int(folder.Fd()), filepath.Base(path))
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func newFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(path, []byte("content"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRead(t *testing.T) {
	path := newFile(t)
	if a := read(t, path); !a.Empty() {
		t.Errorf("a new file has %v", a)
	}
	filemetatest.Set(t, path, "user.b", []byte("a\x00\xff\n"))
	filemetatest.Set(t, path, "user.a b=ł", nil)
	filemetatest.Set(t, path, "user.DOSATTRIB", []byte("from Samba"))
	want := Attributes{List: []Attribute{{"user.a b=ł", []byte{}}, {"user.b", []byte("a\x00\xff\n")}}}
	if a := read(t, path); !reflect.DeepEqual(a, want) {
		t.Errorf("got %v, want %v", a, want)
	}
	// A link has none of its own, and nobody looks at those of the file behind it.
	link := filepath.Join(filepath.Dir(path), "link")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	folder, err := os.Open(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	defer folder.Close()
	if a, _ := new(Reader).Read(int(folder.Fd()), "link"); !a.Empty() {
		t.Errorf("through a link: %v", a)
	}
}

func TestLimits(t *testing.T) {
	path := newFile(t)
	filemetatest.Set(t, path, "user.a", make([]byte, 1500))
	filemetatest.Set(t, path, "user.b", make([]byte, 2000))
	filemetatest.Set(t, path, "user.c", make([]byte, 500))
	a := read(t, path) // within the 4 KB that ext4 has
	if names(a) != "user.a user.b user.c" || a.LeftOut != 0 {
		t.Errorf("%s and %d left out", names(a), a.LeftOut)
	}
}

// The file systems have limits of their own, so this is without one.
func TestCollect(t *testing.T) {
	sizes := map[string]int{"user.1": 4000, "user.2": 4000, "user.3": 84, "user.4": 1, "user.5": -1}
	a, err := collect([]string{"user.1", "user.2", "user.3", "user.4", "user.5", "user.6"}, func(name string) ([]byte, error) {
		switch n, ok := sizes[name]; {
		case !ok:
			return nil, noAttribute
		case n < 0:
			return nil, unix.ERANGE
		default:
			return make([]byte, n), nil
		}
	})
	// 4006 and 90 are 4096, so the limit is met exactly.
	if err != nil || names(a) != "user.1 user.3" || a.LeftOut != 3 {
		t.Errorf("%s and %d left out, %v", names(a), a.LeftOut, err)
	}
	var many []string
	for i := range MaxAttributes + 3 {
		many = append(many, fmt.Sprintf("user.%02d", i))
	}
	a, err = collect(many, func(string) ([]byte, error) { return nil, nil })
	if err != nil || len(a.List) != MaxAttributes || a.LeftOut != 3 {
		t.Errorf("%d and %d left out, %v", len(a.List), a.LeftOut, err)
	}
}

func names(a Attributes) string {
	var all []string
	for _, one := range a.List {
		all = append(all, one.Name)
	}
	return strings.Join(all, " ")
}

func TestWanted(t *testing.T) {
	for name, want := range map[string]bool{
		"user.comment": true, "user.DosStream.x": true,
		"user.": false, "userx": false, "security.capability": false, "trusted.overlay": false,
		"system.posix_acl_access": false, "com.apple.quarantine": false, "user.DOSATTRIB": false, "": false,
		"user.org.netatalk.Metadata": false,
	} {
		if wanted(name) != want {
			t.Errorf("%q: %v", name, !want)
		}
	}
}

var samples = []Attributes{
	{},
	{LeftOut: 2},
	{List: []Attribute{{"user.comment", []byte("hello")}}},
	{List: []Attribute{{"user.a b,c=\"d\\\nł=0s", []byte{0, 1, 255}}, {"user.empty", []byte{}}, {"user.z", bytes.Repeat([]byte("x"), 300)}}, LeftOut: 300},
}

func TestEncode(t *testing.T) {
	hashes := map[int64]bool{}
	for _, a := range samples {
		got, err := Decode(a.Encode())
		if err != nil || !reflect.DeepEqual(got, a) {
			t.Errorf("%v became %v, %v", a, got, err)
		}
		if a.Empty() != (a.Hash() == 0) || hashes[a.Hash()] {
			t.Errorf("the hash of %v is %d", a, a.Hash())
		}
		hashes[a.Hash()] = true
		for cut := 1; cut < len(a.Encode()); cut++ {
			_, _ = Decode(a.Encode()[:cut]) // must not panic
		}
	}
	for _, broken := range []string{"\x00\x05ab", "\x00\x01a", "\xff", "\x00\x01a\xff\xff\xff\xff\xff\xff\xff\xff\x7f"} {
		if _, err := Decode([]byte(broken)); err == nil {
			t.Errorf("%q has no error", broken)
		}
	}
}

func TestText(t *testing.T) {
	if got, want := (Attributes{List: []Attribute{{"user.a b", []byte("hello")}, {"user.c", nil}}}).Text(), `user.a\040b=0saGVsbG8= user.c=0s`; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	for _, a := range samples {
		text := a.Text()
		if strings.ContainsAny(text, "\",\n") || strings.ContainsFunc(text, func(r rune) bool { return r < ' ' || r > '~' }) {
			t.Errorf("it is not simple text: %q", text)
		}
		a.LeftOut = 0
		if got, err := ParseText(text); err != nil || !reflect.DeepEqual(got, a) {
			t.Errorf("%v became %v, %v", a, got, err)
		}
	}
	for _, broken := range []string{"user.a", "user.a=hello", "user.a=0s!", "=0s", `user.a\=0s`, `user.a\12=0s`, `user.a\777=0s`, `user.a\000=0s`, "user.a=0s  user.b=0s"} {
		if a, err := ParseText(broken); err == nil {
			t.Errorf("%v is %v", broken, a)
		}
	}
}

func TestApply(t *testing.T) {
	path := newFile(t)
	want := Attributes{List: []Attribute{{"user.comment", []byte("a\x00b")}, {"user.empty", []byte{}}}}
	filemetatest.Set(t, path, "user.probe", nil)
	if err := unix.Removexattr(path, "user.probe"); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	given := Attributes{List: slices.Concat(want.List, []Attribute{{"security.capability", []byte("x")}, {"trusted.x", []byte("x")}})}
	refused, err := Apply(f, &Owner{UID: uint32(os.Getuid()), GID: uint32(os.Getgid()), Mode: 0o6751}, given)
	if err != nil || !slices.Equal(refused, []string{"security.capability", "trusted.x"}) {
		t.Errorf("refused %q, %v", refused, err)
	}
	if got := read(t, path); !reflect.DeepEqual(got, want) {
		t.Errorf("the file has %v", got)
	}
	var info unix.Stat_t
	if err := unix.Lstat(path, &info); err != nil || OwnerOf(&info) != (Owner{uint32(os.Getuid()), uint32(os.Getgid()), 0o751}) {
		t.Errorf("the file has %+v, %v", OwnerOf(&info), err)
	}
}

// Nothing is known about most files.
func TestApplyNothing(t *testing.T) {
	path := newFile(t)
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if refused, err := Apply(f, nil, Attributes{LeftOut: 1}); len(refused) > 0 || err != nil {
		t.Errorf("refused %q, %v", refused, err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode() != 0o600 {
		t.Errorf("the file has %v, %v", info.Mode(), err)
	}
}

// A file that has setuid loses it, whatever is restored.
func TestApplyTakesSetuidAway(t *testing.T) {
	path := newFile(t)
	if err := os.Chmod(path, 0o755|os.ModeSetuid|os.ModeSetgid|os.ModeSticky); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := Apply(f, &Owner{UID: uint32(os.Getuid()), GID: uint32(os.Getgid()), Mode: 0o7755}, Attributes{}); err != nil {
		t.Error(err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode() != 0o755 {
		t.Errorf("the file has %v, %v", info.Mode(), err)
	}
}

// Without root, a file cannot be given away. With it, it can.
func TestApplyAnotherOwner(t *testing.T) {
	path := newFile(t)
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	owner := Owner{UID: 12345, GID: 23456, Mode: 0o640}
	refused, err := Apply(f, &owner, Attributes{})
	if err != nil {
		t.Fatal(err)
	}
	var info unix.Stat_t
	if err := unix.Lstat(path, &info); err != nil {
		t.Fatal(err)
	}
	if os.Getuid() == 0 {
		if len(refused) > 0 || OwnerOf(&info) != owner {
			t.Errorf("as root, the file has %+v, and refused is %q", OwnerOf(&info), refused)
		}
		return
	}
	if !slices.Equal(refused, []string{"owner"}) || info.Uid != uint32(os.Getuid()) || info.Mode&modeBits != 0o640 {
		t.Errorf("refused %q, and the file has %+v", refused, OwnerOf(&info))
	}
}

func TestApplyOnlyToFiles(t *testing.T) {
	dir, err := os.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	if _, err := Apply(dir, &Owner{Mode: 0}, Attributes{}); err == nil {
		t.Error("a folder was changed")
	}
}

func TestTypeOf(t *testing.T) {
	tar := make([]byte, 600)
	copy(tar[257:], "ustar\x0000")
	stream := bytes.Repeat(append([]byte("G"), make([]byte, 187)...), 3)
	for want, heads := range map[string][]string{
		"":                             {""},
		"text/plain":                   {"FILE \"disc.bin\" BINARY\n", "zażółć", "BZhang wrote this", "MZ", "8BPS is a signature"},
		"text/xml":                     {"<?xml version=\"1.0\"?><x:xmpmeta>"},
		"application/octet-stream":     {"\x00\x01\x02\x03"},
		"image/jpeg":                   {"\xff\xd8\xff\xe1\x00\x00Exif"},
		"image/png":                    {"\x89PNG\x0d\x0a\x1a\x0a\x00\x00"},
		"image/tiff":                   {"MM\x00*\x00\x00\x00\x08", "II*\x00\x08\x00\x00\x00"},
		"image/x-canon-cr2":            {"II*\x00\x10\x00\x00\x00CR\x02\x00"},
		"image/heic":                   {"\x00\x00\x00\x18ftypheic\x00\x00\x00\x00mif1heic"},
		"video/mp4":                    {"\x00\x00\x00\x18ftypisom\x00\x00\x02\x00isomiso2mp41", "\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42"},
		"video/quicktime":              {"\x00\x00\x00\x14ftypqt  \x00\x00\x02\x00qt  "},
		"video/x-matroska":             {"\x1aE\xdf\xa3\x93\x42\x82\x88matroska"},
		"video/webm":                   {"\x1aE\xdf\xa3\x93\x42\x82\x84webm"},
		"video/mp2t":                   {string(stream), "\x00\x00\x00\x00" + string(bytes.Repeat(append([]byte("G"), make([]byte, 191)...), 2))},
		"audio/flac":                   {"fLaC\x00\x00\x00\x22"},
		"audio/mpeg":                   {"ID3\x03\x00\x00", "\xff\xfb\x90\x00"},
		"application/pdf":              {"%PDF-1.7\n\xe2\xe3"},
		"application/zip":              {"PK\x03\x04\x14\x00"},
		"application/epub+zip":         {"PK\x03\x04" + strings.Repeat("\x00", 26) + "mimetypeapplication/epub+zipPK"},
		"application/x-tar":            {string(tar)},
		"application/x-7z-compressed":  {"7z\xbc\xaf\x27\x1c\x00"},
		"application/x-bzip2":          {"BZh91AY&SY\x00\x01"},
		"application/vnd.sqlite3":      {"SQLite format 3\x00\x10\x00"},
		"application/x-executable":     {"\x7fELF\x02\x01\x01\x00"},
		"application/x-rar-compressed": {"Rar!\x1a\x07\x01\x00"},
	} {
		for _, head := range heads {
			if got := TypeOf([]byte(head)); got != want {
				t.Errorf("%.40q is %q, want %q", head, got, want)
			}
		}
	}
	// What comes after the head does not matter.
	if got := TypeOf(append(bytes.Repeat([]byte("a"), HeadSize), 0)); got != "text/plain" {
		t.Errorf("a long text is %q", got)
	}
}
