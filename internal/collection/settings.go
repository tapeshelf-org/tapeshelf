package collection

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/pack"
	"github.com/tapeshelf-org/tapeshelf/internal/summary"
)

// Kind says how a collection is archived.
type Kind string

const (
	// Archive is for what is added and rarely changes, such as games.
	Archive Kind = "archive"
	// Snapshot freezes folders that change, again and again.
	Snapshot Kind = "snapshot"
	// Photos is Archive with previews that stay on the NAS.
	Photos Kind = "photos"
)

var kinds = []Kind{Archive, Snapshot, Photos}

// Settings are what can be set for one kind. The fields of other kinds are nil.
// The names in JSON are for the catalog. Keep them, or write a migration. A
// setting that is not there has its default, so a new one needs nothing.
type Settings struct {
	Archive  *ArchiveSettings  `json:"archive,omitempty"` // Archive and Photos
	Snapshot *SnapshotSettings `json:"snapshot,omitempty"`
	Photos   *PhotoSettings    `json:"photos,omitempty"`
	// Exporter is nil for a collection without one. Archive and Photos can have it.
	Exporter *ExporterSettings `json:"exporter,omitempty"`
}

// ArchiveSettings say what stays together and when a tape is written.
type ArchiveSettings struct {
	// ItemDepth is how many levels below a folder of the collection its items are.
	ItemDepth int `json:"item_depth"`
	// PackBelow is the size of a file from which on it is not packed, 0 for no
	// packs. A pack has up to PackMax bytes.
	PackBelow int64 `json:"pack_below_bytes"`
	PackMax   int64 `json:"pack_max_bytes"`
	// StartVolumeAt is how much must wait before a new volume begins.
	StartVolumeAt int64 `json:"start_volume_at_bytes"`
	// KeepOpenAbove is the free space with which a volume stays open.
	KeepOpenAbove int64 `json:"keep_open_above_bytes"`
	FillGaps      bool  `json:"fill_gaps"`
	// NewItems is what happens to an item that a scan finds: ItemsNow or ItemsLater.
	NewItems string `json:"new_items"`
}

const (
	// ItemsNow means that new items go on tape by themselves.
	ItemsNow = "now"
	// ItemsLater means that they wait until the user ticks them.
	ItemsLater = "later"
)

// SnapshotSettings say when and how a snapshot is taken.
type SnapshotSettings struct {
	EveryMonths int    `json:"every_months"`
	Mode        string `json:"mode"` // incremental or SnapshotFull
	// PreCommand runs before the folders are read. "" is none.
	PreCommand string `json:"pre_command"`
	// ChainTapes is how many tapes one chain may take, from 1 to MaxChainTapes. It has no effect
	// yet: a chain is always on one tape.
	ChainTapes int `json:"chain_tapes"`
}

// MaxChainTapes is the largest SnapshotSettings.ChainTapes. There is no "as many as needed": the
// snapshots of a chain without an end need its first tape for ever. It may only become larger.
const MaxChainTapes = 32

// PreviewSizes are the lengths that the longer side of a preview can have.
var PreviewSizes = []int{96, 160, 256, 400}

// PhotoSettings say which previews stay on the NAS.
type PhotoSettings struct {
	PreviewPx int    `json:"preview_px"`
	KeepLocal string `json:"keep_local"` // all, 10y, 5y, 1y or none
	SaveGPS   bool   `json:"save_gps"`
}

// ExporterSettings are for the program that says what the files are. See docs/exporters.md.
type ExporterSettings struct {
	Address string `json:"address"`
	// TimeLimit is how many minutes the whole answer may take, from 1 to 60.
	TimeLimit int   `json:"time_limit_minutes"`
	MaxBundle int64 `json:"max_bundle_bytes"`
}

// Time returns the time limit.
func (s ExporterSettings) Time() time.Duration { return time.Duration(s.TimeLimit) * time.Minute }

// Limits returns the limits for a bundle.
func (s ExporterSettings) Limits() summary.Limits {
	limits := summary.DefaultLimits()
	limits.Bytes = s.MaxBundle
	return limits
}

