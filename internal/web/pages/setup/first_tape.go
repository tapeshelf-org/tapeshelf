package setup

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strconv"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/format"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
)

// FirstTapeApp is what the step First tape needs. app.App does not have it yet.
type FirstTapeApp interface {
	FirstTape(ctx context.Context) (app.FirstTape, error)
}

// The fragments of the step First tape. The names are also the ids of their elements.
const (
	firstTapeID  = "setup-first-tape"
	firstLabelID = "setup-first-label"
	firstStartID = "setup-first-start"
)

// FirstTapeHandler has the last step.
type FirstTapeHandler struct {
	render render.Renderer
	live   *sse.Live
	app    FirstTapeApp
}

// NewFirstTape registers the fragments of the step First tape. They change when somebody
// inserts a tape.
func NewFirstTape(rd render.Renderer, live *sse.Live, a FirstTapeApp) *FirstTapeHandler {
	h := &FirstTapeHandler{render: rd, live: live, app: a}
	add := func(id string, show func(FirstTapeVM) templ.Component) {
		live.Add(id, access.Read, func(ctx context.Context) (templ.Component, error) {
			first, err := h.app.FirstTape(ctx)
			if err != nil {
				return nil, err
			}
			return show(newFirstTape(first)), nil
		}, events.DriveUpdated{}, events.CollectionUpdated{})
	}
	add(firstTapeID, FirstTape)
	add(firstLabelID, FirstLabel)
	add(firstStartID, FirstStart)
	return h
}

func (h *FirstTapeHandler) Page(w http.ResponseWriter, r *http.Request) {
	p := h.live.Page(r)
	vm := FirstTapePageVM{Tape: p.Fragment(firstTapeID), Label: p.Fragment(firstLabelID), Start: p.Fragment(firstStartID)}
	vm.Shell = p.Setup(copy.SetupFirstTape, layout.StepFirstTape)
	h.render.OK(w, r, FirstTapePage(vm))
}

// FirstTapePageVM has the fragments, which load themselves.
type FirstTapePageVM struct {
	Shell              layout.SetupVM
	Tape, Label, Start templ.Component
}

// FirstTapeVM is what is in the drive, and what happens to it.
type FirstTapeVM struct {
	Box   ui.BoxKind
	State string // of the drive, in a pill
	Tone  ui.Tone
	Facts string // next to the pill
	How   string // what the user has to do; empty for nothing
	Link  ui.Link
	// Ready means that a blank tape is in the drive and something is planned for it.
	Ready bool
	Next  *NextTapeVM // nil if nothing is planned
	Empty EmptyVM     // in its place
}

// NextTapeVM is the tape that will be made.
type NextTapeVM struct {
	Becomes, Tape, Name string
	Takes               string
	Steps               []ui.StepProps
	Details             []string // of Steps
	Label               string   // barcode and kind
}

// EmptyVM says why there is nothing to write.
type EmptyVM struct {
	Text string
	Link ui.Link
}

func newFirstTape(f app.FirstTape) FirstTapeVM {
	var vm FirstTapeVM
	d, found := writer(f.Drives)
	if !found {
		vm.Box, vm.State, vm.Tone, vm.How = ui.BoxWarn, copy.FirstTapeNoDrive, ui.Warn, copy.FirstTapeNoDriveHow
		vm.Link = ui.Link{Label: copy.FirstTapeSeeDrive, Href: routes.Setup()}
	} else {
		look(&vm, d)
		if len(f.Drives) > 1 {
			vm.Facts = joined(vm.Facts, copy.FirstTapeInDrive(modelOf(d)))
		}
	}
	if f.Next == nil {
		vm.Box, vm.Ready = ui.BoxPanel, false
		vm.Empty = EmptyVM{Text: copy.FirstTapeNoneYet, Link: ui.Link{Label: copy.PlanPick, Href: routes.SetupData()}}
		if f.Later > 0 {
			vm.Empty = EmptyVM{Text: copy.FirstTapeAllLater, Link: ui.Link{Label: copy.FirstTapeChangePlan, Href: routes.SetupPlan()}}
		}
		return vm
	}
	vm.Next = newNextTape(*f.Next, vm.Ready)
	return vm
}

func joined(a, b string) string {
	if a == "" {
		return b
	}
	return a + " · " + b
}

// writer returns the drive that the page is about: the one with a blank tape, or else the
// one that needs the least to get there.
func writer(list []drives.Drive) (drives.Drive, bool) {
	if len(list) == 0 {
		return drives.Drive{}, false
	}
	far := func(d drives.Drive) int {
		switch at := inspect(d); {
		case at == slotGone:
			return 4
		case d.Job != 0:
			return 3
		case at == slotBlank:
			return 0
		case at == slotEmpty || at == slotMoving:
			return 2 // a tape that cannot be used is worth telling first
		}
		return 1
	}
	return slices.MinFunc(list, func(a, b drives.Drive) int { return cmp.Compare(far(a), far(b)) }), true
}

