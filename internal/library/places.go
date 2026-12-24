package library

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/slug"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// Place is where tapes are kept. It has no address, only a name that the household
// understands.
type Place struct {
	ID   string // a slug, such as "family-house". It never changes
	Name string
	// HasDrive is true for exactly one place: where the drives are, and so where new
	// tapes begin. A fresh install has only this one.
	HasDrive   bool
	DistanceKm *int // nil if the user has not said it
	// Tapes is how many are there now. One that is on the way, lost or destroyed is
	// not.
	Tapes   int
	Version int64
}

// PlaceChanges are what the user can change in a place. A nil field stays as it is.
type PlaceChanges struct {
	Name *string
	// Distance replaces DistanceKm if it is set; nil then removes it.
	Distance **int
	// HasDrive can only be true: the drives are there now, and nowhere else.
	HasDrive *bool
}

// home returns the place with the drive.
func (t *Tx) home() string {
	for _, p := range t.places {
		if p.HasDrive == 1 {
			return p.Slug
		}
	}
	return ""
}

// at returns where a tape is, or will be when a job makes it.
func (t *Tx) at(row *gen.Tape) string {
	if row.VolumeUuid == nil {
		return t.home()
	}
	return row.Place
}

func (t *Tx) place(slug string) (*gen.Place, error) {
	for i := range t.places {
		if t.places[i].Slug == slug {
			return &t.places[i], nil
		}
	}
	return nil, fault.New(fault.NotFound, "There is no place %s.", slug)
}

func notAPlace(field, id string) error {
	return fault.Invalid(field, fmt.Sprintf("must be the id of a place, and there is none with the id %q.", id))
}

// placeName returns the name of a place for a sentence. One that was deleted has only
// its id.
func (t *Tx) placeName(slug string) string {
	if p, err := t.place(slug); err == nil {
		return p.Name
	}
	return slug
}

func (t *Tx) viewPlace(p gen.Place) Place {
	result := Place{ID: p.Slug, Name: p.Name, HasDrive: p.HasDrive == 1, Version: p.Version}
	if p.DistanceKm != nil {
		result.DistanceKm = new(int(*p.DistanceKm))
	}
	for _, row := range t.tapes {
		if row.VolumeUuid != nil && row.Place == p.Slug && t.travelling(row) == nil && !gone(row) {
			result.Tapes++
		}
	}
	return result
}

// gone says whether nobody can take the tape anywhere.
func gone(row *gen.Tape) bool {
	c := Condition(row.Condition)
	return c == Lost || c == Destroyed
}

// Places returns all places. The oldest comes first.
func (t *Tx) Places() []Place {
	var all []Place
	for _, p := range t.places {
		all = append(all, t.viewPlace(p))
	}
	return all
}

const (
	maxPlaceName = 60
	maxDistance  = 20_000 // half around the earth
)

// setPlaceFields puts changes into a row and checks them.
func (t *Tx) setPlaceFields(row *gen.Place, set PlaceChanges) error {
	if set.Name != nil {
		name := strings.TrimSpace(*set.Name)
		if name == "" || len(name) > maxPlaceName || !utf8.ValidString(name) ||
			strings.ContainsFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }) {
			return fault.Invalid("name", "must be one line with 1 to 60 bytes. A letter such as ę has 2.")
		}
		if slices.ContainsFunc(t.places, func(p gen.Place) bool { return p.ID != row.ID && strings.EqualFold(p.Name, name) }) {
			return fault.Invalid("name", "is already the name of another place.")
		}
		row.Name = name
	}
	if set.Distance != nil {
		row.DistanceKm = nil
		if km := *set.Distance; km != nil {
			if *km < 0 || *km > maxDistance {
				return fault.Invalid("distance_km", fmt.Sprintf("must be from 0 to %d, or null.", maxDistance))
			}
			row.DistanceKm = new(int64(*km))
		}
	}
	return nil
}

