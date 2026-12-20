package scan

import (
	"slices"
	"strings"
	"testing"
)

// wantItems compares the items of the files on the NAS, such as "a/x/y=a/x".
func (r *rig) wantItems(want ...string) {
	r.t.Helper()
	var got []string
	for path, status := range r.files("all") {
		if status != "present" {
			continue
		}
		name := ""
		if id := r.file(path).Item; id != 0 {
			item, err := r.Catalog.Item(r.t.Context(), id)
			r.must(err)
			name = item.Path
		}
		got = append(got, path+"="+name)
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		r.t.Errorf("the items are\n%s, want\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// When a scan has ended, every file is in its item.
func TestItems(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.write("a/loose=1", "a/psx/ff7/cd1/x=2", "a/psx/ff7/y=3", "a/psx/z=4")
		r.scan()
		r.wantItems("a/loose=a/loose", "a/psx/ff7/cd1/x=a/psx", "a/psx/ff7/y=a/psx", "a/psx/z=a/psx")

		r.write("a/psx/ff7/.tapeshelf-item=")
		r.scan()
		marked := []string{"a/loose=a/loose", "a/psx/ff7/.tapeshelf-item=a/psx/ff7", "a/psx/ff7/cd1/x=a/psx/ff7", "a/psx/ff7/y=a/psx/ff7", "a/psx/z=a/psx"}
		r.wantItems(marked...)

		before := r.file("a/psx/z")
		r.sent = nil
		r.scan()
		if len(r.sent) != 0 || r.file("a/psx/z").ChangedBy != before.ChangedBy {
			t.Errorf("a scan without a change has recorded %+v", r.sent)
		}

		// The marker moves with its folder.
		r.archive("a/psx/ff7/y")
		r.rename("a/psx/ff7", "a/ff7")
		r.scan()
		r.wantItems("a/loose=a/loose", "a/ff7/.tapeshelf-item=a/ff7", "a/ff7/cd1/x=a/ff7", "a/ff7/y=a/ff7", "a/psx/z=a/psx")
		if n := r.waiting(); n != 4 {
			t.Errorf("%d files wait, want all except the one that a tape has under its old name", n)
		}
		// Back at the old place, a tape has something of that item, so it stays as it was.
		r.remove("a/ff7/.tapeshelf-item")
		r.rename("a/ff7", "a/psx/ff7")
		r.scan()
		r.wantItems("a/loose=a/loose", "a/psx/ff7/cd1/x=a/psx/ff7", "a/psx/ff7/y=a/psx/ff7", "a/psx/z=a/psx")
	})
}
