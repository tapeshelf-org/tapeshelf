package ontape

import (
	"context"
	"errors"
	"maps"
	"slices"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/filemeta"
	"github.com/tapeshelf-org/tapeshelf/internal/pack"
)

// Described gives the lines of the manifest to do as catalog.Tx.RecordDescribed takes them, some at a
// time and the files of a pack always together. ends says where each pack or single file ends in lines.
// If the manifest is damaged, what comes before that was given to do already. Lines about files that the
// catalog did not know are left out.
func (f *Folder) Described(ctx context.Context, atOnce int, do func(lines []catalog.Described, ends []int) error) error {
	several, err := f.several(ctx)
	if err != nil {
		return err
	}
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
	packs := packLines{several: several}
	err = f.Manifest(ctx, func(l Line) error {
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

// versionOn is a version of a file on a tape.
type versionOn struct {
	number int64
	hash   Hash
}

// several returns the versions of each file of which the tape has more than one. They can be anywhere in the
// manifest, so it is read once more for them. If it is damaged, the result is what comes before that.
func (f *Folder) several(ctx context.Context) (map[string][]versionOn, error) {
	all := map[string][]versionOn{}
	err := f.Manifest(ctx, func(l Line) error {
		if l.Kind == Unknown || l.Version <= 1 && !l.Outdated {
			return nil
		}
		if v := (versionOn{l.Version, l.SHA256}); !slices.Contains(all[l.Path], v) { // or it is another part
			all[l.Path] = append(all[l.Path], v)
		}
		return nil
	})
	if err != nil && !errors.Is(err, ErrDamaged) {
		return nil, err
	}
	maps.DeleteFunc(all, func(_ string, versions []versionOn) bool { return len(versions) < 2 })
	return all, nil
}

// packLines keeps the lines of a pack together, because the catalog records it as one.
type packLines struct {
	lines   []catalog.Described
	name    string
	several map[string][]versionOn
}

// next takes a line, and returns the lines before it if they are complete.
func (p *packLines) next(l Line) (complete []catalog.Described) {
	if l.Name != p.name || l.Kind != Packed && l.Kind != Same {
		complete = p.rest()
	}
	p.name, p.lines = l.Name, append(p.lines, describedOf(l, p.several[l.Path]))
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

func describedOf(l Line, versions []versionOn) catalog.Described {
	d := catalog.Described{
		WrittenContent: catalog.WrittenContent{Size: l.Size, ModTime: l.Modified, SHA256: catalog.SHA256(l.SHA256)},
		Path:           l.Path, Item: l.Item, Seen: catalog.Seen{Owner: l.Owner}, Version: l.Version, Outdated: l.Outdated, WrittenAt: l.WrittenAt,
	}
	for _, v := range versions {
		if v.number != l.Version {
			d.Others = append(d.Others, catalog.OtherVersion{SHA256: catalog.SHA256(v.hash), Newer: v.number > l.Version})
		}
	}
	if len(l.Attributes.List) > 0 {
		d.Attributes = new(filemeta.Attributes)
		*d.Attributes = l.Attributes
	}
	if l.Kind == Same {
		d.Duplicate = true
		return d
	}
	d.Partition, d.Block, d.Name, d.Length, d.VerifiedAt = l.Partition, l.Block, l.Name, l.Length, l.VerifiedAt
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
