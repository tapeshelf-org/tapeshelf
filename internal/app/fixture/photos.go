package fixture

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/media"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
)

// mockupMonths are the months that the mockup of the page Photos shows, with their files on
// T003. 2010 to 2015 are one line there.
var mockupMonths = map[string]int64{"2019-12": 412, "2016-07": 1207}

const mockupUntil2015 = 14_880

// mockupAlbums are the folders of which other mockups show files.
var mockupAlbums = map[string]contents{
	"2018/12": {6 * gb, 1, 352}, "2019/07": {31 * gb / 10, 1, 212}, "2019/08": {26 * gb, 1, 192}, "2019/08-trip": {22 * gb / 12 * 12, 1, 12},
}

// album is a folder with photos of one month, which is an item.
type album struct {
	name string // such as "2019/07-holiday"
	contents
}

func (a album) month() time.Time {
	month, _ := time.ParseInLocation("2006/01", a.name[:7], Now.Location())
	return month
}

// albumsOn returns the folders of a tape, the oldest first. In the years on T003, the
// holiday has a folder of its own. The files and bytes add up to the sum.
func albumsOn(sum contents, from, to time.Time) []album {
	mockup := from.Year() == 2010
	var all []album
	for month := from; !month.After(to); month = month.AddDate(0, 1, 0) {
		all = append(all, album{name: month.Format("2006/01")})
		if mockup && month.Month() == time.July {
			all = append(all, album{name: month.Format("2006/01") + "-holiday"})
		}
		if month.Format("2006/01") == "2019/08" {
			all = append(all, album{name: "2019/08-trip"})
		}
	}
	// share divides files among some of the folders.
	share := func(files int64, some func(name string) bool) {
		weights, weight, done := int64(0), int64(0), int64(0)
		for _, one := range all {
			if some(one.name) {
				weights += one.weight()
			}
		}
		for i, one := range all {
			if some(one.name) {
				weight += one.weight()
				all[i].files = part(files, weight, weights) - done
				done += all[i].files
			}
		}
	}
	rest := sum
	if !mockup {
		share(sum.files, func(string) bool { return true })
	} else {
		given := map[string]bool{}
		for i, one := range all {
			if given[one.name[:7]] = mockupMonths[strings.ReplaceAll(one.name[:7], "/", "-")] != 0; mockupAlbums[one.name].files != 0 {
				all[i].contents = mockupAlbums[one.name]
				rest = rest.minus(all[i].contents)
			}
		}
		files := rest.files - mockupUntil2015
		share(mockupUntil2015, func(name string) bool { return name < "2016" })
		for month, n := range mockupMonths {
			share(n, func(name string) bool { return strings.ReplaceAll(name[:7], "/", "-") == month })
			files -= n
		}
		share(files, func(name string) bool { return name >= "2016" && !given[name[:7]] && mockupAlbums[name].files == 0 })
	}
	files, bytes := int64(0), int64(0)
	for i, one := range all {
		if all[i].items = 1; one.bytes == 0 {
			files += one.files
			all[i].bytes = part(rest.bytes, files, rest.files) - bytes
			bytes += all[i].bytes
		}
	}
	return all
}

// weight makes a summer that has more photos, and no two months alike.
func (a album) weight() int64 {
	year, month := int64(a.month().Year()), int64(a.month().Month())
	weight := 4 * (40 + 12*(6-max(month-7, 7-month)) + (year*7+month*13)%31)
	if len(a.name) > 7 {
		return weight / 4
	}
	return weight
}

// part is whole*n/of without an overflow.
func part(whole, n, of int64) int64 {
	if of == 0 {
		return 0
	}
	return whole/of*n + whole%of*n/of
}

