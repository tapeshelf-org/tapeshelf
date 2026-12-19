package setup

import (
	"cmp"
	"context"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/scan"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/format"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/pages/collections"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
)

// The dialog that adds a folder to a collection, over the page. On the left is the tree of
// the storage folder, on the right what is known about the chosen folder and who can have
// it. Every choice asks the server again, so nobody finds out only at the end that it was
// not possible. The tree itself stays as it is.

const (
	foldersPlaceID = "setup-folders-place"
	foldersID      = "setup-folders-dialog"
	// foldersBatch is how many folders the tree gets at once.
	foldersBatch = 200
)

// The fields of the dialog. Those that a collection has are named as in the package
// collections, whose handlers read them.
const (
	fieldFolder     = "folder"
	fieldTo         = "to"
	fieldInclude    = "include_subfolders"
	fieldName       = "name"
	fieldKind       = "kind"
	fieldCollection = "collection"
	// fieldSuggested is the name that the server has put into fieldName, so that it knows
	// whether somebody has typed another one.
	fieldSuggested = "suggested"
	// fieldOwn says that the browser shows the address of the dialog. A typed path brings a
	// new dialog, which has to know that too.
	fieldOwn = "own"
	// fieldOpener has the button of the first dialog, which gets the focus in the end.
	fieldOpener = "opener"
)

// Folders answers with the dialog for a button of the page. Anybody else gets the page
// with the dialog over it.
func (h *DataHandler) Folders(w http.ResponseWriter, r *http.Request) {
	_, target, _ := strings.Cut(r.Header.Get("HX-Target"), "#")
	inPage := target == foldersPlaceID || target == foldersID
	dialog, err := h.foldersDialog(r.Context(), chosenBy(r), !inPage || r.FormValue(fieldOwn) == "true")
	switch {
	case err != nil && inPage:
		h.render.FailPage(w, r, err, func(message string) templ.Component { return FoldersFailed(message) })
	case err != nil:
		h.page(w, r, nil) // which says what is wrong
	case inPage:
		h.render.OK(w, r, FoldersDialog(dialog))
	default:
		h.page(w, r, &dialog)
	}
}

// FolderTree answers with the folders in another one, when somebody opens it.
func (h *DataHandler) FolderTree(w http.ResponseWriter, r *http.Request) {
	in := r.FormValue("in")
	from, _ := strconv.Atoi(r.FormValue("from")) // 0 is the beginning
	t, err := h.tree(r.Context())
	if err == nil {
		var level LevelVM
		if level, err = t.level(r.Context(), in, max(from, 0), ""); err == nil {
			h.render.OK(w, r, Level(level))
			return
		}
	}
	h.render.FailPage(w, r, err, func(message string) templ.Component {
		return ui.TreeNote(folderID(in)+"-failed", message, true)
	})
}

// FolderChosen answers with what is known about the chosen folder.
func (h *DataHandler) FolderChosen(w http.ResponseWriter, r *http.Request) {
	vm, err := h.chosen(r.Context(), chosenBy(r))
	if err != nil {
		h.render.FailLoad(w, r, chosenID, err)
		return
	}
	h.render.OK(w, r, FolderChosen(vm))
}

// choice is what the fields of the dialog say.
type choice struct {
	from            string // the collection whose button has opened the dialog, or routes.FoldersToNew
	folder, to      string
	top             bool // without the subfolders
	name, suggested string
	kind            collection.Kind
	opener          string // the id of the button that has opened the dialog, if it is known
}

func chosenBy(r *http.Request) choice {
	r.ParseForm() // what cannot be read is missing
	c := choice{
		from: r.Form.Get(fieldCollection), folder: r.Form.Get(fieldFolder), to: r.Form.Get(fieldTo),
		name: r.Form.Get(fieldName), suggested: r.Form.Get(fieldSuggested), kind: collection.Kind(r.Form.Get(fieldKind)),
		opener: r.Form.Get(fieldOpener),
	}
	if folder := strings.TrimSpace(c.folder); folder != "" {
		c.folder = path.Clean(folder)
	}
	if include := r.Form[fieldInclude]; len(include) > 0 {
		c.top = include[len(include)-1] != "true"
	}
	return c
}

func (h *DataHandler) nothingChosen(ctx context.Context) (templ.Component, error) {
	vm, err := h.chosen(ctx, choice{})
	return FolderChosen(vm), err
}

