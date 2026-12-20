package collection

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/plan"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// This file decides for which collections a write job is added without anybody asking for
// it, and says about the others what they wait for. "When something starts by itself" in
// docs/product.md has the rules. The package archiving adds the jobs, and the pages show
// the rest, so both follow the same rules.

// NotQueued is a collection with something that no tape has and no job is going to write.
type NotQueued struct {
	Collection string // slug
	Name       string
	Reason     WhyNot
	Waiting    int64 // bytes that wait. 0 if everything is kept for later
	// Missing is how much more has to wait before it is written by itself, or 0.
	Missing int64
	// Later is what of it is kept for later.
	Later catalog.ItemAmount
	// Job is the one that has ended, for NotCancelled, NotFailed, NotWritten and NotReached.
	// It can be gone.
	Job int64

	// Snapshot means that the job takes the first snapshot of the collection. Only ToQueue
	// returns these.
	Snapshot bool

	version int64
	newTape bool // the job is going to need a blank one
}

// WhyNot says why tapeshelf does not add a job by itself.
type WhyNot string

const (
	// NotYet means that nothing is in the way, so the job is there in a moment.
	NotYet       WhyNot = "soon"
	NotStopped   WhyNot = "stopped"    // the collection
	NotLater     WhyNot = "later"      // the collection, or everything in it that no tape has
	NotEnough    WhyNot = "too_little" // waits; see NotQueued.Missing
	NotCancelled WhyNot = "cancelled"  // the last job. The user did not want it
	NotFailed    WhyNot = "failed"     // the last job
	NotWritten   WhyNot = "nothing_written"
	// NotReached means that the user has finished the last job without the files that it could
	// not reach. They are added later by hand, or with whatever comes new.
	NotReached WhyNot = "unreachable"
	// NotBegun means that the setup has not ended, or that the library has no tape yet. The
	// first job is for the user to start, after a look at the plan.
	NotBegun WhyNot = "first_tape"
	// NotSettled means that a scan runs, or that the last one did not get to its end. Only
	// then it is known which files have only moved.
	NotSettled WhyNot = "scan"
	// NotSeen means that the catalog came back from the tapes, and that no scan has found the
	// files of a folder since. So what seems to wait may not be there.
	NotSeen      WhyNot = "not_seen"
	NotBlank     WhyNot = "blank_tape" // there is none that is not promised to another job
	NotDrivable  WhyNot = "no_drive"   // writes a tape for it
	NotTapeSized WhyNot = "too_large"  // for a tape
	// NotMoved means that the collection moves to new tapes, or has, and that these have not taken the
	// place of the old ones yet. What is added to an old tape meanwhile would not be on the new one.
	NotMoved WhyNot = "moving"
)

// WhyNots has all of them.
var WhyNots = []WhyNot{
	NotYet, NotStopped, NotLater, NotEnough, NotCancelled, NotFailed, NotWritten, NotReached, NotBegun, NotSettled, NotSeen, NotBlank, NotDrivable, NotTapeSized, NotMoved,
}

// CanForce says whether a job can be started by hand all the same.
func (n NotQueued) CanForce() bool {
	switch n.Reason {
	case NotYet, NotStopped, NotDrivable, NotTapeSized, NotMoved:
		return false
	}
	return n.Waiting > 0
}

// NotQueued returns what is not going on tape by itself at this moment, and why. Those that
// are NotYet come first, in the order in which their jobs have to be added: the first
// archive follows its plan. Then come the others in the same order.
//
// Collections of snapshots are not among them. They have a schedule, and not a threshold; see
// snapshot_schedule.go.
//
// It is quick also with millions of files: most answers come from the sums of the catalog.
// Only a collection that has enough is planned, and the answer is kept until something
// changes on which it depends.
func (c *Collections) NotQueued(ctx context.Context, tapes Tapes) ([]NotQueued, error) {
	all, err := c.Due(ctx, tapes)
	return slices.DeleteFunc(all, func(n NotQueued) bool { return n.Snapshot }), err
}

