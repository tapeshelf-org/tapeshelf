package collection

import (
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
)

// This file has the rules by which tapeshelf guesses what a folder is. They see only what a
// scan has measured: how many files there are, how old and how large, with which
// extensions, and how that is spread over the folders inside. docs/product.md,
// "Suggestions", explains them to the user, and internal/web/copy has a sentence for each.

// Reason is the rule that a folder fits, or what keeps all of them from saying something.
type Reason string

const (
	// ShortLived: much is new, and hardly anything stays. Leave it out.
	ShortLived Reason = "short_lived"
	// Pictures: mostly images, with or without videos.
	Pictures Reason = "pictures"
	// SmallFiles: very many small files that nobody touches again.
	SmallFiles Reason = "small_files"
	// GrowingItems: new folders or large files arrive, and the old ones stay as they are.
	GrowingItems Reason = "growing_items"
	// Quiet: nothing has changed for a year.
	Quiet Reason = "quiet"
	// OftenChanged: people work in it.
	OftenChanged Reason = "often_changed"
	// SmallFolders: several folders for which one of the rules above suggests the same kind,
	// and of which each is too small for a tape of its own.
	SmallFolders Reason = "small_folders"

	// The next ones say little, so an Archive is only a guess: it keeps every file as it is.

	// Replaced: large files arrive all the time, and hardly any is old, as if new ones took the
	// place of old ones. An archive of such a folder fills one tape after another.
	Replaced Reason = "replaced"
	// PartlyChanging: a part is old and another one is not.
	PartlyChanging Reason = "partly_changing"
	// FewFiles: too few files to conclude anything.
	FewFiles Reason = "few_files"
	// SameDate: all files are from the last weeks, as after a copy that has not kept the
	// dates.
	SameDate Reason = "same_date"
	// Unclear: no rule fits.
	Unclear Reason = "unclear"

	// The last two say why there is no guess.

	// Mixed: it only wraps everything else, so the folders in it have their own guesses.
	Mixed Reason = "mixed"
	// NotScanned: no scan has looked into it.
	NotScanned Reason = "not_scanned"
)

// GuessAction is what tapeshelf would do with a folder.
type GuessAction string

const (
	GuessNew      GuessAction = "create"    // a new collection of the kind
	GuessAdd      GuessAction = "add"       // to a collection that exists
	GuessLeaveOut GuessAction = "leave_out" // it does not belong on tape
	GuessNothing  GuessAction = "none"      // the numbers do not say it
)

// conclusions has what follows from each rule. A reason that is missing has GuessNothing.
var conclusions = map[Reason]conclusion{
	ShortLived:     {action: GuessLeaveOut, clear: true},
	Pictures:       {action: GuessNew, kind: Photos, clear: true},
	SmallFiles:     {action: GuessNew, kind: Archive, clear: true},
	GrowingItems:   {action: GuessNew, kind: Archive, clear: true},
	Quiet:          {action: GuessNew, kind: Archive, clear: true},
	OftenChanged:   {action: GuessNew, kind: Snapshot, clear: true},
	Replaced:       {action: GuessNew, kind: Archive},
	PartlyChanging: {action: GuessNew, kind: Archive},
	FewFiles:       {action: GuessNew, kind: Archive},
	SameDate:       {action: GuessNew, kind: Archive},
	Unclear:        {action: GuessNew, kind: Archive},
}

type conclusion struct {
	action GuessAction
	kind   Kind
	clear  bool // otherwise it is only a guess
}

