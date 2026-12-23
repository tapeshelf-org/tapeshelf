package trips

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/restoring"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/collections"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/jobs"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// PageVM has the fragments, which load themselves.
type PageVM struct {
	Shell                           layout.ShellVM
	Next, Exposure, Places, History templ.Component
}

// NextVM has the trips that are not over.
type NextVM struct {
	OnTheWay []PackedVM
	Planned  PlannedVM
}

// PlannedVM is the trip that nobody has packed yet.
type PlannedVM struct {
	Note     string
	OnePlace bool // so there is no way to go, and the rest is empty
	Route    string
	Day      string // for somebody who may only look
	From, To EndVM
	Date     DateVM
	List     ListVM
	Missing  []MissingVM

	Back       []BackVM
	BackNote   string
	Turn       ui.Action
	Pack       ui.Action
	PackNote   string // why nothing can be packed; empty if something can
	ArriveHint ui.Action
}

// FormVM is what every form of a trip needs. Each saves something else of the same trip.
type FormVM struct{ ID, URL, Version string }

// EndVM is where the trip begins or ends.
type EndVM struct {
	FormVM
	Name, Label string
	Choices     []ChoiceVM
}

type ChoiceVM struct {
	Value, Label string
	Selected     bool
}

type DateVM struct {
	FormVM
	Value, Min string // such as "2026-12-24"
	Hint       string
}

// ListVM is the list of tapes with a tick for each. Add is the form for another one.
type ListVM struct {
	FormVM
	Tapes []TapeVM
	Add   FormVM
}

// TapeVM is a tape that is on the trip or should be.
type TapeVM struct {
	ID, Number string
	Field      string // "tapes" for one that can be packed, or "later"
	Name, Note string
	Details    string // a URL; empty for none
	On         bool
}

// MissingVM is a copy that belongs to the other place and that nobody makes.
type MissingVM struct{ Name, Note, URL string }

type BackVM struct{ Number, Name string }

// PackedVM is a trip whose tapes have left.
type PackedVM struct {
	ID, Title, Note string
	Tapes           []ArrivalVM
	All             ui.Action // empty if only one tape is missing
	List            ListVM
}

// ArrivalVM is a tape on the way, with the button that says that it is there.
type ArrivalVM struct {
	ID, Number, Name string
	Arrived          string // when; empty if somebody still waits for it
	Here             ui.Action
}

// ExposureVM is what one fire would take.
type ExposureVM struct {
	Box                 ui.BoxKind
	Title, Size, Text   string
	ByPlace             []FactVM // only for several places
	After, Next, NextTo string
	KeepTwo             collections.KeepTwoVM // if no copy is missing
}

type FactVM struct{ Label, Text string }

// PlacesVM has the places with a form for each.
type PlacesVM struct{ Places []PlaceVM }

type PlaceVM struct {
	FormVM
	RowID, Name, Facts string
	Fill               ui.Fill
	Km                 string
	MoveDrive, Delete  ui.Action // empty for the place with the drive
}

// HistoryVM has the trips that are over.
type HistoryVM struct{ Rows []HistoryRowVM }

type HistoryRowVM struct{ ID, Date, Route, Tapes string }

func (k known) place(id string) string { return placeName(k.places, id) }

// placeName returns the id for a place that was deleted since.
func placeName(places []library.Place, id string) string {
	for _, p := range places {
		if p.ID == id {
			return p.Name
		}
	}
	return id
}

// name describes a tape by what is on it.
func (k known) name(tape string) string {
	t := k.tapes[tape]
	if t.Copy > 1 {
		return copy.TripCopy(t.Name, format.Count(t.Copy))
	}
	return t.Name
}

// missing is a copy that its collection wants, and that no job makes.
type missing struct {
	original library.Tape
	copy     int
	place    string // where it belongs; "" if the user has not said it
	only     bool   // the copies that exist are all in one place
}

