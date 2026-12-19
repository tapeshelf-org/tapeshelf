package scan

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
)

// run is one scan.
type run struct {
	*Scanner
	id       int64
	started  time.Time
	options  Options
	layout   collection.Layout
	leads    map[string]bool // the folders above those of collections
	places   []*place
	problems problems
	stats    *stats

	mu      sync.Mutex // for everything below, because there is a goroutine for each disk
	regions map[regionKey]*region
	// visited has the folders of collections that were read to the end.
	visited map[string]bool
	// touched are files with the known size and another time.
	touched []int64
}

// place is a mount in a scan. The folders below it that are places too are left to
// them.
type place struct {
	storage.Place
	// skip is true where nothing may be judged: another mount is there, or none.
	skip bool
	// remember is true if the identity is new and the place has the right files.
	remember bool
	// read is true when its own folder was read to the end.
	read bool
	// dead is true when it stopped answering.
	dead bool
}

// region is what a folder of a collection has on one place.
type region struct {
	source  catalog.Source
	place   *place
	files   int64   // that are there now
	missing []int64 // of those that the catalog has as present
	broken  bool    // a part of it could not be read
}

type regionKey struct {
	source int64
	place  string
}

func newRun(s *Scanner, id int64, started time.Time, o Options) *run {
	return &run{
		Scanner: s, id: id, started: started, options: o, leads: map[string]bool{}, regions: map[regionKey]*region{},
		visited: map[string]bool{}, stats: newStats(started),
	}
}

// do carries out the scan. It says whether the folders of the collections have
// changed meanwhile.
func (r *run) do(ctx context.Context) (changed bool, err error) {
	if r.layout, err = r.Layout(ctx); err != nil {
		return false, err
	}
	for _, source := range r.layout.Sources() {
		for p := source.Path; p != ""; {
			p = parent(p)
			r.leads[p] = true
		}
	}
	if err := r.findPlaces(ctx); err != nil {
		return false, err
	}
	for r.Files.Measuring() {
		select {
		case <-ctx.Done():
			return false, context.Cause(ctx)
		case <-time.After(waitFor):
		}
	}
	if err := r.walkAll(ctx); err != nil {
		return false, err
	}
	r.judgeSources()
	if err := r.readNeeded(ctx); err != nil {
		return false, err
	}
	if err := r.settle(ctx); err != nil {
		return false, err
	}
	now, err := r.Layout(ctx)
	if err != nil {
		return false, err
	}
	for _, source := range now.Sources() {
		if !now.SameIn(source.Path, &r.layout) {
			changed = true
			r.regionOf(source, r.placeOf(source.Path)).broken = true
		}
	}
	for _, source := range r.layout.Sources() {
		changed = changed || !r.layout.SameIn(source.Path, &now)
	}
	return changed, nil
}

// finish stores what the scan has found out besides the files. After an error or a
// cancel, no folder counts as scanned, and the statistics of the last scan stay.
func (r *run) finish(ctx context.Context, at time.Time, report Report) error {
	var complete []int64
	if report.Result == Complete || report.Result == Incomplete {
		broken := map[int64]bool{}
		for _, region := range r.regions {
			if region.broken {
				broken[region.source.ID] = true
			}
		}
		for _, source := range r.layout.Sources() {
			if r.visited[source.Path] && !broken[source.ID] {
				complete = append(complete, source.ID)
			}
		}
		slices.Sort(complete)
		if err := r.storeStats(ctx); err != nil {
			return err
		}
	}
	result, err := marshal(report)
	if err != nil {
		return err
	}
	if err := r.Catalog.SetScanResult(ctx, r.id, result); err != nil {
		return err
	}
	return r.Catalog.FinishScan(ctx, r.id, at, complete)
}

// incomplete says whether something of a collection could not be judged.
func (r *run) incomplete() bool {
	for _, region := range r.regions {
		if region.broken {
			return true
		}
	}
	return false
}

// regionOf returns what a folder of a collection has on a place.
func (r *run) regionOf(source catalog.Source, p *place) *region {
	r.mu.Lock()
	defer r.mu.Unlock()
	key := regionKey{source.ID, p.Path}
	if r.regions[key] == nil {
		r.regions[key] = &region{source: source, place: p}
	}
	return r.regions[key]
}

// allRegions returns the regions in an order that does not change from run to run.
func (r *run) allRegions() []*region {
	var all []*region
	for _, region := range r.regions {
		all = append(all, region)
	}
	slices.SortFunc(all, func(a, b *region) int {
		return strings.Compare(a.source.Path+"\x00"+a.place.Path, b.source.Path+"\x00"+b.place.Path)
	})
	return all
}

// placeOf returns the place that a folder is on.
func (r *run) placeOf(folder string) *place { return placeOf(r.places, folder) }

