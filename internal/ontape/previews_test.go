package ontape

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash/crc32"
	"maps"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
)

// What a job has written to a tape is read back as it was, zip file by zip file.
func TestReadPreviews(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		a := newAlbum(t)
		a.shoot("2019/a.jpg", "2019/b.jpg", "2020/c.jpg")
		w := a.newTape()
		w.add("2019/a.jpg", "2019/b.jpg")
		w.finish()
		time.Sleep(time.Minute)
		between := time.Now()
		w.add("2020/c.jpg")
		w.finish()
		first := []catalog.SHA256{a.hash("2019/a.jpg"), a.hash("2019/b.jpg")}
		second := []catalog.SHA256{a.hash("2020/c.jpg")}
		want := map[int64][]catalog.SHA256{1: first, 2: second}

		f, err := Open(t.Context(), w.volume)
		a.ok(err)
		listed := map[int64][]catalog.SHA256{}
		a.ok(f.ListPreviews(t.Context(), func(content catalog.SHA256, zip int64) { listed[zip] = append(listed[zip], content) }))
		a.same("the list", listed, want)
		read := map[int64][]catalog.SHA256{}
		for _, zip := range f.PreviewZips() {
			a.ok(f.ReadPreviews(t.Context(), zip, func(content catalog.SHA256, jpeg []byte) error {
				if !bytes.Equal(jpeg, a.previews[content]) {
					t.Errorf("%s has %q", Hash(content), jpeg)
				}
				read[zip.Number] = append(read[zip.Number], content)
				return nil
			}))
		}
		a.same("the zip files", read, want)
		stop := errors.New("enough")
		if err := f.ReadPreviews(t.Context(), f.PreviewZips()[0], func(catalog.SHA256, []byte) error { return stop }); !errors.Is(err, stop) || errors.Is(err, ErrDamaged) {
			t.Errorf("an error of the caller becomes %v", err)
		}

		// A check says what it has read. The job can have described the tape several times.
		for name, test := range map[string]struct {
			from time.Time
			want map[int64][]catalog.SHA256
		}{
			"the last description":      {time.Time{}, map[int64][]catalog.SHA256{2: second}},
			"since the second":          {between, map[int64][]catalog.SHA256{2: second}},
			"since the first":           {between.Add(-24 * time.Hour), want},
			"a clock that was put back": {time.Now().Add(time.Hour), map[int64][]catalog.SHA256{2: second}},
		} {
			got, err := f.CheckNew(t.Context(), test.from)
			a.ok(err)
			a.same(name, got, test.want)
		}
		a.ok(w.tape.Corrupt(folder+"previews-2.zip", 10))
		if got, err := f.CheckNew(t.Context(), time.Time{}); !errors.Is(err, ErrDamaged) || got != nil {
			t.Errorf("a damaged file is read as %v, %v", got, err)
		}

		// The whole check also says what is left when something is wrong.
		for name, test := range map[string]struct {
			damage []string
			right  map[int64][]catalog.SHA256
			wrong  []int64
		}{
			"everything is right": {nil, want, nil},
			"another file":        {[]string{"README.txt"}, want, nil},
			"a zip file":          {[]string{"previews-2.zip"}, map[int64][]catalog.SHA256{1: first}, []int64{2}},
			"all zip files":       {[]string{"previews.zip", "previews-2.zip"}, nil, []int64{1, 2}},
			"the list of them":    {[]string{"previews.zip", previewsFile}, nil, []int64{1}},
		} {
			a.ok(w.tape.ClearFaults())
			for _, file := range test.damage {
				a.ok(w.tape.Corrupt(folder+file, 10))
			}
			got, err := f.CheckAll(t.Context())
			if errors.Is(err, ErrDamaged) != (test.damage != nil) || !slices.Equal(got.Wrong, test.wrong) {
				t.Errorf("%s: %v are wrong, %v", name, got.Wrong, err)
			}
			a.same(name, got.Right, test.right)
		}
	})
}

func (a *album) same(what string, got, want map[int64][]catalog.SHA256) {
	a.Helper()
	for _, m := range []map[int64][]catalog.SHA256{got, want} {
		for _, list := range m {
			slices.SortFunc(list, func(a, b catalog.SHA256) int { return bytes.Compare(a[:], b[:]) })
		}
	}
	if !maps.EqualFunc(got, want, slices.Equal) {
		a.Errorf("%s: %x, want %x", what, got, want)
	}
}

// Whatever is wrong in a zip file, nobody gets a picture that is not the right one, and what
// is in front of the damage comes through.
func TestEachZipped(t *testing.T) {
	t.Parallel()
	var file bytes.Buffer
	z := zip.NewWriter(&file)
	right := map[string]string{}
	for i := range 3 {
		content := fmt.Sprintf("the picture %d", i)
		// Nothing protects a name, but a wrong hash is that of no photo.
		name := Hash(sha256.Sum256([]byte(content))).String() + ".jpg"
		right[name] = content
		w, err := z.CreateRaw(&zip.FileHeader{
			Name: name, Method: zip.Store, Modified: time.Unix(1e9, 0), CRC32: crc32.ChecksumIEEE([]byte(content)),
			CompressedSize64: uint64(len(content)), UncompressedSize64: uint64(len(content)),
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Flush(); err != nil {
		t.Fatal(err)
	}
	directory := file.Len()
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	read := func(content []byte) (found map[string]string, err error) {
		found = map[string]string{}
		err = eachZipped(bytes.NewReader(content), func(name string, content []byte, ok bool) error {
			if _, known := right[name]; known && ok {
				found[name] = string(content)
			}
			return nil
		}, "previews.zip")
		return found, err
	}
	if found, err := read(file.Bytes()); err != nil || !maps.Equal(found, right) {
		t.Fatalf("a good file has %q, %v", found, err)
	}
	one := directory / 3
	for at := range file.Len() {
		for _, bit := range []byte{1, 0x80} {
			changed := bytes.Clone(file.Bytes())
			changed[at] ^= bit
			found, _ := read(changed)
			for name, content := range found {
				if content != right[name] {
					t.Errorf("byte %d is wrong, and %s is %q", at, name, content)
				}
			}
			if len(found) < min(at/one, 3) {
				t.Errorf("byte %d is wrong, and only %d pictures in front of it come through", at, len(found))
			}
		}
		found, err := read(file.Bytes()[:at])
		if err == nil && at < directory+4 || err != nil && !errors.Is(err, ErrDamaged) || len(found) != min(at/one, 3) {
			t.Errorf("a file that ends at %d has %d pictures, %v", at, len(found), err)
		}
	}
}
