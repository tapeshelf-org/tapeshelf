package collections

import (
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// BackupNoteVM says that the backups of the catalog would go on tape with a folder, and has
// what helps: a button that leaves the folder out, or the way to its collection.
type BackupNoteVM struct {
	Title, Text string
	LeaveOut    *ui.Action
	Link        ui.Link
}

// BackupNotes are for the step Storage of the setup and for Settings › Catalog. dir is the
// folder in the settings, and target the fragment with the notes.
func BackupNotes(places []app.BackupPlace, dir, target string) []BackupNoteVM {
	var all []BackupNoteVM
	for _, p := range places {
		var vm BackupNoteVM
		if p.Another && !p.Chosen {
			vm.Title, vm.Text = copy.StorageAdvice(storage.HasBackups, copy.StorageFacts{Folder: p.Folder, Backups: dir})
		} else {
			vm.Title, vm.Text = copy.BackupsOnTape(p.Folder, p.Name, p.Chosen)
		}
		if p.Chosen {
			vm.Link = ui.Link{Label: copy.BackupsSettings, Href: routes.CollectionSettings(p.Collection)}
		} else {
			vm.LeaveOut = LeaveOutBtn(p.Folder, target)
		}
		all = append(all, vm)
	}
	return all
}
