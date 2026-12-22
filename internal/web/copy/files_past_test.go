package copy

import "testing"

// The heading of a list with one file, and with several.
func TestRestoreTitleOf(t *testing.T) {
	for only, want := range map[string][4]string{
		"new": {"1 file was new on Jun 30", "The snapshot before, of Mar 31, does not have it.",
			"2 files were new on Jun 30", "The snapshot before, of Mar 31, does not have them."},
		"changed": {"1 file had changed by Jun 30", "The snapshot before, of Mar 31, has it with another content.",
			"2 files had changed by Jun 30", "The snapshot before, of Mar 31, has them with another content."},
		"deleted": {"1 file was deleted by Sep 30", "The snapshot of Jun 30 has it, and the next one does not.",
			"2 files were deleted by Sep 30", "The snapshot of Jun 30 has them, and the next one does not."},
		"replaced": {"1 file was replaced by Sep 30", "This is how it was on Jun 30, before it changed.",
			"2 files were replaced by Sep 30", "This is how they were on Jun 30, before they changed."},
		"left_out": {"1 file was left out on Jun 30", "It was there, but changed while it was read or could not be read.",
			"2 files were left out on Jun 30", "They were there, but changed while they were read or could not be read."},
		"": {"1 file on Jun 30", "", "2 files on Jun 30", ""},
	} {
		var got [4]string
		got[0], got[1] = RestoreTitleOf(only, "1", true, "Mar 31", "Jun 30", "Sep 30")
		got[2], got[3] = RestoreTitleOf(only, "2", false, "Mar 31", "Jun 30", "Sep 30")
		if got != want {
			t.Errorf("%q: %q, want %q", only, got, want)
		}
	}
}