// photosFolder has a folder for each month, and some more. On the day of the setup, the NAS
// has everything that a tape will get, and what is deleted later.
func photosFolder(everyday bool) node {
	month := func(year int, m time.Month) time.Time { return time.Date(year, m, 1, 0, 0, 0, 0, Now.Location()) }
	second := contents{1480 * gb, 57, 24_310}
	if !everyday {
		second = contents{1530 * gb, 57, 24_519}
	}
	var years []node
	add := func(tape string, albums []album) {
		for _, one := range albums {
			n := node{name: one.name[5:], facts: facts{waiting: one.contents}, item: true, month: one.month()}
			if tape != "" {
				n.facts = onto(tape, one.bytes, one.items, one.files)
			}
			n.files = photosOfMockups(one.name)
			if one.name == "2019/08" {
				n.moved = int64(len(n.files))
			}
			n.gone = goneFromAlbums[one.name] + n.moved
			at := slices.IndexFunc(years, func(y node) bool { return y.name == one.name[:4] })
			if at < 0 {
				at, years = len(years), append(years, node{name: one.name[:4]})
			}
			years[at].inside = append(years[at].inside, n)
		}
	}
	add("T003", albumsOn(contents{1470 * gb, 157, 23_692}, month(2010, time.January), month(2021, time.December)))
	add("T005", albumsOn(second, month(2022, time.January), month(2026, time.September)))
	add("", []album{{"2026/10", contents{24 * gb, 1, 104}}, {"2026/11", contents{35 * gb, 1, 151}}, {"2026/11-trip", contents{15 * gb, 1, 63}}})
	for i := range years {
		years[i] = contains(years[i])
	}
	return contains(node{inside: years})
}

// goneFromAlbums are the files that only a tape has. Most of them are where the mockup of a
// lost tape says it.
var goneFromAlbums = map[string]int64{"2018/12": 1, "2023/04": 92, "2023/05": 4}

// photosOfMockups are the files of a folder that a mockup shows.
func photosOfMockups(album string) (files []leaf) {
	const trip = "/storage/photos/2019/08-trip/"
	switch album {
	case "2018/12":
		return []leaf{{name: "DSC_0144.NEF", facts: onto("T003", 44*mb, 0, 1).without(1), modified: at(2018, time.December, 24, 18, 12)}}
	case "2019/07":
		return []leaf{
			{name: "DSC_0144.NEF", facts: onto("T003", 46*mb, 0, 1), modified: at(2019, time.July, 13, 20, 41)},
			{name: "DSC_0144.xmp", facts: onto("T003", 12*kb, 0, 1), modified: at(2019, time.July, 21, 9, 5)},
		}
	case "2019/08", "2019/08-trip":
		for i := range 12 {
			one := leaf{name: fmt.Sprintf("MOV_%04d.MP4", 2101+i), facts: onto("T003", 22*gb/12, 0, 1), modified: at(2019, time.August, 9+i/3, 10+i%3*3, 7*i%60)}
			if album == "2019/08" {
				one.movedTo, one.gone, one.moved = trip+one.name, 1, 1
			}
			files = append(files, one)
		}
	case "2026/11":
		return []leaf{{name: "DSC_4021.NEF", facts: waits(48*mb, 0, 1), modified: at(2026, time.November, 29, 14, 2)}}
	}
	return files
}

// taken makes up the photos and videos of a month. The first one is the newest. Those that
// the NAS does not have any more are the oldest.
func taken(f facts, month time.Time) []leaf {
	sum, gone := f.all(), f.gone
	files := make([]leaf, 0, sum.files)
	for i := range sum.files {
		// Two cameras in turns, and a video now and then.
		name := "DSC_%04d.NEF"
		if isVideo(i) {
			name = "MOV_%04d.MP4"
		} else if i%40 >= 25 {
			name = "IMG_%04d.JPG"
		}
		one := leaf{
			name:     fmt.Sprintf(name, 4000-i), // no month has so many
			modified: takenAt(month, i, sum.files),
		}
		if bytes := sum.sizeOf(i); f.tapeOf() != "" {
			one.facts = onto(f.tapeOf(), bytes, 0, 1)
		} else {
			one.facts = waits(bytes, 0, 1)
		}
		if i >= sum.files-gone {
			one.gone = 1
		}
		files = append(files, one)
	}
	return files
}

// takenAt spreads n photos over a month.
func takenAt(month time.Time, i, n int64) time.Time {
	span := float64(month.AddDate(0, 1, 0).Sub(month))
	return month.Add(time.Duration(span * (1 - (float64(i)+.5)/float64(n)))).Truncate(time.Second)
}

