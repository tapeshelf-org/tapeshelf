// Package ui holds the primitives that every screen is composed from. The page
// /dev/ui shows each of them in every variant, and "Primitives" in AGENTS.md
// lists them.
//
// A primitive takes plain values and knows nothing about tapes or jobs: the
// function that builds a view model decides that a full volume gets a green
// pill. It has one block in app.css, named like the primitive.
//
// Only hx.templ may have hx-* attributes.
package ui

import (
	"slices"
	"strconv"
	"strings"

	"github.com/a-h/templ"
)

// Tone is the meaning of a pill or of a text next to it. The zero value is Muted.
type Tone string

const (
	Muted  Tone = "muted"
	Ok     Tone = "ok"
	Warn   Tone = "warn"
	Bad    Tone = "bad"
	Info   Tone = "info"
	Violet Tone = "violet"
)

// Fill is the solid colour of a bar, a dot or a stripe. The zero value is
// FillAccent.
type Fill string

const (
	FillAccent Fill = "accent" // in progress
	FillGrey   Fill = "grey"   // complete, nothing to do
	FillGreen  Fill = "green"
	FillBlue   Fill = "blue"
	FillViolet Fill = "violet"
	FillRed    Fill = "red"
	FillDim    Fill = "dim" // in a Meter: the part that has gone on
)

// MeterProps describes a bar with its name and its numbers, and with several parts or a mark if it has
// them. Nothing in it is said only by a colour or a place: Amount and the text of the mark have it all.
type MeterProps struct {
	Name, Amount string
	Parts        []MeterPart // from the left
	Mark         *MeterMark  // nil for none
	// Unknown means that nobody can say how much there is in all. Something moves instead of Parts, but
	// not for those who ask for less motion.
	Unknown bool
}

// MeterPart is in percent of the whole bar.
type MeterPart struct {
	Pct  int
	Fill Fill
}

// MeterMark is a place on the bar at which something happens, in percent, and what that is.
type MeterMark struct {
	Pct  int
	Text string
}

// meterX is a place on the bar.
func meterX(pct int) string { return strconv.Itoa(min(max(pct, 0), 100)) + "%" }

// partsBefore is where the part i begins.
func (p MeterProps) partsBefore(i int) (pct int) {
	for _, part := range p.Parts[:i] {
		pct += part.Pct
	}
	return pct
}

// value is what screen readers say.
func (p MeterProps) value() string {
	if p.Mark == nil {
		return p.Amount
	}
	return p.Amount + ", " + p.Mark.Text
}

// anchor keeps the text of the mark on the bar, also on a phone.
func (m MeterMark) anchor() string {
	switch {
	case m.Pct < 35:
		return "start"
	case m.Pct > 65:
		return "end"
	}
	return "middle"
}

func (m MeterMark) label() string {
	if m.anchor() == "end" {
		return m.Text + " ▲"
	}
	return "▲ " + m.Text
}

// Link is a text and where it leads.
type Link struct{ Label, Href string }

// BtnKind is the look of a button. The zero value is BtnOutline.
type BtnKind string

const (
	BtnOutline BtnKind = "outline"
	BtnPrimary BtnKind = "primary" // the one thing to do next, at most once in a box
	BtnSolid   BtnKind = "solid"   // stands out, but is not the next thing to do
	BtnDashed  BtnKind = "dashed"  // adds an entry to a list, such as "+ Add folder"
	BtnBare    BtnKind = "bare"    // a glyph without a frame, inside a Chip; has one size
)

// BtnSize is the height of a button in pixels. The zero value is Size36.
type BtnSize int

const (
	Size32 BtnSize = 32 // inside a row of controls
	Size36 BtnSize = 36 // in a box or a list
	Size40 BtnSize = 40 // next to an input
	Size44 BtnSize = 44 // next to a page title
	Size48 BtnSize = 48 // Back and Next in a wizard
)

// BtnProps describes a button that leads to another page (Href) or submits the
// form around it (Submit). For a button that does something on the server, use
// ActionBtn.
type BtnProps struct {
	Label       string
	Glyph       string // such as "↑", shown in place of Label, which is still read out
	Icon        Icon   // before Label
	Href        string
	Kind        BtnKind
	Size        BtnSize
	Submit      bool
	Name, Value string // sent with the form, if it has several of these buttons; may be empty
	Disabled    bool
	Busy        bool // works on the last request, and cannot be pressed
}

// Icon is a small drawing before a text.
type Icon string

const (
	IconFolder  Icon = "folder"
	IconRefresh Icon = "refresh"
)

// HeaderProps describes the top of a page.
type HeaderProps struct {
	Back    Link // above the title; empty for a page of the sidebar
	Title   string
	Pill    string // next to the title, such as the kind of a collection; empty for none
	Tone    Tone   // of Pill
	Sub     string
	SubLink Link // at the end of Sub
}

