package tapes

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/rebuilding"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/collections"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/jobs"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// PageVM has the fragments, which load themselves.
type PageVM struct {
	Shell                       layout.ShellVM
	Summary, Blank, List, Panel templ.Component
	// Edit is the form below the details, with its address. Both are empty without a tape.
	Edit    templ.Component
	EditURL string
	Filter  FilterVM
	// Chosen means that the page is about one tape. In a narrow window, it then stands
	// in place of the list, and BackURL leads there.
	Chosen  bool
	BackURL string
	Dialog  *QuestionDialogVM // nil unless the address is that of the dialog
}

// SummaryVM is the line under the title.
type SummaryVM struct{ Text string }

// BlankVM is the number of blank tapes, with a button on each side. Count is "" if nobody has
// counted them.
type BlankVM struct {
	Count       string
	Fewer, More ui.Action
}

// FilterVM is the form above the list. It is not a fragment, because nothing may change
// what the user is typing. Without any tape it is empty.
type FilterVM struct {
	Tape, Text string
	Selects    []SelectVM
}

type SelectVM struct {
	Name, Label string
	Options     []OptionVM
}

type OptionVM struct {
	Value, Label string
	Selected     bool
}

// ListVM has either the rows, or the text about why there are none.
type ListVM struct {
	ID       string
	Rows     []RowVM
	Long     bool   // the details stay in sight while the list scrolls
	Filtered string // "3 of 11 tapes", with a filter
	AllURL   string
	Empty    EmptyVM
}

type EmptyVM struct {
	Title, Text string
	Link        ui.Link
}

type RowVM struct {
	ID, Tape, URL string
	Current       bool
	Name, Volume  string // "PS5" and "Vol. 1"
	NameURL       string // where its files are; empty if they have no page of their own
	Kind          string
	KindTone      ui.Tone
	Copy, About   string // "copy 2", and what stands next to it or to the kind
	Unlisted      bool   // the catalog may lack files of it
	Used          string
	Copies        PillVM
	Where         string
	Written       string
	Status        PillVM
}

type PillVM struct {
	Text string
	Tone ui.Tone
}

// PanelVM is everything about one tape. Hint is there instead without one.
type PanelVM struct {
	ID, Hint     string
	Tape         string
	Name, Volume string
	Status       string // "Full · 1.47 TB · 1,832 items · Home"
	CopyOf       []ui.Link
	Notices      []NoticeVM
	Facts        []FactVM
	Files        FilesVM
	BrowseURL    string
	SummaryURL   string // "" if there is nothing to show
	// These are empty for a tape that does not count any more.
	Check             ui.Action
	CannotCheck       string // why there is no button for it, or ""
	LabelURL, LostURL string
	GiveUp            GiveUpVM
}

// NoticeVM is a box about what somebody should know or do.
type NoticeVM struct {
	Kind        ui.BoxKind
	Title, Text string
	Action      ui.Action // without a label for none
	Links       []ui.Link
	KeepTwo     collections.KeepTwoVM
}

// FactVM is a line about the tape.
type FactVM struct {
	Label string
	Link  ui.Link // at the beginning of Text; empty for none
	Code  string  // at the beginning of Text
	Text  string
}

// FilesVM is the folder with which a tape explains itself.
type FilesVM struct {
	Files []FileVM // empty before the first job has written
	Name  string   // in the chip of the cartridge
}

type FileVM struct{ Name, Text string }

// EditVM is the form for the place and the note.
type EditVM struct {
	ID, URL, Version string
	Places           []OptionVM
	PlaceNote        string // why there are no Places
	Note             string
}

// data is all that the fragments need. At most some hundred tapes are in it.
type data struct {
	tapes       []library.Tape
	collections []collection.Collection
	places      []library.Place
	trips       []library.Trip
	drives      []drives.Drive
	contents    map[string]app.TapeContents
	blank       library.Blank
	due         []app.CopyDue     // the copies that no job makes
	chains      []app.ChainDue    // the same for the newest snapshots
	second      *app.SecondCopies // what follows if the collection of the open tape keeps two copies, or nil
	summary     bool              // the summary of the collection has an entry for the tape of the panel
	cannotRead  bool              // no drive here can read that tape
	unread      []rebuilding.Unread
	giveUp      library.GivingUp // whether somebody can give up that tape, if it is an old one
}

func (d data) tape(id string) (library.Tape, bool) {
	i := slices.IndexFunc(d.tapes, func(t library.Tape) bool { return t.ID == id })
	if i < 0 {
		return library.Tape{}, false
	}
	return d.tapes[i], true
}

// collection returns an empty one for a tape whose collection is gone.
func (d data) collection(id string) collection.Collection {
	for _, c := range d.collections {
		if c.ID == id {
			return c
		}
	}
	return collection.Collection{ID: id, Name: id, LabelName: id}
}

func (d data) place(id string) string {
	for _, p := range d.places {
		if p.ID == id {
			return p.Name
		}
	}
	return id
}

// away is the place where copies go if the collection has none for them.
func (d data) away() string {
	for _, p := range d.places {
		if !p.HasDrive {
			return p.Name
		}
	}
	return copy.TapeAnotherPlace
}

// drive returns the drive with a tape, or nil.
func (d data) drive(tape string) *drives.Drive {
	for i := range d.drives {
		if d.drives[i].Loaded != nil && d.drives[i].Loaded.Tape == tape {
			return &d.drives[i]
		}
	}
	return nil
}

