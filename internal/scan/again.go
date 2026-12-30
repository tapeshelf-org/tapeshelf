package scan

import (
	"context"
	"maps"

	"github.com/tapeshelf-org/tapeshelf/internal/storage"
)

// A server that starts again, or a disk that wakes up, can miss the minute in which a scan asks.
// So a scan tries each place that did not answer once more before it ends. If the place answers
// then, the scan forgets what it had of it and begins there from nothing.
//
// Such a place has just shown that it is not reliable, and a server that has just started may not
// have all of its disks. So nothing counts as deleted there in this scan, whatever is missing; see
// decide. If it stops answering again, that is as it was the first time.

// again tries the places once more that did not answer. It returns those that answer now, ready
// for look.
func (r *run) again(ctx context.Context) ([]*place, error) {
	silent := false
	for _, p := range r.places {
		silent = silent || p.dead || p.silent
	}
	if !silent {
		return nil, nil
	}
	now, err := r.Files.Places(ctx)
	if err != nil {
		return nil, err
	}
	tries := map[string]*place{}
	var all []*place
	for _, p := range r.places {
		if !p.dead && !p.silent {
			continue
		}
		if at, ok := r.sameMount(p, now); ok {
			tries[p.Path] = newPlace(at, r.started)
			all = append(all, tries[p.Path])
		}
	}
	r.update(func(s *Status) { s.State, s.Again = Walking, true })
	err = eachDisk(ctx, all, func(ctx context.Context, places []*place) error {
		defer r.leave(places[0].Disk)
		for _, p := range places {
			r.enter(p.Disk, p.Path)
			_, err := r.Files.ReadFolder(ctx, p.Place, p.Path)
			if ctx.Err() != nil {
				return context.Cause(ctx)
			}
			p.read = storage.Why(err) == storage.NoTrouble
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	before, err := r.Catalog.ScannedMounts(ctx)
	if err != nil {
		return nil, err
	}
	var back []*place
	for _, p := range r.places {
		try := tries[p.Path]
		if try == nil || !try.read {
			continue // what the first try has said stays true
		}
		r.Log.InfoContext(ctx, "a place answers again, so the scan begins there once more", "path", r.absolute(p.Path))
		r.reset(p, try.Place)
		if err := r.accept(ctx, p, before[p.Path], false); err != nil {
			return nil, err
		}
		if !p.skip {
			back = append(back, p)
		}
	}
	r.update(func(s *Status) { s.Again = len(back) > 0 })
	return back, nil
}

// sameMount returns what is mounted at a place now, if it is the same as when the scan began. It
// can have been mounted anew. Something that is mounted inside since then hides files.
func (r *run) sameMount(p *place, now []storage.Place) (at storage.Place, ok bool) {
	for _, n := range now {
		if !r.isPlace(n.Path) && r.placeOf(n.Path) == p {
			return at, false
		}
		if n.Path == p.Path && n.Identity == p.Identity {
			at, ok = n, true
		}
	}
	return at, ok
}

// reset forgets what the scan has found out about a place. What it has recorded in the catalog
// stays, and is known when the files are seen again.
func (r *run) reset(p *place, at storage.Place) {
	r.update(func(s *Status) {
		s.Found.Files -= p.found.Files
		s.Found.Bytes -= p.found.Bytes
	})
	maps.DeleteFunc(r.regions, func(_ regionKey, region *region) bool { return region.place == p })
	maps.DeleteFunc(r.visited, func(source string, _ bool) bool { return r.placeOf(source) == p })
	maps.DeleteFunc(r.replaced, func(path string, _ bool) bool { return r.placeOf(path) == p })
	maps.DeleteFunc(r.notRead, func(folder string, _ storage.Trouble) bool { return r.placeOf(folder) == p })
	*p = place{Place: at, again: true, tally: newTally(r.started)}
}
