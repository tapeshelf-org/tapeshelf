package preview

import (
	"context"
	"errors"
	"slices"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen/previews"
)

// This file is for the jobs that write the previews to a tape.

// Of returns the previews of a collection by its id. It implements ontape.Previews.
func (s *Service) Of(ctx context.Context, slug string) (ontape.CollectionPreviews, error) {
	row, err := s.Row(ctx, slug)
	if err != nil {
		return nil, err
	}
	return forTape{s, row}, nil
}

type forTape struct {
	service    *Service
	collection int64
}

// Known implements ontape.CollectionPreviews.
func (p forTape) Known(ctx context.Context, contents []catalog.SHA256) (map[catalog.SHA256]ontape.Preview, error) {
	result := make(map[catalog.SHA256]ontape.Preview, len(contents))
	for part := range slices.Chunk(contents, pageSize) {
		hashes := make([][]byte, len(part))
		for i := range part {
			hashes[i] = part[i][:]
		}
		rows, err := p.service.Previews.Read().ListPreviews(ctx, previews.ListPreviewsParams{CollectionID: p.collection, Hashes: hashes})
		if err != nil {
			return nil, err
		}
		// As in Service.Known, what is there comes before what went wrong.
		for _, r := range rows {
			if r.Failure != nil {
				result[catalog.SHA256(r.Sha256)] = ontape.Preview{Missing: ontape.Unreadable}
			}
		}
		found, err := p.service.onTapes(ctx, p.collection, notHere(hashes, rows))
		if err != nil {
			return nil, err
		}
		for content := range found {
			result[content] = ontape.Preview{Missing: ontape.Elsewhere}
		}
		for _, r := range rows {
			if r.ImageID != nil {
				result[catalog.SHA256(r.Sha256)] = ontape.Preview{Bytes: r.Bytes}
			}
		}
	}
	return result, nil
}

// JPEG implements ontape.CollectionPreviews.
func (p forTape) JPEG(ctx context.Context, content catalog.SHA256) ([]byte, error) {
	picture, _, err := p.service.Picture(ctx, p.collection, content)
	return picture, err
}

// Missing counts the photos and videos of a collection for which something can still be made.
// It goes through the whole collection.
func (s *Service) Missing(ctx context.Context, slug string) (int64, error) {
	w := &work{Service: s}
	var err error
	if w.collections, err = s.collections(ctx); err != nil {
		return 0, err
	}
	if w.places, err = s.Files.Places(ctx); err != nil {
		return 0, err
	}
	for i, c := range w.collections {
		if c.Slug == slug {
			err := w.planCollection(ctx, i)
			return int64(len(w.todo)), err
		}
	}
	return 0, errors.New("the collection is gone")
}

// hurry is a job that waits for the previews of a collection before it writes a volume.
// It waits anew for each volume, and each time has a hurry of its own.
type hurry struct {
	job        int64
	collection string
	tape       int64 // that of the volume, by its number in the catalog
}

// Hurry makes the previews of a collection before all others, and at once, although a job
// runs: the one that calls this, waits, and leaves the files of the user alone until it has
// called the result. The photos of the volume that it is going to write come first: those of the
// items on its list, and those that the tape has already. Only one job at a time can do that; for
// another one it does nothing.
func (s *Service) Hurry(job int64, collection string, tape int64) (end func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hurry != nil {
		return func() {}
	}
	s.hurry = &hurry{job, collection, tape}
	s.asked++
	s.Wake()
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.hurry = nil
	}
}

// Wake lets the service look again whether there is something to do.
func (s *Service) Wake() {
	select {
	case s.wake <- struct{}{}:
	default: // it is awake soon anyway
	}
}

// hurried returns the job that waits, or nil, and its number in asked.
func (s *Service) hurried() (now *hurry, asked int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hurry, s.asked
}

// answer says that nothing is left to do for a job, as far as that is possible now.
func (s *Service) answer(asked int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.answered, s.left = asked, 0
}

// Left returns about how many photos and videos are left for the job that has called Hurry,
// and whether somebody works on them.
func (s *Service) Left() (left int64, working bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.left, s.answered < s.asked
}
