package describing_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/describing"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary/summarytest"
)

func (r *rig) view() *describing.View {
	r.t.Helper()
	v, err := r.View(r.t.Context(), "films")
	r.must(err)
	if v == nil {
		r.t.Fatal("there is no view")
	}
	return v
}

type viewData struct {
	Collection summary.Named
	Tape       *summary.Named
	Panel      bool
	Entries    []struct {
		Path    string
		Picture *summary.ViewPicture
		Tapes   []summary.Named
		OnNAS   bool `json:"on_nas"`
		Kept    bool
	}
}

func (r *rig) dataOf(v *describing.View, tapes map[int64]summary.Named) (d viewData) {
	r.t.Helper()
	var out bytes.Buffer
	r.must(v.WriteData(r.t.Context(), &out, tapes))
	r.must(json.Unmarshal([]byte(strings.TrimSuffix(strings.TrimPrefix(out.String(), "tapeshelfSummary("), ")\n")), &d))
	if !d.Panel {
		r.t.Error("the view shows the entries itself, and so does the page around it")
	}
	return d
}

// shown returns the ids in a file, each with the picture.
func (r *rig) shown(v *describing.View, name string) map[string]string {
	r.t.Helper()
	var out bytes.Buffer
	r.must(v.WritePictures(r.t.Context(), &out, name))
	var all map[string]string
	_, inside, _ := strings.Cut(strings.TrimSuffix(out.String(), ")\n"), ", ")
	r.must(json.Unmarshal([]byte(inside), &all))
	return all
}

func missing(err error) bool {
	f, ok := errors.AsType[*fault.Error](err)
	return ok && f.Code == fault.NotFound
}

// Whoever has an address of a run that does not count any more gets nothing, so a page never
// has some files of one run and some of the next.
func TestTheKeyOfAView(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		ctx := t.Context()
		r.files("films/a", "films/b")
		if v, err := r.View(ctx, "films"); v != nil || err != nil {
			t.Errorf("before the first run there is the view %+v, %v", v, err)
		}
		r.exporter.Sends(summarytest.Bundle(t, []string{entry("A", "films/a")}, summarytest.File{Name: "view/index.html", Content: "first"}, summarytest.File{Name: "view/js/a.js", Content: "1"}))
		r.write()
		first := r.view()
		if again := r.view(); again.Key != first.Key {
			t.Errorf("the key is %s, and then %s", first.Key, again.Key)
		}
		if v, err := r.OpenView(ctx, "films", first.Key); err != nil || !v.Own {
			t.Errorf("the view does not open: %+v, %v", v, err)
		}
		for _, key := range []string{"", "1", "1-", first.Key + "x", first.Key[:len(first.Key)-1], strings.ToLower(first.Key), "2" + first.Key[1:]} {
			if key == first.Key {
				continue
			}
			if v, err := r.OpenView(ctx, "films", key); !errors.Is(err, describing.ErrNoView) {
				t.Errorf("the key %q opens %+v, %v", key, v, err)
			}
		}
		if _, err := r.OpenView(ctx, "none", first.Key); !errors.Is(err, describing.ErrNoView) {
			t.Errorf("a collection that does not exist says so: %v", err)
		}

		// A failure changes nothing.
		r.exporter.Gone()
		r.write()
		if v := r.view(); v.Key != first.Key {
			t.Error("a run that failed has changed the key")
		}
		r.exporter.Says(entry("A", "films/a"))
		r.write()
		second := r.view()
		if second.Key == first.Key || second.Own {
			t.Errorf("the second run has the view %+v", second)
		}
		if _, err := r.OpenView(ctx, "films", first.Key); !errors.Is(err, describing.ErrNoView) {
			t.Errorf("the first view still opens: %v", err)
		}
		// Somebody is still reading the first one.
		if content, err := first.File("index.html"); content != nil || !missing(err) {
			t.Errorf("the first view still has files: %q, %v", content, err)
		}
		if err := first.WriteData(ctx, new(bytes.Buffer), nil); !errors.Is(err, describing.ErrNoView) {
			t.Errorf("the first view still has data: %v", err)
		}

		// After a start, an old address is worth nothing.
		r.stop()
		r.run()
		if v := r.view(); v.Key == second.Key {
			t.Error("the key is the same after a start")
		}
	})
}

