package settings

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/backup"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/preview"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/collections"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

// lockedCatalog has every setting of the page in a variable.
var lockedCatalog = []string{
	"TAPESHELF_TAPE_PREFIX=K", "TAPESHELF_TAPE_DIGITS=4", "TAPESHELF_COPY_SCHEME=next_free", "TAPESHELF_BACKUP_DIR=/mnt/backup",
	"TAPESHELF_BACKUP_KEEP=7", "TAPESHELF_KEEP_OWNER=false", "TAPESHELF_KEEP_MIME=false", "TAPESHELF_KEEP_XATTRS=true",
	"TAPESHELF_SCAN_AT=off", "TAPESHELF_CHECK_EVERY_MONTHS=6",
}

func TestCatalogPage(t *testing.T) {
	for name, a := range map[string]application{
		"catalog": fixture.Open(fixture.Everyday), "catalog-fresh": fixture.Open(fixture.FreshInstall), "catalog-migration": fixture.Open(fixture.Migration),
		"catalog-locked": open(t, lockedCatalog...),
	} {
		rec := ask(handlers(a).catalog.Page, "GET", "/settings/catalog", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d", name, rec.Code)
		}
		body := rec.Body.String()
		// The state of the backups keeps itself current, although it is inside the form.
		if !strings.Contains(body, backupID+",") || strings.Count(body, `id="settings-backup"`) != 1 || strings.Count(body, `id="settings-backup-error"`) != 1 {
			t.Errorf("%s: the stream does not have the backups: %s", name, body)
		}
		golden.Check(t, name, templ.Raw(dropStream.ReplaceAllString(body, "")))
	}
}

func TestCatalogPageForReaders(t *testing.T) {
	body := askAs(access.Read, handlers(fixture.Open(fixture.Everyday)).catalog.Page, "GET", "/settings/catalog", nil).Body.String()
	for _, wrong := range []string{routes.CatalogBackupFile(""), copy.SettingsBackupGet, routes.SettingsPreviews(""), "<form", "hx-patch", `hx-action="/`, `type="submit"`, `type="hidden"`, ` name="numbering.prefix"`} {
		if strings.Contains(body, wrong) {
			t.Errorf("a reader gets %s", wrong)
		}
	}
	if !strings.Contains(body, "T00010L5") || !strings.Contains(body, copy.SettingsReadOnly) {
		t.Errorf("the page is %s", body)
	}
}

func catalogForm(h site) url.Values {
	return sent(settingsForm(ask(h.catalog.Page, "GET", "/settings/catalog", nil).Body.String()))
}

// settingsForm is the page without the box of the patterns of names, which is another form.
func settingsForm(page string) string {
	before, _, _ := strings.Cut(page, `id="`+collections.LeftOutID+`"`)
	return before
}

func TestSaveCatalog(t *testing.T) {
	a := open(t)
	h := handlers(a)
	form := catalogForm(h)
	if rec := ask(h.Save, "PATCH", "/settings", form); rec.Code != http.StatusOK || a.now(t).Version != 1 {
		t.Fatalf("nothing was changed, but the version is %d: %s", a.now(t).Version, rec.Body)
	}
	form.Set(fieldPrefix, "K")
	form.Set(fieldDigits, " 4 ")
	form.Set(fieldCopies, config.CopyNextFree)
	form.Set(fieldBackupKeep, "14")
	form.Set(fieldScanAt, "off")
	form.Set(fieldChecks, "24")
	form["catalog.keep_owner"] = []string{"false"}
	form["catalog.keep_xattrs"] = []string{"false", "true"}
	rec := ask(h.Save, "PATCH", "/settings", form)
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.HasPrefix(body, `<form id="settings-catalog"`) || !strings.Contains(body, "Saved 21:24.") ||
		!strings.Contains(body, `name="version" value="2-`) || !strings.Contains(body, `id="settings-backup"`) {
		t.Errorf("%d %s", rec.Code, body)
	}
	s := a.now(t)
	if n := s.Numbering; n.Prefix.Value != "K" || n.Digits.Value != 4 || n.CopyScheme.Value != config.CopyNextFree {
		t.Errorf("stored %+v", n)
	}
	if s.Scan.At.Value != config.Off || s.Checks.EveryMonths.Value != 24 {
		t.Errorf("stored %+v and %+v", s.Scan, s.Checks)
	}
	if !strings.Contains(body, `<option value="off" selected>`) {
		t.Errorf("the form does not say that scans are off: %s", body)
	}
	if c := s.Catalog; c.BackupKeep.Value != 14 || c.KeepOwner.Value || !c.KeepXattrs.Value || c.KeepMime.Source != config.FromDefault || c.BackupDir.Source != config.FromDefault {
		t.Errorf("stored %+v", c)
	}
}

