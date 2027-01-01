package recovery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/guard"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/settings"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// prepared describes the catalog in prepareFolder. The file is there only when the catalog is
// complete, and it stays when the catalog is in use, because it has what the page shows.
type prepared struct {
	// MadeOf says from what it was made; see plan.
	MadeOf string
	// Fresh means that it is empty, because the user wants that.
	Fresh  bool
	Source *Copy
	Tapes  []Tape
	// Lacks are the tapes with files of which this catalog may not know, by UUID, as it says that itself.
	Lacks map[string]Has
	// Scan is the number of the last scan of which it knows, or 0.
	Scan int64
}

// prepared returns the last one that was prepared, or nil.
func (r *Recovery) prepared() (*prepared, error) { return preparedIn(r.DataDir) }

func preparedIn(dataDir string) (*prepared, error) {
	var p prepared
	err := readJSON(in(dataDir, preparedFile), &p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return &p, err
}

// plan is what a catalog is made of.
type plan struct {
	base *collected   // nil if no tape has a copy that can be used
	adds []*collected // what adds its files to it, the oldest first
	// answers are the other tapes that were read and that the base had asked for.
	answers []*collected
	// ours are the tapes of which something says that they are of the library of the base, with the base.
	ours []*collected
	// noEnd are the volumes of the tapes that were read and have no end of data.
	noEnd []string
}

func planOf(all []*collected) plan {
	p := plan{base: newest(all)}
	p.ours = linked(all, p.base)
	for _, c := range slices.Backward(all) {
		if c.NoEnd {
			p.noEnd = append(p.noEnd, c.Info.VolumeUUID)
		}
		switch {
		case c == p.base:
		case p.base == nil || !c.Info.WrittenAt.Before(p.base.Info.WrittenAt) || slices.Contains(p.base.Incomplete, c.Info.VolumeUUID):
			p.adds = append(p.adds, c)
		case slices.Contains(p.base.Open, c.Info.VolumeUUID):
			p.answers = append(p.answers, c)
		case p.base.Knows != nil && !p.base.has(c) && slices.Contains(p.ours, c):
			p.adds = append(p.adds, c) // the base comes from lists of files, and nobody had read this one then
		}
	}
	return p
}

// madeOf is a hash of everything on which the catalog depends.
func (p plan) madeOf() string {
	sum := sha256.New()
	one := func(what string, c *collected) {
		fmt.Fprintf(sum, "%s %q %d %t\n", what, c.Info.VolumeUUID, c.Info.WrittenAt.Unix(), c.Partly)
		if c.Unlisted > 0 {
			fmt.Fprintln(sum, c.Unlisted, "files are not in its list")
		}
	}
	if p.base != nil {
		one("base", p.base)
	}
	for _, c := range p.adds {
		one("add", c)
	}
	for _, c := range p.answers {
		one("answer", c)
	}
	for _, uuid := range p.noEnd {
		fmt.Fprintf(sum, "%q has no end of data\n", uuid)
	}
	return hex.EncodeToString(sum.Sum(nil))
}

// prepare makes the catalog from everything that was collected, unless the last one was made
// of the same. say gets what is being done.
func (r *Recovery) prepare(ctx context.Context, say func(string)) error {
	all, err := r.collected()
	if err != nil {
		return err
	}
	p := planOf(all)
	last, err := r.prepared()
	if err != nil {
		return err
	}
	r.mu.Lock()
	failed := r.Failed != nil // maybe because of what was prepared
	r.mu.Unlock()
	if last == nil || failed || last.MadeOf != p.madeOf() {
		say("Making the catalog from what the tapes say.")
		if last, err = r.make(ctx, p); errors.Is(err, errDropped) {
			return r.prepare(ctx, say) // without the tape that did not fit
		} else if err != nil {
			return err
		}
	}
	for i := range last.Tapes {
		t := &last.Tapes[i]
		t.Has = hasOf(p, all, last.Lacks, t.Tape)
		t.OldList = t.Has == Damaged && slices.ContainsFunc(all, func(c *collected) bool {
			return c.Info.VolumeUUID == t.UUID && c.Unlisted > 0 && !c.Partly
		})
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := writeJSON(r.path(preparedFile), last); err != nil {
		return err
	}
	r.Failed = nil
	return nil
}

// hasOf says whether the catalog has everything on a tape.
func hasOf(p plan, all []*collected, lacks map[string]Has, t library.Tape) Has {
	i := slices.IndexFunc(all, func(c *collected) bool { return c.Info.VolumeUUID == t.UUID })
	why, lacking := lacks[t.UUID]
	switch {
	case i >= 0 && all[i] == p.base && (!lacking || p.base.Unlisted == 0):
		return Source
	case lacking && (i >= 0 || !t.InUse()): // nobody looks for a tape that does not count
		return why
	case i >= 0:
		return Read
	case t.InUse() && (!t.Full || lacking || p.base != nil && slices.Contains(p.base.Open, t.UUID)):
		return Wanted
	}
	return Known
}

// unread returns the tapes to which something can have been written after the copy that is the base, and
// that nobody has read.
func (p plan) unread() (all []string) {
	if p.base == nil {
		return nil
	}
	for _, uuid := range p.base.Open {
		if !slices.ContainsFunc(slices.Concat([]*collected{p.base}, p.adds, p.answers), func(c *collected) bool { return c.Info.VolumeUUID == uuid }) &&
			!slices.Contains(p.base.Incomplete, uuid) {
			all = append(all, uuid)
		}
	}
	return all
}

// errDropped means that a tape that was collected did not fit to this library, and is gone.
var errDropped = errors.New("a tape was collected that does not fit to the others")

// make makes a catalog in prepareFolder.
func (r *Recovery) make(ctx context.Context, p plan) (_ *prepared, err error) {
	dir := r.path(prepareFolder)
	err = func() error { // the one before is not complete any more
		r.mu.Lock()
		defer r.mu.Unlock()
		return errors.Join(ignoreMissing(os.Remove(r.path(preparedFile))), os.RemoveAll(dir), os.MkdirAll(dir, 0o700))
	}()
	if err != nil {
		return nil, err
	}
	made := &prepared{Lacks: map[string]Has{}}
	if p.base != nil {
		if err := copyFile(ctx, filepath.Join(dir, store.FileName), filepath.Join(p.base.dir, store.FileName)); err != nil {
			return nil, err
		}
		made.Source = p.base.Copy
	}
	st, err := store.Open(ctx, dir)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, st.Close()) }()
	if err := r.ownSignIn(ctx, st); err != nil {
		return nil, err
	}
	current, err := settings.Open(ctx, r.Env, st)
	if err != nil {
		return nil, err
	}
	tapes := library.New(st, events.New(), current)
	if p.base != nil {
		if err := r.takeOver(ctx, st, tapes, p.base); err != nil {
			return nil, err
		}
	}
	// While the others are added, the catalog says of these too that it does not know everything on them, so
	// that none is replaced for that. The user can still read them, or go on without them.
	unread := p.unread()
	err = st.WriteTx(ctx, func(q *gen.Queries) error {
		for _, uuid := range unread {
			if err := q.SetRecoveryTape(ctx, gen.SetRecoveryTapeParams{VolumeUuid: uuid, State: string(Skipped), Since: p.base.Info.WrittenAt.Unix()}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, c := range p.adds {
		_, err := r.add(ctx, st, tapes, c)
		if errors.Is(err, library.ErrNotOurs) {
			r.Log.WarnContext(ctx, "a tape does not fit to the recovered catalog, so it is left out", "tape", c.Info.Tape, "volume", c.Info.VolumeUUID)
			r.mu.Lock()
			defer r.mu.Unlock()
			return nil, errors.Join(errDropped, os.RemoveAll(c.dir))
		}
		if err != nil {
			return nil, fmt.Errorf("add the files on %s: %w", c.Info.Tape, err)
		}
	}
	// Also of those of which the catalog has everything, and which add nothing.
	err = tapes.Change(ctx, func(tx *library.Tx) error {
		for _, uuid := range p.noEnd {
			if err := tx.RecoveredNoEnd(uuid); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	made.MadeOf = p.madeOf() // only now it is certain what of the lists could be used
	err = st.WriteTx(ctx, func(q *gen.Queries) error {
		for _, uuid := range unread {
			if err := q.DeleteRecoveryTape(ctx, uuid); err != nil {
				return err
			}
		}
		if err := p.noteUnlisted(ctx, q); err != nil {
			return err
		}
		for _, c := range p.ours {
			if err := addNames(ctx, q, c); err != nil {
				return err
			}
		}
		return errors.Join(q.ReopenSetup(ctx), q.SetRecoveryState(ctx, gen.SetRecoveryStateParams{State: "recovered", MadeOf: made.MadeOf}))
	})
	if err != nil {
		return nil, err
	}
	rows, err := st.Read().ListRecoveryTapes(ctx)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		made.Lacks[row.VolumeUuid] = Has(row.State)
	}
	scans, err := st.Read().ListLastScans(ctx, 1)
	if err != nil {
		return nil, err
	}
	for _, s := range scans {
		made.Scan = s.ID
	}
	list, err := tapes.Tapes(ctx)
	for _, t := range list {
		made.Tapes = append(made.Tapes, Tape{Tape: t})
	}
	return made, err
}

// takeOver makes a catalog of the copy on a tape: it ends the jobs that were at work, and
// closes the tape, which was not done yet when the copy was made.
func (r *Recovery) takeOver(ctx context.Context, st *store.Store, tapes *library.Library, base *collected) error {
	if err := tapes.Change(ctx, func(tx *library.Tx) error { return tx.CloseDescribed(described(base)) }); err != nil {
		return err
	}
	finished, err := r.finishedOn(ctx, st, tapes, base)
	if err != nil {
		return err
	}
	ended, err := job.EndAll(ctx, st, lostWith(base)+" This job was not done when that copy was made, so it ends here.", finished)
	if err != nil {
		return err
	}
	return tapes.Change(ctx, func(tx *library.Tx) error {
		for _, id := range ended {
			if err := tx.Release(id); err != nil {
				return err
			}
		}
		return nil
	})
}

func lostWith(base *collected) string {
	return "The data folder was lost, and the catalog comes from " + base.Info.Tape + "."
}

// finishedOn returns what recognises the job that has made the copy of the catalog on a tape, for
// job.EndAll, or nil if that job cannot have been finished.
//
// A job describes a tape only after it has read back what it has written there, and has taken off what was
// wrong. So the copy proves that everything it lists is on the tape and was read back. It is made before
// the job reads the description back and looks whether anything is left for another tape, so nobody can know
// these two from it.
func (r *Recovery) finishedOn(ctx context.Context, st *store.Store, tapes *library.Library, base *collected) (func(job.Record) *job.Finish, error) {
	if r.Finished == nil {
		return nil, nil
	}
	i := &base.Info
	t, err := tapes.Tape(ctx, i.Tape)
	if err != nil {
		return nil, err
	}
	unread, err := catalog.New(st).Unverified(ctx, t.Row, catalog.Recorded{}, 1)
	if err != nil || len(unread) > 0 {
		return nil, err
	}
	return func(one job.Record) *job.Finish {
		result, ok := r.Finished(one, i.VolumeUUID)
		if !ok {
			return nil
		}
		return &job.Finish{
			Detail: fmt.Sprintf("%s This is what the copy of the catalog on %s says, which the job made at its end.", result, i.Tape),
			Log: lostWith(base) + fmt.Sprintf(" This job made that copy at its end. Its files were on tape by then and had been read back, so it counts as done. "+
				"The copy cannot say whether the job read the description of %s back too, or did anything after that. To be certain, add a check of %s to the queue.", i.Tape, i.Tape),
			At: i.WrittenAt,
		}
	}, nil
}

func described(c *collected) library.Described {
	i := &c.Info
	var before []string
	if i.Chain != nil {
		for _, t := range i.Chain.Tapes {
			if t.VolumeUUID != i.VolumeUUID {
				before = append(before, t.VolumeUUID)
			}
		}
	}
	return library.Described{
		Before: before,
		ID:     i.Tape, Barcode: i.Barcode, Generation: i.Generation, Cartridge: c.Cartridge, UUID: i.VolumeUUID,
		Collection: i.Collection.ID, Volume: i.Volume, FirstVolume: i.FirstVolume, Incomplete: i.Incomplete, Copy: i.Copy, Full: i.Full, FormattedAt: i.FormattedAt, WrittenAt: i.WrittenAt, Usage: c.Usage, OwnBytes: c.Bytes,
		NoEnd: c.NoEnd,
	}
}

// prepareFresh prepares an empty catalog, for somebody who has recovered one and does not want
// it. The caller holds mu.
func (r *Recovery) prepareFresh(ctx context.Context) error {
	dir := r.path(prepareFolder)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	st, err := store.Open(ctx, dir)
	if err != nil {
		return err
	}
	err = st.WriteTx(ctx, func(q *gen.Queries) error {
		return q.SetRecoveryState(ctx, gen.SetRecoveryStateParams{State: "fresh"})
	})
	if err := errors.Join(err, st.Close()); err != nil {
		return err
	}
	return writeJSON(r.path(preparedFile), prepared{MadeOf: "fresh", Fresh: true})
}

func ignoreMissing(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func copyFile(ctx context.Context, to, from string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, guard.Reader(ctx, in))
	return errors.Join(err, out.Close())
}
