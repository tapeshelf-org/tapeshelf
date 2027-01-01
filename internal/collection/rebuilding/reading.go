package rebuilding

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/relay"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/words"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/library/worktape"
	"github.com/tapeshelf-org/tapeshelf/internal/pack"
	"github.com/tapeshelf-org/tapeshelf/internal/pipeline"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// This file is the step read as far as it is about tapes. See nas.go for the NAS.

const (
	atOnce = 1000 // files that are looked up at once
	// listAtOnce is how many files on the old tape a transaction puts on the list. Each can be a
	// pack with thousands.
	listAtOnce = 100
	// maxInRow is how many files in a row may be unreadable until the job gives up a source.
	maxInRow = 10
	// maxTold is how many files get a line in the log of the job.
	maxTold = 20
)

// taker gives what the package checking reads to the staging folder. What is wrong is dropped.
type taker struct {
	*relay.Folder
	w *work
}

// Save implements checking.Taker.
func (t taker) Save(also func(context.Context, *gen.Queries) error) error { return t.w.saveRead(also) }

// errNoEnd ends the check of the old tape when it turns out to have no end of data.
var errNoEnd = errors.New("the old tape has no end of data")

// NoEnd implements checking.Ender. A move needs everything of its old tapes.
func (t taker) NoEnd(library.Tape) error {
	if t.w.c.Move != nil {
		return nil
	}
	return errNoEnd
}

// saveRead stores the checkpoint after something was read.
func (w *work) saveRead(also func(context.Context, *gen.Queries) error) error {
	if w.Files != nil {
		if err := w.Files.Flush(); err != nil {
			return relay.FolderError{Err: err}
		}
		w.c.Files = len(w.Files.Files)
	}
	return w.Run.Save(&w.c, also)
}

// storeRead is saveRead with the errors that Explain knows.
func (w *work) storeRead(also func(catalog.Tx) error) error {
	err := w.saveRead(func(ctx context.Context, q *gen.Queries) error {
		if also == nil {
			return nil
		}
		return also(catalog.In(ctx, q))
	})
	if _, folder := errors.AsType[relay.FolderError](err); err == nil || folder {
		return err
	}
	return relay.OfStore(err)
}

// read collects everything in the staging folder that any source has. It goes from one source to the
// next one, and the checkpoint says which one it is.
func (w *work) read(ctx context.Context) (job.Outcome, error) {
	if w.c.Staged {
		return job.End(), nil
	}
	if w.c.Fine {
		return w.needless()
	}
	whole, err := w.Open()
	if err != nil {
		return job.Outcome{}, err
	}
	if !whole {
		if err := w.Files.Clear(); err != nil {
			return job.Outcome{}, relay.FolderError{Err: err}
		}
		if w.c.Move != nil {
			err = w.refill()
		} else {
			err = w.fromStart("The staging folder does not have everything any more that was read. So all of it is read again.")
		}
		if err != nil {
			return job.Outcome{}, err
		}
	}
	if w.c.State.Tape == "" {
		err := w.Save(func(ctx context.Context, q *gen.Queries) (func(), error) {
			return w.In(ctx, q, func(tx *library.Tx) error {
				made, err := w.Reserve(tx) // it is the number that the job has since it was added
				w.c.State.Tape = made.ID
				return err
			})
		})
		if err != nil {
			return job.Outcome{}, err
		}
	}
	old, err := w.Library.Tape(ctx, w.r.Tape)
	if err != nil {
		return job.Outcome{}, err
	}
	if out, ok, err := w.room(ctx, old); !ok || err != nil {
		return out, err
	}
	for {
		if w.names == nil && w.c.Phase != readOld {
			// Only now: the files of the old tape keep their names, and no other one may get one of these.
			if w.names, err = w.Files.Names(ctx); err != nil {
				return job.Outcome{}, relay.FolderError{Err: err}
			}
		}
		step := map[phase]func(context.Context, library.Tape) (job.Outcome, bool, error){
			readOld: w.old, readRest: w.rest, readNAS: w.nas, readTapes: w.tapes, readLast: w.last, fillPacks: w.fill,
		}[w.c.Phase]
		if step == nil {
			return w.staged(ctx, old)
		}
		out, done, err := step(ctx, old)
		if !done || err != nil {
			return out, err
		}
		if w.c.Fine {
			return w.needless()
		}
		w.c.Phase++
		if err := w.storeRead(nil); err != nil {
			return job.Outcome{}, err
		}
		if old, err = w.Library.Tape(ctx, w.r.Tape); err != nil { // it may have turned out to have no end
			return job.Outcome{}, err
		}
	}
}

