package backup

import (
	"bytes"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen/previews"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
)

func TestCatalogCopiesContainNoPreviews(t *testing.T) {
	t.Parallel()
	data := t.TempDir()
	st := storetest.Open(t, data)
	set(t, st, map[string]string{"catalog-copy-test": "keep the catalog"})
	r := newRig(t, st, t.TempDir(), 30)
	r.DataDir = data // previews.db lives beside the catalog, as in the application
	t.Cleanup(r.sub.Close)

	var picture bytes.Buffer
	if err := jpeg.Encode(&picture, image.NewGray(image.Rect(0, 0, 96, 96)), nil); err != nil {
		t.Fatal(err)
	}
	p, replaced, err := store.OpenPreviews(t.Context(), data)
	if err != nil || replaced != nil {
		t.Fatalf("open previews: %v, replaced: %v", err, replaced)
	}
	err = p.WriteTx(t.Context(), func(q *previews.Queries) error {
		id, err := q.AddPreviewImage(t.Context(), picture.Bytes())
		if err != nil {
			return err
		}
		return q.SetPreview(t.Context(), previews.SetPreviewParams{
			Sha256: bytes.Repeat([]byte{1}, 32), CollectionID: 1, Px: 96, Version: 1,
			MadeAt: time.Now().Unix(), ImageID: &id, Bytes: int64(picture.Len()),
		})
	})
	closeErr := p.Close() // checkpoint the picture into previews.db
	if err != nil || closeErr != nil {
		t.Fatalf("save previews: %v, close: %v", err, closeErr)
	}
	previewPath := filepath.Join(data, store.PreviewsFileName)
	before, err := os.ReadFile(previewPath)
	if err != nil || !bytes.Contains(before, picture.Bytes()) {
		t.Fatalf("previews.db does not contain the test picture: %v", err)
	}

	for _, how := range []string{"backup", "tape export"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			var packed bytes.Buffer
			if how == "backup" {
				dir, file, err := r.try(t.Context(), time.Now(), state{}, true)
				if err != nil {
					t.Fatal(err)
				}
				content, err := os.ReadFile(filepath.Join(dir, file.Name))
				if err != nil {
					t.Fatal(err)
				}
				packed.Write(content)
				if got := names(t, dir); len(got) != 1 || got[0] != file.Name {
					t.Errorf("the backup folder contains %q, want only %s", got, file.Name)
				}
			} else if err := r.Export(t.Context(), &packed); err != nil {
				t.Fatal(err)
			}
			var database bytes.Buffer
			if err := Unpack(t.Context(), &database, &packed); err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(database.Bytes(), picture.Bytes()) {
				t.Error("the catalog copy contains the preview picture")
			}
			restored := t.TempDir()
			if err := os.WriteFile(filepath.Join(restored, store.FileName), database.Bytes(), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := get(t, storetest.Open(t, restored))["catalog-copy-test"]; got != "keep the catalog" {
				t.Errorf("the copy lost the catalog setting: %q", got)
			}
			tables := storetest.Dump(t, restored)
			for _, table := range []string{"previews", "images", "on_tapes", "usage", "dropped", "entry_pictures", "entry_images"} {
				if _, found := tables[table]; found {
					t.Errorf("the catalog copy contains the preview table %s", table)
				}
			}
			if after, err := os.ReadFile(previewPath); err != nil || !bytes.Equal(before, after) {
				t.Errorf("making the catalog copy changed previews.db: %v", err)
			}
		})
	}
}
