package rebuilding

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/relay"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/library/checking"
	"github.com/tapeshelf-org/tapeshelf/internal/library/worktape"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/pack"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// This file is the job kind migrate: it brings everything that is on the tapes of a collection to new
// tapes of a later generation. "Moving a collection to new tapes" in docs/product.md has the rules.
//
// To the job, it is one rebuild after the other. A round brings the files of one old tape to the new
// one that is made at the moment, and takes what the old tape cannot give from the places that a
// rebuild asks, in the same order. What nobody has is on the list of what the new tape lacks. When all
// rounds of a new tape are over, it is read back as a whole and closed, and the next one begins.
//
// With two drives, the files of a round go straight from one tape to the other, as for a copy; only
// what was missing goes through the staging folder. With one drive, everything does.
//
// Until somebody replaces the old tapes, they are the ones that count: the new ones are on
// library.Standby, where the catalog counts nothing. Nothing is ever written to an old tape.
//
// A new tape that turns out to be of no use costs all of its rounds, because the folder has only the
// files of one old tape. Those that were finished before stay, also when the job ends early: the next
// job for the collection moves the rest.
//
// A blank tape is formatted only when something can be written to it, as for a rebuild. With one drive,
// a round that has found nothing anywhere ends without it, and the next round asks for the next old
// tape. With two drives, probe reads the old tape first, until a file of it is right. If none is, the
// round goes through the staging folder. If the new tape is formatted after such rounds, it gets their
// lists of what it lacks then (Spared). A job that could read nothing at all fails without a new tape.

// MoveName is the name of the kind in the API.
const MoveName = collection.MoveJob

// MoveRequest is the parameters of the job.
type MoveRequest struct {
	Collection string `json:"collection"` // the slug
}

// Spec describes a job for a request.
func (r MoveRequest) Spec() job.Spec {
	content, err := json.Marshal(r)
	if err != nil {
		panic(err) // a string is always valid
	}
	return job.Spec{Kind: MoveName, Params: content}
}

// Mover implements job.Kind, job.Ender, job.Pairer, job.Chooser and job.Presenter.
type Mover struct{ *Kind }

var (
	_ job.Kind      = (*Mover)(nil)
	_ job.Ender     = (*Mover)(nil)
	_ job.Pairer    = (*Mover)(nil)
	_ job.Chooser   = (*Mover)(nil)
	_ job.Presenter = (*Mover)(nil)
)

// NewMover returns the kind. Register it as MoveName.
func NewMover(c Config) *Mover { return &Mover{&Kind{Base: relay.New(c.Config, MoveName), c: c}} }

// Tidy deletes once what earlier jobs have left in the staging folder. Nothing adds a job of this kind
// by itself.
func (k *Mover) Tidy(ctx context.Context, jobs *job.Engine) error {
	if k.swept.Load() {
		return nil
	}
	if err := k.Sweep(ctx, jobs, MoveName); err != nil {
		return err
	}
	k.swept.Store(true)
	return nil
}

// Moved says how far a job is with a collection, and what came from where.
type Moved struct {
	Generation tape.Generation
	Tapes      []MovedTo // in the order in which they are written
	// At is the new tape that is made now.
	At int
}

// MovedTo is a new tape.
type MovedTo struct {
	Tape        string // its number, or "" before the job has come to it
	Name        string // such as "PS5 Vol. 1–3"
	First, Last int    // volumes
	Bytes       int64  // on the old tapes
	From        []MovedFrom
	// Round is the number of the old tapes that are done.
	Round int
	// Done means that everything on the tape was read back.
	Done bool `json:",omitempty"`
}

// MovedFrom is an old tape. The numbers are 0 before its round is over.
type MovedFrom struct {
	Tape   string
	Volume int
	// Files is how many files the volume should have. FromNAS are those that the tape could not give
	// and the NAS had, FromOthers those that came from Others, and Missing those that nobody has.
	Files      int64    `json:",omitempty"`
	FromNAS    int64    `json:",omitempty"`
	FromOthers int64    `json:",omitempty"`
	Others     []string `json:",omitempty"`
	Missing    int64    `json:",omitempty"`
	// Changed is how many files on the NAS had other content than the catalog, so that they were not
	// used.
	Changed int64 `json:",omitempty"`
	// Away are those of Missing that are only on AwayOn, tapes at another place that nobody has
	// brought.
	Away   int64    `json:",omitempty"`
	AwayOn []string `json:",omitempty"`
	// Older is what other copies of the volume have that the catalog does not know on the tape, such as a
	// first copy that a recovery has kept. It belongs to Files. Before the round, it is an estimate.
	Older catalog.Amount `json:",omitzero"`
}

// move is the part of the checkpoint that only a move has. The other parts are about the present round.
type move struct {
	Moved
	// Both means that the files go straight from one drive to the other one, and Over that the old tape
	// was read as a whole on that way.
	Both bool `json:",omitempty"`
	Over bool `json:",omitempty"`
	// Begun means that nothing is left of the round before.
	Begun bool `json:",omitempty"`
	// Unread is how many files could not be taken on that way.
	Unread int `json:",omitempty"`
	// Since is where reading into the folder began, if the first files went straight to the new tape.
	Since *checking.State `json:",omitempty"`
	// Spared is how many rounds of the present new tape have ended before it was formatted, because
	// nothing of them could be read. The new tape gets their lists of what it lacks when it is.
	Spared int `json:",omitempty"`
}

