package collections

import (
	"cmp"
	"context"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// treeBatch is how many folders the tree gets at once.
const treeBatch = 200

// tree is what the lines of the tree in the chooser say besides the folders themselves.
type tree struct {
	list     func(ctx context.Context, path string) ([]storage.Node, error)
	to       string            // the collection that gets the folders, if it is known
	names    map[string]string // of the collections
	kinds    map[string]collection.Kind
	owners   map[string]string // the collections by the paths of their folders
	excluded []string
	unread   map[string]string // why the last scan could not read a folder, and when that was
	// root is the storage folder, or "" if nothing is mounted there. Far below it, a folder
	// without a size is not one that no scan has seen.
	root string
}

func (h *Chooser) tree(ctx context.Context, to string) (*tree, error) {
	t := &tree{list: h.app.StorageTree, to: to, names: map[string]string{}, kinds: map[string]collection.Kind{}, owners: map[string]string{}}
	all, err := h.app.Collections(ctx)
	if err != nil {
		return nil, err
	}
	for _, c := range all {
		t.names[c.ID], t.kinds[c.ID] = c.Name, c.Kind
		for _, f := range c.Folders {
			t.owners[f.Path] = c.ID
		}
	}
	excluded, err := h.app.Exclusions(ctx)
	if err != nil {
		return nil, err
	}
	t.excluded = excluded.Paths
	status, err := h.app.Scan(ctx)
	if err != nil {
		return nil, err
	}
	t.unread = unreadFolders(status, h.now())
	top, err := t.list(ctx, "")
	if len(top) > 0 {
		t.root = path.Dir(top[0].Path)
	}
	return t, err
}

// unreadFolders says of each folder that the last scan could not read why, and when it tried.
// Nobody has looked since then, so no text says that it is so now.
func unreadFolders(last scan.Status, now time.Time) map[string]string {
	all := map[string]string{}
	note := func(path string, reason scan.Reason, at *time.Time) {
		texts := map[scan.Reason]func(string) string{scan.Unreachable: copy.FoldersUnreachable, scan.Forbidden: copy.FoldersForbidden, scan.NotMounted: copy.FoldersNotMounted}
		if at = cmp.Or(at, last.FinishedAt, last.StartedAt); texts[reason] != nil && at != nil {
			all[path] = texts[reason](format.At(*at, now))
		}
	}
	for _, p := range last.Problems {
		note(p.Path, p.Reason, p.At)
	}
	for _, n := range last.NotRead {
		note(n.Path, n.Reason, &n.At)
	}
	return all
}

// unreadIn says whether the last scan could not read a folder or something in it. If it has counted
// nothing there, that is not the size. unread is from unreadFolders.
func unreadIn(unread map[string]string, folder string) bool {
	for path := range unread {
		if within(folder, path) {
			return true
		}
	}
	return false
}

// ChooserScanVM leads to a new scan if the last one could not read something.
type ChooserScanVM struct {
	Text string // or "" if there is nothing to say
	Scan *ui.Action
}

func newChooserScan(last scan.Status, now time.Time) ChooserScanVM {
	switch {
	case last.State != scan.Idle:
		return ChooserScanVM{Text: copy.FoldersScanBegun}
	case len(unreadFolders(last, now)) > 0:
		return ChooserScanVM{Text: copy.FoldersScanAgain, Scan: &ui.Action{Label: copy.DataScanNow, URL: routes.Scan(), Target: "#" + chooserScanID, Size: ui.Size32}}
	}
	return ChooserScanVM{}
}

// treeView is which part of the tree somebody sees.
type treeView struct {
	open  []string // the folders that are open
	names string   // a part of the names
	only  string   // the only folder whose names are limited, or "" for all that are open
	first string   // the folder with the focus, or "" for the first one
}

// view reads the field above the tree. It has a part of a name, or a path, of which the last
// part may not be complete. wrong says that there is no such folder.
func (t *tree) view(ctx context.Context, typed string, open []string, chosen []string) (v treeView, wrong string, err error) {
	v.open = open
	if t.root == "" {
		return v, "", nil
	}
	show := func(folder string) {
		for ; strings.HasPrefix(folder, t.root+"/"); folder = path.Dir(folder) {
			v.open = append(v.open, folder)
		}
	}
	typed = strings.TrimSpace(typed)
	if typed == "" && len(chosen) > 0 {
		v.first = chosen[0]
		for _, folder := range chosen {
			show(path.Dir(folder))
		}
	}
	if !strings.HasPrefix(typed, "/") {
		v.names = typed
		return v, "", nil
	}
	folder := path.Clean(typed)
	if strings.HasPrefix(t.root, folder) {
		return v, "", nil // it is on its way there
	}
	in, last := path.Dir(folder), path.Base(folder)
	if strings.HasSuffix(typed, "/") {
		in, last = folder, ""
	}
	if in != t.root && !strings.HasPrefix(in, t.root+"/") {
		return v, copy.FoldersNowhere(folder), nil
	}
	nodes, err := t.list(ctx, t.param(in))
	if err != nil {
		if app.Explain(err).Code.Status() < 500 {
			return v, copy.FoldersNowhere(in), nil
		}
		return v, "", err
	}
	show(in)
	switch {
	case last == "":
		v.first = in
	case slices.ContainsFunc(nodes, func(n storage.Node) bool { return n.Path == folder }):
		v.first = folder
	default:
		v.names, v.only = last, in
	}
	return v, "", nil
}

// param is how the application is asked for a folder: the storage folder itself is "".
func (t *tree) param(folder string) string {
	if folder == t.root {
		return ""
	}
	return folder
}

func fits(name, names string) bool {
	return strings.Contains(strings.ToLower(name), strings.ToLower(names))
}

// LevelVM are the folders directly in another one, or a part of a long list of them.
type LevelVM struct {
	All   *ui.TreeAllProps
	Items []LevelItemVM
	More  *ui.TreeMoreProps
	None  string // if there are none
	ID    string // of that line
}

type LevelItemVM struct {
	ui.TreeItemProps
	Inside *LevelVM // if the item is open from the beginning
}

func treeID(path string) string { return sse.ID("collections-folder", path) }

// top is the tree as somebody sees it.
func (t *tree) top(ctx context.Context, v treeView) (LevelVM, error) {
	names := v.names
	if v.only != "" && v.only != t.root {
		names = ""
	}
	vm, err := t.level(ctx, "", names, 0, v)
	if err == nil && len(vm.Items) > 0 && !focus(vm, v.first) {
		vm.Items[0].First = true
	}
	return vm, err
}

func focus(vm LevelVM, folder string) bool {
	for i := range vm.Items {
		if vm.Items[i].Value == folder {
			vm.Items[i].First = true
			return true
		}
		if in := vm.Items[i].Inside; in != nil && focus(*in, folder) {
			return true
		}
	}
	return false
}

// level lists a folder. in is "" for the storage folder. With names, the list has the folders
// that have it in their names, and those that are open and have such a folder in them. The list
// is long enough to have every folder that is open.
func (t *tree) level(ctx context.Context, in, names string, from int, v treeView) (vm LevelVM, err error) {
	nodes, err := t.list(ctx, in)
	if err != nil {
		return vm, err
	}
	fitting, to, free := 0, from+treeBatch, 0
	for _, n := range nodes {
		if !fits(n.Name, names) {
			continue
		}
		fitting++
		if from == 0 && (slices.Contains(v.open, n.Path) || n.Path == v.first) {
			to = max(to, fitting)
		}
		if _, why := t.whyNot(n); why == "" {
			free++
		}
	}
	at := 0 // of the folder among those that fit
	for _, n := range nodes {
		open := slices.Contains(v.open, n.Path)
		if fits(n.Name, names) {
			if at++; at <= from || at > to {
				continue
			}
		} else if !open {
			continue
		}
		item := LevelItemVM{TreeItemProps: t.item(n)}
		if open {
			// Everything is shown in a folder whose own name fits. What cannot be listed loads
			// again, and says why, when somebody opens it.
			inner := names
			if v.only != "" {
				inner = ""
				if v.only == n.Path {
					inner = v.names
				}
			} else if fits(n.Name, names) {
				inner = ""
			}
			if inside, err := t.level(ctx, n.Path, inner, 0, v); err == nil {
				if !fits(n.Name, names) && len(inside.Items) == 0 {
					continue
				}
				item.Open, item.Inside = true, &inside
			}
		}
		vm.Items = append(vm.Items, item)
	}
	id := treeID(in)
	if len(vm.Items) == 0 {
		vm.ID, vm.None = id+"-none", copy.FoldersNoneHere
		if names != "" {
			vm.None = copy.FoldersNoneFits
		}
	}
	if from == 0 && free > 1 && (in != "" || names != "") {
		folder := t.root
		if in != "" {
			folder = path.Base(in)
		}
		vm.All = &ui.TreeAllProps{ID: id + "-all", In: in, Names: names, Label: copy.FoldersAll(format.Count(free), format.Path(folder)+"/", names != "")}
	}
	if rest := fitting - to; rest > 0 {
		vm.More = &ui.TreeMoreProps{ID: id + "-more", Label: copy.FoldersMore(format.Count(min(rest, treeBatch))), URL: routes.ChooserLevel(t.to, in, names, to)}
	}
	return vm, nil
}

// all are the folders that a TreeAll chooses.
func (t *tree) all(ctx context.Context, in, names string) (folders []string, err error) {
	nodes, err := t.list(ctx, in)
	for _, n := range nodes {
		if _, why := t.whyNot(n); why == "" && fits(n.Name, names) {
			folders = append(folders, n.Path)
		}
	}
	return folders, err
}

// whyNot says why nobody can choose a folder, or "". apart says that it does not come with a
// chosen folder around it.
func (t *tree) whyNot(n storage.Node) (apart bool, why string) {
	owner, own := t.owners[n.Path]
	switch {
	case t.names[t.to] != "" && (owner == t.to || n.Collection == t.to):
		return own, copy.FoldersWhyIn(t.names[t.to])
	case own:
		return true, copy.FoldersWhyOf(t.names[owner])
	case slices.Contains(t.excluded, n.Path):
		return true, copy.FoldersWhyLeftOut
	}
	return false, ""
}

// item says to whom a folder belongs, so that somebody sees it before choosing it.
func (t *tree) item(n storage.Node) ui.TreeItemProps {
	vm := ui.TreeItemProps{
		ID: treeID(n.Path), Value: n.Path, Label: format.Path(n.Name) + "/",
		URL: routes.ChooserLevel(t.to, n.Path, "", 0), Loading: copy.FoldersReading,
	}
	vm.Apart, vm.Why = t.whyNot(n)
	switch {
	case n.Totals == nil:
	case *n.Totals == storage.Totals{} && unreadIn(t.unread, n.Path):
		vm.Aside = copy.FoldersNoSize
	default:
		vm.Aside = format.Bytes(n.Totals.Bytes)
	}
	out := slices.ContainsFunc(t.excluded, func(e string) bool { return n.Path == e || strings.HasPrefix(n.Path, e+"/") })
	var inside []string
	for _, id := range n.CollectionsInside {
		inside = append(inside, t.names[id])
	}
	names := strings.Join(inside, ", ")
	switch {
	case t.unread[n.Path] != "":
		vm.Note, vm.NoteFill = t.unread[n.Path], ui.FillRed
		return vm
	case n.Collection != "":
		vm.Note, vm.NoteFill = t.names[n.Collection], KindFill(t.kinds[n.Collection])
	case out:
		vm.Note, vm.NoteFill = copy.FoldersLeftOut, ui.FillGrey
	case names != "":
		vm.Note, vm.NoteFill = copy.FoldersInside(names), KindFill(t.kinds[n.CollectionsInside[0]])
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
