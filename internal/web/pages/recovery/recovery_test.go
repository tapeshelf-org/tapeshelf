package recovery

import (
	"bufio"
	"context"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/eventstream"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/elsewhere"
	"github.com/tapeshelf-org/tapeshelf/internal/web/render"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

func TestMain(m *testing.M) { golden.Main(m) }

// fake is the sample data with a library in which tapes can be marked.
type fake struct {
	*fixture.App
	did  []string
	fail error
}

func (f *fake) MarkTape(_ context.Context, id string, reason library.Condition, version int64) (library.Tape, error) {
	f.did = append(f.did, fmt.Sprintf("mark %s %s, version %d", id, reason, version))
	return library.Tape{}, f.fail
}

func (f *fake) FindTape(_ context.Context, id string, version int64) (library.Tape, error) {
	f.did = append(f.did, fmt.Sprintf("find %s, version %d", id, version))
	return library.Tape{}, f.fail
}

func (f *fake) KeepReplaced(_ context.Context, id string, version int64) (library.Tape, error) {
	f.did = append(f.did, fmt.Sprintf("keep %s, version %d", id, version))
	return library.Tape{}, f.fail
}

func now() time.Time { return golden.Now }

func handler(a *fake) *Handler {
	rd := render.New(slog.New(slog.DiscardHandler))
	return New(rd, sse.New(rd, a, eventstream.New(events.New(), a.StillAllowed)), a, now)
}

func catalogHandler(s fixture.Scenario) *CatalogHandler {
	rd, a := render.New(slog.New(slog.DiscardHandler)), fixture.Open(s)
	live := sse.New(rd, a, eventstream.New(events.New(), a.StillAllowed))
	elsewhere.NewKnocks(live, a, now)
	return NewCatalog(rd, live, a, now)
}

func send(h http.HandlerFunc, method, url, id, form string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, url, strings.NewReader(form))
	if form != "" {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	r.SetPathValue("id", id)
	rec := httptest.NewRecorder()
	accesstest.As(accesstest.Owner, h).ServeHTTP(rec, r)
	return rec
}

func checkPage(t *testing.T, name string, rec *httptest.ResponseRecorder) string {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("%s: status %d", name, rec.Code)
	}
	body := rec.Body.String()
	golden.CheckPage(t, name, body)
	return body
}

func TestPages(t *testing.T) {
	h := handler(&fake{App: fixture.Open(fixture.Everyday)})
	all := checkPage(t, "page-lost", send(h.LostPage, "GET", routes.TapeLost("T005"), "T005", ""))
	all += checkPage(t, "page-rebuild", send(h.RebuildPage, "GET", routes.TapeRebuild("T001"), "T001", ""))
	all += text(t, Lost(newLost(of(t, fixture.Everyday, "T005"), golden.Now))) + text(t, Rebuild(newRebuild(of(t, fixture.Everyday, "T001"), golden.Now)))
	first := checkPage(t, "page-unreadable", send(h.Unreadable, "GET", routes.TapeUnreadable("T001", false, ""), "T001", ""))
	all += first
	for _, s := range fixture.Scenarios {
		all += checkPage(t, "page-catalog-"+string(s), send(catalogHandler(s).Page, "GET", routes.Recovery(), "", ""))
	}
	for _, page := range []http.HandlerFunc{h.LostPage, h.RebuildPage, h.Files, h.Unreadable} {
		// T010 has only a number: a job is going to write it.
		for _, id := range []string{"T999", "T010", "<b>"} {
			if rec := send(page, "GET", "/", id, ""); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "There is no tape") || !strings.Contains(rec.Body.String(), `<nav class="sidebar"`) {
				t.Errorf("%s: %d %s", id, rec.Code, rec.Body)
			}
		}
	}

	// A misspelt class does nothing in a browser.
	golden.WantStyles(t, all)
}

func (f *fake) RebuildTape(_ context.Context, id string, wait bool) (*job.Job, error) {
	f.did = append(f.did, fmt.Sprintf("rebuild %s %t", id, wait))
	return nil, f.fail
}

func (f *fake) MissingFiles(_ context.Context, id string, page paging.Request) (paging.Page[app.UnreadableFile], error) {
	if page.Cursor != "" {
		return paging.Page[app.UnreadableFile]{}, nil
	}
	return paging.Page[app.UnreadableFile]{Next: "x", Items: []app.UnreadableFile{
		{Unreadable: catalog.Unreadable{Path: "/storage/a", Size: 5, PartSize: 5}},
		{Unreadable: catalog.Unreadable{Path: "/storage/b", Size: 5, PartSize: 5}, Tapes: []app.OtherCopy{{Tape: "T101", Place: "Office"}}},
	}}, f.fail
}

// What a rebuilt tape lacks is a list like that of a check.
func TestMissing(t *testing.T) {
	h := handler(&fake{App: fixture.Open(fixture.Everyday)})
	body := checkPage(t, "page-missing", send(h.Missing, "GET", routes.TapeMissing("T006", ""), "T006", ""))
	for _, want := range []string{"Files that T006 lacks", "/storage/a", copy.RecoveryNowhere, "T101 at Office", `href="/tapes/T006/missing?after=x"`} {
		if !strings.Contains(body, want) {
			t.Errorf("the list does not have %q", want)
		}
	}
	if body := send(h.Missing, "GET", routes.TapeMissing("T006", "x"), "T006", "").Body.String(); !strings.Contains(body, copy.MissingNone) {
		t.Error("an empty list says nothing")
	}
	h = handler(&fake{App: fixture.Open(fixture.Everyday), fail: fault.New(fault.NotFound, "There is no tape T999.")})
	if rec := send(h.Missing, "GET", "/", "T999", ""); rec.Code != http.StatusNotFound {
		t.Errorf("a tape that does not exist: %d", rec.Code)
	}
}