func (m *Moved) now() *MovedTo { return &m.Tapes[min(m.At, len(m.Tapes)-1)] }

// from is the old tape of the round, or the last one if all are done.
func (t *MovedTo) from() *MovedFrom { return &t.From[min(t.Round, len(t.From)-1)] }

func (t *MovedTo) read() bool { return t.Round >= len(t.From) }

// old returns the numbers of the old tapes in a sentence.
func (t *MovedTo) old() string {
	all := make([]string, len(t.From))
	for i, f := range t.From {
		all[i] = f.Tape
	}
	return listed(all)
}

func listed(all []string) string {
	if len(all) < 2 {
		return strings.Join(all, "")
	}
	return strings.Join(all[:len(all)-1], ", ") + " and " + all[len(all)-1]
}

// Moved returns how far a job is, or nil if it has not begun.
func (k *Mover) Moved(j job.Record) (*Moved, error) {
	var c checkpoint
	if err := j.Load(&c); err != nil || c.Move == nil {
		return nil, err
	}
	return &c.Move.Moved, nil
}

// moveSteps are those that are left of the present new tape.
func (c *checkpoint) moveSteps() (steps []string) {
	m := c.Move
	if t := m.now(); !t.read() {
		if !c.Staged && (!m.Both || m.Over) {
			steps = append(steps, job.StepRead)
		}
		if c.UUID == "" {
			steps = append(steps, job.StepFormat)
		}
		steps = append(steps, job.StepWrite)
	}
	return append(steps, job.StepVerify, job.StepFinalize)
}

// Ended implements job.Ender. New tapes that are complete wait until somebody replaces the old ones.
// The one that was not complete is retired, because nobody goes on with it.
func (k *Mover) Ended(ctx context.Context, q *gen.Queries, ended job.Record) (func(), error) {
	var c checkpoint
	if err := ended.Load(&c); err != nil {
		return nil, err
	}
	return k.In(ctx, q, func(tx *library.Tx) error {
		if err := tx.Release(ended.ID); err != nil || c.Move == nil || c.Move.now().Done {
			return err
		}
		if old, err := tx.Tape(c.Move.now().from().Tape); err == nil { // its collection can be gone
			if err := catalog.In(ctx, q).ResetMissing(old.Row, true); err != nil {
				return err
			}
		}
		if c.UUID == "" {
			return nil
		}
		if left, err := tx.Tape(c.Tape); err != nil || !left.InUse() {
			return nil
		}
		return tx.Retire(c.Tape)
	})
}

// Look implements job.Kind.
func (k *Mover) Look(ctx context.Context, r job.Record, drive tape.DriveInfo, status tape.Status) (job.Sight, error) {
	if r.Wait.Reason != job.ReasonTape {
		return k.Blank.Look(ctx, *r.Wait, drive, status)
	}
	var c checkpoint
	if err := r.Load(&c); err != nil {
		return job.NotYet, err
	}
	if c.Move == nil {
		return job.Right, nil
	}
	if c.moveSteps()[0] == job.StepRead {
		ask := c.asks()
		t, err := k.Library.Tape(ctx, ask.Tape)
		if err != nil || !k.reads(t, drive) {
			return job.Right, nil // Step goes on without it
		}
		if status.Tape == nil {
			return job.NotYet, nil
		}
		return ask.Look(status.Tape), nil
	}
	if why, err := k.Unusable(ctx, &c.State, drive); why != "" || err != nil {
		return job.Right, err // the same
	}
	if status.Tape == nil {
		return job.NotYet, nil
	}
	if c.Foreign(status.Tape) == "" && !status.Tape.WriteProtected {
		return job.Right, nil
	}
	return job.Wrong, nil // Step ejects it and says why
}

// LookAtBoth implements job.Pairer.
func (k *Mover) LookAtBoth(ctx context.Context, r job.Record, writes, reads job.InDrive) (job.Sight, error) {
	var c checkpoint
	if err := r.Load(&c); err != nil {
		return job.NotYet, err
	}
	if c.Move == nil {
		return job.Right, nil
	}
	if c.Move.Over {
		// Only what was missing is left, and each of its steps needs one of the two tapes.
		side := writes
		if c.moveSteps()[0] == job.StepRead {
			side = reads
		}
		return k.Look(ctx, r, side.Info, side.Status)
	}
	from := c.Move.now().from().Tape
	old, err := k.Library.Tape(ctx, from)
	if err != nil || !k.reads(old, reads.Info) {
		return job.Right, nil // Step goes on without it
	}
	if why, err := k.Unusable(ctx, &c.State, writes.Info); why != "" || err != nil {
		return job.Right, err
	}
	return k.BothIn(ctx, from, &c.State, &c.Read, r.Wait, writes, reads)
}

