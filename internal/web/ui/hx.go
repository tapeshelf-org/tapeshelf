package ui

import (
	"cmp"
	"context"
	"encoding/json"
	"strconv"
	"strings"
)

// The helpers in hx.templ are the only primitives with hx-* attributes. "htmx" in
// AGENTS.md says why each attribute is there.

// Action describes a button that does something on the server. The answer takes
// the place of the fragment Target.
type Action struct {
	Label    string
	Of       string // what it acts on, if there is one such button per entry; only read out
	URL      string // of the action
	Method   string // such as "DELETE"; empty for POST
	Name     string // of a value to send along, as in "to=up"; empty for none
	Value    string
	Key      string // in place of Value in the id, if the value is another one after each press
	Version  int64  // of what the page shows, sent as "version", so that an old page changes nothing; 0 for none
	Target   string // the fragment, such as "#jobs-running-card"
	Confirm  string // a question to answer first; empty for none
	Glyph    string
	Icon     Icon
	Kind     BtnKind
	Size     BtnSize
	Disabled bool
	Busy     bool
	// Repeats is for a button that stays after its action and then does one more step, such as
	// the arrow that moves an entry. Each press counts: it waits for the request before it,
	// because the event stream often shows the step before that one has its answer. Any other
	// button ignores a press until then, and the second one of two fast clicks.
	Repeats bool
	// Form is the id of a form that the button sends, if it is not in one. It is for forms
	// that save every change at once: the button waits for their requests, and then sends
	// the form as it is at that time.
	Form string
	// Asks is for a button that asks what its form would do as it is now, and stores nothing. If the
	// button has been replaced when the answer comes, there are newer numbers, and app.js drops it.
	Asks bool
}

// sync is the attribute hx-sync.
func (a Action) sync() string {
	if a.Form != "" || a.Repeats {
		return queueOf(a.Target)
	}
	return "drop"
}

// queueOf is the attribute hx-sync for everything in a fragment whose requests wait for each
// other, because each one goes on from what the last one has left.
func queueOf(target string) string { return target + ":queue all" }

func (a Action) method() string { return strings.ToLower(cmp.Or(a.Method, "POST")) }

// name is what screen readers call the button, or "" for the text in it.
func (a Action) name() string {
	switch {
	case a.Of != "":
		return a.Label + ", " + a.Of
	case a.Glyph != "":
		return a.Label
	}
	return ""
}

// ID is the id of the button in the page. It tells htmx which button is which when a
// fragment changes. Without it, a button that has the focus could turn into the one that
// takes its place, and the next key press would start the other action.
func (a Action) ID() string {
	id := strings.TrimPrefix(a.Target, "#") + ":" + a.method() + ":" + a.URL
	if key := cmp.Or(a.Key, a.Value); key != "" {
		id += ":" + key
	}
	return id
}

// values is JSON and not the attributes name and value, because htmx ignores
// those on a button inside a form.
func (a Action) values() string {
	values := map[string]string{}
	if a.Name != "" {
		values[a.Name] = a.Value
	}
	if a.Version != 0 {
		values["version"] = strconv.FormatInt(a.Version, 10)
	}
	content, err := json.Marshal(values)
	if err != nil {
		panic(err) // strings can always be encoded
	}
	return string(content)
}

type mayKey struct{}

// WithMay returns a context for rendering that knows which actions the caller may
// use. web.Mux does this for every request.
func WithMay(ctx context.Context, may func(method, url string) bool) context.Context {
	return context.WithValue(ctx, mayKey{}, may)
}

// May reports whether the caller may send this request, by the scope of its route.
// ActionBtn asks by itself. A template asks before it shows anything else that is
// only there to change something, such as a form or a SortableList:
//
//	if ui.May(ctx, "POST", vm.SaveURL) { <form …> }
//
// Without a caller, as in a golden test, everything is allowed.
func May(ctx context.Context, method, url string) bool {
	may, ok := ctx.Value(mayKey{}).(func(method, url string) bool)
	return !ok || may(method, url)
}

// ErrorID is the id of the ActionError that belongs to a fragment.
func ErrorID(fragment string) string { return fragment + "-error" }

// LazyProps describes a fragment that is loaded after the page.
type LazyProps struct {
	ID  string // of the fragment, which takes the place of this section
	URL string
}

// SortableProps describes a list that the user puts into order.
type SortableProps struct {
	Label  string // read out by screen readers
	URL    string // receives the field "item" once per entry, in the new order
	Method string // such as "PUT"; empty for POST
	Target string // the fragment that the answer replaces
}

// InstantProps describes a form without a button to save.
type InstantProps struct {
	ID     string // of the form
	URL    string // receives all fields after each change
	Method string // such as "PUT"; empty for POST
	Target string // the fragment that the answer replaces
}

// DialogProps describes a dialog over the page.
type DialogProps struct {
	ID, Title string
	Close     string // what the button × is called
	Opener    string // the id of what opened it, which gets the focus back if it can
	// PageURL is the address of the page below, if the page came with the dialog. The
	// browser then has the address of the dialog, which must not open it again.
	PageURL string
}

// DialogBtnProps describes a button that opens a dialog.
type DialogBtnProps struct {
	Label, Of string // see Action
	URL       string // answers with the Dialog, or with a page that has it already
	Place     string // the id of a DialogPlace
	Kind      BtnKind
	Size      BtnSize
}

// DialogBtnID is the id of the DialogBtn with an address, for DialogProps.Opener.
func DialogBtnID(url string) string { return "dialog:" + url }

// name is what screen readers call the button, or "" for the text in it.
func (p DialogBtnProps) name() string { return Action{Label: p.Label, Of: p.Of}.name() }

// TreeItemProps describes a folder, or anything else that can contain more of its kind.
type TreeItemProps struct {
	ID       string // of the element
	Value    string // what the field gets if it is chosen, with "/" between the names
	Label    string
	Note     string // a word about it
	NoteFill Fill   // a dot before Note; empty for none
	Aside    string // at the end of the line, such as a size
	// URL answers with the TreeItem in it, when somebody opens it. If it is open already,
	// they are its children. It is empty if there are none.
	URL     string
	Loading string // stands there until the answer comes
	Open    bool
	// Apart says that it does not come with a chosen entry around it.
	Apart bool
	// Why says why nobody can choose it. It is empty for every other one.
	Why string
	// First gets the focus when somebody comes to the tree with the key Tab. Exactly one
	// item has it.
	First bool
}

// TreeAllProps describes the line that chooses everything in a list, also what is not
// loaded yet.
type TreeAllProps struct {
	ID, Label string
	In        string // the Value of the entry around the list, sent as "all"
	Names     string // the part of the names that the list is limited to, sent as "names"
}

// TreeMoreProps describes the last line of a long list of TreeItem.
type TreeMoreProps struct {
	ID, Label string
	URL       string // answers with the next items, which take its place
}
