package files

import (
	"context"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/collection/restoring"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

// AsOfVM is what the restore of a folder as of a snapshot needs. The page Snapshots shows it
// with RestorePlan, and its button sends AsOf and Folder to RestoreHandler.Queue.
type AsOfVM struct {
	RestorePlanVM
	// Plan is nil if the restore is refused. Then RestorePlanVM says why.
	Plan   *restoring.Plan
	AsOf   string   // the time of the snapshot that counts, so that it stays this one
	Folder string   // the value of the field "folder"
	Bring  []string // the tapes to insert, in the order of the job
	// OnlyDamaged means that there is only the button of Damaged.
	OnlyDamaged bool
}

// PlanAsOf asks for that. The files go into a folder of their own. id is that of the element,
// and target the place for what is wrong when somebody presses the button.
func PlanAsOf(ctx context.Context, a PlanApp, id, target, collection, folder string, at, now time.Time) (AsOfVM, error) {
	ask := request{RestoreView: routes.RestoreView{AsOf: at.UTC().Format(time.RFC3339), Folders: []string{selectFolder(collection, folder)}}}
	d, err := plan(ctx, a, ask)
	if err != nil {
		return AsOfVM{}, err
	}
	vm := AsOfVM{RestorePlanVM: newPlan(d, now), Plan: d.plan, AsOf: ask.AsOf, Folder: ask.Folders[0], OnlyDamaged: d.damaged}
	vm.ID = id
	if d.plan == nil {
		return vm, nil
	}
	if d.plan.AsOf != nil {
		vm.AsOf = d.plan.AsOf.UTC().Format(time.RFC3339)
	}
	if vm.Damaged != nil {
		vm.Damaged.Queue.Target, vm.Damaged.Fields = target, [][2]string{{"as_of", vm.AsOf}, {"folder", vm.Folder}}
	}
	vm.Bring = bring(d.plan)
	return vm, nil
}

// FolderField is a folder as the value of a field, and FolderOf the folder again.
func FolderField(path string) string { return fieldPath(path) }

func FolderOf(value string) string { return pathOf(value) }
