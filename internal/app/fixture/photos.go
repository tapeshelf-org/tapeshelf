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
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
)

// photoRun are photos of one month in the same folder and on the same tape. A month can
// have several runs.
type photoRun struct {
	app.PhotoMonth
	folder string
	name   string // with a verb for the number, or "" for photos and videos of a camera
	number int64  // the number of the first file in its name
	id     int64  // of the first file
	gone   int64  // how many at the end are not on the NAS any more
	before int64  // how many newer ones there are of the same month and tape
	all    int64  // how many there are of them in all
}

// mockupMonths are the months that the mockup shows, with their files on T003. 2010 to
// 2015 are one line there.
var mockupMonths = map[string]int64{"2019-12": 412, "2016-07": 1207}

const mockupUntil2015 = 14_880

// photoMonths divides the files of a tape among its months, the newest first. The sum is
// always what the household says.
func photoMonths(tape string, all contents, from, to time.Time) []photoRun {
	var runs []photoRun
	for month := to; !month.Before(from); month = month.AddDate(0, -1, 0) {
		runs = append(runs, photoRun{
			PhotoMonth: app.PhotoMonth{Month: month.Format("2006-01"), Tape: tape, Previews: app.PreviewLocal},
			folder:     "/storage/photos/" + month.Format("2006/01"),
		})
	}
	share := func(files int64, some func(month string) bool) {
		weights, done := int64(0), int64(0)
		// More in summer, and no two months alike.
		weight := func(r photoRun) int64 {
			var year, month int64
			fmt.Sscanf(r.Month, "%d-%d", &year, &month)
			return 40 + 12*(6-max(month-7, 7-month)) + (year*7+month*13)%31
		}
		for _, r := range runs {
			if some(r.Month) {
				weights += weight(r)
			}
		}
		sum := int64(0)
		for i, r := range runs {
			if some(r.Month) {
				sum += weight(r)
				runs[i].Files = files*sum/weights - done
				done += runs[i].Files
			}
		}
	}
	if tape == "" || from.Year() > 2010 {
		share(all.files, func(string) bool { return true })
	} else {
		rest := all.files - mockupUntil2015
		for i, r := range runs {
			runs[i].Files = mockupMonths[r.Month]
			rest -= runs[i].Files
		}
		share(mockupUntil2015, func(month string) bool { return month < "2016" })
		share(rest, func(month string) bool { return month >= "2016" && mockupMonths[month] == 0 })
	}
	files, before := int64(0), int64(0)
	for i := range runs {
		files += runs[i].Files
		runs[i].Bytes = part(all.bytes, files, all.files) - before
		before += runs[i].Bytes
	}
	return runs
}

// part is whole*n/of without an overflow.
func part(whole, n, of int64) int64 {
	if of == 0 {
		return 0
	}
	return whole/of*n + whole%of*n/of
}

