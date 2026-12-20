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

	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/settings"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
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
}

func planOf(all []*collected) plan {
	p := plan{base: newest(all)}
	for _, c := range slices.Backward(all) {
		switch {
		case c == p.base:
		case p.base == nil || !c.Info.WrittenAt.Before(p.base.Info.WrittenAt) || slices.Contains(p.base.Incomplete, c.Info.VolumeUUID):
			p.adds = append(p.adds, c)
		case slices.Contains(p.base.Open, c.Info.VolumeUUID):
			p.answers = append(p.answers, c)
		}
	}
	return p
}

// madeOf is a hash of everything on which the catalog depends.
func (p plan) madeOf() string {
	sum := sha256.New()
	one := func(what string, c *collected) {
		fmt.Fprintf(sum, "%s %q %d %t\n", what, c.Info.VolumeUUID, c.Info.WrittenAt.Unix(), c.Partly)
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
	if last == nil || last.MadeOf != p.madeOf() {
		say("Making the catalog from what the tapes say.")
		if last, err = r.make(ctx, p); errors.Is(err, errDropped) {
			return r.prepare(ctx, say) // without the tape that was not ours
		} else if err != nil {
			return err
		}
	}
	for i := range last.Tapes {
		t := &last.Tapes[i]
		t.Has = hasOf(p, all, t.Tape)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return writeJSON(r.path(preparedFile), last)
}

// hasOf says whether the catalog has everything on a tape.
func hasOf(p plan, all []*collected, t library.Tape) Has {
	i := slices.IndexFunc(all, func(c *collected) bool { return c.Info.VolumeUUID == t.UUID })
	incomplete := p.base != nil && slices.Contains(p.base.Incomplete, t.UUID)
	switch {
	case i >= 0 && all[i] == p.base:
		return Source
	case i >= 0 && all[i].Partly && slices.Contains(p.adds, all[i]):
		return Damaged
	case i >= 0:
		return Read
	case t.InUse() && (!t.Full || incomplete):
		return Wanted
	}
	return Known
}

// errDropped means that something that was collected was not of this library, and is gone.
var errDropped = errors.New("a tape of another library was collected")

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
	made := &prepared{MadeOf: p.madeOf()}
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
	current, err := settings.Open(ctx, r.Env, st)
	if err != nil {
		return nil, err
	}
	tapes := library.New(st, events.New(), current)
	if p.base != nil {
		if err := takeOver(ctx, st, tapes, p.base); err != nil {
			return nil, err
		}
	}
	for _, c := range p.adds {
		err := add(ctx, st, tapes, c)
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
	err = st.WriteTx(ctx, func(q *gen.Queries) error {
		return errors.Join(q.ReopenSetup(ctx), q.SetRecoveryState(ctx, gen.SetRecoveryStateParams{State: "recovered", MadeOf: made.MadeOf}))
	})
	if err != nil {
		return nil, err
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
func takeOver(ctx context.Context, st *store.Store, tapes *library.Library, base *collected) error {
	if err := tapes.Change(ctx, func(tx *library.Tx) error { return tx.CloseDescribed(described(base)) }); err != nil {
		return err
	}
	ended, err := job.EndAll(ctx, st, "The data folder was lost, and the catalog comes from "+base.Info.Tape+". This job was not done when that copy was made, so it ends here.")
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

func described(c *collected) library.Described {
	i := &c.Info
	return library.Described{
		ID: i.Tape, Barcode: i.Barcode, Generation: i.Generation, Cartridge: c.Cartridge, UUID: i.VolumeUUID,
		Collection: i.Collection.ID, Volume: i.Volume, FirstVolume: i.FirstVolume, Incomplete: i.Incomplete, Partly: c.Partly, Copy: i.Copy, Full: i.Full, FormattedAt: i.FormattedAt, WrittenAt: i.WrittenAt, Usage: c.Usage,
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
	_, err = io.Copy(out, cancellable{ctx, in})
	return errors.Join(err, out.Close())
}

// cancellable ends with ctx.
type cancellable struct {
	ctx context.Context
	r   io.Reader
}

func (c cancellable) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}