func placeOf(places []*place, folder string) *place {
	for _, p := range slices.Backward(places) { // the deepest comes first
		if within(p.Path, folder) {
			return p
		}
	}
	return places[0]
}

func (r *run) isPlace(folder string) bool {
	return slices.ContainsFunc(r.places, func(p *place) bool { return p.Path == folder })
}

// within says whether a path is a folder or inside it.
func within(folder, p string) bool {
	return folder == "" || p == folder || strings.HasPrefix(p, folder+"/")
}

func parent(p string) string { return p[:max(strings.LastIndexByte(p, '/'), 0)] }

// findPlaces finds out what is mounted, and compares it with what was mounted when
// the files of the catalog were seen.
func (r *run) findPlaces(ctx context.Context) error {
	now, err := r.Files.Places(ctx)
	if err != nil {
		return err
	}
	if len(now) == 0 {
		return fmt.Errorf("the storage folder is on no mount")
	}
	before, err := r.Catalog.ScannedMounts(ctx)
	if err != nil {
		return err
	}
	for _, p := range now {
		r.places = append(r.places, &place{Place: p})
	}
	// A mount that has gone needs a place too, so that nobody takes the folder that it
	// leaves behind for its files.
	gone := map[string]bool{}
	for path := range before {
		if !r.isPlace(path) {
			gone[path] = true
			ordinary := *r.placeOf(path)
			ordinary.Path = path
			r.places = append(r.places, &ordinary)
		}
	}
	slices.SortFunc(r.places, func(a, b *place) int { return strings.Compare(a.Path, b.Path) })

	var forget []string
	for _, p := range r.places {
		if before[p.Path] == p.Identity && !gone[p.Path] {
			continue
		}
		ok, trouble, err := r.hasItsFiles(ctx, p)
		if err != nil {
			return err
		}
		switch {
		case ok && gone[p.Path]:
			forget = append(forget, p.Path)
		case ok:
			p.remember = true
		default:
			p.skip = true
			shown := r.absolute(p.Path)
			reason, message := OtherMount, "Something else than before is mounted at "+shown+", and most of the files are not there. Nothing was changed in the catalog. "+
				"If the files are gone for good, remove the folder from its collection and add it again."
			switch {
			case trouble != storage.NoTrouble:
				reason, message = explain(shown, trouble)
			case gone[p.Path]:
				reason, message = NotMounted, "The share that was mounted at "+shown+" is not there. Its files stay in the catalog as they were. "+
					"If it is gone for good, leave the folder out, or remove it from its collection."
			}
			r.problems.add(true, shown, reason, message)
			r.breakAll(p.Path)
		}
	}
	// Such a folder is now an ordinary part of the mount around it.
	for _, path := range forget {
		if err := r.Catalog.SetScannedMount(ctx, path, ""); err != nil {
			return err
		}
	}
	r.places = slices.DeleteFunc(r.places, func(p *place) bool { return slices.Contains(forget, p.Path) })
	return nil
}

// breakAll notes for all folders of collections with a part in a folder that this
// part could not be read. Other places inside it are read on their own.
func (r *run) breakAll(folder string) {
	p := r.placeOf(folder)
	if source, ok := r.layout.Owner(folder); ok {
		r.regionOf(source, p).broken = true
	}
	for _, source := range r.layout.Sources() {
		if within(folder, source.Path) && r.placeOf(source.Path) == p {
			r.regionOf(source, p).broken = true
		}
	}
}

// hasItsFiles says whether a place has at least half of the files that the catalog
// knows there, with the same names and sizes.
func (r *run) hasItsFiles(ctx context.Context, p *place) (bool, storage.Trouble, error) {
	collections := map[int64]bool{}
	for _, source := range r.layout.Sources() {
		collections[source.Collection] = true
	}
	folders := map[int64]catalog.KnownFolder{}
	var known int64
	for collection := range collections {
		folder, err := r.Catalog.FindFolder(ctx, collection, p.Path)
		if err != nil {
			return false, "", err
		}
		folders[collection] = folder
		known += folder.Files
		for _, other := range r.places {
			// Only those directly inside, because they contain the ones further down.
			if other != p && within(p.Path, other.Path) && placeAbove(r.places, other) == p {
				inside, err := r.Catalog.FindFolder(ctx, collection, other.Path)
				if err != nil {
					return false, "", err
				}
				known -= inside.Files
			}
		}
	}
	if known == 0 {
		return true, "", nil
	}
	c := comparison{run: r, place: p, known: known}
	for _, folder := range folders {
		if folder.Files == 0 || c.decided() {
			continue
		}
		if err := c.folder(ctx, p.Path, folder); err != nil {
			return false, "", err
		}
		if c.trouble != storage.NoTrouble {
			return false, c.trouble, nil
		}
	}
	return 2*c.found >= known, "", nil
}

