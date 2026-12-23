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

// MigrationVerifyKeeping is the page about a collection that shows what the button Replace does with
// old tapes that the collection could use as copies, or without them.
func MigrationVerifyKeeping(collection string, keep bool) string {
	if keep {
		return MigrationVerify(collection)
	}
	return MigrationVerify(collection) + "?" + url.Values{"keep_old": {"false"}}.Encode()
}

func MigrationStart(collection string) string { return MigrationVerify(collection) + "/start" }

// JobReplace puts the new tapes of a job in the place of the old ones.
func JobReplace(id int64) string { return Job(id) + "/replace" }

// JobReplaceKeeping is JobReplace without old tapes that become copies, if keep is false.
func JobReplaceKeeping(id int64, keep bool) string {
	if keep {
		return JobReplace(id)
	}
	return JobReplace(id) + "?" + url.Values{"keep_old": {"false"}}.Encode()
}

// JobReplaceLeaving is JobReplaceKeeping for somebody who knows how many files stay behind on damaged older copies,
// and with unknown, that these can have files which the catalog does not know.
func JobReplaceLeaving(id int64, keep bool, files int64, unknown bool) string {
	q := url.Values{}
	if !keep {
		q.Set("keep_old", "false")
	}
	if files > 0 {
		q.Set("left", strconv.FormatInt(files, 10))
	}
	if unknown {
		q.Set("unknown", "true")
	}
	return chosen(JobReplace(id), q)
}

// TapeRetire says what happens to a tape that was replaced.
func TapeRetire(id string) string { return Tape(id) + "/retire" }

// TapeGiveUp is the question whether nobody needs an old tape any more, a dialog over the page Tapes.
// A POST there says that nobody does.
func TapeGiveUp(id string) string { return Tape(id) + "/give-up" }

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
