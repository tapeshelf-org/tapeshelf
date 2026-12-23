package rebuilding

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/relay"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/plan"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// MovePlan is what a move of a collection would be at this moment.
type MovePlan struct {
	Collection string // its name
	Generation tape.Generation
	Tapes      []library.Merged
	// Left are volumes of which no tape counts.
	Left []int
	// Total is how much the job copies.
	Total job.Amount
	// Pair is set if two drives can do it.
	Pair *job.Pair
	// Needed is how much the staging folder must have free without them, and Free how much it has.
	// HasRoom means that this is enough.
	Needed, Free int64
	HasRoom      bool

	// older is what only older copies have, by the tape with which it comes along, and stays says what
	// does not come along.
	older   map[string]catalog.Amount
	stays   []string
	alone   string // the serial number of the drive that can do it alone, or ""
	first   string // the number of the first new tape, if no other job takes it
	refused error
}

// Refused returns why there can be no job for the plan, or nil. The room in the staging folder is for
// Describe.
func (p *MovePlan) Refused() error { return p.refused }

// Plan says what a job for a collection would do. An unknown collection is a fault.NotFound.
func (k *Mover) Plan(ctx context.Context, slug string) (p *MovePlan, err error) {
	err = k.Store.ReadTx(ctx, func(q *gen.Queries) error {
		p, err = k.planMove(ctx, q, slug)
		return err
	})
	if err != nil || p.refused != nil {
		return p, err
	}
	if p.refused, err = k.onlyThere(ctx, p); err != nil {
		return nil, err
	}
	return p, nil
}

func (k *Mover) planMove(ctx context.Context, q *gen.Queries, slug string) (*MovePlan, error) {
	tx, err := k.Library.In(ctx, q)
	if err != nil {
		return nil, err
	}
	files := catalog.In(ctx, q)
	collections, err := files.Collections()
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(collections, func(c catalog.Collection) bool { return c.Slug == slug })
	if i < 0 {
		return nil, fault.New(fault.NotFound, "There is no collection %q.", slug)
	}
	c := collections[i]
	p := &MovePlan{Collection: c.Name}
	refuse := func(format string, args ...any) (*MovePlan, error) {
		p.refused = fault.New(fault.Conflict, format, args...)
		return p, nil
	}
	if collection.Kind(c.Kind) == collection.Snapshot {
		return refuse("%s is a collection of snapshots, and these are not moved. The next snapshot can begin on a new tape, and the older ones stay on the old tapes as history.", c.Name)
	}
	if p.Generation = k.newest(); p.Generation == 0 {
		return refuse("No connected drive here begins new volumes, so there is nothing to which %s could move.", c.Name)
	}

	all, waiting := tx.Tapes(), tx.Standby(slug)
	old, left, err := oldTapes(tx, slug)
	if err != nil {
		return nil, err
	}
	p.Left = left
	catalogFiles := int64(0)
	for _, one := range collections {
		catalogFiles += one.Statistics.Files + one.Statistics.Gone
	}
	room := k.roomFor(p.Generation, catalogFiles)
	if p.stays, err = p.stay(files, all, slug); err != nil {
		return nil, err
	}
	sources, extra := library.Sources(old, slug, p.Generation), map[string]int64{}
	p.older = map[string]catalog.Amount{}
	for _, t := range sources {
		sum, err := tx.OnOlder(t)
		if err != nil {
			return nil, err
		}
		if sum.Files > 0 {
			p.older[t.ID], extra[t.ID] = sum, sum.Bytes
		}
	}
	// Before anything is counted, because nobody knows what else is there.
	if p.refused = unlisted(all, sources); p.refused != nil {
		return p, nil
	}
	p.Tapes = library.Merge(sources, c.LabelName, room, extra)
	if len(p.Tapes) == 0 {
		if len(waiting) > 0 {
			if jobs, err := job.OfCollection(ctx, q, slug); err != nil {
				return nil, err
			} else if i := slices.IndexFunc(jobs, func(j job.Unfinished) bool { return j.Kind == MoveName }); i >= 0 {
				p.refused = alreadyMoves(jobs[i].ID)
				return p, nil
			}
			return refuse("Everything on the old tapes of %s was moved already. The new tapes do not count until they take the place of the old ones.", c.Name)
		}
		says := fmt.Sprintf("%s has nothing on tapes that are older than %s, so there is nothing to move.", c.Name, p.Generation.Printed())
		p.refused = fault.New(fault.Conflict, "%s", strings.Join(append([]string{says}, p.stays...), " "))
		return p, nil
	}

	var largest, used int64
	p.alone = "?"
	oldest := p.Tapes[0].Tapes[0]
	for _, to := range p.Tapes {
		if to.Bytes > room {
			if only := p.older[to.Tapes[0].ID]; only.Files > 0 {
				return refuse("%s and what only older copies of it have are %s together, and an %s tape has room for %s. A volume is always on one tape.", to.Tapes[0].ID, relay.Size(to.Bytes), p.Generation.Printed(), relay.Size(room))
			}
			return refuse("%s has %s on it, and an %s tape has room for %s. A volume is always on one tape.", to.Tapes[0].ID, relay.Size(to.Bytes), p.Generation.Printed(), relay.Size(room))
		}
		for _, t := range to.Tapes {
			sum, err := files.SumToCheck(t.Row)
			if err != nil {
				return nil, err
			}
			sum.Add(p.older[t.ID])
			p.Total.Files, p.Total.Bytes = p.Total.Files+sum.Files, p.Total.Bytes+sum.Bytes
			used = max(used, t.Usage.Used()+p.older[t.ID].Bytes)
			if t.Generation < oldest.Generation {
				oldest = t
			}
			if p.alone != "" {
				p.alone = k.aloneFor(p.Generation, t.Generation)
			}
		}
		largest = max(largest, to.Bytes)
	}
	p.Needed = relay.Needs(used)
	if p.Free, err = k.FreeRoom(); err != nil {
		p.Free = 0 // nothing can be written there, and the message names the folder
	}
	p.HasRoom = p.Free >= p.Needed
	// Two drives must be there for every old tape, because each of them is read.
	both := !slices.ContainsFunc(p.Tapes, func(to library.Merged) bool {
		return slices.ContainsFunc(to.Tapes, func(t library.Tape) bool { return !k.coupled(p.Generation, t.Generation) })
	})
	switch {
	case both:
		p.Pair = &job.Pair{Reads: p.Tapes[0].Tapes[0].ID, Least: p.Generation, AloneIn: p.alone}
	case p.alone == "":
		return refuse("The %s drive cannot read %s, which is an %s tape, and no other drive here can read it meanwhile. Connect the old drive too, and give both of them jobs.", p.Generation.Printed(), oldest.ID, oldest.Generation.Printed())
	}
	p.first, err = tx.Preview(library.Target{Collection: slug, Volume: p.Tapes[0].Last, Copy: 1})
	return p, err
}

