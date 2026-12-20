package settings

import (
	"fmt"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/format"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
)

const (
	fieldPrefix = "numbering.prefix"
	fieldDigits = "numbering.digits"
	fieldCopies = "numbering.copy_scheme"

	fieldBackupDir  = "catalog.backup_dir"
	fieldBackupKeep = "catalog.backup_keep"
)

type CatalogPageVM struct {
	Frame FrameVM
	Form  templ.Component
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

	Previews []PreviewVM
	// The files with all previews, if there are any, and the collections without.
	PreviewTotal, PreviewFile string
	SummaryPictures           []KeyVM
	Others                    string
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
type PreviewVM struct{ Name, Href, Size, Kept, Uses string }

func keeping(c config.CatalogSettings) map[string]config.Setting[bool] {
	return map[string]config.Setting[bool]{
		"catalog.keep_owner": c.KeepOwner, "catalog.keep_mime": c.KeepMime, "catalog.keep_xattrs": c.KeepXattrs,
	}
}

func newCatalog(s config.Settings, e entry, status app.CatalogStatus, collections []collection.Collection, now time.Time) CatalogVM {
	n, c := s.Numbering, s.Catalog
	vm := CatalogVM{
		SaveURL: routes.SettingsChange(), Version: strconv.FormatInt(s.Version, 10), Saved: e.saved,
		Facts: copy.SettingsKeptFacts(format.CountOf(status.Files, "file", "files"), format.Bytes(status.Bytes)),

		Prefix:     newField(catalogID, fieldPrefix, copy.SettingsNumbersPrefix, "", n.Prefix, e),
		Digits:     newNumber(catalogID, fieldDigits, copy.SettingsNumbersDigits, n.Digits, e),
		Copies:     newCopies(n, e),
		CopiesLock: LockVM{n.CopyScheme.EnvVar},

		Backup: newBackup(status, now),
		Dir:    newField(catalogID, fieldBackupDir, copy.SettingsBackupFolder, "", c.BackupDir, e),
		Keep:   newNumber(catalogID, fieldBackupKeep, copy.SettingsBackupKeep, c.BackupKeep, e),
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
	vm.addPreviews(status, collections)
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

func (vm *CatalogVM) addPreviews(status app.CatalogStatus, collections []collection.Collection) {
	uses, total := map[string]int64{}, int64(0)
	for _, p := range status.Previews {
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
			one.Uses = format.Bytes(bytes)
		}
		vm.Previews = append(vm.Previews, one)
	}
	if total > 0 {
		vm.PreviewTotal, vm.PreviewFile = format.Bytes(total), path.Join(path.Dir(status.File), copy.SettingsPreviewsFile)
	}
	if others > 0 {
		vm.Others = copy.SettingsPreviewsOthers(format.Count(others))
	}
}

func (h *CatalogHandler) changes(before config.Settings, sent url.Values) changes {
	set, c := changes{}, before.Catalog
	set.text(sent, fieldPrefix, before.Numbering.Prefix)
	set.number(sent, fieldDigits, before.Numbering.Digits)
	set.text(sent, fieldCopies, before.Numbering.CopyScheme)
	set.text(sent, fieldBackupDir, c.BackupDir)
	set.number(sent, fieldBackupKeep, c.BackupKeep)
	for name, setting := range keeping(c) {
		set.tick(sent, name, setting)
	}
	return set
}

func (h *CatalogHandler) places() map[string]place {
	all := map[string]place{
		fieldPrefix: {fieldPrefix, copy.SettingsNumbersPrefix}, fieldDigits: {fieldDigits, copy.SettingsNumbersDigits},
		fieldCopies: {fieldCopies, copy.SettingsNumbersCopies}, fieldBackupDir: {fieldBackupDir, copy.SettingsBackupFolder},
		fieldBackupKeep: {fieldBackupKeep, copy.SettingsBackupKeep},
	}
	for _, row := range copy.SettingsKeptRows {
		if row.Setting != "" {
			all[row.Setting] = place{row.Setting, row.Name}
		}
	}
	return all
}
