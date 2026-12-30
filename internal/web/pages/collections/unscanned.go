package collections

import (
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	jobspage "github.com/tapeshelf-org/tapeshelf/internal/web/pages/jobs"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// UnscannedVM says that the numbers of some collections are missing, because no scan has
// looked into their folders since somebody has added them.
type UnscannedVM struct {
	Text string // "" if nothing is missing
	Scan *ui.Action
}

// NewUnscanned makes the note for a page. target is the id of the fragment that has it. While a
// scan runs, there is none: RunningVM says what it does.
func NewUnscanned(all []collection.Collection, status scan.Status, target string) UnscannedVM {
	names := unscannedNames(all)
	if names == "" || status.State != scan.Idle {
		return UnscannedVM{}
	}
	return UnscannedVM{
		Text: copy.CollectionsUnscanned(names),
		Scan: &ui.Action{Label: copy.DataScanNow, URL: routes.Scan(), Target: "#" + target},
	}
}

// unscannedNames are the collections with a folder that no scan has looked into, or "".
func unscannedNames(all []collection.Collection) string {
	var names []string
	for _, c := range all {
		if c.State != collection.Stopped && Unscanned(c) {
			names = append(names, c.Name)
		}
	}
	if n := len(names); n > shownVolumeNames {
		names = append(names[:shownVolumeNames:shownVolumeNames], copy.CollectionsOthers(format.Count(n-shownVolumeNames), n-shownVolumeNames == 1))
	}
	if len(names) == 0 {
		return ""
	}
	return copy.And(names...)
}

// Unscanned says whether the next scan will count files of a collection for the first time.
// A cloud mount is not among them, because only a scan that asks for it looks there.
func Unscanned(c collection.Collection) bool { return jobspage.Unscanned(c) }