// oldTapes returns the tapes of a collection from which a move can take a volume, and in left the volumes of
// which no tape counts.
func oldTapes(tx *library.Tx, slug string) (old []library.Tape, left []int, err error) {
	// What is on a new tape already has been moved by an earlier job.
	waiting := tx.Standby(slug)
	moved := func(volume int) bool {
		return slices.ContainsFunc(waiting, func(t library.Tape) bool {
			return cmp.Or(t.FirstVolume, t.Volume) <= volume && volume <= t.Volume
		})
	}
	counts, known := map[int]bool{}, map[int]bool{}
	for _, t := range tx.Tapes() {
		if t.Collection != slug || t.Condition == library.Standby || moved(t.Volume) {
			continue
		}
		known[t.Volume] = known[t.Volume] || t.Condition != library.Replaced && t.Condition != library.Retired
		if t.Condition != library.OK || t.UUID == "" {
			continue
		}
		if complete, err := isComplete(tx, t); err != nil {
			return nil, nil, err
		} else if complete {
			old, counts[t.Volume] = append(old, t), true
		}
	}
	for volume, some := range known {
		covered := slices.ContainsFunc(old, func(t library.Tape) bool { return t.FirstVolume > 0 && t.FirstVolume <= volume && volume < t.Volume })
		if some && !counts[volume] && !covered {
			left = append(left, volume)
		}
	}
	slices.Sort(left)
	return old, left, nil
}

// unlisted refuses old tapes of which the catalog may not know everything, because the job would say that
// the new tape has everything of them.
func unlisted(all, sources []library.Tape) error {
	for _, t := range sources {
		if err := library.RefuseUnlisted(library.UnlistedAt(all, t), "They would not come to the new tape."); err != nil {
			return err
		}
	}
	return nil
}