func TestCatalogMistakes(t *testing.T) {
	a := open(t)
	h := handlers(a)
	form := catalogForm(h)
	form.Set(fieldPrefix, "tape")
	form.Set(fieldDigits, "many")
	form.Set(fieldBackupDir, "backup")
	form.Set(fieldBackupKeep, "0")
	form.Set(fieldChecks, "0")
	form.Set(fieldScanAt, "noon")
	form["catalog.keep_mime"] = []string{"false"}
	rec := ask(h.Save, "PATCH", "/settings", form)
	body := rec.Body.String()
	if rec.Code != http.StatusBadRequest || a.now(t).Version != 1 {
		t.Errorf("status %d, version %d", rec.Code, a.now(t).Version)
	}
	for _, want := range []string{
		"Prefix must have 1 to 2 letters", "Digits must be a whole number from 3 to 4.", "Folder must be an absolute path.", "Keep must be a whole number from 1 to 365.",
		"Read every tape back after must be a whole number from 1 to 120.", "Scan every day at must be",
		`value="many"`, `value="tape"`, `<input type="checkbox" name="catalog.keep_mime" value="true" aria-label="Keep Type from contents">`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the form does not have %s:\n%s", want, body)
		}
	}
}

func TestLockedCatalog(t *testing.T) {
	a := open(t, lockedCatalog...)
	h := handlers(a)
	body := ask(h.catalog.Page, "GET", "/settings/catalog", nil).Body.String()
	form := sent(settingsForm(body))
	if len(form) != 2 {
		t.Errorf("the form sends %v, although everything is locked", form)
	}
	for field, value := range map[string]string{
		fieldPrefix: "X", fieldDigits: "3", fieldCopies: config.CopyPlus100, fieldBackupDir: "/elsewhere", fieldBackupKeep: "9",
		"catalog.keep_owner": "true", "catalog.keep_mime": "true", "catalog.keep_xattrs": "false",
		fieldScanAt: "05:00", fieldChecks: "24",
	} {
		forged := maps.Clone(form)
		forged[field] = []string{value}
		rec := ask(h.Save, "PATCH", "/settings", forged)
		_, message, _ := strings.Cut(rec.Body.String(), " is set by ")
		variable, _, _ := strings.Cut(message, " ")
		if rec.Code != http.StatusConflict || !strings.Contains(strings.Join(lockedCatalog, " "), variable+"=") || !strings.Contains(body, "<code>"+variable+"</code>") || a.now(t).Version != 1 {
			t.Errorf("%s: %d, %q: %s", field, rec.Code, variable, rec.Body)
		}
	}
}