// trip returns the trip on which a tape is, or nil.
func (d data) trip(t library.Tape) *library.Trip {
	for i := range d.trips {
		if t.Trip != 0 && d.trips[i].ID == t.Trip {
			return &d.trips[i]
		}
	}
	return nil
}

func counts(t library.Tape) bool { return t.Condition == library.OK }

// original returns the number of the tape with the first copy, or "".
func (d data) original(t library.Tape) string {
	if d.collection(t.Collection).Kind == collection.Snapshot {
		return "" // it is a chain of its own
	}
	if t.PartOf != "" {
		return t.PartOf
	}
	for _, v := range d.collection(t.Collection).Volumes {
		if v.Number != t.Volume {
			continue
		}
		for _, c := range v.Copies {
			if c.Number == 1 && c.Tape != t.ID {
				return c.Tape
			}
		}
	}
	return ""
}

// missing is what becomes of a copy that a collection wants and does not have.
type missing string

const (
	nothing   missing = ""
	queued    missing = "queued"     // a job is going to write it
	making    missing = "making"     // a job writes it or reads it back
	resting   missing = "resting"    // the job has begun it and does not run now
	begun     missing = "begun"      // and no job goes on with it
	first     missing = "first"      // there is no copy at all yet: a job writes the first files
	firstRest missing = "first rest" // the job for them does not run now
	firstNone missing = "first none" // and no job goes on with them
	whenFull  missing = "when full"  // the volume is still open
	ownChain  missing = "own chain"  // which does not have the newest snapshot of the tape
	noJob     missing = "no job"     // for a reason that the user can do something about, or not
	soon      missing = "soon"       // the job is about to be added
	noneBlank missing = "none blank" // there is no tape for it
)

// copies says how many copies of a volume there are.
type copies struct {
	have, wanted int
	made         []library.Copy
	missing      missing
	next         library.Copy // the one that is missing
	why          string       // why there is no job; "" if nobody says
}

// unknown is true if the collection does not know the volume of the tape, for example
// because it was loaded a moment earlier. Then there is nothing to say about copies.
func (c copies) unknown() bool { return c.have == 0 && c.missing == nothing }

func (d data) copies(t library.Tape) copies {
	c := d.collection(t.Collection)
	result := copies{wanted: c.Copies}
	if t.PartOf != "" {
		return result // the page of the other tape says how many there are
	}
	for _, v := range c.Volumes {
		if v.Number != t.Volume || v.State == library.VolumeReplaced {
			continue
		}
		result.have = v.GoodCopies()
		if empty := v.Empty(); empty != nil {
			result.next = *empty
			switch {
			case empty.Works:
				result.missing = first
			case empty.Job != 0:
				result.missing = firstRest
			default:
				result.missing = firstNone
			}
			continue
		}
		if v.Chains {
			d.chain(v, &result)
			continue
		}
		for _, one := range v.Copies {
			if one.State == library.CopyWritten && (!one.Incomplete || one.Number == 1) {
				result.made = append(result.made, one)
				continue
			}
			if result.missing != nothing || one.Number > c.Copies && one.State != library.CopyQueued && one.State != library.CopyWritten {
				continue
			}
			due := d.dueCopy(c.ID, v.Number, one.Number)
			switch result.next = one; {
			case one.State == library.CopyQueued && !one.Incomplete:
				result.missing = queued
			case one.Works:
				result.missing = making
			case one.Job != 0:
				result.missing = resting
			case one.Incomplete:
				result.missing = begun
				if due != nil {
					result.why = jobs.WhyNoCopy(*due).Note
				}
			case v.State == library.VolumeOpen:
				result.missing = whenFull
			case due == nil:
				result.missing = noJob
			case due.Reason == collection.NotBlank:
				result.missing = noneBlank
			case due.Reason == collection.NotYet:
				result.missing, result.why = soon, jobs.WhyNoCopy(*due).Note
			default:
				result.missing, result.why = noJob, jobs.WhyNoCopy(*due).Note
			}
		}
	}
	return result
}

// chain is copies for a volume with snapshots. What counts is how many tapes have its newest one.
func (d data) chain(v library.Volume, result *copies) {
	result.made = v.Holders
	if result.have == 0 || result.have >= result.wanted {
		return
	}
	for number := 2; number <= result.wanted && result.next.Number == 0; number++ {
		if !slices.ContainsFunc(v.Holders, func(one library.Copy) bool { return one.Number == number }) {
			result.next = library.Copy{Number: number}
		}
	}
	result.missing = ownChain
	i := slices.IndexFunc(d.chains, func(due app.ChainDue) bool {
		return due.Collection == v.Collection && due.Copy == result.next.Number && slices.ContainsFunc(v.Holders, func(one library.Copy) bool { return one.Tape == due.From.ID })
	})
	if i >= 0 {
		result.why = jobs.WhyNoChain(d.chains[i]).Note
	}
}

// dueCopy returns a copy that no job makes, or nil if one does or it is not missing.
func (d data) dueCopy(collection string, volume, number int) *app.CopyDue {
	for i, c := range d.due {
		if c.Collection == collection && c.From.Volume == volume && c.Copy == number {
			return &d.due[i]
		}
	}
	return nil
}

func join(parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(p string) bool { return p == "" }), " · ")
}

