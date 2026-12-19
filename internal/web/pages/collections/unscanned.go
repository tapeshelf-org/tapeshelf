package collections

import (
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/scan"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/format"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
)

// UnscannedVM says that the numbers of some collections are missing, because no scan has
// looked into their folders since somebody has added them.
type UnscannedVM struct {
	Text string // "" if nothing is missing
	Scan *ui.Action
}

// NewUnscanned makes the note for a page. target is the id of the fragment that has it.
func NewUnscanned(all []collection.Collection, status scan.Status, target string) UnscannedVM {
	var names []string
	for _, c := range all {
		if c.State != collection.Stopped && Unscanned(c) {
			names = append(names, c.Name)
		}
	}
	switch n := len(names); {
	case n == 0:
		return UnscannedVM{}
	case n > shownVolumeNames:
		names = append(names[:shownVolumeNames:shownVolumeNames], copy.CollectionsOthers(format.Count(n-shownVolumeNames), n-shownVolumeNames == 1))
	}
	if status.State != scan.Idle {
		return UnscannedVM{Text: copy.CollectionsScanning(copy.And(names...))}
	}
	return UnscannedVM{
		Text: copy.CollectionsUnscanned(copy.And(names...)),
		Scan: &ui.Action{Label: copy.DataScanNow, URL: routes.Scan(), Target: "#" + target},
	}
}

// Unscanned says whether the next scan will count files of a collection for the first time.
// A cloud mount is not among them, because only a scan that asks for it looks there.
func Unscanned(c collection.Collection) bool {
	return slices.ContainsFunc(c.Folders, func(f collection.Folder) bool { return f.Size == nil && f.MountKind != storage.Cloud })
}