func (w *work) room(ctx context.Context, old library.Tape) (job.Outcome, bool, error) {
	w.Used = old.Usage.Used()
	if m := w.c.Move; m != nil && m.Since != nil {
		w.Used = max(w.Used-m.Since.Done.Bytes, 0) // that much is on the new tape
	}
	if w.c.Move != nil {
		w.Used += w.c.Move.now().from().Older.Bytes
	}
	if w.r.Adds || w.c.Move != nil && w.c.Move.Over {
		sum, err := w.Catalog.SumMissing(ctx, old.Row, catalog.MissingWanted)
		if err != nil {
			return job.Outcome{}, false, relay.OfStore(err)
		}
		w.Used = sum.Bytes + w.Files.Bytes
	}
	return w.Room("what belongs on " + w.r.Tape)
}

// late says whether the old tape is the last source. One without an end of data never counts again, so a check
// of it would not spare the new tape.
func (w *work) late(old library.Tape) bool { return old.NoEndAt != nil && w.c.Move == nil }

// old reads the old tape as a check does, and lists what it has not given.
func (w *work) old(ctx context.Context, old library.Tape) (job.Outcome, bool, error) {
	if w.r.Adds {
		return job.Outcome{}, true, nil
	}
	late := w.late(old)
	if !late && w.k.reads(old, w.source().Info()) {
		out, done, err := w.Checking.Take(ctx, w.Run, old.ID, &w.c.Read, taker{w.Files, w})
		if late = errors.Is(err, errNoEnd); !late && (!done || err != nil) {
			return out, false, err
		}
		now, err := w.Library.Tape(ctx, old.ID)
		if err != nil {
			return job.Outcome{}, false, err
		}
		if now.Condition == library.OK && !now.Suspect && w.c.Move == nil {
			w.c.Fine = true
			return job.Outcome{}, true, w.Save(nil)
		}
	} else if late {
		// Said below.
	} else if err := w.Tell("%s, so nothing is read from it.", relay.Unreadable(old, w.source().Info())); err != nil {
		return job.Outcome{}, false, err
	}
	if late {
		if err := w.Tell("%s has no end of data, so it never counts again. The files come from the NAS and from other tapes. Only what none of them has is read from it at the end.", old.ID); err != nil {
			return job.Outcome{}, false, err
		}
	}
	if w.c.Move != nil {
		err := w.missed(ctx, old)
		return job.Outcome{}, err == nil, err
	}
	for after := (catalog.Recorded{}); ; {
		page, err := w.Catalog.ToCheck(ctx, old.Row, after, listAtOnce)
		if err != nil {
			return job.Outcome{}, false, relay.OfStore(err)
		}
		if len(page) == 0 {
			return job.Outcome{}, true, nil
		}
		after = page[len(page)-1].Recorded
		page = slices.DeleteFunc(page, func(f catalog.ToCheck) bool { return w.Files.Has(f.ID) })
		if len(page) == 0 {
			continue
		}
		err = w.storeRead(func(tx catalog.Tx) error {
			for _, f := range page {
				if err := tx.Miss(f.ID); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return job.Outcome{}, false, err
		}
	}
}

// needless ends the job without a new tape.
func (w *work) needless() (job.Outcome, error) {
	if w.Files != nil {
		if err := w.Files.Clear(); err != nil {
			return job.Outcome{}, relay.FolderError{Err: err}
		}
	}
	return job.End(job.StepFinalize), w.Eject(w.c.Read.UUID)
}

// rest tries once more what is missing and has a chance on the old tape: the good files in a pack
// that a bad one spoils, and what nobody has ever read back.
func (w *work) rest(ctx context.Context, old library.Tape) (job.Outcome, bool, error) {
	if w.r.Adds || w.c.Read.Tape == "" || w.late(old) {
		return job.Outcome{}, true, nil
	}
	on, err := w.missingOn(ctx, old)
	if err != nil {
		return job.Outcome{}, false, err
	}
	if on[old.Row] > 0 && w.k.reads(old, w.source().Info()) {
		if out, done, err := w.from(ctx, old, old); !done || err != nil {
			return out, false, err
		}
	}
	if w.c.Move != nil && w.k.reads(old, w.source().Info()) {
		if out, done, err := w.history(ctx, old); !done || err != nil {
			return out, false, err
		}
	}
	return job.Outcome{}, true, relay.EjectFrom(w.source(), old.UUID)
}

// last reads from an old tape without an end of data what nothing else has.
func (w *work) last(ctx context.Context, old library.Tape) (job.Outcome, bool, error) {
	if w.r.Adds || !w.late(old) {
		return job.Outcome{}, true, nil
	}
	on, err := w.missingOn(ctx, old)
	if err != nil {
		return job.Outcome{}, false, err
	}
	if on[old.Row] > 0 && w.k.reads(old, w.source().Info()) {
		if w.c.Ask.Tape != old.ID {
			if err := w.Tell("Only %s has files that are still missing, so it is read now.", old.ID); err != nil {
				return job.Outcome{}, false, err
			}
		}
		if out, done, err := w.from(ctx, old, old); !done || err != nil {
			return out, false, err
		}
	}
	return job.Outcome{}, true, relay.EjectFrom(w.source(), old.UUID)
}

func (w *work) missingOn(ctx context.Context, old library.Tape) (map[int64]int64, error) {
	on, err := catalog.In(ctx, w.Store.Read()).MissingOnTapes(old.Row)
	if err != nil {
		return nil, relay.OfStore(err)
	}
	return on, nil
}

// tapes reads what is still missing from the other tapes, one after the other.
func (w *work) tapes(ctx context.Context, old library.Tape) (job.Outcome, bool, error) {
	for {
		next, err := w.another(ctx, old)
		if next == nil || err != nil {
			return job.Outcome{}, err == nil, err
		}
		if w.c.Ask.Tape != next.ID {
			if err := w.Run.SetTapes(append(w.Tapes(), next.ID)...); err != nil {
				return job.Outcome{}, false, relay.OfStore(err)
			}
			if err := w.Uses(next.ID); err != nil {
				return job.Outcome{}, false, err
			}
			if err := w.Tell("%s has files that are still missing, so it is read next.", next.ID); err != nil {
				return job.Outcome{}, false, err
			}
		}
		if out, done, err := w.from(ctx, *next, old); !done || err != nil {
			return out, false, err
		}
		w.c.Passed = append(w.c.Passed, next.ID)
		if err := w.storeRead(nil); err != nil {
			return job.Outcome{}, false, err
		}
		if err := relay.EjectFrom(w.source(), next.UUID); err != nil {
			return job.Outcome{}, false, err
		}
		if err := w.Run.SetTapes(w.Tapes()...); err != nil {
			return job.Outcome{}, false, relay.OfStore(err)
		}
	}
}

// another returns the tape that is read next, or nil. The one that the job has asked for already stays
// the next one, as long as it can give something.
func (w *work) another(ctx context.Context, old library.Tape) (*library.Tape, error) {
	on, err := w.missingOn(ctx, old)
	if err != nil || len(on) == 0 {
		return nil, err
	}
	all, err := w.Library.Tapes(ctx)
	if err != nil {
		return nil, relay.OfStore(err)
	}
	away, err := w.k.away(ctx)
	if err != nil {
		return nil, relay.OfStore(err)
	}
	in, err := tape.Inside(ctx, w.source())
	if err != nil {
		return nil, err
	}
	here := func(t library.Tape) bool { return in != nil && t.UUID != "" && in.Volume.UUID == t.UUID }
	all = slices.DeleteFunc(all, func(t library.Tape) bool {
		return on[t.Row] == 0 || t.Row == old.Row || slices.Contains(w.c.Passed, t.ID) || !w.k.reads(t, w.source().Info()) ||
			!w.r.WaitForCopy && away(t) && !here(t)
	})
	if len(all) == 0 {
		return nil, nil
	}
	rank := func(t library.Tape) int {
		for i, is := range []bool{t.ID == w.c.Ask.Tape, here(t), t.Condition == library.OK && !t.Suspect && !away(t), t.Condition == library.OK && !away(t), !away(t)} {
			if is {
				return i
			}
		}
		return len(all)
	}
	return new(slices.MinFunc(all, func(a, b library.Tape) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(on[b.Row], on[a.Row]), cmp.Compare(a.ID, b.ID))
	})), nil
}