// photoRuns returns everything in a collection of photos, the newest first. What waits is
// what the page What changed says.
func (h *household) photoRuns(id string) ([]photoRun, error) {
	i := slices.IndexFunc(h.collections, func(c collected) bool { return c.ID == id })
	if i < 0 {
		return nil, noCollection(id)
	}
	c := h.collections[i]
	if c.Kind != collection.Photos {
		return nil, fault.New(fault.NotFound, "%s is not a collection of photos.", c.Name)
	}
	month := func(year int, m time.Month) time.Time { return time.Date(year, m, 1, 0, 0, 0, 0, time.UTC) }
	var runs []photoRun
	for _, t := range h.tapes {
		if t.Collection == id && t.Copy == 1 {
			from, to := month(2010, time.January), month(2021, time.December)
			if t.Volume > 1 {
				from, to = month(2022, time.January), month(2026, time.September)
			}
			all := h.contents[t.ID]
			all.bytes = t.Usage.Used()
			runs = append(runs, photoMonths(t.ID, all, from, to)...)
		}
	}
	if len(runs) == 0 {
		runs = photoMonths("", c.waiting, month(2010, time.January), month(2026, time.November))
		for i := range runs {
			runs[i].Previews = app.PreviewNone // it is the first evening
		}
	} else {
		for _, r := range h.changed() {
			if r.collection != id || r.kind != catalog.NewOrChanged {
				continue
			}
			runs = append(runs, photoRun{folder: r.folder, name: r.name, number: r.first, PhotoMonth: app.PhotoMonth{
				Month:    strings.ReplaceAll(strings.TrimPrefix(r.folder, "/storage/photos/"), "/", "-"),
				Files:    r.files,
				Bytes:    r.files * r.size,
				Previews: app.PreviewLocal,
			}})
		}
	}
	// What is not on tape comes first in a month that has both.
	slices.SortStableFunc(runs, func(a, b photoRun) int {
		return cmp.Or(cmp.Compare(b.Month, a.Month), cmp.Compare(a.Tape, b.Tape))
	})
	next := int64(100_000)
	for i := range runs {
		for j, other := range runs {
			if runs[i].sameMonth(other.PhotoMonth) {
				runs[i].all += other.Files
				if j < i {
					runs[i].before += other.Files
				}
			}
		}
		runs[i].id = next
		next += runs[i].Files
		if runs[i].Month == "2016-07" && runs[i].Tape != "" {
			runs[i].gone = c.gone
		}
		if runs[i].Tape != "" && runs[i].Month < firstPreview(c.Settings.Photos.KeepLocal) {
			runs[i].Previews = app.PreviewOnTape
		}
	}
	return runs, nil
}

func (r photoRun) sameMonth(m app.PhotoMonth) bool { return r.Month == m.Month && r.Tape == m.Tape }

// firstPreview is the first month whose previews stay here. The years are whole ones.
func firstPreview(keep string) string {
	years, ok := map[string]int{"10y": 10, "5y": 5, "1y": 1, "none": -1}[keep]
	if !ok {
		return ""
	}
	return fmt.Sprintf("%04d-01", Now.Year()-years)
}

// photo returns one file of a run. The first one is the newest.
func (a *App) photo(c *collection.Collection, r photoRun, i int64) app.Photo {
	p := app.Photo{Preview: r.Previews, Pixels: c.Settings.Photos.PreviewPx}
	name := r.name
	switch {
	case name == "":
		// Two cameras in turns, and a video now and then.
		number := 4000 - i // no month has so many
		name = fmt.Sprintf("DSC_%04d.NEF", number)
		if isVideo(i) {
			name = fmt.Sprintf("MOV_%04d.MP4", number)
			p.Duration = time.Duration(5+(i*37+r.Files)%90) * time.Second
		} else if i%40 >= 25 {
			name = fmt.Sprintf("IMG_%04d.JPG", number)
		}
	case strings.Contains(name, "%"):
		name = fmt.Sprintf(name, r.number+i)
	}
	start, _ := time.Parse("2006-01", r.Month)
	span := start.AddDate(0, 1, 0).Sub(start)
	taken := start.Add(time.Duration(float64(span) * (1 - (float64(r.before+i)+.5)/float64(r.all)))).Truncate(time.Second)
	p.TakenAt = &taken

	p.File = collection.File{Path: path.Join(r.folder, name), Collection: c.ID, TapeStatus: catalog.OnTape}
	if r.Tape == "" {
		p.TapeStatus = catalog.Waiting
	}
	p.File.File = catalog.File{ID: r.id + i, NAS: catalog.Present, Version: catalog.Version{N: 1, Size: r.sizeOf(i), ModTime: taken}}
	if i >= r.Files-r.gone {
		p.NAS = catalog.Deleted
	}
	return p
}

func isVideo(i int64) bool { return i%16 == 3 }