// TestTwoPagesAtOnce has two forms that were loaded together. They have one version.
func TestTwoPagesAtOnce(t *testing.T) {
	a := open(t)
	h := handlers(a)
	numbers, notifications := catalogForm(h), load(t, h)

	// A form counts only for its own fields, whatever comes with it.
	numbers.Set(fieldPrefix, "K")
	numbers.Set(fieldTopic, "https://ntfy.sh/forged")
	numbers[fieldProxyOnly] = []string{"false"}
	if rec := ask(h.Save, "PATCH", "/settings", numbers); rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if s := a.now(t); s.Numbering.Prefix.Value != "K" || s.Notify.NtfyURL.Value != "" || s.Access.ProxyOnly.Source != config.FromDefault {
		t.Errorf("stored %+v", s)
	}

	// The other form is about other settings, so it is as good as before.
	older := maps.Clone(notifications)
	notifications.Set(fieldTopic, "https://ntfy.sh/mine")
	if rec := ask(h.Save, "PATCH", "/settings", notifications); rec.Code != http.StatusOK || a.now(t).Numbering.Prefix.Value != "K" || a.now(t).Notify.NtfyURL.Value == "" {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	// Now one of its own settings is another one, although this changes a different one.
	older.Set(fieldMailTo, "you@example.org")
	rec := ask(h.Save, "PATCH", "/settings", older)
	if rec.Code != http.StatusConflict || !strings.HasPrefix(rec.Body.String(), `<hx-partial hx-target="#settings-notify-error"`) || a.now(t).Version != 3 {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}

	for _, name := range []string{"", "settings-drives", `"><script>`} {
		rec := ask(h.Save, "PATCH", "/settings", url.Values{fieldForm: {name}, fieldVersion: {"3"}, fieldPrefix: {"X"}})
		if rec.Code != http.StatusBadRequest || a.now(t).Version != 3 || strings.Contains(rec.Body.String(), "<script>") {
			t.Errorf("the form %q: %d %s", name, rec.Code, rec.Body)
		}
	}
}

// keeper has a catalog as the test wants it.
type keeper struct {
	*household
	status  app.CatalogStatus
	next    library.Upcoming
	nextErr error
	asked   int
}

func (k *keeper) Catalog(context.Context) (app.CatalogStatus, error) { return k.status, nil }

func (k *keeper) UpcomingNumbers(context.Context) (library.Upcoming, error) { return k.next, k.nextErr }

func (k *keeper) BackUpCatalog(context.Context) (app.CatalogStatus, error) {
	k.asked++
	k.status.Backup.Running = true
	return k.status, nil
}

func TestBackUpNow(t *testing.T) {
	k := &keeper{household: open(t), next: library.Upcoming{Tape: "T001"}}
	k.status.Backup.Files = []backup.File{}
	rec := ask(handlers(k).catalog.BackUp, "POST", "/catalog/backup", nil)
	body := rec.Body.String()
	if rec.Code != http.StatusOK || k.asked != 1 || !strings.HasPrefix(body, `<div id="settings-backup"`) || !strings.Contains(body, copy.SettingsBackupRuns) || !strings.Contains(body, `aria-busy="true"`) {
		t.Errorf("%d %s", rec.Code, body)
	}
}

func (k *keeper) DownloadBackup(_ context.Context, name string) (*backup.Download, error) {
	if name != "b.db.zst" {
		return nil, fault.New(fault.NotFound, "There is no backup %s.", name)
	}
	return backup.NewDownload(backup.File{Name: name, Size: 7, MadeAt: golden.Now}, strings.NewReader("content"), func() { k.asked++ }), nil
}

func TestDownload(t *testing.T) {
	k := &keeper{household: open(t), next: library.Upcoming{Tape: "T001"}}
	k.status.Backup.Files = []backup.File{{Name: "b.db.zst", Size: 7, MadeAt: golden.Now}, {Name: "a b.db.zst", Size: 7, MadeAt: golden.Now.Add(-24 * time.Hour)}}
	h := handlers(k).catalog
	page := ask(h.Page, "GET", "/settings/catalog", nil).Body.String()
	for _, link := range []string{
		`<a href="/settings/catalog/backups/b.db.zst">Download<span class="visually-hidden"> the backup of Dec 18, 21:24</span></a>`,
		`<a href="/settings/catalog/backups/a%20b.db.zst">Download<span class="visually-hidden"> the backup of Dec 17, 21:24</span></a>`,
		"1 backup before it",
	} {
		if strings.Count(page, link) != 1 {
			t.Errorf("the page has %d times %s", strings.Count(page, link), link)
		}
	}

	download := func(name string) *httptest.ResponseRecorder {
		return ask(func(w http.ResponseWriter, r *http.Request) { r.SetPathValue("name", name); h.Download(w, r) }, "GET", "/settings/catalog/backups/x", nil)
	}
	rec := download("b.db.zst")
	if rec.Code != http.StatusOK || rec.Body.String() != "content" || rec.Header().Get("Content-Disposition") != "attachment; filename=b.db.zst" || k.asked != 1 {
		t.Errorf("%d %v %s, closed %d times", rec.Code, rec.Header(), rec.Body, k.asked)
	}
	rec = download("c.db.zst")
	if rec.Code != http.StatusNotFound || rec.Header().Get("Content-Disposition") != "" || !strings.Contains(rec.Body.String(), "There is no backup c.db.zst.") || !strings.Contains(rec.Body.String(), `<nav class="sidebar"`) {
		t.Errorf("%d %v %s", rec.Code, rec.Header(), rec.Body)
	}
}

func TestBackupStates(t *testing.T) {
	early, late := golden.Now.Add(-20*time.Hour), golden.Now.Add(-time.Hour)
	for name, tt := range map[string]struct {
		status backup.Status
		want   BackupVM
	}{
		"never":   {backup.Status{Files: []backup.File{}}, BackupVM{Last: "none yet"}},
		"failed":  {backup.Status{LastAt: &early, FailedAt: &late, Problem: "The backup folder is full."}, BackupVM{Last: "today 01:24", Failed: "The last backup, today 20:24, has failed. The backup folder is full.", Unreadable: true}},
		"works":   {backup.Status{LastAt: &early, SameDisk: true, Files: []backup.File{{Name: "b", Size: 2_000_000}, {Name: "a", Size: 1}}}, BackupVM{Last: "today 01:24 · 2.0 MB", Name: "b", Files: "2 backups in the folder", Same: true}},
		"running": {backup.Status{Running: true, Files: []backup.File{}}, BackupVM{Last: "none yet", Runs: true}},
	} {
		got := newBackup(app.CatalogStatus{Backup: tt.status}, golden.Now)
		if got.Last != tt.want.Last || got.Name != tt.want.Name || got.Files != tt.want.Files || got.Failed != tt.want.Failed ||
			got.Unreadable != tt.want.Unreadable || got.Same != tt.want.Same || got.Runs != tt.want.Runs || got.Now.Busy != tt.want.Runs {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

// TestNoNumbersLeft must not hide the page, because the prefix can be changed only here.
func TestNoNumbersLeft(t *testing.T) {
	k := &keeper{household: open(t), nextErr: fault.New(fault.Conflict, "All numbers with the prefix T are used.")}
	if body := ask(handlers(k).catalog.Page, "GET", "/settings/catalog", nil).Body.String(); !strings.Contains(body, `<p class="text-bad small">All numbers with the prefix T are used.</p>`) || !strings.Contains(body, ` name="numbering.prefix"`) {
		t.Errorf("the page is %s", body)
	}
	k.nextErr = errors.New("disk on fire")
	if body := ask(handlers(k).catalog.Page, "GET", "/settings/catalog", nil).Body.String(); !strings.Contains(body, `<div id="settings-catalog" class="error"`) || strings.Contains(body, "on fire") {
		t.Errorf("the page is %s", body)
	}
}

func TestPreviewsOfCollections(t *testing.T) {
	photos := func(id, keep string) collection.Collection {
		return collection.Collection{ID: id, Name: strings.ToUpper(id), Settings: collection.Settings{Photos: &collection.PhotoSettings{PreviewPx: 256, KeepLocal: keep}}}
	}
	games := collection.Collection{ID: "games", Name: "Games"}
	for name, tt := range map[string]struct {
		used        []preview.Usage
		collections []collection.Collection
		rows        []PreviewVM
		total       string
		others      string
	}{
		"nothing":     {nil, nil, nil, "", ""},
		"no photos":   {nil, []collection.Collection{games}, nil, "", "The other collection"},
		"not yet":     {nil, []collection.Collection{photos("a", "none")}, []PreviewVM{{Name: "A", Href: "/collections/a/photos", Size: "256 px", Kept: "none, read from tape", Uses: "none yet"}}, "", ""},
		"two of four": {[]preview.Usage{{Collection: "a", Bytes: 2_000_000}, {Collection: "b", Bytes: 3_000_000}}, []collection.Collection{photos("a", "5y"), games, photos("b", "1y"), games}, []PreviewVM{{Name: "A", Href: "/collections/a/photos", Size: "256 px", Kept: "last 5 years", Uses: "2.0 MB"}, {Name: "B", Href: "/collections/b/photos", Size: "256 px", Kept: "last year", Uses: "3.0 MB"}}, "5.0 MB", "Other 2 collections"},
		"an exporter": {[]preview.Usage{{Collection: "games", EntryBytes: 4_000_000}}, []collection.Collection{games}, nil, "4.0 MB", "The other collection"},
	} {
		vm := newPreviews(app.PreviewsStatus{File: "/data/previews.db", Usage: tt.used}, tt.collections)
		if len(vm.Rows) != len(tt.rows) || vm.Total != tt.total || vm.Others != tt.others || (vm.File == "/data/previews.db") != (tt.total != "") {
			t.Fatalf("%s: %+v", name, vm)
		}
		for i, want := range tt.rows {
			if want.Uses != copy.SettingsPreviewsNone { // there is something to delete
				id := strings.ToLower(want.Name)
				want.ActionURL = routes.CollectionPreviews(id)
				want.Delete = ui.DialogBtnProps{Label: "Delete…", Of: want.Name, URL: "/settings/catalog/previews/" + id, Place: placeID, Size: ui.Size32}
			}
			if vm.Rows[i] != want {
				t.Errorf("%s: %+v, want %+v", name, vm.Rows[i], want)
			}
		}
		if got := fmt.Sprint(vm.SummaryPictures); (got == "[{Pictures in the summary of Games 4.0 MB}]") != (name == "an exporter") || name != "an exporter" && got != "[]" {
			t.Errorf("%s: the pictures of summaries are %s", name, got)
		}
	}
}

// deleter has previews, and a job that may be in the way.
type deleter struct {
	*household
	d   app.PreviewsToDelete
	err error
}

func (a *deleter) PreviewsToDelete(context.Context, string) (app.PreviewsToDelete, error) {
	return a.d, a.err
}

// The dialog says exactly what goes and what stays, and has a button only if something can go.
func TestDialogToDeletePreviews(t *testing.T) {
	a := &deleter{household: open(t)}
	h := handlers(a)
	get := func(target string) *httptest.ResponseRecorder {
		return ask(func(w http.ResponseWriter, r *http.Request) {
			r.SetPathValue("id", "photos")
			if target != "" {
				r.Header.Set("HX-Target", "div#"+target)
			}
			h.catalog.DeletePreviews(w, r)
		}, "GET", "/settings/catalog/previews/photos", nil)
	}
	const button = `hx-action="/collections/photos/previews"`
	for name, tt := range map[string]struct {
		d      preview.Deletable
		job    int64
		want   []string
		button bool
	}{
		"some stay": {preview.Deletable{Files: 12000, Bytes: 150_000_000, StayFiles: 1, StayBytes: 20_000}, 0,
			[]string{"12,000 previews · 150 MB", "1 preview · 20 KB", "nobody could load them back", "only names"}, true},
		"all go":        {preview.Deletable{Files: 3, Bytes: 1000}, 0, []string{"3 previews · 1.0 KB"}, true},
		"all stay":      {preview.Deletable{StayFiles: 5, StayBytes: 1000}, 0, []string{"5 previews · 1.0 KB", "so they all stay"}, false},
		"none":          {preview.Deletable{}, 0, []string{"There are no previews of this collection"}, false},
		"a job is busy": {preview.Deletable{Files: 3, Bytes: 1000}, 12, []string{"Job #12 loads previews"}, false},
	} {
		a.d = app.PreviewsToDelete{Collection: "Photos", Deletable: tt.d, LoadedBy: tt.job}
		body := get(placeID).Body.String()
		for _, want := range append(tt.want, "<dialog", "Delete the previews of Photos?") {
			if !strings.Contains(body, want) {
				t.Errorf("%s: the dialog does not have %q: %s", name, want, body)
			}
		}
		if strings.Contains(body, button) != tt.button || strings.Contains(body, "Stay here") != (tt.d.StayFiles > 0) || strings.Contains(body, "data-page") {
			t.Errorf("%s: %s", name, body)
		}
	}

	a.d = app.PreviewsToDelete{Collection: "Photos", LoadedBy: 12}
	if body := get("").Body.String(); !strings.Contains(body, `<nav class="sidebar"`) || !strings.Contains(body, `data-page="/settings/catalog"`) || !strings.Contains(body, "Job #12") {
		t.Errorf("the address alone answers with %s", body)
	}
	a.err = fault.New(fault.NotFound, "There is no collection photos.")
	for target, want := range map[string]string{placeID: "<dialog", "": `<nav class="sidebar"`} {
		if rec := get(target); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "There is no collection photos.") || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("without the collection: %d %s", rec.Code, rec.Body)
		}
	}
}

// backupsInCollections is the sample data with the folder of the backups in some collections.
type backupsInCollections struct{ *fixture.App }

func (backupsInCollections) BackupPlaces(context.Context) ([]app.BackupPlace, error) {
	return []app.BackupPlace{
		{Folder: "/storage/movies/tapeshelf", Another: true},
		{Folder: "/storage/backup/tapeshelf", Collection: "home", Name: "Home"},
		{Folder: "/storage/photos/tapeshelf", Another: true, Collection: "photos", Name: "Photos", Chosen: true},
	}, nil
}

// The box says with which folders the backups would go on tape. A button leaves one out, or a
// link goes to the collection that has just this folder. The stream keeps it current.
func TestBackupsThatWouldGoOnTape(t *testing.T) {
	h := handlers(backupsInCollections{fixture.Open(fixture.Everyday)})
	body := ask(h.catalog.Page, "GET", "/settings/catalog", nil).Body.String()
	_, notes, _ := strings.Cut(body, `id="`+onTapeID+`"`)
	notes, _, found := strings.Cut(notes, `id="`+onTapeID+`-error"`)
	if !found || !strings.Contains(body, onTapeID+",") {
		t.Fatalf("the page does not have the notes with their stream: %s", body)
	}
	for text, times := range map[string]int{
		"has the backups of the catalog.": 3, "It is the same folder as /storage/backup/tapeshelf, by another path.": 1,
		"It belongs to the collection Home.": 1, "It belongs to the collection Photos.": 1, "Remove the folder from the collection": 1,
		`aria-label="Leave out, /storage/movies/tapeshelf"`: 1, `aria-label="Leave out, /storage/backup/tapeshelf"`: 1, "<button": 2,
		`hx-target="#` + onTapeID + `"`: 2, `href="` + routes.CollectionSettings("photos") + `"`: 1,
	} {
		if got := strings.Count(notes, text); got != times {
			t.Errorf("%q is there %d times, want %d:\n%s", text, got, times, notes)
		}
	}
	if read := askAs(access.Read, h.catalog.Page, "GET", "/settings/catalog", nil).Body.String(); !strings.Contains(read, "It belongs to the collection Home.") || strings.Contains(read, "Leave out, ") {
		t.Error("somebody who only reads does not get the notes without the buttons")
	}
}
