package store

import (
	"slices"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen/previews"
)

// images counts what is stored of pictures, also what no row names.
func (p *Previews) images(t *testing.T) (n int) {
	t.Helper()
	if err := p.readers.QueryRowContext(t.Context(), "SELECT count(*) FROM entry_images").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// A picture that is replaced or deleted leaves nothing behind.
func TestImagesOfEntryPicturesGoWithTheirRows(t *testing.T) {
	t.Parallel()
	p := mustOpenPreviews(t, t.TempDir())
	ctx, hash := t.Context(), make([]byte, 32)
	set := func(jpeg string) {
		t.Helper()
		if err := p.WriteTx(ctx, func(q *previews.Queries) error {
			id, err := q.AddEntryImage(ctx, []byte(jpeg))
			if err != nil {
				return err
			}
			return q.SetEntryPicture(ctx, previews.SetEntryPictureParams{CollectionID: 1, Sha256: hash, Version: 1, Run: 1, ImageID: &id, Bytes: int64(len(jpeg))})
		}); err != nil {
			t.Fatal(err)
		}
	}
	get := func() string {
		t.Helper()
		content, err := p.Read().GetEntryPicture(ctx, previews.GetEntryPictureParams{CollectionID: 1, Sha256: hash})
		if err != nil {
			t.Fatal(err)
		}
		return string(content.Jpeg)
	}
	set("one")
	set("two")
	if got := get(); got != "two" || p.images(t) != 1 {
		t.Errorf("after the second, it is %q, and %d are stored", got, p.images(t))
	}
	// A newer version that cannot make it does not take the old one away.
	broken := "broken"
	if err := p.WriteTx(ctx, func(q *previews.Queries) error {
		return q.SetEntryPictureFailure(ctx, previews.SetEntryPictureFailureParams{CollectionID: 1, Sha256: hash, Version: 2, Run: 2, Failure: &broken})
	}); err != nil {
		t.Fatal(err)
	}
	if got := get(); got != "two" || p.images(t) != 1 {
		t.Errorf("after a failure, it is %q, and %d are stored", got, p.images(t))
	}
	if err := p.WriteTx(ctx, func(q *previews.Queries) error {
		return q.DeleteEntryPicture(ctx, previews.DeleteEntryPictureParams{CollectionID: 1, Sha256: hash})
	}); err != nil {
		t.Fatal(err)
	}
	if n := p.images(t); n != 0 {
		t.Errorf("after the deletion, %d are stored", n)
	}
}

func TestEntryPictureQueryPlans(t *testing.T) {
	t.Parallel()
	p := mustOpenPreviews(t, t.TempDir())
	s := &Store{writer: p.writer}
	for name, text := range generated(t, "previews/entry_pictures") {
		if strings.Contains(text, "\nINSERT ") {
			continue
		}
		steps := plan(t, s, text)
		if i := slices.IndexFunc(steps, func(s string) bool { return strings.Contains(s, "SCAN") || strings.Contains(s, "TEMP B-TREE") }); i >= 0 {
			t.Errorf("%s: %s", name, steps[i])
		}
	}
}
