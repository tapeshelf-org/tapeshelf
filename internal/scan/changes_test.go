package scan

import (
	"fmt"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/settings"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// tapeWritten is what a job does when it has written files of the NAS to a tape.
func (r *rig) tapeWritten() {
	r.t.Helper()
	ctx := r.t.Context()
	r.must(r.store.WriteTx(ctx, func(q *gen.Queries) error {
		tapes, err := q.ListTapes(ctx)
		if err != nil {
			return err
		}
		t := tapes[0]
		return q.SetTape(ctx, gen.SetTapeParams{ID: t.ID, Copy: t.Copy, WrittenAt: new(time.Now().Unix()), Condition: t.Condition, Version: t.Version})
	}))
}

// changes describes the list of changes, such as "new a/x never", and checks that the
// sums say the same. Two entries are in each page.
func (r *rig) changes() string {
	r.t.Helper()
	ctx := r.t.Context()
	var all []string
	var sums collection.Amounts
	items := map[int64]bool{}
	for _, f := range catalogtest.All(r.t, 2, func(p paging.Request) (paging.Page[collection.ChangedFile], error) {
		return r.collections.ChangedFiles(ctx, collection.ChangeFilter{}, p)
	}) {
		one := catalog.Amount{Files: 1, Bytes: f.Size}
		what := string(f.Kind)
		switch f.Kind {
		case catalog.NewOrChanged:
			sums.NewOrChanged.Add(one)
			items[f.Item] = true
			if what = "new"; f.Changed {
				what = "changed"
			}
		case catalog.MovedAway:
			sums.Moved.Add(one)
		case catalog.Gone:
			sums.Deleted.Add(one)
			if f.TapeState != collection.Saved {
				sums.Unsaved.Add(one)
			}
		}
		line := what + " " + r.relative(f.Path)
		if f.MovedTo != "" {
			line += " to " + r.relative(f.MovedTo)
		}
		all = append(all, line+" "+string(f.TapeState))
	}
	sums.Items = int64(len(items))
	c, err := r.collections.Changes(ctx)
	r.must(err)
	if c.Amounts != sums {
		r.t.Errorf("the sums are %+v, but the list has %+v", c.Amounts, sums)
	}
	return strings.Join(all, ", ")
}

func (r *rig) relative(path string) string {
	r.t.Helper()
	path, ok := strings.CutPrefix(path, r.root+"/")
	if !ok {
		r.t.Errorf("%s is not below %s", path, r.root)
	}
	return path
}

// Each case begins with the files a/x to a/z on a tape and a/new on none, which was
// found by the same scan. In some, a scan finds something more before that tape is
// written the last time.
func TestWhatChanged(t *testing.T) {
	t.Parallel()
	const fresh = "new a/new never"
	for name, c := range map[string]struct {
		do     func(r *rig)
		want   string
		before func(r *rig)
	}{
		"nothing":     {do: func(r *rig) {}, want: fresh},
		"a new file":  {do: func(r *rig) { r.write("a/b/n=n") }, want: fresh + ", new a/b/n never"},
		"touched":     {do: func(r *rig) { r.touch("a/x", time.Now()) }, want: fresh},
		"changed":     {do: func(r *rig) { r.write("a/x=x has changed") }, want: fresh + ", changed a/x older_version"},
		"written yet": {do: func(r *rig) { r.archive("a/new") }, want: ""},
		"new, then changed before it was written": {do: func(r *rig) {
			r.write("a/new=other")
		}, want: fresh},
		"changed and changed back": {do: func(r *rig) {
			r.write("a/x=x has changed")
			r.scan()
			r.write("a/x=x x x")
		}, want: fresh},
		"moved": {do: func(r *rig) { r.rename("a/x", "a/x2") }, want: fresh + ", moved a/x to a/x2 saved"},
		"moved before it was written": {do: func(r *rig) {
			r.rename("a/new", "a/new2")
		}, want: "new a/new2 never, moved a/new to a/new2 never"},
		"moved and changed at once": {do: func(r *rig) {
			r.remove("a/x")
			r.write("a/x2=x x x and more")
		}, want: fresh + ", new a/x2 never, deleted a/x saved"},
		"moved, then changed": {do: func(r *rig) {
			r.rename("a/x", "a/x2")
			r.scan()
			r.write("a/x2=x has changed")
		}, want: fresh + ", changed a/x2 older_version, moved a/x to a/x2 saved"},
		"moved twice": {do: func(r *rig) {
			r.rename("a/x", "a/x2")
			r.scan()
			r.rename("a/x2", "a/x3")
		}, want: fresh + ", moved a/x2 to a/x3 saved, moved a/x to a/x2 saved"},
		"moved and moved back": {do: func(r *rig) {
			r.rename("a/x", "a/x2")
			r.scan()
			r.rename("a/x2", "a/x")
		}, want: fresh + ", moved a/x2 to a/x saved"},
		"a moved folder": {do: func(r *rig) {
			r.rename("a/sub", "a/other")
		}, want: fresh + ", moved a/sub/y to a/other/y saved, moved a/sub/z to a/other/z saved", before: func(r *rig) {
			r.mkdir("a/sub")
			r.rename("a/y", "a/sub/y")
			r.rename("a/z", "a/sub/z")
		}},
		"deleted": {do: func(r *rig) { r.remove("a/x", "a/new") }, want: "deleted a/new never, deleted a/x saved"},
		"changed, then deleted before it was written": {do: func(r *rig) {
			r.write("a/x=x has changed")
			r.scan()
			r.remove("a/x")
		}, want: fresh + ", deleted a/x older_version"},
		"deleted and back": {do: func(r *rig) {
			r.remove("a/x", "a/new")
			r.scan()
			r.write("a/x=x x x", "a/new=new")
		}, want: fresh},
		"deleted and back with another content": {do: func(r *rig) {
			r.remove("a/x")
			r.scan()
			r.write("a/x=x has changed")
		}, want: fresh + ", changed a/x older_version"},
		"later scans hide nothing": {do: func(r *rig) {
			r.remove("a/x")
			r.rename("a/y", "a/y2")
			r.scan()
			r.scan()
		}, want: fresh + ", moved a/y to a/y2 saved, deleted a/x saved"},
		"a tape hides what was known before": {do: func(r *rig) {
			r.remove("a/z")
		}, want: fresh + ", deleted a/z saved", before: func(r *rig) {
			r.remove("a/x")
			r.rename("a/y", "a/y2")
		}},
		"a tape written during a scan hides nothing of it": {do: func(r *rig) {
			r.remove("a/x")
			r.nas.onList = func(string) { r.tapeWritten() }
		}, want: fresh + ", deleted a/x saved"},
		"a share that does not answer": {do: func(r *rig) {
			r.remove("a/x")
			r.fault("a", syscall.ETIMEDOUT)
		}, want: fresh},
		"a folder that is suddenly empty": {do: func(r *rig) { r.remove("a/x", "a/y", "a/z", "a/new") }, want: fresh},
		"a folder that left the collection": {do: func(r *rig) {
			r.write("a/b/n=n")
			r.scan()
			_, err := r.collections.SetExclusions(r.t.Context(), []string{r.root + "/a/b"})
			r.must(err)
		}, want: fresh},
		"a cancelled scan": {do: func(r *rig) {
			r.remove("a/x")
			r.write("a/later=n", "a/b/n=n")
			r.nas.onList = func(path string) {
				if path == "a/b" {
					_, err := r.Cancel(r.t.Context())
					r.must(err)
				}
			}
		}, want: fresh},
	} {
		t.Run(name, func(t *testing.T) {
			test(t, func(r *rig) {
				r.write("a/x=x x x", "a/y=y y", "a/z=z z z z", "a/new=new")
				r.scan()
				r.archive("a/x", "a/y", "a/z")
				if c.before != nil {
					c.before(r)
					r.scan()
				}
				time.Sleep(time.Second)
				r.tapeWritten()
				time.Sleep(time.Minute)
				c.do(r)
				r.scan()
				if got := r.changes(); got != c.want {
					t.Errorf("the changes are\n%s, want\n%s", got, c.want)
				}
			})
		})
	}
}

// The answer says how old the picture of each collection is.
func TestChangesSayWhatIsOutOfDate(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.write("a/x=x", "b/y=y", "free/cloud/z=z", "free/f=12345", "loose=1")
		r.source("second", "b")
		r.mount("b", "share b", storage.Network)
		r.mount("free/cloud", "cloud", storage.Cloud)
		changes := func() *collection.NASChanges {
			c, err := r.collections.Changes(r.t.Context())
			r.must(err)
			return c
		}
		c := changes()
		if c.ScannedAt != nil || c.Collections[0].ScannedAt != nil || len(c.NotInCollection.Folders) != 0 {
			t.Errorf("before the first scan: %+v", c)
		}
		first := time.Now()
		r.scan()
		time.Sleep(time.Hour)
		r.unmount("b")
		r.remove("b/y")
		second := time.Now()
		if s := r.scan(); s.Result != Incomplete {
			t.Fatalf("the scan is %s", s.Result)
		}
		c = changes()
		if !c.ScannedAt.Equal(second.Truncate(time.Second)) || !c.Collections[0].ScannedAt.Equal(*c.ScannedAt) || !c.Collections[1].ScannedAt.Equal(first.Truncate(time.Second)) {
			t.Errorf("scanned at %v, the collections at %v and %v; want %v and the second one at %v", c.ScannedAt, c.Collections[0].ScannedAt, c.Collections[1].ScannedAt, second, first)
		}
		if c.Deleted.Files != 0 {
			t.Errorf("%+v are deleted on a share that is gone", c.Deleted)
		}
		// Nobody has asked for the cloud mount. free has the rest.
		var free []string
		for _, f := range c.NotInCollection.Folders {
			free = append(free, fmt.Sprintf("%s=%d", strings.TrimPrefix(f.Path, r.root), f.Amount.Bytes))
		}
		if want := []string{"/free=5"}; !slices.Equal(free, want) {
			t.Errorf("not in a collection: %q, want %q", free, want)
		}
		if loose := c.NotInCollection.Loose; loose != (catalog.Amount{Files: 1, Bytes: 1}) {
			t.Errorf("directly in the storage folder: %+v", loose)
		}
		_, err := r.Start(r.t.Context(), Options{IncludeCloud: true})
		r.must(err)
		settle()
		if c = changes(); c.NotInCollection.Amount != (catalog.Amount{Files: 3, Bytes: 7}) || len(c.NotInCollection.Folders) != 1 {
			t.Errorf("with the cloud mount: %+v", c.NotInCollection)
		}
	})
}

