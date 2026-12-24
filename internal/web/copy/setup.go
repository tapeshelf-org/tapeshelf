package copy

// The setup. Each page has its title here.
const (
	Setup          = "Let's check your tape drive"
	SetupStorage   = "Where is your data?"
	SetupData      = "What should go on tape?"
	SetupPlan      = "Your first archive"
	SetupFirstTape = "Insert your first blank tape"
)

// The way through the steps.
const SetupBack = "Back"

// The page with the plan.
const (
	PlanIntro     = "One copy of everything you picked. That already puts you ahead of most people. Second copies can come later."
	PlanNext      = "Next: first tape"
	PlanSummary   = "The plan in numbers" // read out by screen readers
	PlanUnknown   = "–"
	PlanNoDrive   = "nobody can say without a tape drive"
	PlanToWrite   = "To write"
	PlanNothing   = "Nothing"
	PlanAllLater  = "every collection is kept for later"
	PlanNoneAtAll = "there is no collection yet"
	PlanTapes     = "Tapes needed"
	PlanNoTape    = "None"
	PlanTime      = "Writing time"
)

func PlanInOrder(collections string) string { return collections + ", in the order below" }

// PlanTapesOf is "11 × LTO-5".
func PlanTapesOf(n, generation string) string { return n + " × " + generation }
func PlanSpare(n string) string               { return "plus " + n + " spare for new data" }

// PlanEachTape has two estimates, such as "about 4 h". aDay means that a drive can do both
// with a tape within a day.
func PlanEachTape(write, read string, aDay bool) string {
	text := write + " to write and " + read + " to check a full tape"
	if aDay {
		return text + " · one tape a day works fine"
	}
	return text
}

// PlanCalibrates is about tapes that the drive measures before their first use. The times are
// such as "about 40 min" and "2 h".
func PlanCalibrates(generation, usual, longest string) string {
	return "The drive calibrates each new " + generation + " tape first, which takes " + usual + " and can take " + longest + "."
}

// What the blank tapes are enough for. tapes is the result of PlanTapeRange.
func PlanEnoughFor(tapes string) string { return "Enough for " + tapes + "." }

const (
	PlanEnough     = "Enough for the whole plan."
	PlanNoneNeeded = "The plan needs none yet."
)

func PlanLeftOver(n string) string { return n + " to spare." }

// PlanBuy has how many of the new tapes are for the plan and how many are to spare. One of
// them may be "".
func PlanBuy(more, finish, spare string) string {
	why := finish + " to finish, " + spare + " spare"
	switch {
	case spare == "":
		why = "to finish"
	case finish == "":
		why = "to have a spare one"
	}
	return "Buy " + more + " more: " + why
}

// PlanTapeRange is "tape 1" or "tapes 3–4".
func PlanTapeRange(first, last string) string {
	if first == last {
		return "tape " + first
	}
	return "tapes " + first + "–" + last
}

// The order.
const (
	PlanOrder     = "Order of writing"
	PlanOrderHow  = "Drag a row or use the arrows. The top one goes on tape 1."
	PlanReset     = "Reset to our order"
	PlanGuess     = "Our guess: what you can't get back anywhere else first, then the biggest that could be found again. "
	PlanOwnTapes  = "Each collection gets its own tapes, so moving a row never mixes them."
	PlanMoveUp    = "Move up"
	PlanMoveDown  = "Move down"
	PlanLater     = "Later"
	PlanLaterHow  = " keeps the collection set up and watched, but plans no tape for it yet. Start it from Overview whenever you like. To put only a part of a collection on tape, tick Later and choose its items on Collections first. The order can also be changed afterwards in Jobs; tape numbers are given only when a tape is written."
	PlanLaterNote = "No tape is planned for these. Untick one to put it at the end of the order."
	PlanEmpty     = "Nothing goes on tape yet. Every collection is kept for later, and you can start one from Overview whenever you like."
	PlanNone      = "There is no collection, so there is nothing to write. Go back and pick your folders first."
	PlanPick      = "Pick folders"
	PlanEmptyRow  = "nothing to write yet"
	PlanStale     = "Somebody else has changed the plan in the meantime, so your change was not saved. This is the plan as it is now. Change it again if you still want to."
)

// PlanPlace is read out when the place of a collection has changed. tapes may be "".
func PlanPlace(place, collection, tapes string) string {
	if tapes == "" {
		return place + ": " + collection + "."
	}
	return place + ": " + collection + ", " + tapes + "."
}

func PlanTapesInAll(tapes string) string { return tapes + " in all." }

// PlanLaterAre has the names of the collections without a place.
func PlanLaterAre(collections string) string { return "Later: " + collections + "." }

// What is written of a collection. every is "every 3 months".
func PlanSnapshotGrows(size, every string) string {
	return size + " full copy now, then only changes " + every + ", on the same tape"
}

// PlanSnapshotOnTapes is PlanSnapshotGrows for a collection whose chains may take several tapes.
func PlanSnapshotOnTapes(size, every, tapes string) string {
	return size + " full copy now, then only changes " + every + ", on up to " + tapes + " tapes"
}
func PlanSnapshotFull(size, every string) string { return size + " full copy now, then one " + every }
func PlanItems(n string) string                  { return n + ", each whole on one tape" }
func PlanItemsSplit(n string) string             { return n + ", split only where a file is bigger than a tape" }

// PlanWaitsFor is about a collection that is too small for a volume of its own by now.
func PlanWaitsFor(size string) string { return "begins by itself when " + size + " more is there" }

const PlanPhotos = "with previews · new months go to the last volume"

// What comes after the plan.
const (
	PlanReminders      = "After that, tapeshelf will remind you to"
	PlanAnyAmount      = "as soon as there are some"
	PlanArchivePerEach = ", as set per collection"
	PlanCheckTapes     = "Check each tape"
	PlanOnceAYear      = "once a year"
)

func PlanAddPhotos(collections string) string   { return "Add new files to " + collections }
func PlanAddSnapshot(collections string) string { return "Add a snapshot of " + collections }
func PlanAddItems(collections string) string    { return "Archive new items in " + collections }
func PlanPiledUp(size string) string            { return "when " + size + " has piled up" }
func PlanPiledUpTo(size string) string {
	return "as soon as there are some, or when up to " + size + " has piled up"
}
func PlanFromTo(least, most string) string { return least + " to " + most }
func PlanEvery(months string) string       { return "every " + months }
func PlanSnapshotHow(every string) string  { return every + ", only what changed, same tape" }

// PlanAnd joins names: "PS5, PS4 and Retro Games".
func PlanAnd(names, last string) string { return names + " and " + last }

// The phone.
const (
	PlanPhone        = "Reminders go to your phone"
	PlanPhoneOff     = "Reminders don't go to your phone"
	PlanPhoneNone    = "Reminders are on Overview. To get them on your phone too, type an ntfy topic in Settings, or set"
	PlanPhoneRules   = "A topic is set, but the messages to your phone are turned off."
	PlanNtfy         = "ntfy"
	PlanPhoneOther   = "Email and other services are in Settings."
	PlanPhoneChange  = "Open Settings"
	PlanSecondCopies = "Want a second copy kept somewhere else? Once tapes are full you can copy them with one click, or set a collection to keep 2 copies and pick the place where copy 2 lives."
)