// AddPlace adds a place without a drive.
func (t *Tx) AddPlace(set PlaceChanges) (Place, error) {
	if set.Name == nil {
		return Place{}, fault.Invalid("name", "is required.")
	}
	var row gen.Place
	if err := t.setPlaceFields(&row, set); err != nil {
		return Place{}, err
	}
	id := slug.Make(row.Name, "place", func(id string) bool { _, err := t.place(id); return err == nil })
	row, err := t.q.AddPlace(t.ctx, gen.AddPlaceParams{Slug: id, Name: row.Name, DistanceKm: row.DistanceKm})
	if err != nil {
		return Place{}, err
	}
	t.places, t.changedPlaces = append(t.places, row), true
	return t.viewPlace(row), nil
}

// EditPlace changes a place. Its id stays, so nothing that refers to it changes.
func (t *Tx) EditPlace(id string, version int64, set PlaceChanges) (Place, error) {
	row, err := t.place(id)
	if err != nil {
		return Place{}, err
	}
	if err := fault.CheckVersion(row.Version, version); err != nil {
		return Place{}, err
	}
	after := *row
	if err := t.setPlaceFields(&after, set); err != nil {
		return Place{}, err
	}
	if set.HasDrive != nil {
		if !*set.HasDrive && row.HasDrive == 1 {
			return Place{}, fault.Invalid("has_drive", "cannot be taken away. Set it for the place where the drive is now.")
		}
		if *set.HasDrive && row.HasDrive == 0 {
			old, err := t.place(t.home())
			if err != nil {
				return Place{}, err
			}
			old.HasDrive = 0
			if err := t.savePlace(old); err != nil {
				return Place{}, err
			}
			after.HasDrive = 1
		}
	}
	if samePlace(*row, after) {
		return t.viewPlace(*row), nil
	}
	*row = after
	if err := t.savePlace(row); err != nil {
		return Place{}, err
	}
	return t.viewPlace(*row), nil
}

func samePlace(a, b gen.Place) bool {
	sameDistance := a.DistanceKm == b.DistanceKm || a.DistanceKm != nil && b.DistanceKm != nil && *a.DistanceKm == *b.DistanceKm
	return a.Name == b.Name && a.HasDrive == b.HasDrive && sameDistance
}

func (t *Tx) savePlace(row *gen.Place) error {
	t.changedPlaces = true
	row.Version++
	return t.q.SetPlace(t.ctx, gen.SetPlaceParams{
		Name: row.Name, DistanceKm: row.DistanceKm, HasDrive: row.HasDrive, Version: row.Version, ID: row.ID,
	})
}

// DeletePlace removes a place where nothing is and where nothing is going to. The
// history of the trips keeps its id. A trip that was only planned to or from it is
// given up.
func (t *Tx) DeletePlace(id string) error {
	found, err := t.place(id)
	if err != nil {
		return err
	}
	row := *found
	if row.HasDrive == 1 {
		return fault.New(fault.Conflict, "%s cannot be deleted, because the drive is there.", row.Name)
	}
	var there []string
	for _, tape := range t.tapes {
		if tape.VolumeUuid != nil && tape.Place == id && Condition(tape.Condition) != Destroyed {
			there = append(there, number(tape))
		}
	}
	if len(there) > 0 {
		refused := fault.New(fault.Conflict, "%s cannot be deleted, because the catalog has tapes there: %s.", row.Name, few(there))
		refused.Details = map[string]any{"tapes": there}
		return refused
	}
	for _, c := range t.collections {
		if slices.Contains(t.copyPlaces[c.ID], id) {
			return fault.New(fault.Conflict, "%s cannot be deleted, because copies of %s belong there. Choose another place for them first.", row.Name, c.LabelName)
		}
	}
	for _, trip := range t.trips {
		for _, one := range trip.tapes {
			// A lost one too: if it is found, it is still on the way there.
			if trip.PackedAt != nil && trip.ToPlace == id && one.ArrivedAt == nil && Condition(one.row.Condition) != Destroyed {
				return fault.New(fault.Conflict, "%s cannot be deleted, because %s was sent there and has not arrived.", row.Name, number(one.row))
			}
		}
	}
	if trip := t.planned(); trip != nil && (trip.FromPlace == id || trip.ToPlace == id) {
		if err := t.deleteTrip(trip); err != nil {
			return err
		}
	}
	// Nobody will ever look for these.
	for _, tape := range t.tapes {
		if tape.VolumeUuid != nil && tape.Place == id {
			tape.Place = ""
			t.changed(tape)
		}
	}
	if err := t.q.ForgetPlaceOfDestroyedTapes(t.ctx, id); err != nil {
		return err
	}
	t.changedPlaces = true
	t.places = slices.DeleteFunc(t.places, func(p gen.Place) bool { return p.Slug == id })
	return t.q.DeletePlace(t.ctx, row.ID)
}

