package archiving

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"iter"
	"maps"
	"path"
	"slices"
	"sync/atomic"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/buffer"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/filemeta"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/words"
	"github.com/tapeshelf-org/tapeshelf/internal/library/worktape"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/pack"
	"github.com/tapeshelf-org/tapeshelf/internal/pipeline"
	"github.com/tapeshelf-org/tapeshelf/internal/plan"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

func (w *work) write(ctx context.Context) (out job.Outcome, err error) {
	if w.c.Volume == 0 {
		return job.End(job.StepPlan), nil // the last call has decided to plan again
	}
	if w.c.End != "" {
		return job.End(), nil // the last call has met the end of the tape
	}
	if w.c.Without {
		if !w.c.Listed {
			return w.without() // nothing of this job is on the tape
		}
		return w.finishWithout()
	}
	if none, err := w.missing(ctx); none.is() || err != nil {
		return w.orUnreachable(ctx, none, err)
	}
	if out, ready, err := w.waitForPreviews(ctx); !ready || err != nil {
		return out, err
	}
	if leaves, err := w.leavesOpen(ctx); leaves || err != nil {
		return job.End(job.StepPlan), err
	}
	known, err := w.announcements(ctx)
	if err != nil {
		return job.Outcome{}, err
	}
	s, err := w.Settings(ctx)
	if err != nil {
		return job.Outcome{}, storeError{err}
	}
	w.fills = worktape.SpoolOptions(s.Writing, w.toWrite(known))
	v, out, err := w.mount(ctx, tape.ReadWrite)
	if v == nil {
		return w.refused(ctx, out, err)
	}
	defer func() { out, err = w.unmount(ctx, v, out, err) }()
	if err := w.adopt(ctx, v, known); err != nil {
		return job.Outcome{}, err
	}
	if !w.c.Listed {
		list := w.list
		if w.p.snapshot {
			list = w.listSnapshot
		}
		again, err := list(ctx, v)
		if err != nil {
			return job.Outcome{}, err
		}
		if again {
			w.c = w.c.planAgain()
			return job.End(job.StepPlan), w.save(nil)
		}
	}
	if w.c.Rewrite == toRewrite {
		if err := w.relist(ctx, v); err != nil {
			return job.Outcome{}, err
		}
	}
	t, err := w.newWriting(ctx, v)
	if err != nil {
		return job.Outcome{}, err
	}
	return t.all(ctx)
}

// toWrite is how many bytes the next mount is going to get, as far as anybody knows, besides those
// that were announced.
func (w *work) toWrite(known []announced) int64 {
	if w.c.Rewrite == toRewrite {
		return 0
	}
	left := w.c.Expects
	if w.c.Listed {
		left = w.c.Total.Bytes - w.c.Done.Bytes
	}
	for _, a := range known {
		left -= a.Size
	}
	return left
}

// unmount ends the step write.
func (w *work) unmount(ctx context.Context, v *mounted, out job.Outcome, err error) (job.Outcome, error) {
	ended := v.End(ctx, err)
	if w.c.End == damaged {
		// The tape takes no index any more. What counts was synced before.
		w.Log.InfoContext(ctx, "a damaged tape was unmounted", "job", w.run.ID, "err", ended)
		return out, err
	}
	return w.refused(ctx, out, ended)
}

// refused deals with an error of the step write. A tape that refuses something besides a file, such
// as to let go of one, is like one that takes no file: the job is done with it, and goes on with
// another.
func (w *work) refused(ctx context.Context, out job.Outcome, err error) (job.Outcome, error) {
	_, opening := errors.AsType[unopened](err)
	_, told := errors.AsType[*fault.Error](err)
	_, storing := errors.AsType[storeError](err)
	if opening || told || storing || ctx.Err() != nil || !errors.Is(err, tape.ErrMedia) && !errors.Is(err, tape.ErrNoSpace) {
		return out, err
	}
	w.Log.WarnContext(ctx, "a tape cannot be written any more", "job", w.run.ID, "tape", w.c.Tape, "err", err)
	if err := w.log("The drive could not write on %s any more. Nothing more is written to it.", w.c.Tape); err != nil {
		return job.Outcome{}, err
	}
	w.c.End = damaged
	return job.End(), w.save(nil)
}