// The limits of the rules.
const (
	// fewFiles is how many files there must be. Below that, one file more or less would
	// change the answer.
	fewFiles = 10
	// fewToLeaveOut is the same for the only guess after which nothing is on tape.
	fewToLeaveOut = 50
	// manySmall is from where on small files are a burden for the index of LTFS and for the
	// speed of the drive.
	manySmall = 10_000
	// seldomEdited is the mean size from which on files are rather replaced than edited.
	seldomEdited = 16 << 20
	// aFewOld is how many old folders there must be to say that they stay as they are.
	aFewOld = 5
	// oneChain is what a suggested snapshot collection can have at most. A new collection has one
	// tape for a chain, so a full copy and the changes after it have to fit on one tape. It stays the
	// limit for a suggestion although the setting ChainTapes can be higher. This is right for the smallest tape that LTFS can
	// use, LTO-5 with 1.5 TB, because the guess must not depend on which drive is connected at
	// this moment. Who has larger tapes can choose a snapshot for more.
	oneChain = 1000 * gb
	// ownTape is the size from which on a folder is large enough for tapes of its own. Each
	// collection needs them, so smaller folders share one.
	ownTape = 200 * gb
	// largeItem is the size above which items are better one level further down. An item is
	// never split, so large ones leave a part of each tape empty.
	largeItem = 200 * gb
	// photoSize is the mean size of images from which on they are photos. The covers and icons
	// that lie next to a database are smaller.
	photoSize = 512 << 10
	// muchUnpacked is how many files a collection can have on tape one by one.
	muchUnpacked = 100_000
)

// drawn and photographed are images: what programs and web sites have, and what cameras and
// scanners make. companions lie next to an image and belong to it, so they say nothing.
var (
	drawn        = []string{".png", ".gif", ".webp", ".avif", ".bmp"}
	photographed = []string{
		".jpg", ".jpeg", ".heic", ".heif", ".tif", ".tiff",
		".dng", ".nef", ".nrw", ".cr2", ".cr3", ".crw", ".arw", ".raf", ".orf", ".rw2", ".pef", ".srw",
	}
	videos     = []string{".mp4", ".mov", ".m4v", ".avi", ".mkv", ".mts", ".m2ts", ".3gp", ".mpg", ".mpeg", ".wmv", ".webm"}
	companions = []string{".xmp", ".aae", ".thm"}
)

// Facts are what the rules look at. The names in JSON are for the catalog.
type Facts struct {
	catalog.Amount
	// Newest is when the last file was changed, in Unix seconds, or 0 if nobody knows.
	Newest int64 `json:"newest"`
	// How many files were changed in the last 30 days, 90 days and year.
	LastMonth   int64 `json:"last_month"`
	LastQuarter int64 `json:"last_quarter"`
	LastYear    int64 `json:"last_year"`

	// Images, Videos and Small count files. Small are those below 1 MB.
	Images int64 `json:"images"`
	Videos int64 `json:"videos"`
	Small  int64 `json:"small"`

	// Items are the folders directly inside and the large files next to them. They are 0 if
	// the folder is so far down that its folders are not counted one by one.
	Items int64 `json:"items"`
	// NewItems are those in which everything is from the last year.
	NewItems int64 `json:"new_items"`
	// ChangedItems are older, and something in them is from the last year. In WorkedOn it is
	// even from the last 90 days.
	ChangedItems int64 `json:"changed_items"`
	WorkedOn     int64 `json:"worked_on"`
}

// OldItems are those that were there a year ago.
func (f Facts) OldItems() int64 { return f.Items - f.NewItems }

func (f *Facts) add(b Facts) {
	f.Amount.Add(b.Amount)
	f.Newest = max(f.Newest, b.Newest)
	for to, n := range map[*int64]int64{
		&f.LastMonth: b.LastMonth, &f.LastQuarter: b.LastQuarter, &f.LastYear: b.LastYear, &f.Images: b.Images, &f.Videos: b.Videos, &f.Small: b.Small,
		&f.Items: b.Items, &f.NewItems: b.NewItems, &f.ChangedItems: b.ChangedItems, &f.WorkedOn: b.WorkedOn,
	} {
		*to += n
	}
}

// measured is a folder with the folders directly in it, as one scan has seen them.
type measured struct {
	catalog.FolderStats
	inside []*measured
}

// changedWithin adds up the files of the first groups of catalog.AgeLimits.
func changedWithin(f catalog.FolderStats, limit time.Duration) (sum catalog.Amount) {
	for i, l := range catalog.AgeLimits {
		if l <= limit {
			sum.Add(f.Ages[i])
		}
	}
	return sum
}

// smallerThan is the same for catalog.SizeLimits.
func smallerThan(f catalog.FolderStats, limit int64) (sum catalog.Amount) {
	for i, l := range catalog.SizeLimits {
		if l <= limit {
			sum.Add(f.Sizes[i])
		}
	}
	return sum
}

