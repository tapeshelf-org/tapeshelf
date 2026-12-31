package catalog_test

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
	"github.com/tapeshelf-org/tapeshelf/internal/filemeta"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
)

var (
	nas  = filemeta.Owner{UID: 1000, GID: 100, Mode: 0o644}
	root = filemeta.Owner{UID: 1<<32 - 1, GID: 0, Mode: 0o7777}
)

func attributes(name, value string) filemeta.Attributes {
	return filemeta.Attributes{List: []filemeta.Attribute{{Name: name, Value: []byte(value)}}}
}

func seen(o filemeta.Owner, a filemeta.Attributes) catalog.Seen {
	return catalog.Seen{Owner: &o, Attributes: &a}
}

func with(f catalog.Found, kind string, s catalog.Seen) catalog.Found {
	f.Type, f.Seen = kind, s
	return f
}

// details records what a scan has seen of files that it did not read.
func (l *library) details(all ...catalog.Detail) {
	l.t.Helper()
	changes, err := l.RecordScan(l.t.Context(), catalog.Batch{Scan: l.scan, Collection: l.collection, Details: all})
	l.must(err)
	if changes != (catalog.Changes{}) {
		l.t.Errorf("details count as the changes %+v", changes)
	}
}

// sets is how many different extended attributes the catalog has.
func (l *library) sets(want int) {
	l.t.Helper()
	if got := storetest.Rows(l.t, l.store, "attribute_sets"); got != want {
		l.t.Errorf("there are %d sets of attributes, want %d", got, want)
	}
}

func (l *library) wantDetails(v catalog.Version, kind string, s catalog.Seen) {
	l.t.Helper()
	if v.Type != kind || !reflect.DeepEqual(v.Owner, s.Owner) || s.Attributes != nil && !reflect.DeepEqual(v.Attributes, *s.Attributes) || s.Attributes == nil && !v.Attributes.Empty() {
		l.t.Errorf("version %d has %q, %+v and %v, want %q, %+v and %v", v.N, v.Type, v.Owner, v.Attributes, kind, s.Owner, s.Attributes)
	}
}

func TestDetailsOfFiles(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	red, blue := attributes("user.colour", "red"), attributes("user.colour", "blue\x00\xff")
	l.record(
		with(found("a", "one", 0), "text/plain", seen(nas, red)),
		with(found("b", "two", 0), "", seen(nas, red)),
		with(unread(found("c", "three", 0)), "image/png", seen(root, blue)), // a type without a content is of no use
		found("d", "four", 0),
	)
	l.wantDetails(l.at("a").Version, "text/plain", seen(nas, red))
	l.wantDetails(l.at("b").Version, "", seen(nas, red))
	l.wantDetails(l.at("c").Version, "", seen(root, blue))
	l.wantDetails(l.at("d").Version, "", catalog.Seen{})
	l.sets(2)
	if n := storetest.Rows(t, l.store, "owners"); n != 2 {
		t.Errorf("there are %d owners, want 2", n)
	}

	// What somebody has not looked at stays.
	l.nextScan()
	l.record(found("a", "one", 1))
	l.wantDetails(l.at("a").Version, "text/plain", seen(nas, red))

	// A type that is known better is corrected, also for other files with the content.
	l.record(with(found("copy", "one", 0), "text/html", catalog.Seen{}))
	l.wantDetails(l.at("a").Version, "text/html", seen(nas, red))
}

// A change of the details alone is no change of the file.
func TestDetailsAreNoVersion(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	red, blue := attributes("user.colour", "red"), attributes("user.colour", "blue")
	l.record(with(found("a", "one", 0), "", seen(nas, red)))
	l.archive(1, "a", "one")
	before, err := l.Statistics(t.Context(), l.collection)
	l.must(err)

	first := l.scan
	l.nextScan()
	l.details(catalog.Detail{File: l.at("a").ID, Seen: seen(root, blue)})
	l.want("a", catalog.Present, catalog.OnTape, "v1=one@T1")
	l.wantDetails(l.at("a").Version, "", seen(root, blue))
	l.sets(1)
	after, err := l.Statistics(t.Context(), l.collection)
	l.must(err)
	if after != before || after.WaitingFiles != 0 {
		t.Errorf("the statistics were %+v and are %+v", before, after)
	}
	if n := storetest.Rows(t, l.store, "total_changes"); n != 0 {
		t.Errorf("%d totals have changed", n)
	}
	if n := storetest.Rows(t, l.store, fmt.Sprint("files WHERE scan_id <> ", first)); n != 0 {
		t.Error("the file counts as changed by the new scan")
	}

	// Only one of them.
	l.details(catalog.Detail{File: l.at("a").ID, Seen: catalog.Seen{Owner: &nas}})
	l.wantDetails(l.at("a").Version, "", seen(nas, blue))
	l.details(catalog.Detail{File: l.at("a").ID, Seen: catalog.Seen{Attributes: &filemeta.Attributes{}}})
	l.wantDetails(l.at("a").Version, "", catalog.Seen{Owner: &nas})
	l.sets(0)
}

