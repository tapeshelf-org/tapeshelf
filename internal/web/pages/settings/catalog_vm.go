package settings

import (
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/collections"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

const (
	fieldPrefix = "numbering.prefix"
	fieldDigits = "numbering.digits"
	fieldCopies = "numbering.copy_scheme"

	fieldBackupDir  = "catalog.backup_dir"
	fieldBackupKeep = "catalog.backup_keep"

	fieldScanAt = "scan.at"
	fieldChecks = "checks.every_months"
)

type CatalogPageVM struct {
	Frame  FrameVM
	Form   templ.Component
	Dialog *DeleteVM // nil unless the address is that of the dialog
	// LeftOut is the fragment collections.LeftOutID. It is outside of the form, which has no
	// place for a form of its own.
	LeftOut templ.Component
}

// CatalogVM is the form.
type CatalogVM struct {
	SaveURL, Version, Saved string

	Facts string
	Kept  []KeptVM

	Prefix, Digits FieldVM
	Copies         SelectVM
	CopiesLock     LockVM
	Next           library.Upcoming
	NextProblem    string // in place of Next

	Backup    BackupVM
	Dir, Keep FieldVM
	// BackupsOnTape are the folders with which the backups would go on tape.
	BackupsOnTape []collections.BackupNoteVM

	ScanAt   SelectVM
	ScanLock LockVM
	Checks   FieldVM

	Previews PreviewsVM
}

// PreviewsVM is the box about the previews of all collections.
type PreviewsVM struct {
	Rows []PreviewVM
	// The file with all previews, if there are any, and the collections without.
	Total, File     string
	SummaryPictures []KeyVM
	Others          string
}

// DeleteVM is the dialog that deletes the previews of a collection.
type DeleteVM struct {
	Dialog   ui.DialogProps
	ID       string // of the part that the button replaces
	Go, Stay string // how many, or empty for none
	Why      string // nothing can be deleted
	Delete   ui.Action
}

// KeptVM is a row of what tapeshelf keeps about a file.
type KeptVM struct {
	Name, Example, Where string
	Previews             bool
	Tick                 TickVM // without a name, the fact is always kept
}

// BackupVM is the state of the backups.
type BackupVM struct {
	File, Size       string // of the catalog
	Dir, Kept        string
	Last, Name, Next string
	Files            string // how many are in the folder; empty if nobody knows
	Newest           BackupFileVM
	OlderFiles       string // how many Older has
	Older            []BackupFileVM
	Runs             bool
	Failed           string
	Unreadable, Same bool
	Now              ui.Action
}

// BackupFileVM is a backup that can be downloaded.
type BackupFileVM struct{ Made, Name, Size, URL string }

// KeyVM is a line with a name and a value.
type KeyVM struct{ Name, Value string }

// PreviewVM is a collection with previews.
type PreviewVM struct {
	Name, Href, Size, Kept, Uses string
	ActionURL                    string // deletes them; empty if there are none
	Delete                       ui.DialogBtnProps
}

func keeping(c config.CatalogSettings) map[string]config.Setting[bool] {
	return map[string]config.Setting[bool]{
		"catalog.keep_owner": c.KeepOwner, "catalog.keep_mime": c.KeepMime, "catalog.keep_xattrs": c.KeepXattrs,
	}
}

func newCatalog(s config.Settings, e entry, status app.CatalogStatus, now time.Time) CatalogVM {
	n, c := s.Numbering, s.Catalog
	vm := CatalogVM{
		SaveURL: routes.SettingsChange(), Version: versionOf(s, catalogPlaces), Saved: e.saved,
		Facts: copy.SettingsKeptFacts(format.CountOf(status.Files, "file", "files"), format.Bytes(status.Bytes)),

		Prefix:     newField(catalogID, fieldPrefix, copy.SettingsNumbersPrefix, "", n.Prefix, e),
		Digits:     newNumber(catalogID, fieldDigits, copy.SettingsNumbersDigits, n.Digits, e),
		Copies:     newCopies(n, e),
		CopiesLock: LockVM{n.CopyScheme.EnvVar},

		Backup: newBackup(status, now),
		Dir:    newField(catalogID, fieldBackupDir, copy.SettingsBackupFolder, "", c.BackupDir, e),
		Keep:   newNumber(catalogID, fieldBackupKeep, copy.SettingsBackupKeep, c.BackupKeep, e),

		ScanAt: newScanAt(s.Scan.At, e), ScanLock: LockVM{s.Scan.At.EnvVar},
		Checks: newNumber(catalogID, fieldChecks, copy.SettingsCheckEvery, s.Checks.EveryMonths, e),
	}
	switches := keeping(c)
	for _, row := range copy.SettingsKeptRows {
		one := KeptVM{Name: row.Name, Example: row.Example, Where: copy.SettingsKeptCatalog, Previews: row.Previews}
		if row.Tape {
			one.Where = copy.SettingsKeptTape
		}
		if row.Setting != "" {
			one.Tick = newTick(row.Setting, copy.SettingsKeptTick(row.Name), switches[row.Setting], e)
		}
		vm.Kept = append(vm.Kept, one)
	}
	return vm
}

// newScanAt is a time of the day, or "off".
func newScanAt(setting config.Setting[string], e entry) SelectVM {
	vm := newTimes(fieldScanAt, copy.SettingsScanAt, setting, e.typed, e.wrong)
	vm.ID = fieldID(catalogID, "scan.scan_at")
	vm.Options = slices.DeleteFunc(vm.Options, func(o OptionVM) bool { return o.Value == config.Off })
	value := setting.Value
	if again := e.typed.Get(fieldScanAt); again != "" && !vm.Locked {
		value = again
	}
	vm.Options = append(vm.Options, OptionVM{Value: config.Off, Label: copy.SettingsScanOff, Selected: value == config.Off})
	return vm
}

func newCopies(n config.NumberingSettings, e entry) SelectVM {
	vm := SelectVM{
		ID: fieldID(catalogID, fieldCopies), Name: fieldCopies, Label: copy.SettingsNumbersCopies,
		Error: e.wrong[fieldCopies], Locked: n.CopyScheme.Source == config.FromEnv,
	}
	value := n.CopyScheme.Value
	if again := e.typed.Get(fieldCopies); again != "" && !vm.Locked {
		value = again
	}
	// Tape 6 is the one on the mockup.
	example := fmt.Sprintf("%s%0*d", n.Prefix.Value, n.Digits.Value, 106)
	for _, o := range []OptionVM{
		{Value: config.CopyPlus100, Label: copy.SettingsNumbersPlus100(example)},
		{Value: config.CopyNextFree, Label: copy.SettingsNumbersFree},
	} {
		o.Selected = o.Value == value
		vm.Options = append(vm.Options, o)
	}
	return vm
}

func newBackup(s app.CatalogStatus, now time.Time) BackupVM {
	b := s.Backup
	vm := BackupVM{
		File: s.File, Size: copy.SettingsBackupSize(format.Bytes(s.Bytes)),
		Dir: b.Dir, Kept: copy.SettingsBackupKept(format.Count(b.Keep)),
		Last: copy.SettingsBackupNever, Next: format.RelDate(b.NextAt, now),
		Runs: b.Running, Unreadable: b.Files == nil, Same: b.SameDisk,
		Now: ui.Action{Label: copy.SettingsBackupNow, URL: routes.CatalogBackup(), Target: "#" + backupID, Busy: b.Running},
	}
	if b.LastAt != nil {
		vm.Last = format.RelDate(*b.LastAt, now)
	}
	if len(b.Files) > 0 {
		newest := b.Files[0]
		vm.Name = newest.Name
		vm.Last += copy.SettingsBackupSize(format.Bytes(newest.Size))
		vm.Files = copy.SettingsBackupFiles(format.CountOf(len(b.Files), "backup", "backups"))
	}
	for _, f := range b.Files {
		vm.Older = append(vm.Older, BackupFileVM{Made: format.DateTime(f.MadeAt, now), Name: f.Name, Size: format.Bytes(f.Size), URL: routes.CatalogBackupFile(f.Name)})
	}
	if len(vm.Older) > 0 {
		vm.Newest, vm.Older = vm.Older[0], vm.Older[1:]
		vm.OlderFiles = copy.SettingsBackupOlder(format.CountOf(len(vm.Older), "backup", "backups"))
	}
	if b.FailedAt != nil {
		vm.Failed = copy.SettingsBackupFailed(format.RelDate(*b.FailedAt, now), b.Problem)
	}
	return vm
}

func newPreviews(status app.PreviewsStatus, collections []collection.Collection) PreviewsVM {
	var vm PreviewsVM
	uses, total := map[string]int64{}, int64(0)
	for _, p := range status.Usage {
		uses[p.Collection] = p.Bytes
		total += p.Bytes + p.EntryBytes
		i := slices.IndexFunc(collections, func(c collection.Collection) bool { return c.ID == p.Collection })
		if p.EntryBytes > 0 && i >= 0 {
			vm.SummaryPictures = append(vm.SummaryPictures, KeyVM{copy.SettingsSummaryPictures(collections[i].Name), format.Bytes(p.EntryBytes)})
		}
	}
	others := 0
	for _, c := range collections {
		photos := c.Settings.Photos
		if photos == nil {
			others++
			continue
		}
		one := PreviewVM{
			Name: c.Name, Href: routes.Photos(c.ID), Size: copy.SettingsPreviewsPixels(strconv.Itoa(photos.PreviewPx)),
			Kept: strings.ToLower(copy.CollectionKeep(photos.KeepLocal)), Uses: copy.SettingsPreviewsNone,
		}
		if bytes := uses[c.ID]; bytes > 0 {
			one.Uses, one.ActionURL = format.Bytes(bytes), routes.CollectionPreviews(c.ID)
			one.Delete = ui.DialogBtnProps{Label: copy.SettingsPreviewsDelete, Of: c.Name, URL: routes.SettingsPreviews(c.ID), Place: placeID, Size: ui.Size32}
		}
		vm.Rows = append(vm.Rows, one)
	}
	if total > 0 {
		vm.Total, vm.File = format.Bytes(total), status.File
	}
	if others > 0 {
		vm.Others = copy.SettingsPreviewsOthers(format.Count(others))
	}
	return vm
}

func newDelete(id string, d app.PreviewsToDelete) DeleteVM {
	vm := DeleteVM{ID: sse.ID(deleteID, id)}
	vm.Dialog = ui.DialogProps{
		ID: "settings-previews-dialog", Title: copy.SettingsPreviewsTitle(d.Collection), Close: copy.SettingsPreviewsNo,
		Opener: ui.DialogBtnID(routes.SettingsPreviews(id)),
	}
	many := func(files, bytes int64) string {
		if files == 0 {
			return ""
		}
		return copy.SettingsPreviewsMany(format.CountOf(files, "preview", "previews"), format.Bytes(bytes))
	}
	vm.Go, vm.Stay = many(d.Files, d.Bytes), many(d.StayFiles, d.StayBytes)
	switch {
	case d.LoadedBy != 0:
		vm.Why = copy.SettingsPreviewsLoading(strconv.FormatInt(d.LoadedBy, 10))
	case vm.Go == "" && vm.Stay == "":
		vm.Why = copy.SettingsPreviewsEmpty
	case vm.Go == "":
		vm.Why = copy.SettingsPreviewsNoneGo
	}
	vm.Delete = ui.Action{
		Label: copy.SettingsPreviewsYes, Method: "DELETE", URL: routes.CollectionPreviews(id), Target: "#" + vm.ID,
		Kind: ui.BtnSolid, Size: ui.Size40,
	}
	return vm
}

func (h *CatalogHandler) changes(before config.Settings, sent url.Values) changes {
	set, c := changes{}, before.Catalog
	set.text(sent, fieldPrefix, before.Numbering.Prefix)
	set.number(sent, fieldDigits, before.Numbering.Digits)
	set.text(sent, fieldCopies, before.Numbering.CopyScheme)
	set.text(sent, fieldBackupDir, c.BackupDir)
	set.number(sent, fieldBackupKeep, c.BackupKeep)
	set.text(sent, fieldScanAt, before.Scan.At)
	set.number(sent, fieldChecks, before.Checks.EveryMonths)
	for name, setting := range keeping(c) {
		set.tick(sent, name, setting)
	}
	return set
}

func (h *CatalogHandler) places() map[string]place { return catalogPlaces }

var catalogPlaces = placesOfCatalog()

func placesOfCatalog() map[string]place {
	all := map[string]place{
		fieldPrefix: {fieldPrefix, copy.SettingsNumbersPrefix}, fieldDigits: {fieldDigits, copy.SettingsNumbersDigits},
		fieldCopies: {fieldCopies, copy.SettingsNumbersCopies}, fieldBackupDir: {fieldBackupDir, copy.SettingsBackupFolder},
		fieldBackupKeep: {fieldBackupKeep, copy.SettingsBackupKeep}, fieldScanAt: {fieldScanAt, copy.SettingsScanAt},
		fieldChecks: {fieldChecks, copy.SettingsCheckEvery},
	}
	for _, row := range copy.SettingsKeptRows {
		if row.Setting != "" {
			all[row.Setting] = place{row.Setting, row.Name}
		}
	}
	return all
}
