package settings

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/test/golden"
)

// writingPart is the form without the rest of the page, with what a browser would send. The
// list of folders is not in it, because sent reads no <textarea>.
func writingPart(h site) (html string, form url.Values) {
	_, html, _ = strings.Cut(ask(h.drives.Page, "GET", "/settings/drives", nil).Body.String(), `<form id="settings-writing"`)
	html, _, _ = strings.Cut(html, "</form>")
	return html, sent(html)
}

func TestWritingForm(t *testing.T) {
	a := open(t)
	h := handlers(a)
	save := func(code int, fields map[string]string) (body string) {
		t.Helper()
		_, form := writingPart(h)
		for name, value := range fields {
			form.Set(name, value)
		}
		rec := ask(h.Save, "PATCH", "/settings", form)
		if rec.Code != code || !strings.HasPrefix(rec.Body.String(), `<form id="settings-writing"`) {
			t.Errorf("%v: %d %s", fields, rec.Code, rec.Body)
		}
		return rec.Body.String()
	}

	save(http.StatusOK, nil)
	save(http.StatusOK, map[string]string{stageAlways: " \n"})
	save(http.StatusOK, map[string]string{fieldStageBelow: "80"}) // nobody sees the field with this choice
	if s := a.now(t); s.Version != 1 {
		t.Fatalf("nothing was changed, but version %d has %+v", s.Version, s.Writing)
	}

	body := save(http.StatusOK, map[string]string{
		fieldMemory: "1000", fieldSync: "50", fieldStagingGB: "250", fieldStage: stageOwn, fieldStageBelow: "80",
		stageAlways: "/storage/tv/\r\n\r\n /storage/a, b \r\n/storage/tv/",
	})
	w := a.now(t).Writing
	if w.BufferMB.Value != 1000 || w.SyncEveryGB.Value != 50 || w.StagingGB.Value != 250 || w.StageBelowMBps.Value != 80 || strings.Join(w.StageAlways.Value, "|") != "/storage/a, b|/storage/tv" {
		t.Errorf("stored %+v", w)
	}
	if !strings.Contains(body, "Saved 21:24.") || !strings.Contains(body, "/storage/a, b\n/storage/tv</textarea>") || !strings.Contains(body, `value="80"`) {
		t.Errorf("the answer is %s", body)
	}
	save(http.StatusOK, map[string]string{stageAlways: "/storage/a, b\r\n/storage/tv"})
	if v := a.now(t).Version; v != 2 {
		t.Errorf("the same folders are a change: version %d", v)
	}

	for stage, want := range map[string]int{stageNever: 0, stageSlowest: config.StageBelowSlowest} {
		body := save(http.StatusOK, map[string]string{fieldStage: stage})
		if got := a.now(t).Writing.StageBelowMBps.Value; got != want || !strings.Contains(body, `<option value="`+stage+`" selected>`) || strings.Contains(body, `value="`+strconv.Itoa(want)+`"`) {
			t.Errorf("%s: stored %d, and the answer is %s", stage, got, body)
		}
	}
	save(http.StatusOK, map[string]string{stageAlways: ""})
	if s := a.now(t).Writing.StageAlways; len(s.Value) != 0 {
		t.Errorf("an empty list is stored as %+v", s)
	}

	// The API has the limits, and its errors are next to the fields.
	before := a.now(t).Version
	for field, tt := range map[string]struct{ value, message string }{
		fieldMemory:     {"63", copy.WritingMemory + " must be a whole number from 64 to 64000."},
		fieldSync:       {"much", copy.WritingSyncName + " must be a whole number from 1 to 1000."},
		fieldStagingGB:  {"", copy.WritingSizeName + " must be a whole number from 1 to 20000."},
		fieldStageBelow: {"1001", copy.WritingBelowName + " must be a whole number from -1 to 1000."},
		stageAlways:     {"movies", copy.WritingAlways + " must be a list of absolute paths, such as /storage/movies."},
	} {
		body := save(http.StatusBadRequest, map[string]string{fieldStage: stageOwn, fieldStageBelow: "80", field: tt.value})
		at := fieldID(writingID, field) + "-error"
		if !strings.Contains(body, `<p id="`+at+`" class="text-bad small" role="alert">`+tt.message+`</p>`) || !strings.Contains(body, `aria-describedby="`+at+`"`) || strings.Count(body, `role="alert"`) != 1 ||
			!strings.Contains(body, `<option value="own" selected>`) || !strings.Contains(body, `value="`+tt.value+`"`) && !strings.Contains(body, ">"+tt.value+"</textarea>") {
			t.Errorf("%s: the answer is %s", field, body)
		}
	}
	if v := a.now(t).Version; v != before {
		t.Errorf("a mistake has made version %d of %d", v, before)
	}
}

// TestWritingTexts compares the values that the texts call usual with the defaults.
func TestWritingTexts(t *testing.T) {
	w := open(t).now(t).Writing
	for unit, s := range map[string]config.Setting[int]{copy.WritingMemoryUnit: w.BufferMB, copy.WritingSyncUnit: w.SyncEveryGB, copy.WritingSizeUnit: w.StagingGB} {
		if s.Source != config.FromDefault || !strings.HasSuffix(unit, ", usually "+strconv.Itoa(s.Value)) {
			t.Errorf("%q, but the default is %d", unit, s.Value)
		}
	}
}

