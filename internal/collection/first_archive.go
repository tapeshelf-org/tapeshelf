package collection

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/plan"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// This file has the plan for the first archive: which of the collections that have nothing
// on tape yet comes first. "The plan" in docs/product.md has the rules for the user.
//
// These rules make the order:
//
//  1. Collections that have a tape number already, because a job has begun a tape for them
//     or is going to. They are in the order of these numbers. Nothing here changes it,
//     because a number that a job was promised never changes.
//  2. The others in the order that the user has chosen. The catalog puts a new collection, and
//     one that is taken back from later, at the end of it.
//  3. Without such an order, the one of suggest.

// FirstArchive is the plan for the collections of which nothing is on tape.
type FirstArchive struct {
	// Order has them in the order of writing.
	Order []FirstRow
	// Later are those that are kept for later, the oldest first. No tape is planned for them.
	Later []FirstRow
	// Suggested means that the user has not chosen an order. Then Order follows the sizes.
	Suggested bool
	// Version stands for what a change is based on: the collections, which of them are for
	// later, and the order that the user has chosen. It stays the same when only sizes
	// change, also if the suggested order is another one then.
	Version string
	// Blank are the blank tapes at the same moment, so that a tape counts either as blank or
	// in Begun, and never as both.
	Blank library.Blank
}

// FirstRow is a collection in the plan.
type FirstRow struct {
	Collection string
	Bytes      int64 // that wait
	// Tapes is how many new tapes it takes, with the Begun ones.
	Tapes int
	Begun int // tapes that it has already, although nothing counts as written
	// Writes is how much goes on these tapes, with everything that is written besides the
	// files.
	Writes int64
	// Missing is how much more has to wait before tapeshelf begins the first tape by itself,
	// or 0.
	Missing int64
	// Split means that a file is larger than a tape, so it is on several.
	Split bool
	// TooLarge is how many items no tape has room for. They are never written as they are.
	TooLarge int
	// First is what a job writes that begins now, also if not enough waits for it to begin by
	// itself. Its Number is 0 if no job can write anything, such as without a drive.
	First FirstVolume
}

// FirstVolume is the first volume of a collection in the plan.
type FirstVolume struct {
	Number int
	// Bytes is the content, and Size what it takes on the tape.
	Bytes, Size int64
}

// smallArchive is up to which size an Archive counts among what nobody can get back. It is
// well below one tape of any generation, and even an LTO-5 drive writes it in some hours. So if
// the guess is wrong, the others wait for a day at most.
const smallArchive = 1_000_000_000_000

// suggest puts collections into the order in which tapeshelf writes them if nobody says
// otherwise: what cannot be found anywhere else comes first, then the biggest of the rest.
//
// Nobody can know that for sure, so it is a guess from the kind and the size. Snapshots are
// of the user's own work, and photos exist once. An Archive can be anything. One that is
// small takes little time, so it goes with them, to be safe. A large one is most likely a
// collection of films, music or games, which can be found again.
//
// Among what cannot be found again, the smallest comes first, so that most of these
// collections are safe soon. Of the rest, the biggest comes first, because it would be the
// most work to find again. What has nothing to write is at the end. Of two that are equal,
// the older one comes first.
func suggest(rows []catalog.Collection) []catalog.Collection {
	group := func(c catalog.Collection) int {
		switch size := c.Statistics.WaitingBytes; {
		case size == 0:
			return 2
		case Kind(c.Kind) != Archive || size <= smallArchive:
			return 0
		}
		return 1
	}
	rows = slices.Clone(rows)
	slices.SortFunc(rows, func(a, b catalog.Collection) int {
		size := cmp.Compare(a.Statistics.WaitingBytes, b.Statistics.WaitingBytes)
		if group(a) == 1 {
			size = -size
		}
		return cmp.Or(cmp.Compare(group(a), group(b)), size, cmp.Compare(a.ID, b.ID))
	})
	return rows
}

// firstOrder is a FirstArchive without the numbers.
type firstOrder struct {
	order, later []catalog.Collection
	// fixed is how many collections at the beginning of order have a tape number, and
	// numbers has the first one of each, by collection.
	fixed   int
	numbers map[int64]string
	chosen  []int64 // what the user has chosen
}