// away returns whether somebody has to bring a tape from another place.
func (k *Kind) away(ctx context.Context) (func(library.Tape) bool, error) {
	places, err := k.Library.Places(ctx)
	return awayFrom(places), err
}

func awayFrom(places []library.Place) func(library.Tape) bool {
	return func(t library.Tape) bool { return library.Away(t, places) }
}

// found is a file that is in the staging folder now, and which the catalog does not know yet.
type found struct {
	catalog.Missing
	whole bool  // with its whole pack
	files int64 // for the numbers of a move, without those that another source has given already
}

// collector collects missing files from one source.
type collector struct {
	*work
	old   library.Tape
	got   []found
	packs []int64 // the numbers of packs of which something was got since the last time
	inRow int     // files in a row that could not be read
	meter *relay.Meter
	from  *int64 // what a move counts of this source, or nil
}

// begin shows how much of the volume the job has already. A source can have less than the rest.
func (c *collector) begin(ctx context.Context, what string) error {
	var all, left catalog.Amount
	err := c.Store.ReadTx(ctx, func(q *gen.Queries) (err error) {
		files := catalog.In(ctx, q)
		if left, err = files.SumMissing(c.old.Row, catalog.MissingWanted); err != nil {
			return err
		}
		if !c.r.Adds {
			all, err = files.SumToCheck(c.old.Row)
			return err
		}
		all = left
		for _, has := range []catalog.MissingState{catalog.MissingLoose, catalog.MissingFound} {
			sum, err := files.SumMissing(c.old.Row, has)
			if err != nil {
				return err
			}
			all.Add(sum)
		}
		return nil
	})
	if err != nil {
		return relay.OfStore(err)
	}
	c.meter = relay.NewMeter(c.Run, what, job.Amount{Files: all.Files, Bytes: all.Bytes})
	c.meter.Start(job.Amount{Files: max(0, all.Files-left.Files), Bytes: max(0, all.Bytes-left.Bytes)})
	return nil
}

