package catalog

import (
	"context"
	"database/sql"
	"errors"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/filemeta"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// This file has what the user can keep about files besides what the catalog always has.
// None of it makes another version of a file, and nothing waits for a tape because of it.

// Seen is what a scan sees of a file without reading it, besides its size and time. A nil
// means that nobody has looked; the catalog then keeps what it has.
type Seen struct {
	Owner      *filemeta.Owner
	Attributes *filemeta.Attributes
}

// Detail is for a file in which nothing else has changed.
type Detail struct {
	File int64
	Seen
}

// Differs returns what of seen the catalog does not have yet.
func (k Known) Differs(seen Seen) Seen {
	if seen.Owner != nil && k.Owner != nil && *seen.Owner == *k.Owner {
		seen.Owner = nil
	}
	if seen.Attributes != nil && seen.Attributes.Hash() == k.attributes {
		seen.Attributes = nil
	}
	return seen
}

// ownerOf makes an Owner of a row of the table, or of no row.
func ownerOf(uid, gid, mode *int64) *filemeta.Owner {
	if uid == nil {
		return nil
	}
	return &filemeta.Owner{UID: uint32(value(uid)), GID: uint32(value(gid)), Mode: uint16(value(mode))}
}

// setSeen stores what a scan has seen of a file that the catalog has.
func (s *scanWriter) setSeen(file int64, seen Seen) error {
	owner, attributes, err := s.numbers(seen)
	if err == nil && seen.Owner != nil {
		err = s.q.SetFileOwner(s.ctx, gen.SetFileOwnerParams{OwnerID: owner, ID: file})
	}
	if err == nil && seen.Attributes != nil {
		err = s.q.SetFileAttributes(s.ctx, gen.SetFileAttributesParams{AttributesID: attributes, ID: file})
	}
	return err
}

// numbers returns the numbers of what was seen, or nil.
func (s *scanWriter) numbers(seen Seen) (owner, attributes *int64, err error) {
	if seen.Owner != nil {
		id, err := s.owner(*seen.Owner)
		if err != nil {
			return nil, nil, err
		}
		owner = &id
	}
	if seen.Attributes != nil {
		id, err := s.attributes(*seen.Attributes)
		if err != nil {
			return nil, nil, err
		}
		attributes = pointer(id)
	}
	return owner, attributes, nil
}

// owner returns the number of an owner and adds it if it is new.
func (s *scanWriter) owner(o filemeta.Owner) (int64, error) {
	if id, ok := s.owners[o]; ok {
		return id, nil
	}
	id, err := s.q.FindOwner(s.ctx, gen.FindOwnerParams{Uid: int64(o.UID), Gid: int64(o.GID), Mode: int64(o.Mode)})
	if errors.Is(err, sql.ErrNoRows) {
		id, err = s.q.AddOwner(s.ctx, gen.AddOwnerParams{Uid: int64(o.UID), Gid: int64(o.GID), Mode: int64(o.Mode)})
	}
	if err == nil {
		s.owners[o] = id
	}
	return id, err
}

// attributes returns the number of a set and adds it if it is new, or 0 for none.
func (s *scanWriter) attributes(a filemeta.Attributes) (int64, error) {
	encoded := a.Encode()
	if encoded == nil {
		return 0, nil
	}
	hash := filemeta.HashOf(encoded)
	id, err := s.q.FindAttributeSet(s.ctx, gen.FindAttributeSetParams{Hash: hash, Attributes: encoded})
	if errors.Is(err, sql.ErrNoRows) {
		return s.q.AddAttributeSet(s.ctx, gen.AddAttributeSetParams{Hash: hash, Attributes: encoded})
	}
	return id, err
}

// setType stores the type of a content. "" means that nobody has looked.
func setType(ctx context.Context, q *gen.Queries, content int64, name string) error {
	if name == "" {
		return nil
	}
	if err := q.AddContentType(ctx, name); err != nil {
		return err
	}
	return q.SetContentType(ctx, gen.SetContentTypeParams{Name: name, Content: content})
}

// ForgetAttributes deletes all extended attributes, because the user does not want them in
// the catalog any more. It takes about as long as Choose for as many files as have some, and
// no time if none has.
func (c *Catalog) ForgetAttributes(ctx context.Context) error {
	if has, err := c.store.Read().HasAttributeSets(ctx); err != nil || has == 0 {
		return err
	}
	return c.store.WriteTx(ctx, func(q *gen.Queries) error {
		return errors.Join(q.ForgetFileAttributes(ctx), q.ForgetPastAttributes(ctx))
	})
}

// meta has the owners and attributes of some files, by their numbers.
type meta struct {
	owners     map[int64]*filemeta.Owner
	attributes map[int64]filemeta.Attributes
}

func (m meta) addTo(v *Version, owner, attributes *int64) {
	v.Owner, v.Attributes = m.owners[value(owner)], m.attributes[value(attributes)]
}

func loadMeta(ctx context.Context, q *gen.Queries, owners, attributes []int64) (meta, error) {
	m := meta{map[int64]*filemeta.Owner{}, map[int64]filemeta.Attributes{}}
	if len(owners) > 0 {
		rows, err := q.ListOwners(ctx, distinct(owners))
		if err != nil {
			return m, err
		}
		for _, r := range rows {
			m.owners[r.ID] = ownerOf(&r.Uid, &r.Gid, &r.Mode)
		}
	}
	if len(attributes) > 0 {
		rows, err := q.ListAttributeSets(ctx, distinct(attributes))
		if err != nil {
			return m, err
		}
		for _, r := range rows {
			if m.attributes[r.ID], err = filemeta.Decode(r.Attributes); err != nil {
				return m, err
			}
		}
	}
	return m, nil
}