// few returns the first names of a list for a sentence.
func few(names []string) string {
	const most = 5
	if len(names) > most {
		return fmt.Sprintf("%s and %d more", strings.Join(names[:most], ", "), len(names)-most)
	}
	return strings.Join(names, ", ")
}

func number(row *gen.Tape) string { return id(row.Prefix, row.Number, row.Digits) }

// Home returns the id of the place with the drives.
func Home(ctx context.Context, q *gen.Queries) (string, error) {
	places, err := q.ListPlaces(ctx)
	return (&Tx{places: places}).home(), err
}

// CopyPlaces returns where copy 2 and 3 of each collection belong, by the number of
// the collection in the catalog. An empty entry is a copy without such a place, and
// missing ones at the end have none either.
func CopyPlaces(ctx context.Context, q *gen.Queries) (map[int64][]string, error) {
	rows, err := q.ListCopyPlaces(ctx)
	all := map[int64][]string{}
	for _, r := range rows {
		for len(all[r.CollectionID]) < int(r.Copy-1) {
			all[r.CollectionID] = append(all[r.CollectionID], "")
		}
		all[r.CollectionID][r.Copy-2] = r.Place
	}
	return all, err
}

// SetCopyPlaces replaces the places of the copies of a collection, and returns them in
// the form of CopyPlaces. It is for the package collection, which checks everything
// else about a collection.
func SetCopyPlaces(ctx context.Context, q *gen.Queries, collection int64, places []string) ([]string, error) {
	if len(places) > 2 {
		return nil, fault.Invalid("copy_places", "must have at most 2 places, for copy 2 and copy 3.")
	}
	known, err := q.ListPlaces(ctx)
	if err != nil {
		return nil, err
	}
	places = slices.Clone(places)
	for len(places) > 0 && places[len(places)-1] == "" {
		places = places[:len(places)-1]
	}
	if err := q.DeleteCopyPlaces(ctx, collection); err != nil {
		return nil, err
	}
	for i, place := range places {
		if place == "" {
			continue
		}
		if !slices.ContainsFunc(known, func(p gen.Place) bool { return p.Slug == place }) {
			return nil, notAPlace("copy_places", place)
		}
		if err := q.SetCopyPlace(ctx, gen.SetCopyPlaceParams{CollectionID: collection, Copy: int64(i + 2), Place: place}); err != nil {
			return nil, err
		}
	}
	return places, nil
}

// facts are what only trips and the exposure need to know. prepare loads them.
type facts struct {
	loaded     bool
	unverified map[int64]bool     // the tapes with something that was not read back
	inUse      map[string]job.Use // the unfinished job that needs a tape, by its number
	chains     map[int64][]chained
	heldCopies map[[2]int64]bool // the copies of snapshots that nobody makes by himself
}

func (t *Tx) prepare() error {
	if t.facts.loaded {
		return nil
	}
	ids, err := t.q.ListUnverifiedTapes(t.ctx)
	if err != nil {
		return err
	}
	t.facts.unverified = map[int64]bool{}
	for _, id := range ids {
		t.facts.unverified[id] = true
	}
	if t.facts.inUse, err = job.TapesInUse(t.ctx, t.q); err == nil {
		err = t.loadChains()
	}
	t.facts.loaded = err == nil
	return err
}