// foldersDialog builds the whole dialog.
func (h *DataHandler) foldersDialog(ctx context.Context, c choice, own bool) (vm FoldersVM, err error) {
	all, err := h.app.Collections(ctx)
	if err != nil {
		return vm, err
	}
	vm = FoldersVM{Collection: c.from, Typed: c.folder, Title: copy.FoldersAdd}
	if name := nameOf(all, c.from); name != "" {
		vm.Title = copy.FoldersTitle(name)
	} else if c.from == routes.FoldersToNew {
		vm.Title = copy.FoldersNew
	}
	vm.Dialog = ui.DialogProps{ID: foldersID, Title: vm.Title, Close: copy.FoldersClose, Opener: c.opener}
	if c.opener == "" {
		// The button of a collection says nothing about a folder.
		view := routes.FoldersView{Collection: c.from}
		if c.from == "" {
			view.Folder = c.folder
		}
		vm.Dialog.Opener = ui.DialogBtnID(routes.SetupFoldersWith(view))
	}
	if own {
		vm.Dialog.PageURL = routes.SetupData()
	}

	if vm.Chosen, err = h.chosen(ctx, c); err != nil {
		f := app.Explain(err)
		if c.folder == "" || f.Code.Status() >= http.StatusInternalServerError {
			return vm, err
		}
		// A path that somebody has typed and that does not exist. The rest of the dialog
		// works without it.
		vm.Wrong, c.folder = f.Message, ""
		if vm.Chosen, err = h.chosen(ctx, c); err != nil {
			return vm, err
		}
	}
	t, err := h.tree(ctx)
	if err != nil {
		return vm, err
	}
	vm.Tree, err = t.level(ctx, "", 0, c.folder)
	vm.NoMount = len(vm.Tree.Items) == 0
	return vm, err
}

// tree is what the lines of the tree say besides the folders themselves.
type tree struct {
	list     func(ctx context.Context, path string) ([]storage.Node, error)
	names    map[string]string // of the collections
	kinds    map[string]collection.Kind
	excluded []string
	broken   map[string]bool // the last scan could not read them
	// root is the storage folder. Far below it, a folder without a size is not one that no
	// scan has seen.
	root string
}

func (h *DataHandler) tree(ctx context.Context) (*tree, error) {
	t := &tree{list: h.app.StorageTree, names: map[string]string{}, kinds: map[string]collection.Kind{}, broken: map[string]bool{}}
	all, err := h.app.Collections(ctx)
	if err != nil {
		return nil, err
	}
	for _, c := range all {
		t.names[c.ID], t.kinds[c.ID] = c.Name, c.Kind
	}
	if t.excluded, err = h.app.Exclusions(ctx); err != nil {
		return nil, err
	}
	status, err := h.app.Scan(ctx)
	if err != nil {
		return nil, err
	}
	for _, p := range status.Problems {
		if slices.Contains([]scan.Reason{scan.Unreachable, scan.Forbidden, scan.NotMounted}, p.Reason) {
			t.broken[p.Path] = true
		}
	}
	top, err := t.list(ctx, "")
	if len(top) > 0 {
		t.root = path.Dir(top[0].Path)
	}
	return t, err
}

// LevelVM are the folders directly in another one, or a part of a long list of them.
type LevelVM struct {
	Items []LevelItemVM
	More  *ui.TreeMoreProps
	None  string // if there are none
	ID    string // of that line
}

type LevelItemVM struct {
	ui.TreeItemProps
	Inside *LevelVM // if the item is open from the beginning
}

func folderID(path string) string { return sse.ID("setup-folder", path) }

// level lists a folder. The folders on the way to the chosen one are open, and the list
// is long enough to have it. in is "" for the storage folder.
func (t *tree) level(ctx context.Context, in string, from int, chosen string) (vm LevelVM, err error) {
	nodes, err := t.list(ctx, in)
	if err != nil {
		return vm, err
	}
	if len(nodes) == 0 {
		return LevelVM{None: copy.FoldersNoneHere, ID: folderID(in) + "-none"}, nil
	}
	on := func(n storage.Node) bool { return n.Path == chosen || strings.HasPrefix(chosen, n.Path+"/") }
	from = min(from, len(nodes))
	to := min(max(from+foldersBatch, slices.IndexFunc(nodes, on)+1), len(nodes))
	for i, n := range nodes[from:to] {
		item := LevelItemVM{TreeItemProps: t.item(n)}
		item.Checked = n.Path == chosen
		item.First = item.Checked || chosen == "" && in == "" && from+i == 0
		if strings.HasPrefix(chosen, n.Path+"/") {
			// What cannot be listed loads again, and says why, when somebody opens it.
			if inside, err := t.level(ctx, n.Path, 0, chosen); err == nil {
				item.Open, item.Inside = true, &inside
			} else {
				item.First = true
			}
		}
		vm.Items = append(vm.Items, item)
	}
	if rest := len(nodes) - to; rest > 0 {
		vm.More = &ui.TreeMoreProps{ID: folderID(in) + "-more", Label: copy.FoldersMore(format.Count(min(rest, foldersBatch))), URL: routes.SetupFolderTree(in, to)}
	}
	return vm, nil
}

