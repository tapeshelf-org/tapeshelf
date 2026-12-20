package store

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen/previews"
)

func mustOpenPreviews(t *testing.T, dir string) *Previews {
	t.Helper()
	p, replaced, err := OpenPreviews(t.Context(), dir)
	if err != nil || replaced != nil {
		t.Fatalf("replaced because of %v, %v", replaced, err)
	}
	t.Cleanup(func() { p.Close() })
	return p
}

// add stores a picture of some size for a content.
func (p *Previews) add(t *testing.T, hash byte, collection int64, picture []byte) {
	t.Helper()
	err := p.WriteTx(t.Context(), func(q *previews.Queries) error {
		id, err := q.AddPreviewImage(t.Context(), picture)
		if err != nil {
			return err
		}
		return q.SetPreview(t.Context(), previews.SetPreviewParams{
			Sha256: bytes.Repeat([]byte{hash}, 32), CollectionID: collection, Px: 256, Version: 1, MadeAt: 1, ImageID: &id, Bytes: int64(len(picture)),
		})
	})
	if err != nil {
		t.Fatal(err)
	}
}

// cleanAll calls Clean until nothing is left.
func (p *Previews) cleanAll(t *testing.T) {
	t.Helper()
	for done := false; !done; {
		var err error
		if done, err = p.Clean(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
}

// Pictures that are replaced or deleted leave nothing behind, and the file gets smaller.
func TestPreviewsGiveRoomBack(t *testing.T) {
	dir := t.TempDir()
	p := mustOpenPreviews(t, dir)
	large := make([]byte, 4<<20)
	p.add(t, 1, 1, large)
	p.add(t, 2, 1, large)
	p.add(t, 2, 1, []byte("small"))
	count := func(what string) int { return query[int](t, p.readers, "SELECT count(*) FROM "+what) }
	if count("images") != 2 || count("previews") != 2 {
		t.Errorf("there are %d pictures for %d previews", count("images"), count("previews"))
	}
	// A failure keeps the picture from before.
	hash := bytes.Repeat([]byte{2}, 32)
	why := "broken"
	err := p.WriteTx(t.Context(), func(q *previews.Queries) error {
		if err := q.SetPreviewFailure(t.Context(), previews.SetPreviewFailureParams{Sha256: hash, CollectionID: 1, Px: 400, Version: 1, MadeAt: 1, Failure: &why}); err != nil {
			return err
		}
		return q.DeletePreview(t.Context(), previews.DeletePreviewParams{Sha256: bytes.Repeat([]byte{1}, 32), CollectionID: 1})
	})
	if err != nil {
		t.Fatal(err)
	}
	if picture, err := p.Read().GetPreviewImage(t.Context(), previews.GetPreviewImageParams{Sha256: hash, CollectionID: 1}); err != nil || string(picture) != "small" {
		t.Errorf("the picture from before is %q, %v", picture, err)
	}
	if count("images") != 1 {
		t.Errorf("there are %d pictures", count("images"))
	}
	p.cleanAll(t)
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(filepath.Join(dir, PreviewsFileName)); err != nil || info.Size() > 1<<20 {
		t.Errorf("the file still has %d bytes, %v", info.Size(), err)
	}
}

func TestPreviewsThatAreDamagedAreReplaced(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, PreviewsFileName)
	if err := os.WriteFile(path, []byte(strings.Repeat("this is no database. ", 1000)), 0o600); err != nil {
		t.Fatal(err)
	}
	p, replaced, err := OpenPreviews(t.Context(), dir)
	if err != nil || !errors.Is(replaced, ErrDamaged) {
		t.Fatalf("replaced because of %v, %v", replaced, err)
	}
	p.add(t, 1, 1, []byte("picture"))
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	if n := query[int](t, mustOpenPreviews(t, dir).readers, "SELECT count(*) FROM previews"); n != 1 {
		t.Errorf("there are %d previews after opening it again", n)
	}
}

// The sums are kept by triggers, and somebody could forget one way in which a row changes.
func TestPreviewUsage(t *testing.T) {
	p := mustOpenPreviews(t, t.TempDir())
	write := func(f func(*previews.Queries) error) {
		t.Helper()
		if err := p.WriteTx(t.Context(), f); err != nil {
			t.Fatal(err)
		}
	}
	want := func(when string, want ...previews.Usage) {
		t.Helper()
		got, err := p.Read().ListPreviewUsage(t.Context())
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v, %v", when, got, want, err)
		}
		if sum, kept := query[int](t, p.readers, "SELECT coalesce(sum(bytes), 0) FROM previews"), query[int](t, p.readers, "SELECT coalesce(sum(bytes), 0) FROM usage"); sum != kept {
			t.Errorf("%s: the rows have %d bytes, the sums %d", when, sum, kept)
		}
	}
	want("at first")
	p.add(t, 1, 1, []byte("1234"))
	p.add(t, 2, 1, []byte("12"))
	p.add(t, 1, 2, []byte("123"))
	want("three pictures", previews.Usage{CollectionID: 1, Bytes: 6}, previews.Usage{CollectionID: 2, Bytes: 3})
	p.add(t, 2, 1, []byte("1"))
	want("a smaller one", previews.Usage{CollectionID: 1, Bytes: 5}, previews.Usage{CollectionID: 2, Bytes: 3})

	one, two := bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32)
	why := "broken"
	write(func(q *previews.Queries) error {
		return errors.Join(
			q.SetPreviewFailure(t.Context(), previews.SetPreviewFailureParams{Sha256: one, CollectionID: 1, Px: 400, Version: 1, MadeAt: 1, Failure: &why}),
			q.SetPreviewFailure(t.Context(), previews.SetPreviewFailureParams{Sha256: bytes.Repeat([]byte{3}, 32), CollectionID: 1, Px: 400, Version: 1, MadeAt: 1, Failure: &why}))
	})
	want("two failures", previews.Usage{CollectionID: 1, Bytes: 5}, previews.Usage{CollectionID: 2, Bytes: 3})
	write(func(q *previews.Queries) error {
		return errors.Join(q.DropPreviewImage(t.Context(), previews.DropPreviewImageParams{Sha256: one, CollectionID: 2}),
			q.DeletePreview(t.Context(), previews.DeletePreviewParams{Sha256: two, CollectionID: 1}))
	})
	want("one goes, and one row", previews.Usage{CollectionID: 1, Bytes: 4})
	if n := query[int](t, p.readers, "SELECT count(*) FROM images"); n != 2 {
		t.Errorf("there are %d pictures before somebody cleans up, want 2", n)
	}
	p.cleanAll(t)
	if n := query[int](t, p.readers, "SELECT count(*) FROM images"); n != 1 {
		t.Errorf("there are %d pictures after that, want 1", n)
	}
	write(func(q *previews.Queries) error {
		id, err := q.AddPreviewImage(t.Context(), []byte("12345"))
		if err != nil {
			return err
		}
		return q.SetLoadedPreview(t.Context(), previews.SetLoadedPreviewParams{Sha256: one, Collection: 2, Px: 256, Version: 1, At: 9, Image: &id, Bytes: 5})
	})
	want("loaded back", previews.Usage{CollectionID: 1, Bytes: 4}, previews.Usage{CollectionID: 2, Bytes: 5})
}

// The tables have a row for every photo. Only what rarely happens may read all.
func TestPreviewQueryPlans(t *testing.T) {
	p := mustOpenPreviews(t, t.TempDir())
	s := &Store{writer: p.writer}
	readAll := []string{
		"CountPreviewsOnTape", "CountPreviewsToDelete", "DoubtPreviewsOnTape",
		"ListPreviewUsage", "ListPreviewVolumes", // a row for each collection or tape
		"DeleteDroppedImages", "ForgetDroppedImages", // they stop after the first ones
	}
	for name, text := range generated(t, "previews/previews") {
		if strings.Contains(text, "\nINSERT ") {
			continue
		}
		steps := plan(t, s, text)
		if i := slices.IndexFunc(steps, func(s string) bool { return strings.Contains(s, "SCAN") || strings.Contains(s, "TEMP B-TREE") }); i >= 0 && !slices.Contains(readAll, name) {
			t.Errorf("%s: %s", name, steps[i])
		}
	}
}
