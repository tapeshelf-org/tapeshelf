package preview

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen/previews"
)

const (
	// lookEvery is how often the service asks whether a job needs the disk while it
	// works, and waitFor how often it asks whether the disk is free again.
	lookEvery = 2 * time.Second
	waitFor   = 5 * time.Second
	// keepFor and keepFiles are when previews get into the database, so that little is
	// lost when the server stops, and the disk is not woken for each.
	keepFor   = 10 * time.Second
	keepFiles = 100
	// retryAfter is when to try again after the programs or a database did not work.
	retryAfter = time.Hour
	pageSize   = 1000
)

// Files is the storage folder. *storage.Folders is the only real one.
type Files interface {
	Places(ctx context.Context) ([]storage.Place, error)
	OpenFile(ctx context.Context, at storage.Place, file string) (*storage.OpenedFile, error)
	Measuring() bool
}

// Config has what a Service needs.
type Config struct {
	Log      *slog.Logger
	Bus      *events.Bus
	Store    *store.Store
	Catalog  *catalog.Catalog
	Previews *store.Previews
	Files    Files
	// Check says whether NewMaker makes something that works.
	Check    func(context.Context) error
	NewMaker func() Maker
	Workers  int // how many files are worked on at the same time
	// Busy returns the number of a job that uses files of the user now, or 0. except is a job
	// that does not count, or 0.
	Busy func(ctx context.Context, except int64) (int64, error)
	// Quiet says whether the scanner needs no disk.
	Quiet func() bool
	// Tapes returns all tapes of the library.
	Tapes func(context.Context) ([]library.Tape, error)
	// Room returns how many bytes are free where the previews are stored.
	Room func() (int64, error)
}

// State says what the Service does.
type State string

const (
	Idle   State = "idle"
	Making State = "making"
)

// Status is how far the previews are.
type Status struct {
	State State
	// Files are the photos and videos that a scan has read, and Done are those of which
	// nothing is left to do, because there is a preview or none is possible.
	Files, Done int64
	// WaitsForJob is the number of the job that has to end before it goes on, or 0.
	WaitsForJob int64
	// NoRoom is there if the last work has stopped because the disk is too full, or nil.
	NoRoom *NoRoom
	// Collections has the same numbers for each collection of the kind Photos, in the order of
	// the collections. A content that two of them have counts for each.
	Collections []CollectionStatus
}

// NoRoom is the error when too little is free on the disk with the catalog.
type NoRoom struct{ Free, Floor int64 } // Floor is what has to stay free

func (e *NoRoom) Error() string {
	return fmt.Sprintf("the disk with the catalog has %d bytes free, and %d have to stay free for the catalog itself", e.Free, e.Floor)
}

// CollectionStatus is how far the previews of one collection are.
type CollectionStatus struct {
	Collection  string // slug
	Files, Done int64
}

// Of returns the numbers of a collection, or the zero value if it has none.
func (s Status) Of(slug string) CollectionStatus {
	for _, c := range s.Collections {
		if c.Collection == slug {
			return c
		}
	}
	return CollectionStatus{}
}

// Service makes the previews in the background, and deletes those that a collection does not
// keep. It is safe for concurrent use.
type Service struct {
	Config
	wake chan struct{}

	mu     sync.Mutex
	status Status
	// hurry is the job that waits, or nil, and left is about how many files are
	// left for it. asked counts these jobs, and answered those of which nothing is left to do.
	hurry           *hurry
	left            int64
	asked, answered int

	// tries are the failures that can pass and are not noted yet. They are only in memory, so
	// after a restart a file has all of its tries again. round counts the calls of catchUp.
	tries map[triedFile]tries
	round int
}

type triedFile struct{ collection, content int64 }

// tries is in how many rounds a file has failed, and which was the last one.
type tries struct{ failed, round int }

// NewService returns a Service. Run does the work.
func NewService(c Config) *Service {
	return &Service{Config: c, status: Status{State: Idle}, wake: make(chan struct{}, 1), tries: map[triedFile]tries{}}
}

// Status returns how far the previews are.
func (s *Service) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	status := s.status
	status.Collections = slices.Clone(status.Collections) // update changes them in place
	return status
}

// Usage is how much the previews of a collection take.
type Usage struct {
	Collection string // id
	Bytes      int64
	EntryBytes int64 // the pictures of the entries that its exporter describes
}