// stay says which older copies have files that the catalog does not know on a tape that is new enough
// already. No job brings them there, so somebody has to know.
func (p *MovePlan) stay(files catalog.Tx, all []library.Tape, slug string) (says []string, err error) {
	for _, t := range all {
		if t.Collection != slug || t.Condition != library.OK || t.Generation < p.Generation {
			continue
		}
		for _, old := range library.Beside(all, t) {
			if old.PartOf != t.ID || old.Generation >= p.Generation {
				continue
			}
			sum, err := files.OnOlder(t.Row, []int64{old.Row})
			if err != nil {
				return nil, err
			}
			if sum.Files > 0 {
				says = append(says, fmt.Sprintf("%s has %s that the catalog does not have on %s, and a move does not bring them there. Keep %s and a drive that reads it. Or restore these files to the NAS, and then say that nobody needs %s any more, so that they wait for a tape.", old.ID, relay.Count(sum.Files, "file"), t.ID, old.ID, old.ID))
			}
		}
	}
	return says, nil
}

// isComplete says whether a tape has all of its volume: it is not one that a job has begun and not
// finished.
func isComplete(tx *library.Tx, t library.Tape) (bool, error) {
	if t.WrittenAt == nil || t.Replaces != "" {
		return false, nil
	}
	if t.Copy == 1 {
		return true, nil
	}
	begun, err := tx.Begun(copyOf(t))
	return begun == nil || begun.ID != t.ID, err
}

// moves says whether a drive can write the tapes to which a collection moves. A role that only finishes
// old volumes does not. What is inside now does not matter, because the job can have it ejected.
func moves(d drives.Drive) bool {
	return d.State != drives.StateGone && (*Mover)(nil).Fits(d.Role)
}

// newest is the generation to which a collection moves: that of the newest connected drive which begins
// volumes, or 0.
func (k *Mover) newest() (g tape.Generation) {
	for _, d := range k.Drives.List() {
		if moves(d) {
			g = max(g, d.Generation)
		}
	}
	return g
}

// aloneFor returns the serial number of a drive that can read tapes of one generation and write new
// ones of another, or "".
func (k *Mover) aloneFor(to, from tape.Generation) string {
	for _, d := range k.Drives.List() {
		if moves(d) && d.Generation == to && d.Generation.Reads(from) {
			return d.Serial
		}
	}
	return ""
}

// coupled says whether one drive can read such a tape while another one writes the new one.
func (k *Mover) coupled(to, from tape.Generation) bool {
	all := drives.ChosenOf(k.Drives.List())
	return slices.ContainsFunc(all, func(w drives.Drive) bool {
		return moves(w) && w.Generation == to && slices.ContainsFunc(all, func(r drives.Drive) bool {
			return r.State != drives.StateGone && drives.Couple(w, r, from, 0, to)
		})
	})
}

// roomFor is how much of the old tapes goes on a new one. The plan of the page about a new generation
// counts in the same way.
func (k *Mover) roomFor(g tape.Generation, files int64) int64 {
	if k.Capacity != 0 {
		return k.Capacity
	}
	return (&plan.Input{Capacity: plan.Capacity(g), CatalogFiles: files}).Room()
}

// onlyThere refuses to move photos whose previews are only on the old tapes: the new ones get those
// that are here.
func (k *Mover) onlyThere(ctx context.Context, p *MovePlan) (refused, err error) {
	if k.c.PreviewsOn == nil {
		return nil, nil
	}
	all, err := k.Library.Tapes(ctx)
	if err != nil {
		return nil, err
	}
	for _, to := range p.Tapes {
		from := slices.Clone(to.Tapes)
		for _, t := range to.Tapes {
			if p.older[t.ID].Files > 0 {
				from = append(from, slices.DeleteFunc(library.Beside(all, t), func(one library.Tape) bool { return one.PartOf == "" })...)
			}
		}
		for _, t := range from {
			_, missing, err := k.c.PreviewsOn(ctx, t.UUID)
			if err != nil {
				return nil, err
			}
			if missing > 0 {
				return fault.New(fault.Conflict, "%s has %s that tapeshelf does not keep itself, so the new tape would not get them. Load them from %s first, on the page Photos.", t.ID, relay.Count(missing, "preview"), t.ID), nil
			}
		}
	}
	return nil, nil
}