func (s *state) firstOrder() (firstOrder, error) {
	chosen, err := s.tx.FirstOrder()
	o := firstOrder{numbers: map[int64]string{}, chosen: chosen}
	var active []catalog.Collection
	for _, row := range s.rows {
		switch {
		case row.Statistics.OnTapeBytes > 0:
		case State(row.State) == Later:
			o.later = append(o.later, row)
		case State(row.State) == Active:
			active = append(active, row)
			if number := s.firstNumber(row); number != "" {
				o.numbers[row.ID] = number
			}
		}
	}
	o.sort(active)
	return o, err
}

// sort puts active collections into the order of the plan.
func (o *firstOrder) sort(active []catalog.Collection) {
	o.order, o.fixed = suggest(active), 0
	turn := func(row catalog.Collection) int {
		if i := slices.Index(o.chosen, row.ID); i >= 0 {
			return i
		}
		return len(o.chosen) // it had something on tape when the order was chosen
	}
	slices.SortStableFunc(o.order, func(a, b catalog.Collection) int {
		first, second := o.numbers[a.ID], o.numbers[b.ID]
		switch {
		case first != "" && second != "":
			return byNumber(first, second)
		case first != "":
			return -1
		case second != "":
			return 1
		}
		return cmp.Compare(turn(a), turn(b))
	})
	for _, row := range o.order {
		if o.numbers[row.ID] != "" {
			o.fixed++
		}
	}
}

// firstNumber returns the first tape number of a collection, also one that a job was only
// promised, or "".
func (s *state) firstNumber(row catalog.Collection) (first string) {
	for _, v := range s.volumes {
		if v.Collection != row.Slug {
			continue
		}
		for _, one := range v.Copies {
			if one.Tape != "" && (first == "" || byNumber(one.Tape, first) < 0) {
				first = one.Tape
			}
		}
	}
	return first
}

// byNumber compares two tape numbers. T1000 comes after T999.
func byNumber(a, b string) int { return cmp.Or(cmp.Compare(len(a), len(b)), cmp.Compare(a, b)) }

// version is FirstArchive.Version.
func (o *firstOrder) version() string {
	ids := idsOf(o.order)
	if len(o.chosen) == 0 {
		// The order follows the sizes, which change all the time while a scan runs. So the
		// version has only who is in it.
		slices.Sort(ids)
	}
	sum := sha256.Sum256(fmt.Append(nil, len(o.chosen) > 0, ids, idsOf(o.later)))
	return hex.EncodeToString(sum[:8])
}

func idsOf(rows []catalog.Collection) []int64 {
	ids := make([]int64, len(rows))
	for i, row := range rows {
		ids[i] = row.ID
	}
	return ids
}

// FirstArchive returns the plan for the collections of which nothing is on tape.
//
// The number of tapes comes from the package plan, which goes through every item that
// waits. That takes most of a second for a million items, so the result is kept until
// something changes on which it depends. See firstTapes.
func (c *Collections) FirstArchive(ctx context.Context, tapes Tapes) (*FirstArchive, error) {
	var o firstOrder
	var inputs []firstInput
	result := &FirstArchive{}
	err := c.store.ReadTx(ctx, func(q *gen.Queries) error {
		s, err := c.load(ctx, q)
		if err != nil {
			return err
		}
		if o, err = s.firstOrder(); err != nil {
			return err
		}
		last, err := s.tx.LastScan()
		if err != nil {
			return err
		}
		for _, row := range o.order {
			in, err := s.firstInput(row, tapes)
			if err != nil {
				return err
			}
			in.scanning = last != nil && last.FinishedAt == nil
			inputs = append(inputs, in)
		}
		for _, v := range s.volumes {
			if i := slices.IndexFunc(inputs, func(in firstInput) bool { return in.key.row.Slug == v.Collection }); i >= 0 && hasTape(v) {
				inputs[i].begun++
			}
		}
		result.Blank, err = library.BlankTapes(ctx, q)
		return err
	})
	if err != nil {
		return nil, err
	}
	result.Suggested, result.Version = len(o.chosen) == 0, o.version()
	for _, row := range o.later {
		result.Later = append(result.Later, FirstRow{Collection: row.Slug, Bytes: row.Statistics.WaitingBytes})
	}
	for _, in := range inputs {
		t, err := c.firstTapes(ctx, in)
		if err != nil {
			return nil, err
		}
		result.Order = append(result.Order, FirstRow{
			Collection: in.key.row.Slug, Bytes: in.key.row.Statistics.WaitingBytes,
			Tapes: max(t.tapes, in.begun), Begun: in.begun, Writes: t.writes, Missing: t.missing, Split: t.split, TooLarge: t.tooLarge, First: t.first,
		})
	}
	return result, nil
}