// list makes the list of the job. The plan is asked once more, because only now the volume
// says how much room it has. From then on the list stays: a choice leaves alone what is on it,
// and what else changes is for the next job. again means that the job has to plan once more,
// because a file that is larger than a tape has changed since.
func (w *work) list(ctx context.Context, v *mounted) (again bool, err error) {
	usage, err := v.Usage()
	if err != nil {
		return false, err
	}
	tapes := w.tapesHere(nil)
	tapes.Leave = w.c.Leave
	tapes.Usage = map[int]tape.Usage{w.c.Volume: usage}
	// What was enough to begin is enough, also if somebody has deleted a file since.
	planned, err := w.Collections.Plan(ctx, w.p.Collection, tapes, true)
	if err != nil {
		return false, err
	}
	if planned.Collection.State == collection.Stopped {
		return false, whyNot(planned, w.p)
	}
	var items []int64
	toRead := false               // something is there that only has to be read back
	elsewhere := map[int64]bool{} // items that go to another tape
	for _, p := range planned.Plan.Volumes {
		if p.Number != w.c.Volume {
			for _, id := range p.Items {
				elsewhere[id] = true
			}
			continue
		}
		items, w.c.Keeps = p.Items, p.Keeps
		if p.Part != nil && p.Part.Length == 0 {
			toRead = true
		} else if p.Part != nil {
			if w.c.Part, err = w.partOf(ctx, p.Part); w.c.Part == nil || err != nil {
				return err == nil, err
			}
			items = itemsOf(planned, &p)
		}
	}
	if err := w.dropHalves(ctx, v, elsewhere); err != nil {
		return false, err
	}
	if n := len(planned.Plan.TooLarge); n > 0 {
		if err := w.log("%s of %s cannot be written, because no tape has room for it as a whole.", words.Count(n, "item"), planned.Collection.Name); err != nil {
			return false, err
		}
	}
	if len(items) == 0 && !toRead && len(planned.Plan.Volumes)+len(planned.Plan.TooLarge) > 0 {
		// Otherwise it would look as if everything was done.
		text := fmt.Sprintf("Nothing of what waits in %s fits on %s, which has room for %s.", planned.Collection.Name, w.c.Tape, words.Size(usage.Free))
		files, err := w.Catalog.FilesOnTapes(ctx)
		if err != nil {
			return false, storeError{err}
		}
		if plan.Empty(usage.Capacity, usage.Free, files[w.c.Row]) {
			if w.c.Dropped != w.c.Volume {
				return true, w.noRoom(usage)
			}
			return false, failure(nil, "%s A larger item depth or a .tapeshelf-item file in the folders inside it makes smaller items.", text)
		}
		// The tape has less room than the registry says, for example because a job that was
		// cancelled has met its end. This one brings the tape to an end, the catalog learns
		// how much room there is, and the next volume gets the rest.
		if err := w.log("%s It waits for the next tape.", text); err != nil {
			return false, err
		}
	}
	w.c.Listed, w.c.Items, w.c.Total = true, len(items), job.Amount{}
	// Only now somebody knows how large the tape is, so there can be more of them.
	_, w.c.Count = w.c.tapes(&planned.Plan, w.p.Force)
	if err := w.run.SetTapeCount(len(w.c.Before)+1, w.c.Count); err != nil {
		return false, storeError{err}
	}
	return false, w.save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		whole := items
		if w.c.Part != nil {
			w.c.Total, whole = w.c.Part.amount(), items[1:]
		}
		if err := w.addWaiting(ctx, q, whole); err != nil {
			return nil, err
		}
		return nil, w.run.SetItems(ctx, q, items, true)
	})
}

