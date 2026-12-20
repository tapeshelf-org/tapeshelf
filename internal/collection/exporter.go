package collection

import (
	"context"
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// Described is what the package describing needs to know about a collection.
type Described struct {
	Row  int64 // its number in the catalog
	ID   string
	Name string
	Kind Kind
	// Exporter is nil if the collection has none.
	Exporter *ExporterSettings
	// Folders are the paths of its folders, below the storage folder.
	Folders []string
}

// Described returns a collection for whoever asks its exporter.
func (c *Collections) Described(ctx context.Context, id string) (d Described, err error) {
	err = c.store.ReadTx(ctx, func(q *gen.Queries) error {
		s, row, err := c.one(ctx, q, id)
		if err != nil {
			return err
		}
		d, err = s.described(row)
		return err
	})
	return d, err
}

// AllDescribed returns all collections for the same purpose.
func (c *Collections) AllDescribed(ctx context.Context) (all []Described, err error) {
	err = c.store.ReadTx(ctx, func(q *gen.Queries) error {
		all = nil
		s, err := c.load(ctx, q)
		if err != nil {
			return err
		}
		for _, row := range s.rows {
			d, err := s.described(row)
			if err != nil {
				return err
			}
			all = append(all, d)
		}
		return nil
	})
	return all, err
}

func (s *state) described(row catalog.Collection) (Described, error) {
	settings, err := decode(Kind(row.Kind), row.Settings)
	d := Described{Row: row.ID, ID: row.Slug, Name: row.Name, Kind: Kind(row.Kind), Exporter: settings.Exporter}
	for _, source := range s.sources {
		if source.Collection == row.ID {
			d.Folders = append(d.Folders, source.Path)
		}
	}
	return d, err
}

// ExporterIn returns the exporter of a collection as it is in a transaction, or nil if there
// is none, also because the collection is gone.
func ExporterIn(tx catalog.Tx, row int64) (*ExporterSettings, error) {
	rows, err := tx.Collections()
	i := slices.IndexFunc(rows, func(r catalog.Collection) bool { return r.ID == row })
	if err != nil || i < 0 {
		return nil, err
	}
	settings, err := decode(Kind(rows[i].Kind), rows[i].Settings)
	return settings.Exporter, err
}

// QueuedWrites returns the write jobs of a collection that have not begun. Their steps depend on
// whether it has an exporter.
func (c *Collections) QueuedWrites(ctx context.Context, id string) (jobs []int64, err error) {
	err = c.store.ReadTx(ctx, func(q *gen.Queries) error {
		jobs = nil
		all, err := job.OfCollection(ctx, q, id)
		for _, j := range all {
			if j.Kind == WriteJob && !j.Started {
				jobs = append(jobs, j.ID)
			}
		}
		return err
	})
	return jobs, err
}