// hasTape says whether a volume has a tape that counts. One that is lost is not there for the plan.
func hasTape(v library.Volume) bool {
	return slices.ContainsFunc(v.Copies, func(c library.Copy) bool { return c.State == library.CopyWritten })
}

// firstKey is everything on which the tapes of a collection depend. The items are not in
// it, but whatever changes them changes one of these: the numbers of the collection, its
// version, or the last scan.
type firstKey struct {
	row  catalog.Collection
	scan int64
	new  tape.Generation
	// files are those of the whole catalog, in steps of filesStep. Each tape gets a copy of
	// the catalog, so a step is 30 MB of a tape.
	files int64
	// summaries are the bytes for all summaries, in steps of summariesStep, for the same reason.
	summaries int64
}

const (
	filesStep     = 100_000
	summariesStep = 15e6
)

type firstInput struct {
	key      firstKey
	scanning bool
	rules    ItemRules
	plan     plan.Input // without the items
	begun    int
}

// firstTapes is what the plan gives for a collection.
type firstTapes struct {
	tapes           int
	writes, missing int64
	split           bool
	tooLarge        int
	first           FirstVolume
}

// firstPlans has the last plan for each collection, by its number in the catalog.
type firstPlans struct {
	mu   sync.Mutex
	made map[int64]madeFirst
}

type madeFirst struct {
	key firstKey
	planned
	firstTapes
}

// goodFor reports whether the plan of a collection is still the right one.
func (m madeFirst) goodFor(in firstInput) bool {
	old, now := m.key, in.key
	if in.scanning && m.recent() {
		old.row.Statistics, now.row.Statistics = catalog.Statistics{}, catalog.Statistics{}
		old.scan, old.files = now.scan, now.files
	}
	return old == now
}

func (s *state) firstInput(row catalog.Collection, tapes Tapes) (firstInput, error) {
	// Without Append, the plan is for everything. So it does not change while the first tape
	// is being written: what is on it waits until it was read back.
	in, _, err := s.planInput(row, Tapes{New: tapes.New})
	if err != nil {
		return firstInput{}, err
	}
	settings, err := decode(Kind(row.Kind), row.Settings)
	if err != nil {
		return firstInput{}, err
	}
	key := firstKey{row: row, new: tapes.New, files: in.CatalogFiles / filesStep, summaries: (in.SummaryBytes + in.SummaryPictures) / summariesStep}
	for _, source := range s.sources {
		if source.Collection == row.ID {
			key.scan = max(key.scan, source.Scan)
		}
	}
	return firstInput{key: key, rules: settings.Items(), plan: in}, nil
}