// Tab is one page of a group. Tabs shows them all.
type Tab struct {
	Link
	Current bool
}

// BoxKind is the surface of a box. The zero value is BoxPanel. A box inside
// another box has less padding.
type BoxKind string

const (
	BoxPanel  BoxKind = "panel"  // the main column
	BoxRaised BoxKind = "raised" // the side column
	BoxStrong BoxKind = "strong" // the box of the side column that the user works with
	BoxInset  BoxKind = "inset"  // details inside another box
	BoxDashed BoxKind = "dashed" // advice that can be ignored
	BoxOk     BoxKind = "ok"     // something is done
	BoxWarn   BoxKind = "warn"   // the user has to do something
	BoxBad    BoxKind = "bad"    // something went wrong
	BoxInfo   BoxKind = "info"   // something is going on
)

// BoxProps describes a box.
type BoxProps struct {
	Kind   BoxKind
	Flush  bool // no padding, for Rows and Table; put the rest in a BoxPart
	Stripe Fill // a stripe along the left edge; empty for none
}

// SelectionProps describes a SelectionBox.
type SelectionProps struct {
	ID         string // may be empty
	Label      string
	Some       bool // something is selected
	Script     bool // a script draws what is in it, so htmx leaves it alone
	Attributes templ.Attributes
}

// Ratio is how Two divides the width. The zero value is Ratio31.
type Ratio string

const (
	Ratio31    Ratio = "31"    // 3 to 1
	Ratio32    Ratio = "32"    // 3 to 2
	RatioSide  Ratio = "side"  // the second column stays at 280 px
	RatioEqual Ratio = "equal" // 1 to 1
)

// TileProps describes one number of a summary.
type TileProps struct {
	Label, Value, Note string
	Warn               bool
}

// VolumeState is how far a volume is. The zero value is VolumeWritten.
type VolumeState string

const (
	VolumeWritten VolumeState = "written"
	VolumeCurrent VolumeState = "current" // in use now
	VolumePlanned VolumeState = "planned" // does not exist yet: only Title and Note
)

// VolumeProps describes one chip in a row of them.
type VolumeProps struct {
	Title, Code  string
	State        VolumeState
	Large        bool
	Pct          int    // from 0 to 100
	BarLabel     string // what Pct means, read out by screen readers
	Fill         Fill
	Note         string
	NoteStrong   string // after Note
	Badge        string
	BadgeMeaning string // in words, if Badge is an abbreviation
	BadgeURL     string // where somebody can do something about it, or ""
	BadgeTone    Tone
}

// StepState is how far a step is. The zero value is StepPlain.
type StepState string

const (
	StepPlain   StepState = "plain" // the list describes what would happen
	StepTodo    StepState = "todo"
	StepCurrent StepState = "current"
	StepDone    StepState = "done"
	StepWarned  StepState = "warned" // done, but not as it should be
)

// StepProps describes a step of StepList. Its children are what the step says.
type StepProps struct {
	Title  string
	Number string // in a circle; empty for a tick or a ring
	State  StepState
	Aside  string // at the end of the line, such as a duration
}

// TrailStep is one step of StepTrail. Label includes the number or the tick.
type TrailStep struct {
	Label string
	State StepState
}

// TableProps describes the frame of a table.
type TableProps struct {
	Label   string // read out by screen readers
	Compact bool
}

// ChoiceProps describes a checkbox or a radio button with its text.
type ChoiceProps struct {
	Radio       bool
	Name, Value string
	Title, Note string
	Card        bool // a frame around it, for choices that need an explanation
	Checked     bool
	Disabled    bool
}

// modifier returns the CSS class for a variant of a primitive. The zero value has
// the look of the class without a modifier.
func modifier[T ~string](name string, variant, zero T) string {
	if variant == "" || variant == zero {
		return ""
	}
	return name + "--" + string(variant)
}

// when returns the CSS class if the condition is true.
func when(condition bool, class string) string {
	if condition {
		return class
	}
	return ""
}

// classes joins CSS classes and leaves out empty ones.
func classes(names ...string) string {
	return strings.Join(slices.DeleteFunc(names, func(n string) bool { return n == "" }), " ")
}

func btnClass(kind BtnKind, size BtnSize, glyph string) string {
	return classes("btn",
		modifier("btn", kind, BtnOutline),
		when(size != 0 && size != Size36, "btn--"+strconv.Itoa(int(size))),
		when(glyph != "", "btn--glyph"))
}

// pathAbove is a path up to its last slash, and pathName the name after it.
func pathAbove(path string) string { return path[:strings.LastIndexByte(path, '/')+1] }
func pathName(path string) string  { return path[strings.LastIndexByte(path, '/')+1:] }