// addWaiting adds what waits of some items to the total of the job.
func (w *work) addWaiting(ctx context.Context, q *gen.Queries, items []int64) error {
	for _, id := range items {
		item, err := q.GetItem(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		w.c.Total.Files += item.WaitingFiles
		w.c.Total.Bytes += item.WaitingBytes
	}
	return nil
}

// dropHalves takes off the tape what a cancelled job has written of items that have no room
// there any more as a whole. Nobody has read it back, so it does not count. Otherwise it
// would from now on, and the other half would go to another tape.
func (w *work) dropHalves(ctx context.Context, v *mounted, elsewhere map[int64]bool) error {
	s, err := w.newSources(ctx)
	if err != nil {
		return err
	}
	halves := map[int64]bool{} // the items that were looked at
	var ids []int64
	var names []string
	var at *worktape.Places
	err = w.unverified(ctx, func(u catalog.Unverified, _ []catalog.PackedFile) (err error) {
		if !elsewhere[u.Item] || u.Part() {
			return nil
		}
		if _, known := halves[u.Item]; !known {
			_, files, err := w.filesOf(ctx, s.folders, filemeta.Keep{}, u.Item)
			if err != nil {
				return storeError{err}
			}
			halves[u.Item] = slices.ContainsFunc(files, func(f fileOfItem) bool { return !f.held })
		}
		if !halves[u.Item] {
			return nil
		}
		if at == nil {
			if at, err = worktape.PlacesOf(ctx, v); err != nil {
				return err
			}
		}
		ids = append(ids, u.ID)
		if f, ok := at.Find(u.Recorded, u.Path); ok {
			names = append(names, f.Path)
		}
		return nil
	})
	if err != nil || len(ids) == 0 {
		return err
	}
	err = w.takeOff(v, names)
	if err != nil && !errors.Is(err, tape.ErrMedia) {
		return err
	}
	// Also if they stay there: such a tape is closed now, and the items go on another one.
	return errors.Join(err, w.forget(ids))
}

// writing is one call of the step write with a mounted volume.
type writing struct {
	*work
	ctx     context.Context // for the log
	v       *mounted
	list    *walk
	sources sources
	options pipeline.Options
	every   int64 // bytes between two syncs
	// capacity is that of the tape.
	capacity int64
	// given means that the file which is larger than a tape was given up.
	given bool

	// pending are the units since the last interval, and bytes is their size. intervals are those
	// that are announced, the first one first.
	pending   []announced
	bytes     int64
	intervals []interval
	// waits is how many files are in both, and most how many may be there with a spool.
	waits, most int
	// stale means that the rows of the job in the table announced_files are of no use any more.
	stale bool
	usage tape.Usage // when the volume was asked the last time
	// at is the last unit that has a result.
	at *unit
	// again are files that could not be written and that one more try may help. A file
	// that changes all the time gets no more than that.
	again []failed
	// coming are those of the next try, and lost the ones for which another file can stand in, see stand_in.go.
	// held is the first of all.
	coming []failed
	lost   []lost
	held   *failed
	retry  bool         // the list is dealt with, and this is one more try
	left   []itemOnList // of the files that this call has given up

	completed int64 // what the pipeline counts as complete in its present call
	written   int64 // by this call, and how long that took without the syncs
	began     time.Time
	syncing   time.Duration

	// from is how much was done when the call began, and moved changes with each piece that comes
	// from the NAS. Both are for a spool.
	from  int64
	moved atomic.Int64
}

// finished is a unit on the tape.
type finished struct {
	u      *unit
	name   string // on the tape
	size   int64
	source pipeline.Stamp
	sha256 [32]byte
	// members of the pack that are in it; files has their numbers in u.files.
	members []pack.Result
	files   []int
}

// changed says whether a file has another size or time than the last scan has found. A file
// that is larger than a tape has its own rules, see hash.go.
func (f *finished) changed() bool {
	if f.u.piece != nil {
		return false
	}
	if f.u.pack == nil {
		return f.size != f.u.files[0].Size || !f.source.ModTime.Equal(f.u.files[0].modTime)
	}
	for i, m := range f.members {
		if of := f.u.files[f.files[i]]; m.Size != of.Size || !m.Source.ModTime.Equal(of.modTime) {
			return true
		}
	}
	return false
}

// failed is a file that is not on the tape.
type failed struct {
	waiting
	item   itemOnList
	before job.Amount
}

func (w *work) newWriting(ctx context.Context, v *mounted) (*writing, error) {
	c, err := w.Collections.Get(ctx, w.p.Collection)
	if err != nil {
		return nil, err
	}
	s, err := w.Settings(ctx)
	if err != nil {
		return nil, storeError{err}
	}
	usage, err := v.Usage()
	if err != nil {
		return nil, err
	}
	t := &writing{
		work: w, ctx: ctx, v: v, capacity: usage.Capacity, usage: usage, most: cmp.Or(w.mostAnnounced, mostAnnounced), began: time.Now(),
		from: w.c.Done.Bytes,
	}
	if t.sources, err = w.newSources(ctx); err != nil {
		return nil, err
	}
	if t.options, err = w.options(ctx, w.StagingDir, v.known.Generation); err != nil {
		return nil, err
	}
	always := s.Writing.StageAlways.Value
	if v.Spool != nil {
		t.options, always = v.Spool.Options(t.options), nil
		v.Spool.From(w.c.Done)
	}
	t.every = plan.SyncEvery(usage.Capacity, int64(s.Writing.SyncEveryGB.Value)*1e9)
	names, err := ontape.NamesAfter(ctx, v)
	if err != nil {
		return nil, err
	}
	if err := w.skipLacking(ctx, names); err != nil {
		return nil, err
	}
	from := w.c.Next
	if w.c.Part != nil {
		from = max(from, 1) // the first item has pieces
	}
	t.list = &walk{
		w: w, from: from, to: w.c.Items, upto: w.c.Done, rules: c.Settings.Items(), folders: t.sources.folders, keep: filemeta.KeepOf(s.Catalog), names: names,
		room: usage.Free - w.c.Keeps, seen: map[catalog.SHA256]bool{}, others: map[catalog.SHA256][]failed{}, ahead: map[string]itemOnList{},
	}
	if t.list.origin, err = w.origins(ctx, always); err != nil {
		return nil, err
	}
	t.options.Progress, t.options.Meter = t.progress, &pipeline.Meter{}
	return t, nil
}

// skipLacking leaves numbers free for the versions that the tape lacks and that are newer than what it has of the
// same file. A tape to which a collection has moved can lack some, and somebody can add them later; see
// relay/versions.go. What this job writes is newer than all of them.
func (w *work) skipLacking(ctx context.Context, names *ontape.Names) error {
	all, err := w.Catalog.SeveralVersions(ctx, w.c.Row)
	if err != nil {
		return storeError{err}
	}
	name := func(f catalog.OneOfSeveral) string {
		if f.Part {
			return ontape.PartOf(f.Path, f.PartOffset)
		}
		return f.Path
	}
	newest := map[string]int64{}
	for _, f := range all {
		if !f.Lacks {
			newest[name(f)] = max(newest[name(f)], f.N)
		}
	}
	for _, f := range all {
		if f.Lacks && f.N > newest[name(f)] {
			names.Skip(name(f))
		}
	}
	return nil
}

// tell hands over how steadily the files have come since the last time. With a spool, that is no
// matter: the tape has waited for nothing.
func (t *writing) tell(ctx context.Context) {
	if flows := t.options.Meter.Take(); t.Flows != nil && t.v.Spool == nil {
		t.Flows.Keep(ctx, t.run.ID, buffer.Tape{Generation: t.v.known.Generation, Capacity: t.capacity}, flows)
	}
}

// goneError ends the pipeline because the files of the NAS are not there.
type goneError struct{ gone }

func (e goneError) Error() string { return e.Why }

// all writes everything, and then says what follows.
func (t *writing) all(ctx context.Context) (job.Outcome, error) {
	defer t.tell(ctx) // also after an error
	t.show(0)
	err := t.pieces(ctx)
	if err == nil {
		t.options.Total = max(0, t.c.Total.Bytes-t.list.upto.Bytes)
		err = t.pipe(ctx, t.list.units(ctx))
		t.options.Total = 0
	}
	dropped := 0
	if err == nil {
		if dropped, err = t.list.result(); err == nil && dropped > 0 && t.p.snapshot {
			if t.stays, err = t.chainGoesOn(ctx); err == nil && !t.stays {
				return t.end(ctx, t.clear(ctx))
			}
			// The list stays as it is until the end of the tape is stored too. Otherwise an interruption
			// in between would leave these files out of the snapshot.
		} else if err == nil && dropped > 0 {
			left, what := t.c.Items-dropped+1, "They wait"
			if left == 1 {
				what = "It waits"
			}
			err = t.log("%s did not fit on %s any more. %s for the next tape.", words.Count(left, "item"), t.c.Tape, what)
			t.c.Items = dropped - 1
		}
	}
	if err == nil && t.held != nil && t.v.Spool != nil {
		// After this, only a file of another try can have no room on the tape.
		err = t.flush(ctx, false)
	}
	if err == nil && t.held != nil {
		err = t.tryAgain(ctx)
	}
	if err == nil {
		err = t.flush(ctx, true)
	}
	if err == nil && t.stays {
		return t.end(ctx, t.log("%s has no room for all of the snapshot. What is there stays, and the rest goes on the next tape of the chain.", t.c.Tape))
	}
	if err == nil && (t.given || dropped > 0 && t.c.Dropped != t.c.Volume) {
		again, err := t.hasRoom(ctx)
		if err != nil {
			return job.Outcome{}, err
		}
		if again {
			if dropped > 0 {
				t.c.Dropped = t.c.Volume // once is enough, whatever the plan says then
			}
			t.c = t.c.planAgain()
			return job.End(job.StepPlan), t.save(nil)
		}
	}
	return t.end(ctx, err)
}

// end stores what can be stored after an error and says what follows.
func (t *writing) end(ctx context.Context, err error) (job.Outcome, error) {
	_, storing := errors.AsType[storeError](err)
	reached, isGone := errors.AsType[goneError](err)
	_, ofTape := errors.AsType[*pipeline.TapeError](err)
	if i, ok := errors.AsType[interrupted](err); ok {
		return t.end(ctx, i.error)
	}
	switch {
	case err == nil:
		return job.End(), nil
	case storing:
	case errors.Is(err, pipeline.ErrStopped):
		if err := t.leave(ctx); err != nil {
			return t.end(ctx, err) // the tape can end here as well as at any other file
		}
		return job.Pause(), nil
	case ctx.Err() != nil:
		// What is written must not be written again, so the sync is worth the wait.
		return job.Outcome{}, errors.Join(ctx.Err(), t.leave(ctx))
	case isGone:
		if err := t.flush(ctx, false); err != nil {
			return t.end(ctx, err)
		}
		return t.unreachable(ctx, reached.gone)
	case !ofTape && errors.Is(err, pipeline.ErrUnreachable):
		// A read hangs, so nothing more can be read either.
		near := t.around()
		none, err := t.sources.gone(ctx, near)
		if err != nil {
			return job.Outcome{}, errors.Join(err, t.flush(ctx, false))
		}
		if !none.is() {
			none = gone{path.Dir(path.Join(t.StorageDir, shown(near))), "A file could not be read for a long time, so the disk or the share does not answer. Look at it."}
		}
		if err := t.flush(ctx, false); err != nil {
			return t.end(ctx, err)
		}
		return t.unreachable(ctx, none)
	case errors.Is(err, tape.ErrNoSpace):
		if err = t.full(ctx, err); err == nil {
			return job.End(), nil
		}
		if !errors.Is(err, tape.ErrNoSpace) && !errors.Is(err, tape.ErrMedia) {
			return job.Outcome{}, err
		}
		return t.broken(ctx, err) // not even the index fits
	case errors.Is(err, tape.ErrMedia):
		return t.broken(ctx, err)
	}
	return job.Outcome{}, err
}

// around is a path near the one that hangs.
func (t *writing) around() string {
	if t.at != nil {
		return t.at.files[0].Path
	}
	return t.sources.folders[0]
}

// pipe writes units until something is in the way.
func (t *writing) pipe(ctx context.Context, files iter.Seq[pipeline.File]) error {
	t.completed = 0
	write := func(ctx context.Context) error {
		_, err := t.pipeline(t.drive.Info().Serial).Write(ctx, t.v, files, t.options, func(r pipeline.Result) error { return t.done(ctx, r) })
		return err
	}
	if t.v.Spool != nil {
		return t.v.Spool.Fill(ctx, &t.moved, write)
	}
	defer worktape.Written(t.run)
	return write(ctx)
}

// tryAgain reads the files that have failed a second time, and lets others stand in for those that fail for good.
func (t *writing) tryAgain(ctx context.Context) error {
	t.retry = true
	for {
		if err := t.standIn(); err != nil {
			return err
		}
		if len(t.coming) == 0 {
			break
		}
		files := t.coming
		t.coming = nil
		if err := t.pipe(ctx, t.unitsOf(files)); err != nil {
			return err
		}
		if _, err := t.list.result(); err != nil {
			return err
		}
	}
	if t.stays {
		return nil // the next tape tries all of it once more
	}
	for _, f := range t.missed() {
		if err := t.giveUpOn(f.failed, f.reason); err != nil {
			return err
		}
	}
	return nil
}

// unitsOf returns units of files that are read apart from the list.
func (t *writing) unitsOf(all []failed) iter.Seq[pipeline.File] {
	byItem := map[int][]failed{}
	for _, f := range all {
		byItem[f.item.n] = append(byItem[f.item.n], f)
	}
	l := t.list
	return func(yield func(pipeline.File) bool) {
		for _, n := range slices.Sorted(maps.Keys(byItem)) {
			files := make([]waiting, len(byItem[n]))
			for i, f := range byItem[n] {
				files[i] = f.waiting
			}
			units, err := l.split(byItem[n][0].item, files)
			if err != nil {
				l.fail(err)
				return
			}
			for _, u := range units {
				u.before, u.upto = l.w.c.Total, l.w.c.Total // they were counted before
			}
			if !l.hand(units, yield) {
				return
			}
		}
	}
}

// done is told what came of each unit.
func (t *writing) done(ctx context.Context, r pipeline.Result) error {
	u := r.File.Source.(*unit)
	t.at = u
	t.list.finished(r.File.Name)
	f := finished{u: u, name: r.File.Name, size: r.Size, source: r.Source, sha256: r.SHA256}
	if u.piece != nil {
		if counts, err := t.pieceDone(ctx, u, r); !counts || err != nil {
			return err
		}
	} else if u.pack == nil {
		if err := t.look(ctx, u, 0, r.Err, r.Source); err != nil {
			return err
		}
		if r.Err == nil {
			if err := t.gave(u, 0, r.SHA256); err != nil {
				return err
			}
		}
	} else {
		for i, m := range u.pack.Results(r) {
			if err := t.look(ctx, u, i, m.Err, m.Source); err != nil {
				return err
			}
			if m.Err == nil {
				if err := t.gave(u, i, m.SHA256); err != nil {
					return err
				}
				f.members, f.files = append(f.members, m), append(f.files, i)
			}
		}
	}
	if r.Err == nil {
		if err := t.run.Solved(); err != nil {
			return storeError{err}
		}
		a := f.announced()
		t.pending, t.waits = append(t.pending, a), t.waits+a.files()
		t.bytes += r.Size
		t.completed += r.Size
		t.written += r.Size
	}
	if t.v.Spool != nil {
		t.v.Spool.Handed(u.upto)
	}
	t.show(0)
	return t.wrote(ctx)
}

// announced is what has to be known of a unit until it is recorded.
func (f *finished) announced() announced {
	return announced{
		Name: f.name, ModTime: f.source.ModTime, Written: f.written(tape.Position{}),
		item: f.u.item, before: f.u.before, piece: f.u.piece != nil, changed: f.changed(),
	}
}

// look decides what happens to a file after an error.
func (t *writing) look(ctx context.Context, u *unit, i int, why error, source pipeline.Stamp) error {
	f := u.files[i]
	none, err := t.sources.look(ctx, f.Path, why)
	switch {
	case err != nil:
		return err
	case none.is():
		return goneError{none}
	case why == nil:
		return nil
	}
	reason, more := reasonOf(why)
	if more && !f.tried {
		if source.Size > 0 {
			f.Size = source.Size
		}
		f.tried = true
		again := failed{f, u.item, u.before}
		t.again, t.coming = append(t.again, again), append(t.coming, again)
		t.hold(again)
		return nil
	}
	if noted, err := t.lose(failed{f, u.item, u.before}, reason); noted || err != nil {
		return err
	}
	return t.giveUpOn(failed{f, u.item, u.before}, reason)
}

// giveUpOn leaves a file out for good and says why.
func (t *writing) giveUpOn(f failed, reason string) error {
	t.left = append(t.left, f.item)
	n := len(t.left)
	if t.p.snapshot {
		if slices.Contains(t.c.Told, f.ID) {
			return nil // an earlier call has tried it too
		}
		n = len(t.c.Told) + 1
	}
	if n > maxTold {
		return nil
	} else if n == maxTold {
		reason += ". There are more such files"
	}
	if t.p.snapshot { // the next tape can still get it, so the log says it when the snapshot is complete
		t.c.Told, t.c.Tried = append(t.c.Told, f.ID), append(t.c.Tried, lacking{f.Path, reason})
		return nil
	}
	return t.log("“%s” was not written and goes on waiting. %s.", shown(f.Path), reason)
}

// maxTold is how many files get a line in the log, because that has not room for all.
const maxTold = 20

// reasonOf says why a file was not written, and whether one more try may help.
func reasonOf(err error) (reason string, more bool) {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "It is not there any more", false
	case errors.Is(err, fs.ErrPermission):
		return "tapeshelf may not read it", false
	case errors.Is(err, pipeline.ErrNotRegular):
		return "It is not a file any more", false
	case errors.Is(err, tape.ErrInvalidPath), errors.Is(err, fs.ErrExist):
		return "The tape does not take its name", false
	case errors.Is(err, errOther):
		return "Its content is not what the last scan has read, although its size and its time are the same", true
	case errors.Is(err, pipeline.ErrChanged):
		return "It was changed while it was read", true
	case errors.Is(err, pipeline.ErrStaging):
		return "The staging folder did not keep it", true
	}
	return "It could not be read", true
}

