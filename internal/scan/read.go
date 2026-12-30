package scan

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/filemeta"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
)

const (
	// blockSize is how much is read at once. A cancel and a job are noticed between
	// two blocks.
	blockSize = 1 << 20
	// lookEvery is how often a reader asks whether a job has begun, and waitFor how
	// often it asks whether the job has ended.
	lookEvery = 2 * time.Second
	waitFor   = 5 * time.Second
	// keepFor and keepFiles are when hashes get into the catalog, so that little is
	// lost when the server stops.
	keepFor   = 10 * time.Second
	keepFiles = 500
)

var (
	// errInterrupted means that a job needs the disk.
	errInterrupted = errors.New("something else needs the disk")
	nothing        = catalog.SHA256(sha256.Sum256(nil))
)

// files calls yield for every file that has to be read, until it returns false. Each
// disk goes through all of them and takes its own, so no list has to be in memory.
type files func(ctx context.Context, yield func(catalog.Known) bool) error

// reader reads the files of one disk.
type reader struct {
	*Scanner
	places []*place // of all disks
	layout *collection.Layout
	writer *writer
	block  []byte
	// types means that the user wants the type of each file.
	types  bool
	looked time.Time
	// exact means that only a file with the size and time in the catalog is read.
	exact bool
	// waits is called when a job stops the reading, and with 0 when it goes on.
	waits func(job int64)
	// failed is called for a file that cannot be read.
	failed func(p *place, f catalog.Known, err error)
	done   func(f catalog.Known)
	// scans means that a scan waits for the files, which then says where it is.
	scans bool
}

// read reads the files that are on the disk of the reader.
func (r *reader) read(ctx context.Context, disk string, list files) error {
	kept := time.Now()
	var problem error
	err := list(ctx, func(f catalog.Known) bool {
		p := placeOf(r.places, parent(f.Path))
		if p.Disk != disk || !readable(p, r.layout, f) {
			return true
		}
		found, err := r.hash(ctx, p, f)
		switch {
		case ctx.Err() != nil:
			problem = context.Cause(ctx)
		case err != nil:
			if why := storage.Why(err); why == storage.NoAnswer {
				p.dead = true // nobody else uses the place, because it is on this disk
			}
			r.failed(p, f, err)
		default:
			problem = r.writer.found(ctx, f.Collection, found)
		}
		r.done(f)
		if problem == nil && (r.writer.count >= keepFiles || time.Since(kept) >= keepFor) {
			problem = r.writer.flush(ctx)
			kept = time.Now()
		}
		return problem == nil
	})
	if err == nil {
		err = problem
	}
	if err == nil {
		err = r.writer.flush(ctx)
	}
	return err
}

// readable says whether a file is on a mount that can be read, and still in a folder
// of its collection. One that has failed already is not tried again in the same scan.
func readable(p *place, layout *collection.Layout, f catalog.Known) bool {
	source, ok := layout.Owner(parent(f.Path))
	return !p.skip && !p.dead && !p.failed[f.ID] && ok && source.Collection == f.Collection
}

// hash reads a file, again from the beginning if a job interrupts it.
func (r *reader) hash(ctx context.Context, p *place, f catalog.Known) (catalog.Found, error) {
	if f.Size == 0 && f.Content == 0 {
		return catalog.Found{Path: f.Path, ModTime: f.ModTime(), SHA256: &nothing}, nil
	}
	for {
		if err := r.wait(ctx); err != nil {
			return catalog.Found{}, err
		}
		found, err := r.hashOnce(ctx, p, f)
		if !errors.Is(err, errInterrupted) {
			return found, err
		}
	}
}

func (r *reader) hashOnce(ctx context.Context, p *place, f catalog.Known) (catalog.Found, error) {
	if r.scans {
		r.enter(p.Disk, parent(f.Path))
	}
	file, err := r.Files.OpenFile(ctx, p.Place, f.Path)
	if err != nil {
		return catalog.Found{}, err
	}
	defer file.Close()
	if r.exact && (file.Size != f.Size || !f.SameTime(file.ModTime)) {
		return catalog.Found{}, storage.ErrChanged
	}
	if r.block == nil {
		r.block = make([]byte, blockSize)
	}
	hash := sha256.New()
	var head []byte
	var read int64
	for read <= file.Size {
		if busy, err := r.busy(ctx); err != nil {
			return catalog.Found{}, err
		} else if busy {
			return catalog.Found{}, errInterrupted
		}
		n, err := file.Read(ctx, r.block)
		if err == io.EOF {
			break
		}
		if err != nil {
			r.block = nil // a call that hangs may still write to it
			return catalog.Found{}, err
		}
		if r.scans {
			r.news(p.Disk)
		}
		hash.Write(r.block[:n])
		if r.types && len(head) < filemeta.HeadSize {
			head = append(head, r.block[:min(n, filemeta.HeadSize-len(head))]...)
		}
		read += int64(n)
	}
	if err := file.Check(ctx); err != nil {
		return catalog.Found{}, err
	}
	sum := catalog.SHA256(hash.Sum(nil))
	return catalog.Found{Path: f.Path, Size: file.Size, ModTime: file.ModTime, SHA256: &sum, Type: filemeta.TypeOf(head)}, nil
}

// busy says whether something else needs the disk. It asks only every two seconds.
func (r *reader) busy(ctx context.Context) (bool, error) {
	if time.Since(r.looked) < lookEvery {
		return false, nil
	}
	job, err := r.Busy(ctx)
	if err != nil {
		return false, err
	}
	if job != 0 || r.Files.Measuring() {
		return true, nil
	}
	r.looked = time.Now()
	return false, nil
}

