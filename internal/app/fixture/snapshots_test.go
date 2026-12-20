package fixture

import (
	"errors"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
)

// The snapshots, the tape and the collection are three places with the same facts.
func TestSnapshots(t *testing.T) {
	for _, s := range []Scenario{Everyday, Migration} {
		a := Open(s)
		got, err := a.Snapshots(t.Context(), docs)
		if err != nil {
			t.Fatal(err)
		}
		var size, files int64
		for i, one := range got.Taken {
			size += one.SizeBytes
			if older := got.Taken[i:]; len(older) > 1 {
				files = older[1].Files + one.New - one.Deleted
				if one.Files != files || one.Full {
					t.Errorf("%s: snapshot %d has %d files, want %d after the one before", s, one.ID, one.Files, files)
				}
			} else if !one.Full {
				t.Errorf("%s: the chain begins with changes", s)
			}
		}
		c := a.home.collection(docs)
		if used := a.home.tape("T009").Usage.Used(); size != used || size != c.Statistics.OnTapeBytes {
			t.Errorf("%s: the snapshots have %d bytes, the tape %d and the collection %d", s, size, used, c.Statistics.OnTapeBytes)
		}
		if got.Next == nil || got.Next.SizeBytes != c.waiting.bytes || got.Room != 36 {
			t.Errorf("%s: the next one is %+v, with room for %d", s, got.Next, got.Room)
		}
	}
	if got, err := Open(FreshInstall).Snapshots(t.Context(), docs); err != nil || len(got.Taken) > 0 || got.Next != nil {
		t.Errorf("right after the setup: %+v, %v", got, err)
	}
	// Everything as it was at a time is what that snapshot has.
	a := Open(Everyday)
	all, err := a.Snapshots(t.Context(), docs)
	if err != nil || all.Job != nil {
		t.Fatalf("the snapshots are %+v, %v", all, err)
	}
	for _, s := range all.Taken {
		plan, err := a.DryRunJob(t.Context(), "restore", []byte(`{"folders":[{"collection":"projects-docs","path":"/storage"}],"as_of":"`+s.TakenAt.UTC().Format(time.RFC3339)+`"}`))
		if err != nil || plan.Files != s.Files || plan.About || !plan.AsOf.Equal(s.TakenAt) || len(plan.Tapes) != 1 || plan.Tapes[0].Files != s.Files {
			t.Errorf("the plan for %v is %+v, %v, want %d files", s.TakenAt, plan, err, s.Files)
		}
	}
	for _, id := range []string{ps5, "nothing"} {
		if _, err := Open(Everyday).Snapshots(t.Context(), id); !isNotFound(err) {
			t.Errorf("%s: %v, want that there are none", id, err)
		}
	}
}

// The lists of the files have the numbers of the table, in every folder.
func TestPastFiles(t *testing.T) {
	a := Open(Everyday)
	all, err := a.SnapshotList(t.Context(), docs)
	if err != nil {
		t.Fatal(err)
	}
	for i, s := range all {
		parts := map[catalog.Only]int64{catalog.AllOfSnapshot: s.Files}
		if !s.Full {
			parts[catalog.OnlyNew], parts[catalog.OnlyChanged] = s.New, s.Changed
		}
		if i > 0 {
			parts[catalog.OnlyDeleted], parts[catalog.OnlyReplaced] = all[i-1].Deleted, all[i-1].Changed
		}
		for only, want := range parts {
			filter := collection.PastFilter{AsOf: s.TakenAt, Only: only, AtOnce: 200}
			list, err := a.PastFiles(t.Context(), docs, filter, paging.Request{Limit: 50})
			if err != nil || list.Here.Files != want || list.Flat != (only != "" && want <= 200) || list.Flat && int64(len(list.Items)) != want {
				t.Errorf("snapshot %d, %q: %d entries of %d files, %v, want %d", s.ID, only, len(list.Items), list.Here.Files, err, want)
			}
			sum := int64(0)
			for _, e := range list.Items {
				if e.Folder != nil {
					sum += e.Folder.Files
				} else if sum++; e.File.Versions[0].Locations[0].Tape.ID != "T009" || e.File.Path == "" {
					t.Errorf("snapshot %d, %q: %+v", s.ID, only, e.File)
				}
			}
			if sum != want {
				t.Errorf("snapshot %d, %q: the entries have %d files, want %d", s.ID, only, sum, want)
			}
			selected, err := a.SelectedPast(t.Context(), collection.Selection{Snapshot: s.ID, Folders: []collection.SelectedFolder{{Collection: docs, Path: storageDir, Only: only}}})
			if err != nil || selected.Amount != list.Here.Amount {
				t.Errorf("snapshot %d, %q: %+v are selected, %v, want %+v", s.ID, only, selected.Amount, err, list.Here.Amount)
			}
		}
	}
	if _, sum, _ := pastIn(1, catalog.AllOfSnapshot, storageDir); (sum.Bytes-all[2].Bytes)/gb != 0 {
		t.Errorf("the files of the first snapshot have %d bytes, and %d were written", sum.Bytes, all[2].Bytes)
	}
	if _, err := a.PastFiles(t.Context(), docs, collection.PastFilter{AsOf: Now, Only: catalog.OnlyDeleted}, paging.Request{Limit: 50}); err == nil {
		t.Error("something was deleted after the newest snapshot")
	}
}

func isNotFound(err error) bool {
	f, ok := errors.AsType[*fault.Error](err)
	return ok && f.Code == fault.NotFound
}