// written is how the catalog records a unit.
func (f *finished) written(at tape.Position) catalog.Written {
	w := catalog.Written{Partition: at.Partition, Block: at.Block, Size: f.size, Name: catalog.NameOnTape(f.name, "")}
	if f.u.pack == nil {
		w.Name = catalog.NameOnTape(f.name, f.u.files[0].Path)
	}
	if p := f.u.piece; p != nil {
		whole := f.u.files[0]
		w.Content = &catalog.WrittenContent{File: whole.ID, Size: whole.Size, ModTime: f.source.ModTime, SHA256: *whole.sha256}
		w.PartOffset, w.PartSHA256, w.HashState = p.offset, (*catalog.SHA256)(&f.sha256), p.state
		return w
	}
	if f.u.pack == nil {
		w.Content = &catalog.WrittenContent{File: f.u.files[0].ID, Size: f.size, ModTime: f.source.ModTime, SHA256: f.sha256, Type: f.u.files[0].kind.get()}
		return w
	}
	w.Pack = &catalog.WrittenPack{Item: f.u.item.id}
	for i, m := range f.members {
		of := f.u.files[f.files[i]]
		w.Pack.Members = append(w.Pack.Members, catalog.PackMember{
			WrittenContent: catalog.WrittenContent{File: of.ID, Size: m.Size, ModTime: m.Source.ModTime, SHA256: m.SHA256, Type: of.kind.get()},
			Offset:         m.Offset,
		})
	}
	return w
}