// firstTapes makes the plan of a collection, or returns the last one if nothing has changed.
// Overview asks for it with every update, and all of its fragments ask at once. So the
// first one makes it, and the others wait.
func (c *Collections) firstTapes(ctx context.Context, in firstInput) (firstTapes, error) {
	if in.plan.Capacity == 0 {
		return firstTapes{}, nil
	}
	row := in.key.row
	if Kind(row.Kind) == Snapshot {
		// A snapshot is all files at one moment. It waits for no threshold, and goes on one tape
		// or on none, also if a chain may take several: a full copy is not divided.
		if row.Statistics.WaitingBytes == 0 {
			return firstTapes{}, nil
		}
		whole := []plan.Item{in.rules.asOne(catalog.Amount{Files: row.Statistics.WaitingFiles, Bytes: row.Statistics.WaitingBytes})}
		in.plan.Items, in.plan.Open, in.plan.Rules = whole, nil, plan.Rules{}
		p := plan.Make(in.plan)
		if len(p.TooLarge) > 0 {
			return firstTapes{tooLarge: 1}, nil
		}
		v := p.Volumes[0]
		return firstTapes{tapes: 1, writes: v.Size, first: FirstVolume{Number: v.Number, Bytes: v.Bytes, Size: v.Size}}, nil
	}
	c.first.mu.Lock()
	defer c.first.mu.Unlock()
	if made, ok := c.first.made[row.ID]; ok && made.goodFor(in) {
		return made.firstTapes, nil
	}
	began := time.Now()
	if err := c.itemsToPlan(ctx, row.ID, in.rules, nil, nil, &in.plan); err != nil {
		return firstTapes{}, err
	}
	p := plan.Make(in.plan)
	t := firstTapes{missing: p.Missing, tooLarge: len(p.TooLarge)}
	t.tapes, _ = p.NewTapes()
	for _, v := range p.Volumes {
		if v.Starts {
			t.writes += v.Size
		}
		t.split = t.split || v.Part != nil
	}
	if p.Reason == plan.TooLittle {
		in.plan.Force = true
		p = plan.Make(in.plan)
	}
	if i := slices.IndexFunc(p.Volumes, func(v plan.Volume) bool { return v.Starts && v.Used() }); i >= 0 {
		t.first = FirstVolume{Number: p.Volumes[i].Number, Bytes: p.Volumes[i].Bytes, Size: p.Volumes[i].Size}
	}
	if c.first.made == nil {
		c.first.made = map[int64]madeFirst{}
	}
	c.first.made[row.ID] = madeFirst{in.key, planned{time.Now(), time.Since(began)}, t}
	return t, nil
}

// FirstChosen reports whether the user has made something of the plan: an order, or
// something that is kept for later. It looks at no item.
func (c *Collections) FirstChosen(ctx context.Context) (chosen bool, err error) {
	err = c.store.ReadTx(ctx, func(q *gen.Queries) error {
		s, err := c.load(ctx, q)
		if err != nil {
			return err
		}
		o, err := s.firstOrder()
		chosen = len(o.chosen)+len(o.later) > 0
		return err
	})
	return chosen, err
}

// StillFirst returns a check for the transaction that adds the job for the first tape. order
// has the collections of the plan that somebody has seen, up to the one that gets the tape. The
// job is refused if the plan begins with others now, if the library has got a tape since, or if
// also refuses it.
func (c *Collections) StillFirst(order []string, also func() error) func(context.Context, *gen.Queries) error {
	return func(ctx context.Context, q *gen.Queries) error {
		if err := c.stillFirst(ctx, q, order); err != nil {
			return err
		}
		return also()
	}
}

func (c *Collections) stillFirst(ctx context.Context, q *gen.Queries, order []string) error {
	s, err := c.load(ctx, q)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(s.volumes, written) {
		return fault.New(fault.Conflict, "The first tape has begun already.")
	}
	o, err := s.firstOrder()
	if err != nil {
		return err
	}
	for i, id := range order {
		if i >= len(o.order) || o.order[i].Slug != id {
			return ErrPlanChanged()
		}
	}
	return nil
}

// ErrPlanChanged says that something is based on a plan that is not the current one.
func ErrPlanChanged() *fault.Error {
	return fault.New(fault.Conflict, "The plan was changed in the meantime. Load it again and repeat the change.")
}

