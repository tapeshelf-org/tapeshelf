package files

import (
	"context"
	"slices"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/restoring"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

// AsOfVM is what the restore of a folder as of a snapshot needs. The page Snapshots shows it
// with RestorePlan, and its button sends AsOf and Folder to RestoreHandler.Queue.
type AsOfVM struct {
	RestorePlanVM
	// Plan is nil if the restore is refused. Then RestorePlanVM says why.
	Plan   *restoring.Plan
	AsOf   string   // the time of the snapshot that counts, so that it stays this one
	Folder string   // the value of the field "folder"
	Bring  []string // the tapes that are in no drive, in the order of the job
}

// PlanAsOf asks for that. The files go into a folder of their own. id is that of the element.
func PlanAsOf(ctx context.Context, a PlanApp, id, collection, folder string, at, now time.Time) (AsOfVM, error) {
	ask := request{RestoreView: routes.RestoreView{AsOf: at.UTC().Format(time.RFC3339), Folders: []string{selectFolder(collection, folder)}}}
	d, err := plan(ctx, a, ask)
	if err != nil {
		return AsOfVM{}, err
	}
	vm := AsOfVM{RestorePlanVM: newPlan(d, now), Plan: d.plan, AsOf: ask.AsOf, Folder: ask.Folders[0]}
	vm.ID = id
	if d.plan == nil {
		return vm, nil
	}
	if d.plan.AsOf != nil {
		vm.AsOf = d.plan.AsOf.UTC().Format(time.RFC3339)
	}
	for _, on := range d.plan.Tapes {
		if !slices.Contains(d.plan.InDrive, on.Tape.ID) {
			vm.Bring = append(vm.Bring, on.Tape.ID)
		}
	}
	return vm, nil
}

// FolderField is a folder as the value of a field, and FolderOf the folder again.
func FolderField(path string) string { return fieldPath(path) }

func FolderOf(value string) string { return pathOf(value) }
