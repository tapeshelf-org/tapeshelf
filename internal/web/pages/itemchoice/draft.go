package itemchoice

import (
	"cmp"
	"encoding/json"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
)

// change is an entry of a choice that is not saved yet.
type change struct {
	// Item is the number of an item, whose path is Path then. Without it, the entry is for
	// everything in the folder Path, or with Names for the items there whose own name
	// contains it.
	Item  int64  `json:"item,omitempty"`
	Path  string `json:"path"`
	Names string `json:"q,omitempty"`
	To    string `json:"choice"` // collection.ItemsNow or collection.ItemsLater
}

// draft is a choice that is not saved yet: changes that apply one after the other, as the
// application takes them. The page has it in a hidden field, and sends it with every
// request. So "this folder except two items" is three entries, however many items there
// are, and nothing has to be kept here.
type draft []change

// maxChanges is what the application takes at once.
const maxChanges = 1000

// add puts a change at the end. What came before for the same items does not matter any
// more, so it goes.
func (d draft) add(c change) draft {
	d = slices.DeleteFunc(slices.Clone(d), c.covers)
	return append(d, c)
}

// covers says whether a change is for everything that another one is for.
func (c change) covers(other change) bool {
	if c.Item != 0 {
		return c.Item == other.Item
	}
	if !within(other.Path, c.Path) {
		return false
	}
	name := other.Names
	if other.Item != 0 {
		name = path.Base(other.Path)
	}
	return strings.Contains(strings.ToLower(name), strings.ToLower(c.Names))
}

// touches says whether a change is for an item.
func (c change) touches(item int64, at string) bool {
	return c.covers(change{Item: item, Path: at})
}

// without removes the entries for items that are not there any more.
func (d draft) without(items []int64) draft {
	return slices.DeleteFunc(slices.Clone(d), func(c change) bool { return c.Item != 0 && slices.Contains(items, c.Item) })
}

// in keeps the changes for what is in one of the folders.
func (d draft) in(folders []collection.Folder) draft {
	return slices.DeleteFunc(slices.Clone(d), func(c change) bool {
		return !slices.ContainsFunc(folders, func(f collection.Folder) bool { return within(c.Path, f.Path) })
	})
}

func within(at, folder string) bool { return at == folder || strings.HasPrefix(at, folder+"/") }

func (d draft) choices() []collection.ItemChoice {
	var all []collection.ItemChoice
	for _, c := range d {
		one := collection.ItemChoice{To: c.To}
		if c.Item != 0 {
			one.Item = &c.Item
		} else {
			one.Path, one.Names = &c.Path, c.Names
		}
		all = append(all, one)
	}
	return all
}

func (d draft) encode() string {
	if len(d) == 0 {
		return ""
	}
	content, err := json.Marshal(d)
	if err != nil {
		panic(err) // it has only numbers and strings
	}
	return string(content)
}

// readDraft reads what encode has written. Something else is no draft: the page never
// sends it.
func readDraft(content string) (d draft) {
	if json.Unmarshal([]byte(content), &d) != nil {
		return nil
	}
	return d
}

// A box sends its key while it is ticked. Beside every box that the server has ticked, the
// key is in a hidden field, too. The difference is what somebody has changed, whether it was
// one box or a range, and also if a request in between has failed.
const (
	fieldTick = "tick"
	fieldWas  = "was"
)

// The keys of boxes: a folder on the left, a folder in the list, and an item.
func treeKey(folder string) string { return "tree:" + folder }
func listKey(folder string) string { return "list:" + folder }
func itemKey(id int64, at string) string {
	return "item:" + strconv.FormatInt(id, 10) + ":" + at
}

func readKey(key string) (c change, ok bool) {
	kind, rest, _ := strings.Cut(key, ":")
	switch kind {
	case "tree", "list":
		return change{Path: rest}, rest != ""
	case "item":
		number, at, _ := strings.Cut(rest, ":")
		id, err := strconv.ParseInt(number, 10, 64)
		return change{Item: id, Path: at}, err == nil && id > 0 && at != ""
	}
	return c, false
}

// ticked returns what somebody has changed since the form was made. A box of a folder comes
// before those of items.
func ticked(v url.Values) []change {
	var all []change
	add := func(keys, but []string, to string) {
		for _, key := range keys {
			if c, ok := readKey(key); ok && !slices.Contains(but, key) {
				c.To = to
				all = append(all, c)
			}
		}
	}
	add(v[fieldTick], v[fieldWas], collection.ItemsNow)
	add(v[fieldWas], v[fieldTick], collection.ItemsLater)
	slices.SortStableFunc(all, func(a, b change) int { return cmp.Compare(min(a.Item, 1), min(b.Item, 1)) })
	return all
}