// The two buttons differ only in whether the job waits for a copy that is away.
func TestRebuildButton(t *testing.T) {
	a := &fake{App: fixture.Open(fixture.Everyday)}
	h := handler(a)
	for _, form := range []string{"wait_for_copy=false", "wait_for_copy=true", ""} {
		if rec := send(h.Rebuild, "POST", routes.TapeRebuild("T001"), "T001", form); rec.Code != http.StatusOK {
			t.Errorf("%s: %d %s", form, rec.Code, rec.Body)
		}
	}
	if want := []string{"rebuild T001 false", "rebuild T001 true", "rebuild T001 false"}; !slices.Equal(a.did, want) {
		t.Errorf("the application did %q", a.did)
	}
	a.fail = fault.New(fault.Conflict, "No drive here can write the tape.")
	if rec := send(h.Rebuild, "POST", routes.TapeRebuild("T001"), "T001", ""); !strings.Contains(rec.Body.String(), "No drive here can write the tape.") {
		t.Errorf("a refusal: %d %s", rec.Code, rec.Body)
	}
}

// The list goes on until its end, and says where each file is.
func TestUnreadable(t *testing.T) {
	h := handler(&fake{App: fixture.Open(fixture.Everyday)})
	more := regexp.MustCompile(`href="(/tapes/T001/unreadable\?after=[^"]*)"`)
	files, pages := 0, 0
	for url := routes.TapeUnreadable("T001", false, ""); url != ""; pages++ {
		body := send(h.Unreadable, "GET", url, "T001", "").Body.String()
		files += strings.Count(body, `<th scope="row"`)
		url = ""
		if next := more.FindStringSubmatch(body); next != nil {
			url = html.UnescapeString(next[1])
		}
	}
	if files != 2_140 || pages != 22 {
		t.Errorf("%d pages have %d files", pages, files)
	}
	for id, want := range map[string]string{"T001": copy.UnreadableNoneLost, "T002": copy.UnreadableNoneLost} {
		if body := send(h.Unreadable, "GET", routes.TapeUnreadable(id, true, ""), id, "").Body.String(); !strings.Contains(html.UnescapeString(body), want) {
			t.Errorf("%s has nothing that is nowhere else, and says %s", id, body)
		}
	}

	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	vm := newUnreadable("T001", false, false, paging.Page[app.UnreadableFile]{Next: "x", Items: []app.UnreadableFile{
		{Unreadable: catalog.Unreadable{Path: "/a", Size: 5e9, PartSize: 5e9, OnNAS: true}, Tapes: []app.OtherCopy{{Tape: "T101", Place: "Office", Verified: &now}, {Tape: "T002"}}},
		{Unreadable: catalog.Unreadable{Path: "/b", Size: 5e12, PartSize: 2e12}, Tapes: []app.OtherCopy{{Tape: "T101", Place: "Office", Suspect: true}}},
		{Unreadable: catalog.Unreadable{Path: "/c", Size: 5, PartSize: 5}},
	}}, golden.Now)
	var got []string
	for _, r := range vm.Rows {
		got = append(got, r.Path+" "+r.Size+": "+strings.Join(r.Where, " / "))
	}
	if want := []string{"/a 5.0 GB: Your NAS / T101 at Office, read back on Dec 9 / T002", "/b 2.00 TB of 5.00 TB: T101 at Office, but suspect itself", "/c 5 B: "}; !slices.Equal(got, want) {
		t.Errorf("the rows are %q, want %q", got, want)
	}
	if vm = newUnreadable("T001", true, true, paging.Page[app.UnreadableFile]{Next: "x"}, golden.Now); vm.None != copy.UnreadableNoneHere || vm.Next != "/tapes/T001/unreadable?after=x&lost=true" {
		t.Errorf("a page without a file says %q, and leads to %s", vm.None, vm.Next)
	}
}

func TestList(t *testing.T) {
	h := handler(&fake{App: fixture.Open(fixture.Everyday)})
	rec := send(h.Files, "GET", routes.TapeLostFiles("T005"), "T005", "")
	lines := strings.Split(strings.TrimSuffix(rec.Body.String(), "\n"), "\n")
	if rec.Code != 200 || len(lines) != 109 || lines[0] != "28400000\t/storage/photos/2023/04/DSC_0001.NEF" || rec.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Errorf("%d with %d lines, the first is %q", rec.Code, len(lines), lines[0])
	}
}

// Each line is one file, also if its name has a line break.
func TestListWithAnOddName(t *testing.T) {
	h := handler(&fake{App: fixture.Open(fixture.Everyday)})
	h.app = oddName{h.app}
	rec := send(h.Files, "GET", routes.TapeLostFiles("T005"), "T005", "")
	if got, want := rec.Body.String(), "7\t/storage/a␊9␉␊b\n"; got != want {
		t.Errorf("the list is %q, want %q", got, want)
	}
}

type oddName struct{ App }

func (oddName) OnlyOnTape(context.Context, string) ([]catalog.NowhereElse, error) {
	return []catalog.NowhereElse{{Size: 7, Path: "/storage/a\n9\t\nb"}}, nil
}

