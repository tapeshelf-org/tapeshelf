package migration

import (
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/rebuilding"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/jobs"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// TapesPageVM is the page with the new tapes.
type TapesPageVM struct {
	Shell   layout.ShellVM
	Changed templ.Component // the fragment
	Header  ui.HeaderProps
	Trail   []ui.TrailStep
	Form    TapesFormVM
	Footer  FooterVM
}

// TapesFormVM is everything that depends on the choices.
type TapesFormVM struct {
	Problem     string // why nothing can be copied
	Collections []PickVM
	From        []OptionVM
	FromNote    string
	Room        string // if the staging folder is too small
	Summary     string
	Unread      []UnreadVM
	Tapes       []TapeVM
	Empty       BlockVM
	Naming      string
	Example     NamingVM
	Kept        []HiddenVM
}

// NamingVM is the example after Naming, with the name of a merged tape in bold. It is empty when no
// collection has several old tapes.
type NamingVM struct{ Name, After string }

// UnreadVM is a tape that somebody should check first: the job would not ask for it, although files are only
// there, or nobody knows everything that is on it. Check is the button that
// checks it, or See leads to the job that needs it.
type UnreadVM struct {
	Title, Text string
	Check       ui.Action
	See         ui.Link
}

// PickVM is a collection that can be moved. Begun ones cannot be taken out again.
type PickVM struct {
	ui.ChoiceProps
	Hint string
}

// BlockVM stands in for something that is not there.
type BlockVM struct{ Title, Text string }

// TapeVM is a new tape.
type TapeVM struct {
	Name, Code, Generation string
	URL                    string // of the page about its collection
	State                  string // if it is more than a design
	Tone                   ui.Tone
	Used, Replaces         string
	Parts                  []PartVM
	PartsLabel             string // the bar in words
	Notes                  []string
}

// PartVM is what comes from one old tape, or what is new. X and Width are such as "21.47%".
type PartVM struct {
	Kind          PartKind
	X, Width      string
	Label, Titled string // Label is "" if there is no room for it
}

// PartKind is the colour of a part. Two tapes next to each other have different ones.
type PartKind string

const (
	PartOld   PartKind = "old-part"
	PartOther PartKind = "other"
	PartNew   PartKind = "new"
)

// trail returns the steps with the given one as the current one, from 0.
func trail(current int) (steps []ui.TrailStep) {
	for i, name := range copy.MigrationTrail {
		s := ui.TrailStep{Label: strconv.Itoa(i+1) + " · " + name, State: ui.StepTodo}
		switch {
		case i < current:
			s.Label, s.State = "✓ "+name, ui.StepDone
		case i == current:
			s.State = ui.StepCurrent
		}
		steps = append(steps, s)
	}
	return steps
}

func newTapes(d data) TapesPageVM {
	p := d.plan
	to := format.Generation(p.Request.Generation)
	vm := TapesPageVM{
		Header: ui.HeaderProps{Back: ui.Link{Label: copy.MigrationTitle(to), Href: routes.MigrationChosen(address(d.asked))}, Title: copy.MoveTitle(to), Sub: copy.MoveIntro},
		Trail:  trail(1),
		Footer: FooterVM{ID: footerID, Back: ui.Link{Label: copy.MoveBack, Href: routes.MigrationChosen(address(d.asked))}},
	}
	if len(p.Generations) == 0 {
		vm.Header.Back.Label, vm.Header.Title, vm.Header.Sub, vm.Trail = copy.Migration, copy.MigrationNoNewer, copy.MigrationNoNewerNote, nil
		return vm
	}
	f := TapesFormVM{FromNote: copy.MoveFromNote, Kept: kept(d.asked, fieldGeneration, fieldDrives, fieldOld, fieldChoice)}
	if p.Direct {
		f.From = append(f.From, OptionVM{Value: "drives", Label: copy.MoveDirect, Chosen: !p.Request.Staged})
	}
	f.From = append(f.From, OptionVM{Value: staging, Label: copy.MoveStaged, Chosen: p.Request.Staged})
	if p.Request.Staged && p.Staging.Free < p.Staging.Needed {
		f.Room = copy.MoveNoRoom(p.Staging.Dir, format.Bytes(p.Staging.Free), format.Bytes(p.Staging.Needed))
	}

	var old, tapes, blank int
	var size int64
	var left time.Duration
	var next, busy *app.Move
	for i, m := range p.Moves {
		f.Collections = append(f.Collections, newPick(d, m))
		if !m.Chosen {
			continue
		}
		for _, t := range m.New {
			f.Tapes = append(f.Tapes, newTape(d, m, t))
		}
		old, tapes, size = old+len(m.Old), tapes+len(m.New), size+m.Bytes()
		if f.Example.Name == "" && len(m.Old) > 1 {
			f.Example = NamingVM{Name: m.New[0].Name, After: copy.MoveNamingAfter(volume(m.Old[len(m.Old)-1].Volume + 1))}
		}
		if m.Begun() {
			if !m.Checked() && busy == nil {
				busy = &p.Moves[i]
			}
			continue
		}
		blank, left = blank+len(m.New), left+m.Copy
		if next == nil {
			next = &p.Moves[i]
		}
	}
	for _, t := range unlisted(p.Moves) {
		f.Unread = append(f.Unread, UnreadVM{
			Title: copy.UnlistedTitle(t.ID), Text: copy.UnlistedNote(t.ID) + " " + copy.UnlistedCheck,
			Check: ui.Action{Label: copy.TapeCheckAdd, Of: t.ID, URL: routes.TapeCheck(t.ID), Target: "#" + changedID, Size: ui.Size40},
		})
	}
	for _, u := range d.left {
		f.Unread = append(f.Unread, newLeft(u))
	}
	for _, u := range d.unread {
		f.Unread = append(f.Unread, newUnread(u))
	}
	f.Naming = copy.MoveNaming(format.Bytes(p.PerTape))
	oldGeneration := names(p, anyOf)
	movable := slices.ContainsFunc(p.Moves, func(m app.Move) bool { return len(m.Old) > 0 })
	readable := p.Direct || p.Reads()
	switch {
	case !movable:
		f.Empty = BlockVM{copy.MoveNothing, copy.MoveNothingNote}
	case len(f.Tapes) == 0:
		f.Empty = BlockVM{copy.MoveNone, copy.MoveNoneNote}
	default:
		f.Summary = copy.MoveDesign(format.CountOf(old, oldGeneration+" tape", oldGeneration+" tapes"), format.CountOf(tapes, to, to), format.Bytes(size))
	}
	if movable && !readable {
		f.Problem = copy.MoveUnreadable(to, oldGeneration)
	}
	vm.Form = f

	switch {
	case len(f.Tapes) == 0:
		return vm
	case next == nil:
		vm.Footer.Text = copy.MoveAllBegun
	default:
		limit := ""
		if p.Direct && !p.Request.Staged {
			_, slow := p.OldDrive.Generation.Native()
			if _, fast := p.Request.Generation.Native(); slow < fast {
				limit = copy.MoveLimit(format.Generation(p.OldDrive.Generation), format.Rate(slow))
			}
		}
		vm.Footer.Text = copy.MoveNeeds(format.CountOf(blank, "blank "+to+" tape", "blank "+to+" tapes"), format.About(left), limit)
	}
	switch {
	case p.Drive == nil:
		vm.Footer.Text += ". " + copy.MoveNoDrive(to)
	case busy != nil: // one after the other, and they need both drives
		vm.Footer.Next = ui.Link{Label: copy.MoveSee, Href: routes.MigrationVerify(busy.Collection)}
	case next != nil && readable && f.Room == "" && len(next.Unlisted) == 0:
		vm.Footer.Do = ui.Action{
			Label: copy.MoveStart(d.name(next.Collection)), URL: routes.MigrationStart(next.Collection), Target: "#" + changedID,
			Form: tapesFormID, Kind: ui.BtnPrimary, Size: ui.Size40,
		}
	}
	return vm
}

// unlisted returns the tapes that have to be checked before something is copied.
func unlisted(moves []app.Move) (all []library.Tape) {
	for _, m := range moves {
		if m.Chosen && !m.Begun() {
			all = append(all, m.Unlisted...)
		}
	}
	return all
}

func newUnread(u rebuilding.Unread) UnreadVM {
	id, one := u.Tape.ID, u.Files == 1
	vm := UnreadVM{Title: copy.UnreadLeft(format.CountOf(u.Files, "file", "files"), id, u.Without, one), Text: copy.UnreadLeftNote(id, one)}
	if u.Job != 0 {
		vm.Text += " " + copy.RebuildInUse(id, strconv.FormatInt(u.Job, 10))
		vm.See = ui.Link{Label: copy.TapeSeeJob, Href: routes.Jobs()}
		return vm
	}
	vm.Check = ui.Action{Label: copy.TapeCheckAdd, Of: id, URL: routes.TapeCheck(id), Target: "#" + changedID, Size: ui.Size40}
	return vm
}

// newLeft is about a damaged older copy, which the job does not read. A check is all that can change that.
func newLeft(u rebuilding.Unread) UnreadVM {
	id := u.Tape.ID
	vm := UnreadVM{Title: copy.MoveLeaves(id, leftFiles(u)), Text: copy.MoveLeavesNote(id, u.Files > 0, u.Unknown, false)}
	if u.Job != 0 {
		vm.Text += " " + copy.RebuildInUse(id, strconv.FormatInt(u.Job, 10))
		vm.See = ui.Link{Label: copy.TapeSeeJob, Href: routes.Jobs()}
		return vm
	}
	vm.Check = ui.Action{Label: copy.TapeCheckAdd, Of: id, URL: routes.TapeCheck(id), Target: "#" + changedID, Size: ui.Size40}
	return vm
}

// leftFiles is "" if the catalog knows no file that only the tape has.
func leftFiles(u rebuilding.Unread) string { return countFiles(u.Files) }

func newPick(d data, m app.Move) PickVM {
	to := format.Generation(d.plan.Request.Generation)
	vm := PickVM{ChoiceProps: ui.ChoiceProps{Name: fieldMove, Value: m.Collection, Title: d.name(m.Collection), Card: true, Checked: m.Chosen}}
	switch {
	case len(m.Old) == 0:
		vm.Note, vm.Disabled = copy.MoveStraight(to), true
	case d.collections[m.Collection].Kind == collection.Snapshot:
		// The job refuses it, so nobody can tick it.
		var tapes []string
		for _, t := range m.Old {
			tapes = append(tapes, t.ID)
		}
		vm.Note, vm.Hint, vm.Checked, vm.Disabled = copy.MoveChainOn(format.Bytes(m.Bytes()), tapes...), copy.MoveNotSnapshots(to), false, true
	default:
		old := generations(m.Old)
		vm.Note = copy.MoveSummary(format.CountOf(len(m.Old), old+" tape", old+" tapes"), format.CountOf(len(m.New), to, to), format.Bytes(m.Bytes()))
	}
	if m.Begun() {
		vm.Hint, _ = stateOf(m)
		vm.Checked, vm.Disabled = true, true
	}
	return vm
}

func generations(all []library.Tape) string {
	var names []string
	for _, t := range all {
		if name := format.Generation(t.Generation); !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return copy.And(names...)
}

// volumes writes "Vol. 1–3".
func volumes(first, last int) string {
	if first == last {
		return volume(first)
	}
	return volume(first) + "–" + strconv.Itoa(last)
}

func newTape(d data, m app.Move, t app.NewTape) TapeVM {
	c := d.collections[m.Collection]
	vm := TapeVM{
		Name: t.Name, Code: t.Barcode, Generation: format.Generation(d.plan.Request.Generation), URL: routes.MigrationVerify(m.Collection),
		Used: copy.MoveUsed(format.BytesOf(t.Bytes(), t.Capacity), format.Bytes(t.Capacity-t.Bytes())),
	}
	if m.Begun() {
		vm.State, vm.Tone = stateOf(m)
	}
	var ids []string
	first, last, end, added := 0, 0, int64(0), int64(0)
	for i, p := range t.Parts {
		part := PartVM{Kind: PartOld, X: percent(end, t.Capacity), Width: percent(p.Bytes, t.Capacity), Label: copy.MovePart(volume(p.Volume), p.Tape)}
		if i%2 == 1 {
			part.Kind = PartOther
		}
		part.Titled = copy.MovePartOf(part.Label, format.Bytes(p.Bytes))
		if p.Tape == "" {
			part.Kind, part.Label, added = PartNew, copy.MoveNew(format.Bytes(p.Bytes)), p.Bytes
			part.Titled = part.Label
		} else {
			ids, last = append(ids, p.Tape), p.Volume
			if first == 0 {
				first = p.Volume
			}
		}
		if p.Bytes*10 < t.Capacity {
			part.Label = ""
		}
		end += p.Bytes
		if vm.PartsLabel != "" {
			vm.PartsLabel += "; "
		}
		vm.PartsLabel += part.Titled
		vm.Parts = append(vm.Parts, part)
	}
	var old []library.Tape
	for _, one := range m.Old {
		if slices.Contains(ids, one.ID) {
			old = append(old, one)
		}
	}
	replaces := copy.MoveReplaces
	if m.ReplacedAt != nil {
		replaces = copy.MoveReplaced
	}
	vm.Replaces = replaces(copy.And(ids...), generations(old), volumes(first, last))

	isLast := t.Name == m.New[len(m.New)-1].Name
	switch {
	case c.Kind == collection.Snapshot:
		vm.Notes = append(vm.Notes, copy.MoveChain)
	case c.Kind == collection.Photos:
		vm.Notes = append(vm.Notes, copy.MoveFolderOrder)
	case len(old) > 1:
		vm.Notes = append(vm.Notes, copy.MoveItemOrder(volumes(first, last)))
	}
	switch {
	case added > 0 && old[len(old)-1].Full:
		vm.Notes = append(vm.Notes, copy.MoveInstead(format.Bytes(added), volume(last+1)))
	case added > 0:
		vm.Notes = append(vm.Notes, copy.MoveComesAlong(format.Bytes(added)))
	case isLast && m.Added == 0 && c.Kind != collection.Snapshot && c.Statistics.WaitingBytes == 0:
		vm.Notes = append(vm.Notes, copy.MoveUpToDate)
	}
	if isLast && m.Gone > 0 {
		vm.Notes = append(vm.Notes, copy.MoveKeptFiles(format.CountOf(m.Gone, "file", "files"), m.Gone == 1))
	}
	if c.Kind == collection.Archive && len(old) > 1 {
		vm.Notes = append(vm.Notes, copy.MoveDuplicates(c.Name))
	}
	return vm
}

func percent(part, whole int64) string {
	if whole <= 0 {
		return "0%"
	}
	return fmt.Sprintf("%.2f%%", 100*float64(part)/float64(whole))
}

// stateOf says how far a move is that has begun.
func stateOf(m app.Move) (string, ui.Tone) {
	switch {
	case m.ReplacedAt != nil:
		return copy.MovedReplaced, ui.Ok
	case m.Checked():
		return copy.MovedWaitsForOK, ui.Warn
	case m.Job.State == job.Queued || m.Job.State == job.Scheduled:
		return copy.MovedQueued, ui.Muted
	}
	return jobs.StateOf(*m.Job)
}