// An older version keeps what it had.
func TestDetailsOfVersions(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	red, blue := attributes("user.colour", "red"), attributes("user.colour", "blue")
	l.record(with(found("a", "one", 0), "text/plain", seen(nas, red)))
	l.archive(1, "a", "one")
	l.nextScan()
	l.record(with(found("a", "two", 1), "image/png", seen(root, blue)))
	f := l.at("a")
	if len(f.Versions) != 2 {
		t.Fatalf("there are %d versions", len(f.Versions))
	}
	l.wantDetails(f.Versions[0], "text/plain", seen(nas, red))
	l.wantDetails(f.Versions[1], "image/png", seen(root, blue))
	l.wantDetails(f.Version, "image/png", seen(root, blue))
	l.sets(2)

	// The attributes can be secret, so they go at once when nobody wants them, and the rest
	// stays.
	l.must(l.ForgetAttributes(t.Context()))
	l.sets(0)
	f = l.at("a")
	l.wantDetails(f.Versions[0], "text/plain", catalog.Seen{Owner: &nas})
	l.wantDetails(f.Version, "image/png", catalog.Seen{Owner: &root})
	l.must(l.ForgetAttributes(t.Context()))
}

// The last file takes its attributes along.
func TestAttributesGoWithTheirFile(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	red := attributes("user.colour", "red")
	l.record(with(found("a/x", "one", 0), "", seen(nas, red)), with(found("b/y", "two", 0), "", seen(nas, red)))
	l.leave("a")
	l.sets(1)
	l.leave("b")
	l.sets(0)
}

// A file that leaves its collection goes back to the version on the tape, with its details.
func TestDetailsGoBackToTheTape(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	red, blue := attributes("user.colour", "red"), attributes("user.colour", "blue")
	l.record(with(found("a/x", "one", 0), "", seen(nas, red)))
	l.archive(1, "a/x", "one")
	l.record(with(found("a/x", "two", 1), "", seen(root, blue)))
	l.leave("a")
	l.wantDetails(l.at("a/x").Version, "", seen(nas, red))
	l.sets(1)
}

// Most files of a new collection are read for the first time by the job that writes them.
func TestTypeFromAJob(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	l.record(unread(found("a", "one", 0)), unread(found("b", "two", 0)))
	for path, text := range map[string]string{"a": "one", "b": "two"} {
		c := content(l.at(path), text)
		if c.Type = "text/plain"; path == "b" {
			c.Type = ""
		}
		l.put(1, catalog.Written{Size: c.Size, Content: &c})
	}
	l.wantDetails(l.at("a").Version, "text/plain", catalog.Seen{})
	l.wantDetails(l.at("b").Version, "", catalog.Seen{})
}

func TestDiffers(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	red, none := attributes("user.colour", "red"), filemeta.Attributes{}
	l.record(with(found("a", "one", 0), "", seen(nas, red)), found("b", "two", 0))
	files, err := l.KnownFiles(t.Context(), l.root(), "", 100)
	l.must(err)
	for _, tt := range []struct {
		name              string
		of                catalog.Known
		seen              catalog.Seen
		owner, attributes bool
	}{
		{"the same", files[0], seen(nas, red), false, false},
		{"other owner", files[0], seen(root, red), true, false},
		{"no attributes any more", files[0], seen(nas, none), false, true},
		{"nobody looked", files[0], catalog.Seen{}, false, false},
		{"not known, and none", files[1], seen(nas, none), true, false},
		{"not known", files[1], seen(nas, red), true, true},
	} {
		if got := tt.of.Differs(tt.seen); (got.Owner != nil) != tt.owner || (got.Attributes != nil) != tt.attributes {
			t.Errorf("%s: %+v", tt.name, got)
		}
	}
}

// Lists have the details too, whatever asks for them.
func TestDetailsInLists(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	want := seen(nas, attributes("user.colour", "red"))
	l.record(with(found("a", "one", 0), "text/plain", want))
	f := l.at("a")
	l.archive(1, "a", "one")
	l.wantDetails(catalogtest.File(t, l.store, f.ID).Version, "text/plain", want)
	l.must(l.TapePaths(t.Context(), 1, func(p catalog.TapePath) error {
		l.wantDetails(p.Version(), "text/plain", want)
		return nil
	}))
}