// Usage returns the collections with previews, the oldest first, and then the others with
// pictures of entries.
func (s *Service) Usage(ctx context.Context) ([]Usage, error) {
	collections, err := s.collections(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.Previews.Read().ListPreviewUsage(ctx)
	if err != nil {
		return nil, err
	}
	bytes := make(map[int64]int64, len(rows))
	for _, r := range rows {
		bytes[r.CollectionID] = r.Bytes
	}
	list := []Usage{}
	for _, c := range collections {
		if n := bytes[c.ID]; n > 0 {
			list = append(list, Usage{Collection: c.Slug, Bytes: n})
		}
	}
	return s.addEntries(ctx, list)
}

func (s *Service) update(change func(*Status)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	change(&s.status)
}

// Run makes what is missing now, and again after each scan and after a change of a
// collection. It returns soon after ctx has ended.
func (s *Service) Run(ctx context.Context) {
	sub := s.Bus.Subscribe()
	defer func() { sub.Close() }()
	var known []collection.PhotoCollection
	for first := true; ; first = false {
		now, err := s.collections(ctx)
		// Most changes of a collection are none of this.
		if err == nil && (first || !slices.Equal(now, known)) {
			known, err = now, s.catchUp(ctx)
		}
		var retry <-chan time.Time
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			s.Log.ErrorContext(ctx, "cannot make previews", "err", err)
			known = nil
			retry = time.After(retryAfter)
		}
		for again := false; !again; {
			select {
			case <-ctx.Done():
				return
			case <-retry:
				again = true
			case <-s.wake:
				known, again = nil, true
			case m, open := <-sub.C:
				if !open { // it was too slow
					sub = s.Bus.Subscribe()
					known, again = nil, true
					break
				}
				switch m.Event.(type) {
				case events.ScanDone:
					known, again = nil, true
				case events.CollectionUpdated:
					again = true
				}
			}
		}
	}
}

func (s *Service) collections(ctx context.Context) (list []collection.PhotoCollection, err error) {
	err = s.Store.ReadTx(ctx, func(q *gen.Queries) error {
		list, err = collection.PhotoCollections(catalog.In(ctx, q))
		return err
	})
	return list, err
}

// errInterrupted means that somebody else needs the disk, or that the settings changed.
var errInterrupted = errors.New("the work has to begin again")

// catchUp returns when nothing is left to do.
func (s *Service) catchUp(ctx context.Context) error {
	progress := events.NewProgress(s.Bus, events.PreviewsProgress{})
	s.update(func(*Status) { s.round++ })
	began := false
	asked := 0
	var looked *hurry
	defer func() {
		s.answer(asked)
		s.update(func(st *Status) { st.State, st.WaitsForJob = Idle, 0 })
		if began {
			progress.Done(events.PreviewsProgress{})
		}
	}()
	_, asked = s.hurried()
	for {
		var now *hurry
		now, asked = s.hurried()
		// The scanner may read the last file after plan has looked for it, and be done before
		// wait asks. Then nobody would say that there is more to do.
		before, _, err := s.free(ctx)
		if err != nil {
			return err
		}
		w, err := s.plan(ctx, now)
		if err != nil {
			return err
		}
		s.update(func(st *Status) {
			st.State, st.Files, st.Done = Idle, w.files, w.files-int64(len(w.todo))
			st.Collections = w.counts()
			if len(w.todo) > 0 {
				st.State = Making
			}
			s.forget(w)
		})
		// A job that waits gets its collection first, in a run of its own.
		if now != looked {
			mine := slices.DeleteFunc(slices.Clone(w.todo), func(t todo) bool { return now == nil || w.collections[t.collection].Slug != now.collection })
			if len(mine) > 0 {
				w.todo = mine
				s.update(func(*Status) { s.left = int64(len(mine)) })
			} else {
				looked = now
				s.answer(asked)
			}
		}
		tidy := func(made error) error {
			if made != nil && ctx.Err() != nil {
				return made
			}
			// Nobody has to wait for that.
			s.answer(asked)
			return cmp.Or(s.tidy(ctx), made)
		}
		if len(w.collections) == 0 {
			if err = tidy(nil); !errors.Is(err, errInterrupted) {
				return err
			}
		}
		if len(w.todo) > 0 && !began {
			began = true
			s.Bus.Publish(events.PreviewsProgress{})
		}
		waited, err := s.wait(ctx, progress)
		if err != nil {
			return err
		}
		if waited || !before {
			continue // the scanner may have read more files meanwhile
		}
		if len(w.todo) == 0 {
			if err = tidy(nil); !errors.Is(err, errInterrupted) {
				return err
			}
			continue
		}
		w.progress = progress
		err = w.run(ctx)
		if err == nil && w.hurry != looked {
			looked = w.hurry
			s.answer(asked)
			continue
		}
		if !errors.Is(err, errInterrupted) {
			if err = tidy(err); !errors.Is(err, errInterrupted) {
				return err
			}
		}
	}
}