// Check returns an error for the user, whose fields begin with "exporter.".
func (s ExporterSettings) Check() error {
	if _, err := summary.At(s.Address); err != nil || len(s.Address) > maxAddress {
		return fault.Invalid("exporter.address", "must be an address without a password, such as http://films:8080.")
	}
	if s.TimeLimit < 1 || s.TimeLimit > 60 {
		return fault.Invalid("exporter.time_limit_minutes", "must be from 1 to 60.")
	}
	if s.MaxBundle < minBundle || s.MaxBundle > maxBundle {
		return fault.Invalid("exporter.max_bundle_bytes", fmt.Sprintf("must be from %d to %d.", int64(minBundle), int64(maxBundle)))
	}
	return nil
}

func defaultExporter() ExporterSettings {
	return ExporterSettings{TimeLimit: int(summary.DefaultTime / time.Minute), MaxBundle: summary.DefaultLimits().Bytes}
}

// The same with a nil field for what stays as it is.
type (
	ArchiveChanges struct {
		ItemDepth     *int
		PackBelow     *int64
		PackMax       *int64
		StartVolumeAt *int64
		KeepOpenAbove *int64
		FillGaps      *bool
		NewItems      *string
	}
	SnapshotChanges struct {
		EveryMonths *int
		Mode        *string
		PreCommand  *string
		ChainTapes  *int
	}
	PhotoChanges struct {
		PreviewPx *int
		KeepLocal *string
		SaveGPS   *bool
	}
	// ExporterChanges set the exporter of a collection, and add it if there is none.
	ExporterChanges struct {
		Remove    bool // and nothing else
		Address   *string
		TimeLimit *int
		MaxBundle *int64
	}
)

const (
	mib = 1 << 20
	gb  = 1_000_000_000

	maxPackBelow = pack.LargeFrom // larger files cannot share a pack
	minPackMax   = 256 * mib
	maxPackMax   = 4096 * mib
	maxThreshold = 100_000 * gb // more than any tape has
	maxCommand   = 4096
	maxAddress   = 500
	minBundle    = mib
	maxBundle    = 100 * gb
)

// defaults are the settings of a new collection.
func defaults(kind Kind) Settings {
	if kind == Snapshot {
		return Settings{Snapshot: &SnapshotSettings{EveryMonths: 3, Mode: "incremental", ChainTapes: 1}}
	}
	s := Settings{Archive: &ArchiveSettings{
		ItemDepth: 1, PackBelow: mib, PackMax: 1024 * mib, StartVolumeAt: 50 * gb, KeepOpenAbove: 50 * gb, FillGaps: true,
		NewItems: ItemsNow,
	}}
	if kind == Photos {
		s.Photos = &PhotoSettings{PreviewPx: 256, KeepLocal: "all"}
	}
	return s
}

// Defaults returns the settings that a new collection of a kind has if nobody says
// otherwise.
func Defaults(kind Kind) Settings { return defaults(kind) }

// SuggestedCopies is how many copies the user interface suggests for a collection of a kind.
// A new collection has 1 all the same, until somebody chooses more. An archive and photos may
// be all there is of their files, so 2 are suggested. A snapshot collection keeps the states of
// work that is still on the NAS, and its second copy is a chain of its own; it gets no suggestion.
func SuggestedCopies(kind Kind) int {
	if kind == Snapshot {
		return 1
	}
	return 2
}

// decode reads stored settings. What another kind has is dropped, so it also
// turns the settings of one kind into those of another.
func decode(kind Kind, stored string) (Settings, error) {
	s := defaults(kind)
	if stored == "" {
		return s, nil
	}
	// This changes only the fields that are stored.
	if err := json.Unmarshal([]byte(stored), &s); err != nil {
		return Settings{}, fmt.Errorf("decode the settings of a collection: %w", err)
	}
	if kind == Snapshot {
		s.Archive, s.Exporter = nil, nil
	} else {
		s.Snapshot = nil
	}
	if kind != Photos {
		s.Photos = nil
	}
	return s, nil
}

func (s Settings) encode() string {
	content, err := json.Marshal(s)
	if err != nil {
		panic(err) // it has only numbers, strings and booleans
	}
	return string(content)
}