// newest is when the last photo in a folder was taken, without making them all up.
func (n node) newest() (at time.Time) {
	for _, l := range n.files {
		if l.modified.After(at) {
			at = l.modified
		}
	}
	if rest := n.all().files - int64(len(n.files)); rest > 0 {
		if first := takenAt(n.month, 0, rest); first.After(at) {
			return first
		}
	}
	return at
}

func isVideo(i int64) bool { return i%16 == 3 }

// sizeOf is the size of a file. Photos have about 46 MB, or less if there is not so much,
// and the videos have the rest.
func (c contents) sizeOf(i int64) int64 {
	videos, before := (c.files+12)/16, (i+12)/16 // before counts those until i
	if videos == 0 {
		return part(c.bytes, i+1, c.files) - part(c.bytes, i, c.files)
	}
	photos := c.files - videos
	photo := min(c.bytes/c.files, 46e6)
	if isVideo(i) {
		rest := c.bytes - photo*photos
		if before == 0 {
			return rest - rest/videos*(videos-1)
		}
		return rest / videos
	}
	// Two that follow each other are as big as two others.
	n := i - before
	switch more := photo / 50 * (1 + n/2%2); {
	case n%2 == 1:
		return photo - more
	case n < photos-1:
		return photo + more
	}
	return photo
}

// photoRun are the photos of one month on the same tape. They can be in several folders.
type photoRun struct {
	app.PhotoMonth
	folders []found
}

// photoRuns returns everything in a collection of photos, the newest month first.
func (a *App) photoRuns(id string) ([]photoRun, error) {
	root, err := a.folderAt(id, "")
	if err != nil {
		return nil, err
	}
	c := a.home.collection(id)
	if c.Kind != collection.Photos {
		return nil, fault.New(fault.NotFound, "%s is not a collection of photos.", c.Name)
	}
	var runs []photoRun
	var walk func(found)
	walk = func(f found) {
		if f.node.month.IsZero() {
			for _, one := range f.list() {
				walk(one)
			}
			return
		}
		sum := f.node.all()
		month := app.PhotoMonth{Month: f.node.month.Format("2006-01"), Tape: f.node.tapeOf(), Previews: app.PreviewLocal}
		i := slices.IndexFunc(runs, func(r photoRun) bool { return r.Month == month.Month && r.Tape == month.Tape })
		if i < 0 {
			month.Version = 1
			switch {
			case a.scenario == FreshInstall: // it is the first evening
				month.Previews = app.PreviewNone
			case month.Tape != "" && month.Month < firstPreview(c.Settings.Photos.KeepLocal):
				month.Previews, month.PreviewsTape = app.PreviewOnTape, month.Tape
			}
			i, runs = len(runs), append(runs, photoRun{PhotoMonth: month})
		}
		runs[i].Files += sum.files
		runs[i].Bytes += sum.bytes
		runs[i].Gone += f.node.gone
		runs[i].folders = append(runs[i].folders, f)
	}
	walk(root)
	// What is not on tape comes first in a month that has both.
	slices.SortFunc(runs, func(a, b photoRun) int {
		return cmp.Or(cmp.Compare(b.Month, a.Month), cmp.Compare(a.Tape, b.Tape))
	})
	return runs, nil
}

// firstPreview is the first month whose previews stay here. The years are whole ones.
func firstPreview(keep string) string {
	years, ok := map[string]int{"10y": 10, "5y": 5, "1y": 1, "none": -1}[keep]
	if !ok {
		return ""
	}
	return fmt.Sprintf("%04d-01", Now.Year()-years)
}

// files returns the photos of a run, the newest first.
func (r photoRun) files() []found {
	var all []found
	for _, folder := range r.folders {
		all = append(all, folder.list()...)
	}
	slices.SortStableFunc(all, func(a, b found) int { return b.leaf.modified.Compare(a.leaf.modified) })
	return all
}