// Describe implements job.Kind.
func (k *Mover) Describe(ctx context.Context, raw json.RawMessage) (job.Description, error) {
	var r MoveRequest
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&r); err != nil {
		return job.Description{}, fault.New(fault.BadRequest, "A move has the parameter collection, the id of a collection.")
	}
	if r.Collection == "" {
		return job.Description{}, fault.Invalid("collection", "must be the id of a collection.")
	}
	p, err := k.Plan(ctx, r.Collection)
	if err != nil {
		return job.Description{}, err
	}
	if p.refused != nil {
		return job.Description{}, p.refused
	}
	to := p.Tapes[0]
	old := make([]string, len(to.Tapes))
	for i, t := range to.Tapes {
		old[i] = t.ID
	}
	choice := p.choice()
	return job.Description{
		Title: choice.Title, Collection: r.Collection, Drive: choice.Drive,
		Tapes: append(old, p.first), Access: job.ReadTape, Next: []string{old[0]}, Pair: choice.Pair, Total: p.Total, Details: p,
		Steps: choice.Steps,
		Refuse: func(unfinished []job.Job) error {
			for _, j := range unfinished {
				if relay.HasFiles(j) {
					// It has files in the staging folder, and they are gone before this job begins.
					p.HasRoom = true
				}
				f := fault.New(fault.Conflict, "")
				f.Details = map[string]any{"job": j.ID}
				switch {
				case j.Kind == MoveName:
					return alreadyMoves(j.ID)
				case j.Collection == r.Collection && (j.Kind == collection.WriteJob || j.Kind == Name):
					f.Message = fmt.Sprintf("Job %d still writes to the tapes of %s. Start again when it is over, or cancel it.", j.ID, p.Collection)
					return f
				}
			}
			return p.noRoom()
		},
		Added: func(ctx context.Context, q *gen.Queries, id int64) (tapes []string, committed func(), err error) {
			committed, err = k.In(ctx, q, func(tx *library.Tx) error {
				made, err := tx.Reserve(id, library.Target{Collection: r.Collection, Volume: to.Last, Copy: 1, Instead: true, Moves: true, From: to.First})
				tapes = append(old, made.ID)
				return err
			})
			return tapes, committed, err
		},
	}, nil
}

// choice is the part of Describe that depends on the drives.
func (p *MovePlan) choice() *job.Choice {
	c := &job.Choice{
		Title: fmt.Sprintf("Move %s to %s", p.Collection, p.Generation.Printed()), Drive: p.alone, Pair: p.Pair,
		Steps: []string{job.StepRead, job.StepFormat, job.StepWrite, job.StepVerify, job.StepFinalize},
	}
	if p.Pair != nil {
		c.Drive, c.Steps = "", c.Steps[1:] // what is read is written at the same time
	}
	return c
}

// Fits implements job.Chooser.
func (k *Mover) Fits(role drives.Role) bool {
	return role.Allows(drives.Copies) && role.Allows(drives.NewVolumes)
}

// Choose implements job.Chooser. Before the job has begun, it can also be another generation to which
// the collection moves, because the job plans everything again then.
func (k *Mover) Choose(ctx context.Context, q *gen.Queries, j job.Record) (*job.Choice, error) {
	var r MoveRequest
	var c checkpoint
	if err := errors.Join(j.Params(&r), j.Load(&c)); err != nil {
		return nil, err
	}
	if c.Move == nil {
		p, err := k.planMove(ctx, q, r.Collection)
		if err != nil {
			return nil, err
		}
		if p.refused != nil {
			return nil, job.ErrNoDrive
		}
		return p.choice(), nil
	}
	if c.Cartridge != "" || c.Move.At > 0 {
		return nil, nil
	}
	tx, err := k.Library.In(ctx, q)
	if err != nil {
		return nil, err
	}
	m := c.Move
	p := &job.Pair{Reads: m.now().from().Tape, Least: m.Generation}
	alone, both := true, m.Both
	for _, to := range m.Tapes {
		for _, f := range to.From {
			old, err := tx.Tape(f.Tape)
			if err != nil {
				return nil, err
			}
			p.AloneIn = k.aloneFor(m.Generation, old.Generation)
			alone, both = alone && p.AloneIn != "", both && k.coupled(m.Generation, old.Generation)
		}
	}
	switch {
	case both:
		return &job.Choice{Pair: p}, nil
	case alone:
		return &job.Choice{Drive: p.AloneIn}, nil
	}
	return nil, job.ErrNoDrive
}

func alreadyMoves(id int64) error {
	f := fault.New(fault.Conflict, "Job %d moves a collection already, and only one is moved at a time.", id)
	f.Details = map[string]any{"job": id}
	return f
}

// noRoom returns why the staging folder cannot take the files if there is no other way, or nil.
func (p *MovePlan) noRoom() error {
	if p.HasRoom || p.Pair != nil {
		return nil
	}
	f := fault.New(fault.Conflict, "With one drive, each old tape goes through the staging folder. For the largest one, with some room for other jobs, that needs %s, and it has %s free. Make room there, or give tapeshelf a larger one.", relay.Size(p.Needed), relay.Size(p.Free))
	f.Details = map[string]any{"needed_bytes": p.Needed, "free_bytes": p.Free}
	return f
}