// Alone implements job.Pairer: one drive must do it all, and the staging folder must have room for what
// is left of the old tape.
func (k *Mover) Alone(ctx context.Context, r job.Record) (bool, error) {
	var c checkpoint
	var of MoveRequest
	if err := errors.Join(r.Load(&c), r.Params(&of)); err != nil {
		return false, err
	}
	if c.Move == nil {
		p, err := k.Plan(ctx, of.Collection)
		return err == nil && p.refused == nil && p.alone != "" && p.HasRoom, err
	}
	var used int64
	for i, t := range c.Move.Tapes[c.Move.At:] {
		for _, f := range t.From[min(t.Round, len(t.From)):] {
			old, err := k.Library.Tape(ctx, f.Tape)
			if err != nil {
				return false, nil
			}
			if k.aloneFor(c.Move.Generation, old.Generation) == "" {
				return false, nil
			}
			left := old.Usage.Used() + f.Older.Bytes
			if i == 0 && f.Tape == t.from().Tape {
				left = max(left-c.Read.Done.Bytes, 0)
			}
			used = max(used, left)
		}
	}
	free, err := k.FreeRoom()
	return err == nil && free >= relay.Needs(used), nil // after an error nothing can be written there
}

// Step implements job.Kind.
func (k *Mover) Step(ctx context.Context, run *job.Run) (job.Outcome, error) {
	w, err := k.work(ctx, run)
	if err != nil {
		return w.Explain(ctx, job.Outcome{}, err)
	}
	if a := run.Wait; a != nil && a.Answer == problem.FinishWithout && !w.c.NoNAS {
		w.c.NoNAS = true
		if err := w.Save(nil); err != nil {
			return w.Explain(ctx, job.Outcome{}, err)
		}
	}
	out, err := w.step(ctx)
	// Close can change what comes next: it begins a new tape or a round again.
	if out, err = w.Close(ctx, out, err); err != nil {
		return out, err
	}
	if err := w.sayNext(); err != nil {
		return w.Explain(ctx, out, relay.OfStore(err))
	}
	return out, nil
}

// Present implements job.Presenter.
func (k *Mover) Present(r job.Record, tapes []string, two bool) ([]string, error) {
	var c checkpoint
	if err := r.Load(&c); err != nil {
		return nil, err
	}
	switch {
	case c.Move != nil:
		return c.present(c.Move.now().from().Tape), nil
	case two: // the job is new, see design
		return []string{tapes[0], tapes[len(tapes)-1]}, nil
	}
	return tapes[:1], nil
}

func (w *work) step(ctx context.Context) (job.Outcome, error) {
	m := w.c.Move
	if why, err := w.Unusable(ctx, &w.c.State, w.Drive.Info()); err != nil {
		return job.Outcome{}, relay.OfStore(err)
	} else if why != "" && !w.c.Closed {
		if err := w.Leave(why); err != nil {
			return job.Outcome{}, err
		}
	}
	if err := w.lackSpared(); err != nil {
		return job.Outcome{}, err
	}
	if m.Both && !m.now().read() && w.Run.Pair() == nil {
		if err := w.alone(); err != nil {
			return job.Outcome{}, err
		}
	}
	if !m.now().read() {
		if err := w.round(ctx); err != nil {
			return job.Outcome{}, err
		}
	}
	name := w.Run.Step()
	if want := w.c.moveSteps(); name != want[0] && (name != job.StepFinalize || want[0] != job.StepVerify) {
		return job.Instead(want...), nil
	}
	if err := w.name(); err != nil {
		return job.Outcome{}, err
	}
	switch name {
	case job.StepRead:
		if m.Both && w.Run.Second() == nil {
			number := cmp.Or(w.c.asks().Tape, w.r.Tape)
			w.Run.Detail("Insert " + number + " in the drive that only reads.")
			return job.WaitFor(job.Wait{Reason: job.ReasonTape, Tape: number}).InBoth("", nil), nil
		}
		out, err := w.read(ctx)
		if err == nil && w.c.Staged && w.c.Files == 0 && w.c.UUID == "" {
			return w.nextRound(ctx) // nothing was found that needs a blank tape
		}
		return w.BelongsIn(out, w.source()), w.ofSource(err)
	case job.StepFormat:
		if m.Both && !m.Over {
			if out, ok, err := w.BothThere(ctx, &w.c.Read); !ok || err != nil {
				return out, err
			}
			if out, ok, err := w.probe(ctx); !ok || err != nil {
				return out, err
			}
		}
		w.Used = m.now().Bytes
		out, err := w.Format(ctx)
		return w.BelongsIn(out, w.Drive), err
	case job.StepWrite:
		if m.Both && !m.Over {
			return w.straight(ctx)
		}
		if whole, err := w.Open(); err != nil || whole && len(w.Files.Files) == 0 {
			if err != nil {
				return job.Outcome{}, err
			}
			return w.nextRound(ctx) // nothing was missing that anybody had
		}
		if err := w.Files.Close(); err != nil {
			return job.Outcome{}, relay.FolderError{Err: err}
		}
		out, err := w.Write(ctx)
		if err != nil || !out.Ends() {
			return w.BelongsIn(out, w.Drive), err
		}
		return w.nextRound(ctx)
	case job.StepVerify:
		return w.Verify(ctx)
	}
	return w.close(ctx)
}

// Resume implements job.Kind. Every step finds out by itself where it was. Only after a power cut
// the user has to know of it.
func (k *Mover) Resume(ctx context.Context, run *job.Run) (job.Outcome, error) {
	w, err := k.work(ctx, run)
	if err != nil {
		return w.Explain(ctx, job.Outcome{}, err)
	}
	return w.AfterPowerCut(ctx)
}