func countTapes(n int) string   { return format.CountOf(n, "tape", "tapes") }
func countBlank(n int) string   { return format.CountOf(n, "blank tape", "blank tapes") }
func countCopies(n int) string  { return format.CountOf(n, "copy", "copies") }
func countItems(n int64) string { return format.CountOf(n, "item", "items") }
func countFiles(n int64) string { return format.CountOf(n, "file", "files") }
func number(n int64) string     { return strconv.FormatInt(n, 10) }
func volumeName(n int) string   { return copy.TapesVolume(strconv.Itoa(n)) }

func (d data) where(t library.Tape) string {
	switch trip := d.trip(t); {
	case t.Condition == library.Destroyed:
		return copy.TapesNothing
	case t.Condition == library.Lost:
		return copy.TapesLastAt(d.place(t.Place))
	case d.drive(t.ID) != nil:
		return copy.TapesInDrive
	case trip != nil:
		return copy.TapesOnTheWayTo(d.place(trip.To))
	}
	return d.place(t.Place)
}

func status(t library.Tape) PillVM {
	switch {
	case counts(t) && t.Suspect:
		return PillVM{copy.TapesSuspect, ui.Bad}
	case counts(t) && t.Missing > 0 && t.State == library.StateFull:
		return PillVM{copy.TapesLacks, ui.Bad}
	}
	switch t.State {
	case library.StateOpen:
		return PillVM{copy.TapesOpen, ui.Info}
	case library.StateCheckDue:
		return PillVM{copy.TapesCheckDue, ui.Warn}
	case library.State(library.Lost):
		return PillVM{copy.TapesLost, ui.Bad}
	case library.State(library.Damaged):
		return PillVM{copy.TapesDamaged, ui.Bad}
	case library.State(library.Destroyed):
		return PillVM{copy.TapesDestroyed, ui.Muted}
	case library.State(library.Replaced):
		return PillVM{copy.TapesReplaced, ui.Muted}
	case library.State(library.Retired):
		return PillVM{copy.TapesRetired, ui.Muted}
	case library.State(library.Standby):
		return PillVM{copy.TapesStandby, ui.Info}
	}
	return PillVM{copy.TapesFull, ui.Muted}
}

// splitName returns the name of the collection on the tape and the volume. The tape
// keeps its name when the collection gets another one.
func splitName(t library.Tape) (name, volume string) {
	volume = copy.TapesVolume(t.Volumes())
	return strings.TrimSuffix(t.Name, " "+volume), volume
}

// The line under the title, and the blank tapes.

func newSummary(d data) SummaryVM {
	var generations []tape.Generation
	first, others, gone := 0, 0, 0
	for _, t := range d.tapes {
		switch {
		case !counts(t):
			gone++
			continue
		case t.Copy > 1:
			others++
		default:
			first++
		}
		if !slices.Contains(generations, t.Generation) {
			generations = append(generations, t.Generation)
		}
	}
	if len(d.tapes) == 0 {
		return SummaryVM{copy.TapesNone + ". " + copy.TapesNumberNote}
	}
	slices.Sort(generations)
	var names []string
	for _, g := range generations {
		names = append(names, format.Generation(g))
	}
	parts := []string{countTapes(first + others), strings.Join(names, " and ")}
	if first+others > 0 {
		made := ""
		if others > 0 {
			made = countCopies(others)
		}
		parts = append(parts, copy.TapesVolumes(format.CountOf(first, "volume", "volumes"), made))
	}
	if gone > 0 {
		parts = append(parts, copy.TapesNotCounted(format.Count(gone)))
	}
	return SummaryVM{join(parts...) + ". " + copy.TapesNumberNote}
}

func newBlank(count *int) BlankVM {
	have, shown := 0, ""
	if count != nil {
		have, shown = *count, strconv.Itoa(*count)
	}
	button := func(label, glyph, key string, to int) ui.Action {
		return ui.Action{
			Label: label, Glyph: glyph, URL: routes.BlankTapes(), Method: "PUT",
			Name: "count", Value: strconv.Itoa(max(to, 0)), Key: key, Target: "#" + blankID, Size: ui.Size36, Disabled: to < 0, Repeats: true,
		}
	}
	return BlankVM{Count: shown, Fewer: button(copy.TapesBlankLess, "−", "fewer", have-1), More: button(copy.TapesBlankMore, "+", "more", have+1)}
}

// The filter.

// onTheWay is in the address in place of a place. No place can have this id.
const onTheWay = ".on-the-way"

func matches(d data, t library.Tape, v routes.TapesView) bool {
	if v.Collection != "" && t.Collection != v.Collection || v.State != "" && string(t.State) != v.State {
		return false
	}
	switch moving := d.trip(t) != nil; {
	case v.Place == "":
	case v.Place == onTheWay:
		if !moving {
			return false
		}
	case moving || t.Place != v.Place || t.Condition == library.Destroyed:
		return false
	}
	about := strings.ToLower(strings.Join([]string{t.ID, t.Barcode, t.Name, d.collection(t.Collection).Name, t.Note}, "\n"))
	for word := range strings.FieldsSeq(strings.ToLower(v.Text)) {
		if !strings.Contains(about, word) {
			return false
		}
	}
	return true
}

// filtered reports whether a view leaves something out.
func filtered(v routes.TapesView) bool { return v != routes.TapesView{Tape: v.Tape} }

// states are in the order in which the filter has them.
var states = []library.State{
	library.StateOpen, library.StateFull, library.StateCheckDue, library.State(library.Lost), library.State(library.Damaged),
	library.State(library.Destroyed), library.State(library.Replaced), library.State(library.Retired), library.State(library.Standby),
}

