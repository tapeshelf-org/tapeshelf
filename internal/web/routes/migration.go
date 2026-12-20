package routes

import (
	"net/url"
	"strconv"
)

// The pages for a new generation of tapes. The first two have what somebody has chosen in
// their address, which may be nothing.

func Migration() string { return "/migration" }

func MigrationChosen(choice url.Values) string { return chosen(Migration(), choice) }

// MigrationTo is the plan for the generation of a drive.
func MigrationTo(generation int) string {
	return MigrationChosen(url.Values{"generation": {strconv.Itoa(generation)}})
}

func MigrationApply() string { return Migration() + "/apply" }

func MigrationPlan() string { return "/migration/collections" }

func MigrationPlanChosen(choice url.Values) string { return chosen(MigrationPlan(), choice) }

func MigrationVerify(collection string) string {
	return MigrationPlan() + "/" + url.PathEscape(collection)
}

func MigrationStart(collection string) string { return MigrationVerify(collection) + "/start" }

// JobReplace puts the new tapes of a job in the place of the old ones.
func JobReplace(id int64) string { return Job(id) + "/replace" }

// TapeRetire says what happens to a tape that was replaced.
func TapeRetire(id string) string { return Tape(id) + "/retire" }

// TapeStickers is the page Print labels with the tapes that were replaced.
func TapeStickers(ids ...string) string {
	return Labels() + "?" + url.Values{"select": {"tapes"}, "tapes": ids}.Encode()
}

func chosen(page string, choice url.Values) string {
	if len(choice) == 0 {
		return page
	}
	return page + "?" + choice.Encode()
}