// complete says whether a tape has everything that it was made for, and all of it was
// read back. Only such a tape protects something. Call prepare first.
func (t *Tx) complete(row *gen.Tape) bool {
	if row.VolumeUuid == nil || Condition(row.Condition) != OK || row.Replaces != nil || row.WrittenAt == nil || t.facts.unverified[row.ID] {
		return false
	}
	if row.Copy > 1 && t.isChain(t.volume(row.VolumeID)) {
		return t.hasSnapshot(row) || t.isNeeded(row) // a tape that ended early can have only a part of one
	}
	// A copy of a full tape is full too. While somebody writes it, or if its job was
	// cancelled, it has only a part.
	first := t.current(*row.VolumeID, 1)
	return row.Copy == 1 || row.FullAt != nil || first != nil && first.FullAt == nil
}

// inDrive says whether a tape is in a drive, as far as anybody knows.
func (t *Tx) inDrive(row *gen.Tape) bool {
	return row.VolumeUuid != nil && t.drives != nil && slices.Contains(t.drives(), *row.VolumeUuid)
}

// Reason says why a tape belongs somewhere.
type Reason string

const (
	// ForCopy means that the collection keeps this copy there.
	ForCopy Reason = "copy"
	// ForCheck means that the tape has to be read back in the drive.
	ForCheck Reason = "check"
	// ForJob means that a job needs the tape in the drive.
	ForJob Reason = "job"
	// ForMore means that something is missing on the tape or was not read back, or that
	// the next files of its volume go there.
	ForMore Reason = "more"
)

// belongs returns where a tape should be on a day, and why. The place is empty if
// nobody has an opinion: then the tape is right where it is. That is so for a full
// first copy, for a copy without a place in the settings, and for a tape that does not
// count. Call prepare first.
func (t *Tx) belongs(row *gen.Tape, day time.Time) (string, Reason) {
	if gone(row) {
		return "", ""
	}
	// A damaged tape too, if a job still wants to read it.
	if t.facts.inUse[number(row)].Job != 0 {
		return t.home(), ForJob
	}
	if row.VolumeUuid == nil || Condition(row.Condition) != OK {
		return "", ""
	}
	// A tape of copy 2 or 3 with snapshots goes on its way after each of them, or it would be next
	// to the first chain for years.
	chain := row.Copy > 1 && t.isChain(t.volume(row.VolumeID))
	switch {
	case !t.complete(row), chain && t.awaits(row), !chain && row.FullAt == nil && row.Place == t.home():
		return t.home(), ForMore
	case t.nextCheck(row).Before(day.Add(t.checkAhead())):
		return t.home(), ForCheck
	}
	if place := t.keptAt(row); place != "" {
		return place, ForCopy
	}
	return "", ""
}

// keptAt returns the place for a copy, or "": the one that somebody has chosen for it, if it is
// still there, or the one in the settings.
func (t *Tx) keptAt(row *gen.Tape) string {
	if _, err := t.place(row.KeptAt); row.KeptAt != "" && err == nil {
		return row.KeptAt
	}
	return t.placeOfCopy(t.volume(row.VolumeID).CollectionID, row.Copy)
}

// placeOfCopy returns the place in the settings of a collection for a copy, or "".
func (t *Tx) placeOfCopy(collection, copy int64) string {
	places := t.copyPlaces[collection]
	if n := int(copy) - 2; n >= 0 && n < len(places) {
		return places[n]
	}
	return ""
}

// checkAhead is how long before its check a tape comes back, so that it can come with
// a trip that somebody makes anyway. It is shorter if tapes are checked often, because
// they would otherwise never leave.
func (t *Tx) checkAhead() time.Duration {
	const day = 24 * time.Hour
	return min(30*day, time.Duration(t.settings.Checks.EveryMonths.Value)*30*day/4)
}