// newFilter offers only what some tape has, and what is chosen now.
func newFilter(d data, v routes.TapesView) FilterVM {
	if len(d.tapes) == 0 {
		return FilterVM{}
	}
	choice := func(name, label, any, chosen string) *SelectVM {
		return &SelectVM{Name: name, Label: label, Options: []OptionVM{{Label: any, Selected: chosen == ""}}}
	}
	add := func(s *SelectVM, value, label, chosen string, offered bool) {
		if offered || value == chosen {
			s.Options = append(s.Options, OptionVM{Value: value, Label: label, Selected: value == chosen})
		}
	}
	some := func(has func(library.Tape) bool) bool { return slices.ContainsFunc(d.tapes, has) }

	collections := choice("collection", copy.TapeCollection, copy.TapesAnyCollection, v.Collection)
	for _, c := range d.collections {
		add(collections, c.ID, c.Name, v.Collection, some(func(t library.Tape) bool { return t.Collection == c.ID }))
	}
	places := choice("place", copy.TapesFilterOnePlace, copy.TapesAnyPlace, v.Place)
	for _, p := range d.places {
		add(places, p.ID, p.Name, v.Place, some(func(t library.Tape) bool { return t.Place == p.ID }))
	}
	add(places, onTheWay, copy.TapesOnTheWay, v.Place, some(func(t library.Tape) bool { return d.trip(t) != nil }))
	tapeStates := choice("state", copy.TapesFilterOneState, copy.TapesAnyState, v.State)
	for _, s := range states {
		add(tapeStates, string(s), status(library.Tape{State: s}).Text, v.State, some(func(t library.Tape) bool { return t.State == s }))
	}
	return FilterVM{Tape: v.Tape, Text: v.Text, Selects: []SelectVM{*collections, *places, *tapeStates}}
}

// The list.

// manyRows is how many rows fit into a window together with the top of the page. With
// more of them, the list scrolls and the details do not.
const manyRows = 12

func newList(d data, v routes.TapesView, now time.Time) ListVM {
	vm := ListVM{ID: listOf(v), AllURL: routes.TapesWith(routes.TapesView{Tape: v.Tape})}
	if len(d.tapes) == 0 {
		vm.Empty = EmptyVM{Title: copy.TapesEmpty, Text: copy.TapesEmptyNoBlank, Link: ui.Link{Label: copy.TapesEmptyQueue, Href: routes.Jobs()}}
		switch {
		case d.blank.Count == nil:
			vm.Empty.Text = copy.TapesEmptyUncounted + " " + copy.TapesEmptyNext
		case *d.blank.Count > 0:
			vm.Empty.Text = copy.TapesEmptyBlank(countBlank(*d.blank.Count)) + " " + copy.TapesEmptyNext
		}
		return vm
	}
	for _, t := range d.tapes {
		if matches(d, t, v) {
			vm.Rows = append(vm.Rows, newRow(d, t, v, now))
		}
	}
	if filtered(v) {
		vm.Filtered = copy.TapesFiltered(format.Count(len(vm.Rows)), countTapes(len(d.tapes)))
	}
	if len(vm.Rows) == 0 {
		vm.Empty = EmptyVM{Title: copy.TapesFilterNone}
	}
	if vm.Long = len(vm.Rows) > manyRows; vm.Long {
		// The row is in sight again after the click.
		for i := range vm.Rows {
			vm.Rows[i].URL += "#" + vm.Rows[i].ID
		}
	}
	return vm
}

func rowID(tape string) string { return listID + "-row-" + tape }

func newRow(d data, t library.Tape, v routes.TapesView, now time.Time) RowVM {
	current := t.ID == v.Tape
	v.Tape = t.ID
	row := RowVM{
		ID: rowID(t.ID), Tape: t.ID, URL: routes.TapesWith(v), Current: current,
		Used: format.Bytes(t.Usage.Used()), Copies: PillVM{copy.TapesNothing, ui.Muted},
		Where: d.where(t), Written: copy.TapesNothing, Status: status(t), Unlisted: unlisted(t),
	}
	row.Name, row.Volume = splitName(t)
	if t.WrittenAt != nil {
		row.Written = format.Day(*t.WrittenAt, now)
	}
	if counts(t) {
		row.Copies = newCopies(d.copies(t))
	}
	c, contents := d.collection(t.Collection), d.contents[t.ID]
	switch c.Kind {
	case collection.Photos:
		row.Kind, row.KindTone, row.NameURL = copy.OverviewPhotos, ui.Violet, routes.Photos(c.ID)
	case collection.Snapshot:
		row.Kind, row.KindTone, row.NameURL = copy.OverviewSnapshot, ui.Warn, routes.Snapshots(c.ID)
	default: // collection.Archive
		row.Kind, row.KindTone = copy.OverviewArchive, ui.Ok
	}
	if t.Copy > 1 {
		row.Copy = copy.TapesCopyNumber(strconv.Itoa(t.Copy))
		if contents.Snapshots > 0 {
			row.About = format.CountOf(contents.Snapshots, "snapshot", "snapshots")
			return row
		}
		if original := d.original(t); original != "" {
			row.About = copy.TapesCopyOf(original)
		}
		return row
	}
	switch {
	case contents.Snapshots > 0:
		row.About = format.CountOf(contents.Snapshots, "snapshot", "snapshots")
	case 2*contents.Packed >= contents.Files && contents.Packed > 0:
		// Many small files, such as ROMs. Their dates say nothing to anybody.
		row.About = copy.TapesPacked(countItems(contents.Items))
	case contents.Oldest != nil && contents.Newest != nil:
		row.About = format.Period(*contents.Oldest, *contents.Newest, now)
	case contents.Files > 0:
		row.About = countFiles(contents.Files)
	}
	return row
}