// sizeOf is the size of a file. Photos have about 46 MB, or less if there is not so much,
// and the videos have the rest.
func (r photoRun) sizeOf(i int64) int64 {
	videos, before := (r.Files+12)/16, (i+12)/16 // before counts those until i
	if r.name != "" || videos == 0 {
		if i == 0 {
			return r.Bytes - r.Bytes/r.Files*(r.Files-1)
		}
		return r.Bytes / r.Files
	}
	photos := r.Files - videos
	photo := min(r.Bytes/r.Files, 46e6)
	if isVideo(i) {
		rest := r.Bytes - photo*photos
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

// fits does not look at the text of a filter.
func (r photoRun) fits(f app.PhotoFilter) bool {
	return (f.Month == "" || f.Month == r.Month) && (f.Tape == "" || f.Tape == cmp.Or(r.Tape, app.NoTape))
}

// photos calls yield for every photo that fits a filter, until it returns false.
func (a *App) photos(id string, filter app.PhotoFilter, yield func(r photoRun, p app.Photo) bool) error {
	runs, err := a.home.photoRuns(id)
	if err != nil {
		return err
	}
	c := &a.home.collection(id).Collection
	words := strings.Fields(strings.ToLower(filter.Text))
	for _, r := range runs {
		if !r.fits(filter) {
			continue
		}
		for i := range r.Files {
			p := a.photo(c, r, i)
			name := strings.ToLower(p.Path)
			if slices.ContainsFunc(words, func(word string) bool { return !strings.Contains(name, word) }) {
				continue
			}
			if !yield(r, p) {
				return nil
			}
		}
	}
	return nil
}

// PhotoMonths returns how many photos there are in each month, the newest first.
func (a *App) PhotoMonths(_ context.Context, id string, filter app.PhotoFilter) ([]app.PhotoMonth, error) {
	var months []app.PhotoMonth
	add := func(r photoRun, files, bytes int64) {
		if n := len(months); n == 0 || !r.sameMonth(months[n-1]) {
			months = append(months, app.PhotoMonth{Month: r.Month, Tape: r.Tape, Previews: r.Previews})
		}
		last := &months[len(months)-1]
		last.Files += files
		last.Bytes += bytes
	}
	if strings.TrimSpace(filter.Text) == "" { // nobody needs the names
		runs, err := a.home.photoRuns(id)
		for _, r := range runs {
			if r.fits(filter) {
				add(r, r.Files, r.Bytes)
			}
		}
		return months, err
	}
	err := a.photos(id, filter, func(r photoRun, p app.Photo) bool {
		add(r, 1, p.Size)
		return true
	})
	return months, err
}

// afterPhoto is the last photo of a page. Their numbers are in the order of the list.
type afterPhoto struct {
	ID int64 `json:"id"`
}

// Photos returns the photos that fit a filter, the newest first.
func (a *App) Photos(_ context.Context, id string, filter app.PhotoFilter, page paging.Request) (paging.Page[app.Photo], error) {
	after := afterPhoto{}
	if err := page.After(&after); err != nil {
		return paging.Page[app.Photo]{}, err
	}
	var photos []app.Photo
	err := a.photos(id, filter, func(_ photoRun, p app.Photo) bool {
		if p.ID > after.ID {
			photos = append(photos, p)
		}
		return len(photos) <= page.Limit
	})
	return paging.Cut(photos, page.Limit, func(p app.Photo) any { return afterPhoto{p.ID} }), err
}

// Preview returns one of a few pictures. They are drawn here, so nobody else has a right
// to them, and nobody is on them.
func (a *App) Preview(_ context.Context, file int64, _ int) (app.PreviewImage, error) {
	for _, c := range a.home.collections {
		if c.Kind != collection.Photos {
			continue
		}
		runs, err := a.home.photoRuns(c.ID)
		if err != nil {
			return app.PreviewImage{}, err
		}
		for _, r := range runs {
			if file < r.id || file >= r.id+r.Files {
				continue
			}
			switch r.Previews {
			case app.PreviewOnTape:
				return app.PreviewImage{}, fault.New(fault.NotFound, "This preview is only on %s.", r.Tape)
			case app.PreviewNone:
				return app.PreviewImage{}, fault.New(fault.NotFound, "There is no preview of this file yet.")
			}
			all := pictures()
			return app.PreviewImage{Type: "image/jpeg", Content: all[(file*2654435761>>12)%int64(len(all))]}, nil
		}
	}
	return app.PreviewImage{}, fault.New(fault.NotFound, "There is no file with the number %d.", file)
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
