package api

import (
	"net/http"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
)

// ItemAmount counts items and what no tape has of them, in JSON.
type ItemAmount struct {
	Items int64 `json:"items"`
	Bytes int64 `json:"bytes"`
}

// ItemEntry is an entry of the list of items in JSON. One of its fields is null.
type ItemEntry struct {
	Folder *FolderOfItems `json:"folder"`
	Item   *ItemToChoose  `json:"item"`
}

// FolderOfItems is a folder that has items inside, in JSON.
type FolderOfItems struct {
	Path      string     `json:"path"`
	SizeBytes int64      `json:"size_bytes"`
	Files     int64      `json:"files"`
	Items     int64      `json:"items"`
	Now       ItemAmount `json:"now"`
	Later     ItemAmount `json:"later"`
}

// ItemToChoose is an item with its choice in JSON. One that is completely on tape has none.
type ItemToChoose struct {
	ID           int64              `json:"id"`
	Collection   string             `json:"collection"`
	Path         string             `json:"path"`
	SizeBytes    int64              `json:"size_bytes"`
	Files        int64              `json:"files"`
	Status       catalog.TapeStatus `json:"status"`
	Choice       *string            `json:"choice"`
	WaitingBytes int64              `json:"waiting_bytes"`
	LaterBytes   int64              `json:"later_bytes"`
	ChangedAt    time.Time          `json:"changed_at"`
}

// Choice is the result of a choice in JSON.
type Choice struct {
	Version     int64      `json:"version"`
	Now         ItemAmount `json:"now"`
	Later       ItemAmount `json:"later"`
	WasNowBytes int64      `json:"was_now_bytes"`
	TapesNeeded *int64     `json:"tapes_needed"`
	Jobs        []int64    `json:"jobs"`
	RemovedJobs []int64    `json:"removed_jobs"`
}

func toItemEntry(id string) func(collection.ItemEntry) ItemEntry {
	return func(e collection.ItemEntry) (result ItemEntry) {
		if f := e.Folder; f != nil {
			result.Folder = &FolderOfItems{
				Path: e.Path, SizeBytes: f.Bytes, Files: f.Files, Items: f.Items,
				Now: ItemAmount{f.WaitingItems, f.WaitingBytes}, Later: ItemAmount{f.LaterItems, f.LaterBytes},
			}
			return result
		}
		i := e.Item
		result.Item = &ItemToChoose{
			ID: i.ID, Collection: id, Path: e.Path, SizeBytes: i.Bytes, Files: i.Files, Status: i.TapeStatus(false),
			WaitingBytes: i.WaitingBytes, LaterBytes: i.LaterBytes, ChangedAt: i.ChangedAt.UTC(),
		}
		if i.Open() {
			result.Item.Choice = new(collection.ItemsNow)
			if i.Later {
				result.Item.Choice = new(collection.ItemsLater)
			}
		}
		return result
	}
}

func (a *API) listCollectionItems(r *http.Request) (*response, error) {
	page, err := readPage(r)
	if err != nil {
		return nil, err
	}
	query, id := r.URL.Query(), r.PathValue("id")
	items, err := a.app.CollectionItems(r.Context(), id, collection.ItemFilter{
		Folder: query.Get("path"), Show: catalog.Show(query.Get("show")), Names: query.Get("q"),
	}, page)
	if err != nil {
		return nil, err
	}
	return okPage(items, toItemEntry(id))
}

func (a *API) chooseItems(r *http.Request) (*response, error) {
	version, choices, err := readChoices(r)
	if err != nil {
		return nil, err
	}
	c, err := a.app.ChooseItems(r.Context(), r.PathValue("id"), version, choices)
	if err != nil {
		return nil, err
	}
	return ok(toChoice(c))
}

func (a *API) planChoice(r *http.Request) (*response, error) {
	version, choices, err := readChoices(r)
	if err != nil {
		return nil, err
	}
	c, err := a.app.PlanChoice(r.Context(), r.PathValue("id"), version, choices)
	if err != nil {
		return nil, err
	}
	return ok(toChoice(c))
}

func readChoices(r *http.Request) (version int64, choices []collection.ItemChoice, err error) {
	var body struct {
		Version int64 `json:"version"`
		Changes []struct {
			Item   *int64  `json:"item"`
			Path   *string `json:"path"`
			All    bool    `json:"all"`
			Q      string  `json:"q"`
			Choice string  `json:"choice"`
		} `json:"changes"`
	}
	err = readBody(r, &body)
	for _, c := range body.Changes {
		choices = append(choices, collection.ItemChoice{Item: c.Item, Path: c.Path, All: c.All, Names: c.Q, To: c.Choice})
	}
	return body.Version, choices, err
}

func toChoice(c *collection.Choice) Choice {
	return Choice{
		Version: c.Version, Now: ItemAmount(c.Now), Later: ItemAmount(c.Later), WasNowBytes: c.WasNow, TapesNeeded: c.TapesNeeded,
		Jobs: each(c.Jobs, same[int64]), RemovedJobs: each(c.RemovedJobs, same[int64]),
	}
}