// stillKnown leaves out what the catalog has no entry for any more, because a folder was
// taken out of the collection meanwhile. On the tape, it is something unknown.
func stillKnown(ctx context.Context, q *gen.Queries, all []catalog.Written) ([]catalog.Written, error) {
	there := func(file int64) (bool, error) {
		_, err := q.GetFile(ctx, file)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return err == nil, err
	}
	var known []catalog.Written
	for _, w := range all {
		if w.Content != nil {
			if ok, err := there(w.Content.File); err != nil {
				return nil, err
			} else if ok {
				known = append(known, w)
			}
			continue
		}
		if _, err := q.GetItem(ctx, w.Pack.Item); errors.Is(err, sql.ErrNoRows) {
			continue
		} else if err != nil {
			return nil, err
		}
		var members []catalog.PackMember
		for _, m := range w.Pack.Members {
			if ok, err := there(m.File); err != nil {
				return nil, err
			} else if ok {
				members = append(members, m)
			}
		}
		if len(members) > 0 {
			w.Pack = &catalog.WrittenPack{Item: w.Pack.Item, Members: members}
			known = append(known, w)
		}
	}
	return known, nil
}

// full ends the writing at the end of the tape, which came earlier than the plan has
// expected. The items before the last one stay. That one waits as a whole for the next
// tape, so what this tape has of it is taken off again, or at least does not count. Only a
// file that is larger than a tape goes on there after its last complete piece.
func (t *writing) full(ctx context.Context, cause error) error {
	if t.p.snapshot {
		if stays, err := t.chainGoesOn(ctx); err != nil {
			return err
		} else if !stays {
			return t.clear(ctx)
		}
	}
	missing, err := t.settle(ctx, true)
	if err != nil {
		return err
	}
	item, begun := t.unfinished(cause)
	next, done := t.place(false)
	if missing != nil && !t.retry && (!begun || missing.item.n <= item.n) {
		// The spool was ahead of the tape.
		item, begun = missing.item, true
		if !missing.piece {
			next, done = item.n-1, missing.before
		}
	}
	var items []itemOnList
	if begun {
		items = append(items, item)
	}
	ids, names, err := t.remains(ctx, items)
	if err != nil {
		return err
	}
	kept := t.pending[:0:0]
	for _, f := range t.pending {
		if begun && f.item.n == item.n && !t.isPart(item) {
			names = append(names, f.Name)
		} else {
			kept = append(kept, f)
		}
	}
	t.pending = kept
	if err := t.announce(); err != nil {
		return err
	}
	if err := t.takeOff(t.v, names); err != nil {
		return err
	}
	if err := t.logEnd(item, begun, "%s was full earlier than expected."); err != nil {
		return err
	}
	if n := len(t.intervals); n > 0 {
		t.intervals[n-1].next, t.intervals[n-1].done = next, done
	} else {
		t.intervals = []interval{{next: next, done: done}}
	}
	return t.record(false, ids, noSpace)
}

