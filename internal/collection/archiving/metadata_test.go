package archiving

import (
	"archive/tar"
	"bytes"
	"fmt"
	"io"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/filemeta"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/filemeta/filemetatest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/ontape"
)

// Each switch decides alone what comes into the catalog, into the manifest and into packs.
func TestEachSwitch(t *testing.T) {
	t.Parallel()
	for n := range 8 {
		keep := filemeta.Keep{Owner: n&1 > 0, Type: n&2 > 0, Attributes: n&4 > 0}
		t.Run(fmt.Sprintf("%+v", keep), func(t *testing.T) {
			t.Parallel()
			with(t, 1000, func(t *testing.T, r *rig) {
				r.stop()
				r.env = []string{
					fmt.Sprint("TAPESHELF_KEEP_OWNER=", keep.Owner), fmt.Sprint("TAPESHELF_KEEP_MIME=", keep.Type), fmt.Sprint("TAPESHELF_KEEP_XATTRS=", keep.Attributes),
				}
				r.start(r.store)
				r.write("g/one/note", []byte("a note"))
				r.write("g/one/empty", nil)
				r.put("g/one/large", 150_000)
				filemetatest.Set(t, r.path("g/one/note"), "user.colour", []byte("red"))
				filemetatest.Set(t, r.path("g/one/large"), "user.colour", []byte("blue"))
				r.must(os.Chmod(r.path("g/one/note"), 0o640))
				g := r.collect("g")
				r.scan()
				tp := r.blank()
				r.insert(tp)
				r.until(r.queue(g), "done")
				r.compare(g)
				r.described(g)

				owner := filemeta.Owner{}
				for _, e := range r.entries(r.tapes()[0].Row) {
					v, want := e.File, map[string]struct{ kind, colour string }{
						"g/one/note": {"text/plain", "red"}, "g/one/empty": {"", ""}, "g/one/large": {"application/octet-stream", "blue"},
					}[e.File.Path]
					if !keep.Type {
						want.kind = ""
					}
					if v.Type != want.kind || (v.Owner != nil) != keep.Owner || !reflect.DeepEqual(v.Attributes, colour(want.colour, keep)) {
						t.Errorf("the catalog has %s with %q, %v and %v", v.Path, v.Type, v.Owner, v.Attributes)
					}
					if v.Owner != nil && v.Path == "g/one/note" {
						owner = *v.Owner
					}
				}

				folder, err := ontape.Open(t.Context(), shelved{tp})
				r.must(err)
				r.must(folder.Manifest(t.Context(), func(l ontape.Line) error {
					if (l.Owner != nil) != keep.Owner || l.Path == "g/one/note" && (!reflect.DeepEqual(l.Attributes, colour("red", keep)) || keep.Owner && l.Owner.Mode != 0o640) {
						t.Errorf("the manifest has %s with %v and %v", l.Path, l.Owner, l.Attributes)
					}
					return nil
				}))

				content, err := tp.ReadFile("g/one/pack-0001.tar")
				r.must(err)
				for in := tar.NewReader(bytes.NewReader(content)); ; {
					h, err := in.Next()
					if err == io.EOF {
						break
					}
					r.must(err)
					if h.Name != "g/one/note" {
						continue
					}
					mode, value := int64(0o644), h.PAXRecords["SCHILY.xattr.user.colour"]
					if keep.Owner {
						mode = 0o640
					}
					if h.Mode != mode || h.Uid != int(owner.UID) || h.Gid != int(owner.GID) || (value == "red") != keep.Attributes || (value == "") == keep.Attributes {
						t.Errorf("the pack has the mode %o of %d:%d and %q", h.Mode, h.Uid, h.Gid, value)
					}
				}
			})
		})
	}
}

func colour(value string, keep filemeta.Keep) (a filemeta.Attributes) {
	if value != "" && keep.Attributes {
		a.List = []filemeta.Attribute{{Name: "user.colour", Value: []byte(value)}}
	}
	return a
}