func newCopies(c copies) PillVM {
	tone, note := ui.Muted, ""
	switch c.missing {
	case nothing:
		if c.have > 1 {
			tone = ui.Ok
		}
	case queued:
		tone, note = ui.Warn, copy.TapesCopyQueued
	case whenFull:
		note = copy.TapesCopyWhenFull
	case ownChain:
		tone = ui.Warn
	case noJob:
		tone, note = ui.Bad, copy.TapesCopyNoJob
	case soon:
		tone, note = ui.Warn, copy.TapesCopySoon
	case making:
		tone, note = ui.Warn, copy.TapesCopyMaking
	case resting:
		tone, note = ui.Warn, copy.TapesCopyRests
	case begun:
		tone, note = ui.Bad, copy.TapesCopyBegun
	case first:
		tone, note = ui.Info, copy.TapesFirstFiles
	case firstRest:
		tone, note = ui.Warn, copy.TapesCopyRests
	case firstNone:
		note = copy.TapesFirstNone
	case noneBlank:
		tone, note = ui.Bad, copy.TapesCopyNoTape
	}
	if c.unknown() {
		return PillVM{copy.TapesNothing, ui.Muted}
	}
	return PillVM{copy.TapesCopies(strconv.Itoa(c.have), strconv.Itoa(max(c.wanted, c.have)), note), tone}
}

// The details.

func newPanel(d data, id string, now time.Time) PanelVM {
	vm := PanelVM{ID: sse.ID(panelID, id), Tape: id}
	t, ok := d.tape(id)
	if !ok {
		vm.Tape, vm.Hint = "", copy.TapeChoose
		if id != "" {
			vm.Hint = copy.TapeUnknown(id)
		}
		return vm
	}
	contents := d.contents[id]
	vm.Name, vm.Volume = splitName(t)
	items, files := "", ""
	if contents.Items > 0 {
		items = countItems(contents.Items)
	}
	if contents.Files > 0 {
		files = countFiles(contents.Files)
	}
	vm.Status = join(status(t).Text, format.Bytes(t.Usage.Used()), cmp.Or(items, files), d.where(t))
	if original := d.original(t); t.Copy > 1 && original != "" {
		vm.CopyOf = append(vm.CopyOf, ui.Link{Label: copy.TapesCopyNumber(strconv.Itoa(t.Copy)) + " " + copy.TapesCopyOf(original), Href: show(original)})
	}
	if t.Replaces != "" {
		vm.CopyOf = append(vm.CopyOf, ui.Link{Label: copy.TapesReplaces(t.Replaces), Href: show(t.Replaces)})
	}

	vm.Notices = newNotices(d, t, now)
	vm.Facts = newFacts(d, t, now)
	vm.Files = FilesVM{Name: t.Name}
	if contents.CatalogAt != nil {
		packs := ""
		if contents.Packs > 0 {
			packs = format.CountOf(contents.Packs, "pack", "packs")
		}
		tapes := countTapes(contents.CatalogTapes)
		if contents.CatalogTapes > 1 {
			tapes = "all " + tapes
		}
		vm.Files.Files = []FileVM{
			{copy.TapeReadme, copy.TapeReadmeNote},
			{copy.TapeManifest, copy.TapeManifestNote(files, items, packs)},
			{copy.TapeCatalog, copy.TapeCatalogNote(tapes, format.Date(*contents.CatalogAt, now))},
		}
	}

	vm.BrowseURL = routes.TapeFiles(id)
	if d.summary {
		vm.SummaryURL = routes.CollectionSummaryOfTape(t.Collection, id)
	}
	if counts(t) {
		vm.Check = ui.Action{Label: copy.TapeCheckNow, Of: id, URL: routes.TapeCheck(id), Target: "#" + vm.ID, Size: ui.Size44}
		if d.cannotRead {
			vm.Check, vm.CannotCheck = ui.Action{}, copy.TapeCannotCheck(id)
		}
		vm.LabelURL, vm.LostURL = routes.TapeLabels(id), routes.TapeLost(id)
	}
	if d.giveUp.Tape.ID == t.ID {
		vm.GiveUp = newGiveUp(d.giveUp)
	}
	return vm
}

func show(tape string) string { return routes.TapesWith(routes.TapesView{Tape: tape}) }