// takeOff removes files from the tape that do not count. A tape that is full to its last block
// can refuse that. The files stay there then, and the caller takes them out of the catalog all
// the same, so to everybody they are something unknown. Such a tape takes nothing more, also no
// new manifest.
func (w *work) takeOff(v tape.Volume, names []string) error {
	for i, name := range names {
		err := v.Remove(name)
		if errors.Is(err, tape.ErrNoSpace) {
			stay, what := words.Count(len(names)-i, "file"), "stay on it and do not count"
			if len(names)-i == 1 {
				what = "stays on it and does not count"
			}
			if err := w.log("%s is so full that nothing can be deleted from it any more. %s that should go %s.", w.c.Tape, stay, what); err != nil {
				return err
			}
			break
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return v.Sync()
}

// broken ends the writing on a tape that takes nothing more, not even an index. What the
// last sync has put on it is there. The items that are not complete wait for another tape,
// and nobody looks for what this one has of them.
func (t *writing) broken(ctx context.Context, cause error) (job.Outcome, error) {
	item, begun := t.unfinished(cause)
	var items []itemOnList
	if begun {
		items = append(items, item)
	}
	if t.v.Spool != nil {
		// These had their sync.
		if err := t.collect(); err != nil {
			return job.Outcome{}, err
		}
	}
	// The sync never came for these, so their items may be incomplete too.
	lost := func(files []announced) {
		for _, f := range files {
			if n := len(items); (n == 0 || items[n-1] != f.item) && !slices.Contains(items, f.item) {
				items = append(items, f.item)
			}
		}
	}
	for _, i := range t.intervals {
		for _, r := range i.rows {
			lost(r.files)
		}
	}
	lost(t.pending)
	if len(items) > 0 {
		item, begun = slices.MinFunc(items, func(a, b itemOnList) int { return a.n - b.n }), true
	}
	ids, _, err := t.remains(ctx, items)
	if err != nil {
		return job.Outcome{}, err
	}
	t.pending, t.intervals = nil, nil
	t.Log.WarnContext(ctx, "a tape cannot be written any more", "job", t.run.ID, "tape", t.c.Tape, "err", cause)
	if err := t.logEnd(item, begun, "The drive could not write on %s any more."); err != nil {
		return job.Outcome{}, err
	}
	t.c.End = damaged
	return job.End(), t.save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		return nil, errors.Join(catalog.In(ctx, q).Forget(ids), q.DeleteAnnouncedFilesOfJob(ctx, t.run.ID))
	})
}