// No name leads out of the folder with the view.
func TestFilesOfAView(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.files("films/a")
		r.exporter.Sends(summarytest.Bundle(t, []string{`{"title":"A","path":"films/a","picture":"pictures/1.png"}`}, summarytest.File{Name: "pictures/1.png", Content: summarytest.PNG},
			summarytest.File{Name: "view/index.html", Content: "hello"}, summarytest.File{Name: "view/js/a.js", Content: "1"}))
		r.write()
		v := r.view()
		for name, want := range map[string]string{"index.html": "hello", "js/a.js": "1"} {
			if got, err := v.File(name); err != nil || string(got) != want {
				t.Errorf("%s is %q, %v", name, got, err)
			}
		}
		picture := "pictures/" + catalogtest.Hash(summarytest.PNG).String()[:2]
		for _, name := range []string{"", ".", "..", "js", "js/", "/index.html", "./index.html", "js/../index.html", "../view/index.html", "../" + picture, `..\view\index.html`,
			"js//a.js", "index.html/x", "none", "none/none", "index.html\x00", "%2e%2e/view/index.html", "/etc/passwd", strings.Repeat("a", 300), strings.Repeat("a/", 3000) + "a"} {
			if content, err := v.File(name); content != nil || !missing(err) {
				t.Errorf("%.40q is %q, %v", name, content, err)
			}
		}

		// Without the exporter, its page is not shown any more, and the entry stays because of
		// the tape.
		r.archive("films/a")
		r.files("-films/a")
		r.set(collection.ExporterChanges{Remove: true})
		if v := r.view(); v.Own || len(r.dataOf(v, nil).Entries) != 1 {
			t.Errorf("without the exporter, the view is %+v", v)
		}
	})
}

func TestTheDataOfAView(t *testing.T) {
	picturing(t, func(t *testing.T, p *pictured) {
		p.files("films/a", "films/b", "films/c", "films/d")
		p.archive("films/a", "films/b")
		p.set(func() {
			p.onMake = func(_ context.Context, text string) (string, error) {
				if text == "bad" {
					return "the program crashed", nil
				}
				return "", nil
			}
		})
		p.sends("films/a=same", "films/b=same", "films/c=bad", "films/d")
		p.asks()
		p.archive("films/b")
		v := p.view()
		one, two := summary.Named{ID: "T001", Name: "One"}, summary.Named{ID: "T002", Name: "Two"}
		d := p.dataOf(v, map[int64]summary.Named{1: one, 2: two})
		if d.Collection != (summary.Named{ID: "films", Name: "Films"}) || len(d.Entries) != 4 {
			t.Fatalf("the data is %+v", d)
		}
		a, b, c, last := d.Entries[0], d.Entries[1], d.Entries[2], d.Entries[3]
		if a.Path != "films/a" || fmt.Sprint(a.Tapes, b.Tapes, c.Tapes) != fmt.Sprint([]summary.Named{one}, []summary.Named{one, two}, []summary.Named{}) || !a.OnNAS {
			t.Errorf("the entries are %+v", d.Entries)
		}
		if a.Picture == nil || b.Picture == nil || *a.Picture != *b.Picture || a.Picture.File != "pictures-001.js" || c.Picture != nil || last.Picture != nil {
			t.Errorf("the pictures are %+v %+v %+v %+v", a.Picture, b.Picture, c.Picture, last.Picture)
		}
		if got := p.shown(v, "pictures-001.js"); len(got) != 1 || got[a.Picture.ID] == "" {
			t.Errorf("the file has %v, want only %s", got, a.Picture.ID)
		}
		for _, name := range []string{"pictures-000.js", "pictures-002.js", "pictures-1.js", "pictures-", "pictures-001.js/", "pictures-001.JS"} {
			if err := v.WritePictures(t.Context(), new(bytes.Buffer), name); !missing(err) {
				t.Errorf("%s: %v", name, err)
			}
		}
		// A tape that nobody has any more is not named.
		if d := p.dataOf(v, map[int64]summary.Named{2: two}); len(d.Entries[0].Tapes) != 0 || len(d.Entries[1].Tapes) != 1 {
			t.Errorf("without the first tape, the entries are %+v", d.Entries)
		}

		// Two entries stay because only a tape has their files. The view still has them, with
		// their picture.
		p.files("-films/a", "-films/b")
		p.sends("films/d")
		p.asks()
		d = p.dataOf(p.view(), map[int64]summary.Named{1: one, 2: two})
		if len(d.Entries) != 3 || !d.Entries[0].Kept || !d.Entries[1].Kept || d.Entries[2].Kept || d.Entries[0].Picture == nil {
			t.Errorf("after the next run, the entries are %+v", d.Entries)
		}
	})
}

