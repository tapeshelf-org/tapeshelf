package tapecase

import (
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
)

func TestReadOnlyCaseHasNoActions(t *testing.T) {
	t.Parallel()
	for _, condition := range []library.Condition{library.OK, library.Lost, library.Replaced} {
		t.Run(string(condition), func(t *testing.T) {
			t.Parallel()
			c := sample(t, func(c *library.Case) { c.Tape.Condition = condition })
			vm := newPage(c, "", fixture.Now)
			for _, reader := range []bool{false, true} {
				ctx := ui.WithMay(t.Context(), func(string, string) bool { return !reader })
				var out strings.Builder
				if err := Page(vm).Render(ctx, &out); err != nil {
					t.Fatal(err)
				}
				body := out.String()
				if !strings.Contains(body, vm.Number) || !strings.Contains(body, vm.Name) {
					t.Error("the case no longer says which tape it describes")
				}
				if reader {
					for _, forbidden := range []string{"<form", "<button", "It is here now"} {
						if strings.Contains(body, forbidden) {
							t.Errorf("a reader sees %q", forbidden)
						}
					}
				}
				// Check the writer too, so an empty view model cannot make this pass.
				if condition == library.OK {
					if (strings.Contains(body, "It is here now") && strings.Contains(body, "<form")) == reader {
						t.Errorf("reader=%v: arrival controls do not follow access", reader)
					}
				} else {
					if vm.Found.Label == "" || vm.Found.PageURL == "" {
						t.Fatal("the tape has no way to be found or kept")
					}
					for _, control := range []string{vm.Found.Label, vm.Found.PageURL} {
						if strings.Contains(body, control) == reader {
							t.Errorf("reader=%v: found control %q does not follow access", reader, control)
						}
					}
				}
			}
		})
	}
}