func (t *writing) logEnd(item itemOnList, begun bool, what string) error {
	text := fmt.Sprintf(what, t.c.Tape) + " Nothing more is written to it."
	if !t.retry {
		// These get no second try on this tape.
		for _, f := range t.again {
			if !begun || f.item.n < item.n {
				t.c.Left++
			}
		}
	}
	if !t.p.snapshot { // the next tape tries all of that once more
		here := len(t.left)
		for _, f := range t.missed() {
			if begun && f.item.n >= item.n {
				continue
			}
			if err := t.giveUpOn(f.failed, f.reason); err != nil {
				return err
			}
			t.c.Left++
			t.c.leave(f.item.id)
		}
		t.left = t.left[:here] // they are counted
	}
	if begun && t.isPart(item) {
		text += fmt.Sprintf(" The rest of “%s” and everything after it waits for the next tape.", shown(item.path))
	} else if begun {
		text += fmt.Sprintf(" “%s” and everything after it waits for the next tape.", shown(item.path))
	}
	return t.log("%s", text)
}

// unfinished returns the item of the unit that has met an error of the tape.
func (t *writing) unfinished(cause error) (itemOnList, bool) {
	if t.retry {
		// The others of its files are there. This one waits, like a file that could not be
		// read.
		return itemOnList{}, false
	}
	if e, ok := errors.AsType[*pipeline.TapeError](cause); ok && e.Name != "" {
		if item, ok := t.list.itemOf(e.Name); ok {
			return item, true
		}
	}
	if t.at != nil { // it was a sync
		return t.at.item, true
	}
	return itemOnList{}, false
}

