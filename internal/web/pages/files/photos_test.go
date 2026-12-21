package files

import (
	"fmt"
	"math/rand/v2"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

// The browser tests compare this with what photogrid.js writes.
func TestPicked(t *testing.T) {
	for _, tt := range []struct {
		ids  []int64
		want string
	}{
		{nil, ""},
		{[]int64{1}, "1"},
		{[]int64{92}, "2k"},
		{[]int64{12, 10, 11, 12, 20}, "a.1-2.8"},
		{[]int64{100, 101}, "2s.1"},
		{[]int64{4019349, 4020208, 4020209, 4020210, 4020211}, "2e5cl.nv.1-3"},
	} {
		got := writePicked(tt.ids)
		if got != tt.want {
			t.Errorf("%v are %q, want %q", tt.ids, got, tt.want)
		}
		if back := readPicked(got); len(tt.ids) > 0 && !slices.Equal(back, slices.Compact(slices.Sorted(slices.Values(tt.ids)))) {
			t.Errorf("%q are %v", got, back)
		}
	}
	r := rand.New(rand.NewPCG(1, 2))
	for range 200 {
		var ids []int64
		at := int64(r.IntN(1e9))
		for range r.IntN(60) {
			at += 1 + int64(r.IntN(3))*int64(r.IntN(400))
			ids = append(ids, at)
		}
		if back := readPicked(writePicked(ids)); !slices.Equal(back, ids) {
			t.Fatalf("%v come back as %v", ids, back)
		}
	}
	// Anybody can write an address.
	for text, want := range map[string]int{"x y": 0, "-5": 0, "0.1": 0, "5.-3": 1, "5.1-zzzzz": maxPicked + 1, "5..7": 1, "zzzzzzzzzzzzzzzz": 0} {
		if got := readPicked(text); len(got) != want {
			t.Errorf("%q are %d files, want %d", text, len(got), want)
		}
	}
}

func TestPhotosField(t *testing.T) {
	for value, want := range map[string]collection.SelectedPhotos{
		"photos:2010-01..2021-12:T003": {Collection: "photos", FirstMonth: "2010-01", LastMonth: "2021-12", Tape: "T003"},
		"photos:..:":                   {Collection: "photos"},
		"photos:2019-12..2019-12::a.1": {Collection: "photos", FirstMonth: "2019-12", LastMonth: "2019-12", Except: []int64{10, 11}},
	} {
		got := selectedPhotos(value)
		if !reflect.DeepEqual(got, want) || photosField(got) != value {
			t.Errorf("%s is %+v, want %+v", value, got, want)
		}
	}
	for _, value := range []string{"", "photos", "photos:2019", ":::::"} {
		selectedPhotos(value) // and does not panic
	}
}

// What the page Photos has selected is there with the sizes and the tapes, and goes into the job.
func TestPhotosOfMonths(t *testing.T) {
	a := newRecorder(fixture.Everyday)
	const year, tape = "photos:2019-01..2019-12:T003", "photos:2010-01..2021-12:T003"
	ids := make([]int64, 150)
	for i := range ids {
		ids[i] = int64(4_020_208 + i)
	}
	for _, tt := range []struct {
		name    string
		q       url.Values
		heading string
		has     []string
	}{
		{"a tape", url.Values{"photos": {tape}}, "Restore 23,692 files 1.47 TB", []string{"Photos, January 2010 to December 2021, on T003", "23,692 files", "T003"}},
		{"the same twice", url.Values{"photos": {tape, tape}}, "Restore 23,692 files 1.47 TB", nil},
		{"a month of any tape without some", url.Values{"photos": {"photos:2019-07..2019-07::" + writePicked(ids[:2])}}, "", []string{"Photos, July 2019<", "without 2"}},
		{"a photo of the year too", url.Values{"photos": {year}, "file": {raw2019}}, "", []string{"already in the selected months"}},
		{"many photos", url.Values{"picked": {writePicked(ids)}}, "Restore 150 files", []string{"150 photos picked on the page Photos"}},
		{"many photos, and one that is gone from the catalog", url.Values{"picked": {writePicked(append(ids, 1<<40))}}, "Restore 150 files", []string{"150 photos picked", "1 of the selected entries is not in the catalog any more."}},
		{"two tapes", url.Values{"photos": {tape, "photos:2022-01..2026-09:T005"}}, "", []string{"on T003", "on T005"}},
		{"no such collection", url.Values{"photos": {"none:..:"}}, "Nothing selected", []string{"1 of the selected entries"}},
		{"nothing any more", url.Values{"photos": {tape}, "picked": {"5"}, "clear": {"1"}}, "Nothing selected", nil},
	} {
		body := a.form(routes.Restore() + "?" + tt.q.Encode()).Body.String()
		m := heading.FindStringSubmatch(body)
		if m == nil || !strings.HasPrefix(m[1]+" "+m[2], tt.heading) {
			t.Errorf("%s: the panel says %q, want %q", tt.name, m, tt.heading)
		}
		for _, text := range tt.has {
			if !strings.Contains(body, text) {
				t.Errorf("%s: the form does not say %q", tt.name, text)
			}
		}
	}
	// The form sends back what it got, so a search in between changes nothing.
	q := url.Values{"photos": {year}, "picked": {writePicked(ids)}, "q": {"castlevania"}}
	if got, want := ticked(a.form(routes.Restore()+"?"+q.Encode()).Body.String()), "photos="+year+" picked="+writePicked(ids); got != want {
		t.Errorf("ticked are %s, want %s", got, want)
	}
	restore := readRequest(url.Values{"photos": {year + ":" + writePicked(ids[:3])}, "file": {raw2019}, "picked": {writePicked(ids)}}).job()
	if want := []app.RestorePhotos{{Collection: "photos", FirstMonth: "2019-01", LastMonth: "2019-12", Tape: "T003", Except: ids[:3]}}; !reflect.DeepEqual(restore.Photos, want) || len(restore.Files) != len(ids) {
		t.Errorf("the job gets %+v and %d files", restore.Photos, len(restore.Files))
	}
	if plan := readRequest(q).plan(); !strings.Contains(plan, url.QueryEscape(year)) || !strings.Contains(plan, "picked=") || strings.Contains(plan, "castlevania") {
		t.Errorf("the address of the plan is %s", plan)
	}
}

// More than an address can hold is never restored in part.
func TestTooManyPhotos(t *testing.T) {
	a := newRecorder(fixture.Everyday)
	var apart []int64
	for i := range 3000 {
		apart = append(apart, int64(i*1000+1))
	}
	for name, picked := range map[string]string{"a long address": writePicked(apart), "a long run": fmt.Sprintf("5.1-%s", "zzz")} {
		body := a.form(routes.Restore() + "?picked=" + picked).Body.String()
		if strings.Contains(body, copy.RestoreButton) || !strings.Contains(body, copy.RestoreTooMany("100")) || !strings.Contains(body, "photos picked") || a.selected != 0 {
			t.Errorf("%s is added up", name)
		}
	}
}

// The pictures are there for photos, also for those that are selected and not in the list.
func TestPicturesOfHits(t *testing.T) {
	a := newRecorder(fixture.Everyday)
	body := a.form(routes.Restore() + "?q=castlevania&file=" + raw2019).Body.String()
	if n := strings.Count(body, `class="restore-picture"`); n != 1 || !strings.Contains(body, `src="/previews/`+raw2019+`?px=160&amp;v=photo"`) {
		t.Errorf("there are %d pictures, want that of the photo", n)
	}
	// The previews of 2014 are only on a tape.
	if body := a.form(routes.Restore() + "?collection=photos&path=%2Fstorage%2Fphotos%2F2014%2F03").Body.String(); strings.Contains(body, "restore-picture") || !strings.Contains(body, ".NEF</code>") {
		t.Error("there are pictures that tapeshelf does not have")
	}
}
