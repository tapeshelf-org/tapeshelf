package ui

import (
	"cmp"
	"encoding/json"
	"strings"
)

// The helpers in hx.templ are the only primitives with hx-* attributes. "htmx" in
// AGENTS.md says why each attribute is there.

// Action describes a button that does something on the server. The answer takes
// the place of the fragment Target.
type Action struct {
	Label    string
	URL      string // of the action
	Method   string // such as "DELETE"; empty for POST
	Name     string // of a value to send along, as in "to=up"; empty for none
	Value    string
	Target   string // the fragment, such as "#jobs-running-card"
	Confirm  string // a question to answer first; empty for none
	Glyph    string
	Icon     Icon
	Kind     BtnKind
	Size     BtnSize
	Disabled bool
	Busy     bool
}

func (a Action) method() string { return strings.ToLower(cmp.Or(a.Method, "POST")) }

// id tells htmx which button is which when a fragment changes. Without it, a
// button that has the focus could turn into the one that takes its place, and the
// next key press would start the other action.
func (a Action) id() string {
	id := strings.TrimPrefix(a.Target, "#") + ":" + a.method() + ":" + a.URL
	if a.Value != "" {
		id += ":" + a.Value
	}
	return id
}

// values is JSON and not the attributes name and value, because htmx ignores
// those on a button inside a form.
func (a Action) values() string {
	content, err := json.Marshal(map[string]string{a.Name: a.Value})
	if err != nil {
		panic(err) // strings can always be encoded
	}
	return string(content)
}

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
