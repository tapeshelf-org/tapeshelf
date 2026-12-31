package relay

import (
	"errors"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/settings"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// If the catalog cannot be read, nobody knows whose files the tape has. They must not pass for those of
// somebody else, because the advice for these is to mark the tape as lost.
func TestLeftoversWithoutTheCatalog(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	current, err := settings.Open(t.Context(), cfg, st)
	if err != nil {
		t.Fatal(err)
	}
	w := &Work{Base: &Base{Config: Config{Catalog: catalog.New(st), Library: library.New(st, events.New(), current)}}, From: "T001", Joins: &Joining{}}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	left, err := w.left(t.Context(), []string{"a/b"})
	if _, storing := errors.AsType[StoreError](err); !storing {
		t.Errorf("the files are %v, %v, want an error of the catalog", left, err)
	}
	if left, err := w.left(t.Context(), nil); len(left) > 0 || err != nil {
		t.Errorf("without a file, there is %v, %v", left, err)
	}
}

// The catalog can have several entries for one file on a tape. A line of the index has the numbers of the
// ones before it, and each of them counts once after a restart too.
func TestIndexHasEachNumberOnce(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s := newFolder(dir)
	f := tape.File{Path: "a", ModTime: time.Unix(5, 0)}
	for id := int64(1); id <= 3; id++ {
		if _, err := s.To(f); err != nil {
			t.Fatal(err)
		}
		if err := s.Taken(id, f, nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := OpenFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	if ids := again.Files[0].IDs; len(again.Files) != 1 || len(ids) != 3 || !again.Has(1) || !again.Has(2) || !again.Has(3) {
		t.Errorf("the folder has %d files, the first one with the numbers %v", len(again.Files), ids)
	}
}
