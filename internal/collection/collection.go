// Package collection has the rules for collections: what the user can set for
// each kind, which folders belong to which collection, and what is no longer
// possible once a tape has something.
//
// It has no tables. It decides in the same transaction in which the package
// catalog stores the change, so every rule holds also for two requests at the
// same time.
//
// Nothing here changes a file of the user. The package only looks whether a
// folder exists.
package collection

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/label"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/slug"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// maxName is the size of a name in bytes. A cartridge has 160 bytes for the name
// of a volume, such as "Retro Games Vol. 1".
const maxName = 120

// Collection is a set of folders that tapeshelf archives in one way.
type Collection struct {
	ID        string // the slug. It never changes
	Name      string
	LabelName string // the name on tapes, before "Vol. 1"
	Colour    label.Colour
	Kind      Kind
	State     State
	Copies    int
	// CopyPlaces are the ids of the places where copy 2 and 3 belong. An empty one, or
	// one that is not there, means that the user has not chosen it.
	CopyPlaces []string
	Settings   Settings
	Folders    []Folder
	Version    int64
	CreatedAt  time.Time
	// Statistics are from the last scan and what was written since then.
	Statistics catalog.Statistics
	// Volumes are those that a job has begun or is going to.
	Volumes []library.Volume
	// NextSnapshot is when a collection of snapshots gets the next one by itself. It is zero as
	// long as its schedule rests, such as before its first one or while a job takes one.
	NextSnapshot time.Time
}

// Unscanned says whether a folder has no size, because no scan has gone through it since somebody has
// added it. Then the Statistics lack its files, and the next scan counts them: every scan looks into the
// folders of collections, also on a cloud mount.
func (c Collection) Unscanned() bool {
	return slices.ContainsFunc(c.Folders, func(f Folder) bool { return f.Size == nil })
}

// State says whether tapeshelf archives a collection.
type State string

const (
	Active State = "active"
	// Later means that no tape is planned for the collection until somebody starts it.
	Later State = "later"
	// Stopped means that nothing more is written. What is on tape stays.
	Stopped State = "stopped"
)

// Changes are what a request sets. A nil field stays as it is, or has its default
// in a new collection.
type Changes struct {
	Name       *string
	LabelName  *string
	Colour     *label.Colour
	Kind       *Kind
	State      *State
	Copies     *int
	CopyPlaces *[]string
	Archive    *ArchiveChanges
	Snapshot   *SnapshotChanges
	Photos     *PhotoChanges
	Exporter   *ExporterChanges
}

// Collections are the collections in a store. It is safe for concurrent use.
type Collections struct {
	store   *store.Store
	bus     *events.Bus
	folders *storage.Folders

	arranging chan struct{} // has a value while the items are arranged
	wake      chan struct{} // for Run

	first  firstPlans // for FirstArchive
	due    duePlans   // for NotQueued
	chains duePlans   // for ChainsDue, by the collection and the copy
	free   unassignedMade
}

// New returns the collections of st. folders is where theirs are. Run keeps their items
// current.
func New(st *store.Store, bus *events.Bus, folders *storage.Folders) *Collections {
	return &Collections{store: st, bus: bus, folders: folders, arranging: make(chan struct{}, 1), wake: make(chan struct{}, 1)}
}

// List returns all collections, the oldest first.
func (c *Collections) List(ctx context.Context) ([]Collection, error) {
	var all []Collection
	err := c.store.ReadTx(ctx, func(q *gen.Queries) error {
		s, err := c.load(ctx, q)
		if err != nil {
			return err
		}
		for _, row := range s.rows {
			one, err := s.view(row)
			if err != nil {
				return err
			}
			all = append(all, *one)
		}
		return nil
	})
	for i := range all {
		err = errors.Join(err, c.withKinds(ctx, all[i].Folders))
	}
	return all, err
}

