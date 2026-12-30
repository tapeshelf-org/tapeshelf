package scan

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/filemeta"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
)

// run is one scan.
type run struct {
	*Scanner
	id      int64
	started time.Time
	options Options
	layout  collection.Layout
	keep    filemeta.Keep
	leads   map[string]bool // the folders above those of collections
	places  []*place
	// forget are the mounts that are gone although their files are still there.
	forget  []string
	emptied []Emptied

	mu      sync.Mutex // for everything below, because there is a goroutine for each disk
	regions map[regionKey]*region
	// visited has the folders of collections that were read to the end.
	visited map[string]bool
	// replaced are the folders of collections, and those above them, that are a link or
	// a file now.
	replaced map[string]bool
	// touched are files with the known size and another time.
	touched []int64
	// leaving is what the catalog has of each collection, by its number, and the patterns of
	// names leave out now; see leftout.go.
	leaving map[int64]*leaving
	// notRead are the folders that could not be read when their turn came, with the reason. If the
	// place stopped answering, its own folder is one of them.
	notRead map[string]storage.Trouble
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
	// silent is true if it did not answer when the scan began, so its files could not be
	// compared.
	silent bool
	// again is true if it answers only since the second try. Nothing counts as deleted there;
	// see again.go.
	again bool
	*tally
}

// tally is what a scan has found out about one place. Each place has its own, so that a second try
// begins from nothing. One goroutine uses it at a time: that of the disk, or that of the scan.
type tally struct {
	// plain is true if its file system has no extended attributes.
	plain bool
	found catalog.Amount
	stats *stats
	// failed are the files that could not be read.
	failed   map[int64]bool
	problems problems
	// leftOut is what each pattern of names has left out; see leftout.go.
	leftOut map[string]*catalog.Amount
	// skipped are the patterns that leave out a folder into which the scan has not looked.
	skipped map[string]bool
	// unread are the patterns that leave out a folder that could not be read.
	unread map[string]bool
}

func newPlace(p storage.Place, now time.Time) *place { return &place{Place: p, tally: newTally(now)} }

func newTally(now time.Time) *tally {
	return &tally{stats: newStats(now), failed: map[int64]bool{}, leftOut: map[string]*catalog.Amount{}, skipped: map[string]bool{}, unread: map[string]bool{}}
}

// region is what a folder of a collection has on one place.
type region struct {
	source  catalog.Source
	place   *place
	files   int64   // that are there now
	missing []int64 // of those that the catalog has as present
	// same are the files that are there with the name and the size that the catalog has, and
	// other those with another size.
	same, other int
	lost        int  // as many are missing as long as nobody knows why
	broken      bool // a part of it could not be read
	// emptied is true if everything was read, the catalog has files there, and none of
	// them is left, or too few; see lacksMost. Nothing counts as deleted then before decide
	// has looked at it.
	emptied bool
	// absent is true if the folder of the collection does not exist.
	absent bool
	// held are the missing files of an emptied region that were not moved.
	held []int64
}

// at is the folder of which a region has the files.
func (r *region) at() string {
	if within(r.source.Path, r.place.Path) {
		return r.place.Path
	}
	return r.source.Path
}

// lacksMost says whether fewer than half of the known files are there in a folder that no scan
// has seen since the catalog was recovered. Then the NAS may not be complete yet.
func (r *region) lacksMost() bool {
	return r.source.Unseen && r.same < r.other+len(r.missing)
}

type regionKey struct {
	source int64
	place  string
}

func newRun(s *Scanner, id int64, started time.Time, o Options) *run {
	return &run{
		Scanner: s, id: id, started: started, options: o, leads: map[string]bool{}, regions: map[regionKey]*region{},
		visited: map[string]bool{}, replaced: map[string]bool{}, leaving: map[int64]*leaving{}, notRead: map[string]storage.Trouble{},
	}
}

