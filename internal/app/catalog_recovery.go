package app

import (
	"context"
	"slices"

	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/recovery"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// UseRecovery sets what brings the catalog back from the tapes. Call it before anything else.
func (a *App) UseRecovery(r *recovery.Recovery) { a.recovery = r }

// RecoveryNeeded says whether the setup goes on with the recovery; see recovery.State.
func (a *App) RecoveryNeeded(ctx context.Context) (bool, error) {
	if a.recovery == nil {
		return false, nil
	}
	return a.recovery.Needed(ctx)
}

// CatalogRecovery returns how far the recovery of the catalog is. In an instance that does not
// need one, Tapes has only those that were left out of it.
func (a *App) CatalogRecovery(ctx context.Context) (CatalogRecovery, error) {
	if a.recovery == nil {
		return CatalogRecovery{}, nil
	}
	state, err := a.recovery.State(ctx)
	if err != nil {
		return CatalogRecovery{}, err
	}
	r := CatalogRecovery{Needed: state.Needed, Possible: state.Possible, Problem: state.Problem, Drives: a.drives.List(), Read: copyOf(state.Read), Match: MatchWaits}
	for _, t := range state.Tapes {
		r.Tapes = append(r.Tapes, RecoveredTape{t.Tape, recoveredStates[t.Has], t.OldList})
	}
	page, err := a.jobs.List(ctx, job.NotEnded, paging.Request{Limit: paging.MaxLimit})
	if err != nil {
		return CatalogRecovery{}, err
	}
	if i := slices.IndexFunc(page.Items, func(j job.Job) bool { return j.Kind == recovery.Name }); i >= 0 {
		r.Job = &page.Items[i]
	}
	if r.Adds, err = a.setup.Done(ctx); err != nil {
		return CatalogRecovery{}, err
	}
	i := slices.IndexFunc(r.Drives, func(d drives.Drive) bool { return d.Loaded != nil })
	if r.Adds {
		if other := slices.IndexFunc(r.Drives, func(d drives.Drive) bool { return d.Loaded != nil && d.Loaded.Foreign }); other >= 0 {
			i = other
		}
	}
	if i >= 0 {
		if r.Found, err = a.foundCatalog(r, r.Drives[i].Loaded); err != nil {
			return CatalogRecovery{}, err
		}
	}
	if len(r.Drives) > 0 {
		serial := r.Drives[max(i, 0)].Serial
		if n := slices.IndexFunc(page.Items, func(j job.Job) bool { return j.Kind != recovery.Name && j.Holds(serial) }); n >= 0 {
			r.Holder = &page.Items[n]
		}
	}
	if !state.InUse {
		return r, nil
	}
	r.Ready = r.Job == nil
	if err := a.compared(ctx, &r, state.Compared); err != nil {
		return CatalogRecovery{}, err
	}
	return r, nil
}

// compared adds how far the recovered catalog is compared with the NAS, and what no tape has.
// begun says that a scan has begun since it is in use.
func (a *App) compared(ctx context.Context, r *CatalogRecovery, begun bool) (err error) {
	if r.Scan, err = a.scanner.Status(ctx); err != nil {
		return err
	}
	switch {
	case r.Scan.State != scan.Idle || !begun: // it begins in a moment
		r.Match = MatchRunning
	case r.Scan.Result == scan.Complete || r.Scan.Result == scan.Incomplete:
		r.Match = MatchDone
	default:
		r.Match = MatchStopped
	}
	all, err := a.collections.List(ctx)
	if err != nil {
		return err
	}
	for _, c := range all {
		missed := false
		for _, f := range c.Folders {
			if f.Unseen {
				r.NotFound, missed = append(r.NotFound, f.Path), true
			}
		}
		if len(c.Folders) == 0 {
			r.NoFolder = append(r.NoFolder, c)
		}
		if s := c.Statistics; !missed {
			r.Matched.Files += s.Files - s.WaitingFiles - s.LaterFiles
			r.Matched.Bytes += s.Bytes - s.WaitingBytes - s.LaterBytes
			r.Waiting.Files += s.WaitingFiles
			r.Waiting.Bytes += s.WaitingBytes
		}
		switch {
		case c.Kind == collection.Photos:
			r.Again.Photos = append(r.Again.Photos, c)
		case c.Settings.Snapshot != nil && c.Settings.Snapshot.PreCommand == "":
			r.Again.Commands = append(r.Again.Commands, c)
		}
	}
	slices.Sort(r.NotFound)
	r.Again.Writers = a.firstDrives()
	if r.Again.Messages, err = a.Messages(ctx); err != nil {
		return err
	}
	set, err := a.settings.Get(ctx)
	if err != nil {
		return err
	}
	r.Again.NoSignIn = set.Access.TrustedProxy.Value == ""
	tokens, err := a.Tokens(ctx)
	r.Again.Tokens = len(tokens)
	return err
}

var recoveredStates = map[recovery.Has]RecoveredState{
	recovery.Known: RecoveredKnown, recovery.Source: RecoveredSource, recovery.Read: RecoveredOlder,
	recovery.Wanted: RecoveredWanted, recovery.Skipped: RecoveredSkipped, recovery.Damaged: RecoveredDamaged,
}

var foundKinds = map[recovery.FoundKind]FoundKind{
	recovery.FoundRead: FoundRead, recovery.FoundForeign: FoundForeign, recovery.FoundOther: FoundOther,
	recovery.FoundDamaged: FoundDamaged, recovery.FoundNewer: FoundNewer,
}

// foundCatalog says what is known about the tape in a drive.
func (a *App) foundCatalog(r CatalogRecovery, loaded *drives.Loaded) (*FoundCatalog, error) {
	in := &loaded.Cartridge
	f := &FoundCatalog{Kind: FoundUnread, Tape: loaded.Tape, Name: in.Volume.Name, Barcode: in.Volume.Barcode, Known: loaded.Tape != ""}
	for _, t := range r.Tapes {
		if t.UUID != "" && t.UUID == in.Volume.UUID {
			f.Tape = t.ID
		}
	}
	known, err := a.recovery.FoundSince(loaded), error(nil)
	if !r.Adds {
		known, err = a.recovery.FoundIn(loaded)
	}
	switch {
	case err != nil:
		return nil, err
	case known != nil:
		f.Kind, f.Files, f.Bytes, f.Copy = foundKinds[known.Kind], known.Files, known.Bytes, copyOf(known.Copy)
		f.Why, f.Another, f.Added = known.Why, known.Another, known.Added
		if known.Tape != "" {
			f.Tape, f.Name, f.Barcode, f.WrittenAt = known.Tape, known.Name, known.Barcode, &known.WrittenAt
		}
	case in.Content == tape.ContentBlank:
		f.Kind = FoundBlank
	case in.Content != tape.ContentVolume && in.Content != tape.ContentUnknown:
		f.Kind = FoundForeign
	}
	return f, nil
}

func copyOf(c *recovery.Copy) *CatalogCopy {
	if c == nil {
		return nil
	}
	return &CatalogCopy{Tape: c.Tape, Name: c.Name, At: c.At, Tapes: c.Tapes, Files: c.Files, Collections: c.Collections, Took: c.Took}
}

// StartCatalogRebuild adds the job that reads the catalog from the tape in the drive, whatever tape that
// is.
func (a *App) StartCatalogRebuild(ctx context.Context) (*job.Job, error) {
	return a.QueueJob(ctx, recovery.Spec())
}

// SkipRecoveryTape goes on without a tape that may have more than the recovered catalog.
func (a *App) SkipRecoveryTape(ctx context.Context, number string) (CatalogRecovery, error) {
	if err := a.recovery.Skip(ctx, number); err != nil {
		return CatalogRecovery{}, err
	}
	return a.CatalogRecovery(ctx)
}

// StartFresh gives the recovery up and leads to the setup. confirm is recovery.Word, typed by
// the user.
func (a *App) StartFresh(ctx context.Context, confirm string) (CatalogRecovery, error) {
	if err := a.recovery.StartFresh(ctx, confirm); err != nil {
		return CatalogRecovery{}, err
	}
	return a.CatalogRecovery(ctx)
}
