// Package recovery brings the catalog back from the tapes, when the data folder is lost.
// Every tape describes itself (see the package ontape) and has a copy of the whole catalog
// from the moment when it was written.
//
// # How it works
//
// An instance that has no catalog of its own collects what the tapes say, in any order, and
// makes a catalog of it:
//
//  1. The job catalog_rebuild mounts a tape read-only, and keeps its list of files and its
//     copy of the catalog in the data folder, in recovery/tapes. Nothing is ever written to a
//     tape.
//  2. From everything that was collected, it prepares a catalog beside the one in use, always
//     from the beginning. So the result depends only on which tapes were read, and not on
//     their order. The newest copy is the base. A tape that was written later and has no copy
//     that can be used adds its files from its list. prepare.go does this.
//  3. A tape to which that catalog says something could have been added later is asked for.
//     The user inserts it or goes on without it.
//  4. When no tape is asked for any more, everything in the process stops, the prepared
//     catalog takes the place of the one in use, and everything starts again with it. That is
//     store.Replace, one transaction of SQLite. settle.go does this.
//  5. A scan compares the catalog with the NAS. Nobody knows whether the NAS is complete, so
//     every folder counts as unseen until a scan has found its files (catalog.Source.Unseen).
//  6. The user ends the setup. Nothing begins by itself before that.
//
// So nothing has to go on in a database that is replaced: the job that has prepared the
// catalog is done, and that is stored, before anything happens to the catalog in use, where
// its record is. recovery_state.made_of says from what a catalog was made. If the power is cut
// before step 4 or in it, the next start compares that with what was collected, and replaces
// the catalog then.
//
// Until the setup has ended, the same can happen again: an even newer tape gives an even newer
// catalog. From then on the catalog belongs to the user. A tape that was left out, or one of
// which nobody knew, then only adds what it has; see add.go.
//
// # A tape with unknown files
//
// The table recovery_tapes has the tapes that can have files of which the catalog does not know,
// whatever has become of them: their list is damaged, or the user goes on without them. The library
// never lets another tape take the place of one of these because of a recovery. While make adds tapes,
// those that are still asked for are in it too.
//
// # What is not trusted
//
// Anybody can have written a tape. Sizes have limits, a copy of the catalog goes through
// store.OpenCopy and is used only in a folder of its own until then, and a list of files is
// parsed line by line; see ontape.Folder.Keep. library.go decides whether a tape is of this library.
package recovery

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/setup"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// Word is what somebody types to begin with an empty catalog.
const Word = "FRESH"

// Config has what the recovery needs.
type Config struct {
	Log   *slog.Logger
	Bus   *events.Bus
	Store *store.Store
	// DataDir is the data folder, where Folder is.
	DataDir string
	// Env is the environment, whose settings win over those of a catalog.
	Env *config.Config
	// Free returns how many bytes are free where a path is.
	Free func(path string) (int64, error)
	// Drives returns all drives.
	Drives func() []drives.Drive
	// Compare begins a scan, which compares the catalog with the NAS. It does not wait, and is
	// nil if nobody scans.
	Compare func(context.Context) error
	// Finished says whether a job was finished when it made the copy of the catalog on a volume, and
	// what it had done; see job.Finisher. If it is nil, no job was.
	Finished func(r job.Record, volume string) (result string, ok bool)
	// Again stops everything and starts it again, with Settle at first. It does not wait.
	Again func()
	// Failed is the error of Settle, if there was one.
	Failed error
}

// Recovery is the recovery of one instance. It is safe for concurrent use.
type Recovery struct {
	Config
	setup *setup.Setup

	mu sync.Mutex // for everything in the folder, and for the fields below
	// seen is what was found out about the tape in a drive, by drives.Loaded.Stay.
	seen  map[string]Found
	asked bool // Again was called

	compared bool // Compare was called. Only for Run
}

// New returns the recovery. Call Settle before that.
func New(c Config, s *setup.Setup) *Recovery {
	return &Recovery{Config: c, setup: s, seen: map[string]Found{}}
}

