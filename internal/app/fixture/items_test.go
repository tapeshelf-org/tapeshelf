package fixture

import (
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
)

// The folders of a collection, with everything below them, have what its card says.
func TestItemsAddUpToTheirCollection(t *testing.T) {
	for _, s := range Scenarios {
		a := Open(s)
		for _, c := range a.home.collections {
			if c.Kind == collection.Snapshot {
				if _, err := a.CollectionItems(t.Context(), c.ID, collection.ItemFilter{}, paging.Request{Limit: 10}); err == nil {
					t.Errorf("%s has a choice", c.ID)
				}
				continue
			}
			list := func(folder string) (sum catalog.ItemCounts, totals catalog.Totals) {
				for _, e := range catalogtest.All(t, 900, func(p paging.Request) (paging.Page[collection.ItemEntry], error) {
					return a.CollectionItems(t.Context(), c.ID, collection.ItemFilter{Folder: folder, Show: catalog.ShowAll}, p)
				}) {
					f := &catalog.Folder{}
					if e.Folder != nil {
						f = e.Folder
					} else {
						count(f, e.Item.Item)
					}
					sum.Items += f.Items
					sum.WaitingItems += f.WaitingItems
					sum.LaterItems += f.LaterItems
					totals.Bytes += f.Bytes
					totals.WaitingBytes += f.WaitingBytes
					totals.LaterBytes += f.LaterBytes
				}
				return sum, totals
			}
			items, totals := list("")
			want := c.Statistics
			if items != want.ItemCounts || totals.Bytes != want.Bytes || totals.WaitingBytes != want.WaitingBytes || totals.LaterBytes != want.LaterBytes {
				t.Errorf("%s: the items of %s are %+v %+v, want %+v", s, c.ID, items, totals, want)
			}
			if c.ID == retro {
				if below, _ := list(c.Folders[0].Path); below != items {
					t.Errorf("%s: the folders of %s have %+v, want %+v", s, c.ID, below, items)
				}
			}
			for _, f := range c.Folders {
				if f.Size == nil {
					continue // a scan looks into it now
				}
				if _, sum := list(f.Path); sum.Bytes != *f.Size {
					t.Errorf("%s: the items in %s have %d bytes, want %d", s, f.Path, sum.Bytes, *f.Size)
				}
			}
		}
	}
}

// TestTheChoiceOfTheMockup has the numbers of 36-ChooseItems.
func TestTheChoiceOfTheMockup(t *testing.T) {
	a := Open(Everyday)
	changes := []collection.ItemChoice{{Path: new("/storage/projects/old-2015"), To: collection.ItemsLater}, {Item: new(int64(1)), To: collection.ItemsLater}}
	c, err := a.PlanChoice(t.Context(), family, collection.ChoiceRequest{Version: 1, Changes: changes})
	if err != nil {
		t.Fatal(err)
	}
	now, later := catalog.ItemAmount{Items: 6478, Bytes: 378 * gb}, catalog.ItemAmount{Items: 41, Bytes: 96 * gb}
	if c.Now != now || c.Later != later || c.WasNow != 474*gb || c.Changed != 41 || *c.TapesNeeded != 1 || *c.TapesWere != 1 || len(c.Jobs) != 1 || c.Jobs[0] != 58 {
		t.Errorf("the choice gives %+v", c)
	}
	all := []collection.ItemChoice{{All: true, To: collection.ItemsLater}}
	if c, err = a.PlanChoice(t.Context(), family, collection.ChoiceRequest{Version: 1, Changes: all}); err != nil || len(c.Jobs) != 0 || len(c.RemovedJobs) != 1 || *c.TapesNeeded != 0 {
		t.Errorf("nothing ticked gives %+v, %v", c, err)
	}
	page, err := a.CollectionItems(t.Context(), family, collection.ItemFilter{Folder: "/storage/movies/family", If: changes}, paging.Request{Limit: 50})
	if err != nil || len(page.Items) != 19 || page.Items[0].Path != "/storage/movies/family/2026" || !page.Items[0].Changed || !page.Items[0].Item.Later || page.Items[1].Changed {
		t.Errorf("the folder has %+v, %v", page.Items, err)
	}

	// A job writes everything that waits of this one, so nothing can be held back.
	if c, err = a.PlanChoice(t.Context(), ps5, collection.ChoiceRequest{Version: a.home.collection(ps5).Version, Changes: all}); err != nil || c.Changed != 0 || c.Now.Items == 0 {
		t.Errorf("while a job writes, a choice gives %+v, %v", c, err)
	}
}