func placeAbove(places []*place, p *place) *place {
	var above *place
	for _, other := range places {
		if other != p && within(other.Path, p.Path) && (above == nil || len(other.Path) > len(above.Path)) {
			above = other
		}
	}
	return above
}

// comparison counts the files of the catalog that a place has.
type comparison struct {
	*run
	place              *place
	known, found, lost int64
	trouble            storage.Trouble
}

func (c *comparison) decided() bool {
	return 2*c.found >= c.known || 2*c.lost > c.known || c.trouble != storage.NoTrouble
}

func (c *comparison) folder(ctx context.Context, path string, folder catalog.KnownFolder) error {
	entries, err := c.Files.ReadFolder(ctx, c.place.Place, path)
	switch why := storage.Why(err); {
	case ctx.Err() != nil:
		return context.Cause(ctx)
	case why == storage.NotThere:
		c.lost += folder.Files
		return nil
	case why != storage.NoTrouble:
		c.trouble = why
		return nil
	}
	after := ""
	for {
		files, err := c.Catalog.KnownFiles(ctx, folder.ID, after, pageSize)
		if err != nil {
			return err
		}
		for _, f := range files {
			if !f.Present {
				continue
			}
			if e, ok := find(entries, f.Path); ok && e.Type == storage.File && e.Size == f.Size {
				c.found++
			} else {
				c.lost++
			}
		}
		if len(files) < pageSize || c.decided() {
			break
		}
		after = files[len(files)-1].Path
	}
	inside, err := c.Catalog.KnownFolders(ctx, folder.ID)
	if err != nil {
		return err
	}
	for _, sub := range inside {
		if c.decided() {
			return nil
		}
		if below := join(path, sub.Name); sub.Files > 0 && !c.isPlace(below) {
			if err := c.folder(ctx, below, sub); err != nil {
				return err
			}
		}
	}
	return nil
}

func find(entries []storage.Entry, name string) (storage.Entry, bool) {
	i, ok := slices.BinarySearchFunc(entries, name, func(e storage.Entry, name string) int { return strings.Compare(e.Name, name) })
	if !ok {
		return storage.Entry{}, false
	}
	return entries[i], true
}

// judgeSources finds the folders of collections that do not exist, and takes back
// what is missing where nothing at all is left.
func (r *run) judgeSources() {
	for _, source := range r.layout.Sources() {
		path := source.Path
		if r.visited[path] {
			continue
		}
		region := r.regionOf(source, r.placeOf(path))
		if region.broken {
			continue // the reason is known
		}
		region.broken = true
		r.problems.add(true, r.absolute(path), Missing, "There is no folder "+r.absolute(path)+" any more. Its files stay in the catalog as they were. "+
			"If the folder was moved or deleted, remove it from its collection.")
	}
	for _, region := range r.allRegions() {
		if region.place.dead {
			region.missing = nil // what was listed before that may be wrong already
		}
		if region.files > 0 || len(region.missing) == 0 {
			continue
		}
		region.missing = nil
		if region.broken {
			continue // the files can be in the part that was not read, and that is reported
		}
		region.broken = true
		at := region.source.Path
		if within(at, region.place.Path) {
			at = region.place.Path
		}
		r.problems.add(true, r.absolute(at), Empty, r.absolute(at)+" has no files any more. This is what a share looks like that has lost its disk, so its files stay in the catalog as they were. "+
			"If you have emptied it yourself, remove the folder from its collection.")
	}
}

// explain puts into words why something cannot be read.
func explain(shown string, why storage.Trouble) (Reason, string) {
	switch why {
	case storage.Forbidden:
		return Forbidden, "tapeshelf is not allowed to read " + shown + "."
	case storage.NoAnswer:
		return Unreachable, shown + " does not answer. Check the server or the disk from which it comes."
	case storage.NotThere:
		return Changed, shown + " was removed or renamed during the scan. The next scan looks again."
	}
	return Unreachable, shown + " cannot be read."
}

// problems collects what goes wrong. It is safe for concurrent use.
type problems struct {
	mu     sync.Mutex
	owned  []Problem // of collections
	others []Problem
	more   int
}

func (p *problems) add(owned bool, shown string, reason Reason, message string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	list := &p.others
	if owned {
		list = &p.owned
	}
	if len(*list) == maxProblems {
		p.more++
		return
	}
	*list = append(*list, Problem{shown, reason, message})
}

func (p *problems) list() ([]Problem, int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	byPath := func(a, b Problem) int { return strings.Compare(a.Path, b.Path) }
	slices.SortStableFunc(p.owned, byPath)
	slices.SortStableFunc(p.others, byPath)
	all := slices.Concat([]Problem{}, p.owned, p.others)
	if len(all) > maxProblems {
		return all[:maxProblems], p.more + len(all) - maxProblems
	}
	return all, p.more
}