// While the pictures are made, the view already names them, and gets another key at the end.
func TestAViewBeforeItsPictures(t *testing.T) {
	picturing(t, func(t *testing.T, p *pictured) {
		hold := make(chan struct{})
		p.files("films/a")
		p.set(func() {
			p.onMake = func(ctx context.Context, _ string) (string, error) {
				select {
				case <-hold:
					return "", nil
				case <-ctx.Done():
					return "", ctx.Err()
				}
			}
		})
		p.sends("films/a=1")
		p.write()
		synctest.Wait()
		before := p.view()
		if got := p.shown(before, "pictures-001.js"); len(got) != 0 || p.dataOf(before, nil).Entries[0].Picture == nil {
			t.Errorf("before the picture is made, the file has %v", got)
		}
		close(hold)
		synctest.Wait()
		after := p.view()
		if got := p.shown(after, "pictures-001.js"); len(got) != 1 || after.Key == before.Key {
			t.Errorf("at the end, the file has %v, and the key is %s after %s", got, after.Key, before.Key)
		}
	})
}

// One screen shows entries by their title, so their pictures are in one file.
func TestPicturesAreInTheOrderOfTheTitles(t *testing.T) {
	picturing(t, func(t *testing.T, p *pictured) {
		const n = summary.PicturesInFile + 3
		var paths, lines []string
		var files []summarytest.File
		for i := range n {
			path, name := fmt.Sprintf("films/%04d", i), fmt.Sprintf("pictures/%d", i)
			paths = append(paths, path)
			title := fmt.Sprintf("title %04d", n-i)
			if i%2 == 0 {
				title = "The " + strings.ToUpper(title)
			}
			lines = append(lines, fmt.Sprintf(`{"title":%q,"path":%q,"picture":%q}`, title, path, name))
			files = append(files, summarytest.File{Name: name, Content: fmt.Sprint(summarytest.PNG, i)})
		}
		p.files(paths...)
		p.exporter.Sends(summarytest.Bundle(t, lines, files...))
		p.asks()
		v := p.view()
		// They are also made in that order, a hundred in each round.
		first := make([]int, 100)
		for i := range first {
			first[i], _ = strconv.Atoi(p.made[i])
		}
		if low, high := slices.Min(first), slices.Max(first); low != n-100 || high != n-1 {
			t.Errorf("the first hundred that were made are from %d to %d", low, high)
		}
		entries := p.dataOf(v, nil).Entries
		for i, want := range map[int]string{0: "pictures-002.js", 2: "pictures-002.js", 3: "pictures-001.js", n - 1: "pictures-001.js"} {
			if got := entries[i].Picture; got == nil || got.File != want {
				t.Errorf("the picture of entry %d is in %+v, want %s", i, got, want)
			}
		}
		if a, b := len(p.shown(v, "pictures-001.js")), len(p.shown(v, "pictures-002.js")); a != summary.PicturesInFile || b != 3 {
			t.Errorf("the files have %d and %d pictures", a, b)
		}
	})
}

func TestTheEntryOfAPath(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.files("films/a", "films/b")
		r.exporter.Says(entry("A", "films/a"))
		r.write()
		for path, want := range map[string]string{"films/a": "A", "films/b": "", "": "", "films": "", "/films/a": "", "films/A": "", "films/a'--": "", "films/%": ""} {
			e, s, err := r.Entry(t.Context(), "films", path)
			if err != nil || (e == nil) != (want == "") || (s == nil) != (e == nil) || e != nil && e.Title != want {
				t.Errorf("%q is %+v, %v; want %q", path, e, err, want)
			}
		}
		if _, _, err := r.Entry(t.Context(), "none", "films/a"); !missing(err) {
			t.Errorf("for a collection that does not exist, the error is %v", err)
		}
		if _, err := r.Versions(t.Context(), "none", "a", 9); !missing(err) {
			t.Errorf("for the versions there, the error is %v", err)
		}

		// The versions of one thing, and nothing for an entry that stands for itself.
		r.exporter.Says(`{"path":"films/a","group":"x"}`, `{"path":"films/b","group":"x"}`)
		r.write()
		for group, want := range map[string]int{"x": 2, "y": 0, "": 0} {
			if all, err := r.Versions(t.Context(), "films", group, 9); err != nil || len(all) != want {
				t.Errorf("the group %q has %v, %v", group, all, err)
			}
		}
		if all, err := r.Versions(t.Context(), "films", "x", 1); err != nil || len(all) != 1 {
			t.Errorf("with a limit of 1: %v, %v", all, err)
		}
	})
}