func TestWritingFromCompose(t *testing.T) {
	locked := map[string]struct{ variable, value, other string }{
		fieldMemory: {"TAPESHELF_BUFFER_MB", "1500", "1000"}, fieldSync: {"TAPESHELF_SYNC_EVERY_GB", "20", "30"}, fieldStagingGB: {"TAPESHELF_STAGING_GB", "150", "200"},
		fieldStageBelow: {"TAPESHELF_STAGE_BELOW_MB_S", "90", "60"}, stageAlways: {"TAPESHELF_STAGE_ALWAYS", "/storage/tv,/storage/music", "/storage/tv"},
		fieldSpool: {"TAPESHELF_SPOOL_START", "complete", "in_time"},
	}
	var all []string
	for field, l := range locked {
		a := open(t, l.variable+"="+l.value)
		h := handlers(a)
		html, form := writingPart(h)
		if strings.Contains(html, `name="`+field+`"`) || strings.Count(html, "<code>TAPESHELF_") != 1 || !strings.Contains(html, "<code>"+l.variable+"</code>") || !strings.Contains(html, copy.SettingsSave) {
			t.Errorf("%s: the form is %s", l.variable, html)
		}
		forged := maps.Clone(form)
		forged.Set(field, l.other)
		forged.Set(fieldStage, stageOwn)
		if rec := ask(h.Save, "PATCH", "/settings", forged); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "is set by "+l.variable) || a.now(t).Version != 1 {
			t.Errorf("%s: %d %s", l.variable, rec.Code, rec.Body)
		}
		all = append(all, l.variable+"="+l.value)
	}
	html, form := writingPart(handlers(open(t, all...)))
	if len(form) != 2 || strings.Contains(html, copy.SettingsSave) {
		t.Errorf("the form sends %v, although everything is locked: %s", form, html)
	}
	golden.Check(t, "writing-locked", WritingForm(newWriting(open(t, all...).now(t), entry{})))
}

func TestWritingForReaders(t *testing.T) {
	body := askAs(access.Read, handlers(fixture.Open(fixture.Everyday)).drives.Page, "GET", "/settings/drives", nil).Body.String()
	_, body, _ = strings.Cut(body, `<section id="settings-writing"`)
	body, _, _ = strings.Cut(body, "</section>")
	if !strings.Contains(body, `value="2000"`) || strings.Contains(body, ` name="writing.`) || strings.Contains(body, "type=\"submit\"") || !strings.Contains(body, copy.SettingsReadOnly) {
		t.Errorf("somebody who may not change the settings gets %s", body)
	}
}

// TestTwoFormsOnOnePage saves one form after the other, without the event stream, which would
// bring the new version to the second one.
func TestTwoFormsOnOnePage(t *testing.T) {
	a := open(t)
	h := handlers(a)
	_, writing := writingPart(h)
	eject := sent(ejectForm(h))
	eject[fieldEject] = []string{"false", "true"}
	ask(h.Save, "PATCH", "/settings", eject)
	older := maps.Clone(writing)
	writing.Set(fieldMemory, "1000")
	if rec := ask(h.Save, "PATCH", "/settings", writing); rec.Code != http.StatusOK || a.now(t).Writing.BufferMB.Value != 1000 || a.now(t).Drives.EjectAfterMinutes.Value != 30 {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	older.Set(fieldSync, "20")
	if rec := ask(h.Save, "PATCH", "/settings", older); rec.Code != http.StatusConflict || a.now(t).Writing.SyncEveryGB.Value != 10 {
		t.Errorf("a form that is older than a change of its own settings: %d %s", rec.Code, rec.Body)
	}
	// The version alone, as a script could send it, or with a mark that nobody has made.
	for _, version := range []string{"", "0", "2", "2-", "x-y", "2-0123456789abcdef"} {
		older.Set(fieldVersion, version)
		if rec := ask(h.Save, "PATCH", "/settings", older); rec.Code == http.StatusOK || a.now(t).Version != 3 {
			t.Errorf("the version %q: %d %s", version, rec.Code, rec.Body)
		}
	}
}

// TestMarks has a mark that changes with each setting of a form.
func TestMarks(t *testing.T) {
	a := open(t)
	h := handlers(a)
	for _, form := range []Form{h.drives, h.drives.Writing(), h.notify, h.access, h.catalog} {
		seen := map[string]string{markOf(a.now(t), form.places()): "the defaults"}
		for name := range form.places() {
			values := map[string]string{
				fieldEjectAfter: "50", fieldMemory: "500", fieldSync: "5", fieldStagingGB: "5", fieldStageBelow: "5", stageAlways: `["/a"]`, fieldSpool: `"complete"`,
				fieldTopic: `"https://ntfy.sh/a"`, fieldMailTo: `"a@example.org"`, fieldSMTP: `"smtps://example.org"`, fieldFrom: `"21:00"`, fieldTo: `"08:00"`,
				fieldRules: `[{"event":"problem","phone":false,"email":false,"min_job_seconds":0}]`, fieldWeekly: "false", fieldAddress: `"https://example.org"`, fieldHeader: `"X-User"`, fieldProxyOnly: "false", fieldProxy: `"10.0.0.1"`,
				fieldPrefix: `"X"`, fieldDigits: "4", fieldCopies: `"next_free"`, fieldBackupDir: `"/b"`, fieldBackupKeep: "5", fieldScanAt: `"04:00"`, fieldChecks: "6",
				"catalog.keep_owner": "false", "catalog.keep_mime": "false", "catalog.keep_xattrs": "true",
			}
			if values[name] == "" {
				t.Fatalf("this test has no value for %s", name)
			}
			set := map[string]json.RawMessage{name: json.RawMessage(values[name])}
			if name == fieldProxyOnly {
				set[fieldProxy] = json.RawMessage(`"10.0.0.2"`)
			}
			if _, err := a.ChangeSettings(access.With(t.Context(), access.Caller{Scope: access.Admin}), a.now(t).Version, set); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			mark := markOf(a.now(t), form.places())
			if seen[mark] != "" {
				t.Errorf("%s: the mark is the same as after %s", name, seen[mark])
			}
			seen[mark] = name
		}
	}
}
