package format

import (
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
)

// DriveModel names a drive in a sentence, as the title of a job about it does. It is drives.Model.
func DriveModel(d drives.Drive, among []drives.Drive) string { return drives.Model(d, among) }

// DriveName is what every page and every notification calls a drive: "HP Ultrium 3000 · LTO-5 in
// workshop". It is DriveModel with the generation, and with the computer if the drive is in another
// one.
func DriveName(d drives.Drive, among []drives.Drive) string {
	name := DriveModel(d, among)
	if d.Generation > 0 {
		name = copy.JobDriveName(name, Generation(d.Generation))
	}
	if d.Computer != "" {
		name = copy.JobDriveOn(name, d.Computer)
	}
	return name
}
