package library_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

func TestPlaces(t *testing.T) {
	t.Parallel()
	s := newShelf(t)
	all, err := s.Places(t.Context())
	if err != nil || len(all) != 1 || all[0] != (library.Place{ID: "home", Name: "Home", HasDrive: true, Version: 1}) {
		t.Fatalf("a new instance has the places %+v, %v", all, err)
	}
	add := func(name string) (library.Place, error) {
		return s.AddPlace(t.Context(), library.PlaceChanges{Name: &name})
	}
	one, err := add(" Dom babci ")
	if err != nil || one.ID != "dom-babci" || one.Name != "Dom babci" || one.HasDrive || one.DistanceKm != nil {
		t.Errorf("added %+v, %v", one, err)
	}
	if other, err := add("Dom, Babci"); err != nil || other.ID != "dom-babci-2" {
		t.Errorf("added %+v, %v", other, err)
	}
	if odd, err := add("東京"); err != nil || odd.ID != "place" {
		t.Errorf("added %+v, %v", odd, err)
	}
	for _, wrong := range []string{"", " ", "dom BABCI", "a\nb", "\xff", strings.Repeat("a", 61)} {
		_, err := add(wrong)
		wantFault(t, err, fault.BadRequest, "name")
	}
	_, err = s.AddPlace(t.Context(), library.PlaceChanges{})
	wantFault(t, err, fault.BadRequest, "name is required")

	edit := func(version int64, set library.PlaceChanges) library.Place {
		t.Helper()
		p, err := s.EditPlace(t.Context(), "dom-babci", version, set)
		s.must(err)
		return p
	}
	p := edit(1, library.PlaceChanges{Name: new("Grandma"), Distance: new(new(0))})
	if p.ID != "dom-babci" || p.Name != "Grandma" || p.DistanceKm == nil || *p.DistanceKm != 0 || p.Version != 2 {
		t.Errorf("changed to %+v", p)
	}
	if p := edit(2, library.PlaceChanges{Name: new("Grandma"), Distance: new(new(0)), HasDrive: new(false)}); p.Version != 2 {
		t.Errorf("the same again makes version %d", p.Version)
	}
	if p := edit(2, library.PlaceChanges{Distance: new((*int)(nil))}); p.DistanceKm != nil || p.Version != 3 {
		t.Errorf("without a distance it is %+v", p)
	}
	for _, wrong := range []library.PlaceChanges{{Distance: new(new(-1))}, {Distance: new(new(20_001))}, {Name: new("Home")}} {
		_, err := s.EditPlace(t.Context(), "dom-babci", 3, wrong)
		wantFault(t, err, fault.BadRequest, "")
	}
	_, err = s.EditPlace(t.Context(), "dom-babci", 2, library.PlaceChanges{})
	wantFault(t, err, fault.Conflict, "changed in the meantime")
	_, err = s.EditPlace(t.Context(), "nowhere", 1, library.PlaceChanges{})
	wantFault(t, err, fault.NotFound, "nowhere")
}

func TestTheDriveMoves(t *testing.T) {
	t.Parallel()
	s := newShelfWithPlaces(t)
	s.want("a tape", s.tape(s.write(ps5(0, 1))).Place, "home")
	s.published()
	_, err := s.EditPlace(t.Context(), "home", 1, library.PlaceChanges{HasDrive: new(false)})
	wantFault(t, err, fault.BadRequest, "has_drive cannot be taken away")
	_, err = s.EditPlace(t.Context(), "office", 1, library.PlaceChanges{HasDrive: new(true)})
	s.must(err)
	s.want("events", s.published(), "places")
	all, err := s.Places(t.Context())
	s.must(err)
	var with []string
	for _, p := range all {
		if p.HasDrive {
			with = append(with, p.ID)
		}
	}
	s.want("the drive", strings.Join(with, " "), "office")
	s.want("a new tape", s.tape(s.write(ps5(0, 1))).Place, "office")
	s.at("T001 home, T002 office")
}

func TestDeletePlace(t *testing.T) {
	t.Parallel()
	s := newShelfWithPlaces(t)
	s.pairs(2)
	refused := func(id, message string) {
		t.Helper()
		wantFault(t, s.DeletePlace(t.Context(), id), fault.Conflict, message)
	}
	refused("home", "the drive is there")
	refused("office", "copies of PS5 belong there")
	wantFault(t, s.DeletePlace(t.Context(), "nowhere"), fault.NotFound, "nowhere")
	s.copiesBelong()

	p := s.next("1 proposed home>family-house")
	s.edit(p, library.TripChanges{To: new("office"), Tapes: &[]string{"T102"}})
	s.published()
	s.must(s.DeletePlace(t.Context(), "office"))
	s.want("events", s.published(), "trip 1 places")
	s.places("home=4 family-house=0")
	s.next("1 proposed home>family-house") // nobody can go there any more

	s.pack(1, "T101", "T102")
	refused("family-house", "T101 was sent there")
	s.do(func(tx *library.Tx) error { return tx.Lose("T101") })
	s.do(func(tx *library.Tx) error { _, err := tx.Arrive("T102", "home"); return err })
	refused("family-house", "T101 was sent there")
	s.do(func(tx *library.Tx) error { return tx.Find("T101") })
	s.must(s.arrived(1))
	refused("family-house", "the catalog has tapes there: T101")
	s.do(func(tx *library.Tx) error { return tx.Lose("T101") })
	refused("family-house", "the catalog has tapes there: T101")
	s.do(func(tx *library.Tx) error { return tx.Destroy("T101") })
	s.must(s.DeletePlace(t.Context(), "family-house"))
	s.want("the place of the destroyed tape", s.tape("T101").Place, "")
	all, err := s.Trips(t.Context())
	if err != nil || len(all) != 1 || all[0].To != "family-house" {
		t.Errorf("the history is %+v, %v", all, err)
	}
	s.places("home=3")
	s.next("2 proposed home>") // there is only one place now
	_, err = s.Pack(t.Context(), 2, 0, nil)
	wantFault(t, err, fault.Conflict, "no tape")
}

func TestSetCopyPlaces(t *testing.T) {
	t.Parallel()
	s := newShelfWithPlaces(t)
	for _, c := range []struct {
		set  []string
		want string
		err  string
	}{
		{[]string{"office"}, "[office]", ""},
		{[]string{"", "office"}, "[ office]", ""},
		{[]string{"office", "office"}, "[office office]", ""},
		{[]string{"office", ""}, "[office]", ""},
		{[]string{"", ""}, "[]", ""},
		{[]string{"nowhere"}, "", `"nowhere"`},
		{[]string{"office", "office", "office"}, "", "at most 2"},
	} {
		err := s.store.WriteTx(t.Context(), func(q *gen.Queries) error {
			got, err := library.SetCopyPlaces(t.Context(), q, s.ps5, c.set)
			if err != nil {
				return err
			}
			stored, err := library.CopyPlaces(t.Context(), q)
			if a, b := fmt.Sprint(got), fmt.Sprint(stored[s.ps5]); a != c.want || b != c.want {
				t.Errorf("%q becomes %s and is stored as %s, want %s", c.set, a, b, c.want)
			}
			return err
		})
		if c.err != "" {
			wantFault(t, err, fault.BadRequest, c.err)
		} else if err != nil {
			t.Error(err)
		}
	}
}
