package ui

import (
	"context"
	"io"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

func TestMain(m *testing.M) { golden.Main(m) }

func TestMarks(t *testing.T) {
	for _, tone := range []Tone{"", Ok, Warn, Bad, Info, Violet} {
		golden.Check(t, name("pill", tone, Muted), Pill("on NAS", tone))
		golden.Check(t, name("pill-small", tone, Muted), PillSmall("Archive", tone))
	}
	for _, fill := range []Fill{"", FillGrey, FillGreen, FillBlue, FillViolet, FillRed} {
		golden.Check(t, name("bar", fill, FillAccent), Bar(62, "62% written", fill))
		golden.Check(t, name("dot", fill, FillAccent), with(Dot(fill), text("waiting files")))
		golden.Check(t, name("stripe", fill, FillAccent), Stripe(fill))
	}
	golden.Check(t, "chip", Chip("", "node_modules/", ""))
	golden.Check(t, "chip-full", with(Chip(IconFolder, "/storage/games/ps5", "4.1 TB"), text("[remove]")))
}

func TestMeters(t *testing.T) {
	for name, p := range map[string]MeterProps{
		"mark": {Name: "Collected", Amount: "28 of 96 GB", Parts: []MeterPart{{29, FillBlue}}, Mark: &MeterMark{55, "tape starts, about 21:17"}},
		// The text of a mark near an end stays on the bar.
		"mark-at-the-end": {Name: "Buffer", Amount: "34 of 200 GB full", Parts: []MeterPart{{17, FillGrey}}, Mark: &MeterMark{100, "tape goes on"}},
		"mark-at-first":   {Name: "Buffer", Amount: "1 of 200 GB full", Mark: &MeterMark{2, "tape goes on"}},
		"parts":           {Name: "Collected", Amount: "72 of 96 GB · 30 GB wait", Parts: []MeterPart{{44, FillDim}, {31, FillBlue}}},
		"unknown":         {Name: "Found so far", Amount: "12 files", Unknown: true},
	} {
		golden.Check(t, "meter-"+name, Meter(p))
	}
}

func TestVolumes(t *testing.T) {
	written := VolumeProps{Title: "Vol. 1", Code: "T001", Pct: 97, BarLabel: "97% full", Fill: FillGrey, Note: "1.46 TB · full", Badge: "2/2", BadgeMeaning: "2 of 2 copies", BadgeTone: Ok}
	large := written
	large.Large = true
	golden.Check(t, "volume-written", with(Volumes("PS5"), VolumeChip(written)))
	golden.Check(t, "volume-large", VolumeChip(large))
	golden.Check(t, "volume-current", VolumeChip(VolumeProps{Title: "Vol. 3", Code: "T008", State: VolumeCurrent, Pct: 77, BarLabel: "77% full", Note: "1.15 TB ·", NoteStrong: "in drive", Badge: "copy 2 when full"}))
	golden.Check(t, "volume-planned", VolumeChip(VolumeProps{Title: "Vol. 4", State: VolumePlanned, Note: "queued · T011"}))
}

func TestBtn(t *testing.T) {
	for _, kind := range []BtnKind{"", BtnPrimary, BtnSolid, BtnDashed, BtnBare} {
		golden.Check(t, name("btn", kind, BtnOutline), Btn(BtnProps{Label: "Open job", Href: "/jobs", Kind: kind}))
	}
	for _, size := range []BtnSize{Size32, Size40, Size44, Size48} {
		golden.Check(t, "btn-"+strconv.Itoa(int(size)), Btn(BtnProps{Label: "Open job", Href: "/jobs", Size: size}))
	}
	golden.Check(t, "btn-glyph", Btn(BtnProps{Label: "Move up", Glyph: "↑", Href: "/jobs"}))
	golden.Check(t, "btn-icon", Btn(BtnProps{Label: "Refresh", Icon: IconRefresh, Href: "/jobs"}))
	golden.Check(t, "btn-submit", Btn(BtnProps{Label: "Find", Submit: true}))
	golden.Check(t, "btn-submit-value", Btn(BtnProps{Label: "Only the first", Submit: true, Name: "which", Value: "first"}))
	golden.Check(t, "btn-disabled-glyph", Btn(BtnProps{Label: "Move up", Glyph: "↑", Disabled: true}))
	// A link cannot be disabled, so these are buttons.
	golden.Check(t, "btn-disabled", Btn(BtnProps{Label: "Open job", Href: "/jobs", Disabled: true}))
	golden.Check(t, "btn-busy", Btn(BtnProps{Label: "Open job", Href: "/jobs", Busy: true}))
}

// The constants for the zero values must look like the zero values.
func TestZeroValues(t *testing.T) {
	golden.Check(t, "pill", Pill("on NAS", Muted))
	golden.Check(t, "bar", Bar(62, "62% written", FillAccent))
	golden.Check(t, "btn", Btn(BtnProps{Label: "Open job", Href: "/jobs", Kind: BtnOutline, Size: Size36}))
	golden.Check(t, "box", with(Box(BoxProps{Kind: BoxPanel}), text("content")))
	golden.Check(t, "two", with(Two(Ratio31), text("columns")))
}

func TestPageParts(t *testing.T) {
	golden.Check(t, "header", Header(HeaderProps{Title: "Jobs"}))
	golden.Check(t, "header-full", with(Header(HeaderProps{
		Back:    Link{Label: "Tapes", Href: "/tapes"},
		Title:   "Copy PS5 Vol. 2",
		Sub:     "T006 · 1.49 TB",
		SubLink: Link{Label: "What changed", Href: "/changes"},
	}), text("actions")))
	golden.Check(t, "header-pill", Header(HeaderProps{Title: "Photos", Pill: "Photos", Tone: Violet, Sub: "48,211 photos and videos"}))
	golden.Check(t, "footer", with(Footer(), text("buttons")))
	golden.Check(t, "tabs", Tabs("Files", []Tab{
		{Link: Link{Label: "By collection", Href: "/files"}, Current: true},
		{Link: Link{Label: "By tape", Href: "/files/tapes"}},
	}))
	trail := []TrailStep{{"✓ Drive", StepDone}, {"2 · Storage", StepCurrent}, {"3 · Your data", StepTodo}}
	golden.Check(t, "step-trail", StepTrail("Setup steps", trail, false))
	golden.Check(t, "step-trail-small", StepTrail("Setup steps", trail, true))
}

func TestBoxes(t *testing.T) {
	for _, kind := range []BoxKind{"", BoxRaised, BoxStrong, BoxInset, BoxDashed, BoxOk, BoxWarn, BoxBad, BoxInfo} {
		golden.Check(t, name("box", kind, BoxPanel), with(Box(BoxProps{Kind: kind}), text("content")))
	}
	golden.Check(t, "box-flush", with(Box(BoxProps{Flush: true}), with(BoxPart(), text("content"))))
	golden.Check(t, "box-stripe", with(Box(BoxProps{Stripe: FillGreen}), text("content")))
	golden.Check(t, "h2", H2("Drive", ""))
	golden.Check(t, "h2-full", with(H2("Queue", "runs in this order"), text("link")))
	golden.Check(t, "h2-large", with(H2Large("Queue", "runs in this order"), text("link")))
	for _, ratio := range []Ratio{"", Ratio32, RatioSide, RatioEqual} {
		golden.Check(t, name("two", ratio, Ratio31), with(Two(ratio), text("columns")))
	}
	golden.Check(t, "tile", with(Tiles("Summary"), Tile(TileProps{Label: "On tape", Value: "11.8 TB", Note: "9 volumes"})))
	golden.Check(t, "tile-warn", Tile(TileProps{Label: "Waiting", Value: "1.3 TB", Warn: true}))
	golden.Check(t, "tile-children", with(Tile(TileProps{Label: "Blank tapes"}), text("input")))
	golden.Check(t, "kv", with(KV(), with(KVRow("Size"), text("1.2 KB"))))
	golden.Check(t, "code", Code("environment:\n  KEY: <value>"))
}

func TestLists(t *testing.T) {
	golden.Check(t, "rows", with(Rows(), templ.Raw("<li>entry</li>")))
	golden.Check(t, "step-list", with(StepList(false), Step(StepProps{Title: "Plan"})))
	golden.Check(t, "step-list-lines", with(StepList(true), Step(StepProps{Title: "Swap tapes", Number: "2", Aside: "1 min"})))
	for _, state := range []StepState{"", StepTodo, StepCurrent, StepDone, StepWarned} {
		golden.Check(t, name("step", state, StepPlain), with(Step(StepProps{Title: "Plan", State: state}), text("2 new items")))
		golden.Check(t, name("step-number", state, StepPlain), with(Step(StepProps{Title: "Plan", Number: "1", State: state}), text("2 new items")))
	}
	golden.Check(t, "table", with(Table(TableProps{Label: "Files"}), templ.Raw("<tbody></tbody>")))
	golden.Check(t, "table-compact", with(Table(TableProps{Label: "Files", Compact: true}), templ.Raw("<tbody></tbody>")))
}

func TestForms(t *testing.T) {
	input := templ.Raw("<input>")
	golden.Check(t, "field", with(Field("Topic URL", ""), input))
	golden.Check(t, "field-hint", with(Field("Topic URL", "From compose.yml"), input))
	golden.Check(t, "field-inline", with(FieldInline("Items", ""), input))
	golden.Check(t, "field-inline-after", with(FieldInline("Start when", "is waiting"), input))
	golden.Check(t, "choice", Choice(ChoiceProps{Name: "gps", Value: "1", Title: "Save GPS location"}))
	golden.Check(t, "choice-radio", Choice(ChoiceProps{Radio: true, Name: "to", Value: "staging", Title: "/staging/restore/", Note: "Nothing on the NAS is touched.", Checked: true}))
	golden.Check(t, "choice-card", with(Choice(ChoiceProps{Card: true, Name: "family", Value: "1", Title: "Family archive", Disabled: true}), text("more")))
}

func TestHTMXHelpers(t *testing.T) {
	golden.Check(t, "action-btn", ActionBtn(Action{Label: "Pause", URL: "/jobs/57/pause", Target: "#jobs-running-card"}))
	golden.Check(t, "action-btn-form", ActionBtn(Action{Label: "Pack", URL: "/trips/2/pack", Target: "#trips-next", Form: "trips-next-tapes-2"}))
	golden.Check(t, "action-btn-full", ActionBtn(Action{Label: "Remove", URL: "/jobs/57", Method: "DELETE", Target: "#jobs-queue", Confirm: "Remove the job?", Glyph: "×", Kind: BtnBare}))
	golden.Check(t, "action-btn-of", ActionBtn(Action{Label: "Pause", Of: "PS5 Vol. 3", URL: "/jobs/57/pause", Target: "#jobs-running-card"}))
	golden.Check(t, "action-btn-of-glyph", ActionBtn(Action{Label: "Move up", Of: "PS5 Vol. 3", Glyph: "↑", URL: "/jobs/57/move", Target: "#jobs-queue"}))
	golden.Check(t, "action-btn-value", ActionBtn(Action{Label: "Move up", URL: "/jobs/57/move", Name: "to", Value: "up", Target: "#jobs-queue"}))
	golden.Check(t, "action-btn-repeats", ActionBtn(Action{Label: "Move up", URL: "/jobs/57/move", Name: "to", Value: "up", Target: "#jobs-queue", Repeats: true}))
	golden.Check(t, "action-btn-key", ActionBtn(Action{Label: "One more", Glyph: "+", URL: "/inventory/blank-tapes", Method: "PUT", Name: "count", Value: "4", Key: "more", Target: "#tapes-blank"}))
	golden.Check(t, "action-btn-icon", ActionBtn(Action{Label: "Refresh", URL: "/x", Target: "#x", Icon: IconRefresh, Size: Size32}))
	golden.Check(t, "action-btn-disabled", ActionBtn(Action{Label: "Pause", URL: "/x", Target: "#x", Disabled: true}))
	golden.Check(t, "action-btn-busy", ActionBtn(Action{Label: "Pause", URL: "/x", Target: "#x", Busy: true}))
	golden.Check(t, "typed-word", TypedWord(TypedWordProps{ID: "x-erase-6", URL: "/problems/6/resolve", Target: "#x", Action: "erase", Word: "ERASE", Label: "Type ERASE", Hint: "Nobody can bring it back.", Button: "Erase T007"}))
	golden.Check(t, "typed-word-only", TypedWord(TypedWordProps{ID: "x-fresh", URL: "/x", Target: "#x", Word: "FRESH", Label: "Type FRESH", Button: "Start"}))
	golden.Check(t, "action-error", ActionError("jobs-queue", "The job is finished."))
	golden.Check(t, "lazy-section", with(LazySection(LazyProps{ID: "changes-list", URL: "/frag/changes-list"}), text("Counting the files…")))
	golden.Check(t, "sortable-list", with(SortableList(SortableProps{Label: "Order", URL: "/plan", Method: "PUT", Target: "#setup-plan"}), with(SortableItem("setup-plan-57", "57"), text("PS5"))))
	golden.Check(t, "instant-form", with(InstantForm(InstantProps{ID: "setup-order", URL: "/plan", Method: "PUT", Target: "#setup-plan"}), text("fields")))
}

func TestDialogAndTree(t *testing.T) {
	golden.Check(t, "dialog", with(Dialog(DialogProps{ID: "folders", Title: "Add folders", Close: "Close", Opener: DialogBtnID("/setup/data?choose=ps5")}), DialogClose("Cancel", Size40)))
	golden.Check(t, "dialog-page", Dialog(DialogProps{ID: "folders", Title: "Add folders", Close: "Close", PageURL: "/setup/data"}))
	golden.Check(t, "dialog-place", with(DialogPlace("setup-dialog"), text("the dialog")))
	golden.Check(t, "dialog-btn", DialogBtn(DialogBtnProps{Label: "+ Add folder", URL: "/setup/data/folders", Place: "setup-dialog"}))
	golden.Check(t, "dialog-btn-full", DialogBtn(DialogBtnProps{Label: "+ Add folder", Of: "PS5", URL: "/setup/data/folders", Place: "setup-dialog", Kind: BtnDashed, Size: Size32}))
	item := TreeItemProps{ID: "folder-1", Value: "/storage/home", Label: "home/", First: true}
	golden.Check(t, "tree", with(Tree("folders-tree", "Folders", "It comes with the folder around it."), TreeItem(item)))
	item.URL, item.Loading, item.Note, item.NoteFill, item.Aside, item.First = "/folders?in=home", "Reading…", "PS5", FillBlue, "4.1 TB", false
	golden.Check(t, "tree-item", TreeItem(item))
	item.Open, item.NoteFill = true, ""
	golden.Check(t, "tree-item-open", with(TreeItem(item), TreeNote("folder-2", "It cannot be read.", true)))
	golden.Check(t, "tree-item-why", TreeItem(TreeItemProps{ID: "folder-3", Value: "/storage/movies", Label: "movies/", Apart: true, Why: "It belongs to Movies."}))
	golden.Check(t, "tree-all", TreeAll(TreeAllProps{ID: "folder-all", In: "/storage", Names: "cps", Label: "Tick all 2 in storage/ that fit"}))
	golden.Check(t, "tree-more", TreeMore(TreeMoreProps{ID: "folder-more", Label: "Show 200 more", URL: "/folders?from=200"}))
	golden.Check(t, "tree-note", TreeNote("folder-2", "No folders in here", false))
}

// A caller who may not change anything sees the same page without the ways to do it.
func TestMay(t *testing.T) {
	var asked []string
	ctx := WithMay(t.Context(), func(method, url string) bool {
		asked = append(asked, method+" "+url)
		return url == "/allowed"
	})
	render := func(c templ.Component) string {
		var html strings.Builder
		if err := c.Render(ctx, &html); err != nil {
			t.Fatal(err)
		}
		return html.String()
	}
	if got := render(ActionBtn(Action{Label: "Pause", URL: "/allowed"})); !strings.Contains(got, "<button") {
		t.Errorf("a button for an action that is allowed is %q", got)
	}
	if got := render(ActionBtn(Action{Label: "Remove", URL: "/refused", Method: "delete"})); got != "" {
		t.Errorf("a button for an action that is refused is %q, want nothing", got)
	}
	list := with(SortableList(SortableProps{URL: "/refused", Method: "PUT"}), text("entries"))
	if got := render(list); !strings.Contains(got, "entries") || strings.Contains(got, "hx-") || strings.Contains(got, "data-sortable") {
		t.Errorf("a list whose order must stay is %q", got)
	}
	form := with(InstantForm(InstantProps{URL: "/refused", Method: "PUT"}), text("fields"))
	if got := render(form); !strings.Contains(got, "fields") || strings.Contains(got, "hx-") || strings.Contains(got, "<form") {
		t.Errorf("a form that may not be sent is %q", got)
	}
	if want := []string{"POST /allowed", "DELETE /refused", "PUT /refused", "PUT /refused"}; !slices.Equal(asked, want) {
		t.Errorf("asked for %q, want %q", asked, want)
	}
}

func TestTextIsEscaped(t *testing.T) {
	const evil = `"><script>alert(1)</script>`
	golden.Check(t, "escaping", with(Field(evil, evil), ActionBtn(Action{Label: evil, URL: evil, Target: evil, Confirm: evil, Glyph: "×"})))
}

// name returns the name of the golden file for a variant.
func name[T ~string](primitive string, variant, zero T) string {
	if variant == "" || variant == zero {
		return primitive
	}
	return primitive + "-" + string(variant)
}

func text(s string) templ.Component { return templ.Raw(templ.EscapeString(s)) }

// with does what @parent { child } does in a template.
func with(parent, child templ.Component) templ.Component {
	return templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
		return parent.Render(templ.WithChildren(ctx, child), w)
	})
}