const (
	month   = 30 * 24 * time.Hour
	quarter = 90 * 24 * time.Hour
	year    = 365 * 24 * time.Hour
)

// facts adds up what the rules need.
func (m *measured) facts() Facts {
	f := Facts{
		Amount: m.Amount, Newest: m.Newest, LastMonth: changedWithin(m.FolderStats, month).Files,
		LastQuarter: changedWithin(m.FolderStats, quarter).Files, LastYear: changedWithin(m.FolderStats, year).Files,
		Small: smallerThan(m.FolderStats, 1<<20).Files,
	}
	for kind, a := range m.Kinds {
		switch {
		case slices.Contains(drawn, kind), slices.Contains(photographed, kind):
			f.Images += a.Files
		case slices.Contains(videos, kind):
			f.Videos += a.Files
		}
	}
	if levels(m.Path) >= catalog.StatsDepth {
		return f
	}
	loose, looseNew := m.Amount, f.LastYear
	for _, in := range m.inside {
		recent := changedWithin(in.FolderStats, year).Files
		loose.Files, loose.Bytes, looseNew = loose.Files-in.Files, loose.Bytes-in.Bytes, looseNew-recent
		if in.Files == 0 {
			continue
		}
		f.Items++
		switch {
		case recent == in.Files:
			f.NewItems++
		case recent > 0:
			f.ChangedItems++
			if changedWithin(in.FolderStats, quarter).Files > 0 {
				f.WorkedOn++
			}
		}
	}
	// A file that is new could as well be an old one that somebody has edited. That is
	// unlikely for large ones, unless it goes for most of them, as for the disks of virtual
	// machines.
	if loose.Files > 0 && loose.Bytes/loose.Files >= seldomEdited && looseNew*2 <= loose.Files {
		f.Items += loose.Files
		f.NewItems += looseNew
	}
	return f
}

// untouched says that the old folders stay as they are. One of them may change, because the
// folder of a year is half old and half new for months.
func (f Facts) untouched() bool {
	if f.Items == 0 {
		return f.LastYear*10 <= f.Files
	}
	return f.ChangedItems*10 <= f.OldItems() || f.ChangedItems == 1 && f.OldItems() >= aFewOld
}

// rules are asked in this order, and the first one that fits decides.
var rules = []struct {
	reason Reason
	fits   func(m *measured, f Facts) bool
}{
	{FewFiles, func(_ *measured, f Facts) bool { return f.Files < fewFiles }},
	{ShortLived, shortLived},
	{Pictures, pictures},
	{SameDate, func(_ *measured, f Facts) bool { return f.LastMonth*100 >= f.Files*95 }},
	{SmallFiles, func(_ *measured, f Facts) bool {
		return f.Files >= manySmall && f.Small*10 >= f.Files*8 && f.untouched()
	}},
	{GrowingItems, func(_ *measured, f Facts) bool { return f.NewItems > 0 && f.OldItems() >= aFewOld && f.untouched() }},
	{Quiet, func(_ *measured, f Facts) bool { return f.LastYear*100 <= f.Files }},
	{OftenChanged, func(_ *measured, f Facts) bool { return f.Bytes <= oneChain && oftenChanged(f) }},
	{Replaced, replaced},
	{PartlyChanging, func(_ *measured, f Facts) bool { return (f.Files-f.LastYear)*4 >= f.Files }},
}

// judge returns the first rule that a folder fits.
func judge(m *measured) (Reason, Facts) {
	f := m.facts()
	for _, r := range rules {
		if r.fits(m, f) {
			return r.reason, f
		}
	}
	return Unclear, f
}

// shortLived wants files in both of the last two groups of age. If all are from the same
// weeks, they were more likely copied here at once.
func shortLived(m *measured, f Facts) bool {
	recent := changedWithin(m.FolderStats, quarter)
	before := f.LastQuarter - f.LastMonth
	return f.Files >= fewToLeaveOut && recent.Files*10 >= f.Files*9 && recent.Bytes*10 >= f.Bytes*9 && f.LastMonth*10 >= f.Files && before*10 >= f.Files
}