func missingCopies(all []collection.Collection, tapes map[string]library.Tape) []missing {
	var found []missing
	for _, c := range all {
		for _, v := range c.Volumes {
			if v.State != library.VolumeClosed || v.Chains {
				continue // it still grows, nothing of it exists, or no tape of it is copied
			}
			var original library.Tape
			places := map[string]bool{}
			for _, one := range v.Copies {
				if one.State == library.CopyWritten {
					original = cmp.Or(original, tapes[one.Tape])
					places[one.Place] = true
				}
			}
			for _, one := range v.Copies {
				if one.State != library.CopyPlanned && one.State != library.CopyLost || one.Number < 2 || original.ID == "" {
					continue
				}
				m := missing{original: original, copy: one.Number, only: len(places) == 1}
				if i := one.Number - 2; i < len(c.CopyPlaces) {
					m.place = c.CopyPlaces[i]
				}
				found = append(found, m)
			}
		}
	}
	return found
}

func newNext(next library.Trip, all []library.Trip, k known) NextVM {
	vm := NextVM{Planned: newPlanned(next, k)}
	for _, trip := range all {
		if trip.State == library.TripPacked {
			vm.OnTheWay = append(vm.OnTheWay, newPacked(trip, k))
		}
	}
	return vm
}

// form returns a form for a trip. name is the part of its id that no other one has.
func form(trip library.Trip, name string) FormVM {
	return FormVM{
		ID: nextID + "-" + name + "-" + strconv.FormatInt(trip.ID, 10), URL: routes.Trip(trip.ID), Version: strconv.FormatInt(trip.Version, 10),
	}
}

func newPlanned(trip library.Trip, k known) PlannedVM {
	if len(k.places) < 2 {
		return PlannedVM{OnePlace: true}
	}
	vm := PlannedVM{
		Route: copy.TripRoute(k.place(trip.From), k.place(trip.To)),
		From:  EndVM{FormVM: form(trip, "from"), Name: "from", Label: copy.TripFrom, Choices: choices(k.places, trip.From)},
		To:    EndVM{FormVM: form(trip, "to"), Name: "to", Label: copy.TripTo, Choices: choices(k.places, trip.To)},
		Date:  DateVM{FormVM: form(trip, "date"), Min: k.now.Format(time.DateOnly)},
		List:  ListVM{FormVM: form(trip, "tapes"), Add: form(trip, "add")},
	}
	if trip.Proposed {
		vm.Note = copy.TripProposed
	}
	if !trip.Date.IsZero() {
		vm.Date.Value, vm.Day = trip.Date.Format(time.DateOnly), format.Date(trip.Date, k.now)
		if vm.Date.Value < vm.Date.Min {
			vm.Date.Hint = copy.TripDayOver
		}
	}

	ready := false
	for _, one := range trip.Tapes {
		t := newTape(trip, one.Tape, k)
		t.On = true
		if one.Ready {
			ready, t.Field, t.Note, t.Details = true, "tapes", "", ""
		}
		vm.List.Tapes = append(vm.List.Tapes, t)
	}
	for _, number := range trip.Suggested {
		t := newTape(trip, number, k)
		if t.Note == copy.TripNotComplete { // nothing is known that keeps it here
			t.Field, t.Note = "tapes", copy.TripBelongs
		}
		vm.List.Tapes = append(vm.List.Tapes, t)
	}
	slices.SortFunc(vm.List.Tapes, func(a, b TapeVM) int { return cmp.Compare(a.Number, b.Number) })
	for _, m := range k.missing {
		if m.place == trip.To && m.original.Place == trip.From {
			vm.Missing = append(vm.Missing, MissingVM{copy.TripCopy(m.original.Name, format.Count(m.copy)), k.whyMissing(m, trip), routes.TapeCopy(m.original.ID)})
		}
	}

	target := "#" + nextID
	for _, number := range trip.BringBack {
		vm.Back = append(vm.Back, BackVM{number, k.name(number)})
	}
	if len(vm.Back) > 0 {
		vm.BackNote = copy.TripBackWhy(k.place(trip.To), k.place(trip.From))
		vm.Turn = ui.Action{
			Label: copy.TripTurn(k.place(trip.To), k.place(trip.From)), URL: routes.Trip(trip.ID), Method: "PATCH",
			Name: "from", Value: trip.To, Target: target, Form: vm.From.ID,
		}
	} else {
		vm.BackNote = nextCheck(trip, k)
	}

	vm.Pack = ui.Action{Label: copy.TripPack, URL: routes.TripPack(trip.ID), Target: target, Kind: ui.BtnPrimary, Size: ui.Size48, Disabled: !ready, Form: vm.List.ID}
	// It shows what comes after packing.
	vm.ArriveHint = ui.Action{Label: copy.TripArrive, URL: routes.TripArrive(trip.ID), Target: target, Size: ui.Size48, Disabled: true}
	if !ready && len(vm.List.Tapes)+len(vm.Missing) > 0 {
		vm.PackNote = copy.TripNotReady
	}
	return vm
}