// ChangeFirstArchive stores the order of the first archive, and keeps the other collections
// of the plan for later. order and later are slugs. later can be nil, and then it is every
// collection that is not in order. version is FirstArchive.Version of what the user has seen.
//
// A collection goes to later only if no job is going to write it, and one that has a tape
// number keeps its place.
func (c *Collections) ChangeFirstArchive(ctx context.Context, version string, order []string, later *[]string) error {
	return c.changeFirst(ctx, func(w *firstWrite) error {
		switch current := w.version(); version {
		case "":
			return fault.Invalid("version", "is required. Send the version that you read.")
		case current:
		default:
			stale := ErrPlanChanged()
			stale.Details = map[string]any{"version": current}
			return stale
		}
		first, last, err := w.choose(order, later)
		if err != nil {
			return err
		}
		if err := errors.Join(w.set(last, Later), w.set(first, Active)); err != nil {
			return err
		}
		// Whoever only keeps something for later has not chosen an order, so it goes on to
		// follow the sizes.
		suggested := firstOrder{numbers: w.numbers}
		suggested.sort(first)
		if len(w.chosen) == 0 && slices.Equal(idsOf(first), idsOf(suggested.order)) {
			return nil
		}
		return w.state.tx.SetFirstOrder(idsOf(first))
	})
}

// ResetFirstArchive brings back the suggested order, with nothing kept for later.
func (c *Collections) ResetFirstArchive(ctx context.Context) error {
	return c.changeFirst(ctx, func(w *firstWrite) error {
		return errors.Join(w.set(w.later, Active), w.state.tx.SetFirstOrder(nil))
	})
}

// choose checks a change against the plan as it is, and returns who is where then.
func (o *firstOrder) choose(order []string, later *[]string) (first, last []catalog.Collection, err error) {
	left := map[string]catalog.Collection{}
	for _, row := range slices.Concat(o.order, o.later) {
		left[row.Slug] = row
	}
	take := func(field string, ids []string) (rows []catalog.Collection, err error) {
		for _, id := range ids {
			row, ok := left[id]
			if !ok {
				return nil, fault.Invalid(field, "has "+id+" twice, or it is not a collection of the plan.")
			}
			delete(left, id)
			rows = append(rows, row)
		}
		return rows, nil
	}
	if first, err = take("order", order); err != nil {
		return nil, nil, err
	}
	if later == nil {
		rest := slices.Collect(maps.Keys(left))
		later = &rest
	}
	if last, err = take("later", *later); err != nil {
		return nil, nil, err
	}
	if len(left) > 0 {
		missing := slices.Sorted(maps.Keys(left))[0]
		return nil, nil, fault.Invalid("order", "does not have "+missing+". Every collection of the plan has to be in order or in later.")
	}

	// Those with a number that stay in the order come first, as they are now.
	i := 0
	for _, row := range o.order[:o.fixed] {
		if slices.ContainsFunc(last, func(other catalog.Collection) bool { return other.ID == row.ID }) {
			continue
		}
		if first[i].ID != row.ID {
			return nil, nil, fault.New(fault.Conflict, "%s has the tape number %s already, so its place in the plan is fixed. The order of jobs can be changed on the page Jobs.", row.Name, o.numbers[row.ID])
		}
		i++
	}
	return first, last, nil
}

// firstWrite changes the plan in a transaction.
type firstWrite struct {
	firstOrder // before
	state      *state
	changed    []string // the collections with another state
}

// set gives collections a state.
func (w *firstWrite) set(rows []catalog.Collection, to State) error {
	for _, row := range rows {
		if State(row.State) == to {
			continue
		}
		if to == Later {
			if err := w.state.withoutJobs(row, false, "keep it for later"); err != nil {
				return err
			}
		}
		row.State = string(to)
		row.Version++
		if err := w.state.tx.Set(row); err != nil {
			return err
		}
		w.changed = append(w.changed, row.Slug)
	}
	return nil
}

func (c *Collections) changeFirst(ctx context.Context, change func(*firstWrite) error) error {
	var w firstWrite
	var after firstOrder
	err := c.store.WriteTx(ctx, func(q *gen.Queries) error {
		s, err := c.load(ctx, q)
		if err != nil {
			return err
		}
		w = firstWrite{state: s}
		if w.firstOrder, err = s.firstOrder(); err != nil {
			return err
		}
		if err := change(&w); err != nil {
			return err
		}
		if s, err = c.load(ctx, q); err != nil {
			return err
		}
		after, err = s.firstOrder()
		return err
	})
	if err != nil {
		return err
	}
	c.publish(w.changed...)
	if w.version() != after.version() {
		c.bus.Publish(events.SetupUpdated{})
	}
	return nil
}
