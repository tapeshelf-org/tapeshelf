package fixture

import (
	"fmt"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
)

func TestNotQueued(t *testing.T) {
	for scenario, want := range map[Scenario]string{
		Everyday:     "[ps4 later 0 0 1] [photos too_little 74 126 0]",
		Migration:    "[ps4 later 0 0 1] [photos too_little 74 126 0]",
		FreshInstall: "",
	} {
		all, err := Open(scenario).NotQueued(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if got := rows(all); got != want {
			t.Errorf("%s: %s, want %s", scenario, got, want)
		}
	}

	a := Open(Everyday)
	a.home.collection(photos).State = collection.Later
	a.home.collection(ps4).State = collection.Stopped
	if got, want := shown(t, a), "[ps4 stopped 0 0 1] [photos later 74 0 0]"; got != want {
		t.Errorf("stopped and later: %s, want %s", got, want)
	}
	a = Open(Everyday)
	a.home.collection(photos).waiting.bytes = 210 * gb
	if got, want := shown(t, a), "[ps4 later 0 0 1] [photos blank_tape 210 0 0]"; got != want {
		t.Errorf("without a blank tape: %s, want %s", got, want)
	}
	a.home.blank++
	if got, want := shown(t, a), "[ps4 later 0 0 1] [photos soon 210 0 0]"; got != want {
		t.Errorf("with one: %s, want %s", got, want)
	}
}

func shown(t *testing.T, a *App) string {
	t.Helper()
	all, err := a.NotQueued(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return rows(all)
}

func rows(all []collection.NotQueued) (text string) {
	for i, n := range all {
		if i > 0 {
			text += " "
		}
		text += fmt.Sprint("[", n.Collection, " ", n.Reason, " ", n.Waiting/gb, " ", n.Missing/gb, " ", n.Later.Items, "]")
	}
	return text
}
