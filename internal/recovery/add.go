package recovery

import (
	"context"
	"slices"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/filemeta"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/label"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/ontape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/pack"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/slug"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// linesAtOnce is about how many lines of a manifest go into one transaction.
const linesAtOnce = 1000

// add brings a catalog up to date with what a tape says about itself: the tape, if the catalog
// does not have it, and every file on it. What is there already stays, so add can be
// interrupted at any moment and called again. The error is library.ErrNotOurs, before anything
// has changed, if the tape does not fit to the catalog.
func add(ctx context.Context, st *store.Store, tapes *library.Library, c *collected) error {
	folder, err := ontape.Kept(ctx, c.dir)
	if err != nil {
		return err
	}
	var t library.Tape
	var row int64
	err = st.WriteTx(ctx, func(q *gen.Queries) error {
		if row, err = collectionOf(ctx, q, c); err != nil {
			return err
		}
		tx, err := tapes.In(ctx, q)
		if err != nil {
			return err
		}
		t, err = tx.Describe(described(c))
		return err
	})
	if err != nil {
		return err
	}
	if t.Condition == library.OK {
		files := catalog.New(st)
		var batch []catalog.Described
		flush := func() error {
			err := files.RecordDescribed(ctx, t.Row, row, batch)
			batch = batch[:0]
			return err
		}
		packs := packer{}
		err = folder.Manifest(ctx, func(l ontape.Line) error {
			if l.Kind == ontape.Unknown {
				return nil
			}
			if whole := packs.next(l); len(whole) > 0 {
				batch = append(batch, whole...)
			}
			if len(batch) < linesAtOnce {
				return nil
			}
			return flush()
		})
		if err != nil {
			return err
		}
		batch = append(batch, packs.rest()...)
		if err := flush(); err != nil {
			return err
		}
	}
	// Only now the tape is closed, so if this was interrupted, nothing says that it is done.
	err = tapes.Change(ctx, func(tx *library.Tx) error {
		d := described(c)
		d.Full = d.Full || c.Partly // nothing may follow what the catalog does not know
		return tx.CloseDescribed(d)
	})
	if err != nil {
		return err
	}
	return st.WriteTx(ctx, func(q *gen.Queries) error {
		if c.Partly {
			return q.SetRecoveryTape(ctx, gen.SetRecoveryTapeParams{VolumeUuid: t.UUID, State: string(Damaged), Since: c.Info.WrittenAt.Unix()})
		}
		return q.DeleteRecoveryTape(ctx, t.UUID)
	})
}

// packer keeps the lines of a pack together, because the catalog records it as one.
type packer struct {
	lines []catalog.Described
	name  string
}

// next takes a line, and returns the lines before it if they are complete.
func (p *packer) next(l ontape.Line) (complete []catalog.Described) {
	if l.Name != p.name || l.Kind != ontape.Packed && l.Kind != ontape.Same {
		complete = p.rest()
	}
	p.name, p.lines = l.Name, append(p.lines, lineOf(l))
	return complete
}

func (p *packer) rest() []catalog.Described {
	lines := p.lines
	p.lines = nil
	var size int64
	for _, l := range lines {
		size = max(size, pack.SizeAfter(l.Offset, l.Size))
	}
	for i := range lines {
		if lines[i].Pack {
			lines[i].PackSize = size
		}
	}
	return lines
}

func lineOf(l ontape.Line) catalog.Described {
	d := catalog.Described{
		WrittenContent: catalog.WrittenContent{Size: l.Size, ModTime: l.Modified, SHA256: catalog.SHA256(l.SHA256)},
		Path:           l.Path, Item: l.Item, Seen: catalog.Seen{Owner: l.Owner}, Outdated: l.Outdated,
	}
	if len(l.Attributes.List) > 0 {
		d.Attributes = new(filemeta.Attributes)
		*d.Attributes = l.Attributes
	}
	if l.Kind == ontape.Same {
		d.Duplicate = true
		return d
	}
	d.Partition, d.Block, d.Length, d.WrittenAt, d.VerifiedAt = l.Partition, l.Block, l.Length, l.WrittenAt, l.VerifiedAt
	switch l.Kind {
	case ontape.Packed:
		d.Pack, d.Offset = true, l.Offset
	case ontape.Part:
		d.PartOffset = l.PartOffset
		if l.PartSHA256 != (ontape.Hash{}) {
			d.PartSHA256 = new(catalog.SHA256)
			*d.PartSHA256 = catalog.SHA256(l.PartSHA256)
		}
	}
	return d
}

// collectionOf returns the row of the collection of a tape, and adds it if the catalog does
// not have it. The tape says its name and its kind, and everything else is as in a new one.
// It has no folder, so nothing new goes into it before the user adds one.
func collectionOf(ctx context.Context, q *gen.Queries, c *collected) (int64, error) {
	want := c.Info.Collection
	tx := catalog.In(ctx, q)
	all, err := tx.Collections()
	if err != nil {
		return 0, err
	}
	for _, one := range all {
		if one.Slug == want.ID {
			if one.Kind != want.Kind {
				return 0, errNotOurs
			}
			return one.ID, nil
		}
	}
	if !slices.Contains([]string{"archive", "snapshot", "photos"}, want.Kind) || slug.Make(want.ID, "", func(string) bool { return false }) != want.ID || !printable(want.Name) {
		return 0, errNotOurs
	}
	colours := label.Colours()
	return tx.Add(catalog.Collection{
		Slug: want.ID, Name: want.Name, Kind: want.Kind, LabelName: want.Name, Copies: max(1, c.Info.Copy),
		Colour: string(colours[len(all)%len(colours)]), CreatedAt: time.Now(),
	})
}

func printable(name string) bool {
	return name != "" && len(name) <= 200 && utf8.ValidString(name) && !slices.ContainsFunc([]rune(name), func(r rune) bool { return !unicode.IsPrint(r) })
}