// What was switched off after a scan is still known when a job begins, and stays off the tape.
func TestSwitchedOffAfterTheScan(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.stop()
		r.env = []string{"TAPESHELF_KEEP_XATTRS=true"}
		r.start(r.store)
		r.write("g/one/note", []byte("a note"))
		filemetatest.Set(t, r.path("g/one/note"), "user.colour", []byte("red"))
		r.must(os.Chmod(r.path("g/one/note"), 0o640))
		g := r.collect("g")
		r.scan()
		r.stop()
		r.env = []string{"TAPESHELF_KEEP_XATTRS=false", "TAPESHELF_KEEP_OWNER=false"}
		r.start(r.store)
		tp := r.blank()
		r.insert(tp)
		r.until(r.queue(g), "done")

		content, err := tp.ReadFile("g/one/pack-0001.tar")
		r.must(err)
		h, err := tar.NewReader(bytes.NewReader(content)).Next()
		r.must(err)
		if h.Mode != 0o644 || h.Uid != 0 || h.Gid != 0 || bytes.Contains(content, []byte("colour")) {
			t.Errorf("the pack has the header %+v", h)
		}
		folder, err := ontape.Open(t.Context(), shelved{tp})
		r.must(err)
		r.must(folder.Manifest(t.Context(), func(l ontape.Line) error {
			if l.Owner != nil || !l.Attributes.Empty() {
				t.Errorf("the manifest has %s with %v and %v", l.Path, l.Owner, l.Attributes)
			}
			return nil
		}))
	})
}

// Another owner or mode of a file on a tape is no reason to write it again. The manifest has
// it as soon as something else is written.
func TestAnotherModeIsNotWritten(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.item("g/one")
		g := r.collect("g")
		r.scan()
		tp := r.blank()
		r.insert(tp)
		r.until(r.queue(g), "done")
		r.must(os.Chmod(r.path("g/one/a"), 0o640))
		r.must(os.Chmod(r.path("g/one/large"), 0o400))
		r.wait(time.Minute)
		r.scan()
		if w := r.waiting(g); len(w) > 0 {
			t.Errorf("%v wait", w)
		}
		entries := len(r.entries(r.tapes()[0].Row))
		r.put("g/two/new", 100)
		r.scan()
		r.until(r.queue(g), "done")
		if got := len(r.entries(r.tapes()[0].Row)); got != entries+1 {
			t.Errorf("the tape has %d entries, and had %d", got, entries)
		}
		modes := map[string]string{}
		folder, err := ontape.Open(t.Context(), shelved{tp})
		r.must(err)
		r.must(folder.Manifest(t.Context(), func(l ontape.Line) error { modes[l.Path] = l.Owner.Octal(); return nil }))
		want := map[string]string{"g/one/a": "0640", "g/one/b": "0600", "g/one/empty": "0600", "g/one/large": "0400", "g/two/new": "0600"}
		if !reflect.DeepEqual(modes, want) {
			t.Errorf("the manifest has the modes %v, want %v", modes, want)
		}
	})
}

// A job reads every file that it writes, so it finds out the types that nobody knows yet.
func TestTypesFromTheJob(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.stop()
		r.env = []string{"TAPESHELF_KEEP_MIME=false"}
		r.start(r.store)
		r.write("g/one/note", []byte("a note"))
		r.write("g/one/empty", nil)
		r.write("g/one/large", append([]byte("%PDF-1.7\n"), make([]byte, 150_000)...))
		g := r.collect("g")
		r.scan()
		r.stop()
		r.env = nil // on
		r.start(r.store)
		r.insert(r.blank())
		r.until(r.queue(g), "done")
		got := map[string]string{}
		for _, e := range r.entries(r.tapes()[0].Row) {
			got[e.File.Path] = e.File.Type
		}
		want := map[string]string{"g/one/note": "text/plain", "g/one/empty": "", "g/one/large": "application/pdf"}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("the types are %v, want %v", got, want)
		}
	})
}
