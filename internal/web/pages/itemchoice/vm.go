package itemchoice

import (
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

type PageVM struct {
	Shell layout.ShellVM
	Name  string
	Save  ui.Action
	Form  templ.Component
}

// FormVM is everything that depends on the choice.
type FormVM struct {
	URL, SaveURL string
	Hidden       []HiddenVM
	Notices      []string
	Discard      *ui.Action // takes back what somebody has changed, after somebody else has saved

	FoldersNote string // how many items there are
	Folders     []FolderVM
	MoreFolders string
	Depth       string

	List    ListVM
	Summary SummaryVM
	Now     templ.Component

	NewItems []OptionVM
	Once     string // how many tapes have it then
}

type HiddenVM struct{ Name, Value string }

type OptionVM struct {
	Value, Label string
	Selected     bool
}

// BoxVM is a checkbox. One without a Key is not there, because there is nothing to choose.
type BoxVM struct {
	ID, Key, Label string
	Ticked, Mixed  bool
	Fixed          bool // ticked, and nobody can change it now
}

type FolderVM struct {
	Box     BoxVM
	Open    ui.Action
	IsOpen  bool
	Amounts string
	Depth   int // below a folder of the collection
}

type ListVM struct {
	Title, Amounts string
	Filter         string // the id of the field
	Names, Hint    string
	Shows          []OptionVM
	All, None      *ui.Action
	Rows           []RowVM
	Empty          []string        // in place of rows
	First          templ.Component // in place of Empty, or above the rows; nil after the first scan
	FirstID        string
	Place          string // which of them the page has
	Newer, Older   *ui.Action
	Status         string // read out when another folder or page is shown
}

type RowVM struct {
	Box     BoxVM
	Name    string
	Folder  bool
	Open    *ui.Action // of a folder with items inside
	Later   bool
	Size    string
	New     string // how much of it no tape has, if that is not all
	Changed string // the date
	Status  string
	Tone    ui.Tone
	Tape    string
	Unsaved bool
}

// SummaryVM is "With this choice".
type SummaryVM struct {
	Status    string // read out after each change
	Nothing   string // in place of numbers
	Now, Late AmountVM
	Volumes   []VolumeVM
	More      string
	Notes     []string
	Job       *JobVM
	Unsaved   string
}

type AmountVM struct{ Items, Bytes string }

type VolumeVM struct {
	Name, Tape, Note string
	Pct              int
}

// JobVM is a sentence with a link to the queue in it.
type JobVM struct{ Before, After string }

func saveButton(id string) ui.Action {
	return ui.Action{Label: copy.ChooseSave, URL: routes.CollectionChoice(id), Target: "#" + formID, Form: formID, Kind: ui.BtnPrimary, Size: ui.Size44}
}

func newForm(d data, now templ.Component, at time.Time) FormVM {
	c := d.collection
	vm := FormVM{
		URL: routes.CollectionItems(c.ID), SaveURL: routes.CollectionChoice(c.ID), Now: now,
		FoldersNote: countItems(c.Statistics.Items), Depth: copy.ChooseDepth(format.CountOf(c.Settings.Archive.ItemDepth, copy.ChooseLevel, copy.ChooseLevels)),
		List: newList(d, at), Summary: newSummary(d),
		NewItems: []OptionVM{
			{collection.ItemsNow, copy.ChooseNewNow, d.NewItems == collection.ItemsNow},
			{collection.ItemsLater, copy.ChooseNewLater, d.NewItems == collection.ItemsLater},
		},
		Once: copy.ChooseOnceCopies(c.Name, copy.CollectionCopies(format.Count(c.Copies), c.Copies == 1), c.Copies == 1),
		Hidden: []HiddenVM{
			{fieldVersion, strconv.FormatInt(d.Version, 10)}, {fieldChanges, d.Draft.encode()}, {fieldNewWere, d.NewWere},
			{fieldFolder, d.Folder}, {fieldShowWas, string(d.Show)}, {fieldNamesWas, d.Names},
			{fieldCursor, d.Cursor}, {fieldTrail, strings.Join(d.Trail, " ")}, {fieldNext, d.list.Next},
		},
	}
	if d.TooMany {
		vm.Notices = append(vm.Notices, copy.ChooseTooMany(format.Count(maxChanges)))
	}
	if d.Outdated {
		text := copy.ChooseOutdated(c.Name)
		if len(d.Draft) > 0 || d.NewItems != d.NewWere {
			text += copy.ChooseOutdatedYours
			vm.Discard = new(d.action(copy.ChooseDiscard, doDiscard, ""))
		}
		vm.Notices = append(vm.Notices, text)
	}
	if d.Gone > 0 {
		vm.Notices = append(vm.Notices, copy.ChooseGone(countItems(d.Gone), d.Gone == 1))
	}
	for _, f := range d.tree {
		vm.Folders = append(vm.Folders, FolderVM{
			Box: folderBox("tree", treeKey(f.Path), f.ItemEntry), Amounts: folderAmounts(f.Folder), Depth: f.depth,
			Open: d.openFolder("tree", f.Path, f.depth), IsOpen: f.Path == d.Folder,
		})
	}
	if d.more > 0 {
		vm.MoreFolders = copy.ChooseMoreFolders(format.Count(d.more))
	}
	return vm
}

// action is a button that sends the form with something to do. where tells it from one that
// does the same in another place.
func (d data) action(label, do, where string) ui.Action {
	return ui.Action{
		Label: label, URL: routes.CollectionItems(d.collection.ID), Name: fieldDo, Value: do, Key: url.QueryEscape(where + do),
		Target: "#" + formID, Form: formID,
	}
}

func (d data) openFolder(where, at string, depth int) ui.Action {
	label := strings.ReplaceAll(format.Path(at), "/", "/\u200b") // a long path can break after a slash
	if depth > 0 {
		label = format.Path(path.Base(at)) + "/"
	}
	return d.action(label, doOpen+at, where)
}

func countItems[N int | int64](n N) string {
	return format.CountOf(n, copy.CollectionItem, copy.CollectionItems)
}

// folderBox is ticked if everything goes on tape that can, and mixed if a part does.
func folderBox(where, key string, e collection.ItemEntry) BoxVM {
	f := e.Folder
	if f.WaitingItems+f.LaterItems == 0 {
		return BoxVM{}
	}
	return BoxVM{
		ID: formID + "-" + where + "-" + url.QueryEscape(e.Path), Key: key, Label: copy.ChooseEverythingIn(format.Path(e.Path)),
		Ticked: f.LaterItems == 0, Mixed: f.WaitingItems > 0 && f.LaterItems > 0,
	}
}

func folderAmounts(f *catalog.Folder) string {
	open, bytes := f.WaitingItems+f.LaterItems, f.WaitingBytes+f.LaterBytes
	var parts []string
	switch {
	case open == 0:
	case f.LaterItems == 0:
		parts = append(parts, copy.ChooseAllOf(countItems(open)), format.Bytes(bytes))
	case f.WaitingItems == 0:
		parts = append(parts, copy.ChooseNoneOf(countItems(open)), format.Bytes(bytes))
	default:
		parts = append(parts, copy.ChooseSomeOf(format.Count(f.WaitingItems), countItems(open)), format.BytesOf(f.WaitingBytes, bytes))
	}
	if onTape := f.Items - open; onTape > 0 {
		parts = append(parts, copy.ChooseOnTape(format.Count(onTape)))
	}
	if len(parts) == 0 {
		return copy.ChooseNoItems
	}
	return strings.Join(parts, " · ")
}

func newList(d data, now time.Time) ListVM {
	name := path.Base(d.Folder)
	vm := ListVM{Title: listTitle(d), Names: d.Names, Hint: copy.ChooseFilterIn(format.Path(name)), Filter: formID + "-filter-" + url.QueryEscape(d.Folder)}
	for _, show := range []struct {
		value catalog.Show
		label string
	}{
		{catalog.ShowOpen, copy.ChooseShowOpen}, {catalog.ShowWaiting, copy.ChooseShowWaiting}, {catalog.ShowLater, copy.ChooseShowLater},
		{catalog.ShowOnTape, copy.ChooseShowOnTape}, {catalog.ShowAll, copy.ChooseShowAll},
	} {
		if show.value != catalog.ShowWaiting || d.Show == show.value { // only the address can ask for it
			vm.Shows = append(vm.Shows, OptionVM{string(show.value), show.label, show.value == d.Show})
		}
	}
	items, choosable := 0, 0
	for _, e := range d.list.Items {
		row := d.row(e, now)
		if e.Item != nil {
			items++
		}
		if row.Box.Key != "" && !row.Box.Fixed {
			choosable++
		}
		vm.Rows = append(vm.Rows, row)
	}
	whole := d.Cursor == "" && d.list.Next == ""

	var open, bytes int64
	if d.open != nil {
		open, bytes = d.open.WaitingItems+d.open.LaterItems, d.open.WaitingBytes+d.open.LaterBytes
		vm.Amounts = countItems(d.open.Items) + " · " + format.Bytes(d.open.Bytes)
		if open > 0 && open < d.open.Items {
			vm.Amounts += " · " + copy.ChooseNotOnTape(format.Count(open), format.Bytes(bytes))
		}
	}
	if choosable > 0 && d.Show != catalog.ShowOnTape {
		all := ""
		switch {
		case d.Names == "" && (d.Show == catalog.ShowOpen || d.Show == catalog.ShowAll):
			all = format.Count(open)
		case d.Names != "" && whole:
			all = format.Count(choosable)
		}
		vm.All = new(d.action(copy.ChooseTickAll(all), doAll, ""))
		if d.Show != catalog.ShowLater {
			vm.None = new(d.action(copy.ChooseUntickAll, doNone, ""))
		}
	}

	if len(vm.Rows) == 0 {
		vm.Empty = whyEmpty(d)
	} else {
		vm.Place = copy.ChooseNewestFirst
		if !whole {
			vm.Place = copy.ChoosePage(strconv.Itoa(d.page())) + " · " + vm.Place
			newer, older := d.action(copy.ChooseNewer, doNewer, ""), d.action(copy.ChooseOlder, doOlder, "")
			newer.Disabled, older.Disabled = d.Cursor == "", d.list.Next == ""
			newer.Size, older.Size = ui.Size32, ui.Size32
			vm.Newer, vm.Older = &newer, &older
		}
	}
	vm.Status = vm.Title + " " + vm.Amounts
	if d.Names != "" {
		vm.Status = copy.ChooseFound(countItems(items), d.Names, whole)
	}
	if !whole {
		vm.Status += ", " + copy.ChoosePage(strconv.Itoa(d.page()))
	}
	return vm
}

// listTitle is the way to the open folder below the storage folder, or the whole way if
// the folder is not in it.
func listTitle(d data) string {
	below, _ := strings.CutPrefix(d.Folder, strings.TrimSuffix(d.root, "/")+"/")
	return strings.ReplaceAll(format.Path(strings.Trim(below, "/")), "/", " / ") + " /"
}

func whyEmpty(d data) []string {
	s := d.collection.Statistics
	switch {
	case d.Names != "":
		return []string{copy.ChooseNoneNamed(d.Names)}
	case len(d.collection.Folders) == 0:
		return []string{copy.ChooseNoFolders}
	case d.Show == catalog.ShowOpen && s.WaitingItems+s.LaterItems == 0 && d.collection.Unscanned():
		return []string{copy.ChooseUnscanned, copy.ChooseNewAppear}
	case d.Show == catalog.ShowOpen && s.WaitingItems+s.LaterItems == 0:
		return []string{copy.ChooseEverythingOnTape, copy.ChooseNewAppear}
	case d.Show == catalog.ShowOpen && slices.ContainsFunc(d.collection.Folders, func(f collection.Folder) bool { return f.Size == nil && within(d.Folder, f.Path) }):
		return []string{copy.ChooseFolderUnscanned, copy.ChooseNewAppear}
	case d.Show == catalog.ShowOpen:
		return []string{copy.ChooseFolderOnTape}
	case d.Show == catalog.ShowLater:
		return []string{copy.ChooseNoneLater}
	case d.Show == catalog.ShowOnTape:
		return []string{copy.ChooseNoneOnTape}
	}
	return []string{copy.ChooseEmpty}
}

func (d data) row(e collection.ItemEntry, now time.Time) RowVM {
	if f := e.Folder; f != nil {
		row := RowVM{
			Box: folderBox("list", listKey(e.Path), e), Folder: true, Open: new(d.openFolder("list", e.Path, 1)),
			Size: format.Bytes(f.Bytes), Status: folderAmounts(f),
		}
		row.Later = f.WaitingItems == 0 && f.LaterItems > 0
		return row
	}
	i := e.Item
	row := RowVM{
		Name: format.Path(strings.TrimPrefix(e.Path, d.Folder+"/")), Folder: !i.Single, Later: i.Later && i.Open(), Unsaved: e.Changed,
		Size: format.Bytes(i.Bytes), Changed: format.Date(i.ChangedAt, now),
	}
	if row.Folder {
		row.Name += "/"
	}
	if left := i.WaitingBytes + i.LaterBytes; i.Open() && left < i.Bytes {
		row.New = copy.ChooseNewPart(format.Bytes(left))
	}
	row.Status, row.Tone, row.Tape = d.status(e)
	if !i.Open() {
		return row
	}
	if e.Tape != "" { // the job has its list, whatever somebody has chosen since
		row.Later, row.Unsaved = false, false
	}
	row.Box = BoxVM{
		ID: formID + "-" + strconv.FormatInt(i.ID, 10), Key: itemKey(i.ID, e.Path), Label: row.Name + ", " + row.Size,
		Ticked: !row.Later, Fixed: e.Tape != "",
	}
	return row
}

// status returns the words of an item, and the tape that belongs to them. What the catalog
// knows is here together with what the jobs do.
func (d data) status(e collection.ItemEntry) (text string, tone ui.Tone, tape string) {
	switch {
	case !e.Item.Open():
		return copy.ChooseIsOnTape, ui.Ok, ""
	case e.Tape != "":
		return copy.ChooseIsWritten, ui.Warn, e.Tape
	case e.Item.Later:
		return copy.ChooseIsLater, ui.Muted, ""
	}
	if w := e.Item.Writer; w != nil {
		return copy.ChooseIsQueued, ui.Info, w.Tape
	}
	// It is on no list before somebody saves the choice.
	if j := d.writer(); j != nil && e.Changed {
		return copy.ChooseIsQueued, ui.Info, d.tapeOf(j)
	}
	return copy.ChooseIsWaiting, ui.Muted, ""
}

// writer returns the next job that takes what waits of the collection, or nil.
func (d data) writer() *job.Job {
	i := slices.IndexFunc(d.jobs, func(j job.Job) bool { return d.takes(j) })
	if i < 0 {
		return nil
	}
	return &d.jobs[i]
}

// takes says whether a job writes what waits of the collection and has not begun. It can
// have a drive already, and wait for its tape there.
func (d data) takes(j job.Job) bool {
	return j.Collection == d.collection.ID && j.Kind == collection.WriteJob && !j.ItemsFixed
}

// tapeOf returns the tape on which an item goes, if that is sure: everything goes on one.
func (d data) tapeOf(j *job.Job) string {
	if len(j.Tapes) != 1 || len(d.choice.Shares) != 1 {
		return ""
	}
	return j.Tapes[0]
}

// shownVolumes is how many volumes the summary has. More are one line.
const shownVolumes = 4

func newSummary(d data) SummaryVM {
	c, s := d.choice, d.collection.Statistics
	vm := SummaryVM{
		Now:  AmountVM{countItems(c.Now.Items), format.Bytes(c.Now.Bytes)},
		Late: AmountVM{countItems(c.Later.Items), format.Bytes(c.Later.Bytes)},
	}
	if c.WasNow != c.Now.Bytes {
		vm.Now.Items += " · " + copy.ChooseWas(format.Bytes(c.WasNow))
	}
	vm.Status = copy.ChooseStatus(vm.Now.Bytes, vm.Late.Bytes)
	unscanned := d.collection.Unscanned()
	if unscanned {
		vm.Status = copy.ChooseUnscanned + " " + vm.Status
	}
	if unscanned && c.Now.Items > 0 {
		vm.Now.Bytes = copy.AtLeast(vm.Now.Bytes)
	}
	switch {
	case c.Now.Items+c.Later.Items == 0 && unscanned:
		vm.Nothing = copy.ChooseUnscanned
	case c.Now.Items+c.Later.Items == 0 && s.Items > 0:
		vm.Nothing = copy.ChooseEverythingOnTape
	case c.Now.Items == 0:
		vm.Nothing = copy.ChooseNothing
	}
	if vm.Nothing != "" {
		vm.Status = vm.Nothing
	}

	if unscanned && vm.Nothing != copy.ChooseUnscanned {
		vm.Notes = append(vm.Notes, copy.ChooseUnscanned)
	}
	planned := d.collection.State == collection.Active
	if !planned && c.Now.Items > 0 {
		vm.Notes = append(vm.Notes, copy.ChooseNoPlan)
	}
	d.volumes(&vm)
	d.queue(&vm)
	if a := d.collection.Settings.Archive; planned && d.writer() == nil && c.Now.Items > 0 && len(c.Shares) > 0 && c.Shares[0].Tape == "" && c.Now.Bytes < a.StartVolumeAt {
		vm.Notes = append(vm.Notes, copy.ChooseThreshold(format.Bytes(a.StartVolumeAt)))
	}

	var unsaved []string
	if c.Changed > 0 {
		unsaved = append(unsaved, copy.ChooseChanged(countItems(c.Changed)))
	}
	if d.NewItems != d.NewWere {
		unsaved = append(unsaved, copy.ChooseNewChanged)
	}
	if len(unsaved) > 0 {
		vm.Unsaved = strings.Join(append(unsaved, copy.ChooseUnsaved), " · ")
		vm.Status += " " + strings.Join(unsaved, ", ") + ", " + copy.ChooseUnsaved + "."
	}
	return vm
}

func (d data) volumes(vm *SummaryVM) {
	c := d.choice
	if c.Now.Items == 0 {
		return
	}
	if c.TapesNeeded == nil {
		vm.Notes = append(vm.Notes, copy.ChooseNoDrive)
	}
	for i, s := range c.Shares {
		if i == shownVolumes {
			vm.More = copy.ChooseMoreVolumes(format.Count(*c.TapesNeeded-int64(d.blankBefore(i))), *c.TapesNeeded-int64(d.blankBefore(i)) == 1)
			break
		}
		v := VolumeVM{Name: copy.CollectionVolumeName(s.Volumes()), Tape: s.Tape, Pct: format.Percent(s.Used+s.Added, s.Capacity)}
		free := copy.ChooseFree(format.Bytes(max(s.Capacity-s.Used-s.Added, 0)))
		switch {
		case s.Tape != "":
			v.Note = copy.ChooseOpenVolume(format.Bytes(s.Added)) + " · " + free
		case d.blankBefore(i) == 0:
			needed := copy.ChooseBlank(format.Count(*c.TapesNeeded), *c.TapesNeeded == 1)
			if c.TapesWere != nil && *c.TapesWere == *c.TapesNeeded {
				needed = copy.ChooseAsBefore(needed)
			} else if c.TapesWere != nil {
				needed = copy.ChooseInsteadOf(needed, format.Count(*c.TapesWere))
			}
			v.Note = needed + " · " + free
			if j := d.writer(); j != nil {
				v.Tape = d.tapeOf(j)
			}
		default:
			v.Note = free
		}
		vm.Volumes = append(vm.Volumes, v)
	}
}

// blankBefore returns how many new tapes come before a place in the shares.
func (d data) blankBefore(at int) (n int) {
	for _, s := range d.choice.Shares[:at] {
		if s.Tape == "" {
			n++
		}
	}
	return n
}

// queue says what the jobs do that have not begun.
func (d data) queue(vm *SummaryVM) {
	c := d.choice
	switch {
	case len(c.RemovedJobs) > 0:
		var gone []string
		for _, j := range d.jobs {
			if slices.Contains(c.RemovedJobs, j.ID) {
				gone = append(gone, copy.JobNumber(strconv.FormatInt(j.ID, 10)))
			}
		}
		if len(gone) > 0 {
			vm.Job = &JobVM{copy.ChooseJobLeaves(strings.Join(gone, ", ")), copy.ChooseJobLeft(strings.Join(c.Freed, ", "), len(c.Freed) == 1)}
		}
	case len(c.Jobs) > 0:
		first := slices.IndexFunc(d.jobs, func(j job.Job) bool { return slices.Contains(c.Jobs, j.ID) })
		if first < 0 {
			return
		}
		place := 1
		for _, j := range d.jobs[:first] {
			if j.State == job.Queued {
				place++
			}
		}
		before := copy.ChooseJobNext
		if j := d.jobs[first]; j.State != job.Queued {
			before = copy.ChooseJobAhead(copy.JobNumber(strconv.FormatInt(j.ID, 10)))
		} else if place > 1 {
			before = copy.ChooseJobAt(format.Ordinal(place))
		}
		amount := format.Bytes(c.Now.Bytes)
		if d.rate > 0 {
			amount += ", " + copy.ChooseReadBack(format.About(time.Duration(c.Now.Bytes/d.rate)*time.Second))
		}
		after := copy.ChooseJobFollows(amount)
		if more := len(c.Jobs) - 1; more > 0 {
			after = copy.ChooseJobsFollow(format.Count(more), more == 1, amount)
		}
		vm.Job = &JobVM{before, after}
	}
}

// NowVM is what a scan and a job do right now.
type NowVM struct {
	ID    string
	Lines []string
}

// FirstVM says how far the first scan of the collection is.
type FirstVM struct {
	ID, URL string
	Done    bool // there is something to choose, so the form has to come again
	Text    string
	Found   string
	Scan    *ui.Action
}

// isFirstScan says that nobody knows yet what is in the collection. A folder that no scan
// has seen can stay like that, as one that is switched off, so it counts only while a scan
// runs.
func isFirstScan(c collection.Collection, last scan.Status) bool {
	if len(c.Folders) == 0 {
		return false
	}
	unseen := slices.ContainsFunc(c.Folders, func(f collection.Folder) bool { return f.Size == nil })
	return c.Statistics.Items == 0 || unseen && last.State != scan.Idle
}

func newFirst(c collection.Collection, last scan.Status) FirstVM {
	vm := FirstVM{ID: sse.ID(firstID, c.ID), URL: routes.CollectionItems(c.ID)}
	switch {
	case !isFirstScan(c, last):
		vm.Done = true
	case last.State != scan.Idle:
		vm.Text = copy.ChooseFirstScan
		vm.Found = copy.DataScanFound(format.CountOf(last.Found.Files, copy.CollectionFile, copy.CollectionFileMany), format.Bytes(last.Found.Bytes))
	default:
		vm.Text = copy.ChooseNothingFound
		vm.Scan = &ui.Action{Label: copy.DataScanNow, URL: routes.Scan(), Target: "#" + vm.ID}
	}
	return vm
}

func newNow(id string, last scan.Status, jobs []job.Job) NowVM {
	vm := NowVM{ID: sse.ID(nowID, id)}
	if last.State != scan.Idle {
		vm.Lines = append(vm.Lines, copy.ChooseScanning)
	}
	for _, j := range jobs {
		if j.Collection == id && j.Kind == collection.WriteJob && j.ItemsFixed {
			vm.Lines = append(vm.Lines, copy.ChooseWriting(copy.JobNumber(strconv.FormatInt(j.ID, 10)), strings.Join(j.PresentTapes(), ", ")))
		}
	}
	return vm
}