func (a *App) photo(r photoRun, f found) app.Photo {
	p := app.Photo{File: a.file(f), Day: f.leaf.modified.Format(time.DateOnly), Preview: r.Previews, Pixels: a.home.collection(f.collection).Settings.Photos.PreviewPx}
	if p.File.Photo == nil {
		p.Preview = app.PreviewNone // it only says how to develop a photo
	}
	if p.Preview == app.PreviewLocal {
		p.Tag = "demo"
	}
	return p
}

// detailsOf is what a photo or a video says about itself, or nil for another file.
func detailsOf(file int64, name string, modified time.Time) *catalog.PhotoDetails {
	if media.KindOf(name) == media.Other {
		return nil
	}
	_, offset := modified.Zone()
	d := catalog.PhotoDetails{Version: 1, Taken: modified.Add(time.Duration(offset) * time.Second).UTC()}
	if media.KindOf(name) == media.Video {
		d.Duration = time.Duration(5+file*37%90) * time.Second
	}
	return &d
}

// fits does not look at the text of a filter.
func (r photoRun) fits(f app.PhotoFilter) bool {
	return (f.Month == "" || f.Month == r.Month) && (f.Tape == "" || f.Tape == cmp.Or(r.Tape, app.NoTape))
}

// photos calls yield for every photo that fits a filter except for the first ones, until it
// returns false.
func (a *App) photos(id string, filter app.PhotoFilter, skip int64, yield func(photoRun, found) bool) error {
	runs, err := a.photoRuns(id)
	if err != nil {
		return err
	}
	words := strings.Fields(strings.ToLower(filter.Text))
	for _, r := range runs {
		if !r.fits(filter) {
			continue
		}
		if len(words) == 0 && skip >= r.Files { // nobody needs the names
			skip -= r.Files
			continue
		}
		for _, f := range r.files() {
			name := strings.ToLower(f.path)
			if slices.ContainsFunc(words, func(word string) bool { return !strings.Contains(name, word) }) {
				continue
			}
			if skip > 0 {
				skip--
			} else if !yield(r, f) {
				return nil
			}
		}
	}
	return nil
}

// PhotoMonths returns how many photos there are in each month, the newest first, always
// on one page.
func (a *App) PhotoMonths(_ context.Context, id string, filter app.PhotoFilter, _ string) (paging.Page[app.PhotoMonth], error) {
	months, err := a.photoMonths(id, filter)
	return paging.Page[app.PhotoMonth]{Items: months}, err
}

func (a *App) photoMonths(id string, filter app.PhotoFilter) (months []app.PhotoMonth, err error) {
	if strings.TrimSpace(filter.Text) == "" {
		runs, err := a.photoRuns(id)
		for _, r := range runs {
			if r.fits(filter) {
				months = append(months, r.PhotoMonth)
			}
		}
		return months, err
	}
	err = a.photos(id, filter, 0, func(r photoRun, f found) bool {
		if n := len(months); n == 0 || months[n-1].Month != r.Month || months[n-1].Tape != r.Tape {
			months = append(months, app.PhotoMonth{Month: r.Month, Tape: r.Tape, Previews: r.Previews, PreviewsTape: r.PreviewsTape, Version: r.Version})
		}
		last := &months[len(months)-1]
		last.Files++
		last.Bytes += f.leaf.all().bytes
		return true
	})
	return months, err
}

// afterPhoto says how many photos of the list were on the pages before.
type afterPhoto struct {
	N int64 `json:"n"`
}

// Photos returns the photos that fit a filter, the newest first.
func (a *App) Photos(_ context.Context, id string, filter app.PhotoFilter, page paging.Request) (paging.Page[app.Photo], error) {
	after := afterPhoto{}
	if err := page.After(&after); err != nil {
		return paging.Page[app.Photo]{}, err
	}
	var photos []app.Photo
	err := a.photos(id, filter, max(after.N, 0), func(r photoRun, f found) bool {
		photos = append(photos, a.photo(r, f))
		return len(photos) <= page.Limit
	})
	return paging.Cut(photos, page.Limit, func(app.Photo) any { return afterPhoto{after.N + int64(page.Limit)} }), err
}

