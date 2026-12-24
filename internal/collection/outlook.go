package collection

import (
	"context"
	"math"
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/plan"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// This file says in numbers what SnapshotSettings.ChainTapes means. "What the number of tapes means" in
// docs/product.md has the rules. Nothing else computes these numbers. The room on a tape comes from the
// package plan, so it is the room that a job finds.

const (
	// maxCounted is how many snapshots of a chain are counted. A larger number says nothing more: it would
	// be about decades in which the changes stay as they are.
	maxCounted = 100
	// maxLately is how many snapshots say how much the next ones are going to add.
	maxLately = 8
	// fewSnapshots is the length of a chain below which the room for changes is small: a full copy is
	// written again after that many snapshots or fewer.
	fewSnapshots = 8
	// smallRoom says the same as long as nobody knows how much changes: less than one part in so many of a tape
	// is left for changes. For LTO-5, that is a collection of more than about 1,060 GB, a little above what
	// a suggestion makes a snapshot collection of; see oneChain.
	smallRoom = 4
	// assumed is the generation with which the numbers are counted if no drive writes a new tape. It is the
	// smallest one that LTFS can use.
	assumed tape.Generation = 5
	// fullCopyTapes is how many tapes a full copy can have. A chain can have more.
	fullCopyTapes = 1
)

// ChainOutlook is what a snapshot collection can expect of its chains with certain settings.
type ChainOutlook struct {
	// Generation is that of the tapes with which everything is counted. Assumed means that no drive writes
	// a new tape, so nobody knows it.
	Generation tape.Generation
	Assumed    bool

	Full catalog.Amount // a full copy as the folders are now
	// FullTapes is how many tapes that takes. If TooLarge is set, it cannot be written, whatever the
	// settings say, and no number of snapshots is known.
	FullTapes int
	TooLarge  bool
	// TapeRoom is about how large a full copy can be to fit on one tape.
	TapeRoom int64
	// FitsFrom is the first generation of which one tape has room for a full copy, or 0 if none has.
	FitsFrom tape.Generation

	// Each is about what a snapshot adds to a chain, or nil if nobody can know that yet. SoFar means that it
	// comes from what has changed since the last snapshot and not from what the snapshots have written.
	Each  *catalog.Amount
	SoFar bool
	// Everything means that each snapshot is a full copy. Then a chain never has more than one tape,
	// so all numbers of tapes mean the same.
	Everything bool

	EveryMonths, Copies int
	// Chosen is what the settings say. Choices are 1, 2, 3 and that number.
	Chosen  ChainChoice
	Choices []ChainChoice
	// Tight means that Chosen has little room for changes, so that nearly each snapshot needs a new tape with
	// a full copy.
	Tight bool

	// Stored is SnapshotSettings.ChainTapes as it is stored, or 0 for a collection that is no snapshot
	// collection yet. Tapes are the ids of the tapes of the newest chain of copy 1.
	Stored int
	Tapes  []string
	// Next is what the next snapshot does with the settings, and NextStored what it does as they are
	// stored. Both are nil if there is no chain yet, if no drive writes, or if the collection is not active.
	Next, NextStored *ChainNext
}

// ChainChoice is what one number of tapes for a chain means.
type ChainChoice struct {
	Tapes int
	Fits  bool  // a full copy
	Room  int64 // for changes after it, in bytes
	// Snapshots is how many a chain has, the full copy among them, or 0 if nobody can know that. It is also how
	// many of them can lack files if one tape is lost, because all can need the tape with the full copy.
	// More means that there are more than that.
	Snapshots int
	More      bool
	// Months is how long a chain goes on until the next full copy, and TapeMonths after how many months each copy
	// takes another tape, on the average. Longer means that it is longer than that.
	Months, TapeMonths int
	Longer             bool
}

// ChainNext is where the next snapshot of a collection goes.
type ChainNext struct {
	Amount   catalog.Amount // about what is written
	NewTape  bool
	NewChain bool // with a full copy, on a new tape
}

// ChainOutlook says what settings would mean for a snapshot collection, without storing them. Of set,
// only Kind, Copies and Snapshot count. more is what folders have that the collection is going to get. id is
// "" for a collection that does not exist yet, which has nothing else. It reads sums of the catalog, no
// file and no drive.
func (c *Collections) ChainOutlook(ctx context.Context, id string, set Changes, more catalog.Amount, tapes Tapes) (*ChainOutlook, error) {
	var in outlookInput
	var stored, next *nextInput
	err := c.store.ReadTx(ctx, func(q *gen.Queries) error {
		var s *state
		var err error
		row := catalog.Collection{ID: unsaved}
		if id == "" {
			s, err = c.load(ctx, q)
		} else {
			s, row, err = c.one(ctx, q, id)
		}
		if err != nil {
			return err
		}
		before := row
		if err := apply(&row, Changes{Kind: set.Kind, Copies: set.Copies, Snapshot: set.Snapshot}); err != nil {
			return err
		}
		if Kind(row.Kind) != Snapshot {
			return fault.Invalid("kind", "must be snapshot.")
		}
		if in, err = s.outlookInput(row, tapes); err != nil {
			return err
		}
		in.full = catalog.Amount{Files: row.Statistics.Files + more.Files, Bytes: row.Statistics.Bytes + more.Bytes}
		if Kind(before.Kind) != Snapshot {
			return nil
		}
		if next, err = s.nextInput(row, tapes); err == nil {
			stored, err = s.nextInput(before, tapes)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	o := in.outlook()
	if stored == nil {
		return o, nil
	}
	o.Stored, o.Tapes = stored.chain.may, stored.tapes
	if o.Next, err = c.chainNext(ctx, next, o.Each); err == nil {
		o.NextStored, err = c.chainNext(ctx, stored, o.Each)
	}
	return o, err
}

// outlookInput is what the numbers follow from.
type outlookInput struct {
	settings SnapshotSettings
	rules    ItemRules
	copies   int
	assumed  bool
	new      tape.Generation
	plan     plan.Input // without items and volumes
	full     catalog.Amount
	each     *catalog.Amount
	soFar    bool
}

func (s *state) outlookInput(row catalog.Collection, tapes Tapes) (in outlookInput, err error) {
	settings, err := decode(Kind(row.Kind), row.Settings)
	if err != nil {
		return in, err
	}
	in = outlookInput{settings: *settings.Snapshot, rules: settings.Items(), copies: row.Copies, new: tapes.New}
	if in.new == 0 {
		in.new, in.assumed = assumed, true
	}
	if in.plan, _, err = s.planInput(row, Tapes{New: in.new}); err != nil {
		return in, err
	}
	in.plan.Open, in.plan.Taken, in.plan.Rules, in.plan.Force = nil, nil, plan.Rules{FillGaps: true}, true
	if row.ID == unsaved {
		return in, nil
	}
	taken, err := s.tx.Snapshots(row.ID)
	if err != nil || len(taken) == 0 {
		return in, err
	}
	if in.each = Lately(taken); in.each == nil {
		in.each = s.changedSince(row, taken[0].TakenAt, in.settings.EveryMonths)
		in.soFar = in.each != nil
	}
	return in, nil
}

// Lately returns the average of what the last snapshots of changes wrote, whatever tape they are on, or
// nil if there is none. taken are the snapshots of a collection, the newest first.
func Lately(taken []catalog.Snapshot) *catalog.Amount {
	var sum catalog.Amount
	n := int64(0)
	for _, s := range taken {
		if s.Full || n == maxLately {
			continue
		}
		sum.Add(catalog.Amount{Files: s.New + s.Changed, Bytes: s.Bytes})
		n++
	}
	if n == 0 {
		return nil
	}
	return &catalog.Amount{Files: sum.Files / n, Bytes: sum.Bytes / n}
}

// changedSince returns about how much changes between two snapshots, from what has changed since the only
// one. It is nil before half of that time has passed, because a few days say little about months, and if
// nothing has changed.
func (s *state) changedSince(row catalog.Collection, taken time.Time, everyMonths int) *catalog.Amount {
	if row.Statistics.WaitingBytes == 0 {
		return nil
	}
	var scanned time.Time
	for _, source := range s.sources {
		if source.Collection != row.ID {
			continue
		}
		if source.ScannedAt == nil {
			return nil
		}
		if scanned.IsZero() || source.ScannedAt.Before(scanned) {
			scanned = *source.ScannedAt
		}
	}
	passed, whole := scanned.Sub(taken), taken.AddDate(0, everyMonths, 0).Sub(taken)
	if passed < whole/2 {
		return nil
	}
	part := max(float64(whole)/float64(passed), 1)
	return &catalog.Amount{Files: int64(float64(row.Statistics.WaitingFiles) * part), Bytes: int64(float64(row.Statistics.WaitingBytes) * part)}
}

// OutlookOf is ChainOutlook for a household that is not in a catalog. settings and copies are what set changes,
// full is a full copy, and each is what a snapshot adds, or nil. Nothing is said about chains that exist.
func OutlookOf(settings SnapshotSettings, copies int, set Changes, new tape.Generation, full catalog.Amount, each *catalog.Amount) (*ChainOutlook, error) {
	then := Settings{Snapshot: &settings}
	if err := then.apply(Snapshot, Changes{Snapshot: set.Snapshot}); err != nil {
		return nil, err
	}
	replace(&copies, set.Copies)
	in := outlookInput{settings: settings, rules: then.Items(), copies: copies, new: new, assumed: new == 0, full: full, each: each}
	if in.assumed {
		in.new = assumed
	}
	in.plan = plan.Input{Capacity: plan.Capacity(in.new), CatalogFiles: full.Files, Rules: plan.Rules{FillGaps: true}, Force: true}
	return in.outlook(), nil
}

func (in *outlookInput) outlook() *ChainOutlook {
	o := &ChainOutlook{
		Generation: in.new, Assumed: in.assumed, Full: in.full, Each: in.each, SoFar: in.soFar, Everything: in.settings.Mode == SnapshotFull,
		EveryMonths: in.settings.EveryMonths, Copies: in.copies,
	}
	if o.Everything {
		o.Each, o.SoFar = &in.full, false
	}
	o.TapeRoom = in.plan.Room()
	full := in.rules.asOne(in.full)
	begun := beginChain(in.plan, full)
	o.FullTapes, o.TooLarge = begun.tapes, begun.tapes > fullCopyTapes
	for g := assumed; plan.Capacity(g) > 0; g++ {
		on := in.plan
		on.Capacity = plan.Capacity(g)
		if beginChain(on, full).tapes == 1 {
			o.FitsFrom = g
			break
		}
	}
	numbers := []int{1, 2, 3}
	if n := in.settings.ChainTapes; n > 3 {
		numbers = append(numbers, n)
	}
	for _, n := range numbers {
		choice := in.choice(o, begun, n)
		o.Choices = append(o.Choices, choice)
		if n == in.settings.ChainTapes {
			o.Chosen = choice
		}
	}
	switch chosen := o.Chosen; {
	case o.TooLarge || in.full.Bytes == 0 || o.Everything:
	case o.Each != nil:
		o.Tight = chosen.Snapshots <= fewSnapshots && !chosen.More
	default:
		o.Tight = chosen.Room < in.plan.Room()/smallRoom
	}
	return o
}

// choice counts whole snapshots tape by tape: the full copy, then as many as fit after it, then as many as
// fit on each further tape. The end of a tape stays empty, as the plan of a snapshot leaves it.
func (in *outlookInput) choice(o *ChainOutlook, begun beginning, n int) ChainChoice {
	choice := ChainChoice{Tapes: n, Fits: n >= begun.tapes}
	if !choice.Fits {
		return choice
	}
	choice.Room = begun.room + int64(n-begun.tapes)*in.plan.Room()
	if o.TooLarge || o.Each == nil || in.full.Files == 0 {
		return choice
	}
	each := in.rules.asOne(*o.Each)
	count, used := 1+snapshotsOn(in.plan, &begun.last, each), begun.tapes
	if perTape := snapshotsOn(in.plan, nil, each); perTape > 0 && !o.Everything {
		count, used = count+(n-begun.tapes)*perTape, n
	}
	const longest = maxCounted
	choice.Snapshots, choice.More = min(count, maxCounted), count > maxCounted
	choice.Months = choice.Snapshots * o.EveryMonths
	choice.TapeMonths, choice.Longer = min(count*o.EveryMonths/used, longest*o.EveryMonths), count/used > longest
	return choice
}

// beginning is a new chain after its full copy.
type beginning struct {
	tapes int       // that the full copy takes
	last  plan.Open // the last one of them
	room  int64     // there, for changes
}

func beginChain(in plan.Input, full plan.Item) beginning {
	b := beginning{tapes: 1, last: plan.Open{Number: 1, Capacity: in.Capacity, Free: in.Capacity, Files: int64(full.Files)}}
	in.Items = []plan.Item{full}
	switch made := plan.Make(in); {
	case len(made.TooLarge) > 0:
		size, room := made.TooLarge[0].Size, max(made.TooLarge[0].Room, 1)
		b.tapes = int(min((size+room-1)/room, math.MaxInt32))
		b.last.Free -= size - int64(b.tapes-1)*room
	case len(made.Volumes) > 0:
		b.last.Free = made.Volumes[0].Free
	}
	in.Items, in.Open = nil, []plan.Open{b.last}
	v := plan.Make(in).Volumes[0]
	b.room = max(v.Free-v.Keeps, 0)
	return b
}

// snapshotsOn returns how many snapshots fit on a tape if each of them is as large as each. on is nil for a
// new tape.
func snapshotsOn(in plan.Input, on *plan.Open, each plan.Item) int {
	in.Rules, in.Items, in.Open, in.Taken, in.Begun = plan.Rules{FillGaps: true}, []plan.Item{each}, nil, nil, nil
	if on != nil {
		in.Open = []plan.Open{*on}
	}
	made := plan.Make(in)
	if len(made.Volumes) == 0 || !made.Volumes[0].Used() {
		return 0
	}
	v := made.Volumes[0]
	return 1 + int(max(v.Free-v.Keeps, 0)/max(v.Size, 1))
}

// nextInput is what the plan of the next snapshot follows from.
type nextInput struct {
	row   catalog.Collection
	rules ItemRules
	full  bool
	plan  plan.Input
	open  map[int64]int
	chain newestChain
	tapes []string
}

func (s *state) nextInput(row catalog.Collection, tapes Tapes) (*nextInput, error) {
	settings, err := decode(Kind(row.Kind), row.Settings)
	if err != nil {
		return nil, err
	}
	n := &nextInput{row: row, rules: settings.Items(), full: settings.Snapshot.Mode == SnapshotFull}
	own, err := s.tapesOfCopy(row, 1)
	if err != nil {
		return nil, err
	}
	if n.chain, err = s.newestChain(row, tapes, own); err != nil {
		return nil, err
	}
	for _, t := range n.chain.tapes {
		if i := slices.IndexFunc(own, func(o library.Tape) bool { return o.Row == t }); i >= 0 {
			n.tapes = append(n.tapes, own[i].ID)
		}
	}
	n.plan, n.open, err = s.planInput(row, tapes)
	return n, err
}

// chainNext makes the plan of the next snapshot, for as much as the snapshots add or as waits already.
func (c *Collections) chainNext(ctx context.Context, in *nextInput, each *catalog.Amount) (*ChainNext, error) {
	if in.plan.Capacity == 0 || State(in.row.State) != Active {
		return nil, nil
	}
	if has, err := c.hasSnapshot(ctx, in.chain.tapes); err != nil || !has {
		return nil, err
	}
	all := in.row.Statistics
	if each != nil && !in.full && each.Bytes > all.WaitingBytes {
		all.WaitingFiles, all.WaitingBytes = each.Files, each.Bytes
	}
	s, p, err := c.planSnapshot(ctx, all, in.rules, SnapshotWork{Full: in.full}, in.plan, in.open, in.chain)
	i := slices.IndexFunc(p.Volumes, func(v plan.Volume) bool { return v.Used() })
	if err != nil || i < 0 {
		return nil, err
	}
	return &ChainNext{Amount: s.Amount, NewTape: p.Volumes[i].New, NewChain: p.Volumes[i].New && s.Place == 1}, nil
}

// RoomInChain returns how many more snapshots fit in the newest chain of a collection if each of them is as
// large as each: on its last tape, and on those that it may still take. goesOn says whether it may take
// another one. It looks at no drive, so the other tapes are of the same generation as the last one. If
// nobody knows how large the snapshots are, each and the room are 0.
func (c *Collections) RoomInChain(ctx context.Context, id string, each catalog.Amount) (room int, goesOn bool, err error) {
	if each.Bytes > 0 {
		if room, err = c.RoomForSnapshots(ctx, id, each); err != nil {
			return 0, false, err
		}
	}
	err = c.store.ReadTx(ctx, func(q *gen.Queries) error {
		s, row, err := c.one(ctx, q, id)
		if err != nil {
			return err
		}
		own, err := s.tapesOfCopy(row, 1)
		if err != nil || len(own) == 0 {
			return err
		}
		tapes := Tapes{New: own[len(own)-1].Generation, Append: func(tape.Generation) bool { return true }}
		chain, err := s.newestChain(row, tapes, own)
		if err != nil || !chain.goesOn {
			return err
		}
		settings, err := decode(Kind(row.Kind), row.Settings)
		if err != nil || settings.Snapshot.Mode == SnapshotFull {
			return err
		}
		if goesOn = true; each.Bytes == 0 {
			return nil
		}
		in, _, err := s.planInput(row, tapes)
		if err != nil {
			return err
		}
		in.Force = true
		room += (chain.may - len(chain.tapes)) * snapshotsOn(in, nil, settings.Items().asOne(each))
		return nil
	})
	return room, goesOn, err
}