// mayLeave returns a fault if nobody should take a tape away from a place now. Call
// prepare first.
func (t *Tx) mayLeave(row *gen.Tape, from string) error {
	refuse := func(format string, args ...any) error {
		return fault.New(fault.Conflict, number(row)+" "+format, args...)
	}
	switch trip := t.travelling(row); {
	case row.VolumeUuid == nil:
		return refuse("has not been written yet.")
	case gone(row):
		return refuse("is %s.", row.Condition)
	case trip != nil:
		return refuse("is already on the way to %s.", t.placeName(trip.ToPlace))
	case row.Place != from:
		return refuse("is at %s and not at %s.", t.placeName(row.Place), t.placeName(from))
	case from != t.home():
		return nil // whatever it needs, it gets it where the drive is
	case t.inDrive(row):
		return refuse("is in the drive. Eject it first.")
	case t.facts.inUse[number(row)].Job != 0:
		return refuse("is needed by job #%d.", t.facts.inUse[number(row)].Job)
	case Condition(row.Condition) == OK && !t.complete(row):
		return refuse("is not complete: something on it is missing or was not read back. It has to stay with the drive.")
	}
	return nil
}

// moveTo puts a tape to a place, because somebody has said that it is there. This is the
// only function that changes the place of a tape. The trip on which it is learns it:
// the tape has arrived if this is where the trip goes, and otherwise it is not on the
// trip any more.
func (t *Tx) moveTo(row *gen.Tape, place string) error {
	if _, err := t.place(place); err != nil {
		return notAPlace("place", place)
	}
	if gone(row) {
		if Condition(row.Condition) == Lost {
			return fault.New(fault.Conflict, "%s is marked as lost. Mark it as found first.", number(row))
		}
		return fault.New(fault.Conflict, "%s is destroyed, so it cannot be anywhere.", number(row))
	}
	if place != t.home() && t.inDrive(row) {
		return fault.New(fault.Conflict, "%s is in the drive, which is at %s. Eject it first.", number(row), t.placeName(t.home()))
	}
	for _, trip := range slices.Clone(t.trips) {
		i := trip.index(row)
		if i < 0 || trip.tapes[i].ArrivedAt != nil {
			continue
		}
		var err error
		switch {
		case trip.PackedAt != nil && trip.ToPlace == place:
			trip.tapes[i].ArrivedAt = new(t.now.Unix())
			err = t.saveTrip(trip)
		case trip.PackedAt != nil || trip.FromPlace != place:
			trip.tapes = slices.Delete(trip.tapes, i, i+1)
			if err = t.saveTrip(trip); err == nil && trip.PackedAt != nil && len(trip.tapes) == 0 {
				err = t.deleteTrip(trip)
			}
		}
		if err != nil {
			return err
		}
	}
	if row.Place != place {
		row.Place = place
		row.Version++
	}
	row.PlacedAt = new(t.now.Unix())
	if err := t.q.SetTapePlaced(t.ctx, gen.SetTapePlacedParams{PlacedAt: row.PlacedAt, ID: row.ID}); err != nil {
		return err
	}
	return t.save(row)
}

// Arrive records that somebody has a tape in the hand at a place. An empty place is
// where its trip goes, or else where the tape belongs, or else where it is already: then
// nothing changes except that the place is confirmed.
func (t *Tx) Arrive(id, place string) (Tape, error) {
	row, err := t.tape(id)
	if err != nil {
		return Tape{}, err
	}
	if err := t.prepare(); err != nil {
		return Tape{}, err
	}
	if place == "" {
		place, _ = t.belongs(row, t.now)
		if trip := t.travelling(row); trip != nil {
			place = trip.ToPlace
		}
		if place == "" {
			place = row.Place
		}
	}
	if err := t.moveTo(row, place); err != nil {
		return Tape{}, err
	}
	return t.view(row), nil
}