// selectPhotos adds an entry for whole months. Every volume has its first copy at home.
func (a *App) selectPhotos(one *collection.SelectedPhotos, result *collection.Selected) {
	runs, err := a.photoRuns(one.Collection)
	if err != nil {
		result.Unknown++
		return
	}
	entry := collection.SelectedEntry{Photos: one, Collection: one.Collection}
	for _, r := range runs {
		if r.Tape == "" || one.Tape != "" && one.Tape != r.Tape || r.Month < one.FirstMonth || one.LastMonth != "" && r.Month > one.LastMonth {
			continue
		}
		in := func(id int64) (found, bool) {
			f, err := a.byNumber(id-1, false)
			return f, err == nil && r.has(f)
		}
		sum := catalog.Amount{Files: r.Files, Bytes: r.Bytes}
		for _, id := range one.Except {
			if f, ok := in(id); ok {
				sum = catalog.Amount{Files: sum.Files - 1, Bytes: sum.Bytes - f.leaf.all().bytes}
			}
		}
		for i, e := range result.Entries {
			if e.File != nil && !slices.Contains(one.Except, e.File.ID) {
				_, ok := in(e.File.ID)
				result.Entries[i].InPhotos = e.InPhotos || ok
			}
		}
		entry.Add(sum)
		if i := slices.IndexFunc(entry.Tapes, func(on collection.OnTapes) bool { return on.Tape.ID == r.Tape }); i >= 0 {
			entry.Tapes[i].Add(sum)
		} else {
			entry.Tapes = append(entry.Tapes, collection.OnTapes{Tape: *a.home.tape(r.Tape), Amount: sum})
		}
	}
	result.Entries = append(result.Entries, entry)
}

// Preview returns one of a few pictures. They are drawn here, so nobody else has a right
// to them, and nobody is on them.
func (a *App) Preview(_ context.Context, file int64, _ int) (app.PreviewImage, error) {
	missing := fault.New(fault.NotFound, "There is no file with the number %d.", file)
	f, err := a.byNumber(file-1, false)
	if err != nil || a.home.collection(f.collection).Kind != collection.Photos {
		return app.PreviewImage{}, missing
	}
	runs, err := a.photoRuns(f.collection)
	if err != nil {
		return app.PreviewImage{}, err
	}
	for _, r := range runs {
		if !r.has(f) {
			continue
		}
		switch a.photo(r, f).Preview {
		case app.PreviewOnTape:
			return app.PreviewImage{}, fault.New(fault.NotFound, "This preview is only on %s.", r.Tape)
		case app.PreviewNone:
			return app.PreviewImage{}, fault.New(fault.NotFound, "There is no preview of this file yet.")
		}
		all := pictures()
		return app.PreviewImage{Tag: "demo", Content: all[(file*2654435761>>12)%int64(len(all))]}, nil
	}
	return app.PreviewImage{}, missing
}

// Thumbnails returns the previews of those of some files that are photos.
func (a *App) Thumbnails(_ context.Context, files []int64) (map[int64]app.Thumbnail, error) {
	all := map[int64]app.Thumbnail{}
	runs := map[string][]photoRun{}
	for _, id := range files {
		f, err := a.byNumber(id-1, false)
		if err != nil || a.home.collection(f.collection).Kind != collection.Photos {
			continue
		}
		if runs[f.collection] == nil {
			if runs[f.collection], err = a.photoRuns(f.collection); err != nil {
				return nil, err
			}
		}
		for _, r := range runs[f.collection] {
			if r.has(f) {
				if p := a.photo(r, f); p.Preview == app.PreviewLocal {
					all[id] = app.Thumbnail{Pixels: p.Pixels, Tag: p.Tag}
				}
			}
		}
	}
	return all, nil
}

// has says whether a file is in one of the folders of a run.
func (r photoRun) has(f found) bool {
	return slices.ContainsFunc(r.folders, func(folder found) bool { return folder.path == path.Dir(f.path) })
}