// State says what there is to show.
type State struct {
	// Needed means that this instance gets its catalog from tapes, or could: it has none, and
	// a tape of tapeshelf is in the drive.
	Needed bool
	// Possible means that a tape can give this instance its catalog. It is also true with an
	// empty drive, and until the setup has ended.
	Possible bool
	// InUse means that the catalog in use is the one of the tapes. Compared means that a scan
	// has begun with it.
	InUse, Compared bool
	// Read is the newest copy of the catalog, or nil. Without one, there can be Tapes all the
	// same, from their own lists.
	Read  *Copy
	Tapes []Tape
	// Problem says why the catalog could not be put in place, or "".
	Problem string
}

// Copy is a copy of the catalog on a tape.
type Copy struct {
	UUID, Tape, Name string // of the tape
	At               time.Time
	Tapes            int
	Files            int64
	Collections      int
	Took             time.Duration // to read the tape
}

// Tape is a tape that the recovered catalog has.
type Tape struct {
	library.Tape
	Has Has
	// OldList means that a Damaged tape was read without an error, and its list is from before its last files.
	OldList bool `json:",omitempty"`
}

// Has says whether the catalog has everything that is on a tape.
type Has string

const (
	Known   Has = "known"   // the copy of the catalog has all of it
	Source  Has = "source"  // the copy was read from it
	Read    Has = "read"    // it was read too, and has nothing newer, or that is in the catalog
	Wanted  Has = "wanted"  // it may have more
	Skipped Has = "skipped" // it may have more, and the user goes on without it
	Damaged Has = "damaged" // it may have more, and that cannot be read
)

// Found is what was found out about a tape in a drive.
type Found struct {
	Kind FoundKind
	// Info is empty for a tape that does not say who it is.
	Tape, Name, Barcode string
	WrittenAt           time.Time
	Files               int   // in the folder of tapeshelf
	Bytes               int64 // in the folder of tapeshelf
	Copy                *Copy // nil if it has no copy that can be used
	// Why says for FoundOther why its files were not added, and what can be done. Another means that this is
	// because its catalog has nothing to do with the one here. For FoundRead, Why says what is missing, if the
	// catalog in use did not get everything from the tape.
	Why     string
	Another bool
	// Added counts the files on it that the catalog in use did not know before.
	Added catalog.Amount
}

// FoundKind says what a tape is good for.
type FoundKind string

const (
	FoundRead    FoundKind = "read"
	FoundForeign FoundKind = "foreign"       // another program has written it
	FoundOther   FoundKind = "other_library" // it cannot be added to this library, see Found.Why
	FoundDamaged FoundKind = "damaged"       // its description cannot be read
	FoundNewer   FoundKind = "newer"         // a newer version of tapeshelf has written it
)

// phase is how far an instance is. It decides what a tape does to the catalog.
type phase int

const (
	// empty means that there is no catalog, and nobody has begun with one.
	empty phase = iota
	recovered
	fresh // like empty, but somebody has chosen that
	inUse // the catalog belongs to the user
)

// phaseOf says how far the instance is, and from what its catalog was made.
func phaseOf(ctx context.Context, q *gen.Queries) (phase, string, error) {
	done, err := setup.DoneIn(ctx, q)
	if err != nil || done {
		return inUse, "", err
	}
	row, err := q.GetRecoveryState(ctx)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return inUse, "", err
	}
	if row.State == "recovered" {
		return recovered, row.MadeOf, nil
	}
	tapes, err := q.ListTapes(ctx)
	if err != nil {
		return inUse, "", err
	}
	collections, err := q.ListCollections(ctx)
	switch {
	case err != nil || len(tapes) > 0 || len(collections) > 0:
		return inUse, "", err // somebody is in the middle of the setup
	case row.State == "fresh":
		return fresh, "", nil
	}
	return empty, "", nil
}

