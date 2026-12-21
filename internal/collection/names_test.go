package collection_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

func (l *library) tryCreate(name string) error {
	_, err := l.Create(l.t.Context(), collection.Changes{Name: &name, Kind: new(collection.Archive)}, nil)
	return err
}

func (l *library) rename(id, name string) error {
	_, err := l.Update(l.t.Context(), id, l.get(id).Version, collection.Changes{Name: &name})
	return err
}

func TestNamesAreUnique(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	l.create("Żółte  Games", collection.Archive)
	l.create("Other", collection.Archive)
	for _, name := range []string{
		"Żółte Games", "  Żółte Games ", "żÓŁTE gAMES",
		"Z\u0307o\u0301łte Games", // the accents are characters of their own, as on a Mac
	} {
		for what, err := range map[string]error{"create": l.tryCreate(name), "rename": l.rename("other", name)} {
			wantFault(t, err, fault.BadRequest, "is already taken by the collection Żółte  Games.")
			if f, ok := errors.AsType[*fault.Error](err); !ok || f.Details["field"] != "name" || f.Details["collection"] != "zolte-games" {
				t.Errorf("%s %q: %+v", what, name, err)
			}
		}
	}
	for _, name := range []string{"Zolte Games", "ŻółteGames", "Żółte Games 2"} {
		l.must(l.tryCreate(name))
	}
	// Its own name is not taken, however it is written now.
	l.must(l.rename("zolte-games", "ŻÓŁTE GAMES"))
	// A stopped collection keeps its tapes, and so its name.
	_, err := l.Update(t.Context(), "other", 1, collection.Changes{State: new(collection.Stopped)})
	l.must(err)
	wantFault(t, l.tryCreate("other"), fault.BadRequest, "Other")
	// The name of a deleted one is free.
	l.must(l.Delete(t.Context(), "other"))
	l.must(l.tryCreate("other"))
}

// docs/product.md: the name on the labels is a setting of its own and is not checked. Only
// the name of a collection is.
func TestLabelNamesAreNotChecked(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	kind := collection.Archive
	for _, c := range []struct{ name, label string }{
		{"PS5 Games", "Games"},
		{"PS4 Games", "Games"},
		{"Retro", "games"},
		{"Others", "PS5 Games"}, // the name of another collection
	} {
		made, err := l.Create(t.Context(), collection.Changes{Name: new(c.name), LabelName: new(c.label), Kind: &kind}, nil)
		if err != nil || made.Name != c.name || made.LabelName != c.label {
			t.Errorf("%s with the label %s: %+v, %v", c.name, c.label, made, err)
		}
	}
	changed, err := l.Update(t.Context(), "others", l.get("others").Version, collection.Changes{LabelName: new("Games")})
	if err != nil || changed.LabelName != "Games" {
		t.Errorf("another label: %+v, %v", changed, err)
	}
	// Without its own, a collection has its name on the labels, which may be another's too.
	if made := l.create("Games", collection.Archive); made.LabelName != "Games" {
		t.Errorf("the label of Games is %q", made.LabelName)
	}
	wantFault(t, l.tryCreate("ps5 games"), fault.BadRequest, "is already taken by the collection PS5 Games.")
}

func TestNamesAtTheSameTime(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	const n = 10
	if failed := failed(t, atOnce(n, func(i int) error {
		return l.tryCreate([]string{"Games", "GAMES", " games "}[i%3])
	}), fault.BadRequest); failed != n-1 {
		t.Errorf("%d of %d were refused", failed, n)
	}
	all, err := l.List(t.Context())
	l.must(err)
	if len(all) != 1 {
		t.Errorf("there are %d collections", len(all))
	}

	l.create("A", collection.Archive)
	l.create("B", collection.Archive)
	if failed := failed(t, atOnce(2, func(i int) error { return l.rename([]string{"a", "b"}[i], "Both") }), fault.BadRequest); failed != 1 {
		t.Errorf("%d of 2 were refused", failed)
	}
}

// A catalog from before the rule can have the same name twice. It works as it did.
func TestEqualNamesOfAnOldCatalog(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "one", "two")
	l.create("Games", collection.Archive, "one")
	l.create("Others", collection.Archive, "two")
	l.must(l.store.WriteTx(t.Context(), func(q *gen.Queries) error {
		tx := catalog.In(t.Context(), q)
		rows, err := tx.Collections()
		if err != nil {
			return err
		}
		for _, row := range rows {
			if row.Slug == "others" {
				row.Name = "games"
				return tx.Set(row)
			}
		}
		return errors.New("no collection others")
	}))

	if all, err := l.List(t.Context()); err != nil || len(all) != 2 || !strings.EqualFold(all[0].Name, all[1].Name) {
		t.Fatalf("%+v, %v", all, err)
	}
	// The forms send the name with every change.
	c, err := l.Update(t.Context(), "others", l.get("others").Version, collection.Changes{Name: new("games"), Copies: new(2)})
	if err != nil || c.Copies != 2 {
		t.Errorf("%+v, %v", c, err)
	}
	wantFault(t, l.tryCreate("Games"), fault.BadRequest, "already taken")
	wantFault(t, l.rename("others", "GAMES"), fault.BadRequest, "already taken")
	l.must(l.rename("others", "Other games"))
	l.must(l.rename("others", "Games 2"))
}

// While a suggestion was accepted, somebody can take its name. It comes back with another
// one, so it can be accepted again.
func TestSuggestionWithATakenName(t *testing.T) {
	l := games(t)
	first := l.only()
	_, _, err := l.AcceptSuggestion(t.Context(), first.ID)
	l.must(err)
	l.must(l.UndoSuggestion(t.Context(), first.ID))
	l.must(l.tryCreate(strings.ToUpper(first.Name)))

	_, _, err = l.AcceptSuggestion(t.Context(), first.ID)
	wantFault(t, err, fault.Conflict, "have changed")
	again := l.only()
	if strings.EqualFold(again.Name, first.Name) {
		t.Errorf("the suggestion is still called %q", again.Name)
	}
	c, made, err := l.AcceptSuggestion(t.Context(), again.ID)
	if err != nil || !made || c.Name != again.Name {
		t.Errorf("%+v, %t, %v", c, made, err)
	}
	// A collection made from a suggestion takes a name as any other does.
	wantFault(t, l.tryCreate(again.Name), fault.BadRequest, "already taken")
}