// apply sets what a request has for the kind, and refuses what is for another one.
func (s *Settings) apply(kind Kind, set Changes) error {
	switch {
	case set.Archive != nil && s.Archive == nil:
		return fault.Invalid("archive", "is only for the kinds archive and photos.")
	case set.Snapshot != nil && s.Snapshot == nil:
		return fault.Invalid("snapshot", "is only for the kind snapshot.")
	case set.Photos != nil && s.Photos == nil:
		return fault.Invalid("photos", "is only for the kind photos.")
	case set.Exporter != nil && !set.Exporter.Remove && kind == Snapshot:
		return fault.Invalid("exporter", "is only for the kinds archive and photos.")
	}
	if to, from := s.Archive, set.Archive; from != nil {
		replace(&to.ItemDepth, from.ItemDepth)
		replace(&to.PackBelow, from.PackBelow)
		replace(&to.PackMax, from.PackMax)
		replace(&to.StartVolumeAt, from.StartVolumeAt)
		replace(&to.KeepOpenAbove, from.KeepOpenAbove)
		replace(&to.FillGaps, from.FillGaps)
		replace(&to.NewItems, from.NewItems)
		if err := to.check(); err != nil {
			return err
		}
	}
	if to, from := s.Snapshot, set.Snapshot; from != nil {
		replace(&to.EveryMonths, from.EveryMonths)
		replace(&to.Mode, from.Mode)
		replace(&to.PreCommand, from.PreCommand)
		replace(&to.ChainTapes, from.ChainTapes)
		if err := to.check(); err != nil {
			return err
		}
	}
	if to, from := s.Photos, set.Photos; from != nil {
		replace(&to.PreviewPx, from.PreviewPx)
		replace(&to.KeepLocal, from.KeepLocal)
		replace(&to.SaveGPS, from.SaveGPS)
		if err := to.check(); err != nil {
			return err
		}
	}
	switch from := set.Exporter; {
	case from == nil:
	case from.Remove:
		s.Exporter = nil
	default:
		to := defaultExporter()
		if s.Exporter != nil {
			to = *s.Exporter
		}
		if from.Address != nil {
			to.Address = strings.TrimSpace(*from.Address)
		}
		replace(&to.TimeLimit, from.TimeLimit)
		replace(&to.MaxBundle, from.MaxBundle)
		if err := to.Check(); err != nil {
			return err
		}
		s.Exporter = &to
	}
	return nil
}

func replace[T any](value, with *T) {
	if with != nil {
		*value = *with
	}
}

func (s ArchiveSettings) check() error {
	between := func(field string, value, least, most int64) error {
		if value < least || value > most {
			return fault.Invalid(field, fmt.Sprintf("must be from %d to %d.", least, most))
		}
		return nil
	}
	for _, err := range []error{
		between("archive.item_depth", int64(s.ItemDepth), 1, 3),
		between("archive.pack_below_bytes", s.PackBelow, 0, maxPackBelow),
		between("archive.pack_max_bytes", s.PackMax, minPackMax, maxPackMax),
		between("archive.start_volume_at_bytes", s.StartVolumeAt, 0, maxThreshold),
		between("archive.keep_open_above_bytes", s.KeepOpenAbove, 0, maxThreshold),
	} {
		if err != nil {
			return err
		}
	}
	if s.NewItems != ItemsNow && s.NewItems != ItemsLater {
		return fault.Invalid("archive.new_items", "must be now or later.")
	}
	return nil
}

// newItemsLater says whether a new item is kept for later. A snapshot has the state of
// everything.
func (s Settings) newItemsLater() bool { return s.Archive != nil && s.Archive.NewItems == ItemsLater }

func (s SnapshotSettings) check() error {
	switch {
	case !slices.Contains([]int{1, 3, 6}, s.EveryMonths):
		return fault.Invalid("snapshot.every_months", "must be 1, 3 or 6.")
	case s.Mode != "incremental" && s.Mode != SnapshotFull:
		return fault.Invalid("snapshot.mode", "must be incremental or full.")
	case len(s.PreCommand) > maxCommand || strings.ContainsAny(s.PreCommand, "\x00\r\n"):
		return fault.Invalid("snapshot.pre_command", "must be one line with at most 4096 bytes.")
	case s.ChainTapes < 1 || s.ChainTapes > MaxChainTapes:
		return fault.Invalid("snapshot.chain_tapes", fmt.Sprintf("must be a whole number from 1 to %d.", MaxChainTapes))
	}
	return nil
}

func (s PhotoSettings) check() error {
	switch {
	case !slices.Contains(PreviewSizes, s.PreviewPx):
		return fault.Invalid("photos.preview_px", "must be 96, 160, 256 or 400.")
	case !slices.Contains([]string{"all", "10y", "5y", "1y", "none"}, s.KeepLocal):
		return fault.Invalid("photos.keep_local", "must be all, 10y, 5y, 1y or none.")
	}
	return nil
}
