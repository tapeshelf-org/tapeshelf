package archiving

import (
	"context"
	"errors"
	"iter"
	"slices"
	"sync"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/filemeta"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/pack"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/pipeline"
)

// unit is what becomes one file on the tape: a file or a pack. It is the source that the
// pipeline gets, so that it comes back with the result.
type unit struct {
	pipeline.Source
	pack  *pack.Pack // nil for a file of its own
	piece *piece     // of a file that is larger than a tape, otherwise nil
	item  itemOnList
	// files has one file, or the members of the pack.
	files []waiting
	// before is how much of the list was dealt with before the item, and upto how much is
	// after this unit.
	before, upto job.Amount
	last         bool // of its item
}

func (u *unit) bytes() int64 {
	if u.pack != nil {
		return u.pack.Size()
	}
	if u.piece != nil {
		return u.piece.length
	}
	return u.files[0].Size
}

// itemOnList is an item and its place in the list of the job, from 1 on.
type itemOnList struct {
	n    int
	id   int64
	path string
}

// waiting is a file that has to be written.
type waiting struct {
	collection.ItemFile
	sha256 *catalog.SHA256 // nil while nobody has read it
	details
	tried bool // once already, in vain
}

// walk reads the list of the job and the files of its items, one item after the other, and
// turns them into units. It runs on a goroutine of the pipeline, ahead of the tape.
type walk struct {
	w        *work
	from, to int     // items of the list; the first one is from + 1
	pieces   []*unit // of a file that is larger than a tape; they come first
	rules    collection.ItemRules
	folders  []string // of the collection, below the storage folder
	keep     filemeta.Keep
	names    *ontape.Names
	room     int64 // how many bytes may still be written
	// origin is from work.origins.
	origin func(file string) (from string, stage bool)

	upto job.Amount

	mu sync.Mutex
	// seen are the contents that are on the way, with true once a file has given them, and others the files
	// that were passed over because of one that has not yet. See stand_in.go.
	seen   map[catalog.SHA256]bool
	others map[catalog.SHA256][]failed

	err error // why the walk has ended early
	// dropped is the first item that has no room any more, or 0.
	dropped int
	ahead   map[string]itemOnList // the units that have no result yet, by their names
}

const atOnce = 1000

// units returns what has to be written. After them, result says whether that was all.
func (l *walk) units(ctx context.Context) iter.Seq[pipeline.File] {
	return func(yield func(pipeline.File) bool) {
		if !l.hand(l.pieces, yield) {
			return
		}
		for n := l.from; n < l.to; {
			rows, err := l.w.run.Items(ctx, n, min(atOnce, l.to-n))
			if err != nil || len(rows) == 0 {
				l.fail(err)
				return
			}
			for _, id := range rows {
				n++
				more, err := l.item(ctx, n, id, yield)
				if err != nil || !more {
					l.fail(err)
					return
				}
			}
		}
	}
}

func (l *walk) fail(err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err != nil && l.err == nil {
		l.err = storeError{err}
	}
}

// result returns why the walk has ended early, and the first item without room.
func (l *walk) result() (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.dropped, l.err
}

func (l *walk) item(ctx context.Context, n int, id int64, yield func(pipeline.File) bool) (more bool, err error) {
	before := l.upto
	path, files, err := l.w.filesOf(ctx, l.folders, l.keep, id)
	if err != nil {
		return false, err
	}
	item := itemOnList{n, id, path}
	var left []waiting
	for _, f := range files {
		if f.held || l.passOver(failed{f.waiting, item, before}) {
			l.upto.Files, l.upto.Bytes = l.upto.Files+1, l.upto.Bytes+f.Size
			continue
		}
		left = append(left, f.waiting)
	}
	units, err := l.split(item, left)
	if err != nil {
		return false, err
	}
	var size int64
	for i, u := range units {
		u.before, u.last = before, i == len(units)-1
		size += u.bytes()
	}
	// The plan has chosen the items for this very tape. This is for files that have grown
	// since, so that the item stays whole.
	if l.room -= size; l.room < 0 {
		l.room += size
		l.mu.Lock()
		l.dropped = n
		for content, all := range l.others { // the next tape gets the item as a whole
			l.others[content] = slices.DeleteFunc(all, func(f failed) bool { return f.item.n == n })
		}
		l.mu.Unlock()
		return false, nil
	}
	return l.hand(units, yield), nil
}

// hand gives units to the pipeline.
func (l *walk) hand(units []*unit, yield func(pipeline.File) bool) (more bool) {
	for _, u := range units {
		name := l.name(u)
		l.mu.Lock()
		l.ahead[name] = u.item
		l.mu.Unlock()
		from, stage := l.origin(u.files[0].Path)
		if !yield(pipeline.File{Name: name, Source: u, From: from, Stage: stage, Files: len(u.files)}) {
			return false
		}
	}
	return true
}

// finished says that there is a result for a name.
func (l *walk) finished(name string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.ahead, name)
}

