package tapes

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/collection/rebuilding"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

// The details of a tape name another one with files for which a rebuild would not ask, and offer to check it.
// If only the tape itself has them, the details have the button already.
func TestUnread(t *testing.T) {
	is := func(id string, files, job int64) []rebuilding.Unread {
		return []rebuilding.Unread{{Tape: library.Tape{ID: id}, Files: files, Job: job}}
	}
	d := everyday(t)
	find := func(title string) *NoticeVM {
		all := newPanel(d, "T001", now).Notices
		if i := slices.IndexFunc(all, func(n NoticeVM) bool { return n.Title == title }); i >= 0 {
			return &all[i]
		}
		t.Errorf("no notice %q in %+v", title, all)
		return &NoticeVM{}
	}
	d.unread = is("T101", 3, 0)
	want := ui.Action{Label: "Add a check to the queue", Of: "T101", URL: routes.TapeCheck("T101"), Target: "#tapes-panel-T001", Size: ui.Size44}
	if n := find("3 files are left only on T101"); !reflect.DeepEqual(n.Action, want) || n.Kind != ui.BoxWarn {
		t.Errorf("it is %+v, want the button %+v", n, want)
	}
	golden.Check(t, "panel-unread", Panel(newPanel(d, "T001", now)))

	d.change("T001", func(t *library.Tape) { t.Condition, t.State = library.Lost, library.State(library.Lost) })
	if n := find("3 files are left only on T101"); !reflect.DeepEqual(n.Action, want) {
		t.Errorf("for a lost tape, it is %+v", n)
	}
	d.unread = is("T101", 1, 58)
	if n := find("1 file is left only on T101"); n.Action.Label != "" || !strings.Contains(n.Text, "Job #58 needs T101 now.") || len(n.Links) != 1 {
		t.Errorf("while a job needs it, it is %+v", n)
	}

	d = everyday(t)
	d.unread = is("T001", 2, 0)
	if n := find("2 files are left only here"); n.Action.Label != "" || !strings.Contains(n.Text, "Check it first") || newPanel(d, "T001", now).Check.URL != routes.TapeCheck("T001") {
		t.Errorf("for the tape itself, it is %+v", n)
	}
}
