package fixture

import (
	"cmp"
	"context"
	"embed"
	"fmt"
	"io/fs"
	"math"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/media"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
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
	// madeUntil has the folders in which previews are still missing, with the name of the last
	// file that has one, or "".
	madeUntil map[string]string
}

// isMade says whether the preview of a file in one of the folders is made.
func (r photoRun) isMade(f found) bool {
	last, missing := r.madeUntil[path.Dir(f.path)]
	return !missing || path.Base(f.path) <= last
}

// previewsOfMonth is what app.PhotoMonths says while previews are being made: the newest and
// the oldest photo stand for all of them.
func (r photoRun) previewsOfMonth() app.PreviewState {
	begun := len(r.madeUntil) < len(r.folders)
	for _, last := range r.madeUntil {
		begun = begun || last != ""
	}
	if begun {
		if files := r.files(); r.isMade(files[0]) || r.isMade(files[len(files)-1]) {
			return app.PreviewLocal
		}
	}
	return app.PreviewNone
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
	// The service for previews takes the folders by name and the files in each by name, so the
	// oldest months are the first ones here. TestTheOrderOfThePreviews in internal/preview has
	// that order.
	made := int64(math.MaxInt64)
	if progress, _ := a.PreviewProgress(context.Background()); progress != nil {
		made = progress.Of(id).Done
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
			if month.Tape != "" && month.Month < firstPreview(c.Settings.Photos.KeepLocal) {
				month.Previews, month.PreviewsTape = app.PreviewOnTape, month.Tape
			}
			i, runs = len(runs), append(runs, photoRun{PhotoMonth: month, madeUntil: map[string]string{}})
		}
		runs[i].Files += sum.files
		runs[i].Bytes += sum.bytes
		runs[i].Gone += f.node.gone
		runs[i].folders = append(runs[i].folders, f)
		if made < sum.files {
			runs[i].madeUntil[f.path] = lastMade(f, made)
		}
		made = max(made-sum.files, 0)
	}
	walk(root)
	for i, r := range runs {
		if len(r.madeUntil) > 0 {
			runs[i].Previews = r.previewsOfMonth()
		}
	}
	// What is not on tape comes first in a month that has both.
	slices.SortFunc(runs, func(a, b photoRun) int {
		return cmp.Or(cmp.Compare(b.Month, a.Month), cmp.Compare(a.Tape, b.Tape))
	})
	return runs, nil
}

// lastMade is the name of the last file with a preview in a folder that has only some, or "".
func lastMade(folder found, made int64) string {
	if made == 0 {
		return ""
	}
	var names []string
	for _, f := range folder.list() {
		names = append(names, path.Base(f.path))
	}
	slices.Sort(names)
	return names[made-1]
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
	if len(r.madeUntil) > 0 {
		p.Preview = app.PreviewLocal
	}
	if p.File.Photo == nil || !r.isMade(f) {
		p.Preview = app.PreviewNone // not yet, or it only says how to develop a photo
	}
	if p.Preview == app.PreviewLocal {
		p.Tag = previewTag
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

// Preview returns one of a few photos that fit the month. Their licence lets anybody use
// them, and nobody is on them.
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
		// Its place in the month, because the files of two folders come in the order of time.
		at := slices.IndexFunc(r.files(), func(one found) bool { return one.path == f.path })
		return app.PreviewImage{Tag: previewTag, Content: pictureOf(r.Month, int64(at))}, nil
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

// previewFiles are photos with a free licence, as small as the previews that tapeshelf makes
// of a collection with 160 px. previews/CREDITS.md says where each one comes from. A name
// begins with the season in which the photo fits, or with "any".
//
//go:embed previews/*.jpg
var previewFiles embed.FS

// previewTag is the tag of every picture. It is another one than that of the pictures that
// were drawn here before, which a browser may keep for ever.
const previewTag = "photo"

// pictures has the content of the files by the first word of their names.
var pictures = sync.OnceValue(func() map[string][][]byte {
	names, err := fs.Glob(previewFiles, "previews/*.jpg")
	if err != nil {
		panic(err) // the pattern is valid
	}
	all := map[string][][]byte{}
	for _, name := range names {
		content, err := previewFiles.ReadFile(name)
		if err != nil {
			panic(err) // it is embedded
		}
		season, _, _ := strings.Cut(path.Base(name), "-")
		all[season] = append(all[season], content)
	}
	return all
})

// pictureOf is the picture of the photo at a place in a month such as "2019-12", the newest
// first. Every other one gets a picture of the season, and the others one that fits any
// month, each list in turn, so that no two neighbours look alike. There is no snow in July.
// Each month begins somewhere else in the lists.
func pictureOf(month string, at int64) []byte {
	if m, err := time.Parse("2006-01", month); err == nil {
		at += int64(m.Year()*12+int(m.Month())) * 7
	}
	list := pictures()["any"]
	if at%2 == 0 {
		list = pictures()[seasonOf(month)]
	}
	return list[at/2%int64(len(list))]
}

// seasonOf is the season of a month such as "2019-12", in the north.
func seasonOf(month string) string {
	switch month[len(month)-2:] {
	case "12", "01", "02":
		return "winter"
	case "03", "04", "05":
		return "spring"
	case "06", "07", "08":
		return "summer"
	}
	return "autumn"
}

// LoadPreviews is an action.
func (a *App) LoadPreviews(context.Context, string, string) (*job.Job, error) { return nil, Refused() }

// PreviewsToDelete has the previews of Previews. Those of photos that no tape has stay. While
// they are being made, no tape has any photo.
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
		if uses.Progress != nil && u.Collection == id {
			d.StayFiles, d.StayBytes = uses.Progress.Of(id).Done, u.Bytes
		} else if s := c.Statistics; u.Collection == id && u.Bytes > 0 && s.Files > 0 {
			d.StayFiles, d.StayBytes = s.WaitingFiles, u.Bytes*s.WaitingFiles/s.Files
			d.Files, d.Bytes = s.Files-d.StayFiles, u.Bytes-d.StayBytes
		}
	}
	return d, err
}

// DeletePreviews is an action.
func (a *App) DeletePreviews(context.Context, string) error { return Refused() }
