package routes

import "net/url"

// The pages about tapes.

func Tapes() string { return "/tapes" }

// TapesView is what the page Tapes shows: the tapes that a filter leaves, and next to
// them everything about one tape. An empty field leaves nothing out.
type TapesView struct {
	Tape       string // the one with the details
	Text       string
	Collection string
	Place      string
	State      string
}

// TapesWith is the page Tapes with a tape or with a filter.
func TapesWith(v TapesView) string {
	q := url.Values{}
	for name, value := range map[string]string{"tape": v.Tape, "q": v.Text, "collection": v.Collection, "place": v.Place, "state": v.State} {
		if value != "" {
			q.Set(name, value)
		}
	}
	if len(q) == 0 {
		return Tapes()
	}
	return Tapes() + "?" + q.Encode()
}

// Tape is what the code on the case of a tape opens, so it must never change. Links in
// the user interface lead to TapesWith, which has more.
func Tape(id string) string { return "/tapes/" + url.PathEscape(id) }

// TapeArrive says that a tape is at a place.
func TapeArrive(id string) string { return Tape(id) + "/arrive" }

// TapeCopy is the page about a copy, and with POST the action that queues one.
func TapeCopy(id string) string { return Tape(id) + "/copy" }

// TapeCheck queues a job that reads the whole tape back.
func TapeCheck(id string) string { return Tape(id) + "/check" }

// TapeUnreadable is the list of what the last check could not read, or only of what is nowhere
// else. after is the cursor of a page, or empty for the first one.
func TapeUnreadable(id string, lost bool, after string) string {
	q := url.Values{}
	if lost {
		q.Set("lost", "true")
	}
	if after != "" {
		q.Set("after", after)
	}
	if len(q) == 0 {
		return Tape(id) + "/unreadable"
	}
	return Tape(id) + "/unreadable?" + q.Encode()
}

// TapeMissing is the list of what a rebuilt tape lacks, with after as for TapeUnreadable.
func TapeMissing(id, after string) string {
	if after == "" {
		return Tape(id) + "/missing"
	}
	return Tape(id) + "/missing?" + url.Values{"after": {after}}.Encode()
}

// TapeLabels is the page Print labels with one tape chosen.
func TapeLabels(id string) string {
	return Labels() + "?" + url.Values{"select": {"tapes"}, "tapes": {id}}.Encode()
}

// BlankTapes sets how many blank tapes are on the shelf.
func BlankTapes() string { return "/inventory/blank-tapes" }