// itemOf returns the item of a unit without a result.
func (l *walk) itemOf(name string) (itemOnList, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	item, ok := l.ahead[name]
	return item, ok
}

func (l *walk) name(u *unit) string {
	if u.pack != nil {
		return l.names.Pack(u.item.path)
	}
	if u.piece != nil {
		return l.names.Part(u.files[0].Path, u.piece.offset)
	}
	return l.names.File(u.files[0].Path)
}

// split makes units of files of one item.
func (l *walk) split(item itemOnList, files []waiting) (units []*unit, err error) {
	known := make(map[int64]waiting, len(files))
	all := make([]collection.ItemFile, len(files))
	for i, f := range files {
		all[i], known[f.ID] = f.ItemFile, f
	}
	packs, single := l.rules.Split(item.path, all)
	add := func(u *unit, files []collection.ItemFile) {
		u.item = item
		for _, f := range files {
			u.files = append(u.files, known[f.ID])
			l.upto.Files, l.upto.Bytes = l.upto.Files+1, l.upto.Bytes+f.Size
		}
		u.upto = l.upto
		units = append(units, u)
	}
	for _, files := range packs {
		members := make([]pack.Member, len(files))
		for i, f := range files {
			d := known[f.ID].details
			members[i] = pack.Member{Name: f.Path, Size: f.Size, Source: d.source(l.w.source(l.w.disk(known[f.ID]))), Owner: d.owner, Attributes: d.attributes}
		}
		p, err := pack.New(members)
		if err != nil {
			return nil, err
		}
		add(&unit{Source: p, pack: p}, files)
	}
	for _, f := range single {
		add(&unit{Source: known[f.ID].source(l.w.source(l.w.disk(known[f.ID])))}, []collection.ItemFile{f})
	}
	return units, nil
}

// fileOfItem is a file that no tape has for certain.
type fileOfItem struct {
	waiting
	held bool // it is on the tape of the job, but was not read back yet
}

// filesOf returns the files of an item that wait, with the details in keep. An item that does not exist any more has
// none.
func (w *work) filesOf(ctx context.Context, folders []string, keep filemeta.Keep, id int64) (path string, files []fileOfItem, err error) {
	if err := w.chainBefore(ctx); err != nil {
		return "", nil, err
	}
	item, err := w.Catalog.Item(ctx, id)
	if err != nil {
		return "", nil, ignoreGone(err)
	}
	// The number of an item that is gone can belong to a new one.
	if !slices.ContainsFunc(folders, func(folder string) bool { return within(item.Path, folder) }) {
		return "", nil, nil
	}
	for page := (paging.Request{Limit: atOnce}); ; {
		some, err := w.Catalog.ItemFiles(ctx, id, page)
		if err != nil {
			return "", nil, ignoreGone(err)
		}
		var in map[int64]bool
		if w.p.snapshot {
			if in, err = w.Catalog.InSnapshot(ctx, w.c.Snapshot.ID, some.Items); err != nil {
				return "", nil, err
			}
		}
		for _, f := range some.Items {
			needed, held := w.needs(f)
			if f.NAS != catalog.Present || !needed || w.p.snapshot && !in[f.ID] {
				continue
			}
			d := detailsOf(f, keep)
			files = append(files, fileOfItem{
				waiting{collection.ItemFile{ID: f.ID, Path: f.Path, Size: f.Size, Extra: d.extra(f.Path)}, f.SHA256, d, false}, held,
			})
		}
		if some.Next == "" {
			return item.Path, files, nil
		}
		page.Cursor = some.Next
	}
}

// needs says whether a file that is on the NAS has to be on the tape of the job. held means that
// it is there, and only was not read back yet. For a snapshot, an earlier tape of the chain does as well.
// Call chainBefore first.
func (w *work) needs(f catalog.File) (needed, held bool) {
	if !w.p.snapshot {
		return catalog.Copies(f.Size, f.Locations) == 0, f.HeldBy(w.c.Row)
	}
	needed = true
	for _, l := range f.Locations {
		if w.c.Snapshot.Full && l.Job != w.run.ID {
			continue
		}
		if l.Tape == w.c.Row {
			needed, held = needed && !l.Readable, held || l.VerifiedAt == nil
		} else if slices.Contains(w.before, l.Tape) {
			needed = needed && !l.Readable // and nobody reads back there what was not
		}
	}
	return needed, held
}

// disk is the source of a file. One for a snapshot is only written as it was when the snapshot
// was frozen.
func (w *work) disk(f waiting) pipeline.Disk {
	d := w.file(f.Path)
	if w.p.snapshot {
		d.Expect = pipeline.Stamp{Size: f.Size, ModTime: f.modTime}
	}
	return d
}

// ignoreGone takes a fault.NotFound for no error.
func ignoreGone(err error) error {
	if f, ok := errors.AsType[*fault.Error](err); ok && f.Code == fault.NotFound {
		return nil
	}
	return err
}
