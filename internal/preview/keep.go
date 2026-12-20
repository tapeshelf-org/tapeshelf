package preview

import (
	"context"
	"math"
	"slices"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen/previews"
)

// This file decides which previews stay here. One goes only if a tape has it in a zip file
// that was read back, and if nobody doubts that tape. So whatever goes here can be loaded
// back, also if the NAS does not have the photo any more.

// loadedStays is how long a preview stays that was loaded from a tape, also if the collection
// does not keep it. Otherwise the next scan would delete what somebody has just fetched a
// tape for.
const loadedStays = 30 * 24 * time.Hour

// yearsKept are the whole years before this one whose photos keep their previews, by the
// setting. "all" and "none" are not there.
var yearsKept = map[string]int{"10y": 10, "5y": 5, "1y": 1}

// keeps says whether a collection keeps the preview of a photo that was taken at a time, on
// a clock there. Nobody knows when a photo without details was taken, so it stays unless none
// do.
func keeps(setting string, details catalog.PhotoDetails, known bool, now time.Time) bool {
	years, some := yearsKept[setting]
	if !some {
		return setting != "none"
	}
	return !known || details.Taken.Year() >= now.Year()-years
}

// onTape is what the tapes have of a preview.
type onTape struct {
	// found means that a tape has it that is not lost. At the last time it can have been
	// damaged there.
	found bool
	// good means that it was right there, so nobody makes it again.
	good bool
	// safe means that nobody doubts that tape, so it can go here.
	safe bool
	// volumes are the UUIDs of the tapes that have it, at the beginning those where it was right.
	volumes []string
}

// tapesThatCount returns the tapes that are not lost, destroyed or replaced, by their volumes.
func (s *Service) tapesThatCount(ctx context.Context) (map[string]library.Tape, error) {
	all, err := s.Tapes(ctx)
	if err != nil {
		return nil, err
	}
	tapes := map[string]library.Tape{}
	for _, t := range all {
		if t.Condition == library.OK && t.UUID != "" {
			tapes[t.UUID] = t
		}
	}
	return tapes, nil
}

// onTapes returns what the tapes have of some previews of a collection.
func (s *Service) onTapes(ctx context.Context, collection int64, hashes [][]byte) (map[catalog.SHA256]onTape, error) {
	if len(hashes) == 0 {
		return nil, nil
	}
	rows, err := s.Previews.Read().ListPreviewsOnTapes(ctx, previews.ListPreviewsOnTapesParams{Collection: collection, Hashes: hashes})
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	tapes, err := s.tapesThatCount(ctx)
	if err != nil {
		return nil, err
	}
	found := make(map[catalog.SHA256]onTape, len(rows))
	for _, r := range rows {
		t, ok := tapes[r.Uuid]
		if !ok {
			continue
		}
		one := found[catalog.SHA256(r.Sha256)]
		one.found = true
		one.good = one.good || r.Good == 1
		one.safe = one.safe || r.Good == 1 && !t.Suspect
		if r.Good == 1 {
			one.volumes = slices.Insert(one.volumes, 0, r.Uuid)
		} else {
			one.volumes = append(one.volumes, r.Uuid)
		}
		found[catalog.SHA256(r.Sha256)] = one
	}
	return found, nil
}

// tidy deletes what nobody needs here any more, and gives the room back. It returns
// errInterrupted when somebody else needs the disk.
func (s *Service) tidy(ctx context.Context) error {
	if err := s.sweep(ctx); err != nil {
		return err
	}
	collections, err := s.collections(ctx)
	if err != nil {
		return err
	}
	for _, c := range collections {
		if c.KeepLocal == "all" {
			continue
		}
		// The settings can change meanwhile, so each page asks for them again.
		which := func(ctx context.Context, hashes []catalog.SHA256) ([]catalog.SHA256, error) {
			if err := s.mayGoOn(ctx); err != nil {
				return nil, err
			}
			now, err := s.collections(ctx)
			if err != nil {
				return nil, err
			}
			i := slices.IndexFunc(now, func(one collection.PhotoCollection) bool { return one.ID == c.ID })
			if i < 0 || now[i].KeepLocal == "all" {
				return nil, nil
			}
			return s.unwanted(ctx, now[i], hashes)
		}
		if err := s.drop(ctx, c.ID, time.Now().Add(-loadedStays).Unix(), which); err != nil {
			return err
		}
	}
	for done := false; !done; {
		if err := s.mayGoOn(ctx); err != nil {
			return err
		}
		if done, err = s.Previews.Clean(ctx); err != nil {
			return err
		}
	}
	return nil
}