// wait returns when nothing else needs the disk.
func (r *reader) wait(ctx context.Context) error {
	waited := false
	for {
		busy, err := r.busy(ctx)
		if err != nil || !busy {
			if waited {
				r.waits(0)
			}
			return err
		}
		job, err := r.Busy(ctx)
		if err != nil {
			return err
		}
		if waited = true; r.scans {
			for _, p := range r.places { // the time until the job has ended is no silence of a disk
				r.leave(p.Disk)
			}
		}
		r.waits(job)
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-time.After(waitFor):
		}
	}
}

// readNeeded reads the files that cannot be judged without their content.
func (r *run) readNeeded(ctx context.Context) error {
	defer func() { r.touched = nil }() // a second try notes its own
	sizes, err := r.missingSizes(ctx)
	if err != nil {
		return err
	}
	slices.Sort(r.touched)
	needed := func(ctx context.Context, yield func(catalog.Known) bool) error {
		for ids := range slices.Chunk(r.touched, pageSize) {
			list, err := r.Catalog.KnownByID(ctx, ids)
			if err != nil {
				return err
			}
			slices.SortFunc(list, func(a, b catalog.Known) int { return cmp.Compare(a.ID, b.ID) })
			for _, f := range list {
				if !yield(f) {
					return nil
				}
			}
		}
		if len(sizes) == 0 {
			return nil
		}
		return r.unread(ctx, func(f catalog.Known) bool {
			_, needed := slices.BinarySearch(sizes, f.Size)
			return !needed || yield(f)
		})
	}
	var total catalog.Amount
	if err := needed(ctx, func(f catalog.Known) bool {
		if readable(r.placeOf(parent(f.Path)), &r.layout, f) {
			total.Add(catalog.Amount{Files: 1, Bytes: f.Size})
		}
		return true
	}); err != nil || total.Files == 0 {
		return err
	}
	r.update(func(s *Status) {
		s.State, s.ToRead = Reading, s.Read // what a place still had to read when it stopped answering is in total now
		s.ToRead.Add(total)
	})
	return eachDisk(ctx, r.places, func(ctx context.Context, places []*place) error {
		defer r.leave(places[0].Disk)
		reader := reader{
			scans: true, Scanner: r.Scanner, places: r.places, layout: &r.layout, writer: newWriter(r.Scanner, r.id), types: r.keep.Type,
			waits: func(job int64) { r.update(func(s *Status) { s.WaitsForJob = job }) },
			failed: func(p *place, f catalog.Known, err error) {
				source, _ := r.layout.Owner(parent(f.Path))
				r.regionOf(source, p).broken = true
				p.failed[f.ID] = true
				shown := r.absolute(f.Path)
				reason, message := explain(shown, storage.Why(err))
				if errors.Is(err, storage.ErrChanged) {
					reason, message = Changed, shown+" was changed while it was read. The next scan looks again."
				}
				p.problems.add(shown, reason, message)
			},
			done: func(f catalog.Known) {
				r.update(func(s *Status) { s.Read.Add(catalog.Amount{Files: 1, Bytes: f.Size}) })
			},
		}
		return reader.read(ctx, places[0].Disk, needed)
	})
}

// unread goes through the files in collections that nobody has read.
func (s *Scanner) unread(ctx context.Context, yield func(catalog.Known) bool) error {
	var last catalog.Known
	for {
		page, err := s.Catalog.Unread(ctx, last, pageSize)
		if err != nil {
			return err
		}
		for _, f := range page {
			if !yield(f) {
				return nil
			}
		}
		if len(page) < pageSize {
			return nil
		}
		last = page[len(page)-1]
	}
}

// readRest reads the files that nobody has read yet, so that their hash is known
// when it is needed. One that cannot be read waits for the next scan.
func (s *Scanner) readRest(ctx context.Context) error {
	files, bytes, err := s.Catalog.CountUnread(ctx)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.status.Unread = catalog.Amount{Files: files, Bytes: bytes}
	scan := s.lastID
	s.mu.Unlock()
	if files == 0 {
		return nil
	}
	layout, err := s.Layout(ctx)
	if err != nil {
		return err
	}
	keep, err := s.Keep(ctx)
	if err != nil {
		return err
	}
	found, err := s.Files.Places(ctx)
	if err != nil {
		return err
	}
	var places []*place
	for _, p := range found {
		one := newPlace(p, time.Now())
		one.skip = p.Kind == storage.Cloud
		places = append(places, one)
	}
	progress := events.NewProgress(s.Bus, events.ScanProgress{})
	return eachDisk(ctx, places, func(ctx context.Context, on []*place) error {
		var since catalog.Amount // since the last batch
		w := newWriter(s, scan)
		w.after = func(int64, catalog.Changes) {
			s.mu.Lock()
			s.status.Unread.Add(catalog.Amount{Files: -since.Files, Bytes: -since.Bytes})
			s.mu.Unlock()
			since = catalog.Amount{}
			progress.Report()
		}
		reader := reader{
			Scanner: s, places: places, layout: &layout, writer: w, exact: true, types: keep.Type,
			waits: func(int64) {},
			failed: func(p *place, f catalog.Known, err error) {
				since.Add(catalog.Amount{Files: -1, Bytes: -f.Size}) // it stays unread
				s.Log.InfoContext(ctx, "a new file cannot be read now; the next scan looks again", "path", s.absolute(f.Path), "err", err)
			},
			done: func(f catalog.Known) { since.Add(catalog.Amount{Files: 1, Bytes: f.Size}) },
		}
		return reader.read(ctx, on[0].Disk, s.unread)
	})
}