// item says to whom a folder belongs, so that somebody sees it before choosing it.
func (t *tree) item(n storage.Node) ui.TreeItemProps {
	vm := ui.TreeItemProps{
		ID: folderID(n.Path), Name: fieldFolder, Value: n.Path, Label: n.Name + "/",
		URL: routes.SetupFolderTree(n.Path, 0), Loading: copy.FoldersReading,
	}
	if n.Totals != nil {
		vm.Aside = format.Bytes(n.Totals.Bytes)
	}
	out := slices.ContainsFunc(t.excluded, func(e string) bool { return n.Path == e || strings.HasPrefix(n.Path, e+"/") })
	var inside []string
	for _, id := range n.CollectionsInside {
		inside = append(inside, t.names[id])
	}
	names := strings.Join(inside, ", ")
	switch {
	case t.broken[n.Path]:
		vm.Note, vm.NoteFill = copy.FoldersUnreadable, ui.FillRed
		return vm
	case n.Collection != "":
		vm.Note, vm.NoteFill = t.names[n.Collection], collections.KindFill(t.kinds[n.Collection])
	case out:
		vm.Note, vm.NoteFill = copy.FoldersLeftOut, ui.FillGrey
	case names != "":
		vm.Note, vm.NoteFill = copy.FoldersInside(names), collections.KindFill(t.kinds[n.CollectionsInside[0]])
		return vm
	case n.Totals == nil && strings.Count(strings.TrimPrefix(n.Path, t.root), "/") <= catalog.StatsDepth:
		vm.Note, vm.NoteFill = copy.FoldersNotScanned, ui.FillGrey
	default:
		vm.Note = copy.FoldersNoCollection
	}
	if names != "" {
		vm.Note = copy.FoldersAnd(vm.Note, names)
	}
	return vm
}

// FoldersVM is the dialog.
type FoldersVM struct {
	Dialog            ui.DialogProps
	Title, Collection string
	Typed, Wrong      string // the path that somebody has typed, and what is wrong with it
	Tree              LevelVM
	NoMount           bool
	Chosen            ChosenVM
}

// ChosenVM is what is known about the chosen folder.
type ChosenVM struct {
	Folder  string // empty until one is chosen
	Facts   string
	Kinds   []KindShareVM
	Notes   []NoteVM
	Refused string // why no collection can have it
	To      []ui.ChoiceProps
	New     *NewVM // the fields of a new collection
	// AskInclude is false for a folder that has none in it.
	AskInclude, Include bool
	Summary             string
	Action              ui.Action
}

// KindShareVM is a part of the bar. It begins at From and is Width wide, of 100.
type KindShareVM struct {
	Text        string
	From, Width int
}

type NoteVM struct {
	Box  ui.BoxKind
	Text string
}

// NewVM are the questions about a new collection. Its page has the others.
type NewVM struct {
	Name, Suggested string
	Kinds           []collections.KindVM
}

func (h *DataHandler) chosen(ctx context.Context, c choice) (vm ChosenVM, err error) {
	vm = ChosenVM{Folder: c.folder, Include: !c.top, Action: ui.Action{Label: copy.FoldersAddWhich, Target: "#" + chosenID, Kind: ui.BtnPrimary, Size: ui.Size44, Disabled: true}}
	all, err := h.app.Collections(ctx)
	if err != nil {
		return vm, err
	}
	vm.Action.URL = routes.Collections() // says who may see the button
	if c.folder == "" {
		return vm, nil
	}
	info, err := h.app.FolderInfo(ctx, collection.NewFolder{Path: c.folder, IncludeSubfolders: !c.top})
	if err != nil {
		return vm, err
	}
	inside, err := h.app.StorageTree(ctx, c.folder)
	if err != nil {
		return vm, err
	}
	s, err := h.app.Suggestions(ctx)
	if err != nil {
		return vm, err
	}
	known, err := h.app.Storage(ctx)
	if err != nil {
		return vm, err
	}
	vm.Folder, vm.AskInclude = info.Path, len(inside) > 0
	vm.describe(info, len(inside), all, h.now())
	guess := collections.GuessFor(info.Path, s)
	if guess != nil && guess.Reason != collection.NotScanned { // which the facts say already
		vm.Notes = append([]NoteVM{{ui.BoxInfo, collections.Guess(info.Path, s, all)}}, vm.Notes...)
	}
	vm.offer(c, info, guess, all, known.Limits.TapeBytes)
	return vm, nil
}