// work prepares a call of Step or Resume. The first one decides for good what goes where. After an error,
// the result is only for Explain.
func (k *Mover) work(ctx context.Context, run *job.Run) (*work, error) {
	w := &work{k: k.Kind}
	w.Work = &relay.Work{Base: k.Base, Owner: w, Run: run, Drive: run.Drive(), State: &w.c.State}
	var of MoveRequest
	if err := errors.Join(run.Load(&w.c), run.Params(&of)); err != nil {
		return w, err
	}
	if w.c.Move == nil {
		if err := k.design(ctx, w, of.Collection); err != nil {
			return w, err
		}
	}
	w.aim()
	return w, nil
}

// aim points the fields of the work at the present round.
func (w *work) aim() {
	m, t := w.c.Move, w.c.Move.now()
	w.r = Request{Tape: t.from().Tape}
	w.From, w.Becomes = w.r.Tape, "the new tape for "+t.Name
	w.Joins = &relay.Joining{
		All: t.old(), Only: m.Generation, Open: m.At == len(m.Tapes)-1, Manifests: ontape.Manifests{},
		Rest: fmt.Sprintf("Nothing has changed on %s. The job reads everything again, and writes it on the next blank tape.", t.old()),
	}
	for _, f := range t.From[min(t.Round+1, len(t.From)):] {
		w.Joins.Later = append(w.Joins.Later, f.Tape)
	}
	for _, f := range t.From {
		if file := w.manifestOf(f.Tape); isFile(file) {
			w.Joins.Manifests[f.Tape] = file
		}
	}
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// manifestOf returns where the manifest of an old tape waits for the end of the new one.
func (w *work) manifestOf(number string) string {
	return filepath.Join(w.Folder(w.Run.ID), relay.KeptFolder, number+".csv.zst")
}

// design stores what the job is going to do.
func (k *Mover) design(ctx context.Context, w *work, collection string) error {
	p, err := k.Plan(ctx, collection)
	if err != nil {
		return err
	}
	if err := p.Refused(); err != nil {
		return err
	}
	m := &move{Moved: Moved{Generation: p.Generation}, Both: w.Run.Pair() != nil}
	for _, t := range p.Tapes {
		to := MovedTo{Name: t.Name, First: t.First, Last: t.Last, Bytes: t.Bytes}
		for _, old := range t.Tapes {
			to.From = append(to.From, MovedFrom{Tape: old.ID, Volume: old.Volume, Older: p.older[old.ID]})
		}
		m.Tapes = append(m.Tapes, to)
	}
	w.c.Move, w.collection = m, collection
	if err := w.begin(); err != nil {
		return err
	}
	for _, t := range m.Tapes {
		if err := w.Tell("%s goes on a tape of its own, from %s: %s.", t.Name, t.old(), relay.Size(t.Bytes)); err != nil {
			return err
		}
	}
	for _, says := range p.stays {
		if err := w.Tell("%s", says); err != nil {
			return err
		}
	}
	if len(p.Left) > 0 {
		return w.Tell("No tape counts that has %s, so nothing is copied of it, and it stays as it is.", volumes(p.Left))
	}
	return nil
}

func volumes(all []int) string {
	text := make([]string, len(all))
	for i, n := range all {
		text[i] = fmt.Sprintf("Vol. %d", n)
	}
	return listed(text)
}

// begin gets a number for the present new tape.
func (w *work) begin() error {
	err := w.Save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		return w.In(ctx, q, func(tx *library.Tx) error {
			made, err := w.Reserve(tx)
			w.c.Own = worktape.Own{Tape: made.ID}
			w.c.Move.now().Tape = made.ID
			return err
		})
	})
	if err != nil {
		return err
	}
	if err := w.Run.SetTapes(w.Tapes()...); err != nil {
		return relay.OfStore(err)
	}
	return nil
}

// movedTapes are all tapes of the job: those that are read, and the new ones that have a number.
func (w *work) movedTapes() (all []string) {
	for i, t := range w.c.Move.Tapes {
		for _, f := range t.From {
			all = append(all, f.Tape)
		}
		switch {
		case i == w.c.Move.At:
			all = append(append(all, w.c.Passed...), w.c.State.Tape)
		case t.Tape != "":
			all = append(all, t.Tape)
		}
	}
	return all
}

// reserveMoved is Reserve. If the job had a tape, all of its rounds begin again.
func (w *work) reserveMoved(tx *library.Tx) (library.Tape, error) {
	t := w.c.Move.now()
	if w.c.UUID != "" {
		t.Round, w.c.Move.Spared = 0, 0
		for i, f := range t.From {
			t.From[i] = MovedFrom{Tape: f.Tape, Volume: f.Volume, Older: f.Older}
		}
		w.forget()
		w.aim()
	}
	old, err := tx.Tape(t.From[0].Tape)
	if err != nil {
		return old, err
	}
	made, err := tx.Reserve(w.Run.ID, library.Target{Collection: old.Collection, Volume: t.Last, Copy: 1, Instead: true, Moves: true, From: t.First})
	t.Tape = made.ID
	return made, err
}

// forget ends a round in the checkpoint.
func (w *work) forget() {
	m := w.c.Move
	w.c.Phase, w.c.Read, w.c.Ask, w.c.At, w.c.Passed = readOld, checking.State{}, checking.State{}, catalog.MissingAt{}, nil
	w.c.Staged, w.c.Bytes, w.c.Lacks, w.c.Files = false, 0, 0, 0
	m.Over, m.Begun, m.Unread, m.Since = false, false, 0, nil
}