// newNotices says where the tape is if that matters now, and how its copies are.
func newNotices(d data, t library.Tape, now time.Time) (all []NoticeVM) {
	if !counts(t) {
		all = append(all, newGone(t, d.collection(t.Collection).Kind == collection.Snapshot))
		all = append(all, newUnread(d, t)...)
		return append(newUnlisted(d, t, all), newMarkNotice(d, t, now)...)
	}
	defer func() { all = append(all, newMarkNotice(d, t, now)...) }()
	if drive := d.drive(t.ID); drive != nil {
		n := NoticeVM{Kind: ui.BoxInfo, Title: copy.TapeNowInDrive, Text: copy.TapeInDriveIdle}
		if drive.Job != 0 {
			n.Text, n.Links = copy.TapeInDriveWorks(number(drive.Job)), []ui.Link{{Label: copy.TapeSeeJob, Href: routes.Jobs()}}
		}
		all = append(all, n)
	} else if trip := d.trip(t); trip != nil {
		all = append(all, NoticeVM{
			Kind: ui.BoxWarn, Title: copy.TapeOnTheWay(d.place(trip.From), d.place(trip.To)),
			Text:  copy.TapeOnTheWayNote(format.Date(trip.Date, now), d.place(trip.To)),
			Links: []ui.Link{{Label: copy.TapeSayArrived, Href: routes.Tape(t.ID)}},
		})
	}
	if t.Suspect {
		all = append(all, NoticeVM{Kind: ui.BoxWarn, Title: copy.TapeSuspect, Text: copy.TapeSuspectNote})
	}
	if t.Missing > 0 {
		all = append(all, NoticeVM{
			Kind: ui.BoxWarn, Title: copy.RebuildLacks(t.ID, format.CountOf(t.Missing, "file", "files")), Text: copy.RebuildLacksNote,
			Links: []ui.Link{{Label: copy.RebuildLacksList, Href: routes.TapeMissing(t.ID, "")}, {Label: copy.RebuildLacksLook, Href: routes.TapeRebuild(t.ID)}},
		})
	}
	if t.Outlived() {
		all = append(all, NoticeVM{
			Kind: ui.BoxWarn, Title: copy.TapeLeft(t.PartOf), Text: copy.TapeLeftNote(t.PartOf, string(t.PartOfIs)),
			Links: []ui.Link{{Label: copy.TapeSeeNew, Href: show(t.PartOf)}},
		})
	} else if t.Kept() {
		all = append(all, NoticeVM{
			Kind: ui.BoxRaised, Title: copy.TapeKept(t.PartOf), Text: copy.TapeKeptNote(t.PartOf),
			Links: []ui.Link{{Label: copy.TapeSeeNew, Href: show(t.PartOf)}},
		})
	}
	all = newUnlisted(d, t, append(all, newUnread(d, t)...))
	if !d.copies(t).unknown() {
		all = append(all, newCopiesNotice(d, t))
	}
	return all
}

// newUnread names the tapes for which a rebuild would not ask because of files that only they have, and offers
// to check them. For an older copy, that can be the tape itself, and then the details have the button already.
func newUnread(d data, t library.Tape) (all []NoticeVM) {
	for _, u := range d.unread {
		id, files, one := u.Tape.ID, format.CountOf(u.Files, "file", "files"), u.Files == 1
		n := NoticeVM{Kind: ui.BoxWarn, Title: copy.UnreadLeft(files, id, u.Without, one), Text: copy.UnreadLeftNote(id, one)}
		if id == t.ID {
			n.Title, n.Text = copy.UnreadHere(files, one), copy.UnreadHereNote(one)
		}
		switch {
		case u.Job != 0:
			n.Text += " " + copy.RebuildInUse(id, number(u.Job))
			n.Links = []ui.Link{{Label: copy.TapeSeeJob, Href: routes.Jobs()}}
		case id != t.ID || !counts(t):
			n.Action = ui.Action{Label: copy.TapeCheckNow, Of: id, URL: routes.TapeCheck(id), Target: "#" + sse.ID(panelID, t.ID), Size: ui.Size44}
		}
		all = append(all, n)
	}
	return all
}

// unlisted says whether the catalog may lack files of a tape. Nobody can do anything about one that is gone.
func unlisted(t library.Tape) bool { return t.Unlisted && t.Condition != library.Destroyed }

// alone says whether no new tape is ever made in the place of one, because it is an older copy or has snapshots.
func alone(t library.Tape, snapshots bool) bool { return snapshots || t.PartOf != "" }

// unlistedHelp says how the files of such a tape can still come into the catalog.
func unlistedHelp(t library.Tape, snapshots bool) string {
	switch t.Condition {
	case library.OK:
		return copy.UnlistedCheck
	case library.Lost:
		return copy.UnlistedLost
	case library.Damaged:
		if alone(t, snapshots) {
			return copy.UnlistedAlone
		}
		return copy.UnlistedDamaged
	case library.Replaced:
		return copy.UnlistedReplaced
	case library.Retired:
		return copy.UnlistedRetired
	}
	return ""
}

// newUnlisted adds to the notices that nobody knows everything that is on the tape. The details of a tape that
// counts have a button for a check already, and the notice before this one can have it too.
func newUnlisted(d data, t library.Tape, all []NoticeVM) []NoticeVM {
	if !unlisted(t) {
		return all
	}
	snapshots := d.collection(t.Collection).Kind == collection.Snapshot
	n := NoticeVM{Kind: ui.BoxWarn, Title: copy.UnlistedTitle(t.ID), Text: strings.TrimSpace(copy.UnlistedNote(t.ID) + " " + unlistedHelp(t, snapshots))}
	switch {
	case counts(t) && t.CheckFailedAt != nil && alone(t, snapshots):
		n.Text = copy.UnlistedUnreadAlone
	case counts(t) && t.CheckFailedAt != nil:
		n.Text = copy.UnlistedUnread
	case t.Condition == library.Damaged && d.cannotRead:
		n.Text += " " + copy.TapeCannotCheck(t.ID)
	case t.Condition == library.Damaged && !slices.ContainsFunc(all, func(n NoticeVM) bool { return n.Action.URL == routes.TapeCheck(t.ID) }):
		n.Action = ui.Action{Label: copy.TapeCheckNow, Of: t.ID, URL: routes.TapeCheck(t.ID), Target: "#" + sse.ID(panelID, t.ID), Size: ui.Size44}
	}
	return append(all, n)
}

