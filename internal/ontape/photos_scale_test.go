//go:build scale

package ontape

import (
	"context"
	"crypto/sha256"
	"fmt"
	"math/rand/v2"
	"runtime"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
)

// counted makes a preview of each content when it is asked for.
type counted struct{ picture func(catalog.SHA256) []byte }

func (c counted) Of(context.Context, string) (CollectionPreviews, error) { return c, nil }

func (c counted) Known(_ context.Context, hashes []catalog.SHA256) (map[catalog.SHA256]Preview, error) {
	known := map[catalog.SHA256]Preview{}
	for _, h := range hashes {
		known[h] = Preview{Bytes: int64(len(c.picture(h)))}
	}
	return known, nil
}

func (c counted) JPEG(_ context.Context, h catalog.SHA256) ([]byte, error) { return c.picture(h), nil }

// manyPhotos writes the page for so many photos on an empty tape. They are from 25 years.
func manyPhotos(t *testing.T, n int, size int64, picture func(catalog.SHA256) []byte) (*written, Info) {
	a := newAlbum(t)
	before := capacity
	capacity = size
	defer func() { capacity = before }()
	a.writer.Photos.Previews = counted{picture}
	w := a.newTape()
	info, err := w.describe(t.Context(), w.volume)
	a.ok(err)
	p, err := a.writer.newPhotos(t.Context(), w.volume, w.made, Collection{ID: "games", Name: "Photos", Kind: "photos"})
	a.ok(err)
	defer p.close()
	r := rand.New(rand.NewPCG(1, 2))
	first := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range n {
		at := first.Add(time.Duration(i) * (25 * 365 * 24 * time.Hour / time.Duration(n)))
		one := photo{
			path: fmt.Sprintf("photos/%s/Trip number %d/IMG_%06d.JPG", at.Format("2006/01"), i/400, i), sha256: sha256.Sum256(fmt.Append(nil, i)),
			size: 2e6 + r.Int64N(6e6), taken: at.Unix(), kind: Whole,
		}
		if i%50 == 0 {
			one.seconds = 1 + r.Int64N(300)
		}
		one.file = one.path
		if p.batch = append(p.batch, one); len(p.batch) == 500 {
			a.ok(p.flush(t.Context()))
		}
	}
	info, err = p.write(t.Context(), info, &facts{})
	a.ok(err)
	a.ok(w.volume.Sync())
	return w, info
}

// A tape with hundreds of thousands of photos gets its page without much memory, and the
// page stays small.
func TestTheMostPhotosOfATape(t *testing.T) {
	const photos = 300_000
	small := make([]byte, 300)
	var most, start uint64
	var stats runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&stats)
	start = stats.HeapAlloc
	n := 0
	began := time.Now()
	w, info := manyPhotos(t, photos, 2e9, func(h catalog.SHA256) []byte {
		if n++; n%20_000 == 0 {
			runtime.GC()
			runtime.ReadMemStats(&stats)
			most = max(most, stats.HeapAlloc-start)
		}
		return small
	})
	if info.Photos == nil || info.Photos.Files != photos || info.Photos.Previews != photos {
		t.Fatalf("photos = %+v", info.Photos)
	}
	lists, index := int64(0), int64(0)
	for _, f := range info.Files {
		if ok := photosName.MatchString(f.Name); ok && f.Name[:12] == "photos/list-" || f.Name == previewsFile {
			lists += f.Size
		}
		if f.Name == pageFile {
			index = f.Size
		}
	}
	t.Logf("%d photos took %s and %d MB of memory. The lists have %d bytes for each, and index.html has %d bytes.",
		photos, time.Since(began).Round(time.Second), most/1e6, lists/photos, index)
	if most > 150e6 || lists/photos > photoLineLimit || index > 1e6 {
		t.Error("that is too much")
	}
	if err := w.volume.Unmount(); err != nil {
		t.Error(err)
	}
}

// photoLineLimit is photoLine of the package plan.
const photoLineLimit = 200
