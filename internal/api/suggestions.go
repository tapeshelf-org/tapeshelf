package api

import (
	"net/http"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
)

// Suggestion is a collection that tapeshelf suggests, one that came from a suggestion, or
// a guess for a folder, in JSON.
type Suggestion struct {
	ID     *string                `json:"id"` // null for a guess, which nobody can accept
	Action collection.GuessAction `json:"action"`
	Reason collection.Reason      `json:"reason"`
	// Folders are absolute paths. A guess has one.
	Folders  []string          `json:"folders"`
	Name     *string           `json:"name"` // null for a guess
	Kind     *collection.Kind  `json:"kind"` // null unless the action is create
	Archive  *ArchiveSettings  `json:"archive"`
	Snapshot *SnapshotSettings `json:"snapshot"`
	Photos   *PhotoSettings    `json:"photos"`
	AddTo    *string           `json:"add_to"`   // the id of a collection, for the action add
	Accepted *string           `json:"accepted"` // the id of the collection that came from it
	CanUndo  bool              `json:"can_undo"`
	Facts    SuggestionFacts   `json:"facts"`
}

// SuggestionFacts is what a suggestion goes by, in JSON.
type SuggestionFacts struct {
	Files            int64      `json:"files"`
	Bytes            int64      `json:"bytes"`
	NewestAt         *time.Time `json:"newest_at"` // null if no file has a date
	FilesLastMonth   int64      `json:"files_last_month"`
	FilesLastQuarter int64      `json:"files_last_quarter"`
	FilesLastYear    int64      `json:"files_last_year"`
	Images           int64      `json:"images"`
	Videos           int64      `json:"videos"`
	SmallFiles       int64      `json:"small_files"`
	Items            int64      `json:"items"`
	NewItems         int64      `json:"new_items"`
	ChangedItems     int64      `json:"changed_items"`
}

func toFacts(f collection.Facts) SuggestionFacts {
	facts := SuggestionFacts{
		Files: f.Files, Bytes: f.Bytes, FilesLastMonth: f.LastMonth, FilesLastQuarter: f.LastQuarter, FilesLastYear: f.LastYear,
		Images: f.Images, Videos: f.Videos, SmallFiles: f.Small, Items: f.Items, NewItems: f.NewItems, ChangedItems: f.ChangedItems,
	}
	if f.Newest > 0 {
		facts.NewestAt = new(time.Unix(f.Newest, 0).UTC())
	}
	return facts
}

func toSuggestion(s collection.Suggestion) Suggestion {
	return Suggestion{
		ID: &s.ID, Action: collection.GuessNew, Reason: s.Reason, Folders: each(s.Folders, same[string]), Name: &s.Name, Kind: &s.Kind,
		Archive: (*ArchiveSettings)(s.Settings.Archive), Snapshot: toSnapshotSettings(s.Settings.Snapshot), Photos: (*PhotoSettings)(s.Settings.Photos),
		Facts: toFacts(s.Facts),
	}
}

// listSuggestions has those that can be accepted, then those that are, and then the guesses
// for all other folders.
func (a *API) listSuggestions(r *http.Request) (*response, error) {
	all, err := a.app.Suggestions(r.Context())
	if err != nil {
		return nil, err
	}
	result := each(all.New, toSuggestion)
	for _, s := range all.Accepted {
		one := toSuggestion(s.Suggestion)
		one.Accepted, one.CanUndo = &s.Collection, s.CanUndo
		result = append(result, one)
	}
	for _, f := range all.Folders {
		if f.Suggestion != "" {
			continue
		}
		one := Suggestion{Action: f.Action, Reason: f.Reason, Folders: []string{f.Path}, Facts: toFacts(f.Facts)}
		if f.Kind != "" {
			one.Kind = &f.Kind
		}
		if f.To != "" {
			one.AddTo = &f.To
		}
		result = append(result, one)
	}
	return ok(result)
}

func (a *API) acceptSuggestion(r *http.Request) (*response, error) {
	c, isNew, err := a.app.AcceptSuggestion(r.Context(), r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	if isNew {
		return created(toCollection(*c))
	}
	return ok(toCollection(*c))
}

func (a *API) undoSuggestion(r *http.Request) (*response, error) {
	if err := a.app.UndoSuggestion(r.Context(), r.PathValue("id")); err != nil {
		return nil, err
	}
	return done()
}
