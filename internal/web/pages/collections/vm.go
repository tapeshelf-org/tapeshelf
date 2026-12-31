package collections

import (
	"cmp"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	jobspage "github.com/tapeshelf-org/tapeshelf/internal/web/pages/jobs"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// PageVM is the list of collections. Its fragments load themselves.
type PageVM struct {
	Shell                 layout.ShellVM
	Scan, List, Undecided templ.Component
	New                   ui.DialogBtnProps
	Places                templ.Component // PlacesID
	Dialog                templ.Component // the Chooser, or nil
}

// ListVM has a card for every collection, the oldest first.
type ListVM struct {
	Status string // of those that a job works for, read out when it changes
	Cards  []CardVM
}

type CardVM struct {
	ID, Name, Kind        string
	KindTone              ui.Tone
	Folders               []string // the paths that are shown
	MoreFolders           string   // "+ 2 more folders", or ""
	Amounts, Settings     string
	FilesURL, SettingsURL string
	SummaryURL            string   // "" without an exporter
	ItemsURL              string   // where the user chooses items, or "" without a choice
	Later, LaterAmount    string   // what is kept for later, or ""
	Problems              []string // of the folders, from the last scan
	SuggestTwo            *SuggestVM

	State   string
	Tone    ui.Tone
	Note    string // why, or what comes next
	Job     JobVM  // the job that has begun, which has the state and the note then
	Pill    string // the place in the queue
	Links   []ui.Link
	Actions []ui.Action

	VolumesLabel string
	Older        []ui.VolumeProps // complete volumes, folded up if there are many
	OlderLabel   string
	Volumes      []ui.VolumeProps
}

// JobVM is what the job of a collection does and how far it is. It is a fragment inside the
// card, because its progress comes every second, and the list is long. Its State is "" if no
// job of the collection has begun.
type JobVM struct {
	ID          string
	State, Note string
	Tone        ui.Tone
}

// StateClass is the colour of the state.
func (vm JobVM) StateClass() string { return CardVM{Tone: vm.Tone}.StateClass() }

// newJob is about the job of c that has begun, which is in jobs if there is one.
func newJob(c collection.Collection, jobs []job.Job) JobVM {
	vm := JobVM{ID: sse.ID(jobID, c.ID)}
	if jobspage.Begun(c.ID, jobs) != nil {
		s := jobspage.Known{Jobs: jobs}.State(c, listID)
		vm.State, vm.Tone, vm.Note = s.State, s.Tone, s.Note
	}
	return vm
}

// listFacts are what the cards say besides the collections and their jobs. Each is only
// loaded if a card needs it.
type listFacts struct {
	places    map[string]string // the names of the places, by their ids
	previews  map[string]int64  // the bytes of the previews kept here, by collection
	snapshots map[string]int    // how many each tape has, by its number
}

// newList gets what the last scan could not judge besides.
func newList(k jobspage.Known, choices map[string]app.ItemChoice, problems []scan.Problem, f listFacts) ListVM {
	var vm ListVM
	var states []string
	for _, c := range k.All {
		card := newCard(c, k, choices[c.ID], problems, f)
		vm.Cards = append(vm.Cards, card)
		if j := jobspage.Begun(c.ID, k.Jobs); j != nil {
			state, _ := jobspage.WorkNow(*j) // without the percentage, which is no news
			states = append(states, copy.CollectionStatus(card.Name, state))
		}
	}
	vm.Status = strings.Join(states, " ")
	return vm
}

func newCard(c collection.Collection, k jobspage.Known, choice app.ItemChoice, problems []scan.Problem, f listFacts) CardVM {
	card := CardVM{
		ID: listID + "-" + c.ID, Name: c.Name, Kind: copy.CollectionKind(string(c.Kind)), KindTone: kindTone(c.Kind),
		Amounts: amounts(c), Settings: settings(c, f),
		FilesURL: routes.CollectionFiles(c.ID), SettingsURL: routes.CollectionSettings(c.ID),
		VolumesLabel: copy.CollectionVolumes(c.Name), SuggestTwo: newSuggestTwo(c.Kind, c.Copies),
	}
	if c.Settings.Exporter != nil {
		card.SummaryURL = routes.CollectionSummary(c.ID)
	}
	if c.Settings.Archive != nil {
		card.ItemsURL = routes.CollectionItems(c.ID)
	}
	for _, f := range c.Folders {
		card.Folders = append(card.Folders, format.Path(f.Path))
		for _, p := range problems {
			if p.Path == f.Path || strings.HasPrefix(p.Path, f.Path+"/") {
				card.Problems = append(card.Problems, p.Message)
			}
		}
	}
	if n := len(c.Folders); n > 2 {
		card.Folders, card.MoreFolders = card.Folders[:1], copy.CollectionMoreFolders(format.Count(n-1))
	}
	if k.Scanning {
		card.Amounts = "" // the state has them
	}
	card.state(c, k)
	if choice.Later > 0 {
		card.Later, card.LaterAmount = laterItems(choice.Later), format.Bytes(choice.LaterBytes)
		if choice.Since != nil {
			card.LaterAmount = copy.CollectionNewSince(card.LaterAmount, format.Date(*choice.Since, k.Now))
		}
	}
	card.volumes(c, k, f)
	return card
}

func laterItems(n int64) string {
	return copy.CollectionForLater(format.CountOf(n, copy.CollectionItem, copy.CollectionItems))
}

func amounts(c collection.Collection) string {
	if jobspage.NeverScanned(c) {
		return ""
	}
	parts := []string{format.Bytes(c.Statistics.Bytes)}
	if c.Kind != collection.Snapshot {
		parts = append(parts, format.CountOf(c.Statistics.Items, copy.CollectionItem, copy.CollectionItems))
	}
	if c.Kind == collection.Photos {
		parts = append(parts, format.CountOf(c.Statistics.Files, copy.CollectionFile, copy.CollectionFileMany))
	}
	text := strings.Join(parts, " · ")
	if c.Unscanned() {
		return copy.ScanSoFar(text)
	}
	return text
}

// settings has those that tell one collection from another. f has where the copies are and how
// large the previews are; without them, these are left out.
func settings(c collection.Collection, f listFacts) string {
	var parts []string
	if a := c.Settings.Archive; a != nil {
		parts = append(parts, copy.CollectionDepth(format.Count(a.ItemDepth), a.ItemDepth == 1))
		if a.NewItems == collection.ItemsLater {
			parts = append(parts, copy.CollectionNewWait)
		}
		if a.PackBelow == 0 {
			parts = append(parts, copy.CollectionUnpacked)
		}
	}
	if s := c.Settings.Snapshot; s != nil {
		mode := copy.CollectionOnlyDiffs
		if s.Mode == "full" {
			mode = copy.CollectionFullEach
		}
		every := copy.CollectionEvery(format.Count(s.EveryMonths), s.EveryMonths == 1) + ", " + mode
		if s.ChainTapes > 1 && s.Mode != collection.SnapshotFull {
			every += ", " + copy.CollectionChain(format.Count(s.ChainTapes))
		}
		parts = append(parts, every)
	}
	if p := c.Settings.Photos; p != nil {
		size := ""
		if n := f.previews[c.ID]; n > 0 {
			size = format.Bytes(n)
		}
		parts = append(parts, copy.CollectionPreviews(p.KeepLocal, copy.CollectionKeep(p.KeepLocal), size))
	}
	keeps := []string{copy.CollectionKeeps(copy.CollectionCopies(format.Count(c.Copies), c.Copies == 1))}
	for i, id := range c.CopyPlaces {
		if place := f.places[id]; place != "" && i+2 <= c.Copies {
			keeps = append(keeps, copy.CollectionCopyAt(strconv.Itoa(i+2), place))
		}
	}
	return strings.Join(append(parts, strings.Join(keeps, ", ")), " · ")
}

// state says what happens with a collection now, or what it waits for.
func (card *CardVM) state(c collection.Collection, k jobspage.Known) {
	s := k.State(c, listID)
	card.State, card.Tone, card.Note, card.Pill, card.Job = s.State, s.Tone, s.Note, s.Place, newJob(c, k.Jobs)
	switch {
	case s.Link.Label != "":
		card.Links = []ui.Link{s.Link}
	case c.Kind == collection.Photos:
		card.Links = []ui.Link{{Label: copy.CollectionBrowse, Href: routes.Photos(c.ID)}}
	case c.Kind == collection.Snapshot:
		card.Links = []ui.Link{{Label: copy.CollectionOpen, Href: routes.Snapshots(c.ID)}}
	}
	if s.Action.Label != "" {
		s.Action.Size = ui.Size44
		card.Actions = []ui.Action{s.Action}
	}
}

// StateClass is the colour of the state.
func (card CardVM) StateClass() string {
	if card.Tone == ui.Muted || card.Tone == "" { // a paused job has no tone
		return "soft"
	}
	return "text-" + string(card.Tone)
}

// shownVolumes is how many of the newest volumes a card always shows. With more, it folds
// up the older ones for which nobody has to do anything.
const shownVolumes = 8

func (card *CardVM) volumes(c collection.Collection, k jobspage.Known, f listFacts) {
	for i, v := range c.Volumes {
		chip := newVolume(c, v, k, f)
		complete := v.State == library.VolumeClosed || v.State == library.VolumeReplaced
		if i < len(c.Volumes)-shownVolumes && complete && chip.BadgeTone != ui.Bad && chip.BadgeTone != ui.Warn {
			card.Older = append(card.Older, chip)
		} else {
			card.Volumes = append(card.Volumes, chip)
		}
	}
	if n := len(card.Older); n > 0 {
		card.OlderLabel = copy.CollectionVolumesMore(format.Count(n), n == 1)
	}
	if next, ok := k.NextVolume(c); ok {
		card.Volumes = append(card.Volumes, ui.VolumeProps{Title: next.Title, State: ui.VolumePlanned, Large: true, Note: next.Note})
	}
}

func newVolume(c collection.Collection, v library.Volume, k jobspage.Known, f listFacts) ui.VolumeProps {
	s := k.Volume(c, v)
	chip := ui.VolumeProps{Title: s.Title, Large: true, Code: s.Tape, Pct: s.Pct, Fill: s.Fill, Note: s.Long}
	if s.Planned {
		chip.State = ui.VolumePlanned
		return chip
	}
	chip.BarLabel = copy.CollectionVolumeUsed(s.Title)
	if j := jobspage.Begun(c.ID, k.Jobs); j != nil && v.State == library.VolumeOpen && slices.Contains(j.Tapes, s.Tape) {
		chip.State = ui.VolumeCurrent
	}
	if v.Empty() != nil {
		return chip
	}
	if s.Used != "" {
		chip.Note = copy.CollectionVolumeHas(s.Used, s.Long)
	}
	if v.Chains {
		chip.Note = copy.CollectionVolumeOfSnapshots(chip.Note)
		if v.Continues != "" {
			chip.Note += ", " + copy.ChainOf(v.Continues)
		}
	}
	if v.State == library.VolumeReplaced {
		return chip
	}
	chip.Badge, chip.BadgeTone, chip.BadgeURL = copiesBadge(s), s.CopyTone(), s.CopyURL()
	if n := f.snapshots[s.Tape]; v.Chains && n > 0 && (chip.BadgeTone == ui.Muted || chip.BadgeTone == ui.Ok) { // not after a problem
		chip.Badge = copy.CollectionVolumeSnapshots(chip.Badge, format.Count(n), n == 1)
	}
	return chip
}

// copiesBadge says which copies are missing, or how many there are. What is missing is more
// important.
func copiesBadge(s jobspage.VolumeState) string {
	return cmp.Or(s.CopyText(), copy.CollectionCopies(format.Count(s.Have), s.Have == 1))
}

// UndecidedVM has the folders that belong to nobody, and those that are left out.
type UndecidedVM struct {
	ID           string
	None         string // in place of Rows, if there are none
	Rows         []UndecidedRowVM
	LeftOut      []LeftOutVM
	LeftOutLabel string
	More         string // how many folders are not in Rows
	// NotRead are folders that the last scan could not read and that have no entry in Rows.
	NotRead      []NotReadVM
	NotReadLabel string
	NotReadMore  string
	Scan         *ui.Action // looks at them again
	// Loose is about the files directly in the storage folder, for which there is no button.
	Loose string
}

type UndecidedRowVM struct {
	ID, Path, Amounts, Note string
	Unread                  string // that the last scan could not read it, or ""
	Choose                  ui.DialogBtnProps
	LeaveOut                ui.Action
	Guess                   string
	Scan                    *ui.Action // for a folder that a scan leaves out until somebody asks for it
}

type LeftOutVM struct {
	ID, Path, Note string
	PutBack        ui.Action
}

type NotReadVM struct {
	ID, Path, Note string
	LeaveOut       ui.Action
}

// The fields of the list of folders that are left out, and of the patterns of names.
const (
	fieldLeaveOut      = "leave_out"
	fieldPutBack       = "put_back"
	fieldAddPattern    = "add_pattern"
	fieldRemovePattern = "remove_pattern"
)

// UndecidedOn makes the list for a page, whose address is page. id is the name of its
// fragment, which the buttons change. The page can then add to the rows what only it has.
func UndecidedOn(page, id string, u collection.Unassigned, excluded []string) UndecidedVM {
	vm := UndecidedVM{ID: id, None: copy.CollectionUndecidedNone}
	if u.More > 0 {
		vm.More = copy.CollectionUndecidedMore(format.Count(u.More), u.More == 1)
	}
	if n := u.Loose.Files; n > 0 {
		vm.Loose = copy.CollectionUndecidedLoose(folderAmounts(n, u.Loose.Bytes), n == 1)
	}
	change := func(label, field, path string) ui.Action {
		return ui.Action{Label: label, Of: format.Path(path), URL: routes.Exclusions(), Method: "PUT", Name: field, Value: path, Target: "#" + id}
	}
	for _, f := range u.Folders {
		row := UndecidedRowVM{
			ID: id + "-" + url.PathEscape(f.Path), Path: format.Path(f.Path), Amounts: copy.CollectionNewUnscanned,
			Choose:   ChooseBtn(ui.DialogBtnProps{Label: copy.FoldersAddThis, Of: format.Path(f.Path)}, page, "", f.Path),
			LeaveOut: change(copy.CollectionUndecidedLeaveOut, fieldLeaveOut, f.Path),
		}
		if f.Amount != nil {
			row.Amounts = folderAmounts(f.Amount.Files, f.Amount.Bytes)
		}
		if !f.Whole {
			row.Note = copy.CollectionUndecidedRest
		}
		vm.Rows = append(vm.Rows, row)
	}
	for _, path := range excluded {
		vm.LeftOut = append(vm.LeftOut, LeftOutVM{
			ID: id + "-out-" + url.PathEscape(path), Path: format.Path(path), PutBack: change(copy.CollectionUndecidedPutBack, fieldPutBack, path),
		})
	}
	vm.LeftOutLabel = copy.CollectionUndecidedLeftOut(format.Count(len(excluded)), len(excluded) == 1)
	return vm
}

// AddNotRead says what the last scan could not read in the folders of the list, and in those
// that are left out. Both are no problems. all and excluded are those of now: a folder that has got
// a place since then needs no decision any more.
func (vm *UndecidedVM) AddNotRead(last scan.Status, all []collection.Collection, excluded []string, now time.Time) {
	for i, path := range excluded {
		vm.LeftOut[i].Note = leftOutNote(path, last, now)
	}
	hasPlace := func(path string) bool {
		return slices.ContainsFunc(excluded, func(e string) bool { return within(e, path) }) ||
			slices.ContainsFunc(all, func(c collection.Collection) bool {
				return slices.ContainsFunc(c.Folders, func(f collection.Folder) bool {
					return f.Path == path || f.IncludeSubfolders && within(f.Path, path)
				})
			})
	}
	for _, n := range last.NotRead {
		if n.Pattern != "" || hasPlace(n.Path) {
			continue
		}
		note, id := unreadNote(n.Reason, n.At, now), vm.ID+"-"+url.PathEscape(n.Path)
		if i := slices.IndexFunc(vm.Rows, func(row UndecidedRowVM) bool { return row.ID == id }); i >= 0 {
			vm.Rows[i].Unread = note
			continue
		}
		vm.NotRead = append(vm.NotRead, NotReadVM{ID: vm.ID + "-unread-" + url.PathEscape(n.Path), Path: format.Path(n.Path), Note: note, LeaveOut: *LeaveOutBtn(n.Path, vm.ID)})
	}
	if count := len(vm.NotRead) + last.MoreNotRead; count > 0 {
		vm.NotReadLabel, vm.None = copy.CollectionNotRead(format.Count(count), count == 1), copy.CollectionNotReadNone
		vm.Scan = &ui.Action{Label: copy.DataScanNow, URL: routes.Scan(), Target: "#" + vm.ID, Size: ui.Size32}
	}
	if last.State != scan.Idle && vm.None == copy.CollectionUndecidedNone {
		vm.None = copy.CollectionUndecidedScanning // what could not be read is not known before the end
	}
	if last.MoreNotRead > 0 {
		vm.NotReadMore = copy.CollectionNotReadMore(format.Count(last.MoreNotRead))
	}
}

// leftOutNote says why nobody knows the size of a folder that is left out, or "".
func leftOutNote(path string, last scan.Status, now time.Time) string {
	part := ""
	for _, n := range last.NotRead {
		switch why := unreadNote(n.Reason, n.At, now); {
		case within(n.Path, path):
			return copy.FolderSizeUnknown(why)
		case within(path, n.Path):
			part = cmp.Or(part, copy.FolderPartUnknown(why))
		}
	}
	return part
}

// unreadNote says what a scan has found, and when, because it can be otherwise since then.
func unreadNote(reason scan.Reason, at, now time.Time) string {
	if reason == scan.Forbidden {
		return copy.FolderForbidden(format.At(at, now))
	}
	return copy.FolderUnreachable(format.At(at, now))
}

// within says whether a path is a folder or inside it.
func within(folder, path string) bool {
	return path == folder || strings.HasPrefix(path, strings.TrimSuffix(folder, "/")+"/")
}

func folderAmounts(files, bytes int64) string {
	size := format.Bytes(bytes)
	if files == 0 && bytes > 0 { // nobody has counted them
		return size
	}
	return size + " · " + format.CountOf(files, copy.CollectionFile, copy.CollectionFileMany)
}
