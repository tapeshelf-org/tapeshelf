package ontape

import (
	"context"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/filemeta"
	"github.com/tapeshelf-org/tapeshelf/internal/pack"
)

// Described gives the lines of the manifest to do as catalog.Tx.RecordDescribed takes them, some at a
// time and the files of a pack always together. ends says where each pack or single file ends in lines.
// If the manifest is damaged, what comes before that was given to do already. Lines about files that the
// catalog did not know are left out.
func (f *Folder) Described(ctx context.Context, atOnce int, do func(lines []catalog.Described, ends []int) error) error {
	var batch []catalog.Described
	var ends []int
	add := func(whole []catalog.Described) {
		if len(whole) > 0 {
			batch = append(batch, whole...)
			ends = append(ends, len(batch))
		}
	}
	flush := func() error {
		err := do(batch, ends)
		batch, ends = nil, nil
		return err
	}
	packs := packLines{}
	err := f.Manifest(ctx, func(l Line) error {
		if l.Kind == Unknown {
			return nil
		}
		if add(packs.next(l)); len(batch) < atOnce {
			return nil
		}
		return flush()
	})
	if err != nil {
		return err
	}
	add(packs.rest())
	return flush()
}

// packLines keeps the lines of a pack together, because the catalog records it as one.
type packLines struct {
	lines []catalog.Described
	name  string
}

// next takes a line, and returns the lines before it if they are complete.
func (p *packLines) next(l Line) (complete []catalog.Described) {
	if l.Name != p.name || l.Kind != Packed && l.Kind != Same {
		complete = p.rest()
	}
	p.name, p.lines = l.Name, append(p.lines, describedOf(l))
	return complete
}

func (p *packLines) rest() []catalog.Described {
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

func describedOf(l Line) catalog.Described {
	d := catalog.Described{
		WrittenContent: catalog.WrittenContent{Size: l.Size, ModTime: l.Modified, SHA256: catalog.SHA256(l.SHA256)},
		Path:           l.Path, Item: l.Item, Seen: catalog.Seen{Owner: l.Owner}, Outdated: l.Outdated,
	}
	if len(l.Attributes.List) > 0 {
		d.Attributes = new(filemeta.Attributes)
		*d.Attributes = l.Attributes
	}
	if l.Kind == Same {
		d.Duplicate = true
		return d
	}
	d.Partition, d.Block, d.Length, d.WrittenAt, d.VerifiedAt = l.Partition, l.Block, l.Length, l.WrittenAt, l.VerifiedAt
	switch l.Kind {
	case Packed:
		d.Pack, d.Offset = true, l.Offset
	case Part:
		d.PartOffset = l.PartOffset
		if l.PartSHA256 != (Hash{}) {
			d.PartSHA256 = new(catalog.SHA256)
			*d.PartSHA256 = catalog.SHA256(l.PartSHA256)
		}
	}
	return d
}
