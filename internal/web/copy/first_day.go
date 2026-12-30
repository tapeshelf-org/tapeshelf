package copy

// The page Overview between the end of the setup and the first tape that is complete. The
// plan of the setup has its texts in setup.go.

// The card.
const (
	FirstDayTitle = "Setup is done"
	FirstDayHide  = "Hide this"
	FirstDayStart = "Start tape 1"
	FirstDayDone  = "Done:"  // read out by screen readers
	FirstDayToDo  = "To do:" // the same

	firstDayFromNow = "From now on everything happens here and in Jobs. "
	firstDayNoHurry = "tapeshelf never asks for the next tape on its own schedule: insert one when it suits you, and it picks the next collection in the plan."

	FirstDayWriting      = "Tape 1 is being written; you can close this page. " + firstDayFromNow + firstDayNoHurry
	FirstDaySkipped      = "Insert a blank tape and start tape 1: the first collection in the plan goes on it. Nothing is written before that. " + firstDayFromNow + firstDayNoHurry
	FirstDayLoaded       = "A blank tape is in the drive. Start tape 1: the first collection in the plan goes on it. Nothing is written before that. " + firstDayFromNow + firstDayNoHurry
	FirstDayWaiting      = "Insert a blank tape to start: it becomes tape 1, and the first collection in the plan goes on it. " + firstDayFromNow + firstDayNoHurry
	FirstDayAsks         = "The first tape waits for your decision: the tape in the drive has data on it."
	FirstDayStopped      = "Tape 1 has begun, but nothing is being written now. Jobs says why, and what you can do. " + firstDayNoHurry
	FirstDayNoDrive      = "The plan is ready, but there is no tape drive. Connect one or switch it on, then start tape 1. " + firstDayFromNow
	FirstDayAllLater     = "You have kept every collection for later, so no tape is planned. Start one below whenever you like."
	FirstDayNoCollection = "There is no collection yet, so there is nothing to write. Create one, and tapeshelf plans its tapes."
)

// The things to do.
const (
	FirstDayNotify     = "Notifications"
	FirstDayUntested   = "no test message has reached you yet"
	FirstDayTest       = "Send one"
	FirstDayNtfy       = "ntfy"
	FirstDayEmail      = "your mailbox"
	FirstDayExtra      = "your other services"
	FirstDayLabelsHow  = "one A4 sheet of each kind"
	FirstDayLabelsDone = "printed"
	FirstDayPrint      = "Print labels"
	FirstDayEnough     = "enough for the whole plan"
	FirstDayBuySpare   = "to have a spare one for new data"
)

func FirstDayTested(channel string) string  { return "test message reached " + channel }
func FirstDayLabels(tapes string) string    { return "Print labels for " + tapes }
func FirstDayEnoughFor(tapes string) string { return "you have enough for " + tapes }

// FirstDayBuyWhy has how many of the new tapes are for the plan and how many are to spare.
// One of them may be "".
func FirstDayBuyWhy(finish, spare string) string {
	switch {
	case spare == "":
		return finish + " to finish"
	case finish == "":
		return FirstDayBuySpare
	}
	return finish + " to finish and " + spare + " spare"
}

// The line under the title.
const FirstDayNoTape = "no tape yet"

func FirstDayInProgress(tapes string) string { return tapes + " in progress" }
func FirstDayPlan(tapes string) string       { return "plan: " + tapes }

// The tiles.
const (
	FirstDayLeft      = "Time left"
	FirstDayNeedsNone = "the plan needs no more"
)

func FirstDayPlanned(tapes string) string { return tapes + " planned" }
func FirstDayDaily(days string) string    { return "one tape a day: done in about " + days }
func FirstDayNonstop(days string) string  { return "without a break: done in about " + days }
func FirstDayNeeds(n string) string       { return "the plan needs " + n }
func FirstDayNeedsMore(n string) string   { return FirstDayNeeds(n) + " more" }

// FirstDayAfterThis is about the tapes that have begun.
func FirstDayAfterThis(one bool) string {
	if one {
		return "after this one"
	}
	return "after these"
}

// The collections.
const (
	FirstDayOrder        = "In the order you planned · dashed volumes have no tape yet"
	FirstDayChange       = "Change the order"
	FirstDayNext         = "next"
	FirstDayWhenInserted = "when you insert the next blank tape"
	FirstDayWhenStarted  = "when you start tape 1"
)

func FirstDayToWrite(size string) string { return size + " to write" }
func FirstDayPlace(place string) string  { return "Planned · " + place }

// The drive, and what comes next.
const (
	FirstDayInsert        = "Insert a blank tape to start"
	FirstDayStartFirst    = "Insert a blank tape and start tape 1"
	FirstDayStartLoaded   = "A blank tape is in the drive"
	FirstDayDecide        = "Decide about the tape in the drive"
	FirstDayInsertAnyTime = "Insert a blank tape whenever you like"
)

// FirstDayTapeDone has an estimate such as "about 1 h 15 min", or "".
func FirstDayTapeDone(when, tape string) string {
	if when == "" {
		return "When tape " + tape + " is done"
	}
	return "In " + when + ": tape " + tape + " is done"
}
func FirstDayPutAway(tape string) string {
	return "it's ejected; stick on label " + tape + " and put it in its case."
}

// FirstDayStays is FirstDayPutAway for a drive that keeps the tape.
func FirstDayStays(tape string) string {
	return "it stays in the drive until you eject it; then stick on label " + tape + " and put it in its case."
}

// FirstDayNumber is the place of a tape in the plan. A tape that has its number already is
// named by that.
func FirstDayNumber(n string) string       { return "tape " + n }
func FirstDayBuyBefore(tape string) string { return "Before tape " + tape + ": buy blank tapes" }
func FirstDayOnShelf(n string) string      { return n + " left on the shelf" }
