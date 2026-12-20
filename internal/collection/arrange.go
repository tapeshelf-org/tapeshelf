package collection

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library/checking"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

const (
	// arrangeAtOnce is how many files get another item in one transaction. Other writers
	// wait about a tenth of a second for it.
	arrangeAtOnce = 2000
	// askAgainAfter is when to look whether the job has ended that was in the way.
	askAgainAfter = time.Minute
)

var errChangedAgain = errors.New("the collection has changed again")

// jobInTheWay is the number of a job that works with the items as they are.
type jobInTheWay int64

func (j jobInTheWay) Error() string { return fmt.Sprintf("job %d works on the collection", int64(j)) }

// Arrange puts every file into the item to which it belongs now, after a marker, the
// item depth or the folders of a collection have changed. It returns at once if nothing
// has. A file of an item that a tape has something of stays where it is.
//
// It changes nothing in a collection while a job of it has begun, because the job has a
// list of its items. Run makes up for it after the job. A check has no such list, and one that
// writes a snapshot to another chain is only in the way of the files that are on it.
//
// It goes through all files of such a collection. Only those that change their item are
// written, so that other writers hardly wait.
func (c *Collections) Arrange(ctx context.Context) error {
	inTheWay, err := c.arrange(ctx, "", 0)
	if err != nil || inTheWay != 0 {
		c.arrangeSoon()
	}
	return err
}

// ArrangeFor is Arrange for one collection, and for a job that has begun and is about to
// make its list of items. It returns the number of another job of the collection that is in the
// way, or 0.
func (c *Collections) ArrangeFor(ctx context.Context, id string, job int64) (inTheWay int64, err error) {
	return c.arrange(ctx, id, job)
}

// Run calls Arrange after every change that needs it, until ctx ends.
func (c *Collections) Run(ctx context.Context, log *slog.Logger) {
	for {
		var again <-chan time.Time
		inTheWay, err := c.arrange(ctx, "", 0)
		if err != nil && ctx.Err() == nil {
			log.ErrorContext(ctx, "cannot put the files of the collections into items", "err", err)
		}
		if err != nil || inTheWay != 0 {
			again = time.After(askAgainAfter)
		}
		select {
		case <-ctx.Done():
			return
		case <-c.wake:
		case <-again:
		}
	}
}

// arrangeSoon makes Run look for what has changed.
func (c *Collections) arrangeSoon() {
	select {
	case c.wake <- struct{}{}:
	default: // it will look anyway
	}
}

// arrange does it for the collection only, or for all with "".
func (c *Collections) arrange(ctx context.Context, only string, asking int64) (inTheWay int64, err error) {
	select {
	case c.arranging <- struct{}{}:
		defer func() { <-c.arranging }()
	case <-ctx.Done():
		return 0, ctx.Err()
	}
	blocked := map[int64]bool{}
	for {
		var next *arrangement
		err := c.store.ReadTx(ctx, func(q *gen.Queries) error {
			s, err := c.load(ctx, q)
			if err != nil {
				return err
			}
			at := slices.IndexFunc(s.rows, func(row catalog.Collection) bool {
				return row.ItemsBehind > 0 && !blocked[row.ID] && (only == "" || row.Slug == only)
			})
			if at < 0 {
				return nil
			}
			next = &arrangement{Collections: c, row: s.rows[at], asking: asking}
			settings, err := decode(Kind(next.row.Kind), next.row.Settings)
			if err != nil {
				return err
			}
			root, err := s.tx.ItemFolderAt(next.row.ID, "")
			next.later = settings.newItemsLater()
			next.walk = walk{layout: &s.Layout, items: settings.Items().Depth, mine: next.row.ID, stack: []walkedFolder{{id: root.ID}}}
			return err
		})
		if err != nil || next == nil {
			return inTheWay, err
		}
		err = next.do(ctx)
		other, is := errors.AsType[jobInTheWay](err)
		switch {
		case is:
			blocked[next.row.ID], inTheWay = true, int64(other)
		case errors.Is(err, errChangedAgain): // from the beginning
		case err != nil:
			return 0, fmt.Errorf("arrange the items of %s: %w", next.row.Slug, err)
		}
	}
}

// arrangement puts the files of one collection into their items.
type arrangement struct {
	*Collections
	walk
	row    catalog.Collection
	later  bool   // a file that is in no item yet gets one that is kept for later
	asking int64  // the job that has asked, or 0
	after  string // the last name in the folder that is visited, to go on from there
	moves  []catalog.Misplaced
	moved  bool // something has changed
}