func TestActions(t *testing.T) {
	tests := []struct {
		name, url, form string
		do              func(*Handler) http.HandlerFunc
		fail            error
		did             string
		code            int
		redirect, has   string
	}{
		{"lost", routes.TapeLost("T005"), "reason=lost&version=3", func(h *Handler) http.HandlerFunc { return h.Mark }, nil, "mark T005 lost, version 3", 200, "", `id="recovery-lost-T005"`},
		{"and rebuild", routes.TapeLostAndRebuild("T005"), "reason=damaged", func(h *Handler) http.HandlerFunc { return h.Mark }, nil, "mark T005 damaged, version 0", 200, "/tapes/T005/rebuild", ""},
		{
			"refused", routes.TapeLostAndRebuild("T005"), "reason=lost", func(h *Handler) http.HandlerFunc { return h.Mark },
			fault.New(fault.Conflict, "T005 is needed by job #58."), "mark T005 lost, version 0", 409, "", "T005 is needed by job #58.",
		},
		{
			"too late", routes.TapeLost("T005"), "reason=destroyed&version=x", func(h *Handler) http.HandlerFunc { return h.Mark },
			fault.CheckVersion(3, 2), "mark T005 destroyed, version -1", 409, "", `id="recovery-lost-T005"`,
		},
		{"found", routes.TapeFound("T005"), "version=4", func(h *Handler) http.HandlerFunc { return h.Find }, nil, "find T005, version 4", 200, "", `id="recovery-lost-T005"`},
		{"not found", routes.TapeFound("T005"), "", func(h *Handler) http.HandlerFunc { return h.Find }, fault.New(fault.Conflict, "T005 still counts."), "find T005, version 0", 409, "", "T005 still counts."},
		{"kept", routes.TapeKeep("T005"), "version=4", func(h *Handler) http.HandlerFunc { return h.Keep }, nil, "keep T005, version 4", 200, "", `id="recovery-lost-T005"`},
		{"not kept", routes.TapeKeep("T005"), "", func(h *Handler) http.HandlerFunc { return h.Keep }, fault.New(fault.Conflict, "T005 still counts."), "keep T005, version 0", 409, "", "T005 still counts."},
	}
	for _, tt := range tests {
		a := &fake{App: fixture.Open(fixture.Everyday), fail: tt.fail}
		rec := send(tt.do(handler(a)), "POST", tt.url, "T005", tt.form)
		if rec.Code != tt.code || !slices.Equal(a.did, []string{tt.did}) || rec.Header().Get("HX-Redirect") != tt.redirect || !strings.Contains(rec.Body.String(), tt.has) {
			t.Errorf("%s: %d to %q after %v: %.300s", tt.name, rec.Code, rec.Header().Get("HX-Redirect"), a.did, rec.Body)
		}
	}
}