// newMarkNotice says what the note on an old tape says, and whether it is there, if the tape has one.
func newMarkNotice(d data, t library.Tape, now time.Time) []NoticeVM {
	text := t.MarkText()
	if text == "" {
		return nil
	}
	n := NoticeVM{Kind: ui.BoxInset, Title: copy.TapeMarkTitle(text)}
	switch m := t.Mark; m.State {
	case library.MarkDone:
		n.Text = copy.TapeMarkDone(format.Date(m.At, now))
	case library.MarkPartly:
		n.Text = copy.TapeMarkPartly(format.Date(m.At, now), slices.Contains(m.Missing, library.MarkChip), slices.Contains(m.Missing, library.MarkFile))
	case library.MarkWriting:
		// The state stays after a power cut, so the drive says whether that is still true.
		switch drive := d.drive(t.ID); {
		case drive == nil:
			n.Text = copy.TapeMarkInterrupted
		case drive.BusyWithoutJob(t.ID):
			n.Text = copy.TapeMarkWriting
		case m.Rests(drive.Loaded.Stay) && drive.Role != drives.RoleReadOnly:
			n.Text = copy.TapeMarkAgain
		default: // it only reads by its role, or tapeshelf has started again since
			n.Text = copy.TapeMarkInterrupted
		}
	default:
		n.Text = copy.TapeMarkWaiting
	}
	return []NoticeVM{n}
}

// newGone has the same words as the page behind the code on the case.
func newGone(t library.Tape, snapshots bool) NoticeVM {
	n := NoticeVM{Kind: ui.BoxInfo, Title: copy.TapeGoneTitle}
	rebuild := ui.Link{Label: copy.LostRebuild, Href: routes.TapeRebuild(t.ID)}
	if alone(t, snapshots) { // nothing rebuilds it, and the page says what there is instead
		rebuild.Label = copy.SnapshotsWhatNow
	}
	switch t.Condition {
	case library.Lost:
		n.Kind, n.Text = ui.BoxWarn, copy.CaseLost
		n.Links = []ui.Link{{Label: copy.TapeMarkFound, Href: routes.TapeLost(t.ID)}, rebuild}
	case library.Damaged:
		n.Kind, n.Text, n.Links = ui.BoxWarn, copy.CaseDamaged, []ui.Link{rebuild}
	case library.Destroyed:
		n.Text = copy.CaseDestroyed
		if t.ReplacedBy == "" {
			n.Links = []ui.Link{rebuild}
		}
	case library.Replaced:
		n.Text = copy.CaseReplaced(t.ReplacedBy)
		if t.ReplacedBy != "" {
			n.Links = []ui.Link{{Label: copy.TapeSeeNew, Href: show(t.ReplacedBy)}}
		}
		n.Links = append(n.Links, ui.Link{Label: copy.TapeKeep, Href: routes.TapeLost(t.ID)})
	case library.Standby:
		n.Title, n.Text = copy.TapesStandby, copy.CaseStandby
	default: // library.Retired
		n.Text = copy.CaseRetired
	}
	return n
}

