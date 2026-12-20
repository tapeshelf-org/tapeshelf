package files

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

// encoded is the selection as it goes into an address.
func encoded(p Picks) string {
	q := url.Values{}
	for _, f := range p.Fields() {
		q.Add(f[0], f[1])
	}
	return q.Encode()
}

func decoded(query string) Picks {
	q, _ := url.ParseQuery(query)
	return ReadPicks(q)
}

func TestPicks(t *testing.T) {
	p := decoded("q=nothing&to=other&file=7:2&file=3&file=7:2&folder=games:/storage/a/&photos=p:2010-01..2010-02:&item=5&file=x")
	const all = "file=7%3A2&file=3&folder=games%3A%2Fstorage%2Fa&item=5&photos=p%3A2010-01..2010-02%3A"
	if got := encoded(p); got != all || p.Count() != 5 || p.TooMany() {
		t.Errorf("%d are selected: %s", p.Count(), got)
	}
	for one, want := range map[string]bool{"file=3": true, "file=7:2": true, "file=7": false, "file=2": false, "folder=games:/storage/a": true, "folder=other:/storage/a": false, "item=5": true, "nothing": false} {
		if p.Has(one) != want {
			t.Errorf("%s is selected: %t", one, !want)
		}
	}
	before := encoded(p)
	q := p
	q.Add("file=1", "file=3", "folder=games:/storage/b", "nonsense=1", "")
	q.Drop("item=5")
	q.Drop("file=7")
	q.Drop("nothing")
	if got := encoded(q); got != "file=7%3A2&file=1&file=3&folder=games%3A%2Fstorage%2Fa&folder=games%3A%2Fstorage%2Fb&photos=p%3A2010-01..2010-02%3A" {
		t.Errorf("after some changes: %s", got)
	}
	if encoded(p) != before {
		t.Errorf("the first one has changed too: %s", encoded(p))
	}
}

// Several hundred files are one field. The address stays short, and Find and restore reads it.
func TestManyPicks(t *testing.T) {
	var p Picks
	for id := range oneByOne {
		p.Add(fmt.Sprint("file=", 1000+3*id))
	}
	if strings.Contains(encoded(p), "picked") {
		t.Errorf("a few are in one field: %s", encoded(p))
	}
	for id := oneByOne; id < 900; id++ {
		p.Add(fmt.Sprint("file=", 1000+3*id))
	}
	p.Add("file=5:2")
	if p.Full || p.Count() != 901 || !p.Has("file=1003") || !p.Has("file=3697") || p.Has("file=1004") || !strings.HasPrefix(encoded(p), "file=5%3A2&picked=") {
		t.Errorf("%d are selected, %t: %s", p.Count(), p.Full, encoded(p))
	}
	q, _ := url.ParseQuery(encoded(p))
	if at := routes.RestoreWith(readRequest(q).RestoreView); len(at) > maxAddress || len(readRequest(q).selection().Files) != 901 {
		t.Errorf("the address has %d bytes", len(at))
	}
	p.Drop("file=1003")
	if p.Count() != 900 || p.Has("file=1003") {
		t.Errorf("%d are left", p.Count())
	}
	for id := 2; id < 900; id++ {
		p.Drop(fmt.Sprint("file=", 1000+3*id))
	}
	if got := encoded(p); got != "file=5%3A2&file=1000" {
		t.Errorf("in the end: %s", got)
	}
}

// What is too much for an address changes nothing.
func TestTooManyPicks(t *testing.T) {
	folder := func(n int) string { return fmt.Sprintf("folder=games:/storage/%03d", n) }
	var p Picks
	for n := range routes.MaxSelected {
		p.Add(folder(n))
	}
	before := encoded(p)
	p.Add(folder(500), folder(501))
	if !p.Full || encoded(p) != before || p.Count() != routes.MaxSelected {
		t.Errorf("%d are selected, and the selection is full: %t", p.Count(), p.Full)
	}
	p.Add(folder(0)) // which is there already
	if p.Full {
		t.Error("one that is selected is too much")
	}
	var long Picks
	for n := range 20 {
		long.Add(folder(n) + strings.Repeat("/ż", 100))
	}
	if long.Count() >= 20 || !long.Full || long.TooMany() {
		t.Errorf("%d long names are selected", long.Count())
	}
	// An address that somebody has made can still have more.
	if p := decoded(before + "&folder=games:/storage/x"); !p.TooMany() || p.Count() != routes.MaxSelected+1 {
		t.Errorf("%d are selected", p.Count())
	}
}

func TestPickOf(t *testing.T) {
	file := func(n, version int64, files int64) collection.SelectedEntry {
		f := &collection.File{}
		f.ID, f.N = 7, n
		return collection.SelectedEntry{File: f, Version: version, Amount: catalog.Amount{Files: files}}
	}
	folder := collection.SelectedEntry{Folder: &collection.FolderEntry{}, Collection: "games", Path: "/storage/a\nb", Amount: catalog.Amount{Files: 2}}
	for want, e := range map[string]collection.SelectedEntry{"file=7": file(2, 2, 1), "file=7:1": file(2, 1, 1), "": file(2, 2, 0), "folder=games%%2Fstorage%2Fa%0Ab": folder} {
		got := PickOf(e)
		if got != want {
			t.Errorf("%q, want %q", got, want)
		}
		var p Picks
		if p.Add(got); got != "" && !p.Has(got) {
			t.Errorf("%q cannot be selected", got)
		}
		p.Keep([]collection.SelectedEntry{e})
		if got != "" && p.Count() != 1 {
			t.Errorf("%q is not kept", got)
		}
		if p.Keep(nil); p.Count() != 0 {
			t.Errorf("%q is kept, although it is gone", got)
		}
	}
	if !slices.Equal(Picks{}.Fields(), nil) {
		t.Error("an empty selection has fields")
	}
}
