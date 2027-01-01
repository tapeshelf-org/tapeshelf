package recovery

import (
	"context"
	"path/filepath"
	"slices"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/label"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/slug"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// linesAtOnce is about how many lines of a manifest go into one transaction.
const linesAtOnce = 1000

// add brings a catalog up to date with what a tape says about itself: the tape, if the catalog
// does not have it, and every file on it. What is there already stays, so add can be
// interrupted at any moment and called again. The error is library.ErrNotOurs, before anything
// has changed, if the tape does not fit to the catalog.
//
// It returns whether the catalog has everything on the tape afterwards: Read, Damaged or Skipped. The
// last one is for a tape that does not count, such as a lost one, because the catalog takes no files for it, except
// for one without an end of data.
// What contradicts the catalog in the list is left out, and the list counts as damaged then.
func (r *Recovery) add(ctx context.Context, st *store.Store, tapes *library.Library, c *collected) (Has, error) {
	folder, err := ontape.Kept(ctx, c.dir)
	if err != nil {
		return "", err
	}
	if c.Interrupted && !c.Closed {
		all, err := tapes.Tapes(ctx)
		if err != nil {
			return "", err
		}
		// Describe opens the tape, so this is stored before that.
		if c.Closed = slices.ContainsFunc(all, func(t library.Tape) bool { return t.UUID == c.Info.VolumeUUID && t.Full }); c.Closed {
			if err := writeJSON(filepath.Join(c.dir, collectedFile), c); err != nil {
				return "", err
			}
		}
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
		if t, err = tx.Describe(described(c)); err != nil || t.InUse() || !takesFiles(t) {
			return err
		}
		// The catalog takes files of a tape that does not count only if it says that it lacks some. If this is
		// interrupted, that is true.
		return q.SetRecoveryTape(ctx, gen.SetRecoveryTapeParams{VolumeUuid: t.UUID, State: string(Skipped), Since: c.Info.WrittenAt.Unix()})
	})
	if err != nil {
		return "", err
	}
	if takesFiles(t) {
		files := catalog.New(st)
		refused := false
		err = folder.Described(ctx, linesAtOnce, func(lines []catalog.Described, ends []int) error {
			err := files.RecordDescribed(ctx, t.Row, row, lines)
			if err == nil || store.Failed(err) || ctx.Err() != nil {
				return err
			}
			begin := 0
			for _, end := range ends {
				one := files.RecordDescribed(ctx, t.Row, row, lines[begin:end])
				if begin = end; one != nil && (store.Failed(one) || ctx.Err() != nil) {
					return one
				} else if one != nil {
					refused = true
					r.Log.WarnContext(ctx, "the list of the files on a tape has something that contradicts the catalog", "tape", c.Info.Tape, "err", one)
				}
			}
			return nil
		})
		if err != nil {
			return "", err
		}
		if refused && !c.Partly {
			c.Partly = true
			if err := writeJSON(filepath.Join(c.dir, collectedFile), c); err != nil {
				return "", err
			}
		}
	}
	// Only now the tape is closed, so if this was interrupted, nothing says that it is done.
	has := Read
	var tx *library.Tx
	err = st.WriteTx(ctx, func(q *gen.Queries) error {
		if has, err = lacks(ctx, q, t, c); err != nil {
			return err
		}
		if tx, err = tapes.In(ctx, q); err != nil {
			return err
		}
		d := described(c)
		d.Full = d.Full || c.Closed || has != Read // nothing may follow what the catalog does not know
		return tx.CloseDescribed(d)
	})
	if err != nil {
		return "", err
	}
	tapes.Publish(tx)
	return has, nil
}

// takesFiles says whether the catalog takes the files of a tape. One without an end of data does not count, but
// its files can come back from it.
func takesFiles(t library.Tape) bool {
	return t.InUse() || t.Condition == library.Damaged && t.NoEndAt != nil
}

// lacks decides whether the catalog has everything on a tape whose files were just added, and records it.
func lacks(ctx context.Context, q *gen.Queries, t library.Tape, c *collected) (Has, error) {
	is := gen.SetRecoveryTapeParams{VolumeUuid: t.UUID, State: string(Damaged), Since: c.Info.WrittenAt.Unix()}
	if !c.Partly {
		rows, err := q.ListRecoveryTapes(ctx)
		if err != nil {
			return "", err
		}
		since := t.FormattedAt
		if t.WrittenAt != nil {
			since = *t.WrittenAt
		}
		if takesFiles(t) {
			if unknown, err := c.unknownTo(ctx, q, t); err != nil {
				return "", err
			} else if unknown {
				return Damaged, q.SetRecoveryTape(ctx, is)
			}
		}
		known := !slices.ContainsFunc(rows, func(row gen.RecoveryTape) bool { return row.VolumeUuid == t.UUID }) && c.Info.WrittenAt.Unix() <= since.Unix()
		if takesFiles(t) || known {
			return Read, q.DeleteRecoveryTape(ctx, t.UUID)
		}
		is.State, is.Since = string(Skipped), since.Unix()
	}
	return Has(is.State), q.SetRecoveryTape(ctx, is)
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
