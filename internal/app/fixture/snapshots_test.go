package fixture

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
)

// The snapshots, the tape and the collection are three places with the same facts.
func TestSnapshots(t *testing.T) {
	for _, s := range []Scenario{Everyday, Migration, LongChain} {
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
		var used int64
		for _, one := range a.home.tapes {
			if one.Collection == docs {
				used += one.Usage.Used()
			}
		}
		if size != used || size != c.Statistics.OnTapeBytes {
			t.Errorf("%s: the snapshots have %d bytes, the tape %d and the collection %d", s, size, used, c.Statistics.OnTapeBytes)
		}
		room := 36
		if s == LongChain {
			room = 4
		}
		if got.Next == nil || got.Next.SizeBytes != c.waiting.bytes || got.Room != room || got.RoomInChain != room || got.GoesOn {
			t.Errorf("%s: the next one is %+v, with room for %d", s, got.Next, got.Room)
		}
	}
	if got, err := Open(FreshInstall).Snapshots(t.Context(), docs); err != nil || len(got.Taken) > 0 || got.Next != nil {
		t.Errorf("right after the setup: %+v, %v", got, err)
	}
	// Everything as it was at a time is what that snapshot has.
	for _, scenario := range []Scenario{Everyday, LongChain} {
		a := Open(scenario)
		all, err := a.Snapshots(t.Context(), docs)
		if err != nil || all.Job != nil {
			t.Fatalf("the snapshots are %+v, %v", all, err)
		}
		for _, s := range all.Taken {
			plan, err := a.DryRunJob(t.Context(), "restore", []byte(`{"folders":[{"collection":"projects-docs","path":"/storage"}],"as_of":"`+s.TakenAt.UTC().Format(time.RFC3339)+`"}`))
			if err != nil || plan.Files != s.Files || plan.About || !plan.AsOf.Equal(s.TakenAt) || len(plan.Tapes) != len(s.Needs)+1 {
				t.Errorf("the plan for %v is %+v, %v, want %d files from %s and %s", s.TakenAt, plan, err, s.Files, s.Needs, s.Tape)
				continue
			}
			var files int64
			for i, id := range append(slices.Clone(s.Needs), s.Tape) {
				one := plan.Tapes[slices.IndexFunc(plan.Tapes, func(t collection.OnTapes) bool { return t.Tape.ID == id })]
				if files += one.Files; i < len(s.Needs) && one.Files != s.FilesFrom[i] {
					t.Errorf("the plan for %v reads %d files from %s, want %d", s.TakenAt, one.Files, id, s.FilesFrom[i])
				}
			}
			if files != s.Files {
				t.Errorf("the tapes of the plan for %v have %d files, want %d", s.TakenAt, files, s.Files)
			}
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
	for _, s := range []Scenario{Everyday, LongChain} {
		t.Run(string(s), func(t *testing.T) { testPastFiles(t, Open(s)) })
	}
}

func testPastFiles(t *testing.T, a *App) {
	all, err := a.SnapshotList(t.Context(), docs)
	if err != nil {
		t.Fatal(err)
	}
	taken, err := a.Snapshots(t.Context(), docs)
	if err != nil {
		t.Fatal(err)
	}
	for i, s := range all {
		tapes := append(slices.Clone(taken.Taken[i].Needs), taken.Taken[i].Tape)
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
				} else if sum++; !slices.Contains(tapes, e.File.Versions[0].Locations[0].Tape.ID) || e.File.Path == "" {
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
	if _, sum, _ := a.pastIn(1, catalog.AllOfSnapshot, storageDir); (sum.Bytes-all[len(all)-1].Bytes)/gb != 0 {
		t.Errorf("the files of the first snapshot have %d bytes, and %d were written", sum.Bytes, all[len(all)-1].Bytes)
	}
	if _, err := a.PastFiles(t.Context(), docs, collection.PastFilter{AsOf: Now, Only: catalog.OnlyDeleted}, paging.Request{Limit: 50}); err == nil {
		t.Error("something was deleted after the newest snapshot")
	}
}

func isNotFound(err error) bool {
	f, ok := errors.AsType[*fault.Error](err)
	return ok && f.Code == fault.NotFound
}