// remains returns what the catalog has of some items on this tape and was not read back yet,
// with the names on the tape. It leaves out the pieces of a file that is larger than a tape. The
// items go to the next tape, also those with a file that has changed since the last scan.
func (t *writing) remains(ctx context.Context, items []itemOnList) (ids []int64, names []string, err error) {
	t.c.Leave = slices.DeleteFunc(t.c.Leave, func(id int64) bool {
		return slices.ContainsFunc(items, func(item itemOnList) bool { return item.id == id })
	})
	items = slices.DeleteFunc(slices.Clone(items), t.isPart)
	if len(items) == 0 {
		return nil, nil, nil
	}
	of := map[int64]bool{}
	for _, item := range items {
		_, files, err := t.filesOf(ctx, t.sources.folders, filemeta.Keep{}, item.id)
		if err != nil {
			return nil, nil, storeError{err}
		}
		for _, f := range files {
			of[f.ID] = true
		}
	}
	at, err := worktape.PlacesOf(ctx, t.v)
	if err != nil && !errors.Is(err, tape.ErrMedia) {
		return nil, nil, err
	}
	err = t.unverified(ctx, func(u catalog.Unverified, members []catalog.PackedFile) error {
		if !of[u.File] && !slices.ContainsFunc(members, func(m catalog.PackedFile) bool { return of[m.File] }) {
			return nil
		}
		ids = append(ids, u.ID)
		if at != nil {
			if f, ok := at.Find(u.Recorded, u.Path); ok {
				names = append(names, f.Path)
			}
		}
		return nil
	})
	return ids, names, err
}

// progress is told what the pipeline does.
func (t *writing) progress(p pipeline.Progress) {
	t.moved.Store(p.Bytes)
	t.alive(t.ctx)
	more := max(0, p.Bytes-t.completed)
	if t.v.Spool != nil {
		t.v.Spool.Seen(p)
	} else {
		worktape.Buffered(t.run, p, t.reached().Bytes+more)
	}
	t.show(more)
	if p.Phase == pipeline.Staging {
		t.run.Detail("Copying slow files to the staging folder first, " + t.item())
	}
}

// show tells the user how far the job is. more is what is there of the next unit.
func (t *writing) show(more int64) {
	done := t.reached()
	if s := t.v.Spool; s != nil {
		done, more = s.Gotten(done, more)
		if t.written = done.Bytes + more - t.from; t.written == 0 {
			t.began = time.Now() // the tape has not started
		}
	}
	done.Bytes = min(done.Bytes+more, t.c.Total.Bytes)
	done.Files = min(done.Files, t.c.Total.Files)
	t.run.Progress(done, t.c.Total)
	t.run.Detail("Writing " + t.item())
	if spent := time.Since(t.began) - t.syncing; spent >= time.Second && t.written > 0 {
		t.run.Measured(int64(float64(t.written) / spent.Seconds()))
	}
}

// reached is how far the job is with complete units.
func (t *writing) reached() job.Amount {
	if t.at != nil {
		return t.at.upto
	}
	return t.c.Done
}

// item is such as "item 2 of 5".
func (t *writing) item() string {
	n := t.c.Next + 1
	if t.at != nil {
		if n = t.at.item.n; t.at.last {
			n++
		}
	}
	return fmt.Sprintf("item %d of %d", min(n, t.c.Items), t.c.Items)
}
