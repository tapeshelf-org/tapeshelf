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

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/backup"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/preview"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/test/golden"
)

// lockedCatalog has every setting of the page in a variable.
var lockedCatalog = []string{
	"TAPESHELF_TAPE_PREFIX=K", "TAPESHELF_TAPE_DIGITS=4", "TAPESHELF_COPY_SCHEME=next_free", "TAPESHELF_BACKUP_DIR=/mnt/backup",
	"TAPESHELF_BACKUP_KEEP=7", "TAPESHELF_KEEP_OWNER=false", "TAPESHELF_KEEP_MIME=false", "TAPESHELF_KEEP_XATTRS=true",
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
	for _, wrong := range []string{routes.CatalogBackupFile(""), copy.SettingsBackupGet, "<form", "hx-patch", `hx-action="/`, `type="submit"`, `type="hidden"`, ` name="numbering.prefix"`} {
		if strings.Contains(body, wrong) {
			t.Errorf("a reader gets %s", wrong)
		}
	}
	if !strings.Contains(body, "T00010L5") || !strings.Contains(body, copy.SettingsReadOnly) {
		t.Errorf("the page is %s", body)
	}
}

func catalogForm(h site) url.Values {
	return sent(ask(h.catalog.Page, "GET", "/settings/catalog", nil).Body.String())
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
	form["catalog.keep_owner"] = []string{"false"}
	form["catalog.keep_xattrs"] = []string{"false", "true"}
	rec := ask(h.Save, "PATCH", "/settings", form)
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.HasPrefix(body, `<form id="settings-catalog"`) || !strings.Contains(body, "Saved 21:24.") ||
		!strings.Contains(body, `name="version" value="2"`) || !strings.Contains(body, `id="settings-backup"`) {
		t.Errorf("%d %s", rec.Code, body)
	}
	s := a.now(t)
	if n := s.Numbering; n.Prefix.Value != "K" || n.Digits.Value != 4 || n.CopyScheme.Value != config.CopyNextFree {
		t.Errorf("stored %+v", n)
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
	form["catalog.keep_mime"] = []string{"false"}
	rec := ask(h.Save, "PATCH", "/settings", form)
	body := rec.Body.String()
	if rec.Code != http.StatusBadRequest || a.now(t).Version != 1 {
		t.Errorf("status %d, version %d", rec.Code, a.now(t).Version)
	}
	for _, want := range []string{
		"Prefix must have 1 to 2 letters", "Digits must be a whole number from 3 to 4.", "Folder must be an absolute path.", "Keep must be a whole number from 1 to 365.",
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
	form := sent(body)
	if len(form) != 2 {
		t.Errorf("the form sends %v, although everything is locked", form)
	}
	for field, value := range map[string]string{
		fieldPrefix: "X", fieldDigits: "3", fieldCopies: config.CopyPlus100, fieldBackupDir: "/elsewhere", fieldBackupKeep: "9",
		"catalog.keep_owner": "true", "catalog.keep_mime": "true", "catalog.keep_xattrs": "false",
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

	notifications.Set(fieldTopic, "https://ntfy.sh/mine")
	rec := ask(h.Save, "PATCH", "/settings", notifications)
	if rec.Code != http.StatusConflict || !strings.HasPrefix(rec.Body.String(), `<hx-partial hx-target="#settings-notify-error"`) || a.now(t).Version != 2 {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	notifications.Set(fieldVersion, "2")
	if rec := ask(h.Save, "PATCH", "/settings", notifications); rec.Code != http.StatusOK || a.now(t).Numbering.Prefix.Value != "K" {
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
		"not yet":     {nil, []collection.Collection{photos("a", "none")}, []PreviewVM{{"A", "/collections/a/photos", "256 px", "none, read from tape", "none yet"}}, "", ""},
		"two of four": {[]preview.Usage{{Collection: "a", Bytes: 2_000_000}, {Collection: "b", Bytes: 3_000_000}}, []collection.Collection{photos("a", "5y"), games, photos("b", "1y"), games}, []PreviewVM{{"A", "/collections/a/photos", "256 px", "last 5 years", "2.0 MB"}, {"B", "/collections/b/photos", "256 px", "last year", "3.0 MB"}}, "5.0 MB", "Other 2 collections"},
		"an exporter": {[]preview.Usage{{Collection: "games", EntryBytes: 4_000_000}}, []collection.Collection{games}, nil, "4.0 MB", "The other collection"},
	} {
		status := app.CatalogStatus{Overview: catalog.Overview{}, File: "/data/catalog.db", Previews: tt.used}
		vm := newCatalog(config.Settings{}, entry{}, status, tt.collections, golden.Now)
		if len(vm.Previews) != len(tt.rows) || vm.PreviewTotal != tt.total || vm.Others != tt.others || (vm.PreviewFile == "/data/previews.db") != (tt.total != "") {
			t.Fatalf("%s: %+v", name, vm)
		}
		for i := range tt.rows {
			if vm.Previews[i] != tt.rows[i] {
				t.Errorf("%s: %+v, want %+v", name, vm.Previews[i], tt.rows[i])
			}
		}
		if got := fmt.Sprint(vm.SummaryPictures); (got == "[{Pictures in the summary of Games 4.0 MB}]") != (name == "an exporter") || name != "an exporter" && got != "[]" {
			t.Errorf("%s: the pictures of summaries are %s", name, got)
		}
	}
}