func (r *Recovery) phase(ctx context.Context) (p phase, madeOf string, err error) {
	err = r.Store.ReadTx(ctx, func(q *gen.Queries) error {
		p, madeOf, err = phaseOf(ctx, q)
		return err
	})
	return p, madeOf, err
}

// Needed is State.Needed. It is asked with many requests before the setup has ended.
func (r *Recovery) Needed(ctx context.Context) (bool, error) {
	if done, err := r.setup.Done(ctx); done || err != nil {
		return false, err
	}
	p, _, err := r.phase(ctx)
	if err != nil || p == inUse {
		return false, err
	}
	if p == recovered {
		return true, nil
	}
	if id, err := r.working(ctx); err != nil || id != 0 {
		return true, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	all, err := r.collected()
	if err != nil || len(all) > 0 {
		return true, err
	}
	return p == empty && slices.ContainsFunc(r.Drives(), func(d drives.Drive) bool {
		if d.Loaded == nil {
			return false
		}
		if found, ok := r.seen[d.Loaded.Stay]; ok && d.Loaded.Stay != "" {
			return found.Kind == FoundDamaged || found.Kind == FoundNewer
		}
		// Whether it describes itself shows only when it is mounted, which nobody should do to a
		// tape without being asked.
		return library.OwnVolume(&d.Loaded.Cartridge)
	}), nil
}

// State returns what there is to show. In an instance with a catalog in use, Tapes has those
// that were left out of it.
func (r *Recovery) State(ctx context.Context) (s State, err error) {
	if s.Needed, err = r.Needed(ctx); err != nil {
		return s, err
	}
	phase, madeOf, err := r.phase(ctx)
	if err != nil {
		return s, err
	}
	s.Possible = phase != inUse
	if !s.Needed {
		s.Tapes, err = r.leftOut(ctx)
		return s, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.Failed != nil {
		s.Problem = "The catalog was prepared, but could not be put in place, and the log of tapeshelf says why. Read any of the tapes again: that prepares the catalog once more."
		if errors.Is(r.Failed, errNoRoom) || store.OutOfRoom(r.Failed) {
			s.Problem = "The catalog was prepared, but could not be put in place, because the data folder has no room for it. Make room there, and restart tapeshelf."
		}
	}
	p, err := r.prepared()
	if err != nil || p == nil {
		return s, err
	}
	s.Read = p.Source
	if s.Tapes, err = r.tapes(p); err != nil {
		return s, err
	}
	s.InUse = phase == recovered && p.MadeOf == madeOf
	if s.InUse {
		s.Compared, err = r.scannedSince(ctx, p)
	}
	return s, err
}

// scannedSince says whether a scan has begun since the prepared catalog is in use. What a tape
// says about the last scan is about the NAS of that day.
func (r *Recovery) scannedSince(ctx context.Context, p *prepared) (bool, error) {
	scans, err := r.Store.Read().ListLastScans(ctx, 1)
	return len(scans) > 0 && scans[0].ID > p.Scan, err
}

// leftOut returns the tapes of a catalog in use that can have files which it does not have.
func (r *Recovery) leftOut(ctx context.Context) (all []Tape, err error) {
	err = r.Store.ReadTx(ctx, func(q *gen.Queries) error {
		rows, err := q.ListRecoveryTapes(ctx)
		if err != nil || len(rows) == 0 {
			return err
		}
		tapes, err := library.Tapes(ctx, q)
		for _, row := range rows {
			for _, t := range tapes {
				if t.UUID == row.VolumeUuid {
					all = append(all, Tape{Tape: t, Has: Has(row.State)})
				}
			}
		}
		return err
	})
	return all, err
}

// FoundIn returns what was found out about the tape in a drive, or nil if nobody has read it
// since it was inserted. A tape that was read before it was inserted again counts as read.
func (r *Recovery) FoundIn(l *drives.Loaded) (*Found, error) {
	if found := r.FoundSince(l); found != nil {
		return found, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	all, err := r.collected()
	for _, c := range all {
		if l.Cartridge.Volume.UUID == c.Info.VolumeUUID {
			return new(c.found()), err
		}
	}
	return nil, err
}

// FoundSince is FoundIn after the setup. That a tape was read for the recovery says nothing then: jobs can have
// written to it since.
func (r *Recovery) FoundSince(l *drives.Loaded) *Found {
	r.mu.Lock()
	defer r.mu.Unlock()
	if found, ok := r.seen[l.Stay]; ok && l.Stay != "" {
		return &found
	}
	return nil
}

// tapes adds to the tapes of a prepared catalog what was done about them.
func (r *Recovery) tapes(p *prepared) ([]Tape, error) {
	without, err := r.without()
	if err != nil {
		return nil, err
	}
	all := slices.Clone(p.Tapes)
	for i, t := range all {
		if one, ok := without[t.UUID]; ok && (t.Has == Wanted || t.Has == Damaged) {
			all[i].Has = one
		}
	}
	return all, nil
}

// ready says whether the prepared catalog may take the place of the one in use, which was made
// from madeOf: no tape is asked for any more, and it is another one.
func (r *Recovery) ready(p *prepared, madeOf string) (bool, error) {
	if p == nil || p.MadeOf == madeOf {
		return false, nil
	}
	if p.Fresh {
		return true, nil
	}
	tapes, err := r.tapes(p)
	return len(tapes) > 0 && !slices.ContainsFunc(tapes, func(t Tape) bool { return t.Has == Wanted }), err
}

// working returns the unfinished job that reads a tape, or 0.
func (r *Recovery) working(ctx context.Context) (int64, error) {
	jobs, err := r.Store.Read().ListUnfinishedJobs(ctx)
	for _, j := range jobs {
		if j.Kind == Name {
			return j.ID, err
		}
	}
	return 0, err
}

// changeable returns the phase of an instance whose recovery the user can change now.
func (r *Recovery) changeable(ctx context.Context) (phase, error) {
	p, _, err := r.phase(ctx)
	if err != nil {
		return p, err
	}
	if p == inUse {
		return p, notNeeded()
	}
	id, err := r.working(ctx)
	if err == nil && id != 0 {
		err = fault.New(fault.Conflict, "Job %d is reading a tape. Wait until it is done, or cancel it.", id)
	}
	return p, err
}

// MayEnd returns an error if the setup must not end now, because what was read from tapes would
// be gone: a job is reading one, a tape is asked for, or the catalog is not in use yet.
func (r *Recovery) MayEnd(ctx context.Context) error {
	p, madeOf, err := r.phase(ctx)
	if err != nil || p == inUse {
		return err
	}
	if _, err := r.changeable(ctx); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	prepared, err := r.prepared()
	if err == nil && prepared != nil && !prepared.Fresh && prepared.MadeOf != madeOf {
		err = fault.New(fault.Conflict, "The catalog comes from the tapes, and that is not done yet. Read the tapes that are missing, go on without them, or start fresh.")
	}
	return err
}

// Skip goes on without a tape.
func (r *Recovery) Skip(ctx context.Context, number string) error {
	if _, err := r.changeable(ctx); err != nil {
		return err
	}
	err := func() error {
		r.mu.Lock()
		defer r.mu.Unlock()
		p, err := r.prepared()
		if err != nil {
			return err
		}
		if p == nil {
			return fault.New(fault.Conflict, "A tape has to be read first, so that tapeshelf knows which ones are missing.")
		}
		tapes, err := r.tapes(p)
		if err != nil {
			return err
		}
		for _, t := range tapes {
			switch {
			case t.ID != number:
			case t.Has == Wanted:
				return r.goWithout(t.UUID, Skipped)
			case t.Has == Skipped || t.Has == Damaged:
				return nil // somebody has sent it twice
			default:
				return fault.New(fault.Conflict, "The catalog has everything on %s already.", number)
			}
		}
		return fault.New(fault.NotFound, "The catalog that was read has no tape %s.", number)
	}()
	if err != nil {
		return err
	}
	r.Bus.Publish(events.SetupUpdated{})
	r.look(ctx)
	return nil
}

// StartFresh gives the recovery up: the instance goes on with an empty catalog, and whatever
// was read from tapes is gone from it.
func (r *Recovery) StartFresh(ctx context.Context, word string) error {
	if word != Word {
		refused := fault.Invalid("confirm", "must be "+Word+", because the numbers of the tapes begin again.")
		refused.Code = fault.ConfirmRequired
		return refused
	}
	p, err := r.changeable(ctx)
	if err != nil {
		return err
	}
	err = func() error {
		r.mu.Lock()
		defer r.mu.Unlock()
		if err := r.removeAll(); err != nil {
			return err
		}
		if p == recovered {
			return r.prepareFresh(ctx)
		}
		return r.Store.WriteTx(ctx, func(q *gen.Queries) error {
			return q.SetRecoveryState(ctx, gen.SetRecoveryStateParams{State: "fresh"})
		})
	}()
	if err != nil {
		return err
	}
	r.mu.Lock()
	r.Failed = nil // that was another catalog
	r.mu.Unlock()
	r.Bus.Publish(events.SetupUpdated{})
	r.look(ctx)
	return nil
}

func notNeeded() error {
	return fault.New(fault.Conflict, "tapeshelf has a catalog, so there is nothing to recover. To recover one, start tapeshelf with an empty data folder.")
}

// Run looks whenever a job has changed whether the prepared catalog can be put in place.
func (r *Recovery) Run(ctx context.Context) {
	sub := r.Bus.Subscribe()
	defer func() { sub.Close() }()
	for {
		r.look(ctx)
		if err := r.compare(ctx); err != nil && ctx.Err() == nil {
			r.Log.ErrorContext(ctx, "cannot compare the recovered catalog with the NAS", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case m, open := <-sub.C:
			for open {
				changed := false
				if open = sub.Rest(m, func(e events.Event) {
					_, updated := e.(events.JobUpdated)
					changed = changed || updated
				}); changed || !open {
					break
				}
				select {
				case <-ctx.Done():
					return
				case m, open = <-sub.C:
				}
			}
			if !open {
				sub = r.Bus.Subscribe()
			}
		}
	}
}

// look calls Again as soon as the prepared catalog can be put in place and no job is at work,
// also not one that has nothing to do with it.
func (r *Recovery) look(ctx context.Context) {
	ready, err := r.due(ctx)
	if err != nil {
		if ctx.Err() == nil {
			r.Log.ErrorContext(ctx, "cannot find out whether the recovered catalog is complete", "err", err)
		}
		return
	}
	if ready {
		r.Log.InfoContext(ctx, "everything starts again, with another catalog")
		r.Again()
	}
}

// compare begins the first scan with the recovered catalog. The scanner repeats one that a
// restart has interrupted.
func (r *Recovery) compare(ctx context.Context) error {
	if r.compared || r.Compare == nil {
		return nil
	}
	if p, _, err := r.phase(ctx); err != nil || p != recovered {
		return err
	}
	s, err := r.State(ctx)
	if err != nil || !s.InUse {
		return err
	}
	r.compared = true
	if s.Compared {
		return nil
	}
	return r.Compare(ctx)
}

func (r *Recovery) due(ctx context.Context) (bool, error) {
	p, madeOf, err := r.phase(ctx)
	if err != nil || p == inUse {
		return false, err
	}
	jobs, err := r.Store.Read().ListUnfinishedJobs(ctx)
	if err != nil {
		return false, err
	}
	for _, j := range jobs {
		if j.Kind == Name || j.HoldsDrive != 0 && j.State == string(job.Running) {
			return false, nil
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.asked || r.Failed != nil {
		return false, nil
	}
	prepared, err := r.prepared()
	if err != nil {
		return false, err
	}
	r.asked, err = r.ready(prepared, madeOf)
	return r.asked, err
}

// errNotOurs is for a tape that does not fit to this library.
var errNotOurs = fmt.Errorf("recovery: %w", library.ErrNotOurs)