// mayGoOn returns errInterrupted if somebody else needs the disk.
func (s *Service) mayGoOn(ctx context.Context) error {
	free, _, err := s.free(ctx)
	if err == nil && !free {
		return errInterrupted
	}
	return err
}

// unwanted returns those of some contents whose preview a collection does not keep.
func (s *Service) unwanted(ctx context.Context, c collection.PhotoCollection, hashes []catalog.SHA256) ([]catalog.SHA256, error) {
	details, err := s.Catalog.PhotoDetailsByHash(ctx, c.ID, hashes)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	return slices.DeleteFunc(hashes, func(hash catalog.SHA256) bool {
		d, known := details[hash]
		return keeps(c.KeepLocal, d, known, now)
	}), nil
}

// Delete deletes the previews of a collection that a tape has. The others stay: they would
// only be made again, or nobody could. It takes about a second for each 100,000, because the
// room comes back later, in the background. It returns how many it has deleted.
func (s *Service) Delete(ctx context.Context, collection int64) (deleted int64, err error) {
	defer s.Wake()
	err = s.drop(ctx, collection, math.MaxInt64, func(_ context.Context, hashes []catalog.SHA256) ([]catalog.SHA256, error) {
		deleted += int64(len(hashes))
		return hashes, nil
	})
	return deleted, err
}

// Deletable says what Delete would do now.
type Deletable struct {
	Files, Bytes         int64 // that go, because they are safe on a tape
	StayFiles, StayBytes int64 // the others here
}

// Deletable counts the previews of a collection by the rule of Delete.
func (s *Service) Deletable(ctx context.Context, collection int64) (Deletable, error) {
	tapes, err := s.tapesThatCount(ctx)
	if err != nil {
		return Deletable{}, err
	}
	var volumes []string
	for volume, t := range tapes {
		if !t.Suspect {
			volumes = append(volumes, volume)
		}
	}
	n, err := s.Previews.Read().CountPreviewsToDelete(ctx, previews.CountPreviewsToDeleteParams{Collection: collection, Volumes: volumes})
	return Deletable{Files: n.SafeFiles, Bytes: n.SafeBytes, StayFiles: n.Files - n.SafeFiles, StayBytes: n.Bytes - n.SafeBytes}, err
}

// drop deletes pictures of a collection that are safe on a tape. which chooses some of them.
// Those that were loaded after a time stay. It writes page by page, so that others can
// write in between.
func (s *Service) drop(ctx context.Context, collection, loadedUntil int64, which func(context.Context, []catalog.SHA256) ([]catalog.SHA256, error)) error {
	changed := false
	defer func() {
		if changed {
			s.Bus.Publish(events.PreviewsProgress{})
		}
	}()
	for after, more := []byte{}, true; more; {
		rows, err := s.Previews.Read().ListPreviewsOnTapesToo(ctx, previews.ListPreviewsOnTapesTooParams{
			After: after, Collection: collection, LoadedUntil: loadedUntil, Count: pageSize,
		})
		if err != nil || len(rows) == 0 {
			return err
		}
		more = len(rows) == pageSize
		after = rows[len(rows)-1]
		safe, err := s.safe(ctx, collection, rows)
		if err != nil {
			return err
		}
		chosen, err := which(ctx, safe)
		if err != nil {
			return err
		}
		if len(chosen) == 0 {
			continue
		}
		changed = true
		if err := s.Previews.WriteTx(ctx, func(q *previews.Queries) error {
			for _, hash := range chosen {
				if err := q.DropPreviewImage(ctx, previews.DropPreviewImageParams{Sha256: hash[:], CollectionID: collection}); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

// safe returns those of some contents that are on a tape that nobody doubts.
func (s *Service) safe(ctx context.Context, collection int64, rows [][]byte) ([]catalog.SHA256, error) {
	found, err := s.onTapes(ctx, collection, rows)
	if err != nil {
		return nil, err
	}
	var list []catalog.SHA256
	for _, hash := range rows {
		if found[catalog.SHA256(hash)].safe {
			list = append(list, catalog.SHA256(hash))
		}
	}
	return list, nil
}