// describe fills in what is known about the files.
func (vm *ChosenVM) describe(info *collection.FolderInfo, subfolders int, all []collection.Collection, now time.Time) {
	var facts []string
	if info.Amount != nil {
		facts = append(facts, format.Bytes(info.Amount.Bytes))
		if info.Amount.Files > 0 {
			facts = append(facts, format.CountOf(info.Amount.Files, copy.CollectionFile, copy.CollectionFileMany))
		}
	}
	if subfolders > 0 {
		facts = append(facts, format.CountOf(subfolders, copy.FoldersSubfolder, copy.FoldersSubfolders))
	}
	if info.Details != nil {
		if info.Details.Newest > 0 {
			facts = append(facts, copy.FoldersLastChange(format.Day(time.Unix(info.Details.Newest, 0), now)))
		}
		vm.Kinds = kindShares(info.Details.Kinds)
	}
	vm.Facts = strings.Join(facts, " · ")

	note := func(box ui.BoxKind, text string) { vm.Notes = append(vm.Notes, NoteVM{box, text}) }
	if info.Owner != "" && info.Of != info.Path {
		note(ui.BoxWarn, copy.FoldersMoves(nameOf(all, info.Owner), info.Of))
	}
	if len(info.Inside) > 0 {
		var names []string
		for _, id := range info.Inside {
			names = append(names, nameOf(all, id))
		}
		note(ui.BoxInset, copy.FoldersKeep(strings.Join(names, ", "), len(names) == 1))
	}
	if info.LeftOut != "" && info.LeftOut != info.Path {
		note(ui.BoxInset, copy.FoldersInLeftOut(info.LeftOut))
	}
	if info.MountKind == storage.Cloud {
		note(ui.BoxWarn, copy.FoldersCloud)
	}
	switch {
	case info.Amount == nil && info.Deep:
		note(ui.BoxInset, copy.FoldersDeep)
	case info.Amount == nil:
		note(ui.BoxInset, copy.FoldersUnseen)
	case *info.Amount == catalog.Amount{}:
		note(ui.BoxInset, copy.FoldersEmpty)
	}
}

// shownKinds is how many of them have a name. The others are together.
const shownKinds = 3

func kindShares(kinds map[string]catalog.Amount) []KindShareVM {
	var names []string
	var total int64
	for name, a := range kinds {
		total += a.Bytes
		if name != "" {
			names = append(names, name)
		}
	}
	if total == 0 {
		return nil
	}
	slices.SortFunc(names, func(a, b string) int { return cmp.Or(cmp.Compare(kinds[b].Bytes, kinds[a].Bytes), cmp.Compare(a, b)) })
	var all []KindShareVM
	from := 0
	add := func(name string, width int) {
		if width > 0 {
			all = append(all, KindShareVM{copy.FoldersShare(name, strconv.Itoa(width)), from, width})
			from += width
		}
	}
	for _, name := range names[:min(len(names), shownKinds)] {
		add(name, format.Percent(kinds[name].Bytes, total))
	}
	add(copy.FoldersOther, 100-from)
	return all
}