// of returns the data of a tape, with changes.
func of(t *testing.T, s fixture.Scenario, id string, change ...func(*app.RecoveryPlan)) data {
	t.Helper()
	d, err := handler(&fake{App: fixture.Open(s)}).load(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range change {
		c(&d.plan)
	}
	return d
}

func is(c library.Condition) func(*app.RecoveryPlan) {
	return func(p *app.RecoveryPlan) {
		p.Tape.Condition, p.Tape.State, p.Can, p.Damage = c, library.State(c), library.CanMark(c), nil
	}
}

func inPlace(p *app.RecoveryPlan)    { p.Successor = "T012" }
func inDrive(p *app.RecoveryPlan)    { p.InDrive = true }
func needsJob(p *app.RecoveryPlan)   { p.Job = 58 }
func lacks(p *app.RecoveryPlan)      { p.Tape.Missing = 3 }
func rebuilds(p *app.RecoveryPlan)   { p.Rebuild = &job.Job{ID: 62, State: job.Queued, Position: 4} }
func noEstimate(p *app.RecoveryPlan) { p.Write, p.Check, p.Blank, p.ScannedAt = 0, 0, nil, nil }

func onlyThere(p *app.RecoveryPlan) {
	p.OnNAS, p.OnTapes, p.Nowhere, p.Others, p.Copies = catalog.Amount{}, catalog.Amount{}, p.Files, nil, nil
}

// replaced is a tape whose place another one has taken.
func noEnd(p *app.RecoveryPlan) { p.Tape.NoEndAt = &golden.Now }

func replaced(p *app.RecoveryPlan) {
	if p.Tape.Condition == library.Replaced {
		p.Tape.ReplacedBy = "T012"
	}
	p.Successor, p.Can = "T012", slices.DeleteFunc(p.Can, func(c library.Condition) bool { return c == library.OK })
}

func keepAs(p *app.RecoveryPlan)     { p.KeepAs = 3 }
func wasDamaged(p *app.RecoveryPlan) { p.Tape.WasDamaged = true }
func notKept(p *app.RecoveryPlan) {
	p.KeepRefused = "T001 cannot count as a copy again: it was never complete."
}

// reads says what a check has found on a tape. The files that nobody else has are the last ones.
func reads(percent int, readable, unreadable int64) func(*app.RecoveryPlan) {
	return func(p *app.RecoveryPlan) {
		p.Tape.Suspect = true
		d := &library.Damage{Others: p.Others}
		d.At, d.Percent = golden.Now.AddDate(0, 0, -3), percent
		d.Readable.Files, d.Unreadable.Files, d.NotRead.Files = readable, unreadable, p.Files.Files-readable-unreadable
		if d.OnTapes = p.OnTapes; readable == p.Files.Files {
			d.Others, d.OnTapes = nil, catalog.Amount{}
		}
		d.OnNAS.Files = unreadable + d.NotRead.Files - d.OnTapes.Files
		if d.NotRead.Files > 0 {
			d.OnlyHere = p.Nowhere
			d.OnNAS.Files -= p.Nowhere.Files
		} else if unreadable > 0 {
			d.Nowhere = p.Nowhere
			d.OnNAS.Files -= p.Nowhere.Files
		}
		p.Damage, p.CleanedAt = d, nil
	}
}

func suspect(p *app.RecoveryPlan) { p.Tape.Suspect, p.Damage = true, nil }

func nobodyKnows(p *app.RecoveryPlan) { p.Damage = nil; p.Tape.Condition = library.Damaged }

func TestLost(t *testing.T) {
	tests := []struct {
		name   string
		d      data
		safe   string // the first sentence
		now    string
		reason string // the choices
		button string // in the box about now
	}{
		{"photos", of(t, fixture.Everyday, "T005"), "109 of the 24,310 files on T005 exist nowhere else.", "", "lost damaged destroyed", ""},
		{"with a copy", of(t, fixture.Everyday, "T001"), "Without T001, you still have everything that is on it: 12,903 files.", "", "lost damaged destroyed", ""},
		{"the copy", of(t, fixture.Everyday, "T102"), "Without T102, you still have everything that is on it: 178 files.", "", "lost damaged destroyed", ""},
		{"snapshots", of(t, fixture.Migration, "T009"), "3,156 of the 24,550 files on T009 exist nowhere else.", "", "lost damaged destroyed", ""},
		{"in use", of(t, fixture.Everyday, "T008"), "Without T008, you still have everything that is on it: 2,218 files.", "", "", ""},
		{"first tape", of(t, fixture.FreshInstall, "T001"), "No files are on it yet.", "", "", ""},
		{"in the drive", of(t, fixture.Everyday, "T005", inDrive), "109 of the 24,310 files on T005 exist nowhere else.", "", "damaged", ""},
		{"lost", of(t, fixture.Everyday, "T005", is(library.Lost)), "109 of the 24,310 files on T005 exist nowhere else.", "T005 is marked as lost", "damaged destroyed", "I found T005"},
		{"lost in the drive", of(t, fixture.Everyday, "T005", is(library.Lost), inDrive), "109 of the 24,310 files on T005 exist nowhere else.", "T005 is marked as lost", "damaged", "I found T005"},
		{"lost for a job", of(t, fixture.Everyday, "T005", is(library.Lost), needsJob), "109 of the 24,310 files on T005 exist nowhere else.", "T005 is marked as lost", "", "I found T005"},
		{"being replaced", of(t, fixture.Everyday, "T005", is(library.Lost), inPlace), "109 of the 24,310 files on T005 exist nowhere else.", "T005 is marked as lost", "damaged destroyed", "I found T005"},
		{"too late", of(t, fixture.Everyday, "T005", is(library.Lost), replaced), "109 of the 24,310 files on T005 exist nowhere else.", "T005 is marked as lost", "damaged destroyed", ""},
		{"damaged", of(t, fixture.Everyday, "T005", is(library.Damaged)), "109 of the 24,310 files on T005 exist nowhere else.", "T005 is marked as damaged", "destroyed", ""},
		{"damaged without an end", of(t, fixture.Everyday, "T005", is(library.Damaged), noEnd), "109 of the 24,310 files on T005 exist nowhere else.", "T005 is marked as damaged", "destroyed", ""},
		{"lost without an end", of(t, fixture.Everyday, "T005", is(library.Lost), noEnd), "109 of the 24,310 files on T005 exist nowhere else.", "T005 is marked as lost", "damaged destroyed", "I found T005"},
		{"replaced without an end", of(t, fixture.Everyday, "T001", is(library.Replaced), replaced, keepAs, noEnd), "Without T001, you still have everything that is on it: 12,903 files.", "T001 was replaced", "destroyed", "Keep T001 as damaged"},
		{"destroyed", of(t, fixture.Everyday, "T005", is(library.Destroyed)), "109 of the 24,310 files on T005 exist nowhere else.", "T005 is marked as destroyed", "", ""},
		{"replaced", of(t, fixture.Everyday, "T001", is(library.Replaced), replaced, keepAs), "Without T001, you still have everything that is on it: 12,903 files.", "T001 was replaced", "destroyed", "Keep T001 as copy 3"},
		{"replaced when it was damaged", of(t, fixture.Everyday, "T001", is(library.Replaced), replaced, keepAs, wasDamaged), "Without T001, you still have everything that is on it: 12,903 files.", "T001 was replaced", "destroyed", "Keep T001 as damaged"},
		{"replaced for good", of(t, fixture.Everyday, "T001", is(library.Replaced), replaced, notKept), "Without T001, you still have everything that is on it: 12,903 files.", "T001 was replaced", "destroyed", ""},
		{"retired", of(t, fixture.Everyday, "T001", is(library.Retired)), "Without T001, you still have everything that is on it: 12,903 files.", "T001 was retired", "destroyed", ""},
		{"the only one", of(t, fixture.Everyday, "T005", onlyThere, noEstimate), "Nothing else has what is on T005: 24,310 files.", "", "lost damaged destroyed", ""},
	}
	for _, tt := range tests {
		vm := newLost(tt.d, golden.Now)
		golden.Check(t, "lost-"+strings.ReplaceAll(tt.name, " ", "-"), Lost(vm))
		var is, reasons, button string
		if vm.Now != nil {
			if is = vm.Now.Title; len(vm.Now.Actions) > 0 {
				button = vm.Now.Actions[0].Label
			}
		}
		checked := 0
		for _, r := range vm.Ask.Reasons {
			reasons = strings.TrimSpace(reasons + " " + r.Value)
			if r.Checked {
				checked++
			}
			if r.Do.Mark.Value != r.Value || (r.Value != "lost") != (r.Do.Mark.Confirm != "") || r.Do.Rebuild.Label != "" && r.Do.Rebuild.Confirm != r.Do.Mark.Confirm {
				t.Errorf("%s: for %s, the buttons are %+v", tt.name, r.Value, r.Do)
			}
		}
		if vm.Safe.Title != tt.safe || is != tt.now || reasons != tt.reason || button != tt.button || checked != min(1, len(vm.Ask.Reasons)) {
			t.Errorf("%s: %q, %q, [%s], %q, %d are checked", tt.name, vm.Safe.Title, is, reasons, button, checked)
		}
	}

	// T001 has failed its check, so that is what happened.
	if vm := newLost(of(t, fixture.Everyday, "T001"), golden.Now); !vm.Ask.Reasons[1].Checked {
		t.Errorf("after a failed check, the reasons are %+v", vm.Ask.Reasons)
	}
	// A job that only waits for the tape does not keep anybody from giving it up.
	rests := func(p *app.RecoveryPlan) { p.JobRests = true }
	if ask := newLost(of(t, fixture.Everyday, "T005", needsJob, rests), golden.Now).Ask; ask.Blocked != "" || len(ask.Reasons) != 3 {
		t.Errorf("while a job waits for the tape: %+v", ask)
	}
	// Nobody is asked to write what is nowhere, what is being written already, or an older copy.
	older := func(p *app.RecoveryPlan) { p.Tape.PartOf = "T007" }
	for name, change := range map[string]func(*app.RecoveryPlan){"only there": onlyThere, "in its place": inPlace, "under way": rebuilds, "older": older} {
		if do := newLost(of(t, fixture.Everyday, "T005", change), golden.Now).Ask.Reasons[0].Do; do.RebuildURL != "" {
			t.Errorf("%s: the page offers %q", name, do.Rebuild.Label)
		}
	}
}

// No page promises that a check makes a tape without an end of data count again, and none sends somebody to LTFS
// on another computer, which can make the tape unreadable.
func TestNothingHelpsATapeWithoutAnEnd(t *testing.T) {
	older := func(p *app.RecoveryPlan) { p.Tape.PartOf, p.Refused = "T007", "T005 is an older copy of T007." }
	for name, d := range map[string]data{
		"photos":                        of(t, fixture.Everyday, "T005", is(library.Damaged), noEnd),
		"read by a check":               of(t, fixture.Everyday, "T005", is(library.Damaged), noEnd, reads(80, 20_000, 4_310)),
		"nobody knows all of it":        of(t, fixture.Everyday, "T005", is(library.Damaged), noEnd, unlisted),
		"an older copy":                 of(t, fixture.Everyday, "T005", older, is(library.Damaged), noEnd),
		"an older copy, not all known":  of(t, fixture.Everyday, "T005", older, is(library.Damaged), noEnd, unlisted),
		"snapshots":                     of(t, fixture.Migration, "T009", is(library.Damaged), noEnd),
		"snapshots, not all known":      of(t, fixture.Everyday, "T009", is(library.Damaged), noEnd, unlisted),
		"in a chain":                    of(t, fixture.LongChain, "T010", is(library.Damaged), noEnd),
		"lost":                          of(t, fixture.Everyday, "T005", is(library.Lost), noEnd),
		"lost, and nothing rebuilds it": of(t, fixture.Everyday, "T005", older, is(library.Lost), noEnd),
		"replaced":                      of(t, fixture.Everyday, "T001", is(library.Replaced), replaced, keepAs, noEnd),
	} {
		lost := newLost(d, golden.Now)
		pages := text(t, Lost(lost)) + text(t, Rebuild(newRebuild(d, golden.Now)))
		for _, r := range lost.Ask.Reasons {
			pages += " " + r.Do.Mark.Confirm
		}
		for _, not := range []string{"it counts again", "It counts again", "counts again only after", "makes it copy", "Mount the tape with LTFS", "by hand", "while it counts", "it is what it was"} {
			if strings.Contains(pages, not) {
				t.Errorf("%s: the pages say %q", name, not)
			}
		}
		if !strings.Contains(pages, "no end of data after a power cut") {
			t.Errorf("%s: the pages do not say what has happened", name)
		}
		if snapshots := strings.HasPrefix(name, "snapshots") || name == "in a chain"; snapshots && strings.Contains(pages, "Add a check") {
			t.Errorf("%s: the page offers a check, which changes nothing", name)
		}
	}
	d := of(t, fixture.Migration, "T009", is(library.Damaged), noEnd)
	vm := newRebuild(d, golden.Now)
	if vm.Stop == nil || !slices.ContainsFunc(vm.Stop.Actions, func(a ui.Action) bool { return a.Label == copy.SnapshotsTake }) {
		t.Errorf("the page about the tape of snapshots does not offer to take one now: %+v", vm.Stop)
	}
	golden.Check(t, "rebuild-snapshots-no-end", Rebuild(vm))
}

// Nothing makes a new tape in the place of an older copy or of a tape of snapshots, and only a
// confirmed restore reads a damaged one. So the question says what is not safe any more, and the page about the rebuild what somebody can still do.
func TestATapeThatNothingRebuilds(t *testing.T) {
	older := func(p *app.RecoveryPlan) { p.Tape.PartOf, p.Refused = "T007", "T005 is an older copy of T007." }
	nothingGone := func(p *app.RecoveryPlan) { p.OnNAS, p.Nowhere, p.Folders = p.Files, catalog.Amount{}, nil }
	failed := func(p *app.RecoveryPlan) { p.Damage = &library.Damage{Reading: catalog.Reading{Readable: p.Files}} }
	const (
		before  = "restore what only it has before you mark it, while it still counts."
		unknown = "It can also have files that the catalog does not know"
		only    = "Only this tape has 109 files. They count as safe nowhere after that. They can still be restored from it, after a question"
	)
	for _, tt := range []struct {
		name         string
		d            data
		steps        []string
		confirm      []string
		notInConfirm string
		rebuild      []string
		notInRebuild string
	}{
		{"it counts", of(t, fixture.Everyday, "T005", older), []string{"Only T005 has 109 files.", before}, []string{only}, unknown, nil, "Rebuild now"},
		{"nobody knows all of it", of(t, fixture.Everyday, "T005", older, unlisted), []string{before, unknown}, []string{only, unknown, "no check can make the tape count again"}, "", []string{"Check T005 first"}, "Rebuild now"},
		{
			"everything is somewhere else", of(t, fixture.Everyday, "T005", older, nothingGone), []string{"Nothing makes a new tape in its place"},
			[]string{"exists somewhere else, so a restore reads the other tapes afterwards."}, "Only this tape", nil, "Rebuild now",
		},
		{
			"its check has failed", of(t, fixture.Everyday, "T005", older, unlisted, failed), []string{before}, []string{only}, "",
			[]string{"T005 is not rebuilt", "109 files are only on this tape.", "restore what only this tape has now, while it still counts", "not all of them can be read", "See the 109 files"}, "rebuild it",
		},
		{"it is lost", of(t, fixture.Everyday, "T005", older, is(library.Lost)), []string{"mark it as found instead"}, []string{only}, unknown, []string{"T005 is not rebuilt"}, "Rebuild now"},
		{
			"it is damaged", of(t, fixture.Everyday, "T005", older, is(library.Damaged), unlisted), nil, nil, "",
			[]string{"A restore asks before it reads it", "T005 is not rebuilt", "restore then what only it has", "Add a check to the queue"}, "ebuild it",
		},
		{"its check has failed, and all of it is known", of(t, fixture.Everyday, "T005", older, failed), []string{before}, []string{only}, unknown, []string{"Restore what you need of that now, while the tape still counts"}, "ebuild it"},
		{"it is damaged, and all of it is known", of(t, fixture.Everyday, "T005", older, is(library.Damaged)), nil, nil, "", []string{"If not, restore what only it has", "asks before it reads a damaged tape."}, "ebuild it"},
		{"the catalog knows nothing of it", of(t, fixture.Everyday, "T005", older, is(library.Damaged), unlisted, nothing, failed), nil, nil, "", []string{"nothing makes a new tape in its place"}, "rebuild it"},
		{"snapshots, damaged", of(t, fixture.Everyday, "T009", is(library.Damaged), unlisted), nil, nil, "", []string{"T009 can have files that the catalog does not know", "restore then what only it has"}, "Rebuild now"},
		{"snapshots", of(t, fixture.Everyday, "T009", unlisted), []string{"Only T009 has", before, unknown}, []string{"Only this tape has", unknown}, "", nil, "Rebuild now"},
	} {
		vm := newLost(tt.d, golden.Now)
		i := slices.IndexFunc(vm.Ask.Reasons, func(r ReasonVM) bool { return r.Value == string(library.Damaged) })
		if (i >= 0) != (tt.steps != nil) {
			t.Fatalf("%s: the reasons are %+v", tt.name, vm.Ask.Reasons)
		}
		if i >= 0 {
			do := vm.Ask.Reasons[i].Do
			steps := strings.Join(do.Steps, " ")
			for _, want := range tt.steps {
				if !strings.Contains(steps, want) {
					t.Errorf("%s: the steps are %q, want %q", tt.name, steps, want)
				}
			}
			for _, want := range tt.confirm {
				if !strings.Contains(do.MarkAlone.Confirm, want) {
					t.Errorf("%s: the question is %q, want %q", tt.name, do.MarkAlone.Confirm, want)
				}
			}
			if tt.notInConfirm != "" && strings.Contains(do.MarkAlone.Confirm, tt.notInConfirm) {
				t.Errorf("%s: the question is %q", tt.name, do.MarkAlone.Confirm)
			}
			if do.MarkAlone.URL != routes.TapeLost(tt.d.plan.Tape.ID) || strings.Contains(steps, "can go on the new tape") {
				t.Errorf("%s: %+v", tt.name, do)
			}
		}
		page := text(t, Rebuild(newRebuild(tt.d, golden.Now)))
		for _, want := range tt.rebuild {
			if !strings.Contains(page, want) {
				t.Errorf("%s: the page about the rebuild does not say %q", tt.name, want)
			}
		}
		if strings.Contains(page, tt.notInRebuild) {
			t.Errorf("%s: the page about the rebuild says %q", tt.name, tt.notInRebuild)
		}
	}
	golden.Check(t, "lost-older", Lost(newLost(of(t, fixture.Everyday, "T005", older, unlisted), golden.Now)))
	golden.Check(t, "rebuild-older", Rebuild(newRebuild(of(t, fixture.Everyday, "T005", older, is(library.Damaged), unlisted), golden.Now)))
}

// sum adds up what a list of sources says, as far as it is a number.
func sum(t *testing.T, all []SourceVM) (total int) {
	t.Helper()
	for _, s := range all {
		digits := strings.ReplaceAll(strings.Split(s.Amount, " ")[0], ",", "")
		n := 0
		for _, c := range digits {
			if c < '0' || c > '9' {
				n = 0
				break
			}
			n = 10*n + int(c-'0')
		}
		total += n
	}
	return total
}

func TestRebuild(t *testing.T) {
	tests := []struct {
		name    string
		d       data
		stop    string
		sources string // with their numbers
		total   int    // in the list
		actions int
	}{
		{"mockup", of(t, fixture.Everyday, "T001"), "", "1 T001, the parts that still read|2 Your NAS|3 T101, copy 2 at Family house", 12_903, 2},
		{"lost", of(t, fixture.Everyday, "T005", is(library.Lost)), "", "1 Your NAS| Nowhere else", 24_310, 1},
		{"lost with a copy", of(t, fixture.Everyday, "T001", is(library.Lost)), "", "1 Your NAS|2 T101, copy 2 at Family house", 12_903, 2},
		{"the copy is lost", of(t, fixture.Everyday, "T101", is(library.Lost)), "", "1 Your NAS|2 T001, copy 1 at Home", 12_903, 1},
		{"damaged and not read", of(t, fixture.Everyday, "T005", is(library.Damaged)), "", "1 T005, the parts that still read|2 Your NAS", 24_201, 1},
		{"damaged with a copy", of(t, fixture.Everyday, "T001", nobodyKnows), "", "1 T001, the parts that still read|2 Your NAS|3 T101, copy 2 at Family house", 12_903, 2},
		{"destroyed", of(t, fixture.Migration, "T005", is(library.Destroyed), noEstimate), "", "1 Your NAS| Gone", 24_310, 1},
		{"nothing left", of(t, fixture.Everyday, "T005", is(library.Lost), onlyThere), "Nothing is left to rebuild it from", "", 0, 0},
		{"only what it reads", of(t, fixture.Everyday, "T005", is(library.Damaged), onlyThere), "", "1 T005, the parts that still read", 0, 1},
		{"fine", of(t, fixture.Everyday, "T006"), "T006 is fine", "", 0, 0},
		{"failed and nowhere else", of(t, fixture.Everyday, "T005", is(library.Damaged), reads(80, 20_000, 4_310)), "", "1 T005, the parts that still read|2 Your NAS| Gone", 24_310, 1},
		{"read to the middle", of(t, fixture.Everyday, "T005", is(library.Damaged), reads(10, 9_000, 1_000)), "", "1 T005, the parts that still read|2 Your NAS| Not read yet", 24_310, 1},
		{"read without an error", of(t, fixture.Everyday, "T001", is(library.Damaged), reads(100, 5_000, 0), needsJob), "", "1 T001, the parts that still read|2 Your NAS|3 T101, copy 2 at Family house", 12_903, 2},
		{"only the description", of(t, fixture.Everyday, "T001", reads(100, 12_903, 0)), "", "1 T001, the parts that still read", 12_903, 1},
		{"dead", of(t, fixture.Everyday, "T005", reads(0, 0, 24_310)), "", "1 Your NAS| Gone", 24_310, 1},
		{"suspect", of(t, fixture.Everyday, "T005", suspect), "T005 has to be checked first", "", 0, 0},
		{"replaced", of(t, fixture.Everyday, "T001", is(library.Replaced), replaced), "T012 is in its place", "", 0, 0},
		{"retired", of(t, fixture.Everyday, "T001", is(library.Retired)), "There is nothing to rebuild", "", 0, 0},
		{"under way", of(t, fixture.Everyday, "T005", is(library.Lost), rebuilds), "Job #62 rebuilds this volume", "", 0, 0},
		{"waits", of(t, fixture.Everyday, "T005", is(library.Lost), rebuilds, func(p *app.RecoveryPlan) { p.Rebuild.State = job.Waiting }), "Job #62 rebuilds this volume", "", 0, 0},
		{"lacks files", of(t, fixture.Everyday, "T006", lacks), "T006 lacks 3 files", "", 0, 0},
		{"first tape", of(t, fixture.FreshInstall, "T001", is(library.Damaged)), "There is nothing to rebuild", "", 0, 0},
		{"no file is known", of(t, fixture.Everyday, "T005", is(library.Damaged), unlisted, nothing), "Nobody knows everything that is on T005", "", 0, 0},
		{"no file is known and lost", of(t, fixture.Everyday, "T005", is(library.Lost), unlisted, nothing), "Nobody knows everything that is on T005", "", 0, 0},
		{"no file is known and in use", of(t, fixture.Everyday, "T005", is(library.Damaged), unlisted, nothing, needsJob), "Nobody knows everything that is on T005", "", 0, 0},
	}
	for _, tt := range tests {
		vm := newRebuild(tt.d, golden.Now)
		golden.Check(t, "rebuild-"+strings.ReplaceAll(tt.name, " ", "-"), Rebuild(vm))
		stop := ""
		if vm.Stop != nil {
			stop = vm.Stop.Title
		}
		var sources []string
		for _, s := range vm.Sources {
			sources = append(sources, s.Number+" "+s.Title)
		}
		if got := strings.Join(sources, "|"); stop != tt.stop || got != tt.sources || sum(t, vm.Sources) != tt.total || len(vm.Actions) != tt.actions {
			t.Errorf("%s: %q, %q with %d files, %d buttons", tt.name, stop, got, sum(t, vm.Sources), len(vm.Actions))
		}
		// A check is offered as long as it can find out something.
		var offers []ui.Action
		if tt.d.plan.Tape.Missing > 0 {
			if a := vm.Stop.Actions; len(a) != 1 || a[0].URL != routes.TapeRebuild("T006") || a[0].Value != "true" || vm.Stop.Links[0].Href != "/tapes/T006/missing" {
				t.Errorf("%s: %+v", tt.name, vm.Stop)
			}
			continue
		}
		for _, n := range []*NoticeVM{vm.Now, vm.Stop} {
			if n != nil {
				offers = append(offers, n.Actions...)
			}
		}
		p := tt.d.plan
		unknown := p.Tape.Condition == library.Damaged || p.Tape.Suspect
		if want := hasTape(tt.d) && unknown && (p.Files.Files > 0 || p.Tape.Unlisted) && p.Job == 0 && (p.Damage == nil || p.Damage.NotRead.Files > 0); (len(offers) == 1) != want || want && offers[0].URL != routes.TapeCheck(p.Tape.ID) {
			t.Errorf("%s: the page offers %+v", tt.name, offers)
		}
		// As long as somebody has the old tape, the page says to keep it.
		if hasTape(tt.d) && vm.Stop == nil && !strings.Contains(vm.New.OldNote, "keep it until") {
			t.Errorf("%s: the old tape is: %s", tt.name, vm.New.OldNote)
		}
	}
	if vm := newRebuild(of(t, fixture.Everyday, "T001"), golden.Now); !strings.Contains(vm.Away[0].Text, "the new tape gets 12,894 files. The other 9 files can follow the next time T101") {
		t.Errorf("without the copy: %s", vm.Away[0].Text)
	}
}

// Somebody who may only read sees what is safe, and no question.
func TestWhoMayNot(t *testing.T) {
	d := of(t, fixture.Everyday, "T005")
	may := func(allowed ...string) context.Context {
		return ui.WithMay(t.Context(), func(_, target string) bool {
			u, err := url.Parse(target)
			return err == nil && slices.Contains(allowed, u.Path)
		})
	}
	html := func(ctx context.Context, c templ.Component) string {
		var b strings.Builder
		if err := c.Render(ctx, &b); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	reader := html(may(), Lost(newLost(d, golden.Now)))
	if strings.Contains(reader, "<input") || strings.Contains(reader, "<button") || !strings.Contains(reader, "109 of the 24,310 files") {
		t.Error("a reader is asked what happened")
	}
	marks := html(may(routes.TapeLost("T005")), Lost(newLost(d, golden.Now)))
	if strings.Contains(marks, "and rebuild") || strings.Contains(marks, "Only mark") || !strings.Contains(marks, "Mark as lost") || strings.Contains(marks, "Show you the plan") {
		t.Error("the page offers to rebuild, which nobody can do")
	}
	plan := newRebuild(of(t, fixture.Everyday, "T001"), golden.Now)
	if page := html(may(), Rebuild(plan)); strings.Contains(page, "<button") || !strings.Contains(page, "Where the 12,903 files come from") {
		t.Error("a reader does not see the plan, or is asked to start it")
	}
}

// Every event that can change what a page says brings it again.
func TestEvents(t *testing.T) {
	lost, rebuild, working := sse.ID(lostID, "T005"), sse.ID(rebuildID, "T005"), sse.ID(jobID, "T005")
	wizard := []string{stepsID, tapesID, driveID, finishID}
	rd, a, bus := render.New(slog.New(slog.DiscardHandler)), fixture.Open(fixture.Everyday), events.New()
	live := sse.New(rd, a, eventstream.New(bus, a.StillAllowed))
	New(rd, live, &fake{App: a}, now)
	NewCatalog(rd, live, a, now)
	server := httptest.NewServer(accesstest.As(accesstest.Owner, http.HandlerFunc(live.Events)))
	defer server.Close()
	for _, tt := range []struct {
		event events.Event
		want  []string
	}{
		{events.TapeUpdated{Tape: "T101"}, append([]string{lost, rebuild}, wizard...)}, // another tape can have the files
		{events.DriveUpdated{Drive: "HU1"}, append([]string{lost, rebuild}, wizard...)},
		{events.JobUpdated{Job: 57}, append([]string{working}, wizard...)},
		{events.ScanProgress{}, []string{stepsID}},
		{events.ScanDone{}, []string{lost, rebuild, stepsID, finishID}},
		{events.QueueChanged{}, []string{lost, rebuild, working}},
		{events.CollectionUpdated{}, []string{lost, rebuild, stepsID}},
		{events.PlacesChanged{}, []string{lost, rebuild}},
		{events.TripUpdated{}, []string{lost, rebuild}},
		{events.BlankTapesChanged{}, []string{lost, rebuild}},
	} {
		r, err := http.NewRequestWithContext(t.Context(), "GET", server.URL+routes.Events(append([]string{lost, rebuild, working}, wizard...)...), nil)
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Last-Event-ID", strconv.FormatUint(bus.LastID(), 10))
		bus.Publish(tt.event)
		res, err := server.Client().Do(r)
		if err != nil {
			t.Fatal(err)
		}
		var message strings.Builder
		lines := bufio.NewScanner(res.Body)
		lines.Buffer(nil, 1<<20)
		for lines.Scan() {
			if lines.Text() == "" && strings.Contains(message.String(), "<hx-partial") {
				break
			}
			message.WriteString(lines.Text())
		}
		res.Body.Close()
		for _, id := range append([]string{lost, rebuild, working}, wizard...) {
			if got, want := strings.Contains(message.String(), `hx-target="#`+id+`"`), slices.Contains(tt.want, id); got != want {
				t.Errorf("%T brings %s: %t, want %t", tt.event, id, got, want)
			}
		}
	}
}
