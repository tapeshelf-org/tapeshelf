package describing_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/ontape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary/summarytest"
)

// onTape returns what the tape with a number in the catalog gets, and its entries with their
// tapes.
func (r *rig) onTape(row int64) (*ontape.Summary, string) {
	r.t.Helper()
	of, err := r.OnTape(r.t.Context(), "films", library.Tape{Row: row, ID: fmt.Sprint("T", row), Name: fmt.Sprint("Films Vol. ", row)})
	r.must(err)
	if of == nil {
		return nil, ""
	}
	entries, err := of.Entries(r.t.Context(), "", 100)
	r.must(err)
	var got []string
	for _, e := range entries {
		text := e.Title
		if e.Kept {
			text += "*"
		}
		for _, t := range e.Tapes {
			text += " " + t.ID
		}
		got = append(got, text)
	}
	return of, strings.Join(got, ", ")
}

func TestWhatATapeGets(t *testing.T) {
	picturing(t, func(t *testing.T, p *pictured) {
		ctx := t.Context()
		p.files("films/a", "films/b", "films/c")
		p.archive("films/a", "films/b")
		p.archive("films/b", "films/c")
		p.tapes = []library.Tape{{Row: 1, ID: "T1", Name: "Films Vol. 1", Condition: library.Lost}, {Row: 2, ID: "T2", Name: "Films Vol. 2", Condition: library.OK}}
		if of, _ := p.onTape(1); of != nil {
			t.Errorf("before the first run, a tape gets %+v", of)
		}
		p.sends("films/a=1", "films/b=bad", "films/c")
		p.asks()
		// The catalog does not count on the first tape any more, but whoever has it in hand
		// reads its name.
		of, entries := p.onTape(1)
		if want := "films/a T1, films/b T1 T2"; entries != want {
			t.Errorf("tape 1 gets %s, want %s", entries, want)
		}
		if _, entries := p.onTape(2); entries != "films/b T2, films/c T2" {
			t.Errorf("tape 2 gets %s", entries)
		}
		if h := of.Header; *h.Tape != (summary.Named{ID: "T1", Name: "Films Vol. 1"}) || h.Collection.ID != "films" || h.Exporter.Name == "" || h.Panel {
			t.Errorf("the header is %+v", h)
		}
		if of.OwnView || of.Ended || string(of.View["index.html"]) != "the page of tapeshelf" {
			t.Errorf("the page is %q", of.View)
		}
		sizes, err := of.Pictures(ctx, []catalog.SHA256{hashOf("1"), hashOf("2")})
		p.must(err)
		if jpeg, err := of.JPEG(ctx, hashOf("1")); err != nil || string(jpeg) != "small 1" || len(sizes) != 1 || sizes[hashOf("1")] != int64(len(jpeg)) {
			t.Errorf("the picture is %q, %v, with the sizes %v", jpeg, err, sizes)
		}

		// A page of the exporter goes there as it came. While a job works with it, another run
		// can come.
		own := []summarytest.File{{Name: "view/index.html", Content: "<b>own</b>"}, {Name: "view/js/a.js", Content: "\x00\xff"}}
		p.exporter.Sends(summarytest.Bundle(t, []string{entry("A", "films/a")}, own...))
		p.asks()
		if _, err := of.Entries(ctx, "", 100); !errors.Is(err, catalog.ErrOtherRun) {
			t.Errorf("after another run, the entries of the first one are there: %v", err)
		}
		of, entries = p.onTape(1)
		if entries != "A T1" || !of.OwnView || len(of.View) != 2 || string(of.View["index.html"]) != own[0].Content || string(of.View["js/a.js"]) != own[1].Content {
			t.Errorf("the tape gets %s and %q", entries, of.View)
		}

		// Somebody has changed the folder.
		folder := filepath.Dir(filepath.Join(p.folder, p.disk()[0]))
		outside := filepath.Join(t.TempDir(), "secret")
		p.must(os.WriteFile(outside, []byte("secret"), 0o600))
		p.must(os.Symlink(outside, filepath.Join(folder, "link.js")))
		if of, err := p.OnTape(ctx, "films", library.Tape{Row: 1}); err == nil {
			t.Errorf("the tape gets %q", of.View)
		}
		p.must(os.Remove(filepath.Join(folder, "link.js")))
		p.must(os.Truncate(filepath.Join(folder, "index.html"), summary.DefaultLimits().ViewBytes))
		if of, err := p.OnTape(ctx, "films", library.Tape{Row: 1}); err == nil {
			t.Errorf("the tape gets %d files", len(of.View))
		}

		// Without an exporter, what only a tape has stays, and goes on a new one.
		p.files("-films/a")
		p.rig.set(collection.ExporterChanges{Remove: true})
		of, entries = p.onTape(1)
		if entries != "A* T1" || !of.Ended || of.OwnView || string(of.View["index.html"]) != "the page of tapeshelf" {
			t.Errorf("without the exporter, the tape gets %s and %+v", entries, of)
		}
	})
}
