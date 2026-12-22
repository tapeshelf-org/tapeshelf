package app

import (
	"context"
	"slices"

	"github.com/tapeshelf-org/tapeshelf/internal/collection/rebuilding"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// MigrationMove returns how far the move of a collection to tapes of a newer generation is, and what
// becomes of its old tapes. The plan is the one that is suggested, for the generation of the newest
// job of the collection if there is one. What has begun comes from the jobs and the library: the
// tapes that a job makes, what came from where, and the proposal for the old tapes until somebody
// presses Replace. An unknown collection is a fault.NotFound.
func (a *App) MigrationMove(ctx context.Context, slug string) (MoveProgress, error) {
	if _, err := a.collections.Get(ctx, slug); err != nil {
		return MoveProgress{}, err
	}
	j, moved, err := a.lastMove(ctx, slug)
	if err != nil {
		return MoveProgress{}, err
	}
	r := MigrationRequest{}
	if moved != nil {
		r.Generation = moved.Generation
	}
	plan, err := a.MigrationPlan(ctx, r)
	if err != nil {
		return MoveProgress{}, err
	}
	tapes, err := a.library.Tapes(ctx)
	if err != nil {
		return MoveProgress{}, err
	}
	p := MoveProgress{Generation: plan.Request.Generation, Move: Move{Collection: slug}}
	if moved != nil {
		p.Generation = moved.Generation
	}
	for _, m := range plan.Moves {
		if m.Collection == slug {
			p.Move = follow(m, j, moved, tapes)
			m = p.Move
		} else if m.Chosen {
			other, done, err := a.lastMove(ctx, m.Collection)
			if err != nil {
				return MoveProgress{}, err
			}
			m = follow(m, other, done, tapes)
		}
		if m.Chosen {
			p.All = append(p.All, m)
		}
	}
	if p.Job == nil && j != nil { // the plan has nothing for it any more, such as after the replacement
		p.Move = follow(p.Move, j, moved, tapes)
	}
	p.Marker = marker(a.drives.List(), p.Old)
	if !p.Checked() || moved == nil {
		return p, nil
	}
	p.Files, p.FromNAS = 0, nil
	for _, to := range moved.Tapes {
		for _, from := range to.From {
			p.Files += from.Files - from.Missing
			if from.FromNAS > 0 {
				p.FromNAS = append(p.FromNAS, Unreadable{Tape: from.Tape, Files: int(from.FromNAS)})
			}
		}
	}
	for _, t := range p.New {
		if i := slices.IndexFunc(tapes, func(one library.Tape) bool { return one.ID == t.ID }); i >= 0 && tapes[i].Missing > 0 {
			p.Missing = append(p.Missing, Unreadable{Tape: t.ID, Files: int(tapes[i].Missing)})
		}
	}
	if p.OldTapes, err = a.oldFates(ctx, p, tapes); err != nil {
		return MoveProgress{}, err
	}
	return p, nil
}

// lastMove returns the newest job that moves a collection, and how far it has come. Both are nil if
// there is none, and the second one if it has not begun.
func (a *App) lastMove(ctx context.Context, slug string) (*job.Job, *rebuilding.Moved, error) {
	if a.moves == nil {
		return nil, nil, nil
	}
	j, err := a.jobs.Last(ctx, rebuilding.MoveName, slug)
	if err != nil || j == nil {
		return nil, nil, err
	}
	r, err := a.jobs.Record(ctx, j.ID)
	if err != nil {
		return nil, nil, err
	}
	moved, err := a.moves.Moved(r)
	return j, moved, err
}

// follow puts what a job does in the place of the design. A begun move has the tapes of its job, and
// is replaced when none of them waits on Standby any more.
func follow(m Move, j *job.Job, moved *rebuilding.Moved, tapes []library.Tape) Move {
	m.Job = j
	if !m.Begun() {
		return m
	}
	m.Chosen = true
	if moved == nil { // it waits for its turn
		return m
	}
	find := func(id string) *library.Tape {
		if i := slices.IndexFunc(tapes, func(t library.Tape) bool { return id != "" && t.ID == id }); i >= 0 {
			return &tapes[i]
		}
		return nil
	}
	capacity := int64(0)
	for _, t := range m.New {
		capacity = max(capacity, t.Capacity)
	}
	m.Old, m.New = nil, nil
	replaced, made := j.State == job.Done, 0
	for _, to := range moved.Tapes {
		one := NewTape{ID: to.Tape, Name: to.Name, Capacity: capacity}
		if t := find(to.Tape); t != nil {
			one.Barcode, one.Capacity = t.Barcode, t.Usage.Capacity
			made++
			switch {
			case t.Condition != library.OK:
				replaced = false
			case t.InPlaceAt != nil && (m.ReplacedAt == nil || t.InPlaceAt.After(*m.ReplacedAt)):
				m.ReplacedAt = t.InPlaceAt
			}
		}
		for _, from := range to.From {
			part := TapePart{Tape: from.Tape, Volume: from.Volume}
			if t := find(from.Tape); t != nil {
				part.Bytes = t.Usage.Used()
				m.Old = append(m.Old, *t)
			}
			one.Parts = append(one.Parts, part)
		}
		m.New = append(m.New, one)
	}
	if !replaced || made == 0 {
		m.ReplacedAt = nil
	} else if m.ReplacedAt == nil { // the column came later than the replacement
		m.ReplacedAt = j.FinishedAt
	}
	return m
}

// marker returns the generation of a drive that can mark the old tapes, or 0. One that writes them gives
// them the whole note, and is the better one; one that only reads them writes the chip. A drive that only
// reads by its role marks nothing; see marking.Marker.
func marker(all []drives.Drive, old []library.Tape) (g tape.Generation) {
	if len(old) == 0 {
		return 0
	}
	best := 0
	for _, d := range all {
		if d.State == drives.StateGone || d.Role == drives.RoleReadOnly {
			continue
		}
		can := 2
		for _, t := range old {
			switch {
			case d.Generation.Writes(t.Generation):
			case d.Generation.Reads(t.Generation):
				can = 1
			default:
				can = 0
			}
			if can == 0 {
				break
			}
		}
		if can > best || can == best && can > 0 && d.Generation > g {
			best, g = can, d.Generation
		}
	}
	return g
}

// setNote says how far the note on an old tape is. The state library.MarkWriting also stays after an
// interruption, so the drive says whether the note is being written now.
func (t *OldTape) setNote(all []drives.Drive) {
	m := t.Mark
	if m == nil {
		return
	}
	switch m.State {
	case library.MarkDone:
		t.MarkedAt = &m.At
	case library.MarkPartly:
		switch {
		case !slices.Contains(m.Missing, library.MarkChip): // the chip is what somebody sees first
			t.MarkedAt, t.ChipOnly = &m.At, true
		case !slices.Contains(m.Missing, library.MarkFile):
			t.MarkedAt, t.FileOnly = &m.At, true
		default:
			t.NoNote = !t.AwaitsNote()
		}
	case library.MarkLater:
		t.Later = true
	case library.MarkWriting:
		t.Writing = slices.ContainsFunc(all, func(d drives.Drive) bool { return d.BusyWithoutJob(t.ID) })
		t.Interrupted = !t.Writing
	}
	t.Rests = !t.Writing && slices.ContainsFunc(all, func(d drives.Drive) bool {
		return d.Loaded != nil && d.Loaded.Tape == t.ID && m.Rests(d.Loaded.Stay)
	})
}

// setDrive says in which drive the tape is, if it is in one.
func (t *OldTape) setDrive(all []drives.Drive) {
	for _, d := range all {
		if d.Loaded != nil && d.Loaded.Tape == t.ID {
			t.Drive, t.In, t.OnlyReads = d.Serial, d.Generation, d.Role == drives.RoleReadOnly
		}
	}
}

// oldFates says what becomes of each old tape: what it is after the replacement, or before it what it
// would be. Nothing decides it here: library.Fates asks TakePlace.
func (a *App) oldFates(ctx context.Context, p MoveProgress, tapes []library.Tape) ([]OldTape, error) {
	var fates []library.Fate
	if p.ReplacedAt == nil {
		var ids []string
		for _, t := range p.New {
			ids = append(ids, t.ID)
		}
		var err error
		if fates, err = a.library.Fates(ctx, true, ids...); err != nil {
			return nil, err
		}
	} else {
		for _, t := range tapes {
			if t.Collection == p.Collection && t.Generation < p.Generation {
				counts := 0
				if t.Condition == library.OK {
					counts = t.Copy
				}
				fates = append(fates, library.Fate{Tape: t, Copy: counts})
			}
		}
	}
	var all []OldTape
	for _, t := range p.Old {
		one := OldTape{Tape: t}
		i := slices.IndexFunc(fates, func(f library.Fate) bool { return f.Tape.ID == t.ID })
		if i >= 0 {
			one.KeepAs = fates[i].Copy
		}
		if one.KeepAs == 0 {
			// Another copy of the same volume that counts afterwards.
			for _, f := range fates {
				if f.Tape.ID != t.ID && f.Copy > 1 && f.Tape.Volume == t.Volume {
					one.Copy = f.Tape.ID
					break
				}
			}
		}
		one.setDrive(a.drives.List())
		one.setNote(a.drives.List())
		all = append(all, one)
	}
	return all, nil
}