func (a *arrangement) do(ctx context.Context) error {
	if err := a.store.ReadTx(ctx, func(q *gen.Queries) error { return a.allowed(ctx, q) }); err != nil {
		return err
	}
	err := a.run(ctx, a.store, a.visit, func() error {
		if len(a.moves) < arrangeAtOnce && len(a.stack) > 0 {
			return nil
		}
		return a.move(ctx)
	})
	if a.moved {
		defer a.publish(a.row.Slug)
	}
	if err != nil {
		return err
	}
	return a.store.WriteTx(ctx, func(q *gen.Queries) error {
		current, err := catalog.In(ctx, q).ItemsCurrent(a.row.ID, a.row.ItemsBehind)
		if err == nil && !current {
			err = errChangedAgain
		}
		return err
	})
}

// visit collects the files of a folder that are in the wrong item.
func (a *arrangement) visit(tx catalog.Tx, f walkedFolder) (done bool, err error) {
	var item int64
	if f.level.item != nil {
		item = *f.level.item
	}
	limit := arrangeAtOnce - len(a.moves)
	files, err := tx.Misplaced(f.id, item, a.after, limit)
	if err != nil {
		return false, err
	}
	a.moves = append(a.moves, files...)
	if len(files) < limit {
		a.after = ""
		return true, nil
	}
	if len(files) > 0 {
		a.after = files[len(files)-1].Name
	}
	return false, nil
}

// move stores what visit has collected, unless it can be wrong by now.
func (a *arrangement) move(ctx context.Context) error {
	if len(a.moves) == 0 {
		return nil
	}
	err := a.store.WriteTx(ctx, func(q *gen.Queries) error {
		if err := errors.Join(a.allowed(ctx, q), a.unlisted(ctx, q)); err != nil {
			return err
		}
		return catalog.In(ctx, q).PutIntoItems(a.row.ID, a.moves, a.later)
	})
	if err == nil {
		a.moved, a.moves = true, a.moves[:0]
	}
	return err
}

// allowed says whether the files may get other items now.
func (a *arrangement) allowed(ctx context.Context, q *gen.Queries) error {
	rows, err := catalog.In(ctx, q).Collections()
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(rows, func(row catalog.Collection) bool { return row.ID == a.row.ID && row.ItemsBehind == a.row.ItemsBehind }) {
		return errChangedAgain
	}
	jobs, err := job.OfCollection(ctx, q, a.row.Slug)
	for _, j := range jobs {
		// These two can wait for a tape or an answer for weeks, and nothing new of the collection
		// may wait for them. unlisted looks at the second one.
		if j.Started && j.ID != a.asking && j.Kind != checking.Name && j.Kind != SnapshotCopyJob {
			return jobInTheWay(j.ID)
		}
	}
	return err
}

// unlisted says whether the files can leave the items in which they are. They cannot if a job has
// begun with one of these. One that writes a snapshot to another chain is hardly ever in the way:
// the first chain has its files, and what a tape has stays in its item.
func (a *arrangement) unlisted(ctx context.Context, q *gen.Queries) error {
	var from []int64
	for _, f := range a.moves {
		if f.Item != 0 && !slices.Contains(from, f.Item) {
			from = append(from, f.Item)
		}
	}
	writers, err := job.WritersOf(ctx, q, from)
	for _, w := range writers {
		if w.Begun && w.ID != a.asking {
			return jobInTheWay(w.ID)
		}
	}
	return err
}

// itemsIn returns for the folders of one source which item their files belong to, with
// the markers that the catalog has now. Folders are named by their paths.
type itemsIn struct {
	tx         catalog.Tx
	collection int64
	depth      int
	known      map[string]pathLevel
}

type pathLevel struct {
	level[string]
	id int64 // in the catalog, or 0
}

func (i *itemsIn) level(source, folder string) (pathLevel, error) {
	if l, ok := i.known[folder]; ok {
		return l, nil
	}
	var l pathLevel
	if folder == source {
		f, err := i.tx.ItemFolderAt(i.collection, folder)
		if err != nil {
			return l, err
		}
		l = pathLevel{enter(nil, folder, f.Marked, i.depth), f.ID}
	} else {
		above, err := i.level(source, parent(folder))
		if err != nil {
			return l, err
		}
		f, err := i.tx.ItemFolder(above.id, folder[strings.LastIndexByte(folder, '/')+1:])
		if err != nil {
			return l, err
		}
		l = pathLevel{enter(&above.level, folder, f.Marked, i.depth), f.ID}
	}
	i.known[folder] = l
	return l, nil
}

// of returns the item of a file directly in a folder of a source.
func (i *itemsIn) of(source, folder, name string) (string, error) {
	if name == catalog.Marker {
		return folder, nil // also before the catalog has it
	}
	l, err := i.level(source, folder)
	if err != nil || l.item == nil {
		return join(folder, name), err
	}
	return *l.item, nil
}
