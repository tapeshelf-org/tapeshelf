package events

// Event says that a resource changed. Its type says what happened, and its field
// is the id of the resource as in the API. An event without a field is about
// something that exists only once.
type Event interface {
	// Name is the name in the event streams, such as "job.updated".
	Name() string
}

// These are the events of docs/api.md, "Event stream".
type (
	// JobUpdated means that the state or the step of a job changed.
	JobUpdated struct{ Job int64 }
	// JobProgress is published through a Progress, at most once a second.
	JobProgress struct{ Job int64 }
	// QueueChanged means that jobs were added, removed or moved.
	QueueChanged struct{}
	// DriveUpdated carries the serial number of the drive.
	DriveUpdated struct{ Drive string }
	// TapeUpdated carries the number of the tape, such as "T007".
	TapeUpdated struct{ Tape string }
	// LabelLayoutUpdated carries the kind of label, "cartridge" or "case". A print
	// changes the layout too: it uses labels of the sheet.
	LabelLayoutUpdated struct{ Kind string }
	// PlacesChanged means that a place was added, changed or deleted.
	PlacesChanged struct{}
	// BlankTapesChanged means that there is another number of blank tapes on the shelf:
	// somebody has counted them, or one of them was formatted.
	BlankTapesChanged struct{}
	// CollectionUpdated carries the slug of the collection.
	CollectionUpdated struct{ Collection string }
	// SnapshotTaken means that a collection has a new snapshot, which is whole and on its tape.
	// It carries the slug of the collection.
	SnapshotTaken struct{ Collection string }
	// SummaryUpdated means that the exporter of a collection is being asked, or not any more,
	// or that some pictures of its entries were made.
	SummaryUpdated struct{ Collection string }
	// ScanProgress is published through a Progress, at most once a second.
	ScanProgress struct{}
	ScanDone     struct{}
	// PreviewsProgress says how far the previews are, when the work on them begins and
	// ends, and through a Progress in between.
	PreviewsProgress struct{}
	ProblemOpened    struct{ Problem int64 }
	ProblemResolved  struct{ Problem int64 }
	TripUpdated      struct{ Trip int64 }
	CatalogBackedUp  struct{}
	// SetupUpdated means that something changed that the setup shows: a check of the
	// storage, the order of the first archive, the list of what is left to do, or an own
	// folder or a mount under the storage folder that answers again.
	SetupUpdated struct{}
	// BufferUpdated means that a tape has waited for data, that the user has answered the
	// question whether a source needs a buffer, or that the staging folder answers again.
	BufferUpdated struct{}
	// SettingsUpdated means that somebody has changed a setting.
	SettingsUpdated struct{}
	// TokensChanged means that an API token was made or revoked.
	TokensChanged struct{}
)

func (JobUpdated) Name() string         { return "job.updated" }
func (JobProgress) Name() string        { return "job.progress" }
func (QueueChanged) Name() string       { return "queue.changed" }
func (DriveUpdated) Name() string       { return "drive.updated" }
func (TapeUpdated) Name() string        { return "tape.updated" }
func (LabelLayoutUpdated) Name() string { return "label_layout.updated" }
func (PlacesChanged) Name() string      { return "places.changed" }
func (BlankTapesChanged) Name() string  { return "blank_tapes.changed" }
func (CollectionUpdated) Name() string  { return "collection.updated" }
func (SnapshotTaken) Name() string      { return "snapshot.taken" }
func (SummaryUpdated) Name() string     { return "summary.updated" }
func (ScanProgress) Name() string       { return "scan.progress" }
func (ScanDone) Name() string           { return "scan.done" }
func (PreviewsProgress) Name() string   { return "previews.progress" }
func (ProblemOpened) Name() string      { return "problem.opened" }
func (ProblemResolved) Name() string    { return "problem.resolved" }
func (TripUpdated) Name() string        { return "trip.updated" }
func (CatalogBackedUp) Name() string    { return "catalog.backed_up" }
func (SetupUpdated) Name() string       { return "setup.updated" }
func (BufferUpdated) Name() string      { return "buffer.updated" }
func (SettingsUpdated) Name() string    { return "settings.updated" }
func (TokensChanged) Name() string      { return "tokens.changed" }
