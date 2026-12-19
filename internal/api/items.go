package api

import (
	"net/http"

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
	Item   *Item          `json:"item"`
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

func toItemEntry(e collection.ItemEntry) (result ItemEntry) {
	if e.Item != nil {
		result.Item = new(toItem(*e.Item))
	}
	if f := e.Folder; f != nil {
		result.Folder = &FolderOfItems{
			Path: e.Path, SizeBytes: f.Bytes, Files: f.Files, Items: f.Items,
			Now: ItemAmount{f.WaitingItems, f.WaitingBytes}, Later: ItemAmount{f.LaterItems, f.LaterBytes},
		}
	}
	return result
}

func (a *API) listCollectionItems(r *http.Request) (*response, error) {
	page, err := readPage(r)
	if err != nil {
		return nil, err
	}
	query := r.URL.Query()
	items, err := a.app.CollectionItems(r.Context(), r.PathValue("id"), collection.ItemFilter{
		Folder: query.Get("path"), Show: catalog.Show(query.Get("show")), Names: query.Get("q"),
	}, page)
	if err != nil {
		return nil, err
	}
	return okPage(items, toItemEntry)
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