// replaced looks for large files of which half are from the last 90 days and hardly any is
// older than a year.
func replaced(m *measured, f Facts) bool {
	recent := changedWithin(m.FolderStats, year)
	return f.Files >= fewToLeaveOut && f.Bytes/f.Files >= seldomEdited && f.LastMonth*10 >= f.Files && f.LastQuarter*2 >= f.Files &&
		recent.Files*10 >= f.Files*9 && recent.Bytes*10 >= f.Bytes*9
}

// pictures looks at more than the extensions: icons of a program are tiny, the covers of a
// database are small or drawn, posters lie next to films of several gigabytes, and the images
// of a web site are worked on.
func pictures(m *measured, f Facts) bool {
	files := f.Files
	for _, kind := range companions {
		files -= m.Kinds[kind].Files
	}
	var photos catalog.Amount
	for _, kind := range photographed {
		photos.Add(m.Kinds[kind])
	}
	media, films := f.Images+f.Videos, m.Sizes[len(m.Sizes)-1].Bytes
	return media*10 >= files*8 && photos.Files*2 >= f.Images && photos.Bytes >= photos.Files*photoSize && f.Images*2 >= media && m.Sizes[0].Files*2 <= f.Files && films*2 <= f.Bytes && !oftenChanged(f)
}

// oftenChanged looks for old files that have new ones beside them. Only new ones would mean
// that the folder grows, and large ones are hardly ever edited.
func oftenChanged(f Facts) bool {
	old := f.Files - f.LastYear
	if old*10 < f.Files || f.Bytes/max(f.Files, 1) >= seldomEdited {
		return false
	}
	return f.LastQuarter*2 >= f.Files || f.OldItems() >= 3 && f.WorkedOn*2 >= f.OldItems()
}

// suggestedSettings are those of a collection for some folders. What no measurement says
// anything about has its default.
func suggestedSettings(kind Kind, folders []*measured) Settings {
	s := defaults(kind)
	if s.Archive == nil {
		return s
	}
	var all catalog.FolderStats
	s.Archive.ItemDepth = maxDepth
	for _, m := range folders {
		all.Amount.Add(m.Amount)
		for i, a := range m.Ages {
			all.Ages[i].Add(a)
		}
		for i, a := range m.Sizes {
			all.Sizes[i].Add(a)
		}
		s.Archive.ItemDepth = min(s.Archive.ItemDepth, suggestedDepth(m))
	}
	s.Archive.PackBelow = suggestedPack(all)
	s.Archive.StartVolumeAt = suggestedStart(all)
	return s
}

const maxDepth = 3

// suggestedDepth goes down while the items would be too large.
func suggestedDepth(m *measured) int {
	depth, level := 1, m.inside
	for ; depth < maxDepth; depth++ {
		if !slices.ContainsFunc(level, func(in *measured) bool { return in.Bytes > largeItem }) {
			break
		}
		// One level further down, every file that lies directly in one of these folders is an
		// item of its own, and such a file is never packed. That is right for large files and
		// bad for thousands of small ones. At the last level, nobody knows where the files are.
		var small, loose, files int64
		var next []*measured
		for _, in := range level {
			small += smallerThan(in.FolderStats, 1<<20).Files
			files, loose = files+in.Files, loose+in.Files
			for _, deeper := range in.inside {
				loose -= deeper.Files
			}
			next = append(next, in.inside...)
		}
		if small >= 1000 && loose*10 > files {
			break
		}
		level = next
	}
	return depth
}

// suggestedPack turns packs off where there is nothing to pack, and packs larger files too
// if there are very many of them.
func suggestedPack(f catalog.FolderStats) int64 {
	small, medium := smallerThan(f, 1<<20).Files, smallerThan(f, maxPackBelow).Files
	switch {
	case medium-small >= muchUnpacked:
		return maxPackBelow
	case small < 1000:
		return 0
	}
	return mib
}

// suggestedStart wants a new volume to begin about twice a year, going by how much the last
// year has brought. There must be enough for the first volume in any case.
func suggestedStart(f catalog.FolderStats) int64 {
	aYear := changedWithin(f, year).Bytes
	for _, at := range []int64{200 * gb, 50 * gb} {
		if f.Bytes >= at && aYear/2 >= at {
			return at
		}
	}
	if f.Bytes >= 10*gb {
		return 10 * gb
	}
	return 0
}
