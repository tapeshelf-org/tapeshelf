package ui

// The helpers below are the only primitives with hx-* attributes. The attributes
// are written for htmx 4 but have not run yet, because htmx is not part of the
// pages so far.

// Action describes a button that does something on the server. The answer takes
// the place of the fragment Target.
type Action struct {
	Label    string
	Post     string // the URL of the action
	Target   string // the fragment, such as "#jobs-running-card"
	Confirm  string // a question to answer first; empty for none
	Glyph    string
	Icon     Icon
	Kind     BtnKind
	Size     BtnSize
	Disabled bool
	Busy     bool
}

// LazyProps describes a fragment that is loaded after the page.
type LazyProps struct {
	ID  string // of the fragment, which takes the place of this section
	URL string
}

// SortableProps describes a list that the user puts into order.
type SortableProps struct {
	Label  string // read out by screen readers
	Post   string // receives the field "item" once per entry, in the new order
	Target string // the fragment that the answer replaces
}