// free says whether nobody else needs the disk, and which job does.
func (s *Service) free(ctx context.Context) (free bool, job int64, err error) {
	now, _ := s.hurried()
	waits := int64(0)
	if now != nil {
		waits = now.job
	}
	job, err = s.Busy(ctx, waits)
	// While a job waits for the previews, the scanner waits for the job, so it is not quiet
	// before the previews are made.
	return err == nil && job == 0 && !s.Files.Measuring() && (waits != 0 || s.Quiet()), job, err
}

// wait returns when nobody else needs the disk, and whether that took a moment.
func (s *Service) wait(ctx context.Context, progress *events.Progress) (waited bool, err error) {
	shown := int64(0)
	for {
		free, job, err := s.free(ctx)
		if job != shown {
			shown = job
			s.update(func(st *Status) { st.WaitsForJob = job })
			progress.Report()
		}
		if err != nil || free {
			return waited, err
		}
		waited = true
		select {
		case <-ctx.Done():
			return waited, ctx.Err()
		case <-s.wake: // a job waits for the previews, so nobody else needs the disk
		case <-time.After(waitFor):
		}
	}
}

// sweep deletes the previews of contents that no collection of the kind Photos has.
func (s *Service) sweep(ctx context.Context) error {
	collections, err := s.collections(ctx)
	if err != nil {
		return err
	}
	photos := map[int64]bool{}
	for _, c := range collections {
		photos[c.ID] = true
	}
	var after previews.ListPreviewOwnersRow
	after.Sha256 = []byte{}
	for {
		page, err := s.Previews.Read().ListPreviewOwners(ctx, previews.ListPreviewOwnersParams{
			Sha256: after.Sha256, Collection: after.CollectionID, Count: pageSize,
		})
		if err != nil {
			return err
		}
		if len(page) == 0 {
			break
		}
		after = page[len(page)-1]
		hashes := make([]catalog.SHA256, len(page))
		for i, r := range page {
			hashes[i] = catalog.SHA256(r.Sha256)
		}
		owners, err := s.Catalog.Owners(ctx, hashes)
		if err != nil {
			return err
		}
		page = slices.DeleteFunc(page, func(r previews.ListPreviewOwnersRow) bool {
			return photos[r.CollectionID] && owners[catalog.Owner{SHA256: catalog.SHA256(r.Sha256), Collection: r.CollectionID}]
		})
		if len(page) == 0 {
			continue
		}
		if err := s.Previews.WriteTx(ctx, func(q *previews.Queries) error {
			for _, r := range page {
				if err := q.DeletePreview(ctx, previews.DeletePreviewParams(r)); err != nil {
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

// counts returns how far each collection is, before anything of w is done.
func (w *work) counts() []CollectionStatus {
	all := make([]CollectionStatus, len(w.collections))
	for i, c := range w.collections {
		all[i] = CollectionStatus{Collection: c.Slug, Files: w.perFiles[i], Done: w.perFiles[i]}
	}
	for _, t := range w.todo {
		all[t.collection].Done--
	}
	return all
}

// todo is a file of which something is missing.
type todo struct {
	file, content int64
	collection    int32 // the index in work.collections
	day           int32 // the one on which the page Photos has the file, counted from 1970
	want          Want
	hash          catalog.SHA256
	first         bool // the volume for which a job waits has the file, or gets it
}

// work is everything that is missing at one moment.
type work struct {
	*Service
	collections []collection.PhotoCollection
	files       int64
	perFiles    []int64 // files, by the index in collections
	todo        []todo
	progress    *events.Progress
	places      []storage.Place
	hurry       *hurry // the job for which this is done, or nil

	mu     sync.Mutex
	dead   map[int]bool // the places that do not answer
	done   []finished   // not stored yet
	stored time.Time
}

// finished is what came of one file.
type finished struct {
	todo
	Result
	copied bool // the picture is from another collection
	again  bool // something of it has failed in a way that can pass, so the file is still to do
}

// plan finds everything that is missing, collection by collection, for the job that waits, or nil.
// It keeps some bytes for each file with work.
func (s *Service) plan(ctx context.Context, now *hurry) (*work, error) {
	w := &work{Service: s, hurry: now, dead: map[int]bool{}, stored: time.Now()}
	var err error
	if w.collections, err = s.collections(ctx); err != nil || len(w.collections) == 0 {
		return w, err
	}
	if w.places, err = s.Files.Places(ctx); err != nil {
		return w, err
	}
	w.perFiles = make([]int64, len(w.collections))
	for i := range w.collections {
		if err := w.planCollection(ctx, i); err != nil {
			return w, fmt.Errorf("collection %s: %w", w.collections[i].Slug, err)
		}
	}
	return w, nil
}

// planCollection adds what is missing in a collection: the newest days first, as on the page
// Photos. The files of one day come folder by folder and by name, so that the disk does not go
// back and forth between the folders of two cameras. If a job waits for the collection, what its
// volume has or gets comes before everything else, in the same order.
//
// The day of a photo that nobody has looked into is that of its modification time. Its real one
// becomes known together with its preview, so nothing has to be planned again for it.
func (w *work) planCollection(ctx context.Context, index int) error {
	c := w.collections[index]
	var folders []catalog.Folder
	err := w.Store.ReadTx(ctx, func(q *gen.Queries) (err error) {
		folders, err = catalog.In(ctx, q).FolderTree(c.ID, "")
		return err
	})
	if err != nil {
		return err
	}
	first, files := len(w.todo), int64(0)
	for _, folder := range folders {
		// As for the scanner: every byte of a cloud mount takes long and can cost money.
		if folder.Totals.Files == 0 || placeOf(w.places, folder.Path).Kind == storage.Cloud {
			continue
		}
		for after, more := "", true; more; {
			page, err := w.Catalog.KnownFiles(ctx, folder.ID, after, pageSize)
			if err != nil {
				return err
			}
			if more = len(page) == pageSize; more {
				after = page[len(page)-1].Path
			}
			page = slices.DeleteFunc(page, func(f catalog.Known) bool { return !f.Present || f.Content == 0 || kindOf(f.Path) == other })
			if len(page) == 0 {
				continue
			}
			missing, err := w.missing(ctx, c, page)
			if err != nil {
				return err
			}
			if w.perFiles != nil { // Missing only counts one collection, and a job waits for it
				if err := w.setOrder(ctx, c, missing); err != nil {
					return err
				}
			}
			files += int64(len(page))
			for _, t := range missing {
				t.collection = int32(index)
				w.todo = append(w.todo, t)
			}
		}
	}
	mine := w.todo[first:]
	slices.SortStableFunc(mine, func(a, b todo) int {
		if a.first != b.first {
			if a.first {
				return -1
			}
			return 1
		}
		return cmp.Compare(b.day, a.day)
	})
	planned := make(map[int64]bool, len(mine)) // by content, which is worked on once
	once := slices.DeleteFunc(mine, func(t todo) bool {
		again := planned[t.content]
		planned[t.content] = true
		return again
	})
	w.todo = w.todo[:first+len(once)]
	files -= int64(len(mine) - len(once))
	w.files += files
	if w.perFiles != nil {
		w.perFiles[index] = files
	}
	return nil
}

// missing returns those of some files that need work.
func (w *work) missing(ctx context.Context, c collection.PhotoCollection, page []catalog.Known) ([]todo, error) {
	ids := make([]int64, len(page))
	for i, f := range page {
		ids[i] = f.Content
	}
	contents, err := w.Catalog.PhotoContents(ctx, ids)
	if err != nil {
		return nil, err
	}
	hashes := make([][]byte, 0, len(contents))
	for _, content := range contents {
		hashes = append(hashes, content.SHA256[:])
	}
	rows, err := w.Previews.Read().ListPreviews(ctx, previews.ListPreviewsParams{Hashes: hashes, CollectionID: c.ID})
	if err != nil {
		return nil, err
	}
	have := make(map[catalog.SHA256]previews.ListPreviewsRow, len(rows))
	for _, r := range rows {
		have[catalog.SHA256(r.Sha256)] = r
	}
	current := func(hash catalog.SHA256) bool {
		r, ok := have[hash]
		return ok && (r.ImageID != nil || r.Failure != nil) && r.Px == int64(c.PreviewPx) && r.Version == Version
	}
	found, err := w.onTapes(ctx, c.ID, slices.DeleteFunc(slices.Clone(hashes), func(hash []byte) bool { return current(catalog.SHA256(hash)) }))
	if err != nil {
		return nil, err
	}
	unwanted := map[catalog.SHA256]bool{}
	if len(found) > 0 {
		list, err := w.unwanted(ctx, c, slices.Collect(maps.Keys(found)))
		if err != nil {
			return nil, err
		}
		for _, hash := range list {
			unwanted[hash] = true
		}
	}
	var list []todo
	for _, f := range page {
		content, ok := contents[f.Content]
		if !ok {
			continue // gone meanwhile
		}
		want := Want{GPS: c.SaveGPS, Details: content.Version != Version || c.SaveGPS && !content.WithGPS}
		// What was deleted here, or goes soon, is loaded from its tape if somebody wants to see
		// it. Making it again would take the NAS much longer, and it would go again.
		here := have[content.SHA256].ImageID != nil
		onlyThere := found[content.SHA256].good && (!here || unwanted[content.SHA256])
		if !current(content.SHA256) && !onlyThere {
			want.Px = c.PreviewPx
		}
		if want.Px != 0 || want.Details {
			list = append(list, todo{file: f.ID, content: f.Content, want: want, hash: content.SHA256})
		}
	}
	return list, nil
}

// setOrder sets the days of some files of a collection, and which of them come first.
func (w *work) setOrder(ctx context.Context, c collection.PhotoCollection, list []todo) error {
	files := make([]int64, len(list))
	for i, t := range list {
		files[i] = t.file
	}
	taken, err := w.Catalog.PhotosTaken(ctx, files)
	for i, t := range list {
		list[i].day = int32(taken[t.file].Unix() / (24 * 60 * 60))
	}
	if err != nil || w.hurry == nil || w.hurry.collection != c.Slug {
		return err
	}
	first, err := w.Catalog.OfVolume(ctx, w.hurry.job, w.hurry.tape, files)
	for i, t := range list {
		list[i].first = first[t.file]
	}
	return err
}

// run works on everything. It returns errInterrupted when somebody else needs the disk,
// and then the programs have ended.
func (w *work) run(ctx context.Context) error {
	if err := w.room(ctx); err != nil {
		return err
	}
	if err := w.Check(ctx); err != nil {
		return err
	}
	working, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	var watching, making sync.WaitGroup
	defer watching.Wait()
	finish := make(chan struct{})
	defer close(finish)
	watching.Go(func() { stop(w.watch(working, finish)) })

	next := make(chan task)
	for range max(w.Workers, 1) {
		making.Go(func() {
			maker := w.NewMaker()
			defer maker.Close()
			for t := range next {
				if err := w.make(working, maker, t); err != nil {
					stop(err)
				}
			}
		})
	}
	err := w.feed(working, next)
	close(next)
	making.Wait()
	if working.Err() != nil {
		err = context.Cause(working)
	}
	// What is done is kept, also when the server stops.
	last, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	w.mu.Lock()
	defer w.mu.Unlock()
	return errors.Join(err, w.store(last))
}

// watch returns errInterrupted when the work has to stop, and nil after finish.
func (w *work) watch(ctx context.Context, finish <-chan struct{}) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-finish:
			return nil
		case <-time.After(lookEvery):
		}
		free, _, err := w.free(ctx)
		if err != nil {
			return err
		}
		now, err := w.Service.collections(ctx)
		if err != nil {
			return err
		}
		hurry, _ := w.hurried()
		if !free || !slices.Equal(now, w.collections) || hurry != w.hurry {
			return errInterrupted
		}
	}
}

// task is a todo with the file as the catalog has it now.
type task struct {
	todo
	known catalog.Known
}

func (w *work) feed(ctx context.Context, next chan<- task) error {
	for part := range slices.Chunk(w.todo, 200) {
		ids := make([]int64, len(part))
		for i, t := range part {
			ids[i] = t.file
		}
		list, err := w.Catalog.KnownByID(ctx, ids)
		if err != nil {
			return err
		}
		known := make(map[int64]catalog.Known, len(list))
		for _, f := range list {
			known[f.ID] = f
		}
		for _, t := range part {
			f := known[t.file]
			if !f.Present || f.Content != t.content {
				continue // it changed meanwhile, and the next scan brings it back
			}
			select {
			case next <- task{t, f}:
			case <-ctx.Done():
				return context.Cause(ctx)
			}
		}
	}
	return nil
}

// make works on one file. An error ends the work.
func (w *work) make(ctx context.Context, maker Maker, t task) error {
	place := placeOf(w.places, t.known.Path)
	if ctx.Err() != nil || w.isDead(place) {
		return nil
	}
	done := finished{todo: t.todo}
	want := t.want
	if want.Px > 0 {
		picture, err := w.Previews.Read().FindPreviewImage(ctx, previews.FindPreviewImageParams{
			Sha256: t.hash[:], Px: int64(want.Px), Version: Version,
		})
		if err == nil {
			done.JPEG, done.copied, want.Px = picture, true, 0
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	if want.Px > 0 || want.Details {
		result, ok, err := w.read(ctx, maker, place, t.known, want)
		if err != nil || !ok {
			return err
		}
		if done.copied {
			result.JPEG = done.JPEG
		}
		done.Result = result
		if w.mayTryAgain(&done) && done.want.Px == 0 && done.Details == nil {
			return nil // nothing of it is worth keeping
		}
	}
	return w.keep(ctx, done)
}

// mayTryAgain takes out of a result what has failed in a way that can pass, as long as the file has
// tries left, and says whether there was something. So it is not noted, and the next scan brings
// the file back.
func (w *work) mayTryAgain(f *finished) bool {
	key := triedFile{w.collections[f.collection].ID, f.content}
	w.Service.mu.Lock()
	defer w.Service.mu.Unlock()
	if !f.FailureCanPass && !f.NoDetailsCanPass {
		delete(w.tries, key)
		return false
	}
	t := w.tries[key]
	if t.round != w.round { // an interruption makes no new try of it
		t = tries{t.failed + 1, w.round}
	}
	if t.failed >= maxTries {
		delete(w.tries, key)
		return false
	}
	w.tries[key] = t
	f.again = true
	if f.FailureCanPass {
		f.Failure, f.want.Px = "", 0
	}
	if f.NoDetailsCanPass {
		f.Details = nil
	}
	return true
}

// forget drops the tries of files of which nothing is left to do. It needs s.mu.
func (s *Service) forget(w *work) {
	if len(s.tries) == 0 {
		return
	}
	left := map[triedFile]bool{}
	for _, t := range w.todo {
		left[triedFile{w.collections[t.collection].ID, t.content}] = true
	}
	maps.DeleteFunc(s.tries, func(f triedFile, _ tries) bool { return !left[f] })
}

// room returns a *NoRoom if too little stays free for the catalog, by the rule of the pictures of
// entries. The status says it until there is room.
func (w *work) room(ctx context.Context) error {
	size, err := w.Store.Size(ctx)
	if err != nil {
		return err
	}
	free, err := w.Room()
	if err != nil {
		return err
	}
	var little *NoRoom
	if floor := store.Spare + size; free < floor {
		little = &NoRoom{free, floor}
	}
	w.update(func(st *Status) { st.NoRoom = little })
	if little != nil {
		return little
	}
	return nil
}

// read makes what is wanted from the file. If ok is false, the file or its share is to
// blame in a way that can pass, so nothing is noted.
func (w *work) read(ctx context.Context, maker Maker, place storage.Place, f catalog.Known, want Want) (r Result, ok bool, err error) {
	opened, err := w.Files.OpenFile(ctx, place, f.Path)
	if err != nil {
		w.trouble(ctx, place, err)
		return r, false, nil
	}
	defer opened.Close()
	if opened.Size != f.Size || !f.SameTime(opened.ModTime) {
		return r, false, nil // the next scan looks at it
	}
	handle, err := opened.Handle()
	if err != nil {
		return r, false, err
	}
	defer handle.Close()
	r, err = maker.Make(ctx, File{Path: opened.Path(), Open: handle, ModTime: opened.ModTime}, want)
	if err != nil {
		if ctx.Err() != nil {
			return r, false, nil
		}
		return r, false, err
	}
	// A share that went away in the middle looks like a broken file.
	err = opened.Unchanged(ctx)
	if err == nil && (r.Failure != "" || r.NoDetails != "") {
		err = w.readable(ctx, place, f.Path)
	}
	if err != nil {
		w.trouble(ctx, place, err)
		return r, false, nil
	}
	if reason := r.Failure; reason != "" || r.NoDetails != "" {
		if reason == "" {
			reason = r.NoDetails
		}
		w.Log.InfoContext(ctx, "a photo or video cannot be read", "path", f.Path, "reason", reason)
	}
	return r, true, nil
}

// readable returns an error if the beginning of a file cannot be read at all.
func (w *work) readable(ctx context.Context, place storage.Place, path string) error {
	opened, err := w.Files.OpenFile(ctx, place, path)
	if err != nil {
		return err
	}
	defer opened.Close()
	block := make([]byte, 1<<20)
	for range 8 {
		if _, err := opened.Read(ctx, block); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
	return nil
}

// trouble notes that a place does not answer, so that nobody waits for it again.
func (w *work) trouble(ctx context.Context, place storage.Place, err error) {
	if ctx.Err() != nil || storage.Why(err) != storage.NoAnswer {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.dead[place.ID] {
		w.dead[place.ID] = true
		w.Log.WarnContext(ctx, "no previews until the next scan, because a share does not answer", "path", place.Path)
	}
}

func (w *work) isDead(place storage.Place) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.dead[place.ID]
}

// keep stores what came of a file, together with that of others.
func (w *work) keep(ctx context.Context, f finished) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.done = append(w.done, f)
	w.update(func(st *Status) {
		if f.again {
			return
		}
		st.Done++
		slug := w.collections[f.collection].Slug
		if i := slices.IndexFunc(st.Collections, func(c CollectionStatus) bool { return c.Collection == slug }); i >= 0 {
			st.Collections[i].Done++
		}
	})
	w.progress.Report()
	if len(w.done) < keepFiles && time.Since(w.stored) < keepFor {
		return nil
	}
	if err := w.store(ctx); err != nil {
		return err
	}
	return w.room(ctx)
}

// store needs w.mu.
func (w *work) store(ctx context.Context) error {
	done := w.done
	w.done, w.stored = nil, time.Now()
	if len(done) == 0 {
		return nil
	}
	// The settings can have changed since the work was planned.
	err := w.Store.WriteTx(ctx, func(q *gen.Queries) error {
		tx := catalog.In(ctx, q)
		allowed, err := collection.PhotoCollections(tx)
		if err != nil {
			return err
		}
		for _, f := range done {
			c := w.collections[f.collection]
			i := slices.IndexFunc(allowed, func(a collection.PhotoCollection) bool { return a.ID == c.ID })
			if f.Details == nil || i < 0 {
				continue
			}
			details := *f.Details
			if !allowed[i].SaveGPS {
				details.WithGPS, details.Position = false, nil
			}
			if err := tx.SetPhotoDetails(c.ID, f.content, details); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	now := time.Now().Unix()
	err = w.Previews.WriteTx(ctx, func(q *previews.Queries) error {
		for _, f := range done {
			c := w.collections[f.collection].ID
			switch {
			case f.want.Px == 0:
			case f.Failure != "":
				if err := q.SetPreviewFailure(ctx, previews.SetPreviewFailureParams{
					Sha256: f.hash[:], CollectionID: c, Px: int64(f.want.Px), Version: Version, MadeAt: now, Failure: &f.Failure,
				}); err != nil {
					return err
				}
			default:
				id, err := q.AddPreviewImage(ctx, f.JPEG)
				if err != nil {
					return err
				}
				if err := q.SetPreview(ctx, previews.SetPreviewParams{
					Sha256: f.hash[:], CollectionID: c, Px: int64(f.want.Px), Version: Version, MadeAt: now, ImageID: &id, Bytes: int64(len(f.JPEG)),
				}); err != nil {
					return err
				}
			}
		}
		return nil
	})
	w.update(func(*Status) { w.left = max(w.left-int64(len(done)), 0) })
	return err
}

// placeOf returns where a path is. The storage folder itself is the first place.
func placeOf(places []storage.Place, path string) storage.Place {
	for _, p := range slices.Backward(places) { // the deepest comes first
		if p.Path == "" || path == p.Path || len(path) > len(p.Path) && path[:len(p.Path)] == p.Path && path[len(p.Path)] == '/' {
			return p
		}
	}
	return storage.Place{}
}