// A later copy knows only what the first copy had, even if a scan has found changes since.
// Once the first copy no longer counts, the next counting copy supplies the boundary.
func TestWhatChangedSinceTheFirstCountingCopy(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		t := r.t
		ctx := r.t.Context()
		cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + t.TempDir()})
		r.must(err)
		current, err := settings.Open(ctx, cfg, r.store)
		r.must(err)
		lib := library.New(r.store, events.New(), current)
		usage := tape.Usage{Capacity: 1000, Free: 900}
		format := func(copy int) (formatted library.Tape) {
			t.Helper()
			r.must(lib.Change(ctx, func(tx *library.Tx) error {
				job := int64(copy)
				if _, err := tx.Reserve(job, library.Target{Collection: "all", Volume: 1, Copy: copy}); err != nil {
					return err
				}
				begun, err := tx.Begin(job, tape.Tape{Cartridge: fmt.Sprint("cartridge", copy), Generation: 5})
				if err != nil {
					return err
				}
				formatted, err = tx.Formatted(job, tape.VolumeInfo{UUID: fmt.Sprint("volume", copy), Barcode: begun.Barcode}, usage)
				return err
			}))
			return formatted
		}
		r.write("a/x=x", "a/y=yy", "a/z=zzz")
		r.scan()
		first := format(1)
		r.tape = first.Row
		r.archive("a/x", "a/y", "a/z")
		var copies []catalog.Written
		for _, path := range []string{"a/x", "a/y", "a/z"} {
			f := r.file(path)
			at := f.Locations[0]
			copies = append(copies, catalog.Written{Partition: at.Partition, Block: at.Block, Size: at.Size, CopyOf: at.TapeFile})
		}
		time.Sleep(time.Second)
		written := time.Now().Truncate(time.Second)
		r.must(lib.Change(ctx, func(tx *library.Tx) error {
			if err := tx.Written(first.ID, usage); err != nil {
				return err
			}
			return tx.Fill(first.ID)
		}))
		time.Sleep(time.Second)
		r.rename("a/x", "a/x2")
		r.remove("a/y")
		r.scan()
		time.Sleep(time.Second)
		second := format(2)
		ids, err := r.Catalog.RecordWritten(ctx, second.Row, 2, time.Now(), copies)
		r.must(err)
		r.must(r.Catalog.Verified(ctx, ids, time.Now()))
		copied := time.Now().Truncate(time.Second)
		r.must(lib.Change(ctx, func(tx *library.Tx) error {
			if err := tx.Written(second.ID, usage); err != nil {
				return err
			}
			return tx.Fill(second.ID)
		}))
		// A later scan must not hide these changes either.
		time.Sleep(time.Second)
		r.scan()
		if got := r.changes(); got != "moved a/x to a/x2 saved, deleted a/y saved" {
			t.Errorf("after copy 2: %s", got)
		}
		changes, err := r.collections.Changes(ctx)
		r.must(err)
		if since := changes.Collections[0].Since; since == nil || !since.Equal(written) {
			t.Errorf("changes count since %v, want copy 1 at %v", since, written)
		}

		r.must(lib.Change(ctx, func(tx *library.Tx) error { return tx.Lose(first.ID) }))
		if got := r.changes(); got != "" {
			t.Errorf("after copy 1 was lost: %s", got)
		}
		changes, err = r.collections.Changes(ctx)
		r.must(err)
		if since := changes.Collections[0].Since; since == nil || !since.Equal(copied) {
			t.Errorf("changes count since %v, want the first counting copy at %v", since, copied)
		}
	})
}

// Equal content on the NAS is still two waiting files until a tape has it.
func TestWhatChangedCountsWaitingDuplicates(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		t := r.t
		r.write("a/x=same", "a/y=same")
		r.scan()
		if got := r.changes(); got != "new a/x never, new a/y never" {
			t.Errorf("waiting duplicates: %s", got)
		}
		changes, err := r.collections.Changes(r.t.Context())
		r.must(err)
		want := collection.Amounts{NewOrChanged: catalog.Amount{Files: 2, Bytes: 8}, Items: 2}
		if changes.Amounts != want || changes.Collections[0].Amounts != want {
			t.Errorf("waiting duplicates: total %+v, collection %+v, want %+v", changes.Amounts, changes.Collections[0].Amounts, want)
		}
	})
}