func choices(places []library.Place, selected string) []ChoiceVM {
	var all []ChoiceVM
	for _, p := range places {
		all = append(all, ChoiceVM{p.ID, p.Name, p.ID == selected})
	}
	return all
}

// newTape describes a tape that cannot be packed yet, and says why.
func newTape(trip library.Trip, number string, k known) TapeVM {
	t := TapeVM{
		ID: nextID + "-" + strconv.FormatInt(trip.ID, 10) + "-" + number, Number: number, Field: "later",
		Name: k.name(number), Note: copy.TripNotComplete,
	}
	for _, d := range k.drives {
		if d.Loaded != nil && d.Loaded.Tape == number {
			t.Note = copy.TripInDrive
			return t
		}
	}
	for _, j := range k.jobs {
		if !slices.Contains(j.Tapes, number) || j.Kind == restoring.Name && !slices.Contains(j.TapesLeft(), number) {
			continue
		}
		id := format.Count(j.ID)
		t.Details = routes.Jobs()
		switch {
		case !k.tapes[number].FormattedAt.IsZero():
			t.Note = copy.TripJobNeeds(id)
		case j.Position > 0:
			t.Note = copy.TripJobQueued(id, format.Ordinal(j.Position)) + k.readyNote(number, trip)
		default:
			t.Note = copy.TripJobMakes(id) + k.readyNote(number, trip)
		}
		if j.Tapes[0] != number && k.tapes[number].Copy > 1 {
			t.Details = routes.TapeCopy(j.Tapes[0]) // the page about the job that copies it
		}
		return t
	}
	return t
}

// day is the beginning of the day of a moment.
func (k known) day(t time.Time) time.Time {
	y, m, d := t.In(k.now.Location()).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, k.now.Location())
}

// readyNote says on which day a job is done with a tape, or nothing if nobody can say.
func (k known) readyNote(number string, trip library.Trip) string {
	in, known := k.ready[number]
	if !known {
		return ""
	}
	ready := k.day(k.now.Add(in))
	return copy.TripJobReady(format.Date(ready, k.now), !trip.Date.IsZero() && ready.After(trip.Date))
}

// whyMissing says why no job makes a copy, and if only a blank tape is missing, by when to buy
// one so that the copy can still come along.
func (k known) whyMissing(m missing, trip library.Trip) string {
	i := slices.IndexFunc(k.due, func(c app.CopyDue) bool { return c.From.ID == m.original.ID && c.Copy == m.copy })
	if i < 0 {
		return copy.TripNotMade
	}
	if k.due[i].Reason != collection.NotBlank {
		return copy.TripNotMadeWhy(jobs.WhyNoCopy(k.due[i]).Note)
	}
	if by := k.buyBy(k.due[i].Takes, trip); !by.IsZero() {
		return copy.TripNotMadeBuyBy(format.Date(by, k.now))
	}
	return copy.TripNotMadeBuy
}

// buyBy returns the last day to buy a tape for a copy that is made after everything in the
// queue, and that should be ready before the trip. It is zero if it is too late, or if nobody
// knows how long one of the jobs takes.
func (k known) buyBy(takes time.Duration, trip library.Trip) time.Time {
	if takes == 0 || trip.Date.IsZero() {
		return time.Time{}
	}
	var queue time.Duration
	for _, j := range k.jobs {
		if j.State == job.Scheduled {
			continue // it can wait for a copy
		}
		for _, number := range j.Tapes {
			in, known := k.ready[number]
			if !known {
				return time.Time{}
			}
			queue = max(queue, in)
		}
	}
	begin := trip.Date.Add(-takes)
	by := k.day(begin).AddDate(0, 0, -1) // on the next day, the job begins
	if k.now.Add(queue).After(begin) || by.Before(k.day(k.now)) {
		return time.Time{}
	}
	return by
}