// metered tells the meter how much of a file there is.
type metered struct {
	io.Writer
	meter *relay.Meter
	bytes int64
}

func (m *metered) Write(p []byte) (int, error) {
	n, err := m.Writer.Write(p)
	m.bytes += int64(n)
	m.meter.Show(m.bytes)
	return n, err
}

// store stores what was got, and where the job is with the list. A pack that has all of its files now
// is made at once, because the single files need room.
func (c *collector) store(ctx context.Context) error {
	if len(c.got) == 0 {
		return c.storeRead(nil)
	}
	if c.from != nil {
		for _, f := range c.got {
			*c.from += f.files
		}
	}
	err := c.storeRead(func(tx catalog.Tx) error {
		for _, f := range c.got {
			var err error
			switch {
			case f.whole:
				err = tx.HasMissingPack(c.old.Row, f.Entry, catalog.MissingWanted, catalog.MissingLoose)
			case f.Pack != 0:
				err = tx.HasMissing(c.old.Row, f.MissingAt, catalog.MissingLoose)
			default:
				err = tx.HasMissing(c.old.Row, f.MissingAt, catalog.MissingFound)
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	c.got = nil
	for _, entry := range slices.Compact(c.packs) {
		_, left, err := catalog.In(ctx, c.Store.Read()).OfPack(c.old.Row, entry)
		if err != nil {
			return relay.OfStore(err)
		}
		if left == 0 {
			if err := c.repack(ctx, c.old, entry); err != nil {
				return err
			}
		}
	}
	c.packs = nil
	return nil
}

// keep takes a file from a source.
func (c *collector) keep(m catalog.Missing, read relay.Source) (err error) {
	from := func(to io.Writer) (time.Time, error) { return read(&metered{Writer: to, meter: c.meter}) }
	c.meter.Again()
	if m.Pack != 0 {
		if err := c.Files.TakeMember(m.Entry, m.Offset, m.ModTime, m.SHA256, from); err != nil {
			return err
		}
		c.packs = append(c.packs, m.Entry)
	} else if !c.Files.Has(m.Entry) { // it is there if the job was interrupted
		name := func() string {
			if m.PartSHA256 != nil {
				return c.names.Part(m.Path, m.PartOffset)
			}
			return c.names.File(m.Path)
		}
		want := m.SHA256
		if m.PartSHA256 != nil {
			want = *m.PartSHA256
		}
		if err := c.Files.Take(m.Entry, m.ModTime, want, name, from); err != nil {
			return err
		}
	}
	one := found{Missing: m}
	if m.PartSize > 0 { // an empty one needs no source
		one.files = 1
	}
	c.got = append(c.got, one)
	c.meter.Add(m.PartSize)
	return nil
}

// next returns the next files that nobody has found yet. Empty ones need no source.
func (c *collector) next(ctx context.Context, after catalog.MissingAt) ([]catalog.Missing, catalog.MissingAt, error) {
	page, err := c.Catalog.ListMissing(ctx, c.old.Row, catalog.MissingWanted, after, atOnce)
	if err != nil {
		return nil, after, relay.OfStore(err)
	}
	if len(page) > 0 {
		after = page[len(page)-1].MissingAt
	}
	some := page[:0]
	for _, m := range page {
		if m.PartSize > 0 {
			some = append(some, m)
		} else if err := c.keep(m, func(io.Writer) (time.Time, error) { return time.Now(), nil }); err != nil {
			return nil, after, err
		}
	}
	return some, after, nil
}

// onTape is a missing file with a place where a tape has it.
type onTape struct {
	catalog.Missing
	at catalog.Location
}

// from reads everything from a tape that is missing and that it has. done is false if the job has to
// wait.
func (w *work) from(ctx context.Context, t, old library.Tape) (out job.Outcome, done bool, err error) {
	wrong := 0
	out, done, err = w.Checking.UseIn(ctx, w.Run, w.source(), t, &w.c.Ask, w.saveRead, func(v tape.Volume) (out job.Outcome, done bool, err error) {
		at, err := worktape.PlacesOf(ctx, v)
		if err != nil {
			if tape.IsFinal(err) || ctx.Err() != nil {
				return out, false, err
			}
			w.Log.WarnContext(ctx, "cannot list a tape", "job", w.Run.ID, "tape", t.ID, "err", err)
			wrong++
			return out, true, nil
		}
		r := &reader{collector: collector{work: w, old: old, from: w.cameFrom(t, old)}, v: v, at: at, t: t, tried: map[int64]bool{}}
		out, done, err = r.all(ctx)
		wrong = r.wrong
		return out, done, err
	})
	if !done || err != nil {
		return out, false, err
	}
	if wrong > 0 && t.Row != old.Row {
		// The job does without, but somebody has to look at the tape.
		err = w.Save(func(ctx context.Context, q *gen.Queries) (func(), error) {
			return w.In(ctx, q, func(tx *library.Tx) error {
				now, err := tx.Tape(t.ID)
				if err != nil || now.Condition != library.OK {
					return err
				}
				return tx.Suspect(t.ID)
			})
		})
		if err == nil {
			err = w.Tell("%s on %s could not be read, or not as it was written. So it should be checked as a whole.", words.Count(wrong, "file"), t.ID)
		}
	}
	return job.Outcome{}, err == nil, err
}

// reader reads missing files from a mounted tape.
type reader struct {
	collector
	v     tape.Volume
	at    *worktape.Places
	t     library.Tape
	tried map[int64]bool // packs that were tried as a whole
	wrong int
}

func (r *reader) all(ctx context.Context) (out job.Outcome, done bool, err error) {
	if err := r.begin(ctx, "What is still missing is read from "+r.t.ID); err != nil {
		return out, false, err
	}
	for after := (catalog.MissingAt{}); ; {
		page, last, err := r.next(ctx, after)
		if err != nil {
			return out, false, err
		}
		if last == after {
			return out, true, r.store(ctx)
		}
		after = last
		var todo []onTape
		for _, m := range page {
			for _, l := range m.Places {
				mine := l.TapeFile == m.Entry && m.Failed // the check has tried it
				if l.Tape == r.t.Row && !mine && covers(l, m) {
					todo = append(todo, onTape{m, l})
					break
				}
			}
		}
		slices.SortStableFunc(todo, func(a, b onTape) int {
			return cmp.Or(cmp.Compare(a.at.Partition, b.at.Partition), cmp.Compare(a.at.Block, b.at.Block), cmp.Compare(a.at.Offset, b.at.Offset))
		})
		for _, f := range todo {
			if r.Run.PauseRequested() {
				return job.Pause(), false, r.store(ctx)
			}
			if err := r.one(ctx, f); err != nil {
				return out, false, errors.Join(err, r.store(ctx))
			}
			if r.inRow >= maxInRow {
				if err := r.Tell("%s in a row on %s could not be read, so the job does without the rest of that tape.", words.Count(r.inRow, "file"), r.t.ID); err != nil {
					return out, false, err
				}
				return out, true, r.store(ctx)
			}
		}
		if err := r.store(ctx); err != nil {
			return out, false, err
		}
	}
}

// covers says whether a place has all that is missing.
func covers(l catalog.Location, m catalog.Missing) bool {
	return l.Pack != 0 || l.PartOffset <= m.PartOffset && m.PartOffset+m.PartSize <= l.PartOffset+l.Size
}

// one reads a file. Only an error that ends the job is returned.
func (r *reader) one(ctx context.Context, f onTape) error {
	if f.Pack != 0 && f.at.Pack == f.Pack && r.t.Row != r.old.Row {
		// The same pack, so it comes as a whole if it can.
		if slices.ContainsFunc(r.got, func(g found) bool { return g.whole && g.Entry == f.Entry }) {
			return nil
		}
		if !r.tried[f.Entry] {
			r.tried[f.Entry] = true
			right, err := r.pack(ctx, f)
			if right || err != nil {
				return err
			}
		}
	}
	err := r.keep(f.Missing, func(to io.Writer) (time.Time, error) { return r.copy(ctx, to, f) })
	return r.came(ctx, err)
}

// ours says whether an error is one of the staging folder or of the catalog. It says nothing about the
// file that was read, or about its source.
func ours(err error) bool {
	_, folder := errors.AsType[relay.FolderError](err)
	_, store := errors.AsType[relay.StoreError](err)
	return folder || store
}

// came says what to do after a file.
func (r *reader) came(ctx context.Context, err error) error {
	if err == nil {
		r.inRow = 0
		return nil
	}
	if ours(err) || ctx.Err() != nil || tape.IsFinal(err) {
		return err
	}
	if errors.Is(err, pipeline.ErrMismatch) {
		drives.ReadWrong(r.source())
	}
	r.Log.WarnContext(ctx, "a missing file cannot be read from a tape", "job", r.Run.ID, "tape", r.t.ID, "err", err)
	r.wrong, r.inRow = r.wrong+1, r.inRow+1
	return nil
}

func (r *reader) copy(ctx context.Context, to io.Writer, f onTape) (time.Time, error) {
	file, ok := r.find(f)
	if !ok {
		return time.Time{}, fmt.Errorf("nothing is in block %d: %w", f.at.Block, tape.ErrMedia)
	}
	if f.at.Pack != 0 {
		names, err := catalog.In(ctx, r.Store.Read()).FilesByID([]int64{f.at.WrittenAs})
		if err != nil || len(names) == 0 {
			return file.ModTime, relay.OfStore(cmp.Or(err, errors.New("the catalog has lost a file")))
		}
		return file.ModTime, pack.ReadOne(ctx, to, r.v, file.Path, pack.Entry{Name: names[0].Path, Offset: f.at.Offset, Size: f.Size, SHA256: f.SHA256})
	}
	in, err := r.v.Open(ctx, file.Path, f.PartOffset-f.at.PartOffset, f.PartSize)
	if err != nil {
		return file.ModTime, err
	}
	defer in.Close()
	_, err = io.CopyBuffer(to, stopping{ctx, in}, make([]byte, 1<<20))
	return file.ModTime, err
}

// find returns the file on the tape. Its size says nothing that the hash does not say better.
func (r *reader) find(f onTape) (file tape.File, ok bool) {
	file, ok = r.at.Files[tape.Position{Partition: f.at.Partition, Block: f.at.Block}]
	return file, ok
}

// stopping is a reader that ends with a context.
type stopping struct {
	ctx context.Context
	io.Reader
}

func (s stopping) Read(p []byte) (int, error) {
	if err := s.ctx.Err(); err != nil {
		return 0, err
	}
	return s.Reader.Read(p)
}

// pack takes a pack as it is. right is false if something about it is wrong.
func (r *reader) pack(ctx context.Context, f onTape) (right bool, err error) {
	if r.Files.Has(f.Entry) {
		_, wanted, err := catalog.In(ctx, r.Store.Read()).OfPack(r.old.Row, f.Entry)
		if err != nil {
			return false, relay.OfStore(err)
		}
		r.got = append(r.got, found{f.Missing, true, wanted})
		return true, nil
	}
	file, ok := r.find(f)
	if !ok {
		return false, nil
	}
	members, err := r.Catalog.PackMembers(ctx, f.Pack)
	if err != nil {
		return false, relay.OfStore(err)
	}
	// Only some of it can be missing, if a tape gets later what it lacks.
	lacks, wanted, err := catalog.In(ctx, r.Store.Read()).OfPack(r.old.Row, f.Entry)
	if err != nil || lacks != int64(len(members)) {
		if err != nil {
			err = relay.OfStore(err)
		}
		return false, err
	}
	entries := make([]pack.Entry, len(members))
	for i, m := range members {
		entries[i] = pack.Entry{Name: m.Path, Offset: m.Offset, Size: m.Size, SHA256: m.SHA256}
	}
	to, err := r.Files.To(file)
	if err != nil {
		return false, err
	}
	in, err := r.v.Open(ctx, file.Path, 0, tape.ToEnd)
	if err == nil {
		_, err = io.CopyBuffer(to, stopping{ctx, in}, make([]byte, 1<<20))
		in.Close()
	}
	right = err == nil
	if right {
		err = pack.Read(ctx, r.Files.Volume(), file.Path, entries, nil, func(_ pack.Entry, err error) error {
			right = right && err == nil
			return nil
		})
	}
	if err != nil || !right {
		if _, folder := errors.AsType[relay.FolderError](err); folder || ctx.Err() != nil || tape.IsFinal(err) {
			return false, err
		}
		return false, nil // each file is tried by itself then
	}
	item, err := r.itemOf(ctx, f.Pack)
	if err != nil {
		return false, err
	}
	if err := r.Files.Keep(f.Entry, r.names.Pack(item), nil); err != nil {
		return false, err
	}
	r.got, r.inRow = append(r.got, found{f.Missing, true, wanted}), 0
	got := job.Amount{Files: wanted}
	for _, m := range members {
		got.Bytes += m.Size
	}
	r.meter.Got(got)
	return true, r.Files.DropMembers(f.Entry)
}

// itemOf returns the path of the item of a pack.
func (w *work) itemOf(ctx context.Context, pack int64) (string, error) {
	item, err := w.Catalog.PackItem(ctx, pack)
	if err != nil {
		return "", relay.OfStore(err)
	}
	return item, nil
}

// fill makes packs of the files that wait for others, because no source is left.
func (w *work) fill(ctx context.Context, old library.Tape) (job.Outcome, bool, error) {
	for after := (catalog.MissingAt{}); ; {
		page, err := w.Catalog.ListMissing(ctx, old.Row, catalog.MissingLoose, after, 1)
		if err != nil {
			return job.Outcome{}, false, relay.OfStore(err)
		}
		if len(page) == 0 {
			return job.Outcome{}, true, nil
		}
		if err := w.repack(ctx, old, page[0].Entry); err != nil {
			return job.Outcome{}, false, err
		}
		after = page[0].MissingAt
	}
}

// repack makes a pack of everything that waits for the new one in place of an old one.
func (w *work) repack(ctx context.Context, old library.Tape, entry int64) error {
	var all []catalog.Missing
	for after := (catalog.MissingAt{Entry: entry, Offset: -1}); ; {
		page, err := w.Catalog.ListMissing(ctx, old.Row, catalog.MissingLoose, after, atOnce)
		if err != nil {
			return relay.OfStore(err)
		}
		for _, m := range page {
			if m.Entry == entry {
				all = append(all, m)
			}
		}
		if len(page) < atOnce || page[len(page)-1].Entry != entry {
			break
		}
		after = page[len(page)-1].MissingAt
	}
	if len(all) == 0 {
		return nil
	}
	if !w.Files.Has(entry) { // it is there if the job was interrupted
		if err := w.packOf(ctx, entry, all); err != nil {
			return err
		}
	}
	err := w.storeRead(func(tx catalog.Tx) error { return tx.HasMissingPack(old.Row, entry, catalog.MissingLoose) })
	if err != nil {
		return err
	}
	return w.Files.DropMembers(entry)
}

func (w *work) packOf(ctx context.Context, entry int64, all []catalog.Missing) error {
	members := make([]pack.Member, len(all))
	for i, m := range all {
		members[i] = pack.Member{Name: m.Path, Size: m.Size, Source: pipeline.Disk{Path: w.Files.Member(entry, m.Offset)}, Owner: m.Owner, Attributes: m.Attributes}
	}
	made, err := pack.New(members)
	if err != nil {
		return err
	}
	item, err := w.itemOf(ctx, all[0].Pack)
	if err != nil {
		return err
	}
	to, err := w.Files.To(tape.File{Path: item, ModTime: time.Now()})
	if err != nil {
		return err
	}
	done, err := w.pour(ctx, made, to, nil)
	if err == nil {
		err = done.Err
	}
	_, folder := errors.AsType[relay.FolderError](err)
	_, store := errors.AsType[relay.StoreError](err)
	if folder || store || ctx.Err() != nil {
		return err
	}
	if err != nil {
		w.Log.ErrorContext(ctx, "cannot read the files for a pack from the staging folder", "job", w.Run.ID, "err", err)
		return relay.ErrFolder
	}
	files := &catalog.Repacked{}
	for i, r := range made.Results(done) {
		if r.Err != nil || catalog.SHA256(r.SHA256) != all[i].SHA256 {
			w.Log.ErrorContext(ctx, "the staging folder has another file than it got", "job", w.Run.ID, "err", r.Err)
			return relay.ErrFolder
		}
		files.Files = append(files.Files, catalog.Repositioned{From: all[i].Offset, To: r.Offset})
	}
	return w.Files.Keep(entry, w.names.Pack(item), files)
}

// staged ends the collecting, and says what nobody has.
func (w *work) staged(ctx context.Context, old library.Tape) (job.Outcome, error) {
	nobody, err := w.lacks(ctx, old)
	if err != nil {
		return job.Outcome{}, err
	}
	if m := w.c.Move; m != nil {
		f := m.now().from()
		f.Away, f.AwayOn = nobody.elsewhere, nobody.on
	} else if len(w.Files.Files) == 0 || w.Files.Bytes == 0 && w.c.Lacks > 0 {
		w.c.NobodyHere = len(w.c.Passed) == 0
		if err := w.Save(nil); err != nil {
			return job.Outcome{}, err
		}
		return job.Outcome{}, relay.Failure(nil, "Nothing that is missing could be read now, so there is nothing to write. %s No blank tape was used.", nobody)
	}
	if w.c.Move == nil && !w.r.Adds { // the others get their names on the tape
		if err := w.OrderVersions(ctx); err != nil {
			return job.Outcome{}, err
		}
	}
	if err := w.Files.Sync(); err != nil {
		return job.Outcome{}, err
	}
	if w.r.Adds {
		if _, w.c.Had, err = catalog.In(ctx, w.Store.Read()).CountOnTape(old.Row); err != nil {
			return job.Outcome{}, relay.OfStore(err)
		}
	}
	w.c.Staged, w.c.Bytes, w.Used = true, w.Files.Bytes, w.Files.Bytes
	if err := w.storeRead(nil); err != nil {
		return job.Outcome{}, err
	}
	text := fmt.Sprintf("Everything that could be found is in the staging folder: %s. %s", words.Size(w.Files.Bytes), nobody)
	w.Run.Detail(text)
	return job.End(), w.Tell("%s", text)
}

// lacks says which files no source had.
func (w *work) lacks(ctx context.Context, old library.Tape) (lost, error) {
	tapes, err := w.Library.Tapes(ctx)
	if err != nil {
		return lost{}, relay.OfStore(err)
	}
	byRow := map[int64]library.Tape{}
	for _, t := range tapes {
		if t.Row != old.Row && w.k.reads(t, w.source().Info()) && !slices.Contains(w.c.Passed, t.ID) {
			byRow[t.Row] = t
		}
	}
	w.c.Lacks = 0
	nowhere, elsewhere, on := int64(0), int64(0), []string{}
	for after := (catalog.MissingAt{}); ; {
		page, err := w.Catalog.ListMissing(ctx, old.Row, catalog.MissingWanted, after, atOnce)
		if err != nil {
			return lost{}, relay.OfStore(err)
		}
		if len(page) == 0 {
			break
		}
		for _, m := range page {
			after = m.MissingAt
			w.c.Lacks++
			where, failed := "", ""
			for _, l := range m.Places {
				t, ok := byRow[l.Tape]
				if ok && l.TapeFile == m.Entry && m.Failed {
					failed = t.ID // the job has not asked for it, because the last check has tried that
				} else if ok && covers(l, m) {
					where = t.ID
					break
				}
			}
			if where == "" {
				nowhere++
			} else if elsewhere++; !slices.Contains(on, where) {
				on = append(on, where)
			}
			if w.c.Lacks > maxTold {
				continue
			}
			text := fmt.Sprintf("“%s” is nowhere any more.", shown(m.Path))
			if where != "" {
				text = fmt.Sprintf("“%s” is only on %s.", shown(m.Path), where)
			} else if failed != "" {
				text = fmt.Sprintf("“%s” is only on %s, and could not be read there the last time. If a check of that tape can read it, it can still be brought.", shown(m.Path), failed)
			}
			if err := w.Tell("%s", text); err != nil {
				return lost{}, err
			}
		}
	}
	return lost{elsewhere: elsewhere, on: on, nowhere: nowhere}, nil
}

// lost is what no source has: files that are only on tapes which nobody has brought, and those that
// are nowhere any more.
type lost struct {
	elsewhere int64
	on        []string // the tapes of those elsewhere
	nowhere   int64
}

func (l *lost) add(more lost) {
	l.elsewhere, l.nowhere = l.elsewhere+more.elsewhere, l.nowhere+more.nowhere
	for _, t := range more.on {
		if !slices.Contains(l.on, t) {
			l.on = append(l.on, t)
		}
	}
}

func (l lost) files() int64 { return l.elsewhere + l.nowhere }

func (l lost) String() string {
	if l.files() == 0 {
		return "Nothing is missing."
	}
	var text []string
	if l.elsewhere > 0 {
		text = append(text, fmt.Sprintf("%s only on %s, which nobody has brought.", are(l.elsewhere), strings.Join(l.on, ", ")))
	}
	if l.nowhere > 0 {
		text = append(text, are(l.nowhere)+" nowhere any more.")
	}
	return strings.Join(text, " ")
}

func are(files int64) string {
	if files == 1 {
		return "1 file is"
	}
	return fmt.Sprintf("%d files are", files)
}

// shown is a path for the user. It can have bytes that are no text.
func shown(file string) string { return strings.ToValidUTF8(file, "�") }