// round makes sure that nothing is left of the round before. With two drives, it also passes an old
// tape that cannot be read any more.
func (w *work) round(ctx context.Context) error {
	m := w.c.Move
	old, err := w.Library.Tape(ctx, w.r.Tape)
	if err != nil {
		return err
	}
	if !m.Begun {
		if _, err := w.Open(); err != nil {
			return err
		}
		if err := w.Files.Clear(); err != nil {
			return relay.FolderError{Err: err}
		}
		m.Begun = true
		err := w.Save(func(ctx context.Context, q *gen.Queries) (func(), error) {
			return nil, errors.Join(catalog.In(ctx, q).ResetMissing(old.Row, true), w.besides(ctx, q, m.now().from()))
		})
		if err != nil {
			return err
		}
		if n := m.now().from().Older.Files; n > 0 {
			err := w.Tell("%s that other copies of the volume have %s not on %s, as far as the catalog knows. The job brings what it finds of that too.", relay.Count(n, "file"), isAre(n), old.ID)
			if err != nil {
				return err
			}
		}
	}
	if !m.Both || m.Over || w.Run.Second() == nil || w.k.reads(old, w.source().Info()) {
		return nil
	}
	if err := w.Tell("%s, so nothing is read from it.", relay.Unreadable(old, w.source().Info())); err != nil {
		return err
	}
	return w.over(ctx, old)
}

// besides puts on the list of what an old tape lacks what only the other copies of its volumes have. So the
// round looks for that as for a file that the tape cannot give, and the new tape lacks what nobody finds.
func (w *work) besides(ctx context.Context, q *gen.Queries, f *MovedFrom) error {
	tx, err := w.Library.In(ctx, q)
	if err != nil {
		return err
	}
	old, err := tx.Tape(f.Tape)
	if err != nil {
		return err
	}
	files := catalog.In(ctx, q)
	before, err := files.SumMissing(old.Row, catalog.MissingWanted)
	if err != nil {
		return err
	}
	for _, t := range library.Beside(tx.Tapes(), old) {
		if err := files.MissOfOlder(old.Row, t.Row); err != nil {
			return err
		}
	}
	after, err := files.SumMissing(old.Row, catalog.MissingWanted)
	f.Older = catalog.Amount{Files: after.Files - before.Files, Bytes: after.Bytes - before.Bytes}
	return err
}

func isAre(files int64) string {
	if files == 1 {
		return "is"
	}
	return "are"
}

// cameFrom returns where the files are counted that come from a tape, or nil.
func (w *work) cameFrom(t, old library.Tape) *int64 {
	if w.c.Move == nil || t.Row == old.Row {
		return nil
	}
	f := w.c.Move.now().from()
	if !slices.Contains(f.Others, t.ID) {
		f.Others = append(f.Others, t.ID)
	}
	return &f.FromOthers
}

// ejectFrom is Eject for one of the drives of the job.
func (w *work) ejectFrom(drive tape.Drive, uuid string) error { return relay.EjectFrom(drive, uuid) }

// source is the drive that reads old tapes.
func (w *work) source() tape.Drive {
	if w.c.Move != nil && w.c.Move.Both && w.Run.Second() != nil {
		return w.Run.Second()
	}
	return w.Drive
}

// ofSource marks an error of the drive that reads, if that is not the one of the job.
func (w *work) ofSource(err error) error {
	if err != nil && w.source() != w.Drive && errors.Is(err, tape.ErrDriveGone) {
		return job.SecondGone{Err: err}
	}
	return err
}

// straight is the step write with two drives.
func (w *work) straight(ctx context.Context) (job.Outcome, error) {
	if out, ok, err := w.BothThere(ctx, &w.c.Read); !ok || err != nil {
		return out, err
	}
	m := w.c.Move
	if out, done, err := w.Straight(ctx, w.Run.Second(), &w.c.Read, &m.Unread); !done || err != nil {
		return out, err
	}
	old, err := w.Library.Tape(ctx, w.r.Tape)
	if err != nil {
		return job.Outcome{}, err
	}
	if out, done, err := w.history(ctx, old); !done || err != nil {
		return w.BelongsIn(out, w.source()), w.ofSource(err)
	}
	if err := w.over(ctx, old); err != nil {
		return job.Outcome{}, err
	}
	missing, err := w.Catalog.SumMissing(ctx, old.Row, catalog.MissingWanted)
	if err != nil {
		return job.Outcome{}, relay.OfStore(err)
	}
	if missing.Files == 0 {
		return w.nextRound(ctx)
	}
	if err := w.Tell("%s of %s did not come from there, so the job looks elsewhere.", relay.Count(missing.Files, "file"), old.ID); err != nil {
		return job.Outcome{}, err
	}
	return job.End(w.c.moveSteps()...), nil
}

// over says that the old tape has given what it can on the way with two drives.
func (w *work) over(ctx context.Context, old library.Tape) error {
	if err := w.missed(ctx, old); err != nil {
		return err
	}
	w.c.Move.Over, w.c.Phase = true, readRest
	w.c.Named, w.c.Names = false, nil // those in the folder get theirs later
	return w.Save(nil)
}