// pictures are landscapes of two hills and a sun, or the moon, in a few colours.
var pictures = sync.OnceValue(func() [][]byte {
	type scene struct{ sky, low, far, near color.RGBA }
	scenes := []scene{
		{rgb(74, 122, 170), rgb(196, 178, 160), rgb(88, 110, 124), rgb(44, 62, 70)},
		{rgb(38, 48, 92), rgb(190, 110, 96), rgb(74, 58, 92), rgb(30, 28, 48)},
		{rgb(110, 160, 188), rgb(214, 220, 206), rgb(110, 144, 96), rgb(58, 92, 52)},
		{rgb(214, 148, 84), rgb(236, 206, 140), rgb(150, 92, 60), rgb(84, 50, 42)},
		{rgb(126, 136, 150), rgb(206, 210, 214), rgb(150, 160, 170), rgb(90, 100, 112)},
		{rgb(52, 108, 120), rgb(150, 196, 180), rgb(52, 96, 92), rgb(26, 54, 58)},
		{rgb(146, 84, 110), rgb(232, 172, 142), rgb(112, 66, 92), rgb(56, 36, 58)},
		{rgb(24, 30, 56), rgb(60, 78, 120), rgb(34, 44, 74), rgb(16, 20, 34)},
		{rgb(160, 176, 120), rgb(226, 220, 160), rgb(126, 134, 70), rgb(74, 80, 40)},
	}
	var all [][]byte
	for i, s := range scenes {
		width, height := 160, 107
		if i%4 == 3 { // held upright
			width, height = height, width
		}
		picture := image.NewRGBA(image.Rect(0, 0, width, height))
		n := float64(i)
		for x := range width {
			at := float64(x) / float64(width)
			far := .55 + .12*math.Sin(at*5+n) + .04*math.Sin(at*13+2*n)
			near := .78 + .09*math.Sin(at*4+2.3*n)
			for y := range height {
				down := float64(y) / float64(height)
				c := mix(s.sky, s.low, down/.7)
				if math.Hypot(float64(x)-float64(width)*(.2+.07*n), float64(y)-float64(height)*.3) < 9 {
					c = mix(c, rgb(255, 246, 220), .85)
				}
				if down > far {
					c = s.far
				}
				if down > near {
					c = mix(s.near, rgb(0, 0, 0), (down-near)*.8)
				}
				picture.SetRGBA(x, y, c)
			}
		}
		var file bytes.Buffer
		if err := jpeg.Encode(&file, picture, &jpeg.Options{Quality: 70}); err != nil {
			panic(err) // a buffer takes everything
		}
		all = append(all, file.Bytes())
	}
	return all
})

func rgb(r, g, b uint8) color.RGBA { return color.RGBA{r, g, b, 255} }

// mix returns a colour between two others.
func mix(a, b color.RGBA, share float64) color.RGBA {
	share = max(0, min(1, share))
	of := func(a, b uint8) uint8 { return uint8(float64(a) + (float64(b)-float64(a))*share) }
	return rgb(of(a.R, b.R), of(a.G, b.G), of(a.B, b.B))
}

// LoadPreviews is an action.
func (a *App) LoadPreviews(context.Context, string, string) (*job.Job, error) { return nil, Refused() }

// PreviewsToDelete has the previews of Previews. Those of photos that no tape has stay.
func (a *App) PreviewsToDelete(ctx context.Context, id string) (d app.PreviewsToDelete, err error) {
	c, err := a.Collection(ctx, id)
	if err != nil {
		return d, err
	}
	if c.Kind != collection.Photos {
		return d, fault.New(fault.NotFound, "%s is not a collection of photos.", c.Name)
	}
	d.Collection = c.Name
	uses, err := a.Previews(ctx)
	for _, u := range uses.Usage {
		if s := c.Statistics; u.Collection == id && u.Bytes > 0 && s.Files > 0 {
			d.StayFiles, d.StayBytes = s.WaitingFiles, u.Bytes*s.WaitingFiles/s.Files
			d.Files, d.Bytes = s.Files-d.StayFiles, u.Bytes-d.StayBytes
		}
	}
	return d, err
}

// DeletePreviews is an action.
func (a *App) DeletePreviews(context.Context, string) error { return Refused() }