// oneCopy returns the collection with the most data on tape of those that could keep a second
// copy and do not. Without a second place, that would not help.
func oneCopy(k known) (best collection.Collection, ok bool) {
	if !slices.ContainsFunc(k.places, func(p library.Place) bool { return !p.HasDrive }) {
		return best, false
	}
	var most int64
	for _, c := range k.collections {
		var bytes int64
		for _, t := range k.tapes {
			if t.Collection == c.ID && t.Condition == library.OK {
				bytes += t.Usage.Used()
			}
		}
		if bytes > most && collections.CanKeepTwo(c) {
			best, most, ok = c, bytes, true
		}
	}
	return best, ok
}

// namedTapes is how many tapes a sentence names.
const namedTapes = 3

// sentence joins the numbers of tapes, or counts them if there are many.
func sentence(numbers []string) string {
	if n := len(numbers); n > namedTapes {
		return format.CountOf(n, "tape", "tapes")
	} else if n > 1 {
		return strings.Join(numbers[:n-1], ", ") + copy.TripRiskAnd + numbers[n-1]
	}
	return strings.Join(numbers, "")
}

// nextCheck says when the first tape has to come back to the drive, if nothing has to now.
func nextCheck(trip library.Trip, k known) string {
	withDrive := func(p library.Place) bool { return p.ID == trip.From && p.HasDrive }
	if !slices.ContainsFunc(k.places, withDrive) {
		return copy.TripBackNone
	}
	var first time.Time
	var due []string
	for number, t := range k.tapes {
		if t.Place != trip.To || t.Trip != 0 || t.NextCheckAt == nil {
			continue
		}
		day := k.day(*t.NextCheckAt)
		if first.IsZero() || day.Before(first) {
			first, due = day, nil
		}
		if day.Equal(first) {
			due = append(due, number)
		}
	}
	if len(due) == 0 {
		return copy.TripBackNone
	}
	slices.Sort(due)
	return copy.TripBackLater(sentence(due), len(due) > 1, format.Date(first, k.now))
}

func newPacked(trip library.Trip, k known) PackedVM {
	id := strconv.FormatInt(trip.ID, 10)
	to, target := k.place(trip.To), "#"+nextID
	vm := PackedVM{
		ID: nextID + "-packed-" + id, Title: copy.TripOnTheWay(to), Note: copy.TripPacked(k.place(trip.From), format.Date(trip.Date, k.now)),
		List: ListVM{FormVM: form(trip, "tapes"), Add: form(trip, "add")},
	}
	var waiting []string
	for _, one := range trip.Tapes {
		a := ArrivalVM{ID: nextID + "-" + id + "-arrival-" + one.Tape, Number: one.Tape, Name: k.name(one.Tape)}
		if one.ArrivedAt != nil {
			a.Arrived = copy.TripArrivedAt(format.DateTime(*one.ArrivedAt, k.now))
		} else {
			waiting = append(waiting, one.Tape)
			a.Here = ui.Action{
				Label: copy.TripHere, Of: one.Tape, URL: routes.TripArrive(trip.ID), Name: "tapes", Value: one.Tape, Target: target, Kind: ui.BtnSolid, Size: ui.Size48,
			}
			vm.List.Tapes = append(vm.List.Tapes, TapeVM{
				ID: nextID + "-" + id + "-" + one.Tape, Number: one.Tape, Field: "tapes", Name: k.name(one.Tape), On: true,
			})
		}
		vm.Tapes = append(vm.Tapes, a)
	}
	if len(waiting) > 1 {
		vm.All = ui.Action{
			Label: copy.TripAllHere, URL: routes.TripArrive(trip.ID), Target: target, Kind: ui.BtnPrimary, Size: ui.Size48,
			Confirm: copy.TripAllHereAsk(sentence(waiting), to),
		}
	}
	return vm
}