func newCopiesNotice(d data, t library.Tape) NoticeVM {
	c, has := d.collection(t.Collection), d.copies(t)
	keeps, next := countCopies(has.wanted), strconv.Itoa(has.next.Number)
	n := NoticeVM{Kind: ui.BoxRaised}
	seeJob := []ui.Link{{Label: copy.TapeSeeJob, Href: routes.Jobs()}}
	copyOf := func(label string) { n.Links = []ui.Link{{Label: label, Href: routes.TapeCopy(t.ID)}} }
	switch has.missing {
	case queued:
		n.Title = copy.TapeCopyWaits(next)
		place := d.away()
		if i := has.next.Number - 2; i >= 0 && i < len(c.CopyPlaces) {
			place = d.place(c.CopyPlaces[i])
		}
		n.Text = copy.TapeCopyWaitsNote(t.ID, has.next.Tape, place)
		copyOf(copy.TapeCopyDetails)
	case whenFull:
		n.Title, n.Text = copy.TapeCopyLater(next), copy.TapeCopyLaterNote(c.Name, keeps)
	case ownChain:
		n.Title, n.Text = copy.TapeCopyChain(next), copy.TapeCopyChainNote(c.Name, keeps, has.why)
	case making:
		n.Title, n.Text = copy.TapeCopyUnderWay(next), copy.TapeCopyUnderWayNote(has.next.Tape)
		copyOf(copy.TapeCopyDetails)
	case first:
		// The notice about the drive has the link to the job.
		n.Title, n.Text = copy.TapeFirstFiles, copy.TapeFirstFilesNote(number(has.next.Job))
	case firstRest:
		n.Title, n.Text, n.Links = copy.TapeFirstNone, copy.TapeFirstWaitsNote(number(has.next.Job)), seeJob
	case firstNone:
		n.Title, n.Text = copy.TapeFirstNone, copy.TapeFirstNoneNote(c.Name)
	case resting:
		n.Kind, n.Title, n.Text = ui.BoxWarn, copy.TapeCopyBegun(next), copy.TapeCopyRestsNote(has.next.Tape, number(has.next.Job))
		n.Links = seeJob
	case begun:
		n.Kind, n.Title, n.Text = ui.BoxWarn, copy.TapeCopyBegun(next), copy.TapeCopyBegunNote(has.next.Tape, has.why)
		copyOf(copy.TapeCopyDetails)
	case soon:
		n.Title, n.Text = copy.TapeCopyMissing(next), copy.TapeCopyMissingNote(c.Name, keeps, has.why)
		copyOf(copy.TapeCopyDetails)
	case noneBlank:
		n.Kind, n.Title, n.Text = ui.BoxWarn, copy.TapeCopyMissing(next), copy.TapeCopyNoBlankNote(c.Name, keeps)
		copyOf(copy.TapeCopyMake)
	case noJob:
		n.Kind, n.Title, n.Text = ui.BoxWarn, copy.TapeCopyMissing(next), copy.TapeCopyMissingNote(c.Name, keeps, has.why)
		copyOf(copy.TapeCopyMake)
	default:
		switch {
		case has.have > max(has.wanted, 1):
			n.Title = copy.TapeCopiesMore(countCopies(has.have))
		case has.have > 1:
			n.Title = copy.TapeCopiesComplete(countCopies(has.have))
		default:
			n.Title = copy.TapeOneCopy
		}
		if has.have > 1 {
			var all []string
			made := has.made
			for _, v := range c.Volumes {
				for _, one := range v.Older {
					if v.Number == t.Volume {
						made = append(made, one.Copy)
					}
				}
			}
			for _, one := range made {
				at := copy.TapeCopyAt(one.Tape, d.place(one.Place))
				if t, known := d.tape(one.Tape); known && d.trip(t) != nil {
					at = one.Tape + " " + copy.TapesOnTheWayTo(d.place(d.trip(t).To))
				}
				all = append(all, at)
			}
			n.Text = strings.Join(all, ", ") + "."
			return n
		}
		switch {
		case d.second != nil:
			n.KeepTwo = collections.NewKeepTwo(c, *d.second, d.places, sse.ID(panelID, t.ID))
		case c.Kind == collection.Snapshot:
			n.Links = []ui.Link{{Label: copy.TapeKeepTwo(c.Name), Href: routes.CollectionSettings(c.ID)}}
		}
		switch {
		case c.Kind == collection.Snapshot:
			n.Text = copy.TapeOneCopyChain(c.Name)
		case !t.Full:
			n.Text = copy.TapeOneCopyOpen(c.Name)
		default:
			n.Text = copy.TapeOneCopyNote(c.Name, d.away())
			n.Links = append(n.Links, ui.Link{Label: copy.TapeCopyThis, Href: routes.TapeCopy(t.ID)})
		}
	}
	return n
}

func newFacts(d data, t library.Tape, now time.Time) []FactVM {
	c, contents := d.collection(t.Collection), d.contents[t.ID]
	in := FactVM{Label: copy.TapeCollection, Link: ui.Link{Label: c.Name, Href: routes.CollectionSettings(c.ID)}}
	for _, v := range c.Volumes {
		if v.Number == t.Volume+1 && len(v.Copies) > 0 && v.Copies[0].State == library.CopyQueued {
			in.Text = copy.TapeNext(volumeName(v.Number), v.Copies[0].Tape)
		}
	}
	check := FactVM{Label: copy.TapeLastCheck, Text: copy.TapeNeverRead}
	if t.CheckedAt == nil && t.WrittenAt != nil {
		check.Text = copy.TapeReadOnce
		if t.Suspect {
			check.Text = copy.TapeNotWhole
		}
	} else if t.CheckedAt != nil {
		items := ""
		// Else more came after it, or something has gone wrong since.
		whole := (t.WrittenAt == nil || !t.CheckedAt.Before(*t.WrittenAt)) && !t.Suspect && t.CheckFailedAt == nil
		if n := contents.Items; n > 0 && whole {
			items = copy.TapeItemsOfItems(format.Count(n), countItems(n))
		} else if n := contents.Files; n > 0 && whole {
			items = copy.TapeItemsOfItems(format.Count(n), countFiles(n))
		}
		check.Text = copy.TapeChecked(format.Date(*t.CheckedAt, now), items, t.WrittenAt != nil && t.CheckedAt.Equal(*t.WrittenAt))
	}
	if t.CheckFailedAt != nil {
		check.Text = copy.TapeCheckFailed(check.Text, format.Date(*t.CheckFailedAt, now))
	}
	if t.State == library.StateCheckDue && t.NextCheckAt != nil {
		check.Text += ". " + copy.TapeCheckDue(format.Date(*t.NextCheckAt, now))
	}
	code := FactVM{Label: copy.TapeBarcode, Code: t.Barcode}
	if contents.Loads > 0 {
		code.Text = format.CountOf(contents.Loads, "load", "loads")
	}
	facts := []FactVM{in, check, code}
	if t.Note != "" {
		facts = append(facts, FactVM{Label: copy.TapeNote, Text: t.Note})
	}
	return facts
}

// The form.

func newEdit(d data, t library.Tape) EditVM {
	vm := EditVM{ID: sse.ID(editID, t.ID), URL: routes.Tape(t.ID), Version: number(t.Version), Note: t.Note}
	switch {
	case t.Condition == library.Lost:
		vm.PlaceNote = copy.TapeEditGone
	case t.Condition == library.Destroyed:
		vm.PlaceNote = copy.TapeEditDestroyed
	case d.drive(t.ID) != nil:
		vm.PlaceNote = copy.TapeEditInDrive
	default:
		for _, p := range d.places {
			vm.Places = append(vm.Places, OptionVM{Value: p.ID, Label: p.Name, Selected: p.ID == t.Place})
		}
	}
	return vm
}