// Get returns the collection with a slug.
func (c *Collections) Get(ctx context.Context, id string) (result *Collection, err error) {
	err = c.store.ReadTx(ctx, func(q *gen.Queries) error {
		s, row, err := c.one(ctx, q, id)
		if err == nil {
			result, err = s.view(row)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, c.withKinds(ctx, result.Folders)
}

// Create adds a collection with its folders. Name and Kind are required.
func (c *Collections) Create(ctx context.Context, set Changes, folders []NewFolder) (result *Collection, err error) {
	switch {
	case set.Name == nil:
		return nil, fault.Invalid("name", "is required.")
	case set.Kind == nil:
		return nil, fault.Invalid("kind", "is required.")
	}
	row := catalog.Collection{Copies: 1}
	if err := apply(&row, set); err != nil {
		return nil, err
	}
	paths, err := c.find(ctx, folders)
	if err != nil {
		return nil, err
	}
	folders = slices.Clone(folders)
	for i := range folders {
		folders[i].Path = paths[i]
	}
	var others []string
	err = c.store.WriteTx(ctx, func(q *gen.Queries) error {
		s, err := c.load(ctx, q)
		if err != nil {
			return err
		}
		if row, err = s.insert(row, set.CopyPlaces, folders); err != nil {
			return err
		}
		others = s.changed
		result, err = s.view(row)
		return err
	})
	if err != nil {
		return nil, err
	}
	c.publish(append(others, row.Slug)...)
	return result, c.withKinds(ctx, result.Folders)
}

// insert adds a collection with its folders, whose paths are as the catalog has them. It
// fills in what row does not say.
func (s *state) insert(row catalog.Collection, copyPlaces *[]string, folders []NewFolder) (_ catalog.Collection, err error) {
	if err := s.nameFree(row); err != nil {
		return row, err
	}
	row.State, row.Copies = cmp.Or(row.State, string(Active)), max(row.Copies, 1)
	row.Version, row.CreatedAt = 1, time.Now()
	row.Slug = slug.Make(row.Name, "collection", func(id string) bool {
		return slices.ContainsFunc(s.rows, func(other catalog.Collection) bool { return other.Slug == id })
	})
	if row.Colour == "" {
		row.Colour = string(nextColour(s.rows))
	}
	if row.ID, err = s.tx.Add(row); err != nil {
		return row, err
	}
	s.rows = append(s.rows, row)
	if _, err := s.setCopyPlaces(row, copyPlaces); err != nil {
		return row, err
	}
	for _, folder := range folders {
		if _, err := s.add(row, folder.Path, folder.IncludeSubfolders); err != nil {
			return row, err
		}
	}
	return row, nil
}

// nextColour returns the colour of a new collection: the one that the fewest
// collections have, and of several the first one of the palette. So no colour comes
// twice as long as there is another one, and then they come in the same order again.
// A stopped collection counts too, because its tapes are still on the shelf.
func nextColour(rows []catalog.Collection) label.Colour {
	used := map[label.Colour]int{}
	for _, row := range rows {
		used[label.Colour(row.Colour)]++
	}
	return slices.MinFunc(label.Colours(), func(a, b label.Colour) int { return used[a] - used[b] })
}

// Update changes a collection. version is the one that the changes are based on.
// Changes that change nothing do not make a new version.
func (c *Collections) Update(ctx context.Context, id string, version int64, set Changes) (*Collection, error) {
	return c.change(ctx, id, set.CopyPlaces, func(row *catalog.Collection) error {
		if err := fault.CheckVersion(row.Version, version); err != nil {
			return err
		}
		return apply(row, set)
	})
}

// Stop ends the archiving of a collection. Its tapes and everything in the
// catalog stay, and so do jobs: one that writes a tape comes to its end, because
// half a tape is of no use. Update with the state Active undoes it.
func (c *Collections) Stop(ctx context.Context, id string) error {
	_, err := c.change(ctx, id, nil, func(row *catalog.Collection) error {
		row.State = string(Stopped)
		return nil
	})
	return err
}

// change stores what change does to the row of a collection, and new places for its
// copies unless they are nil.
func (c *Collections) change(ctx context.Context, id string, copyPlaces *[]string, change func(*catalog.Collection) error) (result *Collection, err error) {
	changed := false
	err = c.store.WriteTx(ctx, func(q *gen.Queries) error {
		s, before, err := c.one(ctx, q, id)
		if err != nil {
			return err
		}
		after := before
		if err := change(&after); err != nil {
			return err
		}
		if after.Name != before.Name {
			if err := s.nameFree(after); err != nil {
				return err
			}
		}
		if after.Kind != before.Kind {
			if err := s.mayChangeKind(before); err != nil {
				return err
			}
		}
		moved, err := s.setCopyPlaces(before, copyPlaces)
		if err != nil {
			return err
		}
		if changed = moved || after != before; changed {
			after.Version++
			if err := s.tx.Set(after); err != nil {
				return err
			}
			if err := s.itemsChanged(before, after); err != nil {
				return err
			}
			if after.Kind == string(Snapshot) && before.Kind != after.Kind {
				// A snapshot is the state of everything. Back in another kind, everything waits.
				if err := s.tx.DropChoices(after.ID); err != nil {
					return err
				}
				if after.Statistics, err = s.tx.Statistics(after.ID); err != nil {
					return err
				}
			}
			if err := s.forgetPhotos(before, after); err != nil {
				return err
			}
		}
		result, err = s.view(after)
		return err
	})
	if err != nil {
		return nil, err
	}
	if changed {
		c.publish(id)
		c.arrangeSoon()
	}
	return result, c.withKinds(ctx, result.Folders)
}

// setCopyPlaces stores where the copies of a collection belong, unless places is nil.
// It returns whether that has changed.
func (s *state) setCopyPlaces(row catalog.Collection, places *[]string) (bool, error) {
	if places == nil {
		return false, nil
	}
	before := s.copyPlaces[row.ID]
	after, err := library.SetCopyPlaces(s.ctx, s.q, row.ID, *places)
	s.copyPlaces[row.ID] = after
	return !slices.Equal(before, after), err
}

// itemsChanged notes that a change of the settings gives files another item.
func (s *state) itemsChanged(before, after catalog.Collection) error {
	old, err := decode(Kind(before.Kind), before.Settings)
	if err != nil {
		return err
	}
	settings, err := decode(Kind(after.Kind), after.Settings)
	if err != nil || old.Items().Depth == settings.Items().Depth {
		return err
	}
	return s.tx.ItemsChanged(after.ID)
}

// mayChangeKind refuses another kind as soon as there is a tape, because each kind
// writes its tapes in another way.
func (s *state) mayChangeKind(row catalog.Collection) error {
	if s.hasTape(row) {
		return fault.New(fault.KindImmutable, "The kind of %s cannot change any more, because it has a tape.", row.Name)
	}
	return s.withoutJobs(row, false, "change its kind")
}

// hasTape says whether a tape belongs to a collection, also one without files or
// one that is lost.
func (s *state) hasTape(row catalog.Collection) bool {
	return slices.ContainsFunc(s.volumes, func(v library.Volume) bool { return v.Collection == row.Slug && written(v) })
}

// HasTape is hasTape. Such a collection keeps its kind and cannot be deleted.
func (c Collection) HasTape() bool { return slices.ContainsFunc(c.Volumes, written) }

// written says that a volume has or had a tape, and not only a job that is going to write it.
func written(v library.Volume) bool { return v.State != library.VolumePlanned }

// Delete removes a collection of which nothing is on tape. Its folders belong to
// nobody then.
func (c *Collections) Delete(ctx context.Context, id string) error {
	err := c.store.WriteTx(ctx, func(q *gen.Queries) error {
		s, row, err := c.one(ctx, q, id)
		if err != nil {
			return err
		}
		if s.hasTape(row) {
			return fault.New(fault.Conflict, "%s cannot be deleted, because it has a tape. Stop it instead.", row.Name)
		}
		if err := s.withoutJobs(row, false, "delete it"); err != nil {
			return err
		}
		return s.tx.Delete(row.ID)
	})
	if err == nil {
		c.publish(id)
	}
	return err
}

// publish says that collections have changed.
func (c *Collections) publish(slugs ...string) {
	for _, slug := range slugs {
		c.bus.Publish(events.CollectionUpdated{Collection: slug})
	}
}

// state is everything that the rules depend on, as it is in one transaction.
type state struct {
	Layout
	ctx     context.Context
	q       *gen.Queries
	tx      catalog.Tx
	storage string // the storage folder
	rows    []catalog.Collection
	volumes []library.Volume
	changed []string // slugs of other collections that lost files
	// copyPlaces are those of each collection, by its number in the catalog.
	copyPlaces map[int64][]string
	snapshots  *snapshots // once somebody has asked for it
}

func (c *Collections) load(ctx context.Context, q *gen.Queries) (*state, error) {
	s := &state{ctx: ctx, q: q, tx: catalog.In(ctx, q), storage: c.folders.Root}
	var errs [4]error
	s.rows, errs[0] = s.tx.Collections()
	s.Layout, errs[1] = layoutIn(s.tx)
	s.volumes, errs[2] = library.Volumes(ctx, q)
	s.copyPlaces, errs[3] = library.CopyPlaces(ctx, q)
	return s, errors.Join(errs[:]...)
}

func (c *Collections) one(ctx context.Context, q *gen.Queries, id string) (*state, catalog.Collection, error) {
	s, err := c.load(ctx, q)
	if err != nil {
		return nil, catalog.Collection{}, err
	}
	for _, row := range s.rows {
		if row.Slug == id {
			return s, row, nil
		}
	}
	return nil, catalog.Collection{}, fault.New(fault.NotFound, "There is no collection %s.", id)
}

// withoutJobs refuses what cannot be done while a job of the collection has not
// ended. With onlyStarted, a job that waits for its first run does not matter. The next
// snapshot never does: its job leaves the queue when the collection has no schedule any more.
func (s *state) withoutJobs(row catalog.Collection, onlyStarted bool, purpose string) error {
	jobs, err := job.OfCollection(s.ctx, s.q, row.Slug)
	if err != nil {
		return err
	}
	for _, j := range jobs {
		if j.Started || !onlyStarted && j.Scheduled == nil {
			refused := fault.New(fault.Conflict, "Job #%d for %s has not ended. Wait for it or cancel it, then %s.", j.ID, row.Name, purpose)
			refused.Details = map[string]any{"job": j.ID}
			return refused
		}
	}
	return nil
}

func (s *state) view(row catalog.Collection) (*Collection, error) {
	settings, err := decode(Kind(row.Kind), row.Settings)
	if err != nil {
		return nil, err
	}
	result := &Collection{
		ID: row.Slug, Name: row.Name, LabelName: row.LabelName, Colour: label.Colour(row.Colour), Kind: Kind(row.Kind), State: State(row.State), Copies: row.Copies,
		CopyPlaces: s.copyPlaces[row.ID], Settings: settings, Version: row.Version, CreatedAt: row.CreatedAt, Statistics: row.Statistics,
	}
	for _, source := range s.sources {
		if source.Collection != row.ID {
			continue
		}
		folder, err := s.folder(source)
		if err != nil {
			return nil, err
		}
		result.Folders = append(result.Folders, folder)
	}
	for _, v := range s.volumes {
		if v.Collection == row.Slug {
			result.Volumes = append(result.Volumes, v)
		}
	}
	result.NextSnapshot, err = s.nextSnapshot(row, time.Now())
	return result, err
}

// apply puts changes into a row and checks them.
func apply(row *catalog.Collection, set Changes) error {
	if set.Name != nil {
		name, err := checkName("name", *set.Name)
		if err != nil {
			return err
		}
		row.Name = name
	}
	if set.LabelName != nil {
		name, err := checkName("label_name", *set.LabelName)
		if err != nil {
			return err
		}
		row.LabelName = name
	}
	if row.LabelName == "" {
		row.LabelName = row.Name
	}
	if set.Colour != nil {
		if all := label.Colours(); !slices.Contains(all, *set.Colour) {
			list := strings.ReplaceAll(strings.Trim(fmt.Sprint(all), "[]"), " ", ", ")
			return fault.Invalid("color", "must be one of "+list+".")
		}
		row.Colour = string(*set.Colour)
	}
	if set.State != nil {
		if !slices.Contains([]State{Active, Later, Stopped}, *set.State) {
			return fault.Invalid("state", "must be active, later or stopped.")
		}
		row.State = string(*set.State)
	}
	if set.Copies != nil {
		if *set.Copies < 1 || *set.Copies > 3 {
			return fault.Invalid("copies", "must be 1, 2 or 3.")
		}
		row.Copies = *set.Copies
	}
	if set.Kind != nil {
		if !slices.Contains(kinds, *set.Kind) {
			return fault.Invalid("kind", "must be archive, snapshot or photos.")
		}
		row.Kind = string(*set.Kind)
	}
	settings, err := decode(Kind(row.Kind), row.Settings)
	if err != nil {
		return err
	}
	if err := settings.apply(Kind(row.Kind), set); err != nil {
		return err
	}
	row.Settings = settings.encode()
	return nil
}

func checkName(field, name string) (string, error) {
	if name = strings.TrimSpace(name); name == "" {
		return "", fault.Invalid(field, "is required.")
	}
	if len(name) > maxName || !utf8.ValidString(name) ||
		strings.ContainsFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return "", fault.Invalid(field, "must be one line with 1 to 120 bytes. A letter such as ę has 2.")
	}
	return name, nil
}

// unseen says whether the catalog came back from the tapes, and no scan has found the files of
// some folder of a collection since.
func (s *state) unseen(row catalog.Collection) bool {
	return slices.ContainsFunc(s.sources, func(source catalog.Source) bool { return source.Collection == row.ID && source.Unseen })
}