func newExposure(e library.Exposure, next library.Trip, all []library.Trip, k known) ExposureVM {
	switch {
	case e.Of.Bytes == 0:
		return ExposureVM{Box: ui.BoxRaised, Title: copy.TripRiskEmpty, Text: copy.TripRiskLater}
	case e.Volumes == 0:
		return ExposureVM{Box: ui.BoxOk, Title: copy.TripRiskNone, Text: copy.TripRiskNoneFor}
	}
	volumes := format.CountOf(e.Volumes, "volume", "volumes")
	vm := ExposureVM{Box: ui.BoxWarn, Size: format.Bytes(e.Bytes)}
	if len(e.Places) == 1 {
		place := k.place(e.Places[0].Place)
		vm.Title, vm.Text = copy.TripRiskAt(place), copy.TripRisk(volumes, e.Volumes == 1, e.Partly > 0, place)
	} else {
		vm.Title, vm.Text = copy.TripRiskPlaces, copy.TripRiskBy(volumes, e.Volumes == 1, e.Partly > 0)
		for _, p := range e.Places {
			vm.ByPlace = append(vm.ByPlace, FactVM{k.place(p.Place), format.Bytes(p.Bytes)})
		}
	}
	if e.AfterNextTrip != e.Amount {
		left := copy.TripRiskAll
		if e.AfterNextTrip.Volumes > 0 {
			left = format.Bytes(e.AfterNextTrip.Bytes)
		}
		var tapes []string
		for _, one := range next.Tapes {
			tapes = append(tapes, one.Tape)
		}
		when := copy.TripRiskArrived
		if !slices.ContainsFunc(all, func(t library.Trip) bool { return t.State == library.TripPacked }) && len(tapes) > 0 {
			when = copy.TripRiskGoes(sentence(tapes), len(tapes) > 1, k.place(next.To))
		}
		vm.After = left + " · " + when
	}
	var best missing
	for _, m := range k.missing {
		if m.only && m.place != m.original.Place && m.original.Usage.Used() > best.original.Usage.Used() {
			best = m
		}
	}
	if best.original.ID != "" {
		vm.Next = copy.TripRiskCopy(best.original.Name, format.Count(best.copy), format.Bytes(best.original.Usage.Used()))
		vm.NextTo = routes.TapeCopy(best.original.ID)
	}
	return vm
}

func newPlaces(places []library.Place) PlacesVM {
	var vm PlacesVM
	for _, p := range places {
		version := strconv.FormatInt(p.Version, 10)
		one := PlaceVM{
			// With the version, so that nothing replaces what somebody types, except
			// when the place itself has changed.
			FormVM: FormVM{ID: placesID + "-edit-" + p.ID + "-" + version, URL: routes.Place(p.ID), Version: version},
			RowID:  placesID + "-" + p.ID, Name: p.Name, Facts: format.CountOf(p.Tapes, "tape", "tapes"), Fill: ui.FillGreen,
		}
		if p.DistanceKm != nil {
			one.Km = strconv.Itoa(*p.DistanceKm)
		}
		if p.HasDrive {
			one.Fill, one.Facts = ui.FillBlue, one.Facts+" · "+copy.PlaceDrive
		} else {
			if one.Km != "" {
				one.Facts += " · " + copy.PlaceKm(format.Count(*p.DistanceKm))
			}
			one.Delete = ui.Action{
				Label: copy.PlaceDelete, Of: p.Name, URL: routes.Place(p.ID), Method: "DELETE", Target: "#" + placesID, Confirm: copy.PlaceDeleteAsk(p.Name), Size: ui.Size44,
			}
			one.MoveDrive = ui.Action{
				Label: copy.PlaceMoveDrive, Of: p.Name, URL: routes.Place(p.ID), Method: "PATCH", Name: "has_drive", Value: "true",
				Target: "#" + placesID, Confirm: copy.PlaceMoveDriveAsk(p.Name), Size: ui.Size44,
			}
		}
		vm.Places = append(vm.Places, one)
	}
	return vm
}

func newHistory(all []library.Trip, places []library.Place, now time.Time) HistoryVM {
	var vm HistoryVM
	for _, trip := range all {
		if trip.State != library.TripArrived {
			continue
		}
		var tapes []string
		for _, one := range trip.Tapes {
			tapes = append(tapes, one.Tape)
		}
		vm.Rows = append(vm.Rows, HistoryRowVM{
			historyID + "-" + strconv.FormatInt(trip.ID, 10), format.Date(trip.Date, now),
			copy.TripRoute(placeName(places, trip.From), placeName(places, trip.To)), strings.Join(tapes, ", "),
		})
	}
	return vm
}