// offer says which collections can have the folder, chooses one, and says what that does.
func (vm *ChosenVM) offer(c choice, info *collection.FolderInfo, guess *collection.FolderGuess, all []collection.Collection, tapeBytes int64) {
	can := func(id string) bool {
		if id == routes.FoldersToNew {
			return info.Refused[""] == ""
		}
		return info.Refused[id] == "" && slices.ContainsFunc(all, func(o collection.Collection) bool { return o.ID == id && o.State != collection.Stopped })
	}
	var ids []string
	for _, o := range all {
		if o.State != collection.Stopped {
			ids = append(ids, o.ID)
		}
	}
	ids = append(ids, routes.FoldersToNew)
	if !slices.ContainsFunc(ids, can) {
		vm.Refused = info.Refused[""]
		return
	}

	to := c.to
	var wishes []string // who probably gets it, the first one before the others
	if c.from != "" {
		wishes = append(wishes, c.from)
	}
	if guess != nil && guess.To != "" {
		wishes = append(wishes, guess.To)
	}
	if guess != nil && guess.Action == collection.GuessNew || len(ids) == 1 {
		wishes = append(wishes, routes.FoldersToNew)
	}
	for _, id := range wishes {
		if to == "" && can(id) {
			to = id
		}
	}
	if !can(to) {
		to = ""
	}

	// What probably gets it comes first, so that nobody has to look for it in a long list.
	// The order does not depend on the choice, or the options would move under the pointer.
	likely := slices.Clone(all)
	slices.SortStableFunc(likely, func(a, b collection.Collection) int {
		return rank(wishes, a.ID) - rank(wishes, b.ID)
	})
	for _, o := range likely {
		if o.State == collection.Stopped {
			continue
		}
		note := copy.CollectionKind(string(o.Kind)) + " · " + format.Bytes(o.Statistics.Bytes)
		if guess != nil && guess.To == o.ID {
			note += " · " + copy.FoldersGuess
		}
		if reason := info.Refused[o.ID]; reason != "" {
			note = reason
		}
		vm.To = append(vm.To, ui.ChoiceProps{Radio: true, Card: true, Name: fieldTo, Value: o.ID, Title: o.Name, Note: note, Checked: to == o.ID, Disabled: !can(o.ID)})
	}
	fresh := ui.ChoiceProps{Radio: true, Card: true, Name: fieldTo, Value: routes.FoldersToNew, Title: copy.FoldersToNew, Note: copy.FoldersToNewHow, Checked: to == routes.FoldersToNew, Disabled: !can(routes.FoldersToNew)}
	if reason := info.Refused[""]; reason != "" {
		fresh.Note = reason
	}
	if len(wishes) > 0 && wishes[0] == routes.FoldersToNew {
		vm.To = append([]ui.ChoiceProps{fresh}, vm.To...)
	} else {
		vm.To = append(vm.To, fresh)
	}

	switch {
	case to == "":
		return
	case to == routes.FoldersToNew:
		vm.New = newCollection(c, info.Path, guess)
		vm.Action.Label, vm.Action.URL = copy.FoldersCreate, routes.Collections()
		vm.Summary = copy.FoldersNothing
	default:
		i := slices.IndexFunc(all, func(o collection.Collection) bool { return o.ID == to })
		vm.Action.Label, vm.Action.URL = copy.FoldersAddTo(all[i].Name), routes.CollectionFolders(to)
		vm.Summary = summary(all[i], info.Amount, tapeBytes)
	}
	vm.Action.Disabled = false
}

// rank is the place of an id in a list. Those that are missing are last.
func rank(list []string, id string) int {
	if i := slices.Index(list, id); i >= 0 {
		return i
	}
	return len(list)
}

func newCollection(c choice, folder string, guess *collection.FolderGuess) *NewVM {
	suggested := nameFor(folder)
	vm := &NewVM{Name: c.name, Suggested: suggested}
	if c.name == "" || c.name == c.suggested {
		vm.Name = suggested
	}
	kind := c.kind
	if kind == "" && guess != nil {
		kind = guess.Kind
	}
	for _, k := range collections.KindsShort() {
		k.Checked = k.Value == string(cmp.Or(kind, collection.Archive))
		vm.Kinds = append(vm.Kinds, k)
	}
	return vm
}

// nameFor makes a name for a collection: "Recordings" for /storage/home/ann/recordings.
func nameFor(folder string) string {
	name := path.Base(folder)
	first, size := utf8.DecodeRuneInString(name)
	return string(unicode.ToUpper(first)) + name[size:]
}

// summary says how much the folder adds, and about how many tapes more that takes: the
// room in the open volume and on the tapes that the rest needs anyway is free. A snapshot
// collection writes full copies again and again, so one number would say little.
func summary(c collection.Collection, amount *catalog.Amount, tapeBytes int64) string {
	if amount == nil {
		return copy.FoldersNothing
	}
	text := copy.FoldersSummary(format.Bytes(amount.Bytes), c.Name)
	if c.Kind == collection.Snapshot || tapeBytes <= 0 {
		return text
	}
	var free int64
	for _, v := range c.Volumes {
		if v.State == library.VolumeOpen {
			free = max(v.Usage.Free, 0)
		}
	}
	tapes := func(bytes int64) int64 { return (max(bytes-free, 0) + tapeBytes - 1) / tapeBytes }
	more := tapes(c.Statistics.WaitingBytes+amount.Bytes) - tapes(c.Statistics.WaitingBytes)
	if more == 0 {
		return text + " " + copy.FoldersFitsOn
	}
	return text + " " + copy.FoldersTakes(format.CountOf(more, copy.FoldersTape, copy.FoldersTapes))
}

// nameOf returns "" for an id that does not exist.
func nameOf(all []collection.Collection, id string) string {
	for _, c := range all {
		if c.ID == id {
			return c.Name
		}
	}
	return ""
}