// ToQueue returns what has to get a job now, in this order: those of NotQueued that are NotYet,
// and the collections that have not got their first snapshot yet. That one has no date, so it
// follows the plan for the first archive like everything else.
func (c *Collections) ToQueue(ctx context.Context, tapes Tapes) ([]NotQueued, error) {
	all, err := c.Due(ctx, tapes)
	return slices.DeleteFunc(all, func(n NotQueued) bool { return n.Reason != NotYet }), err
}

// Due returns all collections that a job could write and none does, with those that wait for
// their first snapshot.
func (c *Collections) Due(ctx context.Context, tapes Tapes) ([]NotQueued, error) {
	type found struct {
		NotQueued
		row   catalog.Collection
		rules ItemRules
		in    plan.Input
		open  map[int64]int
		key   string
	}
	var all []found
	var free *int
	err := c.store.ReadTx(ctx, func(q *gen.Queries) error {
		s, err := c.load(ctx, q)
		if err != nil {
			return err
		}
		l, err := s.looking(tapes)
		if err != nil {
			return err
		}
		free = l.blank
		for _, row := range l.order {
			n, err := l.why(row)
			if err != nil {
				return err
			}
			if n == nil {
				continue
			}
			f := found{NotQueued: *n, row: row}
			if n.Reason == NotYet {
				settings, err := decode(Kind(row.Kind), row.Settings)
				if err != nil {
					return err
				}
				f.rules = settings.Items()
				if f.in, f.open, err = s.planInput(row, tapes); err != nil {
					return err
				}
				f.key = dueKey(row, l.scan, f.in)
			}
			all = append(all, f)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	var first, rest []NotQueued
	for _, f := range all {
		if f.Reason == NotYet {
			switch {
			case len(f.in.Open) == 0 && f.in.Capacity == 0:
				f.Reason = NotDrivable
			case len(f.in.Open) == 0 && free != nil && *free < 1:
				f.Reason = NotBlank
			default:
				p, err := c.due.plan(f.row.ID, f.key, func() (duePlan, error) {
					if f.Snapshot {
						// All of it goes on one tape, also if an older job has begun one.
						all := f.row.Statistics
						f.in.Items, f.in.Rules = []plan.Item{f.rules.asOne(catalog.Amount{Files: all.Files, Bytes: all.Bytes})}, plan.Rules{FillGaps: true}
						return toDue(plan.Make(f.in)), nil
					}
					if err := c.itemsToPlan(ctx, f.row.ID, f.rules, f.open, nil, &f.in); err != nil {
						return duePlan{}, err
					}
					return toDue(plan.Make(f.in)), nil
				})
				if err != nil {
					return nil, err
				}
				f.Reason, f.Missing, f.newTape = p.reason, p.missing, p.newTape
				if f.Reason == NotYet && f.newTape && free != nil && *free < 1 {
					f.Reason = NotBlank
				}
			}
		}
		if f.Reason != NotYet {
			rest = append(rest, f.NotQueued)
			continue
		}
		if f.newTape && free != nil {
			free = new(*free - 1) // the job is going to reserve it
		}
		first = append(first, f.NotQueued)
	}
	return append(first, rest...), nil
}

// StillDue returns what a transaction that adds the job for n asks first: whether n is still
// NotYet. Between NotQueued and this, somebody may have cancelled a job, kept the collection
// for later or used the last blank tape.
func (c *Collections) StillDue(n NotQueued, tapes Tapes) func(context.Context, *gen.Queries) error {
	return func(ctx context.Context, q *gen.Queries) error {
		s, row, err := c.one(ctx, q, n.Collection)
		if err != nil {
			return err
		}
		l, err := s.looking(tapes)
		if err != nil {
			return err
		}
		now, err := l.why(row)
		switch {
		case err != nil:
			return err
		case now == nil || now.Reason != NotYet || row.Version != n.version || n.newTape && l.blank != nil && *l.blank < 1:
			return fault.New(fault.Conflict, "%s has changed in the meantime.", row.Name)
		}
		return nil
	}
}

// looking is what the reasons depend on besides the collections, in one transaction.
type looking struct {
	*state
	order []catalog.Collection
	holds map[int64]catalog.Hold
	// blank is how many blank tapes are not promised to a job, or nil if nobody has counted
	// them.
	blank *int
	// scan is the number of the last scan, and settled says that it has come to its end.
	scan    int64
	settled bool
	// scanning means that it has not ended, or that the process was stopped meanwhile.
	scanning bool
	tapes    Tapes
	mayBegin bool // see state.begun
	// standby are the new tapes of collections that have moved; see NotMoved.
	standby map[string][]string
}

func (s *state) looking(tapes Tapes) (*looking, error) {
	l := &looking{state: s, settled: true, tapes: tapes}
	first, err := s.firstOrder()
	if err != nil {
		return nil, err
	}
	l.order = first.order
	for _, row := range s.rows { // the oldest first
		if !slices.ContainsFunc(first.order, func(other catalog.Collection) bool { return other.ID == row.ID }) {
			l.order = append(l.order, row)
		}
	}
	if l.holds, err = s.tx.Holds(); err != nil {
		return nil, err
	}
	if l.mayBegin, err = s.begun(); err != nil {
		return nil, err
	}
	if l.standby, err = library.OnStandby(s.ctx, s.q); err != nil {
		return nil, err
	}
	blank, err := library.BlankTapes(s.ctx, s.q)
	if err != nil {
		return nil, err
	}
	if blank.Count != nil {
		// One in a drive is there, whatever somebody has counted.
		l.blank = new(max(*blank.Count, tapes.Blank) - blank.Promised)
	}
	last, err := s.tx.LastScan()
	if err != nil || last == nil {
		return l, err
	}
	l.scan, l.settled, l.scanning = last.ID, settled(last), last.FinishedAt == nil
	return l, nil
}

// settled says whether a scan has looked at everything that it could, and then found out
// what has moved. The words are those of scan.Result.
func settled(s *catalog.ScanRecord) bool {
	if s.FinishedAt == nil {
		return false
	}
	var report struct{ Result string }
	if s.Result == "" || json.Unmarshal([]byte(s.Result), &report) != nil {
		return true
	}
	return report.Result == "complete" || report.Result == "incomplete"
}

// why returns nil if nothing of a collection has to go on tape, or if a job is going to
// write it. NotYet means that only the plan can still find a reason.
func (l *looking) why(row catalog.Collection) (*NotQueued, error) {
	s := row.Statistics
	if Kind(row.Kind) == Snapshot {
		return l.firstSnapshot(row)
	}
	if s.WaitingItems+s.LaterItems == 0 {
		return nil, nil
	}
	jobs, err := job.OfCollection(l.ctx, l.q, row.Slug)
	if err != nil {
		return nil, err
	}
	if slices.ContainsFunc(jobs, func(j job.Unfinished) bool { return j.Kind == WriteJob }) {
		return nil, nil
	}
	settings, err := decode(Kind(row.Kind), row.Settings)
	if err != nil {
		return nil, err
	}
	n := &NotQueued{
		Collection: row.Slug, Name: row.Name, Waiting: s.WaitingBytes, version: row.Version,
		Later: catalog.ItemAmount{Items: s.LaterItems, Bytes: s.LaterBytes},
	}
	start := cmp.Or(settings.Archive, defaults(Archive).Archive).StartVolumeAt
	if startsNow(row, l.tapes) {
		start = 0
	}
	hold, held := l.holds[row.ID]
	switch {
	case State(row.State) == Stopped:
		n.Reason = NotStopped
	case State(row.State) == Later || s.WaitingItems == 0:
		n.Reason = NotLater
	case len(l.standby[row.Slug]) > 0 || slices.ContainsFunc(jobs, func(j job.Unfinished) bool { return j.Kind == MoveJob }):
		n.Reason = NotMoved
	case s.WaitingBytes < start:
		n.Reason, n.Missing = NotEnough, start-s.WaitingBytes
	// What waited then, waits again for somebody. Only as much again as begins a volume is
	// something new.
	case held && hold.Waiting >= start && s.WaitingBytes < hold.Waiting+max(start, 1):
		n.Job, n.Missing = hold.Job, hold.Waiting+max(start, 1)-s.WaitingBytes
		n.Reason = map[catalog.HoldReason]WhyNot{
			catalog.HoldCancelled: NotCancelled, catalog.HoldFailed: NotFailed, catalog.HoldNothingWritten: NotWritten,
			catalog.HoldUnreachable: NotReached,
		}[hold.Reason]
	case !l.mayBegin:
		n.Reason = NotBegun
	case !l.settled:
		n.Reason = NotSettled
	case l.unseen(row):
		n.Reason = NotSeen
	default:
		n.Reason = NotYet
	}
	return n, nil
}

// firstSnapshot is why for a collection of snapshots, which only asks for its first one. A turn
// that has passed without a snapshot counts, so that a job that was cancelled does not come back.
func (l *looking) firstSnapshot(row catalog.Collection) (*NotQueued, error) {
	if !takesSnapshots(row) {
		return nil, nil
	}
	all, err := l.snapshotting(time.Now())
	if err != nil {
		return nil, err
	}
	if _, had := all.turns[row.ID]; had {
		return nil, nil
	}
	jobs, err := job.OfCollection(l.ctx, l.q, row.Slug)
	if err != nil || slices.ContainsFunc(jobs, func(j job.Unfinished) bool { return j.Kind == SnapshotJob }) {
		return nil, err
	}
	n := &NotQueued{Collection: row.Slug, Name: row.Name, Waiting: row.Statistics.WaitingBytes, Reason: NotYet, Snapshot: true, version: row.Version}
	switch {
	case !l.mayBegin:
		n.Reason = NotBegun
	case !l.settled:
		n.Reason = NotSettled
	case l.unseen(row):
		n.Reason = NotSeen
	}
	return n, nil
}

// duePlan is what a plan says about a collection that has enough by its sums.
type duePlan struct {
	reason   WhyNot
	missing  int64
	newTape  bool // the next job needs a blank one
	newTapes int  // that all volumes together need that start now; see TapesForWaiting
	volume   int  // only for ChainsDue: the one that gets the snapshot
}

func toDue(p plan.Plan) duePlan {
	d := duePlan{reason: NotYet, missing: p.Missing}
	d.newTapes, _ = p.NewTapes()
	i := slices.IndexFunc(p.Volumes, func(v plan.Volume) bool { return v.Starts && v.Used() })
	switch {
	case i >= 0:
		d.newTape = p.Volumes[i].New
	case p.Reason == plan.TooLittle:
		// Something is too large for a tape, and the rest is not enough.
		d.reason = NotEnough
	case p.Reason == plan.NoDrive:
		d.reason = NotDrivable
	default:
		d.reason = NotTapeSized
	}
	return d
}

// dueKey has everything on which the plan of a collection depends, except its items. Whatever
// changes these changes the numbers of the collection, its version or the last scan.
func dueKey(row catalog.Collection, scan int64, in plan.Input) string {
	in.CatalogFiles /= filesStep
	in.SummaryBytes /= summariesStep
	in.SummaryPictures /= summariesStep
	return fmt.Sprint(dueRules(row, in), row, scan, in)
}

// dueRules is the part of the key that no scan and no job changes while it runs.
func dueRules(row catalog.Collection, in plan.Input) string {
	leaving := 0
	for _, o := range in.Open {
		if o.Leaving {
			leaving++
		}
	}
	return fmt.Sprint(row.ID, row.Version, in.Capacity, len(in.Open), leaving, in.Force, ":")
}

// duePlans has the last plan for each collection, by its number in the catalog.
type duePlans struct {
	mu   sync.Mutex
	made map[int64]madeDue
}

type madeDue struct {
	key string
	planned
	duePlan
}

// planned says when a plan was made, and how long that took.
type planned struct {
	at   time.Time
	took time.Duration
}

// recent reports whether a plan is still good enough during a scan. Until that ends, the
// numbers change all the time, and nobody knows what has only moved. So a page that asks
// every second must not plan a million items each time. When the scan has ended, the plan is
// made again, and the pages ask again. A plan of a few items takes no time, so it is always
// the current one.
func (p planned) recent() bool {
	return p.took > 200*time.Millisecond && time.Since(p.at) < 50*p.took
}

// plan returns the plan of a collection, which work makes if the key is another one than
// the last time. Several pages ask at once, so the first one makes it and the others wait.
func (d *duePlans) plan(collection int64, key string, work func() (duePlan, error)) (duePlan, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if made, ok := d.made[collection]; ok && made.key == key {
		return made.duePlan, nil
	}
	began := time.Now()
	p, err := work()
	if err != nil {
		return duePlan{}, err
	}
	if d.made == nil {
		d.made = map[int64]madeDue{}
	}
	d.made[collection] = madeDue{key, planned{time.Now(), time.Since(began)}, p}
	return p, nil
}

// recent returns the key of the last plan of a collection if that is recent and was made by the
// same rules, or else "".
func (d *duePlans) recent(collection int64, rules string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if made := d.made[collection]; made.recent() && strings.HasPrefix(made.key, rules) {
		return made.key
	}
	return ""
}

// Started is for the transaction that adds a job for a collection, or that brings one up to
// date. A collection that was kept for later has started with it, so what is new in it is
// written by itself from then on. The error says why nothing of it can be written.
func (c *Collections) Started(ctx context.Context, q *gen.Queries, id string) (committed func(), err error) {
	s, row, err := c.writable(ctx, q, id)
	if err != nil || State(row.State) == Active {
		return nil, err
	}
	row.State = string(Active)
	row.Version++
	return func() { c.publish(id) }, s.tx.Set(row)
}

// Writable returns an error unless the collection exists, is not stopped and does not move to new
// tapes.
func (c *Collections) Writable(ctx context.Context, q *gen.Queries, id string) error {
	_, _, err := c.writable(ctx, q, id)
	return err
}

func (c *Collections) writable(ctx context.Context, q *gen.Queries, id string) (*state, catalog.Collection, error) {
	s, row, err := c.one(ctx, q, id)
	switch {
	case notFound(err):
		err = fault.New(fault.Conflict, "The collection %s was deleted in the meantime.", id)
	case err == nil && State(row.State) == Stopped:
		err = fault.New(fault.Conflict, "%s is stopped, so nothing more of it is written.", row.Name)
	case err == nil:
		err = moving(ctx, q, row)
	}
	return s, row, err
}

// moving refuses to write to a collection that moves to new tapes; see NotMoved.
func moving(ctx context.Context, q *gen.Queries, row catalog.Collection) error {
	jobs, err := job.OfCollection(ctx, q, row.Slug)
	if err != nil {
		return err
	}
	for _, j := range jobs {
		if j.Kind == MoveJob {
			return fault.New(fault.Conflict, "Job %d moves %s to new tapes. Until these have taken the place of the old ones, nothing more of it is written.", j.ID, row.Name)
		}
	}
	standby, err := library.OnStandby(ctx, q)
	if err != nil || len(standby[row.Slug]) == 0 {
		return err
	}
	return fault.New(fault.Conflict, "%s has moved to new tapes, and %s has not taken the place of the old ones yet. Until then, nothing more of it is written.", row.Name, standby[row.Slug][0])
}

func notFound(err error) bool {
	f, ok := errors.AsType[*fault.Error](err)
	return ok && f.Code == fault.NotFound
}

// Ended is for the transaction in which a write job ends. left says why nothing starts by
// itself after a job that is done until something has changed, or is "".
func (c *Collections) Ended(ctx context.Context, q *gen.Queries, id string, ended int64, state job.State, left catalog.HoldReason) error {
	_, row, err := c.one(ctx, q, id)
	if notFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	tx := catalog.In(ctx, q)
	hold := catalog.Hold{Collection: row.ID, Job: ended, Reason: left, Waiting: row.Statistics.WaitingBytes}
	switch {
	case state == job.Cancelled:
		hold.Reason = catalog.HoldCancelled
	case state == job.Failed:
		hold.Reason = catalog.HoldFailed
	case left == "":
		return tx.DropHold(row.ID)
	}
	return tx.SetHold(hold)
}
