package app

import "github.com/mikolajmikolajczyk/tapeshelf/internal/collection"

// What the setup says about its suggestions. App has none yet: tapeshelf-kys.9 makes them
// from the first scan, and the pages ask for them only where there are some.

// Suggestions are what tapeshelf proposes, and why.
type Suggestions struct {
	Collections []CollectionSuggestion // those that were not made by the user
	Folders     []FolderSuggestion     // for folders that belong to no collection
}

// CollectionSuggestion says why a collection is as it is.
type CollectionSuggestion struct {
	Collection string
	Reason     SuggestionReason
	Items      int64  // for GrowingItems: those that were added this year
	Like       string // for LikeAnother: the id of that collection
}

// FolderSuggestion is a guess for a folder.
type FolderSuggestion struct {
	Path   string
	Reason SuggestionReason
	// To is the id of the collection that fits. If it is empty, Kind is that of a new one,
	// and without both the folder is better left out.
	To   string
	Kind collection.Kind
}

// SuggestionReason is what the files of a folder look like.
type SuggestionReason string

const (
	GrowingItems   SuggestionReason = "growing_items"   // items are added, and old ones stay as they are
	LikeAnother    SuggestionReason = "like_another"    // the same as another collection
	SmallFiles     SuggestionReason = "small_files"     // many, and only new ones
	NewFolders     SuggestionReason = "new_folders"     // images, in a new folder each month
	OftenChanged   SuggestionReason = "often_changed"   // the files are edited
	ShortLived     SuggestionReason = "short_lived"     // many new files, and hardly an old one
	Quiet          SuggestionReason = "quiet"           // nothing has changed for long
	PartlyChanging SuggestionReason = "partly_changing" // one half changes, and the other does not
)