// do carries out the scan. It says whether the folders of the collections have
// changed meanwhile.
func (r *run) do(ctx context.Context) (changed bool, err error) {
	if err := r.prepare(ctx); err != nil {
		return false, err
	}
	if !r.keep.Attributes {
		// They were deleted when they were switched off. This is for those that the last scan
		// has stored in that very moment.
		if err := r.Catalog.ForgetAttributes(ctx); err != nil {
			return false, err
		}
	}
	// Such a folder is now an ordinary part of the mount around it.
	for _, path := range r.forget {
		if err := r.Catalog.SetScannedMount(ctx, path, ""); err != nil {
			return false, err
		}
	}
	for r.Files.Measuring() {
		select {
		case <-ctx.Done():
			return false, context.Cause(ctx)
		case <-time.After(waitFor):
		}
	}
	if err := r.look(ctx, r.places); err != nil {
		return false, err
	}
	// As late as possible, because a server that starts again takes a few minutes.
	back, err := r.again(ctx)
	if err != nil {
		return false, err
	}
	if len(back) > 0 {
		if err := r.look(ctx, back); err != nil {
			return false, err
		}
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

// look lists places and reads what is needed to judge their files.
func (r *run) look(ctx context.Context, places []*place) error {
	if err := r.walkAll(ctx, places); err != nil {
		return err
	}
	if err := r.judgeSources(ctx, places); err != nil {
		return err
	}
	if err := r.leaveOut(ctx); err != nil {
		return err
	}
	return r.readNeeded(ctx)
}

// prepare finds out what there is to look at, and changes nothing.
func (r *run) prepare(ctx context.Context) (err error) {
	if r.layout, err = r.Layout(ctx); err != nil {
		return err
	}
	if r.keep, err = r.Keep(ctx); err != nil {
		return err
	}
	for _, source := range r.layout.Sources() {
		for p := source.Path; p != ""; {
			p = parent(p)
			r.leads[p] = true
		}
	}
	return r.findPlaces(ctx)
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
		seen, err := r.seen(ctx)
		if err != nil {
			return err
		}
		if err := r.Catalog.SetSeen(ctx, seen); err != nil {
			return err
		}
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

// seen returns the folders whose files were missed since the catalog was recovered, and that
// this scan has found, or about which the user has said that they were deleted.
func (r *run) seen(ctx context.Context) (all []int64, err error) {
	for _, source := range r.layout.Sources() {
		if !source.Unseen || !r.visited[source.Path] {
			continue
		}
		missed := false
		for key, region := range r.regions {
			if key.source != source.ID || missed {
				continue
			}
			if missed = region.place.skip || region.place.dead || (region.emptied || region.place.again) && region.broken; missed {
				continue
			}
			if missed, err = r.lacksUnread(ctx, region); err != nil {
				return nil, err
			}
		}
		if !missed {
			all = append(all, source.ID)
		}
	}
	return all, nil
}

// lacksUnread is lacksMost for a region with folders that could not be read. What the catalog has
// in them was not found either.
func (r *run) lacksUnread(ctx context.Context, region *region) (bool, error) {
	var unread int64
	for folder := range r.notRead {
		if !within(region.at(), folder) || r.placeOf(folder) != region.place {
			continue
		}
		known, err := r.Catalog.FindFolder(ctx, region.source.Collection, folder)
		if err != nil {
			return false, err
		}
		unread += known.Files
	}
	return unread > 0 && int64(region.same) < int64(region.other+region.lost)+unread, nil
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

// isSource says whether a path is a folder of a collection itself.
func (r *run) isSource(path string) bool {
	return slices.ContainsFunc(r.layout.Sources(), func(s catalog.Source) bool { return s.Path == path })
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
		r.places = append(r.places, newPlace(p, r.started))
	}
	// A mount that has gone needs a place too, so that nobody takes the folder that it
	// leaves behind for its files.
	gone := map[string]bool{}
	for path := range before {
		if !r.isPlace(path) {
			gone[path] = true
			ordinary := newPlace(r.placeOf(path).Place, r.started)
			ordinary.Path = path
			r.places = append(r.places, ordinary)
		}
	}
	slices.SortFunc(r.places, func(a, b *place) int { return strings.Compare(a.Path, b.Path) })

	for _, p := range r.places {
		if err := r.accept(ctx, p, before[p.Path], gone[p.Path]); err != nil {
			return err
		}
	}
	r.places = slices.DeleteFunc(r.places, func(p *place) bool { return slices.Contains(r.forget, p.Path) })
	return nil
}

// accept decides whether the files at a place may be judged. before is the identity of what was
// mounted there, and gone says that nothing is now.
func (r *run) accept(ctx context.Context, p *place, before string, gone bool) error {
	if before == p.Identity && !gone {
		return nil
	}
	ok, trouble, err := r.hasItsFiles(ctx, p)
	if err != nil {
		return err
	}
	switch {
	case ok && gone:
		r.forget = append(r.forget, p.Path)
	case ok, !gone && trouble == storage.NoTrouble && r.unseenOn(p):
		p.remember = true
	default:
		p.skip = true
		p.silent = !gone && (trouble == storage.NoAnswer || trouble == storage.Broken)
		shown := r.absolute(p.Path)
		reason, message := OtherMount, "Something else than before is mounted at "+shown+", and most of the files are not there. Nothing was changed in the catalog. "+
			"If the files are gone for good, remove the folder from its collection and add it again."
		switch {
		case trouble != storage.NoTrouble:
			reason, message = explain(shown, trouble)
		case gone:
			reason, message = NotMounted, "The share that was mounted at "+shown+" is not there. Its files stay in the catalog as they were. "+
				"If it is gone for good, leave the folder out, or remove it from its collection."
		}
		p.problems.add(shown, reason, message)
		r.breakAll(p.Path)
	}
	return nil
}

// unseenOn says whether no scan has seen any folder of a collection on a place since the catalog
// was recovered. Then it is most likely on another NAS, so it does not matter what was mounted
// there before, and each folder is judged on its own; see region.lacksMost.
func (r *run) unseenOn(p *place) bool {
	some := false
	for _, source := range r.sourcesOn(p, p.Path) {
		if !source.Unseen {
			return false
		}
		some = true
	}
	return some
}

// sourcesOn returns the folders of collections with a part in a folder on a place.
func (r *run) sourcesOn(p *place, folder string) (all []catalog.Source) {
	owner, ok := r.layout.Owner(folder)
	if ok {
		all = append(all, owner)
	}
	for _, source := range r.layout.Sources() {
		if (!ok || source.ID != owner.ID) && within(folder, source.Path) && r.placeOf(source.Path) == p {
			all = append(all, source)
		}
	}
	return all
}

// breakAll notes for all folders of collections with a part in a folder that this
// part could not be read. Other places inside it are read on their own.
func (r *run) breakAll(folder string) {
	p := r.placeOf(folder)
	for _, source := range r.sourcesOn(p, folder) {
		r.regionOf(source, p).broken = true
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

// judgeSources finds the folders of collections on some places that do not exist, and the regions
// there of which nothing at all is left.
func (r *run) judgeSources(ctx context.Context, places []*place) error {
	for _, source := range r.layout.Sources() {
		path := source.Path
		if r.visited[path] || !slices.Contains(places, r.placeOf(path)) {
			continue
		}
		region := r.regionOf(source, r.placeOf(path))
		if region.broken {
			continue // the reason is known
		}
		// Every folder above it that exists was read to the end, on the right mount.
		if link := r.replacedAt(path); link != "" {
			region.broken = true
			region.place.problems.add(r.absolute(path), Missing, "There is no folder "+r.absolute(path)+" any more, because "+r.absolute(link)+" is a link or a file now, and links are not followed. "+
				"Its files stay in the catalog as they were. Mount the folder to which the link points, or remove "+r.absolute(path)+" from its collection.")
			continue
		}
		folder, err := r.Catalog.FindFolder(ctx, source.Collection, path)
		if err != nil {
			return err
		}
		if folder.Files == 0 && source.Scan == 0 {
			region.broken = true
			region.place.problems.add(r.absolute(path), Missing, "There is no folder "+r.absolute(path)+", and no scan has ever seen it. If it was moved or deleted, remove it from its collection.")
			continue
		}
		if err := r.missingIn(ctx, region.place, path, folder.ID, source.Collection); err != nil {
			return err
		}
		region.absent = true
		r.visited[path] = true // there is no more to see
	}
	for _, region := range r.allRegions() {
		if !slices.Contains(places, region.place) {
			continue
		}
		region.lost = len(region.missing)
		// After a recovery, what was not read can be most of it; see seen.
		unsure := region.broken && region.source.Unseen
		switch {
		case region.place.dead:
			region.missing = nil // what was listed before that may be wrong already
		case len(region.missing) == 0 || region.files > 0 && !region.lacksMost() && !unsure:
		case region.broken:
			region.missing = nil // the files can be in the part that was not read, and that is reported
		default:
			region.emptied = true
		}
	}
	return nil
}

// replacedAt returns the path of the link or file that is in the place of a folder or
// of one above it, or "".
func (r *run) replacedAt(path string) string {
	for ; path != ""; path = parent(path) {
		if r.replaced[path] {
			return path
		}
	}
	return ""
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

// problems collects what goes wrong.
type problems struct {
	all  []Problem
	more int
	// open are folders about which nobody has decided, and leftOut those that are left out.
	open, leftOut []NotRead
	moreOpen      int
}

func (p *problems) add(shown string, reason Reason, message string) {
	p.addProblem(Problem{Path: shown, Reason: reason, Message: message})
}

// problems returns those of all places.
func (r *run) problems() (all problems) {
	for _, p := range r.places {
		for _, one := range p.problems.all {
			all.addProblem(one)
		}
		for _, one := range p.problems.open {
			all.addNotRead(one, false)
		}
		for _, one := range p.problems.leftOut {
			all.addNotRead(one, true)
		}
		all.more, all.moreOpen = all.more+p.problems.more, all.moreOpen+p.problems.moreOpen
	}
	return all
}

func (p *problems) addProblem(one Problem) {
	if one.At == nil {
		one.At = new(time.Now().UTC())
	}
	if len(p.all) == maxProblems {
		p.more++
		return
	}
	p.all = append(p.all, one)
}

func (p *problems) addNotRead(one NotRead, leftOut bool) {
	switch {
	case leftOut && len(p.leftOut) < maxProblems:
		p.leftOut = append(p.leftOut, one)
	case leftOut:
	case len(p.open) < maxProblems:
		p.open = append(p.open, one)
	default:
		p.moreOpen++
	}
}

func (p *problems) list() ([]Problem, int) {
	all := slices.Concat([]Problem{}, p.all)
	slices.SortStableFunc(all, func(a, b Problem) int { return strings.Compare(a.Path, b.Path) })
	return all, p.more
}

// notRead returns the folders in no collection, those about which nobody has decided first.
func (p *problems) notRead() ([]NotRead, int) {
	byPath := func(a, b NotRead) int { return strings.Compare(a.Path, b.Path) }
	return slices.Concat([]NotRead{}, slices.SortedFunc(slices.Values(p.open), byPath), slices.SortedFunc(slices.Values(p.leftOut), byPath)), p.moreOpen
}
