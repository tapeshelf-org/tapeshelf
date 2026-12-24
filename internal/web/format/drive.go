package format

import (
	"slices"
	"strings"

	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
)

// DriveModel names a drive in a sentence: "HP Ultrium 3000". It has the serial number if among has
// another drive of the same model.
func DriveModel(d drives.Drive, among []drives.Drive) string {
	model := func(d drives.Drive) string { return strings.TrimSpace(d.Vendor + " " + d.Model) }
	if slices.ContainsFunc(among, func(o drives.Drive) bool {
		return o.Serial != d.Serial && model(o) == model(d) && !o.Forgotten()
	}) {
		return strings.TrimSpace(model(d) + " " + d.Serial)
	}
	return model(d)
}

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
