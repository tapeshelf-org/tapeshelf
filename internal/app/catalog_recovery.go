package app

import (
	"context"
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/recovery"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// UseRecovery sets what brings the catalog back from the tapes. Call it before anything else.
func (a *App) UseRecovery(r *recovery.Recovery) { a.recovery = r }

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
	r := CatalogRecovery{Needed: state.Needed, Problem: state.Problem, Drives: a.drives.List(), Read: copyOf(state.Read), Match: MatchWaits}
	for _, t := range state.Tapes {
		r.Tapes = append(r.Tapes, RecoveredTape{t.Tape, recoveredStates[t.Has]})
	}
	page, err := a.jobs.List(ctx, unfinished, paging.Request{Limit: paging.MaxLimit})
	if err != nil {
		return CatalogRecovery{}, err
	}
	if i := slices.IndexFunc(page.Items, func(j job.Job) bool { return j.Kind == recovery.Name }); i >= 0 {
		r.Job = &page.Items[i]
	}
	if i := slices.IndexFunc(r.Drives, func(d drives.Drive) bool { return d.Loaded != nil }); i >= 0 {
		r.Found, err = a.foundCatalog(r, r.Drives[i].Loaded)
	}
	return r, err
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
	f := &FoundCatalog{Kind: FoundUnread, Name: in.Volume.Name, Barcode: in.Volume.Barcode}
	for _, t := range r.Tapes {
		if t.UUID != "" && t.UUID == in.Volume.UUID {
			f.Tape = t.ID
		}
	}
	known, err := a.recovery.FoundIn(loaded)
	switch {
	case err != nil:
		return nil, err
	case known != nil:
		f.Kind, f.Files, f.Bytes, f.Copy = foundKinds[known.Kind], known.Files, known.Bytes, copyOf(known.Copy)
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