// look describes the tape in a drive. Nothing here offers to erase one: that is only
// possible when a job asks for a blank tape.
func look(vm *FirstTapeVM, d drives.Drive) {
	mine := format.Generation(d.Generation)
	vm.Box, vm.Tone, vm.How = ui.BoxWarn, ui.Warn, copy.FirstTapeUsedHow
	at := inspect(d)
	if d.Job != 0 && at != slotGone {
		vm.Box, vm.State, vm.Tone, vm.How = ui.BoxInfo, copy.FirstTapeMoving, ui.Info, copy.FirstTapeUsedByJob(strconv.FormatInt(d.Job, 10))
		return
	}
	if l := d.Loaded; l != nil && l.Cartridge.Generation != 0 {
		vm.Facts = format.Generation(l.Cartridge.Generation)
	}
	switch at {
	case slotGone:
		vm.Box, vm.State, vm.Tone, vm.How = ui.BoxBad, copy.FirstTapeDriveGone, ui.Bad, copy.FirstTapeDriveFind
	case slotMoving:
		vm.Box, vm.State, vm.Tone, vm.How = ui.BoxInfo, copy.FirstTapeMoving, ui.Info, copy.FirstTapeMovingHow
	case slotEmpty:
		vm.Box, vm.State, vm.Tone, vm.How = ui.BoxPanel, copy.FirstTapeNone, ui.Muted, copy.FirstTapeInsertBlank(mine)
	case slotBlank:
		vm.Box, vm.State, vm.Tone, vm.How, vm.Ready = ui.BoxOk, copy.FirstTapeFound, ui.Ok, "", true
		vm.Facts = joined(vm.Facts, copy.FirstTapeFoundFacts)
	case slotProtected:
		vm.State, vm.How = copy.FirstTapeProtected, copy.FirstTapeProtectedBy
	case slotUnreadable:
		vm.State, vm.How = copy.FirstTapeUnreadable, copy.FirstTapeUnreadHow
	case slotGeneration:
		vm.State = copy.FirstTapeWrongKind
		vm.How = copy.FirstTapeWrongKindIs(format.Generation(d.Loaded.Cartridge.Generation), mine) + " " + copy.FirstTapeInsertBlank(mine)
	default: // slotUsed
		vm.State = copy.FirstTapeUsed
		what := copy.FirstTapeUsedOther
		switch {
		case d.Loaded.Tape != "":
			what = copy.FirstTapeUsedLibrary(d.Loaded.Tape)
		case d.Loaded.Cartridge.Volume.Name != "":
			what = copy.FirstTapeUsedVolume(d.Loaded.Cartridge.Volume.Name)
		}
		vm.How = what + " " + copy.FirstTapeUsedHow
	}
}

func newNextTape(n app.NextTape, ready bool) *NextTapeVM {
	vm := &NextTapeVM{
		Becomes: copy.FirstTapeWill, Tape: n.Tape, Name: n.Name, Takes: copy.FirstTapeTakes(format.About(n.Time())),
		Label: n.Barcode + " · " + string(n.Collection.Kind),
	}
	if ready {
		vm.Becomes = copy.FirstTapeBecomes
	}
	var paths []string
	for _, f := range n.Collection.Folders {
		paths = append(paths, f.Path)
	}
	write := copy.FirstTapeWrite
	if n.Collection.Kind == collection.Snapshot {
		write = copy.FirstTapeWriteFull
	}
	from := copy.FirstTapeFrom(format.Bytes(n.Bytes), copy.FirstTapeFolders(paths, format.Count(len(paths))))
	if n.Total > n.Bytes {
		from += ". " + copy.FirstTapeRest(format.Bytes(n.Total))
	}
	for i, s := range []struct{ title, aside, detail string }{
		{copy.FirstTapeFormat, format.Duration(n.Format), copy.FirstTapeFormatAs(n.Name)},
		{write, format.About(n.Write), from},
		{copy.FirstTapeRead, format.About(n.Read), copy.FirstTapeReadHow},
		{copy.FirstTapeFinish, format.Duration(n.Finish), copy.FirstTapeFinishWhat},
	} {
		vm.Steps = append(vm.Steps, ui.StepProps{Title: s.title, Number: format.Count(i + 1), Aside: s.aside})
		vm.Details = append(vm.Details, s.detail)
	}
	return vm
}
