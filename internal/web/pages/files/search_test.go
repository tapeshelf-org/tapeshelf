package files

import (
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
)

// Search is orange until "Restore · add to queue" is there, so a view has one orange button.
func TestSearchIsTheMainButtonUntilRestore(t *testing.T) {
	t.Parallel()
	queue := ui.Action{Label: "Restore · add to queue", URL: routes.QueueJob()}
	reader := ui.WithMay(t.Context(), func(string, string) bool { return false })
	for _, tt := range []struct {
		name   string
		vm     RestoreVM
		reader bool
		want   ui.BtnKind
	}{
		{"nothing found yet", RestoreVM{}, false, ui.BtnPrimary},
		{"found, nothing selected", RestoreVM{Title: "2 files", Hits: []HitVM{{ID: "a"}}}, false, ui.BtnPrimary},
		{"something to restore", RestoreVM{Ready: true, Queue: queue}, false, ui.BtnOutline},
		{"somebody who may only read", RestoreVM{Ready: true, Queue: queue}, true, ui.BtnPrimary},
	} {
		ctx := t.Context()
		if tt.reader {
			ctx = reader
		}
		if got := searchKind(ctx, tt.vm); got != tt.want {
			t.Errorf("%s: Search is %q, want %q", tt.name, got, tt.want)
		}
	}
}