// missed lists what neither the new tape nor the folder has of an old one.
func (w *work) missed(ctx context.Context, old library.Tape) error {
	lacking := false
	for after := (catalog.Recorded{}); !lacking; {
		page, err := w.Catalog.ToCheck(ctx, old.Row, after, atOnce)
		if err != nil {
			return relay.OfStore(err)
		}
		if len(page) == 0 {
			return nil
		}
		after = page[len(page)-1].Recorded
		lacking = w.Files == nil || slices.ContainsFunc(page, func(f catalog.ToCheck) bool { return !w.Files.Has(f.ID) })
	}
	if err := w.storeRead(func(tx catalog.Tx) error { return tx.MissUnlessOn(old.Row, w.c.Row) }); err != nil {
		return err
	}
	if w.Files == nil {
		return nil
	}
	for some := range slices.Chunk(w.Files.Files, atOnce) {
		err := w.storeRead(func(tx catalog.Tx) error {
			for _, f := range some {
				for _, id := range f.IDs {
					if err := tx.HasMissingPack(old.Row, id, catalog.MissingWanted, catalog.MissingLoose); err != nil {
						return err
					}
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// history keeps the manifest of an old tape for the new one. The job does without one that is damaged,
// because nothing depends on it.
func (w *work) history(ctx context.Context, old library.Tape) (out job.Outcome, done bool, err error) {
	to := w.manifestOf(old.ID)
	if isFile(to) {
		return out, true, nil
	}
	var why error
	out, done, err = w.Checking.UseIn(ctx, w.Run, w.source(), old, &w.c.Ask, w.saveRead, func(v tape.Volume) (out job.Outcome, done bool, err error) {
		folder, err := ontape.Open(ctx, v)
		if err == nil {
			err = folder.KeepManifest(ctx, to)
		}
		if err != nil && (ctx.Err() != nil || tape.IsFinal(err)) {
			return out, false, err
		}
		why = err
		return out, true, nil
	})
	if !done || err != nil || isFile(to) {
		return out, done, err
	}
	w.Log.WarnContext(ctx, "cannot keep the manifest of an old tape", "job", w.Run.ID, "tape", old.ID, "err", why)
	return out, true, w.Tell("The manifest of %s could not be read, so the new tape does not get it. The files do not need it.", old.ID)
}

// alone lets the job go on with the drive that it has, for good.
func (w *work) alone() error {
	m := w.c.Move
	m.Both = false
	if !m.Over {
		// What is on the new tape already stays there. The rest gets its names when it is written.
		m.Since = new(w.c.Read)
		w.c.Named, w.c.Names = false, nil
	}
	if err := w.Save(nil); err != nil {
		return err
	}
	return w.Tell("The other drive is not free, so what is left goes through the staging folder, and the job asks for the tapes one after the other.")
}

// nextRound ends the work with an old tape.
func (w *work) nextRound(ctx context.Context) (job.Outcome, error) {
	m, t := w.c.Move, w.c.Move.now()
	old, err := w.Library.Tape(ctx, w.r.Tape)
	if err != nil {
		return job.Outcome{}, err
	}
	f, has, spared := t.from(), int64(0), w.c.Row == 0 // no blank tape was formatted for it yet
	err = w.Save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		files := catalog.In(ctx, q)
		on, _, err := files.CountOnTape(old.Row)
		if err != nil {
			return nil, err
		}
		missing, err := files.SumMissing(old.Row, catalog.MissingWanted)
		if err != nil {
			return nil, err
		}
		if has, _, err = files.CountOnTape(w.c.Row); err != nil {
			return nil, err
		}
		f.Files, f.Missing = on+old.Missing+f.Older.Files, missing.Files
		t.Round++
		w.forget()
		w.NextTape()
		if spared {
			m.Spared = t.Round
			return nil, files.ResetMissing(old.Row, true) // see lackSpared
		}
		return nil, files.MovedMissing(old.Row, w.c.Row)
	})
	if err != nil {
		return job.Outcome{}, err
	}
	if err := w.Tell("%s", f.says(w.c.State.Tape)); err != nil {
		return job.Outcome{}, err
	}
	if err := w.ejectFrom(w.source(), old.UUID); err != nil {
		return job.Outcome{}, w.ofSource(err)
	}
	w.aim()
	if t.read() && has == 0 {
		return job.Outcome{}, relay.Failure(nil, "%s", t.nothing(spared))
	}
	if err := w.Run.SetTapes(w.Tapes()...); err != nil {
		return job.Outcome{}, relay.OfStore(err)
	}
	if spared {
		w.Run.Detail(fmt.Sprintf("%d of %d old tapes are done, and nothing of them could be read, so no blank tape was used yet.", t.Round, len(t.From)))
	} else {
		w.Run.Detail(fmt.Sprintf("%d of %d old tapes are on %s.", t.Round, len(t.From), m.now().Tape))
	}
	return job.End(w.c.moveSteps()...), nil
}

// nothing says why a job fails that could read nothing of the old tapes of a new one. spared means that
// no blank tape was formatted for it.
func (t *MovedTo) nothing(spared bool) string {
	var l lost
	for _, f := range t.From {
		l.add(lost{elsewhere: f.Away, on: f.AwayOn, nowhere: f.Missing - f.Away})
	}
	text := fmt.Sprintf("Nothing that is on %s could be read now, so there is nothing to move.", t.old())
	if l.files() > 0 {
		text += " " + l.String()
	}
	if spared {
		return text + " No blank tape was used, and the old tapes count as before."
	}
	return text + " The old tapes count as before."
}

// lackSpared gives the new tape, as soon as it is formatted, what the rounds before lacked, which had
// nothing for it. That is every file of their old tapes, because the tape was empty then.
func (w *work) lackSpared() error {
	m := w.c.Move
	if m.Spared == 0 || w.c.Row == 0 {
		return nil
	}
	spared := m.now().From[:m.Spared]
	m.Spared = 0
	return w.Save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		return w.In(ctx, q, func(tx *library.Tx) error {
			files := catalog.In(ctx, q)
			for _, f := range spared {
				old, err := tx.Tape(f.Tape)
				if err != nil {
					return err
				}
				if err := errors.Join(w.besides(ctx, q, &f), files.MissUnlessOn(old.Row, w.c.Row), files.MovedMissing(old.Row, w.c.Row)); err != nil {
					return err
				}
			}
			return nil
		})
	})
}

// errRight ends a probe: a file of the old tape is right, so the way straight to the new tape writes it.
var errRight = errors.New("the first file of the old tape is right")

// probe reads the old tape in the other drive before a blank tape is formatted for it, as the way
// straight to the new tape does: as a check, which stops as soon as the first file is right. Then ok is
// true, and the job formats the tape. Otherwise, the way straight would write nothing, so the old tape
// is read to its end, and the round goes through the staging folder, which asks the NAS and the other
// tapes before a blank tape is needed.
func (w *work) probe(ctx context.Context) (out job.Outcome, ok bool, err error) {
	old, err := w.Library.Tape(ctx, w.r.Tape)
	if err != nil {
		return job.Outcome{}, false, err
	}
	out, done, err := w.Checking.TakeBeside(ctx, w.Run, w.source(), old.ID, &w.c.Read, &prober{w: w})
	if errors.Is(err, errRight) {
		// The way straight reads it again from its beginning.
		if w.c.Read, err = w.Checking.StateOf(ctx, old); err != nil {
			return job.Outcome{}, false, err
		}
		return job.Outcome{}, true, w.Save(nil)
	}
	if !done || err != nil {
		return w.BelongsIn(out, w.source()), false, w.ofSource(err)
	}
	if err := w.Tell("The first file of %s could not be read, so nothing goes straight to the new tape. What can be found goes through the staging folder first, and a blank tape is formatted only if something is there.", old.ID); err != nil {
		return job.Outcome{}, false, err
	}
	if err := w.over(ctx, old); err != nil {
		return job.Outcome{}, false, err
	}
	return job.Instead(w.c.moveSteps()...), false, nil
}

// prober is the checking.Beside of probe. It keeps nothing.
type prober struct {
	w     *work
	wrong bool // a file before was not right
}

func (p *prober) Save(also func(context.Context, *gen.Queries) error) error {
	return p.w.Run.Save(&p.w.c, also)
}

func (p *prober) To(tape.File) (io.Writer, error) { return io.Discard, nil }

func (p *prober) Taken(_ int64, _ tape.File, wrong error) error {
	if p.wrong = p.wrong || wrong != nil || p.w.c.Read.Unreadable > 0; p.wrong {
		return nil
	}
	return errRight
}

func (p *prober) Volume() pack.Volume { return nil } // packs are compared on the way

func (p *prober) Opened(context.Context, []tape.File) error { return nil }

func (p *prober) Tells() bool { return false }

// says tells what came of an old tape.
func (f *MovedFrom) says(to string) string {
	if f.FromNAS == 0 && f.FromOthers == 0 && f.Missing == 0 {
		return fmt.Sprintf("Everything on %s is on %s: %s.", f.Tape, to, relay.Count(f.Files, "file"))
	}
	if f.Missing == f.Files {
		return fmt.Sprintf("Nothing that is on %s could be read now. %s", f.Tape, lost{elsewhere: f.Away, on: f.AwayOn, nowhere: f.Missing - f.Away})
	}
	var parts []string
	if f.FromNAS > 0 {
		parts = append(parts, fmt.Sprintf("%s came from the NAS.", relay.Count(f.FromNAS, "file")))
	}
	if f.FromOthers > 0 {
		parts = append(parts, fmt.Sprintf("%s came from %s.", relay.Count(f.FromOthers, "file"), listed(f.Others)))
	}
	if f.Away > 0 {
		parts = append(parts, fmt.Sprintf("%s missing and still only on %s.", are(f.Away), listed(f.AwayOn)))
	}
	if n := f.Missing - f.Away; n > 0 {
		parts = append(parts, fmt.Sprintf("%s missing, because nobody has the content any more.", are(n)))
	}
	return fmt.Sprintf("%s of %s are on %s. %s", relay.Count(f.Files-f.Missing, "file"), f.Tape, to, strings.Join(parts, " "))
}

// close is the step finalize. It begins the next new tape if there is one.
func (w *work) close(ctx context.Context) (job.Outcome, error) {
	m, t := w.c.Move, w.c.Move.now()
	out, err := w.Finalize(ctx, func(made library.Tape) string {
		missing := int64(0)
		for _, f := range t.From {
			missing += f.Missing
		}
		text := fmt.Sprintf("%s has everything that is on %s, and all of it was read back.", made.ID, t.old())
		if missing > 0 {
			text = fmt.Sprintf("%s has what could be read of %s, and all of it was read back. %s missing, which the page about %s lists.", made.ID, t.old(), are(missing), made.ID)
		}
		return text + " It does not count yet: the old tapes do until somebody replaces them."
	})
	if err != nil || !out.Ends() || m.At+1 == len(m.Tapes) {
		return out, err
	}
	m.At++
	w.c.State = relay.State{}
	w.forget()
	w.aim()
	if err := w.begin(); err != nil {
		return job.Outcome{}, err
	}
	return job.End(w.c.moveSteps()...), nil
}

// wholeMove is Whole: everything that the old tapes have is on the new one, was read back, or is on the
// list of what it lacks. If not, the job ends: every file was written and compared, so another blank tape
// would lack the same.
func (w *work) wholeMove(ctx context.Context, q *gen.Queries) error {
	tx, err := w.Library.In(ctx, q)
	if err != nil {
		return err
	}
	for _, f := range w.c.Move.now().From {
		old, err := tx.Tape(f.Tape)
		if err != nil {
			return err
		}
		if err := unlisted(tx.Tapes(), []library.Tape{old}); err != nil { // nobody knew when the job began
			return err
		}
		// What only another copy of the volume has belongs to the new tape too.
		for _, t := range append([]library.Tape{old}, library.Beside(tx.Tapes(), old)...) {
			left, some, err := catalog.In(ctx, q).WhichNotMoved(t.Row, w.c.Row, 3)
			if err != nil {
				return err
			}
			if left > 0 {
				w.Log.ErrorContext(ctx, "a new tape has not everything", "job", w.Run.ID, "tape", w.c.State.Tape, "old", t.ID, "files", left)
				return relay.Failure(nil, "%s", lacking(w.c.State.Tape, t.ID, left, some))
			}
		}
	}
	return nil
}

// lacking says why a new tape is not finished.
func lacking(made, old string, files int64, some []string) string {
	for i, name := range some {
		some[i] = "“" + shown(name) + "”"
	}
	such := "such as "
	if files == int64(len(some)) {
		such = "namely "
	}
	return fmt.Sprintf("%s does not have everything that is on %s: %s missing, %s%s. So it does not count, and the old tapes count as before. The job takes no other blank tape, because that one would lack the same. If something was added to an old tape while the job was at work, move the collection again.",
		made, old, are(files), such, listed(some))
}

// againMoved is Again. As long as nothing of the round is on the new tape, only the round begins again,
// and otherwise the tape does.
func (w *work) againMoved() (job.Outcome, error) {
	if w.c.Again++; w.c.Again > maxAgain {
		return job.Outcome{}, relay.Failure(nil, "%s did not get everything, although the job has tried several times. Look whether the staging folder %s keeps what is written to it.", w.c.State.Tape, w.StagingDir)
	}
	if err := w.Files.Clear(); err != nil {
		return job.Outcome{}, relay.FolderError{Err: err}
	}
	if w.c.Move.now().read() || w.c.Named {
		if err := w.Leave(w.c.State.Tape + " does not have everything that it should"); err != nil {
			return job.Outcome{}, err
		}
	} else if err := w.refill(); err != nil {
		return job.Outcome{}, err
	}
	return job.End(w.c.moveSteps()...), nil
}

// refill is fromStart for a round: the folder has lost what it had.
func (w *work) refill() error {
	old, err := w.Library.Tape(context.Background(), w.r.Tape)
	if err != nil {
		return err
	}
	m, f := w.c.Move, w.c.Move.now().from()
	over, read, since := m.Over, w.c.Read, m.Since
	w.forget()
	m.Begun, m.Over, m.Since = true, over, since
	switch {
	case over: // the old tape has given the rest already
		w.c.Phase, w.c.Read = readRest, read
	case since != nil:
		w.c.Read = *since
	}
	*f = MovedFrom{Tape: f.Tape, Volume: f.Volume, Older: f.Older}
	err = w.Save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		err := catalog.In(ctx, q).ResetMissing(old.Row, !over)
		if err == nil && !over {
			err = w.besides(ctx, q, f)
		}
		return nil, err
	})
	if err != nil {
		return err
	}
	return w.Tell("The staging folder does not have everything any more that was read for %s. So that is read again.", w.r.Tape)
}

// aloneIn is the drive that could go on alone with the old tape, or "".
func (w *work) aloneIn() string {
	old, err := w.Library.Tape(context.Background(), w.r.Tape)
	if err != nil {
		return ""
	}
	return (&Mover{w.k}).aloneFor(w.c.Move.Generation, old.Generation)
}

// sayNext says which tapes the job needs from now on, and with how many drives.
func (w *work) sayNext() error {
	m, t := w.c.Move, w.c.Move.now()
	var pair *job.Pair
	if m.Both && !t.read() {
		pair = &job.Pair{Reads: w.r.Tape, Least: m.Generation, AloneIn: cmp.Or(w.aloneIn(), w.Drive.Info().Serial)}
		if w.c.UUID != "" {
			pair.Writes = w.c.State.Tape
		}
	}
	if err := w.Run.SetPair(pair); err != nil {
		return err
	}
	switch {
	case w.c.moveSteps()[0] == job.StepRead:
		return w.Run.SetNext(job.ReadTape, cmp.Or(w.c.asks().Tape, w.r.Tape))
	case w.c.UUID == "":
		return w.Run.SetNext(job.WriteNewTape, w.c.State.Tape)
	}
	return w.Run.SetNext(job.WriteCopy, w.c.State.Tape)
}
